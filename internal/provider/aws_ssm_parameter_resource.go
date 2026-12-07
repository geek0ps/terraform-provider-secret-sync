package provider

import (
	"context"
	"errors"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
	ssmtypes "github.com/aws/aws-sdk-go-v2/service/ssm/types"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	tftypes "github.com/hashicorp/terraform-plugin-framework/types"
)

var _ resource.Resource = &AWSSSMParameterResource{}

func NewAWSSSMParameterResource() resource.Resource { return &AWSSSMParameterResource{} }

// AWSSSMParameterResource writes the source value to an SSM Parameter Store
// SecureString. Standard parameters are free, which makes this a cheaper
// home than Secrets Manager for values that don't need rotation.
type AWSSSMParameterResource struct{}

type awsSSMParameterModel struct {
	ID              tftypes.String     `tfsdk:"id"`
	Name            tftypes.String     `tfsdk:"name"`
	Description     tftypes.String     `tfsdk:"description"`
	KmsKeyID        tftypes.String     `tfsdk:"kms_key_id"`
	Tier            tftypes.String     `tfsdk:"tier"`
	Region          tftypes.String     `tfsdk:"region"`
	Profile         tftypes.String     `tfsdk:"profile"`
	AssumeRoleARN   tftypes.String     `tfsdk:"assume_role_arn"`
	Tags            tftypes.Map        `tfsdk:"tags"`
	ARN             tftypes.String     `tfsdk:"arn"`
	Version         tftypes.Int64      `tfsdk:"version"`
	SourceValueHash tftypes.String     `tfsdk:"source_value_hash"`
	Source          *secretSourceModel `tfsdk:"source"`
}

func (m *awsSSMParameterModel) source() *secretSourceModel { return m.Source }
func (m *awsSSMParameterModel) setHash(h string)           { m.SourceValueHash = tftypes.StringValue(h) }

func (r *AWSSSMParameterResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_aws_ssm_parameter"
}

func (r *AWSSSMParameterResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = rschema.Schema{
		Description: "Pushes a secret into AWS Systems Manager Parameter Store as a SecureString, encrypted with KMS. " +
			"Push-only: re-pushes when the source changes, does not detect changes made directly in SSM.",
		Attributes: map[string]rschema.Attribute{
			"id":          idAttribute("The parameter name."),
			"name":        replaceString("Parameter name, e.g. /prod/db/password. Changing it replaces the parameter.", true),
			"description": rschema.StringAttribute{Optional: true, Description: "Description stored on the parameter."},
			"kms_key_id": rschema.StringAttribute{
				Optional:    true,
				Description: "KMS key ID, ARN or alias for the SecureString. Defaults to the AWS managed key alias/aws/ssm.",
			},
			"tier": rschema.StringAttribute{
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString("Standard"),
				Description: "Standard (free, up to 4 KB), Advanced (up to 8 KB, billed) or Intelligent-Tiering. Defaults to Standard.",
				Validators:  []validator.String{oneOf("Standard", "Advanced", "Intelligent-Tiering")},
			},
			"region":          replaceString("AWS region. Changing it replaces the parameter.", false),
			"profile":         rschema.StringAttribute{Optional: true, Description: "Named AWS profile."},
			"assume_role_arn": rschema.StringAttribute{Optional: true, Description: "IAM role to assume, e.g. to write into another account."},
			"tags":            rschema.MapAttribute{Optional: true, ElementType: tftypes.StringType, Description: "Tags to set on the parameter."},
			"arn":             idAttribute("Parameter ARN."),
			"version": rschema.Int64Attribute{
				Computed:    true,
				Description: "Parameter version written by the last push.",
			},
			"source_value_hash": sourceHashAttribute(),
		},
		Blocks: map[string]rschema.Block{"source": sourceBlock()},
	}
}

func (r *AWSSSMParameterResource) client(ctx context.Context, m *awsSSMParameterModel) (*ssm.Client, aws.Config, error) {
	cfg, err := awsConfig(ctx, m.Region.ValueString(), m.Profile.ValueString(), m.AssumeRoleARN.ValueString())
	if err != nil {
		return nil, cfg, err
	}
	return ssm.NewFromConfig(cfg), cfg, nil
}

func (r *AWSSSMParameterResource) push(ctx context.Context, m, prior *awsSSMParameterModel, value string) error {
	isCreate := prior == nil
	client, cfg, err := r.client(ctx, m)
	if err != nil {
		return err
	}
	name := m.Name.ValueString()
	input := &ssm.PutParameterInput{
		Name:      aws.String(name),
		Value:     aws.String(value),
		Type:      ssmtypes.ParameterTypeSecureString,
		Overwrite: aws.Bool(!isCreate),
		Tier:      ssmtypes.ParameterTier(m.Tier.ValueString()),
	}
	if v := m.Description.ValueString(); v != "" {
		input.Description = aws.String(v)
	}
	if v := m.KmsKeyID.ValueString(); v != "" {
		input.KeyId = aws.String(v)
	}
	tags := stringMap(ctx, m.Tags)
	if isCreate {
		// Tags can only be passed to PutParameter when Overwrite is false.
		for k, v := range tags {
			input.Tags = append(input.Tags, ssmtypes.Tag{Key: aws.String(k), Value: aws.String(v)})
		}
	}
	out, err := client.PutParameter(ctx, input)
	var exists *ssmtypes.ParameterAlreadyExists
	if isCreate && errors.As(err, &exists) {
		return fmt.Errorf("SSM parameter %q already exists; import is not supported, so delete it or pick another name", name)
	}
	if err != nil {
		return err
	}
	if !isCreate && len(tags) > 0 {
		in := &ssm.AddTagsToResourceInput{ResourceId: aws.String(name), ResourceType: ssmtypes.ResourceTypeForTaggingParameter}
		for k, v := range tags {
			in.Tags = append(in.Tags, ssmtypes.Tag{Key: aws.String(k), Value: aws.String(v)})
		}
		if _, err := client.AddTagsToResource(ctx, in); err != nil {
			return fmt.Errorf("parameter updated but tagging failed: %w", err)
		}
	}
	if !isCreate {
		if removed := removedKeys(stringMap(ctx, prior.Tags), tags); len(removed) > 0 {
			if _, err := client.RemoveTagsFromResource(ctx, &ssm.RemoveTagsFromResourceInput{
				ResourceId: aws.String(name), ResourceType: ssmtypes.ResourceTypeForTaggingParameter, TagKeys: removed,
			}); err != nil {
				return fmt.Errorf("parameter updated but removing tags failed: %w", err)
			}
		}
	}

	m.ID = tftypes.StringValue(name)
	m.Version = tftypes.Int64Value(out.Version)
	m.ARN = tftypes.StringValue(ssmParameterARN(cfg, ctx, name))
	return nil
}

// ssmParameterARN builds the ARN without an extra API call when the account
// can be found from STS; otherwise it is left empty.
func ssmParameterARN(cfg aws.Config, ctx context.Context, name string) string {
	account, partition := callerAccount(ctx, cfg)
	if account == "" {
		return ""
	}
	if len(name) > 0 && name[0] != '/' {
		name = "/" + name
	}
	return fmt.Sprintf("arn:%s:ssm:%s:%s:parameter%s", partition, cfg.Region, account, name)
}

func (r *AWSSSMParameterResource) remove(ctx context.Context, m *awsSSMParameterModel) error {
	client, _, err := r.client(ctx, m)
	if err != nil {
		return err
	}
	_, err = client.DeleteParameter(ctx, &ssm.DeleteParameterInput{Name: aws.String(m.Name.ValueString())})
	var notFound *ssmtypes.ParameterNotFound
	if errors.As(err, &notFound) {
		return nil
	}
	return err
}

func (r *AWSSSMParameterResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	syncCreate[awsSSMParameterModel](ctx, r, req, resp, "SSM parameter")
}

func (r *AWSSSMParameterResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	syncRead[awsSSMParameterModel](ctx, req, resp)
}

func (r *AWSSSMParameterResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	syncUpdate[awsSSMParameterModel](ctx, r, req, resp, "SSM parameter")
}

func (r *AWSSSMParameterResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	syncDelete[awsSSMParameterModel](ctx, r, req, resp, "SSM parameter")
}

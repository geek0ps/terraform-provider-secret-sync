package provider

import (
	"context"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager/types"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	tftypes "github.com/hashicorp/terraform-plugin-framework/types"
)

var _ resource.Resource = &AWSSecretResource{}

func NewAWSSecretResource() resource.Resource {
	return &AWSSecretResource{}
}

// AWSSecretResource reads a secret from 1Password or Bitwarden (via its
// embedded "source" block) and pushes the value into AWS Secrets Manager —
// one block does both the read and the write. It never compares against
// what's actually stored in AWS (push-only, no destination drift
// detection), but Read() re-resolves the source on every plan and stores a
// hash of it, so a changed upstream secret still triggers an Update().
type AWSSecretResource struct{}

type awsSecretModel struct {
	ID              tftypes.String     `tfsdk:"id"`
	Name            tftypes.String     `tfsdk:"name"`
	Description     tftypes.String     `tfsdk:"description"`
	KmsKeyID        tftypes.String     `tfsdk:"kms_key_id"`
	Region          tftypes.String     `tfsdk:"region"`
	Profile         tftypes.String     `tfsdk:"profile"`
	Tags            tftypes.Map        `tfsdk:"tags"`
	ARN             tftypes.String     `tfsdk:"arn"`
	SourceValueHash tftypes.String     `tfsdk:"source_value_hash"`
	Source          *secretSourceModel `tfsdk:"source"`
}

func (r *AWSSecretResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_aws_secret"
}

func (r *AWSSecretResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = rschema.Schema{
		Description: "Reads a secret from 1Password or Bitwarden and pushes it into AWS Secrets Manager. " +
			"Push-only: does not detect drift caused by out-of-band changes in AWS, but does detect and " +
			"re-push when the upstream 1Password/Bitwarden value changes.",
		Attributes: map[string]rschema.Attribute{
			"id": rschema.StringAttribute{
				Computed:    true,
				Description: "The secret name, used as the resource ID.",
			},
			"name": rschema.StringAttribute{
				Required:    true,
				Description: "The Secrets Manager secret name.",
			},
			"description": rschema.StringAttribute{
				Optional: true,
			},
			"kms_key_id": rschema.StringAttribute{
				Optional:    true,
				Description: "KMS key ID or ARN used to encrypt the secret. Defaults to the account's default Secrets Manager key.",
			},
			"region": rschema.StringAttribute{
				Optional:    true,
				Description: "AWS region. Falls back to the default AWS SDK credential/config chain.",
			},
			"profile": rschema.StringAttribute{
				Optional:    true,
				Description: "Named AWS profile to use. Falls back to the default AWS SDK credential/config chain.",
			},
			"tags": rschema.MapAttribute{
				Optional:    true,
				ElementType: tftypes.StringType,
			},
			"arn": rschema.StringAttribute{
				Computed:    true,
				Description: "The ARN of the created secret.",
			},
			"source_value_hash": rschema.StringAttribute{
				Computed:    true,
				Description: "Hash of the resolved source value, used internally to detect upstream changes. Never the value itself.",
			},
		},
		Blocks: map[string]rschema.Block{
			"source": sourceBlock(),
		},
	}
}

func (r *AWSSecretResource) awsClient(ctx context.Context, region, profile string) (*secretsmanager.Client, error) {
	optFns := []func(*config.LoadOptions) error{}
	if region != "" {
		optFns = append(optFns, config.WithRegion(region))
	}
	if profile != "" {
		optFns = append(optFns, config.WithSharedConfigProfile(profile))
	}
	cfg, err := config.LoadDefaultConfig(ctx, optFns...)
	if err != nil {
		return nil, err
	}
	return secretsmanager.NewFromConfig(cfg), nil
}

func tagsToAWS(ctx context.Context, tags tftypes.Map) ([]types.Tag, error) {
	if tags.IsNull() || tags.IsUnknown() {
		return nil, nil
	}
	m := map[string]string{}
	if diags := tags.ElementsAs(ctx, &m, false); diags.HasError() {
		return nil, fmt.Errorf("invalid tags")
	}
	result := make([]types.Tag, 0, len(m))
	for k, v := range m {
		result = append(result, types.Tag{Key: aws.String(k), Value: aws.String(v)})
	}
	return result, nil
}

func (r *AWSSecretResource) push(ctx context.Context, data *awsSecretModel, isCreate bool) error {
	value, err := resolveSource(ctx, data.Source)
	if err != nil {
		return err
	}

	client, err := r.awsClient(ctx, data.Region.ValueString(), data.Profile.ValueString())
	if err != nil {
		return fmt.Errorf("unable to configure AWS client: %w", err)
	}

	var arn string
	if isCreate {
		tags, err := tagsToAWS(ctx, data.Tags)
		if err != nil {
			return fmt.Errorf("invalid tags: %w", err)
		}
		input := &secretsmanager.CreateSecretInput{
			Name:         aws.String(data.Name.ValueString()),
			SecretString: aws.String(value),
			Tags:         tags,
		}
		if v := data.Description.ValueString(); v != "" {
			input.Description = aws.String(v)
		}
		if v := data.KmsKeyID.ValueString(); v != "" {
			input.KmsKeyId = aws.String(v)
		}
		out, err := client.CreateSecret(ctx, input)
		if err != nil {
			return err
		}
		arn = aws.ToString(out.ARN)
	} else {
		input := &secretsmanager.UpdateSecretInput{
			SecretId:     aws.String(data.Name.ValueString()),
			SecretString: aws.String(value),
		}
		if v := data.Description.ValueString(); v != "" {
			input.Description = aws.String(v)
		}
		if v := data.KmsKeyID.ValueString(); v != "" {
			input.KmsKeyId = aws.String(v)
		}
		out, err := client.UpdateSecret(ctx, input)
		if err != nil {
			return err
		}
		arn = aws.ToString(out.ARN)

		if tags, err := tagsToAWS(ctx, data.Tags); err == nil {
			_, _ = client.TagResource(ctx, &secretsmanager.TagResourceInput{
				SecretId: aws.String(data.Name.ValueString()),
				Tags:     tags,
			})
		}
	}

	hash, err := hashSource(ctx, data.Source)
	if err != nil {
		return err
	}

	data.ID = tftypes.StringValue(data.Name.ValueString())
	data.ARN = tftypes.StringValue(arn)
	data.SourceValueHash = tftypes.StringValue(hash)

	return nil
}

func (r *AWSSecretResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data awsSecretModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := r.push(ctx, &data, true); err != nil {
		resp.Diagnostics.AddError("Unable to Create AWS Secret", err.Error())
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

// Read never calls AWS (push-only, no destination drift detection). It does
// re-resolve the configured source and refresh source_value_hash, so that a
// changed upstream secret shows up as a diff and triggers Update().
func (r *AWSSecretResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data awsSecretModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	hash, err := hashSource(ctx, data.Source)
	if err != nil {
		resp.Diagnostics.AddError("Unable to Resolve Source", err.Error())
		return
	}
	data.SourceValueHash = tftypes.StringValue(hash)

	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *AWSSecretResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var data awsSecretModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := r.push(ctx, &data, false); err != nil {
		resp.Diagnostics.AddError("Unable to Update AWS Secret", err.Error())
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *AWSSecretResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data awsSecretModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	client, err := r.awsClient(ctx, data.Region.ValueString(), data.Profile.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Unable to Configure AWS Client", err.Error())
		return
	}

	_, err = client.DeleteSecret(ctx, &secretsmanager.DeleteSecretInput{
		SecretId:                   aws.String(data.Name.ValueString()),
		ForceDeleteWithoutRecovery: aws.Bool(true),
	})
	if err != nil {
		resp.Diagnostics.AddError("Unable to Delete AWS Secret", err.Error())
		return
	}
}

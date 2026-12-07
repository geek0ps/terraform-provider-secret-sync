package provider

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager/types"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	tftypes "github.com/hashicorp/terraform-plugin-framework/types"
)

var _ resource.Resource = &AWSSecretResource{}

func NewAWSSecretResource() resource.Resource {
	return &AWSSecretResource{}
}

// AWSSecretResource reads a secret from any supported source (via its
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
	AssumeRoleARN   tftypes.String     `tfsdk:"assume_role_arn"`
	Tags            tftypes.Map        `tfsdk:"tags"`
	RecoveryWindow  tftypes.Int64      `tfsdk:"recovery_window_in_days"`
	ARN             tftypes.String     `tfsdk:"arn"`
	SourceValueHash tftypes.String     `tfsdk:"source_value_hash"`
	Source          *secretSourceModel `tfsdk:"source"`
}

func (r *AWSSecretResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_aws_secret"
}

func (r *AWSSecretResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = rschema.Schema{
		Description: "Reads a secret from any supported source and pushes it into AWS Secrets Manager. " +
			"Push-only: does not detect drift caused by out-of-band changes in AWS, but does detect and " +
			"re-push when the source value changes.",
		Attributes: map[string]rschema.Attribute{
			"id": rschema.StringAttribute{
				Computed:    true,
				Description: "The secret name, used as the resource ID.",
			},
			"name": rschema.StringAttribute{
				Required:      true,
				Description:   "The Secrets Manager secret name. Changing it replaces the secret.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"description": rschema.StringAttribute{
				Optional:    true,
				Description: "Description stored on the secret.",
			},
			"kms_key_id": rschema.StringAttribute{
				Optional:    true,
				Description: "KMS key ID or ARN used to encrypt the secret. Defaults to the account's default Secrets Manager key.",
			},
			"region": rschema.StringAttribute{
				Optional:      true,
				Description:   "AWS region. Falls back to the default AWS SDK credential/config chain. Changing it replaces the secret.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"profile": rschema.StringAttribute{
				Optional:    true,
				Description: "Named AWS profile to use. Falls back to the default AWS SDK credential/config chain.",
			},
			"tags": rschema.MapAttribute{
				Optional:    true,
				ElementType: tftypes.StringType,
				Description: "Tags to set on the secret.",
			},
			"assume_role_arn": rschema.StringAttribute{
				Optional:    true,
				Description: "IAM role to assume before writing, e.g. to push into another AWS account.",
			},
			"recovery_window_in_days": rschema.Int64Attribute{
				Optional: true,
				Computed: true,
				Default:  int64default.StaticInt64(30),
				Description: "Days Secrets Manager keeps the secret recoverable after `terraform destroy`: 7 to 30. " +
					"Set 0 to delete immediately with no recovery. Defaults to 30.",
				Validators: []validator.Int64{recoveryWindowValidator{}},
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

func (r *AWSSecretResource) awsClient(ctx context.Context, data *awsSecretModel) (*secretsmanager.Client, error) {
	cfg, err := awsConfig(ctx, data.Region.ValueString(), data.Profile.ValueString(), data.AssumeRoleARN.ValueString())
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

func (r *AWSSecretResource) push(ctx context.Context, data, prior *awsSecretModel) error {
	isCreate := prior == nil
	value, err := resolveSource(ctx, data.Source)
	if err != nil {
		return err
	}

	client, err := r.awsClient(ctx, data)
	if err != nil {
		return fmt.Errorf("unable to configure AWS client: %w", err)
	}

	var arn string
	if isCreate {
		arn, err = r.create(ctx, client, data, value)
		if isScheduledForDeletion(err) {
			// A secret with this name was destroyed but is still inside its
			// recovery window: bring it back and overwrite it.
			name := data.Name.ValueString()
			if _, rerr := client.RestoreSecret(ctx, &secretsmanager.RestoreSecretInput{SecretId: aws.String(name)}); rerr != nil {
				return fmt.Errorf("secret %q is scheduled for deletion and could not be restored: %w", name, rerr)
			}
			arn, err = r.update(ctx, client, data, nil, value)
		}
	} else {
		arn, err = r.update(ctx, client, data, prior, value)
	}
	if err != nil {
		return err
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

func (r *AWSSecretResource) create(ctx context.Context, client *secretsmanager.Client, data *awsSecretModel, value string) (string, error) {
	tags, err := tagsToAWS(ctx, data.Tags)
	if err != nil {
		return "", fmt.Errorf("invalid tags: %w", err)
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
		return "", err
	}
	return aws.ToString(out.ARN), nil
}

// update writes a new value and brings tags in line with the configuration.
// prior is the state before this change (nil after a restore), used to
// remove tags that were dropped from the configuration. Tags added outside
// Terraform are left alone.
func (r *AWSSecretResource) update(ctx context.Context, client *secretsmanager.Client, data, prior *awsSecretModel, value string) (string, error) {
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
		return "", err
	}

	arn := aws.ToString(out.ARN)
	tags, err := tagsToAWS(ctx, data.Tags)
	if err != nil {
		return arn, fmt.Errorf("invalid tags: %w", err)
	}
	if len(tags) > 0 {
		if _, err := client.TagResource(ctx, &secretsmanager.TagResourceInput{
			SecretId: aws.String(data.Name.ValueString()),
			Tags:     tags,
		}); err != nil {
			return arn, fmt.Errorf("secret value updated, but setting tags failed: %w", err)
		}
	}
	if prior != nil {
		if removed := removedKeys(stringMap(ctx, prior.Tags), stringMap(ctx, data.Tags)); len(removed) > 0 {
			if _, err := client.UntagResource(ctx, &secretsmanager.UntagResourceInput{
				SecretId: aws.String(data.Name.ValueString()),
				TagKeys:  removed,
			}); err != nil {
				return arn, fmt.Errorf("secret value updated, but removing tags failed: %w", err)
			}
		}
	}
	return arn, nil
}

// isScheduledForDeletion reports whether CreateSecret failed because a secret
// with the same name is pending deletion (inside its recovery window).
func isScheduledForDeletion(err error) bool {
	var ire *types.InvalidRequestException
	return errors.As(err, &ire) && strings.Contains(strings.ToLower(ire.ErrorMessage()), "scheduled for deletion")
}

// deleteSecretInput turns recovery_window_in_days into a DeleteSecret request:
// 0 deletes immediately, 7–30 schedules deletion with that recovery window.
func deleteSecretInput(name string, recoveryWindow tftypes.Int64) *secretsmanager.DeleteSecretInput {
	input := &secretsmanager.DeleteSecretInput{SecretId: aws.String(name)}
	days := int64(30) // state written by v0.1.x has no value: use the safe default
	if !recoveryWindow.IsNull() && !recoveryWindow.IsUnknown() {
		days = recoveryWindow.ValueInt64()
	}
	if days == 0 {
		input.ForceDeleteWithoutRecovery = aws.Bool(true)
	} else {
		input.RecoveryWindowInDays = aws.Int64(days)
	}
	return input
}

type recoveryWindowValidator struct{}

func (recoveryWindowValidator) Description(context.Context) string {
	return "must be 0, or between 7 and 30"
}

func (v recoveryWindowValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v recoveryWindowValidator) ValidateInt64(ctx context.Context, req validator.Int64Request, resp *validator.Int64Response) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if d := req.ConfigValue.ValueInt64(); d != 0 && (d < 7 || d > 30) {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid recovery window",
			fmt.Sprintf("recovery_window_in_days %s, got %d.", v.Description(ctx), d))
	}
}

func (r *AWSSecretResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data awsSecretModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := r.push(ctx, &data, nil); err != nil {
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

	if hash, ok := refreshSourceHash(ctx, data.Source, &resp.Diagnostics); ok {
		data.SourceValueHash = tftypes.StringValue(hash)
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *AWSSecretResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var data, prior awsSecretModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := r.push(ctx, &data, &prior); err != nil {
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

	client, err := r.awsClient(ctx, &data)
	if err != nil {
		resp.Diagnostics.AddError("Unable to Configure AWS Client", err.Error())
		return
	}

	_, err = client.DeleteSecret(ctx, deleteSecretInput(data.Name.ValueString(), data.RecoveryWindow))
	if err != nil {
		resp.Diagnostics.AddError("Unable to Delete AWS Secret", err.Error())
		return
	}
}

package provider

import (
	"context"
	"fmt"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azsecrets"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	tftypes "github.com/hashicorp/terraform-plugin-framework/types"
)

var _ resource.Resource = &AzureSecretResource{}

func NewAzureSecretResource() resource.Resource {
	return &AzureSecretResource{}
}

// AzureSecretResource reads a secret from 1Password or Bitwarden (via its
// embedded "source" block) and pushes the value into Azure Key Vault — one
// block does both the read and the write. It never compares against what's
// actually stored in Key Vault (push-only, no destination drift detection),
// but Read() re-resolves the source on every plan and stores a hash of it,
// so a changed upstream secret still triggers an Update().
type AzureSecretResource struct{}

type azureSecretModel struct {
	ID              tftypes.String     `tfsdk:"id"`
	VaultURL        tftypes.String     `tfsdk:"vault_url"`
	Name            tftypes.String     `tfsdk:"name"`
	ContentType     tftypes.String     `tfsdk:"content_type"`
	Tags            tftypes.Map        `tfsdk:"tags"`
	Version         tftypes.String     `tfsdk:"version"`
	SourceValueHash tftypes.String     `tfsdk:"source_value_hash"`
	Source          *secretSourceModel `tfsdk:"source"`
}

func (r *AzureSecretResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_azure_secret"
}

func (r *AzureSecretResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = rschema.Schema{
		Description: "Reads a secret from any supported source and pushes it into Azure Key Vault. " +
			"Push-only: does not detect drift caused by out-of-band changes in Key Vault, but does detect " +
			"and re-push when the upstream 1Password/Bitwarden value changes.",
		Attributes: map[string]rschema.Attribute{
			"id": rschema.StringAttribute{
				Computed:    true,
				Description: "The Key Vault secret identifier (vault_url/name).",
			},
			"vault_url": rschema.StringAttribute{
				Required:    true,
				Description: "Key Vault URL, e.g. https://my-vault.vault.azure.net.",
			},
			"name": rschema.StringAttribute{
				Required:    true,
				Description: "The Key Vault secret name.",
			},
			"content_type": rschema.StringAttribute{
				Optional:    true,
				Description: "Content type hint stored with the secret, e.g. application/json.",
			},
			"tags": rschema.MapAttribute{
				Optional:    true,
				ElementType: tftypes.StringType,
				Description: "Tags to set on the secret.",
			},
			"version": rschema.StringAttribute{
				Computed:    true,
				Description: "The Key Vault secret version created by the last write.",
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

func (r *AzureSecretResource) client(vaultURL string) (*azsecrets.Client, error) {
	cred, err := azidentity.NewDefaultAzureCredential(nil)
	if err != nil {
		return nil, err
	}
	return azsecrets.NewClient(vaultURL, cred, nil)
}

func tagsToAzure(ctx context.Context, tags tftypes.Map) (map[string]*string, error) {
	if tags.IsNull() || tags.IsUnknown() {
		return nil, nil
	}
	m := map[string]string{}
	if diags := tags.ElementsAs(ctx, &m, false); diags.HasError() {
		return nil, fmt.Errorf("%s: %s", diags[0].Summary(), diags[0].Detail())
	}
	result := map[string]*string{}
	for k, v := range m {
		val := v
		result[k] = &val
	}
	return result, nil
}

func (r *AzureSecretResource) push(ctx context.Context, data *azureSecretModel) error {
	value, err := resolveSource(ctx, data.Source)
	if err != nil {
		return err
	}

	client, err := r.client(data.VaultURL.ValueString())
	if err != nil {
		return fmt.Errorf("unable to configure Azure client: %w", err)
	}

	tags, err := tagsToAzure(ctx, data.Tags)
	if err != nil {
		return fmt.Errorf("invalid tags: %w", err)
	}

	params := azsecrets.SetSecretParameters{
		Value: to.Ptr(value),
		Tags:  tags,
	}
	if v := data.ContentType.ValueString(); v != "" {
		params.ContentType = to.Ptr(v)
	}

	out, err := client.SetSecret(ctx, data.Name.ValueString(), params, nil)
	if err != nil {
		return err
	}

	hash, err := hashSource(ctx, data.Source)
	if err != nil {
		return err
	}

	data.ID = tftypes.StringValue(data.VaultURL.ValueString() + "/" + data.Name.ValueString())
	if out.ID != nil {
		data.Version = tftypes.StringValue(out.ID.Version())
	}
	data.SourceValueHash = tftypes.StringValue(hash)

	return nil
}

func (r *AzureSecretResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data azureSecretModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := r.push(ctx, &data); err != nil {
		resp.Diagnostics.AddError("Unable to Create Azure Key Vault Secret", err.Error())
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

// Read never calls Key Vault (push-only, no destination drift detection).
// It does re-resolve the configured source and refresh source_value_hash,
// so that a changed upstream secret shows up as a diff and triggers
// Update().
func (r *AzureSecretResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data azureSecretModel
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

func (r *AzureSecretResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var data azureSecretModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := r.push(ctx, &data); err != nil {
		resp.Diagnostics.AddError("Unable to Update Azure Key Vault Secret", err.Error())
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *AzureSecretResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data azureSecretModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	client, err := r.client(data.VaultURL.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Unable to Configure Azure Client", err.Error())
		return
	}

	if _, err := client.DeleteSecret(ctx, data.Name.ValueString(), nil); err != nil {
		resp.Diagnostics.AddError("Unable to Delete Azure Key Vault Secret", err.Error())
		return
	}
}

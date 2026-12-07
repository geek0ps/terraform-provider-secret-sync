package provider

import (
	"context"
	"encoding/base64"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	tftypes "github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/common/auth"
	"github.com/oracle/oci-go-sdk/v65/vault"
)

var _ resource.Resource = &OCISecretResource{}

func NewOCISecretResource() resource.Resource {
	return &OCISecretResource{}
}

// OCISecretResource reads a secret from 1Password or Bitwarden (via its
// embedded "source" block) and pushes the value into OCI Vault — one block
// does both the read and the write. It never compares against what's
// actually stored in OCI (push-only, no destination drift detection), but
// Read() re-resolves the source on every plan and stores a hash of it, so a
// changed upstream secret still triggers an Update(). Each Update() call
// creates a new secret version, matching how OCI Vault versions secrets.
type OCISecretResource struct{}

type ociSecretModel struct {
	ID                tftypes.String     `tfsdk:"id"`
	CompartmentID     tftypes.String     `tfsdk:"compartment_id"`
	VaultID           tftypes.String     `tfsdk:"vault_id"`
	KeyID             tftypes.String     `tfsdk:"key_id"`
	SecretName        tftypes.String     `tfsdk:"secret_name"`
	ConfigFileProfile tftypes.String     `tfsdk:"config_file_profile"`
	SourceValueHash   tftypes.String     `tfsdk:"source_value_hash"`
	Source            *secretSourceModel `tfsdk:"source"`
}

func (r *OCISecretResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_oci_secret"
}

func (r *OCISecretResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = rschema.Schema{
		Description: "Reads a secret from any supported source and pushes it into OCI Vault. Push-only: " +
			"does not detect drift caused by out-of-band changes in OCI, but does detect and re-push when " +
			"the upstream 1Password/Bitwarden value changes.",
		Attributes: map[string]rschema.Attribute{
			"id": rschema.StringAttribute{
				Computed:    true,
				Description: "The OCID of the created secret.",
			},
			"compartment_id": rschema.StringAttribute{
				Required:    true,
				Description: "OCID of the compartment that owns the secret.",
			},
			"vault_id": rschema.StringAttribute{
				Required:    true,
				Description: "OCID of the OCI Vault.",
			},
			"key_id": rschema.StringAttribute{
				Required:    true,
				Description: "OCID of the KMS master encryption key used to encrypt the secret.",
			},
			"secret_name": rschema.StringAttribute{
				Required:    true,
				Description: "Name of the secret in the vault. Must be unique within the compartment.",
			},
			"config_file_profile": rschema.StringAttribute{
				Optional:    true,
				Description: "Named profile in ~/.oci/config to use. If unset and no default config file is found, falls back to instance principal auth.",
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

func (r *OCISecretResource) client(profile string) (*vault.VaultsClient, error) {
	var provider common.ConfigurationProvider
	if profile != "" {
		provider = common.CustomProfileConfigProvider("", profile)
	} else if _, err := common.DefaultConfigProvider().TenancyOCID(); err == nil {
		provider = common.DefaultConfigProvider()
	} else {
		instancePrincipal, err := auth.InstancePrincipalConfigurationProvider()
		if err != nil {
			return nil, err
		}
		provider = instancePrincipal
	}

	client, err := vault.NewVaultsClientWithConfigurationProvider(provider)
	if err != nil {
		return nil, err
	}
	return &client, nil
}

func (r *OCISecretResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data ociSecretModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	value, err := resolveSource(ctx, data.Source)
	if err != nil {
		resp.Diagnostics.AddError("Unable to Resolve Source", err.Error())
		return
	}

	client, err := r.client(data.ConfigFileProfile.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Unable to Configure OCI Client", err.Error())
		return
	}

	content := base64.StdEncoding.EncodeToString([]byte(value))

	out, err := client.CreateSecret(ctx, vault.CreateSecretRequest{
		CreateSecretDetails: vault.CreateSecretDetails{
			CompartmentId: common.String(data.CompartmentID.ValueString()),
			VaultId:       common.String(data.VaultID.ValueString()),
			KeyId:         common.String(data.KeyID.ValueString()),
			SecretName:    common.String(data.SecretName.ValueString()),
			SecretContent: vault.Base64SecretContentDetails{
				Content: common.String(content),
			},
		},
	})
	if err != nil {
		resp.Diagnostics.AddError("Unable to Create OCI Secret", err.Error())
		return
	}

	if out.Secret.Id != nil {
		data.ID = tftypes.StringValue(*out.Secret.Id)
	}

	hash, err := hashSource(ctx, data.Source)
	if err != nil {
		resp.Diagnostics.AddError("Unable to Resolve Source", err.Error())
		return
	}
	data.SourceValueHash = tftypes.StringValue(hash)

	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

// Read never calls OCI (push-only, no destination drift detection). It does
// re-resolve the configured source and refresh source_value_hash, so that a
// changed upstream secret shows up as a diff and triggers Update().
func (r *OCISecretResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data ociSecretModel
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

func (r *OCISecretResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var data ociSecretModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var prior ociSecretModel
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}

	value, err := resolveSource(ctx, data.Source)
	if err != nil {
		resp.Diagnostics.AddError("Unable to Resolve Source", err.Error())
		return
	}

	client, err := r.client(data.ConfigFileProfile.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Unable to Configure OCI Client", err.Error())
		return
	}

	content := base64.StdEncoding.EncodeToString([]byte(value))

	_, err = client.UpdateSecret(ctx, vault.UpdateSecretRequest{
		SecretId: common.String(prior.ID.ValueString()),
		UpdateSecretDetails: vault.UpdateSecretDetails{
			SecretContent: vault.Base64SecretContentDetails{
				Content: common.String(content),
			},
		},
	})
	if err != nil {
		resp.Diagnostics.AddError("Unable to Update OCI Secret", err.Error())
		return
	}

	hash, err := hashSource(ctx, data.Source)
	if err != nil {
		resp.Diagnostics.AddError("Unable to Resolve Source", err.Error())
		return
	}

	data.ID = prior.ID
	data.SourceValueHash = tftypes.StringValue(hash)

	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *OCISecretResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data ociSecretModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	client, err := r.client(data.ConfigFileProfile.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Unable to Configure OCI Client", err.Error())
		return
	}

	_, err = client.ScheduleSecretDeletion(ctx, vault.ScheduleSecretDeletionRequest{
		SecretId:                      common.String(data.ID.ValueString()),
		ScheduleSecretDeletionDetails: vault.ScheduleSecretDeletionDetails{},
	})
	if err != nil {
		resp.Diagnostics.AddError("Unable to Schedule OCI Secret Deletion", err.Error())
		return
	}
}

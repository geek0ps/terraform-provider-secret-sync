package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
)

var _ provider.Provider = &SecretSyncProvider{}

// SecretSyncProvider reads secrets from password managers and pushes them
// into cloud secret managers. It registers no data sources: each
// destination resource reads its own source secret internally via an
// embedded "source" block, so one resource does the whole sync. It carries
// no shared configuration: every resource authenticates against its own
// backends independently, falling back to standard environment variables
// when attributes are omitted.
type SecretSyncProvider struct {
	version string
}

func New(version string) func() provider.Provider {
	return func() provider.Provider {
		return &SecretSyncProvider{version: version}
	}
}

func (p *SecretSyncProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "secretsync"
	resp.Version = p.version
}

func (p *SecretSyncProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Reads secrets from 1Password and Bitwarden Secrets Manager and writes them to " +
			"AWS Secrets Manager, Azure Key Vault, and OCI Vault, one resource per sync. This provider " +
			"block is normally empty: each resource carries its own credentials, falling back to that " +
			"backend's standard environment variables (OP_SERVICE_ACCOUNT_TOKEN, BWS_ACCESS_TOKEN, the " +
			"AWS SDK credential chain, DefaultAzureCredential, or an OCI config file/instance principal).",
	}
}

func (p *SecretSyncProvider) Configure(_ context.Context, _ provider.ConfigureRequest, _ *provider.ConfigureResponse) {
	// No shared provider-level client: each resource builds its own backend clients.
}

func (p *SecretSyncProvider) DataSources(_ context.Context) []func() datasource.DataSource {
	return nil
}

func (p *SecretSyncProvider) Resources(_ context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		NewAWSSecretResource,
		NewAzureSecretResource,
		NewOCISecretResource,
	}
}

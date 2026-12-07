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
		Description: "Syncs secrets from 1Password, Bitwarden, AWS Secrets Manager, AWS SSM Parameter Store, " +
			"HashiCorp Vault, GCP Secret Manager and Azure Key Vault into AWS Secrets Manager, AWS SSM Parameter " +
			"Store, Azure Key Vault, GCP Secret Manager, OCI Vault, Kubernetes Secrets and GitHub Actions secrets, " +
			"one resource per sync. This provider block is normally empty: each resource carries its own " +
			"credentials, falling back to each backend's standard credential chain or environment variables.",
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
		NewAWSSSMParameterResource,
		NewAzureSecretResource,
		NewGCPSecretResource,
		NewOCISecretResource,
		NewKubernetesSecretResource,
		NewGitHubActionsSecretResource,
	}
}

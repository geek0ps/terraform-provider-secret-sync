package provider

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
)

// Attributes that say where a secret lives must replace the resource when
// they change. Updating them in place would write a second copy and leave
// the old one behind, or not move the secret at all.
func TestLocationAttributesRequireReplace(t *testing.T) {
	cases := []struct {
		res   resource.Resource
		attrs []string
	}{
		{NewAWSSecretResource(), []string{"name", "region"}},
		{NewAWSSSMParameterResource(), []string{"name", "region"}},
		{NewGCPSecretResource(), []string{"project", "secret_id"}},
		{NewAzureSecretResource(), []string{"vault_url", "name"}},
		{NewOCISecretResource(), []string{"compartment_id", "vault_id", "key_id", "secret_name"}},
		{NewKubernetesSecretResource(), []string{"namespace", "name", "type"}},
		{NewGitHubActionsSecretResource(), []string{"owner", "repository", "environment", "secret_name"}},
	}
	ctx := context.Background()
	for _, c := range cases {
		var meta resource.MetadataResponse
		c.res.Metadata(ctx, resource.MetadataRequest{ProviderTypeName: "secretsync"}, &meta)
		var resp resource.SchemaResponse
		c.res.Schema(ctx, resource.SchemaRequest{}, &resp)
		for _, name := range c.attrs {
			attr, ok := resp.Schema.Attributes[name].(rschema.StringAttribute)
			if !ok {
				t.Errorf("%s.%s: not a string attribute", meta.TypeName, name)
				continue
			}
			replaces := false
			for _, m := range attr.PlanModifiers {
				if strings.Contains(m.Description(ctx), "destroy and recreate") {
					replaces = true
				}
			}
			if !replaces {
				t.Errorf("%s.%s: changing it does not replace the resource", meta.TypeName, name)
			}
		}
	}
}

package provider

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"

	onepassword "github.com/1password/onepassword-sdk-go"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// secretSourceModel is embedded as a "source" block on every destination
// resource. Exactly one backend (onepassword, bitwarden, aws_secretsmanager,
// aws_ssm, vault, gcp_secret_manager, azure_key_vault) or fields must be set.
// Fields resolves several named values (each independently, from any
// backend) and combines them into one JSON object, for secrets that need
// more than one key (e.g. {"username": ..., "password": ...}).
type secretSourceModel struct {
	OnePassword       *onePasswordSourceModel       `tfsdk:"onepassword"`
	Bitwarden         *bitwardenSourceModel         `tfsdk:"bitwarden"`
	AWSSecretsManager *awsSecretsManagerSourceModel `tfsdk:"aws_secretsmanager"`
	AWSSSM            *awsSSMSourceModel            `tfsdk:"aws_ssm"`
	Vault             *vaultSourceModel             `tfsdk:"vault"`
	GCPSecretManager  *gcpSecretManagerSourceModel  `tfsdk:"gcp_secret_manager"`
	AzureKeyVault     *azureKeyVaultSourceModel     `tfsdk:"azure_key_vault"`
	Fields            map[string]fieldSourceModel   `tfsdk:"fields"`
}

// fieldSourceModel is one entry in a "fields" map. Exactly one backend,
// literal, or template must be set. Template builds a string from other
// fields already resolved in the same map, using ${name} placeholders — it
// cannot reference another template field.
type fieldSourceModel struct {
	OnePassword       *onePasswordSourceModel       `tfsdk:"onepassword"`
	Bitwarden         *bitwardenSourceModel         `tfsdk:"bitwarden"`
	AWSSecretsManager *awsSecretsManagerSourceModel `tfsdk:"aws_secretsmanager"`
	AWSSSM            *awsSSMSourceModel            `tfsdk:"aws_ssm"`
	Vault             *vaultSourceModel             `tfsdk:"vault"`
	GCPSecretManager  *gcpSecretManagerSourceModel  `tfsdk:"gcp_secret_manager"`
	AzureKeyVault     *azureKeyVaultSourceModel     `tfsdk:"azure_key_vault"`
	Literal           types.String                  `tfsdk:"literal"`
	Template          types.String                  `tfsdk:"template"`
}

// backendRef is one configured-or-not backend on a source or field.
type backendRef struct {
	name    string
	set     bool
	resolve func(context.Context) (string, error)
}

func backendRefs(
	op *onePasswordSourceModel, bw *bitwardenSourceModel, sm *awsSecretsManagerSourceModel,
	ssm *awsSSMSourceModel, vault *vaultSourceModel, gcp *gcpSecretManagerSourceModel, az *azureKeyVaultSourceModel,
) []backendRef {
	return []backendRef{
		{"onepassword", op != nil, func(ctx context.Context) (string, error) { return resolveOnePassword(ctx, op) }},
		{"bitwarden", bw != nil, func(ctx context.Context) (string, error) { return resolveBitwarden(ctx, bw) }},
		{"aws_secretsmanager", sm != nil, func(ctx context.Context) (string, error) { return resolveAWSSecretsManager(ctx, sm) }},
		{"aws_ssm", ssm != nil, func(ctx context.Context) (string, error) { return resolveAWSSSM(ctx, ssm) }},
		{"vault", vault != nil, func(ctx context.Context) (string, error) { return resolveVault(ctx, vault) }},
		{"gcp_secret_manager", gcp != nil, func(ctx context.Context) (string, error) { return resolveGCPSecretManager(ctx, gcp) }},
		{"azure_key_vault", az != nil, func(ctx context.Context) (string, error) { return resolveAzureKeyVault(ctx, az) }},
	}
}

func (s *secretSourceModel) backends() []backendRef {
	return backendRefs(s.OnePassword, s.Bitwarden, s.AWSSecretsManager, s.AWSSSM, s.Vault, s.GCPSecretManager, s.AzureKeyVault)
}

func (f fieldSourceModel) backends() []backendRef {
	return backendRefs(f.OnePassword, f.Bitwarden, f.AWSSecretsManager, f.AWSSSM, f.Vault, f.GCPSecretManager, f.AzureKeyVault)
}

// configured returns the backends that are set, in a fixed order.
func configured(refs []backendRef) []backendRef {
	var out []backendRef
	for _, r := range refs {
		if r.set {
			out = append(out, r)
		}
	}
	return out
}

const backendNames = "onepassword, bitwarden, aws_secretsmanager, aws_ssm, vault, gcp_secret_manager, azure_key_vault"

type onePasswordSourceModel struct {
	SecretReference     types.String `tfsdk:"secret_reference"`
	ServiceAccountToken types.String `tfsdk:"service_account_token"`
}

type bitwardenSourceModel struct {
	SecretID    types.String `tfsdk:"secret_id"`
	AccessToken types.String `tfsdk:"access_token"`
	APIURL      types.String `tfsdk:"api_url"`
	IdentityURL types.String `tfsdk:"identity_url"`
}

func onePasswordAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"secret_reference": schema.StringAttribute{
			Optional:    true,
			Description: "A 1Password secret reference, e.g. \"op://Infra/prod-db-password/password\".",
		},
		"service_account_token": schema.StringAttribute{
			Optional:    true,
			Sensitive:   true,
			Description: "1Password Service Account token. Falls back to the OP_SERVICE_ACCOUNT_TOKEN environment variable.",
		},
	}
}

func bitwardenAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"secret_id": schema.StringAttribute{
			Optional:    true,
			Description: "The Bitwarden Secrets Manager secret UUID.",
		},
		"access_token": schema.StringAttribute{
			Optional:    true,
			Sensitive:   true,
			Description: "Bitwarden Secrets Manager machine account access token. Falls back to the BWS_ACCESS_TOKEN environment variable.",
		},
		"api_url": schema.StringAttribute{
			Optional:    true,
			Description: "Bitwarden API URL, for self-hosted or EU-region servers (passed to bws as BWS_SERVER_URL). Defaults to the US cloud.",
		},
		"identity_url": schema.StringAttribute{
			Optional:    true,
			Description: "Bitwarden identity URL, for self-hosted or EU-region servers (passed to bws as BWS_IDENTITY_URL). Defaults to the US cloud.",
		},
	}
}

// sourceBlock is the shared schema for the "source" block, reused by every
// destination resource. Exactly one backend, or fields, must be set.
func sourceBlock() schema.Block {
	return schema.SingleNestedBlock{
		Description: "Where to read the secret value from. Exactly one of " + backendNames + ", or fields must be set.",
		Blocks: map[string]schema.Block{
			"onepassword": schema.SingleNestedBlock{
				Description: "Resolve the value from 1Password via a secret reference.",
				Attributes:  onePasswordAttributes(),
			},
			"bitwarden": schema.SingleNestedBlock{
				Description: "Resolve the value from Bitwarden Secrets Manager by secret ID.",
				Attributes:  bitwardenAttributes(),
			},
			"aws_secretsmanager": schema.SingleNestedBlock{
				Description: "Resolve the value from AWS Secrets Manager, optionally in another account via assume_role_arn.",
				Attributes:  awsSecretsManagerSourceAttributes(),
			},
			"aws_ssm": schema.SingleNestedBlock{
				Description: "Resolve the value from an AWS Systems Manager Parameter Store parameter.",
				Attributes:  awsSSMSourceAttributes(),
			},
			"vault": schema.SingleNestedBlock{
				Description: "Resolve the value from a HashiCorp Vault KV v2 secret, with token, AppRole or AWS IAM auth.",
				Attributes:  vaultSourceAttributes(),
			},
			"gcp_secret_manager": schema.SingleNestedBlock{
				Description: "Resolve the value from Google Cloud Secret Manager.",
				Attributes:  gcpSecretManagerSourceAttributes(),
			},
			"azure_key_vault": schema.SingleNestedBlock{
				Description: "Resolve the value from Azure Key Vault.",
				Attributes:  azureKeyVaultSourceAttributes(),
			},
		},
		Attributes: map[string]schema.Attribute{
			"fields": schema.MapNestedAttribute{
				Optional: true,
				Description: "Resolve several named values and combine them into one JSON object, e.g. " +
					"{\"username\": ..., \"password\": ...}. Mutually exclusive with the backend blocks above. " +
					"Each entry sets exactly one of " + backendNames + ", literal, or template.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"onepassword": schema.SingleNestedAttribute{
							Optional:   true,
							Attributes: onePasswordAttributes(),
						},
						"bitwarden": schema.SingleNestedAttribute{
							Optional:   true,
							Attributes: bitwardenAttributes(),
						},
						"aws_secretsmanager": schema.SingleNestedAttribute{
							Optional:   true,
							Attributes: awsSecretsManagerSourceAttributes(),
						},
						"aws_ssm": schema.SingleNestedAttribute{
							Optional:   true,
							Attributes: awsSSMSourceAttributes(),
						},
						"vault": schema.SingleNestedAttribute{
							Optional:   true,
							Attributes: vaultSourceAttributes(),
						},
						"gcp_secret_manager": schema.SingleNestedAttribute{
							Optional:   true,
							Attributes: gcpSecretManagerSourceAttributes(),
						},
						"azure_key_vault": schema.SingleNestedAttribute{
							Optional:   true,
							Attributes: azureKeyVaultSourceAttributes(),
						},
						"literal": schema.StringAttribute{
							Optional:    true,
							Description: "A static value used as-is, with no lookup.",
						},
						"template": schema.StringAttribute{
							Optional: true,
							Description: "A string built from other fields already defined in this same fields " +
								"map, using ${name} placeholders, e.g. " +
								"\"username=\\\"${username}\\\" password=\\\"${password}\\\";\". Cannot reference " +
								"another template field.",
						},
					},
				},
			},
		},
	}
}

// resolveSource fetches the current value from whichever backend(s) are
// configured on the source block. Called from Create/Update (to get the
// value to push) and from Read (to detect whether the source has changed
// since the last apply, via hashSource). If fields is set, every named
// field is resolved independently and combined into one JSON object — this
// is how a single AWS/Azure/OCI secret can carry data pulled from several
// places at once (e.g. a username from one 1Password item, a password from
// another, or one from 1Password and one from Bitwarden).
func resolveSource(ctx context.Context, source *secretSourceModel) (string, error) {
	if source == nil {
		return "", fmt.Errorf("a source block is required, with one of %s, or fields", backendNames)
	}
	set := configured(source.backends())
	modes := len(set)
	if len(source.Fields) > 0 {
		modes++
	}
	switch {
	case modes > 1:
		return "", fmt.Errorf("source must set only one of %s, or fields", backendNames)
	case modes == 0:
		return "", fmt.Errorf("source must set one of %s, or fields", backendNames)
	case len(source.Fields) > 0:
		return resolveFields(ctx, source.Fields)
	default:
		return set[0].resolve(ctx)
	}
}

// resolveSourceMap is for destinations that store several keys natively
// (Kubernetes Secret data). With fields, each field becomes its own key.
// Otherwise the single value is returned under defaultKey.
func resolveSourceMap(ctx context.Context, source *secretSourceModel, defaultKey string) (map[string]string, error) {
	if source != nil && len(source.Fields) > 0 && len(configured(source.backends())) == 0 {
		return resolveFieldsMap(ctx, source.Fields)
	}
	value, err := resolveSource(ctx, source)
	if err != nil {
		return nil, err
	}
	return map[string]string{defaultKey: value}, nil
}

// resolveFields resolves every named field and JSON-encodes the results,
// e.g. {"username": "...", "password": "..."}. Resolution happens in two
// passes: onepassword/bitwarden/literal fields first, then template fields,
// so a template can reference any field resolved in the first pass by name.
func resolveFields(ctx context.Context, fields map[string]fieldSourceModel) (string, error) {
	result, err := resolveFieldsMap(ctx, fields)
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(result)
	if err != nil {
		return "", fmt.Errorf("unable to encode fields as JSON: %w", err)
	}
	return string(data), nil
}

func resolveFieldsMap(ctx context.Context, fields map[string]fieldSourceModel) (map[string]string, error) {
	result := make(map[string]string, len(fields))
	var templateNames []string

	for name, f := range fields {
		set := configured(f.backends())
		modes := len(set)
		if !f.Literal.IsNull() {
			modes++
		}
		if !f.Template.IsNull() {
			modes++
		}
		if modes != 1 {
			return nil, fmt.Errorf("field %q must set exactly one of %s, literal, or template", name, backendNames)
		}

		if !f.Template.IsNull() {
			templateNames = append(templateNames, name)
			continue
		}

		value := f.Literal.ValueString()
		if len(set) == 1 {
			var err error
			if value, err = set[0].resolve(ctx); err != nil {
				return nil, fmt.Errorf("field %q: %w", name, err)
			}
		}
		result[name] = value
	}

	// Templates are rendered against a snapshot of only the non-template
	// results computed above, and only merged in afterward — never against
	// `result` directly while this loop runs. Otherwise, since map
	// iteration order is random, a template could sometimes see another
	// already-rendered template's value and sometimes not, depending on
	// iteration order alone.
	templateValues := make(map[string]string, len(templateNames))
	for _, name := range templateNames {
		value, err := renderFieldTemplate(fields[name].Template.ValueString(), result)
		if err != nil {
			return nil, fmt.Errorf("field %q: %w", name, err)
		}
		templateValues[name] = value
	}
	for name, value := range templateValues {
		result[name] = value
	}
	return result, nil
}

var fieldTemplateRefPattern = regexp.MustCompile(`\$\{([A-Za-z0-9_]+)\}`)

// renderFieldTemplate substitutes ${name} placeholders in tmpl with values
// already resolved in the same fields map.
func renderFieldTemplate(tmpl string, resolved map[string]string) (string, error) {
	var missing []string
	rendered := fieldTemplateRefPattern.ReplaceAllStringFunc(tmpl, func(match string) string {
		name := fieldTemplateRefPattern.FindStringSubmatch(match)[1]
		value, ok := resolved[name]
		if !ok {
			missing = append(missing, name)
			return match
		}
		return value
	})
	if len(missing) > 0 {
		return "", fmt.Errorf("references unresolved field(s): %s", strings.Join(missing, ", "))
	}
	return rendered, nil
}

// hashSource resolves the source and returns a hex-encoded sha256 of the
// value, never the value itself, so it's safe to store as a non-sensitive
// Computed attribute that Terraform can diff on to detect source changes.
func hashSource(ctx context.Context, source *secretSourceModel) (string, error) {
	value, err := resolveSource(ctx, source)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:]), nil
}

func resolveOnePassword(ctx context.Context, cfg *onePasswordSourceModel) (string, error) {
	token := cfg.ServiceAccountToken.ValueString()
	if token == "" {
		token = os.Getenv("OP_SERVICE_ACCOUNT_TOKEN")
	}
	if token == "" {
		return "", fmt.Errorf("set source.onepassword.service_account_token or the OP_SERVICE_ACCOUNT_TOKEN environment variable")
	}
	if cfg.SecretReference.ValueString() == "" {
		return "", fmt.Errorf("source.onepassword.secret_reference is required")
	}

	client, err := onepassword.NewClient(
		ctx,
		onepassword.WithServiceAccountToken(token),
		onepassword.WithIntegrationInfo("terraform-provider-secretsync", "dev"),
	)
	if err != nil {
		return "", fmt.Errorf("unable to create 1Password client: %w", err)
	}

	value, err := client.Secrets().Resolve(ctx, cfg.SecretReference.ValueString())
	if err != nil {
		return "", fmt.Errorf("unable to resolve secret_reference %q: %w", cfg.SecretReference.ValueString(), err)
	}
	return value, nil
}

type bwsSecretOutput struct {
	ID    string `json:"id"`
	Key   string `json:"key"`
	Value string `json:"value"`
}

// resolveBitwarden shells out to the official `bws` CLI rather than the Go
// SDK: the SDK links a native core library per OS/arch (cgo), while `bws` is
// a single static binary, which keeps this provider a plain Go build.
func resolveBitwarden(ctx context.Context, cfg *bitwardenSourceModel) (string, error) {
	token := cfg.AccessToken.ValueString()
	if token == "" {
		token = os.Getenv("BWS_ACCESS_TOKEN")
	}
	if token == "" {
		return "", fmt.Errorf("set source.bitwarden.access_token or the BWS_ACCESS_TOKEN environment variable")
	}
	if cfg.SecretID.ValueString() == "" {
		return "", fmt.Errorf("source.bitwarden.secret_id is required")
	}

	cmd := exec.CommandContext(ctx, "bws", "secret", "get", cfg.SecretID.ValueString(), "--output", "json")
	cmd.Env = append(os.Environ(), "BWS_ACCESS_TOKEN="+token)
	if v := cfg.APIURL.ValueString(); v != "" {
		cmd.Env = append(cmd.Env, "BWS_SERVER_URL="+v)
	}
	if v := cfg.IdentityURL.ValueString(); v != "" {
		cmd.Env = append(cmd.Env, "BWS_IDENTITY_URL="+v)
	}

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("bws secret get %s failed: %w\n%s", cfg.SecretID.ValueString(), err, stderr.String())
	}

	var out bwsSecretOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		return "", fmt.Errorf("unable to parse bws output: %w", err)
	}
	return out.Value, nil
}

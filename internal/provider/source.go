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

	onepassword "github.com/1password/onepassword-sdk-go"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// secretSourceModel is embedded as a "source" block on every destination
// resource. Exactly one of OnePassword, Bitwarden, or Fields must be set.
// Fields resolves several named values (each independently from either
// backend) and combines them into one JSON object, for secrets that need
// more than one key (e.g. {"username": ..., "password": ...}).
type secretSourceModel struct {
	OnePassword *onePasswordSourceModel     `tfsdk:"onepassword"`
	Bitwarden   *bitwardenSourceModel       `tfsdk:"bitwarden"`
	Fields      map[string]fieldSourceModel `tfsdk:"fields"`
}

type fieldSourceModel struct {
	OnePassword *onePasswordSourceModel `tfsdk:"onepassword"`
	Bitwarden   *bitwardenSourceModel   `tfsdk:"bitwarden"`
}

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
			Optional: true,
		},
		"identity_url": schema.StringAttribute{
			Optional: true,
		},
	}
}

// sourceBlock is the shared schema for the "source" block, reused by every
// destination resource (secretsync_aws_secret, secretsync_azure_secret,
// secretsync_oci_secret). Exactly one of onepassword, bitwarden, or fields
// must be set.
func sourceBlock() schema.Block {
	return schema.SingleNestedBlock{
		Description: "Where to read the secret value from. Exactly one of onepassword, bitwarden, or fields must be set.",
		Blocks: map[string]schema.Block{
			"onepassword": schema.SingleNestedBlock{
				Description: "Resolve the value from 1Password via a secret reference.",
				Attributes:  onePasswordAttributes(),
			},
			"bitwarden": schema.SingleNestedBlock{
				Description: "Resolve the value from Bitwarden Secrets Manager by secret ID.",
				Attributes:  bitwardenAttributes(),
			},
		},
		Attributes: map[string]schema.Attribute{
			"fields": schema.MapNestedAttribute{
				Optional: true,
				Description: "Resolve several named values, each from its own onepassword or bitwarden, and " +
					"combine them into one JSON object, e.g. {\"username\": ..., \"password\": ...}. Mutually " +
					"exclusive with the onepassword/bitwarden blocks above.",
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
		return "", fmt.Errorf("a source block (onepassword, bitwarden, or fields) is required")
	}

	modes := 0
	if source.OnePassword != nil {
		modes++
	}
	if source.Bitwarden != nil {
		modes++
	}
	if len(source.Fields) > 0 {
		modes++
	}
	if modes > 1 {
		return "", fmt.Errorf("source must set only one of onepassword, bitwarden, or fields")
	}

	switch {
	case source.OnePassword != nil:
		return resolveOnePassword(ctx, source.OnePassword)
	case source.Bitwarden != nil:
		return resolveBitwarden(ctx, source.Bitwarden)
	case len(source.Fields) > 0:
		return resolveFields(ctx, source.Fields)
	default:
		return "", fmt.Errorf("source must set one of onepassword, bitwarden, or fields")
	}
}

// resolveFields resolves every named field independently and JSON-encodes
// the results, e.g. {"username": "...", "password": "..."}.
func resolveFields(ctx context.Context, fields map[string]fieldSourceModel) (string, error) {
	result := make(map[string]string, len(fields))
	for name, f := range fields {
		var value string
		var err error
		switch {
		case f.OnePassword != nil && f.Bitwarden != nil:
			return "", fmt.Errorf("field %q must set only one of onepassword or bitwarden", name)
		case f.OnePassword != nil:
			value, err = resolveOnePassword(ctx, f.OnePassword)
		case f.Bitwarden != nil:
			value, err = resolveBitwarden(ctx, f.Bitwarden)
		default:
			return "", fmt.Errorf("field %q must set one of onepassword or bitwarden", name)
		}
		if err != nil {
			return "", fmt.Errorf("field %q: %w", name, err)
		}
		result[name] = value
	}

	data, err := json.Marshal(result)
	if err != nil {
		return "", fmt.Errorf("unable to encode fields as JSON: %w", err)
	}
	return string(data), nil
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

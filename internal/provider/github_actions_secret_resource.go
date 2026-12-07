package provider

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	tftypes "github.com/hashicorp/terraform-plugin-framework/types"
	"golang.org/x/crypto/nacl/box"
)

var _ resource.Resource = &GitHubActionsSecretResource{}

func NewGitHubActionsSecretResource() resource.Resource { return &GitHubActionsSecretResource{} }

// GitHubActionsSecretResource writes the source value to a GitHub Actions
// repository or environment secret. GitHub requires the value to be
// encrypted with the repository's public key (a libsodium sealed box)
// before it is sent.
type GitHubActionsSecretResource struct{}

type gitHubActionsSecretModel struct {
	ID              tftypes.String     `tfsdk:"id"`
	Owner           tftypes.String     `tfsdk:"owner"`
	Repository      tftypes.String     `tfsdk:"repository"`
	Environment     tftypes.String     `tfsdk:"environment"`
	SecretName      tftypes.String     `tfsdk:"secret_name"`
	Token           tftypes.String     `tfsdk:"token"`
	APIURL          tftypes.String     `tfsdk:"api_url"`
	SourceValueHash tftypes.String     `tfsdk:"source_value_hash"`
	Source          *secretSourceModel `tfsdk:"source"`
}

func (m *gitHubActionsSecretModel) source() *secretSourceModel { return m.Source }
func (m *gitHubActionsSecretModel) setHash(h string)           { m.SourceValueHash = tftypes.StringValue(h) }

func (r *GitHubActionsSecretResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_github_actions_secret"
}

func (r *GitHubActionsSecretResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = rschema.Schema{
		Description: "Pushes a secret into a GitHub Actions repository or environment secret. " +
			"Push-only: GitHub never returns secret values, so changes made in GitHub are not detected.",
		Attributes: map[string]rschema.Attribute{
			"id":          idAttribute("<owner>/<repository>[/<environment>]/<secret_name>."),
			"owner":       replaceString("Repository owner (user or organization). Changing it replaces the secret.", true),
			"repository":  replaceString("Repository name. Changing it replaces the secret.", true),
			"environment": replaceString("Deployment environment. If set, writes an environment secret instead of a repository secret.", false),
			"secret_name": replaceString("Secret name, e.g. AWS_ROLE_ARN. Changing it replaces the secret.", true),
			"token": rschema.StringAttribute{
				Optional:    true,
				Sensitive:   true,
				Description: "GitHub token with Secrets write access to the repository. Falls back to GITHUB_TOKEN.",
			},
			"api_url": rschema.StringAttribute{
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString("https://api.github.com"),
				Description: "GitHub API URL. Set it for GitHub Enterprise Server, e.g. https://github.example.com/api/v3.",
			},
			"source_value_hash": sourceHashAttribute(),
		},
		Blocks: map[string]rschema.Block{"source": sourceBlock()},
	}
}

func (m *gitHubActionsSecretModel) basePath() string {
	p := fmt.Sprintf("repos/%s/%s", url.PathEscape(m.Owner.ValueString()), url.PathEscape(m.Repository.ValueString()))
	if env := m.Environment.ValueString(); env != "" {
		p += "/environments/" + url.PathEscape(env)
	}
	return p + "/secrets"
}

func (m *gitHubActionsSecretModel) id() string {
	parts := []string{m.Owner.ValueString(), m.Repository.ValueString()}
	if env := m.Environment.ValueString(); env != "" {
		parts = append(parts, env)
	}
	return strings.Join(append(parts, m.SecretName.ValueString()), "/")
}

func githubDo(ctx context.Context, m *gitHubActionsSecretModel, method, path string, body, out any) (int, error) {
	token := orEnv(m.Token.ValueString(), "GITHUB_TOKEN")
	if token == "" {
		return 0, fmt.Errorf("set token or the GITHUB_TOKEN environment variable")
	}
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		reader = bytes.NewReader(b)
	}
	base := strings.TrimRight(orDefault(m.APIURL.ValueString(), "https://api.github.com"), "/")
	req, err := http.NewRequestWithContext(ctx, method, base+"/"+path, reader)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	resp, err := httpClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return resp.StatusCode, fmt.Errorf("GitHub %s /%s: %s: %s", method, path, resp.Status, strings.TrimSpace(string(data)))
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return resp.StatusCode, fmt.Errorf("unable to parse GitHub response: %w", err)
		}
	}
	return resp.StatusCode, nil
}

// sealForGitHub encrypts value with the repository public key (base64, 32
// bytes) as a libsodium sealed box, which is what the GitHub API expects.
func sealForGitHub(publicKeyB64, value string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(publicKeyB64)
	if err != nil || len(raw) != 32 {
		return "", fmt.Errorf("invalid GitHub public key")
	}
	var pk [32]byte
	copy(pk[:], raw)
	sealed, err := box.SealAnonymous(nil, []byte(value), &pk, rand.Reader)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(sealed), nil
}

func (r *GitHubActionsSecretResource) push(ctx context.Context, m *gitHubActionsSecretModel, value string, _ bool) error {
	var key struct {
		KeyID string `json:"key_id"`
		Key   string `json:"key"`
	}
	if _, err := githubDo(ctx, m, http.MethodGet, m.basePath()+"/public-key", nil, &key); err != nil {
		return err
	}
	encrypted, err := sealForGitHub(key.Key, value)
	if err != nil {
		return err
	}
	body := map[string]string{"encrypted_value": encrypted, "key_id": key.KeyID}
	if _, err := githubDo(ctx, m, http.MethodPut, m.basePath()+"/"+url.PathEscape(m.SecretName.ValueString()), body, nil); err != nil {
		return err
	}
	m.ID = tftypes.StringValue(m.id())
	return nil
}

func (r *GitHubActionsSecretResource) remove(ctx context.Context, m *gitHubActionsSecretModel) error {
	status, err := githubDo(ctx, m, http.MethodDelete, m.basePath()+"/"+url.PathEscape(m.SecretName.ValueString()), nil, nil)
	if status == http.StatusNotFound {
		return nil
	}
	return err
}

func (r *GitHubActionsSecretResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	syncCreate[gitHubActionsSecretModel](ctx, r, req, resp, "GitHub Actions secret")
}

func (r *GitHubActionsSecretResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	syncRead[gitHubActionsSecretModel](ctx, req, resp)
}

func (r *GitHubActionsSecretResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	syncUpdate[gitHubActionsSecretModel](ctx, r, req, resp, "GitHub Actions secret")
}

func (r *GitHubActionsSecretResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	syncDelete[gitHubActionsSecretModel](ctx, r, req, resp, "GitHub Actions secret")
}

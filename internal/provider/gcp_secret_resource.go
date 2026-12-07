package provider

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	tftypes "github.com/hashicorp/terraform-plugin-framework/types"
)

var _ resource.Resource = &GCPSecretResource{}

func NewGCPSecretResource() resource.Resource { return &GCPSecretResource{} }

// GCPSecretResource writes the source value as a new version of a Google
// Cloud Secret Manager secret, creating the secret on first apply.
type GCPSecretResource struct{}

type gcpSecretModel struct {
	ID                      tftypes.String     `tfsdk:"id"`
	Project                 tftypes.String     `tfsdk:"project"`
	SecretID                tftypes.String     `tfsdk:"secret_id"`
	Locations               tftypes.List       `tfsdk:"locations"`
	Labels                  tftypes.Map        `tfsdk:"labels"`
	DisablePreviousVersions tftypes.Bool       `tfsdk:"disable_previous_versions"`
	Credentials             tftypes.String     `tfsdk:"credentials"`
	Version                 tftypes.String     `tfsdk:"version"`
	SourceValueHash         tftypes.String     `tfsdk:"source_value_hash"`
	Source                  *secretSourceModel `tfsdk:"source"`
}

func (m *gcpSecretModel) source() *secretSourceModel { return m.Source }
func (m *gcpSecretModel) setHash(h string)           { m.SourceValueHash = tftypes.StringValue(h) }

func (r *GCPSecretResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_gcp_secret"
}

func (r *GCPSecretResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = rschema.Schema{
		Description: "Pushes a secret into Google Cloud Secret Manager. Each change adds a new secret version. " +
			"Push-only: does not detect changes made directly in GCP.",
		Attributes: map[string]rschema.Attribute{
			"id":        idAttribute("Full secret name: projects/<project>/secrets/<secret_id>."),
			"project":   replaceString("GCP project ID. Changing it replaces the secret.", true),
			"secret_id": replaceString("Secret ID. Changing it replaces the secret.", true),
			"locations": rschema.ListAttribute{
				Optional:      true,
				ElementType:   tftypes.StringType,
				Description:   "Regions for user-managed replication, e.g. [\"europe-west2\"]. If unset, Google replicates automatically. Changing it replaces the secret.",
				PlanModifiers: []planmodifier.List{listplanmodifier.RequiresReplace()},
			},
			"labels": rschema.MapAttribute{Optional: true, ElementType: tftypes.StringType, Description: "Labels to set on the secret. Keys and values must follow GCP label rules (lowercase letters, digits, - and _)."},
			"disable_previous_versions": rschema.BoolAttribute{
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(true),
				Description: "After adding a new version, disable every other enabled version, so only one stays enabled " +
					"(and billed). This includes versions that existed before Terraform adopted the secret. " +
					"Disabled versions can be re-enabled. Defaults to true.",
			},
			"credentials": rschema.StringAttribute{
				Optional:    true,
				Sensitive:   true,
				Description: "Service account key JSON. Falls back to Application Default Credentials.",
			},
			"version": rschema.StringAttribute{
				Computed:    true,
				Description: "Full name of the secret version written by the last push.",
			},
			"source_value_hash": sourceHashAttribute(),
		},
		Blocks: map[string]rschema.Block{"source": sourceBlock()},
	}
}

func (m *gcpSecretModel) secretName() string {
	return fmt.Sprintf("projects/%s/secrets/%s", url.PathEscape(m.Project.ValueString()), url.PathEscape(m.SecretID.ValueString()))
}

func (r *GCPSecretResource) push(ctx context.Context, m, prior *gcpSecretModel, value string) error {
	isCreate := prior == nil
	client, err := gcpClient(ctx, m.Credentials.ValueString())
	if err != nil {
		return err
	}
	name := m.secretName()
	labels := stringMap(ctx, m.Labels)

	if isCreate {
		var locations []string
		if !m.Locations.IsNull() && !m.Locations.IsUnknown() {
			_ = m.Locations.ElementsAs(ctx, &locations, false)
		}
		replication := map[string]any{"automatic": map[string]any{}}
		if len(locations) > 0 {
			replicas := make([]map[string]string, 0, len(locations))
			for _, l := range locations {
				replicas = append(replicas, map[string]string{"location": l})
			}
			replication = map[string]any{"userManaged": map[string]any{"replicas": replicas}}
		}
		path := fmt.Sprintf("projects/%s/secrets?secretId=%s", url.PathEscape(m.Project.ValueString()), url.QueryEscape(m.SecretID.ValueString()))
		err := gcpDo(ctx, client, http.MethodPost, path, map[string]any{"replication": replication, "labels": labels}, nil)
		if err != nil && !isGCPStatus(err, http.StatusConflict) {
			return err
		}
		// 409: the secret already exists. Adopt it and add a version.
	}
	if !isCreate || len(labels) > 0 {
		if err := gcpDo(ctx, client, http.MethodPatch, name+"?updateMask=labels", map[string]any{"labels": labels}, nil); err != nil {
			return err
		}
	}

	var added struct {
		Name string `json:"name"`
	}
	payload := map[string]any{"payload": map[string]string{"data": base64.StdEncoding.EncodeToString([]byte(value))}}
	if err := gcpDo(ctx, client, http.MethodPost, name+":addVersion", payload, &added); err != nil {
		return err
	}

	if m.DisablePreviousVersions.ValueBool() {
		if err := disableOtherVersions(ctx, client, name, added.Name); err != nil {
			return fmt.Errorf("new version %s added, but %w", added.Name, err)
		}
	}

	m.ID = tftypes.StringValue(name)
	m.Version = tftypes.StringValue(added.Name)
	return nil
}

// disableOtherVersions disables every enabled version except keep. Listing
// rather than tracking the last version also covers versions that existed
// before the secret was adopted, or were added outside Terraform.
func disableOtherVersions(ctx context.Context, client *http.Client, secret, keep string) error {
	pageToken := ""
	for {
		var page struct {
			Versions []struct {
				Name string `json:"name"`
			} `json:"versions"`
			NextPageToken string `json:"nextPageToken"`
		}
		path := secret + "/versions?filter=" + url.QueryEscape("state:ENABLED") + "&pageSize=100"
		if pageToken != "" {
			path += "&pageToken=" + url.QueryEscape(pageToken)
		}
		if err := gcpDo(ctx, client, http.MethodGet, path, nil, &page); err != nil {
			return fmt.Errorf("listing versions failed: %w", err)
		}
		for _, v := range page.Versions {
			if v.Name == keep {
				continue
			}
			if err := gcpDo(ctx, client, http.MethodPost, v.Name+":disable", map[string]any{}, nil); err != nil && !isGCPStatus(err, http.StatusNotFound) {
				return fmt.Errorf("disabling %s failed: %w", v.Name, err)
			}
		}
		if page.NextPageToken == "" {
			return nil
		}
		pageToken = page.NextPageToken
	}
}

func (r *GCPSecretResource) remove(ctx context.Context, m *gcpSecretModel) error {
	client, err := gcpClient(ctx, m.Credentials.ValueString())
	if err != nil {
		return err
	}
	err = gcpDo(ctx, client, http.MethodDelete, m.secretName(), nil, nil)
	if isGCPStatus(err, http.StatusNotFound) {
		return nil
	}
	return err
}

func (r *GCPSecretResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	syncUpdate[gcpSecretModel](ctx, r, req, resp, "GCP secret")
}

func (r *GCPSecretResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	syncCreate[gcpSecretModel](ctx, r, req, resp, "GCP secret")
}

func (r *GCPSecretResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	syncRead[gcpSecretModel](ctx, req, resp)
}

func (r *GCPSecretResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	syncDelete[gcpSecretModel](ctx, r, req, resp, "GCP secret")
}

package provider

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	tftypes "github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"golang.org/x/crypto/nacl/box"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
)

// The framework validates every schema (defaults need Computed, etc.) when
// the provider schema is requested, so this catches schema mistakes in all
// resources at once.
func TestProviderSchemaIsValid(t *testing.T) {
	server, err := providerserver.NewProtocol6WithError(New("test")())()
	if err != nil {
		t.Fatal(err)
	}
	resp, err := server.GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range resp.Diagnostics {
		t.Errorf("schema diagnostic: %s: %s", d.Summary, d.Detail)
	}
	for _, name := range []string{
		"secretsync_aws_secret", "secretsync_aws_ssm_parameter", "secretsync_azure_secret", "secretsync_gcp_secret",
		"secretsync_oci_secret", "secretsync_kubernetes_secret", "secretsync_github_actions_secret",
	} {
		if _, ok := resp.ResourceSchemas[name]; !ok {
			t.Errorf("resource %s not registered", name)
		}
	}
}

// ---------------------------------------------------------------- GitHub

func TestGitHubActionsSecretPush(t *testing.T) {
	pub, priv, err := box.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var stored map[string]string
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		if r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/public-key"):
			_ = json.NewEncoder(w).Encode(map[string]string{"key_id": "k1", "key": base64.StdEncoding.EncodeToString(pub[:])})
		case r.Method == http.MethodPut:
			_ = json.NewDecoder(r.Body).Decode(&stored)
			w.WriteHeader(http.StatusCreated)
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	m := &gitHubActionsSecretModel{
		Owner: tftypes.StringValue("geek0ps"), Repository: tftypes.StringValue("app"),
		Environment: tftypes.StringValue("prod"), SecretName: tftypes.StringValue("DB_PASSWORD"),
		Token: tftypes.StringValue("tok"), APIURL: tftypes.StringValue(srv.URL),
	}
	r := &GitHubActionsSecretResource{}
	if err := r.push(context.Background(), m, nil, "s3cret"); err != nil {
		t.Fatal(err)
	}
	if paths[1] != "PUT /repos/geek0ps/app/environments/prod/secrets/DB_PASSWORD" {
		t.Fatalf("paths = %v", paths)
	}
	if stored["key_id"] != "k1" {
		t.Fatalf("key_id = %q", stored["key_id"])
	}
	sealed, _ := base64.StdEncoding.DecodeString(stored["encrypted_value"])
	plain, ok := box.OpenAnonymous(nil, sealed, pub, priv)
	if !ok || string(plain) != "s3cret" {
		t.Fatalf("GitHub could not decrypt the value: %q %v", plain, ok)
	}
	if m.ID.ValueString() != "geek0ps/app/prod/DB_PASSWORD" {
		t.Fatalf("id = %q", m.ID.ValueString())
	}
	if err := r.remove(context.Background(), m); err != nil {
		t.Fatalf("delete of a missing secret should succeed: %v", err)
	}
}

// ---------------------------------------------------------------- GCP

func TestGCPSecretPush(t *testing.T) {
	var calls []string
	var added []string
	withFakeGCP(t, func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/projects/p1/secrets":
			w.WriteHeader(http.StatusConflict) // already exists: should be adopted
		case strings.HasSuffix(r.URL.Path, ":addVersion"):
			var body struct {
				Payload struct{ Data string } `json:"payload"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			raw, _ := base64.StdEncoding.DecodeString(body.Payload.Data)
			added = append(added, string(raw))
			_, _ = w.Write([]byte(`{"name":"projects/p1/secrets/db/versions/` + string(rune('0'+len(added))) + `"}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/versions"):
			if r.URL.Query().Get("filter") != "state:ENABLED" {
				t.Errorf("versions listed without the ENABLED filter: %s", r.URL.RawQuery)
			}
			// Page 1: a version from before adoption plus the latest one.
			// Page 2: the version written by the previous push.
			if r.URL.Query().Get("pageToken") == "" {
				latest := `projects/p1/secrets/db/versions/` + string(rune('0'+len(added)))
				_, _ = w.Write([]byte(`{"versions":[{"name":"projects/p1/secrets/db/versions/0"},{"name":"` + latest + `"}],"nextPageToken":"p2"}`))
			} else {
				_, _ = w.Write([]byte(`{"versions":[{"name":"projects/p1/secrets/db/versions/1"}]}`))
			}
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNotFound)
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	})

	m := &gcpSecretModel{
		Project: tftypes.StringValue("p1"), SecretID: tftypes.StringValue("db"),
		Locations: tftypes.ListNull(tftypes.StringType), Labels: tftypes.MapNull(tftypes.StringType),
		DisablePreviousVersions: tftypes.BoolValue(true), Version: tftypes.StringNull(),
	}
	r := &GCPSecretResource{}
	if err := r.push(context.Background(), m, nil, "v1"); err != nil {
		t.Fatal(err)
	}
	if m.Version.ValueString() != "projects/p1/secrets/db/versions/1" {
		t.Fatalf("version = %q", m.Version.ValueString())
	}
	calls = nil
	if err := r.push(context.Background(), m, m, "v2"); err != nil {
		t.Fatal(err)
	}
	if added[1] != "v2" {
		t.Fatalf("added = %v", added)
	}
	var disabled []string
	for _, c := range calls {
		if strings.HasSuffix(c, ":disable") {
			disabled = append(disabled, c)
		}
	}
	// Both the pre-adoption version and the previous one are disabled, across
	// pages; the new version 2 is kept.
	want := []string{
		"POST /v1/projects/p1/secrets/db/versions/0:disable",
		"POST /v1/projects/p1/secrets/db/versions/1:disable",
	}
	if strings.Join(disabled, ",") != strings.Join(want, ",") {
		t.Fatalf("disabled = %v, want %v", disabled, want)
	}
	if err := r.remove(context.Background(), m); err != nil {
		t.Fatalf("delete of a missing secret should succeed: %v", err)
	}
}

// ---------------------------------------------------------------- Kubernetes

func TestKubernetesSecretPush(t *testing.T) {
	client := fake.NewSimpleClientset()
	old := kubeClient
	kubeClient = func(string, string) (kubernetes.Interface, error) { return client, nil }
	defer func() { kubeClient = old }()

	ctx := context.Background()
	r := &KubernetesSecretResource{}
	m := &kubernetesSecretModel{
		Namespace: tftypes.StringValue("apps"), Name: tftypes.StringValue("db"), Type: tftypes.StringValue("Opaque"),
		Key: tftypes.StringValue("value"), Labels: tftypes.MapNull(tftypes.StringType), Annotations: tftypes.MapNull(tftypes.StringType),
		Source: &secretSourceModel{Fields: map[string]fieldSourceModel{
			"username": {Literal: tftypes.StringValue("app"), Template: tftypes.StringNull()},
			"password": {Literal: tftypes.StringValue("s3cret"), Template: tftypes.StringNull()},
		}},
	}
	value, err := resolveSource(ctx, m.Source)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.push(ctx, m, nil, value); err != nil {
		t.Fatal(err)
	}
	s, err := client.CoreV1().Secrets("apps").Get(ctx, "db", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if string(s.Data["username"]) != "app" || string(s.Data["password"]) != "s3cret" || len(s.Data) != 2 {
		t.Fatalf("fields should become separate keys: %v", s.Data)
	}
	if s.Labels[managedByLabel] != "terraform-secret-sync" {
		t.Fatalf("labels = %v", s.Labels)
	}

	// A single-value source replaces the data with one key.
	m.Source = &secretSourceModel{Fields: nil}
	if err := r.push(ctx, m, m, "token-value"); err != nil {
		t.Fatal(err)
	}
	s, _ = client.CoreV1().Secrets("apps").Get(ctx, "db", metav1.GetOptions{})
	if len(s.Data) != 1 || string(s.Data["value"]) != "token-value" {
		t.Fatalf("data = %v", s.Data)
	}

	if err := r.remove(ctx, m); err != nil {
		t.Fatal(err)
	}
	if err := r.remove(ctx, m); err != nil {
		t.Fatalf("deleting a missing Secret should succeed: %v", err)
	}
}

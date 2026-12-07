package provider

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	tftypes "github.com/hashicorp/terraform-plugin-framework/types"
)

func TestExtractJSONKey(t *testing.T) {
	cases := []struct {
		value, key, want string
		wantErr          bool
	}{
		{"plain", "", "plain", false},
		{`{"username":"app","password":"s3cret"}`, "password", "s3cret", false},
		{`{"port":5432}`, "port", "5432", false},
		{`{"nested":{"a":1}}`, "nested", `{"a":1}`, false},
		{`{"username":"app"}`, "password", "", true},
		{"not json", "password", "", true},
	}
	for _, c := range cases {
		got, err := extractJSONKey(c.value, c.key)
		if (err != nil) != c.wantErr || got != c.want {
			t.Errorf("extractJSONKey(%q, %q) = %q, %v", c.value, c.key, got, err)
		}
	}
}

// fakeVault serves KV v2 reads for secret/data/prod/db and an AppRole login.
func fakeVault(t *testing.T) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/auth/approle/login":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["role_id"] != "role" || body["secret_id"] != "sid" {
				http.Error(w, `{"errors":["invalid role or secret ID"]}`, http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"auth":{"client_token":"approle-token"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/secret/data/prod/db":
			tok := r.Header.Get("X-Vault-Token")
			if tok != "root" && tok != "approle-token" {
				http.Error(w, `{"errors":["permission denied"]}`, http.StatusForbidden)
				return
			}
			if r.Header.Get("X-Vault-Namespace") != "team-a" {
				http.Error(w, `{"errors":["wrong namespace"]}`, http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(`{"data":{"data":{"username":"app","password":"s3cret","port":5432},"metadata":{"version":3}}}`))
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestResolveVault(t *testing.T) {
	srv := fakeVault(t)
	defer srv.Close()
	base := func() *vaultSourceModel {
		return &vaultSourceModel{
			Address: tftypes.StringValue(srv.URL), Namespace: tftypes.StringValue("team-a"),
			Path: tftypes.StringValue("prod/db"), Token: tftypes.StringValue("root"),
		}
	}
	ctx := context.Background()

	cfg := base()
	cfg.Key = tftypes.StringValue("password")
	if got, err := resolveVault(ctx, cfg); err != nil || got != "s3cret" {
		t.Fatalf("key read = %q, %v", got, err)
	}

	whole, err := resolveVault(ctx, base())
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(whole), &m); err != nil || m["username"] != "app" || m["port"] != float64(5432) {
		t.Fatalf("whole data = %q, %v", whole, err)
	}

	cfg = base()
	cfg.Token = tftypes.StringNull()
	cfg.AppRoleRoleID = tftypes.StringValue("role")
	cfg.AppRoleSecretID = tftypes.StringValue("sid")
	cfg.Key = tftypes.StringValue("username")
	if got, err := resolveVault(ctx, cfg); err != nil || got != "app" {
		t.Fatalf("approle read = %q, %v", got, err)
	}

	cfg = base()
	cfg.Key = tftypes.StringValue("missing")
	if _, err := resolveVault(ctx, cfg); err == nil || !strings.Contains(err.Error(), "no key") {
		t.Fatalf("missing key error = %v", err)
	}

	cfg = base()
	cfg.Token = tftypes.StringValue("wrong")
	if _, err := resolveVault(ctx, cfg); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("bad token error = %v", err)
	}
}

// withFakeGCP points the GCP helpers at handler for the duration of a test.
func withFakeGCP(t *testing.T, handler http.HandlerFunc) {
	srv := httptest.NewServer(handler)
	oldURL, oldClient := gcpBaseURL, gcpHTTPClient
	gcpBaseURL = srv.URL + "/v1/"
	gcpHTTPClient = func(context.Context, string) (*http.Client, error) { return srv.Client(), nil }
	t.Cleanup(func() { srv.Close(); gcpBaseURL, gcpHTTPClient = oldURL, oldClient })
}

func TestResolveGCPSecretManager(t *testing.T) {
	withFakeGCP(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/projects/p1/secrets/db/versions/latest:access" {
			http.NotFound(w, r)
			return
		}
		data := base64.StdEncoding.EncodeToString([]byte(`{"password":"gcp-pass"}`))
		_, _ = w.Write([]byte(`{"payload":{"data":"` + data + `"}}`))
	})
	cfg := &gcpSecretManagerSourceModel{
		Project: tftypes.StringValue("p1"), Secret: tftypes.StringValue("db"), JSONKey: tftypes.StringValue("password"),
	}
	if got, err := resolveGCPSecretManager(context.Background(), cfg); err != nil || got != "gcp-pass" {
		t.Fatalf("got %q, %v", got, err)
	}
	cfg.Secret = tftypes.StringValue("missing")
	if _, err := resolveGCPSecretManager(context.Background(), cfg); err == nil {
		t.Fatal("expected an error for a missing secret")
	}
}

func TestSourceRejectsTwoBackends(t *testing.T) {
	src := &secretSourceModel{
		Vault:            &vaultSourceModel{},
		GCPSecretManager: &gcpSecretManagerSourceModel{},
	}
	if _, err := resolveSource(context.Background(), src); err == nil || !strings.Contains(err.Error(), "only one") {
		t.Fatalf("err = %v", err)
	}
	field := map[string]fieldSourceModel{"x": {AWSSSM: &awsSSMSourceModel{}, Literal: tftypes.StringValue("a")}}
	if _, err := resolveFieldsMap(context.Background(), field); err == nil || !strings.Contains(err.Error(), "exactly one") {
		t.Fatalf("field err = %v", err)
	}
}

func TestFieldsMixNewBackends(t *testing.T) {
	srv := fakeVault(t)
	defer srv.Close()
	fields := map[string]fieldSourceModel{
		"user": {Vault: &vaultSourceModel{
			Address: tftypes.StringValue(srv.URL), Namespace: tftypes.StringValue("team-a"),
			Path: tftypes.StringValue("prod/db"), Key: tftypes.StringValue("username"), Token: tftypes.StringValue("root"),
		}, Literal: tftypes.StringNull(), Template: tftypes.StringNull()},
		"host": {Literal: tftypes.StringValue("db.internal"), Template: tftypes.StringNull()},
		"dsn":  {Literal: tftypes.StringNull(), Template: tftypes.StringValue("postgres://${user}@${host}")},
	}
	got, err := resolveFieldsMap(context.Background(), fields)
	if err != nil {
		t.Fatal(err)
	}
	if got["dsn"] != "postgres://app@db.internal" {
		t.Fatalf("dsn = %q", got["dsn"])
	}
}

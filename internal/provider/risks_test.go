package provider

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	tftypes "github.com/hashicorp/terraform-plugin-framework/types"
)

// fakeAWSCreds points the AWS SDK at static fake credentials and, if url is
// set, at a fake endpoint, so no real account or profile is used.
func fakeAWSCreds(t *testing.T, url string) {
	t.Setenv("AWS_ACCESS_KEY_ID", "AKIAFAKE")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "fake")
	t.Setenv("AWS_SESSION_TOKEN", "")
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_CONFIG_FILE", "/nonexistent")
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", "/nonexistent")
	if url != "" {
		t.Setenv("AWS_ENDPOINT_URL", url)
	}
}

func literalSource(v string) *secretSourceModel {
	return &secretSourceModel{Fields: map[string]fieldSourceModel{
		"v": {Literal: tftypes.StringValue(v), Template: tftypes.StringNull()},
	}}
}

func tagMap(kv ...string) tftypes.Map {
	m := map[string]string{}
	for i := 0; i < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	v, _ := tftypes.MapValueFrom(context.Background(), tftypes.StringType, m)
	return v
}

func TestRemovedKeys(t *testing.T) {
	got := removedKeys(map[string]string{"a": "1", "c": "3", "b": "2"}, map[string]string{"a": "9"})
	if strings.Join(got, ",") != "b,c" {
		t.Fatalf("removedKeys = %v", got)
	}
	if len(removedKeys(nil, map[string]string{"a": "1"})) != 0 {
		t.Fatal("nothing removed from an empty map")
	}
}

// On update, tags dropped from the configuration are removed, kept ones are
// set, and a tagging failure is reported instead of being ignored.
func TestAWSSecretUpdateTags(t *testing.T) {
	var calls []string
	var untagged []string
	failTagging := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		op := strings.TrimPrefix(r.Header.Get("X-Amz-Target"), "secretsmanager.")
		calls = append(calls, op)
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		switch op {
		case "UpdateSecret":
			_, _ = w.Write([]byte(`{"ARN":"arn:aws:secretsmanager:us-east-1:123456789012:secret:prod/db-AbCdEf","Name":"prod/db"}`))
		case "TagResource":
			if failTagging {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"__type":"AccessDeniedException","message":"not allowed"}`))
				return
			}
			_, _ = w.Write([]byte(`{}`))
		case "UntagResource":
			for _, k := range body["TagKeys"].([]any) {
				untagged = append(untagged, k.(string))
			}
			_, _ = w.Write([]byte(`{}`))
		default:
			t.Errorf("unexpected call %s", op)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()
	fakeAWSCreds(t, srv.URL)

	r := &AWSSecretResource{}
	prior := &awsSecretModel{Tags: tagMap("team", "a", "old", "x")}
	m := &awsSecretModel{
		Name: tftypes.StringValue("prod/db"), Region: tftypes.StringValue("us-east-1"),
		Tags: tagMap("team", "b"), Source: literalSource("v"),
	}
	if err := r.push(context.Background(), m, prior); err != nil {
		t.Fatal(err)
	}
	if strings.Join(calls, ",") != "UpdateSecret,TagResource,UntagResource" {
		t.Fatalf("calls = %v", calls)
	}
	if strings.Join(untagged, ",") != "old" {
		t.Fatalf("untagged = %v, want [old]", untagged)
	}

	failTagging = true
	if err := r.push(context.Background(), m, prior); err == nil || !strings.Contains(err.Error(), "setting tags failed") {
		t.Fatalf("tagging failure should be reported, got %v", err)
	}
}

// A source that can't be read during Read warns and keeps the old hash.
func TestRefreshSourceHashWarnsOnFailure(t *testing.T) {
	var diags diag.Diagnostics
	broken := &secretSourceModel{Fields: map[string]fieldSourceModel{
		"url": {Literal: tftypes.StringNull(), Template: tftypes.StringValue("${missing}")},
	}}
	if _, ok := refreshSourceHash(context.Background(), broken, &diags); ok {
		t.Fatal("expected failure")
	}
	if diags.HasError() || diags.WarningsCount() != 1 {
		t.Fatalf("want one warning and no error, got %v", diags)
	}

	diags = nil
	hash, ok := refreshSourceHash(context.Background(), literalSource("v"), &diags)
	if !ok || hash == "" || len(diags) != 0 {
		t.Fatalf("hash=%q ok=%v diags=%v", hash, ok, diags)
	}
}

func TestVaultAWSLoginRegion(t *testing.T) {
	fakeAWSCreds(t, "")
	for _, c := range []struct{ region, url, scope string }{
		{"", "https://sts.amazonaws.com/", "/us-east-1/sts/"},
		{"eu-west-2", "https://sts.eu-west-2.amazonaws.com/", "/eu-west-2/sts/"},
		{"cn-north-1", "https://sts.cn-north-1.amazonaws.com.cn/", "/cn-north-1/sts/"},
	} {
		login, err := vaultAWSLoginData(context.Background(), "terraform", "vault.example.com", c.region)
		if err != nil {
			t.Fatal(err)
		}
		url, _ := base64.StdEncoding.DecodeString(login["iam_request_url"])
		if string(url) != c.url {
			t.Errorf("region %q: url = %s, want %s", c.region, url, c.url)
		}
		raw, _ := base64.StdEncoding.DecodeString(login["iam_request_headers"])
		var headers map[string][]string
		_ = json.Unmarshal(raw, &headers)
		auth := strings.Join(headers["Authorization"], "")
		if !strings.Contains(auth, c.scope) {
			t.Errorf("region %q: signature scope missing %s: %s", c.region, c.scope, auth)
		}
		if strings.Join(headers["X-Vault-Aws-Iam-Server-Id"], "") != "vault.example.com" {
			t.Errorf("server ID header missing: %v", headers)
		}
	}
}

func TestSSMParameterUpdateRemovesTags(t *testing.T) {
	var calls, removed []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		op := strings.TrimPrefix(r.Header.Get("X-Amz-Target"), "AmazonSSM.")
		if op == "" { // STS GetCallerIdentity, used only for the ARN
			w.WriteHeader(http.StatusForbidden)
			return
		}
		calls = append(calls, op)
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		switch op {
		case "PutParameter":
			if body["Overwrite"] != true || body["Tags"] != nil {
				t.Errorf("update must overwrite without tags: %v", body)
			}
			_, _ = w.Write([]byte(`{"Version":2}`))
		case "RemoveTagsFromResource":
			for _, k := range body["TagKeys"].([]any) {
				removed = append(removed, k.(string))
			}
			_, _ = w.Write([]byte(`{}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer srv.Close()
	fakeAWSCreds(t, srv.URL)

	r := &AWSSSMParameterResource{}
	m := &awsSSMParameterModel{
		Name: tftypes.StringValue("/prod/db/password"), Region: tftypes.StringValue("eu-west-2"),
		Tier: tftypes.StringValue("Standard"), Tags: tagMap("team", "b"), Source: literalSource("v"),
	}
	prior := &awsSSMParameterModel{Tags: tagMap("team", "a", "old", "x")}
	if err := r.push(context.Background(), m, prior, "v"); err != nil {
		t.Fatal(err)
	}
	if strings.Join(calls, ",") != "PutParameter,AddTagsToResource,RemoveTagsFromResource" {
		t.Fatalf("calls = %v", calls)
	}
	if strings.Join(removed, ",") != "old" || m.Version.ValueInt64() != 2 {
		t.Fatalf("removed = %v, version = %d", removed, m.Version.ValueInt64())
	}
}

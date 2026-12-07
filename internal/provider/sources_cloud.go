package provider

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azsecrets"
	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// Sources that live in another cloud or secret store. Each one can be used
// on its own in a source block, or as one entry of a fields map. Every source
// takes an optional json_key: when the stored value is a JSON object, only
// that key is used, so one field can pull e.g. just the password out of an
// RDS-style {"username": ..., "password": ...} secret.

var httpClient = &http.Client{Timeout: 30 * time.Second}

// ---------------------------------------------------------------- models

type awsSecretsManagerSourceModel struct {
	SecretID      types.String `tfsdk:"secret_id"`
	VersionStage  types.String `tfsdk:"version_stage"`
	JSONKey       types.String `tfsdk:"json_key"`
	Region        types.String `tfsdk:"region"`
	Profile       types.String `tfsdk:"profile"`
	AssumeRoleARN types.String `tfsdk:"assume_role_arn"`
}

type awsSSMSourceModel struct {
	Name          types.String `tfsdk:"name"`
	JSONKey       types.String `tfsdk:"json_key"`
	Region        types.String `tfsdk:"region"`
	Profile       types.String `tfsdk:"profile"`
	AssumeRoleARN types.String `tfsdk:"assume_role_arn"`
}

type vaultSourceModel struct {
	Address         types.String `tfsdk:"address"`
	Namespace       types.String `tfsdk:"namespace"`
	Mount           types.String `tfsdk:"mount"`
	Path            types.String `tfsdk:"path"`
	Key             types.String `tfsdk:"key"`
	Token           types.String `tfsdk:"token"`
	AppRoleRoleID   types.String `tfsdk:"approle_role_id"`
	AppRoleSecretID types.String `tfsdk:"approle_secret_id"`
	AppRoleMount    types.String `tfsdk:"approle_mount"`
	AWSAuthRole     types.String `tfsdk:"aws_auth_role"`
	AWSAuthMount    types.String `tfsdk:"aws_auth_mount"`
	AWSAuthServerID types.String `tfsdk:"aws_auth_server_id"`
	AWSAuthRegion   types.String `tfsdk:"aws_auth_region"`
}

type gcpSecretManagerSourceModel struct {
	Project     types.String `tfsdk:"project"`
	Secret      types.String `tfsdk:"secret"`
	Version     types.String `tfsdk:"version"`
	JSONKey     types.String `tfsdk:"json_key"`
	Credentials types.String `tfsdk:"credentials"`
}

type azureKeyVaultSourceModel struct {
	VaultURL types.String `tfsdk:"vault_url"`
	Name     types.String `tfsdk:"name"`
	Version  types.String `tfsdk:"version"`
	JSONKey  types.String `tfsdk:"json_key"`
}

// ---------------------------------------------------------------- schema

func withAttrs(base map[string]schema.Attribute, extra map[string]schema.Attribute) map[string]schema.Attribute {
	for k, v := range extra {
		base[k] = v
	}
	return base
}

func jsonKeyAttribute() schema.Attribute {
	return schema.StringAttribute{
		Optional:    true,
		Description: "If the stored value is a JSON object, use only this top-level key.",
	}
}

func awsSecretsManagerSourceAttributes() map[string]schema.Attribute {
	return withAttrs(map[string]schema.Attribute{
		"secret_id": schema.StringAttribute{
			Optional:    true,
			Description: "Name or ARN of the AWS Secrets Manager secret to read.",
		},
		"version_stage": schema.StringAttribute{
			Optional:    true,
			Description: "Version stage to read. Defaults to AWSCURRENT.",
		},
		"json_key": jsonKeyAttribute(),
	}, awsConnectionAttributes())
}

func awsSSMSourceAttributes() map[string]schema.Attribute {
	return withAttrs(map[string]schema.Attribute{
		"name": schema.StringAttribute{
			Optional:    true,
			Description: "Name or ARN of the SSM parameter to read. SecureString values are decrypted.",
		},
		"json_key": jsonKeyAttribute(),
	}, awsConnectionAttributes())
}

func vaultSourceAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"address": schema.StringAttribute{
			Optional:    true,
			Description: "Vault address. Falls back to VAULT_ADDR.",
		},
		"namespace": schema.StringAttribute{
			Optional:    true,
			Description: "Vault Enterprise / HCP Vault namespace. Falls back to VAULT_NAMESPACE.",
		},
		"mount": schema.StringAttribute{
			Optional:    true,
			Description: "KV v2 mount path. Defaults to \"secret\".",
		},
		"path": schema.StringAttribute{
			Optional:    true,
			Description: "Secret path inside the mount, e.g. \"prod/db\".",
		},
		"key": schema.StringAttribute{
			Optional:    true,
			Description: "Key inside the secret's data. If unset, the whole data map is used as a JSON object.",
		},
		"token": schema.StringAttribute{
			Optional:    true,
			Sensitive:   true,
			Description: "Vault token. Falls back to VAULT_TOKEN. Ignored when AppRole or AWS auth is configured.",
		},
		"approle_role_id": schema.StringAttribute{
			Optional:    true,
			Description: "Log in with AppRole using this role ID.",
		},
		"approle_secret_id": schema.StringAttribute{
			Optional:    true,
			Sensitive:   true,
			Description: "AppRole secret ID. Falls back to VAULT_APPROLE_SECRET_ID.",
		},
		"approle_mount": schema.StringAttribute{
			Optional:    true,
			Description: "AppRole auth mount. Defaults to \"approle\".",
		},
		"aws_auth_role": schema.StringAttribute{
			Optional:    true,
			Description: "Log in with Vault's AWS IAM auth method as this Vault role, using the AWS SDK default credentials.",
		},
		"aws_auth_mount": schema.StringAttribute{
			Optional:    true,
			Description: "AWS auth mount. Defaults to \"aws\".",
		},
		"aws_auth_server_id": schema.StringAttribute{
			Optional:    true,
			Description: "Value for the X-Vault-AWS-IAM-Server-ID header, if the Vault role requires one.",
		},
		"aws_auth_region": schema.StringAttribute{
			Optional: true,
			Description: "Sign the AWS IAM login against this region's STS endpoint (https://sts.<region>.amazonaws.com) " +
				"instead of the global one. Set it to match the sts_endpoint and sts_region configured on Vault's AWS auth mount.",
		},
	}
}

func gcpSecretManagerSourceAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"project": schema.StringAttribute{
			Optional:    true,
			Description: "GCP project ID.",
		},
		"secret": schema.StringAttribute{
			Optional:    true,
			Description: "Secret ID in GCP Secret Manager.",
		},
		"version": schema.StringAttribute{
			Optional:    true,
			Description: "Version to read. Defaults to \"latest\".",
		},
		"json_key": jsonKeyAttribute(),
		"credentials": schema.StringAttribute{
			Optional:    true,
			Sensitive:   true,
			Description: "Service account key JSON. Falls back to Application Default Credentials (GOOGLE_APPLICATION_CREDENTIALS, gcloud, workload identity).",
		},
	}
}

func azureKeyVaultSourceAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"vault_url": schema.StringAttribute{
			Optional:    true,
			Description: "Key Vault URL, e.g. https://my-vault.vault.azure.net/.",
		},
		"name": schema.StringAttribute{
			Optional:    true,
			Description: "Secret name.",
		},
		"version": schema.StringAttribute{
			Optional:    true,
			Description: "Secret version. Defaults to the latest.",
		},
		"json_key": jsonKeyAttribute(),
	}
}

// ---------------------------------------------------------------- helpers

// extractJSONKey returns value unchanged when key is empty. Otherwise value
// must be a JSON object; strings are returned as-is, anything else as JSON.
func extractJSONKey(value, key string) (string, error) {
	if key == "" {
		return value, nil
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(value), &obj); err != nil {
		return "", fmt.Errorf("json_key %q is set but the value is not a JSON object", key)
	}
	v, ok := obj[key]
	if !ok {
		return "", fmt.Errorf("json_key %q not found in the secret", key)
	}
	return stringify(v)
}

func stringify(v any) (string, error) {
	if s, ok := v.(string); ok {
		return s, nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func required(name, value string) error {
	if value == "" {
		return fmt.Errorf("%s is required", name)
	}
	return nil
}

func orEnv(value, env string) string {
	if value != "" {
		return value
	}
	return os.Getenv(env)
}

func orDefault(value, def string) string {
	if value != "" {
		return value
	}
	return def
}

// ---------------------------------------------------------------- AWS

func resolveAWSSecretsManager(ctx context.Context, cfg *awsSecretsManagerSourceModel) (string, error) {
	if err := required("aws_secretsmanager.secret_id", cfg.SecretID.ValueString()); err != nil {
		return "", err
	}
	awsCfg, err := awsConfig(ctx, cfg.Region.ValueString(), cfg.Profile.ValueString(), cfg.AssumeRoleARN.ValueString())
	if err != nil {
		return "", err
	}
	input := &secretsmanager.GetSecretValueInput{SecretId: aws.String(cfg.SecretID.ValueString())}
	if v := cfg.VersionStage.ValueString(); v != "" {
		input.VersionStage = aws.String(v)
	}
	out, err := secretsmanager.NewFromConfig(awsCfg).GetSecretValue(ctx, input)
	if err != nil {
		return "", fmt.Errorf("unable to read AWS secret %q: %w", cfg.SecretID.ValueString(), err)
	}
	value := aws.ToString(out.SecretString)
	if out.SecretString == nil && out.SecretBinary != nil {
		value = string(out.SecretBinary)
	}
	return extractJSONKey(value, cfg.JSONKey.ValueString())
}

func resolveAWSSSM(ctx context.Context, cfg *awsSSMSourceModel) (string, error) {
	if err := required("aws_ssm.name", cfg.Name.ValueString()); err != nil {
		return "", err
	}
	awsCfg, err := awsConfig(ctx, cfg.Region.ValueString(), cfg.Profile.ValueString(), cfg.AssumeRoleARN.ValueString())
	if err != nil {
		return "", err
	}
	out, err := ssm.NewFromConfig(awsCfg).GetParameter(ctx, &ssm.GetParameterInput{
		Name:           aws.String(cfg.Name.ValueString()),
		WithDecryption: aws.Bool(true),
	})
	if err != nil {
		return "", fmt.Errorf("unable to read SSM parameter %q: %w", cfg.Name.ValueString(), err)
	}
	return extractJSONKey(aws.ToString(out.Parameter.Value), cfg.JSONKey.ValueString())
}

// ---------------------------------------------------------------- Vault

func vaultRequest(ctx context.Context, method, address, namespace, token, path string, body any) (map[string]any, error) {
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(address, "/")+"/v1/"+path, reader)
	if err != nil {
		return nil, err
	}
	if token != "" {
		req.Header.Set("X-Vault-Token", token)
	}
	if namespace != "" {
		req.Header.Set("X-Vault-Namespace", namespace)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("vault %s /v1/%s: %s: %s", method, path, resp.Status, strings.TrimSpace(string(data)))
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("unable to parse Vault response: %w", err)
	}
	return out, nil
}

func vaultClientToken(auth map[string]any) (string, error) {
	a, _ := auth["auth"].(map[string]any)
	t, _ := a["client_token"].(string)
	if t == "" {
		return "", fmt.Errorf("vault login returned no client_token")
	}
	return t, nil
}

func vaultToken(ctx context.Context, cfg *vaultSourceModel, address, namespace string) (string, error) {
	switch {
	case cfg.AppRoleRoleID.ValueString() != "":
		secretID := orEnv(cfg.AppRoleSecretID.ValueString(), "VAULT_APPROLE_SECRET_ID")
		mount := orDefault(cfg.AppRoleMount.ValueString(), "approle")
		out, err := vaultRequest(ctx, http.MethodPost, address, namespace, "", "auth/"+mount+"/login",
			map[string]string{"role_id": cfg.AppRoleRoleID.ValueString(), "secret_id": secretID})
		if err != nil {
			return "", fmt.Errorf("vault AppRole login: %w", err)
		}
		return vaultClientToken(out)

	case cfg.AWSAuthRole.ValueString() != "":
		login, err := vaultAWSLoginData(ctx, cfg.AWSAuthRole.ValueString(), cfg.AWSAuthServerID.ValueString(), cfg.AWSAuthRegion.ValueString())
		if err != nil {
			return "", err
		}
		mount := orDefault(cfg.AWSAuthMount.ValueString(), "aws")
		out, err := vaultRequest(ctx, http.MethodPost, address, namespace, "", "auth/"+mount+"/login", login)
		if err != nil {
			return "", fmt.Errorf("vault AWS IAM login: %w", err)
		}
		return vaultClientToken(out)

	default:
		token := orEnv(cfg.Token.ValueString(), "VAULT_TOKEN")
		if token == "" {
			return "", fmt.Errorf("set vault.token, VAULT_TOKEN, approle_role_id or aws_auth_role")
		}
		return token, nil
	}
}

// vaultAWSLoginData builds the body for Vault's AWS IAM auth: a signed
// sts:GetCallerIdentity request that Vault replays to prove who we are.
// stsEndpoint returns the STS URL and signing region for Vault AWS IAM
// login: the global endpoint (signed for us-east-1) unless a region is set.
func stsEndpoint(region string) (endpoint, signingRegion string) {
	if region == "" {
		return "https://sts.amazonaws.com/", "us-east-1"
	}
	host := "sts." + region + ".amazonaws.com"
	if strings.HasPrefix(region, "cn-") {
		host += ".cn"
	}
	return "https://" + host + "/", region
}

func vaultAWSLoginData(ctx context.Context, role, serverID, region string) (map[string]string, error) {
	endpoint, signingRegion := stsEndpoint(region)
	cfg, err := awsConfig(ctx, signingRegion, "", "")
	if err != nil {
		return nil, err
	}
	creds, err := cfg.Credentials.Retrieve(ctx)
	if err != nil {
		return nil, fmt.Errorf("vault AWS IAM login needs AWS credentials: %w", err)
	}
	body := "Action=GetCallerIdentity&Version=2011-06-15"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
	if serverID != "" {
		req.Header.Set("X-Vault-AWS-IAM-Server-ID", serverID)
	}
	sum := sha256Hex([]byte(body))
	if err := v4.NewSigner().SignHTTP(ctx, creds, req, sum, "sts", signingRegion, time.Now()); err != nil {
		return nil, fmt.Errorf("signing sts:GetCallerIdentity: %w", err)
	}
	headers, err := json.Marshal(req.Header)
	if err != nil {
		return nil, err
	}
	return map[string]string{
		"role":                    role,
		"iam_http_request_method": http.MethodPost,
		"iam_request_url":         base64.StdEncoding.EncodeToString([]byte(endpoint)),
		"iam_request_body":        base64.StdEncoding.EncodeToString([]byte(body)),
		"iam_request_headers":     base64.StdEncoding.EncodeToString(headers),
	}, nil
}

func resolveVault(ctx context.Context, cfg *vaultSourceModel) (string, error) {
	address := orEnv(cfg.Address.ValueString(), "VAULT_ADDR")
	if address == "" {
		return "", fmt.Errorf("set vault.address or VAULT_ADDR")
	}
	if err := required("vault.path", cfg.Path.ValueString()); err != nil {
		return "", err
	}
	namespace := orEnv(cfg.Namespace.ValueString(), "VAULT_NAMESPACE")
	token, err := vaultToken(ctx, cfg, address, namespace)
	if err != nil {
		return "", err
	}

	mount := strings.Trim(orDefault(cfg.Mount.ValueString(), "secret"), "/")
	path := strings.Trim(cfg.Path.ValueString(), "/")
	out, err := vaultRequest(ctx, http.MethodGet, address, namespace, token, mount+"/data/"+path, nil)
	if err != nil {
		return "", err
	}
	outer, _ := out["data"].(map[string]any)
	data, ok := outer["data"].(map[string]any)
	if !ok {
		return "", fmt.Errorf("vault %s/%s: no KV v2 data (is the mount KV version 2?)", mount, path)
	}
	if key := cfg.Key.ValueString(); key != "" {
		v, ok := data[key]
		if !ok {
			return "", fmt.Errorf("vault %s/%s has no key %q", mount, path, key)
		}
		return stringify(v)
	}
	return stringify(data)
}

// ---------------------------------------------------------------- GCP

func resolveGCPSecretManager(ctx context.Context, cfg *gcpSecretManagerSourceModel) (string, error) {
	if err := required("gcp_secret_manager.project", cfg.Project.ValueString()); err != nil {
		return "", err
	}
	if err := required("gcp_secret_manager.secret", cfg.Secret.ValueString()); err != nil {
		return "", err
	}
	client, err := gcpClient(ctx, cfg.Credentials.ValueString())
	if err != nil {
		return "", err
	}
	name := fmt.Sprintf("projects/%s/secrets/%s/versions/%s",
		url.PathEscape(cfg.Project.ValueString()), url.PathEscape(cfg.Secret.ValueString()),
		url.PathEscape(orDefault(cfg.Version.ValueString(), "latest")))
	var out struct {
		Payload struct {
			Data string `json:"data"`
		} `json:"payload"`
	}
	if err := gcpDo(ctx, client, http.MethodGet, name+":access", nil, &out); err != nil {
		return "", err
	}
	raw, err := base64.StdEncoding.DecodeString(out.Payload.Data)
	if err != nil {
		return "", fmt.Errorf("unable to decode GCP secret payload: %w", err)
	}
	return extractJSONKey(string(raw), cfg.JSONKey.ValueString())
}

// ---------------------------------------------------------------- Azure

func resolveAzureKeyVault(ctx context.Context, cfg *azureKeyVaultSourceModel) (string, error) {
	if err := required("azure_key_vault.vault_url", cfg.VaultURL.ValueString()); err != nil {
		return "", err
	}
	if err := required("azure_key_vault.name", cfg.Name.ValueString()); err != nil {
		return "", err
	}
	cred, err := azidentity.NewDefaultAzureCredential(nil)
	if err != nil {
		return "", fmt.Errorf("unable to get Azure credentials: %w", err)
	}
	client, err := azsecrets.NewClient(cfg.VaultURL.ValueString(), cred, nil)
	if err != nil {
		return "", err
	}
	resp, err := client.GetSecret(ctx, cfg.Name.ValueString(), cfg.Version.ValueString(), nil)
	if err != nil {
		return "", fmt.Errorf("unable to read Azure Key Vault secret %q: %w", cfg.Name.ValueString(), err)
	}
	if resp.Value == nil {
		return "", fmt.Errorf("azure Key Vault secret %q has no value", cfg.Name.ValueString())
	}
	return extractJSONKey(*resp.Value, cfg.JSONKey.ValueString())
}

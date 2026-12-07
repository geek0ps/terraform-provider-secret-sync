---
page_title: "Sources"
subcategory: "Guides"
description: |-
  Every place a secret can be read from, with authentication options and examples.
---

# Sources

Every resource has a `source` block. Set exactly one source in it, or use
[`fields`](https://registry.terraform.io/providers/geek0ps/secret-sync/latest/docs/guides/fields-and-templates)
to combine several. Each source authenticates on its own, so the source and
the destination can be in different accounts, clouds or organisations.

All the examples below write to AWS Secrets Manager, but the `source` block
is the same in every resource.

## Picking one key out of JSON

Secrets are often stored as JSON objects. The AWS, GCP and Azure sources take
`json_key` to use one top-level key from the stored value:

```terraform
source {
  aws_secretsmanager {
    secret_id = "rds!db-0123456789abcdef"   # an RDS-managed secret
    json_key  = "password"
  }
}
```

Numbers and booleans are converted to strings; objects and arrays are
written as JSON. Vault uses `key` for the same purpose.

## 1Password

```terraform
source {
  onepassword {
    secret_reference = "op://Infra/prod-db/password"
  }
}
```

`secret_reference` is the reference shown by **Copy Secret Reference** in
the 1Password app. Authenticate with a
[service account](https://developer.1password.com/docs/service-accounts/)
token in `OP_SERVICE_ACCOUNT_TOKEN`, or `service_account_token`. The service
account needs read access to the vault.

## Bitwarden Secrets Manager

```terraform
source {
  bitwarden {
    secret_id = "00000000-0000-0000-0000-000000000000"
  }
}
```

Authenticate with a machine account access token in `BWS_ACCESS_TOKEN`, or
`access_token`. The [`bws` CLI](https://bitwarden.com/help/secrets-manager-cli/)
must be on `PATH`. For the EU cloud or a self-hosted server, set `api_url`
and `identity_url`.

## AWS Secrets Manager

```terraform
source {
  aws_secretsmanager {
    secret_id       = "prod/db/credentials"   # name or ARN
    region          = "us-east-1"
    assume_role_arn = "arn:aws:iam::111111111111:role/secret-reader"   # optional
  }
}
```

Reads `AWSCURRENT` unless `version_stage` is set (for example `AWSPREVIOUS`).
Credentials come from `profile` or the AWS SDK default chain, then
`assume_role_arn` if set. Needs `secretsmanager:GetSecretValue`, plus
`kms:Decrypt` if the secret uses a customer managed key.

## AWS SSM Parameter Store

```terraform
source {
  aws_ssm {
    name   = "/prod/db/password"   # name or ARN
    region = "eu-west-2"
  }
}
```

`SecureString` values are decrypted. Credentials work the same as
`aws_secretsmanager`. Needs `ssm:GetParameter`, plus `kms:Decrypt` for
`SecureString` parameters.

## HashiCorp Vault

Reads the latest version of a KV version 2 secret.

```terraform
source {
  vault {
    address = "https://vault.example.com"   # or VAULT_ADDR
    mount   = "secret"                      # default
    path    = "prod/db"
    key     = "password"                    # omit to use the whole secret as JSON
  }
}
```

For HCP Vault or Vault Enterprise, set `namespace` (or `VAULT_NAMESPACE`).

Vault offers three ways to log in. The first one configured wins:

| Method | Set | Best for |
|---|---|---|
| AppRole | `approle_role_id`, plus `approle_secret_id` or `VAULT_APPROLE_SECRET_ID`. `approle_mount` defaults to `approle`. | CI systems outside AWS |
| AWS IAM | `aws_auth_role`. `aws_auth_mount` defaults to `aws`; set `aws_auth_server_id` if the Vault role requires that header, and `aws_auth_region` if Vault's AWS auth uses a regional STS endpoint. | Anything with AWS credentials: no Vault secret to distribute |
| Token | `token`, or `VAULT_TOKEN` | Local use after `vault login` |

With AWS IAM auth, the provider signs an `sts:GetCallerIdentity` request with
the AWS SDK default credentials and Vault checks it against the bound IAM
principal. The request goes to the global STS endpoint by default. If Vault's
AWS auth mount is configured with `sts_endpoint` and `sts_region` (common in
private VPCs without internet access), set `aws_auth_region` to the same
region so the signature matches. Configure the Vault side with:

```sh
vault auth enable aws
vault write auth/aws/role/terraform \
  auth_type=iam \
  bound_iam_principal_arn=arn:aws:iam::123456789012:role/terraform \
  policies=read-prod-db
```

The Vault policy needs `read` on `secret/data/prod/db`.

## Google Cloud Secret Manager

```terraform
source {
  gcp_secret_manager {
    project = "my-project"
    secret  = "db-credentials"
    version = "latest"   # default
  }
}
```

Credentials come from `credentials` (a service account key JSON) or
Application Default Credentials. Needs `roles/secretmanager.secretAccessor`
on the secret.

## Azure Key Vault

```terraform
source {
  azure_key_vault {
    vault_url = "https://my-vault.vault.azure.net/"
    name      = "db-password"
  }
}
```

Reads the current version unless `version` is set. Credentials come from
`DefaultAzureCredential`: `AZURE_*` environment variables, workload identity,
managed identity, then `az login`. Needs **Key Vault Secrets User** (RBAC) or
the `Get` secret permission (access policies).

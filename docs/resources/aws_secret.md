---
page_title: "secretsync_aws_secret Resource - secretsync"
subcategory: "AWS"
description: |-
  Copies a secret from any supported source into AWS Secrets Manager.
---

# secretsync_aws_secret (Resource)

Copies a secret from any supported source into **AWS Secrets Manager**, where
ECS tasks, EKS pods, Lambda functions and any AWS SDK can read it.

The value is written as `SecretString`. A single source writes the value as
it is; a `fields` source writes a JSON object, one key per field.

## Example Usage

### From 1Password

```terraform
resource "secretsync_aws_secret" "db" {
  name        = "prod/db/password"
  description = "Synced from 1Password by terraform-secrets-sync"
  region      = "us-east-1"

  tags = {
    ManagedBy = "terraform-secrets-sync"
  }

  source {
    onepassword {
      # service_account_token can be omitted here if OP_SERVICE_ACCOUNT_TOKEN is set.
      secret_reference = "op://Infra/prod-db-password/password"
    }
  }
}

# Or read from Bitwarden Secrets Manager instead:
# resource "secretsync_aws_secret" "db" {
#   name   = "prod/db/password"
#   region = "us-east-1"
#
#   source {
#     bitwarden {
#       # access_token can be omitted here if BWS_ACCESS_TOKEN is set.
#       secret_id = "00000000-0000-0000-0000-000000000000"
#     }
#   }
# }
```

### Several values as one JSON secret

```terraform
# Combine multiple values into one secret, e.g. for an RDS-style credentials
# secret. Each field resolves independently and can come from either backend
# — mix and match as needed.
resource "secretsync_aws_secret" "db_credentials" {
  name   = "prod/db/credentials"
  region = "us-east-1"

  source {
    fields = {
      username = {
        onepassword = {
          secret_reference = "op://Infra/prod-db/username"
        }
      }
      password = {
        onepassword = {
          secret_reference = "op://Infra/prod-db/password"
        }
      }
      api_key = {
        bitwarden = {
          secret_id = "00000000-0000-0000-0000-000000000000"
        }
      }
    }
  }
}

# The pushed secret content is the JSON object:
# {"username": "...", "password": "...", "api_key": "..."}
```

### A templated connection string

```terraform
# literal fields are static values with no lookup; template fields build a
# string from other fields already defined in the same fields map, using
# ${name} placeholders. Note the doubled `$$` below — that's Terraform's own
# string-interpolation escape, needed so Terraform passes a literal
# "${kafka_username}" through to the provider instead of trying to resolve
# it as a Terraform expression itself.
resource "secretsync_aws_secret" "kafka_client" {
  name   = "prod/kafka/client-config"
  region = "us-east-1"

  source {
    fields = {
      kafka_username = {
        onepassword = {
          secret_reference = "op://Infra/kafka/username"
        }
      }
      kafka_password = {
        onepassword = {
          secret_reference = "op://Infra/kafka/password"
        }
      }
      security_protocol = {
        literal = "SASL_PLAINTEXT"
      }
      sasl_jaas_config = {
        template = "org.apache.kafka.common.security.scram.ScramLoginModule required username=\"$${kafka_username}\" password=\"$${kafka_password}\";"
      }
    }
  }
}

# The pushed secret content is the JSON object:
# {
#   "kafka_username":     "...",
#   "kafka_password":     "...",
#   "security_protocol":  "SASL_PLAINTEXT",
#   "sasl_jaas_config":    "org.apache.kafka.common.security.scram.ScramLoginModule required username=\"...\" password=\"...\";"
# }
#
# A template field can only reference source fields (any backend) or literal
# fields in the same map, not another template field.
```

### From one AWS account and region to another

```terraform
# Copy a secret from one AWS account and region to another. Each side
# assumes its own role, so neither account needs access to the other.
resource "secretsync_aws_secret" "replica" {
  name            = "prod/db/credentials"
  region          = "eu-west-2"
  assume_role_arn = "arn:aws:iam::222222222222:role/secret-writer"

  source {
    aws_secretsmanager {
      secret_id       = "prod/db/credentials"
      region          = "us-east-1"
      assume_role_arn = "arn:aws:iam::111111111111:role/secret-reader"
    }
  }
}
```

See [Syncing across AWS accounts](https://registry.terraform.io/providers/geek0ps/secret-sync/latest/docs/guides/cross-account-aws)
for the IAM roles this needs.

## Behaviour

| Action | What happens |
|---|---|
| Create | `CreateSecret`. If a secret with the same name is pending deletion, it is restored with `RestoreSecret` and the new value is written. |
| Source value changes | `UpdateSecret` writes a new version, which becomes `AWSCURRENT`. |
| `description`, `kms_key_id` or `tags` change | Updated in place, together with the value. Tags in `tags` are set, and tags removed from `tags` since the last apply are removed. Tags added outside Terraform are left alone. |
| `name` or `region` change | The secret is replaced: the new one is created, the old one is deleted with the recovery window. |
| Destroy | `DeleteSecret` with `recovery_window_in_days` (default 30). Set it to `0` to delete immediately with no recovery. |

A secret deleted with a recovery window can be brought back with
`aws secretsmanager restore-secret --secret-id <name>` until the window ends.

## IAM permissions

The identity that runs Terraform (or the role in `assume_role_arn`) needs:

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Effect": "Allow",
      "Action": [
        "secretsmanager:CreateSecret",
        "secretsmanager:UpdateSecret",
        "secretsmanager:RestoreSecret",
        "secretsmanager:TagResource",
        "secretsmanager:UntagResource",
        "secretsmanager:DeleteSecret"
      ],
      "Resource": "arn:aws:secretsmanager:*:123456789012:secret:prod/*"
    }
  ]
}
```

With a customer managed `kms_key_id`, it also needs `kms:GenerateDataKey` and
`kms:Decrypt` on that key. So does every workload that reads the secret.

## Reading the secret from workloads

| Workload | How |
|---|---|
| Amazon ECS | `secrets` in the container definition, `valueFrom` set to the secret ARN. For one key of a JSON secret: `<arn>:password::` |
| Amazon EKS | [External Secrets Operator](https://external-secrets.io/), or the Secrets Store CSI Driver with the AWS provider |
| AWS Lambda | The AWS Parameters and Secrets Lambda Extension, or `GetSecretValue` |
| Anything else | `GetSecretValue` from any AWS SDK or the CLI |

Use the `arn` attribute to wire these up in the same configuration:

```terraform
resource "aws_ecs_task_definition" "app" {
  # ...
  container_definitions = jsonencode([{
    name  = "app"
    image = "example/app:latest"
    secrets = [{
      name      = "DB_PASSWORD"
      valueFrom = "${secretsync_aws_secret.db_credentials.arn}:password::"
    }]
  }])
}
```

<!-- schema generated by tfplugindocs -->
## Schema

### Required

- `name` (String) The Secrets Manager secret name. Changing it replaces the secret.

### Optional

- `assume_role_arn` (String) IAM role to assume before writing, e.g. to push into another AWS account.
- `description` (String) Description stored on the secret.
- `kms_key_id` (String) KMS key ID or ARN used to encrypt the secret. Defaults to the account's default Secrets Manager key.
- `profile` (String) Named AWS profile to use. Falls back to the default AWS SDK credential/config chain.
- `recovery_window_in_days` (Number) Days Secrets Manager keeps the secret recoverable after `terraform destroy`: 7 to 30. Set 0 to delete immediately with no recovery. Defaults to 30.
- `region` (String) AWS region. Falls back to the default AWS SDK credential/config chain. Changing it replaces the secret.
- `source` (Block, Optional) Where to read the secret value from. Exactly one of onepassword, bitwarden, aws_secretsmanager, aws_ssm, vault, gcp_secret_manager, azure_key_vault, or fields must be set. (see [below for nested schema](#nestedblock--source))
- `tags` (Map of String) Tags to set on the secret.

### Read-Only

- `arn` (String) The ARN of the created secret.
- `id` (String) The secret name, used as the resource ID.
- `source_value_hash` (String) Hash of the resolved source value, used internally to detect upstream changes. Never the value itself.

<a id="nestedblock--source"></a>
### Nested Schema for `source`

Optional:

- `aws_secretsmanager` (Block, Optional) Resolve the value from AWS Secrets Manager, optionally in another account via assume_role_arn. (see [below for nested schema](#nestedblock--source--aws_secretsmanager))
- `aws_ssm` (Block, Optional) Resolve the value from an AWS Systems Manager Parameter Store parameter. (see [below for nested schema](#nestedblock--source--aws_ssm))
- `azure_key_vault` (Block, Optional) Resolve the value from Azure Key Vault. (see [below for nested schema](#nestedblock--source--azure_key_vault))
- `bitwarden` (Block, Optional) Resolve the value from Bitwarden Secrets Manager by secret ID. (see [below for nested schema](#nestedblock--source--bitwarden))
- `fields` (Attributes Map) Resolve several named values and combine them into one JSON object, e.g. {"username": ..., "password": ...}. Mutually exclusive with the backend blocks above. Each entry sets exactly one of onepassword, bitwarden, aws_secretsmanager, aws_ssm, vault, gcp_secret_manager, azure_key_vault, literal, or template. (see [below for nested schema](#nestedatt--source--fields))
- `gcp_secret_manager` (Block, Optional) Resolve the value from Google Cloud Secret Manager. (see [below for nested schema](#nestedblock--source--gcp_secret_manager))
- `onepassword` (Block, Optional) Resolve the value from 1Password via a secret reference. (see [below for nested schema](#nestedblock--source--onepassword))
- `vault` (Block, Optional) Resolve the value from a HashiCorp Vault KV v2 secret, with token, AppRole or AWS IAM auth. (see [below for nested schema](#nestedblock--source--vault))

<a id="nestedblock--source--aws_secretsmanager"></a>
### Nested Schema for `source.aws_secretsmanager`

Optional:

- `assume_role_arn` (String) IAM role to assume before calling AWS, e.g. to read from or write to another account.
- `json_key` (String) If the stored value is a JSON object, use only this top-level key.
- `profile` (String) Named AWS profile. Falls back to the default AWS SDK config chain.
- `region` (String) AWS region. Falls back to the default AWS SDK config chain.
- `secret_id` (String) Name or ARN of the AWS Secrets Manager secret to read.
- `version_stage` (String) Version stage to read. Defaults to AWSCURRENT.


<a id="nestedblock--source--aws_ssm"></a>
### Nested Schema for `source.aws_ssm`

Optional:

- `assume_role_arn` (String) IAM role to assume before calling AWS, e.g. to read from or write to another account.
- `json_key` (String) If the stored value is a JSON object, use only this top-level key.
- `name` (String) Name or ARN of the SSM parameter to read. SecureString values are decrypted.
- `profile` (String) Named AWS profile. Falls back to the default AWS SDK config chain.
- `region` (String) AWS region. Falls back to the default AWS SDK config chain.


<a id="nestedblock--source--azure_key_vault"></a>
### Nested Schema for `source.azure_key_vault`

Optional:

- `json_key` (String) If the stored value is a JSON object, use only this top-level key.
- `name` (String) Secret name.
- `vault_url` (String) Key Vault URL, e.g. https://my-vault.vault.azure.net/.
- `version` (String) Secret version. Defaults to the latest.


<a id="nestedblock--source--bitwarden"></a>
### Nested Schema for `source.bitwarden`

Optional:

- `access_token` (String, Sensitive) Bitwarden Secrets Manager machine account access token. Falls back to the BWS_ACCESS_TOKEN environment variable.
- `api_url` (String) Bitwarden API URL, for self-hosted or EU-region servers (passed to bws as BWS_SERVER_URL). Defaults to the US cloud.
- `identity_url` (String) Bitwarden identity URL, for self-hosted or EU-region servers (passed to bws as BWS_IDENTITY_URL). Defaults to the US cloud.
- `secret_id` (String) The Bitwarden Secrets Manager secret UUID.


<a id="nestedatt--source--fields"></a>
### Nested Schema for `source.fields`

Optional:

- `aws_secretsmanager` (Attributes) (see [below for nested schema](#nestedatt--source--fields--aws_secretsmanager))
- `aws_ssm` (Attributes) (see [below for nested schema](#nestedatt--source--fields--aws_ssm))
- `azure_key_vault` (Attributes) (see [below for nested schema](#nestedatt--source--fields--azure_key_vault))
- `bitwarden` (Attributes) (see [below for nested schema](#nestedatt--source--fields--bitwarden))
- `gcp_secret_manager` (Attributes) (see [below for nested schema](#nestedatt--source--fields--gcp_secret_manager))
- `literal` (String) A static value used as-is, with no lookup.
- `onepassword` (Attributes) (see [below for nested schema](#nestedatt--source--fields--onepassword))
- `template` (String) A string built from other fields already defined in this same fields map, using ${name} placeholders, e.g. "username=\"${username}\" password=\"${password}\";". Cannot reference another template field.
- `vault` (Attributes) (see [below for nested schema](#nestedatt--source--fields--vault))

<a id="nestedatt--source--fields--aws_secretsmanager"></a>
### Nested Schema for `source.fields.aws_secretsmanager`

Optional:

- `assume_role_arn` (String) IAM role to assume before calling AWS, e.g. to read from or write to another account.
- `json_key` (String) If the stored value is a JSON object, use only this top-level key.
- `profile` (String) Named AWS profile. Falls back to the default AWS SDK config chain.
- `region` (String) AWS region. Falls back to the default AWS SDK config chain.
- `secret_id` (String) Name or ARN of the AWS Secrets Manager secret to read.
- `version_stage` (String) Version stage to read. Defaults to AWSCURRENT.


<a id="nestedatt--source--fields--aws_ssm"></a>
### Nested Schema for `source.fields.aws_ssm`

Optional:

- `assume_role_arn` (String) IAM role to assume before calling AWS, e.g. to read from or write to another account.
- `json_key` (String) If the stored value is a JSON object, use only this top-level key.
- `name` (String) Name or ARN of the SSM parameter to read. SecureString values are decrypted.
- `profile` (String) Named AWS profile. Falls back to the default AWS SDK config chain.
- `region` (String) AWS region. Falls back to the default AWS SDK config chain.


<a id="nestedatt--source--fields--azure_key_vault"></a>
### Nested Schema for `source.fields.azure_key_vault`

Optional:

- `json_key` (String) If the stored value is a JSON object, use only this top-level key.
- `name` (String) Secret name.
- `vault_url` (String) Key Vault URL, e.g. https://my-vault.vault.azure.net/.
- `version` (String) Secret version. Defaults to the latest.


<a id="nestedatt--source--fields--bitwarden"></a>
### Nested Schema for `source.fields.bitwarden`

Optional:

- `access_token` (String, Sensitive) Bitwarden Secrets Manager machine account access token. Falls back to the BWS_ACCESS_TOKEN environment variable.
- `api_url` (String) Bitwarden API URL, for self-hosted or EU-region servers (passed to bws as BWS_SERVER_URL). Defaults to the US cloud.
- `identity_url` (String) Bitwarden identity URL, for self-hosted or EU-region servers (passed to bws as BWS_IDENTITY_URL). Defaults to the US cloud.
- `secret_id` (String) The Bitwarden Secrets Manager secret UUID.


<a id="nestedatt--source--fields--gcp_secret_manager"></a>
### Nested Schema for `source.fields.gcp_secret_manager`

Optional:

- `credentials` (String, Sensitive) Service account key JSON. Falls back to Application Default Credentials (GOOGLE_APPLICATION_CREDENTIALS, gcloud, workload identity).
- `json_key` (String) If the stored value is a JSON object, use only this top-level key.
- `project` (String) GCP project ID.
- `secret` (String) Secret ID in GCP Secret Manager.
- `version` (String) Version to read. Defaults to "latest".


<a id="nestedatt--source--fields--onepassword"></a>
### Nested Schema for `source.fields.onepassword`

Optional:

- `secret_reference` (String) A 1Password secret reference, e.g. "op://Infra/prod-db-password/password".
- `service_account_token` (String, Sensitive) 1Password Service Account token. Falls back to the OP_SERVICE_ACCOUNT_TOKEN environment variable.


<a id="nestedatt--source--fields--vault"></a>
### Nested Schema for `source.fields.vault`

Optional:

- `address` (String) Vault address. Falls back to VAULT_ADDR.
- `approle_mount` (String) AppRole auth mount. Defaults to "approle".
- `approle_role_id` (String) Log in with AppRole using this role ID.
- `approle_secret_id` (String, Sensitive) AppRole secret ID. Falls back to VAULT_APPROLE_SECRET_ID.
- `aws_auth_mount` (String) AWS auth mount. Defaults to "aws".
- `aws_auth_region` (String) Sign the AWS IAM login against this region's STS endpoint (https://sts.<region>.amazonaws.com) instead of the global one. Set it to match the sts_endpoint and sts_region configured on Vault's AWS auth mount.
- `aws_auth_role` (String) Log in with Vault's AWS IAM auth method as this Vault role, using the AWS SDK default credentials.
- `aws_auth_server_id` (String) Value for the X-Vault-AWS-IAM-Server-ID header, if the Vault role requires one.
- `key` (String) Key inside the secret's data. If unset, the whole data map is used as a JSON object.
- `mount` (String) KV v2 mount path. Defaults to "secret".
- `namespace` (String) Vault Enterprise / HCP Vault namespace. Falls back to VAULT_NAMESPACE.
- `path` (String) Secret path inside the mount, e.g. "prod/db".
- `token` (String, Sensitive) Vault token. Falls back to VAULT_TOKEN. Ignored when AppRole or AWS auth is configured.



<a id="nestedblock--source--gcp_secret_manager"></a>
### Nested Schema for `source.gcp_secret_manager`

Optional:

- `credentials` (String, Sensitive) Service account key JSON. Falls back to Application Default Credentials (GOOGLE_APPLICATION_CREDENTIALS, gcloud, workload identity).
- `json_key` (String) If the stored value is a JSON object, use only this top-level key.
- `project` (String) GCP project ID.
- `secret` (String) Secret ID in GCP Secret Manager.
- `version` (String) Version to read. Defaults to "latest".


<a id="nestedblock--source--onepassword"></a>
### Nested Schema for `source.onepassword`

Optional:

- `secret_reference` (String) A 1Password secret reference, e.g. "op://Infra/prod-db-password/password".
- `service_account_token` (String, Sensitive) 1Password Service Account token. Falls back to the OP_SERVICE_ACCOUNT_TOKEN environment variable.


<a id="nestedblock--source--vault"></a>
### Nested Schema for `source.vault`

Optional:

- `address` (String) Vault address. Falls back to VAULT_ADDR.
- `approle_mount` (String) AppRole auth mount. Defaults to "approle".
- `approle_role_id` (String) Log in with AppRole using this role ID.
- `approle_secret_id` (String, Sensitive) AppRole secret ID. Falls back to VAULT_APPROLE_SECRET_ID.
- `aws_auth_mount` (String) AWS auth mount. Defaults to "aws".
- `aws_auth_region` (String) Sign the AWS IAM login against this region's STS endpoint (https://sts.<region>.amazonaws.com) instead of the global one. Set it to match the sts_endpoint and sts_region configured on Vault's AWS auth mount.
- `aws_auth_role` (String) Log in with Vault's AWS IAM auth method as this Vault role, using the AWS SDK default credentials.
- `aws_auth_server_id` (String) Value for the X-Vault-AWS-IAM-Server-ID header, if the Vault role requires one.
- `key` (String) Key inside the secret's data. If unset, the whole data map is used as a JSON object.
- `mount` (String) KV v2 mount path. Defaults to "secret".
- `namespace` (String) Vault Enterprise / HCP Vault namespace. Falls back to VAULT_NAMESPACE.
- `path` (String) Secret path inside the mount, e.g. "prod/db".
- `token` (String, Sensitive) Vault token. Falls back to VAULT_TOKEN. Ignored when AppRole or AWS auth is configured.

## Import

Import is not supported. To bring an existing secret under management, add
the resource with the same `name`; the first apply fails because the secret
exists, so delete it first or choose a new name.

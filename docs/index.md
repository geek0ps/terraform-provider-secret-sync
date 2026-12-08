---
page_title: "Provider: secretsync"
description: |-
  Copy secrets from one store to another with Terraform: from 1Password, Bitwarden, AWS, HashiCorp Vault, GCP or Azure into AWS Secrets Manager, SSM Parameter Store, GCP, Azure, OCI, Kubernetes or GitHub Actions. Terraform state keeps only a hash of each value.
---

# secretsync Provider

The secretsync provider copies secrets from the store you treat as the source
of truth into the places your workloads read them from. A typical use is
keeping database passwords in 1Password or HashiCorp Vault and pushing them
into **AWS Secrets Manager** for ECS tasks, EKS pods and Lambda functions,
without anyone copying values by hand.

Each copy is one resource. Its `source` block says where to read the value,
and the resource's own attributes say where to write it. Terraform state never
holds the value, only a SHA-256 hash of it.

## Example Usage

```terraform
terraform {
  required_providers {
    secretsync = {
      source  = "geek0ps/secretsync"
      version = "~> 0.4"
    }
  }
}

# The provider block takes no arguments. Each resource, and each source
# inside it, authenticates on its own, using its attributes or that
# service's standard environment variables and credential chain.
provider "secretsync" {}
```

A complete sync, reading from 1Password and writing to AWS Secrets Manager:

```terraform
resource "secretsync_aws_secret" "db" {
  name   = "prod/db/password"
  region = "eu-west-2"

  source {
    onepassword {
      secret_reference = "op://Infra/prod-db/password"
    }
  }
}
```

The provider block takes no arguments. Each resource and each source
authenticates on its own, using the attributes you set or that service's usual
environment variables and credential chain. This is what lets one resource
read from one cloud or account and write to another.

## How a sync works

1. **Plan.** Terraform calls `Read()`, which resolves the `source` block,
   hashes the value and stores the hash in `source_value_hash`. If the source
   value changed since the last apply, the plan shows an update. If the
   source can't be read (for example in a plan-only CI job without source
   credentials), the plan warns and assumes nothing changed upstream, instead
   of failing.
2. **Apply.** `Create` or `Update` resolves the source once more and writes the
   value to the destination.
3. **Destroy.** `Delete` removes the secret from the destination. Where the
   destination supports it (AWS Secrets Manager, Azure Key Vault, OCI Vault) a
   recovery window or soft delete applies. The source is never changed.

Because the provider never reads the destination back, it is **push-only**:

- Rotating a secret in the source is picked up on the next `terraform plan`,
  with no change to your configuration.
- Editing or deleting the copy directly in the destination is **not**
  detected. The next change to the source overwrites it.
- `terraform import` is not supported.

-> Don't turn on rotation in the destination (for example Secrets Manager
rotation Lambdas) for secrets managed here. Rotate in the source instead,
or the two will overwrite each other.

## Destinations

| Resource | Writes to |
|---|---|
| [`secretsync_aws_secret`](https://registry.terraform.io/providers/geek0ps/secretsync/latest/docs/resources/aws_secret) | AWS Secrets Manager |
| [`secretsync_aws_ssm_parameter`](https://registry.terraform.io/providers/geek0ps/secretsync/latest/docs/resources/aws_ssm_parameter) | AWS Systems Manager Parameter Store (SecureString) |
| [`secretsync_gcp_secret`](https://registry.terraform.io/providers/geek0ps/secretsync/latest/docs/resources/gcp_secret) | Google Cloud Secret Manager |
| [`secretsync_azure_secret`](https://registry.terraform.io/providers/geek0ps/secretsync/latest/docs/resources/azure_secret) | Azure Key Vault |
| [`secretsync_oci_secret`](https://registry.terraform.io/providers/geek0ps/secretsync/latest/docs/resources/oci_secret) | Oracle Cloud Infrastructure Vault |
| [`secretsync_kubernetes_secret`](https://registry.terraform.io/providers/geek0ps/secretsync/latest/docs/resources/kubernetes_secret) | A Kubernetes Secret |
| [`secretsync_github_actions_secret`](https://registry.terraform.io/providers/geek0ps/secretsync/latest/docs/resources/github_actions_secret) | A GitHub Actions repository or environment secret |

## Sources

Every resource has the same `source` block. Set exactly one of these:

| Block | Reads from |
|---|---|
| `onepassword` | 1Password, by secret reference (`op://vault/item/field`) |
| `bitwarden` | Bitwarden Secrets Manager, by secret ID |
| `aws_secretsmanager` | AWS Secrets Manager, in any account or region |
| `aws_ssm` | AWS SSM Parameter Store, in any account or region |
| `vault` | HashiCorp Vault KV version 2 |
| `gcp_secret_manager` | Google Cloud Secret Manager |
| `azure_key_vault` | Azure Key Vault |
| `fields` | Several of the above, plus fixed and templated values, combined into one JSON object |

The [Sources guide](https://registry.terraform.io/providers/geek0ps/secretsync/latest/docs/guides/sources) covers each one with its authentication
options, and [Combining values with fields](https://registry.terraform.io/providers/geek0ps/secretsync/latest/docs/guides/fields-and-templates)
covers `fields`.

## Authentication

| Service | Credentials, in order of precedence |
|---|---|
| AWS (sources and destinations) | `assume_role_arn` on top of: `profile` attribute, then the AWS SDK default chain (`AWS_*` environment variables, `AWS_PROFILE`, SSO, IRSA, EKS Pod Identity, ECS task role, EC2 instance role) |
| 1Password | `service_account_token`, then `OP_SERVICE_ACCOUNT_TOKEN` |
| Bitwarden | `access_token`, then `BWS_ACCESS_TOKEN`. The [`bws` CLI](https://bitwarden.com/help/secrets-manager-cli/) must be on `PATH` |
| HashiCorp Vault | AppRole (`approle_role_id`), then AWS IAM auth (`aws_auth_role`), then `token` / `VAULT_TOKEN` |
| Google Cloud | `credentials` JSON, then Application Default Credentials (`GOOGLE_APPLICATION_CREDENTIALS`, `gcloud auth application-default login`, workload identity) |
| Azure | `DefaultAzureCredential`: `AZURE_*` environment variables, workload identity, managed identity, then `az login` |
| OCI | `~/.oci/config` (`config_file_profile`), then instance principal |
| Kubernetes | `kubeconfig_path` / `KUBECONFIG` / `~/.kube/config` with `kubeconfig_context`, then in-cluster config |
| GitHub | `token`, then `GITHUB_TOKEN` |

## What ends up in Terraform state

- The secret value: **never**. Only `source_value_hash`, a SHA-256 hash of it.
- Anything you set as an attribute, including `service_account_token`,
  `access_token`, Vault `token` and `approle_secret_id`, GCP `credentials` and
  the GitHub `token`. These are marked sensitive, so they are hidden in plan
  output, but they are still written to state in plain text.

~> Prefer environment variables, or short-lived credentials such as OIDC,
IRSA and AppRole, over putting tokens in attributes. Keep state in an
encrypted backend (for example S3 with SSE-KMS) either way.

A hash of a short or guessable value can be brute-forced. Treat state as
sensitive even though it holds no secret values.

## Moving from geek0ps/secret-sync

Versions up to 0.3.2 were published as `geek0ps/secret-sync`. Resource names
and arguments are unchanged; change `source` to `"geek0ps/secretsync"`, run
`terraform init -upgrade`, then:

```sh
terraform state replace-provider registry.terraform.io/geek0ps/secret-sync registry.terraform.io/geek0ps/secretsync
```

## Guides

- [Getting started on AWS](https://registry.terraform.io/providers/geek0ps/secretsync/latest/docs/guides/getting-started)
- [Sources](https://registry.terraform.io/providers/geek0ps/secretsync/latest/docs/guides/sources)
- [Combining values with fields](https://registry.terraform.io/providers/geek0ps/secretsync/latest/docs/guides/fields-and-templates)
- [Syncing across AWS accounts](https://registry.terraform.io/providers/geek0ps/secretsync/latest/docs/guides/cross-account-aws)
- [Running in CI](https://registry.terraform.io/providers/geek0ps/secretsync/latest/docs/guides/running-in-ci)

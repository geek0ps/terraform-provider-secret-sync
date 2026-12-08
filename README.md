# terraform-provider-secretsync

Keep one secret store as the source of truth and let Terraform copy secrets to wherever your workloads read them: **AWS Secrets Manager** and **SSM Parameter Store** for ECS, EKS and Lambda, plus GCP Secret Manager, Azure Key Vault, OCI Vault, Kubernetes Secrets and GitHub Actions secrets. Read from 1Password, Bitwarden, AWS Secrets Manager, SSM, HashiCorp Vault, GCP Secret Manager or Azure Key Vault, across accounts and clouds. No copying values by hand and no secret values in your Terraform code. State keeps only a hash of each synced value.

[![Terraform Registry](https://img.shields.io/badge/registry-geek0ps%2Fsecretsync-7B42BC?logo=terraform)](https://registry.terraform.io/providers/geek0ps/secretsync/latest)

![Seven sources (1Password, Bitwarden, AWS Secrets Manager, SSM Parameter Store, HashiCorp Vault, GCP Secret Manager, Azure Key Vault) are read by terraform apply, which pushes into AWS Secrets Manager or SSM Parameter Store (optionally with a KMS key) for ECS, EKS, Lambda and apps, or into GCP, Azure, OCI, Kubernetes and GitHub Actions](images/architecture.svg)

Each sync is one resource block. It says where to read the secret from (a `source` block) and where to write it (the resource's own attributes), and does the read-then-write in one Create/Update. Terraform state holds a hash of the value, never the value itself.

## Documentation

Full documentation is on the [Terraform Registry](https://registry.terraform.io/providers/geek0ps/secretsync/latest/docs):

| Guide | Covers |
|---|---|
| [Getting started on AWS](https://registry.terraform.io/providers/geek0ps/secretsync/latest/docs/guides/getting-started) | 1Password → Secrets Manager → an ECS task, end to end |
| [Sources](https://registry.terraform.io/providers/geek0ps/secretsync/latest/docs/guides/sources) | Every source, with its authentication options |
| [Combining values with fields](https://registry.terraform.io/providers/geek0ps/secretsync/latest/docs/guides/fields-and-templates) | One secret from several stores, literals and templates |
| [Syncing across AWS accounts](https://registry.terraform.io/providers/geek0ps/secretsync/latest/docs/guides/cross-account-aws) | `assume_role_arn`, with the reader and writer IAM roles |
| [Running in CI](https://registry.terraform.io/providers/geek0ps/secretsync/latest/docs/guides/running-in-ci) | Scheduled GitHub Actions runs with OIDC to AWS |

Each resource page lists what the resource does on create, update and destroy, the IAM or RBAC permissions it needs, and how workloads read the result.

## Installation

```hcl
terraform {
  required_providers {
    secretsync = {
      source  = "geek0ps/secretsync"
      version = "~> 0.4"
    }
  }
}
```

```hcl
resource "secretsync_aws_secret" "db" {
  name   = "prod/db/password"
  region = "us-east-1"

  source {
    onepassword {
      secret_reference = "op://Infra/prod-db-password/password"
    }
  }
}
```

## Moving from `geek0ps/secret-sync`

Up to v0.3.2 this provider was published as `geek0ps/secret-sync`. From v0.4.0 it is `geek0ps/secretsync`, so the Registry address matches the `secretsync_` resource names. Resource names and arguments are unchanged. To move:

1. Change `source` in `required_providers` to `"geek0ps/secretsync"` and `version` to `"~> 0.4"`.
2. Run `terraform init -upgrade`.
3. Point existing state at the new address:

   ```sh
   terraform state replace-provider registry.terraform.io/geek0ps/secret-sync registry.terraform.io/geek0ps/secretsync
   ```

4. Run `terraform plan`. Kubernetes Secrets show their `app.kubernetes.io/managed-by` label changing to `terraform-secretsync` on the next update; nothing else changes.

## Important: push-only against the destination, but source changes still propagate

The resources never call the destination just to check for drift: `Read()`
doesn't compare against what's actually stored there. Practically:

- If someone edits or deletes the secret directly in the destination (AWS
  console, `kubectl`, GitHub settings), Terraform will **not** notice or
  revert it on the next plan.
- There is no `terraform import` support in this version.

They *do*, however, re-resolve the `source` block on every `Read()` and store
a hash of the resolved value (`source_value_hash`, never the value itself) in
state. So if the source secret changes, even though the reference in your
config stayed the same, the next `terraform plan` shows that hash changing
and pushes the new value. This is what makes "one block does everything"
still pick up upstream rotations without polling the destination.

## Source block (embedded in every resource)

Every resource's `source { ... }` block takes exactly one of:

| Option | Reads from | Auth |
|---|---|---|
| `onepassword` | 1Password, via a secret reference (`op://vault/item/field`) | `service_account_token`, else `OP_SERVICE_ACCOUNT_TOKEN` |
| `bitwarden` | Bitwarden Secrets Manager, by secret UUID | `access_token`, else `BWS_ACCESS_TOKEN`. Needs the [`bws` CLI](https://bitwarden.com/help/secrets-manager-cli/) on `PATH` |
| `aws_secretsmanager` | AWS Secrets Manager, by name or ARN (`version_stage` optional) | AWS SDK default chain, optional `region`, `profile` and `assume_role_arn` |
| `aws_ssm` | SSM Parameter Store, decrypting SecureString | same as above |
| `vault` | HashiCorp Vault KV v2 (`mount`, `path`, optional `key`) | AppRole (`approle_role_id` + `approle_secret_id` or `VAULT_APPROLE_SECRET_ID`), AWS IAM auth (`aws_auth_role`, signed with your AWS credentials), or `token` / `VAULT_TOKEN`. `address` falls back to `VAULT_ADDR`, `namespace` to `VAULT_NAMESPACE` |
| `gcp_secret_manager` | GCP Secret Manager (`project`, `secret`, `version` default `latest`) | Application Default Credentials, or a `credentials` JSON |
| `azure_key_vault` | Azure Key Vault (`vault_url`, `name`, optional `version`) | `DefaultAzureCredential` (env vars, managed identity, `az login`) |
| `fields` map | Several named values, each independently resolved | see below |

The cloud sources take an optional `json_key`: when the stored value is a
JSON object, only that key is used. Vault's `key` does the same for a KV
entry; without it the whole entry is used as JSON.

`fields` is for secrets that need more than one key — e.g. a database
credentials secret with both a `username` and `password`, potentially pulled
from different 1Password items, or from a mix of stores. The
resolved fields are combined into one JSON object and that JSON is what gets
pushed as the secret's content:

```hcl
resource "secretsync_aws_secret" "db_credentials" {
  name   = "prod/db/credentials"
  region = "us-east-1"

  source {
    fields = {
      username = { onepassword = { secret_reference = "op://Infra/prod-db/username" } }
      password = { onepassword = { secret_reference = "op://Infra/prod-db/password" } }
      api_key  = { bitwarden   = { secret_id = "00000000-0000-0000-0000-000000000000" } }
    }
  }
}
# pushes {"username": "...", "password": "...", "api_key": "..."}
```

See `examples/resources/secretsync_aws_secret/resource_combined_fields.tf`.

### `fields`: `literal` and `template`

Each entry in `fields` sets exactly one source (any of the options in the
table above), `literal`, or `template`:

| Field kind | What it does |
|---|---|
| `literal` | A static string, used as-is — no lookup. For config values that aren't secrets at all (a topic name, a protocol string). |
| `template` | A string built from other fields **already resolved in the same `fields` map**, using `${name}` placeholders. |

```hcl
source {
  fields = {
    kafka_username = { onepassword = { secret_reference = "op://Infra/kafka/username" } }
    kafka_password = { onepassword = { secret_reference = "op://Infra/kafka/password" } }
    security_protocol = { literal = "SASL_PLAINTEXT" }
    sasl_jaas_config = {
      template = "org.apache.kafka.common.security.scram.ScramLoginModule required username=\"$${kafka_username}\" password=\"$${kafka_password}\";"
    }
  }
}
```

**Escaping note:** `${...}` is also Terraform's own string-interpolation
syntax. Write `$${name}` (doubled `$`) in your `.tf` file so Terraform passes
a literal `${name}` through to the provider instead of trying to resolve it
itself as a Terraform expression.

A `template` field can only reference source or `literal` fields in the
same map — referencing another `template` field is an error
(resolution happens in two passes specifically to make this deterministic,
not dependent on map ordering).

See `examples/resources/secretsync_aws_secret/resource_template_field.tf`.

## Resources

| Name | Writes to | Auth |
|---|---|---|
| `secretsync_aws_secret` | AWS Secrets Manager | AWS SDK v2 default chain (env vars, profile, IRSA); optional `region`, `profile`, `assume_role_arn` |
| `secretsync_aws_ssm_parameter` | SSM Parameter Store, as a SecureString (optional `kms_key_id`, `tier`) | same as above |
| `secretsync_gcp_secret` | GCP Secret Manager (adds a version per change, disables the previous one by default) | Application Default Credentials, or a `credentials` JSON |
| `secretsync_azure_secret` | Azure Key Vault | `DefaultAzureCredential` (env vars, managed identity, `az login`) |
| `secretsync_oci_secret` | OCI Vault | `~/.oci/config` (optionally a named `config_file_profile`), falling back to instance principal auth |
| `secretsync_kubernetes_secret` | A Kubernetes Secret. A `fields` source becomes one data key per field | kubeconfig (`kubeconfig_path`, `kubeconfig_context`, `KUBECONFIG`), else in-cluster config |
| `secretsync_github_actions_secret` | A GitHub Actions repository or environment secret, encrypted with the repository's public key | `token` with Secrets write access, else `GITHUB_TOKEN` |

See `examples/` for a full example of each resource.

### Across accounts and clouds

Source and destination each have their own credentials, so a single resource
can cross AWS accounts or clouds:

```hcl
# Copy a secret from account 111111111111 (us-east-1) to 222222222222 (eu-west-2)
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

# Build a Kubernetes Secret on EKS from SSM, GCP and a template
resource "secretsync_kubernetes_secret" "db" {
  namespace          = "apps"
  name               = "db"
  kubeconfig_context = "arn:aws:eks:eu-west-2:111111111111:cluster/prod"

  source {
    fields = {
      username = { aws_ssm = { name = "/prod/db/username" } }
      password = { gcp_secret_manager = { project = "my-project", secret = "db-credentials", json_key = "password" } }
      host     = { literal = "db.internal" }
      url      = { template = "postgres://$${username}:$${password}@$${host}:5432/app" }
    }
  }
}
```

## Using it with AWS Secrets Manager

### Credentials

`secretsync_aws_secret` uses the AWS SDK for Go v2 default credential chain, so it works wherever Terraform already has AWS access:

- **Locally:** `aws sso login` with a named profile, set through the `profile` attribute or `AWS_PROFILE`.
- **CI:** a GitHub Actions OIDC role (`aws-actions/configure-aws-credentials`), with no long-lived keys.
- **In AWS:** IRSA or EKS Pod Identity for runners on EKS, an instance role on EC2, or the task role on ECS.

`region` can be set per resource, so one configuration can write the same secret to several regions. Set `assume_role_arn` to write into another account; the provider assumes that role with STS before writing.

### IAM permissions

The minimum policy for the identity running Terraform, scoped to a name prefix:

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

For `secretsync_aws_ssm_parameter`, the equivalent actions are `ssm:PutParameter`, `ssm:AddTagsToResource`, `ssm:RemoveTagsFromResource` and `ssm:DeleteParameter` on `arn:aws:ssm:*:123456789012:parameter/prod/*`. Reading from the `aws_secretsmanager` or `aws_ssm` sources needs `secretsmanager:GetSecretValue` or `ssm:GetParameter`.

If you set `kms_key_id` to a customer managed key, the same identity also needs `kms:GenerateDataKey` and `kms:Decrypt` on that key, and so does every workload that reads the secret.

### Reading the secrets from your workloads

The secret is a normal Secrets Manager secret, so every AWS-native way of reading one works:

| Workload | How it reads the secret |
|---|---|
| Amazon ECS | `secrets` in the task definition, using `valueFrom` with the secret ARN. With `fields`, you can select one JSON key: `<secret arn>:password::` |
| Amazon EKS | External Secrets Operator, or the Secrets Store CSI Driver with the AWS provider |
| AWS Lambda | The AWS Parameters and Secrets Lambda Extension, or `GetSecretValue` |
| SSM parameters | ECS `valueFrom` with the parameter ARN, the same Lambda extension, or `GetParameter` with decryption |
| Anything else | `GetSecretValue` through any AWS SDK |

Use the resource's `arn` output to wire these up in the same Terraform configuration.

### Things to know on AWS

- **Deleting keeps a recovery window.** `terraform destroy` schedules deletion with `recovery_window_in_days` (default 30, 7–30 allowed), so the secret can be restored with `aws secretsmanager restore-secret`. Set it to `0` to delete immediately. If you create a secret again under a name that's still pending deletion, the provider restores it and writes the new value, instead of failing.
- **Renaming:** changing `name` or `region` replaces the secret. The new one is created and the old one goes into its recovery window.
- **Rotation** is driven by the source. Rotate it there, and the next `terraform apply` pushes the new value. Don't enable Secrets Manager rotation on these secrets, or the two will overwrite each other.

## Building and testing locally

Once published, `terraform init` pulls this provider straight from the
registry using the `source` address above — no local setup needed. For
working on the provider itself, build the binary and point Terraform at it
directly instead of a published release:

```sh
go build -o terraform-provider-secretsync .
```

Add a `dev_overrides` block to `~/.terraformrc` (or a project-local rc file,
see `test/dev.tfrc` for an example):

```hcl
provider_installation {
  dev_overrides {
    "geek0ps/secretsync" = "/path/to/terraform-secrets-sync"
  }
  direct {}
}
```

Then run `go build -o terraform-provider-secretsync .` before each
`terraform plan`/`apply` — no `terraform init` needed while overrides are
active. `make install` is also available to copy the binary into a local
filesystem-mirror location instead, if you'd rather test through a real
`terraform init` without touching `~/.terraformrc`.

## Publishing a new release

1. Regenerate docs if the schema, examples or `templates/` changed, and commit the result:
   `tfplugindocs generate --provider-name secretsync --rendered-provider-name secretsync`.
   `docs/` is generated: edit `templates/` (page text and guides), `examples/` (HCL)
   or the schema descriptions in `internal/provider/`, never `docs/` directly.
2. Bump the version and tag it: `git tag v0.4.0 && git push origin v0.4.0`.
3. The `Release` GitHub Actions workflow (`.github/workflows/release.yml`)
   runs GoReleaser, cross-compiles for all supported platforms, and signs the
   checksums file with the GPG key configured via the `GPG_PRIVATE_KEY`/
   `PASSPHRASE` repository secrets.
4. On the [Terraform Registry](https://registry.terraform.io), publish (or
   let it auto-sync, if already linked) the new version. First-time setup
   needs the GPG public key added under your registry account settings.
   The registry renders docs from the `docs/` folder in the tagged release —
   docs added after a tag was already published won't retroactively show up
   on that version, only on the next one.

## Known limitations / follow-ups

- Bitwarden access goes through the `bws` CLI rather than the official Go
  SDK, to avoid that SDK's per-platform native library dependency and keep
  this provider a single static Go binary.
- No `Import` support.
- Before v0.3.1, changing `name` or `vault_url` on `secretsync_azure_secret` wrote a second secret and left the old one behind, and changing `secret_name`, `compartment_id`, `vault_id` or `key_id` on `secretsync_oci_secret` did nothing. They now replace the secret. Existing resources need no migration.
- Before v0.2.0, `terraform destroy` deleted secrets with no recovery window, and renaming a secret failed. After upgrading, the first plan shows an in-place update that sets `recovery_window_in_days = 30` on each existing secret. Applying it rewrites the same value.
- Unit tests cover `fields`/`literal`/`template` resolution, the AWS
  delete, restore and replace behaviour, the Vault and GCP sources against
  fake HTTP servers, the GCP and GitHub destinations (GitHub's sealed-box
  encryption is checked by decrypting), and the Kubernetes destination with a
  fake clientset. There are no acceptance tests against live clouds.
- `secretsync_aws_ssm_parameter` refuses to take over a parameter that
  already exists; delete it by hand first. `secretsync_gcp_secret`
  does adopt an existing secret with the same ID.
- Release builds cover macOS, Linux and Windows on amd64 and arm64. Linux builds need glibc 2.17 or later (Alpine/musl is not supported), because the 1Password SDK uses cgo.

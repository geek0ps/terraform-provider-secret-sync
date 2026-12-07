# terraform-provider-secret-sync

Keep 1Password or Bitwarden as the source of truth for secrets, and let Terraform push them into **AWS Secrets Manager** for your ECS tasks, EKS workloads and Lambda functions. No copying values by hand and no secret values in your Terraform code. State keeps only a hash of each synced value. Azure Key Vault and OCI Vault are supported too.

[![Terraform Registry](https://img.shields.io/badge/registry-geek0ps%2Fsecret--sync-7B42BC?logo=terraform)](https://registry.terraform.io/providers/geek0ps/secret-sync/latest)

![1Password and Bitwarden feed terraform apply, which pushes secrets into AWS Secrets Manager (optionally encrypted with a KMS key), where ECS, EKS, Lambda and applications read them](images/architecture.svg)

Each sync is one resource block. It says where to read the secret from (a `source` block) and where to write it (the resource's own attributes), and does the read-then-write in one Create/Update. Terraform state holds a hash of the value, never the value itself.

The full schema reference is on the [Terraform Registry](https://registry.terraform.io/providers/geek0ps/secret-sync/latest/docs), generated from `docs/` with [`tfplugindocs`](https://github.com/hashicorp/terraform-plugin-docs). Run `tfplugindocs generate --provider-name secretsync` after any schema change, and commit the result before tagging a release.

## Installation

```hcl
terraform {
  required_providers {
    secretsync = {
      source  = "geek0ps/secret-sync"
      version = "~> 0.1"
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

## Important: push-only against the destination, but source changes still propagate

The three resources (`secretsync_aws_secret`, `secretsync_azure_secret`,
`secretsync_oci_secret`) never call AWS/Azure/OCI just to check for drift —
`Read()` doesn't compare against what's actually stored there. Practically:

- If someone edits or deletes the secret directly in the AWS/Azure/OCI
  console, Terraform will **not** notice or revert it on the next plan.
- There is no `terraform import` support in this version.

They *do*, however, re-resolve the `source` block on every `Read()` and store
a hash of the resolved value (`source_value_hash`, never the value itself) in
state. So if the underlying 1Password/Bitwarden secret changes — even though
`secret_reference`/`secret_id` in your config stayed the same — the next
`terraform plan` will show that hash changing and push the new value. This is
what makes "one block does everything" still pick up upstream rotations
without needing to poll the cloud destination.

## Source block (embedded in every resource)

Every resource's `source { ... }` block takes exactly one of:

| Option | Reads from | Auth |
|---|---|---|
| `onepassword` block | 1Password, via a secret reference (`op://vault/item/field`) | `service_account_token` attribute, else `OP_SERVICE_ACCOUNT_TOKEN` |
| `bitwarden` block | Bitwarden Secrets Manager, by secret UUID | `access_token` attribute, else `BWS_ACCESS_TOKEN`. Requires the [`bws` CLI](https://bitwarden.com/help/secrets-manager-cli/) on `PATH` |
| `fields` map | Several named values, each independently resolved | see below |

`fields` is for secrets that need more than one key — e.g. a database
credentials secret with both a `username` and `password`, potentially pulled
from different 1Password items, or from a mix of 1Password and Bitwarden. The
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

Each entry in `fields` sets exactly one of `onepassword`, `bitwarden`,
`literal`, or `template`:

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

A `template` field can only reference `onepassword`/`bitwarden`/`literal`
fields in the same map — referencing another `template` field is an error
(resolution happens in two passes specifically to make this deterministic,
not dependent on map ordering).

See `examples/resources/secretsync_aws_secret/resource_template_field.tf`.

## Resources

| Name | Writes to | Auth |
|---|---|---|
| `secretsync_aws_secret` | AWS Secrets Manager | default AWS SDK v2 credential chain (env vars, shared config/profile, IRSA); optional `profile`/`region` attributes |
| `secretsync_azure_secret` | Azure Key Vault | `azidentity.DefaultAzureCredential` (env vars, managed identity, `az login`) |
| `secretsync_oci_secret` | OCI Vault | `~/.oci/config` (optionally a named `config_file_profile`), falling back to instance principal auth if no config file is found |

See `examples/` for a full example of each resource.

## Using it with AWS Secrets Manager

### Credentials

`secretsync_aws_secret` uses the AWS SDK for Go v2 default credential chain, so it works wherever Terraform already has AWS access:

- **Locally:** `aws sso login` with a named profile, set through the `profile` attribute or `AWS_PROFILE`.
- **CI:** a GitHub Actions OIDC role (`aws-actions/configure-aws-credentials`), with no long-lived keys.
- **In AWS:** IRSA or EKS Pod Identity for runners on EKS, an instance role on EC2, or the task role on ECS.

`region` can be set per resource, so one configuration can write the same secret to several regions.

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
        "secretsmanager:TagResource",
        "secretsmanager:DeleteSecret"
      ],
      "Resource": "arn:aws:secretsmanager:*:123456789012:secret:prod/*"
    }
  ]
}
```

If you set `kms_key_id` to a customer managed key, the same identity also needs `kms:GenerateDataKey` and `kms:Decrypt` on that key, and so does every workload that reads the secret.

### Reading the secrets from your workloads

The secret is a normal Secrets Manager secret, so every AWS-native way of reading one works:

| Workload | How it reads the secret |
|---|---|
| Amazon ECS | `secrets` in the task definition, using `valueFrom` with the secret ARN. With `fields`, you can select one JSON key: `<secret arn>:password::` |
| Amazon EKS | External Secrets Operator, or the Secrets Store CSI Driver with the AWS provider |
| AWS Lambda | The AWS Parameters and Secrets Lambda Extension, or `GetSecretValue` |
| Anything else | `GetSecretValue` through any AWS SDK |

Use the resource's `arn` output to wire these up in the same Terraform configuration.

### Things to know on AWS

- **Deleting keeps a recovery window.** `terraform destroy` schedules deletion with `recovery_window_in_days` (default 30, 7–30 allowed), so the secret can be restored with `aws secretsmanager restore-secret`. Set it to `0` to delete immediately. If you create a secret again under a name that's still pending deletion, the provider restores it and writes the new value, instead of failing.
- **Renaming:** changing `name` or `region` replaces the secret. The new one is created and the old one goes into its recovery window.
- **Rotation** is driven by the source. Rotate in 1Password or Bitwarden, and the next `terraform apply` pushes the new value. Don't enable Secrets Manager rotation on these secrets, or the two will overwrite each other.

## Building and testing locally

Once published, `terraform init` pulls this provider straight from the
registry using the `source` address above — no local setup needed. For
working on the provider itself, build the binary and point Terraform at it
directly instead of a published release:

```sh
go build -o terraform-provider-secret-sync .
```

Add a `dev_overrides` block to `~/.terraformrc` (or a project-local rc file,
see `test/dev.tfrc` for an example):

```hcl
provider_installation {
  dev_overrides {
    "geek0ps/secret-sync" = "/path/to/terraform-secrets-sync"
  }
  direct {}
}
```

Then run `go build -o terraform-provider-secret-sync .` before each
`terraform plan`/`apply` — no `terraform init` needed while overrides are
active. `make install` is also available to copy the binary into a local
filesystem-mirror location instead, if you'd rather test through a real
`terraform init` without touching `~/.terraformrc`.

## Publishing a new release

1. Regenerate docs if the schema changed, and commit the result:
   `tfplugindocs generate --provider-name secretsync --rendered-provider-name secretsync`.
2. Bump the version and tag it: `git tag v0.2.0 && git push origin v0.2.0`.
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
- Before v0.2.0, `terraform destroy` deleted secrets with no recovery window, and renaming a secret failed. After upgrading, the first plan shows an in-place update that sets `recovery_window_in_days = 30` on each existing secret. Applying it rewrites the same value.
- Unit tests cover the `fields`/`literal`/`template` resolution logic
  (`internal/provider/source_test.go`) and the AWS delete, restore and
  replace behaviour (`internal/provider/aws_secret_resource_test.go`), but there are no acceptance tests
  against live backends — none of the four backends have credentials
  available in this repo's environment to test against.
- Release builds are `linux/amd64` only for now (see `.goreleaser.yml`): the
  1Password SDK refuses to cross-compile under `CGO_ENABLED=0`, so broadening
  platform coverage needs either `goreleaser-cross` or a native-runner build
  matrix.

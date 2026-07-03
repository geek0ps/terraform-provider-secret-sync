# terraform-provider-secretsync

A Terraform provider that reads secrets out of 1Password and Bitwarden Secrets
Manager and pushes them into AWS Secrets Manager, Azure Key Vault, and OCI
Vault. Each sync is a single resource block: it carries both where to read
the secret from (a `source` block) and where to write it to (the resource's
own attributes), and does the read-then-write in one Create/Update.

## Installation

```hcl
terraform {
  required_providers {
    secretsync = {
      source  = "jomoleye-gresham/secretsync"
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
| `fields` map | Several named values, each independently from its own `onepassword` or `bitwarden` | same as above, per field |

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

## Resources

| Name | Writes to | Auth |
|---|---|---|
| `secretsync_aws_secret` | AWS Secrets Manager | default AWS SDK v2 credential chain (env vars, shared config/profile, IRSA); optional `profile`/`region` attributes |
| `secretsync_azure_secret` | Azure Key Vault | `azidentity.DefaultAzureCredential` (env vars, managed identity, `az login`) |
| `secretsync_oci_secret` | OCI Vault | `~/.oci/config` (optionally a named `config_file_profile`), falling back to instance principal auth if no config file is found |

See `examples/` for a full example of each resource.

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
    "jomoleye-gresham/secretsync" = "/path/to/terraform-secrets-sync"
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

1. Bump the version and tag it: `git tag v0.1.0 && git push origin v0.1.0`.
2. The `Release` GitHub Actions workflow (`.github/workflows/release.yml`)
   runs GoReleaser, cross-compiles for all supported platforms, and signs the
   checksums file with the GPG key configured via the `GPG_PRIVATE_KEY`/
   `PASSPHRASE` repository secrets.
3. On the [Terraform Registry](https://registry.terraform.io), publish (or
   let it auto-sync, if already linked) the new version. First-time setup
   needs the GPG public key added under your registry account settings.

## Known limitations / follow-ups

- Bitwarden access goes through the `bws` CLI rather than the official Go
  SDK, to avoid that SDK's per-platform native library dependency and keep
  this provider a single static Go binary.
- No `Import` support.
- No unit/acceptance tests yet — none of the four backends have credentials
  available in this repo's environment to test against.

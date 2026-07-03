# terraform-provider-secretsync

A Terraform provider that reads secrets out of 1Password and Bitwarden Secrets
Manager and pushes them into AWS Secrets Manager, Azure Key Vault, and OCI
Vault. Each sync is a single resource block: it carries both where to read
the secret from (a `source` block) and where to write it to (the resource's
own attributes), and does the read-then-write in one Create/Update.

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

This provider is not published to a registry. Build it and point Terraform at
the local binary via a filesystem mirror:

```sh
make install
```

This builds the binary and copies it to
`~/.terraform.d/plugins/local/gresham/secretsync/0.1.0/linux_amd64/`.

Then, in any Terraform config using `source = "local/gresham/secretsync"`
(see `examples/provider/provider.tf`), run `terraform init` — Terraform will
pick up the local mirror automatically without needing a `dev_overrides`
block, since it's a real (if local) filesystem-mirror provider install.

If you're iterating on the provider itself and want changes to take effect
without re-running `make install` each time, use a `dev_overrides` block
instead. Add to `~/.terraformrc`:

```hcl
provider_installation {
  dev_overrides {
    "local/gresham/secretsync" = "/home/julius/gresham/terraform-secrets-sync"
  }
  direct {}
}
```

Then run `go build -o terraform-provider-secretsync .` before each
`terraform plan`/`apply` — no `terraform init` needed while overrides are
active.

## Known limitations / follow-ups

- Bitwarden access goes through the `bws` CLI rather than the official Go
  SDK, to avoid that SDK's per-platform native library dependency and keep
  this provider a single static Go binary.
- No `Import` support.
- No unit/acceptance tests yet — none of the four backends have credentials
  available in this repo's environment to test against.

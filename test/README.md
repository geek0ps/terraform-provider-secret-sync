# Manual test: 1Password → AWS Secrets Manager

Exercises `secretsync_aws_secret` end-to-end: it reads a real secret out of
1Password (via its embedded `source` block) and pushes it into AWS Secrets
Manager, in one resource. AWS Secrets Manager needs no pre-provisioned
vault/key, unlike Azure Key Vault or OCI Vault, so it's the cheapest resource
to test against.

Note: `terraform plan` alone does **not** call into 1Password or AWS —
resolving the source only happens in `Create()`/`Update()`, which only run on
`apply`. To actually test your token, you need to `apply`.

## 1. Build the provider

```sh
cd /home/julius/gresham/terraform-secrets-sync
go build -o terraform-provider-secret-sync .
```

(If Go isn't on your PATH: `export PATH=/home/julius/.local/go/bin:$PATH` — it
was installed there since there's no system Go on this machine.)

## 2. Point Terraform at your local build

```sh
cd test
export TF_CLI_CONFIG_FILE="$(pwd)/dev.tfrc"
```

## 3. Set your 1Password token

```sh
export OP_SERVICE_ACCOUNT_TOKEN="ops_..."
```

Deliberately not stored in any file here — keeps it out of `terraform.tfvars`
and out of state.

## 4. Fill in which secret to resolve

```sh
cp terraform.tfvars.example terraform.tfvars
```

Edit `terraform.tfvars` and set `secret_reference` to a real
`op://VaultName/ItemName/field` in your 1Password account that the service
account has access to.

## 5. Apply it

```sh
terraform apply
```

How to read the result:

- **Error mentions "Unable to Resolve Source" or 1Password** — the token or
  `secret_reference` is wrong; AWS was never contacted.
- **Error mentions "Unable to Create AWS Secret" / AWS credentials/region** —
  1Password worked. You just don't have AWS credentials configured in this
  shell (expected if you haven't set those up yet). That's still a pass for
  the 1Password half of the test.
- **Success** — both halves worked. Check `terraform output arn` for the
  created secret's ARN.

## 6. Clean up

If it succeeded, this force-deletes the secret from AWS (see the repo root
README's push-only/destroy behavior):

```sh
terraform destroy
rm -rf .terraform terraform.tfstate* terraform.tfvars
```

## Testing combined fields (multiple values in one secret)

`main.tf` also has a `secretsync_aws_secret.combined` resource that's only
created once you set both `combined_username_reference` and
`combined_password_reference` in `terraform.tfvars` (see
`terraform.tfvars.example` — leave either one commented out and this resource
is skipped, `count = 0`). Point them at two different fields (they can be on
the same 1Password item, or two different items):

```hcl
combined_username_reference = "op://VaultName/ItemName/username"
combined_password_reference = "op://VaultName/ItemName/password"
```

Then `terraform apply` again. On success, this pushes one secret whose
content is the JSON object `{"username": "...", "password": "..."}`. Confirm
with:

```sh
terraform output combined_arn
aws secretsmanager get-secret-value --secret-id "$(terraform output -raw combined_arn)" \
  --query SecretString --output text --region us-east-1
```

To also mix in a Bitwarden field (needs the `bws` CLI installed and
`BWS_ACCESS_TOKEN` exported), edit the `fields` map in `main.tf` directly —
see `examples/resources/secretsync_aws_secret/resource_combined_fields.tf` at
the repo root for the syntax.

## Next: Azure or OCI instead

Swap the `secretsync_aws_secret` block in `main.tf` for
`secretsync_azure_secret` or `secretsync_oci_secret` (see `examples/` at the
repo root) once you have a real Key Vault or OCI Vault+KMS key to point at.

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

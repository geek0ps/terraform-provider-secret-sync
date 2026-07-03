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

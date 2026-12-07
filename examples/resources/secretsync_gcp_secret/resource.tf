# Mirror an AWS Secrets Manager secret into GCP Secret Manager, pinned to
# one region. Each change adds a new version and disables the previous one.
resource "secretsync_gcp_secret" "db_credentials" {
  project   = "my-project"
  secret_id = "db-credentials"
  locations = ["europe-west2"]

  labels = {
    managed-by = "terraform"
  }

  source {
    aws_secretsmanager {
      secret_id = "prod/db/credentials"
      region    = "eu-west-2"
    }
  }
}

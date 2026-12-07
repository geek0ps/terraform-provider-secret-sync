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

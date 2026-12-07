# Push a value from HashiCorp Vault into SSM Parameter Store as a
# SecureString encrypted with your own KMS key.
resource "secretsync_aws_ssm_parameter" "db_password" {
  name       = "/prod/db/password"
  kms_key_id = "alias/prod-secrets"
  region     = "eu-west-2"

  tags = {
    Environment = "prod"
  }

  source {
    vault {
      address       = "https://vault.example.com"
      mount         = "secret"
      path          = "prod/db"
      key           = "password"
      aws_auth_role = "terraform" # Vault AWS IAM auth, using your AWS credentials
    }
  }
}

# Keep a GitHub Actions environment secret in step with Azure Key Vault.
# Needs a token with Secrets write access (GITHUB_TOKEN or `token`).
resource "secretsync_github_actions_secret" "deploy_key" {
  owner       = "my-org"
  repository  = "app"
  environment = "production"
  secret_name = "DEPLOY_API_KEY"

  source {
    azure_key_vault {
      vault_url = "https://my-vault.vault.azure.net/"
      name      = "deploy-api-key"
    }
  }
}

resource "secretsync_azure_secret" "db" {
  vault_url    = "https://my-vault.vault.azure.net"
  name         = "prod-db-password"
  content_type = "text/plain"

  tags = {
    ManagedBy = "terraform-secrets-sync"
  }

  source {
    onepassword {
      secret_reference = "op://Infra/prod-db-password/password"
    }
  }
}

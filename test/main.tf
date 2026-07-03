terraform {
  required_providers {
    secretsync = {
      source = "jomoleye-gresham/secretsync"
    }
  }
}

# service_account_token is intentionally NOT set here — export
# OP_SERVICE_ACCOUNT_TOKEN in your shell instead, so the token never lands in
# a file or in Terraform state. See README.md in this directory.
provider "secretsync" {}

# resource "secretsync_aws_secret" "test" {
#   name        = var.aws_secret_name
#   description = "terraform-secrets-sync smoke test"
#   region      = var.aws_region

#   source {
#     onepassword {
#       secret_reference = var.secret_reference
#     }
#   }
# }

# Optional second resource: tests the "fields" map, which combines several
# named values into one JSON secret. Only created once you set both
# combined_username_reference and combined_password_reference in
# terraform.tfvars — see README.md.
resource "secretsync_aws_secret" "test_creds" {
  count       = var.combined_username_reference != null && var.combined_password_reference != null ? 1 : 0
  name        = var.combined_secret_name
  description = "terraform-secrets-sync smoke test: combined fields"
  region      = var.aws_region

  source {
    fields = {
      username = {
        onepassword = {
          secret_reference = var.combined_username_reference
        }
      }
      password = {
        onepassword = {
          secret_reference = var.combined_password_reference
        }
      }
    }
  }
  tags = {
    "source" = "Terraform"
  }
}

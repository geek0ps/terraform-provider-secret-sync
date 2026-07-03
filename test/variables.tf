variable "secret_reference" {
  type        = string
  description = "A 1Password secret reference to resolve, e.g. \"op://VaultName/ItemName/field\"."
}

variable "aws_secret_name" {
  type        = string
  default     = "terraform-secrets-sync/smoke-test"
  description = "Secrets Manager secret name to create. Destroying this test config force-deletes it."
}

variable "aws_region" {
  type    = string
  default = "us-east-1"
}

variable "combined_username_reference" {
  type        = string
  default     = null
  description = "1Password secret reference for the \"username\" field in the combined-fields test, e.g. \"op://VaultName/ItemName/username\". Leave null to skip that resource."
}

variable "combined_password_reference" {
  type        = string
  default     = null
  description = "1Password secret reference for the \"password\" field in the combined-fields test."
}

variable "combined_secret_name" {
  type        = string
  default     = "terraform-secrets-sync/smoke-test-combined"
  description = "Secrets Manager secret name for the combined-fields test."
}

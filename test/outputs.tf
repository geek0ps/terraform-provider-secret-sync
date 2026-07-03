# output "arn" {
#   description = "ARN of the created AWS secret. Non-sensitive — proves the push succeeded."
#   value       = secretsync_aws_secret.test.arn
# }

# output "source_value_hash" {
#   description = "Hash of the resolved 1Password value (never the value itself)."
#   value       = secretsync_aws_secret.test.source_value_hash
# }

output "combined_arn" {
  description = "ARN of the combined-fields secret, if created (see variables.tf)."
  value       = try(secretsync_aws_secret.test_creds[0].arn, null)
}

output "combined_source_value_hash" {
  description = "Hash of the combined (JSON-merged) fields value, if created."
  value       = try(secretsync_aws_secret.test_creds[0].source_value_hash, null)
}

# literal fields are static values with no lookup; template fields build a
# string from other fields already defined in the same fields map, using
# ${name} placeholders. Note the doubled `$$` below — that's Terraform's own
# string-interpolation escape, needed so Terraform passes a literal
# "${kafka_username}" through to the provider instead of trying to resolve
# it as a Terraform expression itself.
resource "secretsync_aws_secret" "kafka_client" {
  name   = "prod/kafka/client-config"
  region = "us-east-1"

  source {
    fields = {
      kafka_username = {
        onepassword = {
          secret_reference = "op://Infra/kafka/username"
        }
      }
      kafka_password = {
        onepassword = {
          secret_reference = "op://Infra/kafka/password"
        }
      }
      security_protocol = {
        literal = "SASL_PLAINTEXT"
      }
      sasl_jaas_config = {
        template = "org.apache.kafka.common.security.scram.ScramLoginModule required username=\"$${kafka_username}\" password=\"$${kafka_password}\";"
      }
    }
  }
}

# The pushed secret content is the JSON object:
# {
#   "kafka_username":     "...",
#   "kafka_password":     "...",
#   "security_protocol":  "SASL_PLAINTEXT",
#   "sasl_jaas_config":    "org.apache.kafka.common.security.scram.ScramLoginModule required username=\"...\" password=\"...\";"
# }
#
# A template field can only reference source fields (any backend) or literal
# fields in the same map, not another template field.

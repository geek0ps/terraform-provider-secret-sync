resource "secretsync_oci_secret" "db" {
  compartment_id = "ocid1.compartment.oc1..aaaaaaaaexample"
  vault_id       = "ocid1.vault.oc1..aaaaaaaaexample"
  key_id         = "ocid1.key.oc1..aaaaaaaaexample"
  secret_name    = "prod-db-password"

  source {
    onepassword {
      secret_reference = "op://Infra/prod-db-password/password"
    }
  }
}

terraform {
  required_providers {
    secretsync = {
      source = "jomoleye-gresham/secretsync"
    }
  }
}

# The provider block is normally empty. Each data source and resource
# authenticates independently against its own backend, falling back to that
# backend's standard environment variables when attributes are omitted.
provider "secretsync" {}

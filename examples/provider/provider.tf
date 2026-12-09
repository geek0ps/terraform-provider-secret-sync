terraform {
  required_providers {
    secretsync = {
      source  = "geek0ps/secret-sync"
      version = "~> 0.3"
    }
  }
}

# The provider block takes no arguments. Each resource, and each source
# inside it, authenticates on its own, using its attributes or that
# service's standard environment variables and credential chain.
provider "secretsync" {}

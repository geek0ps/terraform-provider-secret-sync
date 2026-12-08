terraform {
  required_providers {
    secretsync = {
      source  = "geek0ps/secretsync"
      version = "~> 0.4"
    }
  }
}

# The provider block takes no arguments. Each resource, and each source
# inside it, authenticates on its own, using its attributes or that
# service's standard environment variables and credential chain.
provider "secretsync" {}

terraform {
  required_version = ">= 1.7.0, < 2.0.0"

  # Partial GCS backend configuration; populated at init time via
  # deploy/terraform/envs/dev/backend.hcl (written by `make cloud-init`)
  # or explicit `-backend-config` flags in `make/cloud/tf.mk`.
  backend "gcs" {}

  required_providers {
    google = {
      source  = "hashicorp/google"
      version = "~> 6.50.0"
    }
    google-beta = {
      source  = "hashicorp/google-beta"
      version = "~> 6.50.0"
    }
    kubernetes = {
      source  = "hashicorp/kubernetes"
      version = "~> 2.38.0"
    }
    random = {
      source  = "hashicorp/random"
      version = "~> 3.9.0"
    }
  }
}

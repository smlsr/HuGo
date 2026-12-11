mock_provider "google" {}

variables {
  project_id = "demo-hugo-proj"
  region     = "us-central1"
}

run "AC1_dev_env_composes_foundation_module" {
  command = apply

  assert {
    condition     = length(output.enabled_services) == 18 && contains(output.enabled_services, "aiplatform.googleapis.com")
    error_message = "Expected dev environment to enable all 18 required GCP APIs including aiplatform.googleapis.com."
  }

  assert {
    condition     = output.vpc_name == "hugo-dev-vpc" && output.subnet_name == "hugo-dev-primary"
    error_message = "Expected dev environment VPC and primary subnet names."
  }

  assert {
    condition     = output.artifact_registry_repository_id == "hugo" && output.artifact_registry_repository_url == "us-central1-docker.pkg.dev/demo-hugo-proj/hugo"
    error_message = "Expected dev environment Artifact Registry repository hugo."
  }

  assert {
    condition     = output.kms_key_ring_name == "hugo-dev-keyring" && contains(keys(output.kms_key_ids), "data") && contains(keys(output.kms_key_ids), "tokens")
    error_message = "Expected dev environment KMS key ring and data/tokens keys."
  }
}

run "AC3_dev_env_second_plan_converges" {
  command = plan

  assert {
    condition     = output.vpc_name == "hugo-dev-vpc" && output.router_name == "hugo-dev-router" && output.nat_name == "hugo-dev-nat"
    error_message = "Expected dev environment second plan to converge cleanly."
  }
}

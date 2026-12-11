mock_provider "google" {}

variables {
  project_id = "demo-hugo-proj"
  region     = "us-central1"
  env        = "dev"
}

run "AC1_foundation_provisions_apis_network_registry_and_kms" {
  command = apply

  # All 18 GCP services from docs/spec/INFRA.md (including aiplatform.googleapis.com) enabled safely.
  assert {
    condition     = length(google_project_service.required) == 18
    error_message = "Expected all 18 GCP APIs from docs/spec/INFRA.md to be enabled."
  }

  assert {
    condition     = contains(output.enabled_services, "aiplatform.googleapis.com")
    error_message = "Expected aiplatform.googleapis.com to be included in enabled_services."
  }

  assert {
    condition = alltrue([
      for s in google_project_service.required :
      s.disable_on_destroy == false && s.disable_dependent_services == false
    ])
    error_message = "All google_project_service resources must set disable_on_destroy = false and disable_dependent_services = false."
  }

  # Custom VPC, subnet with Private Google Access + GKE secondary ranges, PSA, Router, NAT.
  assert {
    condition     = google_compute_network.main.name == "hugo-dev-vpc" && google_compute_network.main.auto_create_subnetworks == false
    error_message = "Expected custom-mode VPC named hugo-dev-vpc."
  }

  assert {
    condition     = google_compute_subnetwork.primary.private_ip_google_access == true && google_compute_subnetwork.primary.ip_cidr_range == "10.10.0.0/20"
    error_message = "Expected primary subnet with Private Google Access enabled on 10.10.0.0/20."
  }

  assert {
    condition     = output.pods_secondary_range_name == "hugo-dev-pods" && output.services_secondary_range_name == "hugo-dev-services"
    error_message = "Expected deterministic GKE secondary range names."
  }

  assert {
    condition     = google_compute_global_address.private_service_access.purpose == "VPC_PEERING" && google_compute_global_address.private_service_access.address_type == "INTERNAL" && google_compute_global_address.private_service_access.prefix_length == 16
    error_message = "Expected Private Service Access internal VPC_PEERING /16 allocation."
  }

  assert {
    condition     = google_service_networking_connection.private_service_access.service == "servicenetworking.googleapis.com" && google_service_networking_connection.private_service_access.deletion_policy != "ABANDON"
    error_message = "Expected Private Service Access connection to servicenetworking.googleapis.com without ABANDON deletion_policy so teardown removes peering before the VPC."
  }

  assert {
    condition     = google_compute_router.main.name == "hugo-dev-router" && google_compute_router_nat.main.name == "hugo-dev-nat" && google_compute_router_nat.main.nat_ip_allocate_option == "AUTO_ONLY"
    error_message = "Expected Cloud Router and Cloud NAT configured with AUTO_ONLY IP allocation."
  }

  # Artifact Registry Docker repository `hugo`.
  assert {
    condition     = google_artifact_registry_repository.hugo.repository_id == "hugo" && google_artifact_registry_repository.hugo.format == "DOCKER" && length(google_artifact_registry_repository.hugo.docker_config) == 0
    error_message = "Expected Artifact Registry Docker repository named hugo with docker_config omitted by default (allows Cosign .sig/.att tags and prevents empty dockerConfig drift)."
  }

  assert {
    condition     = output.artifact_registry_repository_url == "us-central1-docker.pkg.dev/demo-hugo-proj/hugo"
    error_message = "Expected deterministic Artifact Registry repository URL."
  }

  # Cloud KMS key ring and symmetric crypto keys `data` and `tokens`.
  assert {
    condition     = google_kms_key_ring.main.name == "hugo-dev-keyring" && length(google_kms_crypto_key.keys) == 2
    error_message = "Expected KMS key ring hugo-dev-keyring with exactly two crypto keys (data and tokens)."
  }

  assert {
    condition     = google_kms_crypto_key.keys["data"].name == "data" && google_kms_crypto_key.keys["tokens"].name == "tokens"
    error_message = "Expected KMS crypto keys named data and tokens."
  }

  assert {
    condition = alltrue([
      for k in google_kms_crypto_key.keys :
      k.purpose == "ENCRYPT_DECRYPT" && k.rotation_period == "7776000s" && k.labels["managed-by"] == "terraform" && k.labels["env"] == "dev"
    ])
    error_message = "Expected KMS crypto keys with ENCRYPT_DECRYPT purpose, 90-day rotation, and deterministic labels."
  }
}

run "AC1_second_plan_converges_with_zero_drift" {
  command = plan

  assert {
    condition     = length(google_project_service.required) == 18 && google_compute_network.main.name == "hugo-dev-vpc" && length(google_kms_crypto_key.keys) == 2
    error_message = "Expected second plan against applied state to remain converged without drift."
  }
}

run "AC2_invalid_additional_api_fails_validation_before_network" {
  command = plan

  variables {
    additional_services = ["invalid-api-name"]
  }

  expect_failures = [
    var.additional_services,
  ]
}

run "AC2_duplicate_cidrs_fail_precondition" {
  command = plan

  variables {
    primary_subnet_cidr         = "10.10.0.0/20"
    private_service_access_cidr = "10.10.0.0/20"
  }

  expect_failures = [
    google_compute_subnetwork.primary,
  ]
}

run "AC3_additional_service_merges_cleanly_with_core_apis" {
  command = plan

  variables {
    additional_services = ["cloudbuild.googleapis.com"]
  }

  assert {
    condition     = length(google_project_service.required) == 19
    error_message = "Expected additional_services to merge cleanly with the 18 required APIs."
  }
}

run "AC3_opt_in_immutable_tags_renders_docker_config" {
  command = plan

  variables {
    artifact_registry_immutable_tags = true
  }

  assert {
    condition     = length(google_artifact_registry_repository.hugo.docker_config) == 1 && google_artifact_registry_repository.hugo.docker_config[0].immutable_tags == true
    error_message = "Expected docker_config { immutable_tags = true } when artifact_registry_immutable_tags is explicitly enabled."
  }
}

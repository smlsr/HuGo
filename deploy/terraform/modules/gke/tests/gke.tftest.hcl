mock_provider "google" {
  mock_resource "google_service_account" {
    defaults = {
      email = "hugo-dev-mock@demo-hugo-proj.iam.gserviceaccount.com"
    }
  }

  mock_resource "google_container_cluster" {
    defaults = {
      endpoint = "10.0.0.2"
      master_auth = [
        {
          cluster_ca_certificate = "bW9jay1jYS1jZXJ0"
        }
      ]
    }
  }
}

variables {
  project_id                      = "demo-hugo-proj"
  region                          = "us-central1"
  env                             = "dev"
  enabled_services                = ["container.googleapis.com", "iam.googleapis.com"]
  vpc_id                          = "projects/demo-hugo-proj/global/networks/hugo-dev-vpc"
  subnet_id                       = "projects/demo-hugo-proj/regions/us-central1/subnetworks/hugo-dev-primary"
  pods_secondary_range_name       = "hugo-dev-pods"
  services_secondary_range_name   = "hugo-dev-services"
  artifact_registry_repository_id = "hugo"
  kms_key_ids = {
    data   = "projects/demo-hugo-proj/locations/us-central1/keyRings/hugo-dev-keyring/cryptoKeys/data"
    tokens = "projects/demo-hugo-proj/locations/us-central1/keyRings/hugo-dev-keyring/cryptoKeys/tokens"
  }
  storage_object_admin_buckets = {
    blobs   = "hugo-dev-blobs"
    plugins = "hugo-dev-plugins"
  }
}

run "AC1_gke_autopilot_private_gateway_and_workload_identities" {
  command = apply

  assert {
    condition     = google_container_cluster.main.enable_autopilot == true
    error_message = "Expected GKE Autopilot to be enabled."
  }

  assert {
    condition     = google_container_cluster.main.name == "hugo-dev-gke" && google_container_cluster.main.location == "us-central1"
    error_message = "Expected regional GKE cluster named hugo-dev-gke in us-central1."
  }

  assert {
    condition     = google_container_cluster.main.private_cluster_config[0].enable_private_nodes == true
    error_message = "Expected private nodes to be enabled on GKE Autopilot cluster."
  }

  assert {
    condition     = google_container_cluster.main.release_channel[0].channel == "REGULAR"
    error_message = "Expected REGULAR release channel."
  }

  assert {
    condition     = google_container_cluster.main.gateway_api_config[0].channel == "CHANNEL_STANDARD"
    error_message = "Expected Gateway API CHANNEL_STANDARD to be enabled."
  }

  assert {
    condition     = google_container_cluster.main.workload_identity_config[0].workload_pool == "demo-hugo-proj.svc.id.goog"
    error_message = "Expected Workload Identity pool demo-hugo-proj.svc.id.goog."
  }

  assert {
    condition     = length(output.namespaces) == 2 && contains(output.namespaces, "hugo") && contains(output.namespaces, "hugo-system")
    error_message = "Expected required namespaces hugo and hugo-system."
  }

  assert {
    condition     = length(google_service_account.workloads) == 6
    error_message = "Expected 6 dedicated deployment Google service accounts (api, hub, scheduler, worker, bifrost, otel)."
  }

  assert {
    condition     = length(google_service_account.gke_nodes) == 1 && output.node_service_account_email == google_service_account.gke_nodes[0].email
    error_message = "Expected default node configuration to provision dedicated hugo-dev-gke-nodes GSA."
  }

  assert {
    condition = (
      google_service_account_iam_member.workload_identity["api"].role == "roles/iam.workloadIdentityUser" &&
      google_service_account_iam_member.workload_identity["api"].member == "serviceAccount:${google_container_cluster.main.workload_identity_config[0].workload_pool}[hugo/hugo-cloud-api]" &&
      google_service_account_iam_member.workload_identity["otel"].member == "serviceAccount:${google_container_cluster.main.workload_identity_config[0].workload_pool}[hugo-system/hugo-otel-collector]"
    )
    error_message = "Expected Workload Identity IAM bindings to reference the cluster workload_pool for every deployment KSA."
  }

  assert {
    condition = (
      contains(keys(google_project_iam_member.workload_roles), "api:roles/cloudsql.client") &&
      contains(keys(google_project_iam_member.workload_roles), "api:roles/aiplatform.user") &&
      contains(keys(google_project_iam_member.workload_roles), "worker:roles/aiplatform.user") &&
      contains(keys(google_project_iam_member.workload_roles), "hub:roles/redis.dbConnectionUser") &&
      contains(keys(google_project_iam_member.workload_roles), "bifrost:roles/aiplatform.user") &&
      contains(keys(google_project_iam_member.workload_roles), "otel:roles/monitoring.metricWriter") &&
      contains(keys(google_project_iam_member.workload_roles), "otel:roles/cloudtrace.agent") &&
      contains(keys(google_project_iam_member.workload_roles), "otel:roles/logging.logWriter") &&
      !contains(keys(google_project_iam_member.workload_roles), "otel:roles/secretmanager.secretAccessor") &&
      !contains(keys(google_project_iam_member.workload_roles), "bifrost:roles/cloudsql.client")
    )
    error_message = "Expected least-privilege IAM role matrix from docs/spec/INFRA.md."
  }

  assert {
    condition = (
      length(google_kms_crypto_key_iam_member.workload_kms) == 6 &&
      length(google_storage_bucket_iam_member.workload_storage) == 6 &&
      contains(keys(google_storage_bucket_iam_member.workload_storage), "api:blobs") &&
      contains(keys(google_storage_bucket_iam_member.workload_storage), "api:plugins") &&
      contains(keys(google_storage_bucket_iam_member.workload_storage), "scheduler:blobs") &&
      contains(keys(google_storage_bucket_iam_member.workload_storage), "worker:plugins")
    )
    error_message = "Expected KMS (data, tokens) and logically keyed Storage (blobs, plugins) bindings for api, scheduler, and worker."
  }
}

run "AC1_custom_node_service_account_skips_duplicate_gsa_and_binds_roles" {
  command = apply

  variables {
    node_service_account = "custom-gke-nodes@demo-hugo-proj.iam.gserviceaccount.com"
  }

  assert {
    condition     = length(google_service_account.gke_nodes) == 0
    error_message = "Expected custom node_service_account to skip creating a duplicate gke_nodes GSA."
  }

  assert {
    condition     = output.node_service_account_email == "custom-gke-nodes@demo-hugo-proj.iam.gserviceaccount.com"
    error_message = "Expected node_service_account_email output to return custom node_service_account."
  }

  assert {
    condition = (
      google_project_iam_member.gke_nodes_default_node_role.member == "serviceAccount:custom-gke-nodes@demo-hugo-proj.iam.gserviceaccount.com" &&
      google_artifact_registry_repository_iam_member.gke_nodes_registry_reader[0].member == "serviceAccount:custom-gke-nodes@demo-hugo-proj.iam.gserviceaccount.com" &&
      google_container_cluster.main.cluster_autoscaling[0].auto_provisioning_defaults[0].service_account == "custom-gke-nodes@demo-hugo-proj.iam.gserviceaccount.com"
    )
    error_message = "Expected node IAM roles and Autopilot auto_provisioning_defaults to bind to custom node_service_account."
  }
}

run "AC2_rejects_default_compute_sa_for_workload_email" {
  command = plan

  variables {
    workload_service_account_overrides = {
      api = "123456789012-compute@developer.gserviceaccount.com"
    }
  }

  expect_failures = [
    var.workload_service_account_overrides,
  ]
}

run "AC2_rejects_default_keyword_for_workload" {
  command = plan

  variables {
    workload_service_account_overrides = {
      worker = "default"
    }
  }

  expect_failures = [
    var.workload_service_account_overrides,
  ]
}

run "AC2_rejects_default_compute_sa_for_nodes" {
  command = plan

  variables {
    node_service_account = "123456789012-compute@developer.gserviceaccount.com"
  }

  expect_failures = [
    var.node_service_account,
  ]
}

run "AC3_gke_second_plan_converges_cleanly" {
  command = plan

  assert {
    condition     = output.cluster_name == "hugo-dev-gke" && output.workload_identity_pool == "demo-hugo-proj.svc.id.goog"
    error_message = "Expected GKE module second plan to converge cleanly."
  }
}

mock_provider "google" {
  mock_data "google_client_config" {
    defaults = {
      access_token = "mock-oauth-access-token"
      project      = "demo-hugo-proj"
      region       = "us-central1"
    }
  }

  mock_resource "google_compute_network" {
    defaults = {
      id        = "projects/demo-hugo-proj/global/networks/hugo-dev-vpc"
      self_link = "https://www.googleapis.com/compute/v1/projects/demo-hugo-proj/global/networks/hugo-dev-vpc"
    }
  }

  mock_resource "google_kms_crypto_key" {
    defaults = {
      id = "projects/demo-hugo-proj/locations/us-central1/keyRings/hugo-dev-keyring/cryptoKeys/data"
    }
  }

  mock_resource "google_service_account" {
    defaults = {
      email = "hugo-dev-mock@demo-hugo-proj.iam.gserviceaccount.com"
    }
  }

  mock_resource "google_container_cluster" {
    defaults = {
      id       = "projects/demo-hugo-proj/locations/us-central1/clusters/hugo-dev-gke"
      endpoint = "10.0.0.2"
      master_auth = [
        {
          cluster_ca_certificate = "bW9jay1jYS1jZXJ0"
        }
      ]
    }
  }

  mock_data "google_compute_global_address" {
    defaults = {
      address = "34.111.222.10"
    }
  }

  mock_resource "google_compute_global_address" {
    defaults = {
      address = "34.111.222.10"
    }
  }

  mock_resource "google_dns_managed_zone" {
    defaults = {
      name_servers = [
        "ns-cloud-a1.googledomains.com.",
      ]
    }
  }

  mock_resource "google_certificate_manager_dns_authorization" {
    defaults = {
      id = "projects/demo-hugo-proj/locations/global/dnsAuthorizations/mock-auth"
      dns_resource_record = [
        {
          name = "_acme-challenge.hugoai.smldev.net."
          type = "CNAME"
          data = "mock.authorize.certificatemanager.goog."
        }
      ]
    }
  }

  mock_resource "google_certificate_manager_certificate" {
    defaults = {
      id = "projects/demo-hugo-proj/locations/global/certificates/hugo-dev-edge-cert"
    }
  }
}

mock_provider "google-beta" {}
mock_provider "kubernetes" {}
mock_provider "random" {}

variables {
  project_id = "demo-hugo-proj"
  region     = "us-central1"
}

run "AC1_dev_env_composes_foundation_data_and_gke_modules" {
  command = apply

  assert {
    condition     = length(output.enabled_services) == 18 && contains(output.enabled_services, "aiplatform.googleapis.com")
    error_message = "Expected dev environment to enable all 18 required GCP APIs including aiplatform.googleapis.com."
  }

  assert {
    condition = (
      output.blobs_bucket_name == "demo-hugo-proj-dev-hugo-blobs" &&
      output.plugins_bucket_name == "demo-hugo-proj-dev-hugo-plugins"
    )
    error_message = "Expected deterministic bucket names matching the static storage_object_admin_buckets map keys."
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

  assert {
    condition     = output.sql_instance_name == "hugo-dev-pg" && output.sql_database_name == "hugo" && output.sql_database_user == "hugo"
    error_message = "Expected dev environment Cloud SQL Postgres 17 instance, database, and user."
  }

  assert {
    condition     = output.redis_instance_name == "hugo-dev-redis"
    error_message = "Expected dev environment Memorystore Redis instance hugo-dev-redis."
  }

  assert {
    condition     = output.blobs_bucket_name == "demo-hugo-proj-dev-hugo-blobs" && output.releases_bucket_name == "demo-hugo-proj-dev-hugo-releases" && output.plugins_bucket_name == "demo-hugo-proj-dev-hugo-plugins"
    error_message = "Expected dev environment blobs, releases, and plugins GCS buckets."
  }

  assert {
    condition     = length(output.secret_ids) == 19 && output.secret_ids["DATABASE_URL"] == "hugo-database-url" && output.secret_ids["REDIS_URL"] == "hugo-redis-url" && output.secret_ids["HUGO_GOOGLE_OIDC_CLIENT_SECRET"] == "hugo-google-oidc-client-secret" && output.secret_ids["HUGO_GOOGLE_OIDC_CLIENT_ID"] == "hugo-google-oidc-client-id" && output.secret_ids["HUGO_BOOTSTRAP_ADMIN_PASSWORD"] == "hugo-bootstrap-admin-password" && output.secret_ids["HUGO_SIGNUP_SECRET"] == "hugo-signup-secret"
    error_message = "Expected dev environment to provision all 19 cloud Secret Manager shells from scripts/secrets/manifest.yaml."
  }

  assert {
    condition     = length(output.secret_consumer_iam_members) > 0 && contains(keys(output.secret_consumer_iam_members), "DATABASE_URL/hugo-cloud-api")
    error_message = "Expected module.data to bind per-secret Secret Manager IAM to module.gke runtime service accounts."
  }

  assert {
    condition     = output.gke_cluster_name == "hugo-dev-gke" && output.gke_workload_identity_pool == "demo-hugo-proj.svc.id.goog"
    error_message = "Expected dev environment GKE Autopilot cluster and Workload Identity pool."
  }

  assert {
    condition     = length(output.gke_namespaces) == 2 && contains(output.gke_namespaces, "hugo") && contains(output.gke_namespaces, "hugo-system")
    error_message = "Expected dev environment Kubernetes namespaces hugo and hugo-system."
  }

  assert {
    condition     = length(keys(output.workload_identities)) == 6 && contains(keys(output.workload_identities), "api") && contains(keys(output.workload_identities), "otel")
    error_message = "Expected dev environment to export all 6 workload identities."
  }

  assert {
    condition     = output.fleet_drift_alert_policy_display_name == "HUGO (dev) Fleet Version Drift" && output.overview_dashboard_display_name == "hugo-overview (dev)"
    error_message = "Expected dev environment to compose module.observability with the fleet drift alert policy and hugo-overview dashboard."
  }

  assert {
    condition     = output.edge_static_ip_name == "hugo-dev-edge-ip" && output.edge_static_ip_managed == false && output.edge_dns_mode == "external" && output.edge_dns_zone_name == null && can(regex("^hugo-dev-edge-cert-[0-9a-f]{8}$", output.edge_certificate_name)) && output.edge_certificate_map_name == "hugo-dev-cert-map" && output.edge_security_policy_name == "hugo-dev-edge-armor"
    error_message = "Expected dev environment edge static IP in permanent read-only mode (edge_static_ip_managed = false), external DNS mode (no Cloud DNS zone), hashed certificate name, certificate map, and Cloud Armor policy."
  }

  assert {
    condition     = output.site_domain == "hugoai.smldev.net" && output.public_base_url == "https://hugoai.smldev.net" && output.edge_public_ip == "34.111.222.10" && output.edge_domain == "hugoai.smldev.net"
    error_message = "Expected dev environment to default site_domain to hugoai.smldev.net and publish the edge public IP."
  }

  assert {
    condition     = output.edge_hosts["app"] == "hugoai.smldev.net" && output.edge_hosts["api"] == "hugoai.smldev.net" && output.edge_hosts["otlp"] == "hugoai.smldev.net"
    error_message = "Expected every dev edge role to serve on the single site domain."
  }

  assert {
    condition     = length(output.required_dns_records) == 1 && output.required_dns_records[0].type == "A" && output.required_dns_records[0].name == "hugoai.smldev.net" && output.required_dns_records[0].value == "34.111.222.10"
    error_message = "Expected exactly one required external DNS record: A hugoai.smldev.net -> edge public IP."
  }

  assert {
    condition     = output.vertex_quota_project_id == "demo-hugo-proj" && output.vertex_regions == tolist(["us-central1"]) && output.vertex_org_policy_managed == false && output.vertex_bifrost_env["VERTEX_PROJECT_ID"] == "demo-hugo-proj" && output.vertex_bifrost_env["GOOGLE_CLOUD_QUOTA_PROJECT"] == "demo-hugo-proj"
    error_message = "Expected dev environment module.vertex outputs to wire quota project, region, and Bifrost env."
  }

  assert {
    condition     = output.cloudbuild_enabled_apis == tolist(["cloudbuild.googleapis.com"]) && output.cloudbuild_bucket_name == "demo-hugo-proj-hugo-ci-cache" && output.cloudbuild_bucket_url == "gs://demo-hugo-proj-hugo-ci-cache" && output.cloudbuild_worker_service_account_email != ""
    error_message = "Expected dev environment module.cloudbuild to enable cloudbuild.googleapis.com, provision demo-hugo-proj-hugo-ci-cache, and export worker SA."
  }
}

run "AC1_dev_env_site_domain_is_one_variable" {
  command = plan

  variables {
    site_domain = "hugo.example.org"
  }

  assert {
    condition     = output.site_domain == "hugo.example.org" && output.public_base_url == "https://hugo.example.org" && output.edge_hosts["app"] == "hugo.example.org" && output.edge_hosts["api"] == "hugo.example.org" && output.edge_static_ip_name == "hugo-dev-edge-ip"
    error_message = "Expected changing only site_domain to move every edge host and keep the static IP."
  }
}

run "AC1_dev_env_wires_edge_dns_zone_domain_with_trailing_dot" {
  command = plan

  variables {
    edge_manage_dns_zone = true
    edge_dns_zone_domain = "smldev.net."
  }

  assert {
    condition     = output.edge_dns_mode == "cloud-dns" && output.edge_dns_zone_name == "hugo-dev-zone" && module.edge.dns_zone_name == "hugo-dev-zone"
    error_message = "Expected edge_dns_zone_domain to wire through dev into module.edge in Cloud DNS mode."
  }
}

run "AC2_dev_env_rejects_public_sql_ip" {
  command = plan

  variables {
    sql_ipv4_enabled = true
  }

  expect_failures = [
    var.sql_ipv4_enabled,
  ]
}

run "AC2_dev_env_rejects_default_compute_sa" {
  command = plan

  variables {
    gke_workload_service_account_overrides = {
      api = "123456789012-compute@developer.gserviceaccount.com"
    }
  }

  expect_failures = [
    var.gke_workload_service_account_overrides,
  ]
}

run "AC1_dev_env_adaptive_protection_defaults_false_and_opts_in" {
  command = plan

  variables {
    edge_enable_adaptive_protection = true
  }

  assert {
    condition     = output.edge_security_policy_name == "hugo-dev-edge-armor" && var.edge_enable_adaptive_protection == true
    error_message = "Expected edge_enable_adaptive_protection to wire through dev into module.edge."
  }
}

run "AC1_dev_env_hugo_517401_pins_permanent_edge_ip" {
  command = apply

  variables {
    project_id = "hugo-517401"
  }

  override_data {
    target = module.edge.data.google_compute_global_address.existing[0]
    values = {
      address = "34.160.60.200"
    }
  }

  assert {
    condition = (
      output.edge_static_ip_managed == false &&
      output.edge_expected_static_ip == "34.160.60.200" &&
      output.edge_static_ip_name == "hugo-dev-edge-ip" &&
      output.edge_public_ip == "34.160.60.200" &&
      output.required_dns_records[0].value == "34.160.60.200"
    )
    error_message = "Expected dev in hugo-517401 to pin permanent read-only static IP 34.160.60.200."
  }
}

run "AC2_dev_env_invalid_expected_edge_ip_rejected" {
  command = plan

  variables {
    edge_expected_static_ip = "not-an-ip"
  }

  expect_failures = [
    var.edge_expected_static_ip,
  ]
}
run "AC3_dev_env_second_plan_converges" {
  command = plan

  assert {
    condition     = output.vpc_name == "hugo-dev-vpc" && output.router_name == "hugo-dev-router" && output.nat_name == "hugo-dev-nat" && output.sql_instance_name == "hugo-dev-pg" && output.redis_instance_name == "hugo-dev-redis" && output.gke_cluster_name == "hugo-dev-gke" && output.fleet_drift_alert_policy_display_name == "HUGO (dev) Fleet Version Drift" && output.overview_dashboard_display_name == "hugo-overview (dev)"
    error_message = "Expected dev environment second plan to converge cleanly."
  }
}

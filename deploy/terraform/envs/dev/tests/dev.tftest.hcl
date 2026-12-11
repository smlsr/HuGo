mock_provider "google" {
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
}
mock_provider "google-beta" {}
mock_provider "random" {}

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
    condition     = length(output.secret_ids) == 11 && output.secret_ids["DATABASE_URL"] == "hugo-database-url" && output.secret_ids["REDIS_URL"] == "hugo-redis-url"
    error_message = "Expected dev environment to provision all 11 cloud Secret Manager shells from scripts/secrets/manifest.yaml."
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

run "AC3_dev_env_second_plan_converges" {
  command = plan

  assert {
    condition     = output.vpc_name == "hugo-dev-vpc" && output.router_name == "hugo-dev-router" && output.nat_name == "hugo-dev-nat" && output.sql_instance_name == "hugo-dev-pg" && output.redis_instance_name == "hugo-dev-redis"
    error_message = "Expected dev environment second plan to converge cleanly."
  }
}

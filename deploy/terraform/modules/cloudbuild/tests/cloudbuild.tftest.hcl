mock_provider "google" {
  mock_resource "google_service_account" {
    defaults = {
      email = "hugo-ci-cloudbuild@hugo-517401.iam.gserviceaccount.com"
      name  = "projects/hugo-517401/serviceAccounts/hugo-ci-cloudbuild@hugo-517401.iam.gserviceaccount.com"
    }
  }
}

variables {
  project_id = "hugo-517401"
  region     = "us-central1"
  env        = "ci"
  submitter_service_accounts = [
    "deployer@hugo-517401.iam.gserviceaccount.com",
  ]
}

run "AC1_provisions_cloudbuild_api_bucket_worker_sa_and_submitter_iam" {
  command = apply

  assert {
    condition     = contains(output.enabled_apis, "cloudbuild.googleapis.com") && contains(output.enabled_apis, "storage.googleapis.com")
    error_message = "Expected cloudbuild module to enable cloudbuild.googleapis.com and storage.googleapis.com standalone."
  }

  assert {
    condition     = output.bucket_name == "hugo-517401-hugo-ci-cache" && output.bucket_url == "gs://hugo-517401-hugo-ci-cache"
    error_message = "Expected deterministic CI cache bucket name hugo-517401-hugo-ci-cache."
  }

  assert {
    condition     = google_storage_bucket.ci_cache.uniform_bucket_level_access == true && google_storage_bucket.ci_cache.public_access_prevention == "enforced"
    error_message = "Expected uniform bucket-level access and enforced public access prevention on CI cache bucket."
  }

  assert {
    condition     = output.worker_service_account_email == "hugo-ci-cloudbuild@hugo-517401.iam.gserviceaccount.com"
    error_message = "Expected dedicated hugo-ci-cloudbuild worker service account."
  }

  assert {
    condition     = contains(output.submitter_service_accounts, "deployer@hugo-517401.iam.gserviceaccount.com")
    error_message = "Expected deployer@hugo-517401.iam.gserviceaccount.com in authorized submitter service accounts."
  }
}

run "AC2_avoids_duplicate_storage_api_when_foundation_manages_it" {
  command = apply

  variables {
    enabled_services = [
      "storage.googleapis.com",
    ]
  }

  assert {
    condition     = output.enabled_apis == tolist(["cloudbuild.googleapis.com"])
    error_message = "Expected cloudbuild module to enable only cloudbuild.googleapis.com when foundation already manages storage.googleapis.com."
  }
}

run "AC3_rejects_default_compute_engine_submitter_sa" {
  command = plan

  variables {
    submitter_service_accounts = [
      "123456789012-compute@developer.gserviceaccount.com",
    ]
  }

  expect_failures = [
    var.submitter_service_accounts,
  ]
}

mock_provider "google" {
  mock_resource "google_service_account" {
    defaults = {
      email = "hugo-ci-cloudbuild@hugo-517401.iam.gserviceaccount.com"
      name  = "projects/hugo-517401/serviceAccounts/hugo-ci-cloudbuild@hugo-517401.iam.gserviceaccount.com"
    }
  }

  mock_data "google_service_account" {
    defaults = {
      email = "hugo-ci-cloudbuild@hugo-517401.iam.gserviceaccount.com"
      name  = "projects/hugo-517401/serviceAccounts/hugo-ci-cloudbuild@hugo-517401.iam.gserviceaccount.com"
    }
  }

  mock_data "google_storage_bucket" {
    defaults = {
      name = "hugo-517401-hugo-ci-cache"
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
    condition     = google_storage_bucket.ci_cache[0].uniform_bucket_level_access == true && google_storage_bucket.ci_cache[0].public_access_prevention == "enforced"
    error_message = "Expected uniform bucket-level access and enforced public access prevention on CI cache bucket."
  }

  assert {
    condition     = google_storage_bucket_iam_member.worker_bucket_object_admin.role == "roles/storage.objectAdmin" && google_storage_bucket_iam_member.worker_bucket_reader.role == "roles/storage.legacyBucketReader"
    error_message = "Expected worker SA to hold both roles/storage.objectAdmin and roles/storage.legacyBucketReader (storage.buckets.get)."
  }

  assert {
    condition     = google_storage_bucket_iam_member.submitter_bucket_object_admin["deployer@hugo-517401.iam.gserviceaccount.com"].role == "roles/storage.objectAdmin" && google_storage_bucket_iam_member.submitter_bucket_reader["deployer@hugo-517401.iam.gserviceaccount.com"].role == "roles/storage.legacyBucketReader"
    error_message = "Expected submitter SA to hold both roles/storage.objectAdmin and roles/storage.legacyBucketReader (storage.buckets.get)."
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

run "AC3_supports_existing_bootstrapped_bucket_and_worker_sa_without_recreate" {
  command = apply

  variables {
    create_bucket    = false
    create_worker_sa = false
  }

  assert {
    condition     = length(google_storage_bucket.ci_cache) == 0 && length(google_service_account.worker) == 0
    error_message = "Expected create_bucket=false and create_worker_sa=false to reference existing GCP resources via data sources."
  }

  assert {
    condition     = output.bucket_name == "hugo-517401-hugo-ci-cache" && output.worker_service_account_email == "hugo-ci-cloudbuild@hugo-517401.iam.gserviceaccount.com"
    error_message = "Expected outputs and IAM bindings to resolve cleanly against existing bucket and worker SA."
  }
}

run "AC4_rejects_default_compute_engine_submitter_sa" {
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

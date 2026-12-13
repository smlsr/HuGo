locals {
  ci_apis = [
    "cloudbuild.googleapis.com",
    "storage.googleapis.com",
  ]

  apis_to_enable = var.enable_apis ? toset([
    for api in local.ci_apis : api
    if length(var.skip_apis) > 0 ? !contains(var.skip_apis, api) : !contains(var.enabled_services, api)
  ]) : toset([])

  bucket_name = coalesce(var.bucket_name, "${var.project_id}-hugo-ci-cache")

  submitters = toset([
    for email in var.submitter_service_accounts : trimspace(email)
  ])

  common_labels = merge(
    var.labels,
    {
      managed_by = "terraform"
      component  = "ci-cloudbuild"
      env        = var.env
    },
  )

  ci_cache_bucket_name = var.create_bucket ? google_storage_bucket.ci_cache[0].name : data.google_storage_bucket.existing_ci_cache[0].name
  worker_sa_email      = var.create_worker_sa ? google_service_account.worker[0].email : data.google_service_account.existing_worker[0].email
  worker_sa_name       = var.create_worker_sa ? google_service_account.worker[0].name : data.google_service_account.existing_worker[0].name
}

# Enable Cloud Build (and Storage when not already managed by module.foundation) without
# disabling APIs on destroy so shared project workloads are never disrupted.
resource "google_project_service" "required" {
  for_each = local.apis_to_enable

  project                    = var.project_id
  service                    = each.value
  disable_on_destroy         = false
  disable_dependent_services = false
}

# Dedicated least-privilege Cloud Build execution identity (never the default Compute Engine SA).
resource "google_service_account" "worker" {
  count = var.create_worker_sa ? 1 : 0

  project      = var.project_id
  account_id   = var.worker_service_account_id
  display_name = "HUGO Cloud Build CI worker"
  description  = "Dedicated least-privilege service account used by Google Cloud Build CI segment executions (CR-015)."

  depends_on = [
    google_project_service.required,
  ]
}

data "google_service_account" "existing_worker" {
  count = var.create_worker_sa ? 0 : 1

  project    = var.project_id
  account_id = var.worker_service_account_id
}

# Regional uniform-access GCS bucket holding staged CI sources, build logs, warm toolchain caches,
# and per-segment JUnit XML / summary artifacts.
resource "google_storage_bucket" "ci_cache" {
  count = var.create_bucket ? 1 : 0

  project                     = var.project_id
  name                        = local.bucket_name
  location                    = var.region
  storage_class               = "STANDARD"
  uniform_bucket_level_access = true
  public_access_prevention    = "enforced"
  force_destroy               = var.force_destroy
  labels                      = local.common_labels

  lifecycle_rule {
    action {
      type = "Delete"
    }
    condition {
      age = var.staging_retention_days
      matches_prefix = [
        "staging/",
        "logs/",
        "artifacts/",
      ]
    }
  }

  lifecycle_rule {
    action {
      type = "Delete"
    }
    condition {
      age = var.cache_retention_days
      matches_prefix = [
        "caches/",
      ]
    }
  }

  depends_on = [
    google_project_service.required,
  ]
}

data "google_storage_bucket" "existing_ci_cache" {
  count = var.create_bucket ? 0 : 1

  name = local.bucket_name
}

# Grant the Cloud Build worker SA object + bucket-read (storage.buckets.get for GCS_ONLY
# --gcs-log-dir validation) access on the CI bucket, Cloud Logging log write, and AR read.
resource "google_storage_bucket_iam_member" "worker_bucket_object_admin" {
  bucket = local.ci_cache_bucket_name
  role   = "roles/storage.objectAdmin"
  member = "serviceAccount:${local.worker_sa_email}"
}

resource "google_storage_bucket_iam_member" "worker_bucket_reader" {
  bucket = local.ci_cache_bucket_name
  role   = "roles/storage.legacyBucketReader"
  member = "serviceAccount:${local.worker_sa_email}"
}

resource "google_project_iam_member" "worker_log_writer" {
  project = var.project_id
  role    = "roles/logging.logWriter"
  member  = "serviceAccount:${local.worker_sa_email}"

  depends_on = [
    google_project_service.required,
  ]
}

resource "google_project_iam_member" "worker_ar_reader" {
  project = var.project_id
  role    = "roles/artifactregistry.reader"
  member  = "serviceAccount:${local.worker_sa_email}"

  depends_on = [
    google_project_service.required,
  ]
}

# Grant CI submitter service accounts (e.g. GCP_SA deployer@<project>) least-privilege
# permissions to submit/cancel builds, inspect/stage/download CI bucket objects, and actAs worker SA.
resource "google_project_iam_member" "submitter_builds_editor" {
  for_each = local.submitters

  project = var.project_id
  role    = "roles/cloudbuild.builds.editor"
  member  = "serviceAccount:${each.value}"

  depends_on = [
    google_project_service.required,
  ]
}

resource "google_project_iam_member" "submitter_service_usage_consumer" {
  for_each = local.submitters

  project = var.project_id
  role    = "roles/serviceusage.serviceUsageConsumer"
  member  = "serviceAccount:${each.value}"

  depends_on = [
    google_project_service.required,
  ]
}

resource "google_storage_bucket_iam_member" "submitter_bucket_object_admin" {
  for_each = local.submitters

  bucket = local.ci_cache_bucket_name
  role   = "roles/storage.objectAdmin"
  member = "serviceAccount:${each.value}"
}

resource "google_storage_bucket_iam_member" "submitter_bucket_reader" {
  for_each = local.submitters

  bucket = local.ci_cache_bucket_name
  role   = "roles/storage.legacyBucketReader"
  member = "serviceAccount:${each.value}"
}

resource "google_service_account_iam_member" "submitter_act_as_worker" {
  for_each = local.submitters

  service_account_id = local.worker_sa_name
  role               = "roles/iam.serviceAccountUser"
  member             = "serviceAccount:${each.value}"
}

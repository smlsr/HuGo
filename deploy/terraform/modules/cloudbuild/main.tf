locals {
  ci_apis = [
    "cloudbuild.googleapis.com",
    "storage.googleapis.com",
  ]

  apis_to_enable = var.enable_apis ? toset([
    for api in local.ci_apis : api
    if !contains(var.enabled_services, api)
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
  project      = var.project_id
  account_id   = var.worker_service_account_id
  display_name = "HUGO Cloud Build CI worker"
  description  = "Dedicated least-privilege service account used by Google Cloud Build CI segment executions (CR-015)."

  depends_on = [
    google_project_service.required,
  ]
}

# Regional uniform-access GCS bucket holding staged CI sources, build logs, warm toolchain caches,
# and per-segment JUnit XML / summary artifacts.
resource "google_storage_bucket" "ci_cache" {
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

# Grant the Cloud Build worker SA object access to the CI cache/logs/artifacts bucket,
# Cloud Logging log write, and Artifact Registry read access.
resource "google_storage_bucket_iam_member" "worker_bucket_object_admin" {
  bucket = google_storage_bucket.ci_cache.name
  role   = "roles/storage.objectAdmin"
  member = "serviceAccount:${google_service_account.worker.email}"
}

resource "google_project_iam_member" "worker_log_writer" {
  project = var.project_id
  role    = "roles/logging.logWriter"
  member  = "serviceAccount:${google_service_account.worker.email}"

  depends_on = [
    google_project_service.required,
  ]
}

resource "google_project_iam_member" "worker_ar_reader" {
  project = var.project_id
  role    = "roles/artifactregistry.reader"
  member  = "serviceAccount:${google_service_account.worker.email}"

  depends_on = [
    google_project_service.required,
  ]
}

# Grant CI submitter service accounts (e.g. GCP_SA deployer@<project>) least-privilege
# permissions to submit/cancel builds, stage sources & download artifacts, and actAs the worker SA.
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

  bucket = google_storage_bucket.ci_cache.name
  role   = "roles/storage.objectAdmin"
  member = "serviceAccount:${each.value}"
}

resource "google_service_account_iam_member" "submitter_act_as_worker" {
  for_each = local.submitters

  service_account_id = google_service_account.worker.name
  role               = "roles/iam.serviceAccountUser"
  member             = "serviceAccount:${each.value}"
}

locals {
  # One Google service account per deployment with least-privilege roles from docs/spec/INFRA.md.
  # Bucket-scoped Storage object admin (`blobs`, `plugins`) is bound via `var.storage_object_admin_buckets`
  # and KMS encrypt/decrypt is bound directly on the `data` and `tokens` crypto keys from foundation.
  workload_specs = {
    api = {
      ksa_name       = "hugo-cloud-api"
      namespace      = "hugo"
      display_name   = "HUGO ${var.env} cloud API"
      project_roles  = concat(["roles/cloudsql.client"], var.grant_project_secret_accessor ? ["roles/secretmanager.secretAccessor"] : [])
      kms_access     = true
      storage_access = true
    }
    hub = {
      ksa_name       = "hugo-cloud-hub"
      namespace      = "hugo"
      display_name   = "HUGO ${var.env} tunnel hub"
      project_roles  = concat(["roles/redis.viewer", "roles/redis.dbConnectionUser"], var.grant_project_secret_accessor ? ["roles/secretmanager.secretAccessor"] : [])
      kms_access     = false
      storage_access = false
    }
    scheduler = {
      ksa_name       = "hugo-cloud-scheduler"
      namespace      = "hugo"
      display_name   = "HUGO ${var.env} scheduler"
      project_roles  = concat(["roles/cloudsql.client"], var.grant_project_secret_accessor ? ["roles/secretmanager.secretAccessor"] : [])
      kms_access     = true
      storage_access = true
    }
    worker = {
      ksa_name       = "hugo-cloud-worker"
      namespace      = "hugo"
      display_name   = "HUGO ${var.env} worker"
      project_roles  = concat(["roles/cloudsql.client"], var.grant_project_secret_accessor ? ["roles/secretmanager.secretAccessor"] : [])
      kms_access     = true
      storage_access = true
    }
    bifrost = {
      ksa_name       = "hugo-bifrost"
      namespace      = "hugo"
      display_name   = "HUGO ${var.env} Bifrost gateway"
      project_roles  = concat(["roles/aiplatform.user"], var.grant_project_secret_accessor ? ["roles/secretmanager.secretAccessor"] : [])
      kms_access     = false
      storage_access = false
    }
    otel = {
      ksa_name       = "hugo-otel-collector"
      namespace      = "hugo-system"
      display_name   = "HUGO ${var.env} OTel collector"
      project_roles  = ["roles/monitoring.metricWriter", "roles/cloudtrace.agent", "roles/logging.logWriter"]
      kms_access     = false
      storage_access = false
    }
  }

  managed_workloads = {
    for k, v in local.workload_specs : k => v
    if !contains(keys(var.workload_service_account_overrides), k)
  }

  workload_gsa_emails = {
    for k, _ in local.workload_specs :
    k => contains(keys(var.workload_service_account_overrides), k)
    ? trimspace(var.workload_service_account_overrides[k])
    : google_service_account.workloads[k].email
  }

  workload_project_role_bindings = merge([
    for workload_key, spec in local.workload_specs : {
      for role in spec.project_roles :
      "${workload_key}:${role}" => {
        workload_key = workload_key
        role         = role
      }
    }
  ]...)

  workload_kms_bindings = merge([
    for workload_key, spec in local.workload_specs : {
      for key_name, key_id in var.kms_key_ids :
      "${workload_key}:${key_name}" => {
        workload_key = workload_key
        crypto_key   = key_id
      }
    } if spec.kms_access
  ]...)

  workload_storage_bindings = merge([
    for workload_key, spec in local.workload_specs : {
      for bucket_key, bucket in var.storage_object_admin_buckets :
      "${workload_key}:${bucket_key}" => {
        workload_key = workload_key
        bucket       = bucket
      }
    } if spec.storage_access
  ]...)
}

resource "google_service_account" "workloads" {
  for_each = local.managed_workloads

  project      = var.project_id
  account_id   = "${local.name_prefix}-${each.key}"
  display_name = each.value.display_name
  description  = "Workload Identity GSA for ${each.value.namespace}/${each.value.ksa_name} in ${var.env}"
}

# Bind each Kubernetes ServiceAccount to its dedicated Google Service Account via Workload Identity.
# Reference google_container_cluster.main's workload_pool so Terraform waits until GKE registers
# <project>.svc.id.goog in Cloud IAM before creating roles/iam.workloadIdentityUser bindings.
resource "google_service_account_iam_member" "workload_identity" {
  for_each = local.workload_specs

  service_account_id = "projects/${var.project_id}/serviceAccounts/${local.workload_gsa_emails[each.key]}"
  role               = "roles/iam.workloadIdentityUser"
  member             = "serviceAccount:${google_container_cluster.main.workload_identity_config[0].workload_pool}[${each.value.namespace}/${each.value.ksa_name}]"

  lifecycle {
    precondition {
      condition = (
        lower(local.workload_gsa_emails[each.key]) != "default" &&
        !can(regex("(?i)compute@developer\\.gserviceaccount\\.com$", local.workload_gsa_emails[each.key]))
      )
      error_message = "Workload ${each.key} must not bind to the default Compute Engine service account (INF-TF-GKE AC-2)."
    }
  }

  depends_on = [
    google_container_cluster.main,
  ]
}

resource "google_project_iam_member" "workload_roles" {
  for_each = local.workload_project_role_bindings

  project = var.project_id
  role    = each.value.role
  member  = "serviceAccount:${local.workload_gsa_emails[each.value.workload_key]}"
}

resource "google_kms_crypto_key_iam_member" "workload_kms" {
  for_each = local.workload_kms_bindings

  crypto_key_id = each.value.crypto_key
  role          = "roles/cloudkms.cryptoKeyEncrypterDecrypter"
  member        = "serviceAccount:${local.workload_gsa_emails[each.value.workload_key]}"
}

resource "google_storage_bucket_iam_member" "workload_storage" {
  for_each = local.workload_storage_bindings

  bucket = each.value.bucket
  role   = "roles/storage.objectAdmin"
  member = "serviceAccount:${local.workload_gsa_emails[each.value.workload_key]}"
}

# Preserve existing index-keyed bindings provisioned before logical bucket map keys were introduced.
moved {
  from = google_storage_bucket_iam_member.workload_storage["api:0"]
  to   = google_storage_bucket_iam_member.workload_storage["api:blobs"]
}

moved {
  from = google_storage_bucket_iam_member.workload_storage["api:1"]
  to   = google_storage_bucket_iam_member.workload_storage["api:plugins"]
}

moved {
  from = google_storage_bucket_iam_member.workload_storage["scheduler:0"]
  to   = google_storage_bucket_iam_member.workload_storage["scheduler:blobs"]
}

moved {
  from = google_storage_bucket_iam_member.workload_storage["scheduler:1"]
  to   = google_storage_bucket_iam_member.workload_storage["scheduler:plugins"]
}

moved {
  from = google_storage_bucket_iam_member.workload_storage["worker:0"]
  to   = google_storage_bucket_iam_member.workload_storage["worker:blobs"]
}

moved {
  from = google_storage_bucket_iam_member.workload_storage["worker:1"]
  to   = google_storage_bucket_iam_member.workload_storage["worker:plugins"]
}

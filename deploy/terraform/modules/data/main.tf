locals {
  name_prefix = "hugo-${var.env}"

  common_labels = merge(
    {
      app        = "hugo"
      env        = var.env
      managed-by = "terraform"
    },
    var.labels,
  )

  sql_availability_type   = coalesce(var.sql_availability_type, var.env == "prod" ? "REGIONAL" : "ZONAL")
  sql_deletion_protection = coalesce(var.sql_deletion_protection, var.env == "prod")
  sql_instance_name       = var.sql_instance_name_suffix != "" ? "${local.name_prefix}-pg-${var.sql_instance_name_suffix}" : "${local.name_prefix}-pg"

  redis_tier           = coalesce(var.redis_tier, var.env == "prod" ? "STANDARD_HA" : "BASIC")
  bucket_force_destroy = coalesce(var.bucket_force_destroy, var.env != "prod")

  buckets = {
    blobs = {
      num_newer_versions         = 5
      days_since_noncurrent_time = var.bucket_noncurrent_retention_days
    }
    releases = {
      num_newer_versions         = 10
      days_since_noncurrent_time = max(var.bucket_noncurrent_retention_days, 90)
    }
    plugins = {
      num_newer_versions         = 5
      days_since_noncurrent_time = var.bucket_noncurrent_retention_days
    }
  }
}

# Provision the Cloud SQL service agent and authorize it to use the foundation CMEK key
# before creating the Cloud SQL instance.
resource "google_project_service_identity" "sqladmin" {
  provider = google-beta

  project = var.project_id
  service = "sqladmin.googleapis.com"

  lifecycle {
    precondition {
      condition     = length(var.enabled_services) == 0 || contains(var.enabled_services, "sqladmin.googleapis.com")
      error_message = "Foundation must enable sqladmin.googleapis.com before creating the Cloud SQL service identity."
    }
  }
}

resource "google_kms_crypto_key_iam_member" "sqladmin_cmek" {
  crypto_key_id = var.kms_key_data_id
  role          = "roles/cloudkms.cryptoKeyEncrypterDecrypter"
  member        = "serviceAccount:${google_project_service_identity.sqladmin.email}"
}

resource "google_sql_database_instance" "postgres" {
  project             = var.project_id
  region              = var.region
  name                = local.sql_instance_name
  database_version    = "POSTGRES_17"
  encryption_key_name = var.kms_key_data_id
  deletion_protection = local.sql_deletion_protection

  settings {
    tier                        = var.sql_tier
    edition                     = "ENTERPRISE"
    availability_type           = local.sql_availability_type
    disk_type                   = "PD_SSD"
    disk_size                   = var.sql_disk_size_gb
    disk_autoresize             = true
    deletion_protection_enabled = local.sql_deletion_protection
    user_labels                 = local.common_labels

    database_flags {
      name  = "cloudsql.iam_authentication"
      value = "on"
    }

    ip_configuration {
      ipv4_enabled                                  = var.sql_ipv4_enabled
      private_network                               = var.vpc_id
      enable_private_path_for_google_cloud_services = true
      ssl_mode                                      = "ENCRYPTED_ONLY"
    }

    backup_configuration {
      enabled                        = true
      point_in_time_recovery_enabled = true
      start_time                     = var.sql_backup_start_time
      transaction_log_retention_days = var.sql_transaction_log_retention_days

      backup_retention_settings {
        retained_backups = var.sql_retained_backups
        retention_unit   = "COUNT"
      }
    }
  }

  depends_on = [google_kms_crypto_key_iam_member.sqladmin_cmek]

  lifecycle {
    precondition {
      condition     = var.sql_ipv4_enabled == false
      error_message = "Cloud SQL instance must remain private-only (ipv4_enabled must be false)."
    }

    precondition {
      condition     = length(trimspace(var.private_service_access_connection_id)) > 0
      error_message = "Foundation Private Service Access peering must be provisioned before Cloud SQL."
    }

    postcondition {
      condition     = self.settings[0].ip_configuration[0].ipv4_enabled == false
      error_message = "Cloud SQL instance must never expose a public IPv4 address (ipv4_enabled must be false)."
    }
  }
}

resource "google_sql_database" "hugo" {
  project   = var.project_id
  instance  = google_sql_database_instance.postgres.name
  name      = var.sql_database_name
  charset   = "UTF8"
  collation = "en_US.UTF8"
}

resource "random_password" "sql_user" {
  count = var.sql_user_password == null ? 1 : 0

  length  = 32
  special = false
}

resource "google_sql_user" "hugo" {
  project         = var.project_id
  instance        = google_sql_database_instance.postgres.name
  name            = var.sql_database_user
  type            = "BUILT_IN"
  password        = coalesce(var.sql_user_password, try(random_password.sql_user[0].result, null))
  deletion_policy = "ABANDON"
}

resource "google_redis_instance" "main" {
  project                 = var.project_id
  region                  = var.region
  name                    = "${local.name_prefix}-redis"
  tier                    = local.redis_tier
  memory_size_gb          = var.redis_memory_size_gb
  redis_version           = var.redis_version
  authorized_network      = var.vpc_id
  connect_mode            = "PRIVATE_SERVICE_ACCESS"
  auth_enabled            = true
  transit_encryption_mode = "SERVER_AUTHENTICATION"
  labels                  = local.common_labels

  lifecycle {
    precondition {
      condition     = length(trimspace(var.private_service_access_connection_id)) > 0
      error_message = "Foundation Private Service Access peering must be provisioned before Memorystore Redis."
    }
  }
}

# Authorize the project's Cloud Storage service agent to encrypt/decrypt bucket objects with CMEK.
data "google_storage_project_service_account" "gcs_account" {
  project = var.project_id

  lifecycle {
    precondition {
      condition     = length(var.enabled_services) == 0 || contains(var.enabled_services, "storage.googleapis.com")
      error_message = "Foundation must enable storage.googleapis.com before reading the Cloud Storage service account."
    }
  }
}

resource "google_kms_crypto_key_iam_member" "gcs_cmek" {
  crypto_key_id = var.kms_key_data_id
  role          = "roles/cloudkms.cryptoKeyEncrypterDecrypter"
  member        = "serviceAccount:${data.google_storage_project_service_account.gcs_account.email_address}"
}

resource "google_storage_bucket" "buckets" {
  for_each = local.buckets

  project                     = var.project_id
  name                        = "${var.project_id}-${var.env}-hugo-${each.key}"
  location                    = var.region
  storage_class               = "STANDARD"
  uniform_bucket_level_access = true
  public_access_prevention    = "enforced"
  force_destroy               = local.bucket_force_destroy

  versioning {
    enabled = true
  }

  encryption {
    default_kms_key_name = var.kms_key_data_id
  }

  lifecycle_rule {
    action {
      type = "Delete"
    }
    condition {
      num_newer_versions         = each.value.num_newer_versions
      days_since_noncurrent_time = each.value.days_since_noncurrent_time
      with_state                 = "ARCHIVED"
    }
  }

  lifecycle_rule {
    action {
      type = "AbortIncompleteMultipartUpload"
    }
    condition {
      age = 7
    }
  }

  labels = merge(
    local.common_labels,
    {
      bucket-role = each.key
    },
  )

  depends_on = [google_kms_crypto_key_iam_member.gcs_cmek]
}

variable "project_id" {
  description = "GCP project ID where HUGO data plane resources are provisioned."
  type        = string

  validation {
    condition     = can(regex("^[a-z][a-z0-9-]{4,28}[a-z0-9]$", var.project_id))
    error_message = "project_id must be a valid GCP project ID (6-30 lowercase letters, digits, and hyphens)."
  }
}

variable "region" {
  description = "Primary GCP region for Cloud SQL, Memorystore Redis, and regional GCS buckets."
  type        = string
  default     = "us-central1"

  validation {
    condition     = can(regex("^[a-z]+-[a-z]+[0-9]+$", var.region))
    error_message = "region must be a valid GCP region name (for example us-central1)."
  }
}

variable "env" {
  description = "Cloud deployment environment name (ci, dev, qa, uat, staging, or prod)."
  type        = string

  validation {
    condition     = contains(["ci", "dev", "qa", "uat", "staging", "prod"], var.env)
    error_message = "env must be one of the cloud environments: ci, dev, qa, uat, staging, prod."
  }
}

variable "vpc_id" {
  description = "Resource ID of the foundation VPC network used for Cloud SQL and Memorystore Redis private connectivity."
  type        = string

  validation {
    condition     = length(trimspace(var.vpc_id)) > 0
    error_message = "vpc_id must be a non-empty VPC network ID from module.foundation."
  }
}

variable "private_service_access_connection_id" {
  description = "ID of the foundation Private Service Access peering connection that must exist before Cloud SQL and Memorystore Redis provision."
  type        = string

  validation {
    condition     = length(trimspace(var.private_service_access_connection_id)) > 0
    error_message = "private_service_access_connection_id must be a non-empty PSA connection ID from module.foundation."
  }
}

variable "kms_key_data_id" {
  description = "Resource ID of the foundation `data` Cloud KMS crypto key used for CMEK encryption on Cloud SQL and GCS buckets."
  type        = string

  validation {
    condition     = length(trimspace(var.kms_key_data_id)) > 0
    error_message = "kms_key_data_id must be a non-empty Cloud KMS crypto key ID from module.foundation."
  }
}

variable "enabled_services" {
  description = "Optional list of enabled GCP service APIs from module.foundation; enforces apply ordering so required APIs are enabled before data plane resources are created."
  type        = list(string)
  default     = []
}

variable "sql_ipv4_enabled" {
  description = "Policy-enforced guard controlling Cloud SQL public IPv4 exposure. Must always remain false (private IP only per INF-TF-DATA AC-2)."
  type        = bool
  default     = false

  validation {
    condition     = var.sql_ipv4_enabled == false
    error_message = "Cloud SQL public IPv4 is forbidden by policy (AC-2): sql_ipv4_enabled must be false."
  }
}

variable "sql_tier" {
  description = "Cloud SQL machine tier for Postgres 17 (defaults to db-custom-1-3840 which supports CMEK, PITR, and private IP)."
  type        = string
  default     = "db-custom-1-3840"

  validation {
    condition     = can(regex("^db-[a-z0-9-]+$", var.sql_tier))
    error_message = "sql_tier must be a valid Cloud SQL machine tier starting with db-."
  }
}

variable "sql_availability_type" {
  description = "Cloud SQL availability type (ZONAL or REGIONAL). Defaults to REGIONAL in prod and ZONAL in non-prod environments."
  type        = string
  default     = null

  validation {
    condition     = var.sql_availability_type == null ? true : contains(["ZONAL", "REGIONAL"], var.sql_availability_type)
    error_message = "sql_availability_type must be null, ZONAL, or REGIONAL."
  }
}

variable "sql_disk_size_gb" {
  description = "Initial Cloud SQL SSD storage size in GiB (disk autoresize is enabled)."
  type        = number
  default     = 20

  validation {
    condition     = var.sql_disk_size_gb >= 10 && floor(var.sql_disk_size_gb) == var.sql_disk_size_gb
    error_message = "sql_disk_size_gb must be an integer of at least 10 GiB."
  }
}

variable "sql_backup_start_time" {
  description = "Daily Cloud SQL automated backup window start time in HH:MM UTC."
  type        = string
  default     = "03:00"

  validation {
    condition     = can(regex("^([01][0-9]|2[0-3]):[0-5][0-9]$", var.sql_backup_start_time))
    error_message = "sql_backup_start_time must be formatted as HH:MM in 24-hour UTC (00:00 to 23:59)."
  }
}

variable "sql_transaction_log_retention_days" {
  description = "Number of days of transaction logs retained for Cloud SQL Point-in-Time Recovery (1-7 days)."
  type        = number
  default     = 7

  validation {
    condition     = var.sql_transaction_log_retention_days >= 1 && var.sql_transaction_log_retention_days <= 7 && floor(var.sql_transaction_log_retention_days) == var.sql_transaction_log_retention_days
    error_message = "sql_transaction_log_retention_days must be an integer between 1 and 7."
  }
}

variable "sql_retained_backups" {
  description = "Number of automated Cloud SQL backups retained."
  type        = number
  default     = 14

  validation {
    condition     = var.sql_retained_backups >= 7 && floor(var.sql_retained_backups) == var.sql_retained_backups
    error_message = "sql_retained_backups must be an integer of at least 7."
  }
}

variable "sql_database_name" {
  description = "Primary PostgreSQL database name created inside the Cloud SQL instance."
  type        = string
  default     = "hugo"

  validation {
    condition     = can(regex("^[a-z][a-z0-9_]{0,62}$", var.sql_database_name))
    error_message = "sql_database_name must be a valid lowercase PostgreSQL identifier."
  }
}

variable "sql_database_user" {
  description = "Application PostgreSQL user created inside the Cloud SQL instance."
  type        = string
  default     = "hugo"

  validation {
    condition     = can(regex("^[a-z][a-z0-9_]{0,62}$", var.sql_database_user))
    error_message = "sql_database_user must be a valid lowercase PostgreSQL role name."
  }
}

variable "sql_user_password" {
  description = "Optional explicit password for the built-in Cloud SQL application user; when null, a 32-character random password is generated."
  type        = string
  default     = null
  sensitive   = true

  validation {
    condition     = var.sql_user_password == null ? true : length(var.sql_user_password) >= 16
    error_message = "sql_user_password must be null or at least 16 characters long."
  }
}

variable "sql_deletion_protection" {
  description = "Whether Cloud SQL deletion protection is enabled. Defaults to true in prod and false in non-prod environments for safe teardown."
  type        = bool
  default     = null
}

variable "sql_instance_name_suffix" {
  description = "Optional lowercase suffix appended to the Cloud SQL instance name (useful when recreating an instance within GCP's 7-day name reuse window)."
  type        = string
  default     = ""

  validation {
    condition     = var.sql_instance_name_suffix == "" || can(regex("^[a-z0-9][a-z0-9-]{0,15}$", var.sql_instance_name_suffix))
    error_message = "sql_instance_name_suffix must be empty or 1-16 lowercase letters, digits, or hyphens."
  }
}

variable "redis_tier" {
  description = "Memorystore Redis tier (BASIC or STANDARD_HA). Defaults to STANDARD_HA in prod and BASIC in non-prod environments."
  type        = string
  default     = null

  validation {
    condition     = var.redis_tier == null ? true : contains(["BASIC", "STANDARD_HA"], var.redis_tier)
    error_message = "redis_tier must be null, BASIC, or STANDARD_HA."
  }
}

variable "redis_memory_size_gb" {
  description = "Memorystore Redis memory size in GiB."
  type        = number
  default     = 1

  validation {
    condition     = var.redis_memory_size_gb >= 1 && floor(var.redis_memory_size_gb) == var.redis_memory_size_gb
    error_message = "redis_memory_size_gb must be an integer of at least 1 GiB."
  }
}

variable "redis_version" {
  description = "Memorystore Redis major/minor engine version (must be Redis 7.x)."
  type        = string
  default     = "REDIS_7_2"

  validation {
    condition     = can(regex("^REDIS_7_[0-9]+$", var.redis_version))
    error_message = "redis_version must be a Memorystore Redis 7.x version (for example REDIS_7_2)."
  }
}

variable "bucket_force_destroy" {
  description = "Whether GCS buckets permit non-empty deletion on destroy. Defaults to false in prod and true in non-prod environments."
  type        = bool
  default     = null
}

variable "bucket_noncurrent_retention_days" {
  description = "Default number of days to retain noncurrent GCS object versions on blobs and plugins buckets before lifecycle deletion."
  type        = number
  default     = 30

  validation {
    condition     = var.bucket_noncurrent_retention_days >= 1 && floor(var.bucket_noncurrent_retention_days) == var.bucket_noncurrent_retention_days
    error_message = "bucket_noncurrent_retention_days must be an integer of at least 1 day."
  }
}

variable "secrets_manifest_path" {
  description = "Optional path override to scripts/secrets/manifest.yaml. When empty, defaults to the repository manifest relative to this module."
  type        = string
  default     = ""
}

variable "runtime_service_accounts" {
  description = "Optional map of runtime consumer name (matching scripts/secrets/manifest.yaml consumers such as hugo-cloud-api, hugo-cloud-hub, hugo-cloud-scheduler, hugo-cloud-worker, hugo-bifrost, or short keys api, hub, scheduler, worker, bifrost) to Google service account email. Grants per-secret roles/secretmanager.secretAccessor strictly to the consumers declared in the manifest."
  type        = map(string)
  default     = {}

  validation {
    condition = alltrue([
      for _, email in var.runtime_service_accounts :
      can(regex("^[a-z][a-z0-9-]{4,29}@[a-z][a-z0-9-]{4,28}[a-z0-9]\\.iam\\.gserviceaccount\\.com$", email))
    ])
    error_message = "Each runtime_service_accounts value must be a valid Google service account email (<name>@<project>.iam.gserviceaccount.com)."
  }

  validation {
    condition = length(distinct([
      for k in keys(var.runtime_service_accounts) :
      lookup({
        "api"       = "hugo-cloud-api"
        "hub"       = "hugo-cloud-hub"
        "scheduler" = "hugo-cloud-scheduler"
        "worker"    = "hugo-cloud-worker"
        "bifrost"   = "hugo-bifrost"
      }, k, k)
    ])) == length(keys(var.runtime_service_accounts))
    error_message = "runtime_service_accounts must not specify both a short alias (for example api) and its canonical consumer name (for example hugo-cloud-api)."
  }
}

variable "labels" {
  description = "Additional GCP labels merged onto label-capable data plane resources."
  type        = map(string)
  default     = {}

  validation {
    condition = alltrue([
      for k, v in var.labels :
      can(regex("^[a-z][a-z0-9_-]{0,62}$", k)) && can(regex("^[a-z0-9_-]{0,63}$", v))
    ])
    error_message = "labels keys and values must conform to GCP label syntax (lowercase letters, digits, underscores, hyphens)."
  }
}

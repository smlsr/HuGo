variable "project_id" {
  description = "GCP project ID where Cloud Build CI executes (for example hugo-517401)."
  type        = string

  validation {
    condition     = can(regex("^[a-z][a-z0-9-]{4,28}[a-z0-9]$", var.project_id))
    error_message = "project_id must be a valid GCP project ID (6-30 lowercase letters, digits, and hyphens)."
  }
}

variable "region" {
  description = "GCP region for the Cloud Build CI staging, logs, and cache GCS bucket."
  type        = string
  default     = "us-central1"

  validation {
    condition     = can(regex("^[a-z]+-[a-z]+[0-9]+$", var.region))
    error_message = "region must be a valid GCP region name (for example us-central1)."
  }
}

variable "env" {
  description = "HUGO environment label applied to Cloud Build CI resources (ci, dev, qa, uat, staging, prod)."
  type        = string
  default     = "ci"

  validation {
    condition     = contains(["ci", "dev", "qa", "uat", "staging", "prod"], var.env)
    error_message = "env must be one of: ci, dev, qa, uat, staging, prod."
  }
}

variable "bucket_name" {
  description = "Optional explicit GCS bucket name for Cloud Build staging, logs, caches, and artifacts; defaults to <project_id>-hugo-ci-cache."
  type        = string
  default     = null

  validation {
    condition     = var.bucket_name == null ? true : can(regex("^[a-z0-9][a-z0-9._-]{1,61}[a-z0-9]$", var.bucket_name))
    error_message = "bucket_name must be null or a valid GCS bucket name."
  }
}

variable "create_bucket" {
  description = "Whether this module creates and manages the CI staging/cache bucket (set false to attach IAM bindings to a pre-existing bucket without importing)."
  type        = bool
  default     = true
}

variable "create_worker_sa" {
  description = "Whether this module creates the dedicated Cloud Build worker service account (set false to attach IAM bindings to a pre-existing worker SA)."
  type        = bool
  default     = true
}

variable "enable_apis" {
  description = "Whether this module enables required Cloud Build CI APIs not already present in enabled_services."
  type        = bool
  default     = true
}

variable "skip_apis" {
  description = "Optional static list of GCP APIs already managed by module.foundation so for_each stays statically known during terraform import and fresh plans."
  type        = list(string)
  default     = []
}

variable "enabled_services" {
  description = "Optional list of GCP APIs already enabled by module.foundation so duplicate google_project_service resources are avoided."
  type        = list(string)
  default     = []
}

variable "worker_service_account_id" {
  description = "Account ID of the dedicated least-privilege Cloud Build execution service account."
  type        = string
  default     = "hugo-ci-cloudbuild"

  validation {
    condition     = can(regex("^[a-z][a-z0-9-]{4,28}[a-z0-9]$", var.worker_service_account_id))
    error_message = "worker_service_account_id must be 6-30 lowercase letters, digits, or hyphens."
  }
}

variable "submitter_service_accounts" {
  description = "List of CI submitter Google service account emails (such as GCP_SA deployer@<project>.iam.gserviceaccount.com) granted Cloud Build editor, bucket objectAdmin + legacyBucketReader (storage.buckets.get), and actAs permissions."
  type        = list(string)
  default     = []

  validation {
    condition = alltrue([
      for email in var.submitter_service_accounts :
      can(regex("^[a-zA-Z0-9._-]+@[a-z0-9-]+\\.iam\\.gserviceaccount\\.com$", trimspace(email))) &&
      lower(trimspace(email)) != "default" &&
      !can(regex("(?i)compute@developer\\.gserviceaccount\\.com$", trimspace(email)))
    ])
    error_message = "submitter_service_accounts must contain dedicated GCP service account emails and never the default Compute Engine service account."
  }
}

variable "staging_retention_days" {
  description = "Lifecycle expiration age in days for ephemeral Cloud Build staging tarballs, logs, and JUnit artifacts."
  type        = number
  default     = 14

  validation {
    condition     = var.staging_retention_days >= 1 && floor(var.staging_retention_days) == var.staging_retention_days
    error_message = "staging_retention_days must be a positive integer."
  }
}

variable "cache_retention_days" {
  description = "Lifecycle expiration age in days for warm Cloud Build toolchain, Go, pnpm, and pub caches."
  type        = number
  default     = 30

  validation {
    condition     = var.cache_retention_days >= 1 && floor(var.cache_retention_days) == var.cache_retention_days
    error_message = "cache_retention_days must be a positive integer."
  }
}

variable "force_destroy" {
  description = "Whether terraform destroy may delete the ephemeral CI staging/cache bucket when non-empty."
  type        = bool
  default     = true
}

variable "labels" {
  description = "Additional GCP labels merged onto label-capable Cloud Build CI resources."
  type        = map(string)
  default     = {}
}

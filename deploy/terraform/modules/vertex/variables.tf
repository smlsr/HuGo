variable "project_id" {
  description = "GCP project ID where Vertex AI inference runs."
  type        = string

  validation {
    condition     = can(regex("^[a-z][a-z0-9-]{4,28}[a-z0-9]$", var.project_id))
    error_message = "project_id must be a valid GCP project ID (6-30 lowercase letters, digits, and hyphens)."
  }
}

variable "env" {
  description = "HUGO cloud environment name (ci, dev, qa, uat, staging, prod)."
  type        = string

  validation {
    condition     = contains(["ci", "dev", "qa", "uat", "staging", "prod"], var.env)
    error_message = "env must be one of: ci, dev, qa, uat, staging, prod."
  }
}

variable "region" {
  description = "Primary GCP region for Vertex AI endpoints (for example us-central1 or global)."
  type        = string
  default     = "us-central1"

  validation {
    condition     = var.region == "global" || can(regex("^[a-z]+-[a-z]+[0-9]+$", var.region))
    error_message = "region must be 'global' or a valid GCP region name (for example us-central1)."
  }
}

variable "regions" {
  description = "Optional additional Vertex AI regions for multi-region discovery and fallback routing."
  type        = list(string)
  default     = []

  validation {
    condition = alltrue([
      for r in var.regions : r == "global" || can(regex("^[a-z]+-[a-z]+[0-9]+$", r))
    ])
    error_message = "Every entry in regions must be 'global' or a valid GCP region name (for example us-east5)."
  }
}

variable "quota_project_id" {
  description = "Optional GCP quota/billing project ID for Vertex AI x-goog-user-project requests; defaults to var.project_id."
  type        = string
  default     = null

  validation {
    condition     = var.quota_project_id == null ? true : can(regex("^[a-z][a-z0-9-]{4,28}[a-z0-9]$", var.quota_project_id))
    error_message = "quota_project_id must be null or a valid GCP project ID (6-30 lowercase letters, digits, and hyphens)."
  }
}

variable "bifrost_service_account_email" {
  description = "Google service account email used by the hugo-bifrost Workload Identity deployment."
  type        = string

  validation {
    condition = (
      can(regex("^[a-zA-Z0-9._-]+@[a-z0-9-]+\\.iam\\.gserviceaccount\\.com$", trimspace(var.bifrost_service_account_email))) &&
      lower(trimspace(var.bifrost_service_account_email)) != "default" &&
      !can(regex("(?i)compute@developer\\.gserviceaccount\\.com$", trimspace(var.bifrost_service_account_email)))
    )
    error_message = "bifrost_service_account_email must be a dedicated GCP service account email and must never use the default Compute Engine service account."
  }
}

variable "enabled_services" {
  description = "Optional list of GCP APIs already enabled by module.foundation (used to verify aiplatform.googleapis.com is enabled)."
  type        = list(string)
  default     = []
}

variable "enable_aiplatform_api" {
  description = "Whether this module enables aiplatform.googleapis.com on project_id (set false when module.foundation already manages it on project_id)."
  type        = bool
  default     = true
}

variable "grant_aiplatform_user" {
  description = "Whether this module binds roles/aiplatform.user to bifrost_service_account_email on project_id (set false when module.gke already manages the identical binding on project_id)."
  type        = bool
  default     = true
}

variable "grant_service_usage_consumer" {
  description = "Whether to grant roles/serviceusage.serviceUsageConsumer to bifrost_service_account_email on the quota project for x-goog-user-project Vertex requests."
  type        = bool
  default     = true
}

variable "manage_org_policy" {
  description = "Whether to manage the project-level constraints/vertexai.allowedModels organization policy (defaults to false because installer roles do not require orgpolicy.policyAdmin and GCP allows all models when unset)."
  type        = bool
  default     = false
}

variable "org_policy_inherit_from_parent" {
  description = "When manage_org_policy is true, whether the project-level vertexai.allowedModels policy inherits parent folder/org rules."
  type        = bool
  default     = false
}

variable "org_policy_allowed_models" {
  description = "Optional explicit list of Model Garden allowed values (<publishers/<pub>/models/<id>:<action>>) when manage_org_policy is true; empty list sets allow_all = TRUE."
  type        = list(string)
  default     = []

  validation {
    condition = alltrue([
      for entry in var.org_policy_allowed_models :
      can(regex("^publishers/[a-z0-9-]+/models/[a-zA-Z0-9._-]+:(predict|deploy|tune)$", entry))
    ])
    error_message = "Each org_policy_allowed_models entry must match publishers/<publisher>/models/<model>:(predict|deploy|tune)."
  }
}

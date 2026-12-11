variable "project_id" {
  description = "GCP project ID where HUGO Cloud Monitoring alert policies, dashboards, and OTel collector IAM bindings are provisioned."
  type        = string

  validation {
    condition     = can(regex("^[a-z][a-z0-9-]{4,28}[a-z0-9]$", var.project_id))
    error_message = "project_id must be a valid GCP project ID (6-30 lowercase letters, digits, and hyphens)."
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

variable "enabled_services" {
  description = "Optional list of enabled GCP service APIs from module.foundation; enforces apply ordering so monitoring, cloudtrace, and logging APIs are enabled before observability resources are created."
  type        = list(string)
  default     = []
}

variable "otel_collector_service_account_email" {
  description = "Dedicated least-privilege Google service account email bound to the hugo-otel-collector Kubernetes ServiceAccount via Workload Identity (must never be the default Compute Engine SA)."
  type        = string

  validation {
    condition = (
      can(regex("^[a-z][a-z0-9-]{4,29}@[a-z][a-z0-9-]{4,28}[a-z0-9]\\.iam\\.gserviceaccount\\.com$", trimspace(var.otel_collector_service_account_email))) &&
      lower(trimspace(var.otel_collector_service_account_email)) != "default" &&
      !can(regex("(?i)compute@developer\\.gserviceaccount\\.com$", trimspace(var.otel_collector_service_account_email)))
    )
    error_message = "otel_collector_service_account_email must be a dedicated <name>@<project>.iam.gserviceaccount.com service account (never the default Compute Engine SA)."
  }
}

variable "manage_collector_iam" {
  description = "Whether this module creates project IAM bindings (monitoring.metricWriter, cloudtrace.agent, logging.logWriter) for the OTel collector SA. Set to false when module.gke already owns those identical bindings in the same Terraform root state."
  type        = bool
  default     = true
}

variable "notification_channels" {
  description = "Optional list of Cloud Monitoring notification channel resource names attached to the fleet version drift alert policy."
  type        = list(string)
  default     = []

  validation {
    condition = alltrue([
      for ch in var.notification_channels :
      can(regex("^projects/[a-z][a-z0-9-]{4,28}[a-z0-9]/notificationChannels/[0-9]+$", ch))
    ])
    error_message = "Each notification_channels entry must match projects/<project-id>/notificationChannels/<id>."
  }
}

variable "fleet_drift_duration" {
  description = "Duration for which hugo.fleet.version_match must remain below 1 outside an upgrade window before firing (defaults to 900s = 15 minutes per OBSERVABILITY.md and VERSIONING.md VER-025)."
  type        = string
  default     = "900s"

  validation {
    condition     = can(regex("^[0-9]+s$", var.fleet_drift_duration)) && tonumber(trimsuffix(var.fleet_drift_duration, "s")) >= 60
    error_message = "fleet_drift_duration must be an integer duration in seconds of at least 60s (default 900s)."
  }
}

variable "alert_enabled" {
  description = "Whether the fleet version drift Cloud Monitoring alert policy is enabled."
  type        = bool
  default     = true
}

variable "labels" {
  description = "Additional GCP labels merged onto label-capable observability resources."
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

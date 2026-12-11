variable "project_id" {
  description = "GCP project ID for the dev environment."
  type        = string

  validation {
    condition     = can(regex("^[a-z][a-z0-9-]{4,28}[a-z0-9]$", var.project_id))
    error_message = "project_id must be a valid GCP project ID (6-30 lowercase letters, digits, and hyphens)."
  }
}

variable "region" {
  description = "Primary GCP region for the dev environment."
  type        = string
  default     = "us-central1"

  validation {
    condition     = can(regex("^[a-z]+-[a-z]+[0-9]+$", var.region))
    error_message = "region must be a valid GCP region name (for example us-central1)."
  }
}

variable "impersonate_service_account" {
  description = "Optional installer service account email to impersonate; defaults to GOOGLE_IMPERSONATE_SERVICE_ACCOUNT when null."
  type        = string
  default     = null
}

variable "primary_subnet_cidr" {
  description = "Primary IPv4 CIDR range for the dev regional subnet."
  type        = string
  default     = "10.10.0.0/20"
}

variable "pods_secondary_cidr" {
  description = "Secondary IPv4 CIDR range on the dev subnet reserved for GKE Autopilot pods."
  type        = string
  default     = "10.20.0.0/16"
}

variable "services_secondary_cidr" {
  description = "Secondary IPv4 CIDR range on the dev subnet reserved for GKE Autopilot services."
  type        = string
  default     = "10.30.0.0/20"
}

variable "private_service_access_cidr" {
  description = "Internal IPv4 CIDR range allocated for dev Private Service Access peering."
  type        = string
  default     = "10.40.0.0/16"
}

variable "artifact_registry_immutable_tags" {
  description = "Whether the dev Artifact Registry repository enforces immutable image tags (defaults to false for Cosign .sig/.att tag compatibility and zero plan drift)."
  type        = bool
  default     = false
}

variable "labels" {
  description = "Additional GCP labels merged onto label-capable dev resources."
  type        = map(string)
  default     = {}
}

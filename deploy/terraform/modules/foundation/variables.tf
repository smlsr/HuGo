variable "project_id" {
  description = "GCP project ID where HUGO foundation resources are provisioned."
  type        = string

  validation {
    condition     = can(regex("^[a-z][a-z0-9-]{4,28}[a-z0-9]$", var.project_id))
    error_message = "project_id must be a valid GCP project ID (6-30 lowercase letters, digits, and hyphens)."
  }
}

variable "region" {
  description = "Primary GCP region for regional foundation resources (subnet, router, NAT, Artifact Registry, KMS)."
  type        = string
  default     = "us-central1"

  validation {
    condition     = can(regex("^[a-z]+-[a-z]+[0-9]+$", var.region))
    error_message = "region must be a valid GCP region name (for example us-central1)."
  }
}

variable "env" {
  description = "Deployment environment name (for example dev, ci, qa, staging, uat, prod)."
  type        = string

  validation {
    condition     = can(regex("^[a-z][a-z0-9-]{0,19}$", var.env))
    error_message = "env must start with a lowercase letter and contain at most 20 lowercase letters, digits, or hyphens."
  }
}

variable "additional_services" {
  description = "Optional extra GCP service APIs (<name>.googleapis.com) to enable in addition to the required INFRA.md service list."
  type        = list(string)
  default     = []

  validation {
    condition     = alltrue([for s in var.additional_services : can(regex("^[a-z0-9-]+\\.googleapis\\.com$", s))])
    error_message = "Each entry in additional_services must be a valid *.googleapis.com service name."
  }
}

variable "primary_subnet_cidr" {
  description = "Primary IPv4 CIDR range for the regional HUGO subnet."
  type        = string
  default     = "10.10.0.0/20"

  validation {
    condition     = can(cidrhost(var.primary_subnet_cidr, 0))
    error_message = "primary_subnet_cidr must be a valid IPv4 CIDR block."
  }
}

variable "pods_secondary_cidr" {
  description = "Secondary IPv4 CIDR range on the primary subnet reserved for GKE Autopilot pods."
  type        = string
  default     = "10.20.0.0/16"

  validation {
    condition     = can(cidrhost(var.pods_secondary_cidr, 0))
    error_message = "pods_secondary_cidr must be a valid IPv4 CIDR block."
  }
}

variable "services_secondary_cidr" {
  description = "Secondary IPv4 CIDR range on the primary subnet reserved for GKE Autopilot services."
  type        = string
  default     = "10.30.0.0/20"

  validation {
    condition     = can(cidrhost(var.services_secondary_cidr, 0))
    error_message = "services_secondary_cidr must be a valid IPv4 CIDR block."
  }
}

variable "private_service_access_cidr" {
  description = "Internal IPv4 CIDR range allocated for Private Service Access peering (Cloud SQL, Memorystore Redis)."
  type        = string
  default     = "10.40.0.0/16"

  validation {
    condition     = can(cidrhost(var.private_service_access_cidr, 0))
    error_message = "private_service_access_cidr must be a valid IPv4 CIDR block."
  }
}

variable "artifact_registry_repository_id" {
  description = "Artifact Registry Docker repository ID for HUGO container images."
  type        = string
  default     = "hugo"

  validation {
    condition     = can(regex("^[a-z][a-z0-9-]{0,62}$", var.artifact_registry_repository_id))
    error_message = "artifact_registry_repository_id must be a valid lowercase Artifact Registry repository ID."
  }
}

variable "artifact_registry_immutable_tags" {
  description = "Whether Artifact Registry enforces immutable image tags. Defaults to false so Cosign can attach/update digest-derived .sig/.att referrer tags in the same repository without HTTP 400; when false, docker_config is omitted to avoid post-apply plan drift."
  type        = bool
  default     = false
}

variable "kms_rotation_period" {
  description = "Automatic rotation period for KMS crypto keys in seconds (minimum 86400s; default 90 days)."
  type        = string
  default     = "7776000s"

  validation {
    condition     = can(regex("^[0-9]+s$", var.kms_rotation_period)) && tonumber(trimsuffix(var.kms_rotation_period, "s")) >= 86400
    error_message = "kms_rotation_period must be an integer duration in seconds of at least 86400s."
  }
}

variable "kms_destroy_scheduled_duration" {
  description = "Scheduled destruction window for KMS crypto key versions in seconds (minimum 86400s; default 30 days)."
  type        = string
  default     = "2592000s"

  validation {
    condition     = can(regex("^[0-9]+s$", var.kms_destroy_scheduled_duration)) && tonumber(trimsuffix(var.kms_destroy_scheduled_duration, "s")) >= 86400
    error_message = "kms_destroy_scheduled_duration must be an integer duration in seconds of at least 86400s."
  }
}

variable "kms_protection_level" {
  description = "Protection level for KMS crypto keys (SOFTWARE or HSM)."
  type        = string
  default     = "SOFTWARE"

  validation {
    condition     = contains(["SOFTWARE", "HSM"], var.kms_protection_level)
    error_message = "kms_protection_level must be either SOFTWARE or HSM."
  }
}

variable "labels" {
  description = "Additional GCP labels merged onto label-capable foundation resources."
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

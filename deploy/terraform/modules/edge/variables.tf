variable "project_id" {
  description = "GCP project ID where HUGO edge resources (global static IP, Cloud DNS, Certificate Manager) are provisioned."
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

variable "domain" {
  description = "Base DNS domain for the environment edge zone (hosts app.<domain>, api.<domain>, and otlp.<domain> are created under this domain)."
  type        = string

  validation {
    condition     = can(regex("^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$", var.domain))
    error_message = "domain must be a valid lowercase DNS domain without a leading or trailing dot (for example dev.hugo.example.com)."
  }
}

variable "enabled_services" {
  description = "Optional list of enabled GCP service APIs from module.foundation; enforces apply ordering so Compute, Cloud DNS, and Certificate Manager APIs are enabled before edge resources are created."
  type        = list(string)
  default     = []
}

variable "create_dns_zone" {
  description = "Whether to create a new public Cloud DNS managed zone for var.domain. When false, looks up var.existing_dns_zone_name."
  type        = bool
  default     = true
}

variable "existing_dns_zone_name" {
  description = "Name of an existing Cloud DNS managed zone to reuse when create_dns_zone is false."
  type        = string
  default     = ""

  validation {
    condition     = var.existing_dns_zone_name == "" || can(regex("^[a-z][a-z0-9-]{0,62}$", var.existing_dns_zone_name))
    error_message = "existing_dns_zone_name must be empty or a valid lowercase Cloud DNS managed zone name."
  }
}

variable "dns_ttl" {
  description = "TTL in seconds for public A records and DNS authorization CNAME records."
  type        = number
  default     = 300

  validation {
    condition     = var.dns_ttl >= 60 && floor(var.dns_ttl) == var.dns_ttl
    error_message = "dns_ttl must be an integer of at least 60 seconds."
  }
}

variable "certificate_scope" {
  description = "Certificate Manager scope for the managed edge TLS certificate (DEFAULT is required for global external GKE Gateway certificate maps)."
  type        = string
  default     = "DEFAULT"

  validation {
    condition     = contains(["DEFAULT", "EDGE_CACHE", "ALL_REGIONS"], var.certificate_scope)
    error_message = "certificate_scope must be DEFAULT, EDGE_CACHE, or ALL_REGIONS."
  }
}

variable "labels" {
  description = "Additional GCP labels merged onto label-capable edge resources."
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

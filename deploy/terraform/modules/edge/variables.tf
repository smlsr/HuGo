variable "project_id" {
  description = "GCP project ID where HUGO edge resources (global static IP, Certificate Manager, Cloud Armor, optional Cloud DNS) are provisioned."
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

variable "site_domain" {
  description = "Public site hostname (for example hugoai.smldev.net). Web UI, /api/, /scim/, the hub tunnel and OTLP all serve on https://<site_domain>; changing it is the only edit a domain rename needs."
  type        = string

  validation {
    condition     = can(regex("^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$", var.site_domain))
    error_message = "site_domain must be a valid lowercase DNS hostname without a scheme, port, or leading/trailing dot (for example hugoai.smldev.net)."
  }
}

variable "host_overrides" {
  description = "Optional dedicated hostnames per role (keys app, api, otlp). Empty or missing keys serve on site_domain."
  type        = map(string)
  default     = {}

  validation {
    condition = alltrue([
      for k, v in var.host_overrides :
      contains(["app", "api", "otlp"], k) && (
        trimspace(v) == "" ||
        can(regex("^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$", trimspace(v)))
      )
    ])
    error_message = "host_overrides keys must be app, api, or otlp and values must be empty or valid lowercase DNS hostnames."
  }
}

variable "enabled_services" {
  description = "Optional list of enabled GCP service APIs from module.foundation; enforces apply ordering so Compute, Cloud DNS, and Certificate Manager APIs are enabled before edge resources are created."
  type        = list(string)
  default     = []
}

variable "manage_static_ip" {
  description = "Whether Terraform creates and owns the global external static IPv4 resource hugo-<env>-edge-ip. False (default, CR-020) reads the permanent pre-reserved IP via a read-only data source so deploys, cloud-down, terraform destroy, and cluster re-creates can never delete or reprovision the published DNS IP."
  type        = bool
  default     = false
}

variable "expected_static_ip_address" {
  description = "Optional pinned IPv4 address for hugo-<env>-edge-ip (for example 34.160.60.200 for dev in hugo-517401). When non-empty, Terraform verifies the resolved address equals this value and refuses to drift DNS."
  type        = string
  default     = ""

  validation {
    condition = (
      trimspace(var.expected_static_ip_address) == "" ||
      can(regex("^((25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9]?[0-9])\\.){3}(25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9]?[0-9])$", trimspace(var.expected_static_ip_address)))
    )
    error_message = "expected_static_ip_address must be empty or a valid IPv4 address (for example 34.160.60.200)."
  }
}

variable "manage_dns_zone" {
  description = "Whether Terraform manages DNS in Google Cloud DNS (A records plus Certificate Manager DNS authorizations). False (default) is external DNS mode: the operator publishes output.required_dns_records and the certificate uses load balancer authorization."
  type        = bool
  default     = false
}

variable "create_dns_zone" {
  description = "When manage_dns_zone is true: create a new public Cloud DNS managed zone for dns_zone_domain (true) or look up existing_dns_zone_name (false)."
  type        = bool
  default     = true
}

variable "dns_zone_domain" {
  description = "When manage_dns_zone and create_dns_zone are true: DNS name of the zone to create (optional trailing dot is normalized). Defaults to site_domain."
  type        = string
  default     = ""

  validation {
    condition = (
      trimspace(var.dns_zone_domain) == "" ||
      can(regex("^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+\\.?$", trimspace(var.dns_zone_domain)))
    )
    error_message = "dns_zone_domain must be empty or a valid lowercase DNS hostname with at most one trailing dot (for example smldev.net or smldev.net.)."
  }
}

variable "existing_dns_zone_name" {
  description = "Name of an existing Cloud DNS managed zone to reuse when manage_dns_zone is true and create_dns_zone is false."
  type        = string
  default     = ""

  validation {
    condition     = var.existing_dns_zone_name == "" || can(regex("^[a-z][a-z0-9-]{0,62}$", var.existing_dns_zone_name))
    error_message = "existing_dns_zone_name must be empty or a valid lowercase Cloud DNS managed zone name."
  }
}

variable "dns_ttl" {
  description = "TTL in seconds for A records and DNS authorization CNAME records (also reported in required_dns_records for external DNS)."
  type        = number
  default     = 300

  validation {
    condition     = var.dns_ttl >= 60 && floor(var.dns_ttl) == var.dns_ttl
    error_message = "dns_ttl must be an integer of at least 60 seconds."
  }
}

variable "certificate_scope" {
  description = "Certificate Manager scope for the managed edge TLS certificate (DEFAULT is required for global external GKE Gateway certificate maps and for load balancer authorization)."
  type        = string
  default     = "DEFAULT"

  validation {
    condition     = contains(["DEFAULT", "EDGE_CACHE", "ALL_REGIONS"], var.certificate_scope)
    error_message = "certificate_scope must be DEFAULT, EDGE_CACHE, or ALL_REGIONS."
  }
}

variable "enable_cloud_armor" {
  description = "Whether to create the Cloud Armor edge security policy hugo-<env>-edge-armor attached to Gateway backends."
  type        = bool
  default     = true
}

variable "enable_adaptive_protection" {
  description = "Whether to enable Cloud Armor Adaptive Protection L7 DDoS defense on the edge policy (requires Cloud Armor Managed Protection Plus enrollment; default false so standard GCP projects do not fail apply with HTTP 403)."
  type        = bool
  default     = false
}

variable "armor_rate_limit_per_minute" {
  description = "Requests per minute allowed per client IP before Cloud Armor answers 429."
  type        = number
  default     = 1200

  validation {
    condition     = var.armor_rate_limit_per_minute >= 1 && floor(var.armor_rate_limit_per_minute) == var.armor_rate_limit_per_minute
    error_message = "armor_rate_limit_per_minute must be a positive integer."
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

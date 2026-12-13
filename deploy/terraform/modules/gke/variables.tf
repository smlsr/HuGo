variable "project_id" {
  description = "GCP project ID where the GKE Autopilot cluster and workload identities are provisioned."
  type        = string

  validation {
    condition     = can(regex("^[a-z][a-z0-9-]{4,28}[a-z0-9]$", var.project_id))
    error_message = "project_id must be a valid GCP project ID (6-30 lowercase letters, digits, and hyphens)."
  }
}

variable "region" {
  description = "GCP region for the regional GKE Autopilot cluster."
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
    condition     = can(regex("^[a-z][a-z0-9-]{0,14}$", var.env))
    error_message = "env must start with a lowercase letter and contain at most 15 lowercase letters, digits, or hyphens so derived GCP service account IDs stay within 30 characters."
  }
}

variable "enabled_services" {
  description = "List of enabled GCP APIs from the foundation module (ensures container/iam APIs are enabled before GKE creation)."
  type        = list(string)
  default     = []
}

variable "vpc_id" {
  description = "Resource ID of the VPC network from the foundation module."
  type        = string

  validation {
    condition     = length(trimspace(var.vpc_id)) > 0
    error_message = "vpc_id must be a non-empty VPC resource ID or self link."
  }
}

variable "subnet_id" {
  description = "Resource ID of the regional primary subnet from the foundation module."
  type        = string

  validation {
    condition     = length(trimspace(var.subnet_id)) > 0
    error_message = "subnet_id must be a non-empty subnetwork resource ID or self link."
  }
}

variable "pods_secondary_range_name" {
  description = "Name of the subnet secondary IP range reserved for GKE pods."
  type        = string

  validation {
    condition     = length(trimspace(var.pods_secondary_range_name)) > 0
    error_message = "pods_secondary_range_name must be non-empty."
  }
}

variable "services_secondary_range_name" {
  description = "Name of the subnet secondary IP range reserved for GKE services."
  type        = string

  validation {
    condition     = length(trimspace(var.services_secondary_range_name)) > 0
    error_message = "services_secondary_range_name must be non-empty."
  }
}

variable "master_ipv4_cidr_block" {
  description = "Internal /28 IPv4 CIDR block for the GKE private control plane."
  type        = string
  default     = "172.16.0.0/28"

  validation {
    condition     = can(cidrhost(var.master_ipv4_cidr_block, 0)) && tonumber(split("/", var.master_ipv4_cidr_block)[1]) == 28
    error_message = "master_ipv4_cidr_block must be a valid /28 IPv4 CIDR block."
  }
}

variable "enable_private_endpoint" {
  description = "Whether to restrict the GKE control plane endpoint to private VPC access only (false allows short-lived OAuth access via make kube)."
  type        = bool
  default     = false
}

variable "master_authorized_networks" {
  description = "Optional list of CIDR blocks allowed to reach the GKE control plane endpoint."
  type = list(object({
    cidr_block   = string
    display_name = string
  }))
  default = []
}

variable "deletion_protection" {
  description = "Whether Terraform deletion protection is enabled on the GKE cluster (false for non-prod dev/ci environments so make cloud-down succeeds)."
  type        = bool
  default     = false
}

variable "node_service_account" {
  description = "Optional custom Google service account email for GKE Autopilot nodes. Defaults to a dedicated least-privilege hugo-<env>-gke-nodes GSA when null or empty; default Compute Engine service account is forbidden."
  type        = string
  default     = null

  validation {
    condition = var.node_service_account == null ? true : (
      trimspace(var.node_service_account) == "" || (
        lower(trimspace(var.node_service_account)) != "default" &&
        !can(regex("(?i)compute@developer\\.gserviceaccount\\.com$", trimspace(var.node_service_account))) &&
        can(regex("^[a-z0-9._-]+@[a-z0-9-]+\\.iam\\.gserviceaccount\\.com$", lower(trimspace(var.node_service_account))))
      )
    )
    error_message = "node_service_account must not use the default Compute Engine service account ('default' or *-compute@developer.gserviceaccount.com); provide a dedicated IAM service account or leave null/empty."
  }
}

variable "workload_service_account_overrides" {
  description = "Optional map of workload key (api, hub, scheduler, worker, bifrost, otel) to an existing custom Google service account email. Default Compute Engine service accounts are rejected by policy (AC-2)."
  type        = map(string)
  default     = {}

  validation {
    condition = alltrue([
      for k, email in var.workload_service_account_overrides :
      contains(["api", "hub", "scheduler", "worker", "bifrost", "otel"], k) &&
      lower(trimspace(email)) != "default" &&
      !can(regex("(?i)compute@developer\\.gserviceaccount\\.com$", trimspace(email))) &&
      can(regex("^[a-z0-9._-]+@[a-z0-9-]+\\.iam\\.gserviceaccount\\.com$", lower(trimspace(email))))
    ])
    error_message = "workload_service_account_overrides keys must be in {api, hub, scheduler, worker, bifrost, otel} and must never use the default Compute Engine service account ('default' or *-compute@developer.gserviceaccount.com)."
  }
}

variable "artifact_registry_repository_id" {
  description = "Optional Artifact Registry repository ID from foundation so GKE nodes receive least-privilege roles/artifactregistry.reader on that repository."
  type        = string
  default     = null
}

variable "grant_artifact_registry_reader" {
  description = "Optional explicit toggle for binding roles/artifactregistry.reader on artifact_registry_repository_id so count stays statically known before foundation is applied."
  type        = bool
  default     = null
}

variable "kms_key_ids" {
  description = "Map of Cloud KMS crypto key names (data, tokens) to resource IDs from foundation for least-privilege encrypt/decrypt IAM bindings."
  type        = map(string)
  default     = {}
}

variable "storage_object_admin_buckets" {
  description = "Optional map of statically known bucket keys (for example deterministic bucket names or logical roles) to GCS bucket names on which api, scheduler, and worker receive least-privilege roles/storage.objectAdmin."
  type        = map(string)
  default     = {}
}

variable "grant_project_secret_accessor" {
  description = "Whether to grant project-level roles/secretmanager.secretAccessor to runtime SAs (set false once INF-TF-DATA binds per-secret IAM exclusively)."
  type        = bool
  default     = true
}

variable "labels" {
  description = "Additional GCP labels merged onto label-capable GKE resources."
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

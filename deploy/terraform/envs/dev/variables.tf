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

variable "gke_master_ipv4_cidr_block" {
  description = "Internal /28 IPv4 CIDR block for the dev GKE Autopilot private control plane."
  type        = string
  default     = "172.16.0.0/28"
}

variable "gke_enable_private_endpoint" {
  description = "Whether the dev GKE control plane endpoint is restricted to private VPC access only."
  type        = bool
  default     = false
}

variable "gke_deletion_protection" {
  description = "Whether deletion protection is enabled on the dev GKE cluster (false so make cloud-down succeeds in non-prod)."
  type        = bool
  default     = false
}

variable "gke_node_service_account" {
  description = "Optional custom node service account email for dev GKE Autopilot (must never be the default Compute Engine service account)."
  type        = string
  default     = null

  validation {
    condition = var.gke_node_service_account == null ? true : (
      trimspace(var.gke_node_service_account) == "" || (
        lower(trimspace(var.gke_node_service_account)) != "default" &&
        !can(regex("(?i)compute@developer\\.gserviceaccount\\.com$", trimspace(var.gke_node_service_account)))
      )
    )
    error_message = "gke_node_service_account must never use the default Compute Engine service account."
  }
}

variable "gke_workload_service_account_overrides" {
  description = "Optional map of workload key to custom Google service account email (default Compute Engine service accounts are rejected by policy)."
  type        = map(string)
  default     = {}

  validation {
    condition = alltrue([
      for _, email in var.gke_workload_service_account_overrides :
      lower(trimspace(email)) != "default" &&
      !can(regex("(?i)compute@developer\\.gserviceaccount\\.com$", trimspace(email)))
    ])
    error_message = "gke_workload_service_account_overrides must never use the default Compute Engine service account."
  }
}

variable "gke_grant_project_secret_accessor" {
  description = "Whether dev GKE also grants project-wide roles/secretmanager.secretAccessor (defaults to false because module.data binds strictly per-secret IAM for every runtime consumer in scripts/secrets/manifest.yaml)."
  type        = bool
  default     = false
}

variable "labels" {
  description = "Additional GCP labels merged onto label-capable dev resources."
  type        = map(string)
  default     = {}
}

variable "sql_ipv4_enabled" {
  description = "Policy-enforced guard controlling dev Cloud SQL public IPv4 exposure (must remain false)."
  type        = bool
  default     = false

  validation {
    condition     = var.sql_ipv4_enabled == false
    error_message = "Cloud SQL public IPv4 is forbidden by policy (AC-2): sql_ipv4_enabled must be false."
  }
}

variable "sql_tier" {
  description = "Cloud SQL machine tier for the dev Postgres 17 instance."
  type        = string
  default     = "db-custom-1-3840"
}

variable "sql_disk_size_gb" {
  description = "Initial Cloud SQL SSD storage size in GiB for dev."
  type        = number
  default     = 20
}

variable "sql_deletion_protection" {
  description = "Whether dev Cloud SQL enables deletion protection (defaults to false for safe non-prod teardown)."
  type        = bool
  default     = false
}

variable "redis_memory_size_gb" {
  description = "Memorystore Redis memory size in GiB for dev."
  type        = number
  default     = 1
}

variable "data_runtime_service_accounts" {
  description = "Optional map of runtime consumer name to Google service account email granted least-privilege Secret Manager access in dev."
  type        = map(string)
  default     = {}
}

variable "observability_notification_channels" {
  description = "Optional Cloud Monitoring notification channel resource names attached to the dev fleet version drift alert policy."
  type        = list(string)
  default     = []
}

variable "observability_fleet_drift_duration" {
  description = "Duration for which hugo.fleet.version_match must remain below 1 outside an upgrade window before firing in dev."
  type        = string
  default     = "900s"
}

variable "observability_alert_enabled" {
  description = "Whether the dev fleet version drift Cloud Monitoring alert policy is enabled."
  type        = bool
  default     = true
}

variable "site_domain" {
  description = "Public site hostname for dev (https://<site_domain> serves the Web UI, /api/, /scim/, the hub tunnel and OTLP). The one value a domain rename changes: set TF_VAR_site_domain / SITE_DOMAIN or run make set-domain."
  type        = string
  default     = "hugoai.smldev.net"
}

variable "edge_host_overrides" {
  description = "Optional dedicated dev hostnames per role (keys app, api, otlp); empty serves every role on site_domain."
  type        = map(string)
  default     = {}
}

variable "edge_manage_dns_zone" {
  description = "Whether dev manages DNS in Google Cloud DNS (true) or runs in external DNS mode (false, default) where the operator publishes edge_required_dns_records."
  type        = bool
  default     = false
}

variable "edge_create_dns_zone" {
  description = "When edge_manage_dns_zone is true: create a new Cloud DNS managed zone (true) or reuse edge_existing_dns_zone_name (false)."
  type        = bool
  default     = true
}

variable "edge_dns_zone_domain" {
  description = "When edge_manage_dns_zone and edge_create_dns_zone are true: DNS name of the Cloud DNS managed zone to create (defaults to site_domain; an optional trailing dot is normalized)."
  type        = string
  default     = ""
}

variable "edge_existing_dns_zone_name" {
  description = "Existing Cloud DNS managed zone name reused when edge_manage_dns_zone is true and edge_create_dns_zone is false."
  type        = string
  default     = ""
}

variable "edge_dns_ttl" {
  description = "TTL in seconds for dev edge DNS records."
  type        = number
  default     = 300
}

variable "edge_enable_cloud_armor" {
  description = "Whether dev attaches the Cloud Armor edge policy hugo-dev-edge-armor to Gateway backends."
  type        = bool
  default     = true
}

variable "edge_enable_adaptive_protection" {
  description = "Whether dev enables Cloud Armor Adaptive Protection L7 DDoS defense (requires Managed Protection Plus; defaults to false in dev)."
  type        = bool
  default     = false
}

variable "edge_armor_rate_limit_per_minute" {
  description = "Requests per minute allowed per client IP at the dev edge before Cloud Armor answers 429."
  type        = number
  default     = 1200
}

variable "edge_manage_static_ip" {
  description = "Whether Terraform creates and owns hugo-dev-edge-ip. Defaults to false (CR-020) so Terraform reads the permanent pre-reserved IP via a read-only data source and deploys, teardowns, and re-creates can never delete or reprovision it."
  type        = bool
  default     = false
}

variable "edge_expected_static_ip" {
  description = "Optional pinned IPv4 address for hugo-dev-edge-ip. When empty and project_id is hugo-517401, dev automatically pins the reserved permanent address 34.160.60.200 (CR-020)."
  type        = string
  default     = ""

  validation {
    condition = (
      trimspace(var.edge_expected_static_ip) == "" ||
      can(regex("^((25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9]?[0-9])\\.){3}(25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9]?[0-9])$", trimspace(var.edge_expected_static_ip)))
    )
    error_message = "edge_expected_static_ip must be empty or a valid IPv4 address (for example 34.160.60.200)."
  }
}

variable "vertex_regions" {
  description = "Optional additional Vertex AI regions for dev model discovery and fallback routing."
  type        = list(string)
  default     = []
}

variable "vertex_quota_project_id" {
  description = "Optional GCP quota/billing project ID for dev Vertex AI requests; defaults to var.project_id."
  type        = string
  default     = null
}

variable "vertex_grant_aiplatform_user" {
  description = "Whether module.vertex also manages roles/aiplatform.user on var.project_id (defaults to false in dev because module.gke already binds roles/aiplatform.user to the bifrost GSA)."
  type        = bool
  default     = false
}

variable "vertex_manage_org_policy" {
  description = "Whether module.vertex manages the project-level constraints/vertexai.allowedModels org policy in dev."
  type        = bool
  default     = false
}

variable "vertex_org_policy_allowed_models" {
  description = "Optional explicit Model Garden allowlist entries when vertex_manage_org_policy is true."
  type        = list(string)
  default     = []
}

variable "cloudbuild_create_bucket" {
  description = "Whether module.cloudbuild creates and manages the CI cache/staging bucket in dev (pre-existing bootstrapped buckets are automatically imported before apply by scripts/cloud/adopt-cloudbuild.sh)."
  type        = bool
  default     = true
}

variable "cloudbuild_create_worker_sa" {
  description = "Whether module.cloudbuild creates the dedicated Cloud Build worker SA in dev (pre-existing worker SAs are automatically imported before apply by scripts/cloud/adopt-cloudbuild.sh)."
  type        = bool
  default     = true
}

variable "cloudbuild_submitter_service_accounts" {
  description = "Optional list of CI submitter Google service account emails (such as GCP_SA deployer@<project>.iam.gserviceaccount.com) granted Cloud Build editor, cache bucket objectAdmin + legacyBucketReader, and worker actAs permissions."
  type        = list(string)
  default     = []

  validation {
    condition = alltrue([
      for email in var.cloudbuild_submitter_service_accounts :
      can(regex("^[a-zA-Z0-9._-]+@[a-z0-9-]+\\.iam\\.gserviceaccount\\.com$", trimspace(email))) &&
      lower(trimspace(email)) != "default" &&
      !can(regex("(?i)compute@developer\\.gserviceaccount\\.com$", trimspace(email)))
    ])
    error_message = "cloudbuild_submitter_service_accounts must contain dedicated GCP service account emails and never the default Compute Engine service account."
  }
}

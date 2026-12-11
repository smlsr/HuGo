locals {
  # Complete GCP API service list from docs/spec/INFRA.md (including aiplatform.googleapis.com).
  core_services = toset([
    "aiplatform.googleapis.com",
    "artifactregistry.googleapis.com",
    "certificatemanager.googleapis.com",
    "cloudkms.googleapis.com",
    "cloudtrace.googleapis.com",
    "compute.googleapis.com",
    "container.googleapis.com",
    "dns.googleapis.com",
    "iam.googleapis.com",
    "iamcredentials.googleapis.com",
    "logging.googleapis.com",
    "monitoring.googleapis.com",
    "redis.googleapis.com",
    "secretmanager.googleapis.com",
    "servicenetworking.googleapis.com",
    "sqladmin.googleapis.com",
    "storage.googleapis.com",
    "sts.googleapis.com",
  ])

  services = setunion(local.core_services, toset(var.additional_services))

  kms_keys = toset([
    "data",
    "tokens",
  ])

  name_prefix = "hugo-${var.env}"

  pods_secondary_range_name     = "${local.name_prefix}-pods"
  services_secondary_range_name = "${local.name_prefix}-services"

  psa_cidr_parts = split("/", var.private_service_access_cidr)
  psa_address    = local.psa_cidr_parts[0]
  psa_prefix_len = tonumber(local.psa_cidr_parts[1])

  common_labels = merge(
    {
      managed-by = "terraform"
      system     = "hugo"
      env        = var.env
    },
    var.labels,
  )
}

# Enable every required GCP API before provisioning any network, registry, or KMS resource.
# All downstream resources depend on the full map so an API enablement failure stops
# immediately naming the API and never leaves a partial unmanaged network (INF-TF-FOUNDATION AC-2).
resource "google_project_service" "required" {
  for_each = local.services

  project                    = var.project_id
  service                    = each.value
  disable_on_destroy         = false
  disable_dependent_services = false
}

# Custom-mode VPC network.
resource "google_compute_network" "main" {
  name                            = "${local.name_prefix}-vpc"
  project                         = var.project_id
  auto_create_subnetworks         = false
  routing_mode                    = "REGIONAL"
  delete_default_routes_on_create = false

  depends_on = [google_project_service.required]
}

# Primary regional subnet with Private Google Access and secondary ranges for GKE Autopilot.
resource "google_compute_subnetwork" "primary" {
  name                     = "${local.name_prefix}-primary"
  project                  = var.project_id
  region                   = var.region
  network                  = google_compute_network.main.id
  ip_cidr_range            = var.primary_subnet_cidr
  private_ip_google_access = true
  stack_type               = "IPV4_ONLY"

  secondary_ip_range {
    range_name    = local.pods_secondary_range_name
    ip_cidr_range = var.pods_secondary_cidr
  }

  secondary_ip_range {
    range_name    = local.services_secondary_range_name
    ip_cidr_range = var.services_secondary_cidr
  }

  lifecycle {
    precondition {
      condition = length(distinct([
        var.primary_subnet_cidr,
        var.pods_secondary_cidr,
        var.services_secondary_cidr,
        var.private_service_access_cidr,
      ])) == 4
      error_message = "primary_subnet_cidr, pods_secondary_cidr, services_secondary_cidr, and private_service_access_cidr must be distinct CIDR blocks."
    }
  }

  depends_on = [google_project_service.required]
}

# Private Service Access IP allocation and peering for Cloud SQL and Memorystore Redis.
resource "google_compute_global_address" "private_service_access" {
  name          = "${local.name_prefix}-psa"
  project       = var.project_id
  purpose       = "VPC_PEERING"
  address_type  = "INTERNAL"
  address       = local.psa_address
  prefix_length = local.psa_prefix_len
  network       = google_compute_network.main.id

  depends_on = [google_project_service.required]
}

resource "google_service_networking_connection" "private_service_access" {
  network                 = google_compute_network.main.id
  service                 = "servicenetworking.googleapis.com"
  reserved_peering_ranges = [google_compute_global_address.private_service_access.name]

  depends_on = [google_project_service.required]
}

# Cloud Router and Cloud NAT for private egress without public node IPs.
resource "google_compute_router" "main" {
  name    = "${local.name_prefix}-router"
  project = var.project_id
  region  = var.region
  network = google_compute_network.main.id

  depends_on = [google_project_service.required]
}

resource "google_compute_router_nat" "main" {
  name                               = "${local.name_prefix}-nat"
  project                            = var.project_id
  region                             = google_compute_router.main.region
  router                             = google_compute_router.main.name
  nat_ip_allocate_option             = "AUTO_ONLY"
  source_subnetwork_ip_ranges_to_nat = "ALL_SUBNETWORKS_ALL_IP_RANGES"

  log_config {
    enable = true
    filter = "ERRORS_ONLY"
  }

  depends_on = [google_project_service.required]
}

# Artifact Registry Docker repository for HUGO container images.
resource "google_artifact_registry_repository" "hugo" {
  project       = var.project_id
  location      = var.region
  repository_id = var.artifact_registry_repository_id
  description   = "HUGO container images (${var.env})"
  format        = "DOCKER"
  labels        = local.common_labels

  dynamic "docker_config" {
    for_each = var.artifact_registry_immutable_tags ? [1] : []
    content {
      immutable_tags = true
    }
  }

  depends_on = [google_project_service.required]
}

# Cloud KMS key ring and symmetric crypto keys (`data` for CMEK/data encryption, `tokens` for token envelope encryption).
resource "google_kms_key_ring" "main" {
  name     = "${local.name_prefix}-keyring"
  project  = var.project_id
  location = var.region

  depends_on = [google_project_service.required]
}

resource "google_kms_crypto_key" "keys" {
  for_each = local.kms_keys

  name                       = each.key
  key_ring                   = google_kms_key_ring.main.id
  purpose                    = "ENCRYPT_DECRYPT"
  rotation_period            = var.kms_rotation_period
  destroy_scheduled_duration = var.kms_destroy_scheduled_duration
  labels                     = local.common_labels

  version_template {
    algorithm        = "GOOGLE_SYMMETRIC_ENCRYPTION"
    protection_level = var.kms_protection_level
  }

  depends_on = [google_project_service.required]
}

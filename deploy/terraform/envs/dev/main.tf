provider "google" {
  project                     = var.project_id
  region                      = var.region
  impersonate_service_account = var.impersonate_service_account
}

provider "google-beta" {
  project                     = var.project_id
  region                      = var.region
  impersonate_service_account = var.impersonate_service_account
}

data "google_client_config" "default" {}

module "foundation" {
  source = "../../modules/foundation"

  project_id                       = var.project_id
  region                           = var.region
  env                              = "dev"
  primary_subnet_cidr              = var.primary_subnet_cidr
  pods_secondary_cidr              = var.pods_secondary_cidr
  services_secondary_cidr          = var.services_secondary_cidr
  private_service_access_cidr      = var.private_service_access_cidr
  artifact_registry_immutable_tags = var.artifact_registry_immutable_tags
  labels                           = var.labels
}

module "data" {
  source = "../../modules/data"

  project_id                           = var.project_id
  region                               = var.region
  env                                  = "dev"
  enabled_services                     = module.foundation.enabled_services
  vpc_id                               = module.foundation.vpc_id
  private_service_access_connection_id = module.foundation.private_service_access_connection_id
  kms_key_data_id                      = module.foundation.kms_key_data_id
  sql_ipv4_enabled                     = var.sql_ipv4_enabled
  sql_tier                             = var.sql_tier
  sql_disk_size_gb                     = var.sql_disk_size_gb
  sql_deletion_protection              = var.sql_deletion_protection
  redis_memory_size_gb                 = var.redis_memory_size_gb
  runtime_service_accounts             = merge(module.gke.workload_service_account_emails, var.data_runtime_service_accounts)
  labels                               = var.labels
}

module "gke" {
  source = "../../modules/gke"

  project_id                      = var.project_id
  region                          = var.region
  env                             = "dev"
  enabled_services                = module.foundation.enabled_services
  vpc_id                          = module.foundation.vpc_id
  subnet_id                       = module.foundation.subnet_id
  pods_secondary_range_name       = module.foundation.pods_secondary_range_name
  services_secondary_range_name   = module.foundation.services_secondary_range_name
  artifact_registry_repository_id = module.foundation.artifact_registry_repository_id
  grant_artifact_registry_reader  = true
  kms_key_ids                     = module.foundation.kms_key_ids
  storage_object_admin_buckets = {
    "${var.project_id}-dev-hugo-blobs"   = module.data.blobs_bucket_name
    "${var.project_id}-dev-hugo-plugins" = module.data.plugins_bucket_name
  }
  grant_project_secret_accessor      = var.gke_grant_project_secret_accessor
  master_ipv4_cidr_block             = var.gke_master_ipv4_cidr_block
  enable_private_endpoint            = var.gke_enable_private_endpoint
  deletion_protection                = var.gke_deletion_protection
  node_service_account               = var.gke_node_service_account
  workload_service_account_overrides = var.gke_workload_service_account_overrides
  labels                             = var.labels
}

# Ephemeral OAuth2 token Kubernetes provider backed by google_client_config (zero static keys).
provider "kubernetes" {
  host                   = "https://${module.gke.cluster_endpoint}"
  token                  = data.google_client_config.default.access_token
  cluster_ca_certificate = try(base64decode(module.gke.cluster_ca_certificate), "")
}

module "gke_k8s" {
  source = "../../modules/gke/k8s"

  cluster_id          = module.gke.cluster_id
  env                 = "dev"
  namespaces          = module.gke.namespaces
  workload_identities = module.gke.workload_identities
  labels              = var.labels
}

module "observability" {
  source = "../../modules/observability"

  project_id                           = var.project_id
  env                                  = "dev"
  enabled_services                     = module.foundation.enabled_services
  otel_collector_service_account_email = module.gke.workload_service_account_emails["otel"]
  manage_collector_iam                 = false
  notification_channels                = var.observability_notification_channels
  fleet_drift_duration                 = var.observability_fleet_drift_duration
  alert_enabled                        = var.observability_alert_enabled
  labels                               = var.labels
}

locals {
  # Permanent global external static IPv4 reserved for dev in hugo-517401 (CR-020).
  # Automatically pinned for hugo-517401 so Terraform refuses DNS drift if hugo-dev-edge-ip ever changes.
  effective_edge_expected_static_ip = (
    trimspace(var.edge_expected_static_ip) != ""
    ? trimspace(var.edge_expected_static_ip)
    : (var.project_id == "hugo-517401" ? "34.160.60.200" : "")
  )
}

module "edge" {
  source = "../../modules/edge"

  project_id                  = var.project_id
  env                         = "dev"
  site_domain                 = var.site_domain
  host_overrides              = var.edge_host_overrides
  enabled_services            = module.foundation.enabled_services
  manage_static_ip            = var.edge_manage_static_ip
  expected_static_ip_address  = local.effective_edge_expected_static_ip
  manage_dns_zone             = var.edge_manage_dns_zone
  create_dns_zone             = var.edge_create_dns_zone
  dns_zone_domain             = var.edge_dns_zone_domain
  existing_dns_zone_name      = var.edge_existing_dns_zone_name
  dns_ttl                     = var.edge_dns_ttl
  enable_cloud_armor          = var.edge_enable_cloud_armor
  enable_adaptive_protection  = var.edge_enable_adaptive_protection
  armor_rate_limit_per_minute = var.edge_armor_rate_limit_per_minute
  labels                      = var.labels
}

module "vertex" {
  source = "../../modules/vertex"

  project_id                    = var.project_id
  env                           = "dev"
  region                        = var.region
  regions                       = var.vertex_regions
  quota_project_id              = var.vertex_quota_project_id
  bifrost_service_account_email = module.gke.workload_service_account_emails["bifrost"]
  enabled_services              = module.foundation.enabled_services
  enable_aiplatform_api         = false
  grant_aiplatform_user         = var.vertex_grant_aiplatform_user
  manage_org_policy             = var.vertex_manage_org_policy
  org_policy_allowed_models     = var.vertex_org_policy_allowed_models
}

module "cloudbuild" {
  source = "../../modules/cloudbuild"

  project_id                 = var.project_id
  region                     = var.region
  env                        = "dev"
  create_bucket              = var.cloudbuild_create_bucket
  create_worker_sa           = var.cloudbuild_create_worker_sa
  skip_apis                  = ["storage.googleapis.com"]
  enabled_services           = module.foundation.enabled_services
  submitter_service_accounts = var.cloudbuild_submitter_service_accounts
  labels                     = var.labels
}

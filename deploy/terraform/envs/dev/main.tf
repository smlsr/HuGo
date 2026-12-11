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
  runtime_service_accounts             = var.data_runtime_service_accounts
  labels                               = var.labels
}

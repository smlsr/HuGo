provider "google" {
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

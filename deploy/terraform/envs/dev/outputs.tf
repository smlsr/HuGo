output "enabled_services" {
  description = "Sorted list of GCP APIs enabled for dev."
  value       = module.foundation.enabled_services
}

output "vpc_id" {
  description = "Resource ID of the dev VPC network."
  value       = module.foundation.vpc_id
}

output "vpc_name" {
  description = "Name of the dev VPC network."
  value       = module.foundation.vpc_name
}

output "vpc_self_link" {
  description = "Self link of the dev VPC network."
  value       = module.foundation.vpc_self_link
}

output "subnet_id" {
  description = "Resource ID of the dev primary regional subnet."
  value       = module.foundation.subnet_id
}

output "subnet_name" {
  description = "Name of the dev primary regional subnet."
  value       = module.foundation.subnet_name
}

output "subnet_self_link" {
  description = "Self link of the dev primary regional subnet."
  value       = module.foundation.subnet_self_link
}

output "pods_secondary_range_name" {
  description = "Name of the dev GKE pods secondary IP range."
  value       = module.foundation.pods_secondary_range_name
}

output "services_secondary_range_name" {
  description = "Name of the dev GKE services secondary IP range."
  value       = module.foundation.services_secondary_range_name
}

output "private_service_access_range_name" {
  description = "Name of the dev Private Service Access reserved address range."
  value       = module.foundation.private_service_access_range_name
}

output "private_service_access_connection_id" {
  description = "ID of the dev Private Service Access peering connection."
  value       = module.foundation.private_service_access_connection_id
}

output "router_name" {
  description = "Name of the dev Cloud Router."
  value       = module.foundation.router_name
}

output "nat_name" {
  description = "Name of the dev Cloud NAT gateway."
  value       = module.foundation.nat_name
}

output "artifact_registry_repository_id" {
  description = "Repository ID of the dev Artifact Registry Docker repository."
  value       = module.foundation.artifact_registry_repository_id
}

output "artifact_registry_repository_name" {
  description = "Full resource name of the dev Artifact Registry Docker repository."
  value       = module.foundation.artifact_registry_repository_name
}

output "artifact_registry_repository_url" {
  description = "Docker registry URL for dev HUGO container images."
  value       = module.foundation.artifact_registry_repository_url
}

output "kms_key_ring_id" {
  description = "Resource ID of the dev Cloud KMS key ring."
  value       = module.foundation.kms_key_ring_id
}

output "kms_key_ring_name" {
  description = "Name of the dev Cloud KMS key ring."
  value       = module.foundation.kms_key_ring_name
}

output "kms_key_data_id" {
  description = "Resource ID of the dev `data` Cloud KMS crypto key."
  value       = module.foundation.kms_key_data_id
}

output "kms_key_tokens_id" {
  description = "Resource ID of the dev `tokens` Cloud KMS crypto key."
  value       = module.foundation.kms_key_tokens_id
}

output "kms_key_ids" {
  description = "Map of dev Cloud KMS crypto key names to resource IDs."
  value       = module.foundation.kms_key_ids
}

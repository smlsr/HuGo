output "enabled_services" {
  description = "Sorted list of GCP APIs enabled by the foundation module."
  value       = sort([for s in google_project_service.required : s.service])
}

output "vpc_id" {
  description = "Resource ID of the HUGO VPC network."
  value       = google_compute_network.main.id
}

output "vpc_name" {
  description = "Name of the HUGO VPC network."
  value       = google_compute_network.main.name
}

output "vpc_self_link" {
  description = "Self link of the HUGO VPC network."
  value       = google_compute_network.main.self_link
}

output "subnet_id" {
  description = "Resource ID of the primary regional subnet."
  value       = google_compute_subnetwork.primary.id
}

output "subnet_name" {
  description = "Name of the primary regional subnet."
  value       = google_compute_subnetwork.primary.name
}

output "subnet_self_link" {
  description = "Self link of the primary regional subnet."
  value       = google_compute_subnetwork.primary.self_link
}

output "pods_secondary_range_name" {
  description = "Name of the subnet secondary IP range reserved for GKE pods."
  value       = local.pods_secondary_range_name
}

output "services_secondary_range_name" {
  description = "Name of the subnet secondary IP range reserved for GKE services."
  value       = local.services_secondary_range_name
}

output "private_service_access_range_name" {
  description = "Name of the global internal address range reserved for Private Service Access."
  value       = google_compute_global_address.private_service_access.name
}

output "private_service_access_connection_id" {
  description = "ID of the Private Service Access peering connection (for Cloud SQL and Redis dependencies)."
  value       = google_service_networking_connection.private_service_access.id
}

output "router_name" {
  description = "Name of the Cloud Router."
  value       = google_compute_router.main.name
}

output "nat_name" {
  description = "Name of the Cloud NAT gateway."
  value       = google_compute_router_nat.main.name
}

output "artifact_registry_repository_id" {
  description = "Repository ID of the Artifact Registry Docker repository."
  value       = google_artifact_registry_repository.hugo.repository_id
}

output "artifact_registry_repository_name" {
  description = "Full resource name of the Artifact Registry Docker repository."
  value       = google_artifact_registry_repository.hugo.name
}

output "artifact_registry_repository_url" {
  description = "Docker registry URL for pushing and pulling HUGO images."
  value       = "${var.region}-docker.pkg.dev/${var.project_id}/${google_artifact_registry_repository.hugo.repository_id}"
}

output "kms_key_ring_id" {
  description = "Resource ID of the Cloud KMS key ring."
  value       = google_kms_key_ring.main.id
}

output "kms_key_ring_name" {
  description = "Name of the Cloud KMS key ring."
  value       = google_kms_key_ring.main.name
}

output "kms_key_data_id" {
  description = "Resource ID of the `data` Cloud KMS crypto key (CMEK / data encryption)."
  value       = google_kms_crypto_key.keys["data"].id
}

output "kms_key_tokens_id" {
  description = "Resource ID of the `tokens` Cloud KMS crypto key (token envelope encryption)."
  value       = google_kms_crypto_key.keys["tokens"].id
}

output "kms_key_ids" {
  description = "Map of Cloud KMS crypto key name to resource ID."
  value = {
    data   = google_kms_crypto_key.keys["data"].id
    tokens = google_kms_crypto_key.keys["tokens"].id
  }
}

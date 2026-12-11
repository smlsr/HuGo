output "cluster_id" {
  description = "Resource ID of the GKE Autopilot cluster."
  value       = google_container_cluster.main.id
}

output "cluster_name" {
  description = "Name of the GKE Autopilot cluster."
  value       = google_container_cluster.main.name
}

output "cluster_location" {
  description = "Region of the GKE Autopilot cluster."
  value       = google_container_cluster.main.location
}

output "cluster_endpoint" {
  description = "Control plane endpoint host of the GKE Autopilot cluster."
  value       = google_container_cluster.main.endpoint
}

output "cluster_ca_certificate" {
  description = "Base64-encoded cluster CA certificate of the GKE Autopilot cluster."
  value       = try(google_container_cluster.main.master_auth[0].cluster_ca_certificate, "")
  sensitive   = true
}

output "workload_identity_pool" {
  description = "GKE Workload Identity pool (<project>.svc.id.goog)."
  value       = local.workload_identity_pool
}

output "node_service_account_email" {
  description = "Dedicated least-privilege Google service account email used by GKE Autopilot nodes."
  value       = local.effective_node_service_account
}

output "namespaces" {
  description = "Sorted list of Kubernetes namespaces required on the GKE cluster."
  value       = sort(local.namespaces)
}

output "workload_service_account_emails" {
  description = "Map of deployment key (api, hub, scheduler, worker, bifrost, otel) to Google service account email."
  value       = local.workload_gsa_emails
}

output "workload_identities" {
  description = "Map of deployment key to GSA email, Kubernetes ServiceAccount name, and namespace for Kubernetes bootstrap and Helm values rendering."
  value = {
    for k, spec in local.workload_specs : k => {
      gsa_email = local.workload_gsa_emails[k]
      ksa_name  = spec.ksa_name
      namespace = spec.namespace
    }
  }
}

output "static_ip_name" {
  description = "Name of the global external static IPv4 address consumed by the GKE Gateway."
  value       = google_compute_global_address.edge.name
}

output "static_ip_address" {
  description = "Global external static IPv4 address assigned to the HUGO edge Gateway."
  value       = google_compute_global_address.edge.address
}

output "dns_zone_name" {
  description = "Name of the Cloud DNS managed zone hosting app., api., and otlp. records."
  value       = local.dns_zone_name
}

output "dns_zone_name_servers" {
  description = "Authoritative name servers for the environment Cloud DNS managed zone."
  value       = local.dns_zone_name_servers
}

output "domain" {
  description = "Base DNS domain for the environment edge zone."
  value       = var.domain
}

output "hosts" {
  description = "Map of logical host role (app, api, otlp) to public FQDN."
  value       = local.hosts
}

output "app_host" {
  description = "Public FQDN for hugo-web (app.<domain>)."
  value       = local.hosts["app"]
}

output "api_host" {
  description = "Public FQDN for hugo-cloud API and hub tunnel (api.<domain>)."
  value       = local.hosts["api"]
}

output "otlp_host" {
  description = "Public FQDN for hugo-otel-collector OTLP ingress (otlp.<domain>)."
  value       = local.hosts["otlp"]
}

output "dns_authorization_names" {
  description = "Map of logical host role (app, api, otlp) to hash-suffixed Certificate Manager DNS authorization name."
  value       = { for k, v in google_certificate_manager_dns_authorization.hosts : k => v.name }
}

output "certificate_id" {
  description = "Full resource ID of the Certificate Manager managed TLS certificate."
  value       = google_certificate_manager_certificate.edge.id
}

output "certificate_name" {
  description = "Short resource name of the Certificate Manager managed TLS certificate (used by scripts/ready.d/50-edge.sh)."
  value       = google_certificate_manager_certificate.edge.name
}

output "certificate_map_id" {
  description = "Full resource ID of the Certificate Manager certificate map."
  value       = google_certificate_manager_certificate_map.edge.id
}

output "certificate_map_name" {
  description = "Name of the Certificate Manager certificate map referenced by the GKE Gateway annotation networking.gke.io/certmap."
  value       = google_certificate_manager_certificate_map.edge.name
}

output "gateway_class_name" {
  description = "GKE GatewayClass name paired with this global external edge configuration."
  value       = "gke-l7-global-external-managed"
}

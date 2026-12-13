output "static_ip_name" {
  description = "Name of the global external static IPv4 address consumed by the GKE Gateway."
  value       = local.static_ip_name
}

output "static_ip_address" {
  description = "Global external static IPv4 address assigned to the HUGO edge Gateway."
  value       = local.static_ip_address
}

output "edge_public_ip" {
  description = "Public IPv4 address the site_domain A record must point at."
  value       = local.static_ip_address
}

output "static_ip_managed" {
  description = "Whether Terraform owns the static IP resource (false means read-only data source immune to terraform destroy)."
  value       = var.manage_static_ip
}

output "site_domain" {
  description = "Public site hostname served by the edge load balancer."
  value       = var.site_domain
}

output "public_base_url" {
  description = "Public HTTPS base URL (https://<site_domain>)."
  value       = "https://${var.site_domain}"
}

output "required_dns_records" {
  description = "DNS records an external DNS operator must publish (one A record per distinct edge hostname; one record when no host_overrides are set)."
  value       = local.required_dns_records
}

output "dns_mode" {
  description = "external when the operator manages DNS outside GCP (default), cloud-dns when Terraform manages a Cloud DNS zone."
  value       = var.manage_dns_zone ? "cloud-dns" : "external"
}

output "dns_zone_name" {
  description = "Name of the Cloud DNS managed zone hosting edge records (null in external DNS mode)."
  value       = local.dns_zone_name
}

output "dns_zone_name_servers" {
  description = "Authoritative name servers for the Cloud DNS managed zone (empty in external DNS mode)."
  value       = local.dns_zone_name_servers
}

output "domain" {
  description = "Edge domain (same value as site_domain; kept for readiness and deploy scripts that read edge_domain)."
  value       = var.site_domain
}

output "hosts" {
  description = "Map of logical host role (app, api, otlp) to public FQDN; every role equals site_domain unless overridden."
  value       = local.hosts
}

output "app_host" {
  description = "Public FQDN for hugo-web."
  value       = local.hosts["app"]
}

output "api_host" {
  description = "Public FQDN for hugo-cloud API and hub tunnel."
  value       = local.hosts["api"]
}

output "otlp_host" {
  description = "Public FQDN for hugo-otel-collector OTLP ingress."
  value       = local.hosts["otlp"]
}

output "dns_authorization_names" {
  description = "Map of hostname to hash-suffixed Certificate Manager DNS authorization name (empty in external DNS mode)."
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

output "security_policy_name" {
  description = "Name of the Cloud Armor edge security policy referenced by GCPBackendPolicy (empty when enable_cloud_armor is false)."
  value       = var.enable_cloud_armor ? google_compute_security_policy.edge[0].name : ""
}

output "gateway_class_name" {
  description = "GKE GatewayClass name paired with this global external edge configuration."
  value       = "gke-l7-global-external-managed"
}

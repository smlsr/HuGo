output "project_id" {
  description = "GCP project ID for the dev environment."
  value       = var.project_id
}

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

output "sql_instance_name" {
  description = "Name of the dev Cloud SQL Postgres 17 instance."
  value       = module.data.sql_instance_name
}

output "sql_connection_name" {
  description = "Cloud SQL connection name for dev consumed by the Helm values generator."
  value       = module.data.sql_connection_name
}

output "sql_private_ip" {
  description = "Private VPC IPv4 address of the dev Cloud SQL Postgres 17 instance."
  value       = module.data.sql_private_ip
}

output "sql_database_name" {
  description = "Primary PostgreSQL database name for dev."
  value       = module.data.sql_database_name
}

output "sql_database_user" {
  description = "Primary PostgreSQL application username for dev."
  value       = module.data.sql_database_user
}

output "sql_user_password" {
  description = "Primary PostgreSQL application user password for dev (sensitive)."
  value       = module.data.sql_user_password
  sensitive   = true
}

output "redis_instance_id" {
  description = "Resource ID of the dev Memorystore Redis instance."
  value       = module.data.redis_instance_id
}

output "redis_instance_name" {
  description = "Name of the dev Memorystore Redis instance."
  value       = module.data.redis_instance_name
}

output "redis_host" {
  description = "Private IP address of the dev Memorystore Redis instance."
  value       = module.data.redis_host
}

output "redis_port" {
  description = "TCP port of the dev Memorystore Redis instance."
  value       = module.data.redis_port
}

output "redis_auth_string" {
  description = "Memorystore Redis AUTH password for dev (sensitive)."
  value       = module.data.redis_auth_string
  sensitive   = true
}

output "redis_server_ca_certs" {
  description = "Memorystore Redis server CA certificates for dev TLS verification (sensitive)."
  value       = module.data.redis_server_ca_certs
  sensitive   = true
}

output "blobs_bucket_name" {
  description = "Name of the dev GCS blobs bucket."
  value       = module.data.blobs_bucket_name
}

output "releases_bucket_name" {
  description = "Name of the dev GCS releases bucket."
  value       = module.data.releases_bucket_name
}

output "plugins_bucket_name" {
  description = "Name of the dev GCS plugins bucket."
  value       = module.data.plugins_bucket_name
}

output "bucket_names" {
  description = "Map of dev logical bucket roles (blobs, releases, plugins) to GCS bucket names."
  value       = module.data.bucket_names
}

output "bucket_urls" {
  description = "Map of dev logical bucket roles (blobs, releases, plugins) to gs:// URLs."
  value       = module.data.bucket_urls
}

output "secret_ids" {
  description = "Map of scripts/secrets/manifest.yaml key to GCP Secret Manager secret_id for dev."
  value       = module.data.secret_ids
}

output "secret_names" {
  description = "Map of scripts/secrets/manifest.yaml key to full Secret Manager resource name for dev."
  value       = module.data.secret_names
}

output "secret_consumer_iam_members" {
  description = "Map of <SECRET_KEY>/<consumer> to IAM member granted per-secret roles/secretmanager.secretAccessor in dev."
  value       = module.data.secret_consumer_iam_members
}

output "gke_cluster_id" {
  description = "Resource ID of the dev GKE Autopilot cluster."
  value       = module.gke.cluster_id
}

output "gke_cluster_name" {
  description = "Name of the dev GKE Autopilot cluster."
  value       = module.gke.cluster_name
}

output "gke_cluster_location" {
  description = "Region of the dev GKE Autopilot cluster."
  value       = module.gke.cluster_location
}

output "gke_cluster_endpoint" {
  description = "Control plane endpoint host of the dev GKE Autopilot cluster."
  value       = module.gke.cluster_endpoint
}

output "gke_workload_identity_pool" {
  description = "GKE Workload Identity pool for the dev cluster."
  value       = module.gke.workload_identity_pool
}

output "gke_node_service_account_email" {
  description = "Dedicated least-privilege Google service account email used by dev GKE nodes."
  value       = module.gke.node_service_account_email
}

output "gke_namespaces" {
  description = "Sorted list of Kubernetes namespaces provisioned in the dev GKE cluster."
  value       = module.gke_k8s.namespaces
}

output "gke_service_accounts" {
  description = "Map of dev deployment key to provisioned Kubernetes ServiceAccount metadata and annotated GSA email."
  value       = module.gke_k8s.service_accounts
}

output "workload_service_account_emails" {
  description = "Map of dev deployment key (api, hub, scheduler, worker, bifrost, otel) to Google service account email."
  value       = module.gke.workload_service_account_emails
}

output "workload_identities" {
  description = "Map of dev deployment key to GSA email, Kubernetes ServiceAccount name, and namespace."
  value       = module.gke.workload_identities
}

output "fleet_drift_alert_policy_id" {
  description = "Terraform resource ID of the dev hugo.fleet.version_match drift alert policy."
  value       = module.observability.fleet_drift_alert_policy_id
}

output "fleet_drift_alert_policy_name" {
  description = "Cloud Monitoring resource name of the dev hugo.fleet.version_match drift alert policy."
  value       = module.observability.fleet_drift_alert_policy_name
}

output "fleet_drift_alert_policy_display_name" {
  description = "Display name of the dev hugo.fleet.version_match drift alert policy checked by scripts/ready.d/41-otel-cloud.sh."
  value       = module.observability.fleet_drift_alert_policy_display_name
}

output "overview_dashboard_id" {
  description = "Resource ID of the dev hugo-overview Cloud Monitoring dashboard."
  value       = module.observability.overview_dashboard_id
}

output "overview_dashboard_display_name" {
  description = "Display name of the dev hugo-overview Cloud Monitoring dashboard."
  value       = module.observability.overview_dashboard_display_name
}

output "site_domain" {
  description = "Public site hostname for dev."
  value       = module.edge.site_domain
}

output "public_base_url" {
  description = "Public HTTPS base URL for dev (https://<site_domain>)."
  value       = module.edge.public_base_url
}

output "edge_public_ip" {
  description = "Public IPv4 address the dev site_domain A record must point at."
  value       = module.edge.edge_public_ip
}

output "required_dns_records" {
  description = "DNS records the external DNS operator must publish for dev (A <site_domain> -> edge_public_ip)."
  value       = module.edge.required_dns_records
}

output "edge_dns_mode" {
  description = "external (operator-managed DNS, default) or cloud-dns for dev."
  value       = module.edge.dns_mode
}

output "edge_security_policy_name" {
  description = "Cloud Armor edge security policy attached to dev Gateway backends (empty when disabled)."
  value       = module.edge.security_policy_name
}

output "edge_static_ip_name" {
  description = "Name of the dev global external static IPv4 address for the GKE Gateway."
  value       = module.edge.static_ip_name
}

output "edge_static_ip_address" {
  description = "Global external static IPv4 address assigned to the dev GKE Gateway."
  value       = module.edge.static_ip_address
}

output "edge_static_ip_managed" {
  description = "Whether Terraform owns hugo-dev-edge-ip (false means read-only data source immune to terraform destroy)."
  value       = module.edge.static_ip_managed
}

output "edge_expected_static_ip" {
  description = "Effective pinned global static IPv4 address verified for dev (automatically 34.160.60.200 for hugo-517401 unless explicitly overridden)."
  value       = local.effective_edge_expected_static_ip
}

output "edge_dns_zone_name" {
  description = "Cloud DNS managed zone name hosting dev edge records (null in external DNS mode)."
  value       = module.edge.dns_zone_name
}

output "edge_dns_zone_name_servers" {
  description = "Authoritative name servers for the dev Cloud DNS managed zone (empty in external DNS mode)."
  value       = module.edge.dns_zone_name_servers
}

output "edge_domain" {
  description = "Dev edge domain (same value as site_domain)."
  value       = module.edge.domain
}

output "edge_hosts" {
  description = "Map of dev edge host role (app, api, otlp) to public FQDN (each equals site_domain unless overridden)."
  value       = module.edge.hosts
}

output "edge_certificate_id" {
  description = "Full resource ID of the dev Certificate Manager TLS certificate."
  value       = module.edge.certificate_id
}

output "edge_certificate_name" {
  description = "Short name of the dev Certificate Manager TLS certificate."
  value       = module.edge.certificate_name
}

output "edge_certificate_map_name" {
  description = "Name of the dev Certificate Manager certificate map attached to the GKE Gateway."
  value       = module.edge.certificate_map_name
}

output "edge_gateway_class_name" {
  description = "GKE GatewayClass name for dev external HTTPS ingress."
  value       = module.edge.gateway_class_name
}

output "vertex_quota_project_id" {
  description = "Effective GCP quota project ID for dev Vertex AI requests."
  value       = module.vertex.quota_project_id
}

output "vertex_regions" {
  description = "Ordered list of configured dev Vertex AI regions."
  value       = module.vertex.regions
}

output "vertex_bifrost_service_account_email" {
  description = "Google service account email authorized for Vertex AI inference by dev Bifrost."
  value       = module.vertex.bifrost_service_account_email
}

output "vertex_org_policy_managed" {
  description = "Whether dev manages the vertexai.allowedModels organization policy."
  value       = module.vertex.org_policy_managed
}

output "vertex_bifrost_env" {
  description = "Non-secret Vertex AI environment variables for dev Bifrost configuration."
  value       = module.vertex.bifrost_env
}

output "cloudbuild_enabled_apis" {
  description = "Sorted list of Cloud Build CI APIs enabled by module.cloudbuild in dev."
  value       = module.cloudbuild.enabled_apis
}

output "cloudbuild_bucket_name" {
  description = "Name of the dev Cloud Build CI staging, logs, cache, and artifacts GCS bucket."
  value       = module.cloudbuild.bucket_name
}

output "cloudbuild_bucket_url" {
  description = "gs:// URL of the dev Cloud Build CI staging, logs, cache, and artifacts GCS bucket."
  value       = module.cloudbuild.bucket_url
}

output "cloudbuild_worker_service_account_email" {
  description = "Dedicated Google service account email used by dev Cloud Build CI jobs."
  value       = module.cloudbuild.worker_service_account_email
}

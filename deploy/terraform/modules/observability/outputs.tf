output "otel_collector_service_account_email" {
  description = "Google service account email configured for the cloud hugo-otel-collector workload."
  value       = trimspace(var.otel_collector_service_account_email)
}

output "otel_collector_iam_roles" {
  description = "Sorted list of GCP IAM roles bound directly by this module for the OTel collector identity."
  value       = sort(keys(google_project_iam_member.otel_collector_roles))
}

output "fleet_drift_alert_policy_id" {
  description = "Terraform resource ID of the hugo.fleet.version_match drift alert policy."
  value       = google_monitoring_alert_policy.fleet_version_drift.id
}

output "fleet_drift_alert_policy_name" {
  description = "Cloud Monitoring resource name of the hugo.fleet.version_match drift alert policy."
  value       = google_monitoring_alert_policy.fleet_version_drift.name
}

output "fleet_drift_alert_policy_display_name" {
  description = "Display name of the hugo.fleet.version_match drift alert policy checked by scripts/ready.d/41-otel-cloud.sh."
  value       = google_monitoring_alert_policy.fleet_version_drift.display_name
}

output "overview_dashboard_id" {
  description = "Resource ID of the hugo-overview Cloud Monitoring dashboard."
  value       = google_monitoring_dashboard.hugo_overview.id
}

output "overview_dashboard_display_name" {
  description = "Display name of the hugo-overview Cloud Monitoring dashboard."
  value       = local.overview_display_name
}

output "enabled_apis" {
  description = "Sorted list of GCP APIs enabled directly by the Cloud Build CI module."
  value       = sort([for svc in google_project_service.required : svc.service])
}

output "bucket_name" {
  description = "Name of the Cloud Build CI staging, logs, cache, and artifacts GCS bucket."
  value       = local.ci_cache_bucket_name
}

output "bucket_url" {
  description = "gs:// URL of the Cloud Build CI staging, logs, cache, and artifacts GCS bucket."
  value       = "gs://${local.ci_cache_bucket_name}"
}

output "worker_service_account_email" {
  description = "Dedicated Google service account email used to execute Cloud Build CI jobs."
  value       = local.worker_sa_email
}

output "worker_service_account_name" {
  description = "Full resource name of the Cloud Build CI worker service account."
  value       = local.worker_sa_name
}

output "submitter_service_accounts" {
  description = "Sorted list of CI submitter service account emails authorized to trigger Cloud Build CI."
  value       = sort(tolist(local.submitters))
}

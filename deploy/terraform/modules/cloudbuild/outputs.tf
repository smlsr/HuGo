output "enabled_apis" {
  description = "Sorted list of GCP APIs enabled directly by the Cloud Build CI module."
  value       = sort([for svc in google_project_service.required : svc.service])
}

output "bucket_name" {
  description = "Name of the Cloud Build CI staging, logs, cache, and artifacts GCS bucket."
  value       = google_storage_bucket.ci_cache.name
}

output "bucket_url" {
  description = "gs:// URL of the Cloud Build CI staging, logs, cache, and artifacts GCS bucket."
  value       = "gs://${google_storage_bucket.ci_cache.name}"
}

output "worker_service_account_email" {
  description = "Dedicated Google service account email used to execute Cloud Build CI jobs."
  value       = google_service_account.worker.email
}

output "worker_service_account_name" {
  description = "Full resource name of the Cloud Build CI worker service account."
  value       = google_service_account.worker.name
}

output "submitter_service_accounts" {
  description = "Sorted list of CI submitter service account emails authorized to trigger Cloud Build CI."
  value       = sort(tolist(local.submitters))
}

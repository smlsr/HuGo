output "project_id" {
  description = "GCP project ID where Vertex AI inference is configured."
  value       = var.project_id
}

output "quota_project_id" {
  description = "Effective GCP quota/billing project ID used for Vertex AI x-goog-user-project requests."
  value       = local.effective_quota_project_id
}

output "region" {
  description = "Primary GCP region for Vertex AI endpoints."
  value       = var.region
}

output "regions" {
  description = "Ordered list of configured Vertex AI regions (primary region first)."
  value       = local.effective_regions
}

output "bifrost_service_account_email" {
  description = "Google service account email authorized for Vertex AI inference by Bifrost."
  value       = local.bifrost_sa_email
}

output "aiplatform_user_role" {
  description = "IAM role required by Bifrost for Vertex AI prediction and Model Garden calls."
  value       = "roles/aiplatform.user"
}

output "service_usage_consumer_role" {
  description = "IAM role granted on the quota project for x-goog-user-project requests."
  value       = "roles/serviceusage.serviceUsageConsumer"
}

output "org_policy_managed" {
  description = "Whether the module manages projects/<quota_project>/policies/vertexai.allowedModels."
  value       = var.manage_org_policy
}

output "org_policy_name" {
  description = "Resource name of the managed vertexai.allowedModels organization policy, or null when unmanaged."
  value       = var.manage_org_policy ? google_org_policy_policy.publisher_model_access[0].name : null
}

output "bifrost_env" {
  description = "Non-secret Vertex AI environment variables exported for Bifrost runtime and config rendering."
  value = {
    HUGO_ENV                   = var.env
    VERTEX_PROJECT_ID          = var.project_id
    VERTEX_QUOTA_PROJECT_ID    = local.effective_quota_project_id
    VERTEX_REGION              = var.region
    VERTEX_REGIONS             = join(",", local.effective_regions)
    GOOGLE_CLOUD_QUOTA_PROJECT = local.effective_quota_project_id
  }
}

locals {
  effective_quota_project_id = coalesce(var.quota_project_id, var.project_id)
  separate_quota_project     = local.effective_quota_project_id != var.project_id
  effective_regions          = distinct(concat([var.region], var.regions))

  bifrost_sa_email = trimspace(var.bifrost_service_account_email)
}

# Ensure the Vertex AI API is enabled on the Vertex resource project (`var.project_id`)
# when not already owned by module.foundation.
resource "google_project_service" "aiplatform" {
  count = var.enable_aiplatform_api ? 1 : 0

  project                    = var.project_id
  service                    = "aiplatform.googleapis.com"
  disable_on_destroy         = false
  disable_dependent_services = false
}

# When a separate quota/billing project is configured for x-goog-user-project requests,
# ensure aiplatform.googleapis.com is also enabled on that quota project without leaving
# var.project_id unconfigured.
resource "google_project_service" "quota_project_aiplatform" {
  count = local.separate_quota_project ? 1 : 0

  project                    = local.effective_quota_project_id
  service                    = "aiplatform.googleapis.com"
  disable_on_destroy         = false
  disable_dependent_services = false
}

# Grant roles/aiplatform.user on the Vertex resource project (`var.project_id`) to the
# Bifrost workload service account so Vertex inference and Model Garden calls succeed
# without static keys (INF-TF-VERTEX AC-1 / AC-3).
resource "google_project_iam_member" "bifrost_aiplatform_user" {
  count = var.grant_aiplatform_user ? 1 : 0

  project = var.project_id
  role    = "roles/aiplatform.user"
  member  = "serviceAccount:${local.bifrost_sa_email}"

  lifecycle {
    precondition {
      condition = (
        var.enable_aiplatform_api ||
        length(var.enabled_services) == 0 ||
        contains(var.enabled_services, "aiplatform.googleapis.com")
      )
      error_message = "aiplatform.googleapis.com must be enabled on project_id before binding roles/aiplatform.user."
    }

    precondition {
      condition = (
        lower(local.bifrost_sa_email) != "default" &&
        !can(regex("(?i)compute@developer\\.gserviceaccount\\.com$", local.bifrost_sa_email))
      )
      error_message = "Bifrost must never bind roles/aiplatform.user to the default Compute Engine service account."
    }
  }

  depends_on = [
    google_project_service.aiplatform,
  ]
}

# Grant roles/serviceusage.serviceUsageConsumer on the quota project (`effective_quota_project_id`)
# so Bifrost and Model Garden requests carrying x-goog-user-project / GOOGLE_CLOUD_QUOTA_PROJECT
# are authorized.
resource "google_project_iam_member" "bifrost_service_usage_consumer" {
  count = var.grant_service_usage_consumer ? 1 : 0

  project = local.effective_quota_project_id
  role    = "roles/serviceusage.serviceUsageConsumer"
  member  = "serviceAccount:${local.bifrost_sa_email}"

  lifecycle {
    precondition {
      condition = (
        var.enable_aiplatform_api ||
        length(var.enabled_services) == 0 ||
        contains(var.enabled_services, "aiplatform.googleapis.com")
      )
      error_message = "aiplatform.googleapis.com must be enabled on project_id by foundation or module.vertex before configuring Vertex quota project IAM."
    }
  }

  depends_on = [
    google_project_service.aiplatform,
    google_project_service.quota_project_aiplatform,
  ]
}

# Opt-in project-level Organization Policy override for constraints/vertexai.allowedModels
# on the Vertex resource project (`var.project_id`). Left unmanaged by default because GCP
# permits all Model Garden models when unset and hugo-installer does not require org-level
# roles/orgpolicy.policyAdmin.
resource "google_org_policy_policy" "publisher_model_access" {
  count = var.manage_org_policy ? 1 : 0

  name   = "projects/${var.project_id}/policies/vertexai.allowedModels"
  parent = "projects/${var.project_id}"

  spec {
    inherit_from_parent = var.org_policy_inherit_from_parent

    dynamic "rules" {
      for_each = length(var.org_policy_allowed_models) == 0 ? [1] : []
      content {
        allow_all = "TRUE"
      }
    }

    dynamic "rules" {
      for_each = length(var.org_policy_allowed_models) > 0 ? [1] : []
      content {
        values {
          allowed_values = var.org_policy_allowed_models
        }
      }
    }
  }

  depends_on = [
    google_project_service.aiplatform,
  ]
}

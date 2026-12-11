mock_provider "google" {}

variables {
  project_id                    = "demo-hugo-proj"
  env                           = "dev"
  region                        = "us-central1"
  regions                       = ["us-east5"]
  bifrost_service_account_email = "hugo-dev-bifrost@demo-hugo-proj.iam.gserviceaccount.com"
}

run "AC1_standalone_grants_aiplatform_user_and_quota_project" {
  command = apply

  assert {
    condition     = length(google_project_service.aiplatform) == 1 && google_project_service.aiplatform[0].service == "aiplatform.googleapis.com"
    error_message = "Expected standalone vertex module to enable aiplatform.googleapis.com."
  }

  assert {
    condition     = length(google_project_iam_member.bifrost_aiplatform_user) == 1 && google_project_iam_member.bifrost_aiplatform_user[0].role == "roles/aiplatform.user" && google_project_iam_member.bifrost_aiplatform_user[0].member == "serviceAccount:hugo-dev-bifrost@demo-hugo-proj.iam.gserviceaccount.com"
    error_message = "Expected roles/aiplatform.user to be granted to the Bifrost service account."
  }

  assert {
    condition     = length(google_project_iam_member.bifrost_service_usage_consumer) == 1 && google_project_iam_member.bifrost_service_usage_consumer[0].role == "roles/serviceusage.serviceUsageConsumer"
    error_message = "Expected roles/serviceusage.serviceUsageConsumer to be granted on the quota project."
  }

  assert {
    condition     = length(google_org_policy_policy.publisher_model_access) == 0 && output.org_policy_managed == false && output.org_policy_name == null
    error_message = "Expected org policy to remain unmanaged by default so callers without orgpolicy.policyAdmin succeed."
  }

  assert {
    condition     = output.quota_project_id == "demo-hugo-proj" && output.regions == tolist(["us-central1", "us-east5"]) && output.bifrost_env["GOOGLE_CLOUD_QUOTA_PROJECT"] == "demo-hugo-proj"
    error_message = "Expected quota_project_id, regions, and bifrost_env outputs to match configuration."
  }
}

run "AC1_delegated_mode_avoids_duplicate_iam_and_api_resources" {
  command = apply

  variables {
    enabled_services      = ["aiplatform.googleapis.com", "container.googleapis.com"]
    enable_aiplatform_api = false
    grant_aiplatform_user = false
  }

  assert {
    condition     = length(google_project_service.aiplatform) == 0 && length(google_project_iam_member.bifrost_aiplatform_user) == 0
    error_message = "Expected delegated mode (same project as foundation+gke) to skip duplicate aiplatform API and roles/aiplatform.user resources."
  }

  assert {
    condition     = length(google_project_iam_member.bifrost_service_usage_consumer) == 1
    error_message = "Expected roles/serviceusage.serviceUsageConsumer to remain managed for quota project headers."
  }
}

run "AC1_separate_quota_project_keeps_resource_project_configured_and_grants_quota_consumer" {
  command = apply

  variables {
    quota_project_id  = "demo-hugo-quota"
    manage_org_policy = true
  }

  assert {
    condition     = length(google_project_service.aiplatform) == 1 && google_project_service.aiplatform[0].project == "demo-hugo-proj"
    error_message = "Expected aiplatform.googleapis.com to remain enabled on var.project_id (Vertex resource project)."
  }

  assert {
    condition     = length(google_project_service.quota_project_aiplatform) == 1 && google_project_service.quota_project_aiplatform[0].project == "demo-hugo-quota"
    error_message = "Expected aiplatform.googleapis.com to also be enabled on the separate quota_project_id."
  }

  assert {
    condition     = length(google_project_iam_member.bifrost_aiplatform_user) == 1 && google_project_iam_member.bifrost_aiplatform_user[0].project == "demo-hugo-proj"
    error_message = "Expected roles/aiplatform.user to be granted on var.project_id (Vertex resource project), not only quota_project_id."
  }

  assert {
    condition     = length(google_project_iam_member.bifrost_service_usage_consumer) == 1 && google_project_iam_member.bifrost_service_usage_consumer[0].project == "demo-hugo-quota"
    error_message = "Expected roles/serviceusage.serviceUsageConsumer to be granted on quota_project_id for x-goog-user-project."
  }

  assert {
    condition     = length(google_org_policy_policy.publisher_model_access) == 1 && google_org_policy_policy.publisher_model_access[0].parent == "projects/demo-hugo-proj" && google_org_policy_policy.publisher_model_access[0].name == "projects/demo-hugo-proj/policies/vertexai.allowedModels"
    error_message = "Expected vertexai.allowedModels org policy to target var.project_id (Vertex resource project)."
  }

  assert {
    condition     = output.quota_project_id == "demo-hugo-quota" && output.bifrost_env["VERTEX_PROJECT_ID"] == "demo-hugo-proj" && output.bifrost_env["VERTEX_QUOTA_PROJECT_ID"] == "demo-hugo-quota"
    error_message = "Expected project and quota project outputs to reflect both demo-hugo-proj and demo-hugo-quota."
  }
}

run "AC1_opt_in_org_policy_allows_publisher_models" {
  command = apply

  variables {
    manage_org_policy = true
    org_policy_allowed_models = [
      "publishers/google/models/gemini-2.5-flash:predict",
      "publishers/anthropic/models/claude-sonnet-4-5:predict",
    ]
  }

  assert {
    condition     = length(google_org_policy_policy.publisher_model_access) == 1 && output.org_policy_managed == true
    error_message = "Expected opt-in vertexai.allowedModels org policy to be created."
  }

  assert {
    condition     = google_org_policy_policy.publisher_model_access[0].name == "projects/demo-hugo-proj/policies/vertexai.allowedModels"
    error_message = "Expected org policy resource name to target projects/demo-hugo-proj/policies/vertexai.allowedModels."
  }
}

run "AC1_opt_in_org_policy_allow_all_when_list_empty" {
  command = apply

  variables {
    manage_org_policy = true
  }

  assert {
    condition     = length(google_org_policy_policy.publisher_model_access) == 1 && output.org_policy_managed == true
    error_message = "Expected opt-in vertexai.allowedModels org policy with allow_all to be created when allowlist is empty."
  }
}

run "AC3_rejects_default_compute_sa_for_bifrost" {
  command = plan

  variables {
    bifrost_service_account_email = "123456789012-compute@developer.gserviceaccount.com"
  }

  expect_failures = [
    var.bifrost_service_account_email,
  ]
}

run "AC3_rejects_invalid_org_policy_model_format" {
  command = plan

  variables {
    manage_org_policy         = true
    org_policy_allowed_models = ["publishers/google/*"]
  }

  expect_failures = [
    var.org_policy_allowed_models,
  ]
}

run "AC4_second_plan_converges_cleanly" {
  command = plan

  assert {
    condition     = output.project_id == "demo-hugo-proj" && output.aiplatform_user_role == "roles/aiplatform.user"
    error_message = "Expected second plan to converge cleanly."
  }
}

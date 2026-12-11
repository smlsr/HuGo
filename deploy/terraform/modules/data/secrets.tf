locals {
  secrets_manifest_path = var.secrets_manifest_path != "" ? var.secrets_manifest_path : "${path.module}/../../../../scripts/secrets/manifest.yaml"
  secrets_manifest      = yamldecode(file(local.secrets_manifest_path))

  env_secrets = {
    for entry in local.secrets_manifest.secrets :
    entry.key => {
      secret_id = entry.secret_id
      scope     = try(entry.scope, "cloud")
      consumers = try(entry.consumers, [])
    }
    if contains(try(entry.envs, []), var.env)
  }

  consumer_aliases = {
    "api"       = "hugo-cloud-api"
    "hub"       = "hugo-cloud-hub"
    "scheduler" = "hugo-cloud-scheduler"
    "worker"    = "hugo-cloud-worker"
    "bifrost"   = "hugo-bifrost"
  }

  normalized_runtime_sas = {
    for k, email in var.runtime_service_accounts :
    lookup(local.consumer_aliases, k, k) => email
  }

  # Keys are strictly static ("<SECRET_KEY>/<consumer>") so for_each is always known at plan time
  # even when runtime service account emails come from a module created in the same apply.
  secret_consumer_bindings = merge([
    for key, secret in local.env_secrets : {
      for consumer in secret.consumers :
      "${key}/${consumer}" => {
        secret_key    = key
        secret_id     = secret.secret_id
        consumer      = consumer
        service_email = local.normalized_runtime_sas[consumer]
      }
      if contains(keys(local.normalized_runtime_sas), consumer)
    }
  ]...)
}

resource "google_secret_manager_secret" "manifest" {
  for_each = local.env_secrets

  project   = var.project_id
  secret_id = each.value.secret_id

  replication {
    auto {}
  }

  labels = merge(
    local.common_labels,
    {
      secret-key = lower(replace(each.key, "_", "-"))
    },
  )

  lifecycle {
    precondition {
      condition     = length(var.enabled_services) == 0 || contains(var.enabled_services, "secretmanager.googleapis.com")
      error_message = "Foundation must enable secretmanager.googleapis.com before provisioning Secret Manager shells."
    }
  }
}

resource "google_secret_manager_secret_iam_member" "consumer_accessor" {
  for_each = local.secret_consumer_bindings

  project   = var.project_id
  secret_id = google_secret_manager_secret.manifest[each.value.secret_key].secret_id
  role      = "roles/secretmanager.secretAccessor"
  member    = "serviceAccount:${each.value.service_email}"
}

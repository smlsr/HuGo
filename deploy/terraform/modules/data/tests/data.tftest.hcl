mock_provider "google" {}
mock_provider "google-beta" {}
mock_provider "random" {}

variables {
  project_id                           = "demo-hugo-proj"
  region                               = "us-central1"
  env                                  = "dev"
  vpc_id                               = "projects/demo-hugo-proj/global/networks/hugo-dev-vpc"
  private_service_access_connection_id = "projects/demo-hugo-proj/global/networks/hugo-dev-vpc:servicenetworking.googleapis.com"
  kms_key_data_id                      = "projects/demo-hugo-proj/locations/us-central1/keyRings/hugo-dev-keyring/cryptoKeys/data"
}

run "AC1_data_provisions_sql_redis_buckets_and_secrets" {
  command = apply

  # Cloud SQL Postgres 17: private IP only, PITR, CMEK, database hugo + user hugo.
  assert {
    condition     = google_sql_database_instance.postgres.name == "hugo-dev-pg" && google_sql_database_instance.postgres.database_version == "POSTGRES_17"
    error_message = "Expected Cloud SQL Postgres 17 instance named hugo-dev-pg."
  }

  assert {
    condition     = google_sql_database_instance.postgres.encryption_key_name == var.kms_key_data_id && google_project_service_identity.sqladmin.service == "sqladmin.googleapis.com" && google_kms_crypto_key_iam_member.sqladmin_cmek.role == "roles/cloudkms.cryptoKeyEncrypterDecrypter"
    error_message = "Expected Cloud SQL CMEK wired to foundation data KMS key and sqladmin service identity granted cryptoKeyEncrypterDecrypter."
  }

  assert {
    condition     = google_sql_database_instance.postgres.settings[0].ip_configuration[0].ipv4_enabled == false && google_sql_database_instance.postgres.settings[0].ip_configuration[0].private_network == var.vpc_id && google_sql_database_instance.postgres.settings[0].ip_configuration[0].ssl_mode == "ENCRYPTED_ONLY"
    error_message = "Expected Cloud SQL to use private IP on foundation VPC with ipv4_enabled = false and ENCRYPTED_ONLY SSL."
  }

  assert {
    condition     = google_sql_database_instance.postgres.settings[0].backup_configuration[0].enabled == true && google_sql_database_instance.postgres.settings[0].backup_configuration[0].point_in_time_recovery_enabled == true
    error_message = "Expected Cloud SQL automated backups and Point-in-Time Recovery enabled."
  }

  assert {
    condition     = google_sql_database_instance.postgres.deletion_protection == false && google_sql_database_instance.postgres.settings[0].availability_type == "ZONAL"
    error_message = "Expected dev Cloud SQL to allow teardown (deletion_protection = false) and default to ZONAL availability."
  }

  assert {
    condition     = google_sql_database.hugo.name == "hugo" && google_sql_user.hugo.name == "hugo" && output.sql_database_name == "hugo" && output.sql_database_user == "hugo"
    error_message = "Expected PostgreSQL database hugo and application user hugo."
  }

  # Memorystore Redis 7.x on PRIVATE_SERVICE_ACCESS with TLS + AUTH.
  assert {
    condition     = google_redis_instance.main.name == "hugo-dev-redis" && google_redis_instance.main.redis_version == "REDIS_7_2" && google_redis_instance.main.connect_mode == "PRIVATE_SERVICE_ACCESS" && google_redis_instance.main.authorized_network == var.vpc_id
    error_message = "Expected Memorystore Redis 7.x instance on PRIVATE_SERVICE_ACCESS wired to foundation VPC."
  }

  assert {
    condition     = google_redis_instance.main.auth_enabled == true && google_redis_instance.main.transit_encryption_mode == "SERVER_AUTHENTICATION" && google_redis_instance.main.tier == "BASIC"
    error_message = "Expected Memorystore Redis with auth_enabled, SERVER_AUTHENTICATION transit encryption, and BASIC tier in dev."
  }

  # Three GCS buckets: blobs, releases, plugins with versioning, lifecycle, uniform access, public access prevention, and CMEK.
  assert {
    condition     = output.blobs_bucket_name == "demo-hugo-proj-dev-hugo-blobs" && output.releases_bucket_name == "demo-hugo-proj-dev-hugo-releases" && output.plugins_bucket_name == "demo-hugo-proj-dev-hugo-plugins"
    error_message = "Expected deterministic bucket names for blobs, releases, and plugins."
  }

  assert {
    condition = alltrue([
      for b in google_storage_bucket.buckets :
      b.uniform_bucket_level_access == true &&
      b.public_access_prevention == "enforced" &&
      b.versioning[0].enabled == true &&
      b.encryption[0].default_kms_key_name == var.kms_key_data_id &&
      length(b.lifecycle_rule) == 2 &&
      b.force_destroy == true
    ])
    error_message = "Expected all three GCS buckets to enforce uniform access, public access prevention, versioning, CMEK, lifecycle rules, and dev force_destroy."
  }

  assert {
    condition     = google_kms_crypto_key_iam_member.gcs_cmek.role == "roles/cloudkms.cryptoKeyEncrypterDecrypter" && google_kms_crypto_key_iam_member.gcs_cmek.crypto_key_id == var.kms_key_data_id
    error_message = "Expected Cloud Storage service agent granted roles/cloudkms.cryptoKeyEncrypterDecrypter on foundation data KMS key."
  }

  # Secret Manager shells for all 19 cloud keys in scripts/secrets/manifest.yaml (excluding local-only and companion-only keys).
  assert {
    condition     = length(google_secret_manager_secret.manifest) == 19 && length(output.secret_ids) == 19
    error_message = "Expected exactly 19 Secret Manager secret shells matching cloud entries for env=dev in scripts/secrets/manifest.yaml."
  }

  assert {
    condition = (
      output.secret_ids["DATABASE_URL"] == "hugo-database-url" &&
      output.secret_ids["REDIS_URL"] == "hugo-redis-url" &&
      output.secret_ids["SESSION_SIGNING_KEY"] == "hugo-session-signing-key" &&
      output.secret_ids["BIFROST_ADMIN_KEY"] == "hugo-bifrost-admin-key" &&
      output.secret_ids["BILLING_WEBHOOK_SECRET"] == "hugo-billing-webhook-secret" &&
      output.secret_ids["MAIL_INBOUND_SECRET"] == "hugo-mail-inbound-secret" &&
      output.secret_ids["FLY_API_TOKEN"] == "hugo-fly-api-token" &&
      output.secret_ids["E2B_API_KEY"] == "hugo-e2b-api-key" &&
      output.secret_ids["APNS_KEY"] == "hugo-apns-key" &&
      output.secret_ids["FCM_CREDENTIALS"] == "hugo-fcm-credentials" &&
      output.secret_ids["WEBPUSH_VAPID_PRIVATE"] == "hugo-webpush-vapid-private" &&
      output.secret_ids["BROWSERBASE_API_KEY"] == "hugo-browserbase-api-key" &&
      output.secret_ids["BROWSERBASE_PROJECT_ID"] == "hugo-browserbase-project-id" &&
      output.secret_ids["KERNEL_API_KEY"] == "hugo-kernel-api-key" &&
      output.secret_ids["HUGO_DIRECTORY_SIGNING_KEY"] == "hugo-directory-signing-key" &&
      output.secret_ids["HUGO_GOOGLE_OIDC_CLIENT_SECRET"] == "hugo-google-oidc-client-secret" &&
      output.secret_ids["HUGO_GOOGLE_OIDC_CLIENT_ID"] == "hugo-google-oidc-client-id" &&
      output.secret_ids["HUGO_BOOTSTRAP_ADMIN_PASSWORD"] == "hugo-bootstrap-admin-password" &&
      output.secret_ids["HUGO_SIGNUP_SECRET"] == "hugo-signup-secret"
    )
    error_message = "Expected secret_ids output to map every cloud manifest key to its exact secret_id."
  }

  assert {
    condition = (
      !contains(keys(output.secret_ids), "KMS_KEY_DATA") &&
      !contains(keys(output.secret_ids), "KMS_KEY_TOKENS") &&
      !contains(keys(output.secret_ids), "HUGO_BOX_TOKEN") &&
      !contains(keys(output.secret_ids), "HUGO_COMPUTER_ID") &&
      !contains(keys(output.secret_ids), "HUGO_COMPANION_LINK")
    )
    error_message = "Expected local-only and companion-only secrets to be excluded from cloud Secret Manager shells."
  }
}

run "AC1_least_privilege_secret_iam_binds_only_manifest_consumers" {
  command = plan

  variables {
    runtime_service_accounts = {
      api       = "hugo-api@demo-hugo-proj.iam.gserviceaccount.com"
      hub       = "hugo-hub@demo-hugo-proj.iam.gserviceaccount.com"
      scheduler = "hugo-scheduler@demo-hugo-proj.iam.gserviceaccount.com"
      worker    = "hugo-worker@demo-hugo-proj.iam.gserviceaccount.com"
      bifrost   = "hugo-bifrost@demo-hugo-proj.iam.gserviceaccount.com"
      otel      = "hugo-otel@demo-hugo-proj.iam.gserviceaccount.com"
    }
  }

  # Total bindings across the 19 cloud secrets from scripts/secrets/manifest.yaml:
  # DATABASE_URL(3) + REDIS_URL(4) + SESSION_SIGNING_KEY(2) + BIFROST_ADMIN_KEY(2) +
  # BILLING_WEBHOOK_SECRET(1) + MAIL_INBOUND_SECRET(1) + FLY(2) + E2B(2) + APNS(2) + FCM(2) + WEBPUSH(2) +
  # BROWSERBASE_API_KEY(2) + BROWSERBASE_PROJECT_ID(2) + KERNEL_API_KEY(2) + HUGO_DIRECTORY_SIGNING_KEY(2) +
  # HUGO_GOOGLE_OIDC_CLIENT_SECRET(1) + HUGO_GOOGLE_OIDC_CLIENT_ID(1) + HUGO_BOOTSTRAP_ADMIN_PASSWORD(1) +
  # HUGO_SIGNUP_SECRET(1) = 35.
  assert {
    condition     = length(google_secret_manager_secret_iam_member.consumer_accessor) == 35
    error_message = "Expected exactly 35 least-privilege secretAccessor bindings matching manifest consumers."
  }

  assert {
    condition = (
      contains(keys(google_secret_manager_secret_iam_member.consumer_accessor), "DATABASE_URL/hugo-cloud-api") &&
      contains(keys(google_secret_manager_secret_iam_member.consumer_accessor), "DATABASE_URL/hugo-cloud-scheduler") &&
      contains(keys(google_secret_manager_secret_iam_member.consumer_accessor), "DATABASE_URL/hugo-cloud-worker") &&
      !contains(keys(google_secret_manager_secret_iam_member.consumer_accessor), "DATABASE_URL/hugo-cloud-hub") &&
      !contains(keys(google_secret_manager_secret_iam_member.consumer_accessor), "DATABASE_URL/hugo-bifrost") &&
      contains(keys(google_secret_manager_secret_iam_member.consumer_accessor), "BIFROST_ADMIN_KEY/hugo-bifrost") &&
      !contains(keys(google_secret_manager_secret_iam_member.consumer_accessor), "SESSION_SIGNING_KEY/hugo-bifrost") &&
      contains(keys(google_secret_manager_secret_iam_member.consumer_accessor), "HUGO_SIGNUP_SECRET/hugo-cloud-api") &&
      !contains(keys(google_secret_manager_secret_iam_member.consumer_accessor), "HUGO_SIGNUP_SECRET/hugo-cloud-worker")
    )
    error_message = "Expected per-secret IAM bindings strictly scoped to declared manifest consumers."
  }

  assert {
    condition = alltrue([
      for b in google_secret_manager_secret_iam_member.consumer_accessor :
      b.role == "roles/secretmanager.secretAccessor" && b.member != "serviceAccount:hugo-otel@demo-hugo-proj.iam.gserviceaccount.com"
    ])
    error_message = "Expected only roles/secretmanager.secretAccessor bindings and zero secret grants to otel."
  }
}

run "AC1_prod_defaults_enable_ha_and_deletion_protection" {
  command = plan

  variables {
    env = "prod"
  }

  assert {
    condition     = google_sql_database_instance.postgres.deletion_protection == true && google_sql_database_instance.postgres.settings[0].deletion_protection_enabled == true && google_sql_database_instance.postgres.settings[0].availability_type == "REGIONAL"
    error_message = "Expected prod Cloud SQL to enable deletion protection and REGIONAL availability."
  }

  assert {
    condition     = google_redis_instance.main.tier == "STANDARD_HA" && alltrue([for b in google_storage_bucket.buckets : b.force_destroy == false])
    error_message = "Expected prod Redis STANDARD_HA and GCS force_destroy = false."
  }
}

run "AC2_public_ip_on_sql_instance_rejected_by_policy" {
  command = plan

  variables {
    sql_ipv4_enabled = true
  }

  expect_failures = [
    var.sql_ipv4_enabled,
  ]
}

run "AC2_invalid_runtime_sa_rejected" {
  command = plan

  variables {
    runtime_service_accounts = {
      api = "allUsers"
    }
  }

  expect_failures = [
    var.runtime_service_accounts,
  ]
}

run "AC2_runtime_sa_alias_collision_rejected" {
  command = plan

  variables {
    runtime_service_accounts = {
      api            = "hugo-api@demo-hugo-proj.iam.gserviceaccount.com"
      hugo-cloud-api = "hugo-api@demo-hugo-proj.iam.gserviceaccount.com"
    }
  }

  expect_failures = [
    var.runtime_service_accounts,
  ]
}

run "AC3_second_plan_converges_with_zero_drift" {
  command = plan

  assert {
    condition     = google_sql_database_instance.postgres.name == "hugo-dev-pg" && google_redis_instance.main.name == "hugo-dev-redis" && length(google_storage_bucket.buckets) == 3 && length(google_secret_manager_secret.manifest) == 19
    error_message = "Expected second plan to converge cleanly with zero drift."
  }
}

output "sql_instance_name" {
  description = "Name of the Cloud SQL Postgres 17 instance."
  value       = google_sql_database_instance.postgres.name
}

output "sql_connection_name" {
  description = "Cloud SQL connection name (<project>:<region>:<instance>) consumed by the Helm values generator and Cloud SQL Auth Proxy."
  value       = google_sql_database_instance.postgres.connection_name
}

output "sql_private_ip" {
  description = "Private VPC IPv4 address of the Cloud SQL Postgres 17 instance."
  value       = google_sql_database_instance.postgres.private_ip_address
}

output "sql_database_name" {
  description = "Name of the primary PostgreSQL database."
  value       = google_sql_database.hugo.name
}

output "sql_database_user" {
  description = "Username of the primary Cloud SQL application user."
  value       = google_sql_user.hugo.name
}

output "sql_user_password" {
  description = "Password for the primary Cloud SQL application user (sensitive; used by bootstrap to populate DATABASE_URL)."
  value       = google_sql_user.hugo.password
  sensitive   = true
}

output "redis_instance_id" {
  description = "Resource ID of the Memorystore Redis instance."
  value       = google_redis_instance.main.id
}

output "redis_instance_name" {
  description = "Name of the Memorystore Redis instance."
  value       = google_redis_instance.main.name
}

output "redis_host" {
  description = "Private IP address of the Memorystore Redis instance."
  value       = google_redis_instance.main.host
}

output "redis_port" {
  description = "TCP port of the Memorystore Redis instance."
  value       = google_redis_instance.main.port
}

output "redis_auth_string" {
  description = "Memorystore Redis AUTH password (sensitive; used by bootstrap to populate REDIS_URL)."
  value       = google_redis_instance.main.auth_string
  sensitive   = true
}

output "redis_server_ca_certs" {
  description = "Server CA certificates for Memorystore Redis TLS verification."
  value       = google_redis_instance.main.server_ca_certs
  sensitive   = true
}

output "blobs_bucket_name" {
  description = "Name of the GCS bucket for user/workspace blobs."
  value       = google_storage_bucket.buckets["blobs"].name
}

output "releases_bucket_name" {
  description = "Name of the GCS bucket for release bundles and artifacts."
  value       = google_storage_bucket.buckets["releases"].name
}

output "plugins_bucket_name" {
  description = "Name of the GCS bucket for plugin packages."
  value       = google_storage_bucket.buckets["plugins"].name
}

output "bucket_names" {
  description = "Map of logical bucket role (blobs, releases, plugins) to GCS bucket name."
  value = {
    for role, bucket in google_storage_bucket.buckets :
    role => bucket.name
  }
}

output "bucket_urls" {
  description = "Map of logical bucket role (blobs, releases, plugins) to gs:// bucket URL."
  value = {
    for role, bucket in google_storage_bucket.buckets :
    role => bucket.url
  }
}

output "secret_ids" {
  description = "Map of scripts/secrets/manifest.yaml key to GCP Secret Manager secret_id provisioned for this environment."
  value = {
    for key, secret in google_secret_manager_secret.manifest :
    key => secret.secret_id
  }
}

output "secret_names" {
  description = "Map of scripts/secrets/manifest.yaml key to full GCP Secret Manager secret resource name."
  value = {
    for key, secret in google_secret_manager_secret.manifest :
    key => secret.name
  }
}

output "secret_consumer_iam_members" {
  description = "Map of <SECRET_KEY>/<consumer> to IAM member string granted roles/secretmanager.secretAccessor."
  value = {
    for binding_key, binding in google_secret_manager_secret_iam_member.consumer_accessor :
    binding_key => binding.member
  }
}

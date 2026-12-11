locals {
  name_prefix = "hugo-${var.env}"

  common_labels = merge(
    {
      app        = "hugo"
      env        = var.env
      managed-by = "terraform"
    },
    var.labels,
  )

  hosts = {
    app  = "app.${var.domain}"
    api  = "api.${var.domain}"
    otlp = "otlp.${var.domain}"
  }

  sorted_host_keys = sort(keys(local.hosts))

  # Deterministic short hashes over replacement-triggering inputs so create_before_destroy
  # never collides with 409 AlreadyExists when domain or certificate_scope changes.
  dns_auth_hashes = {
    for k, host in local.hosts :
    k => substr(sha256(host), 0, 8)
  }
  cert_hash = substr(sha256("${var.domain}:${var.certificate_scope}"), 0, 8)

  dns_zone_name = var.create_dns_zone ? google_dns_managed_zone.env[0].name : data.google_dns_managed_zone.existing[0].name
  dns_zone_name_servers = (
    var.create_dns_zone
    ? google_dns_managed_zone.env[0].name_servers
    : data.google_dns_managed_zone.existing[0].name_servers
  )
}

# Global external static IPv4 address referenced by the GKE Gateway (gke-l7-global-external-managed).
resource "google_compute_global_address" "edge" {
  project      = var.project_id
  name         = "${local.name_prefix}-edge-ip"
  description  = "Global external IPv4 address for the HUGO ${var.env} GKE Gateway."
  address_type = "EXTERNAL"
  ip_version   = "IPV4"

  lifecycle {
    precondition {
      condition     = length(var.enabled_services) == 0 || contains(var.enabled_services, "compute.googleapis.com")
      error_message = "Foundation must enable compute.googleapis.com before reserving the global edge IP address."
    }
  }
}

# Public Cloud DNS managed zone for the environment domain (or lookup of an existing zone).
resource "google_dns_managed_zone" "env" {
  count = var.create_dns_zone ? 1 : 0

  project       = var.project_id
  name          = "${local.name_prefix}-zone"
  dns_name      = "${var.domain}."
  description   = "Public Cloud DNS zone for HUGO ${var.env} edge hosts."
  visibility    = "public"
  force_destroy = var.env != "prod"
  labels        = local.common_labels

  lifecycle {
    precondition {
      condition     = length(var.enabled_services) == 0 || contains(var.enabled_services, "dns.googleapis.com")
      error_message = "Foundation must enable dns.googleapis.com before creating the Cloud DNS managed zone."
    }
  }
}

data "google_dns_managed_zone" "existing" {
  count = var.create_dns_zone ? 0 : 1

  project = var.project_id
  name    = var.existing_dns_zone_name

  lifecycle {
    precondition {
      condition     = trimspace(var.existing_dns_zone_name) != ""
      error_message = "existing_dns_zone_name must be provided when create_dns_zone is false."
    }

    precondition {
      condition     = length(var.enabled_services) == 0 || contains(var.enabled_services, "dns.googleapis.com")
      error_message = "Foundation must enable dns.googleapis.com before querying an existing Cloud DNS managed zone."
    }
  }
}

# Public A records pointing app.<domain>, api.<domain>, and otlp.<domain> at the Gateway static IP.
resource "google_dns_record_set" "hosts" {
  for_each = local.hosts

  project      = var.project_id
  managed_zone = local.dns_zone_name
  name         = "${each.value}."
  type         = "A"
  ttl          = var.dns_ttl
  rrdatas      = [google_compute_global_address.edge.address]
}

# Per-host Certificate Manager DNS authorizations and their corresponding Cloud DNS CNAME records.
resource "google_certificate_manager_dns_authorization" "hosts" {
  for_each = local.hosts

  project     = var.project_id
  location    = "global"
  name        = "${local.name_prefix}-dns-auth-${each.key}-${local.dns_auth_hashes[each.key]}"
  description = "Certificate Manager DNS authorization for ${each.value}."
  domain      = each.value
  labels      = local.common_labels

  lifecycle {
    create_before_destroy = true

    precondition {
      condition     = length(var.enabled_services) == 0 || contains(var.enabled_services, "certificatemanager.googleapis.com")
      error_message = "Foundation must enable certificatemanager.googleapis.com before creating DNS authorizations."
    }
  }
}

resource "google_dns_record_set" "cert_auth" {
  for_each = local.hosts

  project      = var.project_id
  managed_zone = local.dns_zone_name
  name         = google_certificate_manager_dns_authorization.hosts[each.key].dns_resource_record[0].name
  type         = google_certificate_manager_dns_authorization.hosts[each.key].dns_resource_record[0].type
  ttl          = var.dns_ttl
  rrdatas      = [google_certificate_manager_dns_authorization.hosts[each.key].dns_resource_record[0].data]
}

# Managed Google Certificate Manager TLS certificate covering app., api., and otlp. SANs.
# Intentionally does NOT depend on google_dns_record_set.cert_auth so create_before_destroy
# never propagates upstream into google_dns_managed_zone.env; Certificate Manager polls DNS
# asynchronously until validation records resolve.
resource "google_certificate_manager_certificate" "edge" {
  project     = var.project_id
  location    = "global"
  name        = "${local.name_prefix}-edge-cert-${local.cert_hash}"
  description = "Managed TLS certificate for HUGO ${var.env} public edge hosts (app, api, otlp)."
  scope       = var.certificate_scope
  labels      = local.common_labels

  managed {
    domains            = [for k in local.sorted_host_keys : local.hosts[k]]
    dns_authorizations = [for k in local.sorted_host_keys : google_certificate_manager_dns_authorization.hosts[k].id]
  }

  lifecycle {
    create_before_destroy = true
  }
}

# Certificate Map and hostname entries consumed by the GKE Gateway via networking.gke.io/certmap.
resource "google_certificate_manager_certificate_map" "edge" {
  project     = var.project_id
  name        = "${local.name_prefix}-cert-map"
  description = "Certificate map attached to the HUGO ${var.env} gke-l7-global-external-managed Gateway."
  labels      = local.common_labels

  lifecycle {
    precondition {
      condition     = length(var.enabled_services) == 0 || contains(var.enabled_services, "certificatemanager.googleapis.com")
      error_message = "Foundation must enable certificatemanager.googleapis.com before creating the certificate map."
    }
  }
}

resource "google_certificate_manager_certificate_map_entry" "hosts" {
  for_each = local.hosts

  project      = var.project_id
  name         = "${local.name_prefix}-cert-entry-${each.key}"
  description  = "Certificate map entry binding ${each.value} to the managed edge certificate."
  map          = google_certificate_manager_certificate_map.edge.name
  hostname     = each.value
  certificates = [google_certificate_manager_certificate.edge.id]
  labels       = local.common_labels
}

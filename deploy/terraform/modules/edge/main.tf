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

  # Every role serves on var.site_domain unless an override names a dedicated host, so one
  # DNS A record (site_domain -> edge IP) is the only record an external DNS operator adds.
  hosts = {
    app  = coalesce(trimspace(lookup(var.host_overrides, "app", "")), var.site_domain)
    api  = coalesce(trimspace(lookup(var.host_overrides, "api", "")), var.site_domain)
    otlp = coalesce(trimspace(lookup(var.host_overrides, "otlp", "")), var.site_domain)
  }

  unique_hosts = sort(distinct(values(local.hosts)))

  # Hostname-keyed maps with deterministic short hashes so create_before_destroy never collides
  # with 409 AlreadyExists when site_domain, host overrides, or certificate_scope change.
  host_hashes = { for host in local.unique_hosts : host => substr(sha256(host), 0, 8) }
  cert_hash = substr(sha256(join(",", concat(local.unique_hosts, [
    var.certificate_scope,
    var.manage_dns_zone ? "dns-auth" : "lb-auth",
  ]))), 0, 8)

  dns_hosts = var.manage_dns_zone ? local.host_hashes : {}

  dns_zone_domain = coalesce(trimsuffix(trimspace(var.dns_zone_domain), "."), var.site_domain)

  dns_zone_name = (
    !var.manage_dns_zone ? null :
    var.create_dns_zone ? google_dns_managed_zone.env[0].name : data.google_dns_managed_zone.existing[0].name
  )
  dns_zone_name_servers = (
    !var.manage_dns_zone ? [] :
    var.create_dns_zone ? google_dns_managed_zone.env[0].name_servers : data.google_dns_managed_zone.existing[0].name_servers
  )

  static_ip_name    = var.manage_static_ip ? google_compute_global_address.edge[0].name : data.google_compute_global_address.existing[0].name
  static_ip_address = var.manage_static_ip ? google_compute_global_address.edge[0].address : data.google_compute_global_address.existing[0].address

  required_dns_records = [
    for host in local.unique_hosts : {
      type  = "A"
      name  = host
      value = local.static_ip_address
      ttl   = var.dns_ttl
    }
  ]
}

# Global external static IPv4 address referenced by the GKE Gateway (gke-l7-global-external-managed).
# By default (`manage_static_ip = false`, CR-020), scripts/cloud/provision-edge-ip.sh owns idempotent
# reservation (describe before create) and Terraform reads the existing address via a read-only data
# source so `terraform destroy`, `make cloud-down`, and cluster re-creates can never delete or
# reprovision the published DNS IP. Set `manage_static_ip = true` only when an ephemeral environment
# explicitly opts into Terraform-managed IP lifecycle.
data "google_compute_global_address" "existing" {
  count = var.manage_static_ip ? 0 : 1

  project = var.project_id
  name    = "${local.name_prefix}-edge-ip"

  lifecycle {
    precondition {
      condition     = length(var.enabled_services) == 0 || contains(var.enabled_services, "compute.googleapis.com")
      error_message = "Foundation must enable compute.googleapis.com before reading the global edge IP address."
    }

    postcondition {
      condition     = trimspace(var.expected_static_ip_address) == "" || self.address == trimspace(var.expected_static_ip_address)
      error_message = "Global edge IP ${self.name} resolved to ${self.address}, which does not match pinned expected_static_ip_address (${var.expected_static_ip_address}); refusing to drift DNS."
    }
  }
}

moved {
  from = google_compute_global_address.edge
  to   = google_compute_global_address.edge[0]
}

resource "google_compute_global_address" "edge" {
  count = var.manage_static_ip ? 1 : 0

  project      = var.project_id
  name         = "${local.name_prefix}-edge-ip"
  description  = "Global external IPv4 address for the HUGO ${var.env} GKE Gateway."
  address_type = "EXTERNAL"
  ip_version   = "IPV4"

  lifecycle {
    # Fail closed if a direct `terraform apply` or `terraform destroy` attempts to destroy a state-tracked edge IP.
    prevent_destroy = true
    # Pre-reserved addresses imported by scripts/cloud/adopt-edge.sh must never be replaced on description drift.
    ignore_changes = [description]

    precondition {
      condition     = length(var.enabled_services) == 0 || contains(var.enabled_services, "compute.googleapis.com")
      error_message = "Foundation must enable compute.googleapis.com before reserving the global edge IP address."
    }

    postcondition {
      condition     = trimspace(var.expected_static_ip_address) == "" || self.address == trimspace(var.expected_static_ip_address)
      error_message = "Global edge IP ${self.name} resolved to ${self.address}, which does not match pinned expected_static_ip_address (${var.expected_static_ip_address}); refusing to drift DNS."
    }
  }
}

# Optional Cloud DNS management (manage_dns_zone = true). The default is external DNS, where the
# operator publishes output.required_dns_records at their own DNS provider.
resource "google_dns_managed_zone" "env" {
  count = var.manage_dns_zone && var.create_dns_zone ? 1 : 0

  project       = var.project_id
  name          = "${local.name_prefix}-zone"
  dns_name      = "${local.dns_zone_domain}."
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
  count = var.manage_dns_zone && !var.create_dns_zone ? 1 : 0

  project = var.project_id
  name    = var.existing_dns_zone_name

  lifecycle {
    precondition {
      condition     = trimspace(var.existing_dns_zone_name) != ""
      error_message = "existing_dns_zone_name must be provided when manage_dns_zone is true and create_dns_zone is false."
    }

    precondition {
      condition     = length(var.enabled_services) == 0 || contains(var.enabled_services, "dns.googleapis.com")
      error_message = "Foundation must enable dns.googleapis.com before querying an existing Cloud DNS managed zone."
    }
  }
}

resource "google_dns_record_set" "hosts" {
  for_each = local.dns_hosts

  project      = var.project_id
  managed_zone = local.dns_zone_name
  name         = "${each.key}."
  type         = "A"
  ttl          = var.dns_ttl
  rrdatas      = [local.static_ip_address]
}

# DNS authorizations exist only in Cloud DNS mode. In external DNS mode the managed certificate
# uses load balancer authorization, which needs nothing beyond the A record.
resource "google_certificate_manager_dns_authorization" "hosts" {
  for_each = local.dns_hosts

  project     = var.project_id
  location    = "global"
  name        = "${local.name_prefix}-dns-auth-${each.value}"
  description = "Certificate Manager DNS authorization for ${each.key}."
  domain      = each.key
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
  for_each = local.dns_hosts

  project      = var.project_id
  managed_zone = local.dns_zone_name
  name         = google_certificate_manager_dns_authorization.hosts[each.key].dns_resource_record[0].name
  type         = google_certificate_manager_dns_authorization.hosts[each.key].dns_resource_record[0].type
  ttl          = var.dns_ttl
  rrdatas      = [google_certificate_manager_dns_authorization.hosts[each.key].dns_resource_record[0].data]
}

# Google-managed TLS certificate for every edge hostname. Intentionally does NOT depend on
# google_dns_record_set.cert_auth so create_before_destroy never propagates upstream into
# google_dns_managed_zone.env; Certificate Manager validates asynchronously once DNS resolves.
resource "google_certificate_manager_certificate" "edge" {
  project     = var.project_id
  location    = "global"
  name        = "${local.name_prefix}-edge-cert-${local.cert_hash}"
  description = "Managed TLS certificate for HUGO ${var.env} public edge hosts (${join(", ", local.unique_hosts)})."
  scope       = var.certificate_scope
  labels      = local.common_labels

  managed {
    domains            = local.unique_hosts
    dns_authorizations = var.manage_dns_zone ? [for host in local.unique_hosts : google_certificate_manager_dns_authorization.hosts[host].id] : null
  }

  lifecycle {
    create_before_destroy = true

    precondition {
      condition     = var.manage_dns_zone || var.certificate_scope == "DEFAULT"
      error_message = "External DNS mode uses load balancer authorization, which requires certificate_scope = DEFAULT."
    }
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
  for_each = local.host_hashes

  project      = var.project_id
  name         = "${local.name_prefix}-cert-entry-${each.value}"
  description  = "Certificate map entry binding ${each.key} to the managed edge certificate."
  map          = google_certificate_manager_certificate_map.edge.name
  hostname     = each.key
  certificates = [google_certificate_manager_certificate.edge.id]
  labels       = local.common_labels
}

# Cloud Armor edge policy attached to every Gateway backend through GCPBackendPolicy
# (deploy/helm/hugo/templates/routes.yaml, edge.securityPolicyName). No WAF signature rules:
# agent messages carry arbitrary text that preconfigured SQLi/XSS rules would reject.
resource "google_compute_security_policy" "edge" {
  count = var.enable_cloud_armor ? 1 : 0

  project     = var.project_id
  name        = "${local.name_prefix}-edge-armor"
  description = "Cloud Armor edge policy for HUGO ${var.env}: per-client-IP throttle and adaptive L7 DDoS defense."
  type        = "CLOUD_ARMOR"

  dynamic "adaptive_protection_config" {
    for_each = var.enable_adaptive_protection ? [1] : []
    content {
      layer_7_ddos_defense_config {
        enable = true
      }
    }
  }

  rule {
    action      = "throttle"
    priority    = 1000
    description = "Throttle each client IP above armor_rate_limit_per_minute requests per minute."

    match {
      versioned_expr = "SRC_IPS_V1"
      config {
        src_ip_ranges = ["*"]
      }
    }

    rate_limit_options {
      conform_action = "allow"
      exceed_action  = "deny(429)"
      enforce_on_key = "IP"

      rate_limit_threshold {
        count        = var.armor_rate_limit_per_minute
        interval_sec = 60
      }
    }
  }

  rule {
    action      = "allow"
    priority    = 2147483647
    description = "Default allow."

    match {
      versioned_expr = "SRC_IPS_V1"
      config {
        src_ip_ranges = ["*"]
      }
    }
  }

  lifecycle {
    precondition {
      condition     = length(var.enabled_services) == 0 || contains(var.enabled_services, "compute.googleapis.com")
      error_message = "Foundation must enable compute.googleapis.com before creating the Cloud Armor edge policy."
    }
  }
}

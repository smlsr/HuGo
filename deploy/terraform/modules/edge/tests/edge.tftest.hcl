mock_provider "google" {
  mock_data "google_compute_global_address" {
    defaults = {
      address = "34.111.222.10"
    }
  }

  mock_resource "google_compute_global_address" {
    defaults = {
      address = "34.111.222.10"
    }
  }

  mock_resource "google_dns_managed_zone" {
    defaults = {
      name_servers = [
        "ns-cloud-a1.googledomains.com.",
        "ns-cloud-a2.googledomains.com.",
      ]
    }
  }

  mock_data "google_dns_managed_zone" {
    defaults = {
      name_servers = [
        "ns-cloud-b1.googledomains.com.",
        "ns-cloud-b2.googledomains.com.",
      ]
    }
  }

  mock_resource "google_certificate_manager_dns_authorization" {
    defaults = {
      id = "projects/demo-hugo-proj/locations/global/dnsAuthorizations/mock-auth"
      dns_resource_record = [
        {
          name = "_acme-challenge.hugoai.smldev.net."
          type = "CNAME"
          data = "mock.authorize.certificatemanager.goog."
        }
      ]
    }
  }

  mock_resource "google_certificate_manager_certificate" {
    defaults = {
      id = "projects/demo-hugo-proj/locations/global/certificates/hugo-dev-edge-cert-mock"
    }
  }
}

variables {
  project_id  = "demo-hugo-proj"
  env         = "dev"
  site_domain = "hugoai.smldev.net"
}

run "AC1_external_dns_single_host_static_ip_lb_certificate_and_armor" {
  command = apply

  assert {
    condition = (
      length(data.google_compute_global_address.existing) == 1 &&
      length(google_compute_global_address.edge) == 0 &&
      data.google_compute_global_address.existing[0].name == "hugo-dev-edge-ip" &&
      output.static_ip_managed == false
    )
    error_message = "Expected default permanent mode to read hugo-dev-edge-ip via read-only data source (immune to terraform destroy)."
  }

  assert {
    condition = (
      length(google_dns_managed_zone.env) == 0 &&
      length(data.google_dns_managed_zone.existing) == 0 &&
      length(google_dns_record_set.hosts) == 0 &&
      length(google_dns_record_set.cert_auth) == 0 &&
      length(google_certificate_manager_dns_authorization.hosts) == 0
    )
    error_message = "External DNS mode (manage_dns_zone = false default) must not create or look up any Cloud DNS zone, record, or DNS authorization."
  }

  assert {
    condition = (
      can(regex("^hugo-dev-edge-cert-[0-9a-f]{8}$", google_certificate_manager_certificate.edge.name)) &&
      google_certificate_manager_certificate.edge.scope == "DEFAULT" &&
      google_certificate_manager_certificate.edge.managed[0].domains == tolist(["hugoai.smldev.net"]) &&
      google_certificate_manager_certificate.edge.managed[0].dns_authorizations == null
    )
    error_message = "Expected a load-balancer-authorized managed certificate covering exactly hugoai.smldev.net."
  }

  assert {
    condition = (
      google_certificate_manager_certificate_map.edge.name == "hugo-dev-cert-map" &&
      length(google_certificate_manager_certificate_map_entry.hosts) == 1 &&
      google_certificate_manager_certificate_map_entry.hosts["hugoai.smldev.net"].hostname == "hugoai.smldev.net"
    )
    error_message = "Expected certificate map hugo-dev-cert-map with one entry for the site domain."
  }

  assert {
    condition = (
      length(google_compute_security_policy.edge) == 1 &&
      google_compute_security_policy.edge[0].name == "hugo-dev-edge-armor" &&
      google_compute_security_policy.edge[0].type == "CLOUD_ARMOR" &&
      length(google_compute_security_policy.edge[0].adaptive_protection_config) == 0 &&
      output.security_policy_name == "hugo-dev-edge-armor"
    )
    error_message = "Expected Cloud Armor edge policy hugo-dev-edge-armor with adaptive_protection_config disabled by default."
  }

  assert {
    condition = (
      output.edge_public_ip == "34.111.222.10" &&
      output.site_domain == "hugoai.smldev.net" &&
      output.public_base_url == "https://hugoai.smldev.net" &&
      output.dns_mode == "external" &&
      output.dns_zone_name == null &&
      length(output.dns_zone_name_servers) == 0 &&
      output.required_dns_records == [{ type = "A", name = "hugoai.smldev.net", value = "34.111.222.10", ttl = 300 }] &&
      output.hosts == { app = "hugoai.smldev.net", api = "hugoai.smldev.net", otlp = "hugoai.smldev.net" } &&
      output.domain == "hugoai.smldev.net"
    )
    error_message = "Expected edge outputs to publish the IP, site domain, base URL, and exactly one required A record."
  }

  assert {
    condition = (
      output.static_ip_name == "hugo-dev-edge-ip" &&
      output.certificate_name == google_certificate_manager_certificate.edge.name &&
      output.certificate_map_name == "hugo-dev-cert-map" &&
      output.gateway_class_name == "gke-l7-global-external-managed"
    )
    error_message = "Expected edge outputs to export static IP, hashed certificate name, certificate map, and GatewayClass."
  }
}

run "AC1_site_domain_rename_changes_only_hostname_resources" {
  command = plan

  variables {
    site_domain = "hugo.example.org"
  }

  assert {
    condition = (
      output.certificate_name != run.AC1_external_dns_single_host_static_ip_lb_certificate_and_armor.certificate_name &&
      output.static_ip_name == "hugo-dev-edge-ip" &&
      google_certificate_manager_certificate.edge.managed[0].domains == tolist(["hugo.example.org"]) &&
      output.public_base_url == "https://hugo.example.org"
    )
    error_message = "Expected a site_domain rename to keep the static IP name and issue a new collision-free certificate for the new hostname."
  }
}

run "AC1_scope_change_produces_collision_free_certificate_name" {
  command = plan

  variables {
    manage_dns_zone   = true
    certificate_scope = "ALL_REGIONS"
  }

  assert {
    condition     = output.certificate_name != run.AC1_external_dns_single_host_static_ip_lb_certificate_and_armor.certificate_name
    error_message = "Expected certificate_scope change to generate a distinct certificate name so create_before_destroy avoids 409 AlreadyExists."
  }
}

run "AC1_host_overrides_split_hosts" {
  command = plan

  variables {
    host_overrides = {
      api  = "api.hugoai.smldev.net"
      otlp = "otlp.hugoai.smldev.net"
    }
  }

  assert {
    condition = (
      output.hosts["app"] == "hugoai.smldev.net" &&
      output.hosts["api"] == "api.hugoai.smldev.net" &&
      output.hosts["otlp"] == "otlp.hugoai.smldev.net" &&
      length(google_certificate_manager_certificate_map_entry.hosts) == 3 &&
      length(google_certificate_manager_certificate.edge.managed[0].domains) == 3 &&
      length(output.required_dns_records) == 3
    )
    error_message = "Expected host overrides to add dedicated hostnames to the certificate, map entries, and required DNS records."
  }
}

run "AC1_cloud_dns_mode_creates_zone_records_and_dns_authorizations" {
  command = apply

  variables {
    manage_dns_zone = true
  }

  assert {
    condition = (
      length(google_dns_managed_zone.env) == 1 &&
      google_dns_managed_zone.env[0].name == "hugo-dev-zone" &&
      google_dns_managed_zone.env[0].dns_name == "hugoai.smldev.net." &&
      google_dns_managed_zone.env[0].force_destroy == true &&
      google_dns_record_set.hosts["hugoai.smldev.net"].name == "hugoai.smldev.net." &&
      google_dns_record_set.hosts["hugoai.smldev.net"].type == "A" &&
      google_dns_record_set.hosts["hugoai.smldev.net"].rrdatas[0] == "34.111.222.10" &&
      length(google_certificate_manager_dns_authorization.hosts) == 1 &&
      can(regex("^hugo-dev-dns-auth-[0-9a-f]{8}$", google_certificate_manager_dns_authorization.hosts["hugoai.smldev.net"].name)) &&
      length(google_dns_record_set.cert_auth) == 1 &&
      length(google_certificate_manager_certificate.edge.managed[0].dns_authorizations) == 1 &&
      output.dns_mode == "cloud-dns"
    )
    error_message = "Expected manage_dns_zone = true to create the zone, the A record, and a DNS-authorized certificate."
  }
}

run "AC1_cloud_dns_mode_reuses_existing_zone_with_prod_protection" {
  command = plan

  variables {
    env                    = "prod"
    manage_dns_zone        = true
    create_dns_zone        = false
    existing_dns_zone_name = "corp-hugo-zone"
  }

  assert {
    condition     = length(google_dns_managed_zone.env) == 0 && output.dns_zone_name == "corp-hugo-zone"
    error_message = "Expected create_dns_zone = false to reuse existing_dns_zone_name without creating a new zone."
  }
}

run "AC1_cloud_armor_can_be_disabled" {
  command = plan

  variables {
    enable_cloud_armor = false
  }

  assert {
    condition     = length(google_compute_security_policy.edge) == 0 && output.security_policy_name == ""
    error_message = "Expected enable_cloud_armor = false to skip the Cloud Armor policy."
  }
}

run "AC2_invalid_site_domain_rejected" {
  command = plan

  variables {
    site_domain = "https://Hugo.example.com/"
  }

  expect_failures = [
    var.site_domain,
  ]
}

run "AC2_invalid_host_override_rejected" {
  command = plan

  variables {
    host_overrides = {
      web = "web.hugoai.smldev.net"
    }
  }

  expect_failures = [
    var.host_overrides,
  ]
}

run "AC2_missing_existing_zone_name_in_cloud_dns_mode_fails" {
  command = plan

  variables {
    manage_dns_zone        = true
    create_dns_zone        = false
    existing_dns_zone_name = ""
  }

  expect_failures = [
    data.google_dns_managed_zone.existing,
  ]
}

run "AC1_cloud_dns_mode_normalizes_trailing_dot_dns_zone_domain" {
  command = plan

  variables {
    manage_dns_zone = true
    dns_zone_domain = "smldev.net."
  }

  assert {
    condition     = length(google_dns_managed_zone.env) == 1 && google_dns_managed_zone.env[0].dns_name == "smldev.net."
    error_message = "Expected dns_zone_domain with trailing dot to normalize cleanly without double trailing dots."
  }
}

run "AC2_invalid_dns_zone_domain_rejected" {
  command = plan

  variables {
    manage_dns_zone = true
    dns_zone_domain = "smldev.net.."
  }

  expect_failures = [
    var.dns_zone_domain,
  ]
}

run "AC1_cloud_armor_adaptive_protection_opt_in" {
  command = plan

  variables {
    enable_adaptive_protection = true
  }

  assert {
    condition = (
      length(google_compute_security_policy.edge) == 1 &&
      length(google_compute_security_policy.edge[0].adaptive_protection_config) == 1 &&
      google_compute_security_policy.edge[0].adaptive_protection_config[0].layer_7_ddos_defense_config[0].enable == true
    )
    error_message = "Expected enable_adaptive_protection = true to enable layer_7_ddos_defense_config."
  }
}

run "AC1_opt_in_managed_static_ip_creates_global_address" {
  command = plan

  variables {
    manage_static_ip = true
  }

  assert {
    condition = (
      length(google_compute_global_address.edge) == 1 &&
      length(data.google_compute_global_address.existing) == 0 &&
      google_compute_global_address.edge[0].name == "hugo-dev-edge-ip" &&
      google_compute_global_address.edge[0].address_type == "EXTERNAL" &&
      google_compute_global_address.edge[0].ip_version == "IPV4" &&
      output.static_ip_managed == true
    )
    error_message = "Expected manage_static_ip = true to plan managed global external IPv4 address hugo-dev-edge-ip."
  }
}

run "AC1_expected_static_ip_pin_passes_when_matched" {
  command = apply

  variables {
    expected_static_ip_address = "34.111.222.10"
  }

  assert {
    condition     = output.edge_public_ip == "34.111.222.10"
    error_message = "Expected matching pinned static IP address to pass postcondition."
  }
}

run "AC2_expected_static_ip_drift_rejected" {
  command = plan

  variables {
    expected_static_ip_address = "34.160.60.200"
  }

  expect_failures = [
    data.google_compute_global_address.existing,
  ]
}

run "AC2_invalid_expected_static_ip_rejected" {
  command = plan

  variables {
    expected_static_ip_address = "not-an-ip"
  }

  expect_failures = [
    var.expected_static_ip_address,
  ]
}
run "AC3_second_plan_converges_with_zero_drift" {
  command = plan

  assert {
    condition     = output.static_ip_name == "hugo-dev-edge-ip" && google_certificate_manager_certificate_map.edge.name == "hugo-dev-cert-map"
    error_message = "Expected second plan to converge cleanly with zero drift."
  }
}

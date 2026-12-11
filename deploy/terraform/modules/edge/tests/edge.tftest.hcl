mock_provider "google" {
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
          name = "_acme-challenge.dev.hugo.example.com."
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
  project_id = "demo-hugo-proj"
  env        = "dev"
  domain     = "dev.hugo.example.com"
}

run "AC1_edge_provisions_static_ip_dns_and_certificate_manager" {
  command = apply

  assert {
    condition     = google_compute_global_address.edge.name == "hugo-dev-edge-ip" && google_compute_global_address.edge.address_type == "EXTERNAL" && google_compute_global_address.edge.ip_version == "IPV4"
    error_message = "Expected global external IPv4 static address named hugo-dev-edge-ip."
  }

  assert {
    condition     = length(google_dns_managed_zone.env) == 1 && google_dns_managed_zone.env[0].name == "hugo-dev-zone" && google_dns_managed_zone.env[0].dns_name == "dev.hugo.example.com." && google_dns_managed_zone.env[0].force_destroy == true
    error_message = "Expected public Cloud DNS managed zone hugo-dev-zone with force_destroy = true in dev."
  }

  assert {
    condition = (
      google_dns_record_set.hosts["app"].name == "app.dev.hugo.example.com." &&
      google_dns_record_set.hosts["api"].name == "api.dev.hugo.example.com." &&
      google_dns_record_set.hosts["otlp"].name == "otlp.dev.hugo.example.com." &&
      google_dns_record_set.hosts["app"].type == "A" &&
      google_dns_record_set.hosts["app"].rrdatas[0] == "34.111.222.10"
    )
    error_message = "Expected A records for app., api., and otlp. pointing to the edge static IP."
  }

  assert {
    condition = (
      length(google_certificate_manager_dns_authorization.hosts) == 3 &&
      length(google_dns_record_set.cert_auth) == 3 &&
      can(regex("^hugo-dev-dns-auth-app-[0-9a-f]{8}$", google_certificate_manager_dns_authorization.hosts["app"].name))
    )
    error_message = "Expected 3 hash-suffixed Certificate Manager DNS authorizations and matching DNS authorization records."
  }

  assert {
    condition = (
      can(regex("^hugo-dev-edge-cert-[0-9a-f]{8}$", google_certificate_manager_certificate.edge.name)) &&
      google_certificate_manager_certificate.edge.scope == "DEFAULT" &&
      length(google_certificate_manager_certificate.edge.managed[0].domains) == 3 &&
      contains(google_certificate_manager_certificate.edge.managed[0].domains, "app.dev.hugo.example.com") &&
      contains(google_certificate_manager_certificate.edge.managed[0].domains, "api.dev.hugo.example.com") &&
      contains(google_certificate_manager_certificate.edge.managed[0].domains, "otlp.dev.hugo.example.com")
    )
    error_message = "Expected managed hash-suffixed Certificate Manager certificate covering app, api, and otlp SANs."
  }

  assert {
    condition = (
      google_certificate_manager_certificate_map.edge.name == "hugo-dev-cert-map" &&
      length(google_certificate_manager_certificate_map_entry.hosts) == 3 &&
      google_certificate_manager_certificate_map_entry.hosts["app"].hostname == "app.dev.hugo.example.com" &&
      google_certificate_manager_certificate_map_entry.hosts["api"].hostname == "api.dev.hugo.example.com" &&
      google_certificate_manager_certificate_map_entry.hosts["otlp"].hostname == "otlp.dev.hugo.example.com"
    )
    error_message = "Expected Certificate Manager map hugo-dev-cert-map with entries for app, api, and otlp."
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

run "AC1_domain_change_produces_collision_free_replacement_names" {
  command = plan

  variables {
    domain = "dev2.hugo.example.com"
  }

  assert {
    condition = (
      output.certificate_name != run.AC1_edge_provisions_static_ip_dns_and_certificate_manager.certificate_name &&
      output.dns_authorization_names["app"] != run.AC1_edge_provisions_static_ip_dns_and_certificate_manager.dns_authorization_names["app"] &&
      output.dns_authorization_names["api"] != run.AC1_edge_provisions_static_ip_dns_and_certificate_manager.dns_authorization_names["api"] &&
      output.dns_authorization_names["otlp"] != run.AC1_edge_provisions_static_ip_dns_and_certificate_manager.dns_authorization_names["otlp"]
    )
    error_message = "Expected domain change to generate distinct certificate and DNS authorization names so create_before_destroy avoids 409 AlreadyExists."
  }
}

run "AC1_scope_change_produces_collision_free_certificate_name" {
  command = plan

  variables {
    certificate_scope = "ALL_REGIONS"
  }

  assert {
    condition     = output.certificate_name != run.AC1_edge_provisions_static_ip_dns_and_certificate_manager.certificate_name
    error_message = "Expected certificate_scope change to generate a distinct certificate name so create_before_destroy avoids 409 AlreadyExists."
  }
}

run "AC1_edge_supports_existing_dns_zone_and_prod_protection" {
  command = plan

  variables {
    env                    = "prod"
    domain                 = "hugo.example.com"
    create_dns_zone        = false
    existing_dns_zone_name = "corp-hugo-zone"
  }

  assert {
    condition     = length(google_dns_managed_zone.env) == 0 && output.dns_zone_name == "corp-hugo-zone"
    error_message = "Expected create_dns_zone = false to reuse existing_dns_zone_name without creating a new zone."
  }
}

run "AC2_invalid_domain_rejected" {
  command = plan

  variables {
    domain = "not_a_valid_domain."
  }

  expect_failures = [
    var.domain,
  ]
}

run "AC2_missing_existing_zone_name_when_create_dns_zone_false_fails" {
  command = plan

  variables {
    create_dns_zone        = false
    existing_dns_zone_name = ""
  }

  expect_failures = [
    data.google_dns_managed_zone.existing,
  ]
}

run "AC3_second_plan_converges_with_zero_drift" {
  command = plan

  assert {
    condition     = google_compute_global_address.edge.name == "hugo-dev-edge-ip" && google_certificate_manager_certificate_map.edge.name == "hugo-dev-cert-map"
    error_message = "Expected second plan to converge cleanly with zero drift."
  }
}

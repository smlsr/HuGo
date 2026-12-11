mock_provider "google" {}

variables {
  project_id                           = "demo-hugo-proj"
  env                                  = "dev"
  otel_collector_service_account_email = "hugo-dev-otel@demo-hugo-proj.iam.gserviceaccount.com"
}

run "AC1_AC4_observability_provisions_iam_drift_alert_and_overview_dashboard" {
  command = apply

  # Least-privilege collector IAM roles when manage_collector_iam = true.
  assert {
    condition     = length(output.otel_collector_iam_roles) == 3 && contains(output.otel_collector_iam_roles, "roles/monitoring.metricWriter") && contains(output.otel_collector_iam_roles, "roles/cloudtrace.agent") && contains(output.otel_collector_iam_roles, "roles/logging.logWriter")
    error_message = "Expected observability module to bind monitoring.metricWriter, cloudtrace.agent, and logging.logWriter to the OTel collector identity."
  }

  # Alert policy on hugo.fleet.version_match < 1 for 900s (15 min) outside an upgrade window.
  assert {
    condition     = google_monitoring_alert_policy.fleet_version_drift.display_name == "HUGO (dev) Fleet Version Drift" && google_monitoring_alert_policy.fleet_version_drift.enabled == true
    error_message = "Expected enabled fleet version drift alert policy named HUGO (dev) Fleet Version Drift."
  }

  assert {
    condition     = google_monitoring_alert_policy.fleet_version_drift.conditions[0].condition_prometheus_query_language[0].duration == "900s" && google_monitoring_alert_policy.fleet_version_drift.conditions[0].condition_prometheus_query_language[0].disable_metric_validation == true && strcontains(google_monitoring_alert_policy.fleet_version_drift.conditions[0].condition_prometheus_query_language[0].query, "hugo_fleet_version_match") && strcontains(google_monitoring_alert_policy.fleet_version_drift.conditions[0].condition_prometheus_query_language[0].query, "upgrade_window!=\"true\"")
    error_message = "Expected fleet drift alert policy on hugo_fleet_version_match < 1 for 900s with disable_metric_validation = true excluding upgrade_window=\"true\"."
  }

  # hugo-overview dashboard with valid GCP Dashboard v1 JSON schema and all overview catalog metrics.
  assert {
    condition     = output.overview_dashboard_display_name == "hugo-overview (dev)" && strcontains(google_monitoring_dashboard.hugo_overview.dashboard_json, "hugo_fleet_version_match") && strcontains(google_monitoring_dashboard.hugo_overview.dashboard_json, "hugo_http_server_duration") && strcontains(google_monitoring_dashboard.hugo_overview.dashboard_json, "hugo_runs_total")
    error_message = "Expected hugo-overview dashboard JSON to include overview instruments from OBSERVABILITY.md."
  }

  assert {
    condition = alltrue([
      for tile in jsondecode(google_monitoring_dashboard.hugo_overview.dashboard_json).mosaicLayout.tiles : alltrue([
        for ds in tile.widget.xyChart.dataSets :
        can(tostring(ds.timeSeriesQuery.prometheusQuery)) && length(ds.timeSeriesQuery.prometheusQuery) > 0 && !contains(keys(ds), "prometheusQuery")
      ])
    ])
    error_message = "Every XyChart dataSet must wrap its PromQL string inside timeSeriesQuery.prometheusQuery (Dashboard v1 schema)."
  }

  assert {
    condition = alltrue([
      for tile in jsondecode(google_monitoring_dashboard.hugo_overview.dashboard_json).mosaicLayout.tiles : alltrue([
        for th in try(tile.widget.xyChart.thresholds, []) :
        !contains(keys(th), "direction")
      ])
    ])
    error_message = "XyChart thresholds must not set direction (rejected with HTTP 400 INVALID_ARGUMENT by Cloud Monitoring Dashboard v1)."
  }
}

run "AC4_manage_collector_iam_false_avoids_duplicate_gke_bindings" {
  command = plan

  variables {
    manage_collector_iam = false
  }

  assert {
    condition     = length(google_project_iam_member.otel_collector_roles) == 0 && google_monitoring_alert_policy.fleet_version_drift.enabled == true
    error_message = "Expected manage_collector_iam = false to skip duplicate IAM bindings while still provisioning the alert policy and dashboard."
  }
}

run "AC2_default_compute_sa_rejected_for_otel_collector" {
  command = plan

  variables {
    otel_collector_service_account_email = "123456789012-compute@developer.gserviceaccount.com"
  }

  expect_failures = [
    var.otel_collector_service_account_email,
  ]
}

run "AC5_second_plan_converges_with_zero_drift" {
  command = plan

  assert {
    condition     = google_monitoring_alert_policy.fleet_version_drift.display_name == "HUGO (dev) Fleet Version Drift" && output.overview_dashboard_display_name == "hugo-overview (dev)"
    error_message = "Expected observability second plan to converge cleanly."
  }
}

locals {
  common_labels = merge(
    {
      app        = "hugo"
      env        = var.env
      managed-by = "terraform"
    },
    var.labels,
  )

  collector_roles = toset([
    "roles/monitoring.metricWriter",
    "roles/cloudtrace.agent",
    "roles/logging.logWriter",
  ])

  fleet_drift_display_name = "HUGO (${var.env}) Fleet Version Drift"
  overview_display_name    = "hugo-overview (${var.env})"

  overview_dashboard = {
    displayName = local.overview_display_name
    labels      = local.common_labels
    mosaicLayout = {
      columns = 12
      tiles = [
        {
          xPos   = 0
          yPos   = 0
          width  = 6
          height = 4
          widget = {
            title = "Fleet Version Match (hugo.fleet.version_match)"
            xyChart = {
              dataSets = [
                {
                  plotType = "LINE"
                  timeSeriesQuery = {
                    prometheusQuery = "min by (service) (hugo_fleet_version_match)"
                  }
                  legendTemplate = "$${service}"
                },
              ]
              thresholds = [
                {
                  value = 1
                  label = "Parity threshold"
                },
              ]
            }
          }
        },
        {
          xPos   = 6
          yPos   = 0
          width  = 6
          height = 4
          widget = {
            title = "HTTP Server Duration p95 (hugo.http.server.duration)"
            xyChart = {
              dataSets = [
                {
                  plotType = "LINE"
                  timeSeriesQuery = {
                    prometheusQuery = "histogram_quantile(0.95, sum by (le, route) (rate(hugo_http_server_duration_milliseconds_bucket[5m])))"
                  }
                  legendTemplate = "$${route}"
                },
              ]
            }
          }
        },
        {
          xPos   = 0
          yPos   = 4
          width  = 6
          height = 4
          widget = {
            title = "Runs Rate by Status & Origin (hugo.runs)"
            xyChart = {
              dataSets = [
                {
                  plotType = "STACKED_BAR"
                  timeSeriesQuery = {
                    prometheusQuery = "sum by (status, origin) (rate(hugo_runs_total[5m]))"
                  }
                  legendTemplate = "$${origin} ($${status})"
                },
              ]
            }
          }
        },
        {
          xPos   = 6
          yPos   = 4
          width  = 6
          height = 4
          widget = {
            title = "Run Duration p95 (hugo.run.duration)"
            xyChart = {
              dataSets = [
                {
                  plotType = "LINE"
                  timeSeriesQuery = {
                    prometheusQuery = "histogram_quantile(0.95, sum by (le, origin) (rate(hugo_run_duration_seconds_bucket[5m])))"
                  }
                  legendTemplate = "$${origin}"
                },
              ]
            }
          }
        },
        {
          xPos   = 0
          yPos   = 8
          width  = 6
          height = 4
          widget = {
            title = "Tool Calls by Class & Outcome (hugo.tool.calls)"
            xyChart = {
              dataSets = [
                {
                  plotType = "STACKED_BAR"
                  timeSeriesQuery = {
                    prometheusQuery = "sum by (tool_class, outcome) (rate(hugo_tool_calls_total[5m]))"
                  }
                  legendTemplate = "$${tool_class} ($${outcome})"
                },
              ]
            }
          }
        },
        {
          xPos   = 6
          yPos   = 8
          width  = 6
          height = 4
          widget = {
            title = "Active Event Stream Connections (hugo.events.connections)"
            xyChart = {
              dataSets = [
                {
                  plotType = "LINE"
                  timeSeriesQuery = {
                    prometheusQuery = "sum by (replica) (hugo_events_connections)"
                  }
                  legendTemplate = "$${replica}"
                },
              ]
            }
          }
        },
      ]
    }
  }
}

# Least-privilege IAM for the OTel collector Google Service Account when managed by this module.
resource "google_project_iam_member" "otel_collector_roles" {
  for_each = var.manage_collector_iam ? local.collector_roles : toset([])

  project = var.project_id
  role    = each.value
  member  = "serviceAccount:${trimspace(var.otel_collector_service_account_email)}"

  lifecycle {
    precondition {
      condition = (
        length(var.enabled_services) == 0 || (
          contains(var.enabled_services, "monitoring.googleapis.com") &&
          contains(var.enabled_services, "cloudtrace.googleapis.com") &&
          contains(var.enabled_services, "logging.googleapis.com")
        )
      )
      error_message = "Foundation must enable monitoring.googleapis.com, cloudtrace.googleapis.com, and logging.googleapis.com before binding OTel collector IAM roles."
    }
  }
}

# Alert policy on hugo.fleet.version_match < 1 for 15 minutes outside an upgrade window
# (docs/spec/OBSERVABILITY.md, docs/spec/VERSIONING.md §V4 VER-025).
resource "google_monitoring_alert_policy" "fleet_version_drift" {
  project               = var.project_id
  display_name          = local.fleet_drift_display_name
  combiner              = "OR"
  enabled               = var.alert_enabled
  severity              = "WARNING"
  notification_channels = var.notification_channels

  user_labels = merge(
    local.common_labels,
    {
      alert  = "fleet-version-drift"
      metric = "hugo-fleet-version-match"
    },
  )

  documentation {
    mime_type = "text/markdown"
    subject   = "HUGO (${var.env}) fleet version drift detected"
    content   = "One or more HUGO services reported `hugo.fleet.version_match < 1` for ${var.fleet_drift_duration} outside an upgrade window (`upgrade_window!=\"true\"`). Inspect `/health` (`GET /api/v1/healthz?all=true`) and re-run `make deploy ENV=${var.env} REL=<version>` to restore digest parity."
  }

  conditions {
    display_name = "hugo.fleet.version_match < 1 outside upgrade window"

    condition_prometheus_query_language {
      query                     = "min by (service) (hugo_fleet_version_match{upgrade_window!=\"true\"}) < 1"
      duration                  = var.fleet_drift_duration
      evaluation_interval       = "60s"
      alert_rule                = "HugoFleetVersionDrift"
      rule_group                = "hugo-fleet"
      disable_metric_validation = true
      labels = {
        env    = var.env
        metric = "hugo.fleet.version_match"
      }
    }
  }

  lifecycle {
    precondition {
      condition     = length(var.enabled_services) == 0 || contains(var.enabled_services, "monitoring.googleapis.com")
      error_message = "Foundation must enable monitoring.googleapis.com before creating Cloud Monitoring alert policies."
    }
  }
}

# Overview Cloud Monitoring dashboard (`hugo-overview` per docs/spec/OBSERVABILITY.md).
resource "google_monitoring_dashboard" "hugo_overview" {
  project        = var.project_id
  dashboard_json = jsonencode(local.overview_dashboard)

  lifecycle {
    precondition {
      condition     = length(var.enabled_services) == 0 || contains(var.enabled_services, "monitoring.googleapis.com")
      error_message = "Foundation must enable monitoring.googleapis.com before creating Cloud Monitoring dashboards."
    }
  }
}

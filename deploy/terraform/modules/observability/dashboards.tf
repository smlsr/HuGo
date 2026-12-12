# Cloud Monitoring dashboards built from the docs/spec/OBSERVABILITY.md
# instrument catalog (OBS-DASH).
#
# Note: `google_monitoring_dashboard.hugo_overview` is defined in `main.tf`
# (INF-TF-OTEL, D-025) and kept there for backwards compatibility with
# `tests/infra/tf_otel_test.sh`. This file completes the 3-dashboard
# catalog set (`hugo-overview`, `hugo-tunnel`, `hugo-inference`).

locals {
  tunnel_display_name    = "hugo-tunnel (${var.env})"
  inference_display_name = "hugo-inference (${var.env})"

  tunnel_dashboard = {
    displayName = local.tunnel_display_name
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
            title = "Active Tunnel Sessions (hugo.tunnel.sessions)"
            xyChart = {
              dataSets = [
                {
                  plotType = "LINE"
                  timeSeriesQuery = {
                    prometheusQuery = "sum by (replica) (hugo_tunnel_sessions)"
                  }
                  legendTemplate = "$${replica}"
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
            title = "Tunnel Reconnects by Reason (hugo.tunnel.reconnects)"
            xyChart = {
              dataSets = [
                {
                  plotType = "STACKED_BAR"
                  timeSeriesQuery = {
                    prometheusQuery = "sum by (reason) (rate(hugo_tunnel_reconnects_total[5m]))"
                  }
                  legendTemplate = "$${reason}"
                },
              ]
            }
          }
        },
        {
          xPos   = 0
          yPos   = 4
          width  = 12
          height = 4
          widget = {
            title = "Tunnel Forward Latency p95 (hugo.tunnel.forward.latency)"
            xyChart = {
              dataSets = [
                {
                  plotType = "LINE"
                  timeSeriesQuery = {
                    prometheusQuery = "histogram_quantile(0.95, sum by (le, op_class) (rate(hugo_tunnel_forward_latency_milliseconds_bucket[5m])))"
                  }
                  legendTemplate = "$${op_class}"
                },
              ]
            }
          }
        },
      ]
    }
  }

  inference_dashboard = {
    displayName = local.inference_display_name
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
            title = "Inference Tokens Rate by Model & Direction (hugo.inference.tokens)"
            xyChart = {
              dataSets = [
                {
                  plotType = "STACKED_BAR"
                  timeSeriesQuery = {
                    prometheusQuery = "sum by (model, direction) (rate(hugo_inference_tokens_total[5m]))"
                  }
                  legendTemplate = "$${model} ($${direction})"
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
            title = "Inference Cost (micro-USD/s) by Model (hugo.inference.cost_micros)"
            xyChart = {
              dataSets = [
                {
                  plotType = "STACKED_BAR"
                  timeSeriesQuery = {
                    prometheusQuery = "sum by (model) (rate(hugo_inference_cost_micros_total[5m]))"
                  }
                  legendTemplate = "$${model}"
                },
              ]
            }
          }
        },
      ]
    }
  }
}

# Tunnel Cloud Monitoring dashboard (`hugo-tunnel` per docs/spec/OBSERVABILITY.md).
resource "google_monitoring_dashboard" "hugo_tunnel" {
  project        = var.project_id
  dashboard_json = jsonencode(local.tunnel_dashboard)

  lifecycle {
    precondition {
      condition     = length(var.enabled_services) == 0 || contains(var.enabled_services, "monitoring.googleapis.com")
      error_message = "Foundation must enable monitoring.googleapis.com before creating Cloud Monitoring dashboards."
    }
  }
}

# Inference Cloud Monitoring dashboard (`hugo-inference` per docs/spec/OBSERVABILITY.md).
resource "google_monitoring_dashboard" "hugo_inference" {
  project        = var.project_id
  dashboard_json = jsonencode(local.inference_dashboard)

  lifecycle {
    precondition {
      condition     = length(var.enabled_services) == 0 || contains(var.enabled_services, "monitoring.googleapis.com")
      error_message = "Foundation must enable monitoring.googleapis.com before creating Cloud Monitoring dashboards."
    }
  }
}

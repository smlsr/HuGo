locals {
  name_prefix            = "hugo-${var.env}"
  cluster_name           = "${local.name_prefix}-gke"
  workload_identity_pool = "${var.project_id}.svc.id.goog"

  namespaces = [
    "hugo",
    "hugo-system",
  ]

  common_labels = merge(
    {
      managed-by = "terraform"
      system     = "hugo"
      env        = var.env
    },
    var.labels,
  )

  custom_node_service_account    = var.node_service_account == null ? "" : trimspace(var.node_service_account)
  create_node_service_account    = local.custom_node_service_account == ""
  effective_node_service_account = local.create_node_service_account ? google_service_account.gke_nodes[0].email : local.custom_node_service_account
}

# Dedicated least-privilege GKE node service account so Autopilot nodes never fall back
# to the Compute Engine default service account (INF-TF-GKE AC-2). Skipped when caller supplies
# a custom node_service_account.
resource "google_service_account" "gke_nodes" {
  count = local.create_node_service_account ? 1 : 0

  project      = var.project_id
  account_id   = "${local.name_prefix}-gke-nodes"
  display_name = "HUGO ${var.env} GKE Autopilot nodes"
  description  = "Least-privilege node service account for ${local.cluster_name}"
}

resource "google_project_iam_member" "gke_nodes_default_node_role" {
  project = var.project_id
  role    = "roles/container.defaultNodeServiceAccount"
  member  = "serviceAccount:${local.effective_node_service_account}"
}

resource "google_artifact_registry_repository_iam_member" "gke_nodes_registry_reader" {
  count = var.grant_artifact_registry_reader != null ? (var.grant_artifact_registry_reader ? 1 : 0) : (var.artifact_registry_repository_id != null ? 1 : 0)

  project    = var.project_id
  location   = var.region
  repository = var.artifact_registry_repository_id
  role       = "roles/artifactregistry.reader"
  member     = "serviceAccount:${local.effective_node_service_account}"
}

# Regional GKE Autopilot cluster on the private VPC/subnet with REGULAR release channel,
# Gateway API (CHANNEL_STANDARD), and Workload Identity enabled.
resource "google_container_cluster" "main" {
  name     = local.cluster_name
  project  = var.project_id
  location = var.region

  enable_autopilot    = true
  deletion_protection = var.deletion_protection
  resource_labels     = local.common_labels

  network    = var.vpc_id
  subnetwork = var.subnet_id

  ip_allocation_policy {
    cluster_secondary_range_name  = var.pods_secondary_range_name
    services_secondary_range_name = var.services_secondary_range_name
  }

  private_cluster_config {
    enable_private_nodes    = true
    enable_private_endpoint = var.enable_private_endpoint
    master_ipv4_cidr_block  = var.master_ipv4_cidr_block
  }

  dynamic "master_authorized_networks_config" {
    for_each = length(var.master_authorized_networks) > 0 ? [1] : []
    content {
      dynamic "cidr_blocks" {
        for_each = var.master_authorized_networks
        content {
          cidr_block   = cidr_blocks.value.cidr_block
          display_name = cidr_blocks.value.display_name
        }
      }
    }
  }

  release_channel {
    channel = "REGULAR"
  }

  gateway_api_config {
    channel = "CHANNEL_STANDARD"
  }

  workload_identity_config {
    workload_pool = local.workload_identity_pool
  }

  cluster_autoscaling {
    auto_provisioning_defaults {
      service_account = local.effective_node_service_account
    }
  }

  lifecycle {
    precondition {
      condition = (
        length(var.enabled_services) == 0 ||
        contains(var.enabled_services, "container.googleapis.com")
      )
      error_message = "container.googleapis.com must be enabled by the foundation module before creating the GKE cluster."
    }

    precondition {
      condition = (
        lower(local.effective_node_service_account) != "default" &&
        !can(regex("(?i)compute@developer\\.gserviceaccount\\.com$", local.effective_node_service_account))
      )
      error_message = "GKE nodes must not use the default Compute Engine service account (INF-TF-GKE AC-2)."
    }
  }

  depends_on = [
    google_project_iam_member.gke_nodes_default_node_role,
  ]
}

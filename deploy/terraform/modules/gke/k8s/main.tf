locals {
  common_labels = merge(
    {
      managed-by                  = "terraform"
      system                      = "hugo"
      env                         = var.env
      "app.kubernetes.io/part-of" = "hugo"
    },
    var.labels,
  )
}

# Records a true resource-level state dependency on google_container_cluster.main
# (Terraform does not track provider block references in resource state dependencies)
# so destroy waits for K8s teardown before deleting the cluster and cluster ForceNew
# replacement plans recreation of namespaces and ServiceAccounts on the new cluster.
resource "terraform_data" "cluster" {
  input = var.cluster_id
}

resource "kubernetes_namespace_v1" "namespaces" {
  for_each = toset(var.namespaces)

  metadata {
    name   = each.value
    labels = local.common_labels
  }

  depends_on = [terraform_data.cluster]

  lifecycle {
    replace_triggered_by = [terraform_data.cluster]
  }
}

resource "kubernetes_service_account_v1" "workloads" {
  for_each = var.workload_identities

  metadata {
    name      = each.value.ksa_name
    namespace = kubernetes_namespace_v1.namespaces[each.value.namespace].metadata[0].name
    labels = merge(
      local.common_labels,
      {
        "app.kubernetes.io/component" = each.key
      },
    )
    annotations = {
      "iam.gke.io/gcp-service-account" = trimspace(each.value.gsa_email)
    }
  }

  automount_service_account_token = true

  lifecycle {
    replace_triggered_by = [terraform_data.cluster]

    precondition {
      condition = (
        lower(trimspace(each.value.gsa_email)) != "default" &&
        !can(regex("(?i)compute@developer\\.gserviceaccount\\.com$", trimspace(each.value.gsa_email)))
      )
      error_message = "Kubernetes ServiceAccount ${each.value.namespace}/${each.value.ksa_name} must not annotate the default Compute Engine service account (INF-TF-GKE AC-2)."
    }
  }
}

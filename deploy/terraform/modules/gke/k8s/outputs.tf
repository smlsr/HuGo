output "namespaces" {
  description = "Sorted list of Kubernetes namespaces provisioned on the GKE cluster."
  value       = sort([for ns in kubernetes_namespace_v1.namespaces : ns.metadata[0].name])
}

output "service_accounts" {
  description = "Map of deployment key to provisioned Kubernetes ServiceAccount name, namespace, and annotated GSA email."
  value = {
    for k, sa in kubernetes_service_account_v1.workloads : k => {
      name      = sa.metadata[0].name
      namespace = sa.metadata[0].namespace
      gsa_email = sa.metadata[0].annotations["iam.gke.io/gcp-service-account"]
    }
  }
}

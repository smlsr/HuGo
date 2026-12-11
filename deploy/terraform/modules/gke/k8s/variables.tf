variable "cluster_id" {
  description = "Resource ID of the GKE Autopilot cluster from module.gke; anchors Kubernetes resource state dependencies and triggers replacement if the cluster is recreated."
  type        = string

  validation {
    condition     = length(trimspace(var.cluster_id)) > 0
    error_message = "cluster_id must be a non-empty GKE cluster resource ID."
  }
}

variable "env" {
  description = "Deployment environment name used for standard Kubernetes labels."
  type        = string

  validation {
    condition     = can(regex("^[a-z][a-z0-9-]{0,14}$", var.env))
    error_message = "env must start with a lowercase letter and contain at most 15 lowercase letters, digits, or hyphens."
  }
}

variable "namespaces" {
  description = "Kubernetes namespaces to create on the GKE cluster."
  type        = list(string)
  default     = ["hugo", "hugo-system"]

  validation {
    condition     = contains(var.namespaces, "hugo") && contains(var.namespaces, "hugo-system")
    error_message = "namespaces must include both hugo and hugo-system."
  }
}

variable "workload_identities" {
  description = "Map of workload key (api, hub, scheduler, worker, bifrost, otel) to GSA email, KSA name, and namespace."
  type = map(object({
    gsa_email = string
    ksa_name  = string
    namespace = string
  }))

  validation {
    condition = alltrue([
      for _, wi in var.workload_identities :
      lower(trimspace(wi.gsa_email)) != "default" &&
      !can(regex("(?i)compute@developer\\.gserviceaccount\\.com$", trimspace(wi.gsa_email))) &&
      can(regex("^[a-z0-9._-]+@[a-z0-9-]+\\.iam\\.gserviceaccount\\.com$", lower(trimspace(wi.gsa_email))))
    ])
    error_message = "Every Kubernetes ServiceAccount must bind to a dedicated IAM GSA and never the default Compute Engine service account (INF-TF-GKE AC-2)."
  }
}

variable "labels" {
  description = "Additional labels merged onto Kubernetes namespaces and ServiceAccounts."
  type        = map(string)
  default     = {}
}

mock_provider "kubernetes" {}

variables {
  cluster_id = "projects/demo-hugo-proj/locations/us-central1/clusters/hugo-dev-gke"
  env        = "dev"
  workload_identities = {
    api = {
      gsa_email = "hugo-dev-api@demo-hugo-proj.iam.gserviceaccount.com"
      ksa_name  = "hugo-cloud-api"
      namespace = "hugo"
    }
    hub = {
      gsa_email = "hugo-dev-hub@demo-hugo-proj.iam.gserviceaccount.com"
      ksa_name  = "hugo-cloud-hub"
      namespace = "hugo"
    }
    scheduler = {
      gsa_email = "hugo-dev-scheduler@demo-hugo-proj.iam.gserviceaccount.com"
      ksa_name  = "hugo-cloud-scheduler"
      namespace = "hugo"
    }
    worker = {
      gsa_email = "hugo-dev-worker@demo-hugo-proj.iam.gserviceaccount.com"
      ksa_name  = "hugo-cloud-worker"
      namespace = "hugo"
    }
    bifrost = {
      gsa_email = "hugo-dev-bifrost@demo-hugo-proj.iam.gserviceaccount.com"
      ksa_name  = "hugo-bifrost"
      namespace = "hugo"
    }
    otel = {
      gsa_email = "hugo-dev-otel@demo-hugo-proj.iam.gserviceaccount.com"
      ksa_name  = "hugo-otel-collector"
      namespace = "hugo-system"
    }
  }
}

run "AC1_creates_hugo_and_hugo_system_namespaces_and_annotated_ksas" {
  command = apply

  assert {
    condition     = terraform_data.cluster.output == "projects/demo-hugo-proj/locations/us-central1/clusters/hugo-dev-gke"
    error_message = "Expected terraform_data.cluster to anchor Kubernetes state dependency on the GKE cluster_id."
  }

  assert {
    condition     = length(output.namespaces) == 2 && contains(output.namespaces, "hugo") && contains(output.namespaces, "hugo-system")
    error_message = "Expected namespaces hugo and hugo-system to be provisioned."
  }

  assert {
    condition = (
      length(output.service_accounts) == 6 &&
      output.service_accounts["api"].namespace == "hugo" &&
      output.service_accounts["api"].gsa_email == "hugo-dev-api@demo-hugo-proj.iam.gserviceaccount.com" &&
      output.service_accounts["otel"].namespace == "hugo-system" &&
      output.service_accounts["otel"].gsa_email == "hugo-dev-otel@demo-hugo-proj.iam.gserviceaccount.com"
    )
    error_message = "Expected all 6 Kubernetes ServiceAccounts annotated with dedicated GSAs."
  }
}

run "AC1_cluster_replacement_triggers_k8s_resource_recreation" {
  command = apply

  variables {
    cluster_id = "projects/demo-hugo-proj/locations/us-central1/clusters/hugo-dev-gke-recreated"
  }

  assert {
    condition     = terraform_data.cluster.output == "projects/demo-hugo-proj/locations/us-central1/clusters/hugo-dev-gke-recreated"
    error_message = "Expected terraform_data.cluster to reflect replacement cluster_id and trigger K8s resource recreation."
  }

  assert {
    condition     = length(output.namespaces) == 2 && length(output.service_accounts) == 6
    error_message = "Expected namespaces and ServiceAccounts to recreate cleanly on replacement cluster."
  }
}

run "AC2_rejects_default_compute_sa_in_ksa_annotation" {
  command = plan

  variables {
    workload_identities = {
      api = {
        gsa_email = "123456789012-compute@developer.gserviceaccount.com"
        ksa_name  = "hugo-cloud-api"
        namespace = "hugo"
      }
    }
  }

  expect_failures = [
    var.workload_identities,
  ]
}

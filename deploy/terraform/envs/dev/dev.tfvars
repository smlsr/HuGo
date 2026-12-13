# Permanent dev environment configuration for GCP project hugo-517401 (CR-020).
#
# The global external static IPv4 address `hugo-dev-edge-ip` (`34.160.60.200`) is owned outside
# Terraform (reserved idempotently by `scripts/cloud/provision-edge-ip.sh` / `make cloud-ip` /
# `.github/workflows/edge-ip.yml`) and read by Terraform via `data.google_compute_global_address.existing`
# (`edge_manage_static_ip = false`). Deploys, `make cloud-down`, `terraform destroy`, and cluster
# re-creates can never delete or reprovision `34.160.60.200`, keeping the `hugoai.smldev.net` DNS A
# record permanent.
#
# Remote state lives in versioned GCS bucket `gs://hugo-517401-hugo-tfstate` (prefix `hugo/dev`),
# configured via `make cloud-init PROJECT=hugo-517401 ENV=dev` (`backend.hcl`).
project_id              = "hugo-517401"
region                  = "us-central1"
site_domain             = "hugoai.smldev.net"
edge_manage_static_ip   = false
edge_expected_static_ip = "34.160.60.200"

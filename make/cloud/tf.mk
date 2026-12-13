.PHONY: tf-init tf-plan tf-apply kube

tf-init: ## Initialize Terraform for ENV impersonating hugo-installer
	@set -euo pipefail; \
	env_name="$${ENV:-}"; \
	explicit_project="$${PROJECT:-}"; \
	region="$${REGION:-}"; \
	tf_envs_dir="$${TF_ENVS_DIR:-deploy/terraform/envs}"; \
	tf_bin="$${TF_BIN:-terraform}"; \
	tf_backend="$${TF_BACKEND:-true}"; \
	if [ -z "$${env_name}" ]; then \
		echo "usage: make tf-init ENV=<env> [PROJECT=<gcp-project-id>] [REGION=<region>]" >&2; \
		exit 2; \
	fi; \
	if [[ ! "$${env_name}" =~ ^[a-z0-9-]+$$ ]]; then \
		echo "error: invalid ENV '$${env_name}'" >&2; \
		exit 2; \
	fi; \
	if [ -n "$${region}" ] && [[ ! "$${region}" =~ ^[a-z0-9-]+$$ ]]; then \
		echo "error: invalid REGION '$${region}'" >&2; \
		exit 2; \
	fi; \
	if [ "$${tf_backend}" != "true" ] && [ "$${tf_backend}" != "false" ]; then \
		echo "error: invalid TF_BACKEND '$${tf_backend}' (expected true or false)" >&2; \
		exit 2; \
	fi; \
	env_dir="$${tf_envs_dir}/$${env_name}"; \
	if [ ! -d "$${env_dir}" ]; then \
		echo "error: terraform env directory not found: $${env_dir}" >&2; \
		exit 2; \
	fi; \
	rm -f "$${env_dir}/zz_adopt_cloudbuild_import.tf" "$${env_dir}/zz_adopt_data_secrets_import.tf"; \
	if ! command -v "$${tf_bin}" >/dev/null 2>&1; then \
		echo "error: $${tf_bin} not found on PATH; install Terraform >= 1.7.0 and retry" >&2; \
		exit 1; \
	fi; \
	if [ "$${tf_backend}" = "false" ]; then \
		"$${tf_bin}" -chdir="$${env_dir}" init -input=false -backend=false; \
		exit 0; \
	fi; \
	backend_file="$${env_dir}/backend.hcl"; \
	project="$${explicit_project}"; \
	impersonate_sa=""; \
	expected_bucket=""; \
	expected_prefix="hugo/$${env_name}"; \
	if [ -n "$${project}" ]; then \
		if [[ ! "$${project}" =~ ^[a-z][a-z0-9-]{4,28}[a-z0-9]$$ ]]; then \
			echo "error: invalid PROJECT '$${project}' (must match ^[a-z][a-z0-9-]{4,28}[a-z0-9]$$)" >&2; \
			exit 2; \
		fi; \
		impersonate_sa="hugo-installer@$${project}.iam.gserviceaccount.com"; \
		expected_bucket="$${project}-hugo-tfstate"; \
	elif [ -r "$${backend_file}" ]; then \
		while IFS= read -r line || [ -n "$${line}" ]; do \
			line="$${line%$$'\r'}"; \
			if [[ "$${line}" =~ ^[[:space:]]*impersonate_service_account[[:space:]]*=[[:space:]]*\"([^\"]+)\"[[:space:]]*$$ ]]; then \
				impersonate_sa="$${BASH_REMATCH[1]}"; \
			elif [[ "$${line}" =~ ^[[:space:]]*bucket[[:space:]]*=[[:space:]]*\"([^\"]+)\"[[:space:]]*$$ ]]; then \
				expected_bucket="$${BASH_REMATCH[1]}"; \
				if [ -z "$${project}" ] && [[ "$${expected_bucket}" =~ ^([a-z][a-z0-9-]{4,28}[a-z0-9])-hugo-tfstate$$ ]]; then \
					project="$${BASH_REMATCH[1]}"; \
				fi; \
			elif [[ "$${line}" =~ ^[[:space:]]*prefix[[:space:]]*=[[:space:]]*\"([^\"]+)\"[[:space:]]*$$ ]]; then \
				expected_prefix="$${BASH_REMATCH[1]}"; \
			fi; \
		done < "$${backend_file}"; \
		if [ -z "$${project}" ] && [[ "$${impersonate_sa}" =~ ^hugo-installer@([a-z][a-z0-9-]{4,28}[a-z0-9])\.iam\.gserviceaccount\.com$$ ]]; then \
			project="$${BASH_REMATCH[1]}"; \
		fi; \
		if [ -z "$${impersonate_sa}" ] && [ -n "$${project}" ]; then \
			impersonate_sa="hugo-installer@$${project}.iam.gserviceaccount.com"; \
		fi; \
		if [ -z "$${expected_bucket}" ] && [ -n "$${project}" ]; then \
			expected_bucket="$${project}-hugo-tfstate"; \
		fi; \
	fi; \
	if [ -z "$${project}" ]; then \
		echo "error: could not determine GCP project for ENV=$${env_name}; run 'make cloud-init PROJECT=<gcp-project-id> ENV=$${env_name}' or pass PROJECT=<gcp-project-id>" >&2; \
		exit 2; \
	fi; \
	if [[ ! "$${impersonate_sa}" =~ ^hugo-installer@[a-z][a-z0-9-]{4,28}[a-z0-9]\.iam\.gserviceaccount\.com$$ ]]; then \
		echo "error: invalid installer service account '$${impersonate_sa}' (expected hugo-installer@<project>.iam.gserviceaccount.com)" >&2; \
		exit 2; \
	fi; \
	expected_sa="hugo-installer@$${project}.iam.gserviceaccount.com"; \
	if [ "$${impersonate_sa}" != "$${expected_sa}" ]; then \
		echo "error: backend.hcl mismatch: impersonate_service_account '$${impersonate_sa}' does not match project '$${project}' (expected '$${expected_sa}')" >&2; \
		exit 2; \
	fi; \
	no_impersonate="$$(bash scripts/deploy/impersonation.sh --target-sa "$${impersonate_sa}" --gcloud-bin "$${GCLOUD_BIN:-gcloud}")"; \
	export TF_VAR_project_id="$${project}"; \
	if [ -n "$${region}" ]; then \
		export TF_VAR_region="$${region}"; \
	fi; \
	init_args=(init -input=false -reconfigure); \
	if [ "$${no_impersonate}" = "1" ]; then \
		unset GOOGLE_IMPERSONATE_SERVICE_ACCOUNT CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT; \
		init_args+=( \
			"-backend-config=bucket=$${expected_bucket}" \
			"-backend-config=prefix=$${expected_prefix}" \
		); \
	else \
		export GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="$${impersonate_sa}"; \
		if [ -f "$${backend_file}" ] && [ -z "$${explicit_project}" ]; then \
			init_args+=(-backend-config=backend.hcl); \
		else \
			init_args+=( \
				"-backend-config=bucket=$${expected_bucket}" \
				"-backend-config=prefix=$${expected_prefix}" \
				"-backend-config=impersonate_service_account=$${impersonate_sa}" \
			); \
		fi; \
	fi; \
	"$${tf_bin}" -chdir="$${env_dir}" "$${init_args[@]}"

tf-plan: ## Run Terraform plan for ENV impersonating hugo-installer
	@set -euo pipefail; \
	env_name="$${ENV:-}"; \
	explicit_project="$${PROJECT:-}"; \
	region="$${REGION:-}"; \
	tf_envs_dir="$${TF_ENVS_DIR:-deploy/terraform/envs}"; \
	tf_bin="$${TF_BIN:-terraform}"; \
	tf_skip_init="$${TF_SKIP_INIT:-0}"; \
	tf_detailed_exitcode="$${TF_DETAILED_EXITCODE:-0}"; \
	tf_plan_out="$${TF_PLAN_OUT:-}"; \
	if [ -z "$${env_name}" ]; then \
		echo "usage: make tf-plan ENV=<env> [PROJECT=<gcp-project-id>] [REGION=<region>] [TF_PLAN_OUT=<file>] [TF_DETAILED_EXITCODE=0|1]" >&2; \
		exit 2; \
	fi; \
	if [[ ! "$${env_name}" =~ ^[a-z0-9-]+$$ ]]; then \
		echo "error: invalid ENV '$${env_name}'" >&2; \
		exit 2; \
	fi; \
	if [ -n "$${region}" ] && [[ ! "$${region}" =~ ^[a-z0-9-]+$$ ]]; then \
		echo "error: invalid REGION '$${region}'" >&2; \
		exit 2; \
	fi; \
	if [ "$${tf_skip_init}" != "0" ] && [ "$${tf_skip_init}" != "1" ]; then \
		echo "error: invalid TF_SKIP_INIT '$${tf_skip_init}' (expected 0 or 1)" >&2; \
		exit 2; \
	fi; \
	if [ "$${tf_detailed_exitcode}" != "0" ] && [ "$${tf_detailed_exitcode}" != "1" ]; then \
		echo "error: invalid TF_DETAILED_EXITCODE '$${tf_detailed_exitcode}' (expected 0 or 1)" >&2; \
		exit 2; \
	fi; \
	env_dir="$${tf_envs_dir}/$${env_name}"; \
	if [ ! -d "$${env_dir}" ]; then \
		echo "error: terraform env directory not found: $${env_dir}" >&2; \
		exit 2; \
	fi; \
	rm -f "$${env_dir}/zz_adopt_cloudbuild_import.tf" "$${env_dir}/zz_adopt_data_secrets_import.tf"; \
	trap 'rm -f "$${env_dir}/zz_adopt_cloudbuild_import.tf" "$${env_dir}/zz_adopt_data_secrets_import.tf"' EXIT; \
	if ! command -v "$${tf_bin}" >/dev/null 2>&1; then \
		echo "error: $${tf_bin} not found on PATH; install Terraform >= 1.7.0 and retry" >&2; \
		exit 1; \
	fi; \
	backend_file="$${env_dir}/backend.hcl"; \
	project="$${explicit_project}"; \
	impersonate_sa=""; \
	expected_bucket=""; \
	expected_prefix="hugo/$${env_name}"; \
	if [ -n "$${project}" ]; then \
		if [[ ! "$${project}" =~ ^[a-z][a-z0-9-]{4,28}[a-z0-9]$$ ]]; then \
			echo "error: invalid PROJECT '$${project}' (must match ^[a-z][a-z0-9-]{4,28}[a-z0-9]$$)" >&2; \
			exit 2; \
		fi; \
		impersonate_sa="hugo-installer@$${project}.iam.gserviceaccount.com"; \
		expected_bucket="$${project}-hugo-tfstate"; \
	elif [ -r "$${backend_file}" ]; then \
		while IFS= read -r line || [ -n "$${line}" ]; do \
			line="$${line%$$'\r'}"; \
			if [[ "$${line}" =~ ^[[:space:]]*impersonate_service_account[[:space:]]*=[[:space:]]*\"([^\"]+)\"[[:space:]]*$$ ]]; then \
				impersonate_sa="$${BASH_REMATCH[1]}"; \
			elif [[ "$${line}" =~ ^[[:space:]]*bucket[[:space:]]*=[[:space:]]*\"([^\"]+)\"[[:space:]]*$$ ]]; then \
				expected_bucket="$${BASH_REMATCH[1]}"; \
				if [ -z "$${project}" ] && [[ "$${expected_bucket}" =~ ^([a-z][a-z0-9-]{4,28}[a-z0-9])-hugo-tfstate$$ ]]; then \
					project="$${BASH_REMATCH[1]}"; \
				fi; \
			elif [[ "$${line}" =~ ^[[:space:]]*prefix[[:space:]]*=[[:space:]]*\"([^\"]+)\"[[:space:]]*$$ ]]; then \
				expected_prefix="$${BASH_REMATCH[1]}"; \
			fi; \
		done < "$${backend_file}"; \
		if [ -z "$${project}" ] && [[ "$${impersonate_sa}" =~ ^hugo-installer@([a-z][a-z0-9-]{4,28}[a-z0-9])\.iam\.gserviceaccount\.com$$ ]]; then \
			project="$${BASH_REMATCH[1]}"; \
		fi; \
		if [ -z "$${impersonate_sa}" ] && [ -n "$${project}" ]; then \
			impersonate_sa="hugo-installer@$${project}.iam.gserviceaccount.com"; \
		fi; \
		if [ -z "$${expected_bucket}" ] && [ -n "$${project}" ]; then \
			expected_bucket="$${project}-hugo-tfstate"; \
		fi; \
	fi; \
	if [ -z "$${project}" ]; then \
		echo "error: could not determine GCP project for ENV=$${env_name}; run 'make cloud-init PROJECT=<gcp-project-id> ENV=$${env_name}' or pass PROJECT=<gcp-project-id>" >&2; \
		exit 2; \
	fi; \
	if [[ ! "$${impersonate_sa}" =~ ^hugo-installer@[a-z][a-z0-9-]{4,28}[a-z0-9]\.iam\.gserviceaccount\.com$$ ]]; then \
		echo "error: invalid installer service account '$${impersonate_sa}' (expected hugo-installer@<project>.iam.gserviceaccount.com)" >&2; \
		exit 2; \
	fi; \
	expected_sa="hugo-installer@$${project}.iam.gserviceaccount.com"; \
	if [ "$${impersonate_sa}" != "$${expected_sa}" ]; then \
		echo "error: backend.hcl mismatch: impersonate_service_account '$${impersonate_sa}' does not match project '$${project}' (expected '$${expected_sa}')" >&2; \
		exit 2; \
	fi; \
	no_impersonate="$$(bash scripts/deploy/impersonation.sh --target-sa "$${impersonate_sa}" --gcloud-bin "$${GCLOUD_BIN:-gcloud}")"; \
	desired_backend_sa="$${impersonate_sa}"; \
	if [ "$${no_impersonate}" = "1" ]; then \
		unset GOOGLE_IMPERSONATE_SERVICE_ACCOUNT CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT; \
		desired_backend_sa=""; \
	else \
		export GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="$${impersonate_sa}"; \
	fi; \
	export TF_VAR_project_id="$${project}"; \
	if [ -n "$${region}" ]; then \
		export TF_VAR_region="$${region}"; \
	fi; \
	if [ "$${tf_skip_init}" != "1" ]; then \
		need_init=1; \
		state_meta="$${env_dir}/.terraform/terraform.tfstate"; \
		if [ -r "$${state_meta}" ] && command -v python3 >/dev/null 2>&1; then \
			if python3 -c 'import json, sys; d = json.load(open(sys.argv[1], encoding="utf-8")); b = d.get("backend") or {}; c = b.get("config") or {}; want_sa = sys.argv[4]; got_sa = str(c.get("impersonate_service_account") or ""); sys.exit(0 if (b.get("type") == "gcs" and c.get("bucket") == sys.argv[2] and c.get("prefix") == sys.argv[3] and got_sa == want_sa) else 1)' \
				"$${state_meta}" "$${expected_bucket}" "$${expected_prefix}" "$${desired_backend_sa}" >/dev/null 2>&1; then \
				need_init=0; \
			fi; \
		fi; \
		if [ "$${need_init}" = "1" ]; then \
			init_args=(init -input=false -reconfigure); \
			if [ "$${no_impersonate}" = "1" ]; then \
				init_args+=( \
					"-backend-config=bucket=$${expected_bucket}" \
					"-backend-config=prefix=$${expected_prefix}" \
				); \
			elif [ -f "$${backend_file}" ] && [ -z "$${explicit_project}" ]; then \
				init_args+=(-backend-config=backend.hcl); \
			else \
				init_args+=( \
					"-backend-config=bucket=$${expected_bucket}" \
					"-backend-config=prefix=$${expected_prefix}" \
					"-backend-config=impersonate_service_account=$${impersonate_sa}" \
				); \
			fi; \
			"$${tf_bin}" -chdir="$${env_dir}" "$${init_args[@]}"; \
		fi; \
	fi; \
	site_domain="$$(bash scripts/cloud/site_domain.sh --dir "$${env_dir}" --tf-bin "$${tf_bin}")"; \
	if [ -n "$${site_domain}" ]; then \
		export TF_VAR_site_domain="$${site_domain}"; \
		echo "tf: site_domain=$${site_domain}"; \
	fi; \
	if [ -f scripts/cloud/adopt-edge.sh ]; then \
		bash scripts/cloud/adopt-edge.sh --dir "$${env_dir}" --project "$${project}" --env "$${env_name}" --tf-bin "$${tf_bin}" --gcloud-bin "$${GCLOUD_BIN:-gcloud}"; \
	fi; \
	if [ -f scripts/cloud/adopt-cloudbuild.sh ]; then \
		bash scripts/cloud/adopt-cloudbuild.sh --dir "$${env_dir}" --project "$${project}" --tf-bin "$${tf_bin}" --gcloud-bin "$${GCLOUD_BIN:-gcloud}"; \
	fi; \
	if [ -f scripts/cloud/adopt-data-secrets.sh ]; then \
		bash scripts/cloud/adopt-data-secrets.sh --dir "$${env_dir}" --project "$${project}" --env "$${env_name}" --tf-bin "$${tf_bin}" --gcloud-bin "$${GCLOUD_BIN:-gcloud}"; \
	fi; \
	plan_args=(plan -input=false); \
	if [ "$${tf_detailed_exitcode}" = "1" ]; then \
		plan_args+=(-detailed-exitcode); \
	fi; \
	if [ -n "$${tf_plan_out}" ]; then \
		case "$${tf_plan_out}" in \
			/*) ;; \
			*) tf_plan_out="$$(pwd)/$${tf_plan_out}" ;; \
		esac; \
		plan_args+=("-out=$${tf_plan_out}"); \
	fi; \
	"$${tf_bin}" -chdir="$${env_dir}" "$${plan_args[@]}"; \
	rm -f "$${env_dir}/zz_adopt_cloudbuild_import.tf" "$${env_dir}/zz_adopt_data_secrets_import.tf"

tf-apply: ## Run Terraform apply for ENV impersonating hugo-installer
	@set -euo pipefail; \
	env_name="$${ENV:-}"; \
	explicit_project="$${PROJECT:-}"; \
	region="$${REGION:-}"; \
	tf_envs_dir="$${TF_ENVS_DIR:-deploy/terraform/envs}"; \
	tf_bin="$${TF_BIN:-terraform}"; \
	tf_skip_init="$${TF_SKIP_INIT:-0}"; \
	tf_auto_approve="$${TF_AUTO_APPROVE:-1}"; \
	tf_plan_file="$${TF_PLAN_FILE:-}"; \
	if [ -z "$${env_name}" ]; then \
		echo "usage: make tf-apply ENV=<env> [PROJECT=<gcp-project-id>] [REGION=<region>] [SITE_DOMAIN=<host>] [TF_AUTO_APPROVE=1|0] [TF_PLAN_FILE=<file>]" >&2; \
		exit 2; \
	fi; \
	if [[ ! "$${env_name}" =~ ^[a-z0-9-]+$$ ]]; then \
		echo "error: invalid ENV '$${env_name}'" >&2; \
		exit 2; \
	fi; \
	if [ -n "$${region}" ] && [[ ! "$${region}" =~ ^[a-z0-9-]+$$ ]]; then \
		echo "error: invalid REGION '$${region}'" >&2; \
		exit 2; \
	fi; \
	if [ "$${tf_skip_init}" != "0" ] && [ "$${tf_skip_init}" != "1" ]; then \
		echo "error: invalid TF_SKIP_INIT '$${tf_skip_init}' (expected 0 or 1)" >&2; \
		exit 2; \
	fi; \
	if [ "$${tf_auto_approve}" != "0" ] && [ "$${tf_auto_approve}" != "1" ]; then \
		echo "error: invalid TF_AUTO_APPROVE '$${tf_auto_approve}' (expected 0 or 1)" >&2; \
		exit 2; \
	fi; \
	env_dir="$${tf_envs_dir}/$${env_name}"; \
	if [ ! -d "$${env_dir}" ]; then \
		echo "error: terraform env directory not found: $${env_dir}" >&2; \
		exit 2; \
	fi; \
	rm -f "$${env_dir}/zz_adopt_cloudbuild_import.tf" "$${env_dir}/zz_adopt_data_secrets_import.tf"; \
	trap 'rm -f "$${env_dir}/zz_adopt_cloudbuild_import.tf" "$${env_dir}/zz_adopt_data_secrets_import.tf"' EXIT; \
	if ! command -v "$${tf_bin}" >/dev/null 2>&1; then \
		echo "error: $${tf_bin} not found on PATH; install Terraform >= 1.7.0 and retry" >&2; \
		exit 1; \
	fi; \
	backend_file="$${env_dir}/backend.hcl"; \
	project="$${explicit_project}"; \
	impersonate_sa=""; \
	expected_bucket=""; \
	expected_prefix="hugo/$${env_name}"; \
	if [ -n "$${project}" ]; then \
		if [[ ! "$${project}" =~ ^[a-z][a-z0-9-]{4,28}[a-z0-9]$$ ]]; then \
			echo "error: invalid PROJECT '$${project}' (must match ^[a-z][a-z0-9-]{4,28}[a-z0-9]$$)" >&2; \
			exit 2; \
		fi; \
		impersonate_sa="hugo-installer@$${project}.iam.gserviceaccount.com"; \
		expected_bucket="$${project}-hugo-tfstate"; \
	elif [ -r "$${backend_file}" ]; then \
		while IFS= read -r line || [ -n "$${line}" ]; do \
			line="$${line%$$'\r'}"; \
			if [[ "$${line}" =~ ^[[:space:]]*impersonate_service_account[[:space:]]*=[[:space:]]*\"([^\"]+)\"[[:space:]]*$$ ]]; then \
				impersonate_sa="$${BASH_REMATCH[1]}"; \
			elif [[ "$${line}" =~ ^[[:space:]]*bucket[[:space:]]*=[[:space:]]*\"([^\"]+)\"[[:space:]]*$$ ]]; then \
				expected_bucket="$${BASH_REMATCH[1]}"; \
				if [ -z "$${project}" ] && [[ "$${expected_bucket}" =~ ^([a-z][a-z0-9-]{4,28}[a-z0-9])-hugo-tfstate$$ ]]; then \
					project="$${BASH_REMATCH[1]}"; \
				fi; \
			elif [[ "$${line}" =~ ^[[:space:]]*prefix[[:space:]]*=[[:space:]]*\"([^\"]+)\"[[:space:]]*$$ ]]; then \
				expected_prefix="$${BASH_REMATCH[1]}"; \
			fi; \
		done < "$${backend_file}"; \
		if [ -z "$${project}" ] && [[ "$${impersonate_sa}" =~ ^hugo-installer@([a-z][a-z0-9-]{4,28}[a-z0-9])\.iam\.gserviceaccount\.com$$ ]]; then \
			project="$${BASH_REMATCH[1]}"; \
		fi; \
		if [ -z "$${impersonate_sa}" ] && [ -n "$${project}" ]; then \
			impersonate_sa="hugo-installer@$${project}.iam.gserviceaccount.com"; \
		fi; \
		if [ -z "$${expected_bucket}" ] && [ -n "$${project}" ]; then \
			expected_bucket="$${project}-hugo-tfstate"; \
		fi; \
	fi; \
	if [ -z "$${project}" ]; then \
		echo "error: could not determine GCP project for ENV=$${env_name}; run 'make cloud-init PROJECT=<gcp-project-id> ENV=$${env_name}' or pass PROJECT=<gcp-project-id>" >&2; \
		exit 2; \
	fi; \
	if [[ ! "$${impersonate_sa}" =~ ^hugo-installer@[a-z][a-z0-9-]{4,28}[a-z0-9]\.iam\.gserviceaccount\.com$$ ]]; then \
		echo "error: invalid installer service account '$${impersonate_sa}' (expected hugo-installer@<project>.iam.gserviceaccount.com)" >&2; \
		exit 2; \
	fi; \
	expected_sa="hugo-installer@$${project}.iam.gserviceaccount.com"; \
	if [ "$${impersonate_sa}" != "$${expected_sa}" ]; then \
		echo "error: backend.hcl mismatch: impersonate_service_account '$${impersonate_sa}' does not match project '$${project}' (expected '$${expected_sa}')" >&2; \
		exit 2; \
	fi; \
	no_impersonate="$$(bash scripts/deploy/impersonation.sh --target-sa "$${impersonate_sa}" --gcloud-bin "$${GCLOUD_BIN:-gcloud}")"; \
	desired_backend_sa="$${impersonate_sa}"; \
	if [ "$${no_impersonate}" = "1" ]; then \
		unset GOOGLE_IMPERSONATE_SERVICE_ACCOUNT CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT; \
		desired_backend_sa=""; \
	else \
		export GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="$${impersonate_sa}"; \
	fi; \
	export TF_VAR_project_id="$${project}"; \
	if [ -n "$${region}" ]; then \
		export TF_VAR_region="$${region}"; \
	fi; \
	if [ "$${tf_skip_init}" != "1" ]; then \
		need_init=1; \
		state_meta="$${env_dir}/.terraform/terraform.tfstate"; \
		if [ -r "$${state_meta}" ] && command -v python3 >/dev/null 2>&1; then \
			if python3 -c 'import json, sys; d = json.load(open(sys.argv[1], encoding="utf-8")); b = d.get("backend") or {}; c = b.get("config") or {}; want_sa = sys.argv[4]; got_sa = str(c.get("impersonate_service_account") or ""); sys.exit(0 if (b.get("type") == "gcs" and c.get("bucket") == sys.argv[2] and c.get("prefix") == sys.argv[3] and got_sa == want_sa) else 1)' \
				"$${state_meta}" "$${expected_bucket}" "$${expected_prefix}" "$${desired_backend_sa}" >/dev/null 2>&1; then \
				need_init=0; \
			fi; \
		fi; \
		if [ "$${need_init}" = "1" ]; then \
			init_args=(init -input=false -reconfigure); \
			if [ "$${no_impersonate}" = "1" ]; then \
				init_args+=( \
					"-backend-config=bucket=$${expected_bucket}" \
					"-backend-config=prefix=$${expected_prefix}" \
				); \
			elif [ -f "$${backend_file}" ] && [ -z "$${explicit_project}" ]; then \
				init_args+=(-backend-config=backend.hcl); \
			else \
				init_args+=( \
					"-backend-config=bucket=$${expected_bucket}" \
					"-backend-config=prefix=$${expected_prefix}" \
					"-backend-config=impersonate_service_account=$${impersonate_sa}" \
				); \
			fi; \
			"$${tf_bin}" -chdir="$${env_dir}" "$${init_args[@]}"; \
		fi; \
	fi; \
	if [ -z "$${tf_plan_file}" ]; then \
		site_domain="$$(bash scripts/cloud/site_domain.sh --dir "$${env_dir}" --tf-bin "$${tf_bin}")"; \
		if [ -n "$${site_domain}" ]; then \
			export TF_VAR_site_domain="$${site_domain}"; \
			echo "tf: site_domain=$${site_domain}"; \
		fi; \
		if [ -f scripts/cloud/adopt-edge.sh ]; then \
			bash scripts/cloud/adopt-edge.sh --dir "$${env_dir}" --project "$${project}" --env "$${env_name}" --ensure --tf-bin "$${tf_bin}" --gcloud-bin "$${GCLOUD_BIN:-gcloud}"; \
		fi; \
	fi; \
	if [ -z "$${tf_plan_file}" ] && [ -f scripts/cloud/adopt-cloudbuild.sh ]; then \
		bash scripts/cloud/adopt-cloudbuild.sh --dir "$${env_dir}" --project "$${project}" --tf-bin "$${tf_bin}" --gcloud-bin "$${GCLOUD_BIN:-gcloud}"; \
	fi; \
	if [ -z "$${tf_plan_file}" ] && [ -f scripts/cloud/adopt-data-secrets.sh ]; then \
		bash scripts/cloud/adopt-data-secrets.sh --dir "$${env_dir}" --project "$${project}" --env "$${env_name}" --tf-bin "$${tf_bin}" --gcloud-bin "$${GCLOUD_BIN:-gcloud}"; \
	fi; \
	apply_args=(apply -input=false); \
	if [ -n "$${tf_plan_file}" ]; then \
		case "$${tf_plan_file}" in \
			/*) ;; \
			*) tf_plan_file="$$(pwd)/$${tf_plan_file}" ;; \
		esac; \
		apply_args+=("$${tf_plan_file}"); \
	elif [ "$${tf_auto_approve}" = "1" ]; then \
		apply_args+=(-auto-approve); \
	fi; \
	"$${tf_bin}" -chdir="$${env_dir}" "$${apply_args[@]}"; \
	rm -f "$${env_dir}/zz_adopt_cloudbuild_import.tf" "$${env_dir}/zz_adopt_data_secrets_import.tf"

kube: ## Configure kubeconfig for ENV GKE cluster impersonating hugo-installer (zero static keys)
	@set -euo pipefail; \
	env_name="$${ENV:-}"; \
	explicit_project="$${PROJECT:-}"; \
	region="$${REGION:-us-central1}"; \
	tf_envs_dir="$${TF_ENVS_DIR:-deploy/terraform/envs}"; \
	gcloud_bin="$${GCLOUD_BIN:-gcloud}"; \
	kube_internal_ip="$${KUBE_INTERNAL_IP:-0}"; \
	if [ -z "$${env_name}" ]; then \
		echo "usage: make kube ENV=<env> [PROJECT=<gcp-project-id>] [REGION=<region>] [CLUSTER=<cluster-name>] [KUBE_INTERNAL_IP=0|1]" >&2; \
		exit 2; \
	fi; \
	if [[ ! "$${env_name}" =~ ^[a-z0-9-]+$$ ]]; then \
		echo "error: invalid ENV '$${env_name}'" >&2; \
		exit 2; \
	fi; \
	if [[ ! "$${region}" =~ ^[a-z0-9-]+$$ ]]; then \
		echo "error: invalid REGION '$${region}'" >&2; \
		exit 2; \
	fi; \
	cluster_name="$${CLUSTER:-hugo-$${env_name}-gke}"; \
	if [[ ! "$${cluster_name}" =~ ^[a-z][a-z0-9-]{0,39}$$ ]]; then \
		echo "error: invalid CLUSTER '$${cluster_name}'" >&2; \
		exit 2; \
	fi; \
	if [ "$${kube_internal_ip}" != "0" ] && [ "$${kube_internal_ip}" != "1" ]; then \
		echo "error: invalid KUBE_INTERNAL_IP '$${kube_internal_ip}' (expected 0 or 1)" >&2; \
		exit 2; \
	fi; \
	env_dir="$${tf_envs_dir}/$${env_name}"; \
	if [ ! -d "$${env_dir}" ]; then \
		echo "error: terraform env directory not found: $${env_dir}" >&2; \
		exit 2; \
	fi; \
	if ! command -v "$${gcloud_bin}" >/dev/null 2>&1; then \
		echo "error: $${gcloud_bin} not found on PATH; install Google Cloud SDK and gke-gcloud-auth-plugin and retry" >&2; \
		exit 1; \
	fi; \
	backend_file="$${env_dir}/backend.hcl"; \
	project="$${explicit_project}"; \
	impersonate_sa=""; \
	if [ -n "$${project}" ]; then \
		if [[ ! "$${project}" =~ ^[a-z][a-z0-9-]{4,28}[a-z0-9]$$ ]]; then \
			echo "error: invalid PROJECT '$${project}' (must match ^[a-z][a-z0-9-]{4,28}[a-z0-9]$$)" >&2; \
			exit 2; \
		fi; \
		impersonate_sa="hugo-installer@$${project}.iam.gserviceaccount.com"; \
	elif [ -r "$${backend_file}" ]; then \
		while IFS= read -r line || [ -n "$${line}" ]; do \
			line="$${line%$$'\r'}"; \
			if [[ "$${line}" =~ ^[[:space:]]*impersonate_service_account[[:space:]]*=[[:space:]]*\"([^\"]+)\"[[:space:]]*$$ ]]; then \
				impersonate_sa="$${BASH_REMATCH[1]}"; \
			elif [[ "$${line}" =~ ^[[:space:]]*bucket[[:space:]]*=[[:space:]]*\"([^\"]+)\"[[:space:]]*$$ ]]; then \
				bucket_val="$${BASH_REMATCH[1]}"; \
				if [ -z "$${project}" ] && [[ "$${bucket_val}" =~ ^([a-z][a-z0-9-]{4,28}[a-z0-9])-hugo-tfstate$$ ]]; then \
					project="$${BASH_REMATCH[1]}"; \
				fi; \
			fi; \
		done < "$${backend_file}"; \
		if [ -z "$${project}" ] && [[ "$${impersonate_sa}" =~ ^hugo-installer@([a-z][a-z0-9-]{4,28}[a-z0-9])\.iam\.gserviceaccount\.com$$ ]]; then \
			project="$${BASH_REMATCH[1]}"; \
		fi; \
		if [ -z "$${impersonate_sa}" ] && [ -n "$${project}" ]; then \
			impersonate_sa="hugo-installer@$${project}.iam.gserviceaccount.com"; \
		fi; \
	fi; \
	if [ -z "$${project}" ]; then \
		echo "error: could not determine GCP project for ENV=$${env_name}; run 'make cloud-init PROJECT=<gcp-project-id> ENV=$${env_name}' or pass PROJECT=<gcp-project-id>" >&2; \
		exit 2; \
	fi; \
	if [[ ! "$${impersonate_sa}" =~ ^hugo-installer@[a-z][a-z0-9-]{4,28}[a-z0-9]\.iam\.gserviceaccount\.com$$ ]]; then \
		echo "error: invalid installer service account '$${impersonate_sa}' (expected hugo-installer@<project>.iam.gserviceaccount.com)" >&2; \
		exit 2; \
	fi; \
	expected_sa="hugo-installer@$${project}.iam.gserviceaccount.com"; \
	if [ "$${impersonate_sa}" != "$${expected_sa}" ]; then \
		echo "error: backend.hcl mismatch: impersonate_service_account '$${impersonate_sa}' does not match project '$${project}' (expected '$${expected_sa}')" >&2; \
		exit 2; \
	fi; \
	no_impersonate="$$(bash scripts/deploy/impersonation.sh --target-sa "$${impersonate_sa}" --gcloud-bin "$${gcloud_bin}")"; \
	export USE_GKE_GCLOUD_AUTH_PLUGIN="True"; \
	gcloud_args=( \
		container clusters get-credentials "$${cluster_name}" \
		--project "$${project}" \
		--region "$${region}" \
	); \
	if [ "$${no_impersonate}" = "1" ]; then \
		unset GOOGLE_IMPERSONATE_SERVICE_ACCOUNT CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT; \
	else \
		export CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT="$${impersonate_sa}"; \
		gcloud_args+=("--impersonate-service-account=$${impersonate_sa}"); \
	fi; \
	if [ "$${kube_internal_ip}" = "1" ]; then \
		gcloud_args+=(--internal-ip); \
	fi; \
	"$${gcloud_bin}" "$${gcloud_args[@]}"; \
	if [ "$${no_impersonate}" = "1" ]; then \
		exit 0; \
	fi; \
	kubeconfig_raw="$${KUBECONFIG:-$${HOME}/.kube/config}"; \
	kubeconfig_path="$${kubeconfig_raw%%:*}"; \
	if [ -z "$${kubeconfig_path}" ]; then \
		kubeconfig_path="$${HOME}/.kube/config"; \
	fi; \
	if [ ! -r "$${kubeconfig_path}" ]; then \
		echo "error: expected kubeconfig at $${kubeconfig_path} after gcloud get-credentials" >&2; \
		exit 1; \
	fi; \
	if ! command -v python3 >/dev/null 2>&1; then \
		echo "error: python3 not found on PATH; cannot persist CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT into kubeconfig exec.env" >&2; \
		exit 1; \
	fi; \
	python3 -c 'import json, os, shutil, subprocess, sys, tempfile; kp, sa, k = sys.argv[1], sys.argv[2], "CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT"; exec("\n".join(["def upsert(doc):", "  cur = doc.get(\"current-context\")", "  if not cur: raise RuntimeError(\"missing current-context\")", "  uname = next(((c.get(\"context\") or {}).get(\"user\") for c in (doc.get(\"contexts\") or []) if c.get(\"name\") == cur), None)", "  if not uname: raise RuntimeError(\"context missing user\")", "  for u in (doc.get(\"users\") or []):", "    if u.get(\"name\") == uname:", "      ex = (u.setdefault(\"user\", {})).get(\"exec\")", "      if not isinstance(ex, dict): raise RuntimeError(\"user missing exec auth block\")", "      ev = ex.get(\"env\") if isinstance(ex.get(\"env\"), list) else []", "      for item in ev:", "        if isinstance(item, dict) and item.get(\"name\") == k: item[\"value\"] = sa; break", "      else: ev.append({\"name\": k, \"value\": sa})", "      ex[\"env\"] = ev; return doc", "  raise RuntimeError(\"user not found\")", "try:", "  import yaml", "  with open(kp, encoding=\"utf-8\") as fh: doc = yaml.safe_load(fh)", "  if not isinstance(doc, dict): raise RuntimeError(\"kubeconfig is not a mapping\")", "  out = yaml.safe_dump(upsert(doc), sort_keys=False)", "except ImportError:", "  kb = shutil.which(\"kubectl\")", "  if not kb: sys.exit(\"error: neither python3 PyYAML nor kubectl available to update kubeconfig exec.env\")", "  doc = json.loads(subprocess.check_output([kb, \"--kubeconfig\", kp, \"config\", \"view\", \"--raw\", \"-o\", \"json\"], text=True))", "  out = json.dumps(upsert(doc), indent=2) + \"\\n\"", "fd, tmp = tempfile.mkstemp(prefix=\".kubeconfig.\", dir=os.path.dirname(os.path.abspath(kp)))", "try:", "  os.chmod(tmp, 0o600)", "  with os.fdopen(fd, \"w\", encoding=\"utf-8\") as fh: fh.write(out)", "  os.replace(tmp, kp)", "except Exception:", "  if os.path.exists(tmp): os.unlink(tmp)", "  raise"]))' "$${kubeconfig_path}" "$${impersonate_sa}"

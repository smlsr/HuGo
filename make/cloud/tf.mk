.PHONY: tf-init tf-plan tf-apply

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
	export GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="$${impersonate_sa}"; \
	export TF_VAR_project_id="$${project}"; \
	if [ -n "$${region}" ]; then \
		export TF_VAR_region="$${region}"; \
	fi; \
	init_args=(init -input=false -reconfigure); \
	if [ -f "$${backend_file}" ] && [ -z "$${explicit_project}" ]; then \
		init_args+=(-backend-config=backend.hcl); \
	else \
		init_args+=( \
			"-backend-config=bucket=$${project}-hugo-tfstate" \
			"-backend-config=prefix=hugo/$${env_name}" \
			"-backend-config=impersonate_service_account=$${impersonate_sa}" \
		); \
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
	export GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="$${impersonate_sa}"; \
	export TF_VAR_project_id="$${project}"; \
	if [ -n "$${region}" ]; then \
		export TF_VAR_region="$${region}"; \
	fi; \
	if [ "$${tf_skip_init}" != "1" ]; then \
		need_init=1; \
		state_meta="$${env_dir}/.terraform/terraform.tfstate"; \
		if [ -r "$${state_meta}" ] && command -v python3 >/dev/null 2>&1; then \
			if python3 -c 'import json, sys; d = json.load(open(sys.argv[1], encoding="utf-8")); b = d.get("backend") or {}; c = b.get("config") or {}; sys.exit(0 if (b.get("type") == "gcs" and c.get("bucket") == sys.argv[2] and c.get("prefix") == sys.argv[3] and c.get("impersonate_service_account") == sys.argv[4]) else 1)' \
				"$${state_meta}" "$${expected_bucket}" "$${expected_prefix}" "$${impersonate_sa}" >/dev/null 2>&1; then \
				need_init=0; \
			fi; \
		fi; \
		if [ "$${need_init}" = "1" ]; then \
			init_args=(init -input=false -reconfigure); \
			if [ -f "$${backend_file}" ] && [ -z "$${explicit_project}" ]; then \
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
	"$${tf_bin}" -chdir="$${env_dir}" "$${plan_args[@]}"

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
		echo "usage: make tf-apply ENV=<env> [PROJECT=<gcp-project-id>] [REGION=<region>] [TF_AUTO_APPROVE=1|0] [TF_PLAN_FILE=<file>]" >&2; \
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
	export GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="$${impersonate_sa}"; \
	export TF_VAR_project_id="$${project}"; \
	if [ -n "$${region}" ]; then \
		export TF_VAR_region="$${region}"; \
	fi; \
	if [ "$${tf_skip_init}" != "1" ]; then \
		need_init=1; \
		state_meta="$${env_dir}/.terraform/terraform.tfstate"; \
		if [ -r "$${state_meta}" ] && command -v python3 >/dev/null 2>&1; then \
			if python3 -c 'import json, sys; d = json.load(open(sys.argv[1], encoding="utf-8")); b = d.get("backend") or {}; c = b.get("config") or {}; sys.exit(0 if (b.get("type") == "gcs" and c.get("bucket") == sys.argv[2] and c.get("prefix") == sys.argv[3] and c.get("impersonate_service_account") == sys.argv[4]) else 1)' \
				"$${state_meta}" "$${expected_bucket}" "$${expected_prefix}" "$${impersonate_sa}" >/dev/null 2>&1; then \
				need_init=0; \
			fi; \
		fi; \
		if [ "$${need_init}" = "1" ]; then \
			init_args=(init -input=false -reconfigure); \
			if [ -f "$${backend_file}" ] && [ -z "$${explicit_project}" ]; then \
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
	"$${tf_bin}" -chdir="$${env_dir}" "$${apply_args[@]}"

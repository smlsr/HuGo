.PHONY: deploy rollback cloud-seed cloud-creds cloud-up cloud-down dev-deploy dev-deploy-gcp

deploy: ## Deploy release REL=<build|hash|version|latest> to ENV=<env> with tier-parity and smoke verification
	@set -euo pipefail; \
	env_name="$${ENV:-}"; \
	rel_val="$${REL:-}"; \
	if [ -z "$${env_name}" ] || [ -z "$${rel_val}" ]; then \
		echo "usage: make deploy ENV=<env> REL=<build number|short hash|5-part version|latest> [PROJECT=<gcp-project-id>] [REGION=<region>] [RELEASE_BUCKET=<bucket>] [SITE_DOMAIN=<host>] [TF_DIR=<dir>|TF_ENVS_DIR=<dir>] [DRY_RUN=0|1]" >&2; \
		exit 2; \
	fi; \
	args=(--env "$${env_name}" --rel "$${rel_val}"); \
	if [ -n "$${PROJECT:-}" ]; then args+=(--project "$${PROJECT}"); fi; \
	if [ -n "$${REGION:-}" ]; then args+=(--region "$${REGION}"); fi; \
	if [ "$(origin RELEASE_BUCKET)" = "command line" ] && [ -n "$${RELEASE_BUCKET:-}" ]; then args+=(--bucket "$${RELEASE_BUCKET}"); fi; \
	if [ -n "$${RELEASE_INDEX_LOCAL_DIR:-}" ]; then args+=(--local-dir "$${RELEASE_INDEX_LOCAL_DIR}"); fi; \
	if [ -n "$${TF_OUTPUTS:-$${HUGO_TF_OUTPUT_JSON:-}}" ]; then args+=(--tf-outputs "$${TF_OUTPUTS:-$${HUGO_TF_OUTPUT_JSON}}"); fi; \
	if [ -n "$${TF_DIR:-}" ]; then args+=(--tf-dir "$${TF_DIR}"); fi; \
	if [ -n "$${CHART_DIR:-}" ]; then args+=(--chart "$${CHART_DIR}"); fi; \
	if [ -n "$${HELM_RELEASE:-}" ]; then args+=(--release-name "$${HELM_RELEASE}"); fi; \
	if [ -n "$${NAMESPACE:-}" ]; then args+=(--namespace "$${NAMESPACE}"); fi; \
	if [ -n "$${API_URL:-}" ]; then args+=(--api-url "$${API_URL}"); fi; \
	if [ -n "$${WEB_URL:-}" ]; then args+=(--web-url "$${WEB_URL}"); fi; \
	if [ -n "$${SITE_DOMAIN:-}" ]; then args+=(--site-domain "$${SITE_DOMAIN}"); fi; \
	if [ -n "$${PARITY_TIMEOUT_SEC:-}" ]; then args+=(--parity-timeout "$${PARITY_TIMEOUT_SEC}"); fi; \
	if [ -n "$${PARITY_POLL_INTERVAL_SEC:-}" ]; then args+=(--parity-interval "$${PARITY_POLL_INTERVAL_SEC}"); fi; \
	if [ -n "$${HELM_TIMEOUT:-}" ]; then args+=(--helm-timeout "$${HELM_TIMEOUT}"); fi; \
	if [ -n "$${DEPLOY_SMOKE_CMD:-$${SMOKE_CMD:-}}" ]; then args+=(--smoke-cmd "$${DEPLOY_SMOKE_CMD:-$${SMOKE_CMD}}"); fi; \
	if [ "$${SKIP_SMOKE:-0}" = "1" ]; then args+=(--skip-smoke); fi; \
	if [ "$${SKIP_PUBLIC_SMOKE:-0}" = "1" ]; then args+=(--skip-public-smoke); fi; \
	if [ -n "$${BIFROST_IMAGE:-}" ]; then args+=(--bifrost-image "$${BIFROST_IMAGE}"); fi; \
	if [ -n "$${BIFROST_CONFIG:-}" ]; then args+=(--bifrost-config "$${BIFROST_CONFIG}"); fi; \
	if [ "$${NO_IMPERSONATE:-$${DEPLOY_NO_IMPERSONATE:-0}}" = "1" ]; then args+=(--no-impersonate); fi; \
	if [ "$${DEPLOY_KUBECTL_WAIT:-1}" = "0" ]; then args+=(--no-kubectl-wait); fi; \
	if [ "$${DRY_RUN:-0}" = "1" ]; then args+=(--dry-run); fi; \
	bash scripts/deploy/deploy.sh "$${args[@]}"

rollback: ## Roll back the Helm release in ENV=<env> to the previous revision (or REV=<n>)
	@set -euo pipefail; \
	env_name="$${ENV:-}"; \
	if [ -z "$${env_name}" ]; then \
		echo "usage: make rollback ENV=<env> [REV=<revision>] [PROJECT=<gcp-project-id>] [HELM_RELEASE=hugo] [NAMESPACE=hugo] [DRY_RUN=0|1]" >&2; \
		exit 2; \
	fi; \
	args=(--rollback --env "$${env_name}"); \
	if [ -n "$${REV:-}" ]; then args+=(--revision "$${REV}"); fi; \
	if [ -n "$${PROJECT:-}" ]; then args+=(--project "$${PROJECT}"); fi; \
	if [ -n "$${TF_OUTPUTS:-$${HUGO_TF_OUTPUT_JSON:-}}" ]; then args+=(--tf-outputs "$${TF_OUTPUTS:-$${HUGO_TF_OUTPUT_JSON}}"); fi; \
	if [ -n "$${TF_DIR:-}" ]; then args+=(--tf-dir "$${TF_DIR}"); fi; \
	if [ -n "$${HELM_RELEASE:-}" ]; then args+=(--release-name "$${HELM_RELEASE}"); fi; \
	if [ -n "$${NAMESPACE:-}" ]; then args+=(--namespace "$${NAMESPACE}"); fi; \
	if [ -n "$${HELM_TIMEOUT:-}" ]; then args+=(--helm-timeout "$${HELM_TIMEOUT}"); fi; \
	if [ "$${NO_IMPERSONATE:-$${DEPLOY_NO_IMPERSONATE:-0}}" = "1" ]; then args+=(--no-impersonate); fi; \
	if [ "$${DEPLOY_KUBECTL_WAIT:-1}" = "0" ]; then args+=(--no-kubectl-wait); fi; \
	if [ "$${DRY_RUN:-0}" = "1" ]; then args+=(--dry-run); fi; \
	bash scripts/deploy/deploy.sh "$${args[@]}"

cloud-seed: ## Seed demo data into ENV=dev: inside deploy/hugo-cloud-api, or from this host when DATABASE_URL/POSTGRES_HOST is exported
	@set -euo pipefail; \
	env_name="$${ENV:-}"; \
	if [ "$${env_name}" != "dev" ]; then \
		echo "error: make cloud-seed only seeds ENV=dev (got '$${env_name}')" >&2; \
		exit 2; \
	fi; \
	case "$$(printf '%s' "$${DRY_RUN:-}" | tr '[:upper:]' '[:lower:]')" in \
		1|true|yes) dry_run=1 ;; \
		""|0|false|no) dry_run=0 ;; \
		*) echo "error: invalid DRY_RUN (expected 1/true/yes or 0/false/no)" >&2; exit 2 ;; \
	esac; \
	if [ -n "$${DATABASE_URL:-}$${POSTGRES_HOST:-}" ]; then \
		if [ "$${dry_run}" = "1" ]; then \
			echo "dry-run: cloud-seed would run make seed ENV= STACK_ENV_FILE=/dev/null SEED_ARGS=--env=dev against DATABASE_URL/POSTGRES_HOST from this host"; \
			exit 0; \
		fi; \
		echo "cloud-seed: DATABASE_URL/POSTGRES_HOST is set; seeding that database from this host" >&2; \
		$(MAKE) --no-print-directory seed ENV= STACK_ENV_FILE=/dev/null SEED_ARGS=--env=dev; \
		exit 0; \
	fi; \
	args=(--seed --env dev); \
	if [ -n "$${PROJECT:-}" ]; then args+=(--project "$${PROJECT}"); fi; \
	if [ -n "$${TF_OUTPUTS:-$${HUGO_TF_OUTPUT_JSON:-}}" ]; then args+=(--tf-outputs "$${TF_OUTPUTS:-$${HUGO_TF_OUTPUT_JSON}}"); fi; \
	if [ -n "$${TF_DIR:-}" ]; then args+=(--tf-dir "$${TF_DIR}"); fi; \
	if [ -n "$${NAMESPACE:-}" ]; then args+=(--namespace "$${NAMESPACE}"); fi; \
	if [ "$${NO_IMPERSONATE:-$${DEPLOY_NO_IMPERSONATE:-0}}" = "1" ]; then args+=(--no-impersonate); fi; \
	if [ "$${dry_run}" = "1" ]; then args+=(--dry-run); fi; \
	DRY_RUN="$${dry_run}" bash scripts/deploy/deploy.sh "$${args[@]}"

cloud-up: ## Stand up ENV=<env> end to end: tf-apply, kube, secrets, vertex, deploy REL=latest, cloud-seed (dev), ready
	@set -euo pipefail; \
	env_name="$${ENV:-}"; \
	explicit_project="$${PROJECT:-}"; \
	region="$${REGION:-}"; \
	rel_val="$${REL:-latest}"; \
	tf_envs_dir="$${TF_ENVS_DIR:-deploy/terraform/envs}"; \
	tf_bin="$${TF_BIN:-terraform}"; \
	gcloud_bin="$${GCLOUD_BIN:-gcloud}"; \
	tf_auto_approve="$${TF_AUTO_APPROVE:-1}"; \
	tf_skip_init="$${TF_SKIP_INIT:-0}"; \
	tf_plan_file="$${TF_PLAN_FILE:-}"; \
	if [ -z "$${env_name}" ]; then \
		echo "usage: make cloud-up ENV=<env> [PROJECT=<gcp-project-id>] [REGION=us-central1] [REL=latest] [SITE_DOMAIN=<host>] [CLOUD_SEED=0|1]" >&2; \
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
	case "$${CLOUD_SEED:-}" in \
		""|0|1) ;; \
		*) echo "error: invalid CLOUD_SEED '$${CLOUD_SEED}' (expected 0 or 1)" >&2; exit 2 ;; \
	esac; \
	env_dir="$${tf_envs_dir}/$${env_name}"; \
	backend_file="$${env_dir}/backend.hcl"; \
	project="$${explicit_project}"; \
	impersonate_sa=""; \
	expected_bucket=""; \
	expected_prefix="hugo/$${env_name}"; \
	if [ -n "$${project}" ]; then \
		if [[ ! "$${project}" =~ ^[a-z][a-z0-9-]{4,28}[a-z0-9]$$ ]]; then \
			echo "error: invalid PROJECT '$${project}'" >&2; \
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
	expected_sa=""; \
	if [ -n "$${project}" ]; then \
		expected_sa="hugo-installer@$${project}.iam.gserviceaccount.com"; \
	fi; \
	if [ -z "$${explicit_project}" ] && [ -n "$${impersonate_sa}" ] && [ "$${impersonate_sa}" != "$${expected_sa}" ]; then \
		echo "error: backend.hcl mismatch: impersonate_service_account '$${impersonate_sa}' does not match project '$${project}' (expected '$${expected_sa}')" >&2; \
		exit 2; \
	fi; \
	cloud_sa="$${IMPERSONATE_SA:-$${impersonate_sa}}"; \
	if [ -n "$${project}" ] && [[ ! "$${cloud_sa}" =~ @$${project}\.iam\.gserviceaccount\.com$$ ]]; then \
		cloud_sa="$${expected_sa}"; \
	fi; \
	no_impersonate="$$(bash scripts/deploy/impersonation.sh --target-sa "$${cloud_sa}" --gcloud-bin "$${gcloud_bin}")"; \
	if [ "$${no_impersonate}" = "1" ] || [ -z "$${cloud_sa}" ]; then \
		unset IMPERSONATE_SA GOOGLE_IMPERSONATE_SERVICE_ACCOUNT CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT VERTEX_IMPERSONATE_SA; \
	else \
		export IMPERSONATE_SA="$${cloud_sa}" GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="$${cloud_sa}" CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT="$${cloud_sa}" VERTEX_IMPERSONATE_SA="$${cloud_sa}"; \
	fi; \
	cloud_id=""; no_imp="1"; vertex_imp="0"; \
	if [ "$${no_impersonate}" != "1" ]; then cloud_id="$${cloud_sa}"; no_imp="0"; vertex_imp="1"; fi; \
	id_vars=(IMPERSONATE_SA="$${cloud_id}" NO_IMPERSONATE="$${no_imp}" VERTEX_USE_IMPERSONATION="$${vertex_imp}" \
		VERTEX_IMPERSONATE_SA="$${cloud_id}" GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="$${cloud_id}" \
		CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT="$${cloud_id}"); \
	scope_vars=(); \
	if [ -n "$${project}" ]; then scope_vars+=(PROJECT="$${project}"); fi; \
	if [ -n "$${region}" ]; then scope_vars+=(REGION="$${region}"); fi; \
	if [ "$${no_impersonate}" = "1" ]; then \
		if [ -z "$${project}" ]; then \
			echo "error: could not determine GCP project for ENV=$${env_name}; pass PROJECT=<gcp-project-id> or configure $${backend_file}" >&2; \
			exit 2; \
		fi; \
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
		unset GOOGLE_IMPERSONATE_SERVICE_ACCOUNT CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT; \
		export TF_VAR_project_id="$${project}"; \
		if [ -n "$${region}" ]; then export TF_VAR_region="$${region}"; fi; \
		if [ "$${tf_skip_init}" != "1" ]; then \
			"$${tf_bin}" -chdir="$${env_dir}" init -input=false -reconfigure \
				"-backend-config=bucket=$${expected_bucket}" \
				"-backend-config=prefix=$${expected_prefix}"; \
		fi; \
		if [ -z "$${tf_plan_file}" ]; then \
			site_domain="$$(bash scripts/cloud/site_domain.sh --dir "$${env_dir}" --tf-bin "$${tf_bin}")"; \
			if [ -n "$${site_domain}" ]; then \
				export TF_VAR_site_domain="$${site_domain}"; \
				echo "cloud-up: site_domain=$${site_domain}"; \
			fi; \
			if [ -f scripts/cloud/adopt-edge.sh ]; then \
				bash scripts/cloud/adopt-edge.sh --dir "$${env_dir}" --project "$${project}" --env "$${env_name}" --ensure --tf-bin "$${tf_bin}" --gcloud-bin "$${gcloud_bin}"; \
			fi; \
		fi; \
		if [ -z "$${tf_plan_file}" ] && [ -f scripts/cloud/adopt-cloudbuild.sh ]; then \
			bash scripts/cloud/adopt-cloudbuild.sh --dir "$${env_dir}" --project "$${project}" --tf-bin "$${tf_bin}" --gcloud-bin "$${gcloud_bin}"; \
		fi; \
		if [ -z "$${tf_plan_file}" ] && [ -f scripts/cloud/adopt-data-secrets.sh ]; then \
			bash scripts/cloud/adopt-data-secrets.sh --dir "$${env_dir}" --project "$${project}" --env "$${env_name}" --tf-bin "$${tf_bin}" --gcloud-bin "$${gcloud_bin}"; \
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
		rm -f "$${env_dir}/zz_adopt_cloudbuild_import.tf" "$${env_dir}/zz_adopt_data_secrets_import.tf"; \
	else \
		$(MAKE) --no-print-directory tf-apply ENV="$${env_name}" $${scope_vars[@]+"$${scope_vars[@]}"}; \
	fi; \
	if [ "$${SKIP_KUBE:-0}" != "1" ]; then \
		if [ "$${no_impersonate}" = "1" ]; then \
			if ! command -v "$${gcloud_bin}" >/dev/null 2>&1; then \
				echo "error: $${gcloud_bin} not found on PATH; install Google Cloud SDK and gke-gcloud-auth-plugin and retry" >&2; \
				exit 1; \
			fi; \
			cluster_name="$${CLUSTER:-hugo-$${env_name}-gke}"; \
			kube_region="$${region:-us-central1}"; \
			gcloud_args=(container clusters get-credentials "$${cluster_name}" --project "$${project}" --region "$${kube_region}"); \
			if [ "$${KUBE_INTERNAL_IP:-0}" = "1" ]; then gcloud_args+=(--internal-ip); fi; \
			USE_GKE_GCLOUD_AUTH_PLUGIN="True" "$${gcloud_bin}" "$${gcloud_args[@]}"; \
		else \
			$(MAKE) --no-print-directory kube ENV="$${env_name}" $${scope_vars[@]+"$${scope_vars[@]}"}; \
		fi; \
	fi; \
	secret_args=(ENV="$${env_name}"); \
	data_args=(--tf-dir "$${env_dir}" --tf-bin "$${tf_bin}" --bootstrap "$${SECRETS_BOOTSTRAP_SCRIPT:-scripts/secrets/bootstrap.sh}"); \
	if [ -n "$${project}" ]; then secret_args+=(PROJECT="$${project}"); fi; \
	if [ "$${no_impersonate}" = "1" ]; then \
		secret_args+=(IMPERSONATE_SA=none); \
		data_args+=(--no-impersonate); \
	elif [ -n "$${cloud_sa}" ]; then \
		secret_args+=(IMPERSONATE_SA="$${cloud_sa}"); \
		data_args+=(--impersonate-sa "$${cloud_sa}"); \
	fi; \
	bash scripts/deploy/data_secrets.sh "$${data_args[@]}" -- "$${secret_args[@]}"; \
	vertex_vars=(ENV="$${env_name}"); \
	tf_vertex=""; \
	if command -v "$${tf_bin}" >/dev/null 2>&1; then \
		tf_vertex="$$("$${tf_bin}" -chdir="$${env_dir}" output -json 2>/dev/null | python3 -c 'import json, sys; d = json.load(sys.stdin); g = lambda k: d.get(k, {}).get("value") if isinstance(d.get(k), dict) else d.get(k); e = g("vertex_bifrost_env"); e = e if isinstance(e, dict) else {}; p = g("project_id"); print(p if isinstance(p, str) else ""); print(str(e.get("VERTEX_REGIONS") or "")); print(str(e.get("VERTEX_QUOTA_PROJECT_ID") or ""))' 2>/dev/null || true)"; \
	fi; \
	{ IFS= read -r tf_vertex_project || true; IFS= read -r tf_vertex_regions || true; IFS= read -r tf_vertex_quota || true; } <<<"$${tf_vertex}"; \
	if [ -n "$${project}" ] && [ -n "$${tf_vertex_project}" ] && [ "$${tf_vertex_project}" != "$${project}" ]; then \
		tf_vertex_project=""; tf_vertex_regions=""; tf_vertex_quota=""; \
	fi; \
	vertex_project="$${project:-$${tf_vertex_project}}"; \
	if [ -n "$${vertex_project}" ]; then vertex_vars+=(PROJECT="$${vertex_project}"); fi; \
	if [ -z "$${VERTEX_REGIONS:-}" ] && [ -n "$${tf_vertex_regions}" ]; then \
		vertex_regional="$${region:-us-central1}"; \
		if [ "$${vertex_regional}" = "global" ]; then vertex_regional="us-central1"; fi; \
		case ",$${tf_vertex_regions}," in \
			",global,") vertex_vars+=(VERTEX_REGIONS="global,$${vertex_regional}") ;; \
			*,global,*) vertex_vars+=(VERTEX_REGIONS="$${tf_vertex_regions}") ;; \
			*) vertex_vars+=(VERTEX_REGIONS="global,$${tf_vertex_regions}") ;; \
		esac; \
	fi; \
	if [ -z "$${VERTEX_QUOTA_PROJECT_ID:-}" ] && [ -n "$${tf_vertex_quota}" ]; then vertex_vars+=(VERTEX_QUOTA_PROJECT_ID="$${tf_vertex_quota}"); fi; \
	$(MAKE) --no-print-directory vertex "$${vertex_vars[@]}" "$${id_vars[@]}"; \
	bifrost_cfg="$${BIFROST_CONFIG_OUT:-deploy/bifrost/config.rendered.json}"; \
	deploy_extra=(); \
	if [ "$${SKIP_PUBLIC_SMOKE:-0}" = "1" ]; then deploy_extra+=(SKIP_PUBLIC_SMOKE=1); fi; \
	$(MAKE) --no-print-directory deploy ENV="$${env_name}" REL="$${rel_val}" TF_DIR="$${env_dir}" BIFROST_CONFIG="$${bifrost_cfg}" "$${id_vars[@]}" $${deploy_extra[@]+"$${deploy_extra[@]}"} $${scope_vars[@]+"$${scope_vars[@]}"}; \
	effective_site_domain="$${SITE_DOMAIN:-$${TF_VAR_site_domain:-}}"; \
	if [ -z "$${effective_site_domain}" ] && [ -f scripts/cloud/site_domain.sh ] && command -v "$${tf_bin}" >/dev/null 2>&1; then \
		effective_site_domain="$$(bash scripts/cloud/site_domain.sh --dir "$${env_dir}" --tf-bin "$${tf_bin}" 2>/dev/null || true)"; \
	fi; \
	run_cloud_seed=0; \
	if [ "$${env_name}" = "dev" ] && [ "$${SKIP_SEED:-0}" != "1" ]; then \
		case "$${CLOUD_SEED:-}" in \
			1) run_cloud_seed=1 ;; \
			0) run_cloud_seed=0 ;; \
			"") \
				if [ -z "$${effective_site_domain}" ] || [ "$${effective_site_domain}" = "hugo.localtest.me" ]; then \
					run_cloud_seed=1; \
				else \
					echo "cloud-up: skipping automatic cloud-seed for custom SITE_DOMAIN=$${effective_site_domain} (pass CLOUD_SEED=1 or run make cloud-seed ENV=dev explicitly for local-fixture dev seeds)"; \
				fi ;; \
			*) echo "error: invalid CLOUD_SEED '$${CLOUD_SEED}' (expected 0 or 1)" >&2; exit 2 ;; \
		esac; \
	fi; \
	if [ "$${run_cloud_seed}" = "1" ]; then \
		$(MAKE) --no-print-directory cloud-seed ENV="$${env_name}" TF_DIR="$${env_dir}" "$${id_vars[@]}" $${scope_vars[@]+"$${scope_vars[@]}"}; \
	fi; \
	if [ "$${SKIP_READY:-0}" != "1" ]; then \
		ready_args=( \
			--env "$${env_name}" \
			--rel "$${rel_val}" \
			--tf-envs-dir "$${tf_envs_dir}" \
			--tf-bin "$${tf_bin}" \
			--gcloud-bin "$${gcloud_bin}" \
			--make-bin "$${READY_MAKE_BIN:-$(MAKE)}" \
		); \
		if [ -n "$${project}" ]; then ready_args+=(--project "$${project}"); fi; \
		if [ "$${no_impersonate}" = "1" ]; then ready_args+=(--no-impersonate); fi; \
		if [ "$(origin RELEASE_BUCKET)" = "command line" ] && [ -n "$${RELEASE_BUCKET:-}" ]; then ready_args+=(--release-bucket "$${RELEASE_BUCKET}"); fi; \
		if [ -n "$${TF_OUTPUTS:-$${HUGO_TF_OUTPUT_JSON:-}}" ]; then \
			ready_args+=(--tf-outputs "$${TF_OUTPUTS:-$${HUGO_TF_OUTPUT_JSON}}"); \
		fi; \
		bash scripts/deploy/cloud_ready.sh "$${ready_args[@]}"; \
	fi; \
	login_domain="$${effective_site_domain:-$${site_domain:-hugoai.smldev.net}}"; \
	boot_email="$${HUGO_BOOTSTRAP_ADMIN_EMAIL:-admin@hugoai.smldev.net}"; \
	boot_user="$${HUGO_BOOTSTRAP_ADMIN_USERNAME:-admin}"; \
	echo "cloud-up: login URL: https://$${login_domain}/login"; \
	echo "cloud-up: bootstrap admin: $${boot_email} (username: $${boot_user})"; \
	echo "cloud-up: retrieve password from GCP Secret Manager: make cloud-creds ENV=$${env_name}$${project:+ PROJECT=$${project}}"

cloud-creds: ## Print cloud login URL and retrieve bootstrap admin credentials from GCP Secret Manager
	@set -euo pipefail; \
	env_name="$${ENV:-dev}"; \
	args=(--env "$${env_name}"); \
	if [ -n "$${PROJECT:-}" ]; then args+=(--project "$${PROJECT}"); fi; \
	if [ -n "$${SITE_DOMAIN:-}" ]; then args+=(--site-domain "$${SITE_DOMAIN}"); fi; \
	if [ -n "$${TF_DIR:-}" ]; then args+=(--tf-dir "$${TF_DIR}"); fi; \
	if [ -n "$${IMPERSONATE_SA:-}" ]; then args+=(--impersonate-sa "$${IMPERSONATE_SA}"); fi; \
	if [ "$${NO_IMPERSONATE:-0}" = "1" ]; then args+=(--no-impersonate); fi; \
	if [ -n "$${BOOTSTRAP_SECRET_ID:-}" ]; then args+=(--secret-id "$${BOOTSTRAP_SECRET_ID}"); fi; \
	if [ -n "$${GCLOUD_BIN:-}" ]; then args+=(--gcloud-bin "$${GCLOUD_BIN}"); fi; \
	bash scripts/cloud/creds.sh "$${args[@]}"

cloud-down: ## Tear down Helm release and Terraform infrastructure for ENV=<env> (keeps the edge IP unless RELEASE_EDGE_IP=1 or DESTROY_EDGE_IP=true)
	@set -euo pipefail; \
	env_name="$${ENV:-}"; \
	explicit_project="$${PROJECT:-}"; \
	region="$${REGION:-}"; \
	tf_envs_dir="$${TF_ENVS_DIR:-deploy/terraform/envs}"; \
	tf_bin="$${TF_BIN:-terraform}"; \
	helm_bin="$${HELM_BIN:-helm}"; \
	release_name="$${HELM_RELEASE:-hugo}"; \
	namespace="$${NAMESPACE:-hugo}"; \
	tf_auto_approve="$${TF_AUTO_APPROVE:-1}"; \
	if [ -z "$${env_name}" ]; then \
		echo "usage: make cloud-down ENV=<env> [PROJECT=<gcp-project-id>] [REGION=<region>] [TF_AUTO_APPROVE=1|0] [RELEASE_EDGE_IP=0|1] [DESTROY_EDGE_IP=false|true]" >&2; \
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
	if [ "$${env_name}" = "prod" ] && [ "$${CONFIRM_DESTROY_PROD:-}" != "YES" ]; then \
		echo "error: refusing to destroy prod without CONFIRM_DESTROY_PROD=YES" >&2; \
		exit 2; \
	fi; \
	if [ "$${tf_auto_approve}" != "0" ] && [ "$${tf_auto_approve}" != "1" ]; then \
		echo "error: invalid TF_AUTO_APPROVE '$${tf_auto_approve}' (expected 0 or 1)" >&2; \
		exit 2; \
	fi; \
	release_edge_ip=0; \
	case "$${RELEASE_EDGE_IP:-0}" in \
		0) ;; \
		1) release_edge_ip=1 ;; \
		*) echo "error: invalid RELEASE_EDGE_IP '$${RELEASE_EDGE_IP}' (expected 0 or 1)" >&2; exit 2 ;; \
	esac; \
	case "$$(printf '%s' "$${DESTROY_EDGE_IP:-false}" | tr '[:upper:]' '[:lower:]')" in \
		""|0|false) ;; \
		1|true) release_edge_ip=1 ;; \
		*) echo "error: invalid DESTROY_EDGE_IP '$${DESTROY_EDGE_IP}' (expected false or true)" >&2; exit 2 ;; \
	esac; \
	env_dir="$${tf_envs_dir}/$${env_name}"; \
	if [ ! -d "$${env_dir}" ]; then \
		echo "error: terraform env directory not found: $${env_dir}" >&2; \
		exit 2; \
	fi; \
	tmp_kc=""; \
	rm -f "$${env_dir}/zz_adopt_cloudbuild_import.tf" "$${env_dir}/zz_adopt_data_secrets_import.tf"; \
	trap 'rm -f "$${tmp_kc:-}" "$${env_dir}/zz_adopt_cloudbuild_import.tf" "$${env_dir}/zz_adopt_data_secrets_import.tf"' EXIT; \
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
			echo "error: invalid PROJECT '$${project}'" >&2; \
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
		echo "error: could not determine GCP project for ENV=$${env_name}; pass PROJECT=<gcp-project-id> or configure $${backend_file}" >&2; \
		exit 2; \
	fi; \
	if [[ ! "$${impersonate_sa}" =~ ^hugo-installer@[a-z][a-z0-9-]{4,28}[a-z0-9]\.iam\.gserviceaccount\.com$$ ]]; then \
		echo "error: invalid installer service account '$${impersonate_sa}'" >&2; \
		exit 2; \
	fi; \
	expected_sa="hugo-installer@$${project}.iam.gserviceaccount.com"; \
	if [ "$${impersonate_sa}" != "$${expected_sa}" ]; then \
		echo "error: backend.hcl mismatch: impersonate_service_account '$${impersonate_sa}' does not match project '$${project}' (expected '$${expected_sa}')" >&2; \
		exit 2; \
	fi; \
	no_impersonate="$$(bash scripts/deploy/impersonation.sh --target-sa "$${expected_sa}" --gcloud-bin "$${GCLOUD_BIN:-gcloud}")"; \
	if [ "$${no_impersonate}" = "1" ] || [ -z "$${impersonate_sa}" ]; then \
		unset GOOGLE_IMPERSONATE_SERVICE_ACCOUNT CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT; \
	else \
		export GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="$${impersonate_sa}"; \
		export CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT="$${impersonate_sa}"; \
	fi; \
	tmp_kc=""; state_out=""; state_err=""; desc_err=""; \
	trap 'rm -f "$${tmp_kc:-}" "$${state_out:-}" "$${state_err:-}" "$${desc_err:-}"' EXIT; \
	if [ "$${SKIP_HELM:-0}" != "1" ] && command -v "$${helm_bin}" >/dev/null 2>&1; then \
		gcloud_bin="$${GCLOUD_BIN:-gcloud}"; \
		cluster_name="$${CLUSTER:-hugo-$${env_name}-gke}"; \
		kube_region="$${region:-us-central1}"; \
		tmp_kc="$$(mktemp)"; \
		kc_args=(container clusters get-credentials "$${cluster_name}" --project "$${project}" --region "$${kube_region}"); \
		if [ "$${KUBE_INTERNAL_IP:-0}" = "1" ]; then kc_args+=(--internal-ip); fi; \
		if [ "$${no_impersonate}" != "1" ]; then kc_args+=(--impersonate-service-account="$${impersonate_sa}"); fi; \
		if KUBECONFIG="$${tmp_kc}" USE_GKE_GCLOUD_AUTH_PLUGIN="True" "$${gcloud_bin}" "$${kc_args[@]}" >/dev/null 2>&1; then \
			KUBECONFIG="$${tmp_kc}" "$${helm_bin}" uninstall "$${release_name}" -n "$${namespace}" --wait --ignore-not-found || true; \
		else \
			echo "note: cluster $${cluster_name} not reachable in $${project}/$${kube_region}; skipping helm uninstall" >&2; \
		fi; \
	fi; \
	export TF_VAR_project_id="$${project}"; \
	if [ -n "$${region}" ]; then export TF_VAR_region="$${region}"; fi; \
	if [ "$${TF_SKIP_INIT:-0}" != "1" ]; then \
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
	site_domain="$$(bash scripts/cloud/site_domain.sh --dir "$${env_dir}" --tf-bin "$${tf_bin}")"; \
	if [ -n "$${site_domain}" ]; then export TF_VAR_site_domain="$${site_domain}"; fi; \
	if [ "$${release_edge_ip}" = "1" ] && ! command -v "$${GCLOUD_BIN:-gcloud}" >/dev/null 2>&1; then \
		echo "error: cloud-down: $${GCLOUD_BIN:-gcloud} not found on PATH; cannot verify or release static IP hugo-$${env_name}-edge-ip with RELEASE_EDGE_IP=1 / DESTROY_EDGE_IP=true" >&2; \
		exit 1; \
	fi; \
	state_out="$$(mktemp)"; \
	state_err="$$(mktemp)"; \
	state_rc=0; \
	"$${tf_bin}" -chdir="$${env_dir}" state list >"$${state_out}" 2>"$${state_err}" || state_rc=$$?; \
	if [ "$${state_rc}" -ne 0 ] && ! grep -qiE 'no state file was found|state file is empty' "$${state_err}"; then \
		echo "error: cloud-down: terraform state list failed (exit $${state_rc}); refusing to run terraform destroy while edge static IP state cannot be verified:" >&2; \
		if [ -r scripts/deploy/redact.py ] && command -v python3 >/dev/null 2>&1; then \
			python3 scripts/deploy/redact.py <"$${state_err}" >&2; \
		else \
			echo "<redacted-stderr>" >&2; \
		fi; \
		rm -f "$${state_out}" "$${state_err}"; \
		exit 1; \
	fi; \
	detached_ip=0; \
	for edge_ip_addr in 'module.edge.google_compute_global_address.edge' 'module.edge.google_compute_global_address.edge[0]'; do \
		if grep -Fxq "$${edge_ip_addr}" "$${state_out}"; then \
			if [ "$${release_edge_ip}" = "0" ]; then \
				echo "cloud-down: detaching static IP hugo-$${env_name}-edge-ip ($${edge_ip_addr}) from state so DNS stays intact (RELEASE_EDGE_IP=1 or DESTROY_EDGE_IP=true releases it)"; \
			else \
				echo "cloud-down: detaching protected state address $${edge_ip_addr} before explicit gcloud release"; \
			fi; \
			"$${tf_bin}" -chdir="$${env_dir}" state rm "$${edge_ip_addr}" >/dev/null; \
			detached_ip=1; \
		fi; \
	done; \
	rm -f "$${state_out}" "$${state_err}"; \
	if [ "$${release_edge_ip}" = "0" ] && [ "$${detached_ip}" -eq 0 ]; then \
		echo "cloud-down: keeping permanent static IP hugo-$${env_name}-edge-ip (read-only data source / preserved outside destroy; RELEASE_EDGE_IP=1 or DESTROY_EDGE_IP=true releases it)"; \
	fi; \
	destroy_args=(destroy -input=false); \
	if [ "$${tf_auto_approve}" = "1" ]; then destroy_args+=(-auto-approve); fi; \
	"$${tf_bin}" -chdir="$${env_dir}" "$${destroy_args[@]}"; \
	if [ "$${release_edge_ip}" = "1" ]; then \
		gcloud_bin="$${GCLOUD_BIN:-gcloud}"; \
		if ! command -v "$${gcloud_bin}" >/dev/null 2>&1; then \
			echo "error: cloud-down: $${gcloud_bin} not found on PATH; cannot verify or release static IP hugo-$${env_name}-edge-ip with RELEASE_EDGE_IP=1 / DESTROY_EDGE_IP=true" >&2; \
			exit 1; \
		fi; \
		del_imp=(); \
		if [ "$${no_impersonate}" != "1" ] && [ -n "$${impersonate_sa}" ]; then \
			del_imp=("--impersonate-service-account=$${impersonate_sa}"); \
		fi; \
		desc_err="$$(mktemp)"; \
		desc_rc=0; \
		"$${gcloud_bin}" compute addresses describe "hugo-$${env_name}-edge-ip" --global --quiet "--project=$${project}" --format='value(address)' $${del_imp[@]+"$${del_imp[@]}"} >/dev/null 2>"$${desc_err}" || desc_rc=$$?; \
		if [ "$${desc_rc}" -eq 0 ]; then \
			echo "cloud-down: releasing static IP hugo-$${env_name}-edge-ip per explicit RELEASE_EDGE_IP=1 / DESTROY_EDGE_IP=true"; \
			"$${gcloud_bin}" compute addresses delete "hugo-$${env_name}-edge-ip" --global "--project=$${project}" --quiet $${del_imp[@]+"$${del_imp[@]}"}; \
		elif grep -qiE 'not[ _-]?found|was not found|404' "$${desc_err}"; then \
			echo "cloud-down: static IP hugo-$${env_name}-edge-ip already absent in $${project}"; \
		else \
			echo "error: cloud-down: failed to verify static IP hugo-$${env_name}-edge-ip before explicit release (exit $${desc_rc}):" >&2; \
			if [ -r scripts/deploy/redact.py ] && command -v python3 >/dev/null 2>&1; then \
				python3 scripts/deploy/redact.py <"$${desc_err}" >&2; \
			else \
				echo "<redacted-stderr>" >&2; \
			fi; \
			rm -f "$${desc_err}"; \
			exit 1; \
		fi; \
		rm -f "$${desc_err}"; \
	fi

dev-deploy: ## Turnkey resumable GCP dev bring-up: tfstate, tf-apply, images, deploy, seed, TLS wait, ready, Playwright
	@bash scripts/cloud/dev-deploy.sh

dev-deploy-gcp: ## Offload turnkey GCP dev deploy + public Playwright + Live Companion E2E onto GCP Cloud Build (E2_HIGHCPU_32 in hugo-517401)
	@bash scripts/cloud/gcp-dev-deploy.sh

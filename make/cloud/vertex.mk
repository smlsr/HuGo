.PHONY: vertex-provision vertex-models bifrost-render vertex

vertex-provision: ## Verify or provision Vertex AI API enablement (aiplatform.googleapis.com) and IAM on PROJECT (default hugo-517401)
	@set -euo pipefail; \
	env_name="$${ENV:-$${HUGO_ENV:-local}}"; \
	project="$${PROJECT:-$${VERTEX_PROJECT_ID:-hugo-517401}}"; \
	region="$${REGION:-$${VERTEX_REGION:-us-central1}}"; \
	backend_mode="$${GOOGLE_GEMINI_BACKEND_MODE:-google_vertex}"; \
	mode_flag="--check"; \
	if [ "$${VERTEX_PROVISION_APPLY:-0}" = "1" ]; then \
		mode_flag="--apply"; \
	fi; \
	args=("$${mode_flag}" --env "$${env_name}" --project "$${project}" --region "$${region}" --backend-mode "$${backend_mode}"); \
	if [ -n "$${VERTEX_BIFROST_SA:-}" ]; then \
		args+=(--service-account "$${VERTEX_BIFROST_SA}"); \
	fi; \
	bash scripts/cloud/vertex_provision.sh "$${args[@]}"

vertex-models: ## Discover and enable Vertex AI publisher models for ENV into vertex-models.json
	@set -euo pipefail; \
	env_name="$${ENV:-}"; \
	explicit_project="$${PROJECT:-$${VERTEX_PROJECT_ID:-}}"; \
	quota_project="$${VERTEX_QUOTA_PROJECT_ID:-}"; \
	default_region="$${REGION:-us-central1}"; \
	if [ "$${default_region}" = "global" ]; then \
		default_regions="global,us-central1"; \
	else \
		default_regions="global,$${default_region}"; \
	fi; \
	regions="$${VERTEX_REGIONS:-$${default_regions}}"; \
	publishers="$${VERTEX_PUBLISHERS:-google,anthropic,meta,mistralai}"; \
	out_file="$${VERTEX_MODELS_OUT:-vertex-models.json}"; \
	tf_envs_dir="$${TF_ENVS_DIR:-deploy/terraform/envs}"; \
	if [ -z "$${env_name}" ] && [ -z "$${explicit_project}" ]; then \
		echo "usage: make vertex-models ENV=<env> [PROJECT=<gcp-project-id>] [VERTEX_REGIONS=global,us-central1] [VERTEX_MODELS_OUT=vertex-models.json]" >&2; \
		exit 2; \
	fi; \
	project="$${explicit_project}"; \
	sa_project=""; \
	if [ -z "$${project}" ] && [ -n "$${env_name}" ] && [ -r "$${tf_envs_dir}/$${env_name}/backend.hcl" ]; then \
		while IFS= read -r line || [ -n "$${line}" ]; do \
			line="$${line%$$'\r'}"; \
			if [[ "$${line}" =~ ^[[:space:]]*bucket[[:space:]]*=[[:space:]]*\"([a-z][a-z0-9-]{4,28}[a-z0-9])-hugo-tfstate\"[[:space:]]*$$ ]]; then \
				project="$${BASH_REMATCH[1]}"; \
			elif [[ "$${line}" =~ ^[[:space:]]*impersonate_service_account[[:space:]]*=[[:space:]]*\"hugo-installer@([a-z][a-z0-9-]{4,28}[a-z0-9])\.iam\.gserviceaccount\.com\"[[:space:]]*$$ ]]; then \
				sa_project="$${BASH_REMATCH[1]}"; \
			fi; \
		done < "$${tf_envs_dir}/$${env_name}/backend.hcl"; \
		if [ -n "$${project}" ] && [ -n "$${sa_project}" ] && [ "$${project}" != "$${sa_project}" ]; then \
			echo "error: backend.hcl mismatch: bucket project '$${project}' does not match impersonate_service_account project '$${sa_project}'" >&2; \
			exit 2; \
		fi; \
		if [ -z "$${project}" ] && [ -n "$${sa_project}" ]; then \
			project="$${sa_project}"; \
		fi; \
	fi; \
	if [ -z "$${project}" ]; then \
		echo "error: could not determine GCP project; pass PROJECT=<gcp-project-id> or run 'make cloud-init ENV=$${env_name}'" >&2; \
		exit 2; \
	fi; \
	args=(--project "$${project}" --regions "$${regions}" --publishers "$${publishers}" --output "$${out_file}"); \
	if [ -n "$${quota_project}" ]; then \
		args+=(--quota-project "$${quota_project}"); \
	fi; \
	bash scripts/cloud/vertex_models.sh "$${args[@]}"

bifrost-render: ## Render deploy/bifrost/config.tmpl.json + vertex-models.json into Bifrost JSON config
	@set -euo pipefail; \
	template_file="$${BIFROST_CONFIG_TEMPLATE:-deploy/bifrost/config.tmpl.json}"; \
	models_file="$${VERTEX_MODELS_FILE:-$${VERTEX_MODELS_OUT:-vertex-models.json}}"; \
	out_file="$${BIFROST_CONFIG_OUT:-deploy/bifrost/config.rendered.json}"; \
	args=(--template "$${template_file}" --models "$${models_file}" --output "$${out_file}"); \
	if [ -n "$${PROJECT:-$${VERTEX_PROJECT_ID:-}}" ]; then \
		args+=(--project "$${PROJECT:-$${VERTEX_PROJECT_ID:-}}"); \
	fi; \
	if [ -n "$${VERTEX_REGION:-}" ]; then \
		args+=(--region "$${VERTEX_REGION}"); \
	fi; \
	if [ -n "$${GOOGLE_GEMINI_BACKEND_MODE:-}" ]; then \
		args+=(--google-backend-mode "$${GOOGLE_GEMINI_BACKEND_MODE}"); \
	fi; \
	bash scripts/cloud/bifrost_render.sh "$${args[@]}"

vertex: ## Run Vertex model discovery/enablement and render Bifrost Vertex config for ENV
	@$(MAKE) --no-print-directory vertex-models
	@$(MAKE) --no-print-directory bifrost-render

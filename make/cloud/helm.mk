.PHONY: helm-lint helm-values helm-test

helm-lint: ## Lint deploy/helm/hugo and validate rendered manifests with kubeconform -strict
	@set -euo pipefail; \
	helm_bin="$${HELM_BIN:-helm}"; \
	kc_bin="$${KUBECONFORM_BIN:-kubeconform}"; \
	"$${helm_bin}" lint deploy/helm/hugo; \
	"$${helm_bin}" template deploy/helm/hugo | "$${kc_bin}" -strict -ignore-missing-schemas -summary -

helm-values: ## Render values.<env>.yaml from Terraform outputs and dist/release.json
	@set -euo pipefail; \
	env_name="$${ENV:-}"; \
	release_file="$${RELEASE:-dist/release.json}"; \
	if [ -z "$${env_name}" ]; then \
		echo "usage: make helm-values ENV=<env> [RELEASE=dist/release.json] [TF_OUTPUTS=<file>] [OUT=values.<env>.yaml]" >&2; \
		exit 2; \
	fi; \
	args=(--env "$${env_name}" --release "$${release_file}"); \
	if [ -n "$${TF_OUTPUTS:-}" ]; then args+=(--tf-outputs "$${TF_OUTPUTS}"); fi; \
	if [ -n "$${OUT:-}" ]; then args+=(--out "$${OUT}"); fi; \
	if [ -n "$${BIFROST_IMAGE:-}" ]; then args+=(--bifrost-image "$${BIFROST_IMAGE}"); fi; \
	bash scripts/cloud/values.sh "$${args[@]}"

helm-test: ## Run INF-HELM automated test suite
	@bash tests/infra/helm_chart_test.sh

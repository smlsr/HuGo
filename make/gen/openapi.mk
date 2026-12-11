REDOCLY ?= redocly
REDOCLY_VERSION ?= 2.90.0
REDOCLY_CONFIG ?= api/openapi/.redocly.yaml
OPENAPI_SPEC ?= api/openapi/hugo.v1.yaml
OPENAPI_INTERNAL_SPEC ?= api/openapi/internal.yaml

.PHONY: openapi-lint openapi-routes-diff openapi-breaking openapi-sync

openapi-lint: ## Lint OpenAPI documents against HUGO Redocly ruleset (api/openapi/.redocly.yaml)
	@set -euo pipefail; \
	run_redocly() { \
		if command -v "$(REDOCLY)" >/dev/null 2>&1; then \
			"$(REDOCLY)" "$$@"; \
		elif [ "$(REDOCLY)" = "redocly" ] && command -v npx >/dev/null 2>&1; then \
			npx --yes "@redocly/cli@$(REDOCLY_VERSION)" "$$@"; \
		else \
			echo "error: redocly CLI '$(REDOCLY)' not found on PATH" >&2; \
			exit 127; \
		fi; \
	}; \
	if [ "$(OPENAPI_SPEC)" = "api/openapi/hugo.v1.yaml" ]; then \
		run_redocly lint --config $(REDOCLY_CONFIG); \
	else \
		run_redocly lint --config $(REDOCLY_CONFIG) $(OPENAPI_SPEC); \
	fi

openapi-routes-diff: check-go ## Boot HUGO routers with fakes and diff registered Chi routes against OpenAPI
	@$(GO) run ./scripts/openapi/routes_diff.go -spec $(OPENAPI_SPEC) -internal-spec $(OPENAPI_INTERNAL_SPEC)

openapi-breaking: ## Check OpenAPI document for breaking changes against main via oasdiff
	@GO="$(GO)" REDOCLY="$(REDOCLY)" bash scripts/openapi/breaking.sh --spec $(OPENAPI_SPEC)

openapi-sync: check-go ## Enforce OpenAPI contract: lint, gen-check, route diff, breaking check
	@$(MAKE) --no-print-directory openapi-lint
	@$(MAKE) --no-print-directory gen-check
	@$(MAKE) --no-print-directory openapi-routes-diff
	@$(MAKE) --no-print-directory openapi-breaking

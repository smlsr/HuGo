OPENAPI_SPEC ?= api/openapi/hugo.v1.yaml
OPENAPI_INTERNAL_SPEC ?= api/openapi/internal.yaml
CASBIN_POLICY ?= config/casbin/policy.csv
GEN_CHECK_PATHS += api/gen/authz.gen.go

.PHONY: gen-authz openapi-authz-lint

gen: gen-authz

openapi-sync: openapi-authz-lint

gen-authz: check-go ## Generate api/gen/authz.gen.go mapping OpenAPI operationId to Casbin (obj, act)
	@set -euo pipefail; \
	$(GO) run ./scripts/openapi/authz gen \
		-spec $(OPENAPI_SPEC) \
		-internal-spec "$(OPENAPI_INTERNAL_SPEC)" \
		-policy $(CASBIN_POLICY) \
		-out api/gen/authz.gen.go

openapi-authz-lint: check-go ## Lint OpenAPI operations for x-authz / security: [] + x-public-reason against policy.csv
	@$(GO) run ./scripts/openapi/authz lint \
		-spec $(OPENAPI_SPEC) \
		-internal-spec "$(OPENAPI_INTERNAL_SPEC)" \
		-policy $(CASBIN_POLICY)

OAPI_CODEGEN ?= oapi-codegen
REDOCLY ?= redocly
OPENAPI_TYPESCRIPT ?= openapi-typescript
OPENAPI_GENERATOR ?= openapi-generator-cli
DART ?= dart

OPENAPI_SPEC ?= api/openapi/hugo.v1.yaml
OPENAPI_INTERNAL_SPEC ?= api/openapi/internal.yaml
OAPI_CODEGEN_CONFIG ?= api/oapi-codegen.yaml
GEN_CHECK_PATHS += api/gen api/openapi/dist/hugo.external.v1.json api/openapi/dist/hugo.external.v1.yaml api/openapi/dist/hugo.private.v1.json api/openapi/dist/hugo.private.v1.yaml packages/api-client-ts/src packages/hugo_api/lib packages/hugo_api/build.yaml packages/hugo_api/README.md

.PHONY: gen gen-go gen-ts gen-dart gen-openapi-dist gen-check

gen: check-go gen-go gen-ts gen-dart gen-openapi-dist ## Generate Go server, TypeScript client, Dart client, and bundled OpenAPI 3.1 dist specs

gen-go: check-go ## Generate Go Chi strict server, types, and client into api/gen/server.gen.go
	@set -euo pipefail; \
	tmp="$$(mktemp -d)"; \
	trap 'rm -rf "$$tmp"' EXIT; \
	$(REDOCLY) bundle $(OPENAPI_SPEC) -o "$$tmp/hugo.v1.bundled.yaml" >"$$tmp/redocly.log" 2>&1 || { cat "$$tmp/redocly.log" >&2; exit 1; }; \
	mkdir -p api/gen; \
	$(OAPI_CODEGEN) -config $(OAPI_CODEGEN_CONFIG) "$$tmp/hugo.v1.bundled.yaml"; \
	gofmt_bin="$$($(GO) env GOROOT)/bin/gofmt"; \
	if [ ! -x "$$gofmt_bin" ]; then gofmt_bin="gofmt"; fi; \
	"$$gofmt_bin" -w api/gen/server.gen.go

gen-ts: ## Generate TypeScript OpenAPI types into packages/api-client-ts/
	@set -euo pipefail; \
	tmp="$$(mktemp -d)"; \
	trap 'rm -rf "$$tmp"' EXIT; \
	mkdir -p packages/api-client-ts/src; \
	$(OPENAPI_TYPESCRIPT) $(OPENAPI_SPEC) -o packages/api-client-ts/src/schema.gen.ts >"$$tmp/ts.log" 2>&1 || { cat "$$tmp/ts.log" >&2; exit 1; }

gen-dart: ## Generate Dart (dio) client into packages/hugo_api/
	@set -euo pipefail; \
	repo_root="$$(pwd)"; \
	tmp="$$(mktemp -d)"; \
	trap 'rm -rf "$$tmp"' EXIT; \
	$(REDOCLY) bundle $(OPENAPI_SPEC) -o "$$tmp/hugo.v1.bundled.yaml" >"$$tmp/redocly.log" 2>&1 || { cat "$$tmp/redocly.log" >&2; exit 1; }; \
	rm -rf "$$repo_root/packages/hugo_api/lib/hugo_api.dart" "$$repo_root/packages/hugo_api/lib/src" "$$repo_root/packages/hugo_api/build.yaml" "$$repo_root/packages/hugo_api/README.md" "$$repo_root/packages/hugo_api/.openapi-generator"; \
	(cd "$$tmp" && $(OPENAPI_GENERATOR) generate \
		-i "$$tmp/hugo.v1.bundled.yaml" \
		-g dart-dio \
		-o "$$repo_root/packages/hugo_api" \
		--global-property=apiTests=false,modelTests=false,apiDocs=false,modelDocs=false \
		--additional-properties=pubName=hugo_api,pubVersion=0.1.0,pubLibrary=hugo_api,serializationLibrary=json_serializable) >"$$tmp/dart-gen.log" 2>&1 || { cat "$$tmp/dart-gen.log" >&2; exit 1; }; \
	rm -rf "$$repo_root/packages/hugo_api/.openapi-generator"; \
	(cd "$$repo_root/packages/hugo_api" && \
		if [ -f pubspec.lock ]; then \
			$(DART) pub get --enforce-lockfile; \
		else \
			$(DART) pub get; \
		fi && \
		$(DART) run tool/postgen.dart && \
		$(DART) run build_runner build --delete-conflicting-outputs) >"$$tmp/dart-build.log" 2>&1 || { cat "$$tmp/dart-build.log" >&2; exit 1; }

gen-openapi-dist: check-go ## Bundle standalone external and private OpenAPI 3.1 specs into api/openapi/dist/
	@set -euo pipefail; \
	tmp="$$(mktemp -d)"; \
	trap 'rm -rf "$$tmp"' EXIT; \
	$(REDOCLY) bundle $(OPENAPI_SPEC) -o "$$tmp/hugo.v1.bundled.yaml" >"$$tmp/redocly.log" 2>&1 || { cat "$$tmp/redocly.log" >&2; exit 1; }; \
	$(GO) run ./scripts/openapi/bundle -primary "$$tmp/hugo.v1.bundled.yaml" -internal $(OPENAPI_INTERNAL_SPEC) -out-dir api/openapi/dist

gen-check: check-go ## Run code generators and fail if any generated file changed or tree is dirty
	@set -euo pipefail; \
	export LC_ALL=C; \
	tmp="$$(mktemp -d)"; \
	trap 'rm -rf "$$tmp"' EXIT; \
	snapshot() { \
		{ \
			git ls-files --cached --others --exclude-standard -- $(GEN_CHECK_PATHS) | sort -u | while IFS= read -r f; do \
				if [ ! -f "$$f" ]; then printf '%s\tMISSING\n' "$$f"; fi; \
			done; \
			git ls-files --cached --others --exclude-standard -- $(GEN_CHECK_PATHS) | sort -u | while IFS= read -r f; do \
				if [ -f "$$f" ]; then printf '%s\0' "$$f"; fi; \
			done | xargs -0 -r sha256sum | awk '{print $$2 "\t" $$1}'; \
		} | sort; \
	}; \
	snapshot > "$$tmp/before.sha256"; \
	$(MAKE) --no-print-directory gen; \
	snapshot > "$$tmp/after.sha256"; \
	{ \
		comm -3 "$$tmp/before.sha256" "$$tmp/after.sha256" | sed 's/^[[:blank:]]*//' | cut -f1; \
		git status --porcelain -- $(GEN_CHECK_PATHS) | cut -c4- | sed 's/.* -> //'; \
	} | sort -u > "$$tmp/dirty.txt"; \
	if [ -s "$$tmp/dirty.txt" ]; then \
		echo "gen-check failed: generated files are out of date or hand-edited (run 'make gen'):" >&2; \
		sed 's/^/  /' "$$tmp/dirty.txt" >&2; \
		exit 1; \
	fi

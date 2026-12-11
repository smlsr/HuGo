ASYNCAPI_SPEC ?= api/asyncapi/events.v1.yaml
GEN_CHECK_PATHS += api/gen/events.gen.go packages/api-client-ts/src/events.gen.ts packages/hugo_api/lib/events.gen.dart

.PHONY: gen-events

gen: gen-events

gen-events: check-go ## Generate Go, TypeScript, and Dart event types from api/asyncapi/events.v1.yaml
	@set -euo pipefail; \
	$(GO) run ./scripts/events/gen.go \
		--spec $(ASYNCAPI_SPEC) \
		--go-out api/gen/events.gen.go \
		--ts-out packages/api-client-ts/src/events.gen.ts \
		--dart-out packages/hugo_api/lib/events.gen.dart; \
	gofmt_bin="$$($(GO) env GOROOT)/bin/gofmt"; \
	if [ ! -x "$$gofmt_bin" ]; then gofmt_bin="gofmt"; fi; \
	"$$gofmt_bin" -w api/gen/events.gen.go

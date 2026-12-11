# Local OpenTelemetry collector buildinfo wiring, output dir prep, and verification (INF-COMPOSE-OTEL).
OTEL_DIR ?= .local/otel
OTEL_SPEC ?= docs/spec/OBSERVABILITY.md
OTEL_REQUIRED_INSTRUMENTS ?=

ifeq ($(origin _HUGO_STACK_BUILDINFO_LOAD), undefined)
_HUGO_STACK_BUILDINFO_LOAD = $(eval _HUGO_STACK_BUILDINFO := $$(shell scripts/buildinfo.sh --env))$(eval _HUGO_STACK_BUILDINFO_LOAD :=)

up down logs: export HUGO_BUILD_VERSION = $(_HUGO_STACK_BUILDINFO_LOAD)$(patsubst VERSION=%,%,$(filter VERSION=%,$(_HUGO_STACK_BUILDINFO)))
up down logs: export HUGO_BUILD_BASE_VERSION = $(_HUGO_STACK_BUILDINFO_LOAD)$(patsubst BASE_VERSION=%,%,$(filter BASE_VERSION=%,$(_HUGO_STACK_BUILDINFO)))
up down logs: export HUGO_BUILD_NUMBER = $(_HUGO_STACK_BUILDINFO_LOAD)$(patsubst BUILD_NUMBER=%,%,$(filter BUILD_NUMBER=%,$(_HUGO_STACK_BUILDINFO)))
up down logs: export HUGO_BUILD_COMMIT_HASH = $(_HUGO_STACK_BUILDINFO_LOAD)$(patsubst COMMIT_HASH=%,%,$(filter COMMIT_HASH=%,$(_HUGO_STACK_BUILDINFO)))
up down logs: export HUGO_BUILD_DATE = $(_HUGO_STACK_BUILDINFO_LOAD)$(patsubst BUILD_DATE=%,%,$(filter BUILD_DATE=%,$(_HUGO_STACK_BUILDINFO)))
endif

.PHONY: _otel-prepare-dir verify-otel

_otel-prepare-dir:
	@mkdir -p "$(OTEL_DIR)"
	@chmod 0777 "$(OTEL_DIR)" 2>/dev/null || true

up: _otel-prepare-dir

verify-otel: ## Assert OTel file exporter instruments match docs/spec/OBSERVABILITY.md and make version
	@set -euo pipefail; \
	ver="$$(scripts/buildinfo.sh --version)"; \
	req_args=(); \
	for inst in $(OTEL_REQUIRED_INSTRUMENTS); do \
		req_args+=(--require "$$inst"); \
	done; \
	python3 scripts/stack/otel_assert.py \
		--dir "$(OTEL_DIR)" \
		--spec "$(OTEL_SPEC)" \
		--expected-version "$$ver" \
		$${req_args[@]+"$${req_args[@]}"}

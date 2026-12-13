# Parity, security isolation, prompt-injection, and load verification suites
# (Tickets: RUN-PARITY, VER-ISOLATION, VER-INJECTION, VER-LOAD).

.PHONY: test-parity test-isolation test-injection test-security test-load

test-parity: check-go ## Run host-to-companion API parity suite (RUN-PARITY; supports HUGO_STACK_URL)
	@GO="$(GO)" $(GO) test -race ./tests/parity/...

test-isolation: check-go ## Run cross-tenant isolation & Casbin RBAC matrix suite (VER-ISOLATION; supports HUGO_STACK_URL)
	@GO="$(GO)" $(GO) test -race ./tests/security/isolation/...

test-injection: check-go ## Run prompt-injection, secret non-echo & untrusted-surface suite (VER-INJECTION; supports HUGO_STACK_URL)
	@GO="$(GO)" $(GO) test -race ./tests/security/injection/...

test-security: check-go ## Run all Go security verification suites (isolation + injection)
	@GO="$(GO)" $(GO) test -race ./tests/security/...

test-load: check-go ## Run hermetic Go load/soak harness (set K6=1 to also execute k6 scripts against HUGO_STACK_URL)
	@set -euo pipefail; \
	ver="$${HUGO_VERSION:-$$(bash scripts/buildinfo.sh --version)}"; \
	if [ "$${K6:-0}" = "1" ] || [ -n "$${HUGO_LOAD_RESULTS_DIR:-}" ]; then \
		out_dir="$${HUGO_LOAD_RESULTS_DIR:-tests/plan/results/$${ver}/load}"; \
		mkdir -p "$${out_dir}"; \
		GO="$(GO)" HUGO_VERSION="$${ver}" HUGO_LOAD_RESULTS_DIR="$${out_dir}" $(GO) test -race ./tests/load/...; \
		if [ "$${K6:-0}" = "1" ]; then \
			HUGO_VERSION="$${ver}" HUGO_LOAD_RESULTS_DIR="$${out_dir}" k6 run tests/load/tunnel.js && \
			HUGO_VERSION="$${ver}" HUGO_LOAD_RESULTS_DIR="$${out_dir}" k6 run tests/load/stream.js && \
			HUGO_VERSION="$${ver}" HUGO_LOAD_RESULTS_DIR="$${out_dir}" k6 run tests/load/inference.js; \
		fi; \
	else \
		GO="$(GO)" HUGO_VERSION="$${ver}" $(GO) test -race ./tests/load/...; \
	fi

TESTPLAN_PYTHON ?= python3
TESTPLAN_RUNNER := tests/plan/runner/run.py
TESTPLAN_COVERAGE := scripts/testplan/coverage.py
TESTPLAN_MATRIX ?= tests/plan/runner/matrix.yaml
TESTPLAN_RESULTS_DIR ?= tests/plan/results
TESTPLAN_ALLOW_UNIMPLEMENTED ?= 0
TESTPLAN_FAIL_FAST ?= 0
TESTPLAN_DRY_RUN ?= 0
TESTPLAN_ARGS ?=
COVERAGE_ARGS ?=

.PHONY: test-plan test test-all test-coverage

test-plan: ## List test-plan facets, commands, execution cadence, and catalog counts
	@$(TESTPLAN_PYTHON) $(TESTPLAN_RUNNER) --matrix "$(TESTPLAN_MATRIX)" list $(TESTPLAN_ARGS)

test: check-go ## Run Go unit tests (default) or one test-plan facet (FACET=<name> [ENV=])
	@set -euo pipefail; \
	facet="$(strip $(FACET))"; \
	if [ -z "$$facet" ]; then \
		if [ -n "$$(find . $(GO_FIND_PRUNE) -o -type f -name '*.go' -print)" ]; then \
			GO="$(GO)" $(GO) test ./...; \
		fi; \
	else \
		cmd=($(TESTPLAN_PYTHON) $(TESTPLAN_RUNNER) --matrix "$(TESTPLAN_MATRIX)" run --facet "$$facet"); \
		if [ -n "$(strip $(ENV))" ]; then cmd+=(--env "$(strip $(ENV))"); fi; \
		if [ "$(TESTPLAN_DRY_RUN)" = "1" ]; then cmd+=(--dry-run); fi; \
		if [ -n "$(strip $(TESTPLAN_ARGS))" ]; then \
			read -r -a extra_args <<<"$(TESTPLAN_ARGS)"; \
			cmd+=("$${extra_args[@]}"); \
		fi; \
		"$${cmd[@]}"; \
	fi

test-all: ## Run every test-plan facet in order -> tests/plan/results/<version>/summary.json
	@set -euo pipefail; \
	cmd=($(TESTPLAN_PYTHON) $(TESTPLAN_RUNNER) --matrix "$(TESTPLAN_MATRIX)" all --results-dir "$(TESTPLAN_RESULTS_DIR)"); \
	if [ -n "$(strip $(ENV))" ]; then cmd+=(--env "$(strip $(ENV))"); fi; \
	if [ -n "$(strip $(FACETS))" ]; then cmd+=(--facets "$(strip $(FACETS))"); fi; \
	if [ "$(TESTPLAN_ALLOW_UNIMPLEMENTED)" = "1" ]; then cmd+=(--allow-unimplemented); fi; \
	if [ "$(TESTPLAN_FAIL_FAST)" = "1" ]; then cmd+=(--fail-fast); fi; \
	if [ "$(TESTPLAN_DRY_RUN)" = "1" ]; then cmd+=(--dry-run); fi; \
	if [ -n "$(strip $(TESTPLAN_ARGS))" ]; then \
		read -r -a extra_args <<<"$(TESTPLAN_ARGS)"; \
		cmd+=("$${extra_args[@]}"); \
	fi; \
	"$${cmd[@]}"

test-coverage: ## Check ticket AC coverage against tests and catalogs ([TICKET=<id>] [MERGED=1])
	@set -euo pipefail; \
	cmd=($(TESTPLAN_PYTHON) $(TESTPLAN_COVERAGE)); \
	if [ -n "$(strip $(TICKET))" ]; then cmd+=(--ticket "$(strip $(TICKET))"); fi; \
	if [ "$(MERGED)" = "1" ]; then cmd+=(--merged-only); fi; \
	if [ -n "$(strip $(COVERAGE_ARGS))" ]; then \
		read -r -a extra_args <<<"$(COVERAGE_ARGS)"; \
		cmd+=("$${extra_args[@]}"); \
	fi; \
	"$${cmd[@]}"

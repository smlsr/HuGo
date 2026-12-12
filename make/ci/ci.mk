CI_BUDGET ?= 600
CI_BASE ?=
ALL ?= 0
SEGMENTS ?=

.PHONY: hooks ci-local ci-fast ci-affected integration-train

hooks: ## Configure repo-local git hooksPath to .githooks when supported
	@bash scripts/ci/install-hooks.sh

ci-affected: ## Print CI segments affected by changes against origin/main
	@CI_BASE="$(CI_BASE)" bash scripts/ci/affected.sh

ci-local: hooks ## Run lint, unit, and contract checks for affected CI segments in parallel (ALL=1 for all)
	@GO="$(GO)" CI_BUDGET="$(CI_BUDGET)" CI_BASE="$(CI_BASE)" CI_ALL="$(ALL)" CI_SEGMENTS="$(SEGMENTS)" \
		bash scripts/ci/run.sh --mode full

ci-fast: ## Run lint and unit checks only for affected CI segments in parallel (ALL=1 for all)
	@GO="$(GO)" CI_BUDGET="$(CI_BUDGET)" CI_BASE="$(CI_BASE)" CI_ALL="$(ALL)" CI_SEGMENTS="$(SEGMENTS)" \
		bash scripts/ci/run.sh --mode fast

integration-train: hooks ## Build a local integration-train branch from BRANCHES="t/ID-a t/ID-b ..."
	@if [ -z "$(BRANCHES)" ]; then \
		echo "usage: make integration-train BRANCHES=\"t/ID-a t/ID-b t/ID-c t/ID-d t/ID-e\""; \
		exit 2; \
	fi
	@bash scripts/ci/build-integration-train.sh $(BRANCHES)

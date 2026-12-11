CI_BUDGET ?= 600
CI_BASE ?=
ALL ?= 0
SEGMENTS ?=

.PHONY: ci-local ci-fast ci-affected

ci-affected: ## Print CI segments affected by changes against origin/main
	@CI_BASE="$(CI_BASE)" bash scripts/ci/affected.sh

ci-local: ## Run lint, unit, and contract checks for affected CI segments in parallel (ALL=1 for all)
	@GO="$(GO)" CI_BUDGET="$(CI_BUDGET)" CI_BASE="$(CI_BASE)" CI_ALL="$(ALL)" CI_SEGMENTS="$(SEGMENTS)" \
		bash scripts/ci/run.sh --mode full

ci-fast: ## Run lint and unit checks only for affected CI segments in parallel (ALL=1 for all)
	@GO="$(GO)" CI_BUDGET="$(CI_BUDGET)" CI_BASE="$(CI_BASE)" CI_ALL="$(ALL)" CI_SEGMENTS="$(SEGMENTS)" \
		bash scripts/ci/run.sh --mode fast

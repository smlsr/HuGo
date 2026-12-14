CI_BUDGET ?= 600
CI_BASE ?=
ALL ?= 0
SEGMENTS ?=
FORCE ?= 0
CI_FORCE ?= $(FORCE)

.PHONY: hooks ci-local ci-retry ci-resume ci-fast ci-affected integration-train

# Auto-install .githooks/pre-push on common developer/agent entrypoints (CR-040).
# Prerequisite-only rules wire `hooks` without overriding target recipes.
fmt: hooks
lint: hooks
gen: hooks
verify: hooks

hooks: ## Configure repo-local git hooksPath to .githooks
	@bash scripts/ci/install-hooks.sh

ci-affected: ## Print CI segments affected by changes against origin/main
	@CI_BASE="$(CI_BASE)" bash scripts/ci/affected.sh

ci-local: hooks ## Run resumable lint, unit, and contract checks for affected CI segments in parallel (ALL=1 for all, FORCE=1 for full rerun)
	@GO="$(GO)" CI_BUDGET="$(CI_BUDGET)" CI_BASE="$(CI_BASE)" CI_ALL="$(ALL)" CI_SEGMENTS="$(SEGMENTS)" CI_FORCE="$(CI_FORCE)" \
		bash scripts/ci/run.sh --mode full

ci-retry: ci-local ## Alias for ci-local: skip cached passing steps, re-run failed/changed steps, and continue unrun steps
ci-resume: ci-local ## Alias for ci-local: resume local CI from .hugo-ci-local-state.json (FORCE=1 for clean full rerun)

ci-fast: hooks ## Run resumable lint and unit checks only for affected CI segments in parallel (ALL=1 for all, FORCE=1 for full rerun)
	@GO="$(GO)" CI_BUDGET="$(CI_BUDGET)" CI_BASE="$(CI_BASE)" CI_ALL="$(ALL)" CI_SEGMENTS="$(SEGMENTS)" CI_FORCE="$(CI_FORCE)" \
		bash scripts/ci/run.sh --mode fast

integration-train: hooks ## Build a local integration-train branch from BRANCHES="t/ID-a t/ID-b ..."
	@if [ -z "$(BRANCHES)" ]; then \
		echo "usage: make integration-train BRANCHES=\"t/ID-a t/ID-b t/ID-c t/ID-d t/ID-e\""; \
		exit 2; \
	fi
	@bash scripts/ci/build-integration-train.sh $(BRANCHES)

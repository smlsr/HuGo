.PHONY: release-status release-cut release-notes

release-status: ## Show merged and remaining ticket counts across releases/R0.yaml..R5.yaml
	@set -eu; \
	set -- --status; \
	if [ -n "$(R)" ]; then set -- "$$@" --release "$(R)"; fi; \
	if [ -n "$(RELEASE_REPO)" ]; then set -- "$$@" --repo "$(RELEASE_REPO)"; fi; \
	if [ -n "$(RELEASE_MANIFESTS_DIR)" ]; then set -- "$$@" --manifests-dir "$(RELEASE_MANIFESTS_DIR)"; fi; \
	if [ -n "$(RELEASE_REF)" ]; then set -- "$$@" --ref "$(RELEASE_REF)"; fi; \
	bash scripts/release/cut.sh "$$@"

release-cut: ## Verify tickets merged and gates green for R=<id>, tag v<version>, write releases/<R>.lock.json
	@set -eu; \
	if [ -z "$(R)" ]; then \
		echo "usage: make release-cut R=R1" >&2; \
		exit 2; \
	fi; \
	set -- --release "$(R)"; \
	if [ -n "$(RELEASE_REPO)" ]; then set -- "$$@" --repo "$(RELEASE_REPO)"; fi; \
	if [ -n "$(RELEASE_MANIFESTS_DIR)" ]; then set -- "$$@" --manifests-dir "$(RELEASE_MANIFESTS_DIR)"; fi; \
	if [ -n "$(RELEASE_REF)" ]; then set -- "$$@" --ref "$(RELEASE_REF)"; fi; \
	if [ "$(DRY_RUN)" = "1" ]; then set -- "$$@" --dry-run; fi; \
	bash scripts/release/cut.sh "$$@"

release-notes: ## Build Markdown release notes for R=<id> from HUGO/tickets/HUGO_TICKETS.json releaseNotes
	@set -eu; \
	if [ -z "$(R)" ]; then \
		echo "usage: make release-notes R=R1" >&2; \
		exit 2; \
	fi; \
	set -- --release "$(R)"; \
	if [ -n "$(RELEASE_REPO)" ]; then set -- "$$@" --repo "$(RELEASE_REPO)"; fi; \
	if [ -n "$(RELEASE_MANIFESTS_DIR)" ]; then set -- "$$@" --manifests-dir "$(RELEASE_MANIFESTS_DIR)"; fi; \
	if [ -n "$(RELEASE_PACK_JSON)" ]; then set -- "$$@" --pack-json "$(RELEASE_PACK_JSON)"; fi; \
	if [ -n "$(AUDIENCE)" ]; then set -- "$$@" --audience "$(AUDIENCE)"; fi; \
	if [ -n "$(VISIBILITY)" ]; then set -- "$$@" --visibility "$(VISIBILITY)"; fi; \
	if [ -n "$(OUT)" ]; then set -- "$$@" --out "$(OUT)"; fi; \
	bash scripts/release/notes.sh "$$@"

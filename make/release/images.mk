.PHONY: images

images: ## Build HUGO container images (local daemon; PUSH=1 pushes multi-arch by digest, signs, writes dist/release.json)
	@set -euo pipefail; \
	push_val="$(PUSH)"; \
	push_val="$${push_val:-0}"; \
	out_file="$(RELEASE_JSON)"; \
	out_file="$${out_file:-dist/release.json}"; \
	args=(--out "$$out_file"); \
	if [ "$$push_val" = "1" ]; then \
		args+=(--push); \
	elif [ "$$push_val" != "0" ]; then \
		echo "error: PUSH must be 0 or 1 (got '$$push_val')" >&2; \
		exit 2; \
	fi; \
	if [ -n "$(IMAGES)" ]; then args+=(--images "$(IMAGES)"); fi; \
	if [ -n "$(IMAGE_REPO)" ]; then args+=(--repo "$(IMAGE_REPO)"); fi; \
	if [ -n "$(PROJECT)" ]; then args+=(--project "$(PROJECT)"); fi; \
	if [ -n "$(REGION)" ]; then args+=(--region "$(REGION)"); fi; \
	if [ -n "$(AR_REPO)" ]; then args+=(--ar-repo "$(AR_REPO)"); fi; \
	if [ -n "$(PLATFORMS)" ]; then args+=(--platforms "$(PLATFORMS)"); fi; \
	bash scripts/release/images.sh "$${args[@]}"; \
	if [ "$$push_val" = "1" ] && [ "$(SKIP_INDEX)" != "1" ]; then \
		if [ -n "$(RELEASE_BUCKET)" ]; then \
			bash scripts/release/index.sh --file "$$out_file" --bucket "$(RELEASE_BUCKET)"; \
		elif [ -n "$(RELEASE_INDEX_LOCAL_DIR)" ]; then \
			bash scripts/release/index.sh --file "$$out_file" --local-dir "$(RELEASE_INDEX_LOCAL_DIR)"; \
		fi; \
	fi

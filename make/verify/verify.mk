VERIFY_OUT_DIR ?= verification
VERIFY_CASES_DIR ?= tests/plan/cases/api
VERIFY_USERS_FILE ?= fixtures/data/idp/users.yaml
PW_PROJECT ?= chromium
PW_ALL_BROWSERS ?= 0
PW_SPEC ?=
PW_ARGS ?=
FLUTTER_ARGS ?=
VERIFY_ARGS ?=
VERIFY_ALLOW_PLANNED ?= 0
VERIFY_DATA_JSON ?=
VERIFY_SKIP_PLAYWRIGHT ?= 0
VERIFY_SKIP_API ?= 0
VERIFY_SKIP_CLEAN_LOGS ?= 0
VERIFY_CLEAN_LOGS_ALLOWLIST_FILE ?=
VERIFY_CLEAN_LOGS_ARGS ?=

.PHONY: verify verify-smoke verify-clean-logs verify-live-companion verify-live-companion-gcp

verify-live-companion: ## Run stored 0- LIVE E2E individual-account Companion + HuGo Inference AUTO test (HUGO_BASE_URL=https://hugoai.smldev.net)
	@bash scripts/verify-live-companion-e2e.sh

verify-live-companion-gcp: ## Submit 0- LIVE Companion E2E to GCP Cloud Build (E2_HIGHCPU_32 in hugo-517401) and archive artifacts to GCS
	@bash scripts/cloud/gcp-live-companion-e2e.sh

verify-clean-logs: ## Run clean-log verification gate across Compose + OTel file logs or Cloud Logging
	@set -euo pipefail; \
	env_name="$(ENV)"; \
	if [ -z "$$env_name" ]; then env_name="$${HUGO_ENV:-local}"; fi; \
	cmd=(python3 scripts/stack/clean_logs_check.py --env="$$env_name"); \
	if [ -n "$(VERIFY_CLEAN_LOGS_ALLOWLIST_FILE)" ]; then \
		cmd+=(--allowlist-file="$(VERIFY_CLEAN_LOGS_ALLOWLIST_FILE)"); \
	fi; \
	if [ -n "$(VERIFY_CLEAN_LOGS_ARGS)" ]; then \
		read -r -a extra_clean_args <<<"$(VERIFY_CLEAN_LOGS_ARGS)"; \
		cmd+=("$${extra_clean_args[@]}"); \
	fi; \
	ENV="$$env_name" HUGO_ENV="$$env_name" "$${cmd[@]}"

verify-smoke: check-go ## Run smoke verification (all 11 seeded persona logins + ingress/IdP checks) -> verification/report.{json,html}
	@set -euo pipefail; \
	env_name="$(ENV)"; \
	if [ -z "$$env_name" ]; then env_name="$${HUGO_ENV:-local}"; fi; \
	base_url="$${HUGO_BASE_URL:-}"; \
	if [ -z "$$base_url" ] && [ -f "config/$${env_name}.env" ]; then \
		base_url="$$(awk -F= '/^HUGO_BASE_URL=/{sub(/^[^=]*=/, ""); gsub(/^["'\'']|["'\'']$$/, ""); print; exit}' "config/$${env_name}.env")"; \
	fi; \
	base_url="$${base_url:-https://hugo.localtest.me}"; \
	out_dir="$(VERIFY_OUT_DIR)"; \
	case "$$out_dir" in /*) ;; *) out_dir="$(CURDIR)/$$out_dir" ;; esac; \
	mkdir -p "$$out_dir"; \
	pw_json="$$out_dir/.playwright-results.json"; \
	pw_artifacts="$$out_dir/.playwright-artifacts"; \
	rm -rf "$$pw_json" "$$pw_artifacts" "$$out_dir/screenshots"; \
	pw_rc=0; \
	pw_unsharded=-1; \
	if [ "$(VERIFY_SKIP_PLAYWRIGHT)" != "1" ]; then \
		pw_base_args=(smoke.spec.ts); \
		if [ "$(PW_ALL_BROWSERS)" != "1" ] && [ -n "$(PW_PROJECT)" ]; then \
			pw_base_args+=(--project="$(PW_PROJECT)"); \
		fi; \
		if [ -n "$(PW_ARGS)" ]; then \
			read -r -a extra_pw_args <<<"$(PW_ARGS)"; \
			pw_base_args+=("$${extra_pw_args[@]}"); \
		fi; \
		if [ -n "$(SHARD)" ]; then \
			pw_list_out="$$(SHARD= HUGO_ENV="$$env_name" HUGO_BASE_URL="$$base_url" pnpm --filter playwright run list "$${pw_base_args[@]}" 2>/dev/null || true)"; \
			pw_unsharded="$$(printf '%s\n' "$$pw_list_out" | awk '/^Total: /{print $$2; exit}')"; \
			pw_unsharded="$${pw_unsharded:-0}"; \
		fi; \
		pw_cmd=(pnpm --filter playwright run e2e "$${pw_base_args[@]}"); \
		if [ -n "$(SHARD)" ]; then \
			pw_cmd+=(--shard="$(SHARD)" --pass-with-no-tests); \
		fi; \
		HUGO_ENV="$$env_name" \
		HUGO_BASE_URL="$$base_url" \
		PLAYWRIGHT_JSON_OUTPUT="$$pw_json" \
		PLAYWRIGHT_ARTIFACTS_DIR="$$pw_artifacts" \
			"$${pw_cmd[@]}" || pw_rc=$$?; \
	fi; \
	verify_cmd=($(GO) run -ldflags "$(BUILDINFO)" ./tests/harness/cmd/verify \
		--mode=smoke \
		--env="$$env_name" \
		--base-url="$$base_url" \
		--shard="$(SHARD)" \
		--out-dir="$$out_dir" \
		--users-file="$(VERIFY_USERS_FILE)" \
		--playwright-exit-code="$$pw_rc" \
		--playwright-unsharded-total="$$pw_unsharded"); \
	if [ "$(VERIFY_SKIP_PLAYWRIGHT)" != "1" ]; then \
		verify_cmd+=(--playwright-json="$$pw_json"); \
	fi; \
	if [ "$(VERIFY_SKIP_API)" = "1" ]; then \
		verify_cmd+=(--skip-api); \
	fi; \
	if [ -n "$(VERIFY_DATA_JSON)" ]; then \
		verify_cmd+=(--data-json="$(VERIFY_DATA_JSON)"); \
	fi; \
	if [ -n "$(VERIFY_ARGS)" ]; then \
		read -r -a extra_verify_args <<<"$(VERIFY_ARGS)"; \
		verify_cmd+=("$${extra_verify_args[@]}"); \
	fi; \
	verify_rc=0; \
	HUGO_ENV="$$env_name" HUGO_BASE_URL="$$base_url" "$${verify_cmd[@]}" || verify_rc=$$?; \
	clean_logs_rc=0; \
	if [ "$(VERIFY_SKIP_CLEAN_LOGS)" != "1" ] && [ -z "$(AREA)" ] && [ -z "$(SHARD)" ]; then \
		clean_cmd=(python3 scripts/stack/clean_logs_check.py --env="$$env_name" --verify-report="$$out_dir/report.json"); \
		if [ -n "$(VERIFY_CLEAN_LOGS_ALLOWLIST_FILE)" ]; then \
			clean_cmd+=(--allowlist-file="$(VERIFY_CLEAN_LOGS_ALLOWLIST_FILE)"); \
		fi; \
		if [ -n "$(VERIFY_CLEAN_LOGS_ARGS)" ]; then \
			read -r -a extra_clean_args <<<"$(VERIFY_CLEAN_LOGS_ARGS)"; \
			clean_cmd+=("$${extra_clean_args[@]}"); \
		fi; \
		ENV="$$env_name" HUGO_ENV="$$env_name" HUGO_BASE_URL="$$base_url" "$${clean_cmd[@]}" || clean_logs_rc=$$?; \
	fi; \
	rm -rf "$$pw_json" "$$pw_artifacts"; \
	if [ "$$verify_rc" -ne 0 ]; then exit "$$verify_rc"; fi; \
	exit "$$clean_logs_rc"

verify: check-go ## Run full verification suite [ENV=] [AREA=web|api|data|flutter|<tag>] [SHARD=i/n] -> verification/report.{json,html}
	@set -euo pipefail; \
	env_name="$(ENV)"; \
	if [ -z "$$env_name" ]; then env_name="$${HUGO_ENV:-local}"; fi; \
	area_name="$$(printf '%s' "$(AREA)" | tr '[:upper:]' '[:lower:]')"; \
	if [ "$$area_name" = "flutter" ]; then \
		if [ ! -f "tests/flutter/cases.yaml" ] || [ ! -f "tests/flutter/run.sh" ]; then \
			echo "verify: AREA=flutter requires tests/flutter/cases.yaml and tests/flutter/run.sh" >&2; \
			exit 1; \
		fi; \
	fi; \
	base_url="$${HUGO_BASE_URL:-}"; \
	if [ -z "$$base_url" ] && [ -f "config/$${env_name}.env" ]; then \
		base_url="$$(awk -F= '/^HUGO_BASE_URL=/{sub(/^[^=]*=/, ""); gsub(/^["'\'']|["'\'']$$/, ""); print; exit}' "config/$${env_name}.env")"; \
	fi; \
	base_url="$${base_url:-https://hugo.localtest.me}"; \
	out_dir="$(VERIFY_OUT_DIR)"; \
	case "$$out_dir" in /*) ;; *) out_dir="$(CURDIR)/$$out_dir" ;; esac; \
	mkdir -p "$$out_dir"; \
	pw_json="$$out_dir/.playwright-results.json"; \
	pw_artifacts="$$out_dir/.playwright-artifacts"; \
	flutter_json="$$out_dir/.flutter-results.json"; \
	rm -rf "$$pw_json" "$$pw_artifacts" "$$flutter_json" "$$out_dir/screenshots"; \
	run_pw=1; \
	if [ "$(VERIFY_SKIP_PLAYWRIGHT)" = "1" ] || [ "$$area_name" = "api" ] || [ "$$area_name" = "data" ] || [ "$$area_name" = "flutter" ]; then \
		run_pw=0; \
	fi; \
	pw_rc=0; \
	pw_unsharded=-1; \
	flutter_rc=0; \
	if [ "$$area_name" = "flutter" ]; then \
		flutter_cmd=(bash tests/flutter/run.sh \
			--env="$$env_name" \
			--base-url="$$base_url" \
			--out-dir="$$out_dir" \
			--results-json="$$flutter_json" \
			--screenshots-dir="$$out_dir/screenshots"); \
		if [ -n "$(SHARD)" ]; then \
			flutter_cmd+=(--shard="$(SHARD)"); \
		fi; \
		if [ -n "$(FLUTTER_ARGS)" ]; then \
			read -r -a extra_flutter_args <<<"$(FLUTTER_ARGS)"; \
			flutter_cmd+=("$${extra_flutter_args[@]}"); \
		fi; \
		HUGO_ENV="$$env_name" HUGO_BASE_URL="$$base_url" "$${flutter_cmd[@]}" || flutter_rc=$$?; \
	fi; \
	if [ "$$run_pw" = "1" ]; then \
		pw_base_args=(); \
		if [ -n "$(PW_SPEC)" ]; then \
			pw_base_args+=("$(PW_SPEC)"); \
		fi; \
		if [ "$(PW_ALL_BROWSERS)" != "1" ] && [ -n "$(PW_PROJECT)" ]; then \
			pw_base_args+=(--project="$(PW_PROJECT)"); \
		fi; \
		if [ -n "$$area_name" ] && [ "$$area_name" != "web" ] && [ "$$area_name" != "all" ]; then \
			pw_base_args+=(--grep="$$area_name"); \
		fi; \
		if [ -n "$(PW_ARGS)" ]; then \
			read -r -a extra_pw_args <<<"$(PW_ARGS)"; \
			pw_base_args+=("$${extra_pw_args[@]}"); \
		fi; \
		if [ -n "$(SHARD)" ]; then \
			pw_list_out="$$(SHARD= HUGO_ENV="$$env_name" HUGO_BASE_URL="$$base_url" pnpm --filter playwright run list "$${pw_base_args[@]}" 2>/dev/null || true)"; \
			pw_unsharded="$$(printf '%s\n' "$$pw_list_out" | awk '/^Total: /{print $$2; exit}')"; \
			pw_unsharded="$${pw_unsharded:-0}"; \
		fi; \
		pw_cmd=(pnpm --filter playwright run e2e "$${pw_base_args[@]}"); \
		if [ -n "$(SHARD)" ]; then \
			pw_cmd+=(--shard="$(SHARD)" --pass-with-no-tests); \
		elif [ -n "$$area_name" ] && [ "$$area_name" != "web" ] && [ "$$area_name" != "all" ]; then \
			pw_cmd+=(--pass-with-no-tests); \
		fi; \
		HUGO_ENV="$$env_name" \
		HUGO_BASE_URL="$$base_url" \
		PLAYWRIGHT_JSON_OUTPUT="$$pw_json" \
		PLAYWRIGHT_ARTIFACTS_DIR="$$pw_artifacts" \
			"$${pw_cmd[@]}" || pw_rc=$$?; \
	fi; \
	verify_shard="$(SHARD)"; \
	if [ "$$area_name" = "flutter" ]; then \
		verify_shard=""; \
	fi; \
	verify_cmd=($(GO) run -ldflags "$(BUILDINFO)" ./tests/harness/cmd/verify \
		--mode=full \
		--env="$$env_name" \
		--base-url="$$base_url" \
		--area="$$area_name" \
		--shard="$$verify_shard" \
		--out-dir="$$out_dir" \
		--api-cases-dir="$(VERIFY_CASES_DIR)" \
		--users-file="$(VERIFY_USERS_FILE)" \
		--playwright-exit-code="$$pw_rc" \
		--playwright-unsharded-total="$$pw_unsharded"); \
	if [ "$$run_pw" = "1" ]; then \
		verify_cmd+=(--playwright-json="$$pw_json"); \
	fi; \
	if [ "$(VERIFY_SKIP_API)" = "1" ]; then \
		verify_cmd+=(--skip-api); \
	fi; \
	if [ "$(VERIFY_ALLOW_PLANNED)" = "1" ]; then \
		verify_cmd+=(--allow-planned); \
	fi; \
	if [ -n "$(VERIFY_DATA_JSON)" ]; then \
		verify_cmd+=(--data-json="$(VERIFY_DATA_JSON)"); \
	elif [ "$$area_name" = "flutter" ] && [ -f "$$flutter_json" ]; then \
		verify_cmd+=(--data-json="$$flutter_json"); \
		if [ -n "$(SHARD)" ] && [ "$$flutter_rc" -eq 0 ]; then \
			verify_cmd+=(--allow-empty); \
		fi; \
	fi; \
	if [ -n "$(VERIFY_ARGS)" ]; then \
		read -r -a extra_verify_args <<<"$(VERIFY_ARGS)"; \
		verify_cmd+=("$${extra_verify_args[@]}"); \
	fi; \
	verify_rc=0; \
	HUGO_ENV="$$env_name" HUGO_BASE_URL="$$base_url" "$${verify_cmd[@]}" || verify_rc=$$?; \
	clean_logs_rc=0; \
	if [ "$(VERIFY_SKIP_CLEAN_LOGS)" != "1" ] && [ -z "$(SHARD)" ] && { [ -z "$$area_name" ] || [ "$$area_name" = "all" ] || [ "$$area_name" = "data" ]; }; then \
		clean_cmd=(python3 scripts/stack/clean_logs_check.py --env="$$env_name" --verify-report="$$out_dir/report.json"); \
		if [ -n "$(VERIFY_CLEAN_LOGS_ALLOWLIST_FILE)" ]; then \
			clean_cmd+=(--allowlist-file="$(VERIFY_CLEAN_LOGS_ALLOWLIST_FILE)"); \
		fi; \
		if [ -n "$(VERIFY_CLEAN_LOGS_ARGS)" ]; then \
			read -r -a extra_clean_args <<<"$(VERIFY_CLEAN_LOGS_ARGS)"; \
			clean_cmd+=("$${extra_clean_args[@]}"); \
		fi; \
		ENV="$$env_name" HUGO_ENV="$$env_name" HUGO_BASE_URL="$$base_url" "$${clean_cmd[@]}" || clean_logs_rc=$$?; \
	fi; \
	rm -rf "$$pw_json" "$$pw_artifacts" "$$flutter_json"; \
	if [ "$$flutter_rc" -ne 0 ]; then exit "$$flutter_rc"; fi; \
	if [ "$$verify_rc" -ne 0 ]; then exit "$$verify_rc"; fi; \
	exit "$$clean_logs_rc"

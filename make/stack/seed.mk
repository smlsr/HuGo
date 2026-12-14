SEED_ENV_FALLBACK := config/local.env.example
SEED_PASSTHROUGH_GOALS := $(filter --%,$(MAKECMDGOALS))

.PHONY: seed creds

seed: check-go ## Load idempotent demo seed manifests into Postgres (`make seed -- --reset` wipes and reloads)
	@set -euo pipefail; \
	env_file="$(if $(ENV),config/$(ENV).env,$(or $(STACK_ENV_FILE),config/local.env))"; \
	if [ "$$env_file" = "config/local.env" ] && [ ! -f "$$env_file" ] && [ -f "$(SEED_ENV_FALLBACK)" ]; then \
		env_file="$(SEED_ENV_FALLBACK)"; \
	fi; \
	cmd_args=(--env-file "$$env_file"); \
	if [ -n "$(ENV)" ]; then \
		cmd_args+=(--env "$(ENV)"); \
	fi; \
	for arg in $(SEED_PASSTHROUGH_GOALS) $(SEED_ARGS); do \
		cmd_args+=("$$arg"); \
	done; \
	$(GO) run -ldflags "$(BUILDINFO)" ./internal/seed/cmd "$${cmd_args[@]}"

creds: ## Print local Compose stack login URL and seeded persona credentials
	@bash scripts/stack/creds.sh

ifneq ($(filter seed,$(MAKECMDGOALS)),)
ifneq ($(SEED_PASSTHROUGH_GOALS),)
.PHONY: $(SEED_PASSTHROUGH_GOALS)
$(SEED_PASSTHROUGH_GOALS):
	@:
endif
endif

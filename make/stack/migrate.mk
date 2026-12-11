MIGRATE_ENV_FALLBACK := config/local.env.example

.PHONY: migrate migrate-status

migrate: check-go ## Apply all pending cloud Postgres migrations via hugo-cloud migrate up
	@set -euo pipefail; \
	env_file="$(if $(ENV),config/$(ENV).env,$(or $(STACK_ENV_FILE),config/local.env))"; \
	if [ "$$env_file" = "config/local.env" ] && [ ! -f "$$env_file" ] && [ -f "$(MIGRATE_ENV_FALLBACK)" ]; then \
		env_file="$(MIGRATE_ENV_FALLBACK)"; \
	fi; \
	$(GO) run -ldflags "$(BUILDINFO)" ./cmd/hugo-cloud migrate up --env-file "$$env_file"

migrate-status: check-go ## Show applied and pending cloud Postgres migrations via hugo-cloud migrate status
	@set -euo pipefail; \
	env_file="$(if $(ENV),config/$(ENV).env,$(or $(STACK_ENV_FILE),config/local.env))"; \
	if [ "$$env_file" = "config/local.env" ] && [ ! -f "$$env_file" ] && [ -f "$(MIGRATE_ENV_FALLBACK)" ]; then \
		env_file="$(MIGRATE_ENV_FALLBACK)"; \
	fi; \
	$(GO) run -ldflags "$(BUILDINFO)" ./cmd/hugo-cloud migrate status --env-file "$$env_file"

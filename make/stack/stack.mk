STACK_COMPOSE_FILE := deploy/compose/core/compose.yaml
STACK_PREFLIGHT := deploy/compose/core/preflight.sh
STACK_ENV_FILE := config/local.env
STACK_PROJECT ?= hugo
STACK_HTTPS_PORT ?= 443
STACK_WAIT_TIMEOUT ?= 120
LOGS_FLAGS ?= -f --tail=100

.PHONY: up down logs

up: ## Start the local Compose stack idempotently and wait until all services are healthy
	@set -euo pipefail; \
	bash "$(STACK_PREFLIGHT)" check-docker; \
	bash "$(STACK_PREFLIGHT)" ensure-env "$(CURDIR)"; \
	for hook in $(STACK_PRE_UP_HOOKS) ""; do \
		if [ -n "$$hook" ]; then HUGO_STACK_PHASE=pre-up bash "$$hook"; fi; \
	done; \
	port="$${HUGO_HTTPS_PORT:-$$(awk -F= '/^HUGO_HTTPS_PORT=/{print $$2; exit}' "$(STACK_ENV_FILE)")}"; \
	port="$${port:-$(STACK_HTTPS_PORT)}"; \
	project="$${COMPOSE_PROJECT_NAME:-$$(awk -F= '/^COMPOSE_PROJECT_NAME=/{print $$2; exit}' "$(STACK_ENV_FILE)")}"; \
	project="$${project:-$(STACK_PROJECT)}"; \
	bash "$(STACK_PREFLIGHT)" check-port "$$port" "$$project"; \
	services_index="$$(bash "$(STACK_PREFLIGHT)" render-includes "$(CURDIR)")"; \
	routes_dir="$$(bash "$(STACK_PREFLIGHT)" routes-dir "$(CURDIR)")"; \
	HUGO_SERVICES_INDEX="$$services_index" HUGO_ROUTES_DIR="$$routes_dir" \
		docker compose --env-file "$(STACK_ENV_FILE)" -f "$(STACK_COMPOSE_FILE)" up -d; \
	bash scripts/stack/wait.sh --project "$$project" --timeout "$(STACK_WAIT_TIMEOUT)"; \
	for hook in $(STACK_POST_UP_HOOKS) ""; do \
		if [ -n "$$hook" ]; then HUGO_STACK_PHASE=post-up bash "$$hook"; fi; \
	done

down: ## Stop the local Compose stack (pass VOLUMES=1 to also remove volumes)
	@set -euo pipefail; \
	bash "$(STACK_PREFLIGHT)" check-docker; \
	services_index="$$(bash "$(STACK_PREFLIGHT)" render-includes "$(CURDIR)")"; \
	routes_dir="$$(bash "$(STACK_PREFLIGHT)" routes-dir "$(CURDIR)")"; \
	env_args=(); \
	if [ -f "$(STACK_ENV_FILE)" ]; then env_args+=(--env-file "$(STACK_ENV_FILE)"); fi; \
	down_args=(--remove-orphans); \
	if [ "$(VOLUMES)" = "1" ]; then down_args+=(--volumes); fi; \
	HUGO_SERVICES_INDEX="$$services_index" HUGO_ROUTES_DIR="$$routes_dir" \
		docker compose $${env_args[@]+"$${env_args[@]}"} -f "$(STACK_COMPOSE_FILE)" down "$${down_args[@]}"

logs: ## Show logs for the local stack or a single service (S=<service>)
	@set -euo pipefail; \
	bash "$(STACK_PREFLIGHT)" check-docker; \
	services_index="$$(bash "$(STACK_PREFLIGHT)" render-includes "$(CURDIR)")"; \
	routes_dir="$$(bash "$(STACK_PREFLIGHT)" routes-dir "$(CURDIR)")"; \
	env_args=(); \
	if [ -f "$(STACK_ENV_FILE)" ]; then env_args+=(--env-file "$(STACK_ENV_FILE)"); fi; \
	HUGO_SERVICES_INDEX="$$services_index" HUGO_ROUTES_DIR="$$routes_dir" \
		docker compose $${env_args[@]+"$${env_args[@]}"} -f "$(STACK_COMPOSE_FILE)" logs $(LOGS_FLAGS) $(S)

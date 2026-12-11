READY_OUT ?= $(or $(READY_FILE),$(READY_JSON_PATH),ready.json)
READY_ENV ?= $(or $(ENV),$(HUGO_ENV),local)

.PHONY: ready doctor

ready: ## Run readiness checks for ENV=local|<env> and write ready.json
	@ENV="$(READY_ENV)" READY_OUT="$(READY_OUT)" bash scripts/ready.sh --env "$(READY_ENV)" --out "$(READY_OUT)"

doctor: ## Check tool versions, readiness failures with actionable fixes, needs_terms models, and unsigned artifacts
	@ENV="$(READY_ENV)" READY_OUT="$(READY_OUT)" bash scripts/ready/doctor.sh --env "$(READY_ENV)" --out "$(READY_OUT)"

# Export consistent 5-part build metadata for hugo-bifrost image builds and
# register idempotent Bifrost bootstrap as a `make up` post-up hook (INF-COMPOSE-BIFROST).
_HUGO_BIFROST_BUILDINFO_LOAD = $(eval _HUGO_BIFROST_BUILDINFO := $$(shell scripts/buildinfo.sh --env))$(eval _HUGO_BIFROST_BUILDINFO_LOAD :=)

up down logs: export HUGO_BUILD_VERSION ?= $(_HUGO_BIFROST_BUILDINFO_LOAD)$(patsubst VERSION=%,%,$(filter VERSION=%,$(_HUGO_BIFROST_BUILDINFO)))
up down logs: export HUGO_BUILD_BASE_VERSION ?= $(_HUGO_BIFROST_BUILDINFO_LOAD)$(patsubst BASE_VERSION=%,%,$(filter BASE_VERSION=%,$(_HUGO_BIFROST_BUILDINFO)))
up down logs: export HUGO_BUILD_NUMBER ?= $(_HUGO_BIFROST_BUILDINFO_LOAD)$(patsubst BUILD_NUMBER=%,%,$(filter BUILD_NUMBER=%,$(_HUGO_BIFROST_BUILDINFO)))
up down logs: export HUGO_BUILD_COMMIT_HASH ?= $(_HUGO_BIFROST_BUILDINFO_LOAD)$(patsubst COMMIT_HASH=%,%,$(filter COMMIT_HASH=%,$(_HUGO_BIFROST_BUILDINFO)))
up down logs: export HUGO_BUILD_DATE ?= $(_HUGO_BIFROST_BUILDINFO_LOAD)$(patsubst BUILD_DATE=%,%,$(filter BUILD_DATE=%,$(_HUGO_BIFROST_BUILDINFO)))

# If the caller exported an empty or placeholder BIFROST_ADMIN_KEY in the shell,
# unexport it so docker compose (--env-file config/local.env) and bifrost_bootstrap.sh
# always resolve the exact same non-empty key from config/local.env (D-021).
ifeq ($(strip $(BIFROST_ADMIN_KEY)),)
unexport BIFROST_ADMIN_KEY
else ifeq ($(strip $(BIFROST_ADMIN_KEY)),__GENERATE_HEX32__)
unexport BIFROST_ADMIN_KEY
endif

STACK_PRE_UP_HOOKS += scripts/stack/bifrost_bootstrap.sh
STACK_POST_UP_HOOKS += scripts/stack/bifrost_bootstrap.sh

.PHONY: bifrost-bootstrap

bifrost-bootstrap: ## Idempotently bootstrap Bifrost admin key and local-dev virtual key into config/local.env
	@bash scripts/stack/bifrost_bootstrap.sh

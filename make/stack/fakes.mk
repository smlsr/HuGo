# Export consistent 5-part build metadata to `docker compose` during `make up`
# so service fragments under deploy/compose/services.d/*.yaml receive matching
# VERSION / BASE_VERSION / BUILD_NUMBER / COMMIT_HASH / BUILD_DATE build args
# without modifying core stack.mk.
_HUGO_STACK_BUILDINFO = $(eval _HUGO_STACK_BUILDINFO := $$(shell scripts/buildinfo.sh --env))$(_HUGO_STACK_BUILDINFO)
_hugo_bi_val = $(patsubst $(1)=%,%,$(filter $(1)=%,$(_HUGO_STACK_BUILDINFO)))

up: export HUGO_BUILD_VERSION ?= $(call _hugo_bi_val,VERSION)
up: export HUGO_BUILD_BASE_VERSION ?= $(call _hugo_bi_val,BASE_VERSION)
up: export HUGO_BUILD_NUMBER ?= $(call _hugo_bi_val,BUILD_NUMBER)
up: export HUGO_BUILD_COMMIT ?= $(call _hugo_bi_val,COMMIT_HASH)
up: export HUGO_BUILD_DATE ?= $(call _hugo_bi_val,BUILD_DATE)

# Resolve local Docker socket GID lazily so distroless nonroot hugo-fakes can
# talk to /var/run/docker.sock without running as root (INF-FAKES-PROVIDERS).
_HUGO_FAKES_DOCKER_SOCK = $(or $(HUGO_DOCKER_SOCK),/var/run/docker.sock)
_HUGO_FAKES_DOCKER_GID = $(eval _HUGO_FAKES_DOCKER_GID := $$(shell stat -c '%g' '$(_HUGO_FAKES_DOCKER_SOCK)' 2>/dev/null || stat -f '%g' '$(_HUGO_FAKES_DOCKER_SOCK)' 2>/dev/null || echo 0))$(_HUGO_FAKES_DOCKER_GID)
up down logs: export HUGO_DOCKER_GID ?= $(_HUGO_FAKES_DOCKER_GID)

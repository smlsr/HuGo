# Export consistent buildinfo values for Docker Compose image builds during
# `make up` (and matching tags for `down`/`logs`) without shelling out on
# unrelated targets (`help`, `lint`, `test`, `version`). Uses HUGO_BUILD_*
# names so scripts/buildinfo.sh input variables remain untouched (D-012).
_HUGO_STACK_BUILDINFO_LOAD = $(eval _HUGO_STACK_BUILDINFO := $$(shell scripts/buildinfo.sh --env))$(eval _HUGO_STACK_BUILDINFO_LOAD :=)

up down logs: export HUGO_BUILD_VERSION = $(_HUGO_STACK_BUILDINFO_LOAD)$(patsubst VERSION=%,%,$(filter VERSION=%,$(_HUGO_STACK_BUILDINFO)))
up down logs: export HUGO_BUILD_BASE_VERSION = $(_HUGO_STACK_BUILDINFO_LOAD)$(patsubst BASE_VERSION=%,%,$(filter BASE_VERSION=%,$(_HUGO_STACK_BUILDINFO)))
up down logs: export HUGO_BUILD_NUMBER = $(_HUGO_STACK_BUILDINFO_LOAD)$(patsubst BUILD_NUMBER=%,%,$(filter BUILD_NUMBER=%,$(_HUGO_STACK_BUILDINFO)))
up down logs: export HUGO_BUILD_COMMIT_HASH = $(_HUGO_STACK_BUILDINFO_LOAD)$(patsubst COMMIT_HASH=%,%,$(filter COMMIT_HASH=%,$(_HUGO_STACK_BUILDINFO)))
up down logs: export HUGO_BUILD_DATE = $(_HUGO_STACK_BUILDINFO_LOAD)$(patsubst BUILD_DATE=%,%,$(filter BUILD_DATE=%,$(_HUGO_STACK_BUILDINFO)))
# Automatically relinquish the interim `hugo-bifrost` alias as soon as
# INF-COMPOSE-BIFROST adds deploy/compose/services.d/bifrost.yaml (D-012).
up down logs: export HEALTHSHIM_BIFROST_ALIAS = $(if $(wildcard deploy/compose/services.d/bifrost.yaml deploy/compose/services.d/bifrost.yml),hugo-healthshim-standalone,hugo-bifrost)

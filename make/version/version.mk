# Lazily evaluated once per make invocation so unrelated targets (help, lint)
# do not shell out while build targets share a consistent stamp.
BUILDINFO = $(eval BUILDINFO := $$(shell scripts/buildinfo.sh --ldflags))$(BUILDINFO)

.PHONY: version buildinfo-env

version: ## Print the 5-part build version (Major.Minor.Rel.Build.Hash)
	@scripts/buildinfo.sh --version

buildinfo-env: ## Print KEY=VALUE build info variables for CI and Docker builds
	@scripts/buildinfo.sh --env

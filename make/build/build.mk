BUILD_BINS := hugo hugo-boxd hugo-cloud hugo-fakes hugo-healthshim hugod
BUILD_MODULE := github.com/hugo-ai/hugo
DIST_DIR ?= dist
BUILD_EXPLICIT_LDFLAGS = $(if $(filter command line environment override,$(origin BUILDINFO)),$(BUILDINFO),)

.PHONY: build build-check-version

build-check-version:
	@scripts/buildinfo.sh --version >/dev/null

build: build-check-version check-go ## Build stamped Go binaries into dist/<os>_<arch>/ and write dist/build.json (BIN=<name> for one)
	@set -euo pipefail; \
	unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_OBJECT_DIRECTORY GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_COMMON_DIR; \
	pkg="$(BUILD_MODULE)/internal/buildinfo"; \
	version=""; base_version=""; build_num=""; commit_hash=""; build_date=""; \
	build_env="$$(scripts/buildinfo.sh --env)"; \
	while IFS='=' read -r k v; do \
		case "$$k" in \
			VERSION) version="$$v" ;; \
			BASE_VERSION) base_version="$$v" ;; \
			BUILD_NUMBER) build_num="$$v" ;; \
			COMMIT_HASH) commit_hash="$$v" ;; \
			BUILD_DATE) build_date="$$v" ;; \
		esac; \
	done <<<"$$build_env"; \
	explicit_ldflags="$(BUILD_EXPLICIT_LDFLAGS)"; \
	explicit_version_set=0; \
	explicit_parts_set=0; \
	extra_ldflags=(); \
	if [ -n "$$explicit_ldflags" ]; then \
		read -r -a ld_tokens <<<"$$explicit_ldflags"; \
		i=0; \
		while [ "$$i" -lt "$${#ld_tokens[@]}" ]; do \
			tok="$${ld_tokens[$$i]}"; \
			spec=""; \
			consumed=1; \
			if [ "$$tok" = "-X" ] && [ "$$((i + 1))" -lt "$${#ld_tokens[@]}" ]; then \
				spec="$${ld_tokens[$$((i + 1))]}"; \
				consumed=2; \
			elif [[ "$$tok" == -X=* ]]; then \
				spec="$${tok#-X=}"; \
			fi; \
			matched=0; \
			if [ -n "$$spec" ]; then \
				case "$$spec" in \
					"$${pkg}.Version="*) \
						version="$${spec#*=}"; \
						explicit_version_set=1; \
						matched=1 ;; \
					"$${pkg}.BaseVersion="*) \
						base_version="$${spec#*=}"; \
						explicit_parts_set=1; \
						matched=1 ;; \
					"$${pkg}.BuildNumber="*) \
						build_num="$${spec#*=}"; \
						explicit_parts_set=1; \
						matched=1 ;; \
					"$${pkg}.CommitHash="*) \
						commit_hash="$${spec#*=}"; \
						explicit_parts_set=1; \
						matched=1 ;; \
					"$${pkg}.BuildDate="*) \
						build_date="$${spec#*=}"; \
						matched=1 ;; \
				esac; \
			fi; \
			if [ "$$matched" -eq 0 ]; then \
				extra_ldflags+=("$$tok"); \
				if [ "$$consumed" -eq 2 ]; then \
					extra_ldflags+=("$${ld_tokens[$$((i + 1))]}"); \
				fi; \
			fi; \
			i="$$((i + consumed))"; \
		done; \
	fi; \
	commit_hash="$$(printf '%s' "$$commit_hash" | tr '[:upper:]' '[:lower:]')"; \
	if [ -z "$$commit_hash" ]; then commit_hash="unknown"; fi; \
	if [ -z "$$base_version" ]; then base_version="0.0.0"; fi; \
	if [ -z "$$build_num" ]; then build_num="0"; fi; \
	if [ -z "$$build_date" ] || [ "$$(printf '%s' "$$build_date" | tr '[:upper:]' '[:lower:]')" = "unknown" ]; then \
		build_date="unknown"; \
	fi; \
	if [ "$$commit_hash" = "unknown" ]; then \
		short_hash="dev"; \
	else \
		short_hash="$${commit_hash:0:9}"; \
	fi; \
	if [ "$$explicit_version_set" -eq 1 ]; then \
		if [[ ! "$$version" =~ ^[^.]+\.[^.]+\.[^.]+\.[^.]+\.[^.]+$$ ]]; then \
			version="$${base_version}.$${build_num}.$${short_hash}"; \
		fi; \
	elif [ "$$explicit_parts_set" -eq 1 ] || [[ ! "$$version" =~ ^[^.]+\.[^.]+\.[^.]+\.[^.]+\.[^.]+$$ ]]; then \
		version="$${base_version}.$${build_num}.$${short_hash}"; \
	fi; \
	ldflags="-X $${pkg}.Version=$${version} -X $${pkg}.BaseVersion=$${base_version} -X $${pkg}.BuildNumber=$${build_num} -X $${pkg}.CommitHash=$${commit_hash} -X $${pkg}.BuildDate=$${build_date}"; \
	if [ "$${#extra_ldflags[@]}" -gt 0 ]; then \
		ldflags="$$ldflags $${extra_ldflags[*]}"; \
	fi; \
	target_os="$(GOOS)"; \
	target_arch="$(GOARCH)"; \
	if [ -z "$$target_os" ]; then target_os="$$($(GO) env GOOS)"; fi; \
	if [ -z "$$target_arch" ]; then target_arch="$$($(GO) env GOARCH)"; fi; \
	if [[ ! "$$target_os" =~ ^[a-z0-9]+$$ ]] || [[ ! "$$target_arch" =~ ^[a-z0-9]+$$ ]]; then \
		echo "error: invalid GOOS/GOARCH '$${target_os}/$${target_arch}'" >&2; \
		exit 1; \
	fi; \
	cgo_enabled="$(CGO_ENABLED)"; \
	cgo_enabled="$${cgo_enabled:-0}"; \
	ext=""; \
	if [ "$$target_os" = "windows" ]; then ext=".exe"; fi; \
	all_bins=($(BUILD_BINS)); \
	if [ -n "$(BIN)" ]; then \
		valid=0; \
		for b in "$${all_bins[@]}"; do \
			if [ "$$b" = "$(BIN)" ]; then valid=1; break; fi; \
		done; \
		if [ "$$valid" -ne 1 ]; then \
			echo "error: unknown BIN '$(BIN)' (valid: $(BUILD_BINS))" >&2; \
			exit 1; \
		fi; \
		bins=("$(BIN)"); \
	else \
		bins=("$${all_bins[@]}"); \
	fi; \
	vcs_flags=(); \
	if [ "$$commit_hash" = "unknown" ] || [ "$$build_date" = "unknown" ]; then \
		vcs_flags=(-buildvcs=false); \
	fi; \
	out_dir="$(DIST_DIR)/$${target_os}_$${target_arch}"; \
	mkdir -p "$$out_dir"; \
	for bin in "$${bins[@]}"; do \
		CGO_ENABLED="$$cgo_enabled" GOOS="$$target_os" GOARCH="$$target_arch" \
			$(GO) build -trimpath "$${vcs_flags[@]+"$${vcs_flags[@]}"}" -ldflags "-s -w $$ldflags" -o "$$out_dir/$${bin}$${ext}" "./cmd/$$bin"; \
	done; \
	GO="$(GO)" \
	VERSION="$$version" \
	BASE_VERSION="$$base_version" \
	BUILD_NUMBER="$$build_num" \
	COMMIT_HASH="$$commit_hash" \
	BUILD_DATE="$$build_date" \
	bash scripts/build/manifest.sh \
		--dist "$(DIST_DIR)" \
		--out "$(DIST_DIR)/build.json" \
		--os "$$target_os" \
		--arch "$$target_arch" \
		--version "$$version" \
		--build "$$build_num" \
		--commit "$$commit_hash" \
		--build-date "$$build_date" \
		"$${bins[@]}"

.PHONY: app-build app-test app-run

app-build: ## Build the Flutter app stamped with the 5-part version (PLATFORM=linux|macos|windows|ios|android|apk|appbundle|bundle)
	@set -euo pipefail; \
	flutter_bin="$(if $(FLUTTER),$(FLUTTER),flutter)"; \
	dart_bin="$(if $(DART),$(DART),dart)"; \
	platform="$(PLATFORM)"; \
	if [ -z "$$platform" ]; then \
		case "$$(uname -s)" in \
			Darwin) platform="macos" ;; \
			Linux) platform="linux" ;; \
			MINGW*|MSYS*|CYGWIN*) platform="windows" ;; \
			*) echo "Unsupported host OS for default PLATFORM; pass PLATFORM=<target>" >&2; exit 2 ;; \
		esac; \
	fi; \
	case "$$platform" in \
		android) target="apk" ;; \
		macos|windows|linux|ios|apk|appbundle|bundle) target="$$platform" ;; \
		*) echo "Unsupported PLATFORM='$$platform' (expected: macos, windows, linux, ios, android, apk, appbundle, bundle)" >&2; exit 2 ;; \
	esac; \
	cd "apps/hugo_app"; \
	defines=(); \
	while IFS= read -r flag; do \
		[ -n "$$flag" ] && defines+=("$$flag"); \
	done < <("$$dart_bin" run tool/buildinfo.dart --dart-defines); \
	build_args=(); \
	if [ "$$target" != "bundle" ]; then \
		while IFS= read -r flag; do \
			[ -n "$$flag" ] && build_args+=("$$flag"); \
		done < <("$$dart_bin" run tool/buildinfo.dart --build-args); \
	fi; \
	"$$flutter_bin" build "$$target" "$${defines[@]}" $${build_args[@]+"$${build_args[@]}"} $(APP_BUILD_FLAGS)

app-test: ## Analyze and run Flutter app tests (unstamped and stamped with scripts/buildinfo.sh)
	@set -euo pipefail; \
	flutter_bin="$(if $(FLUTTER),$(FLUTTER),flutter)"; \
	dart_bin="$(if $(DART),$(DART),dart)"; \
	cd "apps/hugo_app"; \
	"$$flutter_bin" analyze; \
	"$$flutter_bin" test $(APP_TEST_ARGS); \
	defines=(); \
	while IFS= read -r flag; do \
		[ -n "$$flag" ] && defines+=("$$flag"); \
	done < <("$$dart_bin" run tool/buildinfo.dart --dart-defines); \
	"$$flutter_bin" test "$${defines[@]}" test/build_info_test.dart

app-run: ## Run the Flutter app stamped with the 5-part version
	@set -euo pipefail; \
	flutter_bin="$(if $(FLUTTER),$(FLUTTER),flutter)"; \
	dart_bin="$(if $(DART),$(DART),dart)"; \
	cd "apps/hugo_app"; \
	defines=(); \
	while IFS= read -r flag; do \
		[ -n "$$flag" ] && defines+=("$$flag"); \
	done < <("$$dart_bin" run tool/buildinfo.dart --dart-defines); \
	"$$flutter_bin" run "$${defines[@]}" $(APP_RUN_FLAGS)

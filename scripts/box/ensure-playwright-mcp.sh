#!/usr/bin/env bash
# Idempotent bootstrap helper for @playwright/mcp inside companion hugo-boxd
# containers and local hugod hosts (CR-007, CAP-BRW-PLAYWRIGHT, D-045, D-048).
#
# Reuses the container's managed Chromium binary (CHROME_BIN=/usr/bin/chromium)
# via PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD=1 without modifying images/computer/,
# ensures the Tier 2 0700 persistent profile root exists, installs @playwright/mcp
# into a non-root prefix only when absent or changed, and outputs the resolved
# BROWSER_PLAYWRIGHT_MCP_CMD. Never logs tokens, cookies, or secrets.
set -euo pipefail

usage() {
  cat <<'EOF'
Usage: ensure-playwright-mcp.sh [OPTIONS]

Idempotently ensures @playwright/mcp and HUGO's 0700 browser profile root are
provisioned for companion hugo-boxd containers or local hugod hosts.

Options:
  --check                Verify readiness without modifying files or running npm.
  --dry-run              Print planned bootstrap actions without making changes.
  --print-cmd            Print only the resolved BROWSER_PLAYWRIGHT_MCP_CMD value.
  --prefix <dir>         Install prefix (default: ${PLAYWRIGHT_MCP_PREFIX:-${HUGO_DATA_DIR:-${HOME}/.hugo}/tools/playwright-mcp}).
  --profiles-dir <dir>   Tier 2 0700 profile root (default: ${HUGO_BROWSER_PROFILES_DIR:-${HUGO_DATA_DIR:-${HOME}/.hugo}/browser/profiles}).
  --package <spec>       npm package spec (default: ${PLAYWRIGHT_MCP_PACKAGE:-@playwright/mcp@latest}).
  --chromium <path>      Chromium executable path (default: ${CHROME_BIN:-auto-detected}).
  -h, --help             Show this help message.
EOF
}

mode="ensure"
print_cmd_only=0
hugo_data_dir="${HUGO_DATA_DIR:-${HOME:-/home/hugo}/.hugo}"
prefix="${PLAYWRIGHT_MCP_PREFIX:-${hugo_data_dir}/tools/playwright-mcp}"
profiles_dir="${HUGO_BROWSER_PROFILES_DIR:-${hugo_data_dir}/browser/profiles}"
package_spec="${PLAYWRIGHT_MCP_PACKAGE:-@playwright/mcp@latest}"
chromium_bin="${CHROME_BIN:-}"

while [ $# -gt 0 ]; do
  case "$1" in
    --check)
      mode="check"
      shift
      ;;
    --dry-run)
      mode="dry-run"
      shift
      ;;
    --print-cmd)
      print_cmd_only=1
      shift
      ;;
    --prefix)
      if [ $# -lt 2 ] || [ -z "$2" ]; then
        printf 'ensure-playwright-mcp: --prefix requires a non-empty path\n' >&2
        exit 2
      fi
      prefix="$2"
      shift 2
      ;;
    --profiles-dir)
      if [ $# -lt 2 ] || [ -z "$2" ]; then
        printf 'ensure-playwright-mcp: --profiles-dir requires a non-empty path\n' >&2
        exit 2
      fi
      profiles_dir="$2"
      shift 2
      ;;
    --package)
      if [ $# -lt 2 ] || [ -z "$2" ]; then
        printf 'ensure-playwright-mcp: --package requires a non-empty spec\n' >&2
        exit 2
      fi
      package_spec="$2"
      shift 2
      ;;
    --chromium)
      if [ $# -lt 2 ] || [ -z "$2" ]; then
        printf 'ensure-playwright-mcp: --chromium requires a non-empty path\n' >&2
        exit 2
      fi
      chromium_bin="$2"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      printf 'ensure-playwright-mcp: unknown option: %s\n' "$1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

validate_safe_path() {
  local label="$1"
  local value="$2"
  if [ -z "$value" ]; then
    printf 'ensure-playwright-mcp: %s must not be empty\n' "$label" >&2
    exit 2
  fi
  case "$value" in
    *$'\n'*|*$'\r'*)
      printf 'ensure-playwright-mcp: %s contains disallowed control characters\n' "$label" >&2
      exit 2
      ;;
  esac
  case "/$value/" in
    */../*)
      printf 'ensure-playwright-mcp: %s contains disallowed path traversal (..)\n' "$label" >&2
      exit 2
      ;;
  esac
}

validate_package_spec() {
  local spec="$1"
  if ! printf '%s' "$spec" | grep -Eq '^(@[a-zA-Z0-9._-]+/)?[a-zA-Z0-9._-]+(@[a-zA-Z0-9._+-]+)?$'; then
    printf 'ensure-playwright-mcp: invalid package spec (must be a clean npm package[@version]): %s\n' "$spec" >&2
    exit 2
  fi
}

resolve_chromium() {
  if [ -n "$chromium_bin" ]; then
    if [ -x "$chromium_bin" ]; then
      printf '%s' "$chromium_bin"
      return 0
    fi
    return 1
  fi
  local candidate
  for candidate in \
    /usr/bin/chromium \
    /usr/bin/chromium-browser \
    /usr/bin/google-chrome \
    /usr/bin/google-chrome-stable; do
    if [ -x "$candidate" ]; then
      printf '%s' "$candidate"
      return 0
    fi
  done
  for candidate in chromium chromium-browser google-chrome google-chrome-stable; do
    if command -v "$candidate" >/dev/null 2>&1; then
      command -v "$candidate"
      return 0
    fi
  done
  return 1
}

resolve_installed_bin() {
  local p="$1"
  local candidate
  for candidate in \
    "${p}/node_modules/.bin/playwright-mcp" \
    "${p}/node_modules/.bin/mcp-server-playwright"; do
    if [ -x "$candidate" ]; then
      printf '%s' "$candidate"
      return 0
    fi
  done
  return 1
}

quote_arg() {
  local arg="$1"
  case "$arg" in
    *[[:space:]]*)
      printf '"%s"' "$arg"
      ;;
    *)
      printf '%s' "$arg"
      ;;
  esac
}

format_mcp_cmd() {
  local bin_path="$1"
  local chrome_path="$2"
  if [ -n "$chrome_path" ]; then
    printf '%s --executable-path %s' "$(quote_arg "$bin_path")" "$(quote_arg "$chrome_path")"
  else
    quote_arg "$bin_path"
  fi
}

validate_safe_path "prefix" "$prefix"
validate_safe_path "profiles-dir" "$profiles_dir"
validate_package_spec "$package_spec"

resolved_chromium=""
if resolved_chromium="$(resolve_chromium)"; then
  :
else
  resolved_chromium=""
fi

stamp_file="${prefix}/.installed-spec"
installed_bin=""
if installed_bin="$(resolve_installed_bin "$prefix")"; then
  :
else
  installed_bin=""
fi

installed_spec=""
if [ -f "$stamp_file" ]; then
  installed_spec="$(tr -d '\r\n' < "$stamp_file")"
fi

needs_install=1
if [ -n "$installed_bin" ] && [ "$installed_spec" = "$package_spec" ]; then
  needs_install=0
fi

if [ "$mode" = "check" ]; then
  missing=0
  if ! command -v node >/dev/null 2>&1; then
    printf 'ensure-playwright-mcp: check failed: node not found on PATH\n' >&2
    missing=1
  fi
  if ! command -v npm >/dev/null 2>&1; then
    printf 'ensure-playwright-mcp: check failed: npm not found on PATH\n' >&2
    missing=1
  fi
  if [ -z "$resolved_chromium" ]; then
    printf 'ensure-playwright-mcp: check failed: chromium executable not found (set CHROME_BIN or --chromium)\n' >&2
    missing=1
  fi
  if [ "$needs_install" -ne 0 ]; then
    printf 'ensure-playwright-mcp: check failed: %s not installed in %s\n' "$package_spec" "$prefix" >&2
    missing=1
  fi
  if [ ! -d "$profiles_dir" ]; then
    printf 'ensure-playwright-mcp: check failed: 0700 profiles directory missing: %s\n' "$profiles_dir" >&2
    missing=1
  else
    case "$(ls -ld "$profiles_dir")" in
      drwx------*) ;;
      *)
        printf 'ensure-playwright-mcp: check failed: profiles directory is not 0700: %s\n' "$profiles_dir" >&2
        missing=1
        ;;
    esac
  fi
  if [ "$missing" -ne 0 ]; then
    exit 1
  fi
  cmd_val="$(format_mcp_cmd "$installed_bin" "$resolved_chromium")"
  if [ "$print_cmd_only" -eq 1 ]; then
    printf '%s\n' "$cmd_val"
  else
    printf 'status=ready prefix=%s profiles_dir=%s chromium=%s\n' "$prefix" "$profiles_dir" "$resolved_chromium"
    printf 'BROWSER_PLAYWRIGHT_MCP_CMD=%s\n' "$cmd_val"
  fi
  exit 0
fi

if [ "$mode" = "dry-run" ]; then
  planned_bin="${installed_bin:-${prefix}/node_modules/.bin/playwright-mcp}"
  planned_action="skip_install"
  if [ "$needs_install" -ne 0 ]; then
    planned_action="npm_install"
  fi
  cmd_val="$(format_mcp_cmd "$planned_bin" "$resolved_chromium")"
  if [ "$print_cmd_only" -eq 1 ]; then
    printf '%s\n' "$cmd_val"
  else
    printf 'mode=dry-run action=%s package=%s prefix=%s profiles_dir=%s chromium=%s\n' \
      "$planned_action" "$package_spec" "$prefix" "$profiles_dir" "${resolved_chromium:-missing}"
    printf 'BROWSER_PLAYWRIGHT_MCP_CMD=%s\n' "$cmd_val"
  fi
  exit 0
fi

# Mode: ensure (idempotent provisioning)
if ! command -v node >/dev/null 2>&1; then
  printf 'ensure-playwright-mcp: node is required on PATH\n' >&2
  exit 1
fi
if ! command -v npm >/dev/null 2>&1; then
  printf 'ensure-playwright-mcp: npm is required on PATH\n' >&2
  exit 1
fi
if [ -z "$resolved_chromium" ]; then
  printf 'ensure-playwright-mcp: chromium executable not found (set CHROME_BIN or --chromium)\n' >&2
  exit 1
fi

mkdir -p "$profiles_dir" "$prefix"
chmod 0700 "$profiles_dir"

status="already_installed"
if [ "$needs_install" -ne 0 ]; then
  status="installed"
  PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD=1 \
    PLAYWRIGHT_BROWSERS_PATH=0 \
    npm install \
      --prefix "$prefix" \
      --no-audit \
      --no-fund \
      --prefer-offline \
      --loglevel=error \
      "$package_spec" >&2

  if ! installed_bin="$(resolve_installed_bin "$prefix")"; then
    printf 'ensure-playwright-mcp: install completed but playwright-mcp binary not found under %s/node_modules/.bin\n' "$prefix" >&2
    exit 1
  fi
  tmp_stamp="${stamp_file}.tmp.$$"
  printf '%s\n' "$package_spec" > "$tmp_stamp"
  mv "$tmp_stamp" "$stamp_file"
fi

cmd_val="$(format_mcp_cmd "$installed_bin" "$resolved_chromium")"
if [ "$print_cmd_only" -eq 1 ]; then
  printf '%s\n' "$cmd_val"
else
  printf 'status=%s prefix=%s profiles_dir=%s chromium=%s\n' "$status" "$prefix" "$profiles_dir" "$resolved_chromium"
  printf 'BROWSER_PLAYWRIGHT_MCP_CMD=%s\n' "$cmd_val"
fi

#!/usr/bin/env bash
# Executes lint, unit, or contract checks for the OpenAPI/AsyncAPI segment.
# Usage: scripts/ci/openapi-segment.sh <lint|unit|contract>
set -euo pipefail

phase="${1:?usage: openapi-segment.sh <lint|unit|contract>}"

validate_yaml_files() {
  python3 - "$@" <<'PYEOF'
import os, sys

try:
    import yaml  # type: ignore
except ModuleNotFoundError:
    sys.exit(0)

count = 0
for target in sys.argv[1:]:
    if os.path.isfile(target):
        with open(target, "r", encoding="utf-8") as fh:
            yaml.safe_load(fh)
        count += 1
        continue
    if not os.path.isdir(target):
        continue
    for dirpath, _, filenames in os.walk(target):
        for name in sorted(filenames):
            if name.endswith((".yaml", ".yml")):
                full = os.path.join(dirpath, name)
                with open(full, "r", encoding="utf-8") as fh:
                    yaml.safe_load(fh)
                count += 1
print(f"[openapi-segment] parsed {count} YAML file(s) cleanly")
PYEOF
}

run_go_dirs_if_present() {
  local go_phase="$1"
  shift
  local found=()
  for d in "$@"; do
    if [ -d "$d" ] && [ -n "$(find "$d" -type f -name '*.go' -print -quit 2>/dev/null)" ]; then
      found+=("$d")
    fi
  done
  if [ "${#found[@]}" -gt 0 ]; then
    bash scripts/ci/go-segment.sh "$go_phase" "${found[@]}"
  fi
}

openapi_strict_tools() {
  [ "${CI:-}" = "true" ] || [ "${HUGO_CLOUDBUILD:-0}" = "1" ] || [ "${HUGO_REQUIRE_ALL_TOOLS:-0}" = "1" ]
}

openapi_missing_tools() {
  local missing=() tool
  for tool in "$@"; do
    if ! command -v "$tool" >/dev/null 2>&1; then
      missing+=("$tool")
    fi
  done
  printf '%s' "${missing[*]}"
}

OPENAPI_TMP_WS=""
OPENAPI_REPO_ROOT=""
OPENAPI_WS_DIR=""

cleanup_openapi_ws() {
  if [ -n "${OPENAPI_TMP_WS:-}" ]; then
    if [ -n "${OPENAPI_REPO_ROOT:-}" ] && [ -n "${OPENAPI_WS_DIR:-}" ] && [ -d "$OPENAPI_WS_DIR" ]; then
      git -C "$OPENAPI_REPO_ROOT" worktree remove --force "$OPENAPI_WS_DIR" >/dev/null 2>&1 || true
    fi
    rm -rf "$OPENAPI_TMP_WS"
    OPENAPI_TMP_WS=""
    OPENAPI_REPO_ROOT=""
    OPENAPI_WS_DIR=""
  fi
}

# Run openapi-sync in an isolated detached git worktree with uncommitted edits mirrored,
# so `make gen` / `gen-check` cannot mutate $REPO_ROOT in-place while parallel segments run
# and never fails on concurrent directory mtime churn or linked-worktree loose refs.
run_in_isolated_workspace() {
  local repo_root
  repo_root="$(pwd -P)"

  OPENAPI_REPO_ROOT="$repo_root"
  OPENAPI_TMP_WS="$(mktemp -d "${TMPDIR:-/tmp}/hugo-openapi-sync.XXXXXX")"
  OPENAPI_WS_DIR="${OPENAPI_TMP_WS}/$(basename "$OPENAPI_TMP_WS")"
  trap 'cleanup_openapi_ws' EXIT INT TERM

  if git -C "$repo_root" rev-parse --verify --quiet HEAD >/dev/null 2>&1; then
    if ! git -C "$repo_root" worktree add --quiet --detach "$OPENAPI_WS_DIR" HEAD; then
      cleanup_openapi_ws
      trap - EXIT INT TERM
      return 1
    fi

    if ! python3 - "$repo_root" "$OPENAPI_WS_DIR" <<'PYEOF'
import os
import shutil
import subprocess
import sys

src_root, dst_root = sys.argv[1], sys.argv[2]

SKIP_PARTS = {".git", "node_modules", ".dart_tool"}
SKIP_PREFIXES = (
    ".local/",
    "verification/",
    "dist/",
    ".tmp/",
    "apps/hugo_app/build/",
)
SKIP_EXACT = {".local", "verification", "dist", "RESULT.json", ".tmp"}


def should_skip(rel: str) -> bool:
    rel = rel.lstrip("/")
    if not rel or rel in SKIP_EXACT:
        return True
    if any(rel.startswith(prefix) for prefix in SKIP_PREFIXES):
        return True
    parts = rel.split("/")
    return any(p in SKIP_PARTS for p in parts)


def git_z_paths(args):
    res = subprocess.run(
        ["git", "-C", src_root, *args],
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        check=True,
    )
    return [p.decode("utf-8", errors="surrogateescape") for p in res.stdout.split(b"\0") if p]


paths = []
seen = set()
for cmd in (
    ["diff", "--no-renames", "--name-only", "-z", "HEAD"],
    [
        "ls-files", "-z", "--others", "--exclude-standard", "--", ".",
        ":!node_modules", ":!node_modules/**", ":!**/node_modules", ":!**/node_modules/**",
        ":!.dart_tool", ":!.dart_tool/**", ":!**/.dart_tool", ":!**/.dart_tool/**",
    ],
):
    for rel in git_z_paths(cmd):
        if rel not in seen and not should_skip(rel):
            seen.add(rel)
            paths.append(rel)

for rel in paths:
    src = os.path.join(src_root, rel)
    dst = os.path.join(dst_root, rel)
    try:
        if os.path.islink(src):
            target = os.readlink(src)
            os.makedirs(os.path.dirname(dst), exist_ok=True)
            if os.path.lexists(dst):
                if os.path.isdir(dst) and not os.path.islink(dst):
                    shutil.rmtree(dst)
                else:
                    os.unlink(dst)
            os.symlink(target, dst)
        elif os.path.isfile(src):
            os.makedirs(os.path.dirname(dst), exist_ok=True)
            if os.path.islink(dst):
                os.unlink(dst)
            shutil.copy2(src, dst)
        elif not os.path.lexists(src):
            if os.path.lexists(dst):
                if os.path.isdir(dst) and not os.path.islink(dst):
                    shutil.rmtree(dst)
                else:
                    os.unlink(dst)
    except FileNotFoundError:
        # Ignore transient files removed concurrently by parallel segments.
        continue
PYEOF
    then
      cleanup_openapi_ws
      trap - EXIT INT TERM
      return 1
    fi
  else
    if ! mkdir -p "$OPENAPI_WS_DIR" || ! python3 - "$repo_root" "$OPENAPI_WS_DIR" <<'PYEOF'
import os, shutil, sys
src_root, dst_root = sys.argv[1], sys.argv[2]
IGNORE = shutil.ignore_patterns(".git", "node_modules", ".dart_tool", ".local", "verification", "dist", "RESULT.json", ".tmp")
shutil.copytree(src_root, dst_root, symlinks=True, ignore=IGNORE, dirs_exist_ok=True)
PYEOF
    then
      cleanup_openapi_ws
      trap - EXIT INT TERM
      return 1
    fi
  fi

  local rc=0
  (cd "$OPENAPI_WS_DIR" && "$@") || rc=$?

  cleanup_openapi_ws
  trap - EXIT INT TERM
  return "$rc"
}

case "$phase" in
  lint)
    validate_yaml_files api/openapi api/asyncapi api/oapi-codegen.yaml
    for script in scripts/openapi/*.sh; do
      [ -f "$script" ] || continue
      bash -n "$script"
    done
    if [ -f scripts/openapi/lint.sh ]; then
      bash scripts/openapi/lint.sh
    fi
    run_go_dirs_if_present lint scripts/openapi scripts/events api/gen tests/contract
    ;;
  unit)
    if [ -f scripts/openapi/test.sh ]; then
      bash scripts/openapi/test.sh
    fi
    missing_unit_tools="$(openapi_missing_tools redocly oapi-codegen openapi-typescript openapi-generator-cli dart)"
    if [ -n "$missing_unit_tools" ] && ! openapi_strict_tools; then
      GO_TEST_TIMEOUT="${GO_TEST_TIMEOUT:-20m}" run_go_dirs_if_present unit scripts/openapi scripts/events
      if [ -f scripts/ci/precloud-openapi-check.sh ]; then
        bash scripts/ci/precloud-openapi-check.sh
      fi
      printf '[openapi-segment:unit] SKIP (local): api/gen codegen tests require missing tool(s): %s (enforced when CI=true)\n' "$missing_unit_tools"
    else
      GO_TEST_TIMEOUT="${GO_TEST_TIMEOUT:-20m}" run_go_dirs_if_present unit scripts/openapi scripts/events api/gen
    fi
    if [ -f api/openapi/hugo.v1.yaml ]; then
      python3 - api/openapi/hugo.v1.yaml <<'PYEOF'
import sys
try:
    import yaml  # type: ignore
except ModuleNotFoundError:
    sys.exit(0)
doc = yaml.safe_load(open(sys.argv[1], encoding="utf-8"))
for key in ("openapi", "info", "paths"):
    if key not in doc:
        raise SystemExit(f"api/openapi/hugo.v1.yaml missing required key: {key}")
print("[openapi-segment:unit] api/openapi/hugo.v1.yaml structure valid")
PYEOF
    else
      echo "[openapi-segment:unit] api/openapi/hugo.v1.yaml not present yet; skipping"
    fi
    ;;
  contract)
    if [ -f make/gen/openapi.mk ] && grep -q 'openapi-lint' make/gen/openapi.mk && ! openapi_strict_tools; then
      missing_contract_tools="$(openapi_missing_tools redocly oapi-codegen openapi-typescript openapi-generator-cli dart oasdiff)"
      if [ -n "$missing_contract_tools" ]; then
        if [ -f scripts/ci/precloud-openapi-check.sh ]; then
          bash scripts/ci/precloud-openapi-check.sh
        fi
        make --no-print-directory openapi-routes-diff
        printf '[openapi-segment:contract] SKIP (local): full openapi-sync & tests/contract require missing tool(s): %s (enforced when CI=true)\n' "$missing_contract_tools"
        exit 0
      fi
    fi
    # Overlap read-only `tests/contract` Go harness with the isolated-worktree `openapi-sync`
    # run when both are present (CR-025): `openapi-sync` executes inside a separate temp worktree,
    # while `tests/contract` copies tracked files into its own `t.TempDir()`.
    # Never wrap function calls in `set +e` (which disables `errexit` inside Bash functions);
    # run concurrent branches in background subshells with `set -euo pipefail` intact and reap
    # their exit codes via `wait`.
    if { [ -f make/gen/openapi.mk ] || [ -f scripts/openapi/sync.sh ]; } \
      && [ -d tests/contract ] \
      && [ -n "$(find tests/contract -type f -name '*.go' -print -quit 2>/dev/null)" ]; then
      contract_go_log="$(mktemp "${TMPDIR:-/tmp}/hugo-openapi-contract-go.XXXXXX")"
      trap 'rm -f "${contract_go_log:-}"' EXIT INT TERM

      (
        set -euo pipefail
        unset CI_BASE BASE_REF
        run_go_dirs_if_present contract tests/contract
      ) > "$contract_go_log" 2>&1 &
      contract_go_pid=$!

      (
        set -euo pipefail
        if [ -f make/gen/openapi.mk ]; then
          run_in_isolated_workspace make --no-print-directory openapi-sync
        else
          run_in_isolated_workspace bash scripts/openapi/sync.sh
        fi
      ) &
      sync_pid=$!

      sync_rc=0
      wait "$sync_pid" || sync_rc=$?
      go_rc=0
      wait "$contract_go_pid" || go_rc=$?

      cat "$contract_go_log"
      rm -f "$contract_go_log"
      trap - EXIT INT TERM

      if [ "$sync_rc" -ne 0 ]; then
        exit "$sync_rc"
      fi
      if [ "$go_rc" -ne 0 ]; then
        exit "$go_rc"
      fi
    else
      if [ -f make/gen/openapi.mk ]; then
        run_in_isolated_workspace make --no-print-directory openapi-sync
      elif [ -f scripts/openapi/sync.sh ]; then
        run_in_isolated_workspace bash scripts/openapi/sync.sh
      else
        validate_yaml_files api/openapi api/oapi-codegen.yaml
        if [ -f scripts/openapi/breaking.sh ]; then
          bash scripts/openapi/breaking.sh
        else
          echo "[openapi-segment:contract] make/gen/openapi.mk not yet present (owned by CON-OPENAPI-SYNC)"
        fi
      fi

      # Run the OpenAPI/Redocly contract test harness in the openapi lane (where Node/Redocly/Flutter/OpenAPI CLI
      # are installed), scrubbing CI_BASE/BASE_REF so stageCleanCheckout's single-commit temp repo resolves cleanly.
      (
        set -euo pipefail
        unset CI_BASE BASE_REF
        run_go_dirs_if_present contract tests/contract
      )
    fi
    ;;
  *)
    printf 'openapi-segment.sh: unknown phase %q\n' "$phase" >&2
    exit 2
    ;;
esac

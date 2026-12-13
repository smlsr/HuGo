#!/usr/bin/env bash
# Runs Flutter golden and screen-coverage verification for every Flutter screen.
# Ticket: VER-A11Y-VISUAL
#
# Usage:
#   bash tests/visual/flutter_golden.sh [--update-goldens] [--check-manifest]
#                                       [--require-flutter] [--json]
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
MANIFEST_PATH="${SCRIPT_DIR}/baselines/flutter_screens.json"

UPDATE_GOLDENS=0
CHECK_MANIFEST_ONLY=0
REQUIRE_FLUTTER="${HUGO_REQUIRE_FLUTTER:-0}"
JSON_OUT=0

usage() {
  cat >&2 <<'EOF'
Usage: tests/visual/flutter_golden.sh [options]

Options:
  --update-goldens   Pass --update-goldens to flutter test invocations
  --check-manifest   Validate Flutter screen coverage and golden assets without running Flutter SDK
  --require-flutter  Fail closed (exit 1) if the `flutter` binary is not on PATH
  --json             Emit machine-readable JSON summary on stdout
  -h, --help         Show this help text
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --update-goldens)
      UPDATE_GOLDENS=1
      shift
      ;;
    --check-manifest)
      CHECK_MANIFEST_ONLY=1
      shift
      ;;
    --require-flutter)
      REQUIRE_FLUTTER=1
      shift
      ;;
    --json)
      JSON_OUT=1
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      printf 'flutter_golden.sh: unknown argument %q\n' "$1" >&2
      usage
      exit 2
      ;;
  esac
done

resolve_buildinfo() {
  local version="unknown"
  local commit="unknown"
  if [ -f "${REPO_ROOT}/scripts/buildinfo.sh" ]; then
    local env_out
    env_out="$(bash "${REPO_ROOT}/scripts/buildinfo.sh" --env 2>/dev/null || true)"
    version="$(printf '%s\n' "$env_out" | awk -F= '/^VERSION=/{sub(/^[^=]*=/, ""); gsub(/^["'\'']|["'\'']$/, ""); print; exit}')"
    commit="$(printf '%s\n' "$env_out" | awk -F= '/^COMMIT_HASH=/{sub(/^[^=]*=/, ""); gsub(/^["'\'']|["'\'']$/, ""); print; exit}')"
  fi
  if [ -z "$version" ] && [ -f "${REPO_ROOT}/VERSION" ]; then
    version="$(tr -d '[:space:]' < "${REPO_ROOT}/VERSION").0.dev"
  fi
  printf '%s\t%s\n' "${version:-unknown}" "${commit:-dev}"
}

emit_log_event() {
  local outcome="$1"
  local msg="$2"
  local level="${3:-info}"
  if [ "${HUGO_LOG_JSON:-0}" != "1" ]; then
    return 0
  fi
  python3 - "$outcome" "$msg" "$level" "$BUILD_VERSION" "$BUILD_COMMIT" <<'PY'
import datetime, json, secrets, sys
outcome, msg, level, version, commit = sys.argv[1:6]
record = {
    "ts": datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%S.%fZ"),
    "level": level,
    "msg": msg,
    "event": "ver.ver_a11y_visual",
    "service": "hugo-flutter-golden",
    "version": version,
    "commit": commit,
    "trace_id": secrets.token_hex(16),
    "span_id": secrets.token_hex(8),
    "account_id": "",
    "bot_id": "",
    "run_id": secrets.token_hex(8),
    "outcome": outcome,
}
print(json.dumps(record, sort_keys=True), file=sys.stderr)
PY
}

IFS=$'\t' read -r BUILD_VERSION BUILD_COMMIT < <(resolve_buildinfo)

# Step 1: Always verify Flutter screen catalog, router registration, widget test presence,
# 33 three-theme hugo_ui PNG goldens, and HugoStatusPill non-empty text label invariant.
MANIFEST_SUMMARY="$(python3 - "$REPO_ROOT" "$MANIFEST_PATH" <<'PY'
import json
import re
import sys
from pathlib import Path

repo_root = Path(sys.argv[1]).resolve()
manifest_path = Path(sys.argv[2]).resolve()

if not manifest_path.is_file():
    raise SystemExit(f"flutter_golden: missing manifest {manifest_path}")

manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
errors: list[str] = []

# 1. Verify 1-to-1 match with all Flutter (F/FW) screens in docs/spec/SCREENS.md.
screens_md = (repo_root / "docs" / "spec" / "SCREENS.md").read_text(encoding="utf-8")
spec_flutter_ids = sorted(
    m.group(1)
    for m in re.finditer(r"^## (S\d{2}) .+\n\n- Route: [^\n]+ · Clients: ([FW]+)", screens_md, re.M)
    if "F" in m.group(2)
)
manifest_screens = manifest.get("screens") or []
manifest_ids = sorted(s["id"] for s in manifest_screens)
if manifest_ids != spec_flutter_ids:
    missing = sorted(set(spec_flutter_ids) - set(manifest_ids))
    extra = sorted(set(manifest_ids) - set(spec_flutter_ids))
    errors.append(f"Flutter screen manifest mismatch with SCREENS.md (missing={missing}, extra={extra})")

# 2. Verify every Flutter screen route constant exists in apps/hugo_app/lib/app/router.dart
#    and every screen has a real widget test file under apps/hugo_app/test/.
router_text = (repo_root / "apps" / "hugo_app" / "lib" / "app" / "router.dart").read_text(encoding="utf-8")
for entry in manifest_screens:
    sid = entry["id"]
    const_name = entry["routeConstant"]
    if f"static const String {const_name} =" not in router_text:
        errors.append(f"{sid}: HugoRoutes.{const_name} not found in apps/hugo_app/lib/app/router.dart")
    test_file = repo_root / entry["testFile"]
    if not test_file.is_file():
        errors.append(f"{sid}: missing Flutter widget test file {entry['testFile']}")

# 3. Verify all 33 three-theme component goldens under packages/hugo_ui/test/golden/goldens/.
png_magic = b"\x89PNG\r\n\x1a\n"
themes = manifest.get("themes") or []
components = manifest.get("components") or []
golden_dir = repo_root / manifest["componentGoldenDir"]
golden_suite = repo_root / manifest["componentGoldenSuite"]
if not golden_suite.is_file():
    errors.append(f"missing component golden suite: {manifest['componentGoldenSuite']}")

golden_count = 0
for comp in components:
    for theme in themes:
        p = golden_dir / f"{comp}_{theme}.png"
        if not p.is_file():
            errors.append(f"missing Flutter golden baseline: {p.relative_to(repo_root)}")
            continue
        raw = p.read_bytes()
        if len(raw) < 64 or not raw.startswith(png_magic):
            errors.append(f"invalid PNG golden baseline: {p.relative_to(repo_root)}")
            continue
        golden_count += 1

# 4. Verify HugoStatusPill enforces non-empty labels (no colour-only status pills).
pill_src = repo_root / "packages" / "hugo_ui" / "lib" / "src" / "components" / "hugo_status_pill.dart"
if not pill_src.is_file():
    errors.append(f"missing HugoStatusPill implementation: {pill_src.relative_to(repo_root)}")
else:
    pill_text = pill_src.read_text(encoding="utf-8")
    if "required this.label" not in pill_text or not re.search(r"assert\s*\(\s*label\.trim\(\)\.isNotEmpty", pill_text):
        errors.append(
            "packages/hugo_ui/lib/src/components/hugo_status_pill.dart missing non-empty label assertion"
        )

for dart_file in sorted((repo_root / "apps" / "hugo_app" / "lib").rglob("*.dart")):
    src = dart_file.read_text(encoding="utf-8")
    if re.search(r"HugoStatusPill\([^)]*label\s*:\s*(['\"])\s*\1", src):
        errors.append(f"empty HugoStatusPill label found in {dart_file.relative_to(repo_root)}")

if errors:
    for err in errors:
        print(f"ERROR: {err}", file=sys.stderr)
    raise SystemExit(1)

print(json.dumps({
    "flutter_screens": len(manifest_screens),
    "component_goldens": golden_count,
    "themes": themes,
}))
PY
)"

FLUTTER_RAN=0
FLUTTER_MODE="manifest-only"
FLUTTER_ARGS=()
if [ "$UPDATE_GOLDENS" -eq 1 ]; then
  FLUTTER_ARGS+=(--update-goldens)
fi

if [ "$CHECK_MANIFEST_ONLY" -eq 0 ]; then
  if command -v flutter >/dev/null 2>&1; then
    FLUTTER_RAN=1
    FLUTTER_MODE="flutter-sdk"
    (
      cd "${REPO_ROOT}/packages/hugo_ui"
      flutter pub get >/dev/null
      flutter test test/golden/components_golden_test.dart ${FLUTTER_ARGS[@]+"${FLUTTER_ARGS[@]}"}
    )
    app_golden_files=()
    while IFS= read -r gf; do
      [ -n "$gf" ] && app_golden_files+=("$gf")
    done < <(find "${REPO_ROOT}/apps/hugo_app/test" -type f -name '*golden*_test.dart' | LC_ALL=C sort)

    (
      cd "${REPO_ROOT}/apps/hugo_app"
      flutter pub get >/dev/null
      if [ "${#app_golden_files[@]}" -gt 0 ]; then
        flutter test "${app_golden_files[@]}" ${FLUTTER_ARGS[@]+"${FLUTTER_ARGS[@]}"}
      fi
      flutter test test/app/shell_layout_and_permissions_test.dart test/app/version_footer_test.dart
    )
  elif [ "$REQUIRE_FLUTTER" = "1" ]; then
    emit_log_event "failed" "flutter SDK missing with HUGO_REQUIRE_FLUTTER=1" "error"
    echo "flutter_golden.sh: flutter SDK is required (--require-flutter / HUGO_REQUIRE_FLUTTER=1) but was not found on PATH" >&2
    exit 1
  else
    FLUTTER_MODE="manifest-fallback"
  fi
fi

emit_log_event "passed" "flutter golden verification passed (${FLUTTER_MODE})" "info"

if [ "$JSON_OUT" -eq 1 ]; then
  python3 - "$MANIFEST_SUMMARY" "$FLUTTER_MODE" "$FLUTTER_RAN" "$BUILD_VERSION" "$BUILD_COMMIT" <<'PY'
import json, sys
summary = json.loads(sys.argv[1])
summary.update({
    "ok": True,
    "mode": sys.argv[2],
    "flutter_sdk_executed": sys.argv[3] == "1",
    "version": sys.argv[4],
    "commit": sys.argv[5],
})
print(json.dumps(summary, indent=2))
PY
else
  if [ "$FLUTTER_RAN" -eq 1 ]; then
    printf '[flutter_golden] PASS (mode=%s, version=%s, summary=%s)\n' \
      "$FLUTTER_MODE" "$BUILD_VERSION" "$MANIFEST_SUMMARY"
  else
    printf '[flutter_golden] PASS (mode=%s, version=%s, summary=%s — flutter SDK not on PATH; set HUGO_REQUIRE_FLUTTER=1 to require live SDK execution)\n' \
      "$FLUTTER_MODE" "$BUILD_VERSION" "$MANIFEST_SUMMARY"
  fi
fi

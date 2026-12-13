#!/usr/bin/env bash
# Acceptance tests for PKG-NATIVE & MOB-NATIVE packaging, update manifests,
# Fastlane version stamping, and .github/workflows/release-native.yml (CR-013).
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
TMPDIR_BASE="$(mktemp -d)"
trap 'rm -rf "$TMPDIR_BASE"' EXIT

PASS=0
FAIL=0

fail() {
  printf 'FAIL %s: %s\n' "${CURRENT_TEST:-unknown}" "$*" >&2
  exit 1
}

run_test() {
  local name="$1" rc=0
  CURRENT_TEST="$name"
  printf '=== RUN   %s\n' "$name"
  set +e
  ( set -euo pipefail; "$name" )
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    printf '%s\n' "--- PASS: ${name}"
    PASS=$((PASS + 1))
  else
    printf '%s\n' "--- FAIL: ${name}"
    FAIL=$((FAIL + 1))
  fi
}

# AC1: release-native.yml triggers ONLY on version tags (`v*`) + workflow_dispatch
# (NEVER on push to main, pull_request, merge_group, or make deploy), defines all
# 6 native build jobs + publish-manifests, and never interpolates secrets in run:.
test_AC1_release_native_workflow_triggers_and_security() {
  bash "${REPO_ROOT}/scripts/pkg/verify-packaging.sh"
}

# AC2: package-extension.sh stamps exact 5-part version into Chrome & Edge zips,
# extension-manifest-<ver>.json, and valid SHA256SUMS.
test_AC2_package_extension_stamps_version_and_checksums() {
  local out_dir="${TMPDIR_BASE}/ext-out"
  local ver="0.1.0.42.abcdef123"
  bash "${REPO_ROOT}/scripts/pkg/package-extension.sh" \
    --out-dir "$out_dir" \
    --targets chrome,edge \
    --version "$ver" \
    --dry-run

  [ -f "${out_dir}/hugo-extension-${ver}-chrome-mv3.zip" ] || fail "missing chrome zip"
  [ -f "${out_dir}/hugo-extension-${ver}-edge-mv3.zip" ] || fail "missing edge zip"
  [ -f "${out_dir}/extension-manifest-${ver}.json" ] || fail "missing extension manifest"
  [ -f "${out_dir}/SHA256SUMS" ] || fail "missing SHA256SUMS"

  (cd "$out_dir" && sha256sum -c SHA256SUMS >/dev/null) || fail "SHA256SUMS mismatch"

  python3 - "$out_dir" "$ver" <<'PYEOF'
import json, os, sys, zipfile
out_dir, ver = sys.argv[1], sys.argv[2]
doc = json.load(open(os.path.join(out_dir, f"extension-manifest-{ver}.json"), encoding="utf-8"))
assert doc["version"] == ver
assert len(doc["artifacts"]) == 2
for target in ("chrome", "edge"):
    zf_path = os.path.join(out_dir, f"hugo-extension-{ver}-{target}-mv3.zip")
    with zipfile.ZipFile(zf_path) as zf:
        m = json.loads(zf.read("manifest.json"))
        assert m["version_name"] == ver
        assert m["hugo_build"]["target"] == target
PYEOF
}

# AC3: release-manifest.sh aggregates macOS, Windows, Linux, iOS, Android, and
# Extension artifacts into native-release-manifest-<ver>.json and signs canonically
# with Ed25519 (verifiable with openssl pkeyutl -verify).
test_AC3_release_manifest_aggregates_all_platforms_and_signs() {
  local ver="0.1.0.42.abcdef123"
  local root_dir="${TMPDIR_BASE}/artifacts"
  local out_dir="${TMPDIR_BASE}/manifests"
  local priv_key="${TMPDIR_BASE}/ed25519-priv.pem"
  local pub_key="${TMPDIR_BASE}/ed25519-pub.pem"

  mkdir -p "${root_dir}"/{macos,windows,linux,ios,android,extension}
  printf 'dmg-bytes' > "${root_dir}/macos/HUGO-${ver}-macos-universal.dmg"
  printf 'exe-bytes' > "${root_dir}/windows/HUGO-${ver}-windows-amd64.exe"
  printf 'deb-bytes' > "${root_dir}/linux/hugo_${ver}_amd64.deb"
  printf 'ipa-bytes' > "${root_dir}/ios/HUGO-${ver}-ios.ipa"
  printf 'aab-bytes' > "${root_dir}/android/HUGO-${ver}-android.aab"
  printf 'zip-bytes' > "${root_dir}/extension/hugo-extension-${ver}-chrome-mv3.zip"

  openssl genpkey -algorithm ED25519 -out "$priv_key" >/dev/null 2>&1
  openssl pkey -in "$priv_key" -pubout -out "$pub_key" >/dev/null 2>&1

  bash "${REPO_ROOT}/scripts/pkg/release-manifest.sh" \
    --artifacts-root "$root_dir" \
    --out-dir "$out_dir" \
    --channel beta \
    --rollout 25 \
    --version "$ver" \
    --min-version "0.1.0" \
    --signing-key "$priv_key"

  local manifest="${out_dir}/native-release-manifest-${ver}.json"
  local canonical="${out_dir}/native-release-manifest-${ver}.canonical.json"
  local sig="${manifest}.sig"
  [ -f "$manifest" ] || fail "missing manifest"
  [ -f "$sig" ] || fail "missing binary Ed25519 signature"
  [ -f "${manifest}.sig.b64" ] || fail "missing base64 Ed25519 signature"
  (cd "$out_dir" && sha256sum -c SHA256SUMS >/dev/null) || fail "manifest SHA256SUMS mismatch"

  openssl pkeyutl -verify -pubin -inkey "$pub_key" -rawin -in "$canonical" -sigfile "$sig" >/dev/null \
    || fail "Ed25519 signature verification failed"

  python3 - "$manifest" "$ver" <<'PYEOF'
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
assert doc["version"] == sys.argv[2]
assert doc["channel"] == "beta"
assert doc["rolloutPercent"] == 25
for plat in ("macos", "windows", "linux", "ios", "android", "extension"):
    assert plat in doc["platforms"], f"missing platform {plat}"
    assert doc["platforms"][plat]["artifactCount"] == 1
PYEOF
}

# AC4: apps/hugo_app/packaging/linux/build.sh forwards pinned APPIMAGE_RUNTIME_FILE
# via --runtime-file to appimagetool and fails closed in CI when APPIMAGE_RUNTIME_FILE is unset.
test_AC4_linux_build_passes_pinned_runtime_file_and_fails_closed_in_ci() {
  local work="${TMPDIR_BASE}/ac4-linux-runtime"
  local bundle="${work}/bundle"
  local hugod="${work}/hugod"
  local fake_tool="${work}/fake-appimagetool"
  local fake_runtime="${work}/runtime-x86_64"
  local tool_args_log="${work}/tool-args.log"
  local ver
  ver="$(bash "${REPO_ROOT}/scripts/buildinfo.sh" --version)"

  mkdir -p "${bundle}/lib" "${bundle}/data"
  printf '#!/usr/bin/env bash\nexit 0\n' > "${bundle}/hugo_app"
  chmod 0755 "${bundle}/hugo_app"
  printf 'stub-lib\n' > "${bundle}/lib/libflutter_linux_gtk.so"
  printf 'stub-icu\n' > "${bundle}/data/icudtl.dat"
  printf '#!/usr/bin/env bash\nprintf "%s\\n" "%s"\n' '%s' "$ver" > "$hugod"
  chmod 0755 "$hugod"
  printf 'pinned-runtime-bytes\n' > "$fake_runtime"

  cat > "$fake_tool" <<EOF
#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' "\$@" > "${tool_args_log}"
out_arg=""
for a in "\$@"; do
  out_arg="\$a"
done
printf '#!/usr/bin/env bash\nexit 0\n' > "\$out_arg"
chmod 0755 "\$out_arg"
EOF
  chmod 0755 "$fake_tool"

  # 1. With CI=true and APPIMAGE_RUNTIME_FILE unset, build.sh must fail closed.
  local ci_rc=0
  CI=true APPIMAGETOOL="$fake_tool" APPIMAGE_RUNTIME_FILE="" \
    bash "${REPO_ROOT}/apps/hugo_app/packaging/linux/build.sh" \
      --out-dir "${work}/out-fail" \
      --arch amd64 \
      --bundle-dir "$bundle" \
      --hugod-bin "$hugod" \
      --allow-unsigned >/dev/null 2>&1 || ci_rc=$?
  [ "$ci_rc" -ne 0 ] || fail "expected build.sh to fail closed in CI when APPIMAGE_RUNTIME_FILE is unset"

  # 2. With CI=true and pinned APPIMAGE_RUNTIME_FILE set, build.sh passes --runtime-file.
  CI=true APPIMAGETOOL="$fake_tool" APPIMAGE_RUNTIME_FILE="$fake_runtime" \
    bash "${REPO_ROOT}/apps/hugo_app/packaging/linux/build.sh" \
      --out-dir "${work}/out-ok" \
      --arch amd64 \
      --bundle-dir "$bundle" \
      --hugod-bin "$hugod" \
      --allow-unsigned >/dev/null
  grep -Fxq -- "--runtime-file" "$tool_args_log" || fail "appimagetool was not invoked with --runtime-file"
  grep -Fxq -- "$fake_runtime" "$tool_args_log" || fail "appimagetool did not receive exact APPIMAGE_RUNTIME_FILE path"
}

run_test test_AC1_release_native_workflow_triggers_and_security
run_test test_AC2_package_extension_stamps_version_and_checksums
run_test test_AC3_release_manifest_aggregates_all_platforms_and_signs
run_test test_AC4_linux_build_passes_pinned_runtime_file_and_fails_closed_in_ci

printf 'release_native_test.sh: %d passed, %d failed\n' "$PASS" "$FAIL"
[ "$FAIL" -eq 0 ]

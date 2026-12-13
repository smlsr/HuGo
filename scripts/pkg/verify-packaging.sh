#!/usr/bin/env bash
# Validates all HUGO native packaging scripts, Fastlane store config,
# iOS/Android manifests & extensions, and .github/workflows/release-native.yml.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"

printf '[verify-packaging] Checking shell syntax across desktop & release packaging scripts...\n'
for sh_file in \
  "${REPO_ROOT}"/scripts/pkg/*.sh \
  "${REPO_ROOT}"/scripts/release/feed.sh \
  "${REPO_ROOT}"/apps/hugo_app/packaging/macos/*.sh \
  "${REPO_ROOT}"/apps/hugo_app/packaging/windows/*.sh \
  "${REPO_ROOT}"/apps/hugo_app/packaging/linux/*.sh; do
  if [ -f "$sh_file" ]; then
    bash -n "$sh_file"
  fi
done

printf '[verify-packaging] Checking Fastlane buildinfo version stamping...\n'
FASTFILE="${REPO_ROOT}/apps/hugo_app/fastlane/Fastfile"
[ -f "$FASTFILE" ] || { printf 'missing %s\n' "$FASTFILE" >&2; exit 1; }
grep -Fq 'scripts' "$FASTFILE"
grep -Fq 'buildinfo.sh' "$FASTFILE"

printf '[verify-packaging] Checking iOS & Android native manifests and extensions...\n'
python3 - "$REPO_ROOT" <<'PYEOF'
import os, plistlib, sys, xml.etree.ElementTree as ET

root = sys.argv[1]

# iOS Runner Info.plist
runner_plist_path = os.path.join(root, "apps/hugo_app/ios/Runner/Info.plist")
with open(runner_plist_path, "rb") as fh:
    runner_plist = plistlib.load(fh)
schemes = []
for item in runner_plist.get("CFBundleURLTypes", []):
    schemes.extend(item.get("CFBundleURLSchemes", []))
assert "hugo" in schemes, f"iOS Info.plist missing hugo:// URL scheme: {schemes}"
assert runner_plist.get("NSSupportsLiveActivities") is True, "iOS Info.plist missing NSSupportsLiveActivities"
assert runner_plist.get("NSFaceIDUsageDescription"), "iOS Info.plist missing NSFaceIDUsageDescription"
assert runner_plist.get("NSMicrophoneUsageDescription"), "iOS Info.plist missing NSMicrophoneUsageDescription"

# iOS Share Extension & Widgets plists + Swift sources
for rel in (
    "apps/hugo_app/ios/Extras/ShareExtension/Info.plist",
    "apps/hugo_app/ios/Extras/ShareExtension/ShareExtension.entitlements",
    "apps/hugo_app/ios/Extras/Widgets/Info.plist",
):
    with open(os.path.join(root, rel), "rb") as fh:
        plistlib.load(fh)

for rel in (
    "apps/hugo_app/ios/Extras/ShareExtension/ShareViewController.swift",
    "apps/hugo_app/ios/Extras/Widgets/HugoApprovalsWidget.swift",
    "apps/hugo_app/ios/Extras/Widgets/HugoLiveActivity.swift",
    "apps/hugo_app/ios/Extras/Widgets/HugoAppIntents.swift",
):
    full = os.path.join(root, rel)
    assert os.path.isfile(full) and os.path.getsize(full) > 0, f"missing or empty {rel}"

# AndroidManifest.xml + shortcuts.xml + widget info
android_manifest = os.path.join(root, "apps/hugo_app/android/app/src/main/AndroidManifest.xml")
manifest_text = open(android_manifest, encoding="utf-8").read()
ET.fromstring(manifest_text)
for required in (
    'android.intent.action.SEND',
    'android.intent.action.SEND_MULTIPLE',
    'android:scheme="hugo"',
    'android.permission.USE_BIOMETRIC',
    'android.permission.POST_NOTIFICATIONS',
    'HugoApprovalsWidgetProvider',
):
    assert required in manifest_text, f"AndroidManifest.xml missing {required}"

for rel in (
    "apps/hugo_app/android/app/src/main/res/xml/shortcuts.xml",
    "apps/hugo_app/android/app/src/main/res/xml/hugo_approvals_widget_info.xml",
):
    ET.parse(os.path.join(root, rel))
PYEOF

printf '[verify-packaging] Checking .github/workflows/release-native.yml triggers & guardrails...\n'
python3 - "${REPO_ROOT}/.github/workflows/release-native.yml" <<'PYEOF'
import re, sys, yaml

path = sys.argv[1]
raw = open(path, encoding="utf-8").read()
doc = yaml.safe_load(raw)
assert isinstance(doc, dict), "release-native.yml must be a YAML mapping"
on_cfg = doc.get("on") if "on" in doc else doc.get(True)
assert isinstance(on_cfg, dict), "release-native.yml must define mapping under on:"

# CR-013: NEVER trigger automatically on push to main, pull_request, or merge_group!
assert "pull_request" not in on_cfg, "release-native.yml must NOT trigger on pull_request"
assert "merge_group" not in on_cfg, "release-native.yml must NOT trigger on merge_group"
assert "workflow_dispatch" in on_cfg, "release-native.yml must support workflow_dispatch"
if "push" in on_cfg:
    push_cfg = on_cfg["push"] or {}
    assert "branches" not in push_cfg, "release-native.yml must NOT trigger on push.branches (main)"
    tags = push_cfg.get("tags") or []
    assert any(str(t).startswith("v") for t in tags), f"push.tags must match release tags v*: {tags}"

assert not re.search(r"(?m)^\s*make\s+deploy\b", raw), "release-native.yml must never run make deploy"

jobs = doc.get("jobs") or {}
for req_job in ("version", "macos", "windows", "linux", "ios", "android", "extension", "publish-manifests"):
    assert req_job in jobs, f"release-native.yml missing job: {req_job}"

for jname, jdef in jobs.items():
    for step in jdef.get("steps") or []:
        run_body = str(step.get("run", ""))
        assert "${{ secrets." not in run_body, f"secret interpolated directly into run script in job {jname}"
PYEOF

printf '[verify-packaging] OK: all native packaging checks passed.\n'

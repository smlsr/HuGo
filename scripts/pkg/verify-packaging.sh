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

printf '[verify-packaging] Checking Fastlane buildinfo version stamping & bundle IDs...\n'
FASTFILE="${REPO_ROOT}/apps/hugo_app/fastlane/Fastfile"
APPFILE="${REPO_ROOT}/apps/hugo_app/fastlane/Appfile"
[ -f "$FASTFILE" ] || { printf 'missing %s\n' "$FASTFILE" >&2; exit 1; }
[ -f "$APPFILE" ] || { printf 'missing %s\n' "$APPFILE" >&2; exit 1; }
grep -Fq 'scripts' "$FASTFILE"
grep -Fq 'buildinfo.sh' "$FASTFILE"
grep -Fq 'chdir: repo_root' "$FASTFILE"
grep -Fq 'Dir.chdir(hugo_app_root)' "$FASTFILE"
grep -Fq 'ai.hugo.hugoApp' "$APPFILE"
grep -Fq 'ai.hugo.hugo_app' "$APPFILE"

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
    "apps/hugo_app/ios/Extras/AppIntents/HugoAppIntents.swift",
):
    full = os.path.join(root, rel)
    assert os.path.isfile(full) and os.path.getsize(full) > 0, f"missing or empty {rel}"

assert not os.path.exists(
    os.path.join(root, "apps/hugo_app/ios/Extras/Widgets/HugoAppIntents.swift")
), "HugoAppIntents.swift must live under ios/Extras/AppIntents/ (Runner target), not Widgets/"

widget_swift = open(os.path.join(root, "apps/hugo_app/ios/Extras/Widgets/HugoApprovalsWidget.swift"), encoding="utf-8").read()
assert "Context()" not in widget_swift, "HugoApprovalsWidget.swift must not call inaccessible Context()"
assert "@main" in widget_swift and "WidgetBundle" in widget_swift, "HugoApprovalsWidget.swift must declare @main WidgetBundle"
assert "containerBackground(for: .widget)" in widget_swift, "HugoApprovalsWidget.swift must apply containerBackground(for: .widget) for iOS 17+"
assert "AppShortcutsProvider" not in widget_swift, "HugoApprovalsWidget.swift must not contain AppShortcutsProvider"

intents_swift = open(os.path.join(root, "apps/hugo_app/ios/Extras/AppIntents/HugoAppIntents.swift"), encoding="utf-8").read()
assert r"\(\.$botSlug)" not in intents_swift, "HugoAppIntents.swift must not interpolate open-ended String? in AppShortcut phrase"

share_swift = open(os.path.join(root, "apps/hugo_app/ios/Extras/ShareExtension/ShareViewController.swift"), encoding="utf-8").read()
assert share_swift.index("UTType.fileURL") < share_swift.index("UTType.url"), "ShareViewController must check UTType.fileURL before UTType.url"
assert "containerURL(forSecurityApplicationGroupIdentifier:" in share_swift, "ShareViewController must copy files into App Group container"
assert "openURL:options:completionHandler:" in share_swift, "ShareViewController must open host app via openURL:options:completionHandler: selector"
assert "collectedText?.isEmpty ?? true" in share_swift, "ShareViewController must preserve user-edited contentText"

# Android Gradle signing + Kotlin share lifecycle invariants
gradle_kts = open(os.path.join(root, "apps/hugo_app/android/app/build.gradle.kts"), encoding="utf-8").read()
assert 'create("release")' in gradle_kts, "android/app/build.gradle.kts must define release signingConfig"
assert "ANDROID_KEYSTORE_PATH" in gradle_kts, "android/app/build.gradle.kts must read ANDROID_KEYSTORE_PATH"

fastfile_text = open(os.path.join(root, "apps/hugo_app/fastlane/Fastfile"), encoding="utf-8").read()
for token in (
    "setup_ci",
    "app_store_connect_api_key",
    "match(",
    "update_code_signing_settings",
    "--export-options-plist",
    "ANDROID_KEYSTORE_PATH",
    "jarsigner",
    "jar verified.",
    "Not a signed jar file",
    "CN=Android Debug",
):
    assert token in fastfile_text, f"Fastfile missing release signing guard: {token}"

bridge_kt = open(os.path.join(root, "apps/hugo_app/android/app/src/main/kotlin/ai/hugo/hugo_app/HugoNativeBridge.kt"), encoding="utf-8").read()
assert "text.ifEmpty { subject }" in bridge_kt, "HugoNativeBridge.kt must preserve EXTRA_SUBJECT when EXTRA_TEXT is empty"
assert "pendingSharePayload === payload" in bridge_kt, "HugoNativeBridge.kt must clear pendingSharePayload on MethodChannel.Result success"

main_activity_kt = open(os.path.join(root, "apps/hugo_app/android/app/src/main/kotlin/ai/hugo/hugo_app/MainActivity.kt"), encoding="utf-8").read()
for token in ("FLAG_ACTIVITY_LAUNCHED_FROM_HISTORY", "restoredFromState", "consumeShareIntent"):
    assert token in main_activity_kt, f"MainActivity.kt missing share replay guard: {token}"

# AndroidManifest.xml + shortcuts.xml + strings.xml + widget layout & info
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
    "apps/hugo_app/android/app/src/main/res/values/strings.xml",
    "apps/hugo_app/android/app/src/main/res/xml/shortcuts.xml",
    "apps/hugo_app/android/app/src/main/res/layout/hugo_approvals_widget.xml",
    "apps/hugo_app/android/app/src/main/res/xml/hugo_approvals_widget_info.xml",
):
    ET.parse(os.path.join(root, rel))

shortcuts_xml = open(os.path.join(root, "apps/hugo_app/android/app/src/main/res/xml/shortcuts.xml"), encoding="utf-8").read()
assert "@string/shortcut_" in shortcuts_xml, "shortcuts.xml must reference @string resources"
widget_info_xml = open(os.path.join(root, "apps/hugo_app/android/app/src/main/res/xml/hugo_approvals_widget_info.xml"), encoding="utf-8").read()
assert 'android:initialLayout="@layout/hugo_approvals_widget"' in widget_info_xml, "hugo_approvals_widget_info.xml must declare android:initialLayout"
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

# Verify packaging script CLI contracts & secret env wiring
win_run = "\n".join(str(s.get("run", "")) for s in jobs["windows"]["steps"])
assert "--artifact-dir dist/native/windows" in win_run, "windows verify.sh must pass --artifact-dir"
assert "--version \"$VERSION\"" in win_run, "windows verify.sh must pass --version"
assert "WINDOWS_SIGN_PFX_BASE64" in raw, "windows job must pass WINDOWS_SIGN_PFX_BASE64"

lin_steps = jobs["linux"]["steps"]
lin_run = "\n".join(str(s.get("run", "")) for s in lin_steps)
assert "--deb " in lin_run and "--appimage " in lin_run and "--apt-dir " in lin_run, "linux verify.sh must pass --deb/--appimage/--apt-dir"
assert "libgtk-3-dev" in lin_run, "linux job must install libgtk-3-dev and Linux build deps"
assert "APPIMAGETOOL" in lin_run, "linux job must install appimagetool and export APPIMAGETOOL"
assert "APPIMAGE_RUNTIME_FILE" in lin_run, "linux job must install pinned type2-runtime and export APPIMAGE_RUNTIME_FILE"
assert "/releases/download/continuous/" not in lin_run, "linux job must pin appimagetool and type2-runtime release tags instead of mutable continuous"
assert lin_run.count("sha256sum -c -") >= 2, "linux job must verify SHA-256 checksums for both appimagetool and type2-runtime"
assert "--enable-linux-desktop" in lin_run, "linux job must run flutter config --enable-linux-desktop"
assert "HUGO_APT_GPG_KEY_ID" in raw, "linux job must pass HUGO_APT_GPG_KEY_ID"
gpg_cleanup_idx = -1
verify_signed_idx = -1
for idx, step in enumerate(lin_steps):
    srun = str(step.get("run", ""))
    senv = step.get("env") or {}
    if "rm -rf" in srun and "hugo-gnupg" in srun:
        gpg_cleanup_idx = idx
    if "packaging/linux/verify.sh" in srun and "--deb " in srun:
        verify_signed_idx = idx
    if "packaging/linux/build.sh" in srun or "packaging/linux/verify.sh" in srun or "APPIMAGETOOL" in srun:
        assert "HUGO_APT_GPG_PRIVATE_KEY" not in senv and "HUGO_GPG_PRIVATE_KEY" not in senv and "HUGO_APT_GPG_PASSPHRASE" not in senv, (
            "linux step invoking appimagetool, build.sh, or verify.sh must not receive GPG signing secrets"
        )
assert gpg_cleanup_idx >= 0 and verify_signed_idx > gpg_cleanup_idx, (
    "linux verify.sh step must run AFTER ephemeral GPG home cleanup"
)

import os
repo_root = os.path.dirname(os.path.dirname(os.path.dirname(path)))
linux_build_sh = open(os.path.join(repo_root, "apps/hugo_app/packaging/linux/build.sh"), encoding="utf-8").read()
assert "--runtime-file" in linux_build_sh and "APPIMAGE_RUNTIME_FILE" in linux_build_sh, (
    "apps/hugo_app/packaging/linux/build.sh must support pinned APPIMAGE_RUNTIME_FILE / --runtime-file"
)
has_gemfile_lock = os.path.isfile(os.path.join(repo_root, "apps/hugo_app/Gemfile.lock"))
for mobile_job in ("ios", "android"):
    steps = jobs[mobile_job]["steps"]
    uses_list = [str(s.get("uses", "")) for s in steps]
    run_text = "\n".join(str(s.get("run", "")) for s in steps)
    assert any("ruby/setup-ruby" in u for u in uses_list), f"{mobile_job} job must set up Ruby via ruby/setup-ruby"
    if not has_gemfile_lock:
        assert "bundle exec" not in run_text, f"{mobile_job} job must not invoke bundle exec without apps/hugo_app/Gemfile.lock"

and_run = "\n".join(str(s.get("run", "")) for s in jobs["android"]["steps"])
assert "ANDROID_KEYSTORE_PATH" in and_run, "android job must decode keystore and export ANDROID_KEYSTORE_PATH"

ios_envs = {}
for s in jobs["ios"]["steps"]:
    ios_envs.update(s.get("env") or {})
for req_env in ("APP_STORE_CONNECT_API_KEY_ID", "APP_STORE_CONNECT_ISSUER_ID", "MATCH_GIT_URL", "MATCH_PASSWORD"):
    assert req_env in ios_envs, f"ios job must pass {req_env} via step env"

mac_run = "\n".join(str(s.get("run", "")) for s in jobs["macos"]["steps"])
assert "security create-keychain" in mac_run, "macos job must import Developer ID certificate into ephemeral keychain"
assert "macos/verify.sh --dry-run" in mac_run, "macos dry-run must invoke macos/verify.sh --dry-run"

for jname, jdef in jobs.items():
    for step in jdef.get("steps") or []:
        run_body = str(step.get("run", ""))
        assert "${{ secrets." not in run_body, f"secret interpolated directly into run script in job {jname}"
PYEOF

printf '[verify-packaging] OK: all native packaging checks passed.\n'

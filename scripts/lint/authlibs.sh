#!/usr/bin/env bash
# Auth library lint guard (AUTH-SSOKIT-DEP, docs/spec/AUTH-TENANCY.md, .cursor/rules/hugo/30-sso-ssokit.mdc):
# Fails if any third-party auth SDK (Auth0, Okta, Entra/MSAL, Keycloak, Cognito, Firebase Auth,
# NextAuth, Clerk, Supabase Auth, Ory, Goth, WorkOS, Stytch, SAML) or a direct OIDC/OAuth2 client
# outside github.com/ttec-digital-humanify/ssokit is imported in Go, JS/TS, or Dart code or manifests.
#
# Usage:
#   bash scripts/lint/authlibs.sh
#   bash scripts/lint/authlibs.sh --root <dir>
#   bash scripts/lint/authlibs.sh <dir>
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
DEFAULT_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"

TARGET_ROOT=""
while [ "$#" -gt 0 ]; do
  case "$1" in
    --root)
      if [ "$#" -lt 2 ]; then
        printf 'authlibs.sh: --root requires a directory argument\n' >&2
        exit 2
      fi
      TARGET_ROOT="$2"
      shift 2
      ;;
    --root=*)
      TARGET_ROOT="${1#--root=}"
      shift
      ;;
    -h|--help)
      printf 'Usage: %s [--root <dir> | <dir>]\n' "$0"
      exit 0
      ;;
    -*)
      printf 'authlibs.sh: unknown option: %s\n' "$1" >&2
      exit 2
      ;;
    *)
      if [ -n "$TARGET_ROOT" ]; then
        printf 'authlibs.sh: unexpected extra argument: %s\n' "$1" >&2
        exit 2
      fi
      TARGET_ROOT="$1"
      shift
      ;;
  esac
done

if [ -z "$TARGET_ROOT" ]; then
  TARGET_ROOT="$DEFAULT_ROOT"
else
  if [ ! -d "$TARGET_ROOT" ]; then
    printf 'authlibs.sh: directory not found: %s\n' "$TARGET_ROOT" >&2
    exit 2
  fi
  TARGET_ROOT="$(cd "$TARGET_ROOT" && pwd)"
fi

exec python3 - "$TARGET_ROOT" <<'PYEOF'
from __future__ import annotations

import json
import os
import re
import sys
from pathlib import Path

PRUNE_DIRS = frozenset(
    {
        ".git",
        "HUGO",
        "node_modules",
        "dist",
        ".local",
        "vendor",
        ".worktrees",
        ".terraform",
        "build",
        ".dart_tool",
    }
)

# Forbidden third-party auth SDK imports in Go files and go.mod (both direct and indirect).
FORBIDDEN_GO_VENDOR_RULES: tuple[tuple[str, str], ...] = (
    ("github.com/auth0/", "Auth0 SDK"),
    ("github.com/auth0-community/", "Auth0 SDK"),
    ("github.com/okta/", "Okta SDK"),
    ("github.com/azuread/", "Microsoft Entra / MSAL SDK"),
    ("microsoft-authentication-library-for-go", "Microsoft Entra / MSAL SDK"),
    ("github.com/azure/azure-sdk-for-go/sdk/azidentity", "Microsoft Entra / Azure Identity SDK"),
    ("github.com/nerzal/gocloak", "Keycloak SDK"),
    ("github.com/clarify/gocloak", "Keycloak SDK"),
    ("gocloak", "Keycloak SDK"),
    ("keycloak", "Keycloak SDK"),
    ("service/cognitoidentityprovider", "AWS Cognito SDK"),
    ("service/cognitoidentity", "AWS Cognito SDK"),
    ("firebase.google.com/go/v4/auth", "Firebase Auth SDK"),
    ("firebase.google.com/go/auth", "Firebase Auth SDK"),
    ("github.com/clerk/clerk-sdk-go", "Clerk SDK"),
    ("github.com/clerkinc/clerk-sdk-go", "Clerk SDK"),
    ("github.com/supabase-community/gotrue-go", "Supabase Auth SDK"),
    ("github.com/supabase-community/auth-go", "Supabase Auth SDK"),
    ("github.com/zitadel/oidc", "Zitadel OIDC SDK"),
    ("github.com/markbates/goth", "Goth auth SDK"),
    ("github.com/ory/kratos", "Ory Kratos SDK"),
    ("github.com/ory/hydra", "Ory Hydra SDK"),
    ("github.com/ory/fosite", "Ory Fosite OAuth2/OIDC SDK"),
    ("github.com/workos/workos-go", "WorkOS SDK"),
    ("github.com/stytchauth/stytch-go", "Stytch SDK"),
    ("github.com/supertokens/supertokens-golang", "SuperTokens SDK"),
    ("github.com/descope/go-sdk", "Descope SDK"),
    ("github.com/fusionauth/go-client", "FusionAuth SDK"),
    ("github.com/crewjam/saml", "SAML SDK (out of scope)"),
    ("github.com/russellhaering/gosaml2", "SAML SDK (out of scope)"),
)

# Direct OIDC/OAuth2 client libraries allowed ONLY transitively inside ssokit
# (never imported directly in HUGO Go code or listed as direct requires in go.mod).
FORBIDDEN_GO_DIRECT_OIDC_RULES: tuple[tuple[str, str], ...] = (
    ("github.com/coreos/go-oidc", "direct go-oidc import (must use ssokit)"),
    ("golang.org/x/oauth2", "direct golang.org/x/oauth2 import (must use ssokit)"),
)

FORBIDDEN_JS_PKG_RULES: tuple[tuple[str, str], ...] = (
    ("@auth0/", "Auth0 SDK"),
    ("auth0-js", "Auth0 SDK"),
    ("auth0", "Auth0 SDK"),
    ("@okta/", "Okta SDK"),
    ("@azure/msal-", "Microsoft Entra / MSAL SDK"),
    ("keycloak-js", "Keycloak SDK"),
    ("keycloak-connect", "Keycloak SDK"),
    ("amazon-cognito-identity-js", "AWS Cognito SDK"),
    ("@aws-sdk/client-cognito-identity-provider", "AWS Cognito SDK"),
    ("aws-amplify", "AWS Amplify / Cognito SDK"),
    ("firebase/auth", "Firebase Auth SDK"),
    ("@firebase/auth", "Firebase Auth SDK"),
    ("next-auth", "NextAuth SDK"),
    ("@auth/core", "Auth.js / NextAuth SDK"),
    ("@auth/react", "Auth.js / NextAuth SDK"),
    ("@clerk/", "Clerk SDK"),
    ("@supabase/auth-", "Supabase Auth SDK"),
    ("@supabase/gotrue-js", "Supabase Auth SDK"),
    ("@supabase/supabase-js", "Supabase SDK"),
    ("oidc-client-ts", "OIDC client SDK (must use ssokit)"),
    ("openid-client", "OIDC client SDK (must use ssokit)"),
    ("oauth4webapi", "OAuth2/OIDC client SDK (must use ssokit)"),
)

FORBIDDEN_DART_PKG_RULES: tuple[tuple[str, str], ...] = (
    ("auth0_flutter", "Auth0 Flutter SDK"),
    ("okta_oidc", "Okta Flutter SDK"),
    ("flutter_okta_sdk", "Okta Flutter SDK"),
    ("msal_flutter", "Microsoft Entra / MSAL Flutter SDK"),
    ("msal_js", "Microsoft Entra / MSAL Dart SDK"),
    ("aad_oauth", "Microsoft Entra / AAD OAuth Flutter SDK"),
    ("keycloak_flutter", "Keycloak Flutter SDK"),
    ("flutter_keycloak", "Keycloak Flutter SDK"),
    ("amplify_auth_cognito", "AWS Cognito Flutter SDK"),
    ("amazon_cognito_identity_dart", "AWS Cognito Dart SDK"),
    ("firebase_auth", "Firebase Auth Flutter SDK"),
    ("clerk_flutter", "Clerk Flutter SDK"),
    ("clerk_auth", "Clerk Dart SDK"),
    ("supabase_flutter", "Supabase Flutter SDK"),
    ("gotrue", "Supabase GoTrue Dart SDK"),
    ("flutter_appauth", "AppAuth OIDC Flutter SDK (must use ssokit)"),
)

JS_IMPORT_RE = re.compile(
    r"""(?:^|[\s;])(?:import\s+(?:[^'"\n]*?\s+from\s+)?|export\s+[^'"\n]*?\s+from\s+|require\s*\(\s*)["']([^"'\n]+)["']""",
    re.MULTILINE,
)

DART_IMPORT_RE = re.compile(
    r"""^\s*(?:import|export)\s+["']package:([A-Za-z0-9_]+)/[^"']*["']""",
    re.MULTILINE,
)


def strip_go_comments_preserve_lines(src: str) -> str:
    """Replace Go // and /* ... */ comments with spaces while preserving line numbers."""
    out: list[str] = []
    i = 0
    n = len(src)
    while i < n:
        ch = src[i]
        if ch == '"':
            out.append(ch)
            i += 1
            while i < n:
                c = src[i]
                out.append(c)
                if c == "\\" and i + 1 < n:
                    out.append(src[i + 1])
                    i += 2
                    continue
                i += 1
                if c == '"':
                    break
            continue
        if ch == "`":
            out.append(ch)
            i += 1
            while i < n:
                c = src[i]
                out.append(c)
                i += 1
                if c == "`":
                    break
            continue
        if ch == "'":
            out.append(ch)
            i += 1
            while i < n:
                c = src[i]
                out.append(c)
                if c == "\\" and i + 1 < n:
                    out.append(src[i + 1])
                    i += 2
                    continue
                i += 1
                if c == "'":
                    break
            continue
        if ch == "/" and i + 1 < n and src[i + 1] == "/":
            i += 2
            while i < n and src[i] != "\n":
                i += 1
            continue
        if ch == "/" and i + 1 < n and src[i + 1] == "*":
            i += 2
            while i + 1 < n and not (src[i] == "*" and src[i + 1] == "/"):
                if src[i] == "\n":
                    out.append("\n")
                i += 1
            i += 2
            continue
        out.append(ch)
        i += 1
    return "".join(out)


def extract_go_imports(cleaned: str) -> list[tuple[int, str]]:
    """Extract (1-based line number, import path) pairs from Go top-level import declarations."""
    imports: list[tuple[int, str]] = []
    lines = cleaned.splitlines()
    in_block = False
    package_re = re.compile(r"^\s*package\s+[A-Za-z_][A-Za-z0-9_]*\s*;?\s*$")
    single_re = re.compile(r"""^\s*import\s+(?:[A-Za-z0-9_.]+\s+)?["`]([^"`]+)["`]""")
    block_start_re = re.compile(r"""^\s*import\s*\((.*)$""")
    spec_re = re.compile(r"""(?:^|\s|;)(?:[A-Za-z0-9_.]+\s+)?["`]([^"`]+)["`]""")

    for lineno, line in enumerate(lines, start=1):
        if in_block:
            close_idx = line.find(")")
            segment = line[:close_idx] if close_idx != -1 else line
            for m in spec_re.finditer(segment):
                imports.append((lineno, m.group(1)))
            if close_idx != -1:
                in_block = False
            continue

        stripped = line.strip()
        if not stripped or package_re.match(line):
            continue

        m_single = single_re.match(line)
        if m_single:
            imports.append((lineno, m_single.group(1)))
            continue

        m_block = block_start_re.match(line)
        if m_block:
            rest = m_block.group(1)
            close_idx = rest.find(")")
            segment = rest[:close_idx] if close_idx != -1 else rest
            for m in spec_re.finditer(segment):
                imports.append((lineno, m.group(1)))
            if close_idx == -1:
                in_block = True
            continue

        break

    return imports


def match_go_rule(path_or_mod: str, include_direct_oidc: bool = True) -> str | None:
    low = path_or_mod.lower()
    if low == "github.com/ttec-digital-humanify/ssokit" or low.startswith("github.com/ttec-digital-humanify/ssokit/"):
        return None
    for needle, label in FORBIDDEN_GO_VENDOR_RULES:
        if needle in low:
            return label
    if include_direct_oidc:
        for needle, label in FORBIDDEN_GO_DIRECT_OIDC_RULES:
            if low == needle or low.startswith(needle + "/"):
                return label
    return None


def match_js_pkg(spec: str) -> str | None:
    low = spec.strip().lower()
    if not low or low.startswith(".") or low.startswith("/"):
        return None
    for needle, label in FORBIDDEN_JS_PKG_RULES:
        if needle.endswith("/") or needle.endswith("-"):
            if low.startswith(needle):
                return label
        elif low == needle or low.startswith(needle + "/"):
            return label
    return None


def match_dart_pkg(pkg: str) -> str | None:
    low = pkg.strip().lower()
    for needle, label in FORBIDDEN_DART_PKG_RULES:
        if low == needle:
            return label
    return None


def check_go_mod(go_mod: Path, root: Path, violations: list[str]) -> None:
    rel = go_mod.relative_to(root).as_posix()
    in_require = False
    for lineno, raw in enumerate(go_mod.read_text(encoding="utf-8", errors="replace").splitlines(), start=1):
        code_part, sep, comment_part = raw.partition("//")
        is_indirect = sep != "" and "indirect" in comment_part.lower()
        line = code_part.strip()
        if not line:
            continue
        if re.match(r"^require\s*\(", line):
            in_require = True
            line = line.split("(", 1)[1].strip()
            if line.endswith(")"):
                in_require = False
                line = line[:-1].strip()
            if not line:
                continue
        elif in_require:
            if line.startswith(")"):
                in_require = False
                continue
        elif line.startswith("require "):
            line = line[len("require ") :].strip()
        else:
            continue

        mod_path = line.split()[0]
        rule = match_go_rule(mod_path, include_direct_oidc=not is_indirect)
        if rule is not None:
            violations.append(f"{rel}:{lineno}: forbidden auth dependency {mod_path!r} ({rule})")


def check_package_json(pkg_json: Path, root: Path, violations: list[str]) -> None:
    rel = pkg_json.relative_to(root).as_posix()
    try:
        data = json.loads(pkg_json.read_text(encoding="utf-8", errors="replace"))
    except json.JSONDecodeError:
        return
    if not isinstance(data, dict):
        return
    for section in ("dependencies", "devDependencies", "peerDependencies", "optionalDependencies"):
        deps = data.get(section)
        if not isinstance(deps, dict):
            continue
        for pkg_name in sorted(deps.keys()):
            rule = match_js_pkg(pkg_name)
            if rule is not None:
                violations.append(f"{rel}: forbidden auth dependency {pkg_name!r} in {section} ({rule})")


def check_pubspec_yaml(pubspec: Path, root: Path, violations: list[str]) -> None:
    rel = pubspec.relative_to(root).as_posix()
    in_deps = False
    for lineno, raw in enumerate(pubspec.read_text(encoding="utf-8", errors="replace").splitlines(), start=1):
        line = raw.split("#", 1)[0]
        stripped = line.strip()
        if not stripped:
            continue
        indent = len(line) - len(line.lstrip(" "))
        if indent == 0:
            in_deps = stripped in ("dependencies:", "dev_dependencies:", "dependency_overrides:")
            continue
        if in_deps and indent == 2 and ":" in stripped:
            pkg_name = stripped.split(":", 1)[0].strip()
            rule = match_dart_pkg(pkg_name)
            if rule is not None:
                violations.append(f"{rel}:{lineno}: forbidden auth dependency {pkg_name!r} ({rule})")


def main() -> int:
    root = Path(sys.argv[1]).resolve()
    violations: list[str] = []
    checked_files = 0

    for dirpath, dirnames, filenames in os.walk(root):
        dirnames[:] = sorted(d for d in dirnames if d not in PRUNE_DIRS)
        for fname in sorted(filenames):
            fpath = Path(dirpath) / fname
            rel = fpath.relative_to(root).as_posix()

            if fname == "go.mod":
                checked_files += 1
                check_go_mod(fpath, root, violations)
                continue

            if fname == "package.json":
                checked_files += 1
                check_package_json(fpath, root, violations)
                continue

            if fname == "pubspec.yaml":
                checked_files += 1
                check_pubspec_yaml(fpath, root, violations)
                continue

            if fname.endswith(".go"):
                checked_files += 1
                src = fpath.read_text(encoding="utf-8", errors="replace")
                cleaned = strip_go_comments_preserve_lines(src)
                for lineno, imp in extract_go_imports(cleaned):
                    rule = match_go_rule(imp, include_direct_oidc=True)
                    if rule is not None:
                        violations.append(f"{rel}:{lineno}: forbidden auth import {imp!r} ({rule})")
                continue

            if fname.endswith((".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs")):
                checked_files += 1
                src = fpath.read_text(encoding="utf-8", errors="replace")
                cleaned = strip_go_comments_preserve_lines(src)
                for m in JS_IMPORT_RE.finditer(cleaned):
                    spec = m.group(1)
                    rule = match_js_pkg(spec)
                    if rule is not None:
                        lineno = cleaned.count("\n", 0, m.start()) + 1
                        violations.append(f"{rel}:{lineno}: forbidden auth import {spec!r} ({rule})")
                continue

            if fname.endswith(".dart"):
                checked_files += 1
                src = fpath.read_text(encoding="utf-8", errors="replace")
                cleaned = strip_go_comments_preserve_lines(src)
                for m in DART_IMPORT_RE.finditer(cleaned):
                    pkg = m.group(1)
                    rule = match_dart_pkg(pkg)
                    if rule is not None:
                        lineno = cleaned.count("\n", 0, m.start()) + 1
                        violations.append(f"{rel}:{lineno}: forbidden auth import {pkg!r} ({rule})")
                continue

    if violations:
        for v in violations:
            print(v, file=sys.stderr)
        print(
            f"[lint/authlibs] FAIL: {len(violations)} violation(s) found across {checked_files} file(s)",
            file=sys.stderr,
        )
        return 1

    print(f"[lint/authlibs] OK ({checked_files} files checked, 0 violations)")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
PYEOF

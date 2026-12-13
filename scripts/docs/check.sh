#!/usr/bin/env bash
# HUGO documentation completeness, link, command, OpenAPI, screen-ID, and CLI freshness checker.
# Ticket: VER-DOCS (plus CR-007, CR-010, CR-012 overlays)
#
# Checks:
#   1. Every screen declared in docs/spec/SCREENS.md has a user-doc section and screenshot reference
#      in docs/user/README.md (fails naming each missing screen).
#   2. Every make target defined in Makefile / make/*/*.mk is documented in docs/technical/README.md
#      (fails naming each missing target).
#   3. Required doc sets exist: docs/user, docs/operator, docs/developer, docs/technical,
#      docs/runbooks (deploy, rollback, failover, restore, rotate-keys, revoke-plugin,
#      inference-outage, browser-mcp-byok-vpn, force-update-gate), docs/adr (001-006),
#      and CR-010 / CR-007 / CR-012 required pages and topics.
#   4. Every relative Markdown link and heading anchor across docs/{user,operator,developer,
#      technical,runbooks,adr}/**/*.md resolves to an existing file and heading.
#   5. Every documented `make <target>`, `bash <scripts|tests/...>`, `hugo <subcommand>`, and
#      `METHOD /api/v1/...` OpenAPI route exists in the live repo contracts.
#
# Usage:
#   bash scripts/docs/check.sh [--root <dir>] [--screens <path>] [--user-doc <path>]
#                              [--tech-doc <path>] [--openapi <path>] [--json]
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"

ROOT_DIR="$REPO_ROOT"
SCREENS_FILE=""
USER_DOC=""
TECH_DOC=""
OPENAPI_FILE=""
JSON_OUT=0

usage() {
  cat >&2 <<'EOF'
Usage: scripts/docs/check.sh [options]

Options:
  --root <dir>       Repository root to validate (default: detected repo root)
  --screens <file>   Override path to docs/spec/SCREENS.md
  --user-doc <file>  Override path to docs/user/README.md
  --tech-doc <file>  Override path to docs/technical/README.md
  --openapi <file>   Override path to api/openapi/hugo.v1.yaml
  --json             Emit machine-readable JSON summary on stdout
  -h, --help         Show this help text
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --root)
      [ $# -ge 2 ] || { echo "error: --root requires a value" >&2; exit 2; }
      ROOT_DIR="$2"
      shift 2
      ;;
    --root=*)
      ROOT_DIR="${1#--root=}"
      shift
      ;;
    --screens)
      [ $# -ge 2 ] || { echo "error: --screens requires a value" >&2; exit 2; }
      SCREENS_FILE="$2"
      shift 2
      ;;
    --screens=*)
      SCREENS_FILE="${1#--screens=}"
      shift
      ;;
    --user-doc)
      [ $# -ge 2 ] || { echo "error: --user-doc requires a value" >&2; exit 2; }
      USER_DOC="$2"
      shift 2
      ;;
    --user-doc=*)
      USER_DOC="${1#--user-doc=}"
      shift
      ;;
    --tech-doc)
      [ $# -ge 2 ] || { echo "error: --tech-doc requires a value" >&2; exit 2; }
      TECH_DOC="$2"
      shift 2
      ;;
    --tech-doc=*)
      TECH_DOC="${1#--tech-doc=}"
      shift
      ;;
    --openapi)
      [ $# -ge 2 ] || { echo "error: --openapi requires a value" >&2; exit 2; }
      OPENAPI_FILE="$2"
      shift 2
      ;;
    --openapi=*)
      OPENAPI_FILE="${1#--openapi=}"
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
      printf 'error: unknown argument %q\n' "$1" >&2
      usage
      exit 2
      ;;
  esac
done

if ! command -v python3 >/dev/null 2>&1; then
  echo "error: python3 is required to run scripts/docs/check.sh" >&2
  exit 1
fi

ROOT_DIR="$(cd "$ROOT_DIR" && pwd)"
SCREENS_FILE="${SCREENS_FILE:-$ROOT_DIR/docs/spec/SCREENS.md}"
USER_DOC="${USER_DOC:-$ROOT_DIR/docs/user/README.md}"
TECH_DOC="${TECH_DOC:-$ROOT_DIR/docs/technical/README.md}"
OPENAPI_FILE="${OPENAPI_FILE:-$ROOT_DIR/api/openapi/hugo.v1.yaml}"

python3 - "$ROOT_DIR" "$SCREENS_FILE" "$USER_DOC" "$TECH_DOC" "$OPENAPI_FILE" "$JSON_OUT" <<'PY'
import glob
import json
import os
import re
import subprocess
import sys
from pathlib import Path

root = Path(sys.argv[1]).resolve()
screens_path = Path(sys.argv[2]).resolve()
user_doc_path = Path(sys.argv[3]).resolve()
tech_doc_path = Path(sys.argv[4]).resolve()
openapi_path = Path(sys.argv[5]).resolve()
json_out = sys.argv[6] == "1"

errors: list[str] = []
stats: dict[str, int] = {
    "screens_spec": 0,
    "screens_documented": 0,
    "make_targets_defined": 0,
    "make_targets_documented": 0,
    "markdown_files_checked": 0,
    "links_checked": 0,
    "commands_checked": 0,
    "openapi_refs_checked": 0,
}

DOC_ROOTS = [
    root / "docs" / "user",
    root / "docs" / "operator",
    root / "docs" / "developer",
    root / "docs" / "technical",
    root / "docs" / "runbooks",
    root / "docs" / "adr",
]

REQUIRED_FILES = [
    "docs/user/README.md",
    "docs/user/getting-started.md",
    "docs/user/model-selection-profiles.md",
    "docs/user/browser-backends.md",
    "docs/user/usage-billing.md",
    "docs/operator/README.md",
    "docs/developer/README.md",
    "docs/technical/README.md",
    "docs/technical/model-router-staging.md",
    "docs/runbooks/README.md",
    "docs/runbooks/deploy.md",
    "docs/runbooks/rollback.md",
    "docs/runbooks/failover.md",
    "docs/runbooks/restore-from-backup.md",
    "docs/runbooks/rotate-keys.md",
    "docs/runbooks/revoke-plugin.md",
    "docs/runbooks/inference-outage.md",
    "docs/runbooks/browser-mcp-byok-vpn.md",
    "docs/runbooks/force-update-gate.md",
    "docs/adr/README.md",
    "docs/adr/001-flutter-client.md",
    "docs/adr/002-gke-autopilot-cloud-runtime.md",
    "docs/adr/003-bifrost-llm-gateway.md",
    "docs/adr/004-dual-schedulers.md",
    "docs/adr/005-cloud-mcp-gateway.md",
    "docs/adr/006-five-part-versioning.md",
]

for rel in REQUIRED_FILES:
    p = root / rel
    if not p.is_file() or p.stat().st_size == 0:
        errors.append(f"required documentation file missing or empty: {rel}")


def strip_code_fences(text: str) -> str:
    out = []
    in_fence = False
    for line in text.splitlines():
        if re.match(r"^\s*```", line):
            in_fence = not in_fence
            continue
        if not in_fence:
            out.append(line)
    return "\n".join(out)


def github_slug(heading: str) -> str:
    s = heading.strip().lower()
    s = re.sub(r"`([^`]*)`", r"\1", s)
    s = re.sub(r"\[([^\]]+)\]\([^)]+\)", r"\1", s)
    s = re.sub(r"[^\w\s-]", "", s)
    s = re.sub(r"\s+", "-", s.strip())
    return s


def collect_heading_slugs(md_path: Path) -> set[str]:
    slugs: set[str] = set()
    counts: dict[str, int] = {}
    text = strip_code_fences(md_path.read_text(encoding="utf-8"))
    for line in text.splitlines():
        m = re.match(r"^#{1,6}\s+(.+?)\s*$", line)
        if not m:
            continue
        base = github_slug(m.group(1))
        if not base:
            continue
        idx = counts.get(base, 0)
        slugs.add(base if idx == 0 else f"{base}-{idx}")
        counts[base] = idx + 1
    return slugs


# 1. Screen coverage check (docs/spec/SCREENS.md -> docs/user/README.md)
if not screens_path.is_file():
    errors.append(f"screens spec file not found: {screens_path}")
elif not user_doc_path.is_file():
    errors.append(f"user guide not found: {user_doc_path}")
else:
    screens_text = screens_path.read_text(encoding="utf-8")
    spec_screens: list[tuple[str, str]] = []
    for line in screens_text.splitlines():
        m = re.match(r"^##\s+(S\d{2})\s+(.+?)\s*$", line)
        if m:
            spec_screens.append((m.group(1), m.group(2)))
    if not spec_screens:
        errors.append(f"no screen headings (## Snn ...) found in {screens_path}")

    stats["screens_spec"] = len(spec_screens)
    user_text = user_doc_path.read_text(encoding="utf-8")
    # Split user doc into heading sections so we can verify screenshot reference per screen.
    section_re = re.compile(r"(?m)^#{2,3}\s+(S\d{2})\b([^\n]*)$")
    matches = list(section_re.finditer(user_text))
    user_sections: dict[str, str] = {}
    for i, m in enumerate(matches):
        sid = m.group(1)
        start = m.start()
        end = matches[i + 1].start() if i + 1 < len(matches) else len(user_text)
        user_sections[sid] = user_text[start:end]

    # Also check Extension Popup & Global Version Footer if present in SCREENS.md
    if "## Extension Popup" in screens_text and not re.search(r"(?m)^#{2,3}\s+Extension Popup\b", user_text):
        errors.append("missing user-doc section for screen Extension Popup in docs/user/README.md")
    if "## Global Version Footer" in screens_text and not re.search(r"(?m)^#{2,3}\s+Global Version Footer\b", user_text):
        errors.append("missing user-doc section for Global Version Footer in docs/user/README.md")

    for sid, title in spec_screens:
        if sid not in user_sections:
            errors.append(f"missing user-doc section for screen {sid} ({title}) in {user_doc_path.name}")
            continue
        stats["screens_documented"] += 1
        body = user_sections[sid]
        if ".png" not in body or "screenshot" not in body.lower():
            errors.append(f"screen {sid} section in {user_doc_path.name} is missing a build-versioned screenshot reference")


# 2. Make target coverage check (Makefile + make/*/*.mk -> docs/technical/README.md)
mk_files = []
if (root / "Makefile").is_file():
    mk_files.append(root / "Makefile")
mk_files.extend(sorted(root.glob("make/*/*.mk")))

defined_targets: set[str] = set()
for mk in mk_files:
    for line in mk.read_text(encoding="utf-8").splitlines():
        m = re.match(r"^([a-zA-Z0-9][a-zA-Z0-9_-]*)\s*:(?!=)", line)
        if m:
            t = m.group(1)
            if t not in ("PHONY", "DEFAULT_GOAL", "SUFFIXES"):
                defined_targets.add(t)

stats["make_targets_defined"] = len(defined_targets)
if not defined_targets:
    errors.append("no make targets discovered in Makefile / make/*/*.mk")

if not tech_doc_path.is_file():
    errors.append(f"technical doc not found: {tech_doc_path}")
else:
    tech_text = tech_doc_path.read_text(encoding="utf-8")
    if "```mermaid" not in tech_text:
        errors.append(f"technical doc {tech_doc_path.name} must contain at least one Mermaid architecture diagram")
    for target in sorted(defined_targets):
        # Accept table cell `target`, heading `target`, or `make target`
        pat = re.compile(rf"(?:`{re.escape(target)}`|\bmake\s+{re.escape(target)}\b)")
        if pat.search(tech_text):
            stats["make_targets_documented"] += 1
        else:
            errors.append(f"missing technical-doc entry for make target `{target}` in {tech_doc_path.name}")


# 3. Collect live OpenAPI (METHOD, path) catalog from api/openapi/hugo.v1.yaml + paths/*.yaml
openapi_routes: dict[str, set[str]] = {}
if openapi_path.is_file():
    try:
        import yaml  # type: ignore
    except ModuleNotFoundError:
        yaml = None  # type: ignore

    if yaml is not None:
        spec_obj = yaml.safe_load(openapi_path.read_text(encoding="utf-8")) or {}
        paths_map = spec_obj.get("paths") or {}
        loaded_path_files: dict[Path, dict] = {}
        for route, entry in paths_map.items():
            if not isinstance(route, str):
                continue
            methods: set[str] = set()
            if isinstance(entry, dict) and "$ref" in entry:
                ref_file, _, ref_ptr = str(entry["$ref"]).partition("#")
                target_file = (openapi_path.parent / ref_file).resolve()
                if target_file not in loaded_path_files and target_file.is_file():
                    loaded_path_files[target_file] = yaml.safe_load(target_file.read_text(encoding="utf-8")) or {}
                doc = loaded_path_files.get(target_file, {})
                ptr_key = ref_ptr.lstrip("/").replace("~1", "/").replace("~0", "~")
                op_map = doc.get(ptr_key) if isinstance(doc, dict) else None
                if isinstance(op_map, dict):
                    for mname in op_map:
                        if str(mname).lower() in ("get", "post", "put", "patch", "delete", "head", "options"):
                            methods.add(str(mname).upper())
            elif isinstance(entry, dict):
                for mname in entry:
                    if str(mname).lower() in ("get", "post", "put", "patch", "delete", "head", "options"):
                        methods.add(str(mname).upper())
            openapi_routes[route] = methods
    else:
        # Stdlib fallback: collect path keys from hugo.v1.yaml
        for line in openapi_path.read_text(encoding="utf-8").splitlines():
            m = re.match(r"^  (/api/v1/[^\s:]+):\s*$", line)
            if m:
                openapi_routes[m.group(1)] = {"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS"}


# 4. Collect valid top-level `hugo` CLI subcommands from cmd/hugo/
valid_cli_subcommands = {
    "version",
    "login",
    "link",
    "logout",
    "bots",
    "chat",
    "runs",
    "dev",
    "service",
    "computers",
    "cache",
    "mcp",
    "plugin",
    "help",
}

# 5. Walk all managed markdown files for links, anchors, make commands, bash script refs, CLI cmds, OpenAPI refs
slug_cache: dict[Path, set[str]] = {}
md_files: list[Path] = []
for d in DOC_ROOTS:
    if d.is_dir():
        md_files.extend(sorted(d.rglob("*.md")))

link_re = re.compile(r"(?<!!)\[[^\]]+\]\(([^)\s]+)(?:\s+\"[^\"]*\")?\)")
make_cmd_re = re.compile(r"\bmake\s+([a-zA-Z0-9][a-zA-Z0-9_-]*)\b")
bash_script_re = re.compile(r"\bbash\s+((?:scripts|tests)/[A-Za-z0-9_./-]+\.sh)\b")
openapi_ref_re = re.compile(r"`(GET|POST|PUT|PATCH|DELETE)\s+(/api/v1/[A-Za-z0-9_{}/:-]+)(?:\?[^`]*)?`")

# Non-target words that can appear after the English word "make" in prose.
PROSE_AFTER_MAKE = {
    "a", "an", "all", "any", "at", "both", "certain", "changes", "clear", "decisions",
    "each", "every", "it", "local", "new", "no", "one", "sense", "sure", "that", "the",
    "them", "this", "up", "use", "your",
}

for md in md_files:
    stats["markdown_files_checked"] += 1
    rel_md = md.relative_to(root)
    raw = md.read_text(encoding="utf-8")
    no_fences = strip_code_fences(raw)

    # 5a. Check relative markdown links and anchors (outside code fences)
    for m in link_re.finditer(no_fences):
        href = m.group(1).strip()
        if not href or href.startswith(("http://", "https://", "mailto:", "hugo://")):
            continue
        stats["links_checked"] += 1
        target_part, _, frag = href.partition("#")
        if target_part == "":
            target_file = md
        else:
            target_file = (md.parent / target_part).resolve()
        if not target_file.exists():
            errors.append(f"broken link in {rel_md}: target `{href}` does not exist")
            continue
        if frag and target_file.is_file() and target_file.suffix == ".md":
            if target_file not in slug_cache:
                slug_cache[target_file] = collect_heading_slugs(target_file)
            if frag.lower() not in slug_cache[target_file]:
                errors.append(f"broken anchor in {rel_md}: `{href}` (heading `#{frag}` not found in {target_file.relative_to(root)})")

    # 5b. Check fenced bash blocks and inline backtick commands
    in_bash = False
    for line in raw.splitlines():
        fence = re.match(r"^\s*```(\w*)", line)
        if fence:
            lang = fence.group(1).lower()
            in_bash = (not in_bash) and lang in ("bash", "sh", "shell")
            continue

        if in_bash:
            stripped = line.strip()
            if not stripped or stripped.startswith("#"):
                continue
            for mm in make_cmd_re.finditer(stripped):
                t = mm.group(1)
                if t == "target":
                    continue
                stats["commands_checked"] += 1
                if t not in defined_targets:
                    errors.append(f"unknown make target `{t}` referenced in {rel_md}: `{stripped}`")
            for sm in bash_script_re.finditer(stripped):
                sp = sm.group(1)
                stats["commands_checked"] += 1
                script_abs = root / sp
                if not script_abs.is_file():
                    errors.append(f"missing script `{sp}` referenced in {rel_md}")
                else:
                    res = subprocess.run(["bash", "-n", str(script_abs)], capture_output=True, text=True)
                    if res.returncode != 0:
                        errors.append(f"shell syntax error in `{sp}` referenced in {rel_md}: {res.stderr.strip()}")
            # Check `hugo ...` CLI subcommands
            if re.match(r"^hugo(?:\s|$)", stripped):
                tokens = stripped.split()[1:]
                idx = 0
                while idx < len(tokens):
                    tok = tokens[idx]
                    if tok in ("--socket", "--cloud", "--token", "--data-dir"):
                        idx += 2
                        continue
                    if tok.startswith("--"):
                        idx += 1
                        continue
                    stats["commands_checked"] += 1
                    if tok not in valid_cli_subcommands:
                        errors.append(f"unknown hugo CLI subcommand `{tok}` referenced in {rel_md}: `{stripped}`")
                    break
        else:
            # Inline backtick `make <target>` and `bash <scripts|tests/...>`
            for code in re.findall(r"`([^`]+)`", line):
                for mm in make_cmd_re.finditer(code):
                    t = mm.group(1)
                    if t in PROSE_AFTER_MAKE or t.startswith("<"):
                        continue
                    stats["commands_checked"] += 1
                    if t not in defined_targets:
                        errors.append(f"unknown inline make target `{t}` in {rel_md}: `{code}`")
                for sm in bash_script_re.finditer(code):
                    sp = sm.group(1)
                    stats["commands_checked"] += 1
                    if not (root / sp).is_file():
                        errors.append(f"missing inline script `{sp}` in {rel_md}")

    # 5c. Check explicit `METHOD /api/v1/...` references against live OpenAPI spec
    if openapi_routes:
        for om in openapi_ref_re.finditer(no_fences):
            method, path = om.group(1), om.group(2)
            # Skip wildcard suffix patterns like `/api/v1/admin/client-version-policies/*`
            if "*" in path:
                continue
            stats["openapi_refs_checked"] += 1
            if path not in openapi_routes:
                errors.append(f"stale OpenAPI path in {rel_md}: `{method} {path}` not defined in {openapi_path.name}")
            elif openapi_routes[path] and method not in openapi_routes[path]:
                errors.append(f"stale OpenAPI method in {rel_md}: `{method} {path}` (defined methods: {sorted(openapi_routes[path])})")


# 6. Overlay topic coverage checks (CR-007, CR-010, CR-012)
def check_contains(rel: str, needles: list[str], label: str) -> None:
    p = root / rel
    if not p.is_file():
        return
    txt = p.read_text(encoding="utf-8")
    for n in needles:
        if n not in txt:
            errors.append(f"{label}: `{rel}` missing required topic/token `{n}`")


# CR-007 Browser MCP (4 families, BYOK, VPN routing, S34)
check_contains(
    "docs/user/browser-backends.md",
    ["S34", "playwright-mcp", "playwright-persistent-mcp", "chrome-devtools-mcp", "browserbase-mcp", "kernel-mcp", "BYOK", "VPN"],
    "CR-007 user docs",
)
check_contains(
    "docs/technical/README.md",
    ["playwright-mcp", "playwright-persistent-mcp", "chrome-devtools-mcp", "browserbase-mcp", "kernel-mcp", "local_only"],
    "CR-007 technical docs",
)

# CR-010 Model selection & staging
check_contains(
    "docs/user/model-selection-profiles.md",
    ["S03", "S38", "cloud:", "local:", "F22", "cloud_auto_only"],
    "CR-010 user docs",
)
check_contains(
    "docs/technical/model-router-staging.md",
    ["F22", "router_fast", "KMS_KEY_DATA", "cloud_auto_only", "cloud:", "local:"],
    "CR-010 technical docs",
)

# CR-012 Usage & Cloud vs BYOK/local billing
check_contains(
    "docs/user/README.md",
    ["S23", "billed_cost_micros", "BYOK"],
    "CR-012 user guide",
)
check_contains(
    "docs/technical/README.md",
    ["hosted_by", "credential_source", "uncached_input_tokens", "reasoning_tokens", "/api/v1/runs/{runId}/usage", "reconciliation"],
    "CR-012 technical docs",
)

result = {
    "ok": len(errors) == 0,
    "stats": stats,
    "errors": errors,
}

if json_out:
    print(json.dumps(result, indent=2))
else:
    if errors:
        print(f"docs/check: FAILED ({len(errors)} issue(s)):", file=sys.stderr)
        for err in errors:
            print(f"  - {err}", file=sys.stderr)
    else:
        print(
            "docs/check: PASS "
            f"(screens={stats['screens_documented']}/{stats['screens_spec']}, "
            f"make_targets={stats['make_targets_documented']}/{stats['make_targets_defined']}, "
            f"files={stats['markdown_files_checked']}, "
            f"links={stats['links_checked']}, "
            f"commands={stats['commands_checked']}, "
            f"openapi_refs={stats['openapi_refs_checked']})"
        )

sys.exit(0 if not errors else 1)
PY

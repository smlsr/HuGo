#!/usr/bin/env bash
# Telemetry lint guard (OBS-DASH, docs/spec/OBSERVABILITY.md, .cursor/rules/hugo/20-otel.mdc):
# Fails on any vendor telemetry SDK import (statsd, dd-trace, datadog, prometheus client,
# promhttp, otel prometheus exporter) in Go files or go.mod, or any /metrics HTTP handler.
#
# Usage:
#   bash scripts/lint/telemetry.sh
#   bash scripts/lint/telemetry.sh --root <dir>
#   bash scripts/lint/telemetry.sh <dir>
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
DEFAULT_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"

TARGET_ROOT=""
while [ "$#" -gt 0 ]; do
  case "$1" in
    --root)
      if [ "$#" -lt 2 ]; then
        printf 'telemetry.sh: --root requires a directory argument\n' >&2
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
      printf 'telemetry.sh: unknown option: %s\n' "$1" >&2
      exit 2
      ;;
    *)
      if [ -n "$TARGET_ROOT" ]; then
        printf 'telemetry.sh: unexpected extra argument: %s\n' "$1" >&2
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
    printf 'telemetry.sh: directory not found: %s\n' "$TARGET_ROOT" >&2
    exit 2
  fi
  TARGET_ROOT="$(cd "$TARGET_ROOT" && pwd)"
fi

exec python3 - "$TARGET_ROOT" <<'PYEOF'
from __future__ import annotations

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

FORBIDDEN_IMPORT_RULES: tuple[tuple[str, str], ...] = (
    ("statsd", "statsd"),
    ("dd-trace", "dd-trace"),
    ("datadog", "datadog"),
    ("github.com/prometheus/", "prometheus client"),
    ("promhttp", "promhttp"),
    ("go.opentelemetry.io/otel/exporters/prometheus", "prometheus exporter"),
)

METRICS_HANDLER_PATTERNS: tuple[re.Pattern[str], ...] = (
    re.compile(
        r"""\.(?:Handle|HandleFunc|Get|Post|Put|Patch|Delete|Head|Options|Method|MethodFunc|Mount|Route)\s*\([^)\n]*["'`]/metrics["'`]"""
    ),
    re.compile(r"""URL\.Path\s*==\s*["'`]/metrics["'`]"""),
    re.compile(r"""\bcase\s*["'`]/metrics["'`]\s*:"""),
)


def strip_go_comments_preserve_lines(src: str) -> str:
    """Replace Go // and /* ... */ comments with spaces while preserving line numbers."""
    out: list[str] = []
    i = 0
    n = len(src)
    while i < n:
        ch = src[i]
        # Double-quoted string literal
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
        # Raw backtick string literal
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
        # Rune literal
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
        # Line comment
        if ch == "/" and i + 1 < n and src[i + 1] == "/":
            i += 2
            while i < n and src[i] != "\n":
                i += 1
            continue
        # Block comment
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

        # Per the Go grammar, all import declarations precede the first top-level
        # func/type/var/const declaration; stop scanning to avoid matching raw strings.
        break

    return imports


def match_forbidden_rule(path_or_mod: str) -> str | None:
    low = path_or_mod.lower()
    for needle, label in FORBIDDEN_IMPORT_RULES:
        if needle in low:
            return label
    return None


def check_go_mod(root: Path, violations: list[str]) -> None:
    go_mod = root / "go.mod"
    if not go_mod.is_file():
        return
    in_require = False
    for lineno, raw in enumerate(go_mod.read_text(encoding="utf-8", errors="replace").splitlines(), start=1):
        line = raw.split("//", 1)[0].strip()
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
        rule = match_forbidden_rule(mod_path)
        if rule is not None:
            violations.append(f"go.mod:{lineno}: forbidden telemetry dependency {mod_path!r} ({rule})")


def main() -> int:
    root = Path(sys.argv[1]).resolve()
    violations: list[str] = []
    checked_go_files = 0

    check_go_mod(root, violations)

    for dirpath, dirnames, filenames in os.walk(root):
        dirnames[:] = sorted(d for d in dirnames if d not in PRUNE_DIRS)
        for fname in sorted(filenames):
            if not fname.endswith(".go"):
                continue
            fpath = Path(dirpath) / fname
            rel = fpath.relative_to(root).as_posix()
            checked_go_files += 1

            src = fpath.read_text(encoding="utf-8", errors="replace")
            cleaned = strip_go_comments_preserve_lines(src)

            for lineno, imp in extract_go_imports(cleaned):
                rule = match_forbidden_rule(imp)
                if rule is not None:
                    violations.append(f"{rel}:{lineno}: forbidden telemetry import {imp!r} ({rule})")

            if not fname.endswith("_test.go"):
                for lineno, line in enumerate(cleaned.splitlines(), start=1):
                    if "/metrics" not in line:
                        continue
                    for pat in METRICS_HANDLER_PATTERNS:
                        if pat.search(line):
                            violations.append(f"{rel}:{lineno}: forbidden /metrics HTTP handler")
                            break

    if violations:
        for v in violations:
            print(v, file=sys.stderr)
        print(
            f"[lint/telemetry] FAIL: {len(violations)} violation(s) found across {checked_go_files} Go file(s)",
            file=sys.stderr,
        )
        return 1

    print(f"[lint/telemetry] OK ({checked_go_files} Go files checked, 0 violations)")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
PYEOF

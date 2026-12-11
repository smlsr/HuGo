#!/usr/bin/env python3
"""Ticket acceptance-criterion (AC) test coverage checker (CON-TESTPLAN).

Scans the ticket pack JSON (default: HUGO/tickets/HUGO_TICKETS.json) and verifies
that every checked ticket AC id has at least one referencing executable test
name or structured YAML case under tests/plan/cases/** (excluding the AC
catalog itself).

Exits 0 when every checked AC is covered, or 1 listing each uncovered
`<TICKET_ID> <AC_ID>`.
"""

from __future__ import annotations

import argparse
import ast
from dataclasses import dataclass
from datetime import datetime, timezone
import glob
import json
import os
from pathlib import Path
import re
import secrets
import signal
import subprocess
import sys
import tempfile
import unittest
from typing import Any

import yaml


REPO_ROOT = Path(__file__).resolve().parents[2]
DEFAULT_PACK = Path("HUGO/tickets/HUGO_TICKETS.json")
DEFAULT_CASES_DIR = Path("tests/plan/cases")
AC_CATALOG_REL = Path("tests/plan/cases/tickets/acceptance-criteria.yaml")

PRUNE_DIRS = frozenset({
    ".git",
    "HUGO",
    "node_modules",
    "dist",
    ".local",
    "vendor",
    ".dart_tool",
    "build",
    "verification",
    "__pycache__",
})

SHARED_UMBRELLA_DIRS = frozenset({
    "",
    ".",
    "cmd",
    "make",
    "make/stack",
    "make/verify",
    "make/gen",
    "make/cloud",
    "make/build",
    "make/release",
    "scripts",
    "scripts/stack",
    "scripts/release",
    "scripts/ready.d",
    "docs",
    "docs/spec",
    "config",
    "seed",
    "api",
    "api/openapi",
    "deploy",
    "deploy/compose",
    "deploy/compose/services.d",
    "deploy/compose/routes.d",
    "deploy/terraform",
    "deploy/terraform/envs",
    "deploy/terraform/envs/dev",
    "tests",
    "tests/infra",
    "tests/plan",
    "tests/plan/cases",
    "packages",
    "apps",
    ".github",
    ".github/workflows",
})

SCRUB_GIT_VARS_BASE = frozenset({
    "GIT_DIR",
    "GIT_WORK_TREE",
    "GIT_INDEX_FILE",
    "GIT_COMMON_DIR",
    "GIT_OBJECT_DIRECTORY",
    "GIT_ALTERNATE_OBJECT_DIRECTORIES",
    "GIT_PREFIX",
    "GIT_GRAFT_FILE",
    "GIT_NAMESPACE",
    "GIT_SUPER_PREFIX",
    "GIT_CONFIG",
    "GIT_CONFIG_PARAMETERS",
    "GIT_CONFIG_COUNT",
})

# Matches multi-letter (INF-REPO, CON-TESTPLAN) and single-letter gate IDs (G-SEED, G-API, G-VERIFY).
TICKET_ID_PATTERN = r"[A-Z][A-Z0-9]*-[A-Z0-9-]+"

AC_ID_RE = re.compile(r"^AC[-_]?(\d+)$", re.IGNORECASE)
AC_IN_NAME_RE = re.compile(
    r"(?:(?<![A-Za-z0-9])|(?<=Test)|(?<=test_))AC[_-]?0*(\d+)(?!\d)",
    re.IGNORECASE,
)
# Horizontal whitespace only so an empty `Ticket:\nNEXT-LINE` never matches across lines.
TICKET_TRAILER_RE = re.compile(
    r"(?im)^[ \t]*Ticket:[ \t]*([A-Z][A-Z0-9]*(?:-[A-Z0-9]+)+)[ \t]*$"
)
HEADER_OWNER_RE = re.compile(
    rf"(?:tests?\s+for|suite\s+for|ticket:?)\s+({TICKET_ID_PATTERN})\b",
    re.IGNORECASE,
)
PAIR_FWD_RE = re.compile(
    rf"\b({TICKET_ID_PATTERN})\b[^\n]{{0,48}}(?<![A-Za-z0-9])AC[_-]?0*(\d+)(?!\d)",
    re.IGNORECASE,
)
PAIR_REV_RE = re.compile(
    rf"(?<![A-Za-z0-9])AC[_-]?0*(\d+)(?!\d)[^\n]{{0,48}}\b({TICKET_ID_PATTERN})\b",
    re.IGNORECASE,
)

GO_TEST_RE = re.compile(r"^\s*func\s+(Test\w+)\s*\(", re.MULTILINE)
GO_SUBTEST_RE = re.compile(r'\bt\.Run\(\s*"([^"]+)"')
# Matches Playwright/Vitest/Jest/Dart test & describe blocks (including non-skip modifiers and .each),
# intentionally excluding .skip, .todo, .fixme, and .fail.
JS_DART_TEST_RE = re.compile(
    r"""(?m)^\s*(?:"""
    r"""(?:test\.describe|test|it|describe)(?:\.(?:only|concurrent|parallel|serial|sequential))*(?:\.each\s*\([^)]*\))?"""
    r"""|testWidgets|group"""
    r""")\s*\(\s*(['"`])(.+?)\1"""
)
SH_FUNC_RE = re.compile(r"^\s*(?:function\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*\(\s*\)", re.MULTILINE)
TF_RUN_RE = re.compile(r'^\s*run\s+"([^"]+)"', re.MULTILINE)

PATH_TOKEN_RE = re.compile(
    r"(?:\./)?((?:cmd|internal|pkg|api|make|scripts|tests|apps|packages|deploy)/[A-Za-z0-9_./-]+)"
)

FILE_SUFFIXES = (
    ".go",
    ".py",
    ".ts",
    ".tsx",
    ".js",
    ".mjs",
    ".cjs",
    ".sh",
    ".dart",
    ".hcl",
    ".mk",
    ".yaml",
    ".yml",
    ".json",
    ".md",
)

_LOCAL_GIT_ENV_CACHE: frozenset[str] | None = None


@dataclass(frozen=True)
class TestFileIndex:
    rel_path: str
    ac_to_name: dict[str, str]
    explicit_pairs: frozenset[tuple[str, str]]
    header_owners: frozenset[str]


@dataclass(frozen=True)
class CaseFileIndex:
    rel_path: str
    explicit_pairs: frozenset[tuple[str, str]]


@dataclass(frozen=True)
class CoverageMatch:
    source: str
    detail: str


def utc_now_iso() -> str:
    return datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%S.%fZ")


def resolve_buildinfo(repo_root: Path) -> dict[str, str]:
    script = repo_root / "scripts" / "buildinfo.sh"
    if not script.is_file():
        return {"VERSION": "unknown", "COMMIT_HASH": "unknown"}
    proc = subprocess.run(
        ["bash", str(script), "--env"],
        cwd=str(repo_root),
        capture_output=True,
        text=True,
        check=False,
    )
    if proc.returncode != 0:
        return {"VERSION": "unknown", "COMMIT_HASH": "unknown"}
    info: dict[str, str] = {}
    for line in proc.stdout.splitlines():
        if "=" not in line:
            continue
        k, v = line.split("=", 1)
        info[k.strip()] = v.strip().strip('"').strip("'")
    return info


def emit_event(
    *,
    buildinfo: dict[str, str],
    outcome: str,
    msg: str,
    level: str = "info",
    extra: dict[str, Any] | None = None,
    enabled: bool = False,
) -> dict[str, Any]:
    record: dict[str, Any] = {
        "ts": utc_now_iso(),
        "level": level,
        "msg": msg,
        "event": "con.con_testplan",
        "service": "hugo-testplan-coverage",
        "version": buildinfo.get("VERSION", ""),
        "commit": buildinfo.get("COMMIT_HASH", ""),
        "trace_id": secrets.token_hex(16),
        "span_id": secrets.token_hex(8),
        "account_id": "",
        "bot_id": "",
        "run_id": secrets.token_hex(8),
        "outcome": outcome,
    }
    if extra:
        record.update(extra)
    if enabled:
        print(json.dumps(record, sort_keys=True), file=sys.stderr)
    return record


def normalize_ac_number(ac_id: str) -> str | None:
    m = AC_ID_RE.match(ac_id.strip())
    if not m:
        return None
    return str(int(m.group(1)))


def is_test_file(rel: Path) -> bool:
    name = rel.name
    if name.endswith("_test.go"):
        return True
    if name.endswith("_test.dart"):
        return True
    if name.endswith("_test.sh"):
        return True
    if name.endswith(".tftest.hcl"):
        return True
    if re.search(r"\.(?:test|spec)\.(?:[cm]?[jt]sx?)$", name):
        return True
    if name.endswith("_test.py") or (name.startswith("test_") and name.endswith(".py")):
        return True
    if name.endswith(".py") and rel.parts and rel.parts[0] in ("scripts", "tests"):
        return True
    return False


def _detect_lex_kind(rel_path: str) -> str:
    if rel_path.endswith("_test.go"):
        return "go"
    if rel_path.endswith("_test.dart"):
        return "dart"
    if rel_path.endswith(".tftest.hcl"):
        return "hcl"
    if rel_path.endswith("_test.sh"):
        return "sh"
    if re.search(r"\.(?:test|spec)\.(?:[cm]?[jt]sx?)$", rel_path):
        return "js"
    return "unknown"


def strip_comments_lexical(src: str, rel_path: str) -> str:
    """Single-pass string-aware comment stripper preserving newlines and string literals."""
    kind = _detect_lex_kind(rel_path)
    if kind == "unknown":
        return src

    out: list[str] = []
    n = len(src)
    i = 0

    allow_slash_comments = kind in ("go", "js", "dart", "hcl")
    allow_block_comments = kind in ("go", "js", "dart", "hcl")
    nested_block_comments = kind == "dart"
    allow_hash_comments = kind in ("hcl", "sh")
    allow_backtick_raw = kind == "go"
    allow_backtick_template = kind == "js"
    allow_dart_strings = kind == "dart"
    sh_single_no_escape = kind == "sh"

    while i < n:
        ch = src[i]
        nxt = src[i + 1] if i + 1 < n else ""

        # Line comment: // ... \n
        if allow_slash_comments and ch == "/" and nxt == "/":
            out.append("  ")
            i += 2
            while i < n and src[i] != "\n":
                out.append(" ")
                i += 1
            continue

        # Block comment: /* ... */ (nested for Dart)
        if allow_block_comments and ch == "/" and nxt == "*":
            out.append("  ")
            i += 2
            depth = 1
            while i < n and depth > 0:
                if nested_block_comments and src[i] == "/" and i + 1 < n and src[i + 1] == "*":
                    depth += 1
                    out.append("  ")
                    i += 2
                elif src[i] == "*" and i + 1 < n and src[i + 1] == "/":
                    depth -= 1
                    out.append("  ")
                    i += 2
                else:
                    out.append("\n" if src[i] == "\n" else " ")
                    i += 1
            continue

        # Hash line comment: # ... \n (HCL anywhere outside strings; shell at token boundary)
        if allow_hash_comments and ch == "#":
            is_comment = True
            if kind == "sh":
                prev = src[i - 1] if i > 0 else "\n"
                is_comment = prev in (" ", "\t", "\n", "\r", ";", "&", "|", "(", ")")
            if is_comment:
                out.append(" ")
                i += 1
                while i < n and src[i] != "\n":
                    out.append(" ")
                    i += 1
                continue

        # Dart raw strings: r'''...''', r"""...""", r'...', r"..."
        if allow_dart_strings and ch == "r" and nxt in ("'", '"'):
            prev = src[i - 1] if i > 0 else ""
            if not (prev.isalnum() or prev == "_"):
                quote = nxt
                if src[i + 1 : i + 4] == quote * 3:
                    delim = quote * 3
                    out.append(src[i : i + 4])
                    i += 4
                    while i < n and src[i : i + 3] != delim:
                        out.append(src[i])
                        i += 1
                    if i < n:
                        out.append(delim)
                        i += 3
                    continue
                out.append(src[i : i + 2])
                i += 2
                while i < n and src[i] != quote and src[i] != "\n":
                    out.append(src[i])
                    i += 1
                if i < n:
                    out.append(src[i])
                    i += 1
                continue

        # Dart triple-quoted strings: '''...''' or """..."""
        if allow_dart_strings and ch in ("'", '"') and src[i : i + 3] == ch * 3:
            delim = ch * 3
            out.append(delim)
            i += 3
            while i < n and src[i : i + 3] != delim:
                if src[i] == "\\" and i + 1 < n:
                    out.append(src[i : i + 2])
                    i += 2
                else:
                    out.append(src[i])
                    i += 1
            if i < n:
                out.append(delim)
                i += 3
            continue

        # Go raw string literal: `...` (no backslash escapes)
        if allow_backtick_raw and ch == "`":
            out.append(ch)
            i += 1
            while i < n and src[i] != "`":
                out.append(src[i])
                i += 1
            if i < n:
                out.append(src[i])
                i += 1
            continue

        # JS/TS template literal: `...` (supports backslash escapes)
        if allow_backtick_template and ch == "`":
            out.append(ch)
            i += 1
            while i < n and src[i] != "`":
                if src[i] == "\\" and i + 1 < n:
                    out.append(src[i : i + 2])
                    i += 2
                else:
                    out.append(src[i])
                    i += 1
            if i < n:
                out.append(src[i])
                i += 1
            continue

        # Standard single or double quoted string literals
        if ch in ('"', "'"):
            quote = ch
            out.append(quote)
            i += 1
            no_escape = sh_single_no_escape and quote == "'"
            while i < n and src[i] != quote:
                if not no_escape and src[i] == "\\" and i + 1 < n:
                    out.append(src[i : i + 2])
                    i += 2
                else:
                    out.append(src[i])
                    i += 1
            if i < n:
                out.append(src[i])
                i += 1
            continue

        out.append(ch)
        i += 1

    return "".join(out)


def extract_python_test_names(text: str) -> tuple[str, ...]:
    """Extract executable Python test functions/async functions/classes via ast.parse."""
    try:
        tree = ast.parse(text)
    except SyntaxError:
        return ()

    names: list[str] = []
    for node in ast.walk(tree):
        if isinstance(node, (ast.FunctionDef, ast.AsyncFunctionDef)):
            if node.name.startswith("test_"):
                names.append(node.name)
        elif isinstance(node, ast.ClassDef):
            if node.name.startswith("Test"):
                names.append(node.name)
    return tuple(dict.fromkeys(names))


def extract_test_names(rel_path: str, text: str) -> tuple[str, ...]:
    """Extract only executable test function/case names (never comments or docstrings)."""
    if rel_path.endswith(".py"):
        return extract_python_test_names(text)

    code = strip_comments_lexical(text, rel_path)
    names: list[str] = []
    if rel_path.endswith("_test.go"):
        names.extend(GO_TEST_RE.findall(code))
        names.extend(GO_SUBTEST_RE.findall(code))
    elif rel_path.endswith("_test.dart") or re.search(
        r"\.(?:test|spec)\.(?:[cm]?[jt]sx?)$", rel_path
    ):
        names.extend(m[1] for m in JS_DART_TEST_RE.findall(code))
    elif rel_path.endswith("_test.sh"):
        names.extend(SH_FUNC_RE.findall(code))
    elif rel_path.endswith(".tftest.hcl"):
        names.extend(TF_RUN_RE.findall(code))
    return tuple(dict.fromkeys(names))


def _extract_ac_name_map(test_names: tuple[str, ...]) -> dict[str, str]:
    mapping: dict[str, str] = {}
    for name in test_names:
        for m in AC_IN_NAME_RE.finditer(name):
            num = str(int(m.group(1)))
            mapping.setdefault(num, name)
    return mapping


def _extract_pairs_from_strings(
    strings: tuple[str, ...] | list[str],
    known_tickets: set[str],
) -> frozenset[tuple[str, str]]:
    pairs: set[tuple[str, str]] = set()
    for s in strings:
        for m in PAIR_FWD_RE.finditer(s):
            tid = m.group(1).upper()
            if tid in known_tickets:
                pairs.add((tid, str(int(m.group(2)))))
        for m in PAIR_REV_RE.finditer(s):
            tid = m.group(2).upper()
            if tid in known_tickets:
                pairs.add((tid, str(int(m.group(1)))))
    return frozenset(pairs)


def index_test_files(repo_root: Path, known_tickets: set[str]) -> list[TestFileIndex]:
    indexed: list[TestFileIndex] = []
    for dirpath, dirnames, filenames in os.walk(repo_root):
        dirnames[:] = sorted(d for d in dirnames if d not in PRUNE_DIRS)
        base = Path(dirpath)
        for fname in sorted(filenames):
            full = base / fname
            rel = full.relative_to(repo_root)
            if not is_test_file(rel):
                continue
            try:
                text = full.read_text(encoding="utf-8", errors="ignore")
            except OSError:
                continue
            rel_posix = rel.as_posix()
            test_names = extract_test_names(rel_posix, text)
            if rel_posix.endswith(".py") and not (
                fname.endswith("_test.py") or fname.startswith("test_")
            ):
                if not test_names:
                    continue
            ac_to_name = _extract_ac_name_map(test_names)
            explicit_pairs = _extract_pairs_from_strings(test_names, known_tickets)
            header = "\n".join(text.splitlines()[:10])
            header_owners = frozenset(
                m.group(1).upper()
                for m in HEADER_OWNER_RE.finditer(header)
                if m.group(1).upper() in known_tickets
            )
            indexed.append(
                TestFileIndex(
                    rel_path=rel_posix,
                    ac_to_name=ac_to_name,
                    explicit_pairs=explicit_pairs,
                    header_owners=header_owners,
                )
            )
    return indexed


def _collect_yaml_ticket_ac_pairs(
    obj: Any,
    known_tickets: set[str],
    out: set[tuple[str, str]],
) -> None:
    if isinstance(obj, list):
        for item in obj:
            _collect_yaml_ticket_ac_pairs(item, known_tickets, out)
        return
    if isinstance(obj, str):
        out.update(_extract_pairs_from_strings((obj,), known_tickets))
        return
    if not isinstance(obj, dict):
        return

    tickets: list[str] = []
    for k in ("ticket", "ticket_id", "tickets"):
        v = obj.get(k)
        if isinstance(v, str) and v.strip():
            tickets.append(v.strip().upper())
        elif isinstance(v, list):
            for x in v:
                if isinstance(x, str) and x.strip():
                    tickets.append(x.strip().upper())

    ac_nums: list[str] = []
    for k in ("ac", "ac_id", "acs", "ac_ids"):
        v = obj.get(k)
        if isinstance(v, str) and v.strip():
            n = normalize_ac_number(v)
            if n:
                ac_nums.append(n)
        elif isinstance(v, list):
            for x in v:
                if isinstance(x, str) and x.strip():
                    n = normalize_ac_number(x)
                    if n:
                        ac_nums.append(n)

    for tid in tickets:
        if tid in known_tickets:
            for num in ac_nums:
                out.add((tid, num))

    for v in obj.values():
        if isinstance(v, (dict, list, str)):
            _collect_yaml_ticket_ac_pairs(v, known_tickets, out)


def index_case_files(
    repo_root: Path,
    cases_dir: Path,
    known_tickets: set[str],
) -> list[CaseFileIndex]:
    if not cases_dir.is_dir():
        return []
    indexed: list[CaseFileIndex] = []
    ac_catalog_resolved = (repo_root / AC_CATALOG_REL).resolve()
    for path in sorted(cases_dir.rglob("*.yaml")) + sorted(cases_dir.rglob("*.yml")):
        if not path.is_file():
            continue
        if path.resolve() == ac_catalog_resolved:
            continue
        try:
            text = path.read_text(encoding="utf-8", errors="ignore")
        except OSError:
            continue
        pairs: set[tuple[str, str]] = set()
        try:
            doc = yaml.safe_load(text)
            _collect_yaml_ticket_ac_pairs(doc, known_tickets, pairs)
        except yaml.YAMLError:
            pass
        try:
            rel_posix = path.resolve().relative_to(repo_root.resolve()).as_posix()
        except ValueError:
            rel_posix = path.as_posix()
        indexed.append(CaseFileIndex(rel_path=rel_posix, explicit_pairs=frozenset(pairs)))
    return indexed


def _sibling_test_paths(rel_path: str) -> list[str]:
    p = Path(rel_path)
    stem = p.stem
    parent = p.parent.as_posix()
    prefix = "" if parent in ("", ".") else parent + "/"
    candidates: list[str] = [rel_path]
    if p.suffix == ".go":
        candidates.append(f"{prefix}{stem}_test.go")
    elif p.suffix in (".ts", ".tsx", ".js", ".mjs", ".cjs"):
        candidates.append(f"{prefix}{stem}.test{p.suffix}")
        candidates.append(f"{prefix}{stem}.spec{p.suffix}")
    elif p.suffix == ".py":
        candidates.append(f"{prefix}{stem}_test.py")
        candidates.append(f"{prefix}test_{stem}.py")
    elif p.suffix == ".sh":
        candidates.append(f"{prefix}{stem}_test.sh")
    elif p.suffix == ".dart":
        candidates.append(f"{prefix}{stem}_test.dart")
    return candidates


def _is_file_like(path: str) -> bool:
    return path.endswith(FILE_SUFFIXES)


def ticket_scope_prefixes(ticket: dict[str, Any]) -> tuple[set[str], set[str]]:
    """Return (exact_files, dir_prefixes) strictly owned by a ticket."""
    exact_files: set[str] = set()
    dir_prefixes: set[str] = set()

    def add_path(raw: str) -> None:
        cleaned = raw.strip().lstrip("./").rstrip("/")
        if not cleaned or cleaned.startswith("art:"):
            return
        cleaned = re.sub(r"/\.\.\.$", "", cleaned)
        if not cleaned:
            return
        if _is_file_like(cleaned):
            for cand in _sibling_test_paths(cleaned):
                exact_files.add(cand)
        elif cleaned not in SHARED_UMBRELLA_DIRS:
            dir_prefixes.add(cleaned + "/")

    tech = ticket.get("technicalDetails") or {}
    for svc in tech.get("services") or []:
        if isinstance(svc, str):
            add_path(svc)

    for prod in ticket.get("produces") or []:
        if isinstance(prod, str):
            add_path(prod)

    for ac in ticket.get("acceptanceCriteria") or []:
        if not isinstance(ac, dict):
            continue
        text = str(ac.get("text", ""))
        if not text.strip().startswith("Test:"):
            continue
        for match in PATH_TOKEN_RE.finditer(text):
            token = match.group(1).rstrip(".,;:`'\"()")
            add_path(token)

    return exact_files, dir_prefixes


def file_in_scope(rel_path: str, exact_files: set[str], dir_prefixes: set[str]) -> bool:
    if rel_path in exact_files:
        return True
    return any(rel_path.startswith(prefix) for prefix in dir_prefixes)


def find_ac_coverage(
    ticket: dict[str, Any],
    ac_id: str,
    test_files: list[TestFileIndex],
    case_files: list[CaseFileIndex],
) -> CoverageMatch | None:
    ticket_id = str(ticket.get("tempId", "")).strip().upper()
    ac_num = normalize_ac_number(ac_id)
    if not ticket_id or ac_num is None:
        return None

    pair = (ticket_id, ac_num)

    # 1. Structured YAML case coverage under tests/plan/cases/**
    for cf in case_files:
        if pair in cf.explicit_pairs:
            return CoverageMatch(source=cf.rel_path, detail=f"yaml case ({ticket_id} {ac_id})")

    # 2. Ticket-scoped test files (or files explicitly owned in header) with a named AC<n> executable test
    exact_files, dir_prefixes = ticket_scope_prefixes(ticket)
    for tf in test_files:
        if ac_num not in tf.ac_to_name:
            continue
        if ticket_id in tf.header_owners or file_in_scope(tf.rel_path, exact_files, dir_prefixes):
            return CoverageMatch(source=tf.rel_path, detail=f"test {tf.ac_to_name[ac_num]}")

    # 3. Cross-repo executable test name explicitly pairing <TICKET> with AC<n>
    for tf in test_files:
        if pair in tf.explicit_pairs:
            return CoverageMatch(source=tf.rel_path, detail=f"explicit test ({ticket_id} {ac_id})")

    return None


def load_pack_tickets(pack_path: Path) -> list[dict[str, Any]]:
    if not pack_path.is_file():
        raise FileNotFoundError(f"ticket pack JSON not found: {pack_path}")
    data = json.loads(pack_path.read_text(encoding="utf-8"))
    if isinstance(data, list):
        return [t for t in data if isinstance(t, dict)]
    if isinstance(data, dict) and isinstance(data.get("tickets"), list):
        return [t for t in data["tickets"] if isinstance(t, dict)]
    raise ValueError(f"unsupported ticket pack JSON structure in {pack_path}")


def _local_git_env_vars() -> frozenset[str]:
    global _LOCAL_GIT_ENV_CACHE
    if _LOCAL_GIT_ENV_CACHE is not None:
        return _LOCAL_GIT_ENV_CACHE
    names = set(SCRUB_GIT_VARS_BASE)
    proc = subprocess.run(
        ["git", "rev-parse", "--local-env-vars"],
        capture_output=True,
        text=True,
        check=False,
    )
    if proc.returncode == 0:
        for line in proc.stdout.splitlines():
            tok = line.strip()
            if tok:
                names.add(tok)
    _LOCAL_GIT_ENV_CACHE = frozenset(names)
    return _LOCAL_GIT_ENV_CACHE


def merged_ticket_ids(repo_root: Path) -> set[str]:
    """Read merged `Ticket: <ID>` trailers from git log; fails closed on git errors."""
    scrub = _local_git_env_vars()
    clean_env = {k: v for k, v in os.environ.items() if k not in scrub}
    proc = subprocess.run(
        ["git", "log", "-i", "--grep=^[[:space:]]*Ticket:", "--format=%B", "HEAD"],
        cwd=str(repo_root),
        env=clean_env,
        capture_output=True,
        text=True,
        check=False,
    )
    if proc.returncode != 0:
        detail = proc.stderr.strip() or f"exit status {proc.returncode}"
        raise RuntimeError(f"git log failed in {repo_root}: {detail}")
    return {m.group(1).strip().upper() for m in TICKET_TRAILER_RE.finditer(proc.stdout)}


def evaluate_coverage(
    *,
    repo_root: Path,
    pack_path: Path,
    cases_dir: Path,
    ticket_filters: list[str] | None = None,
    merged_only: bool = False,
) -> dict[str, Any]:
    all_tickets = load_pack_tickets(pack_path)
    by_id = {str(t.get("tempId", "")).strip(): t for t in all_tickets if t.get("tempId")}

    if ticket_filters:
        unknown = [tid for tid in ticket_filters if tid not in by_id]
        if unknown:
            raise KeyError(f"unknown ticket id(s): {', '.join(unknown)}")
        tickets = [by_id[tid] for tid in ticket_filters]
    elif merged_only:
        merged = merged_ticket_ids(repo_root)
        tickets = [t for t in all_tickets if str(t.get("tempId", "")).strip().upper() in merged]
    else:
        tickets = all_tickets

    known_tickets = {str(t.get("tempId", "")).strip().upper() for t in tickets if t.get("tempId")}
    test_files = index_test_files(repo_root, known_tickets)
    case_files = index_case_files(repo_root, cases_dir, known_tickets)

    total_acs = 0
    covered: list[dict[str, Any]] = []
    missing: list[dict[str, Any]] = []

    for ticket in tickets:
        tid = str(ticket.get("tempId", "")).strip()
        for ac in ticket.get("acceptanceCriteria") or []:
            if not isinstance(ac, dict):
                continue
            ac_id = str(ac.get("id", "")).strip()
            if not ac_id:
                continue
            total_acs += 1
            match = find_ac_coverage(ticket, ac_id, test_files, case_files)
            if match is not None:
                covered.append({
                    "ticket": tid,
                    "ac_id": ac_id,
                    "kind": str(ac.get("kind", "")),
                    "source": match.source,
                    "detail": match.detail,
                })
            else:
                missing.append({
                    "ticket": tid,
                    "ac_id": ac_id,
                    "kind": str(ac.get("kind", "")),
                    "text": str(ac.get("text", "")),
                })

    return {
        "tickets_checked": len(tickets),
        "total_acs": total_acs,
        "covered_acs": len(covered),
        "missing_acs": len(missing),
        "covered": covered,
        "missing": missing,
    }


def _short(text: str, limit: int = 96) -> str:
    single = " ".join(text.split())
    if len(single) <= limit:
        return single
    return single[: limit - 3] + "..."


def run_cli(argv: list[str] | None = None) -> int:
    if hasattr(signal, "SIGPIPE"):
        signal.signal(signal.SIGPIPE, signal.SIG_DFL)

    parser = argparse.ArgumentParser(
        prog="scripts/testplan/coverage.py",
        description="Verify every ticket AC id in the pack JSON has a referencing test or case.",
    )
    parser.add_argument(
        "--repo-root",
        default=str(REPO_ROOT),
        help="Repository root directory (default: auto-detected).",
    )
    parser.add_argument(
        "--pack",
        default=str(DEFAULT_PACK),
        help="Path to HUGO_TICKETS.json relative to repo root or absolute.",
    )
    parser.add_argument(
        "--cases-dir",
        default=str(DEFAULT_CASES_DIR),
        help="Path to tests/plan/cases relative to repo root or absolute.",
    )
    parser.add_argument(
        "--ticket",
        action="append",
        default=[],
        help="Check only the named ticket tempId (repeatable).",
    )
    parser.add_argument(
        "--merged-only",
        action="store_true",
        help="Check only tickets merged in git history (Ticket: <ID> trailer).",
    )
    parser.add_argument(
        "--json",
        action="store_true",
        help="Emit structured JSON output.",
    )
    parser.add_argument(
        "--log-json",
        action="store_true",
        help="Emit structured con.con_testplan JSON log line to stderr.",
    )
    parser.add_argument(
        "--selftest",
        action="store_true",
        help="Run built-in AC-1..AC-3 verification test suite.",
    )

    args = parser.parse_args(argv)
    if args.selftest:
        return run_selftest()

    repo_root = Path(args.repo_root).resolve()
    pack_path = Path(args.pack)
    if not pack_path.is_absolute():
        pack_path = repo_root / pack_path
    cases_dir = Path(args.cases_dir)
    if not cases_dir.is_absolute():
        cases_dir = repo_root / cases_dir

    buildinfo = resolve_buildinfo(repo_root)
    try:
        report = evaluate_coverage(
            repo_root=repo_root,
            pack_path=pack_path,
            cases_dir=cases_dir,
            ticket_filters=args.ticket or None,
            merged_only=args.merged_only,
        )
    except (FileNotFoundError, KeyError, ValueError, RuntimeError) as exc:
        print(f"coverage: error: {exc}", file=sys.stderr)
        return 2

    passed = report["missing_acs"] == 0
    outcome = "passed" if passed else "failed"
    log_json = args.log_json or os.environ.get("HUGO_LOG_JSON") == "1"
    emit_event(
        buildinfo=buildinfo,
        outcome=outcome,
        level="info" if passed else "error",
        msg=f"coverage check {outcome}: {report['covered_acs']}/{report['total_acs']} ACs covered",
        extra={
            "tickets_checked": report["tickets_checked"],
            "total_acs": report["total_acs"],
            "covered_acs": report["covered_acs"],
            "missing_acs": report["missing_acs"],
        },
        enabled=log_json,
    )

    if args.json:
        payload = {
            "version": buildinfo.get("VERSION", ""),
            "commit": buildinfo.get("COMMIT_HASH", ""),
            "outcome": outcome,
            **report,
        }
        print(json.dumps(payload, indent=2))
    else:
        for item in report["missing"]:
            print(f"MISSING {item['ticket']} {item['ac_id']}: {_short(item['text'])}")
        if passed:
            print(
                f"OK: {report['covered_acs']}/{report['total_acs']} acceptance criteria "
                f"covered across {report['tickets_checked']} ticket(s)"
            )
        else:
            print(
                f"FAIL: {report['missing_acs']} uncovered acceptance criteria "
                f"out of {report['total_acs']} across {report['tickets_checked']} ticket(s)"
            )

    return 0 if passed else 1


def _count_yaml_items_glob(repo_root: Path, pattern: str) -> int:
    total = 0
    for hit in sorted(glob.glob(str(repo_root / pattern), recursive=True)):
        p = Path(hit)
        if not p.is_file():
            continue
        doc = yaml.safe_load(p.read_text(encoding="utf-8"))
        if isinstance(doc, list):
            total += len(doc)
        elif isinstance(doc, dict):
            list_counts = [len(v) for v in doc.values() if isinstance(v, list)]
            if list_counts:
                total += sum(list_counts)
            elif doc:
                total += 1
    return total


class ConTestplanSelfTest(unittest.TestCase):
    """Named tests for CON-TESTPLAN acceptance criteria AC-1, AC-2, AC-3."""

    REQUIRED_FACETS = (
        "unit",
        "contract",
        "conformance",
        "integration",
        "browser",
        "e2e",
        "security",
        "failover",
        "load",
        "install",
        "visual",
        "accessibility",
    )

    def test_AC1_make_test_plan_lists_every_facet_with_command_and_catalog_count(self) -> None:
        """AC-1: make test-plan lists every facet with its command, valid owner_ticket, and live catalog count."""
        matrix_path = REPO_ROOT / "tests" / "plan" / "runner" / "matrix.yaml"
        self.assertTrue(matrix_path.is_file(), f"missing {matrix_path}")
        matrix = yaml.safe_load(matrix_path.read_text(encoding="utf-8"))
        matrix_facets = {f["name"]: f for f in matrix["facets"]}

        pack_tickets = load_pack_tickets(REPO_ROOT / DEFAULT_PACK)
        valid_ticket_ids = {str(t.get("tempId", "")).strip() for t in pack_tickets}

        for req in self.REQUIRED_FACETS:
            self.assertIn(req, matrix_facets, f"matrix.yaml missing required facet '{req}'")

        for name, facet in matrix_facets.items():
            owner = str(facet.get("owner_ticket", "")).strip()
            self.assertIn(
                owner,
                valid_ticket_ids,
                f"matrix.yaml facet '{name}' has non-existent owner_ticket '{owner}'",
            )

        proc = subprocess.run(
            ["make", "--no-print-directory", "test-plan"],
            cwd=str(REPO_ROOT),
            capture_output=True,
            text=True,
            check=False,
        )
        self.assertEqual(proc.returncode, 0, f"make test-plan failed:\n{proc.stdout}\n{proc.stderr}")

        json_proc = subprocess.run(
            [sys.executable, str(REPO_ROOT / "tests/plan/runner/run.py"), "list", "--json"],
            cwd=str(REPO_ROOT),
            capture_output=True,
            text=True,
            check=False,
        )
        self.assertEqual(json_proc.returncode, 0, f"run.py list --json failed:\n{json_proc.stderr}")
        payload = json.loads(json_proc.stdout)
        by_name = {f["name"]: f for f in payload["facets"]}

        self.assertEqual(len(by_name), len(matrix_facets))
        for name, facet in matrix_facets.items():
            self.assertIn(name, proc.stdout, f"make test-plan output missing facet '{name}'")
            self.assertIn(facet["command"], proc.stdout, f"make test-plan missing command for '{name}'")
            self.assertIn(name, by_name)
            self.assertIsInstance(by_name[name]["catalog_count"], int)
            self.assertGreaterEqual(by_name[name]["catalog_count"], 0)
            self.assertNotRegex(
                facet["command"],
                rf"\bmake\s+test\b.*\bFACET={re.escape(name)}\b",
                f"facet '{name}' command must not recurse into itself",
            )

        api_expected = _count_yaml_items_glob(REPO_ROOT, "tests/plan/cases/api/*.yaml")
        ui_expected = _count_yaml_items_glob(REPO_ROOT, "tests/plan/cases/ui/*.yaml")
        e2e_expected = _count_yaml_items_glob(REPO_ROOT, "tests/plan/cases/e2e/*.yaml")
        acc_expected = _count_yaml_items_glob(REPO_ROOT, "tests/plan/cases/acceptance/*.yaml")

        self.assertGreater(by_name["unit"]["catalog_count"], 0)
        self.assertEqual(by_name["contract"]["catalog_count"], api_expected)
        self.assertGreaterEqual(by_name["contract"]["catalog_count"], 164)
        self.assertGreater(by_name["conformance"]["catalog_count"], 0)
        self.assertEqual(by_name["ui-web"]["catalog_count"], ui_expected)
        self.assertGreaterEqual(by_name["ui-web"]["catalog_count"], 135)
        self.assertEqual(by_name["e2e"]["catalog_count"], e2e_expected)
        self.assertGreaterEqual(by_name["e2e"]["catalog_count"], 7)
        self.assertEqual(by_name["acceptance"]["catalog_count"], acc_expected)
        self.assertGreaterEqual(by_name["acceptance"]["catalog_count"], 10)
        self.assertGreater(by_name["otel"]["catalog_count"], 0)
        self.assertIs(by_name["acceptance"]["include_in_all"], False)

    def test_AC2_coverage_exits_1_listing_ticket_and_ac_id_when_uncovered(self) -> None:
        """AC-2: Uncovered ACs exit 1; lexical stripping, AST extraction, Playwright/async matching, and git trailer edge cases."""
        # 1. Lexical comment stripping preserves tests between strings with /* and */ and strips trailing // & HCL /* */.
        go_src = (
            'package lex\nimport "testing"\n'
            'const a = "open /* not a comment"\n'
            'func TestAC1_BetweenSlashStarStrings(t *testing.T) {\n'
            '    _ = `raw /* literal` // t.Run("AC2_trailing_comment", func(t *testing.T) {})\n'
            '}\n'
            'const b = "close */ not a comment"\n'
        )
        go_names = extract_test_names("pkg/lex/lex_test.go", go_src)
        self.assertIn("TestAC1_BetweenSlashStarStrings", go_names)
        self.assertNotIn("AC2_trailing_comment", go_names)

        hcl_src = (
            '/* run "AC2_block_commented" {\n  command = plan\n} */\n'
            '# run "AC3_hash_commented" {}\n'
            'run "AC1_real_hcl_test" {\n  command = plan\n}\n'
        )
        hcl_names = extract_test_names("deploy/terraform/mod/tests/a.tftest.hcl", hcl_src)
        self.assertEqual(hcl_names, ("AC1_real_hcl_test",))

        # 2. Playwright test.describe / non-skip modifiers vs .skip / .todo.
        ts_src = (
            "test.describe('AC1: suite title', () => {\n"
            "  test.describe.parallel('AC2: parallel suite', () => {});\n"
            "  test.each([1, 2])('AC3: parameterized %i', () => {});\n"
            "  test.skip('AC4: skipped must not count', () => {});\n"
            "  test.todo('AC5: todo must not count');\n"
            "  test.describe.skip('AC6: skipped describe must not count', () => {});\n"
            "});\n"
        )
        ts_names = extract_test_names("tests/playwright/sample.spec.ts", ts_src)
        self.assertIn("AC1: suite title", ts_names)
        self.assertIn("AC2: parallel suite", ts_names)
        self.assertIn("AC3: parameterized %i", ts_names)
        for skipped in ("AC4: skipped must not count", "AC5: todo must not count", "AC6: skipped describe must not count"):
            self.assertNotIn(skipped, ts_names)

        # 3. Python AST handles async def and ignores docstrings containing fake def test_.
        py_src = (
            '"""\ndef test_AC2_inside_docstring(): pass\n"""\n'
            "async def test_AC1_async_handler():\n"
            "    return True\n"
        )
        py_names = extract_test_names("tests/test_async.py", py_src)
        self.assertEqual(py_names, ("test_AC1_async_handler",))

        # 4. Trailer regex: case-insensitive, horizontal whitespace only (cannot cross newline).
        self.assertEqual(
            [m.group(1).upper() for m in TICKET_TRAILER_RE.finditer("ticket: g-verify\nTicket:\nT-FAKE\n  TICKET:   INF-REPO  \n")],
            ["G-VERIFY", "INF-REPO"],
        )

        # 5. End-to-end CLI fixture covering missing ACs, comments, single-letter gate IDs, and git isolation.
        with tempfile.TemporaryDirectory(prefix="hugo-coverage-ac2-") as tmp:
            root = Path(tmp)
            (root / "pkg" / "alpha").mkdir(parents=True)
            (root / "pkg" / "beta").mkdir(parents=True)
            (root / "pkg" / "comments").mkdir(parents=True)
            (root / "scripts" / "gates").mkdir(parents=True)
            (root / "tests" / "plan" / "cases" / "api").mkdir(parents=True)
            (root / "tests" / "plan" / "cases" / "tickets").mkdir(parents=True)

            (root / "pkg" / "alpha" / "alpha_test.go").write_text(
                'package alpha\nimport "testing"\nfunc TestAC1_AlphaHappy(t *testing.T) {}\n',
                encoding="utf-8",
            )
            (root / "tests" / "plan" / "cases" / "api" / "alpha.yaml").write_text(
                "cases:\n  - id: alpha-ac2\n    ticket: T-ALPHA\n    ac: AC-2\n",
                encoding="utf-8",
            )
            (root / "pkg" / "beta" / "beta_test.go").write_text(
                'package beta\nimport "testing"\n'
                "func TestAC1_BetaHappy(t *testing.T) {}\n"
                "func TestAC10_BetaExtra(t *testing.T) {}\n",
                encoding="utf-8",
            )
            (root / "scripts" / "gates" / "gverify_test.sh").write_text(
                "#!/usr/bin/env bash\n"
                "# Acceptance tests for G-VERIFY\n"
                "test_AC1_gverify_dry_run() { :; }\n",
                encoding="utf-8",
            )
            (root / "pkg" / "comments" / "comment_only_test.go").write_text(
                "package comments\n"
                "// T-COMMENT AC-1: just a comment, no executable test\n"
                "/* T-COMMENT AC-2: block comment only */\n",
                encoding="utf-8",
            )
            (root / "pkg" / "comments" / "comment_only_test.sh").write_text(
                "#!/usr/bin/env bash\n"
                "# Acceptance tests for T-COMMENT\n"
                "# - AC-1: comment only\n"
                "# - AC-2: comment only\n",
                encoding="utf-8",
            )
            (root / "pkg" / "comments" / "test_docstring_only.py").write_text(
                '"""T-COMMENT AC-3 docstring only;\ndef test_AC3_fake(): pass\n"""\n'
                "# T-COMMENT AC-1\n",
                encoding="utf-8",
            )
            (root / "tests" / "plan" / "cases" / "tickets" / "acceptance-criteria.yaml").write_text(
                "criteria:\n  - ticket: T-BETA\n    ac: AC-2\n  - ticket: T-BETA\n    ac: AC-3\n",
                encoding="utf-8",
            )

            pack_file = root / "pack.json"
            pack_file.write_text(
                json.dumps({
                    "tickets": [
                        {
                            "tempId": "T-ALPHA",
                            "technicalDetails": {"services": ["pkg/alpha/"]},
                            "produces": [],
                            "acceptanceCriteria": [
                                {"id": "AC-1", "kind": "happy", "text": "alpha happy"},
                                {"id": "AC-2", "kind": "negative", "text": "alpha yaml case"},
                            ],
                        },
                        {
                            "tempId": "G-VERIFY",
                            "technicalDetails": {"services": ["scripts/gates/gverify/"]},
                            "produces": ["scripts/gates/gverify.sh"],
                            "acceptanceCriteria": [
                                {"id": "AC-1", "kind": "happy", "text": "single-letter gate ID"},
                            ],
                        },
                        {
                            "tempId": "T-BETA",
                            "technicalDetails": {"services": ["pkg/beta/"]},
                            "produces": [],
                            "acceptanceCriteria": [
                                {"id": "AC-1", "kind": "happy", "text": "beta happy"},
                                {"id": "AC-2", "kind": "negative", "text": "beta missing negative"},
                                {"id": "AC-3", "kind": "nfr", "text": "beta missing nfr"},
                            ],
                        },
                        {
                            "tempId": "T-COMMENT",
                            "technicalDetails": {"services": ["pkg/comments/"]},
                            "produces": [],
                            "acceptanceCriteria": [
                                {"id": "AC-1", "kind": "happy", "text": "comment-only must fail"},
                                {"id": "AC-2", "kind": "negative", "text": "block-comment-only must fail"},
                                {"id": "AC-3", "kind": "nfr", "text": "docstring-only must fail"},
                            ],
                        },
                    ]
                }),
                encoding="utf-8",
            )

            proc = subprocess.run(
                [
                    sys.executable,
                    str(Path(__file__).resolve()),
                    "--repo-root",
                    str(root),
                    "--pack",
                    str(pack_file),
                    "--cases-dir",
                    str(root / "tests/plan/cases"),
                ],
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertEqual(
                proc.returncode,
                1,
                f"expected exit 1, got {proc.returncode}:\n{proc.stdout}\n{proc.stderr}",
            )
            self.assertIn("T-BETA AC-2", proc.stdout)
            self.assertIn("T-BETA AC-3", proc.stdout)
            self.assertIn("T-COMMENT AC-1", proc.stdout)
            self.assertIn("T-COMMENT AC-2", proc.stdout)
            self.assertIn("T-COMMENT AC-3", proc.stdout)
            self.assertNotIn("T-ALPHA", proc.stdout)
            self.assertNotIn("G-VERIFY", proc.stdout)
            self.assertNotIn("T-BETA AC-1", proc.stdout)

            ok_proc = subprocess.run(
                [
                    sys.executable,
                    str(Path(__file__).resolve()),
                    "--repo-root",
                    str(root),
                    "--pack",
                    str(pack_file),
                    "--cases-dir",
                    str(root / "tests/plan/cases"),
                    "--ticket",
                    "T-ALPHA",
                    "--ticket",
                    "G-VERIFY",
                ],
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertEqual(
                ok_proc.returncode,
                0,
                f"expected exit 0 for T-ALPHA & G-VERIFY:\n{ok_proc.stdout}\n{ok_proc.stderr}",
            )

            # Verify AC-1 does NOT false-match TestAC10_BetaExtra when AC-1 test is absent.
            (root / "pkg" / "beta" / "beta_test.go").write_text(
                'package beta\nimport "testing"\nfunc TestAC10_BetaExtra(t *testing.T) {}\n',
                encoding="utf-8",
            )
            boundary_proc = subprocess.run(
                [
                    sys.executable,
                    str(Path(__file__).resolve()),
                    "--repo-root",
                    str(root),
                    "--pack",
                    str(pack_file),
                    "--cases-dir",
                    str(root / "tests/plan/cases"),
                    "--ticket",
                    "T-BETA",
                ],
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertEqual(boundary_proc.returncode, 1)
            self.assertIn("T-BETA AC-1", boundary_proc.stdout)

            # Verify --merged-only fails closed even when caller sets GIT_DIR pointing elsewhere.
            nongit_proc = subprocess.run(
                [
                    sys.executable,
                    str(Path(__file__).resolve()),
                    "--repo-root",
                    str(root),
                    "--pack",
                    str(pack_file),
                    "--cases-dir",
                    str(root / "tests/plan/cases"),
                    "--merged-only",
                ],
                env={**os.environ, "GIT_DIR": str(REPO_ROOT / ".git"), "GIT_COMMON_DIR": str(REPO_ROOT / ".git")},
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertEqual(nongit_proc.returncode, 2)
            self.assertIn("git log failed", nongit_proc.stderr)

            # Verify case-insensitive `ticket:` trailer in an isolated git repo with poisoned GIT_DIR.
            git_repo = root / "mini-repo"
            git_repo.mkdir()
            clean_git_env = {k: v for k, v in os.environ.items() if k not in _local_git_env_vars()}
            subprocess.run(["git", "init", "-q"], cwd=str(git_repo), env=clean_git_env, check=True)
            subprocess.run(["git", "config", "user.email", "test@acme.test"], cwd=str(git_repo), env=clean_git_env, check=True)
            subprocess.run(["git", "config", "user.name", "Test"], cwd=str(git_repo), env=clean_git_env, check=True)
            (git_repo / "README.md").write_text("hi\n", encoding="utf-8")
            subprocess.run(["git", "add", "README.md"], cwd=str(git_repo), env=clean_git_env, check=True)
            subprocess.run(
                ["git", "commit", "-q", "-m", "feat: lower trailer\n\nticket: g-verify\nTicket:\nT-FAKE\n"],
                cwd=str(git_repo),
                env=clean_git_env,
                check=True,
            )
            prev_git_dir = os.environ.get("GIT_DIR")
            os.environ["GIT_DIR"] = str(REPO_ROOT / ".git")
            try:
                found_ids = merged_ticket_ids(git_repo)
            finally:
                if prev_git_dir is None:
                    os.environ.pop("GIT_DIR", None)
                else:
                    os.environ["GIT_DIR"] = prev_git_dir
            self.assertEqual(found_ids, {"G-VERIFY"})

    def test_AC3_clean_checkout_con_testplan_targets_summary_and_docs(self) -> None:
        """AC-3: CON-TESTPLAN self-coverage, make targets, HUGO_ENV sync, visual browser gating, and docs."""
        # 1. CON-TESTPLAN's own ACs must all be covered.
        cov_proc = subprocess.run(
            [
                sys.executable,
                str(Path(__file__).resolve()),
                "--ticket",
                "CON-TESTPLAN",
                "--json",
            ],
            cwd=str(REPO_ROOT),
            capture_output=True,
            text=True,
            check=False,
        )
        self.assertEqual(
            cov_proc.returncode,
            0,
            f"CON-TESTPLAN coverage failed:\n{cov_proc.stdout}\n{cov_proc.stderr}",
        )
        cov_data = json.loads(cov_proc.stdout)
        self.assertEqual(cov_data["total_acs"], 3)
        self.assertEqual(cov_data["missing_acs"], 0)

        # 2. make help must expose test-plan, test, test-all, test-coverage.
        help_proc = subprocess.run(
            ["make", "--no-print-directory", "help"],
            cwd=str(REPO_ROOT),
            capture_output=True,
            text=True,
            check=False,
        )
        self.assertEqual(help_proc.returncode, 0, help_proc.stderr)
        for target in ("test-plan", "test", "test-all", "test-coverage"):
            self.assertIn(f"  {target} ", help_proc.stdout, f"make help missing target '{target}'")

        # 3. Unknown facet must fail cleanly with exit 2.
        bad_proc = subprocess.run(
            [
                sys.executable,
                str(REPO_ROOT / "tests/plan/runner/run.py"),
                "run",
                "--facet",
                "does-not-exist",
            ],
            cwd=str(REPO_ROOT),
            capture_output=True,
            text=True,
            check=False,
        )
        self.assertEqual(bad_proc.returncode, 2)
        self.assertIn("unknown facet", bad_proc.stderr)

        # 4. Re-entrancy guard blocks recursive facet execution.
        reent_env = {**os.environ, "HUGO_TESTPLAN_STACK": "conformance"}
        reent_proc = subprocess.run(
            [
                sys.executable,
                str(REPO_ROOT / "tests/plan/runner/run.py"),
                "run",
                "--facet",
                "conformance",
            ],
            cwd=str(REPO_ROOT),
            env=reent_env,
            capture_output=True,
            text=True,
            check=False,
        )
        self.assertEqual(reent_proc.returncode, 1)
        self.assertIn("re-entrant", reent_proc.stderr)

        # 5. ENV and HUGO_ENV always synchronize on explicit --env override (never stale HUGO_ENV).
        with tempfile.TemporaryDirectory(prefix="hugo-env-sync-") as tmp:
            custom_matrix = Path(tmp) / "matrix.yaml"
            custom_matrix.write_text(
                yaml.safe_dump({
                    "schema_version": 1,
                    "facets": [{
                        "name": "envcheck",
                        "command": 'printf "ENV=%s HUGO_ENV=%s" "$ENV" "$HUGO_ENV"',
                        "runs": "local",
                        "catalog": "none",
                        "default_env": "local",
                    }],
                }),
                encoding="utf-8",
            )
            env_sync_proc = subprocess.run(
                [
                    sys.executable,
                    str(REPO_ROOT / "tests/plan/runner/run.py"),
                    "--matrix",
                    str(custom_matrix),
                    "run",
                    "--facet",
                    "envcheck",
                    "--env",
                    "dev",
                    "--json",
                ],
                cwd=str(REPO_ROOT),
                env={**os.environ, "HUGO_ENV": "prod", "ENV": "staging"},
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertEqual(env_sync_proc.returncode, 0, env_sync_proc.stderr)
            env_res = json.loads(env_sync_proc.stdout)
            self.assertEqual(env_res["stdout"].strip(), "ENV=dev HUGO_ENV=dev")

        # 6. playwright.visual.config.mjs defaults to chromium only and enables all 3 on PW_ALL_BROWSERS=1.
        pw_cfg = REPO_ROOT / "tests" / "plan" / "runner" / "playwright.visual.config.mjs"
        node_check = "import(process.argv[1]).then(m => console.log(JSON.stringify(m.default.projects.map(p => p.name))))"
        default_pw = subprocess.run(
            ["node", "-e", node_check, str(pw_cfg)],
            env={k: v for k, v in os.environ.items() if k not in ("PW_ALL_BROWSERS", "PW_PROJECT")},
            capture_output=True,
            text=True,
            check=False,
        )
        self.assertEqual(default_pw.returncode, 0, default_pw.stderr)
        self.assertEqual(json.loads(default_pw.stdout), ["chromium"])

        all_pw = subprocess.run(
            ["node", "-e", node_check, str(pw_cfg)],
            env={**os.environ, "PW_ALL_BROWSERS": "1"},
            capture_output=True,
            text=True,
            check=False,
        )
        self.assertEqual(all_pw.returncode, 0, all_pw.stderr)
        self.assertEqual(json.loads(all_pw.stdout), ["chromium", "firefox", "webkit"])

        # 7. --json captures child output so stdout remains valid JSON.
        json_run_proc = subprocess.run(
            [
                sys.executable,
                str(REPO_ROOT / "tests/plan/runner/run.py"),
                "run",
                "--facet",
                "conformance",
                "--json",
            ],
            cwd=str(REPO_ROOT),
            capture_output=True,
            text=True,
            check=False,
        )
        self.assertEqual(json_run_proc.returncode, 0, json_run_proc.stderr)
        json_run_data = json.loads(json_run_proc.stdout)
        self.assertEqual(json_run_data["name"], "conformance")
        self.assertEqual(json_run_data["status"], "passed")

        # 8. test-all writes <results-dir>/<version>/summary.json excluding meta-gate acceptance by default.
        expected_version = resolve_buildinfo(REPO_ROOT)["VERSION"]
        with tempfile.TemporaryDirectory(prefix="hugo-testall-ac3-") as tmp:
            all_proc = subprocess.run(
                [
                    sys.executable,
                    str(REPO_ROOT / "tests/plan/runner/run.py"),
                    "all",
                    "--dry-run",
                    "--allow-unimplemented",
                    "--results-dir",
                    tmp,
                    "--json",
                ],
                cwd=str(REPO_ROOT),
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertEqual(
                all_proc.returncode,
                0,
                f"run.py all dry-run failed:\n{all_proc.stdout}\n{all_proc.stderr}",
            )
            stdout_summary = json.loads(all_proc.stdout)
            summary_path = Path(tmp) / expected_version / "summary.json"
            self.assertTrue(summary_path.is_file(), f"missing summary.json at {summary_path}")
            summary = json.loads(summary_path.read_text(encoding="utf-8"))
            self.assertEqual(summary["version"], expected_version)
            self.assertEqual(stdout_summary["version"], expected_version)
            self.assertEqual(summary["event"], "con.con_testplan")
            self.assertEqual(summary["outcome"], "passed")
            facet_names = [f["name"] for f in summary["facets"]]
            self.assertNotIn("acceptance", facet_names)
            self.assertEqual(summary["totals"]["total"], len(summary["facets"]))
            self.assertGreaterEqual(summary["totals"]["total"], len(self.REQUIRED_FACETS))

        # 9. CONTRIBUTING.md covers case files, facets, and personas.
        contrib = (REPO_ROOT / "tests" / "plan" / "CONTRIBUTING.md").read_text(encoding="utf-8").lower()
        for keyword in ("case file", "facet", "persona", "matrix.yaml", "coverage.py"):
            self.assertIn(keyword, contrib, f"tests/plan/CONTRIBUTING.md missing '{keyword}'")


def run_selftest() -> int:
    suite = unittest.defaultTestLoader.loadTestsFromTestCase(ConTestplanSelfTest)
    result = unittest.TextTestRunner(verbosity=2).run(suite)
    return 0 if result.wasSuccessful() else 1


if __name__ == "__main__":
    raise SystemExit(run_cli())

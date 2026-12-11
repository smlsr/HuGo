#!/usr/bin/env python3
"""HUGO test-plan matrix inspector and facet runner (CON-TESTPLAN).

Reads tests/plan/runner/matrix.yaml, computes live catalog counts, runs
individual facets (`make test FACET=<name>`), and runs every non-meta-gate facet
in order (`make test-all`) writing tests/plan/results/<version>/summary.json.
"""

from __future__ import annotations

import argparse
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
import time
from typing import Any

import yaml


REPO_ROOT = Path(__file__).resolve().parents[3]
DEFAULT_MATRIX = Path("tests/plan/runner/matrix.yaml")
DEFAULT_RESULTS_DIR = Path("tests/plan/results")
STACK_ENV_VAR = "HUGO_TESTPLAN_STACK"
ALL_SENTINEL = "__all__"

SCRUB_MAKE_VARS = frozenset({
    "MAKEFLAGS",
    "MFLAGS",
    "MAKEOVERRIDES",
    "GNUMAKEFLAGS",
    "FACET",
})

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
})

SELF_RECURSIVE_RE = re.compile(r"\bmake\s+test\b[^\n]*\bFACET\s*=\s*([a-zA-Z0-9_.-]+)")
OTEL_INSTRUMENT_RE = re.compile(r"^\|\s*`?(hugo\.[a-zA-Z0-9_.-]+)`?\s*\|")
MAX_CAPTURED_OUTPUT_CHARS = 16_384


def utc_now_iso() -> str:
    return datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%S.%fZ")


def parse_stack(raw: str | None) -> list[str]:
    if not raw:
        return []
    return [tok.strip() for tok in raw.split(",") if tok.strip()]


def resolve_buildinfo(repo_root: Path) -> dict[str, str]:
    """Read version/commit metadata from scripts/buildinfo.sh (never hard-coded)."""
    script = repo_root / "scripts" / "buildinfo.sh"
    if not script.is_file():
        raise RuntimeError(f"missing buildinfo script: {script}")

    proc = subprocess.run(
        ["bash", str(script), "--env"],
        cwd=str(repo_root),
        capture_output=True,
        text=True,
        check=True,
    )
    info: dict[str, str] = {}
    for line in proc.stdout.splitlines():
        line = line.strip()
        if not line or "=" not in line:
            continue
        key, val = line.split("=", 1)
        info[key.strip()] = val.strip().strip('"').strip("'")

    version = info.get("VERSION", "").strip()
    commit = info.get("COMMIT_HASH", "").strip()
    if not version or not commit:
        raise RuntimeError(f"buildinfo.sh --env missing VERSION or COMMIT_HASH: {info}")
    return info


def emit_event(
    *,
    buildinfo: dict[str, str],
    outcome: str,
    msg: str,
    level: str = "info",
    run_id: str = "",
    extra: dict[str, Any] | None = None,
    enabled: bool = False,
) -> dict[str, Any]:
    """Build (and optionally print to stderr) a structured con.con_testplan log line."""
    record: dict[str, Any] = {
        "ts": utc_now_iso(),
        "level": level,
        "msg": msg,
        "event": "con.con_testplan",
        "service": "hugo-testplan",
        "version": buildinfo.get("VERSION", ""),
        "commit": buildinfo.get("COMMIT_HASH", ""),
        "trace_id": secrets.token_hex(16),
        "span_id": secrets.token_hex(8),
        "account_id": "",
        "bot_id": "",
        "run_id": run_id or secrets.token_hex(8),
        "outcome": outcome,
    }
    if extra:
        record.update(extra)
    if enabled:
        print(json.dumps(record, sort_keys=True), file=sys.stderr)
    return record


def load_matrix(matrix_path: Path) -> list[dict[str, Any]]:
    if not matrix_path.is_file():
        raise FileNotFoundError(f"matrix file not found: {matrix_path}")
    data = yaml.safe_load(matrix_path.read_text(encoding="utf-8"))
    if not isinstance(data, dict) or not isinstance(data.get("facets"), list):
        raise ValueError(f"matrix file must contain top-level 'facets' list: {matrix_path}")

    facets: list[dict[str, Any]] = []
    seen: set[str] = set()
    for idx, item in enumerate(data["facets"]):
        if not isinstance(item, dict):
            raise ValueError(f"facet #{idx} must be a mapping")
        for req in ("name", "command", "runs", "catalog"):
            val = item.get(req)
            if not isinstance(val, str) or not val.strip():
                raise ValueError(f"facet #{idx} missing required non-empty string field '{req}'")
        name = item["name"].strip()
        if name in seen:
            raise ValueError(f"duplicate facet name '{name}' in {matrix_path}")
        seen.add(name)

        if "include_in_all" in item and not isinstance(item["include_in_all"], bool):
            raise ValueError(f"facet '{name}' field 'include_in_all' must be a boolean")

        cmd = item["command"].strip()
        for match in SELF_RECURSIVE_RE.finditer(cmd):
            if match.group(1) == name:
                raise ValueError(f"facet '{name}' command is self-recursive: {cmd}")
        facets.append(item)

    if not facets:
        raise ValueError(f"matrix file defines zero facets: {matrix_path}")
    return facets


def _is_pruned(rel_path: Path) -> bool:
    return any(part in PRUNE_DIRS for part in rel_path.parts)


def _expand_repo_globs(repo_root: Path, patterns: list[str]) -> list[Path]:
    matched: set[Path] = set()
    for pattern in patterns:
        full_pattern = str(repo_root / pattern)
        for hit in glob.glob(full_pattern, recursive=True):
            p = Path(hit)
            if not p.is_file():
                continue
            try:
                rel = p.resolve().relative_to(repo_root.resolve())
            except ValueError:
                continue
            if _is_pruned(rel):
                continue
            matched.add(p)
    return sorted(matched)


def _count_yaml_items(paths: list[Path]) -> int:
    total = 0
    for p in paths:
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


def _count_observability_instruments(md_path: Path) -> int:
    if not md_path.is_file():
        return 0
    names: set[str] = set()
    for line in md_path.read_text(encoding="utf-8").splitlines():
        m = OTEL_INSTRUMENT_RE.match(line.strip())
        if m:
            names.add(m.group(1))
    return len(names)


def count_catalog(repo_root: Path, facet: dict[str, Any]) -> int:
    spec = facet.get("catalog_spec")
    if not isinstance(spec, dict):
        return 0
    spec_type = str(spec.get("type", "")).strip()

    if spec_type == "yaml_items":
        raw_paths = spec.get("paths") or []
        files = _expand_repo_globs(repo_root, [str(p) for p in raw_paths])
        return _count_yaml_items(files)

    if spec_type == "files":
        raw_paths = spec.get("paths") or []
        files = _expand_repo_globs(repo_root, [str(p) for p in raw_paths])
        return len(files)

    if spec_type == "packages":
        raw_globs = spec.get("globs") or []
        files = _expand_repo_globs(repo_root, [str(p) for p in raw_globs])
        return len(files)

    if spec_type == "markdown_table":
        rel = str(spec.get("path", "")).strip()
        if not rel:
            return 0
        return _count_observability_instruments(repo_root / rel)

    return 0


def find_missing_requirements(repo_root: Path, facet: dict[str, Any]) -> list[str]:
    req_paths = facet.get("requires_paths") or []
    missing: list[str] = []
    for raw in req_paths:
        rel = str(raw).strip()
        if not rel:
            continue
        target = repo_root / rel
        if not target.exists():
            missing.append(rel)
    return missing


def _tail_text(text: str, limit: int = MAX_CAPTURED_OUTPUT_CHARS) -> str:
    if len(text) <= limit:
        return text
    return "...[truncated]...\n" + text[-limit:]


def execute_facet(
    *,
    repo_root: Path,
    facet: dict[str, Any],
    env_override: str | None,
    dry_run: bool,
    allow_unimplemented: bool,
    capture_output: bool = False,
    extra_stack: list[str] | None = None,
) -> dict[str, Any]:
    name = str(facet["name"])
    command = str(facet["command"])
    runs = str(facet["runs"])
    catalog = str(facet["catalog"])
    catalog_count = count_catalog(repo_root, facet)
    owner_ticket = str(facet.get("owner_ticket", "")).strip()
    effective_env = (
        (env_override or "").strip()
        or os.environ.get("ENV", "").strip()
        or os.environ.get("HUGO_ENV", "").strip()
        or str(facet.get("default_env", "local")).strip()
        or "local"
    )

    started_at = utc_now_iso()
    t0 = time.monotonic()

    active_stack = parse_stack(os.environ.get(STACK_ENV_VAR))
    if extra_stack:
        for entry in extra_stack:
            if entry not in active_stack:
                active_stack.append(entry)

    if name in active_stack:
        duration_ms = int((time.monotonic() - t0) * 1000)
        return {
            "name": name,
            "command": command,
            "runs": runs,
            "catalog": catalog,
            "catalog_count": catalog_count,
            "env": effective_env,
            "status": "failed",
            "exit_code": 1,
            "duration_ms": duration_ms,
            "started_at": started_at,
            "finished_at": utc_now_iso(),
            "reason": (
                f"re-entrant test-plan execution detected for facet '{name}' "
                f"(stack: {','.join(active_stack)})"
            ),
            "owner_ticket": owner_ticket,
        }

    missing = find_missing_requirements(repo_root, facet)
    if missing:
        duration_ms = int((time.monotonic() - t0) * 1000)
        owner_hint = f" (delivered by {owner_ticket})" if owner_ticket else ""
        reason = f"missing required path(s): {', '.join(missing)}{owner_hint}"
        status = "skipped" if allow_unimplemented else "failed"
        exit_code = 0 if allow_unimplemented else 1
        return {
            "name": name,
            "command": command,
            "runs": runs,
            "catalog": catalog,
            "catalog_count": catalog_count,
            "env": effective_env,
            "status": status,
            "exit_code": exit_code,
            "duration_ms": duration_ms,
            "started_at": started_at,
            "finished_at": utc_now_iso(),
            "reason": reason,
            "owner_ticket": owner_ticket,
        }

    if dry_run:
        duration_ms = int((time.monotonic() - t0) * 1000)
        return {
            "name": name,
            "command": command,
            "runs": runs,
            "catalog": catalog,
            "catalog_count": catalog_count,
            "env": effective_env,
            "status": "passed",
            "exit_code": 0,
            "duration_ms": duration_ms,
            "started_at": started_at,
            "finished_at": utc_now_iso(),
            "reason": "dry-run",
            "owner_ticket": owner_ticket,
        }

    child_env = {k: v for k, v in os.environ.items() if k not in SCRUB_MAKE_VARS}
    child_env["ENV"] = effective_env
    child_env["HUGO_ENV"] = effective_env
    child_env[STACK_ENV_VAR] = ",".join([*active_stack, name])

    run_kwargs: dict[str, Any] = {
        "cwd": str(repo_root),
        "env": child_env,
    }
    if capture_output:
        run_kwargs["capture_output"] = True
        run_kwargs["text"] = True

    proc = subprocess.run(
        ["bash", "-euo", "pipefail", "-c", command],
        **run_kwargs,
    )
    duration_ms = int((time.monotonic() - t0) * 1000)
    passed = proc.returncode == 0
    result: dict[str, Any] = {
        "name": name,
        "command": command,
        "runs": runs,
        "catalog": catalog,
        "catalog_count": catalog_count,
        "env": effective_env,
        "status": "passed" if passed else "failed",
        "exit_code": proc.returncode,
        "duration_ms": duration_ms,
        "started_at": started_at,
        "finished_at": utc_now_iso(),
        "reason": "" if passed else f"command exited with status {proc.returncode}",
        "owner_ticket": owner_ticket,
    }
    if capture_output:
        result["stdout"] = _tail_text(proc.stdout or "")
        result["stderr"] = _tail_text(proc.stderr or "")
    return result


def cmd_list(args: argparse.Namespace, repo_root: Path, matrix_path: Path) -> int:
    buildinfo = resolve_buildinfo(repo_root)
    facets = load_matrix(matrix_path)

    rows: list[dict[str, Any]] = []
    for facet in facets:
        missing = find_missing_requirements(repo_root, facet)
        rows.append({
            "name": facet["name"],
            "description": facet.get("description", ""),
            "command": facet["command"],
            "runs": facet["runs"],
            "catalog": facet["catalog"],
            "catalog_count": count_catalog(repo_root, facet),
            "default_env": facet.get("default_env", "local"),
            "include_in_all": facet.get("include_in_all", True),
            "owner_ticket": facet.get("owner_ticket", ""),
            "ready": len(missing) == 0,
            "missing_paths": missing,
        })

    log_json = args.log_json or os.environ.get("HUGO_LOG_JSON") == "1"
    emit_event(
        buildinfo=buildinfo,
        outcome="listed",
        msg=f"listed {len(rows)} test-plan facets",
        extra={"facet_count": len(rows)},
        enabled=log_json,
    )

    if args.json:
        payload = {
            "version": buildinfo["VERSION"],
            "commit": buildinfo["COMMIT_HASH"],
            "facet_count": len(rows),
            "total_catalog_count": sum(r["catalog_count"] for r in rows),
            "facets": rows,
        }
        print(json.dumps(payload, indent=2))
        return 0

    headers = ("FACET", "COUNT", "RUNS", "CATALOG", "COMMAND")
    table_rows = [
        (
            r["name"],
            str(r["catalog_count"]),
            r["runs"],
            r["catalog"],
            r["command"],
        )
        for r in rows
    ]
    widths = [
        max(len(headers[i]), *(len(tr[i]) for tr in table_rows))
        for i in range(len(headers))
    ]
    fmt = (
        f"{{:<{widths[0]}}}  "
        f"{{:>{widths[1]}}}  "
        f"{{:<{widths[2]}}}  "
        f"{{:<{widths[3]}}}  "
        f"{{}}"
    )
    print(f"HUGO Test Plan (version {buildinfo['VERSION']})")
    print(fmt.format(*headers))
    print(fmt.format(*("-" * w for w in widths)))
    for tr in table_rows:
        print(fmt.format(*tr))
    total_items = sum(r["catalog_count"] for r in rows)
    print(f"\nFacets: {len(rows)}  Catalog items: {total_items}")
    return 0


def cmd_run(args: argparse.Namespace, repo_root: Path, matrix_path: Path) -> int:
    buildinfo = resolve_buildinfo(repo_root)
    facets = load_matrix(matrix_path)
    by_name = {f["name"]: f for f in facets}

    facet_name = args.facet.strip()
    if facet_name not in by_name:
        valid = ", ".join(f["name"] for f in facets)
        print(
            f"test-plan: unknown facet '{facet_name}'. Valid facets: {valid}",
            file=sys.stderr,
        )
        return 2

    facet = by_name[facet_name]
    result = execute_facet(
        repo_root=repo_root,
        facet=facet,
        env_override=args.env,
        dry_run=args.dry_run,
        allow_unimplemented=False,
        capture_output=args.json,
    )

    log_json = args.log_json or os.environ.get("HUGO_LOG_JSON") == "1"
    emit_event(
        buildinfo=buildinfo,
        outcome=result["status"],
        level="info" if result["status"] == "passed" else "error",
        msg=f"facet {facet_name} {result['status']}",
        extra={"facet": facet_name, "exit_code": result["exit_code"], "duration_ms": result["duration_ms"]},
        enabled=log_json,
    )

    if args.json:
        print(json.dumps(result, indent=2))
    elif result["status"] != "passed":
        print(f"test-plan: facet '{facet_name}' failed: {result['reason']}", file=sys.stderr)

    return 0 if result["status"] == "passed" else (result["exit_code"] or 1)


def cmd_all(args: argparse.Namespace, repo_root: Path, matrix_path: Path) -> int:
    active_stack = parse_stack(os.environ.get(STACK_ENV_VAR))
    if ALL_SENTINEL in active_stack:
        print(
            f"test-plan: re-entrant test-all invocation detected (stack: {','.join(active_stack)})",
            file=sys.stderr,
        )
        return 1

    buildinfo = resolve_buildinfo(repo_root)
    facets = load_matrix(matrix_path)
    by_name = {f["name"]: f for f in facets}

    selected: list[dict[str, Any]]
    if args.facets:
        requested = [x.strip() for x in args.facets.split(",") if x.strip()]
        unknown = [x for x in requested if x not in by_name]
        if unknown:
            valid = ", ".join(f["name"] for f in facets)
            print(
                f"test-plan: unknown facet(s) {', '.join(unknown)}. Valid facets: {valid}",
                file=sys.stderr,
            )
            return 2
        selected = [by_name[x] for x in requested]
    else:
        selected = [f for f in facets if f.get("include_in_all", True) is not False]

    started_at = utc_now_iso()
    t0 = time.monotonic()
    run_id = secrets.token_hex(8)
    effective_env = (
        (args.env or "").strip()
        or os.environ.get("ENV", "").strip()
        or os.environ.get("HUGO_ENV", "").strip()
        or "local"
    )

    results: list[dict[str, Any]] = []
    for facet in selected:
        if not args.json:
            print(f"==> [test-all] facet={facet['name']} ({facet['runs']})", flush=True)
        res = execute_facet(
            repo_root=repo_root,
            facet=facet,
            env_override=args.env,
            dry_run=args.dry_run,
            allow_unimplemented=args.allow_unimplemented,
            capture_output=args.json,
            extra_stack=[ALL_SENTINEL],
        )
        results.append(res)
        if not args.json and res["status"] != "passed":
            print(
                f"    [{res['status'].upper()}] {facet['name']}: {res['reason']}",
                file=sys.stderr,
                flush=True,
            )
        if args.fail_fast and res["status"] == "failed":
            break

    duration_ms = int((time.monotonic() - t0) * 1000)
    finished_at = utc_now_iso()

    passed_count = sum(1 for r in results if r["status"] == "passed")
    failed_count = sum(1 for r in results if r["status"] == "failed")
    skipped_count = sum(1 for r in results if r["status"] == "skipped")
    outcome = "passed" if failed_count == 0 else "failed"

    version = buildinfo["VERSION"]
    results_base = Path(args.results_dir)
    if not results_base.is_absolute():
        results_base = repo_root / results_base
    out_dir = results_base / version
    out_dir.mkdir(parents=True, exist_ok=True)
    summary_path = out_dir / "summary.json"

    build_num_raw = buildinfo.get("BUILD_NUMBER", "0")
    try:
        build_num = int(build_num_raw)
    except ValueError:
        build_num = 0

    summary: dict[str, Any] = {
        "schema_version": 1,
        "event": "con.con_testplan",
        "service": "hugo-testplan",
        "run_id": run_id,
        "version": version,
        "commit": buildinfo["COMMIT_HASH"],
        "build_number": build_num,
        "env": effective_env,
        "started_at": started_at,
        "finished_at": finished_at,
        "duration_ms": duration_ms,
        "outcome": outcome,
        "totals": {
            "total": len(results),
            "passed": passed_count,
            "failed": failed_count,
            "skipped": skipped_count,
        },
        "facets": results,
    }
    summary_path.write_text(json.dumps(summary, indent=2) + "\n", encoding="utf-8")

    log_json = args.log_json or os.environ.get("HUGO_LOG_JSON") == "1"
    emit_event(
        buildinfo=buildinfo,
        outcome=outcome,
        level="info" if outcome == "passed" else "error",
        msg=f"test-all completed: {passed_count} passed, {failed_count} failed, {skipped_count} skipped",
        run_id=run_id,
        extra={
            "summary_path": str(summary_path),
            "totals": summary["totals"],
        },
        enabled=log_json,
    )

    if args.json:
        print(json.dumps(summary, indent=2))
    else:
        print(
            f"\nSummary written to {summary_path} "
            f"(version={version}, passed={passed_count}, failed={failed_count}, skipped={skipped_count})"
        )

    return 0 if failed_count == 0 else 1


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        prog="tests/plan/runner/run.py",
        description="HUGO test-plan matrix inspector and facet runner.",
    )
    parser.add_argument(
        "--repo-root",
        default=str(REPO_ROOT),
        help="Repository root directory (default: auto-detected).",
    )
    parser.add_argument(
        "--matrix",
        default=str(DEFAULT_MATRIX),
        help="Path to matrix.yaml relative to repo root or absolute.",
    )
    parser.add_argument(
        "--log-json",
        action="store_true",
        help="Emit structured con.con_testplan JSON log lines to stderr.",
    )

    sub = parser.add_subparsers(dest="subcommand", required=True)

    p_list = sub.add_parser("list", help="List every facet with command and catalog count.")
    p_list.add_argument("--json", action="store_true", help="Output JSON instead of ASCII table.")

    p_run = sub.add_parser("run", help="Run a single facet by name.")
    p_run.add_argument("--facet", required=True, help="Facet name from matrix.yaml.")
    p_run.add_argument("--env", default="", help="Override ENV for the facet command.")
    p_run.add_argument("--dry-run", action="store_true", help="Validate facet without executing command.")
    p_run.add_argument("--json", action="store_true", help="Output JSON result (captures child output).")

    p_all = sub.add_parser(
        "all",
        help="Run every non-meta-gate facet in matrix order and write tests/plan/results/<version>/summary.json.",
    )
    p_all.add_argument("--env", default="", help="Override ENV for facet commands.")
    p_all.add_argument("--facets", default="", help="Comma-separated subset of facet names to run.")
    p_all.add_argument(
        "--results-dir",
        default=str(DEFAULT_RESULTS_DIR),
        help="Base output directory for <version>/summary.json.",
    )
    p_all.add_argument(
        "--allow-unimplemented",
        action="store_true",
        help="Mark facets whose required paths do not yet exist as skipped instead of failed.",
    )
    p_all.add_argument(
        "--fail-fast",
        action="store_true",
        help="Stop executing remaining facets after the first failure.",
    )
    p_all.add_argument("--dry-run", action="store_true", help="Record dry-run results without executing commands.")
    p_all.add_argument("--json", action="store_true", help="Print summary JSON to stdout (captures child output).")

    return parser


def main(argv: list[str] | None = None) -> int:
    if hasattr(signal, "SIGPIPE"):
        signal.signal(signal.SIGPIPE, signal.SIG_DFL)
    parser = build_parser()
    args = parser.parse_args(argv)
    repo_root = Path(args.repo_root).resolve()
    matrix_path = Path(args.matrix)
    if not matrix_path.is_absolute():
        matrix_path = repo_root / matrix_path

    if args.subcommand == "list":
        return cmd_list(args, repo_root, matrix_path)
    if args.subcommand == "run":
        return cmd_run(args, repo_root, matrix_path)
    if args.subcommand == "all":
        return cmd_all(args, repo_root, matrix_path)
    parser.error(f"unknown subcommand: {args.subcommand}")
    return 2


if __name__ == "__main__":
    raise SystemExit(main())

#!/usr/bin/env python3
"""Split a Go shard's package list into `-race` vs standard `go test` sets.

- On `merge_group` and `workflow_dispatch`: all shard packages run with `-race`.
- On `pull_request` (and other events): packages whose directory changed vs the
  base ref, PLUS all transitive reverse-dependents (via `go list` `.Deps`), run
  with `-race`; untouched packages in the shard run standard `go test`.
"""

from __future__ import annotations

import argparse
import json
import os
import subprocess
import sys
from pathlib import Path


FULL_RUN_EVENTS = {"merge_group", "workflow_dispatch", "slow-full"}
FULL_RUN_FILES = {"go.mod", "go.sum", "api/oapi-codegen.yaml"}
FULL_RUN_PREFIXES = (
    "pkg/ports/",
    "api/gen/",
    "config/casbin/",
    "db/migrations/",
    "fixtures/",
    "images/computer/",
    "make/core/",
    "scripts/events/",
    "seed/",
)


def normalize_repo_path(path: str) -> str:
    return path.strip().replace("\\", "/").lstrip("./")


def is_full_run_event(event_name: str) -> bool:
    return str(event_name or "").strip() in FULL_RUN_EVENTS


def path_forces_full_run(path: str) -> bool:
    norm = normalize_repo_path(path)
    if norm in FULL_RUN_FILES:
        return True
    return any(norm.startswith(prefix) for prefix in FULL_RUN_PREFIXES)


def find_nearest_go_dir(path: str, repo_root: Path) -> str | None:
    norm = normalize_repo_path(path)
    candidate = repo_root / norm
    if candidate.is_file():
        candidate = candidate.parent
    if not candidate.exists():
        candidate = candidate.parent
    while True:
        if candidate == repo_root.parent:
            return None
        if candidate.is_dir():
            try:
                if any(entry.is_file() and entry.name.endswith(".go") for entry in os.scandir(candidate)):
                    rel = candidate.relative_to(repo_root).as_posix()
                    return rel or "."
            except OSError:
                return None
        if candidate == repo_root:
            return None
        candidate = candidate.parent


def derive_changed_dirs(event_name: str, changed_files: list[str], repo_root: Path | None = None) -> list[str]:
    if is_full_run_event(event_name):
        return ["*"]

    repo_root = repo_root or Path.cwd()
    changed_dirs: set[str] = set()
    for raw_path in changed_files:
        norm = normalize_repo_path(raw_path)
        if not norm:
            continue
        if path_forces_full_run(norm):
            return ["*"]
        nearest_go_dir = find_nearest_go_dir(norm, repo_root)
        if nearest_go_dir:
            changed_dirs.add(nearest_go_dir)
    return sorted(changed_dirs)


def go_list_packages(go_bin: str, patterns: list[str]) -> list[str]:
    if not patterns:
        return []
    res = subprocess.run(
        [go_bin, "list", *patterns],
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
    )
    if res.returncode != 0:
        sys.stderr.write(f"go-race-split: go list failed (falling back): {res.stderr.strip()}\n")
        return []
    return [line.strip() for line in res.stdout.splitlines() if line.strip()]


def load_transitive_deps(go_bin: str, shard_pkgs: list[str]) -> dict[str, set[str]] | None:
    if not shard_pkgs:
        return {}
    res = subprocess.run(
        [
            go_bin,
            "list",
            "-f",
            '{{.ImportPath}}\t{{join .Deps " "}} {{join .TestImports " "}} {{join .XTestImports " "}}',
            *shard_pkgs,
        ],
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
    )
    if res.returncode != 0:
        sys.stderr.write(f"go-race-split: go list deps failed: {res.stderr.strip()}\n")
        return None
    deps: dict[str, set[str]] = {}
    extra_test_imports: set[str] = set()
    for line in res.stdout.splitlines():
        if "\t" not in line:
            pkg = line.strip()
            if pkg:
                deps[pkg] = set()
            continue
        pkg, raw_deps = line.split("\t", 1)
        pkg = pkg.strip()
        if pkg:
            dset = {d for d in raw_deps.split() if d}
            deps[pkg] = dset
            extra_test_imports.update(dset)
    # Expand transitive deps of non-stdlib test-only imports so indirect test dependencies are covered.
    local_extras = sorted(d for d in extra_test_imports if "." in d.split("/")[0] and d not in deps)
    if local_extras:
        ex = subprocess.run(
            [go_bin, "list", "-f", '{{.ImportPath}}\t{{join .Deps " "}}', *local_extras],
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
        )
        if ex.returncode == 0:
            extra_map: dict[str, set[str]] = {}
            for line in ex.stdout.splitlines():
                if "\t" in line:
                    p, rd = line.split("\t", 1)
                    extra_map[p.strip()] = {d for d in rd.split() if d}
            for pkg, dset in deps.items():
                add: set[str] = set()
                for d in dset:
                    if d in extra_map:
                        add.update(extra_map[d])
                dset.update(add)
    return deps


def resolve_changed_packages(go_bin: str, changed_dirs: list[str]) -> set[str]:
    patterns: list[str] = []
    for raw_dir in changed_dirs:
        d = raw_dir.strip().lstrip("./").rstrip("/")
        if not d or d == ".":
            check_dir = "."
            pat = "."
        else:
            check_dir = d
            pat = f"./{d}"
        if not os.path.isdir(check_dir):
            continue
        has_go = any(
            entry.name.endswith(".go") and entry.is_file()
            for entry in os.scandir(check_dir)
        )
        if has_go and pat not in patterns:
            patterns.append(pat)
    return set(go_list_packages(go_bin, patterns))


def partition_packages(
    event_name: str,
    shard_pkgs: list[str],
    changed_dirs: list[str],
    go_bin: str = "go",
) -> tuple[list[str], list[str]]:
    if not shard_pkgs:
        return [], []

    if is_full_run_event(event_name):
        return list(shard_pkgs), []

    if "*" in changed_dirs:
        return list(shard_pkgs), []

    if not changed_dirs:
        return [], []

    changed_pkgs = resolve_changed_packages(go_bin, changed_dirs)
    if not changed_pkgs:
        return [], []

    deps_map = load_transitive_deps(go_bin, shard_pkgs)
    if deps_map is None:
        return list(shard_pkgs), []
    race_pkgs: list[str] = []
    for pkg in shard_pkgs:
        if pkg in changed_pkgs or bool(deps_map.get(pkg, set()) & changed_pkgs):
            race_pkgs.append(pkg)
    return race_pkgs, []


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Partition Go shard packages into -race vs standard.")
    parser.add_argument("--event-name", default="pull_request")
    parser.add_argument("--changed-dirs-json", default="[]")
    parser.add_argument("--changed-files-json", default="")
    parser.add_argument("--print-changed-dirs", action="store_true")
    parser.add_argument("--shard-pkgs-file")
    parser.add_argument("--race-out")
    parser.add_argument("--std-out")
    parser.add_argument("--go-bin", default=os.environ.get("GO", "go"))
    args = parser.parse_args(argv)

    changed_dirs: list[str]
    if args.print_changed_dirs:
        try:
            changed_files = json.loads(args.changed_files_json or "[]")
            if not isinstance(changed_files, list):
                changed_files = []
        except json.JSONDecodeError:
            changed_files = []
        print(json.dumps(derive_changed_dirs(args.event_name, [str(p) for p in changed_files])))
        return 0

    if not args.shard_pkgs_file or not args.race_out or not args.std_out:
        raise SystemExit("--shard-pkgs-file, --race-out, and --std-out are required unless --print-changed-dirs is used")

    with open(args.shard_pkgs_file, "r", encoding="utf-8") as fh:
        shard_pkgs = [line.strip() for line in fh if line.strip()]

    try:
        changed_dirs = json.loads(args.changed_dirs_json or "[]")
        if not isinstance(changed_dirs, list):
            changed_dirs = []
    except json.JSONDecodeError:
        changed_dirs = []

    race_pkgs, std_pkgs = partition_packages(
        args.event_name,
        shard_pkgs,
        [str(d) for d in changed_dirs],
        go_bin=args.go_bin,
    )

    with open(args.race_out, "w", encoding="utf-8") as fh:
        for p in race_pkgs:
            fh.write(p + "\n")
    with open(args.std_out, "w", encoding="utf-8") as fh:
        for p in std_pkgs:
            fh.write(p + "\n")

    return 0


if __name__ == "__main__":
    sys.exit(main())

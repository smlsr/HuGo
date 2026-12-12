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

    if event_name in ("merge_group", "workflow_dispatch"):
        return list(shard_pkgs), []

    if "*" in changed_dirs:
        return list(shard_pkgs), []

    if not changed_dirs:
        return [], list(shard_pkgs)

    changed_pkgs = resolve_changed_packages(go_bin, changed_dirs)
    if not changed_pkgs:
        return [], list(shard_pkgs)

    deps_map = load_transitive_deps(go_bin, shard_pkgs)
    if deps_map is None:
        return list(shard_pkgs), []
    race_pkgs: list[str] = []
    std_pkgs: list[str] = []
    for pkg in shard_pkgs:
        if pkg in changed_pkgs or bool(deps_map.get(pkg, set()) & changed_pkgs):
            race_pkgs.append(pkg)
        else:
            std_pkgs.append(pkg)
    return race_pkgs, std_pkgs


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Partition Go shard packages into -race vs standard.")
    parser.add_argument("--event-name", default="pull_request")
    parser.add_argument("--changed-dirs-json", default="[]")
    parser.add_argument("--shard-pkgs-file", required=True)
    parser.add_argument("--race-out", required=True)
    parser.add_argument("--std-out", required=True)
    parser.add_argument("--go-bin", default=os.environ.get("GO", "go"))
    args = parser.parse_args(argv)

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

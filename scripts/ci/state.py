#!/usr/bin/env python3
"""Persistent per-segment, per-step local CI state & deterministic fingerprinting (CR-040).

Stores atomic, file-locked execution state in:
  $(git rev-parse --git-path .hugo-ci-local-state.json)

Subcommands:
  plan   --repo-root DIR --config FILE --state-file FILE --base-ref REF \
         --phases CSV --force 0|1 [--] SEG [SEG ...]
         Prints tab-delimited rows:
           <seg>\t<phase>\t<action>\t<tag>\t<fingerprint>\t<cmd>
         where action is "skip" or "run", and tag is one of:
           [cached-pass], [re-run], [continue], [run].

  record --state-file FILE --segment SEG --phase PHASE --status STATUS \
         --fingerprint FP --command CMD --exit-code RC --duration SEC
         Atomically merges one step result into the state JSON file under flock.
"""

from __future__ import annotations

import argparse
import collections
import datetime
import fcntl
import hashlib
import json
import os
import re
import subprocess
import sys
import tempfile
from typing import Any


IGNORED_DIR_PARTS = {".git", "node_modules", ".dart_tool"}
SHARED_CI_SCRIPTS = (
    "scripts/ci/run.sh",
    "scripts/ci/state.py",
    "scripts/ci/affected.sh",
)
SPEC_IMPACT_RE = re.compile(r"^\s*Spec-Impact\s*:.*$", re.IGNORECASE | re.MULTILINE)
API_BREAKING_RE = re.compile(r"^\s*API-Breaking\s*:.*$", re.IGNORECASE | re.MULTILINE)
SCRIPT_REF_RE = re.compile(r"scripts/ci/[A-Za-z0-9._-]+")
GO_SINGLE_IMPORT_RE = re.compile(
    r'^\s*import\s+(?:[A-Za-z0-9_.]+\s+)?"([^"]+)"', re.MULTILINE
)
GO_GROUP_IMPORT_RE = re.compile(r"^\s*import\s*\((.*?)\)", re.MULTILINE | re.DOTALL)
GO_QUOTED_STR_RE = re.compile(r'"([^"]+)"')


def normalize_path(path: str) -> str:
    p = path.strip().replace("\\", "/")
    while p.startswith("./"):
        p = p[2:]
    return p.lstrip("/")


def is_ignored_path(path: str) -> bool:
    norm = normalize_path(path)
    if not norm:
        return True
    parts = norm.split("/")
    return any(part in IGNORED_DIR_PARTS for part in parts)


def glob_to_regex(glob: str) -> re.Pattern[str]:
    g = normalize_path(glob)
    i = 0
    out: list[str] = ["^"]
    n = len(g)
    while i < n:
        if g[i : i + 3] == "**/":
            out.append("(?:.*/)?")
            i += 3
        elif g[i : i + 2] == "**":
            out.append(".*")
            i += 2
        elif g[i] == "*":
            out.append("[^/]*")
            i += 1
        elif g[i] == "?":
            out.append("[^/]")
            i += 1
        else:
            out.append(re.escape(g[i]))
            i += 1
    out.append("$")
    return re.compile("".join(out))


def load_segments_yaml(path: str) -> dict[str, Any]:
    try:
        import yaml  # type: ignore

        with open(path, "r", encoding="utf-8") as fh:
            data = yaml.safe_load(fh)
        if isinstance(data, dict):
            return data
    except ModuleNotFoundError:
        pass

    # Zero-dependency fallback parser mirroring scripts/ci/affected.sh & run.sh.
    cfg: dict[str, Any] = {"all_triggers": [], "segments": {}}
    section: str | None = None
    cur_seg: str | None = None
    sub_section: str | None = None

    def unquote(val: str) -> str:
        val = val.strip()
        if len(val) >= 2 and val[0] in ('"', "'") and val[-1] == val[0]:
            return val[1:-1]
        return val

    with open(path, "r", encoding="utf-8") as fh:
        for raw in fh:
            stripped = raw.strip()
            if not stripped or stripped.startswith("#"):
                continue
            indent = len(raw) - len(raw.lstrip(" "))
            if indent == 0:
                cur_seg = None
                sub_section = None
                if stripped.startswith("all_triggers:"):
                    section = "all_triggers"
                elif stripped.startswith("segments:"):
                    section = "segments"
                elif ":" in stripped:
                    k, v = stripped.split(":", 1)
                    cfg[k.strip()] = unquote(v)
                    section = None
                else:
                    section = None
                continue

            if section == "all_triggers" and stripped.startswith("- "):
                cfg["all_triggers"].append(unquote(stripped[2:]))
                continue

            if section == "segments":
                if indent == 2 and stripped.endswith(":"):
                    cur_seg = stripped[:-1].strip()
                    cfg["segments"][cur_seg] = {
                        "kind": "",
                        "always": False,
                        "paths": [],
                        "commands": {},
                    }
                    sub_section = None
                elif cur_seg is not None and indent == 4:
                    if stripped.startswith("paths:"):
                        sub_section = "paths"
                    elif stripped.startswith("commands:"):
                        sub_section = "commands"
                    elif ":" in stripped:
                        k, v = stripped.split(":", 1)
                        k = k.strip()
                        v_unq = unquote(v)
                        if k == "always":
                            cfg["segments"][cur_seg]["always"] = v_unq.lower() == "true"
                        else:
                            cfg["segments"][cur_seg][k] = v_unq
                        sub_section = None
                elif cur_seg is not None and indent == 6:
                    if sub_section == "paths" and stripped.startswith("- "):
                        cfg["segments"][cur_seg]["paths"].append(unquote(stripped[2:]))
                    elif sub_section == "commands" and ":" in stripped:
                        k, v = stripped.split(":", 1)
                        cfg["segments"][cur_seg]["commands"][k.strip()] = unquote(v)
    return cfg


def git_run(repo_root: str, args: list[str], binary: bool = False) -> subprocess.CompletedProcess[Any]:
    return subprocess.run(
        ["git", "-C", repo_root, *args],
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=not binary,
        check=False,
    )


def canonical_base_ref(base_ref: str) -> str:
    if base_ref in ("origin/main", "refs/remotes/origin/main"):
        return "origin/main"
    return base_ref


def resolve_merge_base(repo_root: str, base_ref: str) -> tuple[str, str]:
    base_res = git_run(repo_root, ["rev-parse", "--verify", "--quiet", f"{base_ref}^{{commit}}"])
    base_sha = base_res.stdout.strip() if base_res.returncode == 0 else ""
    if not base_sha:
        return "", ""
    mb_res = git_run(repo_root, ["merge-base", base_ref, "HEAD"])
    merge_base = mb_res.stdout.strip() if mb_res.returncode == 0 else base_sha
    return base_sha, merge_base


def sha256_file(full_path: str) -> str:
    h = hashlib.sha256()
    with open(full_path, "rb") as fh:
        while True:
            chunk = fh.read(65536)
            if not chunk:
                break
            h.update(chunk)
    return h.hexdigest()


class RepoSnapshot:
    """Fast, racy-git-safe snapshot of tracked index entries, working-tree diffs, and untracked files."""

    def __init__(self, repo_root: str, base_ref: str) -> None:
        self.repo_root = repo_root
        self.base_ref = base_ref
        self.canonical_base = canonical_base_ref(base_ref)
        self.base_sha, self.merge_base = resolve_merge_base(repo_root, base_ref)

        # index_entries[rel_path] = (mode, index_oid)
        self.index_entries: dict[str, tuple[str, str]] = {}
        self.dirty_tracked: set[str] = set()
        self.untracked: set[str] = set()
        self.changed_vs_merge_base: set[str] = set()
        self._entry_cache: dict[str, str] = {}
        self._go_module: str | None = None
        self._go_graph: dict[str, set[str]] | None = None
        self._go_files_by_dir: dict[str, list[str]] | None = None
        self._files_by_dir: dict[str, list[str]] | None = None

        self._load_git_state()

    def _load_git_state(self) -> None:
        # 1. Tracked index entries (mode + blob OID)
        ls_res = git_run(self.repo_root, ["ls-files", "-s", "-z"], binary=True)
        if ls_res.returncode == 0:
            for rec in ls_res.stdout.split(b"\0"):
                if not rec or b"\t" not in rec:
                    continue
                meta_b, path_b = rec.split(b"\t", 1)
                parts = meta_b.decode("utf-8", errors="replace").split()
                if len(parts) < 3:
                    continue
                mode, oid, stage = parts[0], parts[1], parts[2]
                rel = normalize_path(path_b.decode("utf-8", errors="surrogateescape"))
                if is_ignored_path(rel):
                    continue
                # Prefer stage 0; if unmerged, keep latest and force disk hash via dirty_tracked.
                if stage != "0":
                    self.dirty_tracked.add(rel)
                if rel not in self.index_entries or stage == "0":
                    self.index_entries[rel] = (mode, oid)

        # 2. Working-tree modifications vs index (handles racy-git via git's index mtime logic)
        df_res = git_run(self.repo_root, ["diff-files", "--name-only", "-z"], binary=True)
        if df_res.returncode == 0:
            for p_b in df_res.stdout.split(b"\0"):
                if not p_b:
                    continue
                rel = normalize_path(p_b.decode("utf-8", errors="surrogateescape"))
                if not is_ignored_path(rel):
                    self.dirty_tracked.add(rel)

        # 3. Non-ignored untracked files (same exclusions as scripts/ci/affected.sh)
        un_res = git_run(
            self.repo_root,
            [
                "ls-files",
                "-z",
                "--others",
                "--exclude-standard",
                "--",
                ".",
                ":!node_modules",
                ":!node_modules/**",
                ":!**/node_modules",
                ":!**/node_modules/**",
                ":!.dart_tool",
                ":!.dart_tool/**",
                ":!**/.dart_tool",
                ":!**/.dart_tool/**",
            ],
            binary=True,
        )
        if un_res.returncode == 0:
            for p_b in un_res.stdout.split(b"\0"):
                if not p_b:
                    continue
                rel = normalize_path(p_b.decode("utf-8", errors="surrogateescape"))
                if not is_ignored_path(rel):
                    self.untracked.add(rel)

        # 4. Changed files vs merge_base (working tree vs merge_base matches affected.sh/specsync;
        # also include committed/cached diffs in changed_vs_merge_base for racy-git-safe disk hashing).
        self.changed_for_spec: set[str] = set()
        if self.merge_base:
            wt_res = git_run(self.repo_root, ["diff", "--no-renames", "--name-only", "-z", self.merge_base], binary=True)
            if wt_res.returncode == 0:
                for p_b in wt_res.stdout.split(b"\0"):
                    if not p_b:
                        continue
                    rel = normalize_path(p_b.decode("utf-8", errors="surrogateescape"))
                    if not is_ignored_path(rel):
                        self.changed_for_spec.add(rel)
                        self.changed_vs_merge_base.add(rel)
            for diff_args in (
                ["diff", "--no-renames", "--name-only", "-z", f"{self.merge_base}..HEAD"],
                ["diff", "--no-renames", "--name-only", "-z", "--cached"],
            ):
                d_res = git_run(self.repo_root, diff_args, binary=True)
                if d_res.returncode == 0:
                    for p_b in d_res.stdout.split(b"\0"):
                        if not p_b:
                            continue
                        rel = normalize_path(p_b.decode("utf-8", errors="surrogateescape"))
                        if not is_ignored_path(rel):
                            self.changed_vs_merge_base.add(rel)
        self.changed_for_spec.update(self.untracked)
        self.changed_vs_merge_base.update(self.dirty_tracked)
        self.changed_vs_merge_base.update(self.untracked)

        self.all_paths: list[str] = sorted(set(self.index_entries.keys()) | self.untracked)

    def file_token(self, rel: str) -> str:
        cached = self._entry_cache.get(rel)
        if cached is not None:
            return cached

        idx = self.index_entries.get(rel)
        idx_mode = idx[0] if idx else "-"
        idx_oid = idx[1] if idx else "-"

        must_hash_disk = (
            rel in self.dirty_tracked
            or rel in self.untracked
            or rel in self.changed_vs_merge_base
            or idx is None
        )
        if not must_hash_disk:
            # Clean tracked file not modified vs merge_base or index: index blob == working tree.
            tok = f"{rel}\t{idx_mode}\t{idx_oid}\tIDX:{idx_oid}"
        else:
            full = os.path.join(self.repo_root, rel)
            if os.path.islink(full):
                wt = f"L:{os.readlink(full)}"
            elif os.path.isfile(full):
                try:
                    exe = "x" if os.access(full, os.X_OK) else "-"
                    wt = f"F:{sha256_file(full)}:{exe}"
                except OSError:
                    wt = "MISSING"
            elif os.path.isdir(full):
                wt = "D"
            else:
                wt = "MISSING"
            tok = f"{rel}\t{idx_mode}\t{idx_oid}\t{wt}"

        self._entry_cache[rel] = tok
        return tok

    def _ensure_go_graph(self) -> None:
        if self._go_graph is not None:
            return

        self._go_graph = collections.defaultdict(set)
        self._go_files_by_dir = collections.defaultdict(list)
        self._files_by_dir = collections.defaultdict(list)

        go_mod_path = os.path.join(self.repo_root, "go.mod")
        mod_path = ""
        if os.path.isfile(go_mod_path):
            try:
                with open(go_mod_path, "r", encoding="utf-8", errors="replace") as fh:
                    for line in fh:
                        m = re.match(r"^\s*module\s+(\S+)", line)
                        if m:
                            mod_path = m.group(1).strip().strip('"')
                            break
            except OSError:
                mod_path = ""
        self._go_module = mod_path

        prefix = f"{mod_path}/" if mod_path else ""

        for rel in self.all_paths:
            if rel.startswith("HUGO/") or rel.startswith("vendor/"):
                continue
            parent = os.path.dirname(rel) or "."
            self._files_by_dir[parent].append(rel)
            if not rel.endswith(".go"):
                continue
            parts = rel.split("/")
            if "testdata" in parts:
                continue
            self._go_files_by_dir[parent].append(rel)

        if not prefix:
            return

        for pkg_dir, go_files in self._go_files_by_dir.items():
            imports = self._go_graph[pkg_dir]
            for rel in go_files:
                full = os.path.join(self.repo_root, rel)
                if not os.path.isfile(full):
                    continue
                try:
                    with open(full, "r", encoding="utf-8", errors="replace") as fh:
                        header = self._read_go_import_header(fh)
                except OSError:
                    continue
                for imp in self._extract_go_imports(header):
                    if imp.startswith(prefix):
                        dep_dir = imp[len(prefix) :].strip("/")
                        if dep_dir:
                            imports.add(dep_dir)

    @staticmethod
    def _read_go_import_header(fh: Any) -> str:
        """Read up to the end of the import section of a Go file cleanly."""
        lines: list[str] = []
        in_block_comment = False
        in_import_group = False
        seen_package = False

        for line in fh:
            lines.append(line)
            s = line.strip()
            if in_block_comment:
                if "*/" in s:
                    in_block_comment = False
                continue
            if s.startswith("/*"):
                if "*/" not in s[2:]:
                    in_block_comment = True
                continue
            if not s or s.startswith("//"):
                continue
            if not seen_package:
                if s.startswith("package "):
                    seen_package = True
                continue
            if in_import_group:
                if ")" in s:
                    in_import_group = False
                continue
            if s.startswith("import"):
                if "(" in s and ")" not in s:
                    in_import_group = True
                continue
            # First top-level declaration after package/imports ends the import header.
            if re.match(r"^(?:func|type|var|const)\b", s):
                break
        return "".join(lines)

    @staticmethod
    def _strip_go_comments(src: str) -> str:
        out: list[str] = []
        i = 0
        n = len(src)
        while i < n:
            ch = src[i]
            if ch == '"':
                out.append(ch)
                i += 1
                while i < n:
                    out.append(src[i])
                    if src[i] == "\\" and i + 1 < n:
                        out.append(src[i + 1])
                        i += 2
                        continue
                    if src[i] == '"':
                        i += 1
                        break
                    i += 1
            elif ch == "`":
                out.append(ch)
                i += 1
                while i < n:
                    out.append(src[i])
                    if src[i] == "`":
                        i += 1
                        break
                    i += 1
            elif ch == "/" and i + 1 < n and src[i + 1] == "/":
                i += 2
                while i < n and src[i] != "\n":
                    i += 1
            elif ch == "/" and i + 1 < n and src[i + 1] == "*":
                i += 2
                while i + 1 < n and not (src[i] == "*" and src[i + 1] == "/"):
                    i += 1
                i += 2
            else:
                out.append(ch)
                i += 1
        return "".join(out)

    @classmethod
    def _extract_go_imports(cls, header: str) -> list[str]:
        cleaned = cls._strip_go_comments(header)
        found: list[str] = []
        for m in GO_SINGLE_IMPORT_RE.finditer(cleaned):
            found.append(m.group(1))
        for m in GO_GROUP_IMPORT_RE.finditer(cleaned):
            for q in GO_QUOTED_STR_RE.finditer(m.group(1)):
                found.append(q.group(1))
        return found

    def go_transitive_dep_files(self, direct_paths: set[str]) -> set[str]:
        """Return all files in local Go packages transitively imported by direct_paths."""
        self._ensure_go_graph()
        assert self._go_graph is not None
        assert self._files_by_dir is not None

        seed_dirs: set[str] = set()
        for rel in direct_paths:
            if rel.endswith(".go") and "testdata" not in rel.split("/"):
                seed_dirs.add(os.path.dirname(rel) or ".")

        visited: set[str] = set(seed_dirs)
        queue: collections.deque[str] = collections.deque(seed_dirs)
        while queue:
            cur = queue.popleft()
            for dep in self._go_graph.get(cur, ()):
                if dep not in visited:
                    visited.add(dep)
                    queue.append(dep)

        dep_dirs = visited - seed_dirs
        extra_files: set[str] = set()
        if not dep_dirs:
            return extra_files

        for dep_dir in dep_dirs:
            for f in self._files_by_dir.get(dep_dir, ()):
                extra_files.add(f)
            # Include package-local testdata/ assets under imported dirs if any.
            td_prefix = f"{dep_dir}/testdata/"
            for d, files in self._files_by_dir.items():
                if d == f"{dep_dir}/testdata" or d.startswith(td_prefix):
                    extra_files.update(files)
        return extra_files


def extract_trailers(repo_root: str, merge_base: str, pattern: re.Pattern[str], env_keys: tuple[str, ...]) -> list[str]:
    lines: list[str] = []
    if merge_base:
        log_res = git_run(repo_root, ["log", "--format=%B", f"{merge_base}..HEAD"])
        if log_res.returncode == 0 and log_res.stdout:
            for m in pattern.finditer(log_res.stdout):
                lines.append(" ".join(m.group(0).strip().split()))
    for key in env_keys:
        val = os.environ.get(key, "")
        if val:
            for m in pattern.finditer(val):
                lines.append(f"{key}:" + " ".join(m.group(0).strip().split()))
    return lines


def compute_segment_fingerprints(
    snap: RepoSnapshot,
    cfg: dict[str, Any],
    segments: list[str],
) -> dict[str, str]:
    all_segments_cfg = cfg.get("segments") or {}
    all_triggers = [normalize_path(g) for g in (cfg.get("all_triggers") or []) if normalize_path(g)]

    # Shared control files: all_triggers (excluding segments.yaml, whose relevant slice is hashed
    # structurally per segment) + core runner scripts.
    shared_globs = [g for g in all_triggers if g != "scripts/ci/segments.yaml"]
    shared_res = [glob_to_regex(g) for g in shared_globs]
    shared_control_files: set[str] = set()
    for rel in snap.all_paths:
        if any(rx.match(rel) for rx in shared_res):
            shared_control_files.add(rel)
    for sc in SHARED_CI_SCRIPTS:
        if sc in snap.index_entries or sc in snap.untracked or os.path.lexists(os.path.join(snap.repo_root, sc)):
            shared_control_files.add(sc)

    top_meta = {
        "schema": 1,
        "version": cfg.get("version"),
        "budget_seconds": cfg.get("budget_seconds"),
        "all_triggers": all_triggers,
        "canonical_base": snap.canonical_base,
        "merge_base": snap.merge_base,
    }
    top_meta_json = json.dumps(top_meta, sort_keys=True, separators=(",", ":"))
    shared_tokens = [snap.file_token(p) for p in sorted(shared_control_files)]

    fingerprints: dict[str, str] = {}

    for seg in segments:
        seg_cfg = all_segments_cfg.get(seg) or {}
        kind = str(seg_cfg.get("kind") or "")
        paths_cfg = [normalize_path(g) for g in (seg_cfg.get("paths") or []) if normalize_path(g)]
        cmds_cfg = seg_cfg.get("commands") or {}

        path_res = [glob_to_regex(g) for g in paths_cfg]
        matched_files: set[str] = set()
        for rel in snap.all_paths:
            if any(rx.match(rel) for rx in path_res):
                matched_files.add(rel)

        # Include any scripts/ci/* runner referenced by this segment's commands.
        for cmd in cmds_cfg.values():
            if not isinstance(cmd, str):
                continue
            for m in SCRIPT_REF_RE.finditer(cmd):
                ref_script = normalize_path(m.group(0))
                if ref_script in snap.index_entries or ref_script in snap.untracked or os.path.lexists(os.path.join(snap.repo_root, ref_script)):
                    matched_files.add(ref_script)

        # Cross-segment Go reverse-dependency closure (pkg/, api/gen/, internal/, etc.)
        if kind == "go":
            for go_meta_file in ("go.mod", "go.sum"):
                if go_meta_file in snap.index_entries or go_meta_file in snap.untracked:
                    matched_files.add(go_meta_file)
            matched_files.update(snap.go_transitive_dep_files(matched_files))

        extra_kv: list[str] = []
        if kind == "go":
            extra_kv.append(f"env:GO={os.environ.get('GO', 'go')}")
        elif seg == "spec" or kind == "spec":
            # spec-segment depends on the complete set of changed file paths (specsync + HUGO guard),
            # Spec-Impact trailers, and OpenAPI path specs checked by scripts/docs/check.sh.
            extra_kv.append("changed_paths=" + json.dumps(sorted(snap.changed_for_spec)))
            spec_trailers = extract_trailers(
                snap.repo_root,
                snap.merge_base,
                SPEC_IMPACT_RE,
                ("SPEC_SYNC_MESSAGE", "PR_BODY", "GITHUB_PR_BODY"),
            )
            extra_kv.append("spec_trailers=" + json.dumps(spec_trailers))
            for rel in snap.all_paths:
                if rel == "api/openapi/hugo.v1.yaml" or rel.startswith("api/openapi/paths/"):
                    matched_files.add(rel)
        elif seg == "openapi" or kind == "contract":
            # openapi breaking.sh compares against base_ref:api/openapi and checks CHANGES/DECISIONS + API-Breaking.
            base_tree_res = git_run(snap.repo_root, ["rev-parse", "--verify", "--quiet", f"{snap.base_ref}:api/openapi"])
            base_openapi_oid = base_tree_res.stdout.strip() if base_tree_res.returncode == 0 else ""
            extra_kv.append(f"base_openapi_tree={base_openapi_oid}")
            api_trailers = extract_trailers(
                snap.repo_root,
                snap.merge_base,
                API_BREAKING_RE,
                ("PR_BODY", "GITHUB_PR_BODY"),
            )
            extra_kv.append("api_trailers=" + json.dumps(api_trailers))
            for rel in ("docs/spec/CHANGES.md", "docs/spec/DECISIONS.md", "config/casbin/policy.csv"):
                if rel in snap.index_entries or rel in snap.untracked:
                    matched_files.add(rel)
        elif seg == "infra" or kind == "infra":
            for env_k in (
                "HUGO_CI_DOCKER_TESTS",
                "HUGO_CI_SKIP_INFRA_TESTS",
                "SHARD_INDEX",
                "SHARD_TOTAL",
                "INFRA_TEST_JOBS",
            ):
                extra_kv.append(f"env:{env_k}={os.environ.get(env_k, '')}")
            if "scripts/ci/shard.sh" in snap.index_entries or "scripts/ci/shard.sh" in snap.untracked:
                matched_files.add("scripts/ci/shard.sh")

        h = hashlib.sha256()
        h.update(top_meta_json.encode("utf-8"))
        h.update(b"\n--seg--\n")
        seg_meta = {
            "name": seg,
            "kind": kind,
            "always": bool(seg_cfg.get("always", False)),
            "paths": paths_cfg,
            "commands": {k: str(cmds_cfg.get(k, "")) for k in ("lint", "unit", "contract")},
        }
        h.update(json.dumps(seg_meta, sort_keys=True, separators=(",", ":")).encode("utf-8"))
        h.update(b"\n--shared--\n")
        for tok in shared_tokens:
            h.update(tok.encode("utf-8", errors="surrogateescape"))
            h.update(b"\n")
        h.update(b"--files--\n")
        for rel in sorted(matched_files):
            h.update(snap.file_token(rel).encode("utf-8", errors="surrogateescape"))
            h.update(b"\n")
        if extra_kv:
            h.update(b"--extra--\n")
            for item in extra_kv:
                h.update(item.encode("utf-8", errors="surrogateescape"))
                h.update(b"\n")

        fingerprints[seg] = h.hexdigest()

    return fingerprints


def load_state_unlocked(state_file: str) -> dict[str, Any]:
    empty: dict[str, Any] = {"version": 1, "segments": {}}
    if not state_file or not os.path.isfile(state_file):
        return empty
    try:
        with open(state_file, "r", encoding="utf-8") as fh:
            data = json.load(fh)
        if not isinstance(data, dict) or data.get("version") != 1:
            return empty
        segs = data.get("segments")
        if not isinstance(segs, dict):
            return empty
        return data
    except (OSError, ValueError, TypeError):
        return empty


def state_has_any_step(state: dict[str, Any]) -> bool:
    segs = state.get("segments")
    if not isinstance(segs, dict):
        return False
    for seg_val in segs.values():
        if isinstance(seg_val, dict):
            steps = seg_val.get("steps")
            if isinstance(steps, dict) and len(steps) > 0:
                return True
    return False


def cmd_plan(args: argparse.Namespace) -> int:
    cfg = load_segments_yaml(args.config)
    all_segments_cfg = cfg.get("segments") or {}
    phases = [p.strip() for p in args.phases.split(",") if p.strip()]
    force = str(args.force).strip() == "1"

    snap = RepoSnapshot(args.repo_root, args.base_ref)
    fingerprints = compute_segment_fingerprints(snap, cfg, args.segments)
    state = load_state_unlocked(args.state_file)
    has_prior = state_has_any_step(state)
    saved_segments = state.get("segments") or {}

    for seg in args.segments:
        seg_cfg = all_segments_cfg.get(seg) or {}
        cmds = seg_cfg.get("commands") or {}
        seg_fp = fingerprints[seg]
        prev_seg = saved_segments.get(seg) if isinstance(saved_segments, dict) else None
        prev_steps = prev_seg.get("steps") if isinstance(prev_seg, dict) else None
        if not isinstance(prev_steps, dict):
            prev_steps = {}

        for phase in phases:
            cmd = str(cmds.get(phase, "") or "")
            if not cmd:
                continue
            prev_step = prev_steps.get(phase)
            if not isinstance(prev_step, dict):
                prev_step = None

            if force:
                action = "run"
                tag = "[re-run]"
            elif (
                prev_step is not None
                and prev_step.get("status") == "pass"
                and prev_step.get("fingerprint") == seg_fp
                and prev_step.get("command") == cmd
            ):
                action = "skip"
                tag = "[cached-pass]"
            elif prev_step is not None:
                action = "run"
                tag = "[re-run]"
            else:
                action = "run"
                tag = "[continue]" if has_prior else "[run]"

            safe_cmd = cmd.replace("\t", " ").replace("\n", " ")
            print(f"{seg}\t{phase}\t{action}\t{tag}\t{seg_fp}\t{safe_cmd}")

    return 0


def cmd_record(args: argparse.Namespace) -> int:
    state_file = args.state_file
    if not state_file:
        return 0
    parent = os.path.dirname(os.path.abspath(state_file))
    os.makedirs(parent, exist_ok=True)
    lock_path = f"{state_file}.lock"

    now_utc = datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")

    with open(lock_path, "a+", encoding="utf-8") as lock_fh:
        fcntl.flock(lock_fh.fileno(), fcntl.LOCK_EX)
        try:
            state = load_state_unlocked(state_file)
            segments_map = state.setdefault("segments", {})
            seg_entry = segments_map.get(args.segment)
            if not isinstance(seg_entry, dict):
                seg_entry = {"fingerprint": args.fingerprint, "updated_at": now_utc, "steps": {}}
                segments_map[args.segment] = seg_entry
            seg_entry["fingerprint"] = args.fingerprint
            seg_entry["updated_at"] = now_utc
            steps_map = seg_entry.setdefault("steps", {})
            if not isinstance(steps_map, dict):
                steps_map = {}
                seg_entry["steps"] = steps_map

            steps_map[args.phase] = {
                "status": args.status,
                "fingerprint": args.fingerprint,
                "command": args.command,
                "exit_code": int(args.exit_code),
                "duration_sec": int(args.duration),
                "updated_at": now_utc,
            }

            fd, tmp_path = tempfile.mkstemp(prefix=".hugo-ci-state.", suffix=".tmp", dir=parent)
            try:
                with os.fdopen(fd, "w", encoding="utf-8") as out_fh:
                    json.dump(state, out_fh, indent=2, sort_keys=True)
                    out_fh.write("\n")
                    out_fh.flush()
                    os.fsync(out_fh.fileno())
                os.replace(tmp_path, state_file)
            except Exception:
                try:
                    os.unlink(tmp_path)
                except OSError:
                    pass
                raise
        finally:
            fcntl.flock(lock_fh.fileno(), fcntl.LOCK_UN)

    return 0


def main() -> int:
    parser = argparse.ArgumentParser(description="Resumable local CI state & fingerprinting helper")
    sub = parser.add_subparsers(dest="subcommand", required=True)

    p_plan = sub.add_parser("plan")
    p_plan.add_argument("--repo-root", required=True)
    p_plan.add_argument("--config", required=True)
    p_plan.add_argument("--state-file", default="")
    p_plan.add_argument("--base-ref", required=True)
    p_plan.add_argument("--phases", required=True)
    p_plan.add_argument("--force", default="0")
    p_plan.add_argument("segments", nargs="+")

    p_rec = sub.add_parser("record")
    p_rec.add_argument("--state-file", required=True)
    p_rec.add_argument("--segment", required=True)
    p_rec.add_argument("--phase", required=True)
    p_rec.add_argument("--status", required=True, choices=("pass", "fail", "timeout"))
    p_rec.add_argument("--fingerprint", required=True)
    p_rec.add_argument("--command", required=True)
    p_rec.add_argument("--exit-code", required=True, type=int)
    p_rec.add_argument("--duration", required=True, type=int)

    args = parser.parse_args()
    if args.subcommand == "plan":
        return cmd_plan(args)
    if args.subcommand == "record":
        return cmd_record(args)
    return 2


if __name__ == "__main__":
    sys.exit(main())

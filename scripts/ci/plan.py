#!/usr/bin/env python3
"""Deterministic CI runner-lane planner for HUGO GitHub Actions & Cloud Build workflows.

Supports two execution tiers controlled by `--max-lanes`:
  1. GitHub Actions fallback (`--max-lanes <= 4`): adaptive 0 / 1-2 / 4 runner scaling
     across toolchain-coherent families (`go`, `clients`, `openapi`, `infra`).
  2. Google Cloud Build (`--max-lanes > 4`, default 16 on E2_HIGHCPU_32): unpacks every
     affected non-`spec` segment into its own concurrent lane (zero multi-segment
     sequential packing) and shards heavy segments (`go-cloud`, `go-bot`, `web`, `infra`,
     `go-core`) 2-way or 4-way up to `--max-lanes` concurrent lanes.

Every lane stays toolchain-minimal (Go-only lanes never install Flutter, Node, pnpm, or OpenAPI CLI)
and keeps each assigned segment cleanly separated with its own `::group::` log and JUnit XML.
"""

from __future__ import annotations

import argparse
import json
import re
import sys
from typing import Any


def load_segment_kinds(segments_yaml_path: str) -> dict[str, str]:
    try:
        import yaml  # type: ignore

        with open(segments_yaml_path, "r", encoding="utf-8") as fh:
            cfg = yaml.safe_load(fh) or {}
        return {
            name: str((data or {}).get("kind", "infra"))
            for name, data in (cfg.get("segments") or {}).items()
        }
    except ModuleNotFoundError:
        kinds: dict[str, str] = {}
        cur: str | None = None
        in_segs = False
        with open(segments_yaml_path, "r", encoding="utf-8") as fh:
            for raw in fh:
                line = raw.rstrip("\r\n")
                s = line.strip()
                if not s or s.startswith("#"):
                    continue
                indent = len(line) - len(line.lstrip(" "))
                if indent == 0:
                    in_segs = s.startswith("segments:")
                    cur = None
                elif in_segs and indent == 2 and s.endswith(":"):
                    cur = s[:-1].strip()
                elif in_segs and indent == 4 and cur and s.startswith("kind:"):
                    kinds[cur] = s.split(":", 1)[1].strip().strip('"').strip("'")
        return kinds


def lane_family(seg_name: str, kind: str) -> str:
    if kind == "go":
        return "go"
    if kind in ("node", "flutter"):
        return "clients"
    if kind == "contract":
        return "contract"
    if kind == "infra":
        return "infra"
    return "infra"


def slugify(name: str) -> str:
    s = re.sub(r"[^a-z0-9]+", "-", name.lower()).strip("-")
    return s or "lane"


def make_lane_name(family: str, entries: list[dict[str, Any]]) -> str:
    if len(entries) == 1:
        e = entries[0]
        if e["total_shards"] > 1:
            return f"{e['segment']} ({e['shard']}/{e['total_shards']})"
        return str(e["segment"])

    non_spec = [e for e in entries if e["segment"] != "spec"]
    has_spec = any(e["segment"] == "spec" for e in entries)

    if len(non_spec) == 1:
        e = non_spec[0]
        base = (
            f"{e['segment']} ({e['shard']}/{e['total_shards']})"
            if e["total_shards"] > 1
            else str(e["segment"])
        )
        return f"{base}+spec" if has_spec else base

    if len(non_spec) == 2:
        base = "+".join(str(e["segment"]) for e in non_spec)
        return f"{base}+spec" if has_spec else base

    return f"{family}+spec" if has_spec else family


def compute_timeout(entries: list[dict[str, Any]]) -> int:
    kinds = {str(e["kind"]) for e in entries}
    non_spec = [e for e in entries if e["segment"] != "spec"]

    if "go" in kinds and len(non_spec) >= 3:
        return 45

    if "go" in kinds and len(non_spec) == 2:
        return 35

    infra_entries = [e for e in entries if e["kind"] == "infra"]
    if infra_entries:
        if all(int(e["total_shards"]) >= 2 for e in infra_entries):
            return 18
        return 25

    if len(non_spec) >= 4:
        return 30

    if "contract" in kinds or len(non_spec) >= 2:
        return 25

    return 18


def finalize_lane(family: str, entries: list[dict[str, Any]]) -> dict[str, Any]:
    lane_name = make_lane_name(family, entries)
    unique_segs: list[str] = []
    unique_kinds: list[str] = []
    for e in entries:
        seg = str(e["segment"])
        kind = str(e["kind"])
        if seg not in unique_segs:
            unique_segs.append(seg)
        if kind not in unique_kinds:
            unique_kinds.append(kind)

    return {
        "lane": lane_name,
        "lane_slug": slugify(lane_name),
        "segments_json": json.dumps(entries, separators=(",", ":")),
        "segments_csv": "," + ",".join(unique_segs) + ",",
        "kinds_csv": "," + ",".join(unique_kinds) + ",",
        "timeout_minutes": compute_timeout(entries),
    }


def plan_lanes(
    segments: list[str],
    kinds: dict[str, str],
    *,
    max_lanes: int = 4,
    exclude_spec: bool = False,
    allow_infra_shards: bool = True,
) -> list[dict[str, Any]]:
    if max_lanes < 1:
        raise ValueError(f"max_lanes must be >= 1, got {max_lanes}")

    deduped: list[str] = []
    for seg in segments:
        s = str(seg).strip()
        if s and s not in deduped:
            deduped.append(s)

    has_spec = "spec" in deduped and not exclude_spec
    non_spec = [s for s in deduped if s != "spec"]

    if not non_spec:
        if has_spec:
            return [
                finalize_lane(
                    "spec",
                    [{"segment": "spec", "kind": "spec", "shard": 1, "total_shards": 1}],
                )
            ]
        return []

    family_order = ["go", "clients", "contract", "infra"]
    grouped: dict[str, list[dict[str, Any]]] = {f: [] for f in family_order}
    for seg in non_spec:
        kind = kinds.get(seg, "infra")
        fam = lane_family(seg, kind)
        grouped[fam].append(
            {"segment": seg, "kind": kind, "shard": 1, "total_shards": 1}
        )

    if max_lanes > 4:
        # High-parallelism Cloud Build mode (CR-025): unpack every non-spec segment into its
        # own lane (zero multi-segment sequential packing) and spend spare lane budget sharding
        # heavy segments 2-way then 4-way across all 32 vCPUs.
        ordered_entries: list[tuple[str, dict[str, Any]]] = [
            (fam, entry) for fam in family_order for entry in grouped[fam]
        ]
        shard_counts: dict[str, int] = {entry["segment"]: 1 for _, entry in ordered_entries}
        spare = max_lanes - len(ordered_entries)

        heavy_order = ["go-cloud", "go-bot", "web"]
        if allow_infra_shards:
            heavy_order.append("infra")
        heavy_order.append("go-core")

        # Pass 1: 1 -> 2 shards (+1 lane each) for heavy segments in priority order.
        for seg in heavy_order:
            if spare < 1:
                break
            if seg in shard_counts and shard_counts[seg] == 1:
                shard_counts[seg] = 2
                spare -= 1

        # Pass 2: 2 -> 4 shards (+2 lanes each) for heavy segments when spare capacity allows.
        for seg in heavy_order:
            if spare < 2:
                break
            if seg in shard_counts and shard_counts[seg] == 2:
                shard_counts[seg] = 4
                spare -= 2

        # Pass 3: if spare capacity still remains, allow remaining Go segments (e.g. go-box) 2-way sharding.
        for _fam, entry in ordered_entries:
            if spare < 1:
                break
            seg = entry["segment"]
            if entry["kind"] == "go" and shard_counts.get(seg) == 1:
                shard_counts[seg] = 2
                spare -= 1

        raw_lanes: list[tuple[str, list[dict[str, Any]]]] = []
        for fam, entry in ordered_entries:
            total = shard_counts[entry["segment"]]
            if total == 1:
                raw_lanes.append((fam, [entry]))
            else:
                for idx in range(1, total + 1):
                    raw_lanes.append((fam, [{**entry, "shard": idx, "total_shards": total}]))
    else:
        raw_lanes = [
            (fam, grouped[fam]) for fam in family_order if grouped[fam]
        ]

        # Adaptive 1-2 / 4 scaling while staying strictly <= max_lanes:
        # 1. If only ONE family is active and max_lanes >= 2:
        #    - Single shardable segment (go-*, web, infra) -> 2 shards (keeps latency low with 2 VMs vs 4-8).
        #    - Multiple Go segments (e.g. go.mod touching go-core/cloud/bot/box) -> 2 balanced pure-Go lanes.
        #    - Single lightweight segment (extension, flutter, openapi) -> stays 1 lane.
        if len(raw_lanes) == 1 and max_lanes >= 2:
            fam, entries = raw_lanes[0]
            if len(entries) == 1:
                e = entries[0]
                should_split_single = e["kind"] == "go" or e["segment"] == "web"
                if allow_infra_shards and e["kind"] == "infra":
                    should_split_single = True
                if should_split_single:
                    raw_lanes = [
                        (fam, [{**e, "shard": 1, "total_shards": 2}]),
                        (fam, [{**e, "shard": 2, "total_shards": 2}]),
                    ]
            elif fam == "go" and len(entries) >= 2:
                mid = (len(entries) + 1) // 2
                raw_lanes = [
                    ("go (1/2)", entries[:mid]),
                    ("go (2/2)", entries[mid:]),
                ]
        elif len(raw_lanes) < max_lanes:
            # Multi-family PR with spare slots:
            # 1. Split large Go lanes (>=3 segments) across 2 Go lanes while staying <= max_lanes.
            # 2. Split infra into 2 shards when spare slots remain.
            spare = max_lanes - len(raw_lanes)
            expanded: list[tuple[str, list[dict[str, Any]]]] = []
            for fam, entries in raw_lanes:
                if fam == "go" and len(entries) >= 3 and spare > 0:
                    mid = (len(entries) + 1) // 2
                    expanded.append(("go (1/2)", entries[:mid]))
                    expanded.append(("go (2/2)", entries[mid:]))
                    spare -= 1
                else:
                    expanded.append((fam, entries))
            raw_lanes = expanded

            if spare > 0:
                expanded = []
                for fam, entries in raw_lanes:
                    if (
                        allow_infra_shards
                        and
                        fam == "infra"
                        and len(entries) == 1
                        and entries[0]["segment"] == "infra"
                        and spare > 0
                    ):
                        expanded.append(
                            ("infra", [{"segment": "infra", "kind": "infra", "shard": 1, "total_shards": 2}])
                        )
                        expanded.append(
                            ("infra", [{"segment": "infra", "kind": "infra", "shard": 2, "total_shards": 2}])
                        )
                        spare -= 1
                    else:
                        expanded.append((fam, entries))
                raw_lanes = expanded

    while len(raw_lanes) > max_lanes:
        _, tail_entries = raw_lanes.pop()
        prev_fam, prev_entries = raw_lanes[-1]
        raw_lanes[-1] = (prev_fam, prev_entries + tail_entries)

    if has_spec:
        spec_entry = {"segment": "spec", "kind": "spec", "shard": 1, "total_shards": 1}
        target_idx = 0
        for pref in ("go", "clients", "contract", "infra"):
            found = next(
                (i for i, (f, _) in enumerate(raw_lanes) if f == pref or f.startswith(pref + " ")),
                None,
            )
            if found is not None:
                target_idx = found
                break
        fam, entries = raw_lanes[target_idx]
        raw_lanes[target_idx] = (fam, entries + [spec_entry])

    lanes = [finalize_lane(fam, entries) for fam, entries in raw_lanes]
    assert len(lanes) <= max_lanes, f"planned {len(lanes)} lanes > max_lanes={max_lanes}"
    return lanes


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Plan <=N combined CI runner lanes.")
    parser.add_argument(
        "--segments-json",
        required=True,
        help="JSON array of affected segment names from scripts/ci/affected.sh --json",
    )
    parser.add_argument(
        "--segments-file",
        default="scripts/ci/segments.yaml",
        help="Path to scripts/ci/segments.yaml",
    )
    parser.add_argument(
        "--max-lanes",
        type=int,
        default=4,
        help="Maximum parallel runner lanes to emit (default: 4)",
    )
    parser.add_argument(
        "--exclude-spec",
        action="store_true",
        help="Exclude `spec` from planned lanes (used when plan job runs spec inline)",
    )
    parser.add_argument(
        "--allow-infra-shards",
        action="store_true",
        help="Allow infra to split into 2 shards when spare lanes exist",
    )
    args = parser.parse_args(argv)

    segments = json.loads(args.segments_json)
    if not isinstance(segments, list):
        raise SystemExit("--segments-json must decode to a JSON list")

    kinds = load_segment_kinds(args.segments_file)
    lanes = plan_lanes(
        segments,
        kinds,
        max_lanes=args.max_lanes,
        exclude_spec=args.exclude_spec,
        allow_infra_shards=args.allow_infra_shards,
    )
    print(json.dumps(lanes, separators=(",", ":")))
    return 0


if __name__ == "__main__":
    sys.exit(main())

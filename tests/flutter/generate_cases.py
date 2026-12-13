#!/usr/bin/env python3
"""Generate and validate tests/flutter/cases.yaml from docs/spec/SCREENS.md.

Ticket: VER-FL-INTEG

Usage:
  python3 tests/flutter/generate_cases.py --write   # write tests/flutter/cases.yaml
  python3 tests/flutter/generate_cases.py --check   # fail if cases.yaml drifted
"""

from __future__ import annotations

import argparse
from pathlib import Path
import re
import sys
from typing import Any

import yaml


REPO_ROOT = Path(__file__).resolve().parents[2]
SCREENS_MD = REPO_ROOT / "docs" / "spec" / "SCREENS.md"
INTEGRATION_DIR = REPO_ROOT / "apps" / "hugo_app" / "integration_test"
DEFAULT_OUT = Path(__file__).resolve().parent / "cases.yaml"

# Canonical mapping of Flutter (F/FW) screen IDs to their integration_test file
# under apps/hugo_app/integration_test/. Screens without a dedicated
# integration_test file yet remain explicitly linked to their feature widget
# test suites (tracked in docs/spec/GAP-REPORT.md).
SCREEN_INTEGRATION_TESTS: dict[str, str] = {
    "S01": "apps/hugo_app/integration_test/login_test.dart",
    "S02": "apps/hugo_app/integration_test/roster_test.dart",
    "S03": "apps/hugo_app/integration_test/chat_test.dart",
    "S04": "apps/hugo_app/integration_test/approval_cards_test.dart",
    "S05": "apps/hugo_app/integration_test/bot_panel_test.dart",
    "S06": "apps/hugo_app/integration_test/create_bot_test.dart",
    "S07": "apps/hugo_app/integration_test/live_computer_test.dart",
    "S08": "apps/hugo_app/integration_test/terminal_files_test.dart",
    "S09": "apps/hugo_app/integration_test/teach_test.dart",
    "S10": "apps/hugo_app/integration_test/approvals_inbox_test.dart",
    "S11": "apps/hugo_app/integration_test/routines_test.dart",
    "S12": "apps/hugo_app/integration_test/skills_test.dart",
    "S13": "apps/hugo_app/integration_test/plugins_test.dart",
    "S14": "apps/hugo_app/integration_test/mcp_servers_test.dart",
    "S15": "apps/hugo_app/integration_test/companions_test.dart",
    "S16": "apps/hugo_app/integration_test/devices_test.dart",
    "S17": "apps/hugo_app/integration_test/models_test.dart",
    "S18": "apps/hugo_app/integration_test/memory_test.dart",
    "S19": "apps/hugo_app/integration_test/channels_test.dart",
    "S20": "apps/hugo_app/integration_test/audit_test.dart",
    "S21": "apps/hugo_app/integration_test/health_test.dart",
    "S22": "apps/hugo_app/integration_test/account_settings_test.dart",
    "S30": "apps/hugo_app/integration_test/device_link_test.dart",
    "S31": "apps/hugo_app/integration_test/assignments_test.dart",
    "S32": "apps/hugo_app/integration_test/credentials_test.dart",
}

SCREEN_WIDGET_FALLBACKS: dict[str, str] = {
    "S33": "apps/hugo_app/test/features/knowledge/knowledge_screen_test.dart",
    "S34": "apps/hugo_app/test/features/browser_backends/browser_backends_screen_test.dart",
    "S35": "apps/hugo_app/test/features/research/research_screen_test.dart",
    "S36": "apps/hugo_app/test/features/storage/storage_screen_test.dart",
    "S37": "apps/hugo_app/test/features/integrations/integrations_screen_test.dart",
    "S38": "apps/hugo_app/test/features/model_profiles/model_profiles_screen_test.dart",
    "S44": "apps/hugo_app/test/features/profile/profile_screen_test.dart",
    "S47": "apps/hugo_app/test/features/boards/boards_and_topics_test.dart",
    "S48": "apps/hugo_app/test/features/boards/boards_and_topics_test.dart",
    "S49": "apps/hugo_app/test/features/agent_dms/agent_dms_test.dart",
    "S50": "apps/hugo_app/test/features/kv_calendar/kv_calendar_and_transfer_test.dart",
    "S51": "apps/hugo_app/test/features/kv_calendar/kv_calendar_and_transfer_test.dart",
}

# Non-screen integration tests (e.g. mobile native share sheet / force-update).
EXTRA_INTEGRATION_META: dict[str, dict[str, str]] = {
    "apps/hugo_app/integration_test/share_test.dart": {
        "screen": "NATIVE-SHARE",
        "route": "/share",
        "screenshot_slug": "native-share-sheet",
    },
}

DEFAULT_STATES = ["loading", "empty", "error", "ready", "offline"]
DEFAULT_PERSONA = "owner@acme.test"


def _slugify(screen_id: str, title: str) -> str:
    clean = re.sub(r"\([^)]*\)", "", title)
    clean = re.sub(r"`[^`]*`", "", clean)
    clean = re.sub(r"[^a-zA-Z0-9]+", "-", clean).strip("-").lower()
    return f"{screen_id.lower()}-{clean}" if clean else screen_id.lower()


def _clean_title(raw: str) -> str:
    # Strip trailing CR/D reference parentheticals while keeping readable screen name.
    title = re.sub(r"\s*\(`(?:CR|D)-\d+[^)]*\)\s*$", "", raw).strip()
    return title or raw.strip()


def parse_screens_md(screens_md: Path) -> tuple[list[dict[str, Any]], list[dict[str, Any]]]:
    text = screens_md.read_text(encoding="utf-8")
    screens: list[dict[str, Any]] = []
    clickables: list[dict[str, Any]] = []

    for section in re.split(r"(?m)^(?=## S\d+\s)", text):
        lines = section.splitlines()
        if not lines:
            continue
        heading = re.match(r"^## (S\d+)\s+(.+)$", lines[0])
        if not heading:
            continue

        screen_id = heading.group(1)
        title = _clean_title(heading.group(2))

        meta_line = next((line for line in lines[1:] if line.startswith("- Route:")), "")
        meta: dict[str, str] = {}
        for part in meta_line[2:].split("·"):
            if ":" in part:
                k, v = part.split(":", 1)
                meta[k.strip()] = v.strip()

        clients = meta.get("Clients", "").strip()
        if "F" not in clients:
            continue

        routes = re.findall(r"`([^`]+)`", meta.get("Route", ""))
        if not routes:
            raise ValueError(f"{screen_id} ({title}) has no backticked route in {screens_md}")
        primary_route = routes[0]
        alt_routes = routes[1:]

        states_line = next((line for line in lines[1:] if line.startswith("- States:")), "")
        states = (
            [s.strip() for s in states_line.split(":", 1)[1].split(",") if s.strip()]
            if states_line
            else list(DEFAULT_STATES)
        )

        entry: dict[str, Any] = {
            "id": screen_id,
            "title": title,
            "route": primary_route,
            "clients": clients,
            "persona": DEFAULT_PERSONA,
            "states": states,
            "ready": "root test id visible and no error state",
            "screenshot_slug": _slugify(screen_id, title),
        }
        if alt_routes:
            entry["alternate_routes"] = alt_routes

        integ_path = SCREEN_INTEGRATION_TESTS.get(screen_id)
        if integ_path and (REPO_ROOT / integ_path).is_file():
            entry["integration_test"] = integ_path
        else:
            entry["integration_test"] = None
            fallback = SCREEN_WIDGET_FALLBACKS.get(screen_id)
            if fallback and (REPO_ROOT / fallback).is_file():
                entry["widget_test"] = fallback

        screens.append(entry)

        for match in re.finditer(r"^\|\s*`([^`]+)`\s*\|\s*(.+?)\s*\|$", section, re.MULTILINE):
            testid = match.group(1).strip()
            expect = match.group(2).strip()
            clickables.append(
                {
                    "screen": screen_id,
                    "route": primary_route,
                    "testid": testid,
                    "expect": expect,
                    "persona": DEFAULT_PERSONA,
                }
            )

    return screens, clickables


def discover_integration_tests(repo_root: Path) -> dict[str, dict[str, str]]:
    integ_dir = repo_root / "apps" / "hugo_app" / "integration_test"
    by_test: dict[str, dict[str, str]] = {}
    rev_screen = {v: k for k, v in SCREEN_INTEGRATION_TESTS.items()}
    screens, _ = parse_screens_md(repo_root / "docs" / "spec" / "SCREENS.md")
    screen_by_id = {s["id"]: s for s in screens}

    for test_file in sorted(integ_dir.glob("*_test.dart")):
        rel = test_file.relative_to(repo_root).as_posix()
        sid = rev_screen.get(rel)
        if sid and sid in screen_by_id:
            s = screen_by_id[sid]
            by_test[rel] = {
                "screen": sid,
                "route": s["route"],
                "screenshot_slug": s["screenshot_slug"],
            }
        elif rel in EXTRA_INTEGRATION_META:
            by_test[rel] = dict(EXTRA_INTEGRATION_META[rel])
        else:
            stem = test_file.stem.removesuffix("_test").replace("_", "-")
            by_test[rel] = {
                "screen": "EXTRA",
                "route": "/",
                "screenshot_slug": stem,
            }
    return by_test


def build_catalog(repo_root: Path) -> dict[str, Any]:
    screens, clickables = parse_screens_md(repo_root / "docs" / "spec" / "SCREENS.md")
    test_map = discover_integration_tests(repo_root)
    return {
        "schema_version": 1,
        "source": "docs/spec/SCREENS.md",
        "owner_ticket": "VER-FL-INTEG",
        "default_org": "acme",
        "default_bot": "atlas",
        "default_persona": DEFAULT_PERSONA,
        "targets": {
            "linux-desktop": {
                "flutter_device": "linux",
                "display": "xvfb",
                "requires_sidecar": True,
                "sidecar_binary": "hugod",
            },
            "android-emulator": {
                "flutter_device": "android-emulator",
                "display": "emulator",
                "requires_sidecar": False,
            },
        },
        "integration_test_map": test_map,
        "screens": screens,
        "clickables": clickables,
    }


def render_yaml(doc: dict[str, Any]) -> str:
    header = (
        "# Generated from docs/spec/SCREENS.md by tests/flutter/generate_cases.py (VER-FL-INTEG).\n"
        "# Do not edit by hand; re-run `python3 tests/flutter/generate_cases.py --write` after editing SCREENS.md.\n"
    )
    body = yaml.safe_dump(doc, sort_keys=False, allow_unicode=True, width=100)
    return header + body


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Generate or check tests/flutter/cases.yaml")
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument("--write", action="store_true", help="Write cases.yaml")
    mode.add_argument("--check", action="store_true", help="Verify cases.yaml matches SCREENS.md")
    parser.add_argument("--out", type=Path, default=DEFAULT_OUT, help="Output YAML path")
    args = parser.parse_args(argv)

    rendered = render_yaml(build_catalog(REPO_ROOT))
    if args.write:
        args.out.parent.mkdir(parents=True, exist_ok=True)
        args.out.write_text(rendered, encoding="utf-8")
        doc = yaml.safe_load(rendered)
        print(
            f"[flutter-cases] wrote {args.out.relative_to(REPO_ROOT)} "
            f"(screens={len(doc['screens'])}, clickables={len(doc['clickables'])}, "
            f"integration_tests={len(doc['integration_test_map'])})"
        )
        return 0

    if not args.out.is_file():
        print(f"[flutter-cases] ERROR: missing {args.out}", file=sys.stderr)
        return 1
    current = args.out.read_text(encoding="utf-8")
    if current != rendered:
        print(
            f"[flutter-cases] ERROR: {args.out} is out of sync with docs/spec/SCREENS.md; "
            "run `python3 tests/flutter/generate_cases.py --write`",
            file=sys.stderr,
        )
        return 1
    doc = yaml.safe_load(current)
    print(
        f"[flutter-cases] OK: {args.out.relative_to(REPO_ROOT)} matches docs/spec/SCREENS.md "
        f"(screens={len(doc['screens'])}, clickables={len(doc['clickables'])}, "
        f"integration_tests={len(doc['integration_test_map'])})"
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

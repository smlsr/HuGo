#!/usr/bin/env python3
"""Generate and validate Web UI screen and clickable test-plan YAML catalogs.

Ticket: VER-PW-JOURNEYS

Parses `docs/spec/SCREENS.md` and:
  - Regenerates `tests/plan/cases/ui/screens.yaml` and
    `tests/plan/cases/ui/clickables.yaml` deterministically (`--write` / default).
  - Validates that every Web (`W` / `FW`) screen and clickable declared in
    `docs/spec/SCREENS.md` has a matching case in the YAML catalogs (`--check`),
    failing non-zero and naming each missing test id (VER-PW-JOURNEYS AC-2).
  - Runs embedded unit tests (`--selftest`).
"""

from __future__ import annotations

import argparse
from dataclasses import dataclass
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import unittest
from typing import Any

import yaml


REPO_ROOT = Path(__file__).resolve().parents[2]
DEFAULT_SCREENS_DOC = REPO_ROOT / "docs" / "spec" / "SCREENS.md"
DEFAULT_SCREENS_OUT = REPO_ROOT / "tests" / "plan" / "cases" / "ui" / "screens.yaml"
DEFAULT_CLICKABLES_OUT = REPO_ROOT / "tests" / "plan" / "cases" / "ui" / "clickables.yaml"

SCREEN_HEADING_RE = re.compile(r"(?m)^##\s+(S\d{2})\s+(.+?)\s*$")
NEXT_H2_RE = re.compile(r"(?m)^##\s+")
ROUTE_PATH_RE = re.compile(r"`(/[^`]*)`")
CLIENTS_RE = re.compile(r"Clients:\s*([A-Z]+)")
BACKTICK_TOKEN_RE = re.compile(r"`([^`]+)`")
TRAILING_META_PAREN_RE = re.compile(r"\s*\((?=[^)]*(?:CR-\d+|D-\d+))[^)]*\)\s*$")
PLACEHOLDER_SUFFIX_RE = re.compile(r"-?<[^>]+>$")

DEFAULT_READY_ASSERTION = "root test id visible and no error state"
DEFAULT_TENANT_PERSONA = "owner@acme.test"
DEFAULT_OPERATOR_PERSONA = "operator@hugo.test"

OPERATOR_SCREENS = frozenset({"S29", "S39", "S40", "S41", "S42", "S43", "S52", "S53", "S56", "S57", "S58", "S60", "S62"})
OPERATOR_CLICKABLES = frozenset({("S21", "health-open-operator")})
GLOBAL_ABOUT_HEADING_RE = re.compile(r"(?m)^##\s+Global Version Footer\b.*$")
ADDITIVE_CLICKABLES_HEADING_RE = re.compile(r"(?m)^##\s+Additive Clickables\b.*$")
SCREEN_ID_TOKEN_RE = re.compile(r"\b(S\d{2})\b")
ADDITIVE_SCREEN_ALIASES: dict[str, str] = {
    "run view": "S51",
}
GLOBAL_ABOUT_CLICKABLE_DEFAULTS: dict[str, str] = {
    "about-version-copy": "copies the stamped 5-part build version string from About HuGo dialog",
    "about-open-health": "navigates from About HuGo dialog to /health",
}


@dataclass(frozen=True)
class ScreenSpec:
    id: str
    route: str
    secondary_routes: tuple[str, ...]
    title: str
    clients: str
    ready: str = DEFAULT_READY_ASSERTION

    def to_yaml_dict(self) -> dict[str, str]:
        return {
            "id": self.id,
            "route": self.route,
            "title": self.title,
            "clients": self.clients,
            "ready": self.ready,
        }


@dataclass(frozen=True)
class ClickableSpec:
    screen: str
    route: str
    testid: str
    expect: str
    persona: str

    def to_yaml_dict(self) -> dict[str, str]:
        return {
            "screen": self.screen,
            "route": self.route,
            "testid": self.testid,
            "expect": self.expect,
            "persona": self.persona,
        }


@dataclass(frozen=True)
class CheckResult:
    ok: bool
    screens_expected: int
    clickables_expected: int
    missing_screens: tuple[str, ...]
    stale_screens: tuple[str, ...]
    mismatched_screens: tuple[str, ...]
    missing_clickables: tuple[tuple[str, str], ...]
    stale_clickables: tuple[tuple[str, str], ...]
    duplicate_clickables: tuple[tuple[str, str], ...]

    def errors(self) -> list[str]:
        lines: list[str] = []
        for sid in self.missing_screens:
            lines.append(f"missing screen case: {sid}")
        for sid in self.stale_screens:
            lines.append(f"stale screen case not in SCREENS.md: {sid}")
        for detail in self.mismatched_screens:
            lines.append(f"mismatched screen metadata: {detail}")
        for sid, tid in self.missing_clickables:
            lines.append(f"missing clickable case: {sid} {tid}")
        for sid, tid in self.stale_clickables:
            lines.append(f"stale clickable case not in SCREENS.md: {sid} {tid}")
        for sid, tid in self.duplicate_clickables:
            lines.append(f"duplicate clickable case: {sid} {tid}")
        return lines

    def to_dict(self) -> dict[str, Any]:
        return {
            "ok": self.ok,
            "screens_expected": self.screens_expected,
            "clickables_expected": self.clickables_expected,
            "missing_screens": list(self.missing_screens),
            "stale_screens": list(self.stale_screens),
            "mismatched_screens": list(self.mismatched_screens),
            "missing_clickables": [
                {"screen": s, "testid": t} for s, t in self.missing_clickables
            ],
            "stale_clickables": [
                {"screen": s, "testid": t} for s, t in self.stale_clickables
            ],
            "duplicate_clickables": [
                {"screen": s, "testid": t} for s, t in self.duplicate_clickables
            ],
            "errors": self.errors(),
        }


def clean_screen_title(raw_title: str) -> str:
    """Strip trailing CR/Decision reference parentheticals from a screen title."""
    cleaned = TRAILING_META_PAREN_RE.sub("", raw_title.strip()).strip()
    return cleaned or raw_title.strip()


def _is_flutter_only_row(result_text: str) -> bool:
    """Return True when a clickable row explicitly applies only to Flutter."""
    lower = result_text.lower()
    return bool(re.search(r"\bon\s+flutter\b", lower)) and not bool(
        re.search(r"\b(?:on|and)\s+web\b", lower)
    )


def _extract_cell_testids(cell: str) -> list[str]:
    """Extract canonical web clickable test ids from a markdown table cell.

    Collapses placeholder/concrete alias pairs on the same row (for example
    `` `research-source-inspect-<id>` / `research-source-inspect` `` ->
    `research-source-inspect`) while preserving distinct multi-button rows
    such as `` `integration-policy-digital` / `integration-policy-ask` / ... ``.
    """
    tokens = [t.strip() for t in BACKTICK_TOKEN_RE.findall(cell) if t.strip()]
    if not tokens:
        return []

    concrete = {t for t in tokens if not PLACEHOLDER_SUFFIX_RE.search(t)}
    out: list[str] = []
    seen: set[str] = set()
    for tok in tokens:
        if PLACEHOLDER_SUFFIX_RE.search(tok):
            base = PLACEHOLDER_SUFFIX_RE.sub("", tok)
            if base in concrete:
                continue
        if tok not in seen:
            seen.add(tok)
            out.append(tok)
    return out


def _resolve_clickable_route(
    screen: ScreenSpec,
    testid: str,
    result_text: str,
) -> str:
    """Select the concrete web route on which a clickable renders."""
    if screen.id == "S01" and "/auth/app-complete" in result_text:
        return "/auth/app-complete"
    for sec_route in screen.secondary_routes:
        if f"`{sec_route}`" in result_text or sec_route in result_text:
            return sec_route
    if (
        screen.id == "S38"
        and "/portal/model-governance" in screen.secondary_routes
        and testid.startswith("policy-")
    ):
        return "/portal/model-governance"
    return screen.route


def _resolve_clickable_persona(screen: ScreenSpec, testid: str) -> str:
    if (
        screen.id in OPERATOR_SCREENS
        or (screen.id, testid) in OPERATOR_CLICKABLES
        or screen.route.startswith("/admin/platform/")
        or screen.route == "/operator"
    ):
        return DEFAULT_OPERATOR_PERSONA
    return DEFAULT_TENANT_PERSONA


def parse_screens_markdown(text: str) -> tuple[list[ScreenSpec], list[ClickableSpec]]:
    """Parse all Web (`W` / `FW`) `## S<nn>` screens and clickables from SCREENS.md."""
    screens: list[ScreenSpec] = []
    clickables: list[ClickableSpec] = []

    for match in SCREEN_HEADING_RE.finditer(text):
        sid = match.group(1).strip()
        title = clean_screen_title(match.group(2))
        body_start = match.end()
        next_heading = NEXT_H2_RE.search(text, body_start)
        body = text[body_start : next_heading.start()] if next_heading else text[body_start:]

        route_lines = [
            line.strip()
            for line in body.splitlines()
            if line.strip().startswith("- Route:")
        ]
        if not route_lines:
            continue
        route_line = route_lines[0]
        routes = ROUTE_PATH_RE.findall(route_line)
        if not routes:
            continue
        clients_match = CLIENTS_RE.search(route_line)
        clients = clients_match.group(1).strip() if clients_match else "W"
        if "W" not in clients:
            continue

        screen_spec = ScreenSpec(
            id=sid,
            route=routes[0],
            secondary_routes=tuple(routes[1:]),
            title=title,
            clients=clients,
        )
        screens.append(screen_spec)

        seen_for_screen: set[str] = set()
        in_table = False
        for raw_line in body.splitlines():
            stripped = raw_line.strip()
            if stripped.startswith("| Clickable"):
                in_table = True
                continue
            if not in_table:
                continue
            if not stripped.startswith("|"):
                in_table = False
                continue
            if re.match(r"^\|\s*:?-{2,}", stripped):
                continue
            raw_inner = stripped[1:-1] if stripped.endswith("|") else stripped[1:]
            cells = [
                c.replace(r"\|", "|").strip()
                for c in re.split(r"(?<!\\)\|", raw_inner)
            ]
            if len(cells) < 2:
                continue
            clickable_cell, result_cell = cells[0], cells[1]
            if _is_flutter_only_row(result_cell):
                continue
            for testid in _extract_cell_testids(clickable_cell):
                if testid in seen_for_screen:
                    continue
                seen_for_screen.add(testid)
                clickables.append(
                    ClickableSpec(
                        screen=sid,
                        route=_resolve_clickable_route(screen_spec, testid, result_cell),
                        testid=testid,
                        expect=result_cell,
                        persona=_resolve_clickable_persona(screen_spec, testid),
                    )
                )

    # Preserve global About HuGo dialog clickables (`about-version-copy`, `about-open-health`)
    # declared under `## Global Version Footer & About Surface` on S22 even if S22's table
    # delegates them to the global section.
    about_match = GLOBAL_ABOUT_HEADING_RE.search(text)
    s22_screen = next((s for s in screens if s.id == "S22"), None)
    if about_match and s22_screen is not None:
        about_start = about_match.end()
        next_h2 = NEXT_H2_RE.search(text, about_start)
        about_body = text[about_start : next_h2.start()] if next_h2 else text[about_start:]
        existing_s22 = {c.testid for c in clickables if c.screen == "S22"}
        insert_idx = max(
            (i + 1 for i, c in enumerate(clickables) if c.screen == "S22"),
            default=len(clickables),
        )
        for raw_line in about_body.splitlines():
            stripped = raw_line.strip()
            if not stripped.startswith("|") or re.match(r"^\|\s*:?-{2,}", stripped):
                continue
            raw_inner = stripped[1:-1] if stripped.endswith("|") else stripped[1:]
            cells = [
                c.replace(r"\|", "|").strip()
                for c in re.split(r"(?<!\\)\|", raw_inner)
            ]
            if len(cells) < 3 or "about dialog" not in cells[0].lower():
                continue
            for testid in _extract_cell_testids(cells[1]):
                if testid not in GLOBAL_ABOUT_CLICKABLE_DEFAULTS or testid in existing_s22:
                    continue
                existing_s22.add(testid)
                clickables.insert(
                    insert_idx,
                    ClickableSpec(
                        screen="S22",
                        route=s22_screen.route,
                        testid=testid,
                        expect=GLOBAL_ABOUT_CLICKABLE_DEFAULTS[testid],
                        persona=DEFAULT_TENANT_PERSONA,
                    ),
                )
                insert_idx += 1

    # Include additive clickables declared under `## Additive Clickables ...`
    # (e.g. CR-018 additive controls on S05, S10, S11, and S51 Run view).
    screens_by_id = {s.id: s for s in screens}
    seen_all = {(c.screen, c.testid) for c in clickables}
    for add_match in ADDITIVE_CLICKABLES_HEADING_RE.finditer(text):
        add_start = add_match.end()
        next_h2 = NEXT_H2_RE.search(text, add_start)
        add_body = text[add_start : next_h2.start()] if next_h2 else text[add_start:]
        for raw_line in add_body.splitlines():
            stripped = raw_line.strip()
            if not stripped.startswith("|") or re.match(r"^\|\s*:?-{2,}", stripped):
                continue
            raw_inner = stripped[1:-1] if stripped.endswith("|") else stripped[1:]
            cells = [
                c.replace(r"\|", "|").strip()
                for c in re.split(r"(?<!\\)\|", raw_inner)
            ]
            if len(cells) < 3 or cells[0].lower() == "screen":
                continue
            screen_cell, clickable_cell, result_cell = cells[0], cells[1], cells[2]
            if _is_flutter_only_row(result_cell):
                continue
            sid_match = SCREEN_ID_TOKEN_RE.search(screen_cell)
            if sid_match:
                sid = sid_match.group(1)
            else:
                sid = ADDITIVE_SCREEN_ALIASES.get(screen_cell.strip("` ").lower(), "")
            screen_spec = screens_by_id.get(sid)
            if screen_spec is None:
                continue
            for testid in _extract_cell_testids(clickable_cell):
                key = (sid, testid)
                if key in seen_all:
                    continue
                seen_all.add(key)
                clickables.append(
                    ClickableSpec(
                        screen=sid,
                        route=_resolve_clickable_route(screen_spec, testid, result_cell),
                        testid=testid,
                        expect=result_cell,
                        persona=_resolve_clickable_persona(screen_spec, testid),
                    )
                )

    return screens, clickables


def render_yaml(payload: dict[str, Any]) -> str:
    """Serialize a catalog dictionary into canonical deterministic YAML."""
    return yaml.safe_dump(
        payload,
        sort_keys=False,
        allow_unicode=True,
        width=1000,
    )


def write_text_atomic(path: Path, contents: str) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    tmp_path = path.with_name(f".{path.name}.tmp.{os.getpid()}")
    tmp_path.write_text(contents, encoding="utf-8")
    os.replace(tmp_path, path)


def generate_catalogs(
    screens_doc: Path = DEFAULT_SCREENS_DOC,
    screens_out: Path = DEFAULT_SCREENS_OUT,
    clickables_out: Path = DEFAULT_CLICKABLES_OUT,
) -> tuple[list[ScreenSpec], list[ClickableSpec]]:
    text = screens_doc.read_text(encoding="utf-8")
    screens, clickables = parse_screens_markdown(text)
    screens_yaml = render_yaml({"screens": [s.to_yaml_dict() for s in screens]})
    clickables_yaml = render_yaml(
        {"clickables": [c.to_yaml_dict() for c in clickables]}
    )
    write_text_atomic(screens_out, screens_yaml)
    write_text_atomic(clickables_out, clickables_yaml)
    return screens, clickables


def _load_yaml_list(path: Path, root_key: str) -> list[dict[str, Any]]:
    if not path.exists():
        return []
    raw = yaml.safe_load(path.read_text(encoding="utf-8"))
    if not isinstance(raw, dict):
        return []
    items = raw.get(root_key)
    if not isinstance(items, list):
        return []
    return [item for item in items if isinstance(item, dict)]


def check_catalogs(
    screens_doc: Path = DEFAULT_SCREENS_DOC,
    screens_path: Path = DEFAULT_SCREENS_OUT,
    clickables_path: Path = DEFAULT_CLICKABLES_OUT,
) -> CheckResult:
    """Verify screens.yaml and clickables.yaml cover every W screen & clickable in SCREENS.md."""
    text = screens_doc.read_text(encoding="utf-8")
    expected_screens, expected_clickables = parse_screens_markdown(text)

    actual_screens_rows = _load_yaml_list(screens_path, "screens")
    actual_clickables_rows = _load_yaml_list(clickables_path, "clickables")

    actual_screens_by_id: dict[str, dict[str, Any]] = {}
    for row in actual_screens_rows:
        sid = str(row.get("id", "")).strip()
        if sid:
            actual_screens_by_id[sid] = row

    expected_screen_ids = {s.id for s in expected_screens}
    missing_screens: list[str] = []
    mismatched_screens: list[str] = []
    for s in expected_screens:
        row = actual_screens_by_id.get(s.id)
        if row is None:
            missing_screens.append(s.id)
            continue
        if str(row.get("route", "")).strip() != s.route:
            mismatched_screens.append(
                f"{s.id} route={row.get('route')!r} want {s.route!r}"
            )
        if str(row.get("clients", "")).strip() != s.clients:
            mismatched_screens.append(
                f"{s.id} clients={row.get('clients')!r} want {s.clients!r}"
            )
    stale_screens = [
        sid for sid in actual_screens_by_id if sid not in expected_screen_ids
    ]

    actual_click_keys: set[tuple[str, str]] = set()
    duplicate_clickables: list[tuple[str, str]] = []
    for row in actual_clickables_rows:
        sid = str(row.get("screen", "")).strip()
        tid = str(row.get("testid", "")).strip()
        if not sid or not tid:
            continue
        key = (sid, tid)
        if key in actual_click_keys:
            duplicate_clickables.append(key)
        actual_click_keys.add(key)

    expected_click_keys = [(c.screen, c.testid) for c in expected_clickables]
    expected_click_set = set(expected_click_keys)

    missing_clickables = [
        key for key in expected_click_keys if key not in actual_click_keys
    ]
    stale_clickables = [
        key
        for key in sorted(actual_click_keys)
        if key not in expected_click_set
    ]

    ok = not (
        missing_screens
        or stale_screens
        or mismatched_screens
        or missing_clickables
        or stale_clickables
        or duplicate_clickables
    )
    return CheckResult(
        ok=ok,
        screens_expected=len(expected_screens),
        clickables_expected=len(expected_clickables),
        missing_screens=tuple(missing_screens),
        stale_screens=tuple(stale_screens),
        mismatched_screens=tuple(mismatched_screens),
        missing_clickables=tuple(missing_clickables),
        stale_clickables=tuple(stale_clickables),
        duplicate_clickables=tuple(duplicate_clickables),
    )


def emit_structured_log(action: str, payload: dict[str, Any]) -> None:
    record = {
        "ts": datetime.now(timezone.utc).isoformat(),
        "level": "info" if payload.get("ok", True) else "error",
        "event": "ver.ver_pw_journeys",
        "service": "hugo-ui-cases-gen",
        "action": action,
        **payload,
    }
    sys.stderr.write(json.dumps(record, sort_keys=True) + "\n")


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        prog="scripts/testplan/gen_ui_cases.py",
        description=(
            "Regenerate or validate tests/plan/cases/ui/screens.yaml and "
            "clickables.yaml from docs/spec/SCREENS.md."
        ),
    )
    parser.add_argument(
        "--screens-doc",
        type=Path,
        default=DEFAULT_SCREENS_DOC,
        help="Path to docs/spec/SCREENS.md.",
    )
    parser.add_argument(
        "--screens-out",
        type=Path,
        default=DEFAULT_SCREENS_OUT,
        help="Path to tests/plan/cases/ui/screens.yaml.",
    )
    parser.add_argument(
        "--clickables-out",
        type=Path,
        default=DEFAULT_CLICKABLES_OUT,
        help="Path to tests/plan/cases/ui/clickables.yaml.",
    )
    parser.add_argument(
        "--check",
        action="store_true",
        help="Check catalogs against SCREENS.md without writing; exit 1 naming missing test ids.",
    )
    parser.add_argument(
        "--write",
        action="store_true",
        help="Regenerate screens.yaml and clickables.yaml (default when neither --check nor --selftest is given).",
    )
    parser.add_argument(
        "--json",
        action="store_true",
        help="Emit machine-readable JSON result to stdout.",
    )
    parser.add_argument(
        "--log-json",
        action="store_true",
        help="Emit structured ver.ver_pw_journeys JSON log line to stderr.",
    )
    parser.add_argument(
        "--selftest",
        action="store_true",
        help="Run embedded unit tests covering AC-2 and generator invariants.",
    )
    return parser


class GenUICasesSelftest(unittest.TestCase):
    """Embedded unit tests for VER-PW-JOURNEYS AC-2 and catalog generation."""

    def test_AC2_missing_clickable_in_screens_md_fails_naming_testid(self) -> None:
        """VER-PW-JOURNEYS AC-2: clickable added to SCREENS.md with no case fails naming testid."""
        with tempfile.TemporaryDirectory(prefix="hugo-gen-ui-ac2-") as tmp:
            tmp_dir = Path(tmp)
            orig = DEFAULT_SCREENS_DOC.read_text(encoding="utf-8")
            synthetic_testid = "roster-synthetic-missing-ac2"
            needle = "| `cmdk-open` | opens the command palette |"
            self.assertIn(needle, orig)
            mutated = orig.replace(
                needle,
                f"{needle}\n| `{synthetic_testid}` | triggers synthetic AC-2 test action |",
                1,
            )
            mutated_doc = tmp_dir / "SCREENS.md"
            mutated_doc.write_text(mutated, encoding="utf-8")

            proc = subprocess.run(
                [
                    sys.executable,
                    str(Path(__file__).resolve()),
                    "--check",
                    "--screens-doc",
                    str(mutated_doc),
                    "--screens-out",
                    str(DEFAULT_SCREENS_OUT),
                    "--clickables-out",
                    str(DEFAULT_CLICKABLES_OUT),
                ],
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertNotEqual(proc.returncode, 0, "expected --check to fail on missing clickable")
            combined = f"{proc.stdout}\n{proc.stderr}"
            self.assertIn(
                synthetic_testid,
                combined,
                f"expected failure output to name {synthetic_testid!r}, got: {combined}",
            )

    def test_AC2_removed_case_from_clickables_yaml_fails_naming_testid(self) -> None:
        """VER-PW-JOURNEYS AC-2: removing a case from clickables.yaml fails naming its testid."""
        with tempfile.TemporaryDirectory(prefix="hugo-gen-ui-drop-") as tmp:
            tmp_dir = Path(tmp)
            screens_copy = tmp_dir / "screens.yaml"
            clicks_copy = tmp_dir / "clickables.yaml"
            generate_catalogs(DEFAULT_SCREENS_DOC, screens_copy, clicks_copy)

            rows = _load_yaml_list(clicks_copy, "clickables")
            dropped_tid = "login-sso"
            filtered = [r for r in rows if not (r.get("screen") == "S01" and r.get("testid") == dropped_tid)]
            self.assertEqual(len(filtered), len(rows) - 1)
            clicks_copy.write_text(render_yaml({"clickables": filtered}), encoding="utf-8")

            res = check_catalogs(DEFAULT_SCREENS_DOC, screens_copy, clicks_copy)
            self.assertFalse(res.ok)
            self.assertIn(("S01", dropped_tid), res.missing_clickables)
            self.assertTrue(
                any(dropped_tid in line for line in res.errors()),
                f"expected {dropped_tid} in errors: {res.errors()}",
            )

    def test_flutter_only_excluded_and_slash_clickables_expanded(self) -> None:
        screens, clickables = parse_screens_markdown(
            DEFAULT_SCREENS_DOC.read_text(encoding="utf-8")
        )
        screen_ids = {s.id for s in screens}
        self.assertIn("S01", screen_ids)
        self.assertIn("S45", screen_ids)
        self.assertGreaterEqual(len(screens), 45)

        tids = {(c.screen, c.testid) for c in clickables}
        self.assertNotIn(("S01", "auth_loopback_copy_login_url"), tids)
        self.assertIn(("S01", "app-auth-copy-code"), tids)
        self.assertIn(("S37", "integration-policy-digital"), tids)
        self.assertIn(("S37", "integration-policy-ask"), tids)
        self.assertIn(("S37", "integration-policy-force-browser"), tids)
        self.assertIn(("S35", "research-source-inspect"), tids)
        self.assertNotIn(("S35", "research-source-inspect-<id>"), tids)
        self.assertIn(("S22", "about-version-copy"), tids)
        self.assertIn(("S22", "about-open-health"), tids)

        # Verify S22 global About dialog clickables survive even if omitted from S22's table.
        stripped_doc = "\n".join(
            line
            for line in DEFAULT_SCREENS_DOC.read_text(encoding="utf-8").splitlines()
            if "`about-version-copy`" not in line or "About dialog" in line
        )
        _, fallback_clickables = parse_screens_markdown(stripped_doc)
        fallback_tids = {(c.screen, c.testid) for c in fallback_clickables}
        self.assertIn(("S22", "about-version-copy"), fallback_tids)
        self.assertIn(("S22", "about-open-health"), fallback_tids)

        # Verify S01 /auth/app-complete and S38 /portal/model-governance route binding.
        by_key = {(c.screen, c.testid): c for c in clickables}
        self.assertEqual(by_key[("S01", "app-auth-copy-code")].route, "/auth/app-complete")
        self.assertEqual(by_key[("S38", "policy-save")].route, "/portal/model-governance")
        self.assertEqual(by_key[("S21", "system-health-refresh")].persona, DEFAULT_TENANT_PERSONA)
        self.assertEqual(by_key[("S29", "plan-save")].persona, DEFAULT_OPERATOR_PERSONA)
        self.assertEqual(by_key[("S39", "maintenance-mode-toggle")].persona, DEFAULT_OPERATOR_PERSONA)

    def test_AC4_regenerate_is_deterministic_and_live_catalogs_pass_check(self) -> None:
        """VER-PW-JOURNEYS AC-4: generator is idempotent and repo catalogs are in sync."""
        with tempfile.TemporaryDirectory(prefix="hugo-gen-ui-det-") as tmp:
            tmp_dir = Path(tmp)
            s1, c1 = tmp_dir / "s1.yaml", tmp_dir / "c1.yaml"
            s2, c2 = tmp_dir / "s2.yaml", tmp_dir / "c2.yaml"
            generate_catalogs(DEFAULT_SCREENS_DOC, s1, c1)
            generate_catalogs(DEFAULT_SCREENS_DOC, s2, c2)
            self.assertEqual(s1.read_text(encoding="utf-8"), s2.read_text(encoding="utf-8"))
            self.assertEqual(c1.read_text(encoding="utf-8"), c2.read_text(encoding="utf-8"))
            self.assertTrue(check_catalogs(DEFAULT_SCREENS_DOC, s1, c1).ok)

        live = check_catalogs(
            DEFAULT_SCREENS_DOC, DEFAULT_SCREENS_OUT, DEFAULT_CLICKABLES_OUT
        )
        self.assertTrue(live.ok, f"live UI catalogs drifted from SCREENS.md: {live.errors()}")


def main(argv: list[str] | None = None) -> int:
    parser = build_parser()
    args = parser.parse_args(argv)

    if args.selftest:
        suite = unittest.defaultTestLoader.loadTestsFromTestCase(GenUICasesSelftest)
        runner = unittest.TextTestRunner(verbosity=2)
        result = runner.run(suite)
        return 0 if result.wasSuccessful() else 1

    if args.check:
        res = check_catalogs(args.screens_doc, args.screens_out, args.clickables_out)
        if args.log_json:
            emit_structured_log("check", res.to_dict())
        if args.json:
            print(json.dumps(res.to_dict(), indent=2, sort_keys=True))
        elif res.ok:
            print(
                f"gen_ui_cases: OK ({res.screens_expected} screens, "
                f"{res.clickables_expected} clickables in sync with {args.screens_doc})"
            )
        else:
            for err in res.errors():
                sys.stderr.write(f"gen_ui_cases: ERROR: {err}\n")
        return 0 if res.ok else 1

    screens, clickables = generate_catalogs(
        args.screens_doc, args.screens_out, args.clickables_out
    )
    summary = {
        "ok": True,
        "screens_written": len(screens),
        "clickables_written": len(clickables),
        "screens_out": str(args.screens_out),
        "clickables_out": str(args.clickables_out),
    }
    if args.log_json:
        emit_structured_log("write", summary)
    if args.json:
        print(json.dumps(summary, indent=2, sort_keys=True))
    else:
        print(
            f"gen_ui_cases: wrote {len(screens)} screens -> {args.screens_out} "
            f"and {len(clickables)} clickables -> {args.clickables_out}"
        )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

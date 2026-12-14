#!/usr/bin/env python3
"""Gate G-VERIFY helper CLI (docs/spec/VERIFICATION.md, releases/R5.yaml).

Subcommands:
  record-step     Write a single step outcome JSON file with redacted output.
  probe-fleet     Probe <base-url>/api/v1/healthz?all=true and <base-url>/,
                  asserting fleet allUp && allVersionMatch and footer ui-version
                  equals the fleet reference version.
  inspect-report  Inspect verification/report.json and verification/report.html
                  for a target environment, extracting failing cases with
                  (case, persona, environment) and validating persona, screen,
                  clickable, and route coverage.
  assemble        Combine local and cloud step outcomes, fleet parity checks,
                  and verification reports into atomic gates/G-VERIFY.json
                  compatible with scripts/release/cut.sh.
"""

from __future__ import annotations

import argparse
from datetime import datetime, timezone
import html
from html.parser import HTMLParser
import importlib.util
import json
import os
from pathlib import Path
import re
import ssl
import sys
import urllib.error
import urllib.request
from typing import Any

sys.dont_write_bytecode = True


GATE_ID = "G-VERIFY"
TICKET_ID = "G-VERIFY"
SERVICE_NAME = "gverify"
FIVE_PART_VERSION_RE = re.compile(r"^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.([0-9a-f]{9}|dev)$")
EMAIL_RE = re.compile(r"\b[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}\b")
SCREEN_ID_RE = re.compile(r"\bS(?:0[1-9]|[1-9][0-9])\b")
CLICKABLE_ID_RE = re.compile(r"\bS(?:0[1-9]|[1-9][0-9]):[A-Za-z0-9_.-]+\b")
CLICKABLE_SPACE_RE = re.compile(r"\b(S(?:0[1-9]|[1-9][0-9]))\s+([a-z][a-z0-9]*(?:-[a-z0-9]+)+)\b")

SCRIPT_DIR = Path(__file__).resolve().parent
REPO_ROOT = SCRIPT_DIR.parents[2]

_REDACT_MOD: Any = None


def _load_module(name: str, path: Path) -> Any:
    spec = importlib.util.spec_from_file_location(name, str(path))
    if spec is None or spec.loader is None:
        raise RuntimeError(f"unable to load module {name} from {path}")
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def redact_text(text: str, extra_secrets: list[str] | None = None, scrub_emails: bool = True) -> str:
    """Scrub credentials, JWTs, secrets, and optionally emails."""
    global _REDACT_MOD
    if not text:
        return ""
    scrubbed = text
    for secret in extra_secrets or []:
        if secret:
            scrubbed = scrubbed.replace(secret, "<redacted>")
    if _REDACT_MOD is None:
        redact_path = REPO_ROOT / "scripts/deploy/redact.py"
        if redact_path.is_file():
            try:
                _REDACT_MOD = _load_module("hugo_deploy_redact_gverify", redact_path)
            except Exception:
                _REDACT_MOD = False
        else:
            _REDACT_MOD = False
    if _REDACT_MOD and hasattr(_REDACT_MOD, "redact"):
        scrubbed = str(_REDACT_MOD.redact(scrubbed))
    else:
        scrubbed = re.sub(r"(?i)\b(Bearer|Basic)\s+\S+", r"\1 <redacted-token>", scrubbed)
        scrubbed = re.sub(
            r"\beyJ[A-Za-z0-9_-]+\.eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]*\b",
            "<redacted-token>",
            scrubbed,
        )
    if scrub_emails:
        scrubbed = re.sub(
            r"(?<![A-Za-z0-9._%+-])[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}\b",
            "<redacted-email>",
            scrubbed,
        )
    return scrubbed


def _tail_text(path: Path | None, max_chars: int = 1200) -> str:
    if path is None or not path.is_file():
        return ""
    try:
        raw = path.read_text(encoding="utf-8", errors="replace")
    except OSError:
        return ""
    if len(raw) > max_chars:
        raw = raw[-max_chars:]
    return redact_text(raw.strip(), scrub_emails=True)


def _atomic_write_json(path: Path, payload: dict[str, Any]) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    tmp_path = path.parent / f".{path.name}.tmp.{os.getpid()}"
    encoded = json.dumps(payload, indent=2, sort_keys=True) + "\n"
    try:
        tmp_path.write_text(encoded, encoding="utf-8")
        os.replace(tmp_path, path)
    finally:
        if tmp_path.exists():
            try:
                tmp_path.unlink()
            except OSError:
                pass


def _emit_structured_log(
    log_json: bool,
    level: str,
    outcome: str,
    version: str,
    fields: dict[str, Any],
) -> None:
    if not log_json:
        return
    record: dict[str, Any] = {
        "ts": datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "level": level,
        "event": "ver.g_verify",
        "service": SERVICE_NAME,
        "ticket": TICKET_ID,
        "version": version,
        "outcome": outcome,
    }
    record.update(fields)
    sys.stderr.write(json.dumps(record, sort_keys=True) + "\n")


class _UIVersionHTMLParser(HTMLParser):
    """Extract text inside data-testid='ui-version' and meta[name='hugo-version']."""

    def __init__(self) -> None:
        super().__init__(convert_charrefs=True)
        self._capture_depth = 0
        self._parts: list[str] = []
        self.ui_version_found = False
        self.meta_version = ""

    def handle_starttag(self, tag: str, attrs: list[tuple[str, str | None]]) -> None:
        attr_map = {k.lower(): (v or "") for k, v in attrs}
        if tag.lower() == "meta" and attr_map.get("name", "").lower() == "hugo-version":
            content = attr_map.get("content", "").strip()
            if content and not self.meta_version:
                self.meta_version = content
        if self._capture_depth > 0:
            self._capture_depth += 1
            return
        if not self.ui_version_found and attr_map.get("data-testid") == "ui-version":
            self.ui_version_found = True
            self._capture_depth = 1

    def handle_startendtag(self, tag: str, attrs: list[tuple[str, str | None]]) -> None:
        attr_map = {k.lower(): (v or "") for k, v in attrs}
        if tag.lower() == "meta" and attr_map.get("name", "").lower() == "hugo-version":
            content = attr_map.get("content", "").strip()
            if content and not self.meta_version:
                self.meta_version = content
        if attr_map.get("data-testid") == "ui-version":
            self.ui_version_found = True

    def handle_endtag(self, tag: str) -> None:
        if self._capture_depth > 0:
            self._capture_depth -= 1

    def handle_data(self, data: str) -> None:
        if self._capture_depth > 0:
            self._parts.append(data)

    @property
    def ui_version_raw(self) -> str:
        return "".join(self._parts).strip()


def normalize_ui_version(raw: str) -> str:
    """Strip a single leading 'v' from rendered footer ui-version text."""
    text = raw.strip()
    if text.startswith("v") and len(text) > 1 and text[1].isdigit():
        return text[1:].strip()
    return text


def _build_ssl_context(insecure: bool) -> ssl.SSLContext | None:
    if not insecure:
        return None
    ctx = ssl.create_default_context()
    ctx.check_hostname = False
    ctx.verify_mode = ssl.CERT_NONE
    return ctx


def _http_get(
    url: str,
    timeout: float,
    insecure: bool,
) -> tuple[int, dict[str, str], str, str]:
    req = urllib.request.Request(
        url,
        headers={
            "Accept": "application/json, text/html;q=0.9, */*;q=0.8",
            "User-Agent": "hugo-gverify/1.0",
        },
        method="GET",
    )
    ctx = _build_ssl_context(insecure)
    try:
        with urllib.request.urlopen(req, timeout=timeout, context=ctx) as resp:
            status = int(getattr(resp, "status", resp.getcode()))
            headers = {k.lower(): v for k, v in resp.headers.items()}
            body = resp.read().decode("utf-8", errors="replace")
            return status, headers, body, ""
    except urllib.error.HTTPError as exc:
        headers = {k.lower(): v for k, v in exc.headers.items()} if exc.headers else {}
        try:
            raw_body = exc.read().decode("utf-8", errors="replace")
        except Exception:
            raw_body = ""
        return int(exc.code), headers, raw_body, f"HTTP {exc.code}"
    except Exception as exc:
        return 0, {}, "", redact_text(str(exc), scrub_emails=True)


def load_active_seeded_personas(repo_root: Path) -> list[str]:
    """Load the canonical active seeded persona emails from fixtures/data/idp/users.yaml."""
    users_file = repo_root / "fixtures/data/idp/users.yaml"
    if not users_file.is_file():
        return []
    try:
        import yaml  # type: ignore

        doc = yaml.safe_load(users_file.read_text(encoding="utf-8"))
    except Exception:
        return []
    if not isinstance(doc, dict):
        return []
    users = doc.get("users")
    if not isinstance(users, list):
        return []
    personas: list[str] = []
    for entry in users:
        if not isinstance(entry, dict):
            continue
        email = str(entry.get("email", "")).strip()
        if not email:
            continue
        if entry.get("email_verified") is not True:
            continue
        groups = entry.get("groups")
        if not isinstance(groups, list) or len(groups) == 0:
            continue
        accounts = entry.get("accounts")
        if isinstance(accounts, list) and len(accounts) > 1:
            continue
        personas.append(email)
    return sorted(set(personas))


def cmd_record_step(args: argparse.Namespace) -> int:
    stdout_path = Path(args.stdout_file) if args.stdout_file else None
    stderr_path = Path(args.stderr_file) if args.stderr_file else None
    payload: dict[str, Any] = {
        "name": args.name,
        "env": args.env,
        "exit_code": int(args.exit_code),
        "passed": int(args.exit_code) == 0,
        "skipped": bool(args.skipped),
        "duration_ms": int(args.duration_ms),
        "detail": redact_text(args.detail or "", scrub_emails=True),
        "stdout_tail": _tail_text(stdout_path),
        "stderr_tail": _tail_text(stderr_path),
    }
    _atomic_write_json(Path(args.out), payload)
    return 0


def cmd_probe_fleet(args: argparse.Namespace) -> int:
    base_url = args.base_url.rstrip("/")
    health_url = f"{base_url}/api/v1/healthz?all=true"
    root_url = f"{base_url}/"
    errors: list[str] = []

    status, headers, body, err = _http_get(health_url, args.timeout, args.insecure)
    fleet_doc: dict[str, Any] = {}
    if status != 200:
        detail = err or f"HTTP {status}"
        errors.append(f"{args.env}: GET /api/v1/healthz?all=true returned {detail}")
    else:
        try:
            parsed = json.loads(body)
            if not isinstance(parsed, dict):
                errors.append(f"{args.env}: /api/v1/healthz?all=true payload is not a JSON object")
            else:
                fleet_doc = parsed
        except Exception as exc:
            errors.append(f"{args.env}: invalid JSON from /api/v1/healthz?all=true: {exc}")

    fleet_version = str(fleet_doc.get("version", "")).strip()
    all_up = fleet_doc.get("allUp") is True
    all_version_match = fleet_doc.get("allVersionMatch") is True
    total_services = fleet_doc.get("totalServices")
    up_services = fleet_doc.get("upServices")
    matched_services = fleet_doc.get("matchedServices")
    services = fleet_doc.get("services") if isinstance(fleet_doc.get("services"), list) else []
    header_version = headers.get("x-hugo-version", "").strip()

    if fleet_doc:
        if not FIVE_PART_VERSION_RE.match(fleet_version):
            errors.append(
                f"{args.env}: fleet version {fleet_version!r} is not a valid 5-part version"
            )
        if args.expected_version and fleet_version != args.expected_version:
            errors.append(
                f"{args.env}: fleet version {fleet_version!r} != expected {args.expected_version!r}"
            )
        if header_version and fleet_version and header_version != fleet_version:
            errors.append(
                f"{args.env}: X-Hugo-Version header {header_version!r} != fleet version {fleet_version!r}"
            )
        if not all_up:
            errors.append(
                f"{args.env}: fleet allUp is false (upServices={up_services!r}, totalServices={total_services!r})"
            )
        if not all_version_match:
            errors.append(
                f"{args.env}: fleet allVersionMatch is false "
                f"(matchedServices={matched_services!r}, totalServices={total_services!r})"
            )
        if not isinstance(total_services, int) or total_services <= 0:
            errors.append(f"{args.env}: fleet totalServices must be > 0 (got {total_services!r})")
        else:
            if up_services != total_services:
                errors.append(
                    f"{args.env}: fleet upServices ({up_services!r}) != totalServices ({total_services!r})"
                )
            if matched_services != total_services:
                errors.append(
                    f"{args.env}: fleet matchedServices ({matched_services!r}) != totalServices ({total_services!r})"
                )
        for row in services:
            if not isinstance(row, dict):
                continue
            svc_name = str(row.get("service", "unknown"))
            svc_status = str(row.get("status", "")).lower()
            svc_ver = str(row.get("version", "")).strip()
            svc_match = row.get("versionMatch") is True
            if svc_status != "ok":
                errors.append(f"{args.env}: fleet service {svc_name} status={svc_status!r} (want 'ok')")
            if not svc_match or (fleet_version and svc_ver != fleet_version):
                errors.append(
                    f"{args.env}: fleet service {svc_name} version={svc_ver!r} "
                    f"(versionMatch={svc_match}) != fleet reference {fleet_version!r}"
                )

    # Probe web root for footer data-testid="ui-version" parity with fleet reference.
    web_status, web_headers, web_body, web_err = _http_get(root_url, args.timeout, args.insecure)
    ui_version_raw = ""
    ui_version = ""
    meta_version = ""
    ui_version_found = False
    ui_version_match = False
    web_header_version = web_headers.get("x-hugo-version", "").strip()

    if web_status != 200:
        detail = web_err or f"HTTP {web_status}"
        errors.append(f"{args.env}: GET / returned {detail}")
    else:
        parser = _UIVersionHTMLParser()
        try:
            parser.feed(web_body)
            parser.close()
        except Exception as exc:
            errors.append(f"{args.env}: failed to parse GET / HTML: {exc}")
        ui_version_found = parser.ui_version_found
        ui_version_raw = parser.ui_version_raw
        ui_version = normalize_ui_version(ui_version_raw)
        meta_version = parser.meta_version
        if not ui_version_found or not ui_version:
            errors.append(f"{args.env}: footer data-testid='ui-version' missing or empty on GET /")
        elif fleet_version:
            if ui_version == fleet_version:
                ui_version_match = True
            else:
                errors.append(
                    f"{args.env}: footer ui-version {ui_version!r} (raw {ui_version_raw!r}) "
                    f"!= fleet reference {fleet_version!r}"
                )
        if web_header_version and fleet_version and web_header_version != fleet_version:
            errors.append(
                f"{args.env}: GET / X-Hugo-Version {web_header_version!r} != fleet reference {fleet_version!r}"
            )

    result: dict[str, Any] = {
        "env": args.env,
        "base_url": base_url,
        "ok": len(errors) == 0,
        "fleet_version": fleet_version,
        "expected_version": args.expected_version or "",
        "allUp": all_up,
        "allVersionMatch": all_version_match,
        "totalServices": total_services if isinstance(total_services, int) else 0,
        "upServices": up_services if isinstance(up_services, int) else 0,
        "matchedServices": matched_services if isinstance(matched_services, int) else 0,
        "header_version": header_version,
        "ui_version_found": ui_version_found,
        "ui_version_raw": ui_version_raw,
        "ui_version": ui_version,
        "ui_version_match": ui_version_match,
        "meta_version": meta_version,
        "web_header_version": web_header_version,
        "errors": errors,
    }
    _atomic_write_json(Path(args.out), result)
    return 0 if result["ok"] else 1


def _infer_persona(case: dict[str, Any]) -> str:
    direct = str(case.get("persona", "")).strip()
    if direct:
        return direct
    for field in ("name", "id"):
        text = str(case.get(field, ""))
        match = EMAIL_RE.search(text)
        if match:
            return match.group(0)
    return "unspecified"


def _classify_case_kind(case: dict[str, Any]) -> set[str]:
    kinds: set[str] = set()
    source = str(case.get("source", "")).strip().lower()
    area = str(case.get("area", "")).strip().lower()
    cid = str(case.get("id", ""))
    name = str(case.get("name", ""))
    combined = f"{cid} {name} {area}"

    if source == "api":
        kinds.add("route")
    if source == "data":
        kinds.add("data")
    if source == "playwright" or area == "web":
        kinds.add("web")
    if _infer_persona(case) != "unspecified":
        kinds.add("persona")
    if CLICKABLE_ID_RE.search(combined) or "click" in area or "clickable" in combined.lower():
        kinds.add("clickable")
    if SCREEN_ID_RE.search(combined) or "screen" in area or "screens.spec" in combined.lower():
        kinds.add("screen")
    return kinds


def _normalize_base_url(raw: Any) -> str:
    if not isinstance(raw, str):
        return ""
    return raw.strip().rstrip("/")


def cmd_inspect_report(args: argparse.Namespace) -> int:
    env_name = args.env
    report_json_path = Path(args.report_json)
    report_html_path = Path(args.report_html)
    repo_root = Path(args.repo_root) if args.repo_root else REPO_ROOT

    errors: list[str] = []
    failing_cases: list[dict[str, Any]] = []
    report_doc: dict[str, Any] = {}
    html_text = ""

    if not report_json_path.is_file():
        errors.append(f"{env_name}: missing verification report JSON ({report_json_path})")
    else:
        try:
            loaded = json.loads(report_json_path.read_text(encoding="utf-8"))
            if not isinstance(loaded, dict):
                errors.append(f"{env_name}: verification report JSON must be an object")
            else:
                report_doc = loaded
        except Exception as exc:
            errors.append(f"{env_name}: failed to parse {report_json_path}: {exc}")

    if not report_html_path.is_file():
        errors.append(f"{env_name}: missing verification report HTML ({report_html_path})")
    else:
        try:
            html_text = report_html_path.read_text(encoding="utf-8", errors="replace")
            if not html_text.strip() or "<html" not in html_text.lower():
                errors.append(f"{env_name}: {report_html_path} is empty or not valid HTML")
        except OSError as exc:
            errors.append(f"{env_name}: failed to read {report_html_path}: {exc}")

    cases = report_doc.get("cases") if isinstance(report_doc.get("cases"), list) else []
    summary = report_doc.get("summary") if isinstance(report_doc.get("summary"), dict) else {}
    report_passed = report_doc.get("passed") is True
    report_version = str(report_doc.get("version", "")).strip()
    raw_base_url = report_doc.get("base_url")
    has_report_base_url = raw_base_url is not None and (
        not isinstance(raw_base_url, str) or raw_base_url.strip() != ""
    )
    report_base_url = _normalize_base_url(raw_base_url)
    expected_base_url = _normalize_base_url(args.expected_base_url)

    personas_seen: set[str] = set()
    screens_seen: set[str] = set()
    clickables_seen: set[str] = set()
    route_count = 0
    data_count = 0
    playwright_count = 0

    for raw_case in cases:
        if not isinstance(raw_case, dict):
            continue
        cid = str(raw_case.get("id", "")).strip() or "unknown-case"
        cname = str(raw_case.get("name", "")).strip() or cid
        source = str(raw_case.get("source", "")).strip()
        area = str(raw_case.get("area", "")).strip()
        url = str(raw_case.get("url", "")).strip()
        status = str(raw_case.get("status", "")).strip().lower()
        persona = _infer_persona(raw_case)

        if source == "playwright":
            playwright_count += 1
        elif source == "api":
            route_count += 1
        elif source == "data":
            data_count += 1

        if persona != "unspecified":
            personas_seen.add(persona)
        for m in SCREEN_ID_RE.findall(f"{cid} {cname}"):
            screens_seen.add(m)
        matched_clickable = False
        for m in CLICKABLE_ID_RE.findall(f"{cid} {cname}"):
            clickables_seen.add(m)
            matched_clickable = True
        if not matched_clickable and ("click" in cname.lower() or "click" in cid.lower() or "click" in area.lower()):
            for m in CLICKABLE_SPACE_RE.finditer(cname):
                clickables_seen.add(m.group(0))
                matched_clickable = True
        if not matched_clickable and "clickable" in _classify_case_kind(raw_case):
            clickables_seen.add(cid)

        if status not in {"pass", "skip"}:
            raw_err = str(raw_case.get("error", "")).strip()
            failing_cases.append(
                {
                    "kind": "case",
                    "environment": env_name,
                    "case_id": cid,
                    "case_name": cname,
                    "persona": persona,
                    "source": source,
                    "area": area,
                    "url": url,
                    "status": status or "unknown",
                    "error": redact_text(raw_err, scrub_emails=False),
                }
            )

    if report_doc:
        if len(cases) == 0:
            errors.append(f"{env_name}: verification report contains 0 cases")
        if not report_passed:
            if failing_cases:
                for fc in failing_cases:
                    errors.append(
                        f"{env_name}: failing case {fc['case_id']} ({fc['case_name']}) "
                        f"[persona={fc['persona']}, env={fc['environment']}]"
                    )
            else:
                errors.append(f"{env_name}: verification report passed=false (failed={summary.get('failed')!r})")
        elif failing_cases:
            for fc in failing_cases:
                errors.append(
                    f"{env_name}: case {fc['case_id']} ({fc['case_name']}) has status={fc['status']} "
                    f"[persona={fc['persona']}, env={fc['environment']}]"
                )
        if args.expected_version and report_version and report_version != args.expected_version:
            errors.append(
                f"{env_name}: verification report version {report_version!r} != expected {args.expected_version!r}"
            )
        if expected_base_url:
            if not has_report_base_url:
                errors.append(
                    f"{env_name}: verification report missing required base_url (expected {expected_base_url!r})"
                )
            elif report_base_url != expected_base_url:
                errors.append(
                    f"{env_name}: verification report base_url {report_base_url!r} != expected {expected_base_url!r}"
                )

    # Verify report.html actually renders personas, screens, clickables, and routes.
    expected_personas = load_active_seeded_personas(repo_root)
    missing_personas = [p for p in expected_personas if p not in personas_seen]
    html_missing_tokens: list[str] = []
    if html_text:
        html_plain = html.unescape(html_text)
        for p in sorted(personas_seen):
            if p not in html_plain:
                html_missing_tokens.append(f"persona:{p}")
        for s in sorted(screens_seen):
            if s not in html_plain:
                html_missing_tokens.append(f"screen:{s}")
        for ck in sorted(clickables_seen):
            if ck not in html_plain:
                html_missing_tokens.append(f"clickable:{ck}")
        api_route_ids = [
            str(c.get("id", ""))
            for c in cases
            if isinstance(c, dict) and str(c.get("source", "")) == "api" and c.get("id")
        ]
        for rid in api_route_ids:
            if rid not in html_plain:
                html_missing_tokens.append(f"route:{rid}")
        if report_version and report_version not in html_plain:
            html_missing_tokens.append(f"version:{report_version}")

    html_verified = bool(html_text) and len(html_missing_tokens) == 0

    if args.require_coverage and report_doc and len(cases) > 0:
        if expected_personas and missing_personas:
            errors.append(
                f"{env_name}: verification report missing active seeded persona(s): {', '.join(missing_personas)}"
            )
        if len(screens_seen) == 0:
            errors.append(f"{env_name}: verification report covers 0 web screens")
        if len(clickables_seen) == 0:
            errors.append(f"{env_name}: verification report covers 0 clickables")
        if route_count == 0:
            errors.append(f"{env_name}: verification report covers 0 API routes")
        if not html_verified:
            errors.append(
                f"{env_name}: verification report.html missing rendered coverage entries: "
                f"{', '.join(html_missing_tokens[:10])}"
            )

    result: dict[str, Any] = {
        "env": env_name,
        "ok": len(errors) == 0,
        "json_path": str(report_json_path),
        "html_path": str(report_html_path),
        "passed": report_passed and len(failing_cases) == 0,
        "version": report_version,
        "base_url": report_base_url,
        "expected_base_url": expected_base_url,
        "summary": {
            "total": int(summary.get("total", len(cases))),
            "passed": int(summary.get("passed", 0)),
            "failed": int(summary.get("failed", len(failing_cases))),
            "skipped": int(summary.get("skipped", 0)),
            "playwright": int(summary.get("playwright", playwright_count)),
            "api": int(summary.get("api", route_count)),
            "data": int(summary.get("data", data_count)),
        },
        "coverage": {
            "personas_expected": len(expected_personas),
            "personas_seen": sorted(personas_seen),
            "personas_missing": missing_personas,
            "screens_count": len(screens_seen),
            "clickables_count": len(clickables_seen),
            "routes_count": route_count,
            "data_count": data_count,
            "html_verified": html_verified,
            "html_missing_tokens": html_missing_tokens[:20],
        },
        "failing_cases": failing_cases,
        "errors": errors,
    }
    _atomic_write_json(Path(args.out), result)
    return 0 if result["ok"] else 1


def _read_optional_json(path_str: str | None) -> dict[str, Any] | None:
    if not path_str:
        return None
    p = Path(path_str)
    if not p.is_file():
        return None
    try:
        doc = json.loads(p.read_text(encoding="utf-8"))
        return doc if isinstance(doc, dict) else None
    except Exception:
        return None


def cmd_assemble(args: argparse.Namespace) -> int:
    steps_dir = Path(args.steps_dir)
    steps_by_env: dict[str, list[dict[str, Any]]] = {"global": [], "local": [], "dev": []}
    all_steps: list[dict[str, Any]] = []
    if steps_dir.is_dir():
        for sf in sorted(steps_dir.glob("*.json")):
            doc = _read_optional_json(str(sf))
            if doc is not None:
                all_steps.append(doc)
                senv = str(doc.get("env", "global"))
                steps_by_env.setdefault(senv, []).append(doc)

    local_fleet = _read_optional_json(args.local_fleet_json)
    local_report = _read_optional_json(args.local_report_json)
    dev_fleet = _read_optional_json(args.dev_fleet_json)
    dev_report = _read_optional_json(args.dev_report_json)

    version = (args.version or "").strip()
    version_valid = bool(FIVE_PART_VERSION_RE.match(version))

    failures: list[dict[str, Any]] = []

    if not version_valid:
        failures.append(
            {
                "kind": "version",
                "environment": "global",
                "detail": f"invalid 5-part version: {version!r}",
            }
        )

    for step in all_steps:
        if not step.get("passed"):
            failures.append(
                {
                    "kind": "step",
                    "environment": str(step.get("env", "global")),
                    "step": str(step.get("name", "unknown")),
                    "exit_code": int(step.get("exit_code", 1)),
                    "detail": str(step.get("detail") or step.get("stderr_tail") or "step failed"),
                }
            )

    def _collect_env_failures(
        env_label: str,
        fleet_doc: dict[str, Any] | None,
        report_doc: dict[str, Any] | None,
        required: bool,
    ) -> dict[str, Any]:
        env_ok = True
        if not required:
            return {
                "env": env_label,
                "status": "skipped",
                "ok": True,
                "steps": steps_by_env.get(env_label, []),
                "fleet": fleet_doc,
                "report": report_doc,
            }

        for st in steps_by_env.get(env_label, []):
            if not st.get("passed"):
                env_ok = False

        if fleet_doc is None:
            env_ok = False
            failures.append(
                {
                    "kind": "fleet",
                    "environment": env_label,
                    "detail": f"{env_label}: fleet parity check did not run",
                }
            )
        elif not fleet_doc.get("ok"):
            env_ok = False
            for ferr in fleet_doc.get("errors", []):
                failures.append(
                    {
                        "kind": "fleet",
                        "environment": env_label,
                        "detail": str(ferr),
                    }
                )

        if report_doc is None:
            env_ok = False
            failures.append(
                {
                    "kind": "report",
                    "environment": env_label,
                    "detail": f"{env_label}: verification report inspection did not run",
                }
            )
        else:
            for fc in report_doc.get("failing_cases", []):
                env_ok = False
                failures.append(fc)
            if not report_doc.get("ok"):
                env_ok = False
                recorded_case_ids = {
                    str(fc.get("case_id", "")) for fc in report_doc.get("failing_cases", [])
                }
                for rerr in report_doc.get("errors", []):
                    if not any(cid and cid in str(rerr) for cid in recorded_case_ids):
                        failures.append(
                            {
                                "kind": "report",
                                "environment": env_label,
                                "detail": str(rerr),
                            }
                        )

        return {
            "env": env_label,
            "status": "pass" if env_ok else "fail",
            "ok": env_ok,
            "steps": steps_by_env.get(env_label, []),
            "fleet": fleet_doc,
            "report": report_doc,
        }

    local_env_summary = _collect_env_failures("local", local_fleet, local_report, required=True)
    cloud_required = not bool(args.local_only)
    dev_env_summary = _collect_env_failures(
        args.dev_env, dev_fleet, dev_report, required=cloud_required
    )

    overall_ok = len(failures) == 0 and version_valid and local_env_summary["ok"] and (
        (not cloud_required) or dev_env_summary["ok"]
    )

    out_payload: dict[str, Any] = {
        "gate": GATE_ID,
        "id": GATE_ID,
        "ticket": TICKET_ID,
        "schema_version": "1.0",
        "generated_at": datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "version": version,
        "commit": (args.commit or "").strip(),
        "scope": "local-only" if args.local_only else "local-and-cloud",
        "cloud_verified": bool(cloud_required and dev_env_summary["ok"]),
        "ok": overall_ok,
        "status": "pass" if overall_ok else "fail",
        "environments": {
            "local": local_env_summary,
            args.dev_env: dev_env_summary,
        },
        "artifacts": {
            "local_report_json": str(args.local_report_json_rel or "verification/report.json"),
            "local_report_html": str(args.local_report_html_rel or "verification/report.html"),
            "dev_report_json": str(args.dev_report_json_rel or ""),
            "dev_report_html": str(args.dev_report_html_rel or ""),
            "test_all_summary": str(args.test_all_summary_rel or ""),
        },
        "failures": failures,
    }

    _atomic_write_json(Path(args.out), out_payload)

    _emit_structured_log(
        bool(args.log_json),
        "info" if overall_ok else "error",
        "pass" if overall_ok else "fail",
        version,
        {
            "scope": out_payload["scope"],
            "cloud_verified": out_payload["cloud_verified"],
            "failure_count": len(failures),
            "out": str(args.out),
        },
    )

    if overall_ok:
        sys.stdout.write(
            f"[gverify] PASS gate={GATE_ID} version={version} scope={out_payload['scope']} out={args.out}\n"
        )
        return 0

    sys.stderr.write(
        f"[gverify] FAIL gate={GATE_ID} version={version} scope={out_payload['scope']} failures={len(failures)}\n"
    )
    for item in failures:
        if item.get("kind") == "case":
            sys.stderr.write(
                f"  - env={item.get('environment')} case={item.get('case_id')} "
                f"({item.get('case_name')}) persona={item.get('persona')} "
                f"error={item.get('error')}\n"
            )
        else:
            sys.stderr.write(
                f"  - env={item.get('environment')} kind={item.get('kind')} detail={item.get('detail')}\n"
            )
    return 1


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(prog="gate.py", description="Gate G-VERIFY helper CLI")
    sub = parser.add_subparsers(dest="cmd", required=True)

    p_step = sub.add_parser("record-step", help="Write one step outcome JSON file")
    p_step.add_argument("--name", required=True)
    p_step.add_argument("--env", default="global")
    p_step.add_argument("--exit-code", type=int, required=True)
    p_step.add_argument("--duration-ms", type=int, default=0)
    p_step.add_argument("--skipped", action="store_true")
    p_step.add_argument("--detail", default="")
    p_step.add_argument("--stdout-file", default="")
    p_step.add_argument("--stderr-file", default="")
    p_step.add_argument("--out", required=True)
    p_step.set_defaults(func=cmd_record_step)

    p_fleet = sub.add_parser("probe-fleet", help="Probe fleet health and footer ui-version")
    p_fleet.add_argument("--env", required=True)
    p_fleet.add_argument("--base-url", required=True)
    p_fleet.add_argument("--expected-version", default="")
    p_fleet.add_argument("--timeout", type=float, default=15.0)
    p_fleet.add_argument("--insecure", action="store_true")
    p_fleet.add_argument("--out", required=True)
    p_fleet.set_defaults(func=cmd_probe_fleet)

    p_rep = sub.add_parser("inspect-report", help="Inspect verification/report.{json,html}")
    p_rep.add_argument("--env", required=True)
    p_rep.add_argument("--report-json", required=True)
    p_rep.add_argument("--report-html", required=True)
    p_rep.add_argument("--repo-root", default=str(REPO_ROOT))
    p_rep.add_argument("--expected-version", default="")
    p_rep.add_argument("--expected-base-url", default="")
    p_rep.add_argument("--require-coverage", action="store_true")
    p_rep.add_argument("--out", required=True)
    p_rep.set_defaults(func=cmd_inspect_report)

    p_asm = sub.add_parser("assemble", help="Assemble atomic gates/G-VERIFY.json")
    p_asm.add_argument("--steps-dir", required=True)
    p_asm.add_argument("--version", required=True)
    p_asm.add_argument("--commit", default="")
    p_asm.add_argument("--dev-env", default="dev")
    p_asm.add_argument("--local-only", action="store_true")
    p_asm.add_argument("--local-fleet-json", default="")
    p_asm.add_argument("--local-report-json", default="")
    p_asm.add_argument("--dev-fleet-json", default="")
    p_asm.add_argument("--dev-report-json", default="")
    p_asm.add_argument("--local-report-json-rel", default="verification/report.json")
    p_asm.add_argument("--local-report-html-rel", default="verification/report.html")
    p_asm.add_argument("--dev-report-json-rel", default="")
    p_asm.add_argument("--dev-report-html-rel", default="")
    p_asm.add_argument("--test-all-summary-rel", default="")
    p_asm.add_argument("--log-json", action="store_true")
    p_asm.add_argument("--out", required=True)
    p_asm.set_defaults(func=cmd_assemble)

    return parser


def main(argv: list[str] | None = None) -> int:
    parser = build_parser()
    args = parser.parse_args(argv)
    return int(args.func(args))


if __name__ == "__main__":
    raise SystemExit(main())

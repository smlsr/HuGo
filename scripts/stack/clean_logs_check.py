#!/usr/bin/env python3
"""Fail when recent HuGo logs contain unexpected WARN/ERROR records.

The checker is intentionally conservative:
- local/default: inspects Docker Compose logs plus `.local/otel/logs.jsonl`
- cloud envs: inspects Google Cloud Logging when `gcloud` and a project are available
- allowlist patterns come from `--allow` flags and `CLEAN_LOGS_ALLOWLIST`
"""

from __future__ import annotations

import argparse
import datetime as dt
import json
import os
import re
import subprocess
import sys
from dataclasses import dataclass
from pathlib import Path
from typing import Iterable


REPO_ROOT = Path(__file__).resolve().parents[2]
STACK_ENV_FILE = REPO_ROOT / "config" / "local.env"
STACK_COMPOSE_FILE = REPO_ROOT / "deploy" / "compose" / "core" / "compose.yaml"
STACK_PREFLIGHT = REPO_ROOT / "deploy" / "compose" / "core" / "preflight.sh"
OTEL_LOG_FILE = REPO_ROOT / ".local" / "otel" / "logs.jsonl"


@dataclass(frozen=True)
class Record:
    source: str
    severity: str
    message: str
    raw: str


def parse_args() -> argparse.Namespace:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--env", default=os.environ.get("ENV") or os.environ.get("HUGO_ENV") or "local")
    parser.add_argument(
        "--since-seconds",
        type=int,
        default=int(os.environ.get("CLEAN_LOGS_SINCE_SECONDS", "900")),
        help="Lookback window for log inspection",
    )
    parser.add_argument("--project", default=os.environ.get("OTEL_GCP_PROJECT_ID") or os.environ.get("VERTEX_PROJECT_ID"))
    parser.add_argument("--allow", action="append", default=[], help="Regex for an accepted WARN/ERROR signature")
    parser.add_argument("--json", action="store_true", help="Emit machine-readable summary")
    parser.add_argument("--selftest", action="store_true", help="Run parser self-tests and exit")
    parser.add_argument("--max-report", type=int, default=20, help="Maximum findings to print")
    return parser.parse_args()


def read_allowlist(extra: Iterable[str]) -> list[re.Pattern[str]]:
    patterns: list[str] = [value for value in extra if value.strip()]
    env_value = os.environ.get("CLEAN_LOGS_ALLOWLIST", "")
    for line in env_value.splitlines():
        line = line.strip()
        if line and not line.startswith("#"):
            patterns.append(line)
    return [re.compile(pattern, re.IGNORECASE) for pattern in patterns]


def run(cmd: list[str], env: dict[str, str] | None = None, timeout: int = 30) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        cmd,
        cwd=str(REPO_ROOT),
        env=env,
        text=True,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        timeout=timeout,
        check=False,
    )


def normalize_severity(value: object) -> str | None:
    if value is None:
        return None
    text = str(value).strip().lower()
    if not text:
        return None
    if text.startswith("warn"):
        return "WARN"
    if text.startswith(("err", "fatal", "panic", "crit")):
        return "ERROR"
    return None


def extract_mapping_record(source: str, payload: dict[str, object], raw: str) -> Record | None:
    severity = None
    for key in ("severity", "severity_text", "level", "lvl"):
        severity = normalize_severity(payload.get(key))
        if severity:
            break
    if not severity and isinstance(payload.get("jsonPayload"), dict):
        severity = normalize_severity(payload["jsonPayload"].get("level"))  # type: ignore[index]
    if not severity:
        return None

    message = None
    for key in ("msg", "message", "textPayload", "body", "detail"):
        value = payload.get(key)
        if isinstance(value, str) and value.strip():
            message = value.strip()
            break
    if message is None and isinstance(payload.get("jsonPayload"), dict):
        nested = payload["jsonPayload"]  # type: ignore[assignment]
        for key in ("msg", "message", "body", "detail"):
            value = nested.get(key)  # type: ignore[attr-defined]
            if isinstance(value, str) and value.strip():
                message = value.strip()
                break
    if message is None:
        message = raw.strip()
    return Record(source=source, severity=severity, message=message, raw=raw.strip())


def parse_line_record(source: str, line: str) -> Record | None:
    line = line.rstrip()
    json_start = line.find("{")
    if json_start >= 0:
        try:
            payload = json.loads(line[json_start:])
        except json.JSONDecodeError:
            payload = None
        if isinstance(payload, dict):
            record = extract_mapping_record(source, payload, line)
            if record:
                return record
    match = re.search(r"\b(ERROR|ERR|WARN|WARNING|FATAL|PANIC|CRITICAL)\b", line, re.IGNORECASE)
    if not match:
        return None
    severity = normalize_severity(match.group(1))
    if not severity:
        return None
    return Record(source=source, severity=severity, message=line.strip(), raw=line.strip())


def collect_docker_records(since_seconds: int) -> tuple[list[Record], int]:
    services_index = run(["bash", str(STACK_PREFLIGHT), "render-includes", str(REPO_ROOT)])
    if services_index.returncode != 0:
        raise RuntimeError(f"compose include render failed: {services_index.stderr.strip() or services_index.stdout.strip()}")
    routes_dir = run(["bash", str(STACK_PREFLIGHT), "routes-dir", str(REPO_ROOT)])
    if routes_dir.returncode != 0:
        raise RuntimeError(f"compose routes-dir failed: {routes_dir.stderr.strip() or routes_dir.stdout.strip()}")

    env = os.environ.copy()
    env["HUGO_SERVICES_INDEX"] = services_index.stdout.strip()
    env["HUGO_ROUTES_DIR"] = routes_dir.stdout.strip()
    cmd = ["docker", "compose"]
    if STACK_ENV_FILE.exists():
        cmd += ["--env-file", str(STACK_ENV_FILE)]
    cmd += ["-f", str(STACK_COMPOSE_FILE), "logs", "--no-color", "--timestamps", "--since", f"{since_seconds}s"]
    result = run(cmd, env=env, timeout=60)
    if result.returncode != 0:
        raise RuntimeError(result.stderr.strip() or result.stdout.strip() or "docker compose logs failed")

    records: list[Record] = []
    scanned = 0
    for line in result.stdout.splitlines():
        if not line.strip():
            continue
        scanned += 1
        service = "docker"
        rest = line
        if "|" in line:
            left, right = line.split("|", 1)
            if left.strip():
                service = f"docker:{left.strip()}"
            rest = right.strip()
        record = parse_line_record(service, rest)
        if record:
            records.append(record)
    return records, scanned


def collect_otel_file_records() -> tuple[list[Record], int]:
    if not OTEL_LOG_FILE.exists():
        return [], 0
    records: list[Record] = []
    scanned = 0
    for line in OTEL_LOG_FILE.read_text().splitlines():
        if not line.strip():
            continue
        scanned += 1
        try:
            payload = json.loads(line)
        except json.JSONDecodeError:
            continue
        if not isinstance(payload, dict):
            continue
        record = extract_mapping_record("otel:file", payload, line)
        if record:
            records.append(record)
    return records, scanned


def keep_cloud_entry(entry: dict[str, object]) -> bool:
    resource = entry.get("resource")
    labels = resource.get("labels", {}) if isinstance(resource, dict) else {}
    container_name = ""
    namespace_name = ""
    if isinstance(labels, dict):
        container_name = str(labels.get("container_name", ""))
        namespace_name = str(labels.get("namespace_name", ""))
    json_payload = entry.get("jsonPayload", {})
    service = json_payload.get("service", "") if isinstance(json_payload, dict) else ""
    text_payload = str(entry.get("textPayload", ""))
    return (
        container_name.startswith("hugo")
        or namespace_name in {"hugo", "hugo-system"}
        or str(service).startswith("hugo")
        or "hugo" in text_payload.lower()
    )


def collect_gcp_records(project: str, since_seconds: int) -> tuple[list[Record], int]:
    if not project:
        raise RuntimeError("cloud clean-log check requires --project or OTEL_GCP_PROJECT_ID")
    since = (dt.datetime.now(dt.timezone.utc) - dt.timedelta(seconds=since_seconds)).strftime("%Y-%m-%dT%H:%M:%SZ")
    filter_expr = f'timestamp>="{since}" AND severity>=WARNING'
    cmd = [
        "gcloud",
        "logging",
        "read",
        filter_expr,
        f"--project={project}",
        "--limit=200",
        "--format=json",
    ]
    result = run(cmd, timeout=60)
    if result.returncode != 0:
        raise RuntimeError(result.stderr.strip() or result.stdout.strip() or "gcloud logging read failed")
    try:
        payload = json.loads(result.stdout or "[]")
    except json.JSONDecodeError as exc:
        raise RuntimeError(f"gcloud logging output was not valid JSON: {exc}") from exc
    if not isinstance(payload, list):
        raise RuntimeError("gcloud logging output was not a JSON array")
    records: list[Record] = []
    scanned = 0
    for entry in payload:
        if not isinstance(entry, dict) or not keep_cloud_entry(entry):
            continue
        scanned += 1
        severity = normalize_severity(entry.get("severity"))
        if not severity:
            continue
        json_payload = entry.get("jsonPayload")
        message = ""
        if isinstance(json_payload, dict):
            for key in ("message", "msg", "detail", "body"):
                value = json_payload.get(key)
                if isinstance(value, str) and value.strip():
                    message = value.strip()
                    break
        if not message:
            message = str(entry.get("textPayload", "")).strip() or json.dumps(entry, sort_keys=True)
        records.append(Record(source="gcp:logging", severity=severity, message=message, raw=message))
    return records, scanned


def unexpected_findings(records: Iterable[Record], allowlist: list[re.Pattern[str]]) -> list[Record]:
    findings: list[Record] = []
    seen: set[tuple[str, str, str]] = set()
    for record in records:
        haystack = f"{record.source} {record.severity} {record.message}"
        if any(pattern.search(haystack) for pattern in allowlist):
            continue
        key = (record.source, record.severity, record.message)
        if key in seen:
            continue
        seen.add(key)
        findings.append(record)
    return findings


def run_selftest() -> int:
    samples = [
        parse_line_record("docker:hugo-cloud-api", '{"level":"warn","msg":"cache warming"}'),
        parse_line_record("docker:hugo-cloud-api", '2026-12-12T16:00:00Z ERROR boom'),
        extract_mapping_record(
            "gcp:logging",
            {"severity": "WARNING", "jsonPayload": {"service": "hugo-web", "message": "edge drift"}},
            '{"severity":"WARNING"}',
        ),
    ]
    assert samples[0] and samples[0].severity == "WARN"
    assert samples[1] and samples[1].severity == "ERROR"
    assert samples[2] and samples[2].message == "edge drift"
    allowlist = read_allowlist([r"cache warming"])
    findings = unexpected_findings([samples[0], samples[1]], allowlist)  # type: ignore[list-item]
    assert len(findings) == 1 and findings[0].severity == "ERROR"
    print("selftest: ok")
    return 0


def main() -> int:
    args = parse_args()
    if args.selftest:
        return run_selftest()

    allowlist = read_allowlist(args.allow)
    records: list[Record] = []
    scanned = 0
    sources: list[str] = []
    env_name = str(args.env or "local").lower()

    try:
        if env_name == "local":
            docker_records, docker_scanned = collect_docker_records(args.since_seconds)
            otel_records, otel_scanned = collect_otel_file_records()
            records.extend(docker_records)
            records.extend(otel_records)
            scanned += docker_scanned + otel_scanned
            sources.extend(["docker-compose", ".local/otel/logs.jsonl"])
        else:
            gcp_records, gcp_scanned = collect_gcp_records(str(args.project or ""), args.since_seconds)
            records.extend(gcp_records)
            scanned += gcp_scanned
            sources.append(f"gcp:{args.project}")
    except (RuntimeError, subprocess.TimeoutExpired) as exc:
        summary = {"ok": False, "error": str(exc), "scanned": scanned, "sources": sources}
        if args.json:
            print(json.dumps(summary, indent=2))
        else:
            print(f"clean-log check failed: {exc}", file=sys.stderr)
        return 2

    findings = unexpected_findings(records, allowlist)
    summary = {
        "ok": not findings,
        "scanned": scanned,
        "sources": sources,
        "unexpected": [
            {"source": item.source, "severity": item.severity, "message": item.message}
            for item in findings[: args.max_report]
        ],
        "truncated": max(0, len(findings) - args.max_report),
    }
    if args.json:
        print(json.dumps(summary, indent=2))
    elif findings:
        print(
            f"unexpected WARN/ERROR records found ({len(findings)} of {scanned} scanned records from {', '.join(sources)}):",
            file=sys.stderr,
        )
        for item in findings[: args.max_report]:
            print(f"- [{item.source}] {item.severity}: {item.message}", file=sys.stderr)
        if len(findings) > args.max_report:
            print(f"- ... {len(findings) - args.max_report} more", file=sys.stderr)
    else:
        print(f"clean logs OK: scanned {scanned} records from {', '.join(sources)}")
    return 0 if not findings else 1


if __name__ == "__main__":
    sys.exit(main())

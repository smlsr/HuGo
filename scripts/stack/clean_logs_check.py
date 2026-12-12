#!/usr/bin/env python3
"""Fail when recent HuGo logs contain unexpected WARN/ERROR records.

The checker is intentionally conservative:
- local/default: inspects Docker Compose logs plus `.local/otel/logs.jsonl`
  (both OTLP ProtoJSON `LogsData` envelopes and flat JSON log lines)
- cloud envs: inspects Google Cloud Logging when `gcloud` (`GCLOUD_BIN`) and a project are available
- allowlist patterns come from `--allow` flags and `CLEAN_LOGS_ALLOWLIST`
"""

from __future__ import annotations

import argparse
import datetime as dt
import json
import os
import re
import stat
import subprocess
import sys
import tempfile
import time
from collections.abc import Iterable, Mapping
from dataclasses import dataclass
from pathlib import Path


REPO_ROOT = Path(__file__).resolve().parents[2]
STACK_ENV_FILE = REPO_ROOT / "config" / "local.env"
STACK_COMPOSE_FILE = REPO_ROOT / "deploy" / "compose" / "core" / "compose.yaml"
STACK_PREFLIGHT = REPO_ROOT / "deploy" / "compose" / "core" / "preflight.sh"
OTEL_LOG_FILE = REPO_ROOT / ".local" / "otel" / "logs.jsonl"

GCP_PROJECT_ENV_VARS = (
    "OTEL_GCP_PROJECT_ID",
    "PROJECT",
    "GCP_PROJECT",
    "GCP_PROJECT_ID",
    "GCP_CI_PROJECT_ID",
    "GOOGLE_CLOUD_PROJECT",
    "CLOUDSDK_CORE_PROJECT",
    "PROJECT_ID",
    "VERTEX_PROJECT_ID",
)
GCP_LOG_LIMIT = 500
CLOUD_CONTEXT_SCRIPT = REPO_ROOT / "scripts" / "ready" / "cloud_context.py"

EXPLICIT_NON_PROBLEM_LEVELS = (
    "info",
    "debug",
    "dbg",
    "trace",
    "trc",
    "notice",
    "verbose",
    "silly",
    "ok",
    "fine",
    "finer",
    "finest",
)

PLAIN_TEXT_SEVERITY_RE = re.compile(r"\b(ERROR|ERR|WARN|WARNING|FATAL|PANIC|CRITICAL)\b", re.IGNORECASE)

_ANSI_RE = re.compile(r"\x1b\[[0-9;]*[a-zA-Z]")
_BEARER_RE = re.compile(r"(?i)\bBearer\s+[A-Za-z0-9._~+/=-]+")
_JWT_RE = re.compile(r"\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b")


@dataclass(frozen=True)
class Record:
    source: str
    severity: str
    message: str
    raw: str


@dataclass(frozen=True)
class CloudContext:
    project: str = ""
    impersonate_sa: str = ""
    impersonate_disabled: bool = False


def _query_cloud_context(
    target_env: str,
    environ: Mapping[str, str],
    repo_root: Path,
    anchor_project: str = "",
) -> CloudContext:
    env_norm = target_env.strip().lower()
    root = repo_root.resolve()
    sub_env = dict(environ)
    if "PATH" not in sub_env and "PATH" in os.environ:
        sub_env["PATH"] = os.environ["PATH"]
    if anchor_project and not sub_env.get("PROJECT", "").strip():
        sub_env["PROJECT"] = anchor_project

    raw_env_file = sub_env.get("HUGO_ENV_FILE", "").strip() or sub_env.get("ENV_FILE", "").strip()
    if raw_env_file:
        env_file = str(Path(raw_env_file).expanduser().resolve())
    else:
        candidate = root / "config" / f"{env_norm}.env"
        env_file = str(candidate.resolve()) if candidate.is_file() else ""

    project = anchor_project
    impersonate_sa = ""
    impersonate_disabled = False

    script = root / "scripts" / "ready" / "cloud_context.py"
    if not script.is_file():
        script = CLOUD_CONTEXT_SCRIPT
    if script.is_file():
        cmd = [sys.executable, str(script.resolve()), str(root), env_norm]
        if env_file:
            cmd.append(env_file)
        try:
            proc = subprocess.run(
                cmd,
                cwd=str(root),
                env=sub_env,
                text=True,
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
                timeout=20,
                check=False,
            )
            if proc.returncode == 0 and proc.stdout.strip():
                ctx = json.loads(proc.stdout)
                if isinstance(ctx, dict):
                    ctx_project = str(ctx.get("project") or "").strip()
                    if not project and ctx_project:
                        project = ctx_project
                    impersonate_disabled = bool(ctx.get("impersonate_disabled"))
                    if not impersonate_disabled:
                        impersonate_sa = str(ctx.get("impersonate_sa") or "").strip()
        except (OSError, ValueError, subprocess.TimeoutExpired):
            pass

    if not project and sub_env.get("READY_SKIP_GCLOUD_CONFIG", "0") != "1":
        gcloud_bin = resolve_gcloud_bin(sub_env)
        try:
            proc = subprocess.run(
                [gcloud_bin, "config", "get-value", "project"],
                cwd=str(root),
                env=sub_env,
                text=True,
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
                timeout=5,
                check=False,
            )
            val = proc.stdout.strip()
            if proc.returncode == 0 and val and val != "(unset)":
                project = val
        except (OSError, subprocess.TimeoutExpired):
            pass

    return CloudContext(
        project=project,
        impersonate_sa="" if impersonate_disabled else impersonate_sa,
        impersonate_disabled=impersonate_disabled,
    )


def resolve_cloud_context(
    explicit: str | None = None,
    env: Mapping[str, str] | None = None,
    *,
    target_env: str = "local",
    repo_root: Path | None = None,
    allow_cloud_context: bool = True,
) -> CloudContext:
    environ = os.environ if env is None else env
    env_norm = (target_env or "local").strip().lower()
    project = explicit.strip() if explicit and explicit.strip() else ""
    if not project:
        for key in GCP_PROJECT_ENV_VARS:
            value = environ.get(key, "").strip()
            if value:
                project = value
                break
    if allow_cloud_context and env_norm and env_norm != "local":
        root = (REPO_ROOT if repo_root is None else Path(repo_root)).resolve()
        return _query_cloud_context(env_norm, environ, root, anchor_project=project)
    return CloudContext(project=project)


def resolve_gcp_project(
    explicit: str | None = None,
    env: Mapping[str, str] | None = None,
    *,
    target_env: str = "local",
    repo_root: Path | None = None,
    allow_cloud_context: bool = True,
) -> str:
    return resolve_cloud_context(
        explicit,
        env,
        target_env=target_env,
        repo_root=repo_root,
        allow_cloud_context=allow_cloud_context,
    ).project


def resolve_gcloud_bin(env: Mapping[str, str] | None = None) -> str:
    environ = os.environ if env is None else env
    value = environ.get("GCLOUD_BIN", "").strip()
    return value or "gcloud"


def parse_args(argv: list[str] | None = None) -> argparse.Namespace:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--env", default=os.environ.get("ENV") or os.environ.get("HUGO_ENV") or "local")
    parser.add_argument(
        "--since-seconds",
        type=int,
        default=int(os.environ.get("CLEAN_LOGS_SINCE_SECONDS", "900")),
        help="Lookback window for log inspection",
    )
    parser.add_argument("--project", default=None, help="GCP project ID for cloud logging checks")
    parser.add_argument("--allow", action="append", default=[], help="Regex for an accepted WARN/ERROR signature")
    parser.add_argument("--json", action="store_true", help="Emit machine-readable summary")
    parser.add_argument("--selftest", action="store_true", help="Run parser self-tests and exit")
    parser.add_argument("--max-report", type=int, default=20, help="Maximum findings to print")
    parser.add_argument(
        "--verify-report",
        default="",
        help="Optional verification/report.json path to patch with passed=false and a clean-logs failure on non-zero exit",
    )
    return parser.parse_args(argv)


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


def classify_severity_text(value: object) -> tuple[str | None, bool]:
    """Return (problem_severity, has_explicit_level) for text severity/level tokens."""
    if value is None or isinstance(value, bool):
        return None, False
    text = str(value).strip().lower()
    if not text:
        return None, False
    if text.startswith("severity_number_"):
        text = text[len("severity_number_") :]
    if text.startswith("warn"):
        return "WARN", True
    if text.startswith(("err", "fatal", "panic", "crit", "alert", "emerg")):
        return "ERROR", True
    if text.startswith(EXPLICIT_NON_PROBLEM_LEVELS):
        return None, True
    return None, False


def classify_otlp_severity_number(value: object) -> tuple[str | None, bool]:
    """Classify OTLP SeverityNumber (1..24 int/digit string or SEVERITY_NUMBER_* enum)."""
    if value is None or isinstance(value, bool):
        return None, False
    if isinstance(value, int):
        num = value
    elif isinstance(value, str):
        raw = value.strip()
        if not raw:
            return None, False
        if raw.upper().startswith("SEVERITY_NUMBER_"):
            suffix = raw[len("SEVERITY_NUMBER_") :].lower()
            if suffix == "unspecified":
                return None, False
            return classify_severity_text(suffix)
        if not raw.isdigit():
            return None, False
        num = int(raw)
    else:
        return None, False
    if num <= 0:
        return None, False
    if num >= 17:
        return "ERROR", True
    if num >= 13:
        return "WARN", True
    return None, True


def normalize_severity(value: object) -> str | None:
    severity, _ = classify_severity_text(value)
    return severity


def classify_plain_text_severity(text: str) -> str | None:
    match = PLAIN_TEXT_SEVERITY_RE.search(text)
    if not match:
        return None
    return normalize_severity(match.group(1))


def classify_mapping_severity(payload: Mapping[str, object]) -> tuple[str | None, bool]:
    """Inspect a structured log mapping for severity/level fields."""
    saw_explicit_non_problem = False

    for key in ("severityNumber", "severity_number"):
        if key in payload:
            sev, explicit = classify_otlp_severity_number(payload.get(key))
            if sev:
                return sev, True
            if explicit:
                saw_explicit_non_problem = True

    for key in ("severity", "severityText", "severity_text", "level", "lvl"):
        if key in payload:
            sev, explicit = classify_severity_text(payload.get(key))
            if sev:
                return sev, True
            if explicit:
                saw_explicit_non_problem = True

    nested = payload.get("jsonPayload")
    if isinstance(nested, dict):
        for key in ("severityNumber", "severity_number"):
            if key in nested:
                sev, explicit = classify_otlp_severity_number(nested.get(key))
                if sev:
                    return sev, True
                if explicit:
                    saw_explicit_non_problem = True
        for key in ("severity", "severityText", "severity_text", "level", "lvl"):
            if key in nested:
                sev, explicit = classify_severity_text(nested.get(key))
                if sev:
                    return sev, True
                if explicit:
                    saw_explicit_non_problem = True

    return None, saw_explicit_non_problem


def _extract_any_value(val: object) -> object:
    if not isinstance(val, dict):
        return val
    for key in ("stringValue", "intValue", "doubleValue", "boolValue", "bytesValue"):
        if key in val:
            return val[key]
    if "arrayValue" in val and isinstance(val["arrayValue"], dict):
        items = val["arrayValue"].get("values")
        if isinstance(items, list):
            return [_extract_any_value(item) for item in items]
    if "kvlistValue" in val and isinstance(val["kvlistValue"], dict):
        pairs = val["kvlistValue"].get("values")
        if isinstance(pairs, list):
            return _otlp_attrs_to_dict(pairs)
    return val


def _otlp_attrs_to_dict(attrs: object) -> dict[str, object]:
    out: dict[str, object] = {}
    if not isinstance(attrs, list):
        return out
    for item in attrs:
        if isinstance(item, dict) and isinstance(item.get("key"), str):
            out[item["key"]] = _extract_any_value(item.get("value"))
    return out


def parse_timestamp(value: object) -> dt.datetime | None:
    if value is None or isinstance(value, bool):
        return None
    if isinstance(value, int):
        if value <= 0:
            return None
        if value >= 10**17:
            secs = value / 1_000_000_000
        elif value >= 10**14:
            secs = value / 1_000_000
        elif value >= 10**11:
            secs = value / 1_000
        else:
            secs = float(value)
        try:
            return dt.datetime.fromtimestamp(secs, tz=dt.timezone.utc)
        except (OverflowError, OSError, ValueError):
            return None
    if isinstance(value, float):
        if value <= 0:
            return None
        if value >= 1e17:
            secs = value / 1e9
        elif value >= 1e14:
            secs = value / 1e6
        elif value >= 1e11:
            secs = value / 1e3
        else:
            secs = value
        try:
            return dt.datetime.fromtimestamp(secs, tz=dt.timezone.utc)
        except (OverflowError, OSError, ValueError):
            return None
    if isinstance(value, str):
        raw = value.strip()
        if not raw:
            return None
        if re.fullmatch(r"\d+", raw):
            return parse_timestamp(int(raw))
        if re.fullmatch(r"\d+\.\d+", raw):
            return parse_timestamp(float(raw))
        iso = raw[:-1] + "+00:00" if raw.endswith(("Z", "z")) else raw
        try:
            parsed = dt.datetime.fromisoformat(iso)
        except ValueError:
            return None
        if parsed.tzinfo is None:
            parsed = parsed.replace(tzinfo=dt.timezone.utc)
        return parsed.astimezone(dt.timezone.utc)
    return None


def extract_record_timestamp(mapping: Mapping[str, object]) -> dt.datetime | None:
    for key in ("timeUnixNano", "observedTimeUnixNano", "ts", "timestamp", "time", "@timestamp"):
        if key in mapping:
            parsed = parse_timestamp(mapping.get(key))
            if parsed is not None:
                return parsed
    return None


def _extract_otlp_text_message(log_record: Mapping[str, object], attrs: Mapping[str, object]) -> str | None:
    """Return the human text message field from an OTLP LogRecord, or None if absent."""
    body_val = _extract_any_value(log_record.get("body"))
    if isinstance(body_val, str) and body_val.strip():
        return body_val.strip()
    if isinstance(body_val, dict):
        for key in ("msg", "message", "detail"):
            candidate = body_val.get(key)
            if isinstance(candidate, str) and candidate.strip():
                return candidate.strip()
    for key in ("msg", "message", "detail", "body"):
        candidate = attrs.get(key)
        if isinstance(candidate, str) and candidate.strip():
            return candidate.strip()
    return None


def _extract_otlp_log_message(log_record: Mapping[str, object], attrs: Mapping[str, object]) -> str:
    text_msg = _extract_otlp_text_message(log_record, attrs)
    if text_msg:
        return text_msg
    body_val = _extract_any_value(log_record.get("body"))
    if isinstance(body_val, dict):
        err_val = body_val.get("error")
        if isinstance(err_val, str) and err_val.strip():
            return err_val.strip()
        if body_val:
            return json.dumps(body_val, sort_keys=True)
    elif body_val is not None:
        text = str(body_val).strip()
        if text:
            return text
    err_attr = attrs.get("error")
    if isinstance(err_attr, str) and err_attr.strip():
        return err_attr.strip()
    return json.dumps(log_record, sort_keys=True)


def extract_otlp_log_records(
    payload: Mapping[str, object],
    default_source: str = "otel:file",
    cutoff: dt.datetime | None = None,
) -> tuple[list[Record], int]:
    """Parse OTLP ProtoJSON `LogsData` (`resourceLogs[].scopeLogs[].logRecords[]`)."""
    records: list[Record] = []
    scanned = 0
    resource_logs = payload.get("resourceLogs")
    if not isinstance(resource_logs, list):
        return records, scanned

    for rl in resource_logs:
        if not isinstance(rl, dict):
            continue
        resource = rl.get("resource")
        res_attrs = _otlp_attrs_to_dict(resource.get("attributes")) if isinstance(resource, dict) else {}
        svc_name = str(res_attrs.get("service.name") or "").strip()
        source = f"otel:{svc_name}" if svc_name else default_source

        scope_logs = rl.get("scopeLogs")
        if not isinstance(scope_logs, list):
            continue
        for sl in scope_logs:
            if not isinstance(sl, dict):
                continue
            log_records = sl.get("logRecords")
            if not isinstance(log_records, list):
                continue
            for lr in log_records:
                if not isinstance(lr, dict):
                    continue
                ts = extract_record_timestamp(lr)
                if cutoff is not None and ts is not None and ts < cutoff:
                    continue
                scanned += 1
                attrs = _otlp_attrs_to_dict(lr.get("attributes"))
                severity, explicit = classify_mapping_severity(lr)
                if not severity and not explicit:
                    severity, explicit = classify_mapping_severity(attrs)
                if not severity and not explicit:
                    text_msg = _extract_otlp_text_message(lr, attrs)
                    if not text_msg:
                        continue
                    severity = classify_plain_text_severity(text_msg)
                    if not severity:
                        continue
                    message = text_msg
                else:
                    if not severity:
                        continue
                    message = _extract_otlp_log_message(lr, attrs)
                raw_str = json.dumps(lr, sort_keys=True)
                records.append(Record(source=source, severity=severity, message=message, raw=raw_str))
    return records, scanned


def _extract_mapping_text_message(payload: Mapping[str, object]) -> str | None:
    """Return the human text message field from a structured JSON log mapping, or None if absent."""
    for key in ("msg", "message", "textPayload", "body", "detail"):
        value = payload.get(key)
        if key == "body" and isinstance(value, dict):
            value = _extract_any_value(value)
            if isinstance(value, dict):
                for sub_key in ("msg", "message", "detail"):
                    sub_val = value.get(sub_key)
                    if isinstance(sub_val, str) and sub_val.strip():
                        return sub_val.strip()
                continue
        if isinstance(value, str) and value.strip():
            return value.strip()
    nested = payload.get("jsonPayload")
    if isinstance(nested, dict):
        for key in ("msg", "message", "body", "detail"):
            value = nested.get(key)
            if isinstance(value, str) and value.strip():
                return value.strip()
    return None


def _extract_mapping_message(payload: Mapping[str, object], raw: str) -> str:
    return _extract_mapping_text_message(payload) or raw.strip()


def extract_mapping_record(source: str, payload: dict[str, object], raw: str) -> Record | None:
    severity, _ = classify_mapping_severity(payload)
    if not severity:
        return None
    return Record(source=source, severity=severity, message=_extract_mapping_message(payload, raw), raw=raw.strip())


def _parse_embedded_json_dict(line: str) -> tuple[dict[str, object] | None, str]:
    idx = line.find("{")
    while idx >= 0:
        try:
            payload = json.loads(line[idx:])
        except json.JSONDecodeError:
            idx = line.find("{", idx + 1)
            continue
        if isinstance(payload, dict):
            return payload, line[:idx].strip()
        return None, ""
    return None, ""


def parse_line_records(source: str, line: str, *, cutoff: dt.datetime | None = None) -> list[Record]:
    line = line.rstrip()
    if not line.strip():
        return []
    payload, prefix = _parse_embedded_json_dict(line)
    if isinstance(payload, dict):
        if "resourceLogs" in payload:
            env_records, _ = extract_otlp_log_records(payload, default_source=source, cutoff=cutoff)
            return env_records
        if "resourceMetrics" in payload or "resourceSpans" in payload:
            return []
        severity, explicit = classify_mapping_severity(payload)
        if severity:
            record = extract_mapping_record(source, payload, line)
            return [record] if record else []
        if explicit:
            # Explicit non-WARN/ERROR level (info/debug/trace/severityNumber<13): never fall through to regex.
            return []
        # Unassigned severity (DEFAULT/UNSPECIFIED/0/absent): inspect only extracted human text message
        # (and any non-JSON line prefix), never raw serialized JSON keys/values.
        text_msg = _extract_mapping_text_message(payload)
        if text_msg:
            msg_severity = classify_plain_text_severity(text_msg)
            if msg_severity:
                return [Record(source=source, severity=msg_severity, message=text_msg, raw=line.strip())]
        if prefix:
            prefix_severity = classify_plain_text_severity(prefix)
            if prefix_severity:
                return [Record(source=source, severity=prefix_severity, message=text_msg or prefix, raw=line.strip())]
        return []

    severity = classify_plain_text_severity(line)
    if not severity:
        return []
    return [Record(source=source, severity=severity, message=line.strip(), raw=line.strip())]


def parse_line_record(source: str, line: str) -> Record | None:
    records = parse_line_records(source, line)
    return records[0] if records else None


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
        records.extend(parse_line_records(service, rest))
    return records, scanned


def collect_otel_file_records(
    since_seconds: int | None = None,
    *,
    otel_log_file: Path | None = None,
    now: dt.datetime | None = None,
) -> tuple[list[Record], int]:
    path = OTEL_LOG_FILE if otel_log_file is None else otel_log_file
    if not path.exists():
        return [], 0

    cutoff: dt.datetime | None = None
    if since_seconds is not None and since_seconds > 0:
        ref_now = now if now is not None else dt.datetime.now(dt.timezone.utc)
        cutoff = ref_now - dt.timedelta(seconds=since_seconds)

    records: list[Record] = []
    scanned = 0
    for line in path.read_text(encoding="utf-8", errors="replace").splitlines():
        if not line.strip():
            continue
        try:
            payload = json.loads(line)
        except json.JSONDecodeError:
            continue
        if not isinstance(payload, dict):
            continue
        if "resourceLogs" in payload:
            env_records, env_scanned = extract_otlp_log_records(payload, default_source="otel:file", cutoff=cutoff)
            records.extend(env_records)
            scanned += env_scanned
            continue
        if "resourceMetrics" in payload or "resourceSpans" in payload:
            continue
        ts = extract_record_timestamp(payload)
        if cutoff is not None and ts is not None and ts < cutoff:
            continue
        scanned += 1
        severity, explicit = classify_mapping_severity(payload)
        if severity:
            record = extract_mapping_record("otel:file", payload, line)
            if record:
                records.append(record)
        elif not explicit:
            fallback_msg = _extract_mapping_text_message(payload)
            if fallback_msg:
                fallback_sev = classify_plain_text_severity(fallback_msg)
                if fallback_sev:
                    records.append(Record(source="otel:file", severity=fallback_sev, message=fallback_msg, raw=line.strip()))
    return records, scanned


def build_gcp_logging_filter(since_iso: str) -> str:
    hugo_scope = " OR ".join(
        (
            'resource.labels.namespace_name="hugo"',
            'resource.labels.namespace_name="hugo-system"',
            'labels."k8s-pod/app.kubernetes.io/part-of"="hugo"',
            'jsonPayload.service=~"^hugo"',
            'resource.labels.container_name=~"^(hugo|bifrost|otel)"',
            'logName=~"/logs/hugo"',
        )
    )
    return f'timestamp>="{since_iso}" AND severity>=WARNING AND ({hugo_scope})'


def keep_cloud_entry(entry: dict[str, object]) -> bool:
    resource = entry.get("resource")
    labels = resource.get("labels", {}) if isinstance(resource, dict) else {}
    container_name = ""
    namespace_name = ""
    if isinstance(labels, dict):
        container_name = str(labels.get("container_name", ""))
        namespace_name = str(labels.get("namespace_name", ""))
    entry_labels = entry.get("labels")
    part_of = ""
    if isinstance(entry_labels, dict):
        part_of = str(entry_labels.get("k8s-pod/app.kubernetes.io/part-of", ""))
    log_name = str(entry.get("logName", ""))
    json_payload = entry.get("jsonPayload", {})
    service = json_payload.get("service", "") if isinstance(json_payload, dict) else ""
    text_payload = str(entry.get("textPayload", ""))
    return (
        namespace_name in {"hugo", "hugo-system"}
        or part_of == "hugo"
        or container_name.startswith(("hugo", "bifrost", "otel"))
        or str(service).startswith("hugo")
        or "/logs/hugo" in log_name
        or "hugo" in text_payload.lower()
    )


def collect_gcp_records(
    project: str,
    since_seconds: int,
    *,
    gcloud_bin: str | None = None,
    impersonate_sa: str = "",
    impersonate_disabled: bool = False,
) -> tuple[list[Record], int]:
    if not project:
        raise RuntimeError(
            "cloud clean-log check requires --project, one of "
            f"{', '.join(GCP_PROJECT_ENV_VARS)}, "
            "scripts/ready/cloud_context.py env/Terraform config, or `gcloud config get-value project`"
        )
    since = (dt.datetime.now(dt.timezone.utc) - dt.timedelta(seconds=since_seconds)).strftime("%Y-%m-%dT%H:%M:%SZ")
    filter_expr = build_gcp_logging_filter(since)
    bin_path = gcloud_bin or resolve_gcloud_bin()
    cmd = [
        bin_path,
        "logging",
        "read",
        filter_expr,
        f"--project={project}",
        f"--limit={GCP_LOG_LIMIT}",
        "--format=json",
    ]
    run_env = os.environ.copy()
    if impersonate_disabled:
        run_env.pop("CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT", None)
        run_env.pop("GOOGLE_IMPERSONATE_SERVICE_ACCOUNT", None)
    elif impersonate_sa:
        cmd.append(f"--impersonate-service-account={impersonate_sa}")
    result = run(cmd, env=run_env, timeout=60)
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
        severity, _ = classify_mapping_severity(entry)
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


def sanitize_report_error(raw: str) -> str:
    cleaned = _ANSI_RE.sub("", raw)
    cleaned = _BEARER_RE.sub("Bearer [REDACTED]", cleaned)
    cleaned = _JWT_RE.sub("[REDACTED_JWT]", cleaned)
    return cleaned.strip()


def patch_verify_report(report_path: Path, error_message: str, duration_ms: int = 0) -> bool:
    """Record a clean-logs failure in verification/report.json so passed is never true on failure."""
    if not report_path.is_file():
        return False
    try:
        doc = json.loads(report_path.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return False
    if not isinstance(doc, dict):
        return False

    raw_cases = doc.get("cases")
    cases = list(raw_cases) if isinstance(raw_cases, list) else []
    cases = [c for c in cases if not (isinstance(c, dict) and c.get("id") == "clean-logs")]
    cases.append(
        {
            "id": "clean-logs",
            "name": "Clean logs gate (zero unexpected WARN/ERROR)",
            "source": "data",
            "area": "data",
            "project": "data",
            "status": "fail",
            "duration_ms": max(0, int(duration_ms)),
            "error": sanitize_report_error(error_message),
        }
    )
    doc["cases"] = cases
    doc["passed"] = False

    summary = doc.get("summary")
    if not isinstance(summary, dict):
        summary = {}
    summary["total"] = len(cases)
    summary["passed"] = sum(1 for c in cases if isinstance(c, dict) and c.get("status") == "pass")
    summary["failed"] = sum(1 for c in cases if isinstance(c, dict) and c.get("status") == "fail")
    summary["skipped"] = sum(1 for c in cases if isinstance(c, dict) and c.get("status") == "skip")
    summary["playwright"] = sum(1 for c in cases if isinstance(c, dict) and c.get("source") == "playwright")
    summary["api"] = sum(1 for c in cases if isinstance(c, dict) and c.get("source") == "api")
    summary["data"] = sum(1 for c in cases if isinstance(c, dict) and c.get("source") == "data")
    doc["summary"] = summary

    fd, tmp_name = tempfile.mkstemp(prefix=".report.", suffix=".tmp", dir=str(report_path.parent))
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as fh:
            json.dump(doc, fh, indent=2)
            fh.write("\n")
        os.chmod(tmp_name, 0o644)
        os.replace(tmp_name, report_path)
    except Exception:
        if os.path.exists(tmp_name):
            os.unlink(tmp_name)
        raise
    return True


def run_selftest() -> int:
    # 1. Structured JSON WARN/ERROR and plain-text WARN/ERROR.
    warn_rec = parse_line_record("docker:hugo-cloud-api", '{"level":"warn","msg":"cache warming"}')
    err_rec = parse_line_record("docker:hugo-cloud-api", "2026-12-12T16:00:00Z ERROR boom")
    prefix_err_rec = parse_line_record("docker:hugo-cloud-api", '2026-12-12T16:00:00Z ERROR failed {"path":"/api"}')
    gcp_rec = extract_mapping_record(
        "gcp:logging",
        {"severity": "WARNING", "jsonPayload": {"service": "hugo-web", "message": "edge drift"}},
        '{"severity":"WARNING"}',
    )
    assert warn_rec and warn_rec.severity == "WARN"
    assert err_rec and err_rec.severity == "ERROR"
    assert prefix_err_rec and prefix_err_rec.severity == "ERROR"
    assert gcp_rec and gcp_rec.message == "edge drift"

    # 2. Structured JSON info/debug/trace/severityNumber<13 MUST NEVER fall through to plain-text regex.
    for benign_line in (
        '{"level":"info","msg":"usage.recorded","outcome":"error","route":"/errors"}',
        '2026-12-12T16:00:00Z {"level":"info","msg":"usage.recorded","outcome":"error","route":"/errors"}',
        '{"level":"debug","msg":"error handler initialized","warn":"disabled"}',
        '{"level":"trace","msg":"fatal retry budget checked"}',
        '{"severityNumber":9,"severityText":"INFO","body":{"stringValue":"handled error on /errors"}}',
    ):
        assert parse_line_records("docker:hugo-cloud-api", benign_line) == [], f"false positive on {benign_line!r}"

    # 2b. Unassigned severities (DEFAULT / UNSPECIFIED / SEVERITY_NUMBER_UNSPECIFIED) inspect ONLY extracted
    # human text message (never raw serialized JSON keys/values) and store the extracted message in Record.message.
    default_err = parse_line_records("docker:hugo-cloud-api", '{"severity":"DEFAULT","msg":"ERROR upstream refused"}')
    unspec_warn = parse_line_records("docker:hugo-cloud-api", '{"severity":"UNSPECIFIED","msg":"WARN retry low"}')
    assert len(default_err) == 1 and default_err[0].severity == "ERROR" and default_err[0].message == "ERROR upstream refused", default_err
    assert len(unspec_warn) == 1 and unspec_warn[0].severity == "WARN" and unspec_warn[0].message == "WARN retry low", unspec_warn
    assert parse_line_records("docker:hugo-cloud-api", '{"severity":"DEFAULT","msg":"usage.recorded","outcome":"error"}') == []
    assert parse_line_records("docker:hugo-cloud-api", '{"severity":"DEFAULT","outcome":"error","route":"/errors"}') == []
    assert parse_line_records("docker:hugo-cloud-api", '2026-12-12T16:00:00Z {"severity":"UNSPECIFIED","outcome":"error"}') == []

    # 3. OTLP ProtoJSON LogsData envelopes + flat JSON lines + --since-seconds filtering.
    ref_now = dt.datetime(2026, 12, 12, 16, 0, 0, tzinfo=dt.timezone.utc)
    recent_ns = str(int((ref_now - dt.timedelta(seconds=30)).timestamp() * 1_000_000_000))
    old_ns = str(int((ref_now - dt.timedelta(seconds=3600)).timestamp() * 1_000_000_000))
    otlp_envelope = {
        "resourceLogs": [
            {
                "resource": {
                    "attributes": [
                        {"key": "service.name", "value": {"stringValue": "hugo-cloud-api"}},
                    ]
                },
                "scopeLogs": [
                    {
                        "scope": {"name": "github.com/hugo-ai/hugo/internal/telemetry"},
                        "logRecords": [
                            {
                                "timeUnixNano": recent_ns,
                                "severityNumber": 9,
                                "severityText": "INFO",
                                "body": {"stringValue": "usage.recorded outcome=error route=/errors"},
                            },
                            {
                                "timeUnixNano": recent_ns,
                                "severityNumber": 13,
                                "body": {"stringValue": "slow query warning"},
                            },
                            {
                                "timeUnixNano": "0",
                                "observedTimeUnixNano": recent_ns,
                                "severityNumber": 17,
                                "severityText": "ERROR",
                                "body": {"stringValue": "db pool exhausted"},
                                "attributes": [{"key": "code", "value": {"stringValue": "E_DB"}}],
                            },
                            {
                                "timeUnixNano": recent_ns,
                                "severityNumber": 0,
                                "severityText": "UNSPECIFIED",
                                "body": {"stringValue": "ERROR otlp unspecified body crash"},
                            },
                            {
                                "timeUnixNano": recent_ns,
                                "severityNumber": "SEVERITY_NUMBER_UNSPECIFIED",
                                "severityText": "UNSPECIFIED",
                                "body": {"stringValue": "delegated attr warning"},
                                "attributes": [{"key": "level", "value": {"stringValue": "warn"}}],
                            },
                            {
                                "timeUnixNano": recent_ns,
                                "severityNumber": 0,
                                "severityText": "UNSPECIFIED",
                                "attributes": [{"key": "outcome", "value": {"stringValue": "error"}}],
                            },
                            {
                                "timeUnixNano": old_ns,
                                "severityNumber": 17,
                                "severityText": "ERROR",
                                "body": {"stringValue": "stale error outside lookback"},
                            },
                        ],
                    }
                ],
            }
        ]
    }
    otlp_info_only = {
        "resourceLogs": [
            {
                "resource": {"attributes": [{"key": "service.name", "value": {"stringValue": "hugo-web"}}]},
                "scopeLogs": [
                    {
                        "logRecords": [
                            {
                                "timeUnixNano": recent_ns,
                                "severityNumber": 9,
                                "severityText": "INFO",
                                "body": {"stringValue": "route=/errors outcome=error"},
                            }
                        ]
                    }
                ],
            }
        ]
    }
    assert parse_line_records("docker:hugo-otel-collector", json.dumps(otlp_info_only)) == []

    with tempfile.TemporaryDirectory() as tmpdir:
        tmp = Path(tmpdir)
        otel_path = tmp / "logs.jsonl"
        flat_recent_warn = json.dumps({"ts": "2026-12-12T15:59:45Z", "level": "warn", "msg": "flat warning"})
        flat_default_err = json.dumps({"ts": "2026-12-12T15:59:48Z", "severity": "DEFAULT", "msg": "ERROR flat default crash"})
        flat_default_no_msg = json.dumps({"ts": "2026-12-12T15:59:49Z", "severity": "DEFAULT", "outcome": "error"})
        flat_old_err = json.dumps({"ts": "2026-12-12T14:00:00Z", "level": "error", "msg": "stale flat error"})
        flat_info = json.dumps({"ts": "2026-12-12T15:59:50Z", "level": "info", "msg": "ok", "outcome": "error"})
        otel_path.write_text(
            "\n".join(
                [json.dumps(otlp_envelope), flat_recent_warn, flat_default_err, flat_default_no_msg, flat_old_err, flat_info]
            )
            + "\n",
            encoding="utf-8",
        )
        otel_records, otel_scanned = collect_otel_file_records(
            since_seconds=300,
            otel_log_file=otel_path,
            now=ref_now,
        )
        assert otel_scanned == 10, f"expected 10 in-window records, got {otel_scanned}"
        assert len(otel_records) == 6, f"expected 6 findings, got {otel_records}"
        assert {(r.source, r.severity, r.message) for r in otel_records} == {
            ("otel:hugo-cloud-api", "WARN", "slow query warning"),
            ("otel:hugo-cloud-api", "ERROR", "db pool exhausted"),
            ("otel:hugo-cloud-api", "ERROR", "ERROR otlp unspecified body crash"),
            ("otel:hugo-cloud-api", "WARN", "delegated attr warning"),
            ("otel:file", "WARN", "flat warning"),
            ("otel:file", "ERROR", "ERROR flat default crash"),
        }

        # 4. GCP project + impersonation resolution across env vars, HUGO_ENV_FILE/ENV_FILE, cloud_context.py, and gcloud.
        fake_repo = tmp / "fake-repo"
        (fake_repo / "deploy" / "terraform" / "envs" / "ci").mkdir(parents=True)
        (fake_repo / "deploy" / "terraform" / "envs" / "ci" / "backend.hcl").write_text(
            'bucket = "hugo-ci-ctx01-hugo-tfstate"\n'
            'impersonate_service_account = "ci-deployer@hugo-ci-ctx01.iam.gserviceaccount.com"\n',
            encoding="utf-8",
        )
        assert resolve_gcp_project("explicit-proj", {"PROJECT": "env-proj"}) == "explicit-proj"
        for env_key in GCP_PROJECT_ENV_VARS:
            assert (
                resolve_gcp_project(
                    None,
                    {env_key: f"proj-{env_key.lower()}", "READY_SKIP_GCLOUD_CONFIG": "1"},
                    target_env="ci",
                    repo_root=fake_repo,
                )
                == f"proj-{env_key.lower()}"
            )
        assert "GCP_PROJECT" in GCP_PROJECT_ENV_VARS and "GCP_CI_PROJECT_ID" in GCP_PROJECT_ENV_VARS

        ci_ctx = resolve_cloud_context(
            None,
            {"READY_SKIP_GCLOUD_CONFIG": "1"},
            target_env="CI",
            repo_root=fake_repo,
        )
        assert ci_ctx.project == "hugo-ci-ctx01", ci_ctx
        assert ci_ctx.impersonate_sa == "ci-deployer@hugo-ci-ctx01.iam.gserviceaccount.com", ci_ctx
        assert ci_ctx.impersonate_disabled is False, ci_ctx

        no_imp_ctx = resolve_cloud_context(
            None,
            {"READY_SKIP_GCLOUD_CONFIG": "1", "NO_IMPERSONATE": "1"},
            target_env="CI",
            repo_root=fake_repo,
        )
        assert no_imp_ctx.project == "hugo-ci-ctx01", no_imp_ctx
        assert no_imp_ctx.impersonate_disabled is True and no_imp_ctx.impersonate_sa == "", no_imp_ctx

        # Relative HUGO_ENV_FILE wins over ENV_FILE and resolves against caller cwd before changing cwd to repo_root.
        caller_dir = tmp / "caller-cwd"
        caller_dir.mkdir()
        (caller_dir / "hugo.env").write_text("PROJECT=hugo-rel-env1\n", encoding="utf-8")
        (caller_dir / "fallback.env").write_text("PROJECT=hugo-fallback1\n", encoding="utf-8")
        prev_cwd = os.getcwd()
        os.chdir(caller_dir)
        try:
            rel_ctx = resolve_cloud_context(
                None,
                {
                    "READY_SKIP_GCLOUD_CONFIG": "1",
                    "HUGO_ENV_FILE": "hugo.env",
                    "ENV_FILE": "fallback.env",
                },
                target_env="DEV",
                repo_root=fake_repo,
            )
        finally:
            os.chdir(prev_cwd)
        assert rel_ctx.project == "hugo-rel-env1", rel_ctx

        (fake_repo / "config" / "env").mkdir(parents=True)
        (fake_repo / "config" / "env" / "dev.yaml").write_text(
            "gcp:\n  project_id: hugo-dev-yaml1\n",
            encoding="utf-8",
        )
        assert (
            resolve_gcp_project(
                None,
                {"READY_SKIP_GCLOUD_CONFIG": "1"},
                target_env="DEV",
                repo_root=fake_repo,
            )
            == "hugo-dev-yaml1"
        )

        mock_gcloud_cfg = tmp / "mock-gcloud-cfg"
        mock_gcloud_cfg.write_text(
            "#!/usr/bin/env python3\n"
            "import sys\n"
            "if sys.argv[1:4] == ['config', 'get-value', 'project']:\n"
            "    print('hugo-gcloud-cfg1')\n",
            encoding="utf-8",
        )
        mock_gcloud_cfg.chmod(mock_gcloud_cfg.stat().st_mode | stat.S_IXUSR)
        assert (
            resolve_gcp_project(
                None,
                {"GCLOUD_BIN": str(mock_gcloud_cfg)},
                target_env="staging",
                repo_root=fake_repo,
            )
            == "hugo-gcloud-cfg1"
        )

        # 5. GCLOUD_BIN override + server-side HuGo Cloud Logging filter + --limit=500 + impersonation passthrough.
        args_log = tmp / "gcloud-args.json"
        env_log = tmp / "gcloud-env.json"
        mock_gcloud = tmp / "mock-gcloud"
        mock_gcloud.write_text(
            "#!/usr/bin/env python3\n"
            "import json, os, pathlib, sys\n"
            f"pathlib.Path({str(args_log)!r}).write_text(json.dumps(sys.argv[1:]), encoding='utf-8')\n"
            f"pathlib.Path({str(env_log)!r}).write_text(json.dumps({{'cloudsdk_imp': os.environ.get('CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT')}}), encoding='utf-8')\n"
            "print(json.dumps([\n"
            "  {'severity': 'WARNING', 'resource': {'labels': {'namespace_name': 'hugo', 'container_name': 'bifrost'}}, 'jsonPayload': {'message': 'bifrost retry'}},\n"
            "  {'severity': 'ERROR', 'resource': {'labels': {'namespace_name': 'kube-system', 'container_name': 'coredns'}}, 'textPayload': 'noise'}\n"
            "]))\n",
            encoding="utf-8",
        )
        mock_gcloud.chmod(mock_gcloud.stat().st_mode | stat.S_IXUSR)
        prev_gcloud_bin = os.environ.get("GCLOUD_BIN")
        prev_cloudsdk_imp = os.environ.get("CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT")
        os.environ["GCLOUD_BIN"] = str(mock_gcloud)
        os.environ["CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT"] = "ambient@hugo-517401.iam.gserviceaccount.com"
        try:
            gcp_records, gcp_scanned = collect_gcp_records(
                "hugo-517401",
                600,
                impersonate_sa="sa@hugo-517401.iam.gserviceaccount.com",
            )
            invoked_args = json.loads(args_log.read_text(encoding="utf-8"))
            assert "--impersonate-service-account=sa@hugo-517401.iam.gserviceaccount.com" in invoked_args, invoked_args

            collect_gcp_records(
                "hugo-517401",
                600,
                impersonate_sa="sa@hugo-517401.iam.gserviceaccount.com",
                impersonate_disabled=True,
            )
            disabled_args = json.loads(args_log.read_text(encoding="utf-8"))
            disabled_env = json.loads(env_log.read_text(encoding="utf-8"))
            assert not any(arg.startswith("--impersonate-service-account=") for arg in disabled_args), disabled_args
            assert disabled_env["cloudsdk_imp"] is None, disabled_env
        finally:
            if prev_gcloud_bin is None:
                os.environ.pop("GCLOUD_BIN", None)
            else:
                os.environ["GCLOUD_BIN"] = prev_gcloud_bin
            if prev_cloudsdk_imp is None:
                os.environ.pop("CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT", None)
            else:
                os.environ["CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT"] = prev_cloudsdk_imp
        assert invoked_args[0:2] == ["logging", "read"], invoked_args
        assert "--project=hugo-517401" in invoked_args, invoked_args
        assert f"--limit={GCP_LOG_LIMIT}" in invoked_args, invoked_args
        filter_arg = invoked_args[2]
        for snippet in (
            "severity>=WARNING",
            'resource.labels.namespace_name="hugo"',
            'resource.labels.namespace_name="hugo-system"',
            'labels."k8s-pod/app.kubernetes.io/part-of"="hugo"',
            'jsonPayload.service=~"^hugo"',
            'resource.labels.container_name=~"^(hugo|bifrost|otel)"',
        ):
            assert snippet in filter_arg, f"filter missing {snippet!r}: {filter_arg}"
        assert gcp_scanned == 1 and len(gcp_records) == 1 and gcp_records[0].message == "bifrost retry"

        # 6. Verification report patching consistency.
        rep_path = tmp / "report.json"
        rep_path.write_text(
            json.dumps(
                {
                    "schema_version": "1.0",
                    "passed": True,
                    "summary": {"total": 1, "passed": 1, "failed": 0, "skipped": 0, "playwright": 0, "api": 1, "data": 0},
                    "cases": [{"id": "smoke-1", "name": "Smoke", "source": "api", "status": "pass", "duration_ms": 10}],
                }
            ),
            encoding="utf-8",
        )
        assert patch_verify_report(rep_path, "unexpected ERROR Bearer secret_token_123", duration_ms=42)
        patched = json.loads(rep_path.read_text(encoding="utf-8"))
        assert patched["passed"] is False
        assert patched["summary"]["total"] == 2
        assert patched["summary"]["passed"] == 1
        assert patched["summary"]["failed"] == 1
        assert patched["summary"]["data"] == 1
        clean_case = [c for c in patched["cases"] if c["id"] == "clean-logs"][0]
        assert clean_case["status"] == "fail"
        assert "secret_token_123" not in clean_case["error"]
        assert "Bearer [REDACTED]" in clean_case["error"]

    # 7. Allowlist filtering.
    allowlist = read_allowlist([r"cache warming"])
    findings = unexpected_findings([warn_rec, err_rec], allowlist)
    assert len(findings) == 1 and findings[0].severity == "ERROR"
    print("selftest: ok")
    return 0


def main(argv: list[str] | None = None) -> int:
    started = time.monotonic()
    args = parse_args(argv)
    if args.selftest:
        return run_selftest()

    allowlist = read_allowlist(args.allow)
    records: list[Record] = []
    scanned = 0
    sources: list[str] = []
    env_name = str(args.env or "local").strip().lower()
    cloud_ctx = resolve_cloud_context(args.project, target_env=env_name)
    project = cloud_ctx.project
    verify_report_path = Path(args.verify_report) if args.verify_report else None

    try:
        if env_name == "local":
            docker_records, docker_scanned = collect_docker_records(args.since_seconds)
            otel_records, otel_scanned = collect_otel_file_records(args.since_seconds)
            records.extend(docker_records)
            records.extend(otel_records)
            scanned += docker_scanned + otel_scanned
            sources.extend(["docker-compose", ".local/otel/logs.jsonl"])
        else:
            gcp_records, gcp_scanned = collect_gcp_records(
                project,
                args.since_seconds,
                impersonate_sa=cloud_ctx.impersonate_sa,
                impersonate_disabled=cloud_ctx.impersonate_disabled,
            )
            records.extend(gcp_records)
            scanned += gcp_scanned
            sources.append(f"gcp:{project}")
    except (RuntimeError, OSError, subprocess.TimeoutExpired) as exc:
        duration_ms = int((time.monotonic() - started) * 1000)
        err_text = f"clean-log check failed: {exc}"
        if verify_report_path is not None:
            patch_verify_report(verify_report_path, err_text, duration_ms=duration_ms)
        summary = {"ok": False, "error": str(exc), "scanned": scanned, "sources": sources}
        if args.json:
            print(json.dumps(summary, indent=2))
        else:
            print(err_text, file=sys.stderr)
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
    if findings and verify_report_path is not None:
        duration_ms = int((time.monotonic() - started) * 1000)
        preview = "; ".join(f"[{item.source}] {item.severity}: {item.message}" for item in findings[:5])
        if len(findings) > 5:
            preview += f"; ... ({len(findings) - 5} more)"
        patch_verify_report(
            verify_report_path,
            f"unexpected WARN/ERROR records found ({len(findings)} of {scanned} scanned): {preview}",
            duration_ms=duration_ms,
        )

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

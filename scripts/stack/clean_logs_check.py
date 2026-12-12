#!/usr/bin/env python3
"""Fail when recent HuGo logs contain unexpected WARN/ERROR records.

The checker is intentionally conservative (fail-closed by default):
- local/default: inspects Docker Compose logs plus `.local/otel/logs.jsonl`
  (both OTLP ProtoJSON `LogsData` envelopes and flat JSON log lines)
- cloud envs: inspects Google Cloud Logging when `gcloud` (`GCLOUD_BIN`) and a project are available
- allowlist rules come only from explicit `--allow` flags, `--allowlist-file` manifests,
  `CLEAN_LOGS_ALLOWLIST`, or `CLEAN_LOGS_ALLOWLIST_FILE` (empty by default)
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
    "inf",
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

PLAIN_TEXT_SEVERITY_RE = re.compile(
    r"\b(ERROR|ERR|WARN|WARNING|WRN|FATAL|FTL|PANIC|CRITICAL|CRIT|ALERT|EMERG)\b",
    re.IGNORECASE,
)
LOGFMT_LEVEL_RE = re.compile(
    r"(?:^|\s)(?:level|lvl|severity)=(\"[^\"]*\"|'[^']*'|[^\s]+)",
    re.IGNORECASE,
)
ZAP_TSV_LEVEL_RE = re.compile(r"^\S+\t([A-Za-z]+)\t")
NGINX_LEVEL_RE = re.compile(
    r"^\d{4}/\d{2}/\d{2}\s+\d{2}:\d{2}:\d{2}\s+\[([a-zA-Z]+)\]\s+\d+#\d+:"
)

_ANSI_RE = re.compile(r"\x1b\[[0-9;]*[a-zA-Z]")
_CTRL_WS_RE = re.compile(r"[\r\n\t]+")
_CTRL_OTHER_RE = re.compile(r"[\x00-\x08\x0b\x0c\x0e-\x1f\x7f]")
_BEARER_RE = re.compile(r"(?i)\bBearer\s+[A-Za-z0-9._~+/=-]+")
_JWT_RE = re.compile(r"\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b")


@dataclass(frozen=True)
class Record:
    source: str
    severity: str
    message: str
    raw: str


@dataclass(frozen=True)
class AllowRule:
    pattern: re.Pattern[str]
    source: re.Pattern[str] | None = None
    rule_id: str = ""
    reason: str = ""
    ticket: str = ""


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
    if anchor_project:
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


def resolve_docker_bin(env: Mapping[str, str] | None = None) -> str:
    environ = os.environ if env is None else env
    value = environ.get("DOCKER_BIN", "").strip()
    return value or "docker"


def _read_dotenv_key(path: Path, key: str) -> str:
    if not path.is_file():
        return ""
    prefix = f"{key}="
    found = ""
    try:
        lines = path.read_text(encoding="utf-8", errors="replace").splitlines()
    except OSError:
        return ""
    for raw_line in lines:
        line = raw_line.strip()
        if not line or line.startswith("#"):
            continue
        if line.startswith("export "):
            line = line[len("export ") :].strip()
        if not line.startswith(prefix):
            continue
        val = line[len(prefix) :].strip()
        if len(val) >= 2 and val[0] == val[-1] and val[0] in ("'", '"'):
            val = val[1:-1]
        elif " #" in val:
            val = val.split(" #", 1)[0].strip()
        found = val.strip()
    return found


def resolve_local_env_file(env: Mapping[str, str] | None = None) -> Path | None:
    environ = os.environ if env is None else env
    raw_env_file = environ.get("HUGO_ENV_FILE", "").strip() or environ.get("ENV_FILE", "").strip()
    if raw_env_file:
        candidate = Path(raw_env_file).expanduser().resolve()
        if candidate.is_file():
            return candidate
    if STACK_ENV_FILE.is_file():
        return STACK_ENV_FILE
    return None


def resolve_compose_project(
    explicit: str | None = None,
    env: Mapping[str, str] | None = None,
    env_file: Path | None = None,
) -> str:
    if explicit and explicit.strip():
        return explicit.strip()
    environ = os.environ if env is None else env
    for key in ("COMPOSE_PROJECT_NAME",):
        val = environ.get(key, "").strip()
        if val:
            return val
    target_env_file = env_file if env_file is not None else resolve_local_env_file(environ)
    if target_env_file is not None:
        from_file = _read_dotenv_key(target_env_file, "COMPOSE_PROJECT_NAME")
        if from_file:
            return from_file
    return ""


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
    parser.add_argument(
        "--compose-project",
        default=None,
        help="Override Docker Compose project name (defaults to COMPOSE_PROJECT_NAME or local env file)",
    )
    parser.add_argument(
        "--otel-log-file",
        default=os.environ.get("CLEAN_LOGS_OTEL_FILE", ""),
        help="Override local OTel JSONL file path (defaults to .local/otel/logs.jsonl)",
    )
    parser.add_argument("--allow", action="append", default=[], help="Regex for an accepted WARN/ERROR signature")
    parser.add_argument(
        "--allowlist-file",
        action="append",
        default=[],
        help="Path to an explicit YAML, JSON, or line-delimited allowlist file (fail-closed if missing/invalid)",
    )
    parser.add_argument("--json", action="store_true", help="Emit machine-readable summary")
    parser.add_argument("--selftest", action="store_true", help="Run parser self-tests and exit")
    parser.add_argument("--max-report", type=int, default=20, help="Maximum findings to print")
    parser.add_argument(
        "--verify-report",
        default="",
        help="Optional verification/report.json path to record the clean-logs data check result",
    )
    return parser.parse_args(argv)


def _compile_allow_regex(raw: str, *, label: str) -> re.Pattern[str]:
    text = raw.strip()
    if not text:
        raise RuntimeError(f"empty allowlist regex in {label}")
    try:
        return re.compile(text, re.IGNORECASE)
    except re.error as exc:
        raise RuntimeError(f"invalid allowlist regex in {label} ({text!r}): {exc}") from exc


def _unquote_yaml_scalar(raw: str) -> str:
    val = raw.strip()
    if len(val) >= 2 and val[0] == val[-1] and val[0] in ("'", '"'):
        inner = val[1:-1]
        if val[0] == '"':
            try:
                return json.loads(val)
            except json.JSONDecodeError:
                return inner
        return inner.replace("''", "'")
    return val


def _strip_yaml_inline_comment(line: str) -> str:
    quote = ""
    escaped = False
    for idx, ch in enumerate(line):
        if quote:
            if quote == '"' and escaped:
                escaped = False
                continue
            if quote == '"' and ch == "\\":
                escaped = True
                continue
            if ch == quote:
                quote = ""
        elif ch in ("'", '"'):
            quote = ch
        elif ch == "#" and (idx == 0 or line[idx - 1] in (" ", "\t")):
            return line[:idx]
    return line


def _parse_allowlist_yaml_stdlib(text: str, path: Path) -> list[object]:
    """Minimal stdlib YAML parser for allowlist manifests when PyYAML is absent."""
    entries: list[object] = []
    in_entries = False
    current: dict[str, str] | None = None
    for lineno, raw_line in enumerate(text.splitlines(), start=1):
        stripped = _strip_yaml_inline_comment(raw_line).rstrip()
        body = stripped.strip()
        if not body or body in ("---", "..."):
            continue
        indent = len(stripped) - len(stripped.lstrip(" "))
        if indent == 0 and body.endswith(":") and not body.startswith("-"):
            section = body[:-1].strip().strip("\"'")
            if section in ("entries", "rules"):
                in_entries = True
                current = None
            else:
                in_entries = False
                current = None
            continue
        if indent == 0 and ":" in body and not body.startswith("-"):
            key, rest = body.split(":", 1)
            key = key.strip().strip("\"'")
            rest = rest.strip()
            if key in ("entries", "rules") and rest == "[]":
                in_entries = False
                current = None
                continue
            if key == "version":
                continue
            in_entries = False
            current = None
            continue
        if not in_entries and indent == 0 and body.startswith("-"):
            in_entries = True
        if not in_entries:
            continue
        if body.startswith("- "):
            item_rest = body[2:].strip()
            if ":" in item_rest and not item_rest.startswith(("'", '"')):
                k, v = item_rest.split(":", 1)
                current = {k.strip().strip("\"'"): _unquote_yaml_scalar(v)}
                entries.append(current)
            else:
                current = None
                entries.append(_unquote_yaml_scalar(item_rest))
        elif body == "-":
            current = {}
            entries.append(current)
        elif current is not None and ":" in body:
            k, v = body.split(":", 1)
            current[k.strip().strip("\"'")] = _unquote_yaml_scalar(v)
        else:
            raise RuntimeError(f"malformed allowlist YAML in {path} line {lineno}")
    return entries


def _entries_to_rules(entries: object, label: str) -> list[AllowRule]:
    if entries is None:
        return []
    if not isinstance(entries, list):
        raise RuntimeError(f"allowlist {label} must contain a list of entries")
    rules: list[AllowRule] = []
    for idx, item in enumerate(entries, start=1):
        item_label = f"{label}[{idx}]"
        if isinstance(item, str):
            rules.append(AllowRule(pattern=_compile_allow_regex(item, label=item_label)))
        elif isinstance(item, dict):
            raw_pattern = item.get("pattern")
            if not isinstance(raw_pattern, str) or not raw_pattern.strip():
                raise RuntimeError(f"allowlist entry {item_label} is missing a non-empty 'pattern'")
            raw_source = item.get("source")
            source_pat: re.Pattern[str] | None = None
            if raw_source is not None and str(raw_source).strip():
                source_pat = _compile_allow_regex(str(raw_source), label=f"{item_label}.source")
            rules.append(
                AllowRule(
                    pattern=_compile_allow_regex(raw_pattern, label=item_label),
                    source=source_pat,
                    rule_id=str(item.get("id") or "").strip(),
                    reason=str(item.get("reason") or "").strip(),
                    ticket=str(item.get("ticket") or "").strip(),
                )
            )
        else:
            raise RuntimeError(f"unsupported allowlist entry type in {item_label}")
    return rules


def parse_allowlist_file(path: Path) -> list[AllowRule]:
    resolved = path.expanduser()
    if not resolved.is_file():
        raise RuntimeError(f"allowlist file not found: {resolved}")
    try:
        text = resolved.read_text(encoding="utf-8")
    except OSError as exc:
        raise RuntimeError(f"unable to read allowlist file {resolved}: {exc}") from exc

    suffix = resolved.suffix.lower()
    if suffix == ".json":
        try:
            doc = json.loads(text)
        except json.JSONDecodeError as exc:
            raise RuntimeError(f"invalid JSON allowlist file {resolved}: {exc}") from exc
        if isinstance(doc, list):
            return _entries_to_rules(doc, str(resolved))
        if isinstance(doc, dict):
            entries = doc.get("entries", doc.get("rules"))
            return _entries_to_rules(entries, str(resolved))
        raise RuntimeError(f"JSON allowlist file {resolved} must be a list or object with 'entries'")

    if suffix in (".yaml", ".yml"):
        try:
            import yaml  # type: ignore
        except ImportError:
            raw_entries = _parse_allowlist_yaml_stdlib(text, resolved)
            return _entries_to_rules(raw_entries, str(resolved))
        try:
            doc = yaml.safe_load(text)
        except yaml.YAMLError as exc:
            raise RuntimeError(f"invalid YAML allowlist file {resolved}: {exc}") from exc
        if doc is None:
            return []
        if isinstance(doc, list):
            return _entries_to_rules(doc, str(resolved))
        if isinstance(doc, dict):
            entries = doc.get("entries", doc.get("rules"))
            return _entries_to_rules(entries, str(resolved))
        raise RuntimeError(f"YAML allowlist file {resolved} must be a list or mapping with 'entries'")

    rules: list[AllowRule] = []
    for lineno, line in enumerate(text.splitlines(), start=1):
        stripped = line.strip()
        if stripped and not stripped.startswith("#"):
            rules.append(AllowRule(pattern=_compile_allow_regex(stripped, label=f"{resolved}:{lineno}")))
    return rules


def _split_allowlist_file_env(raw: str) -> list[str]:
    paths: list[str] = []
    for line in raw.splitlines():
        for part in line.split(os.pathsep):
            item = part.strip()
            if item:
                paths.append(item)
    return paths


def read_allowlist(
    extra: Iterable[str],
    *,
    files: Iterable[str | Path] = (),
    env: Mapping[str, str] | None = None,
) -> list[AllowRule]:
    environ = os.environ if env is None else env
    rules: list[AllowRule] = []
    for idx, value in enumerate(extra, start=1):
        if value.strip():
            rules.append(AllowRule(pattern=_compile_allow_regex(value, label=f"--allow[{idx}]")))
    env_value = environ.get("CLEAN_LOGS_ALLOWLIST", "")
    for lineno, line in enumerate(env_value.splitlines(), start=1):
        stripped = line.strip()
        if stripped and not stripped.startswith("#"):
            rules.append(AllowRule(pattern=_compile_allow_regex(stripped, label=f"CLEAN_LOGS_ALLOWLIST:{lineno}")))
    file_paths: list[Path] = [Path(p) for p in files if str(p).strip()]
    for env_path in _split_allowlist_file_env(environ.get("CLEAN_LOGS_ALLOWLIST_FILE", "")):
        file_paths.append(Path(env_path))
    for path in file_paths:
        rules.extend(parse_allowlist_file(path))
    return rules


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
    if text.startswith("warn") or text == "wrn":
        return "WARN", True
    if text.startswith(("err", "fatal", "dpanic", "panic", "crit", "alert", "emerg")) or text == "ftl":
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


_DOCKER_TS_PREFIX_RE = re.compile(
    r"^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2}) +"
)


def _classify_structured_text_line(line: str) -> tuple[str | None, bool]:
    """Detect explicit severity tokens in Zap TSV, nginx bracketed, and logfmt lines."""
    stripped = _DOCKER_TS_PREFIX_RE.sub("", line.strip(), count=1)

    zap_match = ZAP_TSV_LEVEL_RE.match(stripped)
    if zap_match:
        sev, explicit = classify_severity_text(zap_match.group(1))
        if explicit:
            return sev, True

    nginx_match = NGINX_LEVEL_RE.match(stripped)
    if nginx_match:
        sev, explicit = classify_severity_text(nginx_match.group(1))
        if explicit:
            return sev, True

    logfmt_match = LOGFMT_LEVEL_RE.search(stripped)
    if logfmt_match:
        token = logfmt_match.group(1).strip("\"'")
        sev, explicit = classify_severity_text(token)
        if explicit:
            return sev, True

    return None, False


def parse_line_records(source: str, line: str, *, cutoff: dt.datetime | None = None) -> list[Record]:
    line = _ANSI_RE.sub("", line).rstrip()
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

    structured_sev, structured_explicit = _classify_structured_text_line(line)
    if structured_sev:
        return [Record(source=source, severity=structured_sev, message=line.strip(), raw=line.strip())]
    if structured_explicit:
        return []

    severity = classify_plain_text_severity(line)
    if not severity:
        return []
    return [Record(source=source, severity=severity, message=line.strip(), raw=line.strip())]


def parse_line_record(source: str, line: str) -> Record | None:
    records = parse_line_records(source, line)
    return records[0] if records else None


def collect_docker_records(
    since_seconds: int,
    *,
    compose_project: str | None = None,
    docker_bin: str | None = None,
    env: Mapping[str, str] | None = None,
    env_file: Path | None = None,
) -> tuple[list[Record], int]:
    base_env = dict(os.environ if env is None else env)
    if "PATH" not in base_env and "PATH" in os.environ:
        base_env["PATH"] = os.environ["PATH"]

    services_index = run(["bash", str(STACK_PREFLIGHT), "render-includes", str(REPO_ROOT)], env=base_env)
    if services_index.returncode != 0:
        raise RuntimeError(f"compose include render failed: {services_index.stderr.strip() or services_index.stdout.strip()}")
    routes_dir = run(["bash", str(STACK_PREFLIGHT), "routes-dir", str(REPO_ROOT)], env=base_env)
    if routes_dir.returncode != 0:
        raise RuntimeError(f"compose routes-dir failed: {routes_dir.stderr.strip() or routes_dir.stdout.strip()}")

    active_env_file = env_file if env_file is not None else resolve_local_env_file(base_env)
    resolved_project = resolve_compose_project(compose_project, base_env, active_env_file)

    sub_env = dict(base_env)
    sub_env["HUGO_SERVICES_INDEX"] = services_index.stdout.strip()
    sub_env["HUGO_ROUTES_DIR"] = routes_dir.stdout.strip()
    if resolved_project:
        sub_env["COMPOSE_PROJECT_NAME"] = resolved_project

    cmd = [docker_bin or resolve_docker_bin(sub_env), "compose"]
    if resolved_project:
        cmd += ["-p", resolved_project]
    if active_env_file is not None and active_env_file.exists():
        cmd += ["--env-file", str(active_env_file)]
    cmd += ["-f", str(STACK_COMPOSE_FILE), "logs", "--no-color", "--timestamps", "--since", f"{since_seconds}s"]
    result = run(cmd, env=sub_env, timeout=60)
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
    service_name = ""
    if isinstance(labels, dict):
        container_name = str(labels.get("container_name", ""))
        namespace_name = str(labels.get("namespace_name", ""))
        service_name = str(labels.get("service_name", ""))
    entry_labels = entry.get("labels")
    part_of = ""
    if isinstance(entry_labels, dict):
        part_of = str(entry_labels.get("k8s-pod/app.kubernetes.io/part-of", ""))
    log_name = str(entry.get("logName", ""))
    json_payload = entry.get("jsonPayload", {})
    service = json_payload.get("service", "") if isinstance(json_payload, dict) else ""
    return (
        namespace_name in {"hugo", "hugo-system"}
        or part_of == "hugo"
        or container_name.startswith(("hugo", "bifrost", "otel"))
        or service_name.startswith(("hugo", "bifrost", "otel"))
        or str(service).startswith(("hugo", "bifrost", "otel"))
        or "/logs/hugo" in log_name
    )


def _cloud_entry_source(entry: Mapping[str, object]) -> str:
    json_payload = entry.get("jsonPayload")
    if isinstance(json_payload, dict):
        svc = str(json_payload.get("service") or "").strip()
        if svc:
            return f"gcp:{svc}"
    resource = entry.get("resource")
    labels = resource.get("labels") if isinstance(resource, dict) else None
    if isinstance(labels, dict):
        for key in ("container_name", "service_name", "pod_name"):
            val = str(labels.get(key) or "").strip()
            if val:
                return f"gcp:{val}"
    return "gcp:logging"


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
        records.append(Record(source=_cloud_entry_source(entry), severity=severity, message=message, raw=message))
    return records, scanned


def rule_matches(rule: AllowRule | re.Pattern[str], record: Record) -> bool:
    haystack = f"{record.source} {record.severity} {record.message}"
    if isinstance(rule, AllowRule):
        if rule.source is not None and not rule.source.search(record.source):
            return False
        return bool(rule.pattern.search(haystack))
    return bool(rule.search(haystack))


def partition_findings(
    records: Iterable[Record],
    allowlist: Iterable[AllowRule | re.Pattern[str]],
) -> tuple[list[Record], list[Record]]:
    rules = list(allowlist)
    unexpected: list[Record] = []
    allowed: list[Record] = []
    seen_unexpected: set[tuple[str, str, str]] = set()
    seen_allowed: set[tuple[str, str, str]] = set()
    for record in records:
        key = (record.source, record.severity, record.message)
        if any(rule_matches(rule, record) for rule in rules):
            if key not in seen_allowed:
                seen_allowed.add(key)
                allowed.append(record)
            continue
        if key in seen_unexpected:
            continue
        seen_unexpected.add(key)
        unexpected.append(record)
    return unexpected, allowed


def unexpected_findings(
    records: Iterable[Record],
    allowlist: Iterable[AllowRule | re.Pattern[str]],
) -> list[Record]:
    findings, _ = partition_findings(records, allowlist)
    return findings


def sanitize_report_error(raw: str) -> str:
    cleaned = _ANSI_RE.sub("", raw)
    cleaned = _CTRL_WS_RE.sub(" ", cleaned)
    cleaned = _CTRL_OTHER_RE.sub("", cleaned)
    cleaned = _BEARER_RE.sub("Bearer [REDACTED]", cleaned)
    cleaned = _JWT_RE.sub("[REDACTED_JWT]", cleaned)
    return cleaned.strip()


def patch_verify_report(
    report_path: Path,
    error_message: str = "",
    duration_ms: int = 0,
    *,
    passed: bool = False,
) -> bool:
    """Record the clean-logs data check result in verification/report.json."""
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
    case: dict[str, object] = {
        "id": "clean-logs",
        "name": "Clean logs gate (zero unexpected WARN/ERROR)",
        "source": "data",
        "area": "data",
        "project": "data",
        "status": "pass" if passed else "fail",
        "duration_ms": max(0, int(duration_ms)),
    }
    if not passed:
        case["error"] = sanitize_report_error(error_message)
    cases.append(case)
    doc["cases"] = cases
    if not passed:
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
        assert gcp_records[0].source == "gcp:bifrost", gcp_records[0]

        # 5b. Non-HuGo kube-system pod mentioning "hugo" in textPayload MUST NOT pass keep_cloud_entry.
        assert not keep_cloud_entry(
            {
                "severity": "ERROR",
                "resource": {"labels": {"namespace_name": "kube-system", "container_name": "coredns"}},
                "textPayload": "NXDOMAIN looking up hugo.internal",
            }
        )

        # 5c. Carried CR-014 fix: anchor_project propagates into sub_env["PROJECT"] so foreign backend.hcl SA is rejected.
        override_ctx = resolve_cloud_context(
            "hugo-override-99",
            {"PROJECT": "hugo-ci-ctx01", "READY_SKIP_GCLOUD_CONFIG": "1"},
            target_env="ci",
            repo_root=fake_repo,
        )
        assert override_ctx.project == "hugo-override-99", override_ctx
        assert override_ctx.impersonate_sa == "", f"foreign SA should be rejected: {override_ctx}"

        # 5d. DOCKER_BIN + explicit Compose project propagation in collect_docker_records.
        docker_args_log = tmp / "docker-args.json"
        docker_env_log = tmp / "docker-env.json"
        mock_docker = tmp / "mock-docker"
        mock_docker.write_text(
            "#!/usr/bin/env python3\n"
            "import json, os, pathlib, sys\n"
            f"pathlib.Path({str(docker_args_log)!r}).write_text(json.dumps(sys.argv[1:]), encoding='utf-8')\n"
            f"pathlib.Path({str(docker_env_log)!r}).write_text(json.dumps({{'COMPOSE_PROJECT_NAME': os.environ.get('COMPOSE_PROJECT_NAME')}}), encoding='utf-8')\n"
            "print('hugo-cloud-api-1  | 2026-12-12T16:00:00Z {\"level\":\"info\",\"msg\":\"ready\",\"outcome\":\"error\"}')\n"
            "print('hugo-otel-collector-1 | 2026-12-12T16:00:00Z 2026-12-12T16:00:00.000Z\\tinfo\\tservice\\tEverything is ready.')\n"
            "print('hugo-web-1 | 2026-12-12T16:00:00Z 2026/12/12 16:00:00 [notice] 1#1: start worker process')\n"
            "print('hugo-cloud-api-1  | 2026-12-12T16:00:01Z level=info msg=\"handled error\" route=/errors')\n"
            "print('hugo-cloud-api-1  | 2026-12-12T16:00:02Z level=warn msg=\"custom project warn\"')\n",
            encoding="utf-8",
        )
        mock_docker.chmod(mock_docker.stat().st_mode | stat.S_IXUSR)
        dock_records, dock_scanned = collect_docker_records(
            120,
            compose_project="hugo-custom-proj",
            docker_bin=str(mock_docker),
            env={"PATH": os.environ.get("PATH", "")},
        )
        dock_args = json.loads(docker_args_log.read_text(encoding="utf-8"))
        dock_env = json.loads(docker_env_log.read_text(encoding="utf-8"))
        assert dock_args[:3] == ["compose", "-p", "hugo-custom-proj"], dock_args
        assert dock_env["COMPOSE_PROJECT_NAME"] == "hugo-custom-proj", dock_env
        assert dock_scanned == 5, dock_scanned
        assert len(dock_records) == 1 and dock_records[0].severity == "WARN", dock_records

        # 5e. Structured non-JSON parsers (logfmt, Zap TSV, nginx, zerolog).
        assert parse_line_records("docker:hugo-otel", "2026-12-12T16:00:00Z\tinfo\tservice\tfailed=0 error=none") == []
        zap_warn = parse_line_record("docker:hugo-otel", "2026-12-12T16:00:00Z\twarn\texporter\tretrying batch")
        assert zap_warn and zap_warn.severity == "WARN"
        assert parse_line_records("docker:caddy", "2026/12/12 16:00:00 [notice] 1#1: error_log initialized") == []
        nginx_crit = parse_line_record("docker:caddy", "2026/12/12 16:00:00 [crit] 1#1: upstream timeout")
        assert nginx_crit and nginx_crit.severity == "ERROR"
        assert parse_line_records("docker:hugo-cloud-api", '{"level":"inf","msg":"handled error"}') == []
        zero_wrn = parse_line_record("docker:hugo-cloud-api", '{"level":"wrn","msg":"pool busy"}')
        zero_ftl = parse_line_record("docker:hugo-cloud-api", '{"level":"ftl","msg":"cannot bind"}')
        ansi_err = parse_line_record("docker:hugo-cloud-api", '\x1b[31mERROR\x1b[0m ansi colored failure')
        assert zero_wrn and zero_wrn.severity == "WARN"
        assert zero_ftl and zero_ftl.severity == "ERROR"
        assert ansi_err and ansi_err.severity == "ERROR" and "\x1b" not in ansi_err.message

        # 6. Verification report patching consistency (pass + fail + preserving prior failure).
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
        assert patch_verify_report(rep_path, duration_ms=15, passed=True)
        patched_pass = json.loads(rep_path.read_text(encoding="utf-8"))
        assert patched_pass["passed"] is True
        assert patched_pass["summary"]["total"] == 2 and patched_pass["summary"]["passed"] == 2 and patched_pass["summary"]["data"] == 1
        pass_case = [c for c in patched_pass["cases"] if c["id"] == "clean-logs"][0]
        assert pass_case["status"] == "pass" and "error" not in pass_case

        assert patch_verify_report(rep_path, "unexpected ERROR Bearer secret_token_123\r\nline2", duration_ms=42)
        patched = json.loads(rep_path.read_text(encoding="utf-8"))
        assert patched["passed"] is False
        assert patched["summary"]["total"] == 2
        assert patched["summary"]["passed"] == 1
        assert patched["summary"]["failed"] == 1
        assert patched["summary"]["data"] == 1
        clean_case = [c for c in patched["cases"] if c["id"] == "clean-logs"][0]
        assert clean_case["status"] == "fail"
        assert "secret_token_123" not in clean_case["error"]
        assert "\r" not in clean_case["error"] and "\n" not in clean_case["error"]
        assert "Bearer [REDACTED]" in clean_case["error"]

        # 7. Explicit allowlist management (empty default, YAML/JSON/text files, source scoping, fail-closed errors).
        assert read_allowlist([], env={}) == []
        yaml_allow = tmp / "allow.yaml"
        yaml_allow.write_text(
            "version: 1\n"
            "entries:\n"
            "  - id: known-cache-warm\n"
            "    source: '^docker:hugo-cloud-api$'\n"
            "    pattern: 'cache warming'\n"
            "    reason: 'expected cold startup warmup'\n"
            "    ticket: 'CAP-CLEAN-LOG-SWEEP'\n",
            encoding="utf-8",
        )
        json_allow = tmp / "allow.json"
        json_allow.write_text(
            json.dumps({"entries": [{"id": "json-rule", "pattern": "expected json notice"}]}),
            encoding="utf-8",
        )
        txt_allow = tmp / "allow.txt"
        txt_allow.write_text("# comment\nknown text warn\n", encoding="utf-8")

        yaml_rules = read_allowlist([], files=[yaml_allow], env={})
        other_svc_warn = Record("docker:hugo-web", "WARN", "cache warming", "cache warming")
        unexp, allowed = partition_findings([warn_rec, other_svc_warn, err_rec], yaml_rules)
        assert len(allowed) == 1 and allowed[0] == warn_rec
        assert len(unexp) == 2 and other_svc_warn in unexp and err_rec in unexp

        multi_rules = read_allowlist([], files=[json_allow, txt_allow], env={})
        assert len(multi_rules) == 2

        # Missing allowlist file and invalid regex must fail closed with RuntimeError.
        for bad_call in (
            lambda: read_allowlist(["[unclosed"], env={}),
            lambda: read_allowlist([], files=[tmp / "does-not-exist.yaml"], env={}),
        ):
            failed = False
            try:
                bad_call()
            except RuntimeError:
                failed = True
            assert failed, "expected fail-closed RuntimeError"

    allowlist = read_allowlist([r"cache warming"], env={})
    findings = unexpected_findings([warn_rec, err_rec], allowlist)
    assert len(findings) == 1 and findings[0].severity == "ERROR"
    print("selftest: ok")
    return 0


def main(argv: list[str] | None = None) -> int:
    started = time.monotonic()
    args = parse_args(argv)
    if args.selftest:
        return run_selftest()

    records: list[Record] = []
    scanned = 0
    sources: list[str] = []
    env_name = str(args.env or "local").strip().lower()
    verify_report_path = Path(args.verify_report) if args.verify_report else None

    try:
        allowlist = read_allowlist(args.allow, files=args.allowlist_file)
        cloud_ctx = resolve_cloud_context(args.project, target_env=env_name)
        project = cloud_ctx.project

        if env_name == "local":
            otel_path = Path(args.otel_log_file).expanduser() if args.otel_log_file else OTEL_LOG_FILE
            docker_records, docker_scanned = collect_docker_records(
                args.since_seconds,
                compose_project=args.compose_project,
            )
            otel_records, otel_scanned = collect_otel_file_records(
                args.since_seconds,
                otel_log_file=otel_path,
            )
            records.extend(docker_records)
            records.extend(otel_records)
            scanned += docker_scanned + otel_scanned
            otel_label = args.otel_log_file if args.otel_log_file else ".local/otel/logs.jsonl"
            sources.extend(["docker-compose", otel_label])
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
            patch_verify_report(verify_report_path, err_text, duration_ms=duration_ms, passed=False)
        summary = {"ok": False, "error": sanitize_report_error(str(exc)), "scanned": scanned, "sources": sources}
        if args.json:
            print(json.dumps(summary, indent=2))
        else:
            print(err_text, file=sys.stderr)
        return 2

    findings, allowed = partition_findings(records, allowlist)
    duration_ms = int((time.monotonic() - started) * 1000)
    summary = {
        "ok": not findings,
        "scanned": scanned,
        "sources": sources,
        "allowlist_rules": len(allowlist),
        "allowed_count": len(allowed),
        "unexpected": [
            {"source": item.source, "severity": item.severity, "message": sanitize_report_error(item.message)}
            for item in findings[: args.max_report]
        ],
        "truncated": max(0, len(findings) - args.max_report),
    }
    if verify_report_path is not None:
        if findings:
            preview = "; ".join(f"[{item.source}] {item.severity}: {item.message}" for item in findings[:5])
            if len(findings) > 5:
                preview += f"; ... ({len(findings) - 5} more)"
            patch_verify_report(
                verify_report_path,
                f"unexpected WARN/ERROR records found ({len(findings)} of {scanned} scanned): {preview}",
                duration_ms=duration_ms,
                passed=False,
            )
        else:
            patch_verify_report(verify_report_path, duration_ms=duration_ms, passed=True)

    if args.json:
        print(json.dumps(summary, indent=2))
    elif findings:
        print(
            f"unexpected WARN/ERROR records found ({len(findings)} of {scanned} scanned records from {', '.join(sources)}):",
            file=sys.stderr,
        )
        for item in findings[: args.max_report]:
            print(f"- [{item.source}] {item.severity}: {sanitize_report_error(item.message)}", file=sys.stderr)
        if len(findings) > args.max_report:
            print(f"- ... {len(findings) - args.max_report} more", file=sys.stderr)
    else:
        allowed_suffix = f" ({len(allowed)} allowlisted)" if allowed else ""
        print(f"clean logs OK: scanned {scanned} records from {', '.join(sources)}{allowed_suffix}")
    return 0 if not findings else 1


if __name__ == "__main__":
    sys.exit(main())

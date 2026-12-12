#!/usr/bin/env python3
"""Deterministic helper for Gate G0 (`scripts/gates/g0.sh`).

Subcommands:
  validate-version <version>
  gcp-sa-prepare --key-out <path>
  resolve-local-url --repo-root <dir> [--explicit <url>]
  resolve-dev-api-url --repo-root <dir> [--explicit <url>] [--ready-file <path>]
  check-healthz --url <url> --expected-version <ver> --out <path> [--insecure] [--timeout <sec>]
  record-step --file <jsonl> --step <name> --ok <0|1> --exit-code <n> [--stderr-file <path>] [--detail <text>]
  write-evidence --repo-root <dir> --state-dir <dir> --owners <path> --out <path> --version <ver> [--dev-version <ver>]
  redact
"""
from __future__ import annotations

import argparse
import datetime
import importlib.util
import json
import os
import re
import ssl
import sys
import tempfile
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path
from typing import Any

SCRIPT_DIR = Path(__file__).resolve().parent
REPO_ROOT_DEFAULT = SCRIPT_DIR.parents[2]


def _load_deploy_redact():
    """Load scripts/deploy/redact.py under an isolated module name so it never collides
    with scripts/ready/redact.py when scripts/ready/validate.py imports `redact`."""
    mod_path = REPO_ROOT_DEFAULT / "scripts" / "deploy" / "redact.py"
    spec = importlib.util.spec_from_file_location("_hugo_deploy_redact", str(mod_path))
    if spec is None or spec.loader is None:
        raise RuntimeError(f"unable to load redactor at {mod_path}")
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod.redact


_deploy_redact = _load_deploy_redact()

VERSION_RE = re.compile(r"^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.([0-9a-f]{9}|dev)$")
PROJECT_RE = re.compile(r"^[a-z][a-z0-9-]{4,28}[a-z0-9]$")
URL_RE = re.compile(r"https?://[^\s'\"<>]+")


def scrub(text: str) -> str:
    if not text:
        return ""
    return _deploy_redact(text)


def atomic_write_json(path: Path, payload: dict[str, Any]) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    fd, tmp = tempfile.mkstemp(prefix=".g0.", suffix=".tmp", dir=str(path.parent))
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as fh:
            json.dump(payload, fh, indent=2)
            fh.write("\n")
        os.chmod(tmp, 0o644)
        os.replace(tmp, path)
    except Exception:
        if os.path.exists(tmp):
            os.unlink(tmp)
        raise


def cmd_validate_version(args: argparse.Namespace) -> int:
    raw = (args.version or "").replace("\r", "")
    lines = [ln.strip() for ln in raw.splitlines() if ln.strip()]
    ver = lines[0] if len(lines) == 1 else raw.strip()
    if len(lines) == 1 and VERSION_RE.fullmatch(ver):
        print(ver)
        return 0
    sys.stderr.write(f"g0: invalid 5-part version {scrub(ver)!r}\n")
    return 1


def cmd_gcp_sa_prepare(args: argparse.Namespace) -> int:
    raw = os.environ.get("GCP_SA", "").strip()
    if not raw:
        return 3
    try:
        if raw.startswith("{"):
            doc = json.loads(raw)
        else:
            p = Path(raw)
            if not p.is_absolute() and args.caller_cwd:
                p = Path(args.caller_cwd) / p
            if not p.is_file():
                sys.stderr.write("g0: GCP_SA path does not exist or is unreadable\n")
                return 1
            doc = json.loads(p.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        sys.stderr.write("g0: GCP_SA is not valid service-account JSON\n")
        return 1

    if not isinstance(doc, dict) or doc.get("type") != "service_account":
        sys.stderr.write("g0: GCP_SA JSON must have type=service_account\n")
        return 1
    client_email = str(doc.get("client_email") or "").strip()
    private_key = str(doc.get("private_key") or "").strip()
    if not client_email or not private_key:
        sys.stderr.write("g0: GCP_SA JSON missing client_email or private_key\n")
        return 1

    key_out = Path(args.key_out)
    key_out.parent.mkdir(parents=True, exist_ok=True)
    fd = os.open(str(key_out), os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(fd, "w", encoding="utf-8") as fh:
        json.dump(doc, fh)

    project_id = str(doc.get("project_id") or "").strip()
    if not PROJECT_RE.fullmatch(project_id):
        project_id = ""
    print(project_id)
    return 0


def cmd_resolve_local_url(args: argparse.Namespace) -> int:
    url = (args.explicit or "").strip()
    if not url:
        url = (os.environ.get("G0_LOCAL_BASE_URL") or os.environ.get("HUGO_BASE_URL") or "").strip()
    if not url:
        repo_root = Path(args.repo_root)
        env_file = repo_root / "config" / "local.env"
        if env_file.is_file():
            sys.path.insert(0, str(repo_root / "scripts" / "ready"))
            import cloud_context  # type: ignore

            url = cloud_context.parse_dotenv_file(env_file).get("HUGO_BASE_URL", "").strip()
    if not url:
        url = "https://hugo.localtest.me"
    print(url.rstrip("/"))
    return 0


def _usable_url(candidate: str) -> str:
    c = (candidate or "").strip().rstrip("/")
    if not c or "unresolved.invalid" in c.lower():
        return ""
    if not c.startswith(("http://", "https://")):
        c = f"https://{c}"
    return c


def cmd_resolve_dev_project(args: argparse.Namespace) -> int:
    repo_root = Path(args.repo_root)
    try:
        sys.path.insert(0, str(repo_root / "scripts" / "ready"))
        import cloud_context  # type: ignore

        ctx = cloud_context.resolve_context(repo_root, "dev", "")
        proj = str(ctx.get("project") or "").strip()
        if PROJECT_RE.fullmatch(proj):
            print(proj)
            return 0
    except Exception:
        pass
    print("")
    return 0


def cmd_resolve_dev_api_url(args: argparse.Namespace) -> int:
    for cand in (
        args.explicit or "",
        os.environ.get("G0_DEV_API_URL", ""),
        os.environ.get("HUGO_DEV_API_URL", ""),
        os.environ.get("HUGO_API_URL", ""),
        os.environ.get("HUGO_API_BASE_URL", ""),
        os.environ.get("API_BASE_URL", ""),
        os.environ.get("EDGE_API_URL", ""),
    ):
        u = _usable_url(cand)
        if u:
            print(u)
            return 0

    if args.ready_file:
        rf = Path(args.ready_file)
        if rf.is_file():
            try:
                doc = json.loads(rf.read_text(encoding="utf-8"))
                for chk in doc.get("checks") or []:
                    if chk.get("id") in ("api-healthz", "api-planned"):
                        m = URL_RE.search(str(chk.get("detail") or ""))
                        if m:
                            parsed = urllib.parse.urlparse(m.group(0))
                            if parsed.scheme and parsed.netloc and "unresolved.invalid" not in parsed.netloc.lower():
                                print(f"{parsed.scheme}://{parsed.netloc}")
                                return 0
            except (OSError, ValueError):
                pass

    repo_root = Path(args.repo_root)
    try:
        sys.path.insert(0, str(repo_root / "scripts" / "ready"))
        import cloud_context  # type: ignore

        ctx = cloud_context.resolve_context(repo_root, "dev", "")
        u = _usable_url(str(ctx.get("api_url") or ""))
        if u:
            print(u)
            return 0
    except Exception:
        pass
    print("")
    return 0


def _build_healthz_url(base_or_full: str) -> str:
    raw = base_or_full.strip().rstrip("/")
    parsed = urllib.parse.urlparse(raw)
    if not parsed.path or parsed.path == "/":
        return f"{raw}/api/v1/healthz?all=true"
    if parsed.path.endswith("/api/v1/healthz"):
        qs = urllib.parse.parse_qs(parsed.query)
        if qs.get("all") != ["true"]:
            sep = "&" if parsed.query else "?"
            return f"{raw}{sep}all=true"
        return raw
    return f"{raw}/api/v1/healthz?all=true"


def cmd_check_healthz(args: argparse.Namespace) -> int:
    url = _build_healthz_url(args.url)
    expected = (args.expected_version or "").strip()
    timeout = float(args.timeout)

    ssl_ctx = None
    if url.startswith("https://"):
        if args.insecure:
            ssl_ctx = ssl._create_unverified_context()
        else:
            ssl_ctx = ssl.create_default_context()

    report: dict[str, Any] = {
        "ok": False,
        "url": scrub(url),
        "httpStatus": 0,
        "expectedVersion": expected,
        "version": "",
        "headerVersion": "",
        "allUp": False,
        "allVersionMatch": False,
        "services": [],
        "errors": [],
    }

    req = urllib.request.Request(url, headers={"Accept": "application/json"})
    raw_body = ""
    try:
        with urllib.request.urlopen(req, timeout=timeout, context=ssl_ctx) as resp:
            report["httpStatus"] = int(resp.status)
            report["headerVersion"] = (resp.headers.get("X-Hugo-Version") or "").strip()
            raw_body = resp.read().decode("utf-8", errors="replace")
    except urllib.error.HTTPError as exc:
        report["httpStatus"] = int(exc.code)
        report["headerVersion"] = (exc.headers.get("X-Hugo-Version") or "").strip() if exc.headers else ""
        report["errors"].append(f"HTTP {exc.code} from {scrub(url)}")
    except Exception as exc:
        report["errors"].append(f"request failed ({type(exc).__name__}): {scrub(str(exc))}")

    if report["httpStatus"] == 200:
        try:
            body = json.loads(raw_body)
        except ValueError:
            report["errors"].append("response body is not valid JSON")
            body = None

        if isinstance(body, dict):
            ver = str(body.get("version") or "").strip()
            all_up = body.get("allUp") is True
            all_match = body.get("allVersionMatch") is True
            services = body.get("services")
            report["version"] = ver
            report["allUp"] = all_up
            report["allVersionMatch"] = all_match

            if not VERSION_RE.fullmatch(ver):
                report["errors"].append(f"response version {ver!r} is not a valid 5-part version")
            if expected and ver != expected:
                report["errors"].append(f"response version {ver!r} != expected {expected!r}")
            if not report["headerVersion"]:
                report["errors"].append("X-Hugo-Version response header is missing")
            elif not VERSION_RE.fullmatch(report["headerVersion"]):
                report["errors"].append(
                    f"X-Hugo-Version {report['headerVersion']!r} is not a valid 5-part version"
                )
            elif expected and report["headerVersion"] != expected:
                report["errors"].append(
                    f"X-Hugo-Version {report['headerVersion']!r} != expected {expected!r}"
                )
            if not all_up:
                report["errors"].append("allUp is not true")
            if not all_match:
                report["errors"].append("allVersionMatch is not true")

            if not isinstance(services, list) or not services:
                report["errors"].append("services list is missing or empty")
            else:
                sanitized_services = []
                for svc in services:
                    if not isinstance(svc, dict):
                        report["errors"].append("non-object entry in services list")
                        continue
                    svc_name = str(svc.get("service") or "").strip()
                    status = str(svc.get("status") or "").strip()
                    svc_ver = str(svc.get("version") or "").strip()
                    vmatch = svc.get("versionMatch") is True
                    sanitized_services.append({
                        "service": svc_name,
                        "status": status,
                        "version": svc_ver,
                        "versionMatch": vmatch,
                    })
                    if not svc_name:
                        report["errors"].append("services entry missing 'service' name")
                    if status.lower() != "ok":
                        report["errors"].append(f"service {svc_name or '<unnamed>'} status={status!r} (expected 'ok')")
                    if not vmatch:
                        report["errors"].append(f"service {svc_name or '<unnamed>'} versionMatch is not true (version={svc_ver!r})")
                report["services"] = sanitized_services
        elif body is not None:
            report["errors"].append("response JSON must be an object")
    elif not report["errors"]:
        report["errors"].append(f"unexpected HTTP status {report['httpStatus']}")

    report["ok"] = len(report["errors"]) == 0
    atomic_write_json(Path(args.out), report)
    if not report["ok"]:
        sys.stderr.write(f"g0: healthz check failed ({scrub(url)}): {'; '.join(report['errors'])}\n")
        return 1
    return 0


def cmd_record_step(args: argparse.Namespace) -> int:
    stderr_text = ""
    if args.stderr_file:
        p = Path(args.stderr_file)
        if p.is_file():
            raw = p.read_text(encoding="utf-8", errors="replace").strip()
            if raw:
                lines = [ln.strip() for ln in raw.splitlines() if ln.strip()]
                stderr_text = scrub(" | ".join(lines[-4:]))[:400]
    detail = scrub(args.detail or "")
    entry = {
        "step": args.step,
        "ok": args.ok == "1",
        "exitCode": int(args.exit_code),
        "detail": detail or stderr_text,
    }
    out_path = Path(args.file)
    out_path.parent.mkdir(parents=True, exist_ok=True)
    with out_path.open("a", encoding="utf-8") as fh:
        fh.write(json.dumps(entry) + "\n")
    return 0


def _lookup_step_owner(owners: dict[str, Any], env_name: str, step: str) -> tuple[str, str]:
    entry = (owners.get("steps") or {}).get(env_name, {}).get(step)
    if isinstance(entry, dict):
        return str(entry.get("owner") or "INF-READY"), str(entry.get("action") or "")
    default = owners.get("default") or {}
    return str(default.get("owner") or "INF-READY"), str(default.get("action") or "")


def _lookup_check_owner(owners: dict[str, Any], env_name: str, check_id: str) -> tuple[str, str]:
    checks = owners.get("checks") or {}
    entry = checks.get(check_id)
    if isinstance(entry, dict):
        if env_name in entry and isinstance(entry[env_name], dict):
            sub = entry[env_name]
            return str(sub.get("owner") or "INF-READY"), str(sub.get("action") or "")
        if "owner" in entry:
            return str(entry.get("owner") or "INF-READY"), str(entry.get("action") or "")
    for pref in owners.get("prefixes") or []:
        if check_id.startswith(str(pref.get("prefix") or "")):
            return str(pref.get("owner") or "INF-READY"), str(pref.get("action") or "")
    default = owners.get("default") or {}
    return str(default.get("owner") or "INF-READY"), str(default.get("action") or "")


def _load_steps(path: Path) -> list[dict[str, Any]]:
    if not path.is_file():
        return []
    out: list[dict[str, Any]] = []
    for line in path.read_text(encoding="utf-8", errors="replace").splitlines():
        line = line.strip()
        if not line:
            continue
        try:
            obj = json.loads(line)
            if isinstance(obj, dict):
                out.append(obj)
        except ValueError:
            continue
    return out


def _load_json_obj(path: Path) -> dict[str, Any] | None:
    if not path.is_file():
        return None
    try:
        doc = json.loads(path.read_text(encoding="utf-8"))
        return doc if isinstance(doc, dict) else None
    except (OSError, ValueError):
        return None


def _sanitize_ready(doc: dict[str, Any]) -> dict[str, Any]:
    out = dict(doc)
    sanitized_checks = []
    for chk in doc.get("checks") or []:
        if not isinstance(chk, dict):
            continue
        sanitized_checks.append({
            "id": str(chk.get("id") or ""),
            "ok": chk.get("ok") is True,
            "status": scrub(str(chk.get("status") or "")),
            "detail": scrub(str(chk.get("detail") or "")),
            "fix": scrub(str(chk.get("fix") or "")),
        })
    out["checks"] = sanitized_checks
    return out


def _evaluate_env(
    env_name: str,
    state_dir: Path,
    owners: dict[str, Any],
    repo_root: Path,
    expected_version: str,
    required_steps: list[str],
    skipped_reason: str = "",
) -> tuple[dict[str, Any], list[dict[str, Any]]]:
    steps = _load_steps(state_dir / f"{env_name}.steps.jsonl")
    ready_raw = _load_json_obj(state_dir / f"{env_name}.ready.json")
    healthz = _load_json_obj(state_dir / f"{env_name}.healthz.json")

    if skipped_reason and not steps and ready_raw is None and healthz is None:
        return (
            {
                "ok": False,
                "skipped": True,
                "reason": skipped_reason,
                "version": "",
                "steps": [],
                "healthz": None,
                "ready": None,
            },
            [],
        )

    failures: list[dict[str, Any]] = []
    ready_doc = _sanitize_ready(ready_raw) if ready_raw is not None else None
    ready_red_rows = 0

    if ready_doc is not None:
        if ready_doc.get("env") != env_name:
            owner, action = _lookup_step_owner(owners, env_name, "ready")
            failures.append({
                "env": env_name,
                "source": "ready",
                "step": "ready",
                "checkId": "ready-env",
                "status": "env-mismatch",
                "owner": owner,
                "detail": f"ready.json env={ready_doc.get('env')!r} (expected {env_name!r})",
                "action": action,
            })
        ready_ver = str(ready_doc.get("version") or "").strip()
        if not VERSION_RE.fullmatch(ready_ver):
            owner, action = _lookup_step_owner(owners, env_name, "version")
            failures.append({
                "env": env_name,
                "source": "ready",
                "step": "version",
                "checkId": "ready-version",
                "status": "invalid-version",
                "owner": owner,
                "detail": f"ready.json version={ready_ver!r} is not a valid 5-part version",
                "action": action,
            })
        elif expected_version and ready_ver != expected_version:
            owner, action = _lookup_step_owner(owners, env_name, "version")
            failures.append({
                "env": env_name,
                "source": "ready",
                "step": "version",
                "checkId": "ready-version",
                "status": "version-mismatch",
                "owner": owner,
                "detail": f"ready.json version={ready_ver!r} != expected {expected_version!r}",
                "action": action,
            })

        checks = ready_doc.get("checks") or []
        if not checks:
            owner, action = _lookup_step_owner(owners, env_name, "ready")
            failures.append({
                "env": env_name,
                "source": "ready",
                "step": "ready",
                "checkId": "ready-empty",
                "status": "empty",
                "owner": owner,
                "detail": "ready.json contains no checks",
                "action": action,
            })

        for chk in checks:
            if chk.get("ok") is not True:
                ready_red_rows += 1
                cid = str(chk.get("id") or "unknown")
                owner, mapped_action = _lookup_check_owner(owners, env_name, cid)
                chk_fix = str(chk.get("fix") or "").strip()
                action = mapped_action if not chk_fix else f"{mapped_action} (check fix: {chk_fix})"
                failures.append({
                    "env": env_name,
                    "source": "ready",
                    "step": "ready",
                    "checkId": cid,
                    "status": str(chk.get("status") or "failed"),
                    "owner": owner,
                    "detail": str(chk.get("detail") or f"check {cid} failed"),
                    "action": action,
                })

        # Validate schema via scripts/ready/validate.py if present.
        schema_path = repo_root / "scripts" / "ready" / "schema.json"
        if schema_path.is_file():
            try:
                sys.path.insert(0, str(repo_root / "scripts" / "ready"))
                import validate as ready_validate  # type: ignore

                schema = json.loads(schema_path.read_text(encoding="utf-8"))
                schema_errs = ready_validate.validate_ready_doc(ready_doc, schema)
                if schema_errs:
                    owner, action = _lookup_step_owner(owners, env_name, "ready")
                    failures.append({
                        "env": env_name,
                        "source": "ready",
                        "step": "ready",
                        "checkId": "ready-schema",
                        "status": "invalid-schema",
                        "owner": owner,
                        "detail": scrub("; ".join(schema_errs[:3])),
                        "action": action,
                    })
            except Exception as exc:
                owner, action = _lookup_step_owner(owners, env_name, "ready")
                failures.append({
                    "env": env_name,
                    "source": "ready",
                    "step": "ready",
                    "checkId": "ready-schema",
                    "status": "error",
                    "owner": owner,
                    "detail": f"ready schema validation error: {type(exc).__name__}",
                    "action": action,
                })

    steps_by_name = {s["step"]: s for s in steps}
    for s in steps:
        sname = s["step"]
        if s.get("ok") is True:
            continue
        # When `ready` failed and concrete red rows were already attributed from ready.json,
        # keep the concrete row owners (e.g. INF-TF-EDGE) without duplicating a generic INF-READY failure.
        if sname == "ready" and ready_red_rows > 0:
            continue
        if sname == "healthz-fleet" and healthz is not None and not healthz.get("ok"):
            owner, action = _lookup_step_owner(owners, env_name, "healthz-fleet")
            errs = "; ".join(healthz.get("errors") or [])
            failures.append({
                "env": env_name,
                "source": "healthz",
                "step": "healthz-fleet",
                "checkId": "api-fleet",
                "status": str(healthz.get("httpStatus") or "error"),
                "owner": owner,
                "detail": scrub(errs or s.get("detail") or "fleet healthz failed"),
                "action": action,
            })
            continue
        owner, action = _lookup_step_owner(owners, env_name, sname)
        if sname == "healthz-fleet" and "unresolved" in str(s.get("detail") or "").lower():
            owner, action = _lookup_check_owner(owners, env_name, "cloud-urls")
        failures.append({
            "env": env_name,
            "source": "step",
            "step": sname,
            "checkId": sname,
            "status": f"exit-{s.get('exitCode', 1)}",
            "owner": owner,
            "detail": scrub(str(s.get("detail") or f"step {sname} failed")),
            "action": action,
        })

    all_required_passed = all(
        steps_by_name.get(req, {}).get("ok") is True for req in required_steps
    )
    ready_ok = (
        ready_doc is not None
        and ready_doc.get("ok") is True
        and ready_doc.get("env") == env_name
        and bool(ready_doc.get("checks"))
        and ready_red_rows == 0
    )
    healthz_ok = (
        healthz is not None
        and healthz.get("ok") is True
        and healthz.get("allUp") is True
        and healthz.get("allVersionMatch") is True
    )
    env_ok = all_required_passed and ready_ok and healthz_ok and len(failures) == 0

    reported_ver = ""
    if healthz and healthz.get("version"):
        reported_ver = str(healthz["version"])
    elif ready_doc and ready_doc.get("version"):
        reported_ver = str(ready_doc["version"])
    elif expected_version:
        reported_ver = expected_version

    return (
        {
            "ok": env_ok,
            "version": reported_ver,
            "steps": steps,
            "healthz": healthz,
            "ready": ready_doc,
        },
        failures,
    )


def cmd_write_evidence(args: argparse.Namespace) -> int:
    repo_root = Path(args.repo_root)
    state_dir = Path(args.state_dir)
    owners = json.loads(Path(args.owners).read_text(encoding="utf-8"))
    out_path = Path(args.out)

    local_ver = (args.version or "").strip()
    dev_ver = (args.dev_version or "").strip() or local_ver

    local_section, local_failures = _evaluate_env(
        env_name="local",
        state_dir=state_dir,
        owners=owners,
        repo_root=repo_root,
        expected_version=local_ver if VERSION_RE.fullmatch(local_ver) else "",
        required_steps=["version", "up", "ready", "verify-otel", "openapi-sync", "verify-smoke", "healthz-fleet"],
    )

    dev_skipped_reason = "" if local_section["ok"] else "skipped because local gate failed"
    dev_section, dev_failures = _evaluate_env(
        env_name="dev",
        state_dir=state_dir,
        owners=owners,
        repo_root=repo_root,
        expected_version=dev_ver if VERSION_RE.fullmatch(dev_ver) else "",
        required_steps=["cloud-up", "ready", "healthz-fleet"],
        skipped_reason=dev_skipped_reason,
    )

    all_failures = local_failures + dev_failures
    overall_ok = bool(local_section["ok"] and dev_section["ok"] and not all_failures)

    payload = {
        "gate": "G0",
        "ticket": "G0-GATE",
        "version": local_ver,
        "checkedAt": datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "ok": overall_ok,
        "status": "pass" if overall_ok else "fail",
        "local": local_section,
        "dev": dev_section,
        "failures": all_failures,
    }
    atomic_write_json(out_path, payload)

    if overall_ok:
        print(
            f"[G0-GATE] PASS version={local_ver} local=ok dev=ok "
            f"out={out_path}"
        )
        return 0

    sys.stderr.write(
        f"[G0-GATE] FAIL version={scrub(local_ver)} "
        f"local={'ok' if local_section['ok'] else 'fail'} "
        f"dev={'ok' if dev_section['ok'] else 'fail'} "
        f"out={out_path}\n"
    )
    for f in all_failures:
        sys.stderr.write(
            f"  [FAIL] env={f['env']} check={f['checkId']} owner={f['owner']} "
            f"status={f['status']}: {f['detail']}\n"
            f"         action: {f['action']}\n"
        )
    return 1


def cmd_redact(_args: argparse.Namespace) -> int:
    sys.stdout.write(scrub(sys.stdin.read()))
    return 0


def build_parser() -> argparse.ArgumentParser:
    p = argparse.ArgumentParser(description="Gate G0 helper")
    sub = p.add_subparsers(dest="cmd", required=True)

    p_ver = sub.add_parser("validate-version")
    p_ver.add_argument("--version", required=True)
    p_ver.set_defaults(func=cmd_validate_version)

    p_sa = sub.add_parser("gcp-sa-prepare")
    p_sa.add_argument("--key-out", required=True)
    p_sa.add_argument("--caller-cwd", default="")
    p_sa.set_defaults(func=cmd_gcp_sa_prepare)

    p_lu = sub.add_parser("resolve-local-url")
    p_lu.add_argument("--repo-root", required=True)
    p_lu.add_argument("--explicit", default="")
    p_lu.set_defaults(func=cmd_resolve_local_url)

    p_dp = sub.add_parser("resolve-dev-project")
    p_dp.add_argument("--repo-root", required=True)
    p_dp.set_defaults(func=cmd_resolve_dev_project)

    p_du = sub.add_parser("resolve-dev-api-url")
    p_du.add_argument("--repo-root", required=True)
    p_du.add_argument("--explicit", default="")
    p_du.add_argument("--ready-file", default="")
    p_du.set_defaults(func=cmd_resolve_dev_api_url)

    p_hz = sub.add_parser("check-healthz")
    p_hz.add_argument("--url", required=True)
    p_hz.add_argument("--expected-version", default="")
    p_hz.add_argument("--out", required=True)
    p_hz.add_argument("--insecure", action="store_true")
    p_hz.add_argument("--timeout", default="15")
    p_hz.set_defaults(func=cmd_check_healthz)

    p_rs = sub.add_parser("record-step")
    p_rs.add_argument("--file", required=True)
    p_rs.add_argument("--step", required=True)
    p_rs.add_argument("--ok", choices=("0", "1"), required=True)
    p_rs.add_argument("--exit-code", required=True)
    p_rs.add_argument("--stderr-file", default="")
    p_rs.add_argument("--detail", default="")
    p_rs.set_defaults(func=cmd_record_step)

    p_we = sub.add_parser("write-evidence")
    p_we.add_argument("--repo-root", required=True)
    p_we.add_argument("--state-dir", required=True)
    p_we.add_argument("--owners", required=True)
    p_we.add_argument("--out", required=True)
    p_we.add_argument("--version", default="")
    p_we.add_argument("--dev-version", default="")
    p_we.set_defaults(func=cmd_write_evidence)

    p_rd = sub.add_parser("redact")
    p_rd.set_defaults(func=cmd_redact)
    return p


def main(argv: list[str] | None = None) -> int:
    parser = build_parser()
    args = parser.parse_args(argv)
    return int(args.func(args))


if __name__ == "__main__":
    raise SystemExit(main())

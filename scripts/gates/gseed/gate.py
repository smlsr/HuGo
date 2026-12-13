#!/usr/bin/env python3
"""Gate G-SEED helper CLI (docs/spec/SEED.md, docs/spec/VERIFICATION.md).

Subcommands:
  record-step  Write a single command step outcome JSON file (scrubbing stderr).
  run-live     Verify fake IdP discovery, sign in all 11 canonical personas via
               the ingress SSO flow, verify GET / and GET /api/v1/bots returns
               the 4 seeded Acme bots for owner@acme.test.
  assemble     Combine step results, seed_coverage.py output, and live checks
               into atomic gates/G-SEED.json compatible with scripts/release/cut.sh.
"""

from __future__ import annotations

import argparse
from datetime import datetime, timezone
import http.cookiejar
import importlib.util
import json
import os
from pathlib import Path
import re
import secrets
import ssl
import sys
import urllib.error
import urllib.parse
import urllib.request
from typing import Any

sys.dont_write_bytecode = True


GATE_ID = "G-SEED"
TICKET_ID = "G-SEED"
SERVICE_NAME = "gseed"
FIVE_PART_VERSION_RE = re.compile(r"^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.([0-9a-f]{9}|dev)$")
OWNER_ACME_EMAIL = "owner@acme.test"
ACME_SLUG = "acme"

SCRIPT_DIR = Path(__file__).resolve().parent
REPO_ROOT = SCRIPT_DIR.parents[2]


def _load_module(name: str, path: Path) -> Any:
    spec = importlib.util.spec_from_file_location(name, str(path))
    if spec is None or spec.loader is None:
        raise RuntimeError(f"unable to load module {name} from {path}")
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


_REDACT_MOD: Any = None


def redact_text(text: str, extra_secrets: list[str] | None = None) -> str:
    """Scrub credentials, JWTs, secrets, and emails using scripts/deploy/redact.py."""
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
                _REDACT_MOD = _load_module("hugo_deploy_redact_gseed", redact_path)
            except Exception:
                _REDACT_MOD = False
        else:
            _REDACT_MOD = False
    if _REDACT_MOD and hasattr(_REDACT_MOD, "redact"):
        return str(_REDACT_MOD.redact(scrubbed))
    # Fail-closed fallback scrubber if redact.py cannot be loaded.
    scrubbed = re.sub(r"(?i)\b(Bearer|Basic)\s+\S+", r"\1 <redacted-token>", scrubbed)
    scrubbed = re.sub(
        r"\beyJ[A-Za-z0-9_-]+\.eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]*\b",
        "<redacted-token>",
        scrubbed,
    )
    scrubbed = re.sub(
        r"(?<![A-Za-z0-9._%+-])[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}\b",
        "<redacted-email>",
        scrubbed,
    )
    return scrubbed


def utc_now() -> str:
    return datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


def extract_commit_from_version(version: str) -> str:
    parts = (version or "").strip().split(".")
    if len(parts) == 5 and parts[4]:
        return parts[4]
    return os.environ.get("COMMIT_HASH", "dev")


def emit_structured_log(
    *,
    level: str,
    version: str,
    run_id: str,
    trace_id: str,
    outcome: str,
    account_id: str = "",
    bot_id: str = "",
    extra: dict[str, Any] | None = None,
) -> None:
    """Emit structured `seed.g_seed` JSON log when GSEED_LOG_JSON=1 (zero secrets/emails)."""
    if os.environ.get("GSEED_LOG_JSON", "0") != "1":
        return
    record: dict[str, Any] = {
        "ts": utc_now(),
        "level": level,
        "msg": "seed.g_seed",
        "service": SERVICE_NAME,
        "version": version or "unknown",
        "commit": extract_commit_from_version(version),
        "trace_id": trace_id,
        "span_id": secrets.token_hex(8),
        "account_id": account_id,
        "bot_id": bot_id,
        "run_id": run_id,
        "outcome": outcome,
    }
    if extra:
        for k, v in extra.items():
            if k not in record:
                record[k] = v
    sys.stderr.write(json.dumps(record, separators=(",", ":")) + "\n")


def write_json_atomic(path: Path, payload: dict[str, Any]) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    tmp = path.with_name(f".{path.name}.{os.getpid()}.tmp")
    tmp.write_text(json.dumps(payload, indent=2, sort_keys=False) + "\n", encoding="utf-8")
    os.replace(tmp, path)


def read_json_optional(path: Path | None) -> dict[str, Any] | None:
    if path is None or not path.is_file():
        return None
    try:
        data = json.loads(path.read_text(encoding="utf-8"))
        return data if isinstance(data, dict) else None
    except Exception:
        return None


class _NoRedirectHandler(urllib.request.HTTPRedirectHandler):
    """Stop at each 3xx hop so the gate inspects redirect targets and keeps cookies."""

    def redirect_request(self, req, fp, code, msg, headers, newurl):  # type: ignore[override]
        return None

    def http_error_301(self, req, fp, code, msg, headers):  # type: ignore[override]
        return fp

    def http_error_302(self, req, fp, code, msg, headers):  # type: ignore[override]
        return fp

    def http_error_303(self, req, fp, code, msg, headers):  # type: ignore[override]
        return fp

    def http_error_307(self, req, fp, code, msg, headers):  # type: ignore[override]
        return fp

    def http_error_308(self, req, fp, code, msg, headers):  # type: ignore[override]
        return fp


def _build_ssl_context(base_url: str, insecure: bool) -> ssl.SSLContext | None:
    parsed = urllib.parse.urlparse(base_url)
    if parsed.scheme != "https":
        return None
    if insecure:
        return ssl._create_unverified_context()
    return ssl.create_default_context()


def _http_request(
    url: str,
    *,
    headers: dict[str, str] | None = None,
    cookie_jar: http.cookiejar.CookieJar | None = None,
    ssl_ctx: ssl.SSLContext | None = None,
    timeout: float = 15.0,
) -> tuple[int, dict[str, str], str]:
    handlers: list[Any] = [_NoRedirectHandler()]
    if cookie_jar is not None:
        handlers.append(urllib.request.HTTPCookieProcessor(cookie_jar))
    if ssl_ctx is not None:
        handlers.append(urllib.request.HTTPSHandler(context=ssl_ctx))
    opener = urllib.request.build_opener(*handlers)
    req = urllib.request.Request(url, headers=headers or {}, method="GET")
    try:
        with opener.open(req, timeout=timeout) as resp:
            status = int(getattr(resp, "status", resp.getcode()))
            resp_headers = {k.lower(): v for k, v in resp.headers.items()}
            body = resp.read().decode("utf-8", errors="replace")
            return status, resp_headers, body
    except urllib.error.HTTPError as exc:
        resp_headers = {k.lower(): v for k, v in exc.headers.items()} if exc.headers else {}
        try:
            body = exc.read().decode("utf-8", errors="replace")
        except Exception:
            body = ""
        return int(exc.code), resp_headers, body


def _same_origin_or_allowed(base_url: str, target_url: str) -> bool:
    base = urllib.parse.urlparse(base_url)
    tgt = urllib.parse.urlparse(target_url)
    if tgt.scheme not in ("http", "https") or base.scheme not in ("http", "https"):
        return False
    base_port = base.port or (443 if base.scheme == "https" else 80)
    tgt_port = tgt.port or (443 if tgt.scheme == "https" else 80)
    return (
        tgt.scheme.lower() == base.scheme.lower()
        and (tgt.hostname or "").lower() == (base.hostname or "").lower()
        and tgt_port == base_port
    )


def _check_fake_idp(base_url: str, ssl_ctx: ssl.SSLContext | None, timeout: float) -> dict[str, Any]:
    disc_url = f"{base_url}/fake/idp/.well-known/openid-configuration"
    jwks_url = f"{base_url}/fake/idp/jwks"
    result: dict[str, Any] = {
        "ok": False,
        "discovery_url": disc_url,
        "discovery_status": 0,
        "jwks_status": 0,
        "issuer": "",
        "key_count": 0,
        "error": "",
    }
    try:
        status, _, body = _http_request(
            disc_url,
            headers={"Accept": "application/json"},
            ssl_ctx=ssl_ctx,
            timeout=timeout,
        )
        result["discovery_status"] = status
        if status != 200:
            result["error"] = f"fake IdP discovery returned HTTP {status}: {redact_text(body[:200])}"
            return result
        doc = json.loads(body)
        if not isinstance(doc, dict):
            result["error"] = "fake IdP discovery body is not a JSON object"
            return result
        for req_key in ("issuer", "authorization_endpoint", "token_endpoint", "jwks_uri"):
            if not str(doc.get(req_key) or "").strip():
                result["error"] = f"fake IdP discovery missing required field {req_key!r}"
                return result
        result["issuer"] = str(doc["issuer"])

        j_status, _, j_body = _http_request(
            jwks_url,
            headers={"Accept": "application/json"},
            ssl_ctx=ssl_ctx,
            timeout=timeout,
        )
        result["jwks_status"] = j_status
        if j_status != 200:
            result["error"] = f"fake IdP JWKS returned HTTP {j_status}: {redact_text(j_body[:200])}"
            return result
        j_doc = json.loads(j_body)
        keys = j_doc.get("keys") if isinstance(j_doc, dict) else None
        if not isinstance(keys, list) or len(keys) == 0:
            result["error"] = "fake IdP JWKS returned zero signing keys"
            return result
        result["key_count"] = len(keys)
        result["ok"] = True
        return result
    except Exception as exc:
        result["error"] = redact_text(str(exc))
        return result


def _signin_persona(
    *,
    base_url: str,
    return_to: str,
    persona: dict[str, Any],
    ssl_ctx: ssl.SSLContext | None,
    timeout: float,
) -> tuple[dict[str, Any], str]:
    """Drive the real fake-IdP SSO login flow for one persona.

    Returns (sanitized_result_dict, access_token_in_memory_only).
    On auth refusal or error, NEVER includes email, tokens, or codes in result or errors.
    """
    email = str(persona["email"])
    user_id = str(persona["user_id"])
    account_id = str(persona["account_id"])
    account_slug = str(persona["account_slug"])
    role = str(persona["role"])
    safe_label = f"{account_slug or 'unknown'}/{role or 'unknown'} ({user_id})"

    rec: dict[str, Any] = {
        "user_id": user_id,
        "account_id": account_id,
        "account_slug": account_slug,
        "role": role,
        "ok": False,
        "start_status": 0,
        "authorize_status": 0,
        "sso_status": 0,
        "me_status": 0,
        "error": "",
    }
    jar = http.cookiejar.CookieJar()
    extra_secrets = [email]

    try:
        # Hop 1: GET /api/v1/auth/sso/start?idp=fake&return_to=...&login_hint=<email>
        start_qs = urllib.parse.urlencode({
            "idp": "fake",
            "return_to": return_to,
            "login_hint": email,
        })
        start_url = f"{base_url}/api/v1/auth/sso/start?{start_qs}"
        st1, hdr1, body1 = _http_request(
            start_url,
            headers={"Accept": "application/json"},
            cookie_jar=jar,
            ssl_ctx=ssl_ctx,
            timeout=timeout,
        )
        rec["start_status"] = st1
        if st1 not in (302, 303, 307):
            rec["error"] = (
                f"ssoStart refused for {safe_label} with HTTP {st1}: "
                f"{redact_text(body1[:240], extra_secrets)}"
            )
            return rec, ""
        loc1 = hdr1.get("location", "").strip()
        if not loc1:
            rec["error"] = f"ssoStart for {safe_label} returned HTTP {st1} without Location header"
            return rec, ""
        auth_url = urllib.parse.urljoin(start_url, loc1)
        if not _same_origin_or_allowed(base_url, auth_url):
            rec["error"] = f"ssoStart for {safe_label} redirected off-origin"
            return rec, ""

        # Hop 2: GET /fake/idp/authorize?...
        st2, hdr2, body2 = _http_request(
            auth_url,
            headers={"Accept": "application/json"},
            cookie_jar=jar,
            ssl_ctx=ssl_ctx,
            timeout=timeout,
        )
        rec["authorize_status"] = st2
        if st2 not in (302, 303, 307):
            rec["error"] = (
                f"fake IdP /authorize failed for {safe_label} with HTTP {st2}: "
                f"{redact_text(body2[:240], extra_secrets)}"
            )
            return rec, ""
        loc2 = hdr2.get("location", "").strip()
        if not loc2:
            rec["error"] = f"fake IdP /authorize for {safe_label} returned HTTP {st2} without Location header"
            return rec, ""
        cb_url = urllib.parse.urljoin(auth_url, loc2)
        if not _same_origin_or_allowed(base_url, cb_url):
            rec["error"] = f"fake IdP /authorize for {safe_label} redirected off-origin"
            return rec, ""

        cb_qs = urllib.parse.parse_qs(urllib.parse.urlparse(cb_url).query)
        if cb_qs.get("error"):
            err_code = redact_text(cb_qs["error"][0], extra_secrets)
            rec["error"] = f"fake IdP /authorize returned OAuth error={err_code!r} for {safe_label}"
            return rec, ""
        if not cb_qs.get("code") or not cb_qs.get("state"):
            rec["error"] = f"fake IdP /authorize redirect missing code or state for {safe_label}"
            return rec, ""

        # Hop 3: GET /api/v1/auth/sso/callback?code=...&state=... (JSON session)
        st3, _, body3 = _http_request(
            cb_url,
            headers={"Accept": "application/json"},
            cookie_jar=jar,
            ssl_ctx=ssl_ctx,
            timeout=timeout,
        )
        rec["sso_status"] = st3
        if st3 != 200:
            rec["error"] = (
                f"ssoCallback refused for {safe_label} with HTTP {st3}: "
                f"{redact_text(body3[:240], extra_secrets)}"
            )
            return rec, ""

        try:
            sess = json.loads(body3)
        except ValueError:
            rec["error"] = f"ssoCallback for {safe_label} returned non-JSON body"
            return rec, ""
        if not isinstance(sess, dict):
            rec["error"] = f"ssoCallback for {safe_label} returned non-object JSON"
            return rec, ""

        access_token = str(sess.get("access_token") or "").strip()
        refresh_token = str(sess.get("refresh_token") or "").strip()
        if access_token:
            extra_secrets.append(access_token)
        if refresh_token:
            extra_secrets.append(refresh_token)
        if not access_token:
            rec["error"] = f"ssoCallback for {safe_label} omitted access_token"
            return rec, ""

        sess_acct = str(sess.get("account_id") or "").strip()
        if sess_acct and account_id and sess_acct != account_id:
            rec["error"] = (
                f"ssoCallback for {safe_label} returned account_id={sess_acct!r}, "
                f"expected {account_id!r}"
            )
            return rec, ""

        sess_email = str(sess.get("email") or "").strip().lower()
        if sess_email and sess_email != email.lower():
            rec["error"] = f"ssoCallback for {safe_label} returned mismatched identity email"
            return rec, ""

        # Hop 4: GET /api/v1/me with issued Bearer access_token
        me_url = f"{base_url}/api/v1/me"
        st4, _, body4 = _http_request(
            me_url,
            headers={
                "Accept": "application/json",
                "Authorization": f"Bearer {access_token}",
            },
            ssl_ctx=ssl_ctx,
            timeout=timeout,
        )
        rec["me_status"] = st4
        if st4 != 200:
            rec["error"] = (
                f"GET /api/v1/me failed for {safe_label} with HTTP {st4}: "
                f"{redact_text(body4[:240], extra_secrets)}"
            )
            return rec, ""

        try:
            me_doc = json.loads(body4)
        except ValueError:
            rec["error"] = f"GET /api/v1/me for {safe_label} returned non-JSON body"
            return rec, ""
        if not isinstance(me_doc, dict):
            rec["error"] = f"GET /api/v1/me for {safe_label} returned non-object JSON"
            return rec, ""

        me_acct = str(me_doc.get("account_id") or me_doc.get("acct") or "").strip()
        if account_id and me_acct != account_id:
            rec["error"] = (
                f"GET /api/v1/me for {safe_label} returned account_id={me_acct!r}, "
                f"expected {account_id!r}"
            )
            return rec, ""

        me_uid = str(me_doc.get("user_id") or me_doc.get("id") or "").strip()
        if user_id and me_uid and me_uid != user_id:
            rec["error"] = (
                f"GET /api/v1/me for {safe_label} returned user_id={me_uid!r}, "
                f"expected {user_id!r}"
            )
            return rec, ""

        rec["ok"] = True
        rec["persona"] = email
        return rec, access_token
    except Exception as exc:
        rec["error"] = f"sign-in error for {safe_label}: {redact_text(str(exc), extra_secrets)}"
        return rec, ""


def _check_owner_bots(
    *,
    base_url: str,
    owner_token: str,
    expected_bots: list[str],
    foreign_bots: list[str],
    ssl_ctx: ssl.SSLContext | None,
    timeout: float,
) -> dict[str, Any]:
    """Verify GET / returns 200 HTML and GET /api/v1/bots as owner@acme.test shows the 4 Acme bots."""
    result: dict[str, Any] = {
        "ok": False,
        "web_root_url": f"{base_url}/",
        "web_root_status": 0,
        "api_bots_url": f"{base_url}/api/v1/bots",
        "api_bots_status": 0,
        "expected_bots": sorted(expected_bots),
        "observed_bots": [],
        "observed_count": 0,
        "missing_bots": sorted(expected_bots),
        "unexpected_foreign_bots": [],
        "error": "",
    }
    extra_secrets = [owner_token] if owner_token else []

    # 1. Verify ingress web root `/` loads HTTP 200 HTML
    try:
        web_status, web_hdrs, web_body = _http_request(
            f"{base_url}/",
            headers={"Accept": "text/html,application/xhtml+xml,*/*"},
            ssl_ctx=ssl_ctx,
            timeout=timeout,
        )
        result["web_root_status"] = web_status
        if web_status != 200:
            result["error"] = (
                f"GET {base_url}/ returned HTTP {web_status}: "
                f"{redact_text(web_body[:200], extra_secrets)}"
            )
            return result
        if not web_body.strip():
            result["error"] = f"GET {base_url}/ returned an empty response body"
            return result
        ctype = web_hdrs.get("content-type", "").lower()
        if ctype and "html" not in ctype:
            result["error"] = f"GET {base_url}/ returned unexpected Content-Type {ctype!r}"
            return result
    except Exception as exc:
        result["error"] = f"GET {base_url}/ failed: {redact_text(str(exc), extra_secrets)}"
        return result

    if not owner_token:
        result["error"] = "owner@acme.test sign-in did not produce an access token"
        return result

    # 2. Verify GET /api/v1/bots as owner@acme.test returns the 4 seeded Acme bots
    try:
        api_status, _, api_body = _http_request(
            f"{base_url}/api/v1/bots",
            headers={
                "Accept": "application/json",
                "Authorization": f"Bearer {owner_token}",
            },
            ssl_ctx=ssl_ctx,
            timeout=timeout,
        )
        result["api_bots_status"] = api_status
        if api_status != 200:
            result["error"] = (
                f"GET {base_url}/api/v1/bots returned HTTP {api_status}: "
                f"{redact_text(api_body[:240], extra_secrets)}"
            )
            return result
        doc = json.loads(api_body)
        if not isinstance(doc, dict) or not isinstance(doc.get("items"), list):
            result["error"] = "GET /api/v1/bots response missing 'items' array"
            return result
        items = doc["items"]
        observed = sorted(
            str(item.get("name") or item.get("slug") or "").strip().lower()
            for item in items
            if isinstance(item, dict) and (item.get("name") or item.get("slug"))
        )
        expected_sorted = sorted(b.lower() for b in expected_bots)
        foreign_set = {b.lower() for b in foreign_bots}
        observed_set = set(observed)

        missing = [b for b in expected_sorted if b not in observed_set]
        unexpected_foreign = sorted(b for b in observed_set if b in foreign_set)

        result["observed_bots"] = observed
        result["observed_count"] = len(items)
        result["missing_bots"] = missing
        result["unexpected_foreign_bots"] = unexpected_foreign

        if unexpected_foreign:
            result["error"] = (
                f"cross-tenant leak: owner@acme.test saw foreign bots {unexpected_foreign}"
            )
            return result
        if missing:
            result["error"] = (
                f"owner@acme.test missing expected seeded bots {missing} "
                f"(observed={observed})"
            )
            return result
        if len(items) != len(expected_sorted):
            result["error"] = (
                f"owner@acme.test expected exactly {len(expected_sorted)} seeded bots, "
                f"got {len(items)} ({observed})"
            )
            return result

        result["ok"] = True
        return result
    except Exception as exc:
        result["error"] = f"GET /api/v1/bots failed: {redact_text(str(exc), extra_secrets)}"
        return result


def cmd_record_step(args: argparse.Namespace) -> int:
    stderr_text = ""
    if args.stderr_file and Path(args.stderr_file).is_file():
        stderr_text = Path(args.stderr_file).read_text(encoding="utf-8", errors="replace")
    stdout_text = ""
    if args.stdout_file and Path(args.stdout_file).is_file():
        stdout_text = Path(args.stdout_file).read_text(encoding="utf-8", errors="replace")

    payload = {
        "name": args.name,
        "ok": args.exit_code == 0,
        "skipped": bool(args.skipped),
        "exitCode": int(args.exit_code),
        "durationMs": int(args.duration_ms),
        "detail": redact_text(args.detail or ""),
        "stdout": redact_text(stdout_text.strip()[-1000:]) if args.exit_code != 0 else "",
        "stderr": redact_text(stderr_text.strip()[-2000:]) if stderr_text.strip() else "",
    }
    write_json_atomic(Path(args.out), payload)
    return 0


def cmd_run_live(args: argparse.Namespace) -> int:
    repo_root = Path(args.repo_root).resolve()
    base_url = args.base_url.rstrip("/")
    run_id = secrets.token_hex(12)
    trace_id = secrets.token_hex(16)
    version = args.version or ""

    try:
        seed_cov = _load_module("hugo_seed_coverage", SCRIPT_DIR.parent / "seed_coverage.py")
        manifest_data = seed_cov.load_seed_manifests(repo_root / "seed/manifests")
        personas = seed_cov.extract_seeded_personas(manifest_data)
    except Exception as exc:
        err_msg = redact_text(f"failed to load seed manifests for live verification: {exc}")
        payload = {
            "ok": False,
            "status": "fail",
            "baseUrl": base_url,
            "checkedAt": utc_now(),
            "runId": run_id,
            "fakeIdp": {"ok": False, "error": err_msg},
            "personas": {"ok": False, "expected_count": 0, "signed_in_count": 0, "results": []},
            "ownerBots": {"ok": False, "error": err_msg},
        }
        write_json_atomic(Path(args.out), payload)
        return 1

    # Derive expected Acme bots & foreign Globex bots dynamically from 110-bots.yaml.
    accounts_by_slug = {
        str(a.get("slug") or "").lower(): str(a.get("id") or "")
        for a in manifest_data["table_records"].get("accounts", [])
    }
    acme_id = accounts_by_slug.get(ACME_SLUG, "")
    expected_acme_bots = sorted(
        str(b.get("name") or "").strip().lower()
        for b in manifest_data["table_records"].get("bots", [])
        if str(b.get("account_id") or "") == acme_id and b.get("deleted_at") is None
    )
    foreign_bots = sorted(
        str(b.get("name") or "").strip().lower()
        for b in manifest_data["table_records"].get("bots", [])
        if str(b.get("account_id") or "") != acme_id and b.get("deleted_at") is None
    )

    return_to = (args.return_to or f"{base_url}/api/v1/auth/sso/callback").strip()
    ssl_ctx = _build_ssl_context(base_url, bool(args.insecure))
    timeout = float(args.timeout)

    idp_result = _check_fake_idp(base_url, ssl_ctx, timeout)
    emit_structured_log(
        level="info" if idp_result["ok"] else "error",
        version=version,
        run_id=run_id,
        trace_id=trace_id,
        outcome="fake_idp_ok" if idp_result["ok"] else "fake_idp_failed",
    )

    persona_results: list[dict[str, Any]] = []
    owner_token = ""
    for persona in personas:
        rec, tok = _signin_persona(
            base_url=base_url,
            return_to=return_to,
            persona=persona,
            ssl_ctx=ssl_ctx,
            timeout=timeout,
        )
        persona_results.append(rec)
        emit_structured_log(
            level="info" if rec["ok"] else "warn",
            version=version,
            run_id=run_id,
            trace_id=trace_id,
            account_id=rec["account_id"],
            outcome="persona_signin_ok" if rec["ok"] else "persona_signin_refused",
        )
        if rec["ok"] and str(persona["email"]).lower() == OWNER_ACME_EMAIL:
            owner_token = tok

    signed_in_count = sum(1 for r in persona_results if r["ok"])
    personas_ok = len(personas) >= 11 and signed_in_count == len(personas)

    owner_bots = _check_owner_bots(
        base_url=base_url,
        owner_token=owner_token,
        expected_bots=expected_acme_bots,
        foreign_bots=foreign_bots,
        ssl_ctx=ssl_ctx,
        timeout=timeout,
    )
    # Drop token reference immediately after verification.
    owner_token = ""

    emit_structured_log(
        level="info" if owner_bots["ok"] else "error",
        version=version,
        run_id=run_id,
        trace_id=trace_id,
        account_id=acme_id,
        bot_id="atlas" if "atlas" in owner_bots.get("observed_bots", []) else "",
        outcome="owner_bots_ok" if owner_bots["ok"] else "owner_bots_failed",
    )

    overall_ok = bool(idp_result["ok"] and personas_ok and owner_bots["ok"])
    payload = {
        "ok": overall_ok,
        "status": "pass" if overall_ok else "fail",
        "baseUrl": base_url,
        "checkedAt": utc_now(),
        "runId": run_id,
        "fakeIdp": idp_result,
        "personas": {
            "ok": personas_ok,
            "expected_count": len(personas),
            "signed_in_count": signed_in_count,
            "results": persona_results,
        },
        "ownerBots": owner_bots,
    }
    write_json_atomic(Path(args.out), payload)
    return 0 if overall_ok else 1


def cmd_assemble(args: argparse.Namespace) -> int:
    steps_dir = Path(args.steps_dir)
    steps: dict[str, Any] = {}
    for name in ("version", "up", "seed"):
        step_doc = read_json_optional(steps_dir / f"{name}.json")
        if step_doc is not None:
            steps[name] = step_doc

    coverage = read_json_optional(Path(args.coverage_json)) if args.coverage_json else None
    live = read_json_optional(Path(args.live_json)) if args.live_json else None

    failures: list[dict[str, Any]] = []

    version = (args.version or "").strip()
    if not FIVE_PART_VERSION_RE.match(version):
        failures.append({
            "step": "version",
            "owner": "INF-VERSION",
            "detail": f"expected 5-part version (Major.Minor.Rel.Build.Hash), got {version!r}",
            "action": "Check VERSION and scripts/buildinfo.sh --version so `make version` prints a 5-part version.",
        })

    step_owners = {
        "version": ("INF-VERSION", "Fix VERSION and scripts/buildinfo.sh --version."),
        "up": ("INF-COMPOSE-CORE", "Run `make up` and inspect failing services with `make doctor`."),
        "seed": ("CON-SEED-FW", "Run `make seed -- --reset` and inspect manifest/migration errors."),
    }
    for sname in ("version", "up", "seed"):
        sdoc = steps.get(sname)
        if sdoc is None:
            owner, action = step_owners[sname]
            failures.append({
                "step": sname,
                "owner": owner,
                "detail": f"required step {sname!r} did not produce a result",
                "action": action,
            })
        elif not sdoc.get("ok"):
            owner, action = step_owners[sname]
            detail = sdoc.get("detail") or sdoc.get("stderr") or f"exit code {sdoc.get('exitCode')}"
            failures.append({
                "step": sname,
                "owner": owner,
                "detail": redact_text(str(detail)),
                "action": action,
            })

    # Seed coverage failures
    if coverage is None:
        failures.append({
            "step": "coverage",
            "owner": "G-SEED",
            "detail": "seed_coverage.py did not produce a report",
            "action": "Run `python3 scripts/gates/seed_coverage.py` and fix uncovered tables, roles, screens, or personas.",
        })
    elif not coverage.get("ok"):
        for tbl in coverage.get("uncovered_tables") or []:
            failures.append({
                "step": "coverage",
                "owner": "SEED-OPS",
                "detail": f"uncovered table without seed manifest or exclusion: {tbl}",
                "action": f"Add seed records for `{tbl}` in seed/manifests/ or document an explicit exclusion in scripts/gates/gseed/exclusions.yaml.",
            })
        for role in (coverage.get("roles") or {}).get("uncovered_roles") or []:
            failures.append({
                "step": "coverage",
                "owner": "SEED-CORE",
                "detail": f"uncovered role without seeded grant or exclusion: {role}",
                "action": f"Add a grant for role `{role}` in seed/manifests/040-grants.yaml or document an exclusion.",
            })
        for sc in (coverage.get("screens") or {}).get("uncovered") or []:
            failures.append({
                "step": "coverage",
                "owner": "G-SEED",
                "detail": f"uncovered screen {sc.get('screen')}: {sc.get('reason')}",
                "action": f"Bind `{sc.get('screen')}` to seeded tables or add a documented exclusion in scripts/gates/gseed/exclusions.yaml.",
            })
        for per in (coverage.get("personas") or {}).get("uncovered") or []:
            failures.append({
                "step": "coverage",
                "owner": "SEED-CORE",
                "detail": f"uncovered seeded persona: {redact_text(str(per.get('reason') or ''))}",
                "action": "Align docs/spec/SEED.md, seed/manifests/030-users.yaml, 040-grants.yaml, and fixtures/data/idp/users.yaml.",
            })
        for err in coverage.get("errors") or []:
            failures.append({
                "step": "coverage",
                "owner": "G-SEED",
                "detail": redact_text(str(err)),
                "action": "Run `python3 scripts/gates/seed_coverage.py` and resolve reported errors.",
            })

    # Live fake IdP + 11 personas + 4 bots failures
    if live is None:
        failures.append({
            "step": "live",
            "owner": "G-SEED",
            "detail": "live persona sign-in and 4-bot verification did not run (upstream stack/seed step failed)",
            "action": "Fix failing `make up` / `make seed -- --reset` steps and re-run `scripts/gates/gseed.sh`.",
        })
    else:
        idp_res = live.get("fakeIdp") or {}
        if not idp_res.get("ok"):
            failures.append({
                "step": "fake-idp",
                "owner": "INF-FAKES-IDP",
                "detail": redact_text(str(idp_res.get("error") or "fake IdP check failed")),
                "action": "Check hugo-fakes `/fake/idp/.well-known/openid-configuration` and `/fake/idp/jwks` through ingress.",
            })

        personas_res = live.get("personas") or {}
        if not personas_res.get("ok"):
            for pr in personas_res.get("results") or []:
                if not pr.get("ok"):
                    failures.append({
                        "step": "persona-signin",
                        "owner": "AUTH-START-CB",
                        "detail": redact_text(
                            str(
                                pr.get("error")
                                or f"sign-in failed for {pr.get('account_slug')}/{pr.get('role')} ({pr.get('user_id')})"
                            )
                        ),
                        "action": "Verify fake IdP SSO start/callback, seeded oidc_providers (`050-oidc.yaml`), and `GET /api/v1/me`.",
                    })
            if int(personas_res.get("expected_count") or 0) < 11:
                failures.append({
                    "step": "persona-signin",
                    "owner": "SEED-CORE",
                    "detail": f"expected at least 11 seeded personas, found {personas_res.get('expected_count')}",
                    "action": "Verify all 11 personas are seeded in seed/manifests/030-users.yaml.",
                })

        bots_res = live.get("ownerBots") or {}
        if not bots_res.get("ok"):
            failures.append({
                "step": "owner-bots",
                "owner": "SEED-BOTS",
                "detail": redact_text(str(bots_res.get("error") or "owner@acme.test 4-bot verification failed")),
                "action": "Verify `GET /` returns 200 and `GET /api/v1/bots` as owner@acme.test returns atlas, scout, ledger, relay.",
            })

    ok = len(failures) == 0
    report: dict[str, Any] = {
        "gate": GATE_ID,
        "ticket": TICKET_ID,
        "version": version,
        "checkedAt": utc_now(),
        "ok": ok,
        "status": "pass" if ok else "fail",
        "baseUrl": args.base_url.rstrip("/"),
        "steps": steps,
        "coverage": coverage if coverage is not None else {"ok": False, "status": "fail"},
        "fakeIdp": (live or {}).get("fakeIdp", {"ok": False}),
        "personas": (live or {}).get(
            "personas",
            {"ok": False, "expected_count": 11, "signed_in_count": 0, "results": []},
        ),
        "ownerBots": (live or {}).get("ownerBots", {"ok": False}),
        "failures": failures,
    }

    out_path = Path(args.out)
    write_json_atomic(out_path, report)

    if ok:
        summary = (coverage or {}).get("summary") or {}
        p_cnt = report["personas"].get("signed_in_count", 0)
        p_exp = report["personas"].get("expected_count", 0)
        b_list = report["ownerBots"].get("observed_bots") or []
        print(
            f"[gseed] PASS gate={GATE_ID} version={version} "
            f"personas={p_cnt}/{p_exp} bots={','.join(b_list)} "
            f"tables={summary.get('tables_seeded', 0)}+{summary.get('tables_post_seed_derived', 0)}+{summary.get('tables_excluded', 0)}/{summary.get('tables_total', 0)} "
            f"evidence={out_path}"
        )
        return 0

    sys.stderr.write(f"[gseed] FAIL gate={GATE_ID} failures={len(failures)} evidence={out_path}\n")
    for fail in failures:
        sys.stderr.write(
            f"  - [{fail['step']}] owner={fail['owner']}: {fail['detail']}\n"
            f"    action: {fail['action']}\n"
        )
    return 1


def build_parser() -> argparse.ArgumentParser:
    p = argparse.ArgumentParser(description="Gate G-SEED helper runner.")
    sub = p.add_subparsers(dest="cmd", required=True)

    p_step = sub.add_parser("record-step", help="Record a command step outcome.")
    p_step.add_argument("--name", required=True)
    p_step.add_argument("--exit-code", type=int, required=True)
    p_step.add_argument("--duration-ms", type=int, default=0)
    p_step.add_argument("--skipped", action="store_true")
    p_step.add_argument("--detail", default="")
    p_step.add_argument("--stdout-file", default="")
    p_step.add_argument("--stderr-file", default="")
    p_step.add_argument("--out", required=True)
    p_step.set_defaults(func=cmd_record_step)

    p_live = sub.add_parser("run-live", help="Run live fake IdP SSO sign-in & 4-bot verification.")
    p_live.add_argument("--repo-root", default=str(REPO_ROOT))
    p_live.add_argument("--base-url", required=True)
    p_live.add_argument("--return-to", default="")
    p_live.add_argument("--version", default="")
    p_live.add_argument("--insecure", action="store_true")
    p_live.add_argument("--timeout", type=float, default=15.0)
    p_live.add_argument("--out", required=True)
    p_live.set_defaults(func=cmd_run_live)

    p_asm = sub.add_parser("assemble", help="Assemble atomic gates/G-SEED.json verdict.")
    p_asm.add_argument("--steps-dir", required=True)
    p_asm.add_argument("--coverage-json", default="")
    p_asm.add_argument("--live-json", default="")
    p_asm.add_argument("--base-url", required=True)
    p_asm.add_argument("--version", default="")
    p_asm.add_argument("--out", required=True)
    p_asm.set_defaults(func=cmd_assemble)

    return p


def main(argv: list[str] | None = None) -> int:
    args = build_parser().parse_args(argv)
    return int(args.func(args))


if __name__ == "__main__":
    raise SystemExit(main())

#!/usr/bin/env python3
"""Named AC1..AC4 unit & mock-ingress tests for Gate G-SEED."""

from __future__ import annotations

from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import importlib.util
import io
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import threading
import unittest
import urllib.parse
from typing import Any

sys.dont_write_bytecode = True


SCRIPT_DIR = Path(__file__).resolve().parent
REPO_ROOT = SCRIPT_DIR.parents[2]


def _load(name: str, path: Path) -> Any:
    spec = importlib.util.spec_from_file_location(name, str(path))
    assert spec is not None and spec.loader is not None
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


seed_coverage = _load("hugo_test_seed_coverage", REPO_ROOT / "scripts/gates/seed_coverage.py")
gseed_gate = _load("hugo_test_gseed_gate", SCRIPT_DIR / "gate.py")


class MockIngressServer:
    """Deterministic local HTTP server implementing fake IdP + SSO + /api/v1/me + /api/v1/bots + /."""

    def __init__(
        self,
        *,
        personas: list[dict[str, Any]],
        owner_bots: list[dict[str, Any]] | None = None,
        web_root_status: int = 200,
        refuse_email: str = "",
        refuse_body: str = "",
    ) -> None:
        self.personas_by_email = {p["email"].lower(): p for p in personas}
        self.owner_bots = (
            owner_bots
            if owner_bots is not None
            else [
                {"id": "01J0SEED0000000000000B0T01", "name": "atlas"},
                {"id": "01J0SEED0000000000000B0T02", "name": "scout"},
                {"id": "01J0SEED0000000000000B0T03", "name": "ledger"},
                {"id": "01J0SEED0000000000000B0T04", "name": "relay"},
            ]
        )
        self.web_root_status = web_root_status
        self.refuse_email = refuse_email.lower()
        self.refuse_body = refuse_body
        self.states: dict[str, dict[str, str]] = {}
        self.codes: dict[str, dict[str, str]] = {}
        self.tokens: dict[str, dict[str, Any]] = {}
        self.signed_in_emails: list[str] = []
        self._lock = threading.Lock()
        self._counter = 0

        parent = self

        class Handler(BaseHTTPRequestHandler):
            def log_message(self, fmt: str, *args: Any) -> None:  # noqa: ARG002
                return

            def _send_json(self, code: int, payload: Any) -> None:
                raw = json.dumps(payload).encode("utf-8")
                self.send_response(code)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(raw)))
                self.send_header("Connection", "close")
                self.end_headers()
                self.wfile.write(raw)

            def _send_redirect(self, location: str, cookie: str = "") -> None:
                self.send_response(302)
                self.send_header("Location", location)
                if cookie:
                    self.send_header("Set-Cookie", cookie)
                self.send_header("Content-Length", "0")
                self.send_header("Connection", "close")
                self.end_headers()

            def do_GET(self) -> None:  # noqa: N802
                parsed = urllib.parse.urlparse(self.path)
                path = parsed.path
                qs = urllib.parse.parse_qs(parsed.query)
                base = f"http://127.0.0.1:{parent.port}"

                if path == "/":
                    body = b"<!doctype html><html><body><div id='root'>HuGo</div></body></html>"
                    self.send_response(parent.web_root_status)
                    self.send_header("Content-Type", "text/html; charset=utf-8")
                    self.send_header("Content-Length", str(len(body)))
                    self.send_header("Connection", "close")
                    self.end_headers()
                    self.wfile.write(body)
                    return

                if path == "/fake/idp/.well-known/openid-configuration":
                    self._send_json(200, {
                        "issuer": f"{base}/fake/idp",
                        "authorization_endpoint": f"{base}/fake/idp/authorize",
                        "token_endpoint": f"{base}/fake/idp/token",
                        "jwks_uri": f"{base}/fake/idp/jwks",
                    })
                    return

                if path == "/fake/idp/jwks":
                    self._send_json(200, {"keys": [{"kty": "RSA", "kid": "fake-kid-1", "use": "sig"}]})
                    return

                if path == "/api/v1/auth/sso/start":
                    idp = (qs.get("idp") or [""])[0]
                    return_to = (qs.get("return_to") or [""])[0]
                    login_hint = (qs.get("login_hint") or [""])[0].strip().lower()
                    if idp != "fake" or not return_to:
                        self._send_json(422, {"code": "validation_failed"})
                        return
                    with parent._lock:
                        parent._counter += 1
                        state = f"st-{parent._counter}"
                        parent.states[state] = {"email": login_hint, "return_to": return_to}
                    auth_qs = urllib.parse.urlencode({
                        "response_type": "code",
                        "client_id": "hugo-web",
                        "redirect_uri": f"{base}/api/v1/auth/sso/callback",
                        "state": state,
                        "code_challenge": "pkce-challenge",
                        "code_challenge_method": "S256",
                        "login_hint": login_hint,
                    })
                    self._send_redirect(
                        f"{base}/fake/idp/authorize?{auth_qs}",
                        cookie=f"hugo_sso_state={state}; Path=/api/v1/auth; HttpOnly",
                    )
                    return

                if path == "/fake/idp/authorize":
                    state = (qs.get("state") or [""])[0]
                    login_hint = (qs.get("login_hint") or [""])[0].strip().lower()
                    if (qs.get("code_challenge_method") or [""])[0] != "S256":
                        self._send_json(400, {"error": "invalid_request"})
                        return
                    with parent._lock:
                        parent._counter += 1
                        code = f"code-{parent._counter}"
                        parent.codes[code] = {"email": login_hint, "state": state}
                    cb_qs = urllib.parse.urlencode({"code": code, "state": state})
                    self._send_redirect(f"{base}/api/v1/auth/sso/callback?{cb_qs}")
                    return

                if path == "/api/v1/auth/sso/callback":
                    code = (qs.get("code") or [""])[0]
                    state = (qs.get("state") or [""])[0]
                    with parent._lock:
                        st_rec = parent.states.pop(state, None)
                        cd_rec = parent.codes.pop(code, None)
                    if not st_rec or not cd_rec or cd_rec["state"] != state:
                        self._send_json(401, {"code": "invalid_state"})
                        return
                    email = cd_rec["email"]
                    if parent.refuse_email and email == parent.refuse_email:
                        raw = parent.refuse_body.encode("utf-8") if parent.refuse_body else b'{"code":"invalid_credentials"}'
                        self.send_response(401)
                        self.send_header("Content-Type", "application/problem+json")
                        self.send_header("Content-Length", str(len(raw)))
                        self.end_headers()
                        self.wfile.write(raw)
                        return
                    persona = parent.personas_by_email.get(email)
                    if not persona:
                        self._send_json(401, {"code": "invalid_credentials"})
                        return
                    with parent._lock:
                        parent._counter += 1
                        tok = f"eyJhbGciOiJFZERTQSJ9.eyJzdWIiOiJ7cGF5bG9hZH0ifQ.sig{parent._counter}"
                        parent.tokens[tok] = persona
                        parent.signed_in_emails.append(email)
                    self._send_json(200, {
                        "access_token": tok,
                        "refresh_token": f"ref-secret-{parent._counter}",
                        "token_type": "Bearer",
                        "expires_in": 900,
                        "account_id": persona["account_id"],
                        "account_slug": persona["account_slug"],
                        "user_id": persona["user_id"],
                        "email": persona["email"],
                    })
                    return

                if path == "/api/v1/me":
                    auth = self.headers.get("Authorization", "")
                    tok = auth[len("Bearer ") :] if auth.startswith("Bearer ") else ""
                    persona = parent.tokens.get(tok)
                    if not persona:
                        self._send_json(401, {"code": "invalid_credentials"})
                        return
                    self._send_json(200, {
                        "id": persona["user_id"],
                        "user_id": persona["user_id"],
                        "email": persona["email"],
                        "account_id": persona["account_id"],
                        "account_slug": persona["account_slug"],
                    })
                    return

                if path == "/api/v1/bots":
                    auth = self.headers.get("Authorization", "")
                    tok = auth[len("Bearer ") :] if auth.startswith("Bearer ") else ""
                    persona = parent.tokens.get(tok)
                    if not persona:
                        self._send_json(401, {"code": "invalid_credentials"})
                        return
                    if persona["account_slug"] == "acme":
                        self._send_json(200, {"items": parent.owner_bots})
                    else:
                        self._send_json(200, {"items": [{"id": "01J0SEED0000000000000B0T11", "name": "nova"}]})
                    return

                self._send_json(404, {"code": "not_found"})

        self._server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.port = self._server.server_address[1]
        self._thread = threading.Thread(
            target=self._server.serve_forever,
            kwargs={"poll_interval": 0.05},
            daemon=True,
        )

    @property
    def base_url(self) -> str:
        return f"http://127.0.0.1:{self.port}"

    def __enter__(self) -> "MockIngressServer":
        self._thread.start()
        return self

    def __exit__(self, *args: Any) -> None:
        self._server.shutdown()
        self._server.server_close()
        self._thread.join(timeout=5)


def _copy_min_repo(tmp_dir: Path) -> Path:
    """Create an isolated temporary copy of the files seed_coverage.py inspects."""
    root = tmp_dir / "repo"
    for rel in (
        "docs/spec/SCHEMA.md",
        "docs/spec/SCREENS.md",
        "docs/spec/AUTH-TENANCY.md",
        "docs/spec/SEED.md",
        "config/casbin/policy.csv",
        "fixtures/data/idp/users.yaml",
        "scripts/gates/gseed/exclusions.yaml",
    ):
        src = REPO_ROOT / rel
        dst = root / rel
        dst.parent.mkdir(parents=True, exist_ok=True)
        shutil.copy2(src, dst)
    shutil.copytree(REPO_ROOT / "db/migrations", root / "db/migrations")
    shutil.copytree(REPO_ROOT / "seed/manifests", root / "seed/manifests")
    return root


class SeedCoverageAndGateTests(unittest.TestCase):
    def test_AC1_all_spec_tables_roles_screens_and_personas_covered(self) -> None:
        report = seed_coverage.evaluate_coverage(REPO_ROOT)
        self.assertTrue(report["ok"], msg=f"unexpected coverage failure: {report}")
        self.assertEqual(report["status"], "pass")
        self.assertEqual(report["uncovered_tables"], [])
        self.assertEqual(report["roles"]["uncovered_roles"], [])
        self.assertEqual(report["screens"]["uncovered"], [])
        self.assertEqual(report["personas"]["uncovered"], [])
        self.assertEqual(report["errors"], [])
        self.assertGreaterEqual(report["personas"]["seeded_count"], 11)
        self.assertEqual(report["acme_bots"]["seeded"], ["atlas", "ledger", "relay", "scout"])
        self.assertGreaterEqual(report["summary"]["tables_seeded"], 39)
        self.assertEqual(report["summary"]["tables_schema_doc"], report["summary"]["tables_migrations"])

    def test_AC2_uncovered_schema_table_fails_naming_table(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            root = _copy_min_repo(Path(td))
            schema_path = root / "docs/spec/SCHEMA.md"
            text = schema_path.read_text(encoding="utf-8")
            marker = "| `accounts` | global |"
            self.assertIn(marker, text)
            text = text.replace(
                marker,
                marker + "\n| `unseeded_audit_widgets` | C | `id char(26) pk` |",
                1,
            )
            schema_path.write_text(text, encoding="utf-8")

            proc = subprocess.run(
                [sys.executable, str(REPO_ROOT / "scripts/gates/seed_coverage.py"), "--repo-root", str(root)],
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertNotEqual(proc.returncode, 0, "expected non-zero exit for uncovered SCHEMA.md table")
            self.assertIn("unseeded_audit_widgets", proc.stderr)

            report = seed_coverage.evaluate_coverage(root)
            self.assertFalse(report["ok"])
            self.assertIn("unseeded_audit_widgets", report["uncovered_tables"])

    def test_AC2_uncovered_migration_table_fails_naming_table(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            root = _copy_min_repo(Path(td))
            (root / "db/migrations/0099_rogue.sql").write_text(
                "-- +goose Up\nCREATE TABLE IF NOT EXISTS public.rogue_unseeded_events (id char(26) PRIMARY KEY);\n-- +goose Down\nDROP TABLE rogue_unseeded_events;\n",
                encoding="utf-8",
            )
            report = seed_coverage.evaluate_coverage(root)
            self.assertFalse(report["ok"])
            self.assertIn("rogue_unseeded_events", report["uncovered_tables"])

    def test_AC2_uncovered_screen_role_or_removed_manifest_fails_naming_item(self) -> None:
        # Uncovered screen S99
        with tempfile.TemporaryDirectory() as td:
            root = _copy_min_repo(Path(td))
            screens_path = root / "docs/spec/SCREENS.md"
            screens_path.write_text(
                screens_path.read_text(encoding="utf-8") + "\n\n## S99 Unseeded Demo Screen\n- Binds to: `listWidgets`\n",
                encoding="utf-8",
            )
            report = seed_coverage.evaluate_coverage(root)
            self.assertFalse(report["ok"])
            uncovered_sids = [s["screen"] for s in report["screens"]["uncovered"]]
            self.assertIn("S99", uncovered_sids)

        # Uncovered role `auditor`
        with tempfile.TemporaryDirectory() as td:
            root = _copy_min_repo(Path(td))
            auth_path = root / "docs/spec/AUTH-TENANCY.md"
            auth_text = auth_path.read_text(encoding="utf-8").replace(
                "| obj | act | owner | admin | member | viewer | approver | operator | operations |",
                "| obj | act | owner | admin | member | viewer | approver | operator | auditor | operations |",
                1,
            )
            auth_path.write_text(auth_text, encoding="utf-8")
            report = seed_coverage.evaluate_coverage(root)
            self.assertFalse(report["ok"])
            self.assertIn("auditor", report["roles"]["uncovered_roles"])

        # Removing seeded manifest records for `bots` fails BOTH table and screen coverage (S02)
        with tempfile.TemporaryDirectory() as td:
            root = _copy_min_repo(Path(td))
            bots_manifest = root / "seed/manifests/110-bots.yaml"
            bots_manifest.write_text(
                "version: 1\nname: 110-bots\nentity: bots\nnatural_key: [account_id, name]\nrecords: []\n",
                encoding="utf-8",
            )
            report = seed_coverage.evaluate_coverage(root)
            self.assertFalse(report["ok"])
            self.assertIn("bots", report["uncovered_tables"])
            uncovered_sids = [s["screen"] for s in report["screens"]["uncovered"]]
            self.assertIn("S02", uncovered_sids)

    def test_AC2_malformed_exclusion_rejected_fail_closed(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            root = _copy_min_repo(Path(td))
            excl_path = root / "scripts/gates/gseed/exclusions.yaml"
            excl_text = excl_path.read_text(encoding="utf-8").replace(
                "category: ephemeral_runtime",
                "category: bogus_category",
                1,
            )
            excl_path.write_text(excl_text, encoding="utf-8")
            report = seed_coverage.evaluate_coverage(root)
            self.assertFalse(report["ok"])
            self.assertTrue(any("bogus_category" in e for e in report["errors"]))

    def test_AC3_mock_ingress_live_signin_eleven_personas_and_four_acme_bots(self) -> None:
        manifest_data = seed_coverage.load_seed_manifests(REPO_ROOT / "seed/manifests")
        personas = seed_coverage.extract_seeded_personas(manifest_data)
        self.assertEqual(len(personas), 11)

        # 1. Happy path: all 11 personas sign in, GET / 200, GET /api/v1/bots returns 4 Acme bots
        with MockIngressServer(personas=personas) as srv, tempfile.TemporaryDirectory() as td:
            live_out = Path(td) / "live.json"
            env = os.environ.copy()
            env["GSEED_LOG_JSON"] = "1"
            proc = subprocess.run(
                [
                    sys.executable,
                    str(SCRIPT_DIR / "gate.py"),
                    "run-live",
                    "--repo-root",
                    str(REPO_ROOT),
                    "--base-url",
                    srv.base_url,
                    "--version",
                    "0.1.0.1.abcdef123",
                    "--out",
                    str(live_out),
                ],
                capture_output=True,
                text=True,
                env=env,
                check=False,
            )
            self.assertEqual(proc.returncode, 0, msg=f"run-live failed: {proc.stderr}")
            data = json.loads(live_out.read_text(encoding="utf-8"))
            self.assertTrue(data["ok"])
            self.assertEqual(data["personas"]["expected_count"], 11)
            self.assertEqual(data["personas"]["signed_in_count"], 11)
            self.assertEqual(len(srv.signed_in_emails), 11)
            self.assertTrue(data["ownerBots"]["ok"])
            self.assertEqual(data["ownerBots"]["web_root_status"], 200)
            self.assertEqual(data["ownerBots"]["api_bots_status"], 200)
            self.assertEqual(data["ownerBots"]["observed_bots"], ["atlas", "ledger", "relay", "scout"])
            # Verify tokens never written to evidence JSON
            raw_json = live_out.read_text(encoding="utf-8")
            self.assertNotIn("eyJhbGciOiJFZERTQSJ9", raw_json)
            self.assertNotIn("ref-secret-", raw_json)
            # Verify structured seed.g_seed JSON log lines emitted with required fields and zero secrets
            log_lines = [json.loads(ln) for ln in proc.stderr.splitlines() if ln.strip()]
            self.assertTrue(log_lines)
            for row in log_lines:
                self.assertEqual(row["msg"], "seed.g_seed")
                for req in ("ts", "level", "service", "version", "commit", "trace_id", "span_id", "account_id", "bot_id", "run_id", "outcome"):
                    self.assertIn(req, row)
            self.assertNotIn("@acme.test", proc.stderr)
            self.assertNotIn("eyJhbGciOiJFZERTQSJ9", proc.stderr)

        # 2. Negative path: fewer than 4 bots returned for owner@acme.test
        three_bots = [
            {"id": "01J0SEED0000000000000B0T01", "name": "atlas"},
            {"id": "01J0SEED0000000000000B0T02", "name": "scout"},
            {"id": "01J0SEED0000000000000B0T03", "name": "ledger"},
        ]
        with MockIngressServer(personas=personas, owner_bots=three_bots) as srv, tempfile.TemporaryDirectory() as td:
            live_out = Path(td) / "live.json"
            proc = subprocess.run(
                [
                    sys.executable,
                    str(SCRIPT_DIR / "gate.py"),
                    "run-live",
                    "--repo-root",
                    str(REPO_ROOT),
                    "--base-url",
                    srv.base_url,
                    "--out",
                    str(live_out),
                ],
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertNotEqual(proc.returncode, 0)
            data = json.loads(live_out.read_text(encoding="utf-8"))
            self.assertFalse(data["ok"])
            self.assertFalse(data["ownerBots"]["ok"])
            self.assertEqual(data["ownerBots"]["missing_bots"], ["relay"])

        # 3. Negative path: cross-tenant foreign bot `nova` leaks into owner@acme.test roster
        leaked_bots = [
            {"id": "01J0SEED0000000000000B0T01", "name": "atlas"},
            {"id": "01J0SEED0000000000000B0T02", "name": "scout"},
            {"id": "01J0SEED0000000000000B0T03", "name": "ledger"},
            {"id": "01J0SEED0000000000000B0T04", "name": "relay"},
            {"id": "01J0SEED0000000000000B0T11", "name": "nova"},
        ]
        with MockIngressServer(personas=personas, owner_bots=leaked_bots) as srv, tempfile.TemporaryDirectory() as td:
            live_out = Path(td) / "live.json"
            proc = subprocess.run(
                [
                    sys.executable,
                    str(SCRIPT_DIR / "gate.py"),
                    "run-live",
                    "--repo-root",
                    str(REPO_ROOT),
                    "--base-url",
                    srv.base_url,
                    "--out",
                    str(live_out),
                ],
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertNotEqual(proc.returncode, 0)
            data = json.loads(live_out.read_text(encoding="utf-8"))
            self.assertFalse(data["ownerBots"]["ok"])
            self.assertEqual(data["ownerBots"]["unexpected_foreign_bots"], ["nova"])

        # 4. Negative path: auth refusal with embedded JWT, Bearer token, and email MUST NOT leak
        leaked_err = (
            '{"code":"invalid_credentials","detail":"denied viewer@globex.test '
            'Bearer top-secret-tok eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ4In0.sig123"}'
        )
        with MockIngressServer(
            personas=personas,
            refuse_email="viewer@globex.test",
            refuse_body=leaked_err,
        ) as srv, tempfile.TemporaryDirectory() as td:
            live_out = Path(td) / "live.json"
            proc = subprocess.run(
                [
                    sys.executable,
                    str(SCRIPT_DIR / "gate.py"),
                    "run-live",
                    "--repo-root",
                    str(REPO_ROOT),
                    "--base-url",
                    srv.base_url,
                    "--out",
                    str(live_out),
                ],
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertNotEqual(proc.returncode, 0)
            raw_json = live_out.read_text(encoding="utf-8")
            self.assertNotIn("viewer@globex.test", raw_json)
            self.assertNotIn("top-secret-tok", raw_json)
            self.assertNotIn("eyJhbGciOiJIUzI1NiJ9", raw_json)
            self.assertNotIn("viewer@globex.test", proc.stderr)
            self.assertNotIn("top-secret-tok", proc.stderr)

    def test_AC4_exclusions_schema_and_migration_parity(self) -> None:
        report = seed_coverage.evaluate_coverage(REPO_ROOT)
        self.assertEqual(report["schema_only_tables"], [])
        self.assertEqual(report["migration_only_tables"], [])
        # Verify default port normalization in origin checks (:443 == implicit https)
        self.assertTrue(
            gseed_gate._same_origin_or_allowed(
                "https://hugo.localtest.me:443",
                "https://hugo.localtest.me/fake/idp/authorize",
            )
        )
        self.assertFalse(
            gseed_gate._same_origin_or_allowed(
                "https://hugo.localtest.me",
                "https://evil.example.com/fake/idp/authorize",
            )
        )
        # Verify cut.sh release manifest lists G-SEED -> gates/G-SEED.json
        r1 = seed_coverage.load_yaml_file(REPO_ROOT / "releases/R1.yaml")
        gates = r1.get("gates") or []
        matching = [g for g in gates if g.get("id") == "G-SEED"]
        self.assertEqual(len(matching), 1)
        self.assertEqual(matching[0].get("evidence"), "gates/G-SEED.json")


if __name__ == "__main__":
    unittest.main()

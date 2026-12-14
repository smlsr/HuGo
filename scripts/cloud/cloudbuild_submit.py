#!/usr/bin/env python3
"""Dual-mode Google Cloud Build submit/stream/cancel driver for HUGO (CR-041).

Supports BOTH:
  - gcloud CLI transport (when `gcloud` is installed and authenticated, e.g. GHA / laptops)
  - Zero-dependency pure-Python RS256 OAuth2 + GCS JSON + Cloud Build v1 REST API transport
    (when `gcloud` is absent and `GCP_SA` / `GOOGLE_APPLICATION_CREDENTIALS` is provided,
    such as Cursor Cloud VMs).

Security & hygiene guarantees:
  - Stages a credential-free `.tar.gz` INCLUDING `.git` and `HUGO/` so `scripts/buildinfo.sh`
    computes the exact 5-part version inside Cloud Build, while scrubbing `.git/config`
    credential headers/userinfo and refusing any credential JSON files.
  - Never uses the default Compute Engine service account (`compute@developer.gserviceaccount.com`).
  - Never prints or logs secret values.
  - Persists build state immediately after submit and cancels active builds on INT/TERM or
    via `cancel-from-state`.
"""

from __future__ import annotations

import argparse
import base64
import gzip
import http.client
import json
import os
import re
import shutil
import signal
import subprocess
import sys
import tarfile
import tempfile
import time
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path
from typing import Any


TERMINAL_STATUSES = {
    "SUCCESS",
    "FAILURE",
    "INTERNAL_ERROR",
    "TIMEOUT",
    "CANCELLED",
    "EXPIRED",
}

PROJECT_RE = re.compile(r"^[a-z][a-z0-9-]{4,28}[a-z0-9]$")
REGION_RE = re.compile(r"^[a-z]+-[a-z]+[0-9]+$")
BUCKET_RE = re.compile(r"^[a-z0-9][a-z0-9._-]{1,61}[a-z0-9]$")
COMPUTE_SA_RE = re.compile(r"compute@developer\.gserviceaccount\.com$")
USERINFO_RE = re.compile(r"(https?://)([^/@\s]+)@")

FORBIDDEN_GIT_CONFIG_PATTERNS = (
    r"(?i)extraheader",
    r"(?i)authorization\s*:",
    r"(?i)x-access-token",
    r"\bgh[psou]_[A-Za-z0-9_]{10,}\b",
    r"BEGIN [A-Z ]*PRIVATE KEY",
)

STAGE_EXCLUDED_TOP = {
    ".env",
    ".local",
    ".tmp",
    ".terraform",
    ".dart_tool",
    "artifacts",
    "bin",
    "build",
    "dist",
    "node_modules",
    "RESULT.json",
    "test-results",
    "verification",
}

STAGE_EXCLUDED_REL = {
    "config/local.env",
    "apps/web/dist",
    "apps/extension/.wxt",
    "apps/extension/.output",
    ".git/worktrees",
}

STAGE_EXCLUDED_BASENAMES = {
    "node_modules",
    ".dart_tool",
    ".terraform",
    ".turbo",
    ".vite",
    "__pycache__",
}


def log_info(msg: str) -> None:
    print(f"[cloudbuild-submit] {msg}", flush=True)


def log_err(msg: str) -> None:
    redacted = re.sub(r"(Bearer|Basic)\s+\S+", r"\1 [REDACTED]", msg)
    print(f"[cloudbuild-submit] ERROR: {redacted}", file=sys.stderr, flush=True)


def strip_scalar(val: str) -> str:
    val = val.strip()
    if len(val) >= 2 and val[0] in ('"', "'"):
        q = val[0]
        end = val.find(q, 1)
        if end != -1:
            return val[1:end]
    return re.sub(r"[ \t]+#.*$", "", val).strip()


def parse_cloudbuild_yaml_fallback(path: str) -> dict[str, Any]:
    """Zero-dependency fallback parser for simple Cloud Build YAML configs."""
    doc: dict[str, Any] = {"options": {}, "substitutions": {}, "steps": []}
    section: str | None = None
    cur_step: dict[str, Any] | None = None
    step_list: str | None = None
    with open(path, "r", encoding="utf-8") as fh:
        for raw in fh:
            line = raw.rstrip("\r\n")
            stripped = line.strip()
            if not stripped or stripped.startswith("#"):
                continue
            indent = len(line) - len(line.lstrip(" "))
            if indent == 0:
                cur_step = None
                step_list = None
                if ":" in stripped:
                    k, v = stripped.split(":", 1)
                    k = k.strip()
                    v = strip_scalar(v)
                    if k in ("options", "substitutions", "steps") and not v:
                        section = k
                    else:
                        section = None
                        doc[k] = v
                else:
                    section = None
            elif section in ("options", "substitutions") and indent == 2 and ":" in stripped:
                k, v = stripped.split(":", 1)
                val: Any = strip_scalar(v)
                if k.strip() == "diskSizeGb" and isinstance(val, str) and val.isdigit():
                    val = int(val)
                doc[section][k.strip()] = val
            elif section == "steps":
                if indent == 2 and stripped.startswith("- "):
                    cur_step = {"args": [], "env": []}
                    doc["steps"].append(cur_step)
                    step_list = None
                    rest = stripped[2:].strip()
                    if ":" in rest:
                        k, v = rest.split(":", 1)
                        cur_step[k.strip()] = strip_scalar(v)
                elif cur_step is not None and indent == 4:
                    if stripped in ("args:", "env:"):
                        step_list = stripped[:-1]
                    elif ":" in stripped:
                        step_list = None
                        k, v = stripped.split(":", 1)
                        cur_step[k.strip()] = strip_scalar(v)
                elif cur_step is not None and indent == 6 and step_list and stripped.startswith("- "):
                    cur_step[step_list].append(strip_scalar(stripped[2:]))
    return doc


def load_cloudbuild_yaml(path: str) -> dict[str, Any]:
    if not os.path.isfile(path):
        raise SystemExit(f"Cloud Build config not found: {path}")
    try:
        import yaml  # type: ignore

        with open(path, "r", encoding="utf-8") as fh:
            doc = yaml.safe_load(fh)
    except ModuleNotFoundError:
        doc = parse_cloudbuild_yaml_fallback(path)
    if not isinstance(doc, dict):
        raise SystemExit(f"{path} must be a YAML mapping")
    return doc


def validate_config(
    cfg_path: str,
    require_step: str = "",
    require_subs: list[str] | None = None,
    require_machine: str = "E2_HIGHCPU_32",
) -> dict[str, Any]:
    doc = load_cloudbuild_yaml(cfg_path)
    timeout = str(doc.get("timeout", ""))
    if not timeout.endswith("s") or not timeout[:-1].isdigit() or int(timeout[:-1]) < 600:
        raise SystemExit(
            f"{cfg_path} timeout must be >=600s duration string (e.g. '1800s'), got {timeout!r}"
        )
    if "logsBucket" in doc:
        raise SystemExit(
            f"{cfg_path} must omit logsBucket because submitter passes per-run --gcs-log-dir / logsBucket"
        )
    opts = doc.get("options") or {}
    mt = str(opts.get("machineType", ""))
    if require_machine and mt != require_machine:
        raise SystemExit(
            f"{cfg_path} options.machineType must be {require_machine!r}, got {mt!r}"
        )
    if opts.get("logging") != "GCS_ONLY":
        raise SystemExit(
            f"{cfg_path} options.logging must be 'GCS_ONLY', got {opts.get('logging')!r}"
        )
    subs = doc.get("substitutions") or {}
    for req_sub in require_subs or []:
        if req_sub not in subs:
            raise SystemExit(f"{cfg_path} missing required substitution {req_sub}")
    steps = doc.get("steps") or []
    if not isinstance(steps, list) or not steps:
        raise SystemExit(f"{cfg_path} must declare at least one step")
    if require_step:
        found = False
        for step in steps:
            args = step.get("args") or []
            if any(require_step in str(a) for a in args):
                found = True
                break
        if not found:
            raise SystemExit(f"{cfg_path} must invoke {require_step}")
    return doc


def scrub_git_config_text(raw_text: str) -> str:
    raw_lines = raw_text.splitlines()
    out_lines: list[str] = []
    skip_section = False
    for line in raw_lines:
        stripped = line.strip()
        sec_m = re.match(r"^\[([^\]]+)\]$", stripped)
        if sec_m:
            cur_section = sec_m.group(1).strip()
            sec_lower = cur_section.lower()
            skip_section = sec_lower.startswith("credential") or (
                sec_lower.startswith("url ") and "@" in cur_section
            )
            if not skip_section:
                out_lines.append(line)
            continue
        if skip_section:
            continue
        key_m = re.match(r"^([A-Za-z0-9._-]+)\s*=\s*(.*)$", stripped)
        if key_m:
            k_lower = key_m.group(1).lower()
            val = key_m.group(2)
            if k_lower == "extraheader" or k_lower.endswith(".extraheader"):
                continue
            if k_lower in ("insteadof", "pushinsteadof") and "@" in val:
                continue
            if k_lower in ("url", "pushurl") and USERINFO_RE.search(val):
                line = USERINFO_RE.sub(r"\1", line)
        out_lines.append(line)
    scrubbed = "\n".join(out_lines) + "\n"
    for bad_pat in FORBIDDEN_GIT_CONFIG_PATTERNS:
        if re.search(bad_pat, scrubbed):
            raise SystemExit(
                f"staged .git/config still matched forbidden credential pattern: {bad_pat}"
            )
    return scrubbed


def _is_credential_filename(name: str) -> bool:
    low = name.lower()
    return low.startswith("gha-creds-") or ("creds" in low and low.endswith(".json"))


def stage_source_tarball(repo_root: str, out_path: str) -> int:
    repo_abs = os.path.realpath(repo_root)
    extra_excluded_rels: set[str] = set()
    for env_key in ("GOOGLE_APPLICATION_CREDENTIALS", "CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE", "GCP_SA"):
        val = (os.environ.get(env_key) or "").strip()
        if val and os.path.isfile(val):
            cred_abs = os.path.realpath(val)
            if cred_abs.startswith(repo_abs + os.sep):
                extra_excluded_rels.add(os.path.relpath(cred_abs, repo_abs).replace(os.sep, "/"))

    with tempfile.TemporaryDirectory(prefix="hugo-cb-stage-") as stage_tmp:
        scrubbed_git_cfg_path = os.path.join(stage_tmp, "git-config-scrubbed")
        git_cfg_orig = os.path.join(repo_abs, ".git", "config")
        has_scrubbed_git_cfg = False
        if os.path.isfile(git_cfg_orig):
            raw_cfg = Path(git_cfg_orig).read_text(encoding="utf-8", errors="replace")
            Path(scrubbed_git_cfg_path).write_text(scrub_git_config_text(raw_cfg), encoding="utf-8")
            has_scrubbed_git_cfg = True

        os.makedirs(os.path.dirname(os.path.abspath(out_path)), exist_ok=True)
        with gzip.open(out_path, "wb", compresslevel=1) as gz_fh:
            with tarfile.open(fileobj=gz_fh, mode="w", format=tarfile.PAX_FORMAT) as tf:
                for root, dirs, files in os.walk(repo_abs, followlinks=False):
                    rel_root = os.path.relpath(root, repo_abs).replace(os.sep, "/")
                    if rel_root == ".":
                        rel_root = ""
                    else:
                        # Emit directory entries explicitly so empty directories such as
                        # .git/refs (in packed-refs clones) are preserved in the tarball.
                        tf.add(root, arcname=f"./{rel_root}", recursive=False)

                    kept_dirs: list[str] = []
                    for d in sorted(dirs):
                        rel_d = f"{rel_root}/{d}" if rel_root else d
                        if not rel_root and d in STAGE_EXCLUDED_TOP:
                            continue
                        if rel_d in STAGE_EXCLUDED_REL:
                            continue
                        if d in STAGE_EXCLUDED_BASENAMES:
                            continue
                        if rel_d.startswith("apps/") and d == "build":
                            continue
                        if rel_d.startswith("packages/") and d == "build":
                            continue
                        if rel_d.endswith("/build/test_cache"):
                            continue
                        full_d = os.path.join(root, d)
                        if os.path.islink(full_d):
                            tf.add(full_d, arcname=f"./{rel_d}", recursive=False)
                            continue
                        kept_dirs.append(d)
                    dirs[:] = kept_dirs

                    for fname in sorted(files):
                        rel_f = f"{rel_root}/{fname}" if rel_root else fname
                        if not rel_root and fname in STAGE_EXCLUDED_TOP:
                            continue
                        if rel_f in STAGE_EXCLUDED_REL or rel_f in extra_excluded_rels:
                            continue
                        if rel_root == ".git" and fname.endswith(".lock"):
                            continue
                        if not (rel_root == ".git" or rel_root.startswith(".git/")):
                            if _is_credential_filename(fname):
                                continue
                        full_f = os.path.join(root, fname)
                        if not (os.path.islink(full_f) or os.path.isfile(full_f)):
                            continue
                        arcname = f"./{rel_f}"
                        if rel_f == ".git/config" and has_scrubbed_git_cfg:
                            tf.add(scrubbed_git_cfg_path, arcname=arcname, recursive=False)
                        else:
                            tf.add(full_f, arcname=arcname, recursive=False)

    return os.path.getsize(out_path)


def load_gcp_sa_dict() -> dict[str, Any] | None:
    raw = (os.environ.get("GCP_SA") or "").strip()
    if raw:
        if os.path.isfile(raw):
            return json.loads(Path(raw).read_text(encoding="utf-8"))
        try:
            return json.loads(raw)
        except json.JSONDecodeError:
            return json.loads(base64.b64decode(raw).decode("utf-8"))
    for env_key in ("GOOGLE_APPLICATION_CREDENTIALS", "CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE"):
        p = (os.environ.get(env_key) or "").strip()
        if p and os.path.isfile(p):
            try:
                data = json.loads(Path(p).read_text(encoding="utf-8"))
                if data.get("type") == "service_account" and data.get("private_key"):
                    return data
            except Exception:
                pass
    return None


def mint_sigstore_id_token_from_sa(sa: dict[str, Any]) -> str:
    """Mint a narrow aud=sigstore Google OIDC ID token (valid 60m, Fulcio-only, zero GCP IAM scope)."""
    def b64u(b: bytes) -> str:
        return base64.urlsafe_b64encode(b).rstrip(b"=").decode("ascii")

    now = int(time.time())
    tok_uri = str(sa.get("token_uri") or "https://oauth2.googleapis.com/token")
    hdr = b64u(json.dumps({"alg": "RS256", "typ": "JWT"}).encode("utf-8"))
    clm = b64u(
        json.dumps(
            {
                "iss": sa["client_email"],
                "target_audience": "sigstore",
                "aud": tok_uri,
                "iat": now,
                "exp": now + 3600,
            }
        ).encode("utf-8")
    )
    signing_input = f"{hdr}.{clm}".encode("ascii")

    with tempfile.NamedTemporaryFile("w", delete=False) as kf:
        kf.write(sa["private_key"])
        key_path = kf.name
    try:
        os.chmod(key_path, 0o600)
        sig = subprocess.check_output(
            ["openssl", "dgst", "-sha256", "-sign", key_path],
            input=signing_input,
            stderr=subprocess.DEVNULL,
        )
    finally:
        try:
            os.unlink(key_path)
        except OSError:
            pass

    assertion = signing_input.decode("ascii") + "." + b64u(sig)
    form = urllib.parse.urlencode(
        {
            "grant_type": "urn:ietf:params:oauth:grant-type:jwt-bearer",
            "assertion": assertion,
        }
    ).encode("utf-8")
    req = urllib.request.Request(
        tok_uri,
        data=form,
        headers={"Content-Type": "application/x-www-form-urlencoded"},
        method="POST",
    )
    with urllib.request.urlopen(req, timeout=20) as resp:
        body = json.loads(resp.read().decode("utf-8"))
    id_token = str(body.get("id_token") or "").strip()
    if not id_token:
        raise RuntimeError("OAuth2 ID token exchange returned empty id_token")
    return id_token


def canonicalize_secret_version_name(ver_name: str, project_id: str) -> str:
    """Replace numeric project number with alphanumeric project ID for gcloud compatibility."""
    parts = ver_name.strip("/").split("/")
    if (
        project_id
        and len(parts) == 6
        and parts[0] == "projects"
        and parts[2] == "secrets"
        and parts[4] == "versions"
        and parts[1].isdigit()
    ):
        return f"projects/{project_id}/secrets/{parts[3]}/versions/{parts[5]}"
    return ver_name


def store_ephemeral_sigstore_token_secret(
    project: str,
    secret_id: str,
    id_token: str,
    use_gcloud: bool,
    gcloud_bin: str,
    rest_client: "RestClient | None",
) -> str:
    """Store an ephemeral aud=sigstore OIDC ID token in Secret Manager and return its version resource name."""
    if use_gcloud:
        subprocess.run(
            [gcloud_bin, "secrets", "create", secret_id, f"--project={project}", "--replication-policy=automatic", "--quiet"],
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
            check=False,
        )
        add_res = subprocess.run(
            [
                gcloud_bin,
                "secrets",
                "versions",
                "add",
                secret_id,
                f"--project={project}",
                "--data-file=-",
                "--format=value(name)",
                "--quiet",
            ],
            input=id_token,
            capture_output=True,
            text=True,
        )
        if add_res.returncode != 0:
            raise RuntimeError(f"failed to store ephemeral sigstore token version: {add_res.stderr.strip()}")
        ver_name = add_res.stdout.strip().splitlines()[0].strip() if add_res.stdout.strip() else ""
        if not ver_name:
            raise RuntimeError("gcloud secrets versions add returned empty version name")
        return canonicalize_secret_version_name(ver_name, project)
    assert rest_client is not None
    create_url = f"https://secretmanager.googleapis.com/v1/projects/{project}/secrets?secretId={urllib.parse.quote(secret_id, safe='')}"
    rest_client.json_request("POST", create_url, payload={"replication": {"automatic": {}}}, timeout=20)
    add_url = f"https://secretmanager.googleapis.com/v1/projects/{project}/secrets/{urllib.parse.quote(secret_id, safe='')}:addVersion"
    st, body = rest_client.json_request(
        "POST",
        add_url,
        payload={"payload": {"data": base64.b64encode(id_token.encode("utf-8")).decode("ascii")}},
        timeout=20,
    )
    if st not in (200, 201) or not body.get("name"):
        raise RuntimeError(f"Secret Manager addVersion failed (HTTP {st})")
    return canonicalize_secret_version_name(str(body["name"]), project)


def destroy_ephemeral_sigstore_token_secret(
    ver_name: str,
    use_gcloud: bool,
    gcloud_bin: str,
    rest_client: "RestClient | None",
    project_id: str = "",
) -> None:
    if not ver_name:
        return
    if use_gcloud:
        canon = canonicalize_secret_version_name(ver_name, project_id)
        parts = canon.strip("/").split("/")
        if len(parts) == 6 and parts[0] == "projects" and parts[2] == "secrets" and parts[4] == "versions":
            if parts[1].isdigit():
                cmd = [gcloud_bin, "secrets", "versions", "destroy", canon, "--quiet"]
            else:
                cmd = [gcloud_bin, "secrets", "versions", "destroy", parts[5], f"--secret={parts[3]}", f"--project={parts[1]}", "--quiet"]
            subprocess.run(cmd, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, check=False)
    elif rest_client is not None:
        rest_client.json_request(
            "POST",
            f"https://secretmanager.googleapis.com/v1/{ver_name.lstrip('/')}:destroy",
            payload={},
            timeout=15,
        )


def mint_oauth_token_from_sa(sa: dict[str, Any]) -> str:
    def b64u(b: bytes) -> str:
        return base64.urlsafe_b64encode(b).rstrip(b"=").decode("ascii")

    now = int(time.time())
    tok_uri = str(sa.get("token_uri") or "https://oauth2.googleapis.com/token")
    hdr = b64u(json.dumps({"alg": "RS256", "typ": "JWT"}).encode("utf-8"))
    clm = b64u(
        json.dumps(
            {
                "iss": sa["client_email"],
                "scope": "https://www.googleapis.com/auth/cloud-platform",
                "aud": tok_uri,
                "iat": now,
                "exp": now + 3600,
            }
        ).encode("utf-8")
    )
    signing_input = f"{hdr}.{clm}".encode("ascii")

    with tempfile.NamedTemporaryFile("w", delete=False) as kf:
        kf.write(sa["private_key"])
        key_path = kf.name
    try:
        os.chmod(key_path, 0o600)
        sig = subprocess.check_output(
            ["openssl", "dgst", "-sha256", "-sign", key_path],
            input=signing_input,
            stderr=subprocess.DEVNULL,
        )
    finally:
        try:
            os.unlink(key_path)
        except OSError:
            pass

    assertion = signing_input.decode("ascii") + "." + b64u(sig)
    form = urllib.parse.urlencode(
        {
            "grant_type": "urn:ietf:params:oauth:grant-type:jwt-bearer",
            "assertion": assertion,
        }
    ).encode("utf-8")
    req = urllib.request.Request(
        tok_uri,
        data=form,
        headers={"Content-Type": "application/x-www-form-urlencoded"},
        method="POST",
    )
    with urllib.request.urlopen(req, timeout=20) as resp:
        body = json.loads(resp.read().decode("utf-8"))
    token = str(body.get("access_token") or "").strip()
    if not token:
        raise RuntimeError("OAuth2 token exchange returned empty access_token")
    return token


class RestClient:
    def __init__(self, sa: dict[str, Any]) -> None:
        self._sa = sa
        self._token = ""
        self._token_exp = 0.0

    def token(self) -> str:
        now = time.time()
        if not self._token or now >= self._token_exp - 120:
            self._token = mint_oauth_token_from_sa(self._sa)
            self._token_exp = now + 3600
        return self._token

    def json_request(
        self,
        method: str,
        url: str,
        payload: dict[str, Any] | None = None,
        timeout: int = 30,
    ) -> tuple[int, dict[str, Any]]:
        headers = {"Authorization": f"Bearer {self.token()}"}
        data: bytes | None = None
        if payload is not None:
            headers["Content-Type"] = "application/json"
            data = json.dumps(payload).encode("utf-8")
        req = urllib.request.Request(url, data=data, headers=headers, method=method)
        try:
            with urllib.request.urlopen(req, timeout=timeout) as resp:
                raw = resp.read().decode("utf-8", errors="replace")
                return resp.status, (json.loads(raw) if raw.strip() else {})
        except urllib.error.HTTPError as exc:
            raw = exc.read().decode("utf-8", errors="replace")
            try:
                body = json.loads(raw) if raw.strip() else {}
            except Exception:
                body = {"raw": raw}
            return exc.code, body

    def gcs_upload_file(self, bucket: str, obj_name: str, local_path: str) -> None:
        enc_obj = urllib.parse.quote(obj_name, safe="")
        url = (
            f"https://storage.googleapis.com/upload/storage/v1/b/{urllib.parse.quote(bucket, safe='')}/o"
            f"?uploadType=media&name={enc_obj}"
        )
        data = Path(local_path).read_bytes()
        req = urllib.request.Request(
            url,
            data=data,
            headers={
                "Authorization": f"Bearer {self.token()}",
                "Content-Type": "application/gzip",
                "Content-Length": str(len(data)),
            },
            method="POST",
        )
        with urllib.request.urlopen(req, timeout=180) as resp:
            if resp.status not in (200, 201):
                raise RuntimeError(f"GCS upload failed with HTTP {resp.status}")

    def gcs_delete_object(self, bucket: str, obj_name: str) -> None:
        enc_obj = urllib.parse.quote(obj_name, safe="")
        url = f"https://storage.googleapis.com/storage/v1/b/{urllib.parse.quote(bucket, safe='')}/o/{enc_obj}"
        req = urllib.request.Request(
            url,
            headers={"Authorization": f"Bearer {self.token()}"},
            method="DELETE",
        )
        try:
            with urllib.request.urlopen(req, timeout=20):
                pass
        except Exception:
            pass

    def gcs_read_range(self, bucket: str, obj_name: str, offset: int) -> tuple[int, bytes]:
        enc_obj = urllib.parse.quote(obj_name, safe="")
        url = f"https://storage.googleapis.com/storage/v1/b/{urllib.parse.quote(bucket, safe='')}/o/{enc_obj}?alt=media"
        headers = {"Authorization": f"Bearer {self.token()}"}
        if offset > 0:
            headers["Range"] = f"bytes={offset}-"
        req = urllib.request.Request(url, headers=headers, method="GET")
        try:
            with urllib.request.urlopen(req, timeout=20) as resp:
                return resp.status, resp.read()
        except urllib.error.HTTPError as exc:
            return exc.code, b""
        except Exception:
            return 0, b""

    def gcs_list_prefix(self, bucket: str, prefix: str) -> list[str]:
        enc_pref = urllib.parse.quote(prefix, safe="")
        base = f"https://storage.googleapis.com/storage/v1/b/{urllib.parse.quote(bucket, safe='')}/o?prefix={enc_pref}"
        out: list[str] = []
        page_token = ""
        while True:
            url = f"{base}&pageToken={urllib.parse.quote(page_token, safe='')}" if page_token else base
            st, body = self.json_request("GET", url, timeout=30)
            if st != 200:
                break
            out.extend(str(item.get("name")) for item in (body.get("items") or []) if item.get("name"))
            page_token = str(body.get("nextPageToken") or "").strip()
            if not page_token:
                break
        return out

    def gcs_download_object(self, bucket: str, obj_name: str, dst_path: str) -> bool:
        st, data = self.gcs_read_range(bucket, obj_name, 0)
        if st not in (200, 206):
            return False
        os.makedirs(os.path.dirname(os.path.abspath(dst_path)), exist_ok=True)
        Path(dst_path).write_bytes(data)
        return True


def parse_gcs_uri(uri: str) -> tuple[str, str]:
    if not uri.startswith("gs://"):
        raise ValueError(f"not a gs:// URI: {uri}")
    rest = uri[len("gs://") :]
    if "/" not in rest:
        return rest, ""
    bkt, obj = rest.split("/", 1)
    return bkt, obj.lstrip("/")


def sa_resource_from_arg(sa_arg: str, default_project: str) -> tuple[str, str]:
    sa_arg = sa_arg.strip()
    if not sa_arg or sa_arg == "default":
        return "", ""
    if COMPUTE_SA_RE.search(sa_arg):
        raise SystemExit("refusing default Compute Engine service account for Cloud Build execution")
    if sa_arg.startswith("projects/") and "/serviceAccounts/" in sa_arg:
        return sa_arg.rsplit("/", 1)[-1], sa_arg
    m = re.match(r"^[^@]+@([a-z][a-z0-9-]{4,28}[a-z0-9])\.iam\.gserviceaccount\.com$", sa_arg)
    sa_proj = m.group(1) if m else default_project
    return sa_arg, f"projects/{sa_proj}/serviceAccounts/{sa_arg}"


def write_state_file(state_file: str, kv: dict[str, str]) -> None:
    os.makedirs(os.path.dirname(os.path.abspath(state_file)), exist_ok=True)
    fd = os.open(state_file, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(fd, "w", encoding="utf-8") as fh:
        for k, v in kv.items():
            fh.write(f"{k}={v}\n")


def read_state_file(state_file: str) -> dict[str, str]:
    out: dict[str, str] = {}
    if not os.path.isfile(state_file):
        return out
    for line in Path(state_file).read_text(encoding="utf-8").splitlines():
        if "=" in line:
            k, v = line.split("=", 1)
            out[k.strip()] = v.strip()
    return out


def gcloud_available(gcloud_bin: str) -> bool:
    return bool(shutil.which(gcloud_bin))


def gcloud_active_account(gcloud_bin: str) -> str:
    try:
        res = subprocess.run(
            [gcloud_bin, "auth", "list", "--filter=status:ACTIVE", "--format=value(account)"],
            capture_output=True,
            text=True,
            timeout=15,
        )
        if res.returncode == 0:
            for line in res.stdout.splitlines():
                acc = line.strip()
                if acc:
                    return acc
    except Exception:
        pass
    return ""


def cancel_build_gcloud(gcloud_bin: str, build_id: str, project: str, region: str) -> bool:
    if not build_id or not project or not region:
        return True
    desc = subprocess.run(
        [
            gcloud_bin,
            "builds",
            "describe",
            build_id,
            f"--project={project}",
            f"--region={region}",
            "--format=value(status)",
        ],
        capture_output=True,
        text=True,
    )
    status = desc.stdout.strip() if desc.returncode == 0 else ""
    if status in TERMINAL_STATUSES:
        log_info(f"build {build_id} already terminal ({status}); no cancel needed")
        return True
    log_info(f"cancelling active Cloud Build {build_id} (project={project}, region={region}, status={status or 'unknown'})")
    res = subprocess.run(
        [
            gcloud_bin,
            "builds",
            "cancel",
            build_id,
            f"--project={project}",
            f"--region={region}",
            "--quiet",
        ],
        capture_output=True,
        text=True,
    )
    if res.returncode != 0:
        log_err(f"gcloud builds cancel failed for {build_id} (rc={res.returncode})")
        return False
    return True


def cancel_build_rest(rest: RestClient, build_id: str, project: str, region: str) -> bool:
    if not build_id or not project or not region:
        return True
    base = f"https://cloudbuild.googleapis.com/v1/projects/{project}/locations/{region}/builds/{build_id}"
    try:
        st, body = rest.json_request("GET", base)
    except (urllib.error.URLError, http.client.HTTPException, TimeoutError, OSError) as exc:
        log_err(f"REST status check before cancel failed for {build_id}: {exc}")
        st, body = 0, {}
    status = str(body.get("status") or "") if st == 200 else ""
    if status in TERMINAL_STATUSES:
        log_info(f"build {build_id} already terminal ({status}); no cancel needed")
        return True
    log_info(f"cancelling active Cloud Build {build_id} (project={project}, region={region}, status={status or 'unknown'})")
    try:
        cst, _ = rest.json_request("POST", f"{base}:cancel", payload={})
        if 200 <= cst < 300:
            return True
        log_err(f"REST cancel returned HTTP {cst} for {build_id}")
        return False
    except (urllib.error.URLError, http.client.HTTPException, TimeoutError, OSError) as exc:
        log_err(f"REST cancel failed for {build_id}: {exc}")
        return False


def cmd_validate_config(args: argparse.Namespace) -> int:
    doc = validate_config(
        args.config,
        require_step=args.require_step or "",
        require_subs=args.require_sub or [],
        require_machine=args.require_machine or "E2_HIGHCPU_32",
    )
    mt = (doc.get("options") or {}).get("machineType", "")
    timeout = doc.get("timeout", "")
    log_info(f"config valid: {args.config} (machineType={mt}, timeout={timeout})")
    return 0


def cmd_stage(args: argparse.Namespace) -> int:
    size = stage_source_tarball(args.repo_root, args.out)
    log_info(f"staged credential-free archive: {args.out} ({size}B)")
    return 0


def cmd_cancel_from_state(args: argparse.Namespace) -> int:
    st = read_state_file(args.state_file)
    if not st:
        log_info(f"no state file at {args.state_file}; nothing to cancel")
        return 0
    bid = st.get("BUILD_ID", "")
    proj = st.get("PROJECT_ID", "")
    reg = st.get("REGION", "")
    if not bid or not proj or not reg:
        return 0
    if not args.prefer_rest and gcloud_available(args.gcloud_bin) and gcloud_active_account(args.gcloud_bin):
        if cancel_build_gcloud(args.gcloud_bin, bid, proj, reg):
            return 0
        log_info("gcloud cancel failed; falling back to GCP_SA REST cancellation if available")
    sa = load_gcp_sa_dict()
    if sa is not None:
        return 0 if cancel_build_rest(RestClient(sa), bid, proj, reg) else 1
    log_err("cannot cancel build: neither authenticated gcloud nor GCP_SA succeeded")
    return 1


def cmd_submit(args: argparse.Namespace) -> int:
    project = args.project.strip()
    region = args.region.strip()
    staging_bucket = args.staging_bucket.strip()
    if not PROJECT_RE.match(project):
        log_err(f"invalid GCP project ID: {project}")
        return 2
    if not REGION_RE.match(region):
        log_err(f"invalid GCP region: {region}")
        return 2
    if not BUCKET_RE.match(staging_bucket):
        log_err(f"invalid GCS staging bucket: {staging_bucket}")
        return 2

    cfg_doc = validate_config(args.config)

    subs: dict[str, str] = {}
    for item in args.sub or []:
        if "=" not in item:
            log_err(f"invalid --sub argument (expected KEY=VAL): {item}")
            return 2
        k, v = item.split("=", 1)
        subs[k.strip()] = v

    run_key = re.sub(r"[^a-z0-9._-]+", "-", args.run_key.lower()).strip("-")
    staging_obj = f"staging/{run_key}-source.tar.gz"
    staging_src_uri = f"gs://{staging_bucket}/{staging_obj}"
    logs_obj_prefix = f"logs/{run_key}"
    logs_uri = f"gs://{staging_bucket}/{logs_obj_prefix}"
    artifacts_uri = args.artifacts_uri.rstrip("/")

    sa_dict = load_gcp_sa_dict()
    use_gcloud = (not args.prefer_rest) and gcloud_available(args.gcloud_bin)
    if use_gcloud and sa_dict is not None:
        # Prefer gcloud only when it is already authenticated or explicitly mocked (non-system GCLOUD_BIN).
        if args.gcloud_bin == "gcloud" and not gcloud_active_account(args.gcloud_bin):
            use_gcloud = False

    if not use_gcloud and sa_dict is None:
        log_err("neither authenticated gcloud CLI nor GCP_SA credential JSON is available")
        return 1

    # Resolve Cloud Build execution service account (prefer explicit --service-account, else active non-compute SA).
    sa_req = (args.service_account or "").strip()
    if not sa_req:
        if sa_dict and str(sa_dict.get("client_email") or "").endswith(".iam.gserviceaccount.com"):
            sa_req = str(sa_dict["client_email"])
        elif use_gcloud:
            active_acc = gcloud_active_account(args.gcloud_bin)
            if active_acc.endswith(".iam.gserviceaccount.com") and not COMPUTE_SA_RE.search(active_acc):
                sa_req = active_acc
    sa_email, sa_resource = sa_resource_from_arg(sa_req, project)

    build_id = ""
    cancelled_by_signal = False
    uploaded = False
    ephemeral_sigstore_ver = ""
    rest_client: RestClient | None = None if use_gcloud else RestClient(sa_dict)  # type: ignore[arg-type]

    def handle_sig(signum: int, _frame: Any) -> None:
        nonlocal cancelled_by_signal
        cancelled_by_signal = True
        if build_id:
            if use_gcloud:
                cancel_build_gcloud(args.gcloud_bin, build_id, project, region)
            elif rest_client is not None:
                cancel_build_rest(rest_client, build_id, project, region)
        if ephemeral_sigstore_ver:
            destroy_ephemeral_sigstore_token_secret(ephemeral_sigstore_ver, use_gcloud, args.gcloud_bin, rest_client, project_id=project)
        raise SystemExit(128 + signum)

    signal.signal(signal.SIGINT, handle_sig)
    signal.signal(signal.SIGTERM, handle_sig)

    try:
        # Optional keyless Cosign OIDC ID token staging via Secret Manager (never passed in substitutions/GCS).
        if getattr(args, "mint_sigstore_token_secret", "") and sa_dict is not None:
            try:
                id_tok = mint_sigstore_id_token_from_sa(sa_dict)
                ephemeral_sigstore_ver = store_ephemeral_sigstore_token_secret(
                    project,
                    args.mint_sigstore_token_secret,
                    id_tok,
                    use_gcloud,
                    args.gcloud_bin,
                    rest_client,
                )
                subs["_SIGSTORE_TOKEN_SECRET_VERSION"] = ephemeral_sigstore_ver
                log_info(f"staged ephemeral aud=sigstore OIDC ID token in {ephemeral_sigstore_ver}")
            except Exception as exc:
                log_info(f"note: ephemeral sigstore token staging skipped ({exc}); worker will use IAM/ambient OIDC")
        log_info(
            f"uploading source archive to {staging_src_uri} "
            f"(transport={'gcloud' if use_gcloud else 'rest-api'})"
        )
        if use_gcloud:
            cp_res = subprocess.run(
                [args.gcloud_bin, "storage", "cp", "--quiet", args.source_tar, staging_src_uri],
                capture_output=True,
                text=True,
            )
            if cp_res.returncode != 0:
                log_err(f"failed to upload source archive: {cp_res.stderr.strip()}")
                return 1
        else:
            assert rest_client is not None
            rest_client.gcs_upload_file(staging_bucket, staging_obj, args.source_tar)
        uploaded = True

        log_info(
            f"submitting Cloud Build (project={project}, region={region}, run_key={run_key}, "
            f"sa={sa_resource or 'project-default'})"
        )
        if use_gcloud:
            pairs = [f"{k}={v}" for k, v in subs.items()]
            if any("," in p for p in pairs):
                delim = next((d for d in ("|", ";", "~", "!") if all(d not in p for p in pairs)), "|")
                sub_arg = f"^{delim}^{delim.join(pairs)}"
            else:
                sub_arg = ",".join(pairs)
            cmd = [
                args.gcloud_bin,
                "builds",
                "submit",
                staging_src_uri,
                f"--project={project}",
                f"--region={region}",
                f"--config={args.config}",
                f"--gcs-source-staging-dir=gs://{staging_bucket}/staging",
                f"--gcs-log-dir={logs_uri}",
                "--async",
                "--format=value(id)",
                "--quiet",
            ]
            if pairs:
                cmd.append(f"--substitutions={sub_arg}")
            if sa_resource:
                cmd.append(f"--service-account={sa_resource}")
            sub_res = subprocess.run(cmd, capture_output=True, text=True)
            if sub_res.returncode != 0:
                log_err(f"gcloud builds submit failed: {sub_res.stderr.strip()}")
                return 1
            build_id = sub_res.stdout.strip().splitlines()[0].strip() if sub_res.stdout.strip() else ""
        else:
            assert rest_client is not None
            merged_subs = dict(cfg_doc.get("substitutions") or {})
            merged_subs.update(subs)
            opts = dict(cfg_doc.get("options") or {})
            if "diskSizeGb" in opts and opts["diskSizeGb"] is not None:
                opts["diskSizeGb"] = str(opts["diskSizeGb"])
            build_body: dict[str, Any] = {
                "source": {
                    "storageSource": {
                        "bucket": staging_bucket,
                        "object": staging_obj,
                    }
                },
                "steps": cfg_doc.get("steps") or [],
                "timeout": str(cfg_doc.get("timeout") or "3600s"),
                "options": opts,
                "substitutions": merged_subs,
                "logsBucket": logs_uri,
            }
            if sa_resource:
                build_body["serviceAccount"] = sa_resource
            url = f"https://cloudbuild.googleapis.com/v1/projects/{project}/locations/{region}/builds"
            st, op = rest_client.json_request("POST", url, payload=build_body, timeout=60)
            if st not in (200, 201):
                log_err(f"Cloud Build REST submit failed (HTTP {st}): {json.dumps(op)[:500]}")
                return 1
            build_id = str(
                ((op.get("metadata") or {}).get("build") or {}).get("id")
                or op.get("id")
                or ""
            ).strip()

        if not build_id:
            log_err("Cloud Build submit returned empty build_id")
            return 1

        if args.state_file:
            write_state_file(
                args.state_file,
                {
                    "BUILD_ID": build_id,
                    "PROJECT_ID": project,
                    "REGION": region,
                    "STAGING_BUCKET": staging_bucket,
                    "RUN_KEY": run_key,
                    "LOGS_URI": logs_uri,
                    "ARTIFACTS_URI": artifacts_uri,
                },
            )

        console_url = f"https://console.cloud.google.com/cloud-build/builds;region={region}/{build_id}?project={project}"
        log_info(f"submitted build_id={build_id}")
        log_info(f"console: {console_url}")
        if artifacts_uri:
            log_info(f"artifacts: {artifacts_uri}/")

        final_status = ""
        start_ts = time.time()
        max_poll_errors = 12
        poll_errors = 0
        if use_gcloud:
            stream_remaining = max(1.0, args.max_wait - (time.time() - start_ts))
            try:
                subprocess.run(
                    [
                        args.gcloud_bin,
                        "builds",
                        "log",
                        build_id,
                        f"--project={project}",
                        f"--region={region}",
                        "--stream",
                        "--quiet",
                    ],
                    timeout=stream_remaining,
                    check=False,
                )
            except subprocess.TimeoutExpired:
                log_err(f"gcloud log streaming hit --max-wait ({args.max_wait}s) for build {build_id}")
            while not cancelled_by_signal:
                desc = subprocess.run(
                    [
                        args.gcloud_bin,
                        "builds",
                        "describe",
                        build_id,
                        f"--project={project}",
                        f"--region={region}",
                        "--format=value(status)",
                    ],
                    capture_output=True,
                    text=True,
                )
                if desc.returncode == 0:
                    poll_errors = 0
                    final_status = desc.stdout.strip()
                    if final_status in TERMINAL_STATUSES:
                        break
                else:
                    poll_errors += 1
                    log_err(f"transient gcloud builds describe failure ({poll_errors}/{max_poll_errors}) for {build_id}")
                    if poll_errors >= max_poll_errors:
                        log_err(f"aborting wait after {poll_errors} consecutive status poll failures; cancelling {build_id}")
                        cancel_build_gcloud(args.gcloud_bin, build_id, project, region)
                        final_status = "POLL_ERROR"
                        break
                if time.time() - start_ts >= args.max_wait:
                    log_err(f"wait timeout ({args.max_wait}s) exceeded for build {build_id}; cancelling")
                    cancel_build_gcloud(args.gcloud_bin, build_id, project, region)
                    final_status = "WAIT_TIMEOUT"
                    break
                time.sleep(args.poll_interval)
        else:
            assert rest_client is not None
            log_obj = f"{logs_obj_prefix}/log-{build_id}.txt"
            log_offset = 0
            status_url = f"https://cloudbuild.googleapis.com/v1/projects/{project}/locations/{region}/builds/{build_id}"
            transient_exc = (urllib.error.URLError, http.client.HTTPException, TimeoutError, OSError)
            while not cancelled_by_signal:
                try:
                    st, bdoc = rest_client.json_request("GET", status_url, timeout=30)
                except transient_exc as exc:
                    poll_errors += 1
                    log_err(f"transient REST status poll error ({poll_errors}/{max_poll_errors}) for {build_id}: {exc}")
                    if poll_errors >= max_poll_errors:
                        log_err(f"aborting wait after {poll_errors} consecutive REST poll errors; cancelling {build_id}")
                        cancel_build_rest(rest_client, build_id, project, region)
                        final_status = "POLL_ERROR"
                        break
                    if time.time() - start_ts >= args.max_wait:
                        log_err(f"wait timeout ({args.max_wait}s) exceeded for build {build_id}; cancelling")
                        cancel_build_rest(rest_client, build_id, project, region)
                        final_status = "WAIT_TIMEOUT"
                        break
                    time.sleep(min(args.poll_interval * poll_errors, 30))
                    continue

                if st == 200:
                    poll_errors = 0
                    final_status = str(bdoc.get("status") or "")
                elif st in (429, 500, 502, 503, 504):
                    poll_errors += 1
                    log_err(f"transient HTTP {st} polling build {build_id} ({poll_errors}/{max_poll_errors})")
                    if poll_errors >= max_poll_errors:
                        log_err(f"aborting wait after {poll_errors} consecutive HTTP errors; cancelling {build_id}")
                        cancel_build_rest(rest_client, build_id, project, region)
                        final_status = "POLL_ERROR"
                        break
                else:
                    log_err(f"unexpected HTTP {st} polling build {build_id}; cancelling")
                    cancel_build_rest(rest_client, build_id, project, region)
                    final_status = "POLL_ERROR"
                    break

                try:
                    rst, chunk = rest_client.gcs_read_range(staging_bucket, log_obj, log_offset)
                    if rst == 200 and log_offset > 0:
                        chunk = chunk[log_offset:]
                    if rst in (200, 206) and chunk:
                        sys.stdout.buffer.write(chunk)
                        sys.stdout.buffer.flush()
                        log_offset += len(chunk)
                except transient_exc as exc:
                    log_err(f"transient GCS log poll error for {build_id}: {exc}")

                if final_status in TERMINAL_STATUSES:
                    # One final log drain after terminal status.
                    try:
                        rst2, chunk2 = rest_client.gcs_read_range(staging_bucket, log_obj, log_offset)
                        if rst2 == 200 and log_offset > 0:
                            chunk2 = chunk2[log_offset:]
                        if rst2 in (200, 206) and chunk2:
                            sys.stdout.buffer.write(chunk2)
                            sys.stdout.buffer.flush()
                    except transient_exc:
                        pass
                    break
                if time.time() - start_ts >= args.max_wait:
                    log_err(f"wait timeout ({args.max_wait}s) exceeded for build {build_id}; cancelling")
                    cancel_build_rest(rest_client, build_id, project, region)
                    final_status = "WAIT_TIMEOUT"
                    break
                time.sleep(args.poll_interval)

        # Best-effort artifact download from GCS into --artifacts-dir (on both pass and fail).
        if artifacts_uri and args.artifacts_dir:
            os.makedirs(args.artifacts_dir, exist_ok=True)
            if use_gcloud:
                subprocess.run(
                    [
                        args.gcloud_bin,
                        "storage",
                        "cp",
                        "--recursive",
                        "--quiet",
                        f"{artifacts_uri}/*",
                        args.artifacts_dir,
                    ],
                    stdout=subprocess.DEVNULL,
                    stderr=subprocess.DEVNULL,
                    check=False,
                )
            else:
                assert rest_client is not None
                try:
                    art_bucket, art_prefix = parse_gcs_uri(artifacts_uri)
                    prefix_slash = f"{art_prefix.rstrip('/')}/" if art_prefix else ""
                    art_root = os.path.realpath(args.artifacts_dir)
                    for obj in rest_client.gcs_list_prefix(art_bucket, prefix_slash):
                        rel = obj[len(prefix_slash) :] if prefix_slash and obj.startswith(prefix_slash) else obj
                        if not rel or rel.endswith("/"):
                            continue
                        dst = os.path.realpath(os.path.join(art_root, rel))
                        if not dst.startswith(art_root + os.sep):
                            continue
                        rest_client.gcs_download_object(art_bucket, obj, dst)
                except Exception as exc:
                    log_err(f"best-effort GCS artifact download failed: {exc}")

        gh_summary = os.environ.get("GITHUB_STEP_SUMMARY", "").strip()
        if gh_summary:
            with open(gh_summary, "a", encoding="utf-8") as fh:
                fh.write(f"## Google Cloud Build Execution (`{build_id}`)\n\n")
                fh.write(f"- Project / Region: `{project}` / `{region}`\n")
                fh.write(f"- Status: **{final_status or 'UNKNOWN'}**\n")
                fh.write(f"- Console: {console_url}\n")
                if artifacts_uri:
                    fh.write(f"- Artifacts: `{artifacts_uri}/`\n")
                fh.write("\n")
                if args.artifacts_dir:
                    for md_name in ("dev-deploy-cloudbuild-summary.md", "summary.md"):
                        md_path = os.path.join(args.artifacts_dir, md_name)
                        if os.path.isfile(md_path):
                            fh.write(Path(md_path).read_text(encoding="utf-8", errors="replace"))
                            fh.write("\n")
                            break

        if final_status == "SUCCESS":
            log_info(f"PASS build_id={build_id} status=SUCCESS")
            return 0

        log_err(f"FAIL build_id={build_id} status={final_status or 'UNKNOWN'} ({console_url})")
        return 1
    finally:
        if ephemeral_sigstore_ver:
            destroy_ephemeral_sigstore_token_secret(ephemeral_sigstore_ver, use_gcloud, args.gcloud_bin, rest_client, project_id=project)
        if uploaded:
            if use_gcloud:
                subprocess.run(
                    [args.gcloud_bin, "storage", "rm", "--quiet", staging_src_uri],
                    stdout=subprocess.DEVNULL,
                    stderr=subprocess.DEVNULL,
                    check=False,
                )
            elif rest_client is not None:
                rest_client.gcs_delete_object(staging_bucket, staging_obj)


def build_parser() -> argparse.ArgumentParser:
    p = argparse.ArgumentParser(description="HUGO dual-mode Google Cloud Build submitter (CR-041)")
    sub = p.add_subparsers(dest="cmd", required=True)

    pv = sub.add_parser("validate-config", help="Validate Cloud Build YAML contract")
    pv.add_argument("--config", required=True)
    pv.add_argument("--require-step", default="")
    pv.add_argument("--require-sub", action="append", default=[])
    pv.add_argument("--require-machine", default="E2_HIGHCPU_32")

    ps = sub.add_parser("stage", help="Create credential-free source tarball preserving .git")
    ps.add_argument("--repo-root", required=True)
    ps.add_argument("--out", required=True)

    pc = sub.add_parser("cancel-from-state", help="Cancel active Cloud Build from state file")
    pc.add_argument("--state-file", required=True)
    pc.add_argument("--gcloud-bin", default=os.environ.get("GCLOUD_BIN", "gcloud"))
    pc.add_argument("--prefer-rest", action="store_true")

    pr = sub.add_parser("submit", help="Upload staged tarball, submit Cloud Build, stream logs, download artifacts")
    pr.add_argument("--config", required=True)
    pr.add_argument("--source-tar", required=True)
    pr.add_argument("--project", required=True)
    pr.add_argument("--region", required=True)
    pr.add_argument("--staging-bucket", required=True)
    pr.add_argument("--run-key", required=True)
    pr.add_argument("--artifacts-uri", default="")
    pr.add_argument("--artifacts-dir", default="")
    pr.add_argument("--state-file", default="")
    pr.add_argument("--service-account", default="")
    pr.add_argument("--sub", action="append", default=[])
    pr.add_argument("--gcloud-bin", default=os.environ.get("GCLOUD_BIN", "gcloud"))
    pr.add_argument("--poll-interval", type=int, default=5)
    pr.add_argument("--max-wait", type=int, default=3720)
    pr.add_argument("--prefer-rest", action="store_true")
    pr.add_argument("--mint-sigstore-token-secret", default="")
    return p


def main(argv: list[str] | None = None) -> int:
    parser = build_parser()
    args = parser.parse_args(argv)
    if args.cmd == "validate-config":
        return cmd_validate_config(args)
    if args.cmd == "stage":
        return cmd_stage(args)
    if args.cmd == "cancel-from-state":
        return cmd_cancel_from_state(args)
    if args.cmd == "submit":
        return cmd_submit(args)
    return 2


if __name__ == "__main__":
    sys.exit(main())

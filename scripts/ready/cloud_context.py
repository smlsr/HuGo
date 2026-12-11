#!/usr/bin/env python3
"""Resolve cloud environment context (project, impersonation SA, edge URLs, buckets)
for scripts/ready.sh and scripts/ready.d/00-core.sh.

Sources (highest precedence first):
  1. Explicit environment variables
  2. ENV_FILE (dotenv), then config/env/<env>.yaml
  3. deploy/terraform/envs/<env>/{backend.hcl,terraform.tfvars,*.auto.tfvars}, then the cached
     backend in .terraform/terraform.tfstate
  4. Terraform outputs JSON (READY_TF_OUTPUTS_JSON / EDGE_TF_OUTPUTS_JSON / `terraform output -json`)
  5. `gcloud config get-value project` (project fallback only)
"""
from __future__ import annotations

import json
import os
import re
import subprocess
import sys
import tempfile
from pathlib import Path
from typing import Any


DISABLE_IMPERSONATE_VALUES = {"none", "false", "0", "off", "no"}
PROJECT_RE = re.compile(r"^[a-z][a-z0-9-]{4,28}[a-z0-9]$")
SA_PROJECT_RE = re.compile(r"@([a-z][a-z0-9-]{4,28}[a-z0-9])\.iam\.gserviceaccount\.com$")
BUCKET_PROJECT_RE = re.compile(r"^([a-z][a-z0-9-]{4,28}[a-z0-9])-hugo-tfstate$")


def is_truthy(val: str) -> bool:
    return val.strip().lower() in {"1", "true", "yes", "on"}


def parse_dotenv_value(raw: str) -> str:
    """Match internal/secrets/env.parseEnvValue semantics."""
    has_leading_space = len(raw) > 0 and raw[0] in (" ", "\t")
    s = raw.strip()
    if not s:
        return ""
    if has_leading_space and s.startswith("#"):
        return ""
    if s[0] == "'":
        end = s.find("'", 1)
        if end < 0:
            return ""
        trailing = s[end + 1 :].strip()
        if trailing and not trailing.startswith("#"):
            return ""
        return s[1:end]
    if s[0] == '"':
        out: list[str] = []
        escaped = False
        i = 1
        while i < len(s):
            ch = s[i]
            if escaped:
                if ch == "n":
                    out.append("\n")
                elif ch == "r":
                    out.append("\r")
                elif ch == "t":
                    out.append("\t")
                elif ch in ("\\", '"'):
                    out.append(ch)
                else:
                    out.append("\\" + ch)
                escaped = False
                i += 1
                continue
            if ch == "\\":
                escaped = True
                i += 1
                continue
            if ch == '"':
                trailing = s[i + 1 :].strip()
                if trailing and not trailing.startswith("#"):
                    return ""
                return "".join(out)
            out.append(ch)
            i += 1
        return ""
    for i in range(1, len(s)):
        if s[i] == "#" and s[i - 1] in (" ", "\t"):
            return s[:i].strip()
    return s


def is_placeholder(val: str) -> bool:
    return val.startswith("__GENERATE") and val.endswith("__")


def parse_dotenv_file(path: Path) -> dict[str, str]:
    """Match internal/secrets/env.ParseEnvFile (last-match-wins, export, inline #, placeholders omitted)."""
    result: dict[str, str] = {}
    if not path.is_file():
        return result
    with path.open("r", encoding="utf-8", errors="replace") as fh:
        for raw_line in fh:
            line = raw_line.strip()
            if not line or line.startswith("#"):
                continue
            if line.startswith("export "):
                line = line[len("export ") :].strip()
            if "=" not in line:
                continue
            key, raw_val = line.split("=", 1)
            key = key.strip()
            if not key:
                continue
            val = parse_dotenv_value(raw_val)
            if not val or is_placeholder(val):
                result.pop(key, None)
            else:
                result[key] = val
    return result


def _strip_yaml_comment(line: str) -> str:
    quote = ""
    for i, ch in enumerate(line):
        if quote:
            if ch == quote:
                quote = ""
        elif ch in "\"'":
            quote = ch
        elif ch == "#" and (i == 0 or line[i - 1] in " \t"):
            return line[:i]
    return line


def _yaml_scalar(raw: str) -> Any:
    v = raw.strip()
    if not v or v == "~" or v.lower() == "null":
        return None
    if len(v) >= 2 and v[0] in "\"'" and v[-1] == v[0]:
        return v[1:-1]
    low = v.lower()
    if low in ("true", "yes", "on"):
        return True
    if low in ("false", "no", "off"):
        return False
    if re.fullmatch(r"[-+]?[0-9]+", v):
        return int(v)
    if v in ("{}", "[]"):
        return {} if v == "{}" else []
    return v


def parse_simple_yaml(text: str) -> dict[str, Any]:
    """Stdlib subset of YAML for config/env/<env>.yaml when PyYAML is absent: nested block
    mappings by indentation, scalars (quoted, null/~/empty, booleans, integers) and `#` comments
    outside quotes. Sequences and flow collections other than {} / [] are skipped."""
    root: dict[str, Any] = {}
    stack: list[tuple[int, dict[str, Any]]] = [(-1, root)]
    pending: list[tuple[dict[str, Any], str, dict[str, Any]]] = []
    for raw_line in text.splitlines():
        line = _strip_yaml_comment(raw_line).rstrip()
        body = line.strip()
        if not body or body.startswith(("- ", "---", "...")) or body == "-":
            continue
        m = re.match(r"""^("[^"]*"|'[^']*'|[^:"']+?)\s*:(?:[ \t]+(.*))?$""", body)
        if not m:
            continue
        indent = len(line) - len(line.lstrip(" "))
        key = m.group(1).strip().strip("\"'")
        while stack[-1][0] >= indent:
            stack.pop()
        parent = stack[-1][1]
        rest = m.group(2)
        if rest is None or not rest.strip():
            child: dict[str, Any] = {}
            parent[key] = child
            pending.append((parent, key, child))
            stack.append((indent, child))
        else:
            parent[key] = _yaml_scalar(rest)
    for parent, key, child in pending:
        if not child and parent.get(key) is child:
            parent[key] = None
    return root


def load_yaml_file(path: Path) -> dict[str, Any]:
    """Parse config/env/<env>.yaml. Raises ValueError for YAML that PyYAML rejects, so a broken
    file is reported instead of read as empty; without PyYAML the stdlib subset parser is used."""
    if not path.is_file():
        return {}
    text = path.read_text(encoding="utf-8", errors="replace")
    try:
        import yaml  # type: ignore
    except ImportError:
        return parse_simple_yaml(text)
    try:
        data = yaml.safe_load(text)
    except yaml.YAMLError as exc:
        mark = getattr(exc, "problem_mark", None)
        where = f" (line {mark.line + 1})" if mark is not None else ""
        raise ValueError(f"{path} is not valid YAML{where}") from None
    return data if isinstance(data, dict) else {}


def dig(mapping: dict[str, Any], *paths: tuple[str, ...]) -> str:
    for path in paths:
        cur: Any = mapping
        for key in path:
            if isinstance(cur, dict) and key in cur:
                cur = cur[key]
            else:
                cur = None
                break
        if isinstance(cur, str) and cur.strip():
            return cur.strip()
    return ""


def normalize_https(host_or_url: str) -> str:
    val = host_or_url.strip().rstrip("/")
    if not val:
        return ""
    if val.startswith(("http://", "https://")):
        return val
    return f"https://{val}"


SAFE_TF_OUTPUT_KEYS = {
    "project_id",
    "edge_domain",
    "edge_hosts",
    "edge_certificate_id",
    "edge_certificate_name",
    "edge_certificate_map_name",
    "edge_static_ip_name",
    "edge_static_ip_address",
    "edge_gateway_class_name",
    "blobs_bucket_name",
    "releases_bucket_name",
    "plugins_bucket_name",
    "bucket_names",
    "bucket_urls",
    "fleet_drift_alert_policy_id",
    "fleet_drift_alert_policy_name",
    "fleet_drift_alert_policy_display_name",
}


TF_OUTPUTS_ENV_KEYS = ("READY_TF_OUTPUTS_JSON", "EDGE_TF_OUTPUTS_JSON")


def read_outputs_override(raw: str) -> dict[str, Any]:
    """Terraform outputs from inline JSON (checked first; a long JSON string is not a valid path)
    or a file; a missing or invalid one yields {}."""
    raw = raw.strip()
    try:
        if raw.startswith("{"):
            data = json.loads(raw)
        else:
            p = Path(raw)
            try:
                is_file = p.is_file()
            except OSError:
                is_file = False
            if not is_file:
                return {}
            data = json.loads(p.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return {}
    return data if isinstance(data, dict) else {}


def load_tf_outputs(
    tf_env_dir: Path,
    impersonate_sa: str = "",
    impersonate_disabled: bool = False,
    allow_terraform: bool = True,
    strip_impersonation: bool = False,
) -> dict[str, Any]:
    # An explicit override is final: a missing or invalid one yields {} and never falls through to
    # a live `terraform output -json`.
    for env_key in TF_OUTPUTS_ENV_KEYS:
        raw = os.environ.get(env_key, "").strip()
        if raw:
            return read_outputs_override(raw)

    if not allow_terraform or not tf_env_dir.is_dir():
        return {}
    tf_bin = os.environ.get("TERRAFORM_BIN") or os.environ.get("TF_BIN") or "terraform"
    tf_env = os.environ.copy()
    if impersonate_disabled:
        tf_env["GOOGLE_IMPERSONATE_SERVICE_ACCOUNT"] = ""
        tf_env["CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT"] = ""
    elif impersonate_sa:
        tf_env["GOOGLE_IMPERSONATE_SERVICE_ACCOUNT"] = impersonate_sa
    with tempfile.TemporaryDirectory() as tmp:
        run_dir = tf_env_dir
        # Terraform reads impersonate_service_account from backend.hcl and the cached backend in
        # .terraform/terraform.tfstate; a disabled run, or one impersonating another SA, gets a
        # mirror with both stripped.
        if strip_impersonation:
            run_dir = mirror_without_impersonation(tf_env_dir, Path(tmp))
        try:
            proc = subprocess.run(
                [tf_bin, f"-chdir={run_dir}", "output", "-json"],
                capture_output=True,
                text=True,
                timeout=15,
                check=False,
                env=tf_env,
            )
            if proc.returncode == 0 and proc.stdout.strip():
                data = json.loads(proc.stdout)
                return data if isinstance(data, dict) else {}
        except Exception:
            pass
    return {}


_HCL_TAIL = r'\s*(?:(?:#|//).*)?$'
_HCL_SA_RE = re.compile(r'^\s*impersonate_service_account\s*=\s*"([^"]+)"' + _HCL_TAIL)
_HCL_SA_LINE_RE = re.compile(r"^\s*impersonate_service_account\s*=")
_HCL_BUCKET_RE = re.compile(r'^\s*bucket\s*=\s*"([^"]+)"' + _HCL_TAIL)
_TFVARS_PROJECT_RE = re.compile(r'^\s*project_id\s*=\s*"([a-z][a-z0-9-]{4,28}[a-z0-9])"' + _HCL_TAIL)
_PROJECT_ID_RE = re.compile(r"[a-z][a-z0-9-]{4,28}[a-z0-9]")


def sa_project(sa: str) -> str:
    m = SA_PROJECT_RE.search((sa or "").strip())
    return m.group(1) if m else ""


def bucket_project(bucket: str) -> str:
    m = BUCKET_PROJECT_RE.match((bucket or "").strip())
    return m.group(1) if m else ""


def read_backend_hcl(path: Path) -> dict[str, str]:
    out = {"bucket": "", "sa": ""}
    try:
        lines = path.read_text(encoding="utf-8", errors="replace").splitlines() if path.is_file() else []
    except OSError:
        lines = []
    for raw_line in lines:
        m_sa = _HCL_SA_RE.match(raw_line)
        if m_sa and not out["sa"]:
            out["sa"] = m_sa.group(1).strip()
        m_bkt = _HCL_BUCKET_RE.match(raw_line)
        if m_bkt and not out["bucket"]:
            out["bucket"] = m_bkt.group(1).strip()
    return out


def read_cached_backend(tf_env_dir: Path) -> dict[str, str]:
    """bucket and impersonate_service_account of the backend cached by `terraform init`."""
    out = {"bucket": "", "sa": ""}
    try:
        doc = json.loads((tf_env_dir / ".terraform" / "terraform.tfstate").read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return out
    cfg = doc.get("backend", {}).get("config", {}) if isinstance(doc, dict) and isinstance(doc.get("backend"), dict) else {}
    if isinstance(cfg, dict):
        for key, field in (("bucket", "bucket"), ("sa", "impersonate_service_account")):
            if isinstance(cfg.get(field), str):
                out[key] = cfg[field].strip()
    return out


def _tfvars_file_project(tfv: Path) -> str:
    try:
        text = tfv.read_text(encoding="utf-8", errors="replace")
    except OSError:
        return ""
    if tfv.name.endswith(".json"):
        try:
            doc = json.loads(text)
        except ValueError:
            return ""
        val = doc.get("project_id") if isinstance(doc, dict) else None
        return val if isinstance(val, str) and _PROJECT_ID_RE.fullmatch(val) else ""
    found = ""
    for raw_line in text.splitlines():
        m_p = _TFVARS_PROJECT_RE.match(raw_line)
        if m_p:
            found = m_p.group(1)
    return found


def read_tfvars_project(tf_env_dir: Path) -> str:
    """project_id Terraform would use: files in its load order, the last definition wins."""
    if not tf_env_dir.is_dir():
        return ""
    files = [tf_env_dir / "terraform.tfvars", tf_env_dir / "terraform.tfvars.json"]
    # Terraform loads *.auto.tfvars and *.auto.tfvars.json as one set in lexical filename order.
    files += sorted([*tf_env_dir.glob("*.auto.tfvars"), *tf_env_dir.glob("*.auto.tfvars.json")], key=lambda p: p.name)
    project = ""
    for tfv in files:
        if tfv.is_file():
            project = _tfvars_file_project(tfv) or project
    return project


def mirror_without_impersonation(tf_env_dir: Path, dst_root: Path) -> Path:
    """Symlink mirror of tf_env_dir whose backend.hcl and cached tfstate drop impersonation."""
    dst = dst_root / tf_env_dir.name
    dst.mkdir(parents=True)
    for item in tf_env_dir.iterdir():
        if item.name not in ("backend.hcl", ".terraform"):
            (dst / item.name).symlink_to(item.resolve())
    hcl = tf_env_dir / "backend.hcl"
    if hcl.is_file():
        kept = [ln for ln in hcl.read_text(encoding="utf-8", errors="replace").splitlines() if not _HCL_SA_LINE_RE.match(ln)]
        (dst / "backend.hcl").write_text("\n".join(kept) + "\n", encoding="utf-8")
    cache = tf_env_dir / ".terraform"
    if cache.is_dir():
        (dst / ".terraform").mkdir()
        for item in cache.iterdir():
            if item.name != "terraform.tfstate":
                (dst / ".terraform" / item.name).symlink_to(item.resolve())
        state = cache / "terraform.tfstate"
        if state.is_file():
            try:
                doc = json.loads(state.read_text(encoding="utf-8"))
                cfg = doc.get("backend", {}).get("config")
                if isinstance(cfg, dict):
                    cfg.pop("impersonate_service_account", None)
                text = json.dumps(doc, indent=2)
            except (ValueError, AttributeError):
                text = "\n".join(ln for ln in state.read_text(encoding="utf-8", errors="replace").splitlines() if "impersonate_service_account" not in ln)
            (dst / ".terraform" / "terraform.tfstate").write_text(text, encoding="utf-8")
    return dst


IMPERSONATE_ENV_KEYS = (
    "GOOGLE_IMPERSONATE_SERVICE_ACCOUNT",
    "CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT",
    "IMPERSONATE_SA",
)
_YAML_SA_PATHS = (("impersonate_service_account",), ("impersonate_sa",), ("gcp", "impersonate_service_account"))
Decision = tuple[str, str]  # ("disable", "") or ("sa", <service account>)


def _yaml_get(cfg: dict[str, Any], *paths: tuple[str, ...]) -> tuple[bool, Any]:
    """(found, value) of the first path present in cfg; a present null is found."""
    for path in paths:
        cur: Any = cfg
        for key in path:
            if isinstance(cur, dict) and key in cur:
                cur = cur[key]
            else:
                break
        else:
            return True, cur
    return False, None


def _imp_flag(val: Any) -> Decision | None:
    """A NO_IMPERSONATE value: truthy disables, anything else is not decisive."""
    if val is True or (isinstance(val, (int, float)) and not isinstance(val, bool) and val == 1):
        return ("disable", "")
    return ("disable", "") if isinstance(val, str) and is_truthy(val) else None


def _imp_sa_value(val: Any) -> Decision | None:
    if isinstance(val, str):
        v = val.strip()
        if not v:
            return None
        return ("disable", "") if v.lower() in DISABLE_IMPERSONATE_VALUES else ("sa", v)
    return None


def _imp_sa_level(values: list[Any]) -> Decision | None:
    """One precedence level of SA variables: a disable token anywhere wins, else the first SA."""
    decisions = [d for d in (_imp_sa_value(v) for v in values) if d]
    if any(d[0] == "disable" for d in decisions):
        return ("disable", "")
    return decisions[0] if decisions else None


def _imp_yaml_sa(cfg: dict[str, Any]) -> Decision | None:
    found, val = _yaml_get(cfg, *_YAML_SA_PATHS)
    if not found:
        return None
    # yaml.safe_load turns `false`, `no`, `~` and `0` into False/None/0: all disable.
    if val is None or val is False or (isinstance(val, int) and not isinstance(val, bool) and val == 0):
        return ("disable", "")
    if isinstance(val, str) and val.strip().lower() in ("null", "~"):
        return ("disable", "")
    return _imp_sa_value(val)


def sanitize_tf_outputs(tf_outputs: dict[str, Any]) -> dict[str, Any]:
    """Return a secret-stripped subset of Terraform outputs safe to share with drop-ins."""
    safe: dict[str, Any] = {}
    for key, val in tf_outputs.items():
        if key not in SAFE_TF_OUTPUT_KEYS:
            continue
        if isinstance(val, dict) and val.get("sensitive") is True:
            continue
        safe[key] = val
    return safe


def tf_val(tf_outputs: dict[str, Any], key: str) -> Any:
    entry = tf_outputs.get(key)
    if isinstance(entry, dict) and "value" in entry:
        return entry["value"]
    return entry


ENV_PROJECT_KEYS = ("PROJECT", "PROJECT_ID", "GCP_PROJECT", "GOOGLE_CLOUD_PROJECT", "GCP_PROJECT_ID", "CLOUDSDK_CORE_PROJECT")
DOTENV_PROJECT_KEYS = ("PROJECT", "PROJECT_ID", "GCP_PROJECT", "GCP_PROJECT_ID", "GOOGLE_CLOUD_PROJECT")
_YAML_PROJECT_PATHS = (("project",), ("project_id",), ("gcp", "project"), ("gcp", "project_id"))


def resolve_context(repo_root: Path, target_env: str, env_file_path: str) -> dict[str, Any]:
    env_map = parse_dotenv_file(Path(env_file_path)) if env_file_path else {}
    cfg_yaml_path = Path(
        os.environ.get("READY_ENV_CONFIG", str(repo_root / "config" / "env" / f"{target_env}.yaml"))
    )
    config_errors: list[str] = []
    try:
        cfg_yaml = load_yaml_file(cfg_yaml_path)
    except ValueError as exc:
        config_errors.append(str(exc))
        cfg_yaml = {}

    tf_envs_dir = Path(os.environ.get("TF_ENVS_DIR", str(repo_root / "deploy" / "terraform" / "envs")))
    tf_env_dir = tf_envs_dir / target_env
    backend = read_backend_hcl(tf_env_dir / "backend.hcl")
    cached = read_cached_backend(tf_env_dir)
    backend_project = bucket_project(backend["bucket"]) or sa_project(backend["sa"])
    tfvars_project = read_tfvars_project(tf_env_dir)

    # 1. Explicit project and its source level: 0 environment, 1 env file, 2 config/env/<env>.yaml.
    project, project_level = "", -1
    for level, cands in enumerate((
        [os.environ.get(k, "") for k in ENV_PROJECT_KEYS],
        [env_map.get(k, "") for k in DOTENV_PROJECT_KEYS],
        [dig(cfg_yaml, *_YAML_PROJECT_PATHS)],
    )):
        project = next((c.strip() for c in cands if c.strip()), "")
        if project:
            project_level = level
            break

    # 2. Impersonation, first decisive source wins: NO_IMPERSONATE env, the *IMPERSONATE* env
    # vars, dotenv NO_IMPERSONATE, the dotenv SA vars, config/env/<env>.yaml, then backend.hcl,
    # then the backend cached in .terraform/terraform.tfstate.
    # An SA for another project than the explicit one, from a source below the project's, is
    # skipped rather than impersonated.
    chain = (
        (0, _imp_flag(os.environ.get("NO_IMPERSONATE"))),
        (0, _imp_sa_level([os.environ.get(k) for k in IMPERSONATE_ENV_KEYS])),
        (1, _imp_flag(env_map.get("NO_IMPERSONATE"))),
        (1, _imp_sa_level([env_map.get(k) for k in IMPERSONATE_ENV_KEYS])),
        (2, _imp_flag(_yaml_get(cfg_yaml, ("no_impersonate",), ("gcp", "no_impersonate"))[1])),
        (2, _imp_yaml_sa(cfg_yaml)),
    )
    decision: Decision | None = None
    rejected_sa: list[str] = []
    for level, cand in chain:
        if cand is None:
            continue
        if cand[0] == "sa" and project and level > project_level and sa_project(cand[1]) not in ("", project):
            rejected_sa.append(cand[1])
            continue
        decision = cand
        break
    impersonate_disabled = decision is not None and decision[0] == "disable"
    impersonate_sa = decision[1] if decision is not None else ""

    # The project everything else must agree with: explicit, else the chosen SA's, else
    # backend.hcl's (bucket, then SA), else the tfvars files' project_id, else the cached
    # backend in .terraform/terraform.tfstate (the most likely to be stale).
    anchor_project = (
        project
        or sa_project(impersonate_sa)
        or backend_project
        or tfvars_project
        or bucket_project(cached["bucket"])
        or sa_project(cached["sa"])
    )

    # backend.hcl's SA is a fallback only, and never for a different project than the anchor.
    if backend["sa"] and decision is None:
        if sa_project(backend["sa"]) in ("", anchor_project):
            impersonate_sa = backend["sa"]
        else:
            rejected_sa.append(backend["sa"])
    # Without one, the SA `terraform init` cached is what Terraform will impersonate.
    if cached["sa"] and decision is None and not impersonate_sa:
        if sa_project(cached["sa"]) in ("", anchor_project):
            impersonate_sa = cached["sa"]
        elif cached["sa"] not in rejected_sa:
            rejected_sa.append(cached["sa"])
    project = anchor_project

    tf_dir_foreign = bool(anchor_project) and any(
        p and p != anchor_project
        for p in (
            bucket_project(backend["bucket"]),
            sa_project(backend["sa"]),
            tfvars_project,
            bucket_project(cached["bucket"]),
            sa_project(cached["sa"]),
        )
    )
    # The env dir's own SA (backend.hcl or cached backend) must not be used when impersonation is
    # off or another SA was chosen.
    dir_sas = {sa for sa in (backend["sa"], cached["sa"]) if sa}
    tf_dir_strip = bool(dir_sas) and (impersonate_disabled or any(sa != impersonate_sa for sa in dir_sas))

    def _outputs_project(outputs: dict[str, Any]) -> str:
        val = tf_val(outputs, "project_id")
        return val.strip() if isinstance(val, str) else ""

    foreign_outputs_env = [
        key
        for key in TF_OUTPUTS_ENV_KEYS
        if os.environ.get(key, "").strip()
        and anchor_project
        and _outputs_project(read_outputs_override(os.environ[key])) not in ("", anchor_project)
    ]

    # Only call `terraform output -json` when non-local, and never in a tf_env_dir whose backend
    # config or cached backend state belongs to another project than the anchor.
    tf_outputs: dict[str, Any] = {}
    if target_env != "local":
        tf_outputs = load_tf_outputs(
            tf_env_dir,
            impersonate_sa=impersonate_sa,
            impersonate_disabled=impersonate_disabled,
            allow_terraform=not tf_dir_foreign,
            strip_impersonation=tf_dir_strip,
        )
        if anchor_project and _outputs_project(tf_outputs) not in ("", anchor_project):
            tf_outputs = {}

    if not project:
        tf_proj = tf_val(tf_outputs, "project_id")
        if isinstance(tf_proj, str) and PROJECT_RE.match(tf_proj.strip()):
            project = tf_proj.strip()

    if not project and target_env != "local" and os.environ.get("READY_SKIP_GCLOUD_CONFIG", "0") != "1":
        gcloud_bin = os.environ.get("GCLOUD_BIN", "gcloud")
        try:
            proc = subprocess.run(
                [gcloud_bin, "config", "get-value", "project"],
                capture_output=True,
                text=True,
                timeout=5,
                check=False,
            )
            val = proc.stdout.strip()
            if proc.returncode == 0 and val and val != "(unset)":
                project = val
        except Exception:
            pass

    # 3. Cloud URLs
    tf_hosts = tf_val(tf_outputs, "edge_hosts")
    if not isinstance(tf_hosts, dict):
        tf_hosts = {}
    tf_domain = tf_val(tf_outputs, "edge_domain")
    if not isinstance(tf_domain, str):
        tf_domain = ""

    explicit_domain = str(
        os.environ.get("EDGE_BASE_DOMAIN", "").strip()
        or env_map.get("EDGE_BASE_DOMAIN", "").strip()
        or dig(cfg_yaml, ("edge_domain",), ("domain",), ("edge", "domain"))
        or ""
    ).strip()
    edge_domain = explicit_domain or tf_domain.strip()

    def edge_host(name: str) -> str:
        # A domain set in the environment, env file or config/env/<env>.yaml beats the Terraform
        # outputs' hosts, which then belong to another domain; Terraform's hosts for that same
        # domain stay, since they may carry custom names.
        tf_host = str(tf_hosts.get(name, "")) if tf_hosts.get(name) else ""
        if explicit_domain and explicit_domain != tf_domain.strip():
            return f"https://{name}.{explicit_domain}"
        return tf_host or (f"https://{name}.{edge_domain}" if edge_domain else "")

    base_url = normalize_https(
        os.environ.get("HUGO_BASE_URL", "")
        or os.environ.get("EDGE_APP_URL", "")
        or env_map.get("HUGO_BASE_URL", "")
        or dig(cfg_yaml, ("base_url",), ("app_url",), ("edge", "hosts", "app"), ("hosts", "app"))
        or edge_host("app")
    )
    api_url = normalize_https(
        os.environ.get("HUGO_API_URL", "")
        or os.environ.get("HUGO_API_BASE_URL", "")
        or os.environ.get("API_BASE_URL", "")
        or os.environ.get("EDGE_API_URL", "")
        or env_map.get("HUGO_API_URL", "")
        or env_map.get("HUGO_API_BASE_URL", "")
        or dig(cfg_yaml, ("api_url",), ("edge", "hosts", "api"), ("hosts", "api"))
        or edge_host("api")
    )
    otlp_url = normalize_https(
        os.environ.get("HUGO_OTLP_URL", "")
        or os.environ.get("EDGE_OTLP_URL", "")
        or env_map.get("HUGO_OTLP_URL", "")
        or dig(cfg_yaml, ("otlp_url",), ("edge", "hosts", "otlp"), ("hosts", "otlp"))
        or edge_host("otlp")
    )

    # 4. Cloud bucket names
    tf_bucket_names = tf_val(tf_outputs, "bucket_names")
    if not isinstance(tf_bucket_names, dict):
        tf_bucket_names = {}

    def resolve_bucket(role: str, env_key: str, tf_key: str) -> str:
        val = (
            os.environ.get(env_key, "").strip()
            or env_map.get(env_key, "").strip()
            or dig(
                cfg_yaml,
                (f"{role}_bucket",),
                (f"{role}_bucket_name",),
                ("buckets", role),
                ("storage", f"{role}_bucket"),
            )
            or (str(tf_val(tf_outputs, tf_key) or "").strip())
            or (str(tf_bucket_names.get(role, "") or "").strip())
        )
        if val.startswith("gs://"):
            val = val[len("gs://") :].strip("/")
        return val

    blobs_bucket = resolve_bucket("blobs", "BLOBS_BUCKET", "blobs_bucket_name")
    releases_bucket = resolve_bucket("releases", "RELEASES_BUCKET", "releases_bucket_name")
    plugins_bucket = resolve_bucket("plugins", "PLUGINS_BUCKET", "plugins_bucket_name")

    edge_cert_name = (
        os.environ.get("EDGE_CERT_NAME", "").strip()
        or env_map.get("EDGE_CERT_NAME", "").strip()
        or dig(cfg_yaml, ("edge_certificate_name",), ("edge", "certificate_name"), ("certificate_name",))
        or str(tf_val(tf_outputs, "edge_certificate_name") or "").strip()
    )

    safe_tf_outputs = sanitize_tf_outputs(tf_outputs)

    return {
        "project": project,
        "impersonate_disabled": impersonate_disabled,
        "impersonate_sa": "" if impersonate_disabled else impersonate_sa,
        "edge_domain": edge_domain,
        "edge_cert_name": edge_cert_name,
        "base_url": base_url,
        "api_url": api_url,
        "otlp_url": otlp_url,
        "blobs_bucket": blobs_bucket,
        "releases_bucket": releases_bucket,
        "plugins_bucket": plugins_bucket,
        "safe_tf_outputs": safe_tf_outputs,
        "anchor_project": anchor_project,
        "tf_dir_foreign": tf_dir_foreign,
        "tf_dir_strip": tf_dir_strip,
        "foreign_outputs_env": foreign_outputs_env,
        "rejected_impersonate_sa": rejected_sa,
        "config_errors": config_errors,
    }


def main() -> int:
    if len(sys.argv) == 4 and sys.argv[1] == "--mirror-tf":
        # cloud_context.py --mirror-tf <tf_env_dir> <dst_root>: prints the stripped mirror's path.
        print(mirror_without_impersonation(Path(sys.argv[2]), Path(sys.argv[3])))
        return 0
    if len(sys.argv) < 3:
        sys.stderr.write("usage: cloud_context.py <repo_root> <env> [env_file]\n"
                         "       cloud_context.py --mirror-tf <tf_env_dir> <dst_root>\n")
        return 2
    repo_root = Path(sys.argv[1])
    target_env = sys.argv[2]
    env_file = sys.argv[3] if len(sys.argv) > 3 else ""
    ctx = resolve_context(repo_root, target_env, env_file)
    print(json.dumps(ctx))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

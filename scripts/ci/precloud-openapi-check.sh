#!/usr/bin/env bash
# Fast pre-cloud OpenAPI/AsyncAPI lint & drift check for `jobs.plan` on `ubuntu-slim` (CR-040).
# Runs in <1s with zero Go/Node/Flutter installs (and works both with PyYAML and pure Python
# stdlib when PyYAML is absent on minimal runners) BEFORE `cloud-build` launches E2_HIGHCPU_32:
#   1. Shell syntax (`bash -n`) for scripts/openapi/*.sh
#   2. YAML syntax validation for api/openapi/**, api/asyncapi/**, api/oapi-codegen.yaml
#   3. Required OpenAPI 3.x top-level keys and relative `$ref` file/pointer resolution
#   4. Operation `x-authz` (against config/casbin/policy.csv) or public `security: []` + `x-public-reason`
#   5. Drift parity between api/openapi/hugo.v1.yaml operations and api/gen/authz.gen.go
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"
cd "$REPO_ROOT"

sh_count=0
for script in scripts/openapi/*.sh; do
  [ -f "$script" ] || continue
  bash -n "$script"
  sh_count=$((sh_count + 1))
done

python3 - "$REPO_ROOT" <<'PYEOF'
import csv
import os
import re
import sys
from typing import Any

repo_root = sys.argv[1]
HTTP_METHODS = ("get", "post", "put", "patch", "delete", "head", "options")
HTTP_METHOD_SET = set(HTTP_METHODS)
PAYLOAD_DATA_KEYS = {"example", "examples", "default"}

yaml = None
YAML_LOADER = None
if os.environ.get("HUGO_PRECLOUD_DISABLE_PYYAML", "0") != "1":
    try:
        import yaml as _yaml  # type: ignore

        yaml = _yaml
        YAML_LOADER = getattr(_yaml, "CSafeLoader", _yaml.SafeLoader)
    except ModuleNotFoundError:
        yaml = None
        YAML_LOADER = None

yaml_targets = ["api/openapi", "api/asyncapi", "api/oapi-codegen.yaml"]
yaml_files: list[str] = []
for target in yaml_targets:
    full = os.path.join(repo_root, target)
    if os.path.isfile(full):
        yaml_files.append(full)
    elif os.path.isdir(full):
        for dirpath, _, filenames in os.walk(full):
            for name in sorted(filenames):
                if name.endswith((".yaml", ".yml")):
                    yaml_files.append(os.path.join(dirpath, name))

errors: list[str] = []
parsed_docs: dict[str, Any] = {}


def unquote_yaml_scalar(raw: str) -> str:
    s = raw.strip()
    if len(s) >= 2 and ((s[0] == "'" and s[-1] == "'") or (s[0] == '"' and s[-1] == '"')):
        return s[1:-1]
    return s


def strip_yaml_comment(line: str) -> str:
    in_single = False
    in_double = False
    for i, ch in enumerate(line):
        if ch == "'" and not in_double:
            in_single = not in_single
        elif ch == '"' and not in_single:
            in_double = not in_double
        elif ch == "#" and not in_single and not in_double:
            if i == 0 or line[i - 1].isspace():
                return line[:i]
    return line


for path in yaml_files:
    rel = os.path.relpath(path, repo_root)
    try:
        raw = open(path, "r", encoding="utf-8").read()
    except OSError as exc:
        errors.append(f"{rel}: failed to read file: {exc}")
        continue
    if "\x00" in raw:
        errors.append(f"{rel}: contains NUL byte")
        continue
    if yaml is not None:
        try:
            parsed_docs[os.path.realpath(path)] = yaml.load(raw, Loader=YAML_LOADER)
        except Exception as exc:
            errors.append(f"{rel}: invalid YAML: {exc}")
    else:
        for lineno, line in enumerate(raw.splitlines(), 1):
            if line.startswith("\t"):
                errors.append(f"{rel}:{lineno}: tab indentation is invalid in YAML")
                break


def resolve_pointer(doc: Any, fragment: str) -> tuple[bool, Any]:
    if not fragment or fragment == "/":
        return True, doc
    parts = fragment.lstrip("/").split("/")
    cur = doc
    for raw_part in parts:
        part = raw_part.replace("~1", "/").replace("~0", "~")
        if isinstance(cur, dict) and part in cur:
            cur = cur[part]
        elif isinstance(cur, list):
            try:
                cur = cur[int(part)]
            except (ValueError, IndexError):
                return False, None
        else:
            return False, None
    return True, cur


def check_refs(node: Any, source_path: str) -> None:
    if isinstance(node, dict):
        ref = node.get("$ref")
        if isinstance(ref, str) and ref and not ref.startswith(("http://", "https://", "/")):
            file_part, _, frag = ref.partition("#")
            if file_part:
                target_path = os.path.realpath(os.path.join(os.path.dirname(source_path), file_part))
                if not os.path.isfile(target_path):
                    errors.append(
                        f"{os.path.relpath(source_path, repo_root)}: broken $ref target {ref!r}"
                    )
                elif yaml is not None and frag:
                    target_doc = parsed_docs.get(target_path)
                    if target_doc is None:
                        try:
                            with open(target_path, "r", encoding="utf-8") as tfh:
                                target_doc = yaml.load(tfh, Loader=YAML_LOADER)
                            parsed_docs[target_path] = target_doc
                        except Exception as exc:
                            errors.append(
                                f"{os.path.relpath(source_path, repo_root)}: failed to load $ref {ref!r}: {exc}"
                            )
                            target_doc = None
                    if target_doc is not None:
                        ok, _ = resolve_pointer(target_doc, frag)
                        if not ok:
                            errors.append(
                                f"{os.path.relpath(source_path, repo_root)}: broken $ref pointer {ref!r}"
                            )
            elif yaml is not None and frag:
                src_doc = parsed_docs.get(os.path.realpath(source_path))
                if src_doc is not None:
                    ok, _ = resolve_pointer(src_doc, frag)
                    if not ok:
                        errors.append(
                            f"{os.path.relpath(source_path, repo_root)}: broken local $ref {ref!r}"
                        )
        for k, v in node.items():
            if k in PAYLOAD_DATA_KEYS:
                continue
            check_refs(v, source_path)
    elif isinstance(node, list):
        for item in node:
            check_refs(item, source_path)


def check_refs_stdlib(source_path: str) -> None:
    """Zero-dependency external $ref checker ignoring example/examples/default blocks."""
    rel = os.path.relpath(source_path, repo_root)
    raw = open(source_path, "r", encoding="utf-8").read()
    skip_indent: int | None = None
    ref_re = re.compile(r"""^\s*(?:-\s+)?\$ref\s*:\s*(.+)$""")

    for line in raw.splitlines():
        clean = strip_yaml_comment(line)
        stripped = clean.strip()
        if not stripped:
            continue
        indent = len(clean) - len(clean.lstrip(" "))
        if skip_indent is not None:
            if indent > skip_indent:
                continue
            skip_indent = None
        m_key = re.match(r"^\s*(?:-\s+)?([A-Za-z0-9_-]+)\s*:", clean)
        if m_key and m_key.group(1) in PAYLOAD_DATA_KEYS:
            skip_indent = indent
            continue
        m_ref = ref_re.match(clean)
        if not m_ref:
            continue
        ref = unquote_yaml_scalar(m_ref.group(1))
        if not ref or ref.startswith(("http://", "https://", "/")):
            continue
        file_part, _, _frag = ref.partition("#")
        if file_part:
            target_path = os.path.realpath(os.path.join(os.path.dirname(source_path), file_part))
            if not os.path.isfile(target_path):
                errors.append(f"{rel}: broken $ref target {ref!r}")


if yaml is not None:
    for real_path, doc in parsed_docs.items():
        if doc is not None:
            check_refs(doc, real_path)
else:
    for path in yaml_files:
        check_refs_stdlib(path)


def load_policy_pairs(policy_file: str) -> set[tuple[str, str]]:
    pairs: set[tuple[str, str]] = set()
    if not os.path.isfile(policy_file):
        return pairs
    with open(policy_file, "r", encoding="utf-8") as pfh:
        for row in csv.reader(pfh):
            if not row:
                continue
            first = row[0].strip()
            if not first or first.startswith("#"):
                continue
            if first == "p" and len(row) >= 5:
                pairs.add((row[3].strip(), row[4].strip()))
    return pairs


def extract_ops_from_yaml_block_stdlib(
    lines: list[str], method_indent: int, route_path: str
) -> list[tuple[str, dict[str, Any]]]:
    """Parse HTTP method blocks at `method_indent` without PyYAML."""
    ops: list[tuple[str, dict[str, Any]]] = []
    cur_method: str | None = None
    cur_op: dict[str, Any] = {}
    in_x_authz = False
    x_authz_indent = -1
    in_security = False
    security_indent = -1

    def flush() -> None:
        if cur_method is not None:
            ops.append((cur_method, dict(cur_op)))

    for raw_line in lines:
        clean = strip_yaml_comment(raw_line)
        stripped = clean.strip()
        if not stripped:
            continue
        indent = len(clean) - len(clean.lstrip(" "))
        if indent < method_indent:
            break
        if indent == method_indent:
            m = re.match(r"^([a-z]+)\s*:\s*$", stripped)
            if m and m.group(1) in HTTP_METHOD_SET:
                flush()
                cur_method = m.group(1)
                cur_op = {"operationId": "", "is_public": False, "x_public_reason": "", "x_authz": None}
                in_x_authz = False
                in_security = False
            else:
                flush()
                cur_method = None
                in_x_authz = False
                in_security = False
            continue

        if cur_method is None:
            continue

        if in_x_authz and indent > x_authz_indent:
            if ":" in stripped:
                k, v = stripped.split(":", 1)
                k = k.strip()
                if k in ("obj", "act"):
                    if cur_op["x_authz"] is None:
                        cur_op["x_authz"] = {}
                    cur_op["x_authz"][k] = unquote_yaml_scalar(v)
            continue
        in_x_authz = False

        if in_security and indent > security_indent:
            # Non-empty security list entries mean it is NOT `security: []`.
            cur_op["is_public"] = False
            continue
        in_security = False

        # Direct operation fields live at method_indent + 2.
        if indent == method_indent + 2 and ":" in stripped:
            k, v = stripped.split(":", 1)
            k = k.strip()
            v_str = v.strip()
            if k == "operationId":
                cur_op["operationId"] = unquote_yaml_scalar(v_str)
            elif k == "x-public-reason":
                cur_op["x_public_reason"] = unquote_yaml_scalar(v_str)
            elif k == "security":
                if v_str == "[]":
                    cur_op["is_public"] = True
                else:
                    in_security = True
                    security_indent = indent
            elif k == "x-authz":
                if v_str.startswith("{") and v_str.endswith("}"):
                    inner = v_str[1:-1]
                    parsed: dict[str, str] = {}
                    for part in inner.split(","):
                        if ":" in part:
                            pk, pv = part.split(":", 1)
                            parsed[pk.strip()] = unquote_yaml_scalar(pv)
                    cur_op["x_authz"] = parsed
                else:
                    cur_op["x_authz"] = {}
                    in_x_authz = True
                    x_authz_indent = indent

    flush()
    return ops


def extract_all_ops_stdlib(spec_file: str) -> list[tuple[str, str, dict[str, Any]]]:
    """Extract (route_path, method, op_dict) from api/openapi/hugo.v1.yaml + referenced path files."""
    raw = open(spec_file, "r", encoding="utf-8").read()
    for req_key in ("openapi:", "info:", "paths:"):
        if not re.search(rf"^{re.escape(req_key)}", raw, re.MULTILINE):
            errors.append(f"api/openapi/hugo.v1.yaml: missing required top-level key {req_key[:-1]!r}")

    lines = raw.splitlines()
    in_paths = False
    cur_route: str | None = None
    cur_route_lines: list[str] = []
    cur_route_ref: str | None = None
    routes: list[tuple[str, str | None, list[str]]] = []

    def flush_route() -> None:
        if cur_route is not None:
            routes.append((cur_route, cur_route_ref, list(cur_route_lines)))

    for line in lines:
        clean = strip_yaml_comment(line)
        stripped = clean.strip()
        if not stripped:
            continue
        indent = len(clean) - len(clean.lstrip(" "))
        if indent == 0:
            if in_paths:
                flush_route()
                cur_route = None
                break
            if stripped == "paths:":
                in_paths = True
            continue
        if not in_paths:
            continue
        if indent == 2 and stripped.endswith(":"):
            flush_route()
            cur_route = unquote_yaml_scalar(stripped[:-1])
            cur_route_lines = []
            cur_route_ref = None
            continue
        if cur_route is not None:
            if indent == 4 and stripped.startswith("$ref:"):
                cur_route_ref = unquote_yaml_scalar(stripped.split(":", 1)[1])
            else:
                cur_route_lines.append(line)
    if in_paths:
        flush_route()

    all_ops: list[tuple[str, str, dict[str, Any]]] = []
    spec_dir = os.path.dirname(spec_file)
    ref_file_cache: dict[str, list[str]] = {}

    for route_path, ref_val, inline_lines in routes:
        if ref_val:
            file_part, _, frag = ref_val.partition("#")
            ref_path = os.path.realpath(os.path.join(spec_dir, file_part))
            if not os.path.isfile(ref_path):
                continue
            ref_lines = ref_file_cache.get(ref_path)
            if ref_lines is None:
                ref_lines = open(ref_path, "r", encoding="utf-8").read().splitlines()
                ref_file_cache[ref_path] = ref_lines
            if not frag or frag == "/":
                for method, op in extract_ops_from_yaml_block_stdlib(ref_lines, 0, route_path):
                    all_ops.append((route_path, method, op))
            else:
                # Pointer inside paths/*.yaml (e.g. #/paths/~1api~1v1~1foo or #/key)
                ptr_parts = [p.replace("~1", "/").replace("~0", "~") for p in frag.lstrip("/").split("/")]
                target_key = ptr_parts[-1]
                target_indent = (len(ptr_parts) - 1) * 2
                capturing = False
                block_lines: list[str] = []
                for rl in ref_lines:
                    rc = strip_yaml_comment(rl)
                    rs = rc.strip()
                    if not rs:
                        continue
                    ri = len(rc) - len(rc.lstrip(" "))
                    if capturing:
                        if ri <= target_indent:
                            break
                        block_lines.append(rl)
                    elif ri == target_indent and rs.endswith(":") and unquote_yaml_scalar(rs[:-1]) == target_key:
                        capturing = True
                if block_lines:
                    for method, op in extract_ops_from_yaml_block_stdlib(
                        block_lines, target_indent + 2, route_path
                    ):
                        all_ops.append((route_path, method, op))
        else:
            for method, op in extract_ops_from_yaml_block_stdlib(inline_lines, 4, route_path):
                all_ops.append((route_path, method, op))
    return all_ops


spec_path = os.path.join(repo_root, "api/openapi/hugo.v1.yaml")
policy_path = os.path.join(repo_root, "config/casbin/policy.csv")
authz_gen_path = os.path.join(repo_root, "api/gen/authz.gen.go")

spec_ops_protected: dict[str, tuple[str, str, str, str]] = {}
spec_ops_public: dict[str, tuple[str, str]] = {}


def validate_operation(
    route_path: str,
    method: str,
    op_id: str,
    is_public: bool,
    pub_reason: str,
    x_authz: Any,
    policy_pairs: set[tuple[str, str]],
) -> None:
    if not op_id:
        errors.append(f"api/openapi/hugo.v1.yaml: {method.upper()} {route_path} missing operationId")
        return
    if is_public:
        if not pub_reason:
            errors.append(
                f"operation {op_id} ({method.upper()} {route_path}): security: [] requires non-empty x-public-reason"
            )
        if x_authz is not None:
            errors.append(
                f"operation {op_id} ({method.upper()} {route_path}): public operation must not declare x-authz"
            )
        spec_ops_public[op_id] = (method.upper(), str(route_path))
    else:
        if not isinstance(x_authz, dict) or not x_authz.get("obj") or not x_authz.get("act"):
            errors.append(
                f"operation {op_id} ({method.upper()} {route_path}): missing x-authz {{obj, act}} (or security: [] + x-public-reason)"
            )
        else:
            obj = str(x_authz["obj"]).strip()
            act = str(x_authz["act"]).strip()
            if policy_pairs and (obj, act) not in policy_pairs:
                errors.append(
                    f"operation {op_id} ({method.upper()} {route_path}): x-authz ({obj}, {act}) missing from config/casbin/policy.csv"
                )
            spec_ops_protected[op_id] = (method.upper(), str(route_path), obj, act)


if os.path.isfile(spec_path):
    policy_pairs = load_policy_pairs(policy_path)

    if yaml is not None:
        spec_doc = parsed_docs.get(os.path.realpath(spec_path))
        if not isinstance(spec_doc, dict):
            errors.append("api/openapi/hugo.v1.yaml: root document must be a YAML mapping")
        else:
            for req_key in ("openapi", "info", "paths"):
                if req_key not in spec_doc:
                    errors.append(f"api/openapi/hugo.v1.yaml: missing required top-level key {req_key!r}")
            paths_map = spec_doc.get("paths") or {}
            if isinstance(paths_map, dict):
                for route_path, path_item in paths_map.items():
                    if not isinstance(path_item, dict):
                        continue
                    resolved_item = path_item
                    if "$ref" in path_item and isinstance(path_item["$ref"], str):
                        file_part, _, frag = path_item["$ref"].partition("#")
                        ref_file = os.path.realpath(os.path.join(os.path.dirname(spec_path), file_part))
                        ref_doc = parsed_docs.get(ref_file)
                        if isinstance(ref_doc, dict):
                            ok, target_val = resolve_pointer(ref_doc, frag)
                            if ok and isinstance(target_val, dict):
                                resolved_item = target_val
                    for method in HTTP_METHODS:
                        op = resolved_item.get(method)
                        if not isinstance(op, dict):
                            continue
                        sec = op.get("security")
                        validate_operation(
                            str(route_path),
                            method,
                            str(op.get("operationId") or "").strip(),
                            isinstance(sec, list) and len(sec) == 0,
                            str(op.get("x-public-reason") or "").strip(),
                            op.get("x-authz"),
                            policy_pairs,
                        )
    else:
        for route_path, method, op in extract_all_ops_stdlib(spec_path):
            validate_operation(
                route_path,
                method,
                str(op.get("operationId") or "").strip(),
                bool(op.get("is_public", False)),
                str(op.get("x_public_reason") or "").strip(),
                op.get("x_authz"),
                policy_pairs,
            )

    # Fast drift check against api/gen/authz.gen.go (runs BOTH with PyYAML and pure stdlib!).
    if os.path.isfile(authz_gen_path):
        gen_text = open(authz_gen_path, "r", encoding="utf-8").read()
        prot_block_m = re.search(
            r"var OperationAuthzTable = map\[string\]OperationAuthz\{(.*?)\n\}",
            gen_text,
            re.DOTALL,
        )
        pub_block_m = re.search(
            r"var PublicOperationAuthzTable = map\[string\]PublicOperationAuthz\{(.*?)\n\}",
            gen_text,
            re.DOTALL,
        )
        prot_entry_re = re.compile(
            r'"([^"]+)":\s*\{\s*'
            r'OperationID:\s*"([^"]+)",\s*'
            r'Method:\s*"([^"]+)",\s*'
            r'Path:\s*"([^"]+)",\s*'
            r'Obj:\s*"([^"]+)",\s*'
            r'Act:\s*"([^"]+)",\s*\}',
            re.DOTALL,
        )
        pub_entry_re = re.compile(
            r'"([^"]+)":\s*\{\s*'
            r'OperationID:\s*"([^"]+)",\s*'
            r'Method:\s*"([^"]+)",\s*'
            r'Path:\s*"([^"]+)",\s*'
            r'Reason:\s*',
            re.DOTALL,
        )
        gen_protected: dict[str, tuple[str, str, str, str]] = {}
        gen_public: dict[str, tuple[str, str]] = {}
        if prot_block_m:
            for m in prot_entry_re.finditer(prot_block_m.group(1)):
                gen_protected[m.group(1)] = (m.group(3), m.group(4), m.group(5), m.group(6))
        if pub_block_m:
            for m in pub_entry_re.finditer(pub_block_m.group(1)):
                gen_public[m.group(1)] = (m.group(3), m.group(4))

        if gen_protected != spec_ops_protected:
            missing = sorted(set(spec_ops_protected) - set(gen_protected))
            extra = sorted(set(gen_protected) - set(spec_ops_protected))
            changed = sorted(
                k for k in (set(spec_ops_protected) & set(gen_protected))
                if spec_ops_protected[k] != gen_protected[k]
            )
            errors.append(
                f"api/gen/authz.gen.go protected operations drifted from api/openapi/hugo.v1.yaml "
                f"(missing={missing[:5]}, extra={extra[:5]}, changed={changed[:5]}); run 'make gen'"
            )
        if gen_public != spec_ops_public:
            missing = sorted(set(spec_ops_public) - set(gen_public))
            extra = sorted(set(gen_public) - set(spec_ops_public))
            changed = sorted(
                k for k in (set(spec_ops_public) & set(gen_public))
                if spec_ops_public[k] != gen_public[k]
            )
            errors.append(
                f"api/gen/authz.gen.go public operations drifted from api/openapi/hugo.v1.yaml "
                f"(missing={missing[:5]}, extra={extra[:5]}, changed={changed[:5]}); run 'make gen'"
            )

if errors:
    sys.stderr.write(f"[pre-cloud:openapi] FAILED ({len(errors)} issue(s)):\n")
    for err in errors[:30]:
        sys.stderr.write(f"  - {err}\n")
    if len(errors) > 30:
        sys.stderr.write(f"  ... and {len(errors) - 30} more\n")
    sys.exit(1)

parser_mode = "pyyaml" if yaml is not None else "stdlib"
print(
    f"[pre-cloud:openapi] OK (parser={parser_mode}, yaml={len(yaml_files)}, "
    f"protected_ops={len(spec_ops_protected)}, public_ops={len(spec_ops_public)})"
)
PYEOF

printf '[pre-cloud:openapi] shell syntax OK (%d script(s))\n' "$sh_count"

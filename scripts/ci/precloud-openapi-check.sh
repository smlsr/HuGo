#!/usr/bin/env bash
# Fast pre-cloud OpenAPI/AsyncAPI lint & drift check for `jobs.plan` on `ubuntu-slim` (CR-040).
# Runs in <1s with zero Go/Node/Flutter installs BEFORE `cloud-build` launches E2_HIGHCPU_32:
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

try:
    import yaml  # type: ignore
    YAML_LOADER = getattr(yaml, "CSafeLoader", yaml.SafeLoader)
except ModuleNotFoundError:
    yaml = None  # type: ignore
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


PAYLOAD_DATA_KEYS = {"example", "examples", "default"}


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


if yaml is not None:
    for real_path, doc in parsed_docs.items():
        if doc is not None:
            check_refs(doc, real_path)
else:
    # Regex fallback for external $ref file existence when PyYAML is absent.
    ref_re = re.compile(r"""\$ref\s*:\s*['"]?([^'"#\s]+)(?:#[^'"\s]*)?['"]?""")
    for path in yaml_files:
        raw = open(path, "r", encoding="utf-8").read()
        for m in ref_re.finditer(raw):
            file_part = m.group(1)
            if file_part.startswith(("http://", "https://", "/")):
                continue
            target_path = os.path.realpath(os.path.join(os.path.dirname(path), file_part))
            if not os.path.isfile(target_path):
                errors.append(f"{os.path.relpath(path, repo_root)}: broken $ref target {file_part!r}")

spec_path = os.path.join(repo_root, "api/openapi/hugo.v1.yaml")
policy_path = os.path.join(repo_root, "config/casbin/policy.csv")
authz_gen_path = os.path.join(repo_root, "api/gen/authz.gen.go")

spec_ops_protected: dict[str, tuple[str, str, str, str]] = {}
spec_ops_public: dict[str, tuple[str, str]] = {}

if os.path.isfile(spec_path):
    if yaml is not None:
        spec_doc = parsed_docs.get(os.path.realpath(spec_path))
        if not isinstance(spec_doc, dict):
            errors.append("api/openapi/hugo.v1.yaml: root document must be a YAML mapping")
        else:
            for req_key in ("openapi", "info", "paths"):
                if req_key not in spec_doc:
                    errors.append(f"api/openapi/hugo.v1.yaml: missing required top-level key {req_key!r}")

            policy_pairs: set[tuple[str, str]] = set()
            if os.path.isfile(policy_path):
                with open(policy_path, "r", encoding="utf-8") as pfh:
                    for row in csv.reader(pfh):
                        if not row:
                            continue
                        first = row[0].strip()
                        if not first or first.startswith("#"):
                            continue
                        if first == "p" and len(row) >= 5:
                            policy_pairs.add((row[3].strip(), row[4].strip()))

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
                        op_id = str(op.get("operationId") or "").strip()
                        if not op_id:
                            errors.append(f"api/openapi/hugo.v1.yaml: {method.upper()} {route_path} missing operationId")
                            continue
                        sec = op.get("security")
                        is_public = isinstance(sec, list) and len(sec) == 0
                        x_authz = op.get("x-authz")
                        pub_reason = str(op.get("x-public-reason") or "").strip()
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

            # Fast drift check against api/gen/authz.gen.go (catches forgotten `make gen`).
            if os.path.isfile(authz_gen_path) and (spec_ops_protected or spec_ops_public):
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
    else:
        raw_spec = open(spec_path, "r", encoding="utf-8").read()
        for req_key in ("openapi:", "info:", "paths:"):
            if not re.search(rf"^{re.escape(req_key)}", raw_spec, re.MULTILINE):
                errors.append(f"api/openapi/hugo.v1.yaml: missing required top-level key {req_key[:-1]!r}")

if errors:
    sys.stderr.write(f"[pre-cloud:openapi] FAILED ({len(errors)} issue(s)):\n")
    for err in errors[:30]:
        sys.stderr.write(f"  - {err}\n")
    if len(errors) > 30:
        sys.stderr.write(f"  ... and {len(errors) - 30} more\n")
    sys.exit(1)

print(
    f"[pre-cloud:openapi] OK (yaml={len(yaml_files)}, protected_ops={len(spec_ops_protected)}, public_ops={len(spec_ops_public)})"
)
PYEOF

printf '[pre-cloud:openapi] shell syntax OK (%d script(s))\n' "$sh_count"

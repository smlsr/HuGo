#!/usr/bin/env python3
"""Zero-dependency validator for ready.json against scripts/ready/schema.json.

Evaluates the JSON Schema keywords schema.json uses (type, const, enum, required, properties,
additionalProperties, pattern, minLength, format date-time, minItems, items, contains, not,
allOf, if/then/else), then the rules a schema cannot state: unique check IDs, top-level ok
parity, and no unredacted secret in any check string or top-level string. Error text never echoes a secret.
"""

from __future__ import annotations

import json
import re
import sys
from datetime import datetime
from pathlib import Path

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
from redact import find_leak, scrub  # noqa: E402

_PY_TYPES: dict[str, type | tuple[type, ...]] = {
    "object": dict,
    "array": list,
    "string": str,
    "boolean": bool,
    "integer": int,
    "number": (int, float),
    "null": type(None),
}


def _type_ok(val: object, name: str) -> bool:
    if isinstance(val, bool) and name in ("integer", "number"):
        return False
    return isinstance(val, _PY_TYPES.get(name, object))


def _same(a: object, b: object) -> bool:
    return type(a) is type(b) and a == b


def _show(val: object) -> str:
    return repr(scrub(val)) if isinstance(val, str) else scrub(repr(val))


def _check(val: object, spec: dict, path: str, errors: list[str]) -> None:
    t = spec.get("type")
    if isinstance(t, str) and not _type_ok(val, t):
        errors.append(f"{path}: expected {t}, got {type(val).__name__}")
        return
    if "const" in spec and not _same(val, spec["const"]):
        errors.append(f"{path}: value {_show(val)} must be {spec['const']!r}")
    if "enum" in spec and not any(_same(val, e) for e in spec["enum"]):
        errors.append(f"{path}: value {_show(val)} is not one of {spec['enum']!r}")

    if isinstance(val, str):
        min_len = spec.get("minLength")
        if min_len is not None and len(val) < int(min_len):
            errors.append(f"{path}: string length {len(val)} < minLength {min_len}")
        pattern = spec.get("pattern")
        # fullmatch: `$` in re.match/re.search also matches before a trailing "\n".
        if pattern and not re.fullmatch(pattern, val):
            errors.append(f"{path}: value {_show(val)} does not match pattern {pattern!r}")
        if spec.get("format") == "date-time":
            try:
                datetime.fromisoformat(val[:-1] + "+00:00" if val.endswith(("Z", "z")) else val)
            except ValueError:
                errors.append(f"{path}: value {_show(val)} is not a valid RFC 3339 date-time")

    if isinstance(val, dict):
        props = spec.get("properties") or {}
        for key in spec.get("required") or []:
            if key not in val:
                errors.append(f"{path}: missing required property {key!r}")
        if spec.get("additionalProperties") is False:
            for key in val:
                if key not in props:
                    errors.append(f"{path}: unexpected additional property {scrub(str(key))!r}")
        for key, sub in props.items():
            if key in val:
                _check(val[key], sub, f"{path}.{key}" if path != "$" else f"$.{key}", errors)

    if isinstance(val, list):
        min_items = spec.get("minItems")
        if min_items is not None and len(val) < int(min_items):
            errors.append(f"{path}: length {len(val)} < minItems {min_items}")
        if isinstance(spec.get("items"), dict):
            for idx, item in enumerate(val):
                _check(item, spec["items"], f"{path}[{idx}]", errors)
        if "contains" in spec and not any(_matches(item, spec["contains"]) for item in val):
            errors.append(f"{path}: no item matches the required 'contains' schema")

    for sub in spec.get("allOf") or []:
        _check(val, sub, path, errors)
    if "not" in spec and _matches(val, spec["not"]):
        errors.append(f"{path}: matches a schema it must not match")
    if "if" in spec:
        branch = spec.get("then") if _matches(val, spec["if"]) else spec.get("else")
        if isinstance(branch, dict):
            sub_errors: list[str] = []
            _check(val, branch, path, sub_errors)
            if sub_errors and branch.get("$comment"):
                errors.append(f"{path}: {branch['$comment']}")
            errors.extend(sub_errors)


def _matches(val: object, spec: dict) -> bool:
    errs: list[str] = []
    _check(val, spec, "$", errs)
    return not errs


def validate_ready_doc(doc: object, schema: dict) -> list[str]:
    errors: list[str] = []
    _check(doc, schema, "$", errors)
    if not isinstance(doc, dict):
        return errors
    for key, val in doc.items():
        if isinstance(val, str) and find_leak(val):
            errors.append(f"$.{scrub(str(key))}: appears to contain unredacted secret/credential")

    checks = doc.get("checks")
    if not isinstance(checks, list):
        return errors
    seen_ids: set[str] = set()
    all_ok = True
    for idx, item in enumerate(checks):
        prefix = f"$.checks[{idx}]"
        if not isinstance(item, dict):
            all_ok = False
            continue
        cid = item.get("id")
        if isinstance(cid, str):
            if cid in seen_ids:
                errors.append(f"{prefix}.id: duplicate check id {scrub(cid)!r}")
            seen_ids.add(cid)
        if item.get("ok") is not True:
            all_ok = False
        for field in ("id", "status", "detail", "fix"):
            val = item.get(field)
            if isinstance(val, str) and find_leak(val):
                errors.append(f"{prefix}.{field}: appears to contain unredacted secret/credential")

    if isinstance(doc.get("ok"), bool) and checks:
        if doc["ok"] != all_ok:
            errors.append(f"$.ok: top-level ok={doc['ok']} disagrees with checks all_ok={all_ok}")

    return errors


def main() -> int:
    if len(sys.argv) < 2 or len(sys.argv) > 3:
        sys.stderr.write("usage: validate.py <ready.json> [schema.json]\n")
        return 2

    ready_path = Path(sys.argv[1])
    schema_path = Path(sys.argv[2]) if len(sys.argv) == 3 else Path(__file__).resolve().parent / "schema.json"

    try:
        schema = json.loads(schema_path.read_text(encoding="utf-8"))
    except Exception as exc:
        sys.stderr.write(f"validate.py: failed to read schema {schema_path}: {exc}\n")
        return 2

    try:
        doc = json.loads(ready_path.read_text(encoding="utf-8"))
    except Exception as exc:
        sys.stderr.write(f"validate.py: failed to parse {ready_path}: {exc}\n")
        return 1

    errors = validate_ready_doc(doc, schema)
    if errors:
        for err in errors:
            sys.stderr.write(f"schema error: {err}\n")
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

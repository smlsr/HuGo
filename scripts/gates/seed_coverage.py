#!/usr/bin/env python3
"""Seed coverage validator for Gate G-SEED (docs/spec/SEED.md, docs/spec/VERIFICATION.md).

Compares every table in docs/spec/SCHEMA.md and db/migrations/*.sql, every
canonical role in docs/spec/AUTH-TENANCY.md and config/casbin/policy.csv,
every screen in docs/spec/SCREENS.md, and every canonical persona in
docs/spec/SEED.md / fixtures/data/idp/users.yaml against seed/manifests/*.yaml
and scripts/gates/gseed/exclusions.yaml.

Fails closed (exit 1) naming any uncovered table, role, screen, or persona
without seed data or a valid documented exclusion.
"""

from __future__ import annotations

import argparse
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import re
import sys
from typing import Any

sys.dont_write_bytecode = True

import yaml


REPO_ROOT = Path(__file__).resolve().parents[2]
DEFAULT_EXCLUSIONS = Path("scripts/gates/gseed/exclusions.yaml")

VALID_EXCLUSION_CATEGORIES = frozenset({
    "ephemeral_runtime",
    "secret_material",
    "action_driven",
    "post_seed_derived",
    "live_probe",
    "planned_manifest",
})

MIN_RATIONALE_LEN = 12
EXPECTED_ACME_BOTS = ("atlas", "ledger", "relay", "scout")
ACME_ACCOUNT_SLUG = "acme"

TABLE_HEADER_RE = re.compile(r"^\|\s*Table\s*\|\s*Scope\s*\|", re.IGNORECASE)
TABLE_ROW_RE = re.compile(r"^\|\s*`([a-z][a-z0-9_]*)`\s*\|")
SQL_CREATE_TABLE_RE = re.compile(
    r"\bCREATE\s+TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?"
    r"(?:(?:\"[^\"]+\"|[a-zA-Z_][a-zA-Z0-9_]*)\.)?"
    r"(?:(?:\"([^\"]+)\")|([a-zA-Z_][a-zA-Z0-9_]*))",
    re.IGNORECASE,
)
SCREEN_HEADING_RE = re.compile(r"^##\s+(S\d+)\s+(.+?)\s*$")
MATRIX_HEADER_RE = re.compile(r"^\|\s*obj\s*\|\s*act\s*\|(.+)\|\s*operations\s*\|$", re.IGNORECASE)
EMAIL_CODE_RE = re.compile(r"`([a-z0-9._%+-]+@[a-z0-9.-]+\.[a-z]{2,})`", re.IGNORECASE)


def load_yaml_file(path: Path) -> Any:
    if not path.is_file():
        raise FileNotFoundError(f"required file not found: {path}")
    text = path.read_text(encoding="utf-8")
    data = yaml.safe_load(text)
    return data


def parse_schema_tables(schema_doc: Path) -> list[str]:
    """Extract every table listed in markdown `| Table | Scope | ... |` sections of SCHEMA.md."""
    if not schema_doc.is_file():
        raise FileNotFoundError(f"SCHEMA.md not found: {schema_doc}")
    tables: list[str] = []
    seen: set[str] = set()
    in_table = False
    for raw_line in schema_doc.read_text(encoding="utf-8").splitlines():
        line = raw_line.strip()
        if TABLE_HEADER_RE.match(line):
            in_table = True
            continue
        if not line.startswith("|"):
            in_table = False
            continue
        if not in_table:
            continue
        m = TABLE_ROW_RE.match(line)
        if m:
            name = m.group(1).strip().lower()
            if name not in seen:
                seen.add(name)
                tables.append(name)
    return sorted(tables)


def _strip_sql_comments(sql: str) -> str:
    # Remove /* ... */ block comments and -- line comments before scanning CREATE TABLE.
    no_block = re.sub(r"/\*.*?\*/", "", sql, flags=re.DOTALL)
    return re.sub(r"--[^\n]*", "", no_block)


def parse_migration_tables(migrations_dir: Path) -> list[str]:
    """Extract every CREATE TABLE name from top-level cloud Postgres migrations (goose Up)."""
    if not migrations_dir.is_dir():
        raise FileNotFoundError(f"migrations directory not found: {migrations_dir}")
    tables: set[str] = set()
    for sql_file in sorted(migrations_dir.glob("*.sql")):
        if not sql_file.is_file():
            continue
        text = sql_file.read_text(encoding="utf-8")
        up_section = re.split(r"(?im)^\s*--\s*\+goose\s+Down\b", text, maxsplit=1)[0]
        cleaned = _strip_sql_comments(up_section)
        for m in SQL_CREATE_TABLE_RE.finditer(cleaned):
            name = (m.group(1) or m.group(2) or "").strip().lower()
            if name:
                tables.add(name)
    return sorted(tables)


def parse_screens(screens_doc: Path) -> dict[str, str]:
    """Extract all `## S<nn> <Title>` screen definitions from docs/spec/SCREENS.md."""
    if not screens_doc.is_file():
        raise FileNotFoundError(f"SCREENS.md not found: {screens_doc}")
    screens: dict[str, str] = {}
    for raw_line in screens_doc.read_text(encoding="utf-8").splitlines():
        m = SCREEN_HEADING_RE.match(raw_line.strip())
        if m:
            sid = m.group(1).upper()
            title = m.group(2).strip()
            screens[sid] = title
    return dict(sorted(screens.items(), key=lambda kv: (int(kv[0][1:]), kv[0])))


def parse_auth_roles(auth_doc: Path, policy_csv: Path) -> tuple[list[str], list[str], int]:
    """Extract canonical roles from AUTH-TENANCY.md role matrices and config/casbin/policy.csv."""
    if not auth_doc.is_file():
        raise FileNotFoundError(f"AUTH-TENANCY.md not found: {auth_doc}")
    doc_roles: set[str] = set()
    for raw_line in auth_doc.read_text(encoding="utf-8").splitlines():
        m = MATRIX_HEADER_RE.match(raw_line.strip())
        if m:
            cols = [c.strip().strip("`").lower() for c in m.group(1).split("|")]
            for col in cols:
                if col and re.fullmatch(r"[a-z][a-z0-9_-]*", col):
                    doc_roles.add(col)

    csv_roles: set[str] = set()
    p_row_count = 0
    if policy_csv.is_file():
        for raw_line in policy_csv.read_text(encoding="utf-8").splitlines():
            line = raw_line.strip()
            if not line or line.startswith("#"):
                continue
            parts = [p.strip() for p in line.split(",")]
            if len(parts) >= 2 and parts[0] == "p":
                p_row_count += 1
                subj = parts[1]
                if subj.startswith("role:"):
                    csv_roles.add(subj[len("role:") :].strip().lower())

    return sorted(doc_roles), sorted(csv_roles), p_row_count


def parse_seed_doc_personas(seed_doc: Path) -> list[str]:
    """Extract canonical active persona emails listed in docs/spec/SEED.md Tenancy table."""
    if not seed_doc.is_file():
        raise FileNotFoundError(f"SEED.md not found: {seed_doc}")
    personas: list[str] = []
    seen: set[str] = set()
    in_section = False
    in_table = False
    for raw_line in seed_doc.read_text(encoding="utf-8").splitlines():
        line = raw_line.strip()
        if line.startswith("## "):
            in_section = line.lower().startswith("## tenancy and personas")
            in_table = False
            continue
        if not in_section:
            continue
        if line.startswith("| Account |"):
            in_table = True
            continue
        if in_table:
            if not line.startswith("|"):
                break
            if re.match(r"^\|\s*-+", line):
                continue
            cols = [c.strip() for c in line.strip("|").split("|")]
            if len(cols) < 3:
                continue
            persona_cell = cols[2]
            # Strip trailing parenthetical/clause reserving future aliases (e.g. CR-014 reserved alias).
            primary_part = re.split(r"\bwith\s+`[^`]+`\s+reserved\b", persona_cell, maxsplit=1, flags=re.I)[0]
            for m in EMAIL_CODE_RE.finditer(primary_part):
                email = m.group(1).lower()
                if email not in seen:
                    seen.add(email)
                    personas.append(email)
    return personas


def load_seed_manifests(seed_dir: Path) -> dict[str, Any]:
    """Load seed/manifests/000-index.yaml and all referenced manifest files."""
    index_path = seed_dir / "000-index.yaml"
    if not index_path.is_file():
        raise FileNotFoundError(f"seed manifest index not found: {index_path}")
    index_doc = load_yaml_file(index_path)
    if not isinstance(index_doc, dict) or not isinstance(index_doc.get("manifests"), list):
        raise ValueError(f"{index_path}: expected mapping with 'manifests' list")

    indexed_files: list[str] = []
    for entry in index_doc["manifests"]:
        if isinstance(entry, str):
            indexed_files.append(entry.strip())
        elif isinstance(entry, dict) and isinstance(entry.get("file"), str):
            indexed_files.append(entry["file"].strip())
        else:
            raise ValueError(f"{index_path}: unsupported manifest entry {entry!r}")

    errors: list[str] = []
    seen_indexed: set[str] = set()
    for rel in indexed_files:
        if rel in seen_indexed:
            errors.append(f"duplicate manifest entry in 000-index.yaml: {rel}")
        seen_indexed.add(rel)

    table_counts: dict[str, int] = {}
    table_records: dict[str, list[dict[str, Any]]] = {}
    table_sources: dict[str, list[str]] = {}
    loaded_files: list[str] = []

    for rel in indexed_files:
        if "/" in rel or "\\" in rel or ".." in rel:
            errors.append(f"invalid manifest filename in 000-index.yaml: {rel!r}")
            continue
        mpath = seed_dir / rel
        if not mpath.is_file():
            errors.append(f"indexed manifest file missing: {rel}")
            continue
        doc = load_yaml_file(mpath)
        if not isinstance(doc, dict):
            errors.append(f"manifest {rel} did not parse to a YAML mapping")
            continue
        loaded_files.append(rel)

        sections: list[dict[str, Any]] = []
        if isinstance(doc.get("sections"), list):
            for sec in doc["sections"]:
                if isinstance(sec, dict):
                    sections.append(sec)
        elif isinstance(doc.get("entity"), str):
            sections.append(doc)
        else:
            errors.append(f"manifest {rel} declares neither 'entity' nor 'sections'")
            continue

        for sec in sections:
            entity = str(sec.get("entity") or "").strip().lower()
            records = sec.get("records")
            if not entity:
                errors.append(f"manifest {rel} contains a section with empty entity")
                continue
            if not isinstance(records, list):
                errors.append(f"manifest {rel} entity {entity!r} has non-list records")
                continue
            table_counts[entity] = table_counts.get(entity, 0) + len(records)
            table_records.setdefault(entity, []).extend(
                r for r in records if isinstance(r, dict)
            )
            sources = table_sources.setdefault(entity, [])
            if rel not in sources:
                sources.append(rel)

    # Check for unlisted orphan YAML files in seed/manifests/
    indexed_set = set(indexed_files)
    orphan_files = sorted(
        p.name
        for p in seed_dir.glob("*.yaml")
        if p.is_file() and p.name != "000-index.yaml" and p.name not in indexed_set
    )
    for orphan in orphan_files:
        errors.append(f"unlisted orphan seed manifest not in 000-index.yaml: {orphan}")

    return {
        "indexed_files": indexed_files,
        "loaded_files": loaded_files,
        "orphan_files": orphan_files,
        "table_counts": table_counts,
        "table_records": table_records,
        "table_sources": table_sources,
        "errors": errors,
    }


def load_idp_users(idp_users_path: Path) -> dict[str, dict[str, Any]]:
    """Load fixtures/data/idp/users.yaml keyed by lowercase email."""
    if not idp_users_path.is_file():
        raise FileNotFoundError(f"fake IdP users fixture not found: {idp_users_path}")
    doc = load_yaml_file(idp_users_path)
    if not isinstance(doc, dict) or not isinstance(doc.get("users"), list):
        raise ValueError(f"{idp_users_path}: expected mapping with 'users' list")
    by_email: dict[str, dict[str, Any]] = {}
    for user in doc["users"]:
        if isinstance(user, dict) and isinstance(user.get("email"), str):
            by_email[user["email"].strip().lower()] = user
    return by_email


def extract_seeded_personas(manifest_data: dict[str, Any]) -> list[dict[str, Any]]:
    """Build canonical active seeded persona descriptors from 020/030/040 manifests."""
    records = manifest_data["table_records"]
    accounts_by_id = {
        str(a.get("id", "")): a for a in records.get("accounts", []) if a.get("id")
    }
    memberships_by_user: dict[str, list[str]] = {}
    for m in records.get("memberships", []):
        uid = str(m.get("user_id") or "")
        aid = str(m.get("account_id") or "")
        if uid and aid:
            memberships_by_user.setdefault(uid, []).append(aid)

    grants_by_user: dict[str, list[dict[str, Any]]] = {}
    for g in records.get("grants", []):
        uid = str(g.get("user_id") or "")
        if uid:
            grants_by_user.setdefault(uid, []).append(g)

    personas: list[dict[str, Any]] = []
    for u in records.get("users", []):
        if str(u.get("status", "")).lower() != "active":
            continue
        uid = str(u.get("id") or "")
        email = str(u.get("email") or "").strip().lower()
        idp = str(u.get("idp") or "").strip()
        idp_subject = str(u.get("idp_subject") or "").strip()
        acct_ids = memberships_by_user.get(uid, [])
        acct_id = acct_ids[0] if acct_ids else ""
        acct_slug = str(accounts_by_id.get(acct_id, {}).get("slug") or "")
        user_grants = grants_by_user.get(uid, [])
        roles = sorted({str(g.get("role") or "").strip().lower() for g in user_grants if g.get("role")})
        personas.append({
            "user_id": uid,
            "email": email,
            "display_name": str(u.get("display_name") or ""),
            "idp": idp,
            "idp_subject": idp_subject,
            "account_id": acct_id,
            "account_slug": acct_slug,
            "membership_count": len(acct_ids),
            "roles": roles,
            "role": roles[0] if roles else "",
        })
    return personas


def _validate_exclusion_entry(
    kind: str,
    name: str,
    entry: Any,
    errors: list[str],
) -> bool:
    if not isinstance(entry, dict):
        errors.append(f"invalid {kind} exclusion for {name!r}: must be a mapping")
        return False
    cat = str(entry.get("category") or "").strip()
    rationale = str(entry.get("rationale") or "").strip()
    ok = True
    if cat not in VALID_EXCLUSION_CATEGORIES:
        errors.append(
            f"invalid {kind} exclusion category for {name!r}: {cat!r} "
            f"(allowed: {sorted(VALID_EXCLUSION_CATEGORIES)})"
        )
        ok = False
    if len(rationale) < MIN_RATIONALE_LEN:
        errors.append(
            f"invalid {kind} exclusion rationale for {name!r}: must be at least {MIN_RATIONALE_LEN} characters"
        )
        ok = False
    if cat == "planned_manifest":
        if not str(entry.get("manifest") or "").strip():
            errors.append(f"planned_manifest {kind} exclusion for {name!r} missing 'manifest'")
            ok = False
        if not str(entry.get("owner") or "").strip():
            errors.append(f"planned_manifest {kind} exclusion for {name!r} missing 'owner'")
            ok = False
    return ok


def evaluate_coverage(
    repo_root: Path,
    *,
    schema_doc: Path | None = None,
    migrations_dir: Path | None = None,
    screens_doc: Path | None = None,
    auth_doc: Path | None = None,
    policy_csv: Path | None = None,
    seed_dir: Path | None = None,
    idp_users_path: Path | None = None,
    seed_doc: Path | None = None,
    exclusions_path: Path | None = None,
    extra_tables: list[str] | None = None,
) -> dict[str, Any]:
    schema_doc = schema_doc or (repo_root / "docs/spec/SCHEMA.md")
    migrations_dir = migrations_dir or (repo_root / "db/migrations")
    screens_doc = screens_doc or (repo_root / "docs/spec/SCREENS.md")
    auth_doc = auth_doc or (repo_root / "docs/spec/AUTH-TENANCY.md")
    policy_csv = policy_csv or (repo_root / "config/casbin/policy.csv")
    seed_dir = seed_dir or (repo_root / "seed/manifests")
    idp_users_path = idp_users_path or (repo_root / "fixtures/data/idp/users.yaml")
    seed_doc = seed_doc or (repo_root / "docs/spec/SEED.md")
    exclusions_path = exclusions_path or (repo_root / DEFAULT_EXCLUSIONS)

    errors: list[str] = []

    schema_tables = parse_schema_tables(schema_doc)
    migration_tables = parse_migration_tables(migrations_dir)
    all_tables_set = set(schema_tables) | set(migration_tables)
    for t in extra_tables or []:
        t_clean = t.strip().lower()
        if t_clean:
            all_tables_set.add(t_clean)
    all_tables = sorted(all_tables_set)

    schema_only_tables = sorted(set(schema_tables) - set(migration_tables))
    migration_only_tables = sorted(set(migration_tables) - set(schema_tables))

    screens = parse_screens(screens_doc)
    doc_roles, csv_roles, policy_p_rows = parse_auth_roles(auth_doc, policy_csv)
    all_roles = sorted(set(doc_roles) | set(csv_roles))

    manifest_data = load_seed_manifests(seed_dir)
    errors.extend(manifest_data["errors"])

    exclusions_doc = load_yaml_file(exclusions_path)
    if not isinstance(exclusions_doc, dict):
        raise ValueError(f"{exclusions_path}: must parse to a YAML mapping")

    post_seed_derived = exclusions_doc.get("post_seed_derived") or {}
    table_exclusions = exclusions_doc.get("table_exclusions") or {}
    role_exclusions = exclusions_doc.get("role_exclusions") or {}
    screen_tables = exclusions_doc.get("screen_tables") or {}
    screen_exclusions = exclusions_doc.get("screen_exclusions") or {}

    if not all(
        isinstance(x, dict)
        for x in (post_seed_derived, table_exclusions, role_exclusions, screen_tables, screen_exclusions)
    ):
        raise ValueError(f"{exclusions_path}: exclusion sections must be mappings")

    table_counts: dict[str, int] = manifest_data["table_counts"]
    table_records: dict[str, list[dict[str, Any]]] = manifest_data["table_records"]

    # Validate exclusion definitions themselves (fail closed on malformed entries).
    valid_derived: set[str] = set()
    valid_table_excl: set[str] = set()
    valid_role_excl: set[str] = set()
    valid_screen_excl: set[str] = set()

    for tname, entry in sorted(post_seed_derived.items()):
        if _validate_exclusion_entry("post_seed_derived", tname, entry, errors):
            valid_derived.add(tname)
    for tname, entry in sorted(table_exclusions.items()):
        if _validate_exclusion_entry("table", tname, entry, errors):
            valid_table_excl.add(tname)
    for rname, entry in sorted(role_exclusions.items()):
        if _validate_exclusion_entry("role", rname, entry, errors):
            valid_role_excl.add(rname)
    for sid, entry in sorted(screen_exclusions.items()):
        if _validate_exclusion_entry("screen", sid, entry, errors):
            valid_screen_excl.add(sid)

    # 1. Table coverage
    seeded_tables: list[str] = []
    derived_tables: list[str] = []
    excluded_tables: list[dict[str, Any]] = []
    uncovered_tables: list[str] = []
    fulfilled_planned_tables: list[str] = []

    for tbl in all_tables:
        if table_counts.get(tbl, 0) > 0:
            seeded_tables.append(tbl)
            if tbl in valid_table_excl and table_exclusions[tbl].get("category") == "planned_manifest":
                fulfilled_planned_tables.append(tbl)
            continue

        if tbl in valid_derived:
            entry = post_seed_derived[tbl]
            req_tables = entry.get("requires_seeded_tables") or []
            req_policy = bool(entry.get("requires_policy_csv"))
            missing_deps = [rt for rt in req_tables if table_counts.get(rt, 0) == 0]
            if missing_deps:
                uncovered_tables.append(tbl)
                errors.append(
                    f"post_seed_derived table {tbl!r} missing required seeded dependency tables: {missing_deps}"
                )
            elif req_policy and policy_p_rows == 0:
                uncovered_tables.append(tbl)
                errors.append(f"post_seed_derived table {tbl!r} requires non-empty policy.csv `p` rows")
            else:
                derived_tables.append(tbl)
            continue

        if tbl in valid_table_excl:
            entry = table_exclusions[tbl]
            excluded_tables.append({
                "table": tbl,
                "category": entry["category"],
                "owner": entry.get("owner", ""),
                "manifest": entry.get("manifest", ""),
            })
            continue

        uncovered_tables.append(tbl)

    # 2. Role coverage
    seeded_roles = sorted({
        str(g.get("role") or "").strip().lower()
        for g in table_records.get("grants", [])
        if g.get("role")
    })
    seeded_roles_set = set(seeded_roles)
    excluded_roles: list[dict[str, Any]] = []
    uncovered_roles: list[str] = []

    for role in all_roles:
        if role in seeded_roles_set:
            continue
        if role in valid_role_excl:
            entry = role_exclusions[role]
            excluded_roles.append({"role": role, "category": entry["category"]})
            continue
        uncovered_roles.append(role)

    # 3. Screen coverage
    covered_screens: list[dict[str, Any]] = []
    excluded_screens: list[dict[str, Any]] = []
    uncovered_screens: list[dict[str, Any]] = []

    for sid, title in screens.items():
        if sid in screen_tables:
            backing = screen_tables[sid]
            if not isinstance(backing, list) or not backing:
                uncovered_screens.append({
                    "screen": sid,
                    "title": title,
                    "reason": "screen_tables entry is empty",
                })
                continue
            unknown_backing = [t for t in backing if t not in all_tables_set]
            missing_backing = [t for t in backing if table_counts.get(t, 0) == 0]
            if unknown_backing:
                uncovered_screens.append({
                    "screen": sid,
                    "title": title,
                    "reason": f"backing tables not found in schema/migrations: {', '.join(unknown_backing)}",
                    "missing_tables": unknown_backing,
                })
            elif missing_backing:
                uncovered_screens.append({
                    "screen": sid,
                    "title": title,
                    "reason": f"backing tables have no seeded rows: {', '.join(missing_backing)}",
                    "missing_tables": missing_backing,
                })
            else:
                covered_screens.append({"screen": sid, "title": title, "tables": backing})
            continue

        if sid in valid_screen_excl:
            entry = screen_exclusions[sid]
            excluded_screens.append({
                "screen": sid,
                "title": title,
                "category": entry["category"],
                "owner": entry.get("owner", ""),
                "manifest": entry.get("manifest", ""),
            })
            continue

        uncovered_screens.append({
            "screen": sid,
            "title": title,
            "reason": "screen has neither seeded backing tables nor a documented exclusion",
        })

    # 4. Persona & Acme 4-bot coverage
    seeded_personas = extract_seeded_personas(manifest_data)
    seeded_personas_by_email = {p["email"]: p for p in seeded_personas}
    seed_doc_personas = parse_seed_doc_personas(seed_doc)
    idp_users = load_idp_users(idp_users_path)

    uncovered_personas: list[dict[str, Any]] = []
    seed_doc_set = set(seed_doc_personas)
    all_persona_emails = sorted(seed_doc_set | set(seeded_personas_by_email))
    for email in all_persona_emails:
        if email not in seed_doc_set:
            uncovered_personas.append({"persona": email, "reason": "active user in 030-users.yaml is not documented in docs/spec/SEED.md"})
            continue
        p = seeded_personas_by_email.get(email)
        if not p:
            uncovered_personas.append({"persona": email, "reason": "missing from 030-users.yaml active users"})
            continue
        if p["membership_count"] < 1:
            uncovered_personas.append({"persona": email, "reason": "missing membership row in 030-users.yaml"})
            continue
        if not p["roles"]:
            uncovered_personas.append({"persona": email, "reason": "missing grant row in 040-grants.yaml"})
            continue
        idp_u = idp_users.get(email)
        if not idp_u:
            uncovered_personas.append({"persona": email, "reason": "missing from fixtures/data/idp/users.yaml"})
            continue
        if idp_u.get("email_verified") is not True:
            uncovered_personas.append({"persona": email, "reason": "email_verified is not true in fake IdP fixture"})
            continue
        if not p["idp_subject"]:
            uncovered_personas.append({"persona": email, "reason": "missing idp_subject in 030-users.yaml"})
            continue
        if p["idp"] != "fake":
            uncovered_personas.append({"persona": email, "reason": f"unexpected idp {p['idp']!r} in 030-users.yaml (expected 'fake')"})
            continue
        if str(idp_u.get("sub") or "") != p["idp_subject"]:
            uncovered_personas.append({
                "persona": email,
                "reason": f"idp_subject mismatch between 030-users.yaml ({p['idp_subject']}) and fake IdP ({idp_u.get('sub')})",
            })

    if len(seed_doc_personas) < 11:
        errors.append(f"expected at least 11 canonical personas in docs/spec/SEED.md, found {len(seed_doc_personas)}")
    if len(seeded_personas) < 11:
        errors.append(f"expected at least 11 active seeded personas in 030-users.yaml, found {len(seeded_personas)}")

    # Verify Acme's 4 seeded bots in 110-bots.yaml
    acme_id = ""
    for a in table_records.get("accounts", []):
        if str(a.get("slug") or "").lower() == ACME_ACCOUNT_SLUG:
            acme_id = str(a.get("id") or "")
            break
    acme_bots = sorted(
        str(b.get("name") or "").strip().lower()
        for b in table_records.get("bots", [])
        if str(b.get("account_id") or "") == acme_id and b.get("deleted_at") is None
    )
    missing_acme_bots = [b for b in EXPECTED_ACME_BOTS if b not in acme_bots]
    if missing_acme_bots:
        errors.append(f"missing expected seeded acme bots in 110-bots.yaml: {missing_acme_bots}")

    # Flag unknown exclusion keys that do not match any real table or screen
    stale_table_exclusions = sorted(
        t for t in set(table_exclusions) | set(post_seed_derived) if t not in all_tables_set
    )
    stale_screen_exclusions = sorted(
        s for s in set(screen_exclusions) | set(screen_tables) if s not in screens
    )
    if stale_table_exclusions:
        errors.append(f"exclusions.yaml references unknown tables not in SCHEMA.md/migrations: {stale_table_exclusions}")
    if stale_screen_exclusions:
        errors.append(f"exclusions.yaml references unknown screens not in SCREENS.md: {stale_screen_exclusions}")

    ok = (
        not errors
        and not uncovered_tables
        and not uncovered_roles
        and not uncovered_screens
        and not uncovered_personas
    )

    return {
        "ok": ok,
        "status": "pass" if ok else "fail",
        "checkedAt": datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "summary": {
            "tables_total": len(all_tables),
            "tables_schema_doc": len(schema_tables),
            "tables_migrations": len(migration_tables),
            "tables_seeded": len(seeded_tables),
            "tables_post_seed_derived": len(derived_tables),
            "tables_excluded": len(excluded_tables),
            "tables_uncovered": len(uncovered_tables),
            "roles_total": len(all_roles),
            "roles_seeded": len(seeded_roles),
            "roles_excluded": len(excluded_roles),
            "roles_uncovered": len(uncovered_roles),
            "screens_total": len(screens),
            "screens_covered": len(covered_screens),
            "screens_excluded": len(excluded_screens),
            "screens_uncovered": len(uncovered_screens),
            "personas_expected": len(seed_doc_personas),
            "personas_seeded": len(seeded_personas),
            "personas_uncovered": len(uncovered_personas),
            "acme_bots_seeded": len(acme_bots),
            "manifests_loaded": len(manifest_data["loaded_files"]),
        },
        "manifests": manifest_data["loaded_files"],
        "table_counts": dict(sorted(table_counts.items())),
        "seeded_tables": seeded_tables,
        "post_seed_derived_tables": derived_tables,
        "excluded_tables": excluded_tables,
        "uncovered_tables": uncovered_tables,
        "schema_only_tables": schema_only_tables,
        "migration_only_tables": migration_only_tables,
        "fulfilled_planned_tables": fulfilled_planned_tables,
        "roles": {
            "spec_roles": doc_roles,
            "policy_csv_roles": csv_roles,
            "seeded_roles": seeded_roles,
            "excluded_roles": excluded_roles,
            "uncovered_roles": uncovered_roles,
        },
        "screens": {
            "covered": covered_screens,
            "excluded": excluded_screens,
            "uncovered": uncovered_screens,
        },
        "personas": {
            "expected_count": len(seed_doc_personas),
            "seeded_count": len(seeded_personas),
            "uncovered": uncovered_personas,
        },
        "acme_bots": {
            "expected": list(EXPECTED_ACME_BOTS),
            "seeded": acme_bots,
            "missing": missing_acme_bots,
        },
        "errors": errors,
    }


def write_json_atomic(path: Path, payload: dict[str, Any]) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    tmp = path.with_name(f".{path.name}.{os.getpid()}.tmp")
    tmp.write_text(json.dumps(payload, indent=2, sort_keys=False) + "\n", encoding="utf-8")
    os.replace(tmp, path)


def format_human_report(report: dict[str, Any]) -> str:
    s = report["summary"]
    lines = [
        f"[seed-coverage] status={report['status']} "
        f"tables={s['tables_seeded']} seeded + {s['tables_post_seed_derived']} derived + "
        f"{s['tables_excluded']} excluded / {s['tables_total']} total "
        f"(uncovered={s['tables_uncovered']})",
        f"[seed-coverage] roles={s['roles_seeded']}/{s['roles_total']} (uncovered={s['roles_uncovered']}) "
        f"screens={s['screens_covered']} covered + {s['screens_excluded']} excluded / {s['screens_total']} total "
        f"(uncovered={s['screens_uncovered']}) "
        f"personas={s['personas_seeded']}/{s['personas_expected']} (uncovered={s['personas_uncovered']}) "
        f"acme_bots={s['acme_bots_seeded']}/4",
    ]
    if report["uncovered_tables"]:
        lines.append("FAIL uncovered tables (no seed manifest and no exclusion): " + ", ".join(report["uncovered_tables"]))
    if report["roles"]["uncovered_roles"]:
        lines.append("FAIL uncovered roles: " + ", ".join(report["roles"]["uncovered_roles"]))
    if report["screens"]["uncovered"]:
        screen_msgs = [f"{sc['screen']} ({sc['reason']})" for sc in report["screens"]["uncovered"]]
        lines.append("FAIL uncovered screens: " + "; ".join(screen_msgs))
    if report["personas"]["uncovered"]:
        # Avoid leaking emails if caller treats stderr as auth-adjacent; persona names here are static spec fixtures.
        persona_msgs = [f"{p['persona']} ({p['reason']})" for p in report["personas"]["uncovered"]]
        lines.append("FAIL uncovered personas: " + "; ".join(persona_msgs))
    for err in report["errors"]:
        lines.append(f"FAIL {err}")
    return "\n".join(lines)


def build_parser() -> argparse.ArgumentParser:
    p = argparse.ArgumentParser(description="Validate HUGO seed coverage across tables, roles, screens, and personas.")
    p.add_argument("--repo-root", type=Path, default=REPO_ROOT, help="Repository root path")
    p.add_argument("--schema-doc", type=Path, default=None, help="Path to docs/spec/SCHEMA.md")
    p.add_argument("--migrations-dir", type=Path, default=None, help="Path to db/migrations")
    p.add_argument("--screens-doc", type=Path, default=None, help="Path to docs/spec/SCREENS.md")
    p.add_argument("--auth-doc", type=Path, default=None, help="Path to docs/spec/AUTH-TENANCY.md")
    p.add_argument("--policy-csv", type=Path, default=None, help="Path to config/casbin/policy.csv")
    p.add_argument("--seed-dir", type=Path, default=None, help="Path to seed/manifests")
    p.add_argument("--idp-users", type=Path, default=None, help="Path to fixtures/data/idp/users.yaml")
    p.add_argument("--seed-doc", type=Path, default=None, help="Path to docs/spec/SEED.md")
    p.add_argument("--exclusions", type=Path, default=None, help="Path to exclusions.yaml")
    p.add_argument(
        "--extra-table",
        action="append",
        default=[],
        help="Additional table name to include in coverage validation (repeatable)",
    )
    p.add_argument("--json", action="store_true", dest="as_json", help="Print JSON report to stdout")
    p.add_argument("--out", type=Path, default=None, help="Write JSON report atomically to this path")
    p.add_argument("--quiet", action="store_true", help="Suppress human summary on stdout when passing")
    return p


def main(argv: list[str] | None = None) -> int:
    args = build_parser().parse_args(argv)
    try:
        report = evaluate_coverage(
            args.repo_root.resolve(),
            schema_doc=args.schema_doc,
            migrations_dir=args.migrations_dir,
            screens_doc=args.screens_doc,
            auth_doc=args.auth_doc,
            policy_csv=args.policy_csv,
            seed_dir=args.seed_dir,
            idp_users_path=args.idp_users,
            seed_doc=args.seed_doc,
            exclusions_path=args.exclusions,
            extra_tables=args.extra_table,
        )
    except Exception as exc:
        err_report = {
            "ok": False,
            "status": "fail",
            "checkedAt": datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
            "errors": [str(exc)],
            "uncovered_tables": [],
            "roles": {"uncovered_roles": []},
            "screens": {"uncovered": []},
            "personas": {"uncovered": []},
        }
        if args.out is not None:
            write_json_atomic(args.out, err_report)
        if args.as_json:
            print(json.dumps(err_report, indent=2))
        else:
            sys.stderr.write(f"[seed-coverage] ERROR: {exc}\n")
        return 1

    if args.out is not None:
        write_json_atomic(args.out, report)

    if args.as_json:
        print(json.dumps(report, indent=2))
    elif not report["ok"]:
        sys.stderr.write(format_human_report(report) + "\n")
    elif not args.quiet:
        print(format_human_report(report))

    return 0 if report["ok"] else 1


if __name__ == "__main__":
    raise SystemExit(main())

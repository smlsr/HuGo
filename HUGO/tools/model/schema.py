"""Schema model: every table. 'T' = tenant-scoped by account_id, 'B' = also exists in the bot SQLite store.
Column syntax: name:type[:flags]  flags: pk, nn (not null), uq, ix, fk=<table>."""

TABLES = {
 # migration file -> {table: (flags, [columns])}
 "0001_core": {
  "accounts": ("", ["id:ulid:pk", "name:text:nn", "slug:text:nn:uq", "plan_id:text:nn", "created_at:ts:nn"]),
  "users": ("", ["id:ulid:pk", "email:text:nn:uq", "display_name:text", "auth_type:text:nn", "idp:text", "idp_subject:text:ix", "status:text:nn", "created_at:ts:nn"]),
  "memberships": ("T", ["id:ulid:pk", "account_id:ulid:nn:fk=accounts", "user_id:ulid:nn:fk=users", "created_at:ts:nn"]),
  "grants": ("T", ["id:ulid:pk", "account_id:ulid:nn:fk=accounts", "user_id:ulid:nn:fk=users", "role:text:nn", "scope_type:text:nn", "scope_id:text:nn", "granted_by:text:nn", "created_at:ts:nn"]),
  "sessions": ("", ["id:ulid:pk", "user_id:ulid:nn:fk=users", "account_id:ulid:nn:fk=accounts", "refresh_hash:text:nn:uq", "expires_at:ts:nn", "revoked_at:ts"]),
  "api_keys": ("T", ["id:ulid:pk", "account_id:ulid:nn:fk=accounts", "name:text:nn", "key_hash:text:nn:uq", "scopes:jsonb:nn", "last_used_at:ts", "revoked_at:ts", "created_at:ts:nn"]),
  "oidc_providers": ("T", ["id:ulid:pk", "account_id:ulid:nn:fk=accounts", "idp:text:nn", "issuer:text:nn", "client_id:text:nn", "secret_ref:text", "redirect_uris:jsonb:nn", "enabled:bool:nn"]),
  "sso_group_mappings": ("T", ["id:ulid:pk", "account_id:ulid:nn:fk=accounts", "idp:text:nn", "idp_group:text:nn", "role:text:nn", "scope_type:text:nn", "scope_id:text:nn"]),
  "sso_states": ("", ["state:text:pk", "pending:bytea:nn", "expires_at:ts:nn:ix"]),
  "casbin_rule": ("", ["id:bigserial:pk", "ptype:text:nn", "v0:text", "v1:text", "v2:text", "v3:text", "v4:text", "v5:text"]),
  "push_tokens": ("T", ["id:ulid:pk", "account_id:ulid:nn:fk=accounts", "user_id:ulid:nn:fk=users", "platform:text:nn", "token:text:nn:uq", "created_at:ts:nn"]),
 },
 "0002_devices_sync": {
  "devices": ("TB", ["id:ulid:pk", "account_id:ulid:nn:fk=accounts", "name:text:nn", "kind:text:nn", "public_key:bytea:nn", "version:text", "last_seen_at:ts", "revoked_at:ts", "created_at:ts:nn"]),
  "device_links": ("", ["device_code:text:pk", "user_code:text:nn:uq", "public_key:bytea:nn", "account_id:ulid", "approved_by:ulid", "expires_at:ts:nn"]),
  "device_events": ("T", ["device_id:ulid:pk:fk=devices", "seq:bigint:pk", "account_id:ulid:nn", "fence:bigint:nn", "type:text:nn:ix", "payload:jsonb:nn", "received_at:ts:nn"]),
  "commands": ("TB", ["device_id:ulid:pk:fk=devices", "cseq:bigint:pk", "account_id:ulid:nn", "type:text:nn", "payload:jsonb:nn", "status:text:nn", "result:jsonb", "created_at:ts:nn"]),
  "bot_leases": ("T", ["bot_id:ulid:pk", "account_id:ulid:nn", "device_id:ulid:nn:fk=devices", "fence:bigint:nn", "expires_at:ts:nn"]),
  "blobs": ("T", ["sha256:text:pk", "account_id:ulid:pk", "size:bigint:nn", "content_type:text", "created_at:ts:nn"]),
 },
 "0003_bots": {
  "bots": ("TB", ["id:ulid:pk", "account_id:ulid:nn:fk=accounts", "name:text:nn", "avatar:text", "instructions:text:nn", "models:jsonb:nn", "computer_id:ulid", "placement:text:nn", "approval_mode:text:nn", "memory_on:bool:nn", "version:bigint:nn", "deleted_at:ts", "created_at:ts:nn"]),
  "bot_grants": ("TB", ["id:ulid:pk", "account_id:ulid:nn", "bot_id:ulid:nn:fk=bots", "kind:text:nn", "ref:text:nn"]),
  "channels": ("TB", ["id:ulid:pk", "account_id:ulid:nn:fk=accounts", "name:text:nn", "instructions:text", "lead_bot_id:ulid", "routing:text:nn", "version:bigint:nn"]),
  "channel_members": ("TB", ["channel_id:ulid:pk:fk=channels", "member_kind:text:pk", "member_id:ulid:pk", "account_id:ulid:nn"]),
  "conversations": ("TB", ["id:ulid:pk", "account_id:ulid:nn", "bot_id:ulid:fk=bots", "channel_id:ulid:fk=channels", "kind:text:nn", "title:text", "parent_id:ulid", "created_at:ts:nn:ix"]),
  "messages": ("TB", ["id:ulid:pk", "account_id:ulid:nn", "conversation_id:ulid:nn:fk=conversations:ix", "role:text:nn", "blocks:jsonb:nn", "run_id:ulid", "created_at:ts:nn"]),
  "runs": ("TB", ["id:ulid:pk", "account_id:ulid:nn", "bot_id:ulid:nn:fk=bots", "conversation_id:ulid:nn", "origin:text:nn", "parent_run:ulid", "status:text:nn:ix", "fence:bigint:nn", "usage:jsonb", "started_at:ts:nn", "ended_at:ts"]),
  "tool_calls": ("TB", ["id:ulid:pk", "account_id:ulid:nn", "run_id:ulid:nn:fk=runs:ix", "tool:text:nn", "kind:text:nn", "args:jsonb:nn", "result_ref:text", "decision:text:nn", "duration_ms:int"]),
  "assignments": ("TB", ["id:ulid:pk", "account_id:ulid:nn", "root_id:ulid:nn:ix", "parent_id:ulid", "depth:int:nn", "origin:text:nn", "requester:jsonb:nn", "assignee:jsonb:nn", "brief:text:nn", "mode:text:nn", "status:text:nn", "result:text", "deadline:ts"]),
  "memory_files": ("TB", ["bot_id:ulid:pk", "path:text:pk", "account_id:ulid:nn", "content:text:nn", "rev:bigint:nn", "updated_at:ts:nn"]),
  "memory_journal": ("TB", ["id:ulid:pk", "account_id:ulid:nn", "bot_id:ulid:nn:ix", "path:text:nn", "before:text", "after:text", "run_id:ulid", "actor:text:nn", "created_at:ts:nn"]),
 },
 "0004_approvals_audit": {
  "approvals": ("TB", ["id:ulid:pk", "account_id:ulid:nn", "run_id:ulid:nn:fk=runs", "tool_call_id:ulid:nn", "kind:text:nn", "summary:text:nn", "detail:jsonb:nn", "status:text:nn:ix", "answer:text", "answered_by:ulid", "answered_at:ts", "created_at:ts:nn"]),
  "policy_rules": ("TB", ["id:ulid:pk", "account_id:ulid:nn", "scope:text:nn", "rule_id:text:nn", "when_cel:text:nn", "then:text:nn", "reason:text", "granted_on_kind_card:bool:nn", "version:bigint:nn"]),
  "audit_events": ("TB", ["id:ulid:pk", "account_id:ulid:nn:ix", "at:ts:nn:ix", "actor:text:nn", "bot_id:ulid", "run_id:ulid", "action:text:nn", "kind:text", "target:text", "rule_id:text", "outcome:text:nn", "hash_prev:text:nn", "hash:text:nn"]),
 },
 "0005_routines": {
  "routines": ("TB", ["id:ulid:pk", "account_id:ulid:nn", "bot_id:ulid:nn:fk=bots:ix", "name:text:nn", "instruction:text:nn", "model:jsonb", "enabled:bool:nn", "remember_items:bool:nn", "retry:text:nn", "version:bigint:nn"]),
  "routine_triggers": ("TB", ["id:ulid:pk", "account_id:ulid:nn", "routine_id:ulid:nn:fk=routines:ix", "kind:text:nn", "spec:jsonb:nn"]),
  "routine_runs": ("TB", ["fire_id:text:pk", "account_id:ulid:nn", "routine_id:ulid:nn:fk=routines:ix", "trigger_id:ulid:nn", "scheduled_at:ts:nn", "status:text:nn", "run_id:ulid", "device_id:ulid", "created_at:ts:nn"]),
  "routine_items": ("TB", ["routine_id:ulid:pk", "item_key:text:pk", "account_id:ulid:nn", "seen_at:ts:nn"]),
  "webhook_endpoints": ("T", ["id:ulid:pk", "account_id:ulid:nn", "routine_id:ulid:nn:fk=routines", "secret_hash:text:nn", "created_at:ts:nn"]),
  "inbound_emails": ("T", ["id:ulid:pk", "account_id:ulid:nn", "bot_id:ulid:nn", "from_addr:text:nn", "subject:text", "blob_sha:text:nn", "received_at:ts:nn"]),
 },
 "0006_mcp_skills_plugins": {
  "mcp_servers": ("TB", ["id:ulid:pk", "account_id:ulid:nn", "name:text:nn", "transport:text:nn", "command:text", "args:jsonb", "url:text", "runs_on:text:nn", "scope:text:nn", "source:text:nn", "enabled:bool:nn", "sampling:bool:nn", "tools:jsonb", "health:text", "version:bigint:nn"]),
  "mcp_gateway_connections": ("T", ["id:ulid:pk", "account_id:ulid:nn", "server_id:ulid:nn:fk=mcp_servers", "token_ciphertext:bytea", "expires_at:ts", "status:text:nn"]),
  "skills": ("TB", ["id:ulid:pk", "account_id:ulid:nn", "bot_id:ulid", "name:text:nn", "description:text:nn", "source:text:nn", "revision:int:nn", "digest:text:nn", "content_ref:text:nn", "enabled:bool:nn"]),
  "skill_revisions": ("TB", ["skill_id:ulid:pk:fk=skills", "revision:int:pk", "account_id:ulid:nn", "digest:text:nn", "content_ref:text:nn", "author:text:nn", "created_at:ts:nn"]),
  "teach_recordings": ("TB", ["id:ulid:pk", "account_id:ulid:nn", "bot_id:ulid:nn", "goal:text:nn", "status:text:nn", "events_ref:text", "skill_id:ulid", "started_at:ts:nn", "stopped_at:ts"]),
  "plugins_installed": ("TB", ["name:text:pk", "account_id:ulid:pk", "version:text:nn", "digest:text:nn", "publisher:text", "signature_ok:bool:nn", "consent:jsonb:nn", "installed_at:ts:nn"]),
  "publishers": ("", ["id:ulid:pk", "account_id:ulid:nn:fk=accounts", "namespace:text:nn:uq", "verified_domain:text", "created_at:ts:nn"]),
  "publisher_keys": ("", ["id:ulid:pk", "publisher_id:ulid:nn:fk=publishers", "public_key:bytea:nn", "revoked_at:ts"]),
  "registry_plugins": ("", ["name:text:pk", "publisher_id:ulid:nn:fk=publishers", "description:text", "keywords:jsonb", "listing:text:nn"]),
  "registry_versions": ("", ["name:text:pk:fk=registry_plugins", "version:text:pk", "digest:text:nn", "signature:bytea:nn", "blob_sha:text:nn", "permissions:jsonb:nn", "price_micros:bigint:nn", "revoked_at:ts", "published_at:ts:nn"]),
 },
 "0007_computers_plans": {
  "computers": ("TB", ["id:ulid:pk", "account_id:ulid:nn", "name:text:nn", "provider:text:nn", "provider_ref:text", "size:text:nn", "region:text", "state:text:nn", "role:text:nn", "always_on:bool:nn", "device_id:ulid", "last_active_at:ts", "created_at:ts:nn"]),
  "sign_in_requests": ("TB", ["id:ulid:pk", "account_id:ulid:nn", "bot_id:ulid:nn", "computer_id:ulid:nn", "site:text:nn", "reason:text", "status:text:nn", "created_at:ts:nn"]),
  "plans": ("", ["id:text:pk", "name:text:nn", "entitlements:jsonb:nn"]),
  "account_entitlement_overrides": ("T", ["account_id:ulid:pk:fk=accounts", "key:text:pk", "value:jsonb:nn", "set_by:text:nn", "reason:text:nn", "set_at:ts:nn"]),
  "key_escrow": ("T", ["id:ulid:pk", "account_id:ulid:nn", "device_id:ulid:nn:fk=devices", "name:text:nn", "ciphertext:bytea:nn"]),
 },
 "0008_billing": {
  "price_list": ("", ["model:text:pk", "input_per_mtok_micros:bigint:nn", "output_per_mtok_micros:bigint:nn", "upstream_model:text:nn", "enabled:bool:nn"]),
  "virtual_keys": ("T", ["account_id:ulid:pk:fk=accounts", "ciphertext:bytea:nn", "bifrost_key_id:text:nn", "created_at:ts:nn"]),
  "credit_balances": ("T", ["account_id:ulid:pk:fk=accounts", "balance_micros:bigint:nn", "reserved_micros:bigint:nn", "updated_at:ts:nn"]),
  "usage_ledger": ("T", ["id:ulid:pk", "account_id:ulid:nn:ix", "at:ts:nn:ix", "kind:text:nn", "model:text", "input_tokens:bigint", "output_tokens:bigint", "seconds:bigint", "cost_micros:bigint:nn", "run_id:ulid", "upstream_id:text"]),
  "invoices": ("T", ["id:ulid:pk", "account_id:ulid:nn", "period_start:ts:nn", "period_end:ts:nn", "total_micros:bigint:nn", "provider_ref:text", "status:text:nn"]),
 },
}

PGTYPE = {"ulid": "char(26)", "text": "text", "ts": "timestamptz", "jsonb": "jsonb", "bool": "boolean", "bigint": "bigint",
          "int": "integer", "bytea": "bytea", "bigserial": "bigserial"}

def all_tables():
    out = {}
    for mig, tabs in TABLES.items():
        for name, (flags, cols) in tabs.items():
            out[name] = dict(migration=mig, flags=flags, cols=[c.split(":") for c in cols])
    return out

def sql(mig):
    lines = [f"-- {mig}.sql  generated by tools/gen_spec.py from tools/model/schema.py; idempotent.", "-- +goose Up"]
    for name, (flags, cols) in TABLES[mig].items():
        defs, pks, idx = [], [], []
        for c in cols:
            p = c.split(":"); n, t, fl = p[0], p[1], p[2:]
            d = f"  {n} {PGTYPE[t]}"
            if "nn" in fl: d += " NOT NULL"
            if "uq" in fl: d += " UNIQUE"
            for f in fl:
                if f.startswith("fk="): d += f" REFERENCES {f[3:]}"
            if "pk" in fl: pks.append(n)
            if "ix" in fl: idx.append(n)
            defs.append(d)
        defs.append(f"  PRIMARY KEY ({', '.join(pks)})")
        lines.append(f"CREATE TABLE IF NOT EXISTS {name} (\n" + ",\n".join(defs) + "\n);")
        for n in idx:
            lines.append(f"CREATE INDEX IF NOT EXISTS idx_{name}_{n} ON {name} ({n});")
        if "T" in flags and any(c.startswith("account_id") for c in cols):
            lines.append(f"CREATE INDEX IF NOT EXISTS idx_{name}_account ON {name} (account_id);")
            lines.append(f"ALTER TABLE {name} ENABLE ROW LEVEL SECURITY;")
    lines.append("-- +goose Down")
    for name in reversed(list(TABLES[mig])):
        lines.append(f"DROP TABLE IF EXISTS {name};")
    return "\n".join(lines) + "\n"

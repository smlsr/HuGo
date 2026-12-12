# SCHEMA

Every table. Generated from `tools/model/schema.py`; migrations are `HUGO/spec/sql/*.sql`, seeded to `db/migrations/`.

Rules: ULID primary keys generated where the row is born; every tenant table carries `account_id` and has row-level security enabled; repositories take the account from context and refuse without it; migrations are expand-only and idempotent; `B` tables also exist in the bot SQLite store (`db/migrations/bot/`, same columns, JSONB as TEXT).

## 0001_core

| Table | Scope | Columns (type, flags) |
| --- | --- | --- |
| `accounts` | global | `id` ulid pk, `name` text nn, `slug` text nn/uq, `plan_id` text nn, `created_at` ts nn |
| `users` | global | `id` ulid pk, `email` text nn/uq, `display_name` text, `auth_type` text nn, `idp` text, `idp_subject` text ix, `status` text nn, `created_at` ts nn |
| `memberships` | tenant | `id` ulid pk, `account_id` ulid nn/fk=accounts, `user_id` ulid nn/fk=users, `created_at` ts nn |
| `grants` | tenant | `id` ulid pk, `account_id` ulid nn/fk=accounts, `user_id` ulid nn/fk=users, `role` text nn, `scope_type` text nn, `scope_id` text nn, `granted_by` text nn, `created_at` ts nn |
| `sessions` | global | `id` ulid pk, `user_id` ulid nn/fk=users, `account_id` ulid nn/fk=accounts, `refresh_hash` text nn/uq, `expires_at` ts nn, `revoked_at` ts |
| `api_keys` | tenant | `id` ulid pk, `account_id` ulid nn/fk=accounts, `name` text nn, `key_hash` text nn/uq, `scopes` jsonb nn, `last_used_at` ts, `revoked_at` ts, `created_at` ts nn |
| `oidc_providers` | tenant | `id` ulid pk, `account_id` ulid nn/fk=accounts, `idp` text nn, `issuer` text nn, `client_id` text nn, `secret_ref` text, `redirect_uris` jsonb nn, `enabled` bool nn |
| `sso_group_mappings` | tenant | `id` ulid pk, `account_id` ulid nn/fk=accounts, `idp` text nn, `idp_group` text nn, `role` text nn, `scope_type` text nn, `scope_id` text nn |
| `sso_states` | global | `state` text pk, `pending` bytea nn, `expires_at` ts nn/ix |
| `casbin_rule` | global | `id` bigserial pk, `ptype` text nn, `v0` text, `v1` text, `v2` text, `v3` text, `v4` text, `v5` text |
| `push_tokens` | tenant | `id` ulid pk, `account_id` ulid nn/fk=accounts, `user_id` ulid nn/fk=users, `platform` text nn, `token` text nn/uq, `created_at` ts nn |

## 0002_devices_sync

| Table | Scope | Columns (type, flags) |
| --- | --- | --- |
| `devices` | tenant + bot | `id` ulid pk, `account_id` ulid nn/fk=accounts, `name` text nn, `kind` text nn, `public_key` bytea nn, `version` text, `last_seen_at` ts, `revoked_at` ts, `created_at` ts nn |
| `device_links` | global | `device_code` text pk, `user_code` text nn/uq, `public_key` bytea nn, `account_id` ulid, `approved_by` ulid, `expires_at` ts nn |
| `device_events` | tenant | `device_id` ulid pk/fk=devices, `seq` bigint pk, `account_id` ulid nn, `fence` bigint nn, `type` text nn/ix, `payload` jsonb nn, `received_at` ts nn |
| `commands` | tenant + bot | `device_id` ulid pk/fk=devices, `cseq` bigint pk, `account_id` ulid nn, `type` text nn, `payload` jsonb nn, `status` text nn, `result` jsonb, `created_at` ts nn |
| `bot_leases` | tenant | `bot_id` ulid pk, `account_id` ulid nn, `device_id` ulid nn/fk=devices, `fence` bigint nn, `expires_at` ts nn |
| `blobs` | tenant | `sha256` text pk, `account_id` ulid pk, `size` bigint nn, `content_type` text, `created_at` ts nn |

## 0003_bots

| Table | Scope | Columns (type, flags) |
| --- | --- | --- |
| `bots` | tenant + bot | `id` ulid pk, `account_id` ulid nn/fk=accounts, `name` text nn, `avatar` text, `instructions` text nn, `models` jsonb nn, `computer_id` ulid, `placement` text nn, `approval_mode` text nn, `memory_on` bool nn, `version` bigint nn, `deleted_at` ts, `created_at` ts nn |
| `bot_grants` | tenant + bot | `id` ulid pk, `account_id` ulid nn, `bot_id` ulid nn/fk=bots, `kind` text nn, `ref` text nn |
| `channels` | tenant + bot | `id` ulid pk, `account_id` ulid nn/fk=accounts, `name` text nn, `instructions` text, `lead_bot_id` ulid, `routing` text nn, `version` bigint nn |
| `channel_members` | tenant + bot | `channel_id` ulid pk/fk=channels, `member_kind` text pk, `member_id` ulid pk, `account_id` ulid nn |
| `conversations` | tenant + bot | `id` ulid pk, `account_id` ulid nn, `bot_id` ulid fk=bots, `channel_id` ulid fk=channels, `kind` text nn, `title` text, `parent_id` ulid, `created_at` ts nn/ix |
| `messages` | tenant + bot | `id` ulid pk, `account_id` ulid nn, `conversation_id` ulid nn/fk=conversations/ix, `role` text nn, `blocks` jsonb nn, `run_id` ulid, `created_at` ts nn |
| `runs` | tenant + bot | `id` ulid pk, `account_id` ulid nn, `bot_id` ulid nn/fk=bots, `conversation_id` ulid nn, `origin` text nn, `parent_run` ulid, `status` text nn/ix, `fence` bigint nn, `usage` jsonb, `started_at` ts nn, `ended_at` ts |
| `tool_calls` | tenant + bot | `id` ulid pk, `account_id` ulid nn, `run_id` ulid nn/fk=runs/ix, `tool` text nn, `kind` text nn, `args` jsonb nn, `result_ref` text, `decision` text nn, `duration_ms` int |
| `assignments` | tenant + bot | `id` ulid pk, `account_id` ulid nn, `root_id` ulid nn/ix, `parent_id` ulid, `depth` int nn, `origin` text nn, `requester` jsonb nn, `assignee` jsonb nn, `brief` text nn, `mode` text nn, `status` text nn, `result` text, `deadline` ts |
| `memory_files` | tenant + bot | `bot_id` ulid pk, `path` text pk, `account_id` ulid nn, `content` text nn, `rev` bigint nn, `updated_at` ts nn |
| `memory_journal` | tenant + bot | `id` ulid pk, `account_id` ulid nn, `bot_id` ulid nn/ix, `path` text nn, `before` text, `after` text, `run_id` ulid, `actor` text nn, `created_at` ts nn |

## 0004_approvals_audit

| Table | Scope | Columns (type, flags) |
| --- | --- | --- |
| `approvals` | tenant + bot | `id` ulid pk, `account_id` ulid nn, `run_id` ulid nn/fk=runs, `tool_call_id` ulid nn, `kind` text nn, `summary` text nn, `detail` jsonb nn, `status` text nn/ix, `answer` text, `answered_by` ulid, `answered_at` ts, `created_at` ts nn |
| `policy_rules` | tenant + bot | `id` ulid pk, `account_id` ulid nn, `scope` text nn, `rule_id` text nn, `when_cel` text nn, `then` text nn, `reason` text, `granted_on_kind_card` bool nn, `version` bigint nn |
| `audit_events` | tenant + bot | `id` ulid pk, `account_id` ulid nn/ix, `at` ts nn/ix, `actor` text nn, `bot_id` ulid, `run_id` ulid, `action` text nn, `kind` text, `target` text, `rule_id` text, `outcome` text nn, `hash_prev` text nn, `hash` text nn |

Composite indexes (`DB-APPROVALS`, `db/migrations/0004_approvals_audit.sql`): `idx_approvals_account_status (account_id, status)`, `idx_policy_rules_account_scope (account_id, scope)`, and `idx_audit_events_account_id_id (account_id, id)` for tenant-scoped list filtering and hash-chain tip/walk queries.

Audit hash-chain invariant (`internal/store/approvals/audit_chain.go`, `DB-APPROVALS`): each account maintains an independent linear SHA-256 chain ordered by ascending ULID `id`. The first row for an account uses `GenesisHash` (64 `'0'` hex chars) as `hash_prev`. Every `AuditChain.Append` runs in one transaction (serialized per account via `pg_advisory_xact_lock(hashtextextended('hugo:audit_chain:' || account_id, 0))` on Postgres and a per-store write mutex on SQLite), assigns a strictly monotonic ULID when `id` is empty, and computes lowercase hex `hash = sha256(hash_prev || canonical_row)` where `canonical_row` is deterministic UTF-8 JSON `{v:1, id, account_id, at, actor, bot_id, run_id, action, kind, target, rule_id, outcome}` with `at` normalized to UTC microsecond precision (`2006-01-02T15:04:05.000000Z`). `AuditChain.Verify(ctx, accountID)` walks rows in ascending `id` order and fails with `ErrAuditChainBroken` (`*ChainVerifyError`) on any modification, deletion, insertion, or reorder.

## 0005_routines

| Table | Scope | Columns (type, flags) |
| --- | --- | --- |
| `routines` | tenant + bot | `id` ulid pk, `account_id` ulid nn, `bot_id` ulid nn/fk=bots/ix, `name` text nn, `instruction` text nn, `model` jsonb, `enabled` bool nn, `remember_items` bool nn, `retry` text nn, `version` bigint nn |
| `routine_triggers` | tenant + bot | `id` ulid pk, `account_id` ulid nn, `routine_id` ulid nn/fk=routines/ix, `kind` text nn, `spec` jsonb nn |
| `routine_runs` | tenant + bot | `fire_id` text pk, `account_id` ulid nn, `routine_id` ulid nn/fk=routines/ix, `trigger_id` ulid nn, `scheduled_at` ts nn, `status` text nn, `run_id` ulid, `device_id` ulid, `created_at` ts nn |
| `routine_items` | tenant + bot | `routine_id` ulid pk, `item_key` text pk, `account_id` ulid nn, `seen_at` ts nn |
| `webhook_endpoints` | tenant | `id` ulid pk, `account_id` ulid nn, `routine_id` ulid nn/fk=routines, `secret_hash` text nn, `created_at` ts nn |
| `inbound_emails` | tenant | `id` ulid pk, `account_id` ulid nn, `bot_id` ulid nn, `from_addr` text nn, `subject` text, `blob_sha` text nn, `received_at` ts nn |

- **Store implementation (`internal/store/routines/`, `DB-ROUTINES`):** GORM-backed `Store` implementing `ports.Tx` (`InTx`) and tenant-scoped repositories for all six tables (`RoutineRepo`, `RoutineTriggerRepo`, `RoutineRunRepo`, `RoutineItemRepo`, `WebhookEndpointRepo`, `InboundEmailRepo`) across PostgreSQL 17 (`gorm.io/driver/postgres` over `pgx/v5/stdlib`, all 6 tables) and pure-Go SQLite (`modernc.org/sqlite` GORM dialector with `CGO_ENABLED=0`, the 4 `B` tables in `db/migrations/bot/0001_bot.sql`). `RoutineRepo` enforces optimistic CAS via `PutIfVersion` (`baseVersion = 0` inserts atomically via `ON CONFLICT (id) DO NOTHING`; `baseVersion > 0` updates `WHERE id = ? AND account_id = ? AND version = ?`). `RoutineRunRepo.ClaimFire` enforces at-most-once fire deduplication via `INSERT ... ON CONFLICT (fire_id) DO NOTHING`, returning `(true, nil)` only to the single winning caller and logging structured `db.db_routines` outcomes (`claimed`, `duplicate`, `error`). Every query requires `ports.RequireAccount(ctx)`, filters `account_id`, rejects cross-tenant overwrites with `ports.ErrConflict` (`WHERE <table>.account_id = excluded.account_id`), and returns `ports.ErrNotFound` for missing or cross-tenant reads/deletes. `AfterFind` trims PostgreSQL `char(26)` right-padding on ULID columns and normalizes timestamps to UTC.

## 0006_mcp_skills_plugins

| Table | Scope | Columns (type, flags) |
| --- | --- | --- |
| `mcp_servers` | tenant + bot | `id` ulid pk, `account_id` ulid nn, `name` text nn, `transport` text nn, `command` text, `args` jsonb, `url` text, `runs_on` text nn, `scope` text nn, `source` text nn, `enabled` bool nn, `sampling` bool nn, `tools` jsonb, `health` text, `version` bigint nn |
| `mcp_gateway_connections` | tenant | `id` ulid pk, `account_id` ulid nn, `server_id` ulid nn/fk=mcp_servers, `token_ciphertext` bytea, `expires_at` ts, `status` text nn |
| `skills` | tenant + bot | `id` ulid pk, `account_id` ulid nn, `bot_id` ulid, `name` text nn, `description` text nn, `source` text nn, `revision` int nn, `digest` text nn, `content_ref` text nn, `enabled` bool nn |
| `skill_revisions` | tenant + bot | `skill_id` ulid pk/fk=skills, `revision` int pk, `account_id` ulid nn, `digest` text nn, `content_ref` text nn, `author` text nn, `created_at` ts nn |
| `teach_recordings` | tenant + bot | `id` ulid pk, `account_id` ulid nn, `bot_id` ulid nn, `goal` text nn, `status` text nn, `events_ref` text, `skill_id` ulid, `started_at` ts nn, `stopped_at` ts |
| `plugins_installed` | tenant + bot | `name` text pk, `account_id` ulid pk, `version` text nn, `digest` text nn, `publisher` text, `signature_ok` bool nn, `consent` jsonb nn, `installed_at` ts nn |
| `publishers` | global | `id` ulid pk, `account_id` ulid nn/fk=accounts, `namespace` text nn/uq, `verified_domain` text, `created_at` ts nn |
| `publisher_keys` | global | `id` ulid pk, `publisher_id` ulid nn/fk=publishers, `public_key` bytea nn, `revoked_at` ts |
| `registry_plugins` | global | `name` text pk, `publisher_id` ulid nn/fk=publishers, `description` text, `keywords` jsonb, `listing` text nn |
| `registry_versions` | global | `name` text pk/fk=registry_plugins, `version` text pk, `digest` text nn, `signature` bytea nn, `blob_sha` text nn, `permissions` jsonb nn, `price_micros` bigint nn, `revoked_at` ts, `published_at` ts nn |

## 0007_computers_plans

| Table | Scope | Columns (type, flags) |
| --- | --- | --- |
| `computers` | tenant + bot | `id` ulid pk, `account_id` ulid nn, `name` text nn, `provider` text nn, `provider_ref` text, `size` text nn, `region` text, `state` text nn, `role` text nn, `always_on` bool nn, `device_id` ulid, `last_active_at` ts, `created_at` ts nn |
| `sign_in_requests` | tenant + bot | `id` ulid pk, `account_id` ulid nn, `bot_id` ulid nn, `computer_id` ulid nn, `site` text nn, `reason` text, `status` text nn, `created_at` ts nn |
| `plans` | global | `id` text pk, `name` text nn, `entitlements` jsonb nn |
| `account_entitlement_overrides` | tenant | `account_id` ulid pk/fk=accounts, `key` text pk, `value` jsonb nn, `set_by` text nn, `reason` text nn, `set_at` ts nn |
| `key_escrow` | tenant | `id` ulid pk, `account_id` ulid nn, `device_id` ulid nn/fk=devices, `name` text nn, `ciphertext` bytea nn |

- **GORM store (`internal/store/computers/`, `DB-COMPUTERS`):** implements `ports.Tx` (`Store`), `ports.ComputerRepo[Computer]`, `ports.SignInRequestRepo[SignInRequest]`, `ports.PlanRepo[Plan]` (global scope), `ports.EntitlementOverrideRepo[EntitlementOverride]` (composite PK `(account_id, key)` where `ports.Repo` `id` maps to `key`), and `ports.KeyEscrowRepo[KeyEscrow]` across PostgreSQL 17 (`gorm.io/driver/postgres`) and pure-Go SQLite (`modernc.org/sqlite`, D-040). All four tenant repositories resolve `account_id` via `ports.RequireAccount(ctx)` (returning `ports.ErrMissingAccount` when absent), return `ports.ErrNotFound` for cross-tenant reads/deletes, guard single-PK upserts atomically with `ON CONFLICT (id) DO UPDATE ... WHERE <table>.account_id = ?` (`ports.ErrConflict` on cross-tenant ID collision), trim Postgres `char(26)` padding on scan, silence GORM SQL logging, and redact `KeyEscrow.Ciphertext` via `slog.LogValuer`. Compatible with `internal/seed.NewTypedRepoAdapter` for `010-plans.yaml` (`SEED-CORE`) and `220-computers.yaml` (`SEED-OPS`).

## 0008_billing

| Table | Scope | Columns (type, flags) |
| --- | --- | --- |
| `price_list` | global | `model` text pk, `input_per_mtok_micros` bigint nn, `output_per_mtok_micros` bigint nn, `upstream_model` text nn, `enabled` bool nn |
| `virtual_keys` | tenant | `account_id` ulid pk/fk=accounts, `ciphertext` bytea nn, `bifrost_key_id` text nn, `created_at` ts nn |
| `credit_balances` | tenant | `account_id` ulid pk/fk=accounts, `balance_micros` bigint nn, `reserved_micros` bigint nn, `updated_at` ts nn |
| `usage_ledger` | tenant | `id` ulid pk, `account_id` ulid nn/ix, `at` ts nn/ix, `kind` text nn, `model` text, `input_tokens` bigint, `output_tokens` bigint, `seconds` bigint, `cost_micros` bigint nn, `run_id` ulid, `upstream_id` text |
| `invoices` | tenant | `id` ulid pk, `account_id` ulid nn, `period_start` ts nn, `period_end` ts nn, `total_micros` bigint nn, `provider_ref` text, `status` text nn |

## 0009_capabilities (planned — CR-003, CAP-DB-SCHEMA)

Expand-only Postgres migration `db/migrations/0009_capabilities.sql` and matching bot SQLite migration `db/migrations/bot/0002_capabilities.sql` (implemented by `CAP-DB-SCHEMA`, D-041..D-044). Every new table carries `account_id` and Postgres RLS.

| Table | Scope | Columns (type, flags) |
| --- | --- | --- |
| `skill_files` | tenant + bot | `skill_id` ulid pk/fk=skills, `revision` int pk, `path` text pk, `account_id` ulid nn, `blob_sha` text nn, `size` bigint nn, `content_type` text nn, `executable` bool nn, `sha256` text nn, `created_at` ts nn |
| `skill_script_approvals` | tenant + bot | `id` ulid pk, `account_id` ulid nn, `skill_id` ulid nn/fk=skills/ix, `script_path` text nn, `script_sha256` text nn, `runtime` text nn, `approved_by` ulid nn, `approved_at` ts nn, `revoked_at` ts |
| `assignments` (alter) | tenant + bot | expand-only columns added to `0003_bots.assignments`: `payload` jsonb, `artifact_refs` jsonb, `result_data` jsonb, `result_artifacts` jsonb, `delegated_by_user_id` ulid |
| `knowledge_entries` | tenant + bot | `id` ulid pk, `account_id` ulid nn/ix, `layer` text nn/ix (`agent_knowledge\|task_knowledge\|global_knowledge`), `scope_id` text nn/ix, `key` text nn, `title` text nn, `content` text nn, `status` text nn/ix (`active\|proposed\|rejected\|archived`), `rev` bigint nn, `source_run_id` ulid, `source_bot_id` ulid, `updated_by` text nn, `approved_by` ulid, `updated_at` ts nn, `created_at` ts nn; unique `(account_id, layer, scope_id, key)` |
| `knowledge_revisions` | tenant + bot | `id` ulid pk, `account_id` ulid nn/ix, `entry_id` ulid nn/fk=knowledge_entries/ix, `layer` text nn, `scope_id` text nn, `key` text nn, `rev` bigint nn, `before` text, `after` text nn, `summary` text nn, `run_id` ulid, `actor` text nn, `created_at` ts nn |
| `credentials` | tenant | `id` ulid pk, `account_id` ulid nn/ix, `scope` text nn (`account\|user\|bot`), `owner_user_id` ulid, `name` text nn, `kind` text nn (`login\|password\|api_token\|totp_seed\|header_bundle`), `site_patterns` jsonb nn, `username_hint` text, `ciphertext` bytea nn, `dek_wrapped` bytea nn, `key_version` text nn, `allowed_tools` jsonb nn, `created_by` ulid nn, `rotated_at` ts, `last_used_at` ts, `revoked_at` ts, `version` bigint nn, `created_at` ts nn; unique `(account_id, name)` where `revoked_at IS NULL` |
| `credential_grants` | tenant | `id` ulid pk, `account_id` ulid nn/ix, `credential_id` ulid nn/fk=credentials/ix, `bot_id` ulid nn/fk=bots/ix, `granted_by` ulid nn, `created_at` ts nn; unique `(credential_id, bot_id)` |

## Embedded migration sets and runner (`INF-MIGRATE`)

- **Embedded SQL (`db/embed.go`):** `db.CloudMigrations()` embeds `db/migrations/*.sql` (`0001_core.sql`–`0008_billing.sql`, 57 tables) for Postgres 17; `db.BotMigrations()` embeds `db/migrations/bot/*.sql` (`0001_bot.sql`, all 27 `B` / `tenant + bot` tables with JSONB as `TEXT`, timestamps as `DATETIME`, booleans as `BOOLEAN`, and `bytea` as `BLOB`). In `db/migrations/bot/0001_bot.sql`, foreign keys referencing cloud-only `accounts` are omitted so SQLite `PRAGMA foreign_keys = ON` succeeds locally while bot-to-bot foreign keys are preserved (D-033).
- **Reserved keyword quoting (`G-023`):** `policy_rules."then"` is double-quoted in live migrations (`db/migrations/0004_approvals_audit.sql` and `db/migrations/bot/0001_bot.sql`) because `THEN` is a reserved SQL keyword in PostgreSQL 17 and SQLite; the column name remains `then`.
- **Runner (`internal/store/migrate/migrate.go`):** wraps `github.com/pressly/goose/v3` `Provider` over `github.com/jackc/pgx/v5/stdlib` (Postgres, with session advisory locking) and `modernc.org/sqlite` (pure-Go SQLite, no CGO). `Check`, `Up`, and `Status` refuse to proceed when the database's highest applied version exceeds the highest migration embedded in the binary, returning `migrate.ErrSchemaNewer` (`schema is newer than this build`). The version table name (`migrate.WithTableName`, default `goose_db_version`) must be a lowercase unqualified identifier (`^[a-z_][a-z0-9_]*$`, at most 63 bytes); like goose, the runner looks for it in `pg_tables` under `current_schema()` (case-sensitive `tablename`) on Postgres and by exact name in `main`/`temp` on SQLite. `CurrentVersion`, `Check` and `Status` read the table directly (the newest row per `version_id` decides whether it is applied) and never call goose's `Provider.Status`, so they never create or change a table (D-034).
- **DSN display and connection errors (`internal/store/migrate/redact.go`, D-034):** `migrate.RedactDSN` never edits the raw string. Postgres URLs and keyword/value DSNs are parsed with `pgconn.ParseConfig` (the parser pgx connects with) and rebuilt as `postgres://<user>[:REDACTED]@<host:port,...>/<database>[?sslmode=disable]` from parsed fields only; a user, host or database that is not a plain token shows as `REDACTED`, and a DSN that does not parse shows as `[REDACTED-DSN]`. Input counts as SQLite only when it is `:memory:`, a `file:` URI, or a path that contains `/` or ends in `.db`, `.sqlite` or `.sqlite3` and is made of `[A-Za-z0-9._/-]` before any `?` (no `:`, `@`, `%` or whitespace); anything else is `[REDACTED-DSN]`. A SQLite DSN is valid only with allowlisted query keys (`mode`, `cache`, `_pragma`, `_txlock`, `_busy_timeout`, `_journal_mode`, `_foreign_keys`, `_synchronous`), plain-token values and allowlisted pragmas (`busy_timeout`, `foreign_keys`, `journal_mode`, `synchronous`, `cache_size`, `temp_store`); a `file:` URI with userinfo, a fragment, an escaped path or a non-local host shows as `file:[REDACTED-DSN]`. `migrate.Open` labels the DSN by dialect, so an unparseable Postgres DSN is always `[REDACTED-DSN]`, and validates before any driver call: `migrate: invalid postgres dsn (<redacted>): invalid configuration` or `migrate: invalid sqlite dsn (<redacted>): invalid configuration`. Open and connect failures never include driver error text; they are classified into fixed descriptions: `connection timed out`, `connection canceled`, `postgres server error (SQLSTATE <code>)`, `dns lookup failed`, `connection refused`, `network i/o timeout`, `network error`, `database path does not exist`, `permission denied`, or `invalid configuration or driver error`.
- **CLI (`cmd/hugo-cloud/migrate.go`):** `hugo-cloud migrate up|status|check` resolves the DSN through `app.NewDatabaseURLLookup` and `migrate.ResolveDSN` with the same precedence as `docs/spec/INFRA.md`: `--dsn` > caller `DATABASE_URL` (expanding `gsm:`) > caller `POSTGRES_*` env vars > dotenv `gsm:` `DATABASE_URL` > dotenv `POSTGRES_*` (host-local defaults for missing keys, with `url.UserPassword` percent-encoding) > plaintext dotenv `DATABASE_URL` > non-local `HUGO_SECRET_IDS_JSON` Secret Manager fallback, reading one dotenv file (`--env-file` > `HUGO_ENV_FILE` > `config/<--env>.env` > an existing `config/<HUGO_ENV or local>.env`). Dotenv errors are fixed text (`env file: open "…": …`, `env file: invalid line N`, `env file: read failed`): a missing explicit file or any existing file that cannot be parsed fails at once, and a missing implicit `config/<--env>.env` falls through to the lookup and is reported only when no DSN resolves. `--env` must be `[A-Za-z0-9_-]+` and not shaped like a token (`migrate: invalid --env value …`). It exits `0` on success (`0 pending` once current), and exits `1` with `schema is newer than this build` when the database is ahead of the binary. Argument errors are fixed text and never echo a token: `unknown migrate subcommand (expected: up, status, check)`, `unexpected positional arguments (<n>) for migrate <subcommand>; pass connection strings via --dsn or DATABASE_URL`, `invalid migrate flags (run hugo-cloud migrate --help)`, and `migrate: unsupported dialect (valid: postgres, sqlite)` (exit `2`).

## Billing store (`DB-BILLING`)

- **Package (`internal/store/billing`):** GORM-backed store for `db/migrations/0008_billing.sql` (`price_list`, `virtual_keys`, `credit_balances`, `usage_ledger`, `invoices`) running on both PostgreSQL 17 (`gorm.io/driver/postgres` over `pgx/v5/stdlib`) and pure-Go SQLite (`modernc.org/sqlite` via an in-package pure-Go `gorm.Dialector`, zero CGO and zero driver-name collisions).
- **Models and repositories:** `Store` implements `ports.Tx` (with nested savepoint support) and exposes `PriceListRepository` (`ports.PriceListRepo[PriceList]`, global), `VirtualKeyRepository` (`ports.VirtualKeyRepo[VirtualKey]`, tenant-scoped 1 row per account, ciphertext omitted from JSON and never logged), `CreditBalanceRepository` (`ports.CreditBalanceRepo[CreditBalance]`, tenant-scoped 1 row per account), `UsageLedgerRepository` (`ports.UsageLedgerRepo[UsageLedgerEntry]`, tenant-scoped cursor-paginated), `InvoiceRepository` (`ports.InvoiceRepo[Invoice]`, tenant-scoped cursor-paginated), and `BalanceLedger` (`ports.BalanceLedger` + `Credit` + `GetBalance`).
- **Tenant isolation and locking:** Every tenant-scoped repository requires an account ID via `ports.RequireAccount(ctx)`, filters reads/lists/deletes by `account_id` (returning `ports.ErrNotFound` across tenants), and guards multi-row upserts (`usage_ledger`, `invoices`) with `ON CONFLICT (id) DO UPDATE ... WHERE <table>.account_id = excluded.account_id` (returning `ports.ErrConflict` on cross-tenant PK collisions). `BalanceLedger.Reserve`, `Settle`, `Release`, and `Credit` execute in a single transaction using `SELECT ... FOR UPDATE` (`clause.Locking{Strength: "UPDATE"}`) on PostgreSQL and serialized single-connection transactions (`MaxOpenConns(1)`, `PRAGMA busy_timeout = 5000`) on SQLite, returning `ports.ErrInsufficientBalance` when available balance (`balance_micros - reserved_micros`) is short.
- **SQLite schema parity:** `Store.MigrateSQLite` / `ApplySQLiteSchema` applies an idempotent SQLite DDL mirroring `0008_billing.sql` (same 5 tables, columns, nullability, primary keys, and indexes; omitting Postgres-only RLS and cloud-only `accounts` FKs per `D-033`) so conformance suites and local/unit tests run identically on both engines. Structured store events log under `db.db_billing` with `service`, `version`, `commit`, `account_id`, and `outcome` (never secret values or raw DSNs).

## Devices and sync store (`DB-DEVICES`)

- **Models & dialect switch (`internal/store/devices/models.go`, `internal/store/devices/dialect_sqlite.go`):** GORM models (`Device`, `DeviceLink`, `DeviceEvent`, `Command`, `BotLease`, `Blob`) target both PostgreSQL (`gorm.io/driver/postgres` over `pgx/v5/stdlib`; `jsonb`, `bytea`, `timestamptz`, `char(26)`, `SELECT ... FOR UPDATE`) and pure-Go SQLite (custom `gorm.Dialector` + `gorm.ErrorTranslator` + `gorm.SavePointerDialectorInterface` directly over `modernc.org/sqlite`, per `D-040`; `text`, `blob`, `datetime`, `FOR`-clause stripping, `LIMIT -1 OFFSET`, serialized single-writer transactions with per-connection `PRAGMA foreign_keys = ON`, `busy_timeout = 5000`, and `WAL`). `JSONB` serializes as a validated JSON string so PostgreSQL binds `jsonb` while SQLite stores `TEXT` (not `BLOB`); `AfterFind` trims PostgreSQL `char(26)` trailing blanks and normalizes timestamps to UTC microseconds.
- **Composite primary keys & tenant isolation (`internal/store/devices/repo.go`):** `device_events(device_id, seq)` and `commands(device_id, cseq)` encode their `ports.Repo[T]` string identifier as `<device_id>:<20-digit-zero-padded-seq>` (`FormatSeqID`/`ParseSeqID`) so lexicographic ordering matches SQL `(device_id ASC, seq ASC)`. Every tenant-scoped repository (`devices`, `device_events`, `commands`, `bot_leases`, `blobs`) requires `ports.RequireAccount(ctx)` (`ports.ErrMissingAccount` when absent), filters all reads/deletes by `account_id` (`ports.ErrNotFound` across tenants), protects global/device PKs via conditional `ON CONFLICT ... DO UPDATE ... WHERE account_id = EXCLUDED.account_id` (`ports.ErrConflict` on cross-tenant PK collision), and verifies `devices(id, account_id)` ownership before writing to `device_events`, `commands`, or `bot_leases`. `device_links` is global pre-auth state; `Approve` requires `account_id` from context and transitions pending, unexpired links atomically (`ErrLinkExpired` past `expires_at`, `ports.ErrConflict` if already approved).
- **Transactions, leases & observability:** `Store` implements `ports.Tx` with nested SQL `SAVEPOINT` / `RELEASE SAVEPOINT` rollback on error or panic. `BotLeaseRepo` supports `AcquireOrTakeover` (with bounded retry across concurrent release races), `Renew`, `ForceTakeover`, and `Release` using `SELECT ... FOR UPDATE` on PostgreSQL and serialized transactions on SQLite. Structured logs emit under `db.db_devices` with static `outcome` tokens and zero secret/key/code/payload values; GORM SQL logging runs silent. Compatible with `internal/seed.NewTypedRepoAdapter[Device]`.

## MCP, skills, teach recordings, plugins and registry store (`DB-MCP-SKILLS`)

- **Package (`internal/store/mcp-skills`):** GORM models and repositories for all 10 tables in `db/migrations/0006_mcp_skills_plugins.sql` (and the 5 `tenant + bot` mirrors in `db/migrations/bot/0001_bot.sql`): `mcp_servers`, `mcp_gateway_connections`, `skills`, `skill_revisions`, `teach_recordings`, `plugins_installed`, `publishers`, `publisher_keys`, `registry_plugins`, and `registry_versions`.
- **Dual dialect:** Single model set running on PostgreSQL 17 (`gorm.io/driver/postgres` over `pgx/v5/stdlib`) and pure-Go SQLite (`modernc.org/sqlite` via an in-package pure-Go `gorm.Dialector`, zero CGO and zero driver-name collisions). `JSONRaw`/`NullableJSONRaw` map to `jsonb` on Postgres and `text` on SQLite with JSON validation (`ports.ErrInvalidInput`); `AfterFind` right-trims PostgreSQL `char(26)` space padding; `BeforeCreate` populates monotonic Crockford ULIDs when omitted; `PutIfVersion` writes explicit column maps so zero-value booleans (`enabled=false`, `sampling=false`) persist on both dialects.
- **Tenant isolation & security:** Every read, list, upsert, versioned update, and delete on the 6 tenant tables (`mcp_servers`, `mcp_gateway_connections`, `skills`, `skill_revisions`, `teach_recordings`, `plugins_installed`) requires `ports.RequireAccount(ctx)` (`ports.ErrMissingAccount` when absent), scopes queries by `account_id`, returns `ports.ErrNotFound` across tenants, and prevents cross-tenant foreign-key linking (`mcp_gateway_connections.server_id` -> `mcp_servers`, `skill_revisions.skill_id` -> `skills`). `MCPGatewayConnection.TokenCiphertext` is `json:"-"` and redacted by `slog.LogValuer` alongside `PublisherKey.PublicKey` and `RegistryVersion.Signature`; structured events log under `db.db_mcp_skills` with `account_id`, `bot_id`, `run_id`, `outcome`, `version`, and `commit` without leaking secrets or DSNs.


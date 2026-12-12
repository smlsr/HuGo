# SEED — the demo that makes every feature usable on first login

`make seed` (idempotent; `-- --reset` wipes and reloads). Default on in `local` and `dev` (into the real dev database), opt-in elsewhere with `SEED_DEMO=1`, never in prod unless asked. One manifest per entity under `seed/manifests/`, loaded in the order of `000-index.yaml`. Never hand-insert.

## Tenancy and personas

| Account | Plan | Personas (sign in through the fake IdP) |
| --- | --- | --- |
| `acme` Acme Robotics | pro | `owner@acme.test`, `admin@acme.test`, `member@acme.test`, `viewer@acme.test`, `approver@acme.test` |
| `globex` Globex | free | `owner@globex.test`, `admin@globex.test`, `member@globex.test`, `viewer@globex.test`, `approver@globex.test` |
| platform | — | `operator@hugo.test` |

**Default project for every Verify AC:** org `acme`, bot `atlas`, persona `owner@acme.test`, base URL `https://hugo.localtest.me`. Cross-tenant checks use `owner@globex.test`.

## Manifests

| File | Creates | Owner ticket |
| --- | --- | --- |
| `010-plans` | plans free, pro, team with entitlements | SEED-CORE |
| `020-accounts`, `030-users`, `040-grants`, `050-oidc` | accounts, eleven personas, grants and group mappings, fake OIDC provider | SEED-CORE |
| `110-bots` | atlas, scout, ledger, relay (acme); one bot (globex) | SEED-BOTS |
| `120-conversations` | three conversations with tool activity; channel `ops` | SEED-BOTS |
| `130-skills`, `140-routines`, `150-mcp`, `160-memory` | three skills; routines morning-brief and build-watch with history; MCP `fixture` and `fixture-oauth`; memory files and journal | SEED-BOTS |
| `175-browser-backends` | `acme` org Browser MCP backends (`playwright-mcp` stateless enabled, `playwright-persistent-mcp` local profile enabled, `chrome-devtools-mcp` disabled by default with example allowlist, `browserbase-mcp` and `kernel-mcp` enabled pointing at `hugo-fakes` `/fake/browser-mcp/*`); org default `auto` routing policy; `atlas` bot override; three ordered domain rules (public research → `cloud_stateless`, `*.corp.acme.test` → `local_only` + `queue_and_notify` + `locked: true`, `*.strict-partner.test` → `cloud_stealth` preferring `["browserbase-mcp", "kernel-mcp"]`) (`CR-007`, `D-046`) | SEED-BOTS |
| `210-devices`, `220-computers` | one host and one companion device; companions `Atlas box` and `Research box` (one below the plan limit) | SEED-OPS |
| `230-approvals`, `240-audit` | two open cards (send, pay), five answered; fifty audit rows with a valid chain | SEED-OPS |
| `250-billing`, `260-registry` | price list, funded acme balance, zero globex balance, thirty days of usage; publisher `acme`, plugin `acme/acme-crm` (one revoked version) | SEED-OPS |
| `255-xai-models` | first-class xAI Grok `price_list` rows (`xai/grok-4`, `xai/grok-4-fast-reasoning`, `xai/grok-4-fast-non-reasoning`, `xai/grok-code-fast-1`, `xai/grok-3`, `xai/grok-3-mini`, `xai/grok-2-vision-1212`) with USD-per-MTok micro pricing and enabled flags (CR-008 / D-050) | CAP-ENG-GROK |

### Planned CR-003 capability seed manifests (`D-041`..`D-044`)

Added alongside `CAP-DB-SCHEMA`, `SEED-BOTS`, and `SEED-OPS` so every CR-003 capability is usable on first login (`acme` / `atlas` / `owner@acme.test`, with cross-tenant isolation against `globex`):

| File | Creates | Owner ticket |
| --- | --- | --- |
| `125-assignments` | `bot_grants` (`kind='delegate'`, `atlas -> scout`) and one completed + one active A2A assignment with structured `payload` and `artifact_refs` | SEED-BOTS (amended) |
| `130-skills` (extended) | multi-file demo skill `csv-report` (`SKILL.md`, `manifest.json`, `scripts/summarize.py`, `scripts/check_env.sh`, `references/schema.md`) with one approved script digest and one unapproved imported script for consent testing | SEED-BOTS (amended) |
| `165-knowledge` | active `global_knowledge` (`acme` brand & reporting rules), `agent_knowledge` (`atlas` preferences), `task_knowledge` (`morning-brief` lessons), plus one `proposed` `global_knowledge` entry awaiting admin approval and revision history | SEED-BOTS (amended) |
| `225-credentials` | one fixture encrypted login credential (`acme-crm-demo`, `kind: login`, `site_patterns: ["https://crm.acme.localtest.me/*"]`, `username_hint: "demo@acme.test"`, granted to `atlas`, envelope-encrypted with local dev `KMS_KEY_DATA` — zero plaintext passwords in YAML or logs) | SEED-OPS (amended) |

Edge cases cited by ACs: zero balance (globex) for 402; plan limit for `companion_limit`; multi-account token for the chooser; revoked plugin version; an open pay card.

Seed-sync: a PR that adds or alters an entity, table, field, enum, role, screen, report or flow updates the manifests and this page in the same PR. Coverage is checked by `scripts/gates/seed_coverage.py` (G-SEED).

## Seed framework (`CON-SEED-FW`)

- **Index (`seed/manifests/000-index.yaml`):** append-only shared file (`version: 1`, `manifests:` ordered list of numbered filenames `NNN-<entity>.yaml`, accepting scalar filenames or `{file, owner, description}`). Each later ticket adds its own numbered file and appends its entry in dependency order; `seed.ValidateDir` rejects duplicate entries, path traversal, out-of-order `depends_on`, invalid SQL identifiers, missing natural-key columns, and unlisted orphan YAML files.
- **Manifest schema:** each `NNN-<entity>.yaml` (`version: 1`, optional `name` and `depends_on`) declares either a single entity inline (`entity`, `natural_key`, optional `tenant_scoped`, `records`) or an ordered `sections:` list of entity sections for multi-table manifests.
- **Runner (`internal/seed/seed.go`, `internal/seed/postgres.go`):** runs inside a single transaction (`Store.InTx` / `ports.Tx`). Supports both `RepoStore` (adapting `pkg/ports.Repo[T]` via `NewRecordRepoAdapter` and `NewTypedRepoAdapter[T]`, enforcing `ports.WithAccount` for `tenant_scoped` sections) and `PostgresStore` (parameterized Postgres 17 natural-key upserts with `IS NOT DISTINCT FROM` key matching, `IS DISTINCT FROM` change detection including semantic `jsonb` and `timestamptz` equality, `base64:`/`hex:` `bytea` decoding, quoted identifiers for reserved columns like `"then"`, and deterministic Crockford ULIDs when a `char(26)` PK `id` is omitted). `--reset` clears referenced entities in reverse dependency order inside the same transaction before reloading. Reports per-manifest `total`, `changed`, `unchanged`, and overall `rowsChanged` (`0` on an idempotent second run) and emits structured `con.con_seed_fw` telemetry logs without secrets.
- **Cobra CLI (`internal/seed/command.go`, `internal/seed/cmd/main.go`, `cmd/hugo-cloud/wire.go`) & Make target (`make/stack/seed.mk`):** `seed.NewCommand` / `seed.RunCLI` provides `hugo-cloud seed [--reset] [--dir] [--dsn] [--env] [--env-file] [--json]` (wired into `cmd/hugo-cloud/wire.go` via `registerSeedRunner` with lazy `app.NewDatabaseURLLookup` GSM / `HUGO_SECRET_IDS_JSON` resolution so `/usr/local/bin/hugo-cloud seed [--reset]` inside GKE containers resolves `DATABASE_URL` from Secret Manager only after `CheckEnvironmentGuard` passes; without `--env`/`--env-file`, `hugo-cloud seed` passes `--env-file` for `HUGO_ENV_FILE` or an existing `config/<HUGO_ENV or local>.env` so seed reads the same dotenv file and DSN precedence as `hugo-cloud migrate`, see INFRA.md) and `make seed` / `make seed -- --reset` invoke it with `BUILDINFO` and `config/local.env` fallback. DSN resolution delegates to `migrate.ResolveDSN`; connection errors classify into static descriptions without leaking credentials or raw driver messages, and CLI flag/positional errors never echo raw tokens (`hugo-cloud seed` hands any positional argument straight to `internal/seed`, which exits `2` before any path check or prod guard, and refuses a token-shaped `--env` before lowercasing it).
- **Production safety guard (`CheckEnvironmentGuard`):** allowed by default only when `HUGO_ENV` is `local`, `dev`, `ci`, or unset (defaults to `local`). Any other environment (`prod`, `production`, `staging`, `--env prod`, or `HUGO_ENV=prod` in `--env-file`) requires `SEED_DEMO=1` explicitly in the **caller's process environment** (never satisfied by a dotenv file's `SEED_DEMO=1`) and otherwise exits `1` before resolving a DSN or opening a database connection. `hugo-cloud seed` also applies the guard to the `HUGO_ENV` declared in the dotenv file it will read (`--env-file` > `HUGO_ENV_FILE` > `config/<--env>.env` > an existing `config/<HUGO_ENV or local>.env`), even when `--env local` or caller `HUGO_ENV=local` is set, accepting `SEED_DEMO=1` or `SEED_DEMO=true` from the caller's environment; `--reset` is refused whenever that file, `--env` or caller `HUGO_ENV` is `prod`/`production`, even with `SEED_DEMO`. `hugo-cloud seed` parses its arguments with a `pflag` set holding exactly `internal/seed`'s flags (`--reset`, `--dir`, `--dsn`, `--env`, `--env-file`, `--json`, `--help`/`-h`), so last-wins values, `--`, `-h=false` and missing values behave as in seed itself. On `--help`/`-h` (true) or any flag error it passes the original arguments to `internal/seed`, which prints help (exit `0`) or a fixed flag error (exit `2`) before any guard, Secret Manager or database call. Otherwise `--env` must match `^[A-Za-z0-9_-]+$` and not be shaped like a token (`app.PlainEnvName`), and so must a caller `HUGO_ENV` (when `--env` is absent) and the dotenv file's `HUGO_ENV`; each is refused with fixed text (`seed: invalid --env value …` / `seed: invalid HUGO_ENV value …`) before `CheckEnvironmentGuard` could echo it; an explicitly empty `--env-file` or `--dir` is refused; `--env-file` (trimmed, as seed does), `HUGO_ENV_FILE`, `config/<--env>.env` or `config/<HUGO_ENV or local>.env` (when present) and `<--dir>/000-index.yaml` (`--dir` untrimmed, as seed does) must open as readable regular files; failures name the source with `[REDACTED]` in place of the value. Caller `SEED_DEMO=true` (any case, trimmed) reaches `internal/seed` as `1`; a dotenv `SEED_DEMO=1` never counts, whether prod comes from the file, caller `HUGO_ENV` or `--env`.

- **Cloud dev seeding (`make cloud-seed`, `INF-DEPLOY`, `D-037`):** `make cloud-up ENV=dev` seeds through `make cloud-seed`, which runs `hugo-cloud seed --env dev` inside `deploy/hugo-cloud-api` (`kubectl exec` through `scripts/deploy/deploy.sh --seed`, same identity, `KUBECONFIG` and namespace as `make deploy`), because the dev Cloud SQL instance has only a private IP and there is no `config/dev.env`. It refuses any `ENV` but `dev` (exit 2); with `DATABASE_URL` or `POSTGRES_HOST` exported it runs `make seed` from the host against that database (`STACK_ENV_FILE=/dev/null`, `--env=dev`). With `DRY_RUN=1` (or `true`/`yes`, any case) it only prints what it would run, on either path; empty, `0`, `false` or `no` seeds, and any other value exits 2. The manifests are unchanged; `hugo-cloud seed` is mounted on `cmd/hugo-cloud` by `INF-CLOUD-SKELETON` (G-031, resolved).
- **MCP/skills/registry repository registration (`DB-MCP-SKILLS`):** `mcpskills.WireCloud` (registered in `cmd/hugo-cloud/wire.go`) registers the 10 `0006_mcp_skills_plugins` repositories on `App.Repos` under their table names (`mcp_servers`, `mcp_gateway_connections`, `skills`, `skill_revisions`, `teach_recordings`, `plugins_installed`, `publishers`, `publisher_keys`, `registry_plugins`, `registry_versions`) for `SEED-BOTS` (`130-skills`, `150-mcp`) and `SEED-OPS` (`260-registry`) via `seed.NewTypedRepoAdapter`; no seed manifests are added until `SEED-BOTS` / `SEED-OPS`.

## Planned CR-009 product-capability seed manifests (`D-051`..`D-058`)

Six idempotent manifests appended to `seed/manifests/000-index.yaml` in Wave 11..13 (default project: org `acme`, bot `atlas`, persona `owner@acme.test`):

| Manifest | Owner ticket | What it seeds (idempotent) |
| --- | --- | --- |
| `145-routine-dags.yaml` | `CAP-RTN-ORCHESTRATOR` | Acme `atlas` 12-step "My Morning Routine" DAG (calendar, inbox triage, Slack/Teams digest, Jira sprint delta, weather/commute, priority alerts, compiled morning briefing) + historical step run sample |
| `155-top20-integrations.yaml` | `CAP-TOP20-CATALOG` / `CAP-MCP-DISCOVERY` | Top 20 HuGo default connector templates, signed Cloud Known Directory entries, and 3 sample Acme domain policies (`linear.app` -> `digital_preferred`, `legacy-portal.example.test` -> `force_browser`, `poppy-demo.example.test` -> `ask_on_discover`) |
| `170-research-bundles.yaml` | `CAP-RESEARCH-GATHERER` | Completed sample Acme `atlas` Research Bundle ("Q4 Competitive Landscape") with 4 sub-questions, 8 cited sources, contradiction check, and compiled Markdown/HTML/PDF artifacts |
| `228-mfa-policies.yaml` | `CAP-MFA-BROKER` | Acme `atlas` site MFA policies (`icloud.com` trusted local desktop profile, `github.com` Vault TOTP ref, `bank.example.test` HITL-only 6-digit quick-entry / takeover) |
| `235-storage-cache.yaml` | `CAP-STORAGE-CORE` | Default Cloud-first storage policy for Acme companion devices (2 GB cap), Desktop host policy (10 GB cap), and 12 sample tiered objects across all 6 categories (`browser_auth_profiles` marked protected) |
| `265-client-version-policy.yaml` | `CAP-UPDATE-GATE` | Default `client_version_policies` rows for all 7 platforms (`macos`, `windows`, `linux`, `ios`, `android`, `web`, `hugod`) aligned to root `VERSION` with `force_update: false` initially |

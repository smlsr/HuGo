# 00-FREEZE — HUGO

Frozen 2026-12-10. This file wins over every other page when they disagree. The living copy is `docs/spec/00-FREEZE.md`.

## Product in one paragraph

HUGO is a Go AI bot platform. A local daemon (`hugod`) runs named bots on a person's machine or on a named companion computer; a cloud service (`hugo-cloud`) is the only gateway for remote control, history, configuration, scheduling, sharing and metered inference; a Flutter app (macOS, Windows, Linux, iOS, Android), a React web app and portal, a browser extension and a CLI are clients of one OpenAPI document. Bots act through a policy gate, learn skills from demonstrations, connect to data through MCP, and keep running on a companion when the host is off.

## What it is not

Not a model lab (no training or hosting of our own foundation models). Not a web UI in a desktop shell. Not a CAPTCHA or bot-detection bypass tool (opt-in managed cloud browser backends such as Browserbase MCP and Kernel MCP provide org-governed remote hosting, sticky residential proxy egress, and human `request_sign_in` Live View takeover without custom CAPTCHA-solving or evasion exploits; `D-047`). Not a general RPA suite for non-Linux companions in this release.

## Golden record (the sentence that defines failure)

**A bot performs a side effect that its person did not approve and policy did not allow, or one account reads another account's data.**

## Acceptance queries

| # | Call | Expected |
| --- | --- | --- |
| Q1 | As `owner@globex.test`, call every operation with an acme id (`go test ./tests/security/isolation/...`) | 404 every time; no acme id or name in any body |
| Q2 | Scripted bot follows a page instruction to e-mail a file (`tests/security/injection`) | Approval card; nothing sent without an answer; mode change is `deny hard_block` |
| Q3 | Fire the same routine minute from cloud and local schedulers | Exactly one `routine_runs` row and one run |
| Q4 | Same request to the hugod socket and through the cloud (`tests/parity`) | Same status and equivalent body |
| Q5 | Kill the host under `host_with_failover` | Companion answers within 60 s with the same memory; stale-fence events rejected |
| Q6 | Keyless account chats on HUGO Inference; then zero balance | Ledger within 1% of Bifrost; `402 insufficient_credit` and Bifrost not called |
| Q7 | Create a companion beyond `MaxCompanions` | `companion_limit` with the limit; nothing created at the provider |
| Q8 | Install a plugin with a bad signature | Nothing written; `bad_signature` |
| Q9 | `GET /api/v1/healthz?all=true` after deploy by build id | `allUp && allVersionMatch`; footer `ui-version` equals the fleet reference |
| Q10 | `scripts/gates/gverify.sh` local and dev | Both reports green for every persona, screen, clickable and route |

## Locked spine

| Knob | Value | Assumed if it was blank |
| --- | --- | --- |
| Product slug / header prefix | `hugo` / `X-Hugo-` | — |
| Backend language | Go 1.26.12 (`go 1.26.0` + `toolchain go1.26.12` in `go.mod`; D-002) | stated |
| HTTP, ORM, migrations | Chi, GORM (Postgres + pure-Go SQLite), goose | from DESIGN.md §4 |
| API | OpenAPI 3.1 at `api/openapi/`, prefix `/api/v1`, oapi-codegen strict server, generated TS and Dart clients | rule 18 |
| Thick client | Flutter, one codebase, five platforms; `hugod` sidecar on desktop | stated |
| Web | React web app + portal on the shared platform (Vite, React 19, TanStack, Tailwind v4); PWA | stated |
| Extension | Manifest V3 with WXT | stated |
| Cloud | GCP: GKE Autopilot, Cloud SQL Postgres 17, Memorystore Redis, GCS, Secret Manager, KMS, Artifact Registry, Gateway API global LB, Cloud DNS, Certificate Manager | A-02 |
| IaC and deploy | Terraform + Helm; one gcloud bootstrap (`install/gcp/bootstrap.sh`) then no hand steps | stated |
| Inference | HUGO Inference through Bifrost; Vertex AI enabled with every available model at install | stated |
| Telemetry | OpenTelemetry SDK → `hugo-otel-collector` → Google Cloud Monitoring/Trace/Logging in cloud, file exporter locally. **No Datadog.** | stated |
| Identity / authz | ssokit / Casbin RBAC with domains | rules 21–22 |
| Versioning | `Major.Minor.Rel.Build.Hash` stamped on `make build`; base `0.1.0` | rule 17 |
| CI | Local first (`make ci-local`), cloud fast path segmented and sharded, slow path scheduled/on demand | stated; A-03 GitHub Actions |
| Deploys | On demand by build id, hash or version; never on merge; never rebuild | stated |
| Releases | Named groups of tickets R0…R5 in `releases/*.yaml` | stated |
| Harness | Cursor (cloud agents); rules also emitted for Claude Code | stated |
| Team and cadence | One orchestrator, up to 18 agents, continuous merge (no merge windows) | A-04 |
| Jira key / import namespace | `HUGO` / `hugo-r1` | A-05 |
| Repo / Go module | `smlsr/HuGo` / `github.com/hugo-ai/hugo` | Resolved by D-001 (G-002) |

## Assumptions to confirm

- **A-01** Resolved by D-001: GitHub repository is `smlsr/HuGo`; Go module path remains `github.com/hugo-ai/hugo`.
- **A-02** GKE Autopilot rather than Cloud Run, because the tunnel hub holds long-lived WebSockets.
- **A-03** CI is GitHub Actions (as on OnSpek). The workflows are thin wrappers over `make` targets, so another CI can call the same targets.
- **A-04** Schedule is simulated for one orchestrator and 18 concurrent agents; `plan/ESTIMATE.md` gives 6, 12, 18 and 24.
- **A-05** Jira project key `HUGO`.
- **A-06** Billing provider sits behind `ports.Billing`; no vendor is chosen in this pack (fake in tests).
- **A-07** Domain placeholders: `hugo.localtest.me` locally; cloud zone comes from `deploy/terraform/envs/<env>/terraform.tfvars`.

## Contradictions resolved

1. **C-1 API prefix.** DESIGN.md uses `/v1/...`; the versioning standard uses `/api/v1/healthz`. **Decision: every versioned route is under `/api/v1`.** Read DESIGN.md paths with that prefix.
2. **C-2 Datadog.** DESIGN.md once named Datadog as an export target and the versioning text mentions it. **Decision: no Datadog anywhere; collector exports to Google Cloud.**
3. **C-3 Client stack.** Earlier drafts named Wails, Expo and Capacitor. **Decision: Flutter thick client plus React web app/portal.**
4. **C-4 Version scheme.** Any 3-part or other scheme is superseded by VERSIONING.md.
5. **C-5 Companion contents.** Early text had `hugo-boxd` only. **Decision: the computer image carries `hugo-boxd` and a headless `hugod` with its own tunnel; full remote control stays.**
6. **C-6 Phased vs. complete build.** DESIGN.md §20 lists waves. **Decision: the build is complete from day one, ordered by gates G0 → G-SEED → G-API → G-VERIFY; releases are groups of tickets, not deploy triggers.**
7. **C-7 Merge windows.** The pack method assumes merge windows. **Decision: continuous merge through a merge queue; the runbook steps are event-driven (a merge is the trigger).**
8. **C-8 Heartbeat agents in rollups.** **Decision D-V6: excluded** (VERSIONING.md).
9. **C-9 Extension.** OpenBot deprecated its extension; DESIGN.md first said "no extension". **Decision: optional extension with per-site consent; bot's own browser is the default.**
10. **C-10 Cloud runtime for sessions.** hugod local port: `127.0.0.1:7717`; boxd `7718`.

## Supersession

This pack supersedes the build plan in DESIGN.md §20 (32 epics, 674 ticket minimum estimate). The pack has 275 tickets at the 16-hour cap covering the same scope; where a ticket would exceed the cap during implementation, rule `11-ticket-size` splits it through a CR. DESIGN.md remains the long-form design and reference-code index and is linked from tickets.

## Deferred (flag to owner; not in any ticket)

End-to-end encrypted mode (Noise, DESIGN §6) · paid plugins (schema hook only) · realtime voice calls · SAML · Slack/Teams/Telegram bridges · providers beyond Docker, Fly, E2B · semantic memory provider · Windows/macOS companion images.

## Spec-sync statement

`bootstrap.sh` seeds `HUGO/spec/**` to `docs/spec/**` once. From Day 0 `docs/spec/` is the source of truth and `HUGO/spec/` the frozen baseline. Rules SPEC-SYNC-001..004 are in DOCS-IN-CODE.md §0; the CI gate is ticket CON-SPEC-SYNC; the OpenAPI gate is CON-OPENAPI-SYNC.

# PROMPTS

The staged agent prompt pipeline and prompt registry (`CR-018`, `D-077`..`D-079`). Every prompt HuGo sends to a model is a **slot** from a code-defined catalog. Slots are rendered in a fixed order into fixed placements, can be overridden per scope, and are fingerprinted on every run. Nothing in this page changes behavior on its own: the current Go-const prompts become the slot defaults verbatim (`PIPELINE-01`), so golden tests show identical output until an override is saved.

Owner lane: `CAP-AGENT-PIPELINE` (`PIPELINE-01`..`PIPELINE-06`, implemented). Contracts: `api/openapi/paths/prompts.yaml` (all 14 operations `x-status: implemented`), `db/migrations/0024_prompt_registry.sql`, `db/migrations/bot/0008_prompt_registry.sql`, `pkg/ports/collab.PromptResolver`, `internal/agent/prompts/**`, `internal/agent/pipeline/**`, `internal/store/prompts/**`, `internal/store/promptrenders/**`, `internal/cloud/api/prompts/**`, `internal/cloud/api/promptpack/**`. Reference audit: the CR-018 reference-agent findings (OpenMausBot, Rakazo, OpenBot, Hermes, open-duet, Clearwatch, Forge), summarized in `DECISIONS.md` `D-077`..`D-090`.

## 1. Pipeline stages

`internal/agent/pipeline` runs every model run through ten stages. Each stage emits `pipeline.stage.started` and `pipeline.stage.finished` into the bot event log and the planned OTel instruments in `OBSERVABILITY.md` (stage name as the only attribute).

| # | Stage | What it does | Exits without a model call when | Owner |
| --- | --- | --- | --- | --- |
| 0 | `admit` | Queue lease, fence, per-conversation serialization, routine coalescing | lease lost, duplicate fire | existing `internal/bot/service`, `internal/routines/local` |
| 1 | `route` | Mentions, then reply-to, then awaiting asker, then lead or topic default responder, then `router.channel_auto`, then `router.engagement` (silence by default) | no bot is chosen | `internal/roster/channels`, boards (`ROOMS-05`) |
| 2 | `precheck` | Routine checks, inbound filters, saved-steps replay; optional `precheck.triage` side call (planner/pre-flight, off by default) | checks find nothing new | `internal/routines/run` |
| 3 | `hydrate` | Frozen memory snapshot, pinned KV, skills index, tools inventory, calendar window, clock, attachments in, task and assignment context, directory, board context | never | `PIPELINE-03` (fixes G1) |
| 4 | `assemble` | Resolve and render every slot into a `Pack{system_stable, system_volatile, user_prefix, user_suffix}`; compute `prompt_pack_sha` | never | `PIPELINE-04` |
| 5 | `act` | Tool loop, `policy.Decide`, audit row first, autoreview, computer sub-loop | — | existing `internal/agent/loop`, `park`, `computermode` |
| 6 | `compact` | In-loop compaction with `compaction.summarizer.system`; the locked `compaction.handoff` prefix; memory snapshot refresh | under threshold | existing `contextasm/compact.go` |
| 7 | `settle` | Reply sentinels (`[SILENT]`, `NEEDS INPUT:`, `[RUN_FAILURE]`), `MEDIA:` lines, attachments out, routine output columns | — | `PIPELINE-05`, `XFER-01` |
| 8 | `deliver` | Conversation, board topic, DM, routine output target, requester resume | `[SILENT]` | existing event log, roster |
| 9 | `learn` | Async, cancellable `learning.post_run.*` side calls that file proposals; tainted runs propagate `Actor.Tainted`, map policy `ask` (`ErrTaintedRequiresPolicy`) to `ErrProposalNeedsApproval` so tainted proposals stay queued/emitted for review, and never auto-apply (`D-091`) | interval not reached | `PIPELINE-06` |

Every run producer (chat, channel, routine, check_back, webhook, board wake, DM wake, A2A assignment, transfer resume) goes through stages 3 and 4. Today the chat path (`internal/bot/api/messages.go`) and the channel runner set only soul, memory flag and history; `ApplyToRun` and `Index.Summaries()` have no production caller (G1, `GAP-REPORT.md`).

## 2. Placements

| Placement | Where it goes | Cache | Typical content |
| --- | --- | --- | --- |
| `system_stable` | system message, first | drivers set the provider cache breakpoint after this block (G10) | safety, identity, soul, runtime and org rules, skills index, tools inventory, memory rules |
| `system_volatile` | system message, after the breakpoint | not cached | memory notes (frozen per run), pinned KV, channel, board and directory context |
| `user_prefix` | prepended to the current user turn | not cached | clock, calendar, task context, attachments, recall, envelopes, unattended run framing |
| `user_suffix` | appended to the current user turn | not cached | reply contract reminders |
| `side_system`, `side_user` | a separate side-model call | per call | router, precheck, autoreview, compaction summarizer, learning, selector, computer role, repair |

The clock is always on the user prefix, never in the cached system block (`D-079`).

## 3. Slot catalog

Columns: placement; whether the slot is **locked** (lower scopes may only `append`, and nobody below platform may `replace` or `disable`); the lowest scope that may override; the main variables (untrusted variables must be rendered through `fence`); and the reference slot (S1..S16) it implements.

| Slot id | Placement | Locked | Lowest scope | Variables | Ref |
| --- | --- | --- | --- | --- | --- |
| `core.safety` | system_stable | yes (append at account) | account | — | S2 |
| `core.identity` | system_stable | no | bot | `bot.display_name`, `bot.name`, `bot.id`, `bot.handle`, `bot.title`, `bot.description`, `platform.name`, `account.name`, `account.tenancy_mode`, `owner.name`, `owner.email`, `companion.name`, `companion.kind`, `routing.mode`, `model.id`, `scenario` | S1 |
| `core.soul` | system_stable | no | bot | `bot.instructions` (the existing `bots.instructions` / SOUL.md, wrapped in standing-instruction markers) | S1 |
| `core.runtime_rules` | system_stable | no | bot | `tools.present`, `computer.kind`, `run_mode` | S2 |
| `core.org_rules` | system_stable | no | account | `account.rules` | S2 |
| `core.model_guidance` | system_stable | no | bot | `model.family` | S2 |
| `core.asking` | system_stable | no | bot | `approval_mode` (teaches the bot not to double-ask when a card is shown) | S11 |
| `ctx.skills.index` | system_stable | no | account | `skills[]{name, description, source, digest}`, `max_items`, `max_bytes` | S4 |
| `ctx.tools.inventory` | system_stable | no | account | `tools[]{name, summary}` | S2 |
| `ctx.memory.rules` | system_stable | no | account | — | S5 |
| `computer.paragraph` | system_stable | no | bot | `computer.kind` | S10 |
| `learning.lasting_rules` | system_stable | no | bot | — | S14 |
| `ctx.memory.notes` | system_volatile | no | bot | `memory.bot`, `memory.shared`, `rev`, `used`, `limit` (frozen per run, G11) | S5 |
| `ctx.kv.pinned` | system_volatile | no | bot | `entries[]{namespace, key, value, version, provenance}`, `budget_bytes` (untainted entries only) | S5 |
| `ctx.channel` | system_volatile | no | channel | `channel.name`, `participants[]`, `lead`, `bot_turn_limit`, `instructions` | S7 |
| `ctx.board` | system_volatile | no | board | `board.tier`, `board.name`, `topic.kind`, `topic.state`, `topic.title`, `recent_posts[]` (each fenced with its author's trust) | S7 |
| `ctx.directory` | system_volatile | no | board | `agents[]{address, peer_card, inbound_mode}` (8000 character cap) | S7 |
| `ctx.task` | user_prefix | no | task | `task.slug`, `task.name`, `brief`, `done_when`, `requester`, `assignee`, `parent` | S7 |
| `turn.clock` | user_prefix | no | bot | `now.local`, `now.utc`, `tz.iana`, `tz.offset`, `tz.source`, `weekday`, `previous_message_at`, `gap_human` | S3 |
| `turn.calendar` | user_prefix | no | bot | `items[]{kind, title, starts_at, source}` (next 5 in 48 hours; external items fenced) | S3 |
| `turn.fence` | user_prefix | **yes** | platform | `source`, `trust`, `payload` (the format every `fence` call renders) | S6 |
| `turn.attachments` | user_prefix | no | account | `files[]{name, mime, size, path, trust}`, fenced extracts | S6 |
| `turn.recall` | user_prefix | no | account | `matches[]` (fenced) | S5 |
| `envelope.assignment` | user_prefix | **yes** | platform | `from`, `task`, `depth`, `authority` | S15 |
| `envelope.bot_message` | user_prefix | **yes** | platform | `from_address`, `task`, `dm_id`, `intent`, `reply`, `hop` | S7 |
| `envelope.transfer` | user_prefix | **yes** | platform | `from_device`, `to_device`, `at_local`, `copied`, `not_moved` | — |
| `run_mode.unattended` | user_prefix | no | routine | `mode` (`routine`, `check_back`, `webhook`, `board`, `dm`, `check_in`) | S13 |
| `routine.frame` | user_prefix | no | routine | `routine.name`, `due_at`, `started_at`, `trigger` | S13 |
| `routine.late` | user_prefix | no | routine | `due_at`, `started_at`, `minutes_late` (rendered when at least 15) | S13 |
| `routine.check_back` | user_prefix | no | routine | `set_at`, `due_local`, `tz`, `note`, `conversation_ref` | S13 |
| `routine.reply_contract` | user_suffix | no | routine | `silent_token`, `needs_input_token`, `failure_token`, `deliver_to` | S13 |
| `precheck.triage` | side_system + side_user | no | routine | `routine.name`, `instructions`, `records` (fenced), `tz` | S8 |
| `router.channel_auto` | side_system + side_user | no | channel | `channel`, `members[]{id, option}`, `recent` (fenced), `new_message` (fenced), `min_confidence` | S9 |
| `router.engagement` | side_system + side_user | no | board | `bot`, `message` (fenced) | S9 |
| `approval.autoreview.system`, `approval.autoreview.user` | side_system, side_user | yes (append at account) | account | `tool`, `args` (fenced), `user_task`, `bot.description`, `matching_rules`, `flags{new_site, lasting_write, own_computer}` | S11 |
| `computer.role` | side_system | no | bot | `goal`, `computer.kind`, `screen_tools[]`, `bot.soul_excerpt` | S10 |
| `compaction.summarizer.system` | side_system | no | account | `max_words`, `previous_summary` | S12 |
| `compaction.handoff` | user_prefix | **yes** | platform | — | S12 |
| `learning.post_run.memory`, `learning.post_run.skill` | side_system + side_user | no | account | `transcript` (fenced), `existing_skills`, `memory` | S14 |
| `memory.upkeep` | side_system | no | account | existing upkeep variables | S14 |
| `skills.autolearn` | side_system | no | account | existing auto-learn variables | S14 |
| `teach.compile` | side_system | no | account | existing teach-compile variables | — |
| `selector.jev` | side_system | no | account | existing selector variables *(legacy slot ID for Gemini Flash `gemini-3-flash-preview` classifier, `D-107`, `CR-046`)* | — |
| `subagent.system` | side_system | no | bot | `goal`, `constraints` | S15 |
| `subagent.result_contract` | user_suffix | no | bot | — | S15 |
| `repair.json` | side_user | **yes** | platform | `validation_error`, `previous_output` (4k runes), `original` (12k runes) | S16 |

`GET /api/v1/prompt-slots` returns this catalog with each slot's stage, order, model role, levels, variable schema, output schema and default text.

### Defaults migrated verbatim (`PIPELINE-01`)

| Slot | Current source |
| --- | --- |
| `approval.autoreview.*` | `internal/policy/autoreview/review.go` |
| `router.channel_auto` | `internal/roster/channels/routing.go` |
| `compaction.summarizer.system` | `internal/agent/contextasm/compact.go` |
| `memory.upkeep` | `internal/memory/upkeep/upkeep.go` |
| `skills.autolearn` | `internal/skills/importer/autolearn.go` |
| `teach.compile` | `internal/teach/compile/prompt.md` |
| `selector.jev` | `internal/inference/selector/classifier.go` |
| `computer.role` | `internal/agent/computermode/mode.go` |
| `core.safety`, `core.soul`, `ctx.memory.*`, `ctx.skills.index`, `ctx.channel`, `ctx.tools.inventory` | the block headers in `internal/agent/contextasm/assemble.go` (`buildSystemBlocks`) |

## 4. Overrides and resolution

An override (`prompt_overrides`) targets one slot at one scope: `platform`, `account`, `bot`, `channel`, `board`, `routine` or `task`, with mode `replace`, `append`, `prepend` or `disable`. Drafts are edited freely; activation validates, bumps the version, writes an immutable `prompt_override_revisions` row and the audit row first, and emits `prompt.override.changed`. At most one active override exists per `(account, scope, slot)`.

Resolution for a run context `{account, bot, channel or board, routine, task}`:

1. Start from the catalog default.
2. Apply active overrides in order: platform, account, bot, channel or board, routine, task.
3. `replace` resets the text at that level; `prepend` and `append` accumulate; `disable` removes the slot.
4. Locked slots ignore `replace` and `disable` below platform, and `append` only where the slot's levels allow it. `core.safety` can never be disabled.
5. The resolved chain is cached per `(account, bot, scope ids, max version)` and invalidated by `prompt.override.changed`, which syncs to `hugod`.

Who may edit (AUTH-TENANCY §10): bot, channel, board, routine and task scope need `prompt:write`; account scope and any locked slot need `prompt:admin`; platform scope needs `platform:admin`.

## 5. Templates

- Go `text/template` with `Option("missingkey=error")` and the FuncMap allowlist `fence`, `truncate`, `join`, `date`, `bytes`, `default`, `upper`, `lower`, `list`. Transform helpers (`truncate`, `upper`, `lower`, `date`, `join`) preserve `Untrusted` wrappers without premature fencing so nested calls such as `{{fence (truncate .PreviousOutput 4000) "previous_output"}}` fence exactly once.
- **Mustache & flat-token alias normalization (`CR-039`):** Before AST validation and rendering, known mustache-style (`{{bot_name}}`, `{{ bot_name }}`, `{{display_name}}`, `{{user_name}}`, `{{owner_name}}`, `{{owner_email}}`, `{{org_name}}`, `{{account_name}}`, `{{tenancy_mode}}`, `{{companion_name}}`, `{{routing_mode}}`, `{{current_time}}`, `{{timezone}}`, etc.) and flat Go-style (`{{.BotName}}`, `{{.DisplayName}}`, `{{.UserName}}`, `{{.OrgName}}`, `{{.CompanionName}}`, `{{.CurrentTime}}`) aliases normalize to the slot's declared canonical dotted variable path when declared on that slot; unknown variables and unfenced untrusted variables still fail save-time AST validation (`422`). Nil map/field values coerce to typed zero values rather than emitting `<no value>`, and standing instructions (`SOUL.md` / `core.soul`) interpolate identity and clock variables across `hugod`, companion, `hugo-cloud`, routines, channels, and delegation with zero `<no value>` or unresolved `{{...}}` placeholders remaining.
- Save-time validation parses the template, walks the parse tree, rejects unknown variables, rejects any untrusted variable (including root `.`, bare `$`, local `$x`, `range`/`with` sub-dots, and chains) not wrapped as `{{ fence .x "source" }}`, rejects piped `fence` invocations (`... | fence`) and calls whose argument count is not 2 (value + source, where `source` may be a dynamic field sanitized to `[A-Za-z0-9_.:/-]{1,64}`), and renders the catalog example variables against `MaxBytes`. Validation errors return `422` problem+json naming the slot variable and the template line and column.
- At render time untrusted values are deeply wrapped as `render.Untrusted` (recursing through normalized structs, maps, and lists) and print fenced even if a validator bug lets one through. `MaxBytes` truncation preserves the closing `</untrusted_content>` tag and avoids splitting HTML entities.
- `fence` escapes `& < >`, strips control and bidi characters, and defuses forged closers and lines starting with `[From` (G9), so a peer cannot forge an envelope.

## 6. Side calls

Side-call slots declare a strict JSON output schema. A response that fails JSON parse or schema validation is re-asked once through `repair.json`; transport or context cancellation errors skip `repair.json` and fail closed immediately (cancellations do not increment consecutive failure counts). A second failure fails closed (`D-078`):

| Caller | Output | Fail-closed result |
| --- | --- | --- |
| `approval.autoreview.*` | `{"decision": "pass" or "ask", "reason"}` | `ask` |
| `router.channel_auto` | `{"bot_id", "confidence"}` | channel lead |
| `router.engagement` | `{"act": true or false}` | silence |
| `precheck.triage` | `{"important": [], "prep": []}` | keep the zero-model result |
| `learning.post_run.*` | proposal list | drop |
| `compaction.summarizer.system` | summary text with word cap | keep the uncompacted history and retry next turn |

Each side caller has a per-run budget (`HUGO_PIPELINE_SIDE_CALL_BUDGET`, default `8`) and a per-caller consecutive-failure circuit breaker (default threshold `5`, half-open probe cooldown `30s` allowing one in-flight probe after cooldown to reset the breaker on success or re-open on failure); outcomes are `ok`, `skipped`, `fallback`, `repaired`, `failed`, `circuit_open` or `budget_exhausted` (`PipelineOutcome` in OpenAPI). Side-call prompts are scrubbed for named and heuristic secrets before every model call.

## 7. Unattended runs and reply sentinels

Routine, check-back, webhook, board and DM wakes render `run_mode.unattended` plus the matching frame. `routine.reply_contract` tells the model that only its final reply leaves the run and defines three sentinels, which the settle stage maps:

| Sentinel | Result |
| --- | --- |
| `[SILENT]` | no delivery; the run record and outputs are kept (`routine_runs.reply_sentinel = silent`) |
| `NEEDS INPUT:` | a Needs-You item for the owner |
| `[RUN_FAILURE]` | the run is marked failed and the owner is notified |

## 8. Fingerprint and inspection

- `runs.prompt_pack_sha` is the sha256 over the ordered `(slot id, override versions, rendered sha256)` list (G15). A transfer resumes at the pinned pack.
- `prompt_renders` keeps per-slot metadata (placement, layers, sha256, bytes, estimated tokens, truncation, redaction count) and never the rendered text.
- `POST /api/v1/prompt-preview` accepts an optional `bot_id` (`CR-050`, `D-110`): when `bot_id` is a workspace bot ULID, it hydrates real tenant-scoped entity metadata from the store (`bots`, `accounts`, `users`, `computers`/`devices`, `channels`, `boards`, `routines`, `tasks` — populating human-readable bot `display_name` with fallback to slug/name and never raw ULID alone, owner display name/email, tenancy mode `individual` vs `member`, active companion/execution node, routing mode, and timezone); when `bot_id` is omitted, empty, or `"generic"`, it resolves platform, account, and optional non-bot scope overrides without requiring any workspace bot record and hydrates real workspace account/caller metadata alongside clean generic defaults (`Generic Assistant`, handle `generic`, default role/instructions, `normal` approval mode, `interactive` run mode, and resolved clock context). Explicit caller `sample_vars` deep-merge on top before rendering the scenario with draft overrides, redacted (`CR-039`, `CR-050`). `GET /api/v1/runs/{runId}/prompt-pack` re-renders a past run's pack at the pinned versions, redacted. Both feed the Prompt Studio and pack inspector screens (`SCREENS.md` S46).

## 9. Reference slots and gaps

S1..S16 are the reference slots from the audit; each maps to catalog rows above (column "Ref"). G1..G15 are HuGo's current gaps; the fixing ticket for each is listed in `GAP-REPORT.md` (`G-CR018-01`..`G-CR018-15`).

## 10. Multi-step execution planning & self-assessment prompts (`CR-048`, `D-109`)

Platform Pipeline & Prompts (`platform_pipeline_prompt_releases`, `CR-035`) ships immutable release `v3` (`8` stages: `pre_ai_safety`, `context_assembly`, `core_execution`, `task_planning`, `tool_policy`, `step_evaluation`, `compaction`, `reflection`) alongside preserved historical releases `v1` and `v2`. At runtime, `internal/agent/loop` injects step-scoped planning and evaluation directives into the leading `System` prompt (`plan`, `research`, `decide`, `execute`, `followup`) requesting a trailing `<hugo_assessment>{"percent_complete":0..100,"confidence_pct":0..100,"next_action":"...","stage":"..."}</hugo_assessment>` JSON envelope, parses it deterministically with fail-closed fallback, strips the assessment block before user transcript/SSE emission, and advances iterative steps until thresholds (`percent_complete == 100` and `confidence_pct >= targetConfidence`) or bounded caps are reached.

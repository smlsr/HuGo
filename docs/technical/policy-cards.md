# Policy Approval Cards (`internal/policy/cards`)

Implements ticket `POL-CARDS` (see `docs/spec/DOMAIN-FLOWS.md` F2, `docs/spec/DESIGN.md` §15, and `docs/spec/OBSERVABILITY.md`).

## Overview

`internal/policy/cards` owns the approval card lifecycle on `hugod`:

1. **`await.go`** — `Service.CreateCard` and `Service.Await` (implementing `ports.Approvals`):
   - Synthesizes a plain-language summary (`BuildSummary`) capturing recipients, target, words, account, and amount without raw JSON, scrubbing known and pattern-matched secrets.
   - Persists the open `approvals.Approval` row (`status = "open"`), emits the generated AsyncAPI `approval.requested` event, optionally saves a durable `park.Checkpoint` via `RunParker.Park`, and notifies waiting users via `PushNotifier`.
   - Blocks until a human answer arrives, the card expires via `ports.Clock` (`ErrExpired`), or the caller's context cancels (leaving the card `open` so a later answer resumes the parked run).
   - Routine and unattended runs (`origin = "routine"` or `"webhook"`) always park and wait and never auto-answer or auto-approve.
2. **`answer.go`** — `Service.Answer`, `Service.AnswerCard`, and `Service.RulesFor` (implementing `engine.RuleProvider`):
   - Rejects untrusted inputs (pages, emails, files, MCP results, bots, routines, webhooks, tainted runs, or non-human actors) with `ErrUntrustedAnswer` (HTTP 403), records an audit event, leaves the card open, and creates no grants.
   - Enforces single-answer semantics: answering an already-answered card returns `ErrAlreadyAnswered` (`code: "already_answered"`, HTTP 409) and preserves the first answer untouched.
   - Writes the hash-chained audit row **first** (fail-closed via `internal/policy/audit`); if audit persistence fails, no approval status changes, no grants or rules are written, and the run does not resume.
   - Grant scoping:
     - `allow_once`: allows only the pending call.
     - `allow_conversation`: stores an in-memory `ConversationGrant` scoped strictly to `(account_id, bot_id, conversation_id, tool, kind, target, site, recipients)` — never reaching another conversation, another bot, another target, or another tenant.
     - `allow_always`: compiles and persists a validated CEL `approvals.PolicyRule` (`scope = "user"`, `then = "allow"`) marked `granted_on_kind_card = true` when granted on a kind card (`pay`, `send`, `publish`, `delete`, `share`, `credential_change`, `account_setting`).
     - `deny`: denies without creating grants.
   - Emits `approval.answered`, records OTel metrics `hugo.approvals` (`kind`, `answer`) and `hugo.approval.wait` (`kind`), emits structured `pol.pol_cards` logs, and resumes the waiting or parked run.
3. **`localapi.go`** — `LocalAPI`:
   - Implements `ListApprovals`, `GetApproval`, and `AnswerApproval` using generated OpenAPI types from `api/gen` (`gen.Approval`, `gen.Problem`, strict request/response types) mounted at `/api/v1/approvals`, `/api/v1/approvals/{approvalId}`, and `/api/v1/approvals/{approvalId}/answer`.
   - Enforces tenant scoping (401 without account, 404 on cross-tenant access), optional Casbin authorization (`approval:read` / `approval:answer`), RFC 8288 cursor pagination, RFC 9457 `application/problem+json` errors (409 `already_answered` on double answer), `Idempotency-Key` deduplication, and `X-Hugo-Version` response headers.

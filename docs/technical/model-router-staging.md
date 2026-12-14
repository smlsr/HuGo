# Model Router & Two-Step Staged Execution (`CR-010`, `F22`)

This technical guide documents HUGO's dynamic model selection engine, natural-language routing profiles (`model_profiles`), governance ceilings (`account_model_policies`), and KMS-encrypted two-step zero-reupload staging cache (`internal/inference/stage/`).

For end-user setup instructions, see [Model Selection, Natural-Language Profiles & Governance](../user/model-selection-profiles.md).

## 1. Selection Modes & Canonical Model References

Every bot (`bots.default_selection`), conversation (`conversations.active_selection`), and `S03` composer prompt supplies a `ModelSelection` object:

| Mode | Wire Value | Resolution Behavior |
| --- | --- | --- |
| Cloud Auto | `cloud` | Delegated to `hugo-cloud` auto-routing across policy-permitted `cloud:*` models + adaptive `reasoning_effort`. |
| NL Profile | `profile` | Evaluates either a stored `profile_id` from `model_profiles` or inline `profile_text` (only when `allow_custom_profile_text = true`) using the fast classifier (`router_fast`). |
| Manual | `manual` | Pins an explicit canonical `model_ref` strictly namespaced as **`cloud:<provider>/<model>`** (metered via Bifrost) or **`local:<engine>/<model>`** (paired `hugod` BYOK or local Ollama/vLLM/MLX/ACP). |

**Governance Ceiling & Precedence (`account_model_policies`):**
Strictest wins across account default, role override, and bot override → per-prompt composer selection → `conversations.active_selection` → `bots.default_selection` → `mode: cloud`.

- **`cloud_auto_only` (Auto Lockdown):** Users cannot pick profiles or manual models. Both `hugo-cloud` and synced local `hugod` reject non-`cloud` requests with `403 model_policy_violation` and write a hash-chained `audit_events` row.
- **`profile_locked`:** Enforces the org's `locked_profile_id` on every turn.
- **`curated`:** Filters `(cloud:* ∪ local:*)` candidates by `allowed_modes`, `allow_custom_profile_text`, `allow_local_byok`, `allowed_cloud_models`, `allowed_local_providers`, `max_reasoning_effort`, and `max_cost_tier`.

## 2. Two-Step Zero-Reupload Staged Execution (`F22`)

```mermaid
sequenceDiagram
  autonumber
  participant Client as Client (Web / Flutter / hugod)
  participant Cloud as hugo-cloud (Selector + Policy)
  participant Router as router_fast (Bifrost, 800ms)
  participant Redis as Redis Stage (KMS_KEY_DATA, 120s TTL)
  participant Local as Local hugod (BYOK / Ollama)

  Client->>Cloud: Step 1: select {conversation_id?, selection, prompt_payload?, local_candidates[], stage_prompt?}
  Cloud->>Cloud: Enforce Casbin (403), tenant isolation (404), account_model_policies (403 model_policy_violation)
  Cloud->>Router: Trusted profile.instructions + delimited truncated untrusted task_excerpt + metadata (zero secrets)
  Router-->>Cloud: {target, reasoning_effort, complexity, rationale_short} (or fallback_heuristic on timeout/error)
  Cloud->>Cloud: Re-validate output against policy ceiling

  alt Target resolves to cloud:*
    Cloud->>Redis: KMS-envelope-encrypt prompt_payload (AAD: account,conv,actor,selection; <= 1 MiB)
    Cloud-->>Client: {conversation_id, selection_id, target: "cloud:...", staged: true, expires_at}
    Client->>Cloud: Step 2A: POST /api/v1/conversations/{conversationId}/messages {selection_id}
    Cloud->>Redis: Atomic Lua compare-and-delete (verify caller tuple; fail closed 404/410 without burning on mismatch)
    Cloud->>Cloud: Decrypt under AAD, pin (resolved_model, reasoning_effort, selection_id) on run, dispatch Bifrost
  else Target resolves to local:*
    Cloud-->>Client: {conversation_id, selection_id, target: "local:...", staged: false} (zero prompt stored in Redis)
    Client->>Local: Step 2B: Execute directly on hugod (BYOK keys never leave host; billed_cost_micros = 0)
    Local->>Cloud: Sync run/messages + local_usage_events (hosted_by = byok | local)
  end
```

### Security & Reliability Invariants

1. **Envelope encryption & caller binding (`internal/inference/stage/crypto.go`):** Staged payloads are AES-256-GCM encrypted with a per-entry DEK wrapped under `KMS_KEY_DATA` with AAD `(account_id, conversation_id, actor_id, selection_id)` and capped at `INFERENCE_STAGE_MAX_BYTES = 1 MiB` (large attachments remain SHA-256 `BlobRef`s via `POST /api/v1/blobs/uploads`).
2. **Atomic single-use consumption:** Redis Lua compare-and-delete verifies the caller tuple before deleting key `hugo:stage:sel:<account_id>:<selection_id>` (TTL `INFERENCE_STAGE_TTL_SECONDS = 120s`). A mismatched caller fails closed (`404`/`410`) without consuming the legitimate caller's entry. Expired/consumed IDs return `410 stage_expired` / `410 stage_already_consumed`, triggering one transparent client retry.
3. **Zero cloud staging for local targets:** When Step 1 resolves `local:<model>`, `hugo-cloud` writes only a non-content `model_selection_receipts` row (`staged: false`) and never caches the prompt body in Redis.
4. **Prompt-injection & taint isolation (`F2`):** `task_excerpt` is strictly delimited as untrusted input and stripped of secrets before calling `router_fast`. Tainted runs (`tainted = true`) can never modify `model_profiles`, `account_model_policies`, or mid-run model selections; parked runs keep their pinned `(resolved_model, reasoning_effort)`.
5. **Deterministic fallback & metering (`CR-012`):** Any classifier timeout (`INFERENCE_ROUTER_TIMEOUT_MS = 800`), error, or out-of-policy model choice falls back deterministically to `fallback_heuristic`. Every router invocation meters in-process via `internal/billing/meter` (`kind = router`, `call_kind = router`, `model = hugo/router-fast`, `hosted_by = hugo_cloud`, key `router:<selection_id>`).

## 3. Related Contracts & Seed Fixtures

- **OpenAPI endpoints:** `GET /api/v1/inference/models`, `POST /api/v1/inference/chat/completions`, `POST /api/v1/inference/responses`, `POST /api/v1/inference/embeddings`, `POST /api/v1/conversations/{conversationId}/messages`, `GET /api/v1/runs/{runId}/usage` (all validated in `api/openapi/hugo.v1.yaml`; selection headers `X-Hugo-Selection`, `X-Hugo-Selection-Id`, `X-Hugo-Call-Kind`, `X-Hugo-Run`, `X-Hugo-Root-Run`, `X-Hugo-Bot`, `X-Hugo-Conversation`).
- **Database migrations:** `db/migrations/0016_model_profiles_and_selection_policy.sql` (cloud Postgres), `db/migrations/0030_three_tier_inference_byok.sql` (three-tier inference & BYOK), and `db/migrations/bot/0006_local_model_profiles.sql` (local `hugod` SQLite).
- **Seed fixtures:** `seed/manifests/185-model-profiles.yaml` (`acme` curated governance + 3 profiles; `globex` Auto Lockdown) and `seed/manifests/295-inference-tiers.yaml` (`acme` & `globex` Org inference config, Team BYOK keys, and User personal BYOK keys/models).
- **CLI inspection:** Use `hugo --cloud https://hugo.localtest.me chat atlas "Analyze this diff"` or inspect runs with `hugo runs show <run-id> --json`.

## 4. Three-Tier Inference & Strict Cloud Bifrost Boundary (`CR-031`)

| Tier | Model Ref Prefix | Credential Owner | Routing Plane | Enforced Guard |
| --- | --- | --- | --- | --- |
| Tier 1: HuGo Inference Service | `cloud:<provider>/<model>` or `hugo/*` | Platform (`platform_bifrost`) | `cloud_bifrost` (ONLY tier allowed on Cloud Bifrost) | `internal/cloud/inference/proxy` rejects BYOK prefixes, BYOK headers/body fields, and `direct_provider` with `422` (`0` Bifrost hits); enforces Org Admin `EvaluateOrgInferenceAccess` (`403` when disabled) |
| Tier 2: Team / Org BYOK | `team_byok:<provider>/<model>` | Organization (`team_byok_keys`) | `direct_provider` (never Cloud Bifrost) | `accounts.kind == "org"` guard (`403 team_inference_org_required` for personal accounts); Casbin `team_inference:{read,admin}`; write-only KMS envelope vault |
| Tier 3: User Personal BYOK | `personal_byok:<provider>/<model>` | User (`user_byok_keys`, `user_byok_models`) | `direct_provider` (never Cloud Bifrost) | Strict `(account_id, user_id)` isolation; Casbin `user_byok:{read,write}`; write-only KMS envelope vault; `internal/engine/byokdispatch` dispatches direct-to-provider via `ports.Driver` |

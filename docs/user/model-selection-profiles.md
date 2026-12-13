# Model Selection, Natural-Language Profiles & Governance (`CR-010`)

HUGO lets you control which model executes every turn — from zero-config cloud auto-routing to plain-English routing profiles and explicit `cloud:` / `local:` model picks — while giving workspace admins enforceable governance ceilings up to full **Auto Lockdown (`cloud_auto_only`)**.

## Three Selection Modes in `S03 Chat`

Click `model-selector-pill` in the `S03 Chat` composer (`/bots/:botId/c/:conversationId`) to switch between the three modes:

1. **`CLOUD` (`model-mode-cloud`):** Delegates model selection and adaptive reasoning effort to `hugo-cloud` auto-routing across permitted `cloud:*` models. Works out of the box with zero provider API keys.
2. **`PROFILE` (`model-mode-profile`):** Routes each prompt using natural-language instructions — either a saved profile from `S38` (`model-profile-pick`) or ad-hoc text typed inline (`model-profile-custom-input`, when `allow_custom_profile_text` is enabled). Example instructions:
   - *"Use NEON model adjusting thinking based on complexity."*
   - *"Use haiku for easy questions, neon for medium-large coding, and opus for hard architecture tasks."*
   - Click `model-profile-save-inline` to save an ad-hoc profile for reuse.
3. **`MANUAL` (`model-mode-manual`):** Opens the searchable picker (`model-manual-pick`) strictly namespaced into two scopes, plus optional reasoning effort (`model-effort-pick`):
   - **`cloud:<provider>/<model>`** — Platform-managed HUGO Inference routed through Bifrost (metered against workspace credits; for example `cloud:hugo/fast`, `cloud:xai/grok-4`).
   - **`local:<engine>/<model>`** — Executed directly on your paired `hugod` host using your local BYOK keys or local Ollama/vLLM/MLX/ACP runtime (`$0` cloud charge; BYOK keys never leave your device).

## Managing Profiles & Testing Routing in `S38`

Navigate to `S38 Model Profiles & Governance` (`/models/profiles`, or click `model-manage-profiles` from `S03` or `models-profiles-tab` from `S17`):

- **Scopes (`profile-scope-pick`):** Create profiles scoped to `user` (personal), `bot` (shared default for one bot), or `account` (workspace-wide; requires `model_profile:admin`).
- **Seeded Acme Profiles:** `Adaptive NEON` (account default), `Tiered Haiku / NEON / Opus` (account shared), and `Atlas Deep Coding` (bot `atlas`).
- **Dry-Run Preview (`profile-test-run`):** Enter a sample prompt to see which `cloud:` or `local:` target, `reasoning_effort`, complexity tier, and short rationale the fast classifier (`router_fast`) picks before saving (`profile-save`).
- **Safe Deletion (`profile-delete`):** Profiles referenced by an active `profile_locked` org policy cannot be deleted until unlocked (`409` conflict notice).

## How Two-Step Staged Execution (`F22`) Works

When you send a prompt under `CLOUD` or `PROFILE` mode with local candidates available, HUGO avoids uploading large prompts twice:

1. **Pre-flight Route & Stage:** The client sends the selection and prompt metadata to `hugo-cloud` (`router_fast`, 800 ms budget with deterministic `fallback_heuristic`).
2. **Cloud target (`cloud:*`):** `hugo-cloud` envelope-encrypts the prompt under `KMS_KEY_DATA` into a short-lived single-use Redis stage entry (120 s TTL, atomic caller-bound Lua consumption) and returns a `selection_id`. Step 2 executes the run referencing `selection_id` alone — zero prompt re-upload.
3. **Local target (`local:*`):** `hugo-cloud` never stages the prompt body in Redis (`staged: false`). Your paired `hugod` executes the turn locally using local credentials/engines and syncs only the conversation result and `$0`-billed local usage telemetry.

## Admin Governance & `cloud_auto_only` Auto Lockdown

Workspace `owner` and `admin` users (holding `model_policy:admin`) configure governance ceilings on `/portal/model-governance` (`S38`):

| Lock Mode (`policy-lock-mode-pick`) | Behavior for Users |
| --- | --- |
| `unrestricted` | All three modes (`CLOUD`, `PROFILE`, `MANUAL`), custom profile text, and local BYOK permitted. |
| `curated` | Admins filter `allowed_modes`, `allow_custom_profile_text` (`policy-allow-custom-toggle`), `allow_local_byok` (`policy-allow-local-toggle`), `allowed_cloud_models`, `allowed_local_providers`, `max_reasoning_effort`, and `max_cost_tier` (seeded default for `acme`). |
| `profile_locked` | Every turn must use the mandatory `locked_profile_id` (`policy-locked-profile-pick`). |
| `cloud_auto_only` (**Auto Lockdown**) | Users have zero manual or profile choice. `S03` displays a read-only `CLOUD (Managed)` badge, `bot-selection-default` is disabled, and both `hugo-cloud` and synced local `hugod` reject any non-`cloud` request with `403 model_policy_violation` + an audit row (seeded on `globex`). |

**Precedence (strictest wins):** Account / role / bot `account_model_policies` ceiling → per-prompt composer selection → conversation active selection → bot default selection (`S05` `bot-selection-default`) → `mode: cloud`.

## Three-Tier Inference & BYOK (`CR-031`)

HUGO separates inference into three explicit tiers with a strict routing boundary:

1. **Tier 1 — Platform (HuGo Inference Service, `/admin/platform/bifrost` & `/platform/bifrost`):** Managed by Platform Admins. **Only HuGo Inference routes through Cloud Bifrost**, using platform-owned upstream provider credentials (including Vertex AI ADC vs. Google AI Studio mode) and metered against usage credits.
2. **Tier 2 — Team / Organization (`/portal/team-inference`, `S52`):** Available exclusively to Organization accounts (`accounts.kind = "org"`). Org Admins control whether Team/Org Token credits are enabled, set monthly budgets, vault write-only **Team BYOK** provider keys, and toggle which HuGo Inference and Team BYOK models Org members may use. Team BYOK routes **directly to the upstream provider** and never enters Cloud Bifrost.
3. **Tier 3 — User Personal BYOK & Models (`/settings/models`, `S53`):** Every authenticated user can vault write-only personal provider keys (isolated per `(account_id, user_id)`), register custom personal models (`personal_byok:<provider>/<model>`), and browse all three tiers of selectable models (`GET /api/v1/me/available-models`). Personal BYOK routes **directly to the upstream provider** and never enters Cloud Bifrost.

For architecture and staging implementation details, see [Model Router & Two-Step Staged Execution](../technical/model-router-staging.md).

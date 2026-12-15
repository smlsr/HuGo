# Runbook: Inference Outage

- **Audience:** Operators and on-call engineers
- **Scope:** Diagnosing and mitigating outages across `hugo-bifrost`, Google Vertex AI, Google AI Studio, Anthropic, OpenAI, xAI Grok, and `INFER-PROXY`
- **Related specs:** [`docs/spec/INFRA.md`](../spec/INFRA.md), [`docs/spec/DOMAIN-FLOWS.md`](../spec/DOMAIN-FLOWS.md) (F10, F22, F29), [`docs/spec/SCREENS.md`](../spec/SCREENS.md) (`S21`, `S43`)

## Triage Checklist

1. **Check fleet and Bifrost health:**
   - Inspect `S21 System Health & Build Versions` (`/health`) row `health-row-hugo-bifrost` and `GET /api/v1/healthz?all=true`.
   - Open `S43 Platform Bifrost` (`/admin/platform/bifrost`) or query `GET /api/v1/platform/bifrost/status` to inspect provider pool health and circuit-breaker state.
   - Locally, verify `/_shim/bifrost/healthz` and run `make ready` (`bifrost-healthz` and `bifrost` checks).
2. **Distinguish gateway failure vs. upstream provider failure vs. IAM/terms failure:**
   - **HTTP 401 from Bifrost:** `BIFROST_ADMIN_KEY` or per-account virtual key (`x-bf-vk`) mismatch. Locally, re-run `make bifrost-bootstrap`. In cloud, verify `hugo-bifrost-admin-key` in Secret Manager (`make ready ENV="$ENV"`).
   - **HTTP 403 / `PERMISSION_DENIED` on Vertex AI:** Confirm `hugo-<env>-bifrost` Workload Identity holds `roles/aiplatform.user` (`scripts/ready.d/60-vertex.sh`) and run `make doctor ENV="$ENV"` to list any `needs_terms` Vertex AI models requiring Model Garden acceptance.
   - **HTTP 404 on Vertex AI Gemini models:** Live Gemini 3.x / 4.x text models (`gemini-3-flash-preview`, `gemini-3.1-flash-lite`, `gemini-3.5-flash`, `gemini-3.1-pro-preview`) run on Vertex AI `locations/global` (`aiplatform.googleapis.com`), whereas regional-only embedding and media models (`gemini-embedding-001`, `imagen-*`, `veo-*`, `chirp-*`) run on `us-central1` and retired Gemini 2.0/2.5 text models return 404 everywhere (`CR-046`, `D-108`). Ensure `VERTEX_REGIONS=global,us-central1` is rendered (`make vertex ENV="$ENV"`) so `vertex-global` handles Gemini 3.x/4.x at `weight: 1.0` and `vertex-us-central1` handles regional models.
   - **HTTP 402 `budget_exceeded` or insufficient credits:** Tenant account hit its `usage_budgets` hard stop or zero `credit_balances` (expected for `globex` in demo seed; check `S23`).
   - **HTTP 429 / 502 / 503 from one upstream provider (e.g., Anthropic, OpenAI, xAI, Vertex):** Upstream rate limit or outage; shift routing or fail over.

## Mitigation Procedures

### A. Test and Switch Platform Gemini Backend (`google_vertex` ↔ `google_ai_studio`)

1. Open `S43 Platform Bifrost` (`/admin/platform/bifrost`).
2. Click `bifrost-provider-test` (`POST /api/v1/platform/bifrost/providers/{providerId}/test`) on the degraded provider to confirm connectivity.
3. Switch Gemini backend mode using `bifrost-google-mode-pick` (`google_vertex` via ADC/Workload Identity vs. `google_ai_studio` via platform API key) and click `bifrost-config-validate`.
4. Apply with `bifrost-reload` (`POST /api/v1/platform/bifrost/reload`); if hot reload is unavailable, trigger `bifrost-restart` (`POST /api/v1/platform/bifrost/restart`), which verifies post-restart `/healthz` automatically.

### B. Re-render Vertex Config in Cloud

```bash
make vertex ENV="$ENV"
make bifrost-render ENV="$ENV"
```

### C. Fast Classifier (`router_fast` & `/api/v1/inference/jev/decide`) Degradation (`CR-010`, `CR-044`, `CR-046`)

If `INFERENCE_ROUTER_MODEL` exceeds `INFERENCE_ROUTER_TIMEOUT_MS` (800 ms on `F22`) or Cloud Bifrost's Gemini Flash classifier (`vertex/gemini-3-flash-preview`, bounded `12s` timeout on `/api/v1/inference/jev/decide`) returns errors, routing automatically degrades to deterministic `fallback_heuristic` / `AnalyzePrompt` within the account's policy ceiling with zero `WARN`/`ERROR` logs — no manual intervention is needed to keep chats flowing.

### D. Local BYOK / Local Engine Continuity

Accounts with `allow_local_byok: true` continue running `local:<engine>/<model>` turns directly on paired `hugod` hosts (Ollama/vLLM/MLX or local BYOK keys) without traversing Bifrost, metered at `$0` cloud charge (`hosted_by = byok | local`).

## Post-Incident Verification

```bash
make ready ENV="$ENV"
make verify-clean-logs ENV="$ENV"
```

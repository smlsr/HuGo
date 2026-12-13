# ADR-003: Bifrost as the Platform LLM Inference Gateway

- **Status:** Accepted
- **Date:** 2026-04-01
- **Spec references:** [`docs/spec/INFRA.md`](../spec/INFRA.md), [`docs/spec/DOMAIN-FLOWS.md`](../spec/DOMAIN-FLOWS.md) (F10, F22, F29), [`docs/spec/VERSIONING.md`](../spec/VERSIONING.md)

## Context

HUGO must provide keyless, turnkey HUGO Inference (`cloud:<provider>/<model>`) across multiple upstream LLM providers (Google Vertex AI / AI Studio, Anthropic, OpenAI, xAI Grok, and local `hugo-fakes` in non-prod) with per-account virtual keys, rate limits, fallback routing, circuit breaking, and strict separation from tenant BYOK keys. At the same time, HUGO must stamp every process with the 5-part build version and never expose gateway admin routes to the public edge.

## Decision

Adopt **Bifrost** (`maximhq/bifrost:v2.9.0`, packaged in `deploy/docker/bifrost.Dockerfile`) as the sole platform-managed inference router behind `hugo-cloud-api`'s inference proxy (`INFER-PROXY`), wrapped with HUGO's stamped `hugo-healthshim` sidecar.

Key invariants:

1. **Internal-only surface:** Bifrost binds strictly to `127.0.0.1:8081` inside the container while `hugo-healthshim` serves `:8080` on the internal network (`hugo_default` locally, ClusterIP in GKE). Caddy and GKE Gateway never expose Bifrost admin or `/v1/*` routes directly; only `/_shim/bifrost/healthz` is locally routed for fleet health.
2. **Mandatory virtual keys:** `governance.is_vk_mandatory: true` and `client.allow_direct_keys: false` enforce per-account virtual keys (`x-bf-vk`) managed by `hugo-cloud-api`. Requests without a valid virtual key fail with HTTP `401`.
3. **Strict Cloud vs. BYOK/Local separation (`CR-012`, `CR-014`):** Platform-owned provider credentials (Vertex AI via Workload Identity `roles/aiplatform.user` or platform Google AI Studio / xAI / Anthropic / OpenAI secrets) live exclusively in Bifrost and Platform Admin (`S43`). Tenant BYOK keys and local Ollama/vLLM/MLX engines run on paired `hugod` or isolated tenant paths (`hosted_by = byok | local`, `$0` cloud charge) and never enter the Bifrost platform pool.
4. **Build version stamping:** `hugo-healthshim` stamps `X-Hugo-Version` and `X-Hugo-Commit` on `/healthz`, ensuring `hugo-bifrost` participates in fleet version parity (`GET /api/v1/healthz?all=true`) with zero upstream fork.

## Consequences

- **Positive:** Unified OpenAI-compatible inference proxy, provider circuit breaking, Vertex AI ADC authentication without static JSON keys, and supervised reload/restart through `S43 Platform Bifrost`.
- **Positive:** Deterministic non-prod verification by pointing Bifrost at `http://hugo-fakes:8080/fake/llm` (`fake-fast`, `fake-smart`, `fake-router-fast`).
- **Trade-off:** Requires keeping `deploy/bifrost/config.tmpl.json`, `scripts/cloud/bifrost_render.sh`, and `scripts/stack/bifrost_bootstrap.sh` aligned with upstream Bifrost configuration schemas.

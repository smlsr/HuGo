# Architecture Decision Records (ADRs)

This directory captures the foundational architectural decisions behind HUGO. Each ADR records the context, the chosen architecture, trade-offs, and verifiable invariants aligned with the living specification under `docs/spec/`.

| ADR | Title | Status | Related Spec |
| --- | --- | --- | --- |
| [ADR-001](001-flutter-client.md) | Flutter as the Unified Desktop and Mobile Client | Accepted | [FRONTEND.md](../spec/FRONTEND.md), [SCREENS.md](../spec/SCREENS.md) |
| [ADR-002](002-gke-autopilot-cloud-runtime.md) | GKE Autopilot for the HUGO Cloud Runtime | Accepted | [INFRA.md](../spec/INFRA.md), [CICD.md](../spec/CICD.md) |
| [ADR-003](003-bifrost-llm-gateway.md) | Bifrost as the Platform LLM Inference Gateway | Accepted | [INFRA.md](../spec/INFRA.md), [DOMAIN-FLOWS.md](../spec/DOMAIN-FLOWS.md) |
| [ADR-004](004-dual-schedulers.md) | Dual Routine Schedulers (Cloud Postgres + Local `hugod` SQLite) | Accepted | [DOMAIN-FLOWS.md](../spec/DOMAIN-FLOWS.md), [SCHEMA.md](../spec/SCHEMA.md) |
| [ADR-005](005-cloud-mcp-gateway.md) | Cloud MCP Gateway for Remote OAuth and Managed Browser MCP | Accepted | [EXTENSIONS.md](../spec/EXTENSIONS.md), [DOMAIN-FLOWS.md](../spec/DOMAIN-FLOWS.md) |
| [ADR-006](006-five-part-versioning.md) | Single 5-Part Build Version (`Major.Minor.Rel.Build.Hash`) | Accepted | [VERSIONING.md](../spec/VERSIONING.md), [CICD.md](../spec/CICD.md) |

See also the [Technical Reference](../technical/README.md), [Developer Guide](../developer/README.md), and [Operator Handbook](../operator/README.md).

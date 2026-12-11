# INPUT DIFF

Inputs: (1) the conversation, (2) `DESIGN.md` — the full product and engineering spec exported from the Claude doc on 2026-12-10 (kept verbatim), (3) the build-pack request, (4) the owner's standing engineering rules. No earlier pack and no attachments.

| Area | DESIGN.md | This pack |
| --- | --- | --- |
| API prefix | `/v1` | `/api/v1` (C-1) |
| Telemetry backend | OTLP, backend left open | Collector → Google Cloud; no Datadog |
| CI and deploy | "signed images, staged rollout" | Local-first CI, sharded fast path, slow path off the merge path, deploy on demand by build id or hash, releases as ticket groups (CICD.md) |
| Install | Terraform named | One gcloud bootstrap, then Terraform + Helm + scripts; `ready.json` contract |
| Cloud runtime | "Cloud Run or GKE" | GKE Autopilot (A-02) |
| Build plan | 32 epics, waves, 674-ticket minimum | 275 tickets at the 16 h cap, gates G0 → G-SEED → G-API → G-VERIFY |
| Auth | ssokit + Casbin named | Full host side, matrix, policy.csv, SCIM |
| Versioning | 5-part named | VERSIONING.md in full with fleet registry for HUGO |
| Seed and verification | one line | SEED.md, VERIFICATION.md, test plan folder |
| Features lost | — | none; deferred items listed in 00-FREEZE |

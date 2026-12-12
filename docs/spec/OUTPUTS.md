# OUTPUTS

Each artifact is a rendering of one source; none is hand-maintained.

| Output | Source | Produced by |
| --- | --- | --- |
| Go server interfaces, TS and Dart clients | `api/openapi/` | `make gen` |
| Event types | `api/asyncapi/events.v1.yaml` | `make gen` |
| `casbin_rule` p rows, matrix test | AUTH-TENANCY matrix / `policy.csv` | migration, `go generate` |
| Demo data | `seed/manifests/` | `make seed` |
| `dist/build.json`, image digests, `release.json` | commit + `VERSION` | `make build`, `make images` |
| `ready.json` | `scripts/ready.d/` | `make ready` |
| `verification/report.{json,html}` | `tests/plan/cases/**`, Playwright, harness | `make verify` |
| `tests/plan/results/<version>/summary.json` | all facets | `make test-all` |
| `gates/G*.json` | gate scripts | `scripts/gates/*.sh` |
| Release notes, `releases/R*.lock.json` | pack ticket `releaseNotes`, merged PR trailers | `make release-notes`, `make release-cut` |
| `vertex-models.json`, Bifrost config | Vertex publisher list | `scripts/cloud/vertex_models.sh` |
| Bot export file, plugin bundle + signature | bot config; plugin folder | `exportBot`; `hugo plugin pack` |
| Audit export (CSV / JSON / NDJSON) | `audit_events` | `exportAuditEvents` (`internal/cloud/api/audit`, `API-AUDIT`) |

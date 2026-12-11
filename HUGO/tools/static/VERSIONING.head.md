# Versioning, Build Info, Fleet Health and the System Health Page

Normative for HUGO (rule 17). Product slug `hugo`, header prefix `X-Hugo-Version` / `X-Hugo-Commit`, base version in the root `VERSION` file (`0.1.0`). This standard replaces every other version scheme in the inputs (the 3-part SemVer and "version" fields mentioned in DESIGN.md section 19 are superseded; see 00-FREEZE.md C-4). Sections V1 to V7 are normative, V8 is reference code, V9 lists tests, V10 lists mistakes to avoid.

## HUGO adaptation

**Versioning happens on `make build`** (INF-MAKE-BUILD): every local and CI build stamps the 5-part string; `make images` builds once per commit and pushes by digest; `make deploy ENV=<env> REL=<build number | short hash | 5-part version | latest>` deploys already-built digests and never rebuilds (CICD.md).

**Fleet target registry (V4) for HUGO**

| Service | Program | Module | Kind | Optional |
| --- | --- | --- | --- | --- |
| `hugo-cloud-api` | Platform | API | gateway | no (self) |
| `hugo-cloud-hub` | Platform | TUNNEL | worker | no |
| `hugo-cloud-scheduler` | Platform | SCHEDULER | worker | no |
| `hugo-cloud-worker` | Platform | WORKER | worker | no |
| `hugo-web` | Clients | WEB | gateway | no |
| `hugo-bifrost` | AI | GATEWAY | engine | no (healthshim) |
| `hugo-otel-collector` | Platform | TELEMETRY | worker | yes (healthshim) |
| `hugo-fakes` | Test | FAKES | worker | yes (non-prod only) |
| `computer-image` | Content | COMPUTER | corpus | no (computed from the image manifest `bundle.json`) |
| `plugins-bundle` | Content | PLUGINS | corpus | yes (first-party plugins manifest) |

Heartbeat agents (second section, not probed): every linked device (`hugod` on hosts and companions) and every running companion's `hugo-boxd`, from their last tunnel heartbeat (`ok` under 60 s).

**Decision D-V6 (V10 item 6):** heartbeat agents are **excluded** from `totalServices`, `upServices` and `matchedServices`. The page shows them in the second table body only; card 2 counts probed services only. Both the prober (INF-FLEET) and the page (FL-HEALTH, WEB-HEALTH) follow this one rule.

**Content card (V5 card 3) for HUGO:** title "Computer Image, Plugins & Schema"; value = computer image 5-part version; subtitle `Plugins bundle <shortHash> · Schema v<migration version> · Built <buildDate>`. i18n key `card.corpus` uses that title.

**Telemetry note:** VER-011 says Datadog picks up `service.version`. HUGO has no Datadog; the collector exports to Google Cloud Monitoring, Trace and Logging (OBSERVABILITY.md). `hugo_fleet_version_match` is the Prometheus-style name of the OTel gauge `hugo.fleet.version_match`.

**Flutter client:** the thick app is stamped with `--dart-define` values from `scripts/buildinfo.sh --json` (INF-FLUTTER-WORKSPACE) and follows the same composition rule and footer behaviour as V2.3 and V8.8.

---

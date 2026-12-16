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
| `hugo-healthshim` | Platform | HEALTHSHIM | sidecar | yes (third-party image sidecar; standalone `/health` row `health-row-hugo-healthshim`) |
| `hugo-fakes` | Test | FAKES | worker | yes (non-prod only) |
| `hugo-boxd` | Computer | BOX | agent | yes (probed when configured via `FLEET_ENDPOINTS`; `/health` row `health-row-hugo-boxd`) |
| `computer-image` | Content | COMPUTER | corpus | no (computed from the image manifest `bundle.json`) |
| `plugins-bundle` | Content | PLUGINS | corpus | yes (first-party plugins manifest) |

Heartbeat agents (second section, not probed): every linked device (`hugod` on hosts and companions) and every running companion's `hugo-boxd`, from their last tunnel heartbeat (`ok` under 60 s).

**Decision D-V6 (V10 item 6):** heartbeat agents are **excluded** from `totalServices`, `upServices` and `matchedServices`. The page shows them in the second table body only; card 2 counts probed services only. Both the prober (INF-FLEET) and the page (FL-HEALTH, WEB-HEALTH) follow this one rule.

**Content card (V5 card 3) for HUGO:** title "Computer Image, Plugins & Schema"; value = computer image 5-part version; subtitle `Plugins bundle <shortHash> · Schema v<migration version> · Built <buildDate>`. i18n key `card.corpus` uses that title.

**Telemetry note:** VER-011 says Datadog picks up `service.version`. HUGO has no Datadog; the collector exports to Google Cloud Monitoring, Trace and Logging (OBSERVABILITY.md). `hugo_fleet_version_match` is the Prometheus-style name of the OTel gauge `hugo.fleet.version_match`.

**Web workspace (`hugo-web`, INF-WEB-WORKSPACE):** `apps/web/vite.config.ts` imports `../../tooling/buildinfo.mjs` and injects `globalThis.__UI_BUILD_INFO__`, `globalThis.__HUGO_BUILD_INFO__`, and `import.meta.env.VITE_HUGO_*` via Vite `define`. `apps/web/src/lib/buildinfo.ts` holds HUGO's 10-target `FLEET_TARGETS` registry (including `hugo-web`), `UI_BUILD_INFO`, `resolveUiBuildInfo`, `formatUptime`, `fetchFleetHealth`, `unreachableFleetReport`, and `fetchWebHealth` / `mergeWebHealthIntoReport` (see `D-007`). `deploy/docker/web.Dockerfile` enforces `test "$(scripts/buildinfo.sh --version)" = "$VERSION"`, stamps OCI labels (`org.opencontainers.image.version`, `.revision`, `.created`), and runs `nginx:1.27-alpine` on port `8080` with `deploy/docker/web-entrypoint.sh` serving the Vite SPA (`/`, `/health`) and `/healthz` (`access_log off;` per `CR-052`, `GET`/`HEAD` 200 JSON + `405` problem+json for other methods, `X-Hugo-Version`, `X-Hugo-Commit`, `Cache-Control: no-store`).

**Browser extension (`apps/extension`, EXT-SHELL):** `apps/extension/wxt.config.ts` imports `../../tooling/buildinfo.mjs` to stamp the Manifest V3 numeric `version` (`Major.Minor.Rel[.Build]`), the 5-part `version_name` (`Major.Minor.Rel.Build.Hash`), and Vite `define` (`__UI_BUILD_INFO__`, `__HUGO_BUILD_INFO__`, `VITE_HUGO_*`). `apps/extension/src/core/buildinfo.ts` resolves the stamped version at runtime without hard-coding, `apps/extension/src/core/popup.tsx` renders `v<version>` with `data-testid="ui-version"` linking to `/health`, and `cmd/hugod/nativehost.go` stamps `buildinfo.FullVersion()` / `buildinfo.ShortHash()` on native messaging host `ping` responses and `ext.ext_shell` logs.

**Flutter client:** `apps/hugo_app/tool/buildinfo.dart` executes `scripts/buildinfo.sh --json` and emits `--dart-define` flags (`HUGO_VERSION`, `HUGO_BASE_VERSION`, `HUGO_BUILD`, `HUGO_COMMIT`, `HUGO_SHORT_HASH`, `HUGO_BUILD_DATE`) plus `--build-name` / `--build-number` for `make app-build` (INF-FLUTTER-WORKSPACE). `apps/hugo_app/lib/platform/build_info.dart` (`UiBuildInfo.fromEnvironment()` / `UiBuildInfo.resolve(...)`) follows the same 5-part passthrough, 3-part/`dev` composition, and unstamped `0.0.0.0.dev` rule as V2.3 and V8.7, and `apps/hugo_app/lib/app/version_footer.dart` renders `v<version>` with `Key('ui-version')` on every screen (linking to `/health`).

**`hugo-fakes` process (non-prod only, INF-FAKES-LLM):** `cmd/hugo-fakes` serves `buildinfo.Handler("hugo-fakes")` at `/healthz` (and `/fake/healthz`, exposed externally via `/_shim/fakes/healthz`), prints `buildinfo.FullVersion()` on `--version`/`version`, refuses to start when `HUGO_ENV=prod|production`, and builds via `deploy/docker/fakes.Dockerfile` with `VERSION`/`BUILD_NUMBER`/`COMMIT_HASH`/`BUILD_DATE` build args, the `test "$(./scripts/buildinfo.sh --version)" = "$VERSION"` assert, and OCI labels. It corresponds to the optional `hugo-fakes` fleet row (`Test | FAKES | worker | yes (non-prod only)`) and `health-row-hugo-fakes` on `/health`.

**`hugo-bifrost` process (INF-COMPOSE-BIFROST):** `deploy/docker/bifrost.Dockerfile` wraps pinned upstream `maximhq/bifrost:v2.9.0` (bound strictly to loopback `127.0.0.1:8081` with `ENV APP_HOST=127.0.0.1 APP_PORT=8081 LISTEN=:8080` and `PORT` unset in the Bifrost child process) with the stamped `hugo-healthshim` sidecar (`:8080`, honoring `LISTEN_ADDR` > `PORT` > `LISTEN`, `SERVICE_NAME=hugo-bifrost`, `UPSTREAM_HEALTH_URL=http://127.0.0.1:8081/health`), enforcing the strict 5-part `VERSION` + `test "$(./scripts/buildinfo.sh --version)" = "$VERSION"` build assert, stamping OCI labels (`org.opencontainers.image.version`, `.revision`, `.created`), supporting `--version`/`--healthcheck` via `deploy/compose/bifrost/entrypoint.sh`, and serving `GET /_shim/bifrost/healthz` (`X-Hugo-Version`, `X-Hugo-Commit`, `Cache-Control: no-store`). It maps to the required `hugo-bifrost` fleet row (`AI | GATEWAY | engine | no (healthshim)`) and `health-row-hugo-bifrost` on `/health`.

**`hugo-otel-collector` process (INF-COMPOSE-OTEL / INF-TF-OTEL):** `deploy/docker/otel.Dockerfile` packages `otel/opentelemetry-collector-contrib:0.123.0` alongside the stamped `hugo-healthshim` binary (`:8080`, `SERVICE_NAME=hugo-otel-collector`, `UPSTREAM_HEALTH_URL=http://127.0.0.1:13133/`), enforcing `test "$(./scripts/buildinfo.sh --version)" = "$VERSION"` and OCI labels. Locally it runs via `deploy/compose/services.d/otel.yaml` (`/_shim/otel/healthz`); in cloud GKE environments it deploys via `deploy/helm/hugo/templates/otel.yaml` in namespace `hugo-system` with Workload Identity KSA `hugo-otel-collector` and `/healthz` readiness/liveness probes on `:8080`, maps to the fleet row `health-row-hugo-otel-collector` (`Platform | TELEMETRY | worker | yes (healthshim)`), and exports `hugo.fleet.version_match` to Google Cloud Monitoring / GMP where `deploy/terraform/modules/observability` alerts on drift (`< 1` for 15 min outside an upgrade window, VER-025).

**`hugod` process (INF-HUGOD-SKELETON):** `cmd/hugod` exposes unauthenticated `GET`/`HEAD /healthz` (`buildinfo.Handler("hugod")` with `X-Hugo-Version`, `X-Hugo-Commit`, `Cache-Control: no-store`, and `405` problem+json for other methods), `GET /readyz`, and `GET /version` on both loopback (`127.0.0.1:7717`) and the local IPC socket (`/run/hugo/hugod.sock` / `\\.\pipe\hugod`), stamps `service.version = FullVersion()` via `internal/telemetry.Setup`, builds via `deploy/docker/hugod.Dockerfile` (strict 5-part `VERSION` + `test "$(./scripts/buildinfo.sh --version)" = "$VERSION"` assert, OCI labels, distroless nonroot, bundled stamped `/usr/local/bin/hugo`), and supports `hugo --socket /run/hugo/hugod.sock version` for client/daemon version parity checks. On `/health`, `hugod` maps to row `health-row-hugod` (`status: UP`, `parity: MATCH` under V4/V8.4 parity when reporting the matching fleet version; excluded from probed service rollups per D-V6 once reporting via tunnel heartbeats).

**`hugo-cloud` processes (`INF-CLOUD-SKELETON`):** `cmd/hugo-cloud` runs all four cloud roles (`hugo-cloud-api`, `hugo-cloud-hub`, `hugo-cloud-scheduler`, `hugo-cloud-worker`) from the single stamped binary built via `deploy/docker/go.Dockerfile` (`BIN=hugo-cloud`, strict 5-part `VERSION` assert and OCI labels). Every role serves `GET`/`HEAD /healthz` via `buildinfo.Handler("hugo-cloud-<role>")` (`X-Hugo-Version`, `X-Hugo-Commit`, `Cache-Control: no-store`, `405` problem+json on other methods), `GET /readyz`, and `GET /version`, prints `buildinfo.FullVersion()` on `--version`/`version`, and supports distroless `--healthcheck` verification; the roles map to fleet rows `health-row-hugo-cloud-{api,hub,scheduler,worker}` on `/health`.

**`computer-image` (`BOX-IMAGE`):** `images/computer/Dockerfile` builds the shared Debian Bookworm companion computer image containing build-stamped `/usr/local/bin/hugo-boxd` and `/usr/local/bin/hugod`, enforcing the strict 5-part `VERSION` + `BASE_VERSION` + `test "$(./scripts/buildinfo.sh --version)" = "$VERSION"` assert in its `golang:1.26.12-bookworm` build stage, stamping OCI labels (`org.opencontainers.image.title="hugo-computer"`, `.source`, `.version`, `.revision`, `.created`), and writing `/etc/hugo/bundle.json` (`{name: "computer-image", version, baseVersion, build, commit, shortHash, buildDate, items[]}`) from `scripts/buildinfo.sh --env` so downstream fleet corpus reporting and `/health` card 3 read the image's exact 5-part stamp without hard-coding versions.

**`hugo-boxd` process (`BOX-TRANSPORT`):** `cmd/hugo-boxd` serves unauthenticated `GET`/`HEAD /healthz` (`buildinfo.Handler("hugo-boxd")` with `X-Hugo-Version`, `X-Hugo-Commit`, `Cache-Control: no-store`) and authenticated `/box` (WebSocket + Ed25519 challenge-response + yamux + JSON-RPC 2.0 `health.get` returning the stamped 5-part version and commit), supports `--version`/`version` and `--healthcheck [--expected-version]`, and registers optional fleet target `hugo-boxd` (`Computer | BOX | agent | Optional: true`, `internal/cloud/fleet/registry.go`) so deployments exposing a `hugo-boxd` endpoint via `FLEET_ENDPOINTS` render `health-row-hugo-boxd` on `/health` with status `UP` and parity `MATCH`.

---

### V1. One version string: `Major.Minor.Rel.Build.Hash`

Every deployable artifact uses the same string: backend binaries, Python services, the web bundle, worker or runner images, the CLI, content bundles, the docs site and infrastructure bundles. Example: `1.1.0.184.9d6463c87`.

| Part | Field | Source, in this order of precedence |
|------|-------|-------------------------------------|
| `Major.Minor.Rel` | `baseVersion` | The root `VERSION` file of the repo (one line, e.g. `1.1.0`). Edited by hand only when a new release line is cut. |
| `Build` | `build` | `BUILD_NUMBER` env → `GITHUB_RUN_NUMBER` (CI) → `git rev-list --count HEAD` → `"0"` |
| `Hash` | `shortHash` | The first 9 characters of `commit`; `"dev"` when `commit` is `"unknown"` |
| — | `commit` | `RELEASE_SHA` → `COMMIT_HASH` → `GITHUB_SHA` → `git rev-parse HEAD` → `"unknown"` (40-char lowercase hex) |
| — | `buildDate` | `BUILD_DATE` env, else the current UTC time, RFC 3339 without fractions (`YYYY-MM-DDTHH:MM:SSZ`) |
| — | `version` | `${baseVersion}.${build}.${shortHash}`. If only a 3-part value or `"dev"` was stamped, the runtime composes it from the parts. |

An unstamped local build reports `0.0.0.0.dev`.

| ID | Requirement |
|----|-------------|
| VER-001 | One script, `scripts/buildinfo.sh`, plus its Node twin `tooling/buildinfo.mjs`, computes every field with the precedence above. It is the only source the Makefile, Dockerfiles, CI and the Vite config use. A unit test asserts both scripts print byte-identical output for the same environment. |
| VER-002 | Every artifact built from one commit in one CI run has the exact same `version`. Container images are tagged with the 5-part version and pushed by digest. The release manifest (`release.json`) lists `version` and every image digest. Promotion between environments moves digests and never rebuilds. |
| VER-003 | Git tags: `v<baseVersion>` marks a release line; release builds also tag `v<version>` (e.g. `v1.1.0.184.9d6463c87`), cut by `make release-cut R=<R0..R5>` (`scripts/release/cut.sh`, `make/release/release.mk`) only after every ticket in `releases/<R>.yaml` is merged (`Ticket: <ID>` trailer) and every declared gate evidence file (`gates/<GATE>.json`) passes, writing `releases/<R>.lock.json` (`D-028`). `make release-notes R=<R0..R5>` (`scripts/release/notes.sh`) renders deterministic Markdown notes carrying the lockfile's version (or current `scripts/buildinfo.sh --version` while unreleased). The CLI `hugo version` (`RUN-CLI`) prints its own 5-part version and, when connected via `--socket` (`/healthz`) or `--cloud` (`/api/v1/healthz?all=true`), the server's fleet reference version with `MATCH` or `DRIFT`, exiting `0` on drift. |
| VER-004 | The database schema version (migration number) and content bundle versions are reported next to service versions (System Health card 3) but are not part of the 5-part string. |

#### Script interface

`scripts/buildinfo.sh` and `tooling/buildinfo.mjs` accept one mode argument and print identical output:

| Mode | Output |
|------|--------|
| `--version` (default) | The 5-part string, one line |
| `--ldflags` | `-X github.com/hugo-ai/hugo/internal/buildinfo.Version=… -X ….BaseVersion=… -X ….BuildNumber=… -X ….CommitHash=… -X ….BuildDate=…` |
| `--env` | `VERSION=… BASE_VERSION=… BUILD_NUMBER=… COMMIT_HASH=… BUILD_DATE=…`, one per line (CI writes these to job outputs) |
| `--json` | One compact line: `{"version","baseVersion","build","commit","shortHash","buildDate"}` |
| `--python FILE` | Writes the Python stamp `_buildinfo.py` with `VERSION, BASE_VERSION, BUILD_NUMBER, COMMIT_HASH, BUILD_DATE` |

`make version` prints the 5-part string. It is the version recorded in test evidence and release notes.

---

### V2. How the version gets into each artifact ("how we pull it")

The version is computed once, at build time, and stamped into the artifact. At runtime each process only reads its own stamp. Nothing reads git or CI variables at runtime.

#### V2.1 Go binaries — linker stamping

Package `internal/buildinfo` holds linker variables, set with `-ldflags "-X …"` from `scripts/buildinfo.sh --ldflags`:

| Variable | Default | Runtime fallback |
|----------|---------|------------------|
| `Version` | `"dev"` | Composed from the parts when it is not 5-part |
| `BaseVersion` | `"0.0.0"` | — |
| `BuildNumber` | `"0"` | — |
| `CommitHash` | `"unknown"` | `runtime/debug.ReadBuildInfo()` `vcs.revision` |
| `BuildDate` | `"unknown"` | `vcs.time` |

Functions: `FullVersion()`, `ShortHash()`, `Commit()`, `Built()`, `StartedAt()` (captured at init, UTC), `UptimeSeconds()`, `Hostname()` (resolved once), `HealthMap(service) map[string]any`, `WriteHealthHeader(w)`.

#### V2.2 Python services — generated stamp module

At image build, `scripts/buildinfo.sh --python <pkg>/_buildinfo.py` writes the stamp. A shared module (`hugo_common.buildinfo`) imports `_buildinfo` when present, falls back to the same defaults as Go, and exposes `full_version()`, `short_hash()`, `started_at()`, `uptime_seconds()`, `hostname()`, `health_map(service)` (same keys as Go) and `health_headers()`.

#### V2.3 Web bundle — build-time injection

| ID | Requirement |
|----|-------------|
| VER-030 | `apps/web/vite.config.ts` resolves `{version, baseVersion, build, commit, shortHash, buildDate}` with `../../tooling/buildinfo.mjs` and injects `globalThis.__UI_BUILD_INFO__`, `globalThis.__HUGO_BUILD_INFO__`, and `import.meta.env.VITE_HUGO_*` through Vite `define`. |
| VER-031 | `apps/web/src/lib/buildinfo.ts` exports `UI_BUILD_INFO`, `resolveUiBuildInfo`, `formatUptime(seconds)` (`"2d 4h 12m 5s"`) and `fetchFleetHealth(signal)`, which calls `GET /api/v1/healthz?all=true` and falls back to a synthesized `unreachableFleetReport` (`status: "down"`, every known target `down` / `unreachable`) on a network error or non-200. |
| VER-032 | The app shell footer renders `v{UI_BUILD_INFO.version}` with `data-testid="ui-version"` on every screen. Clicking it opens `/health`. Every 5 minutes the footer compares the UI version with the fleet reference; when they differ it shows "New version available — reload", so users do not keep a stale single-page app after a deploy. |

`UI_BUILD_INFO` resolution, per field: the injected object, then `VITE_HUGO_VERSION|BASE_VERSION|BUILD|COMMIT|SHORT_HASH|BUILD_DATE`, then the dev default (`0.0.0`, `0`, `unknown`, `dev`, `unknown`). A missing, 3-part or `dev` version is composed as `${baseVersion}.${build}.${shortHash}`.

#### V2.4 Third-party images you ship (LLM gateway, OTel collector, …)

Build your own image on top of the upstream one and add a tiny Go sidecar (`hugo-healthshim`, `cmd/hugo-healthshim/main.go`, image `deploy/docker/healthshim.Dockerfile`) stamped with the same ldflags (for example `hugo-otel-collector` in `deploy/docker/otel.Dockerfile`, wrapping `otel/opentelemetry-collector-contrib` and probing its `127.0.0.1:13133` `health_check` extension). It serves `/healthz` (`GET`/`HEAD`; `405` problem+json on other methods) with the image's build info and probes `UPSTREAM_HEALTH_URL` (2 s timeout; any 2xx is up). It returns `200 status:"ok"` when the upstream is up, `503 status:"down"` otherwise, with the full `HealthMap` keys, `Cache-Control: no-store`, and `X-Hugo-Version`/`X-Hugo-Commit` headers in both cases. All other requests are reverse-proxied to `UPSTREAM_URL` (with streaming/SSE flush and version headers). It also supports `--version` (printing `buildinfo.FullVersion()`, required by `make build`) and `--healthcheck` (container liveness probe for distroless images). This way every row on the health page has a real 5-part version, including software you did not write.

#### V2.5 Containers and CI

| Location | What |
|----------|------|
| `VERSION` | The base version, e.g. `1.1.0` |
| `make/version/version.mk` | Included by root `Makefile` (`include make/*/*.mk`). Defines lazy once-per-run `BUILDINFO` (`scripts/buildinfo.sh --ldflags`); every `go build` uses it; `make version` prints the string; `make buildinfo-env` prints `--env` |
| `make/build/build.mk` | Included by root `Makefile`. Pre-checks root `VERSION` before compiling (`VERSION file not found` if missing), compiles all six Go binaries (`hugo`, `hugo-boxd`, `hugo-cloud`, `hugo-fakes`, `hugo-healthshim`, `hugod`) into `dist/<os>_<arch>/` with `-trimpath -ldflags "-s -w $(BUILDINFO)"` (`GOOS`/`GOARCH` overrideable; `BIN=<name>` builds one and validates against the six binary names), and invokes `scripts/build/manifest.sh` (`D-014`) |
| `scripts/build/manifest.sh` | Writes deterministic `dist/build.json` (`{version, build, commit, buildDate, binaries:[{name, os, arch, sha256}]}`) from `scripts/buildinfo.sh` and portable SHA-256 (`sha256sum` / `shasum -a 256` / `openssl`); records the binaries built in the current invocation (`D-014`) |
| Dockerfiles | `ARG VERSION BASE_VERSION BUILD_NUMBER COMMIT_HASH BUILD_DATE`. The build stage asserts `test "$(scripts/buildinfo.sh --version)" = "$VERSION"`, then builds with the ldflags. Python images write `_buildinfo.py`. OCI labels: `org.opencontainers.image.version=<version>`, `.revision=<commit>`, `.created=<buildDate>`. |
| CI | A first `version` job computes the fields once per run and exports them as job outputs. Every image job reads those outputs. Images are built multi-arch, pushed by digest, signed, and listed in `release.json`. Tagging with the version happens after verification. |
| Content bundles | The image build writes a manifest (e.g. `bundle.json` with `version`, `commit`, `buildDate`, `items[]`) so the fleet report can show the bundle's version and source commit. |

#### V2.6 Version in logs, traces, headers and workers

| ID | Requirement |
|----|-------------|
| VER-010 | Every structured JSON log line includes `"version": FullVersion()` and `"commit": ShortHash()`. |
| VER-011 | The OpenTelemetry resource attribute `service.version` = `FullVersion()` for every service (Datadog picks it up as the `version` tag). |
| VER-012 | `WriteHealthHeader(w)` sets `X-Hugo-Version: <FullVersion()>` and `X-Hugo-Commit: <ShortHash()>`. Health responses always set them; the API gateway sets them on every API response so clients and support can identify the build that served a request. |
| VER-013 | Remote workers/runners report their 5-part version on every lease and heartbeat. The job record stores `runner_version`, and the job detail shows a warning badge when one run mixed worker versions. |

---

### V3. Single-service health: `GET /healthz`

Every backend process exposes an unauthenticated `GET /healthz` (and `HEAD`), mounted outside the auth middleware, with `Cache-Control: no-store`, `Content-Type: application/json` and the two version headers. It returns `200` and `HealthMap(service)`:

```json
{
  "status": "ok",
  "service": "hugo-api",
  "version": "1.1.0.184.9d6463c87",
  "baseVersion": "1.1.0",
  "build": "184",
  "hash": "9d6463c87ba2689428e5228e939e458c44136826",
  "shortHash": "9d6463c87",
  "commit": "9d6463c87ba2689428e5228e939e458c44136826",
  "buildDate": "2026-10-27T14:00:00Z",
  "runtime": "go1.24.6",
  "os": "linux/amd64",
  "hostname": "hugo-api-00042-xyz",
  "startedAt": "2026-10-27T14:05:12Z",
  "uptimeSec": "3600"
}
```

- Other methods return `405` problem+json `METHOD_NOT_ALLOWED`, still with the version headers.
- `/healthz` is liveness only (the process is up). `/readyz` is the readiness check (database, migrations, dependencies) and is not used by the status page.
- The API exposes a public alias `GET /api/v1/healthz` so a browser reaches it through the load balancer.

---

### V4. Fleet health and version parity: `GET /api/v1/healthz?all=true`

The API service acts as the gateway. On `?all=true` (also `?all=1`) it runs a fleet prober over an ordered target registry.

Example registry (adapt the rows to the other project's services):

| Service | Program | Module | Kind | Optional |
|---------|---------|--------|------|----------|
| `hugo-api` | Platform | API | gateway | no (self) |
| `hugo-worker` | Platform | WORKER | worker | no |
| `hugo-agents` | AI | AGENTS | engine | no |
| `hugo-llm-gateway` | AI | GATEWAY | engine | no |
| `hugo-otel-collector` | Platform | TELEMETRY | worker | yes |
| `hugo-fakes` | Test | FAKES | worker | yes (non-prod only) |
| `skills-bundle` | Content | SKILLS | corpus | no (computed in-process from the bundle manifest) |
| `docs-site` | Content | DOCS | corpus | yes |

Remote agents that only heartbeat (not probed) appear in a second section built from their last heartbeat: `ok` if the heartbeat is under 60 s old, else `down`. Same parity rule.

| ID | Requirement |
|----|-------------|
| VER-020 | Probe all targets concurrently (internal HTTP; on Cloud Run with ID tokens, locally by Docker network name), 2,500 ms timeout per target. Cache the `FleetReport` in memory for 5 s per API instance; concurrent callers wait for the same probe; a probe cancelled by the caller is not cached. |
| VER-021 | The self row is built in-process (`latencyMs: 0`, `versionMatch: true`). A failed optional target is omitted. A failed required target gets `status: "down"`, `version: "unreachable"`, `versionMatch: false`, `latencyMs`, `message: err.Error()`. |
| VER-022 | `versionMatch = hasIdentity && (row.version == refVer \|\| (row.shortHash != "" && row.shortHash != "—" && row.shortHash != "dev" && row.shortHash == refShort))`, with `refVer = FullVersion()` and `refShort = ShortHash()` of the gateway. Corpus rows match when their recorded source commit equals `refShort`. |
| VER-023 | Rollups: `allUp`, `allVersionMatch`, `totalServices`, `upServices`, `matchedServices`. If any required service is not `ok`: `allUp = false`, `allVersionMatch = false`, `status = "degraded"`. `mode` = `live` (or `maintenance` during upgrades). |
| VER-024 | The endpoint is unauthenticated, so the status page works when logged out or degraded. Anonymous callers get no hostnames or error messages when the setting `health.public_detail=false` (default `true` on dev/qa/staging/uat, `false` on prod; authenticated admins always get full detail). Rate limit 60 requests/min per IP; over the limit → `429 RATE_LIMITED` with `Retry-After`. |
| VER-025 | Drift is exported as the gauge `hugo_fleet_version_match{service}` (0/1) and alerts after 15 min of drift outside an upgrade window. Series labelled `upgrade_window="true"` are exempt. |

Probe details:

- A probe is `GET <endpoint>/healthz`, decoding the `HealthMap`. A non-200, an undecodable body, a body with `status: "down"`, or the timeout counts as a failed probe.
- An optional target with no configured endpoint counts as not deployed and is omitted.
- Endpoints default to the internal service names (e.g. `http://worker:8080`) and can be overridden per service with one config key (a JSON object of service → base URL), e.g. internal Cloud Run URLs.
- `schemaVersion` = the highest applied migration version.
- The response is `200` with the report even when degraded, with `Cache-Control: no-store` and the gateway's version headers. A probe failure as a whole returns `503 FLEET_UNAVAILABLE`.

`FleetReport` JSON fields: `status, service, mode, checkedAt, version, baseVersion, build, hash, shortHash, buildDate, go, startedAt, uptimeSec, allUp, allVersionMatch, totalServices, upServices, matchedServices, schemaVersion?, skillsBundleVersion?, services[], runnerd[]`. Each service row: `service, program, module, kind, status, version, baseVersion, build, hash, shortHash, buildDate, go, startedAt, uptimeSec, latencyMs, versionMatch, message?`. Put `HealthInfo` and `FleetReport` in the OpenAPI spec and generate the client types from it.

Implemented in `internal/cloud/fleet/` (`INF-FLEET`, `D-036`) and wired onto `RoleAPI` in `cmd/hugo-cloud/wire.go` (`api/openapi/paths/health.yaml` `getFleetHealth` `x-status: implemented`):
- `registry.go`: ordered target registry (`hugo-cloud-api` self, `hugo-cloud-hub`, `hugo-cloud-scheduler`, `hugo-cloud-worker`, `hugo-web`, `hugo-bifrost`, optional `hugo-otel-collector`, optional non-prod `hugo-fakes`) with strict `FLEET_ENDPOINTS` (`fleet.endpoints`) JSON override validation (rejecting malformed JSON, non-`http(s)` schemes, embedded credentials, query/fragment strings, or empty overrides for required targets without echoing raw input).
- `prober.go`: concurrent `GET <endpoint>/healthz` probes with 2500 ms per-target timeout, 5 s in-memory cache with waiter-tracked singleflight (canceled sole probes are never cached), `VersionMatch` and `Rollup` per V8.4 (5-part version and non-`dev` short-hash parity; `runnerd` heartbeat agents `< 60 s` fresh, excluded from rollups per `D-V6`), lazy `schemaVersion` lookup via `migrate.Runner.CurrentVersion` (still reported when the database is ahead of the binary's embedded migrations during an expand-only rolling upgrade), `Close` that cancels and waits for detached probes, schema lookups and metric flushes, OTel gauge `hugo.fleet.version_match` recording, and `inf.inf_fleet` structured logging.
- `handler.go`: unauthenticated `GET /api/v1/healthz` (`security: []`, `x-public-reason`) returning `gen.FleetReport` for both plain `/api/v1/healthz` (in-process self row) and `?all=true` / `?all=1` (full fleet probe), `Cache-Control: no-store`, `X-Hugo-Version`, `X-Hugo-Commit`, `X-RateLimit-Remaining`, `health.public_detail` redaction (`false` scrubs error messages and masks `runnerd` hostnames for anonymous callers; all messages pass secret scrubbing), 60 req/min per-IP rate limiting (`429 RATE_LIMITED` + `Retry-After`, bounded 10,000-bucket map, `RemoteAddr`-only by default with optional `TrustedProxies` rightmost-untrusted XFF support across every `X-Forwarded-For` header line), and `503 FLEET_UNAVAILABLE` on total failure, including a canceled or expired request context. `WireApp` serves only `getFleetHealth` and delegates every other operation to the App's existing `Server`, else its `StrictServer` + `StrictMiddlewares` (in either `wire.go` registration order), else `gen.Unimplemented` (`D-036`), and registers `fleet.prober` and `fleet.registry` on `App.Repos` so sibling modules share the singleflight prober cache.
- Public platform status (`internal/cloud/api/public/`, `CR-016`): `GET`/`HEAD`/`OPTIONS /api/v1/public/platform-status` reuses the shared `*fleet.Prober` and `config/releases/manifest.yaml` stamped dynamically from `internal/buildinfo` (`X-Hugo-Version` and `X-Hugo-Commit` always match `cloud.version` and `cloud.shortHash`), always responds HTTP `200` with `Cache-Control: public, max-age=30, stale-while-revalidate=60`, enforces `D-V6` so `cloud.probedSummary` counts probed services only while `cloud.connectedAgentsSummary` reports aggregate online host/companion counts without PII or hostnames, and exposes bundled external/private OpenAPI 3.1 specifications at `/api/v1/public/openapi.{json,yaml}` and `/api/v1/openapi.{json,yaml}`.

---

### V5. The System Health & Build Versions page (`/health`)

Route `/health` (public, no login) and an admin tab (`/admin/system/health`). Root `data-testid="system-health-page"`. Auto-refresh every 30 s; the server caches for 5 s.

```
┌ System Health & Build Versions [Refresh health] ┐
│ Live linker build info (Major.Minor.Rel.Build.Hash), runtime status and version alignment across services. │
│ ┌ Web UI Bundle UP ┐ ┌ Backend Fleet Reference UP ┐ ┌ Skills, Runner Images & Schema UP ┐ │
│ │ 1.1.0.184.9d6463c87 │ │ 1.1.0.184.9d6463c87 │ │ 1.1.0.184.9d6463c87 │ │
│ │ Build #184 · Commit │ │ 6/6 services up · 6/6 version- │ │ Runner images 9d6463c87 · Schema │ │
│ │ 9d6463c87 · Built … │ │ aligned · Mode live │ │ v00003 · Built 2026-10-27T14:00:00Z │ │
│ └─────────────────────────┘ └──────────────────────────────────┘ └─────────────────────────────────────┘ │
│ Service Program / Module Status Version Build Commit Build Date Runtime & Uptime Parity │
│ hugo-api Platform · API (gateway) UP 1.1.0.184.9d6463c87 #184 9d6463c87 2026-10-27T14:00:00Z go1.24.6 · 2d 4h (0ms) MATCH │
│ hugo-worker Platform · WORKER (worker) UP 1.1.0.184.9d6463c87 #184 9d6463c87 … go1.24.6 · 2d 4h (3ms) MATCH │
│ hugo-agents AI · AGENTS (engine) UP 1.1.0.183.1a2b3c4d5 #183 1a2b3c4d5 … py3.12 · 6h 2m (8ms) DRIFT │
│ runnerd agents: lab-sip-01 Lab · RUNNERD (worker) UP 1.1.0.184.9d6463c87 … MATCH │
└──────────────────────────────────────────────────────────────────────────────────────────────────────────────────┘
Footer on every screen: v1.1.0.184.9d6463c87 (data-testid="ui-version")
```

#### Layout

1. **Header** — title `System Health & Build Versions`; subtitle `Live linker build info (Major.Minor.Rel.Build.Hash), runtime status and version alignment across services.`; a `Checked <checkedAt> · auto refresh 30 s · server cache 5 s` note; button `Refresh health` (shows `Refreshing…` and is disabled while fetching) → refetch.
2. **Three summary cards** (`grid-cols-1 md:grid-cols-3`):
   - **Web UI Bundle** — always `UP`; value `UI_BUILD_INFO.version`; subtitle `Build #<build> · Commit <shortHash> · Built <buildDate>`.
   - **Backend Fleet Reference** — badge `UP` when `allUp`, `DOWN` when `status` is `down`, else `DEGRADED`; value `report.version`; subtitle `<up>/<total> services up · <matched>/<total> version-aligned · Mode <mode>`.
   - **Content / corpus card** (Proofline: "Skills, Runner Images & Schema") — `UP` when the content bundle row is up and aligned and the schema version is present, else `DEGRADED`; value = bundle 5-part version; subtitle `Runner images <shortHash> · Schema v<migration version> · Built <buildDate>`. Adapt this card to the other project's content (or drop it if there is none).
3. **Drift note** — when any up row drifts, an amber box lists each one: `<service> runs build #<build> (<shortHash>); fleet reference is #<refBuild> (<refShortHash>). Alert hugo_fleet_version_match fires after 15 min outside an upgrade window.`
4. **Fleet table** — `aria-label="Service health and versions"`, one row per service with `data-testid="health-row-<service>"`. Columns: Service · Program / Module (`<program> · github.com/hugo-ai/hugo (<kind>)`) · Status (green `UP` for `ok|up|ready`, red for `down`, amber otherwise, uppercased) · Version (Maj.Min.Rel.Build.Hash) · Build (`#N`) · Commit Hash (`shortHash`, with the full SHA in `title`) · Build Date · Runtime & Uptime (`<runtime> · <formatUptime(uptimeSec)> (<latencyMs>ms)`) · Parity (green `MATCH` / amber `DRIFT`). A second `<tbody>` lists heartbeat agents with the same columns (`health-row-runnerd-<name>`).
5. **Footer note** — `Hostnames and error messages are hidden for anonymous viewers when health.public_detail=false. Response headers: X-Hugo-Version: <version> · X-Hugo-Commit: <shortHash>`.
6. The page renders the version footer itself if it sits outside the app shell.

Status pills always carry a text label, not only a colour (accessibility).

#### States

| State | Behaviour |
|-------|-----------|
| Loading | Three skeleton cards, `data-testid="system-health-loading"`, `aria-busy="true"` |
| API unreachable / error | Not a separate error screen. `fetchFleetHealth` returns the synthesized report, the page shows a red `role="alert"` banner "Backend unreachable" (`system-health-unreachable`), every known target is listed `DOWN` / `unreachable`, and `Refresh health` is the retry. Logged error codes: `FLEET_UNREACHABLE`, `FLEET_HTTP_<status>`, `FLEET_INVALID_REPORT`, with `trace_id`. |
| Empty | Does not exist: the table always lists every known service. |
| Drift | Amber `DRIFT` pills, row highlighted, drift note shown, card 2 shows the aligned count. |

Test IDs: `system-health-page`, `system-health-header`, `system-health-refresh`, `system-health-loading`, `system-health-unreachable`, `system-health-cards`, `health-card-ui`, `health-card-fleet`, `health-card-fleet-summary`, `health-card-corpus`, `system-health-drift-note`, `system-health-table`, `health-row-<service>`, `system-health-runnerd`, `health-row-runnerd-<name>`, `ui-version`, `ui-version-update`.

#### UI copy (i18n `health.json`)

```json
{
  "title": "System Health & Build Versions",
  "subtitle": "Live linker build info (Major.Minor.Rel.Build.Hash), runtime status and version alignment across services.",
  "checked": "Checked {{checkedAt}} · auto refresh 30 s · server cache 5 s",
  "refresh": "Refresh health",
  "refreshing": "Refreshing…",
  "loading": "Loading system health…",
  "unreachable": {
    "title": "Backend unreachable",
    "detail": "The fleet report could not be fetched; every service is shown as down until the API answers again."
  },
  "badge": {
    "up": "UP",
    "degraded": "DEGRADED",
    "down": "DOWN"
  },
  "card": {
    "ui": "Web UI Bundle",
    "uiSummary": "Build #{{build}} · Commit {{shortHash}} · Built {{buildDate}}",
    "fleet": "Backend Fleet Reference",
    "fleetSummary": "{{up}}/{{total}} services up · {{matched}}/{{total}} version-aligned · Mode {{mode}}",
    "corpus": "Skills, Runner Images & Schema",
    "corpusSummary": "Runner images {{shortHash}} · Schema v{{schemaVersion}} · Built {{buildDate}}"
  },
  "drift": {
    "pill": "DRIFT",
    "note": "runs build #{{build}} ({{shortHash}}); fleet reference is #{{refBuild}} ({{refShortHash}}). Alert hugo_fleet_version_match fires after 15 min outside an upgrade window."
  },
  "table": {
    "label": "Service health and versions",
    "service": "Service",
    "programModule": "Program / Module",
    "status": "Status",
    "version": "Version (Maj.Min.Rel.Build.Hash)",
    "build": "Build",
    "commit": "Commit Hash",
    "buildDate": "Build Date",
    "runtime": "Runtime & Uptime",
    "parity": "Parity",
    "programModuleValue": "{{program}} · {{module}} ({{kind}})",
    "buildValue": "#{{build}}",
    "runtimeValue": "{{runtime}} · {{uptime}} ({{latencyMs}}ms)",
    "runnerd": "runnerd agents · from last heartbeat (ok if < 60 s)"
  },
  "parity": {
    "match": "MATCH",
    "drift": "DRIFT"
  },
  "footer": {
    "version": "v{{version}}",
    "newVersion": "New version available — reload"
  }
}
```

---

### V6. Environments and promotion

| ID | Requirement |
|----|-------------|
| TIER-010 | Images are built once per commit on `main`; every later environment (dev → qa → staging → uat → prod) deploys the same digests from `release.json`. The version on `/health` is identical across environments for the same build. |
| TIER-011 | Each promotion gate is machine-checked: the previous environment's test suite passed for that exact version, fleet parity `allVersionMatch=true`, no open blocker tickets for that version, migrations expand-only. A `release.json` whose version does not match `^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-f]{9}$` is rejected (enforced by `scripts/release/index.sh` and `scripts/cloud/values.sh`). `deploy/helm/hugo/values.schema.json` and fail-fast template guards reject any non-`@sha256:<64hex>` container image reference or missing workload resource requests/limits (`D-029`). |
| TIER-012 | Prod rollout uses traffic splitting (candidate tag → smoke → 10% → 50% → 100% with bake windows) and rolls back automatically on error-rate, latency, or fleet parity failure. |

A `tier-parity` step (`scripts/deploy/deploy.sh`, invoked by `make deploy ENV=<env> REL=<rel>`) resolves `REL` via `scripts/deploy/resolve.sh` (exiting `2` with `not built: run make images PUSH=1 at <hash>` if unbuilt), waits until `/api/v1/healthz?all=true` reports `allUp && allVersionMatch` for the target release version on every service (default 600 s timeout), and runs a built-in smoke check (`GET <api>/api/v1/healthz` 200 with `X-Hugo-Version` equal to the target, `?all=true` 200 with `allUp`/`allVersionMatch`, and `GET <web>/` 200 with an HTML body whose `data-testid="ui-version"` element (text read across nested tags) shows the target, any `X-Hugo-Version` header equal to the target, and, when the page has no `ui-version` element, `X-Hugo-Version` equal to the target plus the app shell (`id="root"` and a `<script src>`); there is no `/health` fallback; `SMOKE_CMD`/`--smoke-cmd`, e.g. `make verify-smoke ENV=<env>`, overrides it because the Playwright suite targets seeded local personas rather than a fresh GKE env); timeout or smoke failure automatically rolls back the Helm release to the previous revision and reports both the failed and previous versions (`D-037`).

---

### V7. Self-test after every deploy

The smoke suite asserts that `/api/v1/healthz?all=true` is `allUp && allVersionMatch` and that the footer `data-testid="ui-version"` equals the fleet reference version. Test evidence and release records always carry the 5-part `version` from `make version`.

---

### V8. Reference implementation (working code from Proofline)

#### V8.1 `scripts/buildinfo.sh`

```bash
#!/usr/bin/env bash
# Five-part version (Major.Minor.Rel.Build.Hash).
# Usage: scripts/buildinfo.sh [--version|--ldflags|--env|--json|--python FILE]
set -euo pipefail

root="${BUILDINFO_ROOT:-$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)}"
module="github.com/hugo-ai/hugo"
version_file="$root/VERSION"

if [ ! -f "$version_file" ]; then
  echo "VERSION file not found: $version_file" >&2
  exit 1
fi
base_version="$(tr -d '[:space:]' <"$version_file")"
if [ -z "$base_version" ]; then
  echo "VERSION file is empty: $version_file" >&2
  exit 1
fi

git_out() {
  [ -e "$root/.git" ] || return 0
  local out
  if out="$(
    unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_OBJECT_DIRECTORY GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_COMMON_DIR
    git -C "$root" "$@" 2>/dev/null
  )"; then
    printf '%s\n' "$out"
  fi
}

build="${BUILD_NUMBER:-${GITHUB_RUN_NUMBER:-}}"
if [ -z "$build" ]; then
  build="$(git_out rev-list --count HEAD)"
fi
build="${build:-0}"

commit="${RELEASE_SHA:-${COMMIT_HASH:-${GITHUB_SHA:-}}}"
if [ -z "$commit" ]; then
  commit="$(git_out rev-parse HEAD)"
fi
commit="$(printf '%s' "${commit:-unknown}" | tr '[:upper:]' '[:lower:]')"

if [ "$commit" = "unknown" ]; then
  short_hash="dev"
else
  short_hash="${commit:0:9}"
fi

version="${base_version}.${build}.${short_hash}"
build_date="${BUILD_DATE:-$(date -u +%Y-%m-%dT%H:%M:%SZ)}"

case "${1:---version}" in
  --version)
    printf '%s\n' "$version"
    ;;
  --ldflags)
    pkg="$module/internal/buildinfo"
    printf '%s' "-X $pkg.Version=$version -X $pkg.BaseVersion=$base_version -X $pkg.BuildNumber=$build -X $pkg.CommitHash=$commit -X $pkg.BuildDate=$build_date"
    ;;
  --env)
    printf 'VERSION=%s\nBASE_VERSION=%s\nBUILD_NUMBER=%s\nCOMMIT_HASH=%s\nBUILD_DATE=%s\n' \
      "$version" "$base_version" "$build" "$commit" "$build_date"
    ;;
  --json)
    printf '{"version":"%s","baseVersion":"%s","build":"%s","commit":"%s","shortHash":"%s","buildDate":"%s"}\n' \
      "$version" "$base_version" "$build" "$commit" "$short_hash" "$build_date"
    ;;
  --python)
    if [ -z "${2:-}" ]; then
      echo "usage: buildinfo.sh --python FILE" >&2
      exit 2
    fi
    out="$2"
    printf 'VERSION = "%s"\nBASE_VERSION = "%s"\nBUILD_NUMBER = "%s"\nCOMMIT_HASH = "%s"\nBUILD_DATE = "%s"\n' \
      "$version" "$base_version" "$build" "$commit" "$build_date" >"$out"
    ;;
  *)
    echo "usage: buildinfo.sh [--version|--ldflags|--env|--json|--python FILE]" >&2
    exit 2
    ;;
esac
```

#### V8.2 `tooling/buildinfo.mjs` (Node twin, same output)

```js
#!/usr/bin/env node
import { execFileSync } from "node:child_process";
import { existsSync, readFileSync, realpathSync, writeFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const MODULE = "github.com/hugo-ai/hugo";

const GIT_LOCAL_ENV_VARS = [
  "GIT_DIR",
  "GIT_WORK_TREE",
  "GIT_INDEX_FILE",
  "GIT_OBJECT_DIRECTORY",
  "GIT_ALTERNATE_OBJECT_DIRECTORIES",
  "GIT_COMMON_DIR",
];

class UsageError extends Error {}

function gitOut(root, args, env = process.env) {
  if (!existsSync(resolve(root, ".git"))) {
    return "";
  }
  const childEnv = { ...process.env, ...env };
  for (const key of GIT_LOCAL_ENV_VARS) {
    delete childEnv[key];
  }
  try {
    return execFileSync("git", ["-C", root, ...args], {
      encoding: "utf8",
      env: childEnv,
      stdio: ["ignore", "pipe", "ignore"],
    }).trim();
  } catch {
    return "";
  }
}

export function resolveBuildInfo(env = process.env) {
  const root = env.BUILDINFO_ROOT || resolve(dirname(fileURLToPath(import.meta.url)), "..");
  const versionFile = resolve(root, "VERSION");
  let rawVersion;
  try {
    rawVersion = readFileSync(versionFile, "utf8");
  } catch (err) {
    if (err && typeof err === "object" && "code" in err && err.code === "ENOENT") {
      throw new Error(`VERSION file not found: ${versionFile}`);
    }
    throw err;
  }
  const baseVersion = rawVersion.replace(/\s+/g, "");
  if (!baseVersion) {
    throw new Error(`VERSION file is empty: ${versionFile}`);
  }
  const build = env.BUILD_NUMBER || env.GITHUB_RUN_NUMBER || gitOut(root, ["rev-list", "--count", "HEAD"], env) || "0";
  const commit = (
    env.RELEASE_SHA ||
    env.COMMIT_HASH ||
    env.GITHUB_SHA ||
    gitOut(root, ["rev-parse", "HEAD"], env) ||
    "unknown"
  ).toLowerCase();
  const shortHash = commit === "unknown" ? "dev" : commit.slice(0, 9);
  const buildDate = env.BUILD_DATE || new Date().toISOString().replace(/\.\d{3}Z$/, "Z");
  return {
    version: `${baseVersion}.${build}.${shortHash}`,
    baseVersion,
    build,
    commit,
    shortHash,
    buildDate,
  };
}

export function render(info, mode, file) {
  switch (mode) {
    case "--version":
      return `${info.version}\n`;
    case "--ldflags": {
      const pkg = `${MODULE}/internal/buildinfo`;
      return `-X ${pkg}.Version=${info.version} -X ${pkg}.BaseVersion=${info.baseVersion} -X ${pkg}.BuildNumber=${info.build} -X ${pkg}.CommitHash=${info.commit} -X ${pkg}.BuildDate=${info.buildDate}`;
    }
    case "--env":
      return `VERSION=${info.version}\nBASE_VERSION=${info.baseVersion}\nBUILD_NUMBER=${info.build}\nCOMMIT_HASH=${info.commit}\nBUILD_DATE=${info.buildDate}\n`;
    case "--json":
      return `${JSON.stringify(info)}\n`;
    case "--python":
      if (!file) throw new UsageError("usage: buildinfo.mjs --python FILE");
      writeFileSync(
        file,
        `VERSION = "${info.version}"\nBASE_VERSION = "${info.baseVersion}"\nBUILD_NUMBER = "${info.build}"\nCOMMIT_HASH = "${info.commit}"\nBUILD_DATE = "${info.buildDate}"\n`,
      );
      return "";
    default:
      throw new UsageError("usage: buildinfo.mjs [--version|--ldflags|--env|--json|--python FILE]");
  }
}

function isMain() {
  if (!process.argv[1]) return false;
  const selfPath = fileURLToPath(import.meta.url);
  const argPath = resolve(process.argv[1]);
  if (argPath === selfPath) return true;
  try {
    return realpathSync(argPath) === realpathSync(selfPath);
  } catch {
    return false;
  }
}

if (isMain()) {
  try {
    process.stdout.write(render(resolveBuildInfo(), process.argv[2] || "--version", process.argv[3]));
  } catch (err) {
    process.stderr.write(`${err.message}\n`);
    process.exit(err instanceof UsageError ? 2 : 1);
  }
}
```

#### V8.3 Go `internal/buildinfo/buildinfo.go`

```go
package buildinfo

import (
	"net/http"
	"os"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Stamped by `-ldflags "-X ..."` from `scripts/buildinfo.sh --ldflags`.
var (
	Version     = "dev"
	BaseVersion = "0.0.0"
	BuildNumber = "0"
	CommitHash  = "unknown"
	BuildDate   = "unknown"
)

const (
	unknown       = "unknown"
	devHash       = "dev"
	shortHashLen  = 9
	versionParts  = 5
	headerVersion = "X-Hugo-Version"
	headerCommit  = "X-Hugo-Commit"
	timeLayout    = "2006-01-02T15:04:05Z"
)

var (
	startedAt     = time.Now().UTC().Truncate(time.Second)
	hostnameOnce  sync.Once
	hostnameValue string
)

func vcsSetting(key string) string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	for _, s := range info.Settings {
		if s.Key == key {
			return s.Value
		}
	}
	return ""
}

func Commit() string {
	if CommitHash != "" && CommitHash != unknown {
		return CommitHash
	}
	if rev := vcsSetting("vcs.revision"); rev != "" {
		return rev
	}
	return unknown
}

func Built() string {
	if BuildDate != "" && BuildDate != unknown {
		return BuildDate
	}
	if t := vcsSetting("vcs.time"); t != "" {
		return t
	}
	return unknown
}

func ShortHash() string {
	c := Commit()
	if c == unknown {
		return devHash
	}
	if len(c) > shortHashLen {
		return c[:shortHashLen]
	}
	return c
}

// FullVersion returns a fully stamped Version as is; a 3-part or "dev" value is composed from the parts.
func FullVersion() string {
	if len(strings.Split(Version, ".")) == versionParts {
		return Version
	}
	return BaseVersion + "." + BuildNumber + "." + ShortHash()
}

func StartedAt() time.Time { return startedAt }
func UptimeSeconds() int64 { return int64(time.Since(startedAt) / time.Second) }

func Hostname() string {
	hostnameOnce.Do(func() {
		name, err := os.Hostname()
		if err != nil || name == "" {
			name = unknown
		}
		hostnameValue = name
	})
	return hostnameValue
}

func HealthMap(service string) map[string]any {
	commit := Commit()
	return map[string]any{
		"status": "ok", "service": service,
		"version": FullVersion(), "baseVersion": BaseVersion, "build": BuildNumber,
		"hash": commit, "shortHash": ShortHash(), "commit": commit, "buildDate": Built(),
		"runtime": runtime.Version(), "os": runtime.GOOS + "/" + runtime.GOARCH,
		"hostname": Hostname(), "startedAt": StartedAt().Format(timeLayout),
		"uptimeSec": strconv.FormatInt(UptimeSeconds(), 10),
	}
}

func WriteHealthHeader(w http.ResponseWriter) {
	h := w.Header()
	h.Set(headerVersion, FullVersion())
	h.Set(headerCommit, ShortHash())
}
```

#### V8.4 Version match and rollups (Go)

```go
const VersionUnreachable = "unreachable"

func VersionMatch(row ServiceRow, refVer, refShort string) bool {
	if row.Version == "" || row.Version == VersionUnreachable {
		return false
	}
	if row.Version == refVer {
		return true
	}
	return row.ShortHash != "" && row.ShortHash != "—" && row.ShortHash != "dev" && row.ShortHash == refShort
}

func Rollup(r *FleetReport) {
	r.TotalServices, r.UpServices, r.MatchedServices = len(r.Services), 0, 0
	for _, s := range r.Services {
		if s.Status == StatusOK {
			r.UpServices++
		}
		if s.VersionMatch {
			r.MatchedServices++
		}
	}
	// then: any required row not ok → AllUp=false, AllVersionMatch=false, Status="degraded"
}
```

#### V8.5 Python `hugo_common/buildinfo.py`

```python
import datetime
import functools
import importlib
import platform
import socket
import sys
import time
from types import ModuleType
from typing import Any


def _load_stamp() -> ModuleType | None:
    try:
        return importlib.import_module("hugo_common._buildinfo")
    except ModuleNotFoundError:
        return None


_STAMP = _load_stamp()

VERSION: str = getattr(_STAMP, "VERSION", "dev")
BASE_VERSION: str = getattr(_STAMP, "BASE_VERSION", "0.0.0")
BUILD_NUMBER: str = getattr(_STAMP, "BUILD_NUMBER", "0")
COMMIT_HASH: str = getattr(_STAMP, "COMMIT_HASH", "unknown")
BUILD_DATE: str = getattr(_STAMP, "BUILD_DATE", "unknown")

_STARTED_AT = datetime.datetime.now(datetime.UTC).replace(microsecond=0)
_STARTED_MONOTONIC = time.monotonic()


def short_hash() -> str:
    if COMMIT_HASH in ("", "unknown"):
        return "dev"
    return COMMIT_HASH[:9]


def full_version() -> str:
    if VERSION.count(".") == 4:
        return VERSION
    return f"{BASE_VERSION}.{BUILD_NUMBER}.{short_hash()}"


def uptime_seconds() -> int:
    return int(time.monotonic() - _STARTED_MONOTONIC)


@functools.cache
def hostname() -> str:
    return socket.gethostname()


def health_map(service: str) -> dict[str, Any]:
    return {
        "status": "ok", "service": service,
        "version": full_version(), "baseVersion": BASE_VERSION, "build": BUILD_NUMBER,
        "hash": COMMIT_HASH, "shortHash": short_hash(), "commit": COMMIT_HASH, "buildDate": BUILD_DATE,
        "runtime": f"python{platform.python_version()}",
        "os": f"{sys.platform}/{platform.machine()}",
        "hostname": hostname(),
        "startedAt": _STARTED_AT.strftime("%Y-%m-%dT%H:%M:%SZ"),
        "uptimeSec": str(uptime_seconds()),
    }


def health_headers() -> dict[str, str]:
    return {"X-Hugo-Version": full_version(), "X-Hugo-Commit": short_hash()}
```

#### V8.6 Web `web/vite.config.ts` (the part Proofline still owes — do this from day one)

```ts
import { defineConfig } from 'vite';
import { resolveBuildInfo } from '../tooling/buildinfo.mjs';

const info = resolveBuildInfo();

export default defineConfig({
  define: {
    'globalThis.__UI_BUILD_INFO__': JSON.stringify(info),
    'import.meta.env.VITE_HUGO_VERSION': JSON.stringify(info.version),
    'import.meta.env.VITE_HUGO_BASE_VERSION': JSON.stringify(info.baseVersion),
    'import.meta.env.VITE_HUGO_BUILD': JSON.stringify(info.build),
    'import.meta.env.VITE_HUGO_COMMIT': JSON.stringify(info.commit),
    'import.meta.env.VITE_HUGO_SHORT_HASH': JSON.stringify(info.shortHash),
    'import.meta.env.VITE_HUGO_BUILD_DATE': JSON.stringify(info.buildDate),
  },
  // plugins, server, ...
});
```

#### V8.7 Web `web/src/lib/buildinfo.ts`

```ts
import { createApiClient, type ApiClient, type components } from '@hugo/api-client-ts';

export type FleetReport = components['schemas']['FleetReport'];
export type FleetServiceRow = components['schemas']['FleetServiceRow'];

export interface UiBuildInfo {
  version: string;
  baseVersion: string;
  build: string;
  commit: string;
  shortHash: string;
  buildDate: string;
}

declare global {
  var __UI_BUILD_INFO__: Partial<UiBuildInfo> | undefined;
}

type BuildEnv = Partial<Record<string, string | boolean | undefined>>;
const nonEmpty = (v: unknown): string | undefined =>
  typeof v === 'string' && v.trim() !== '' && v !== 'unknown' ? v.trim() : undefined;

export function resolveUiBuildInfo(injected: Partial<UiBuildInfo> | undefined, env: BuildEnv): UiBuildInfo {
  const pick = (key: keyof UiBuildInfo, envKey: string) => nonEmpty(injected?.[key]) ?? nonEmpty(env[envKey]);
  const baseVersion = pick('baseVersion', 'VITE_HUGO_BASE_VERSION') ?? '0.0.0';
  const build = pick('build', 'VITE_HUGO_BUILD') ?? '0';
  const commit = pick('commit', 'VITE_HUGO_COMMIT') ?? 'unknown';
  const shortHash =
    pick('shortHash', 'VITE_HUGO_SHORT_HASH') ?? (commit === 'unknown' ? 'dev' : commit.slice(0, 9));
  const buildDate = pick('buildDate', 'VITE_HUGO_BUILD_DATE') ?? 'unknown';
  const stamped = pick('version', 'VITE_HUGO_VERSION');
  const version = stamped && stamped.split('.').length === 5 ? stamped : `${baseVersion}.${build}.${shortHash}`;
  return { version, baseVersion, build, commit, shortHash, buildDate };
}

export const UI_BUILD_INFO = resolveUiBuildInfo(globalThis.__UI_BUILD_INFO__, import.meta.env);

export function formatUptime(seconds: number | string | null | undefined): string {
  const total = typeof seconds === 'string' ? Number(seconds) : seconds;
  if (total === null || total === undefined || !Number.isFinite(total) || total < 0) return '—';
  let rest = Math.floor(total);
  const parts: string[] = [];
  for (const [unit, size] of [
    ['d', 86_400],
    ['h', 3_600],
    ['m', 60],
  ] as const) {
    const n = Math.floor(rest / size);
    rest -= n * size;
    if (n > 0 || parts.length > 0) parts.push(`${n}${unit}`);
  }
  parts.push(`${rest}s`);
  return parts.join(' ');
}

export const FLEET_TARGETS = [
  { service: 'hugo-api', program: 'Platform', module: 'API', kind: 'gateway', optional: false },
  // ... same ordered registry as the server
] as const;

export const UNREACHABLE = 'unreachable';
export const FLEET_HEALTH_QUERY_KEY = ['health', 'fleet'] as const;
export const FLEET_CHECK_INTERVAL_MS = 5 * 60 * 1000;

export function unreachableFleetReport(message: string, checkedAt = new Date().toISOString()): FleetReport {
  return {
    status: 'down',
    service: 'hugo-api',
    mode: 'live',
    checkedAt: checkedAt.replace(/\.\d+Z$/, 'Z'),
    version: UNREACHABLE,
    allUp: false,
    allVersionMatch: false,
    totalServices: FLEET_TARGETS.length,
    upServices: 0,
    matchedServices: 0,
    services: FLEET_TARGETS.map(({ service, program, module, kind }) => ({
      service,
      program,
      module,
      kind,
      status: 'down',
      version: UNREACHABLE,
      versionMatch: false,
      message,
    })),
    runnerd: [],
  };
}

export const isUnreachable = (r: FleetReport) => r.version === UNREACHABLE;

/** Never rejects except on abort, so callers always get a report. */
export async function fetchFleetHealth(
  signal?: AbortSignal,
  client: ApiClient = createApiClient(),
): Promise<FleetReport> {
  let code: string;
  try {
    const { data, response } = await client.GET('/api/v1/healthz', { params: { query: { all: true } }, signal });
    if (response.status === 200 && data && Array.isArray(data.services)) return data;
    code = response.status === 200 ? 'FLEET_INVALID_REPORT' : `FLEET_HTTP_${response.status}`;
  } catch (err) {
    if (signal?.aborted) throw err;
    code = 'FLEET_UNREACHABLE';
  }
  console.error(
    JSON.stringify({
      severity: 'ERROR',
      message: 'fleet.error',
      code,
      version: UI_BUILD_INFO.version,
      commit: UI_BUILD_INFO.shortHash,
    }),
  );
  return unreachableFleetReport(code);
}
```

#### V8.8 Footer `VersionFooter.tsx`

```tsx
export function VersionFooter({ buildInfo = UI_BUILD_INFO }: { buildInfo?: UiBuildInfo }) {
  const { t } = useTranslation();
  const api = useApiClient();
  const { data: fleet } = useQuery({
    queryKey: FLEET_HEALTH_QUERY_KEY, // shared with the /health page
    queryFn: ({ signal }) => fetchFleetHealth(signal, api),
    refetchInterval: FLEET_CHECK_INTERVAL_MS, // 5 min
    refetchIntervalInBackground: true,
    staleTime: 0,
  });
  const drifted = fleet !== undefined && !isUnreachable(fleet) && fleet.version !== buildInfo.version;

  return (
    <footer>
      <span data-testid="ui-version">
        <Link to="/health">{t('footer.version', { version: buildInfo.version })}</Link>
      </span>
      {drifted && (
        <span data-testid="ui-version-update">
          <button type="button" onClick={() => window.location.reload()}>
            {t('footer.newVersion')}
          </button>
        </span>
      )}
    </footer>
  );
}
```

The `ui-version` text itself never changes; only the reload prompt appears.

#### V8.9 Dockerfile (Go service)

```dockerfile
FROM golang:1.24-bookworm AS build
ARG VERSION BASE_VERSION BUILD_NUMBER COMMIT_HASH BUILD_DATE
WORKDIR /src
COPY . .
RUN test "$(scripts/buildinfo.sh --version)" = "$VERSION" \
 && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w $(scripts/buildinfo.sh --ldflags)" -o /out/app ./cmd/app

FROM gcr.io/distroless/static-debian12:nonroot
ARG VERSION COMMIT_HASH BUILD_DATE
LABEL org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${COMMIT_HASH}" \
      org.opencontainers.image.created="${BUILD_DATE}"
COPY --from=build /out/app /usr/local/bin/app
```

The `test … = "$VERSION"` line fails the image build if the build args and the script disagree. Keep `scripts/buildinfo.sh` and `VERSION` in the Docker context (`.dockerignore` allow-list). Pass `BUILD_NUMBER`, `COMMIT_HASH` and `BUILD_DATE` explicitly, because `.git` is usually not in the context.

Implementation (`INF-IMAGES`, `D-022`): `deploy/docker/go.Dockerfile` (with `deploy/docker/go.Dockerfile.dockerignore` allow-listing `VERSION`, `go.mod`, `go.sum`, `scripts/buildinfo.sh`, `api/`, `db/`, `config/casbin/`, `seed/`, `internal/`, `pkg/`, `cmd/`, `fixtures/data/`, and `HUGO/reference/ssokit/ssokit/` for the local `go.mod` `ssokit` replace per `G-046`) instantiates V8.9 on `golang:1.26.12-bookworm` parameterized by `ARG BIN` (`hugo-cloud`, `hugod`, `hugo-boxd`, `hugo-fakes`, `hugo-healthshim`), enforces `test "$(./scripts/buildinfo.sh --version)" = "$VERSION"` before compiling `./cmd/${BIN}`, installs `/usr/local/bin/app` plus symlink `/usr/local/bin/${BIN}` -> `app` so both `ENTRYPOINT` and `exec`/probe lookups work on distroless, stages `config/casbin` and `seed/manifests` (when present) into `/app` for `hugo-cloud` and `hugod` while keeping `fixtures/data` exclusive to `BIN=hugo-fakes`, and redeclares `ARG BIN`, `ARG VERSION`, `ARG COMMIT_HASH`, and `ARG BUILD_DATE` in `gcr.io/distroless/static-debian12:nonroot` so OCI labels (`org.opencontainers.image.title`, `.source`, `.version`, `.revision`, `.created`) are always populated. `deploy/docker/web.Dockerfile` enforces the matching assert and OCI labels for `web`.

#### V8.10 CI (GitHub Actions)

```yaml
jobs:
  version: # computed once per run; every later job reads these outputs
    runs-on: ubuntu-latest
    outputs:
      version: ${{ steps.buildinfo.outputs.version }}
      base_version: ${{ steps.buildinfo.outputs.base_version }}
      build_number: ${{ steps.buildinfo.outputs.build_number }}
      commit_hash: ${{ steps.buildinfo.outputs.commit_hash }}
      build_date: ${{ steps.buildinfo.outputs.build_date }}
    steps:
      - uses: actions/checkout@v4
      - id: buildinfo
        run: make --no-print-directory buildinfo-env | sed -E 's/^([A-Z_]+)=/\L\1=/' >> "$GITHUB_OUTPUT"

  images:
    needs: version
    runs-on: ubuntu-latest
    env:
      VERSION: ${{ needs.version.outputs.version }}
      BUILD_NUMBER: ${{ needs.version.outputs.build_number }}
      COMMIT_HASH: ${{ needs.version.outputs.commit_hash }}
      BUILD_DATE: ${{ needs.version.outputs.build_date }}
    # build multi-arch with --build-arg for each, push by digest, sign, SBOM;
    # write release.json {version, images:{name: digest}}; tag with VERSION only after verification
```

`BUILD_DATE` must come from the `version` job so every image of the run carries the same date.

Implementation (`INF-IMAGES`, `D-022`): `.github/workflows/images.yml` runs asynchronously on `push` to `main` and `workflow_dispatch` (never a required PR check, never deploys), authenticates to GCP via Workload Identity Federation (`id-token: write`, no static keys), and runs `make images PUSH=1`. `scripts/release/images.sh` builds all six images (`hugo-cloud`, `hugod`, `hugo-boxd`, `hugo-fakes`, `hugo-healthshim`, `web`) with `scripts/buildinfo.sh --env` build args (`PUSH=0` builds into the local Docker daemon; `PUSH=1` builds `linux/amd64,linux/arm64` via `docker buildx`, pushes by digest to `<region>-docker.pkg.dev/<project>/hugo/<name>`, signs every digest reference with `cosign sign --yes` using keyless OIDC or `COSIGN_KEY`), and writes gitignored `dist/release.json`:

```json
{
  "version": "0.1.0.42.1a2b3c4d5",
  "baseVersion": "0.1.0",
  "build": 42,
  "commit": "1a2b3c4d5...",
  "shortHash": "1a2b3c4d5",
  "buildDate": "2026-12-11T00:00:00Z",
  "signed": true,
  "images": {
    "hugo-cloud": "<repo>/hugo-cloud@sha256:<64hex>",
    "hugod": "<repo>/hugod@sha256:<64hex>",
    "hugo-boxd": "<repo>/hugo-boxd@sha256:<64hex>",
    "hugo-fakes": "<repo>/hugo-fakes@sha256:<64hex>",
    "hugo-healthshim": "<repo>/hugo-healthshim@sha256:<64hex>",
    "web": "<repo>/web@sha256:<64hex>"
  }
}
```

`scripts/release/index.sh` verifies bucket existence via `gcloud storage buckets describe`, validates `dist/release.json` against `^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-f]{9}$`, integer `build`, 40-char lowercase hex `commit`, and all six `@sha256:` digests; refuses to overwrite any existing `releases/by-hash/<shortHash>`, `releases/<version>/release.json`, or `releases/by-build/<build>` entry (printing the existing version and exiting non-zero); redacts email addresses and bearer/OAuth tokens from any `gcloud` error output; writes immutable `releases/<version>/release.json`, `releases/by-build/<build>`, and `releases/by-hash/<shortHash>` (`--if-generation-match=0`); and monotonically advances `releases/latest` using optimistic concurrency (`--if-generation-match=<gen>`, retrying on `412 Precondition Failed`) only when incoming `(major, minor, rel, build) >= current` (each pointer containing `{"version", "build", "commit", "shortHash", "release": "releases/<version>/release.json"}`) in the releases GCS bucket (or `--local-dir` for offline tests).

---

### V9. Tests to require

- Both scripts print byte-identical output for the same environment, in every mode, and the precedence chain is covered (each env var set and unset, no git, upper-case SHA, `unknown` commit → `dev`).
- `FullVersion()` / `full_version()` / `resolveUiBuildInfo`: a 5-part stamp is returned as is; 3-part or `dev` is composed; unstamped → `0.0.0.0.dev`.
- `/healthz`: `200`, all `HealthMap` keys, `Cache-Control: no-store`, both headers, `HEAD` works, other methods `405` with headers, reachable without auth.
- Fleet: concurrent probes with the 2.5 s timeout; 5 s cache; required target down → `unreachable` row and `degraded`; optional target down → omitted; parity by version and by short hash, never by `dev`; anonymous detail hidden when `public_detail=false`; `429` after 60 req/min.
- Web: footer `ui-version` on every screen; reload prompt only when reachable and different; `/health` renders up, drift and unreachable reports (keep fixtures `fleetUp`, `fleetDrift`, `fleetDown`, `fleetAt(version)`).
- Deploy smoke: `allUp && allVersionMatch`, and `ui-version` equals the fleet reference version.
- A drift drill: deploy one service from another commit and check the `DRIFT` row, the drift note, the gauge going to 0, and the footer reload prompt.

---

### V10. Mistakes to avoid (lessons from Proofline)

1. **Wire the Vite `define` block in the first web ticket.** Proofline shipped `UI_BUILD_INFO` resolution and the footer, but the `define` block was left as a follow-up (gap G-149), so a production bundle can report `0.0.0.0.dev` while the backend reports the real version, and the footer shows a false "new version" prompt. V8.6 is the fix.
2. **Compute the version once per CI run.** Never call the script separately in each job; `BUILD_DATE` (and, on reruns, `GITHUB_RUN_NUMBER`) would differ and parity would fail.
3. **Never rebuild to promote.** Move digests. A rebuild produces a new build number and breaks VER-002.
4. **Do not let the health page go blank.** The unreachable fallback must list every known service as `DOWN`; an empty table hides an outage.
5. **Wrap third-party images with the healthshim**, or their rows will have no version and parity can never be true.
6. **Decide once whether heartbeat agents count in the rollups.** Proofline's fleet prober spec excludes them from `totalServices`/`upServices`/`matchedServices`, while the page spec says the counts include them (gap G-206). Pick one rule and write it in both places.
7. **Hide detail on prod.** `public_detail=false` on prod by default; the status page stays public but shows no hostnames or error text to anonymous viewers.
8. **Do not hard-code a version anywhere.** Every place reads the stamp (Go ldflags, Python `_buildinfo.py`, web `UI_BUILD_INFO`).

---

### V11. Client Version Policy and Mandatory Force-Update Gate (`CR-009`, `D-051`)

To support security hotfixes, breaking protocol changes, and zero-drift rollouts across Desktop (`macos`, `windows`, `linux`), Mobile (`ios`, `android`), Web PWA (`web`), and `hugod`, `hugo-cloud-api` maintains a runtime per-platform version policy (`client_version_policies` table in planned migration `0013_product_capabilities`, edited via S29 Operator Console without rebuilding or redeploying binaries):

- **Client headers:** every client HTTP request and WebSocket/tunnel handshake sends `X-Hugo-Client-Version: <version>` and `X-Hugo-Platform: <macos|windows|linux|ios|android|web|hugod>` stamped at build time (never hard-coded).
- **Public policy endpoint (implemented by `API-PLATFORM`):** `GET /api/v1/client/version-policy?platform=<p>` (`security: []`, `x-public-reason: clients must check force-update policy before auth`, `Cache-Control: no-store`) returns `{platform, min_supported_version, recommended_version, force_update, update_url, release_notes_url, message, updated_by, updated_at}`. Operators update per-platform policies via `PUT /api/v1/admin/client-version-policies/{platform}` (`platform:admin`, `Idempotency-Key`, writing an `audit_events` row).
- **Server enforcement middleware & `hugod` lockstep coordinator (`CAP-UPDATE-GATE`, implemented in `internal/cloud/versiongate/` and `internal/bot/selfupdate/`):**
  - `internal/cloud/versiongate/` (wired via `cmd/hugo-cloud/wire.go` `versiongate.WireApp` on both `RoleAPI` and `RoleHub`): caches `client_version_policies` in memory (`DefaultCacheTTL = 15s`, configurable via `HUGO_VERSION_POLICY_CACHE_TTL`, with immediate invalidation on operator `PUT /api/v1/admin/client-version-policies/{platform}` and cross-replica `ports.Bus` fan-out on `hugo.version_policy.changed`). When `HUGO_ENFORCE_CLIENT_VERSION=true` (default in staging/prod; `false` in local/dev/ci) and a request carries `X-Hugo-Client-Version` strictly below `min_supported_version` (by `(Major, Minor, Rel, Build)` semver/4-tuple comparison; `0.0.0.0.dev` exempt only when `HUGO_ENV=local` and `force_update=false`), `hugo-cloud-api` prepends the middleware ahead of auth/Casbin so both authenticated and unauthenticated API calls return HTTP `426 Upgrade Required` (`application/problem+json`, `code: "HUGO_FORCE_UPDATE_REQUIRED"`, `min_supported_version`, `current_version`, `update_url`, `message`), `hugo-cloud-hub` rejects outdated WS upgrades (`426` / `4426`) and immediately evicts active outdated WebSockets with close code `4426`, and `client.update.required` is published on `ports.Bus`. Requests without `X-Hugo-Client-Version` (SSO/OAuth callbacks, inbound webhooks, server-to-server calls) pass through unaffected.
  - `internal/bot/selfupdate/` (wired via `cmd/hugod/wire.go` `selfupdate.Wire`): background policy poller querying `GET /api/v1/client/version-policy?platform=hugod` with `X-Hugo-Client-Version` and `X-Hugo-Platform`, emitting `client.update.required`, staging Ed25519-signed and SHA-256-verified binaries atomically under `<DataDir>/updates/`, and coordinating Desktop app lockstep handoff (`PrepareDesktopLockstep` / `ConfirmLockstepApply` / `Rollback`).
- **Exempt routes:** `/healthz`, `/api/v1/healthz`, `/api/v1/client/version-policy`, `/api/v1/auth/logout`, and `/api/v1/admin/client-version-policies/*` (`platform:admin`) are never blocked by `426` so health probes, update bootstrap, clean sign-out, and Operator Console recovery always work even if a bad minimum version is set.
- **Client UX:**
  - **Soft update (`current < recommended_version`, `>= min_supported_version`):** dismissible update banner + background download (Desktop Sparkle/Velopack/AppImage + `hugod` lockstep, Web SW update prompt).
  - **Force update (`426` / `4426` / `current < min_supported_version`):** non-dismissible `ForceUpdateScreen` (`force-update-screen`) that suspends API/WS traffic and presents the platform-native action (`Install & Restart` on Desktop, App Store / Play Immediate on Mobile, Service Worker cache bust + reload on Web PWA).

---

### V12. Universal Build Version Surfacing Across All Client Surfaces (`CR-017`, `CAP-UI-VERSION-FOOTER`)

Every HuGo client, service, extension, and CLI MUST display the exact 5-part stamped build version (`Major.Minor.Rel.Build.Hash`) derived strictly at build time from root `VERSION` + `scripts/buildinfo.sh` / `tooling/buildinfo.mjs` (never hard-coded, never reading git or CI env at runtime):

| Client / Surface | Where version is surfaced | Required elements / test IDs / headers | Stamp mechanism |
| --- | --- | --- | --- |
| **Web App & Portal (`apps/web/`)** | Persistent small footer rendered on every route (including `/login`, `/auth/app-complete`, `/settings/profile`, `/health`, portal, and admin routes) + clickable `About HuGo` dialog | `data-testid="app-version-footer"`, `data-testid="ui-version"`, `data-testid="about-dialog-open"`, `data-testid="about-dialog"`, `data-testid="about-version-copy"`, `data-testid="about-open-health"`, `data-testid="ui-version-update"` | Vite `define` via `tooling/buildinfo.mjs` → `UI_BUILD_INFO` |
| **Flutter Desktop & Mobile (`apps/hugo_app/`)** | Persistent compact footer in Settings (`S22`) / shell drawer + native `About HuGo` dialog/screen (macOS App menu → About, Windows/Linux Help → About, iOS/Android Settings → About) showing app version, build number, short commit hash, build date, OS platform, connected `hugod` version, and fleet API parity (`MATCH`/`DRIFT`) | `Key('app-version-footer')`, `Key('ui-version')`, `Key('about-dialog-open')`, `Key('about-dialog')`, `Key('about-version-copy')`, `Key('about-open-health')`, `Key('ui-version-update')` | `apps/hugo_app/tool/buildinfo.dart` (`scripts/buildinfo.sh --json` → `--dart-define`) → `UiBuildInfo.fromEnvironment()` |
| **Browser Extension (`apps/extension/`)** | Compact footer in extension popup + `About` section in extension options page | `data-testid="ext-version-footer"`, `data-testid="ext-about-version"`, `data-testid="ext-version-copy"` | Build-time injection from `tooling/buildinfo.mjs` → `globalThis.__HUGO_BUILD_INFO__` |
| **CLI & Daemons (`hugo`, `hugod`, `hugo-cloud`, `hugo-boxd`, `hugo-healthshim`, `hugo-fakes`)** | `--version` / `hugo version` output, `GET /healthz`, `GET /version`, and HTTP response headers on every API response | `X-Hugo-Version`, `X-Hugo-Commit`, `X-Hugo-Client-Version`, `X-Hugo-Platform` | Go `-ldflags` from `scripts/buildinfo.sh --ldflags` → `internal/buildinfo` |

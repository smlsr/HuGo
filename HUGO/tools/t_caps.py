from common import T, REG, BASE
from model import api as API

# ---------------------------------------------------------------- BOX: computer image, hugo-boxd, providers
T("BOX-IMAGE", "Computer image: Debian, Xvfb, Chromium, hugo-boxd, headless hugod", "BOX", 10,
  "One image serves every provider; it carries the box agent and a headless bot daemon so a companion is a full device that can run bots when the host is off.",
  "images/computer/", [
   "images/computer/Dockerfile :: Debian slim, Xvfb, fluxbox, Chromium with managed policy, xdotool, x11vnc, fonts, Node, Python, git, bubblewrap, `hugo-boxd` and `hugod`; version args, assert and OCI labels",
   "images/computer/start.sh :: supervisor starting hugo-boxd, then hugod when `HUGO_COMPANION_LINK` is set; unprivileged user `hugo` with home `/home/hugo`",
   "images/computer/chrome-policy.json :: no first-run, no extension installs outside the allowlist, downloads to the workspace",
   "tests/infra/computer_image_test.sh :: container starts, `/healthz` of boxd answers, Chromium launches headless"],
  ["Given the image, when a container starts with HUGO_BOX_TOKEN, then hugo-boxd answers `/healthz` with the image's 5-part version within 10 s.",
   "!Given no HUGO_BOX_TOKEN, when it starts, then hugo-boxd exits 1 with `HUGO_BOX_TOKEN required`."],
  ["INF-IMAGES", "CON-PORTS-COMPUTER"], test="bash tests/infra/computer_image_test.sh", basis="one Dockerfile and supervisor")

T("BOX-TRANSPORT", "hugo-boxd transport: WebSocket, yamux, token and key pinning", "BOX", 8,
  "hugod drives the box over one authenticated connection; the token and pinned key are what stop anyone else on the network driving a bot's computer.",
  "cmd/hugo-boxd/", [
   "cmd/hugo-boxd/main.go :: serves `/box` (WebSocket + yamux, JSON-RPC 2.0 per stream) and `/healthz`; bearer `HUGO_BOX_TOKEN`; generates an Ed25519 identity on first start",
   "internal/boxproto/client.go :: `ports.Box` client used by hugod with key pinning on first connect and reconnect",
   "internal/boxproto/relay.go :: fallback path through the cloud tunnel hub when no direct route exists",
   "internal/boxproto/boxproto_test.go :: auth failure, pin mismatch, relay path"],
  ["Given a correct token, when hugod connects, then the Health RPC returns the box version and the key is pinned.",
   "!Given the box presents a different key on reconnect, when hugod connects, then it refuses with `box_key_changed` and raises an event."],
  ["BOX-IMAGE"], process="hugo-boxd", verify="on the local stack `hugo computers health local` prints UP with the 5-part version.", test="go test ./internal/boxproto/... ./cmd/hugo-boxd/...", basis="server, client and relay")

def BOXS(id, name, pkg, hours, why, detail, ac, neg):
    T(id, f"hugo-boxd service: {name}", "BOX", hours, why, f"internal/box/{pkg}/", [
        f"internal/box/{pkg}/{pkg}.go :: {detail}",
        f"internal/box/{pkg}/{pkg}_test.go :: runs inside the computer image in CI (`make test FACET=box`)"],
      [ac, "!" + neg], ["BOX-TRANSPORT"], test=f"go test ./internal/box/{pkg}/...", basis="one RPC service")

BOXS("BOX-EXEC", "Exec", "exec", 8, "Shell is the base tool; commands must stream, time out and die with their process group.", "Exec RPC with argv, cwd, env, timeout, streamed stdout and stderr chunks, process-group kill on cancel, output cap 10 MB", "Given `sleep 1; echo done`, when executed, then chunks stream and the exit code is 0.", "Given a 1 s timeout on `sleep 60`, when it expires, then the whole process group is gone and `timed_out` is true.")
BOXS("BOX-FILES", "Files", "files", 6, "File tools, uploads and the file browser all use this; traversal out of the home directory must be impossible.", "read, write, list, stat, watch under `/home/hugo` with symlink-safe path resolution and 100 MB per file", "Given a write then a read of `workspace/a.txt`, when compared, then the bytes match.", "Given a symlink pointing outside home, when read through it, then the RPC returns a path-escape error.")
BOXS("BOX-CHROME", "Chrome per bot profile over CDP", "chrome", 10, "Each bot needs its own persistent browser identity, and a hung Chrome must be restarted without losing the profile.", "starts Chromium per bot with a persistent profile dir and `--remote-debugging-pipe`, proxies CDP sessions to hugod, checks liveness within 2 s before each use, restarts a hung browser at most once per 10 minutes", "Given two bots, when both open a page, then they run separate Chrome processes with separate profile directories.", "Given Chrome is SIGSTOPped, when three liveness checks fail, then it is killed and restarted on the same profile and `computer.browser_restarted` is emitted; a second hang inside 10 minutes fails the screen instead.")
BOXS("BOX-SCREEN", "Screen stream and input", "screen", 10, "People watch and take over through this stream; view and control must be separate capabilities.", "lazy Xvfb display per active bot, x11vnc behind a token-protected gateway with separate revocable view and control capabilities, xdotool pointer and keyboard injection with a fenced control lease", "Given a view capability, when a client connects, then frames arrive and input events are rejected.", "Given a stale control lease, when input is sent, then it is rejected with `lease_lost`.")
BOXS("BOX-PTY", "Interactive terminal", "pty", 6, "A person must be able to open a real terminal on a companion from any client.", "PTY session RPC with resize, 30-minute idle close, audit start and end events with actor", "Given a PTY session, when `whoami` is typed, then `hugo` is echoed back.", "Given 30 idle minutes, when the timer fires, then the session closes and an audit end event is written.")

def PROV(id, name, pkg, hours, detail, neg, vendors):
    T(id, f"Computer provider: {name}", "BOX", hours,
      f"Bots choose their computer; the {name} provider only creates, starts, stops and destroys machines and tells hugod how to reach hugo-boxd.",
      f"internal/computer/{pkg}/", [
        f"internal/computer/{pkg}/{pkg}.go :: `ports.Provider`: {detail}",
        f"internal/computer/{pkg}/{pkg}_test.go :: recorded-HTTP or local tests plus the provider conformance suite against the hugo-fakes double"],
      [f"Given the conformance suite, when it runs against the {name} provider and its double, then create, exec, stop, start, persistence and destroy all pass.", "!" + neg],
      ["CON-PORTS-COMPUTER", "BOX-TRANSPORT", "INF-FAKES-PROVIDERS"], vendors=vendors, basis="one adapter with conformance")

PROV("PROV-DOCKER", "local Docker", "docker", 8, "Docker Engine API; named volume per computer for `/home/hugo`; loopback port mapping for the box endpoint; labels for cleanup", "Given Docker is not running, when Create is called, then the error is `computer.ErrProviderUnavailable` with the daemon hint.", ["Docker"])
PROV("PROV-FLY", "Fly Machines", "fly", 10, "Machines REST API: one app per account, one volume per computer mounted at `/home/hugo`, service on 443 to port 7718, endpoint `wss://<app>.fly.dev/box` with `fly-force-instance-id`", "Given a create that returns 5xx after the machine exists, when retried by the lifecycle, then no second machine is created (idempotent by name).", ["Fly.io"])
PROV("PROV-E2B", "E2B sandboxes", "e2b", 10, "REST API with a custom template built from the computer image; pause and resume; no SDK-level retries; rate limits mapped to `ErrRateLimited`", "Given a 429 from the API, when Create returns, then the error is `computer.ErrRateLimited` and idle sleep is deferred, not failed.", ["E2B"])

T("PROV-LIFECYCLE", "Computer lifecycle: lazy start, idle sleep, leases, cleanup sweep", "BOX", 12,
  "Idle machines cost money and orphaned ones leak sessions; lifecycle rules are shared by every provider.",
  "internal/computer/lifecycle/", [
   "internal/computer/lifecycle/manager.go :: wake on first use, idle sleep after 15 minutes with no run and no viewer (pause, suspend or stop per capability), `always_on` exemption, wake duration metric",
   "internal/computer/lifecycle/lease.go :: single-controller lease with a fencing token for bot, takeover and teach",
   "internal/computer/lifecycle/sweep.go :: hourly job listing provider machines by label and destroying any without a `computers` row for 24 h",
   "internal/computer/lifecycle/lifecycle_test.go :: fake clock: sleep, wake, lease takeover, sweep"],
  ["Given no run and no viewer for 15 minutes, when the timer fires, then the computer is stopped and its state event is published.",
   "!Given a person holds the control lease, when the bot tries to act, then it gets `lease_held` and waits for hand-back."],
  ["CON-PORTS-COMPUTER", "DB-COMPUTERS"], metrics=["hugo.computer.state:gauge:1", "hugo.computer.wake.duration:histogram:s"], basis="manager, lease and sweep on a fake clock")

# ---------------------------------------------------------------- BRW: browser tools
def BRW(id, summary, pkg, hours, why, delivers, acs, blockers=("BRW-SESSION",), **kw):
    T(id, summary, "BRW", hours, why, f"internal/browser/{pkg}/", delivers, acs, list(blockers), fixtures="Fixture sites served by hugo-fakes under /fake/sites/ (crm, shop, login).", **kw)

BRW("BRW-SESSION", "Browser sessions over chromedp, one profile per bot", "session", 8,
    "Every browser tool needs a session bound to the right bot profile on the right computer.",
    ["internal/browser/session/session.go :: opens a chromedp allocator over the box CDP proxy for a bot, tracks tabs and frames, closes on run end, exposes `Run(actions…)`",
     "internal/browser/session/session_test.go :: two bots in parallel keep separate cookies on the fixture login site"],
    ["Given two bots signed in as different fixture users, when each loads the account page, then each sees its own user.",
     "!Given the computer is asleep, when a session is requested, then lifecycle wakes it and the session opens, or fails with `computer_unavailable` after 90 s."],
    blockers=("BOX-CHROME", "PROV-LIFECYCLE", "RUN-LOOP"))
BRW("BRW-SNAPSHOT", "browser_snapshot: accessibility tree with stable refs", "snapshot", 12,
    "The model never sees raw HTML; refs are how it names an element, and sensitive values must never appear.",
    ["internal/browser/snapshot/snapshot.go :: builds the compact tree from `Accessibility.getFullAXTree` including iframes, with roles, names, states",
     "internal/browser/snapshot/refs.go :: one ref counter per browser, refs stable while the backend node lives, stale ref error telling the model to snapshot again",
     "internal/browser/snapshot/sensitive.go :: masks values of password, OTP, card, token and similar fields by type, autocomplete, name, id, placeholder and label",
     "internal/browser/snapshot/snapshot_test.go :: golden snapshots of the fixture CRM, ref stability across two snapshots, masking"],
    ["Given the fixture CRM leads page, when snapshotted twice, then the Export button has the same ref both times.",
     "!Given a filled password field, when snapshotted, then its value is empty in the tree and in the event log."])
BRW("BRW-ACTIONS", "Browser actions: navigate, click, type, select, press, wait", "actions", 12,
    "Actions resolve refs to nodes and dispatch trusted input; each is a tool the policy gate classifies.",
    ["internal/browser/actions/actions.go :: tools `browser_navigate`, `browser_click`, `browser_type`, `browser_select`, `browser_press`, `browser_wait` registered with the loop, each returning a short result and a fresh ref hint",
     "internal/browser/actions/pageinfo.go :: `PageInfo` (button label, field names, URL path) handed to policy classification",
     "internal/browser/actions/actions_test.go :: the three-step fixture task end to end with the fake engine"],
    ["Given the scripted three-step task, when the run executes, then the fixture CRM shows the export as requested.",
     "!Given a stale ref, when clicked, then the tool returns `stale_ref` and performs no click."],
    blockers=("BRW-SNAPSHOT", "POL-KINDS"))
BRW("BRW-EXTRACT", "Structured extract, screenshot, tabs, upload and download", "extract", 10,
    "Bots need data out of tables and files in and out of pages without another model call or a path outside the workspace.",
    ["internal/browser/extract/extract.go :: `browser_extract(ref, schema)` returning rows from tables and lists; `browser_screenshot`",
     "internal/browser/extract/files.go :: `browser_upload` from the workspace and `browser_download` into it; `browser_tabs`",
     "internal/browser/extract/extract_test.go :: 25-row fixture table to JSON, download lands in the workspace"],
    ["Given the 25-row leads table, when extracted with a three-field schema, then 25 objects are returned.",
     "!Given an upload path outside the workspace, when called, then the tool refuses."],
    blockers=("BRW-ACTIONS",))
BRW("BRW-LIVE", "Live view: screencast relay and takeover", "live", 10,
    "Watching a bot work and taking over to sign in are core to trust; frames and input must flow through the same fenced lease.",
    ["internal/browser/live/screencast.go :: `Page.startScreencast` frames relayed at up to 10 fps to subscribers",
     "internal/browser/live/takeover.go :: takeover acquires the control lease, forwards pointer and keyboard events, hand-back releases it",
     "internal/browser/live/live_test.go :: frame rate cap, input rejected without the lease"],
    ["Given a viewer, when the bot navigates, then at least one new frame arrives within 1 s.",
     "!Given no takeover, when a viewer sends input, then it is dropped and logged once."],
    blockers=("BRW-SESSION", "BOX-SCREEN"), metrics=["hugo.browser.frames:counter:1"])
BRW("BRW-SIGNIN", "Sign-in handoff and secret typing", "signin", 8,
    "Bots never solve CAPTCHAs or see passwords; the person signs in and saved secrets are typed by the daemon.",
    ["internal/browser/signin/requests.go :: sign-in request lifecycle (open, taken over, finished, cancelled) backing `request_sign_in`",
     "internal/browser/signin/secret_type.go :: `browser_type` with `{secret: name}` reads the keychain and types it; the model and the log see only the name",
     "internal/browser/signin/signin_test.go :: fixture login flow with takeover; secret never in events"],
    ["Given the fixture login page, when the person takes over, signs in and finishes, then the run resumes on the signed-in page.",
     "!Given `browser_type` with a secret name that does not exist, when called, then the tool returns `unknown_secret` and types nothing."],
    blockers=("BRW-LIVE", "RUN-ASK", "BRW-ACTIONS"))
BRW("BRW-SITEPOLICY", "Per-site allow, ask and block lists", "sitepolicy", 6,
    "A bot must not wander onto banking or health sites; the default blocklist cannot be overridden by a bot.",
    ["internal/browser/sitepolicy/policy.go :: evaluates navigation and typing against per-bot site lists and the built-in blocklist, feeding `action.site` to the policy engine",
     "internal/browser/sitepolicy/defaults.yaml :: default blocked categories with domain patterns",
     "internal/browser/sitepolicy/policy_test.go :: allow, ask, block, redirect into a blocked site"],
    ["Given a site on the bot's allow list, when navigated, then no card is shown.",
     "!Given a redirect that lands on a blocked domain, when it completes, then the tab is closed and the tool returns `blocked_site`."],
    blockers=("BRW-ACTIONS", "POL-ENGINE"))

# ---------------------------------------------------------------- MCP
def MCP(id, summary, pkg, hours, why, delivers, acs, blockers, **kw):
    T(id, summary, "MCP", hours, why, f"internal/mcp/{pkg}/", delivers, acs, list(blockers), fixtures="hugo-fakes MCP fixture server at /fake/mcp (plain, ?auth=bearer, ?auth=oauth).", **kw)

MCP("MCP-REGISTRY", "MCP server registry and session manager", "registry", 10,
    "The registry decides which servers exist, where they run and which bots see them; every other MCP ticket hangs off it.",
    ["internal/mcp/registry/config.go :: `ServerConfig` with transport, runs_on (host, computer, cloud, gateway), scope, source, secret refs",
     "internal/mcp/registry/manager.go :: one live session per enabled server, connect and close, tool namespacing `server__tool`, registration into the loop's tool registry for granted bots",
     "internal/mcp/registry/appliers.go :: command appliers for create, update, delete, enable",
     "internal/mcp/registry/manager_test.go :: grant visibility, namespacing collisions, restart on config change"],
    ["Given a server granted to bot atlas only, when another bot lists tools, then the server's tools are absent.",
     "!Given two servers exposing `search`, when both are granted, then the tools are `a__search` and `b__search` with no collision."],
    ("CON-PORTS-MCP", "DB-MCP-SKILLS", "RUN-LOOP"))
MCP("MCP-STDIO", "MCP stdio transport on host and inside a computer", "stdio", 8,
    "Local servers are commands; they must run sandboxed where possible and inside the companion when they should stay up.",
    ["internal/mcp/stdio/stdio.go :: `CommandTransport` launch with resolved secret env, bubblewrap wrap on Linux hosts, restart policy",
     "internal/mcp/stdio/inbox.go :: `runs_on: computer` starts the command through `ports.Box.Exec` and bridges stdio",
     "internal/mcp/stdio/stdio_test.go :: a fixture stdio server, env secrets never logged"],
    ["Given a fixture stdio server, when connected, then its tools are listed.",
     "!Given the command exits immediately, when connect runs, then the error is `mcp.ErrUnreachable` with the last stderr line and no retry storm."],
    ("MCP-REGISTRY",))
MCP("MCP-HTTP", "MCP streamable HTTP and SSE transports", "http", 8,
    "Most SaaS servers are remote; both remote transports must work with headers, timeouts and classified errors.",
    ["internal/mcp/http/http.go :: streamable HTTP and SSE client transports with resolved header secrets, 30 s call timeout, error classes auth_required, unreachable, timeout, protocol",
     "internal/mcp/http/http_test.go :: fixture server plain and bearer, 401 classification, timeout"],
    ["Given the fixture server with a bearer header, when connected, then four tools are listed.",
     "!Given a 401, when connect returns, then the class is `auth_required` and the header names to check are included."],
    ("MCP-REGISTRY",))
MCP("MCP-OAUTH", "MCP OAuth 2.1 with dynamic client registration", "oauth", 12,
    "Sign-in to SaaS servers must be one click; tokens stay on the device that holds the connection.",
    ["internal/mcp/oauth/flow.go :: discovery from the 401 resource metadata, dynamic registration with manual client fallback, PKCE, loopback redirect on desktop and the cloud callback for mobile and companions",
     "internal/mcp/oauth/tokens.go :: keychain storage, single-flight refresh across processes, one sign-in card on refresh failure",
     "internal/mcp/oauth/oauth_test.go :: fixture `?auth=oauth` flow, refresh race, revoked token"],
    ["Given the OAuth fixture, when `startMcpOAuth` then the callback complete, then the server connects and lists tools.",
     "!Given two concurrent calls with an expired token, when both run, then exactly one refresh request is made."],
    ("MCP-HTTP",))
MCP("MCP-PASTE", "Paste-anything parser for adding a server", "paste", 6,
    "People have a URL, a CLI line or a JSON block; one box that understands all of them removes the main setup friction.",
    ["internal/mcp/paste/parse.go :: parses a URL, `claude mcp add …`, `claude mcp add-json …`, `npx`/`uvx`/`docker run` lines and `mcpServers` JSON into ServerConfig drafts; placeholders and shell variables become requested fields, never saved values",
     "internal/mcp/paste/parse_test.go :: 20 sample pastes from `fixtures/data/mcp/pastes/`"],
    ["Given `npx -y @modelcontextprotocol/server-github`, when parsed, then a stdio draft with that command is returned.",
     "!Given a header value `YOUR_API_KEY`, when parsed, then the draft lists it as a missing secret and does not store the literal."],
    ("MCP-REGISTRY",))
MCP("MCP-POLICY", "Per-tool policy, annotations, limits and health", "toolpolicy", 10,
    "Tool results are untrusted and can be huge; per-tool policy and limits keep a server from flooding context or acting unasked.",
    ["internal/mcp/toolpolicy/policy.go :: per-tool allow, ask, block with defaults from annotations (readOnlyHint allows; destructive, send, pay ask)",
     "internal/mcp/toolpolicy/limits.go :: results over 64 KB saved to the workspace with head, tail and pointer; images downscaled; structured content kept verbatim to the limit",
     "internal/mcp/toolpolicy/health.go :: 60 s ping, three failures mark unhealthy and post one reconnect card",
     "internal/mcp/toolpolicy/toolpolicy_test.go :: `big_result`, annotation defaults, single reconnect card"],
    ["Given `big_result`, when called, then the model sees a head, a tail and a file path and the file holds 200 KB.",
     "!Given `send_note` with default policy, when called in full mode, then the policy engine still asks (kind send)."],
    ("MCP-REGISTRY", "POL-ENGINE"), metrics=["hugo.mcp.server.health:gauge:1"])
MCP("MCP-EXTRAS", "MCP resources, prompts, elicitation and tool budgeting", "extras", 10,
    "Servers offer more than tools, and a bot with hundreds of tools needs a search tool instead of every schema.",
    ["internal/mcp/extras/resources.go :: list and read resources, attach to a message, subscriptions feeding watch triggers",
     "internal/mcp/extras/prompts.go :: prompts as slash commands",
     "internal/mcp/extras/elicit.go :: elicitation requests become question cards",
     "internal/mcp/extras/budget.go :: above 40 granted tools, expose `tools_search` plus the 15 most recently used",
     "internal/mcp/extras/extras_test.go :: each feature against the fixture"],
    ["Given 60 granted tools, when context is assembled, then 16 tool specs are sent including `tools_search`.",
     "!Given an elicitation the person declines, when answered, then the server receives `decline` and the tool call ends cleanly."],
    ("MCP-REGISTRY", "RUN-ASK"))
MCP("MCP-SERVE", "hugo mcp serve: HUGO as an MCP server", "serve", 8,
    "Other MCP clients should be able to drive HUGO bots; the exposed surface is limited and excludes approvals and credentials.",
    ["internal/mcp/serve/server.go :: stdio MCP server exposing tools to list bots, send a message, read a transcript, list and run routines; no approvals, deletion, settings or credentials",
     "cmd/hugo/mcp.go :: `hugo mcp serve`",
     "internal/mcp/serve/server_test.go :: tool list is exactly the allowed set"],
    ["Given an MCP client, when it calls `send_message` for bot atlas, then the scripted reply text is returned.",
     "!Given the tool list, when inspected, then no tool can answer an approval or read a secret."],
    ("RUN-CLI",))
T("MCP-GATEWAY", "Cloud MCP gateway: account connections and token vault", "MCP", 14,
  "SaaS MCP sign-ins should happen once per account and keep working when a bot fails over to a companion; the gateway holds the connection in the cloud.",
  "internal/cloud/mcpgateway/", [
   "internal/cloud/mcpgateway/gateway.go :: `mcpGateway` endpoint speaking streamable HTTP MCP to devices, multiplexing the account's granted gateway servers with namespaced tools",
   "internal/cloud/mcpgateway/vault.go :: OAuth tokens envelope-encrypted with KMS in `mcp_gateway_connections`, single-flight refresh",
   "internal/cloud/mcpgateway/events.go :: server-sent events from gateway servers become `app_event` triggers",
   "internal/cloud/mcpgateway/gateway_test.go :: two devices share one connection, cross-tenant isolation, direct mode untouched"],
  ["Given the OAuth fixture connected once for acme, when host and companion each list tools through the gateway, then both see them without a second sign-in.",
   "!Given a device of account globex, when it calls the gateway, then it sees none of acme's servers."],
  ["MCP-OAUTH", "DB-MCP-SKILLS", "AUTH-ENFORCER"], api=["mcpGateway"], vendors=["Cloud KMS"], basis="gateway endpoint, vault and events")

# ---------------------------------------------------------------- SKL / TCH
def SK(id, summary, lane, pkg, hours, why, delivers, acs, blockers, **kw):
    T(id, summary, lane, hours, why, f"internal/{pkg}/", delivers, acs, list(blockers), **kw)

SK("SKL-LOADER", "Skill loader: SKILL.md, manifest.json, replay.yaml", "SKL", "skills/loader", 8,
   "Skills are folders other tools also read; the loader must accept the common format exactly and reject broken ones loudly.",
   ["internal/skills/loader/loader.go :: front-matter parse (name up to 80, description up to 2000), optional manifest and replay, folder digest, sources authored, taught, saved_by_bot, plugin, builtin",
    "internal/skills/loader/index.go :: per-bot index of name and description for the system prompt; `skill_use(name)` loads the body",
    "internal/skills/loader/loader_test.go :: the example skill from `examples/skills/linkedin-post/`, missing front matter, oversized description"],
   ["Given the example skill folder, when loaded, then name, description, manifest and replay are populated and the digest is stable.",
    "!Given a SKILL.md without `description`, when loaded, then the error is `ErrMissingFrontMatter` naming the folder."],
   ("DB-MCP-SKILLS", "RUN-LOOP"))
SK("SKL-STORE", "Skill revisions, save-by-bot with approval, rollback", "SKL", "skills/store", 10,
   "A bot can rewrite its own skills; every save is a revision a person approved, with one-click rollback.",
   ["internal/skills/store/store.go :: create, update, delete with revisions and digests; sync as events and command appliers",
    "internal/skills/store/save_tool.go :: `skill_save` tool showing the whole text bound to its hash on an approval card; tainted runs always ask",
    "internal/skills/store/store_test.go :: revision history, rollback, tainted save asks in full mode"],
   ["Given a bot calls `skill_save`, when the card is approved, then revision 2 exists and the bot's index shows the new description.",
    "!Given the text on the card differs from the text saved (hash mismatch), when applied, then the save is refused."],
   ("SKL-LOADER", "POL-CARDS"))
SK("SKL-IMPORT", "Import skills from GitHub and propose skills automatically", "SKL", "skills/importer", 8,
   "People bring existing skill catalogs, and bots should propose skills from successful work without ever activating them on their own.",
   ["internal/skills/importer/github.go :: fetch a repo or folder URL at a pinned commit, preview supported skills, add; scripts in imported skills are never executed",
    "internal/skills/importer/autolearn.go :: after a successful run of five or more tool calls with no matching skill, the upkeep model drafts a proposal queued for review",
    "internal/skills/importer/importer_test.go :: recorded GitHub fixture, proposal never auto-enabled"],
   ["Given a fixture repo with three skills, when previewed and added, then three skills exist pinned to the commit.",
    "!Given an auto-learned proposal, when created, then it is disabled until a person accepts it."],
   ("SKL-STORE",), vendors=["GitHub API (recorded)"])

SK("TCH-RECORDER", "Teach recorder: DOM-semantic capture over CDP", "TCH", "teach/recorder", 12,
   "The recorder captures the element each action hit so skills survive layout changes; it must never record secrets.",
   ["internal/teach/recorder/recorder.go :: `Start` adds the `__hugoTeach` binding and the injected script on every new document, ingests events, attaches a pre-action frame, enforces the 10-minute limit; the bot holds no control lease while recording",
    "internal/teach/recorder/recorder.js :: click, change, key and navigation listeners producing Target descriptors (role, name, test id, CSS, label, landmarks) and a sensitivity check",
    "internal/teach/recorder/event.go :: `Event` and `Target` types and the redactor",
    "internal/teach/recorder/protected.go :: Protected input mode routing keystrokes to the page without recording",
    "internal/teach/recorder/recorder_test.go :: fixture CRM demo produces the expected event list; password field recorded as sensitive with empty value"],
   ["Given a demo on the fixture CRM (open leads, filter, export), when recording stops, then events.jsonl holds navigate, click, input and click with role and name targets.",
    "!Given typing into a password field, when recorded, then the event has `sensitive: true` and no value.",
    "~Given 10 minutes elapse, when the limit hits, then recording stops by itself and a draft is still produced."],
   ("BRW-SESSION", "PROV-LIFECYCLE", "DB-MCP-SKILLS"))
SK("TCH-COMPILE", "Teach compile: deterministic pass and model pass to a draft skill", "TCH", "teach/compile", 12,
   "A raw recording is noise; two passes turn it into a readable skill with parameters, checks and approval boundaries.",
   ["internal/teach/compile/normalize.go :: merge keystrokes, collapse drags, drop no-op clicks, redact, emit `replay.yaml`",
    "internal/teach/compile/draft.go :: upkeep-model pass producing SKILL.md with when to use, inputs, steps, how to check, what to return, approval boundaries, failure handling",
    "internal/teach/compile/prompt.md :: the compile prompt with the default approval and failure wording",
    "internal/teach/compile/compile_test.go :: golden replay.yaml for the fixture demo; draft has all seven sections with the fake engine"],
   ["Given the fixture recording, when compiled, then replay.yaml has three steps with role and name finders and the draft lists `date range` as an input.",
    "!Given a recording with zero actionable events, when compiled, then the result is `empty_recording` and no skill is drafted."],
   ("TCH-RECORDER", "SKL-LOADER"))
SK("TCH-REPLAY", "Replay runner: fast replay with guided fallback", "TCH", "teach/replay", 12,
   "A taught skill should run without a model when the page has not changed and fall back to the model when it has.",
   ["internal/teach/replay/runner.go :: executes replay.yaml steps (click, type, select, upload, approve, expect) with finder strategies in order, parameter templating and `no_retry`",
    "internal/teach/replay/fallback.go :: on a missing target or failed expect, hands the remaining steps to the guided loop with the step context",
    "internal/teach/replay/tool.go :: `skill_use` chooses fast or guided; `testSkill` forces approvals to ask",
    "internal/teach/replay/replay_test.go :: happy fast replay, renamed button triggers fallback, approve step reaches the policy gate"],
   ["Given the compiled fixture skill, when run fast, then it completes with zero model calls.",
    "!Given the Export button is renamed, when run fast, then the runner falls back to guided at that step and the run still completes with the fake engine."],
   ("SKL-LOADER", "BRW-ACTIONS", "POL-CARDS"))
SK("TCH-SESSION", "Teach sessions: start, stop, draft card, save, test", "TCH", "teach/session", 8,
   "The flow a person sees ties recorder, compile and replay together and ends in a draft card they can edit.",
   ["internal/teach/session/session.go :: session state machine recording, compiling, drafted, saved, expired; local handlers for the four teach operations",
    "internal/teach/session/card.go :: draft-skill card event with editable fields and actions Save, Test, Add to routine",
    "internal/teach/session/session_test.go :: full flow with fakes, expiry"],
   ["Given a stopped session, when the draft is fetched, saved and tested, then a skill exists and a test run is started in ask mode.",
    "!Given a second start while one is recording for the same bot, when called, then the response is 409 `teach_in_progress`."],
   ("TCH-COMPILE", "TCH-REPLAY", "SKL-STORE"))

# ---------------------------------------------------------------- RTN
def RT(id, summary, pkg, hours, why, delivers, acs, blockers, **kw):
    T(id, summary, "RTN", hours, why, f"internal/routines/{pkg}/", delivers, acs, list(blockers), **kw)

RT("RTN-FIRE", "Routine model, fire ids and the claim", "fire", 6,
   "The deterministic fire id and the unique claim are the whole double-run defence; both schedulers share this code.",
   ["internal/routines/fire/fire.go :: `FireID(routineID, triggerID, scheduledAt, eventID)` and `Fire` calling `ClaimFire` then dispatch",
    "internal/routines/fire/fire_test.go :: same inputs same id, minute truncation, concurrent claims"],
   ["Given two schedulers fire the same routine for the same minute, when both claim, then exactly one dispatches.",
    "!Given different event ids for a webhook trigger, when fired, then two distinct runs are dispatched."],
   ("DB-ROUTINES",))
RT("RTN-SCHED-CLOUD", "Cloud scheduler with dispatch to the lease holder", "cloud", 12,
   "Clock triggers must fire when every device is asleep; the cloud scheduler computes fires and wakes whichever device should run.",
   ["internal/routines/cloud/scheduler.go :: leader-elected cron over enabled schedule and once triggers with IANA zones; reload on routine change",
    "internal/routines/cloud/dispatch.go :: writes the `routine_runs` row, resolves the lease holder, wakes a sleeping companion through its provider, sends `routine.fire`",
    "internal/routines/cloud/late.go :: lateness windows (1 h schedules, 24 h once) and `skipped_late` reporting",
    "internal/routines/cloud/cloud_test.go :: fake clock: fire, offline then late within window, beyond window"],
   ["Given a weekday 08:00 America/New_York routine, when the fake clock passes it, then one `routine.fire` command is enqueued for the lease holder.",
    "!Given no device is reachable for two hours, when one reconnects, then the fire is recorded `skipped_late` and reported, not run."],
   ("RTN-FIRE", "CON-PORTS-CORE>pkg/ports/remote.go", "PROV-LIFECYCLE"), process="hugo-cloud-scheduler", metrics=["hugo.routine.fires:counter:1", "hugo.routine.fire.lateness:histogram:s"],
   verify="on the seeded stack `hugo routines run-now morning-brief` then `hugo routines runs morning-brief` shows one run with status done.")
RT("RTN-SCHED-LOCAL", "Local scheduler and offline clock triggers", "local", 8,
   "A bot with no cloud connection must still fire its clock routines, using the same fire id so nothing repeats after reconnect.",
   ["internal/routines/local/scheduler.go :: fires local-only triggers always and clock triggers only while the cloud is unreachable; records the same fire id locally",
    "internal/routines/local/reconcile.go :: on reconnect, uploads local fire rows so the cloud drops its pending copies",
    "internal/routines/local/local_test.go :: offline fire then reconnect yields one run"],
   ["Given the cloud is unreachable at fire time, when the local scheduler fires and the bot later reconnects, then the cloud records the same fire id and dispatches nothing.",
    "!Given the cloud is reachable, when a clock trigger is due, then the local scheduler does not fire it."],
   ("RTN-FIRE", "TUN-CLIENT", "SYNC-OUTBOX"))
RT("RTN-WATCH", "Watch triggers: URL, command, files and MCP tool output", "watch", 10,
   "Many routines should run only when something changed; watches evaluate where the watched thing lives.",
   ["internal/routines/watch/watch.go :: interval checks (5 minutes to a day) hashing a URL body, a command's output, a folder listing or an MCP tool result with `{{today+2d}}` style arguments; fires on change with the diff attached as untrusted input",
    "internal/routines/watch/watch_test.go :: each source, no-change tick calls no model"],
   ["Given a watched URL whose body changes, when the next check runs, then one fire with the new hash as event id is created.",
    "!Given an interval of one minute, when the routine is saved, then validation refuses it with the 5-minute minimum."],
   ("RTN-FIRE", "MCP-REGISTRY"))
RT("RTN-WEBHOOK", "Webhook and inbound email ingress", "ingress", 10,
   "Outside events land in the cloud; signatures and idempotency keep strangers from triggering bots and retries from duplicating runs.",
   ["internal/routines/ingress/webhook.go :: `receiveWebhook` verifying `X-Hugo-Signature` HMAC, storing the body as a blob, deriving the event id from an idempotency header or body hash; `getRoutineWebhook` and rotate",
    "internal/routines/ingress/email.go :: `receiveInboundEmail` verified through `ports.InboundMailVerifier`, mapped to the bot address, attachment blobs",
    "internal/routines/ingress/ingress_test.go :: good and bad signature, replayed delivery, 1 MB limit"],
   ["Given a signed POST to the seeded routine's endpoint, when received, then one run is dispatched with the payload attached as untrusted input.",
    "!Given a bad signature, when received, then the response is 401 and nothing is stored.",
    "~Given the same delivery twice, when received, then one run is dispatched."],
   ("RTN-SCHED-CLOUD", "SYNC-BLOBS", "CON-PORTS-MISC"), api=API.ops_of("hooks"))
RT("RTN-RUN", "Routine runs: checks, remembered items, backoff, coalescing", "run", 10,
   "A routine tick should cost nothing when there is nothing to do, and a failing routine must pause instead of looping.",
   ["internal/routines/run/run.go :: starts a run with origin routine in its own thread and reports to the creating chat; per-routine model override",
    "internal/routines/run/checks.go :: pre-AI checks as plain code; no model call when none passes",
    "internal/routines/run/items.go :: 30-day remembered items to skip repeats",
    "internal/routines/run/failure.go :: exponential backoff, pause after three consecutive failures with a notice, coalesce when the previous run is still going",
    "internal/routines/run/run_test.go :: quiet tick, repeat item skipped, three failures pause"],
   ["Given a routine whose check finds nothing, when it fires, then zero model calls are made and the run is recorded `no_changes`.",
    "!Given three consecutive failures, when the third ends, then the routine is paused and the owner is notified once."],
   ("RTN-FIRE", "RUN-LOOP"))
RT("RTN-TOOLS", "Routine tools in chat: routine_create, routine_update, check_back", "tools", 6,
   "People create routines by asking; the bot turns words into a validated schedule and shows what it set.",
   ["internal/routines/tools/tools.go :: `routine_create`, `routine_update`, `check_back(when, note)` with cron validation, zone handling and a card showing the rule and next three fire times with Edit, Pause, Undo",
    "internal/routines/tools/tools_test.go :: natural-language cases through the fake engine, invalid cron"],
   ["Given `every weekday at 8, summarize my inbox`, when the bot calls `routine_create`, then a routine with cron `0 8 * * 1-5` in the person's zone exists and the card lists three future times.",
    "!Given an invalid cron from the model, when the tool runs, then it returns a validation error and creates nothing."],
   ("RTN-RUN", "POL-CARDS"))

# ---------------------------------------------------------------- MEM / ROS
SK("MEM-STORE", "Memory files, journal, undo and the memory tools", "MEM", "memory/store", 10,
   "Notes load into every run; writes must be versioned, journaled and safe against a person editing at the same time.",
   ["internal/memory/store/store.go :: `Index`, `Read`, `Write` with base revision and conflict error, `Undo`; files SOUL.md, MEMORY.md, memory/*.md, archive, daily log, shared memory",
    "internal/memory/store/tools.go :: `memory_read` and `memory_write` tools; tainted writes go through the policy gate",
    "internal/memory/store/store_test.go :: conflict, undo, 4 KB index limit, memory switch off"],
   ["Given a write at base revision 3 while the file is at 4, when applied, then `ErrConflict` returns the current content and nothing is overwritten.",
    "!Given the memory switch is off, when a run starts, then MEMORY.md is not loaded and the memory tools are hidden."],
   ("DB-BOTS", "RUN-LOOP", "POL-TAINT"))
SK("MEM-UPKEEP", "Memory upkeep and conversation search", "MEM", "memory/upkeep", 8,
   "The index must stay small and old conversations must be findable without loading them.",
   ["internal/memory/upkeep/upkeep.go :: when MEMORY.md passes its limit, the upkeep model merges lines and moves detail to topic files or the archive; never during a person's turn",
    "internal/memory/upkeep/search.go :: `session_search` over the bot's own conversations (SQLite FTS5 locally, Postgres full-text in the cloud)",
    "internal/memory/upkeep/upkeep_test.go :: over-limit index shrinks, search hits, excluded when memory is off"],
   ["Given a 6 KB MEMORY.md, when upkeep runs, then the index is under 4 KB and every removed line exists in a topic file or the archive.",
    "!Given a run is active for the bot, when upkeep is due, then it waits."],
   ("MEM-STORE",))

SK("ROS-CREATE", "Create a bot: describe, templates, import and export", "ROS", "roster/create", 12,
   "Creating a bot should take one sentence; templates and import make bots shareable without credentials.",
   ["internal/roster/create/setup.go :: setup flow: up to three question cards, then a proposal card (name, instructions, model, computer, tools, first routine) to accept or edit",
    "internal/roster/create/template.go :: bot template YAML load and apply (also the export format, minus secrets and connections)",
    "internal/roster/create/importer.go :: import of a HUGO export file or an agent folder with SOUL.md and skills",
    "internal/roster/create/create_test.go :: describe flow with the fake engine, round-trip export and import"],
   ["Given `I need a bot that triages my inbox every morning`, when the flow completes and the proposal is accepted, then a named bot with one routine exists.",
    "!Given an export file, when inspected, then it contains no secret, token or connection."],
   ("RUN-ASK", "RTN-TOOLS", "SKL-LOADER"))
SK("ROS-CHANNELS", "Channels with lead and auto routing and turn limits", "ROS", "roster/channels", 10,
   "Several bots in one conversation need a rule for who answers and a guard against bots talking forever.",
   ["internal/roster/channels/channels.go :: channel conversations with instructions, members and a shared folder",
    "internal/roster/channels/routing.go :: @mention, lead bot, or auto routing by a cheap model over bot descriptions",
    "internal/roster/channels/limits.go :: 2 to 6 bots, at most 3 rounds and 10 bot messages per person message, loop guard, `@user` escalation",
    "internal/roster/channels/channels_test.go :: routing choices and the limits"],
   ["Given a channel with three bots and auto routing, when a billing question is posted, then the bot whose description mentions billing answers.",
    "!Given bots keep replying to each other, when the tenth bot message is sent, then the exchange stops with a notice."],
   ("RUN-LOOP",))
SK("ROS-DELEGATE", "Delegation: assignments, subagents and the board", "ROS", "roster/delegate", 12,
   "One record covers every hand-off; authority and origin must never change down the tree.",
   ["internal/roster/delegate/assignment.go :: `delegate`, `message_bot` and assignment lifecycle with depth limit 3; origin copied from the root",
    "internal/roster/delegate/subagents.go :: `spawn_subagents` up to five parallel short-lived copies with a narrowed tool set",
    "internal/roster/delegate/authority.go :: a delegated run uses the approval level of the starting conversation, never the assignee's more permissive one",
    "internal/roster/delegate/board.go :: query of open assignments by status for the board",
    "internal/roster/delegate/delegate_test.go :: result wakes the requester, depth limit, authority rule, cost attributed to the root"],
   ["Given bot A delegates to bot B, when B finishes, then A's run is woken with the result and usage is attributed to A's root run.",
    "!Given a conversation in ask mode delegates to a bot saved in full mode, when the assignee acts, then it still asks."],
   ("RUN-PARK", "POL-ENGINE"))

# ---------------------------------------------------------------- HA
SK("HA-LEASE", "Bot leases with fencing in the cloud", "HA", "cloud/lease", 10,
   "Two devices must never run the same bot; the lease and its fence are how the cloud guarantees one writer.",
   ["internal/cloud/lease/lease.go :: grant, renew every 15 s over the tunnel, 45 s expiry, takeover increments the fence and sends `bot.activate`; hand-back only when the companion releases or the user pins",
    "internal/cloud/lease/lease_test.go :: fake clock: expiry, takeover, no grab on reconnect"],
   ["Given the host stops renewing, when 45 s pass, then the companion holds the lease with fence + 1 and receives `bot.activate`.",
    "!Given the host reconnects while the companion holds the lease, when it asks, then it is refused until release."],
   ("DB-DEVICES", "CON-PORTS-CORE>pkg/ports/remote.go"), metrics=["hugo.lease.takeovers:counter:1"])
SK("HA-COMPANION", "Companion as a device: headless hugod link and bot activation", "HA", "bot/companion", 12,
   "A companion stays reachable through the cloud because it runs its own bot daemon with its own tunnel; activation loads a bot from the cloud copy.",
   ["internal/bot/companion/link.go :: first-boot link using a one-time `HUGO_COMPANION_LINK` minted at create; device kind companion",
    "internal/bot/companion/activate.go :: on `bot.activate`, pulls config, instructions, skills, memory and recent history from the cloud, registers the bot, starts accepting runs and routines",
    "internal/bot/companion/hostoffline.go :: host-only tools return `host_offline` with a clear message",
    "internal/bot/companion/companion_test.go :: activation from a cloud snapshot, host-only tool behaviour"],
   ["Given a companion that never ran bot atlas, when it receives `bot.activate`, then within 30 s it answers a message with the same memory the host had.",
    "!Given a local stdio MCP server granted to the bot, when called on the companion, then the tool returns `host_offline` and the bot says so."],
   ("HA-LEASE", "BOX-IMAGE", "TUN-CLIENT", "MEM-STORE", "SKL-LOADER"))
SK("HA-PLACEMENT", "Placements, key escrow and interrupted runs", "HA", "cloud/placement", 10,
   "Each bot says where it runs; failover must handle keys the companion lacks and runs cut off mid-step.",
   ["internal/cloud/placement/placement.go :: placements host, companion, host_with_failover; `setBotPlacement` applier and validation against the account's companions",
    "internal/cloud/placement/escrow.go :: opt-in provider key escrow encrypted to the companion device public key",
    "internal/cloud/placement/interrupted.go :: runs under a stale fence become `interrupted`; routines marked `retry: safe` rerun, others raise a rerun card",
    "internal/cloud/placement/placement_test.go :: each placement, escrow round-trip, interrupted handling"],
   ["Given placement host_with_failover and the host dies mid-run, when the lease moves, then the run is `interrupted` and a rerun card is posted.",
    "!Given a bot on own-key Anthropic without escrow, when it fails over, then it reports `no_key_on_companion` instead of silently switching model."],
   ("HA-COMPANION", "SYNC-INGEST"))

# ---------------------------------------------------------------- PLG
SK("PLG-BUNDLE", "Plugin bundle: read, validate, digest", "PLG", "plugins/bundle", 10,
   "A plugin is untrusted input; validation is the first safety boundary and must list what it skipped.",
   ["internal/plugins/bundle/bundle.go :: reads plugin.json, mcp.json, hugo.json, skills, routines, bot templates, policies from a folder or a tar.zst; canonical sha256 digest; 20 MB cap, no symlinks or absolute paths",
    "internal/plugins/bundle/validate.go :: name rules, `${VAR}` placeholders rejected, remote endpoints public HTTPS and not private ranges, skill front matter, pinned package versions for stdio servers; unsupported parts listed as skipped",
    "internal/plugins/bundle/bundle_test.go :: the example plugin from `examples/plugins/acme-crm/` and ten invalid fixtures"],
   ["Given the example plugin, when validated, then it passes with one MCP server, one skill and one routine.",
    "!Given an MCP URL resolving to 10.0.0.5, when validated, then it fails with `private_endpoint`."],
   ("SKL-LOADER",))
SK("PLG-INSTALL", "Plugin sign, verify, install with consent, update, revoke", "PLG", "plugins/install", 12,
   "Nothing a plugin brings is enabled until a person has seen exactly what it asks for and its signature checks out.",
   ["internal/plugins/install/sign.go :: Ed25519 sign and verify over the bundle digest",
    "internal/plugins/install/install.go :: transactional install: verify, consent covers permissions, unpack, MCP servers added disabled until tested, skills and paused routines added, record",
    "internal/plugins/install/update.go :: update with a permission diff (more permissions needs consent again), uninstall, revocation disables on next sync",
    "internal/plugins/install/install_test.go :: bad signature, missing consent, update diff, revoked digest"],
   ["Given a signed example plugin and consent, when installed, then its server is listed disabled, its skill is available and its routine is paused.",
    "!Given a bundle whose signature does not verify, when install runs, then nothing is written and the error is `bad_signature`."],
   ("PLG-BUNDLE", "MCP-REGISTRY", "SKL-STORE", "RTN-FIRE"))
SK("PLG-CLI", "hugo plugin init, validate, pack, publish, install", "PLG", "plugins/cli", 6,
   "Authors need a five-command path from a folder to a published plugin.",
   ["cmd/hugo/plugin.go :: `plugin init|validate|pack|publish|install` over the bundle and registry clients",
    "internal/plugins/cli/scaffold.go :: scaffold of a minimal plugin with one MCP server and one skill",
    "internal/plugins/cli/cli_test.go :: init then validate then pack round-trip"],
   ["Given `hugo plugin init demo && hugo plugin pack`, when run, then `demo-0.1.0.hugoplugin` and `.sig` exist and validate.",
    "!Given `publish` without a publisher key, when run, then it exits 2 with the command to add one."],
   ("PLG-INSTALL", "RUN-CLI"))
T("PLG-REGISTRY-API", "Plugin registry: search, publish, publishers, revoke", "PLG", 14,
  "Sharing plugins needs a place to publish and find them; publishers and signatures are what make a listing trustworthy.",
  "internal/cloud/registry/", [
   "internal/cloud/registry/handlers.go :: search, get, versions, publish (verify signature against the publisher's keys, store the blob by digest), revoke",
   "internal/cloud/registry/publishers.go :: claim a namespace, DNS TXT domain verification, add and revoke keys",
   "internal/cloud/registry/registry_test.go :: publish and install round-trip, wrong publisher key, revoked version refused"],
  ["Given a claimed namespace and key, when a signed bundle is published, then it appears in search and installs on a second account.",
   "!Given a bundle signed by a key that is not the publisher's, when published, then the response is 422 `bad_signature`."],
  ["PLG-INSTALL", "DB-MCP-SKILLS", "SYNC-BLOBS", "AUTH-ENFORCER"], api=API.ops_of("registry"), basis="eight operations with verification")
SK("PLG-FIRSTPARTY", "First-party plugins: github, slack, filesystem, postgres, social-web", "PLG", "plugins/firstparty", 12,
   "Built-ins shipped as ordinary plugins prove the format and give authors working examples.",
   ["plugins/hugo-github/plugin.json :: plugin wrapping the GitHub MCP server with a skill for triaging issues",
    "plugins/hugo-slack/plugin.json :: plugin wrapping a Slack MCP server with a skill for channel summaries",
    "plugins/hugo-filesystem/plugin.json :: stdio filesystem server pinned by version, runs_on host",
    "plugins/hugo-postgres/plugin.json :: stdio Postgres server pinned by version with a read-only default",
    "plugins/hugo-social-web/plugin.json :: site skills linkedin-post, linkedin-notifications, facebook-page-post, x-post with replay.yaml and pace limits",
    "internal/plugins/firstparty/firstparty_test.go :: every first-party plugin validates and installs; site skills run against fixture sites"],
   ["Given the five plugin folders, when each is validated and installed on the seeded stack, then all succeed.",
    "!Given the linkedin-post skill, when it reaches the post step, then it always requests a publish approval regardless of mode."],
   ("PLG-INSTALL", "TCH-REPLAY"))

# ---------------------------------------------------------------- INFER
SK("INFER-BIFROST", "Bifrost upstream adapter and per-account virtual keys", "INFER", "cloud/inference/upstream", 10,
   "Customers never see a provider key; each account gets a virtual key whose budget is the backstop for our own ledger.",
   ["internal/cloud/inference/upstream/bifrost.go :: `ports.InferenceUpstream` over Bifrost: forward with the virtual-key header, create key, set budget through the governance API",
    "internal/cloud/inference/upstream/vkeys.go :: mint on account creation, envelope-encrypt into `virtual_keys`, rotate",
    "internal/cloud/inference/upstream/upstream_test.go :: local Bifrost in the stack, missing key minted lazily"],
   ["Given a new account, when its first inference call arrives, then a virtual key exists encrypted at rest and the call succeeds.",
    "!Given Bifrost is down, when a call arrives, then the response is 502 `upstream_unavailable` and the reservation is released."],
   ("CON-PORTS-MISC", "DB-BILLING", "INF-COMPOSE-BIFROST"), vendors=["Bifrost"], config=["inference.bifrost_url", "inference.vk_header"],
   traps="Confirm the virtual-key header name and governance endpoints against the deployed Bifrost version; keep them in config.")
T("INFER-PROXY", "Inference proxy: catalog, reserve, stream, settle", "INFER", 14,
  "This is the paid path: authenticate, check balance, forward without buffering, capture usage, settle the ledger.",
  "internal/cloud/inference/proxy/", [
   "internal/cloud/inference/proxy/catalog.go :: `listInferenceModels` from `price_list` with our model ids (`hugo/fast`, `hugo/smart`, pinned ids) and prices",
   "internal/cloud/inference/proxy/proxy.go :: chat completions, responses and embeddings: reserve an estimate, forward, tee the usage block from JSON or SSE, settle with cost and the upstream request id; 402 when credit is short",
   "internal/cloud/inference/proxy/limits.go :: per-account and per-key rate limits",
   "internal/cloud/inference/proxy/proxy_test.go :: streaming passthrough timing, usage capture, 402, client abort releases the reservation"],
  ["Given a funded account, when a streaming completion runs, then the first chunk is forwarded within 100 ms of arrival and the ledger gains one row with tokens 12 in and 7 out.",
   "!Given a zero balance, when a completion is requested, then the response is 402 `insufficient_credit` and Bifrost is not called.",
   "~Given the client disconnects mid-stream, when the upstream ends, then usage so far is settled and the rest of the reservation released."],
  ["INFER-BIFROST", "AUTH-APIKEYS"], api=API.ops_of("inference"), metrics=["hugo.inference.tokens:counter:1", "hugo.inference.cost_micros:counter:1"], basis="three endpoints with metering")
T("INFER-CREDITS", "Credits, checkout, invoices and nightly reconciliation", "INFER", 12,
  "People must be able to buy credit and see usage, and our ledger must agree with the gateway's own record.",
  "internal/cloud/inference/billing/", [
   "internal/cloud/inference/billing/handlers.go :: balance, usage by model and day, checkout through `ports.Billing`, invoices, and the provider webhook crediting the balance idempotently",
   "internal/cloud/inference/billing/recon.go :: nightly job comparing the ledger with Bifrost logs per account; differences over 1 percent raise an alert event",
   "internal/cloud/inference/billing/billing_test.go :: webhook replay credits once, recon mismatch"],
  ["Given a paid checkout webhook, when delivered twice, then the balance increases once.",
   "!Given a webhook with a bad signature, when received, then the response is 401 and the balance is unchanged."],
  ["INFER-PROXY"], api=API.ops_of("billing"), vendors=["billing provider behind ports.Billing (fake in tests)"], basis="five operations plus a job")

# ---------------------------------------------------------------- API: generated per tag + hand-written
for tag, (owner, schema, blockers, hours) in API.TAGS.items():
    if owner is not None: continue
    ops = [o for o in API.ops() if o["tag"] == tag]
    names = [o["op"] for o in ops]
    T(f"API-{tag.upper()}", f"Cloud API: {tag} ({len(ops)} operations)", "API", hours,
      f"Clients reach `{tag}` only through these handlers; reads come from the cloud copy so they work while the bot is offline, and writes become commands or are forwarded live.",
      f"internal/cloud/api/{tag}/", [
        f"api/openapi/paths/{tag}.yaml :: complete the {schema} schemas, parameters, examples and every error response for {', '.join(names[:5])}{' and the rest' if len(names) > 5 else ''}",
        f"internal/cloud/api/{tag}/handlers.go :: strict-server methods for {len(ops)} operations: reads from Postgres repositories scoped by account, writes as commands (`commands.Enqueue`) or forwarded through the tunnel as DOMAIN-FLOWS.md states for each",
        f"internal/cloud/api/{tag}/appliers.go :: bot-side command appliers and local handlers for the same operations so hugod serves them too",
        f"tests/plan/cases/api/{tag}.yaml :: one contract case per operation and persona (allow and deny)",
        f"internal/cloud/api/{tag}/handlers_test.go :: happy path, validation error, cross-tenant 404, offline queue or 503 per operation"],
      [f"Given seeded org acme, when each of the {len(ops)} operations is called as an allowed persona, then the status and body match the OpenAPI document.",
       "!Given an invalid body, when a write is called, then the response is 422 problem+json with a JSON pointer to the field."],
      blockers, api=names, basis=f"{len(ops)} operations over existing repositories and the command log")

T("API-ENTITLEMENTS", "Entitlements: plans, overrides and limit checks", "API", 10,
  "How many bots and companions an account may have is an account setting; limits are enforced at create time from one resolver.",
  "internal/cloud/entitlements/", [
   "internal/cloud/entitlements/entitlements.go :: `Resolve(accountID)` merging plan defaults with overrides; `CheckCreateCompanion`, `CheckCreateBot`, `CheckAlwaysOn`, `CheckRoutine`",
   "internal/cloud/entitlements/handlers.go :: `getEntitlements` with current usage, and operator `putEntitlementOverrides` with a required reason",
   "internal/cloud/entitlements/entitlements_test.go :: plan default, override, org sub-allocation, own-provider computers count but use no included hours"],
  ["Given plan `pro` allows 3 companions and acme has 3, when a fourth is requested, then the check returns `companion_limit` with limit 3.",
   "!Given a member calls `putEntitlementOverrides`, when enforced, then the response is 403."],
  ["DB-COMPUTERS", "AUTH-ENFORCER"], api=API.ops_of("entitlements"), seed=["010-plans"], basis="resolver and two operations")

T("API-COMPUTER-CTRL", "Computer control API: screen, terminal, files, processes", "API", 12,
  "A person must fully control a companion from any client through the cloud, including when the host is off.",
  "internal/cloud/api/computerctl/", [
   "internal/cloud/api/computerctl/screen.go :: `openComputerScreen` WebSocket bridging view or control capability to the box through the device tunnel",
   "internal/cloud/api/computerctl/terminal.go :: `openComputerTerminal` WebSocket PTY bridge with audit start and end",
   "internal/cloud/api/computerctl/files.go :: list, read, write files and list, kill processes",
   "internal/cloud/api/computerctl/computerctl_test.go :: viewer role gets view only, audit rows, companion reached with host offline"],
  ["Given the host is stopped and a companion is running, when owner@acme.test opens the terminal through the cloud, then `whoami` returns `hugo`.",
   "!Given viewer@acme.test opens the screen, when it sends input, then the socket answers `forbidden` and the input is dropped."],
  ["CON-PORTS-CORE>pkg/ports/remote.go", "CON-PORTS-COMPUTER", "AUTH-ENFORCER", "DB-COMPUTERS"], api=API.ops_of("computerctl"), basis="three bridges over the tunnel")

# ---------------------------------------------------------------- SEED + gates
def SEED(id, summary, manifests, hours, what, blockers):
    T(id, summary, "SEED", hours,
      "Every screen, report and Verify step needs realistic data on first login; one manifest per entity keeps the demo generated, never hand-inserted.",
      f"seed/{id.lower()}/", [f"seed/manifests/{m}.yaml :: {d}" for m, d in manifests] + [
        f"seed/{id.lower()}/README.md :: what each manifest creates and which ACs cite it",
        f"internal/seed/{id.lower().replace('-', '')}_test.go :: loads these manifests on an empty database and asserts counts and natural keys"],
      [f"Given an empty database, when `make seed` runs, then {what}.",
       "!Given `make seed` runs a second time, when it finishes, then it reports 0 rows changed for these manifests."],
      blockers, seed=[m for m, _ in manifests], test=f"go test ./internal/seed/... -run {id.replace('-', '')}", basis=f"{len(manifests)} manifests")

SEED("SEED-CORE", "Seed: orgs, plans, personas, roles, SSO provider", [
    ("010-plans", "plans free, pro, team with entitlements"),
    ("020-accounts", "accounts acme (Acme Robotics, plan pro) and globex (Globex, plan free)"),
    ("030-users", "one user per role per account: owner, admin, member, viewer, approver @acme.test and @globex.test, plus operator@hugo.test"),
    ("040-grants", "grants for each persona and group mappings hugo-owners … hugo-approvers"),
    ("050-oidc", "OIDC provider `fake` per account pointing at the local fake IdP")], 8,
  "all eleven personas can sign in through the fake IdP and `GET /api/v1/me/permissions` matches the matrix for each",
  ["CON-SEED-FW", "AUTH-GRANT-SYNC", "AUTH-START-CB", "DB-COMPUTERS"])
SEED("SEED-BOTS", "Seed: bots, channel, conversations, skills, routines, MCP, memory", [
    ("110-bots", "bots atlas, scout, ledger, relay in acme and one bot in globex, with model roles on `fake-smart`"),
    ("120-conversations", "three conversations for atlas with tool activity, one channel `ops` with three bots"),
    ("130-skills", "skills export-leads (taught), weekly-report (authored), linkedin-post (plugin)"),
    ("140-routines", "routines morning-brief (schedule) and build-watch (webhook) with run history"),
    ("150-mcp", "MCP servers `fixture` (fake MCP, granted to atlas) and `fixture-oauth` (gateway)"),
    ("160-memory", "MEMORY.md, two topic files and three journal entries for atlas; shared memory")], 10,
  "the roster shows four acme bots, atlas has history, three skills, two routines and one connected MCP server",
  ["SEED-CORE", "DB-BOTS", "DB-ROUTINES", "DB-MCP-SKILLS"])
SEED("SEED-OPS", "Seed: companions, devices, approvals, audit, ledger, registry", [
    ("210-devices", "one host device and one companion device for acme"),
    ("220-computers", "companions `Atlas box` (docker, primary) and `Research box` (fake fly), at the plan limit minus one"),
    ("230-approvals", "two open approval cards (send, pay) and five answered"),
    ("240-audit", "fifty audit events across kinds with a valid hash chain"),
    ("250-billing", "price list, a funded balance for acme, a zero balance for globex, thirty days of usage"),
    ("260-registry", "publisher `acme`, plugin `acme/acme-crm` with two versions, one revoked")], 10,
  "the approvals inbox shows two open cards, billing shows thirty days of usage and the registry lists acme-crm",
  ["SEED-BOTS", "DB-APPROVALS", "DB-BILLING", "DB-DEVICES"])

T("G-SEED", "Gate G-SEED: demo loads and every persona signs in", "SEED", 4,
  "Screens and verification run against the seeded default project; this gate proves the demo is complete before any screen ticket starts.",
  "scripts/gates/gseed/", [
   "scripts/gates/gseed.sh :: `make up && make seed -- --reset`, signs in every persona through the fake IdP, checks seed coverage (every table, role and screen has data or a listed exclusion), writes `gates/G-SEED.json`",
   "scripts/gates/seed_coverage.py :: compares tables and screens in the spec with the manifests"],
  ["Given all seed tickets are merged, when the gate runs, then all eleven personas sign in and coverage reports no table or screen without data.",
   "!Given a table with no manifest and no exclusion, when coverage runs, then the gate fails naming the table."],
  ["SEED-OPS"], produces=["gate:seed"], test="bash scripts/gates/gseed.sh --dry-run", verify=f"`scripts/gates/gseed.sh` exits 0 and `{BASE}/` shows four bots for owner@acme.test.", basis="gate script")

T("G-API", "Gate G-API: every operation implemented and contract-tested", "API", 4,
  "Screens are built against a finished API; this gate is the joint between services and screens.",
  "scripts/gates/gapi/", [
   "scripts/gates/gapi.sh :: fails if any OpenAPI operation is still `x-status: planned`, runs every contract case in `tests/plan/cases/api/` on the seeded stack through the ingress, runs the policy matrix test, writes `gates/G-API.json`"],
  ["Given every service ticket is merged, when the gate runs, then zero operations are planned and every contract case passes.",
   "!Given one operation still answers 501, when the gate runs, then it fails naming the operationId and its ticket."],
  ["G-SEED"], produces=["gate:api"], phase="svc", test="bash scripts/gates/gapi.sh --dry-run", verify="`scripts/gates/gapi.sh` exits 0 on the seeded stack.", basis="gate script", priority="Highest")

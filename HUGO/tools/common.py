"""Ticket DSL for the HUGO pack. T(...) registers one ticket; finalize() fills mechanical fields and asserts the bar."""
import re, sys, pathlib
sys.path.insert(0, str(pathlib.Path(__file__).parent))
import layout as L
from model import api as API, screens as SCR

P = L.PACK
S = L.SEED
BASE = S["base"]

# lane -> (title, phase, release, system, component, context sentence for `why`, spec links)
LANES = {
 "INF": ("Infrastructure and delivery", "infra", "R0", "platform", "infra", "Infrastructure is first by rule: no feature ticket starts until the whole runtime stands up locally and in GCP from scripts alone and proves itself reachable from outside.", ["INFRA.md", "INSTALL.md", "CICD.md", "VERSIONING.md", "MONOREPO.md"]),
 "CON": ("Contracts first", "infra", "R0", "platform", "contracts", "Contracts land before code so that every later ticket depends on an interface, a generated type or a gate rather than on another team's implementation, which keeps the build wide instead of serial.", ["PORTS.md", "DOCS-IN-CODE.md", "VERIFICATION.md", "CICD.md"]),
 "DB":  ("Schema and stores", "svc", "R1", "hugo-cloud", "store", "The same GORM models serve Postgres in the cloud and SQLite in the bot, so a schema slip here shows up as sync corruption later.", ["SCHEMA.md", "DOMAIN-FLOWS.md"]),
 "AUTH": ("Identity and authorization", "svc", "R1", "hugo-cloud", "auth", "Sign-in is ssokit and every decision goes through one Casbin enforcer; anything hand-rolled here becomes a cross-tenant leak.", ["AUTH-TENANCY.md", "SCHEMA.md"]),
 "ENG": ("Engines and models", "svc", "R1", "hugod", "engine", "Every model source sits behind one Driver port so bots can change model per role without touching the run loop.", ["PORTS.md", "INTEGRATIONS.md", "DESIGN.md"]),
 "RUN": ("Agent runtime", "svc", "R1", "hugod", "agent", "The run loop is the product: each step must be observable, cancellable and replayable from the event log.", ["DOMAIN-FLOWS.md", "EVENTS.md", "DESIGN.md"]),
 "POL": ("Policy and approvals", "svc", "R1", "hugod", "policy", "The policy gate is the only thing between a model's tool call and a real side effect, and it must fail closed.", ["DOMAIN-FLOWS.md", "AUTH-TENANCY.md", "DESIGN.md"]),
 "TUN": ("Tunnel and sync", "svc", "R1", "hugo-cloud", "tunnel", "The cloud is the only gateway to a bot; the tunnel and the two sync logs decide whether remote control and history can be trusted.", ["DOMAIN-FLOWS.md", "EVENTS.md", "DESIGN.md"]),
 "API": ("Cloud API", "svc", "R1", "hugo-cloud", "api", "Clients are generated from the OpenAPI document, so a handler that drifts from it breaks five clients at once.", ["AUTH-TENANCY.md", "SCHEMA.md", "DOMAIN-FLOWS.md"]),
 "BOX": ("Companion computers", "svc", "R2", "hugo-boxd", "computer", "A companion is where tools really execute; lifecycle mistakes cost money and leak sessions.", ["INFRA.md", "PORTS.md", "DESIGN.md"]),
 "BRW": ("Browser tools", "svc", "R2", "hugod", "browser", "Bots act on the web through accessibility snapshots and refs, never raw HTML, and secrets never reach the model.", ["DOMAIN-FLOWS.md", "DESIGN.md"]),
 "MCP": ("MCP host and gateway", "svc", "R2", "hugod", "mcp", "MCP is the only integration mechanism, so the host must be strict about transports, tokens, limits and policy.", ["INTEGRATIONS.md", "DOMAIN-FLOWS.md", "DESIGN.md"]),
 "SKL": ("Skills", "svc", "R2", "hugod", "skills", "Skills are portable SKILL.md folders; loading and revisions must be exact or bots follow stale instructions.", ["EXTENSIONS.md", "DESIGN.md"]),
 "TCH": ("Teach", "svc", "R2", "hugod", "teach", "Teach turns one demonstration into a reviewable skill; the recorder must capture meaning and never capture secrets.", ["DOMAIN-FLOWS.md", "EXTENSIONS.md", "DESIGN.md"]),
 "RTN": ("Routines", "svc", "R2", "hugo-cloud", "routines", "Two schedulers fire one run: the fire id is what stops double execution across cloud, host and companion.", ["DOMAIN-FLOWS.md", "EVENTS.md", "DESIGN.md"]),
 "MEM": ("Memory", "svc", "R2", "hugod", "memory", "Memory steers every later run, so writes are journaled, bounded and undoable.", ["DOMAIN-FLOWS.md", "DESIGN.md"]),
 "ROS": ("Roster and delegation", "svc", "R2", "hugod", "roster", "Bots hand work to each other through one assignment record; authority must never grow down the tree.", ["DOMAIN-FLOWS.md", "DESIGN.md"]),
 "HA":  ("Always-on and failover", "svc", "R3", "hugo-cloud", "failover", "A companion must keep a bot alive when the host is off without ever letting two devices write the same bot.", ["DOMAIN-FLOWS.md", "INFRA.md", "DESIGN.md"]),
 "PLG": ("Plugins and registry", "svc", "R3", "hugo-cloud", "plugins", "Plugins are how capabilities are shared; validation, signing and consent are the safety boundary.", ["EXTENSIONS.md", "DESIGN.md"]),
 "INFER": ("HUGO Inference", "svc", "R3", "hugo-cloud", "inference", "Inference is sold through this path, so metering errors are revenue or trust errors.", ["INTEGRATIONS.md", "CONFIG-KEYS.md", "DESIGN.md"]),
 "OBS": ("Observability and fleet", "svc", "R1", "platform", "telemetry", "All telemetry is OpenTelemetry through the collector; fleet version parity is how a bad deploy is seen.", ["OBSERVABILITY.md", "VERSIONING.md"]),
 "UIF": ("Client foundations", "svc", "R1", "clients", "foundation", "Both clients are generated from the OpenAPI document and one token set, so foundations can start long before the API is finished.", ["FRONTEND.md", "SCREENS.md"]),
 "SEED": ("Demo seed", "svc", "R1", "platform", "seed", "Every Verify step runs against the seeded default project; a feature without seed data is not done.", ["SEED.md", "FIXTURES.md"]),
 "FL":  ("Flutter screens", "ui", "R4", "hugo_app", "screens", "The Flutter app is the thick client on five platforms; each screen ships with tests for every clickable.", ["SCREENS.md", "FRONTEND.md"]),
 "WEB": ("Web app and portal", "ui", "R4", "web", "screens", "The React web app mirrors the Flutter app and is the portal for account, billing and admin.", ["SCREENS.md", "FRONTEND.md"]),
 "PKG": ("Packaging and mobile", "ui", "R4", "hugo_app", "packaging", "Signed, self-updating builds are part of the product; an unsigned installer is a launch blocker.", ["FRONTEND.md", "INSTALL.md", "CICD.md"]),
 "EXT": ("Browser extension", "ui", "R4", "extension", "extension", "The extension brings a bot into the person's own browser under per-site consent.", ["FRONTEND.md", "DOMAIN-FLOWS.md", "DESIGN.md"]),
 "VER": ("Verification and hardening", "verify", "R5", "platform", "verification", "Delivered means the functional suite is green on the running seeded stack, locally and in GCP.", ["VERIFICATION.md", "SEED.md", "CICD.md"]),
}
PHASE_ORDER = {"infra": 0, "svc": 1, "ui": 2, "verify": 3}
NOTES = (f"Layout: `{P}/` is the read-only pack; code lives at the repo root; the living spec is `docs/spec/` (seeded from `{P}/spec/`); live contracts are `api/openapi/`, `db/migrations/`, `config/casbin/`, `seed/`, `fixtures/data/`, `tests/plan/`. "
         "Spec-sync: this PR updates every affected `docs/spec/**` page, technical doc, user doc and seed manifest, or carries `Spec-Impact: none — <reason of 10+ words>`; an API change can never use that trailer. "
         "Answered questions go to `docs/spec/DECISIONS.md` (D-nnn); anything not in this ticket is a CR-nnn in `docs/spec/CHANGES.md` before code. Start with `Implement <ID>`; stop if any blocker PR is not merged.")
REG = {}
ORDER = []

def size_of(h): return "S" if h <= 4 else "M" if h <= 8 else "L" if h <= 12 else "XL"

def T(id, summary, lane, hours, why, lock, deliver, acs, blockers=(), *, api=None, authz=None, verify=None, seed=None,
      metrics=None, screens=None, process=None, produces=(), test=None, traps="", layer=None, extra_locks=(),
      config=(), vendors=(), migration="none", phase=None, fixtures="", priority=None, crit=False, release=None,
      basis="", scale=None):
    assert id not in REG, f"duplicate {id}"
    assert lane in LANES, lane
    REG[id] = dict(id=id, summary=summary, lane=lane, hours=hours, why=why, lock=lock, deliver=list(deliver), acs=list(acs),
                   blockers=list(blockers), api=api, authz=authz, verify=verify, seed=seed, metrics=metrics, screens=screens,
                   process=process, produces=list(produces), test=test, traps=traps, layer=layer, extra_locks=list(extra_locks),
                   config=list(config), vendors=list(vendors), migration=migration, phase=phase or LANES[lane][1],
                   fixtures=fixtures, priority=priority, release=release or LANES[lane][2], basis=basis)
    ORDER.append(id)
    return id

def dpath(d): return d.split("::")[0].strip()
def dtext(d): return d.split("::", 1)[1].strip()
def bsplit(b):
    if ">" in b:
        i, a = b.split(">", 1); return i, a
    return b, None

def op_index():
    return {o["op"]: o for o in API.ops()}

def words(s): return len(re.findall(r"\S+", s))

def finalize():
    """Returns list of schema-shaped tickets. Fills auto blockers, text, checks the bar. Raises on any violation."""
    OPS = op_index()
    errs = []
    # auto phase gates
    for t in REG.values():
        ids = [bsplit(b)[0] for b in t["blockers"]]
        if t["phase"] == "svc" and t["id"] != "G0-GATE" and "G0-GATE" not in ids:
            t["blockers"].append("G0-GATE>gate:infra")
        if t["phase"] in ("ui", "verify") and t["id"] not in ("G-API",) and "G-API" not in ids:
            t["blockers"].append("G-API>gate:api")
    # produces
    prod = {}
    for t in REG.values():
        arts = [f"art:{t['id']}"] + [dpath(d) for d in t["deliver"]] + t["produces"]
        t["_produces"] = list(dict.fromkeys(arts))
        for a in t["_produces"]:
            if a in prod and not a.startswith("art:"):
                errs.append(f"artifact {a} produced by {prod[a]} and {t['id']}")
            prod[a] = t["id"]
    # edges
    for t in REG.values():
        deps, seen = [], set()
        for b in t["blockers"]:
            bid, art = bsplit(b)
            if bid in seen: continue
            seen.add(bid)
            if bid not in REG:
                errs.append(f"{t['id']}: unknown blocker {bid}"); continue
            bt = REG[bid]
            art = art or (dpath(bt["deliver"][0]) if bt["deliver"] else f"art:{bid}")
            if art not in bt["_produces"]:
                errs.append(f"{t['id']}: blocker {bid} does not produce {art}")
            bl = bt["lane"]
            kind = "infra" if art.startswith("gate:") or bl == "INF" else "contract" if bl == "CON" or art.startswith(("api/openapi", "pkg/ports")) else "data" if bl in ("DB", "SEED") else "code"
            deps.append(dict(tempId=bid, provides=art, kind=kind))
        t["_deps"] = deps
    unblocks = {i: [] for i in REG}
    for t in REG.values():
        for d in t["_deps"]:
            if d["tempId"] in unblocks: unblocks[d["tempId"]].append(t["id"])
    out = []
    for tid in ORDER:
        t = REG[tid]; lane = LANES[t["lane"]]
        n = len(t["deliver"])
        if not (1 <= n <= 8): errs.append(f"{tid}: {n} deliverables (1..8)")
        if not (0 < t["hours"] <= 16): errs.append(f"{tid}: hours {t['hours']}")
        if len(t["summary"]) > 80: errs.append(f"{tid}: summary {len(t['summary'])} chars")
        ub = unblocks[tid]
        why = t["why"].strip() + " " + lane[5]
        bl = [d["tempId"] for d in t["_deps"] if not d["provides"].startswith("gate:")]
        if bl: why += f" It builds on {', '.join(bl[:3])}{' and others' if len(bl) > 3 else ''}, which must be merged first."
        why += (f" It unblocks {len(ub)} ticket(s), first {', '.join(ub[:4])}." if ub else " It is a leaf: only the final verification gate waits on it.")
        if not (40 <= words(why) <= 150): errs.append(f"{tid}: why has {words(why)} words")
        ops = t["api"] or []
        for o in ops:
            if o not in OPS: errs.append(f"{tid}: unknown operationId {o}")
        tags = sorted({OPS[o]["tag"] for o in ops if o in OPS})
        apifile = ", ".join(f"api/openapi/paths/{g}.yaml" for g in tags)
        what = [f"Outcome: {t['summary']}.", "Deliverables:"]
        for i, d in enumerate(t["deliver"], 1):
            what.append(f"{i}. `{dpath(d)}` — {dtext(d)}")
        also = []
        if ops: also.append(f"OpenAPI first (rule 18): in {apifile} set `x-status: implemented` for {', '.join('`'+o+'`' for o in ops)}, complete request/response schemas and examples, then regenerate with `make gen`.")
        authz = t["authz"]
        if ops and not authz:
            objs = sorted({(OPS[o]['obj'], OPS[o]['act']) for o in ops if OPS[o]["obj"]})
            authz = objs
        if authz:
            also.append("Casbin (rule 21): operations declare `x-authz` " + ", ".join(f"{{obj: {o}, act: {a}}}" for o, a in authz) + "; the matching `p` rows are in `config/casbin/policy.csv`; no role checks in code.")
        if t["seed"]: also.append(f"Seed (rule 16): update {', '.join('`seed/manifests/'+s+'.yaml`' for s in t['seed'])} and `docs/spec/SEED.md`.")
        if t["metrics"]: also.append("OTel instruments (rule 20, defined in OBSERVABILITY.md): " + ", ".join(f"`{m.split(':')[0]}` ({m.split(':')[1]}, {m.split(':')[2]})" for m in t["metrics"]) + ".")
        if t["process"]: also.append(f"New process `{t['process']}`: `/healthz` with `X-Hugo-Version`/`X-Hugo-Commit`, a fleet-registry row, a `/health` row, Dockerfile build args with the `test \"$(scripts/buildinfo.sh --version)\" = \"$VERSION\"` assert and OCI labels (VERSIONING.md), plus its route, port and reachability check in `docs/spec/INFRA.md` and `scripts/ready.d/`.")
        if t["screens"]:
            also.append("Design of record: " + ", ".join(f"`{P}/ui/screens/{s}.html` + `.png`" for s in t["screens"]) + "; every clickable listed in SCREENS.md gets a user-event test (rule 45-ui-clicks).")
        if also: what.append("Also in this PR: " + " ".join(also))
        test_cmd = t["test"] or {"FL": "cd apps/hugo_app && flutter test", "WEB": "pnpm --filter web test", "EXT": "pnpm --filter extension test"}.get(t["lane"], f"go test ./{t['lock'].rstrip('/')}/...")
        what.append(f"Boundaries: change only files under `{t['lock']}` plus the paths listed above; shared files (`cmd/*/wire.go`, `make/*/*.mk` includes, `docs/spec/**`) are append-only. Write one named test per acceptance criterion; the test command is `{test_cmd}`.")
        what = "\n".join(what)
        if words(what) < 60: errs.append(f"{tid}: what has {words(what)} words")
        if "/" not in what: errs.append(f"{tid}: no file path in what")
        # ACs
        acl = []
        neg = False
        for a in t["acs"]:
            k = "happy"
            if a.startswith("!"): k, a, neg = "negative", a[1:], True
            elif a.startswith("~"): k, a, neg = "edge", a[1:], True
            acl.append((k, a.strip()))
        if ops:
            acl.append(("happy", f"Given this branch, when `make openapi-sync` runs, then `api/openapi/` lints clean, {', '.join(ops[:6])}{' and the rest' if len(ops) > 6 else ''} are `x-status: implemented`, the route diff is empty in both directions and their contract tests pass against real responses."))
        if authz:
            o, a = authz[0]
            allowed = API.roles_for(o, a); denied = [r for r in API.ROLES if r not in allowed]
            who = allowed[0] if allowed[0] != "operator" else "operator"
            mail = S["operator"] if who == "operator" else f"{who}@acme.test"
            acl.append(("happy", f"Given seeded `{mail}`, when it performs `{a}` on `{o}` in org `acme`, then the Casbin enforcer allows it and the response is 2xx."))
            dn = denied[0] if denied else "member"
            acl.append(("negative", f"Given seeded `{dn}@acme.test` without `{a}` on `{o}`, when it makes the same call, then the response is 403 problem+json `forbidden`; and given `owner@globex.test` addressing an acme `{o}`, then the response is 404 (no existence leak)." if denied else f"Given `owner@globex.test` addressing an acme `{o}`, when it makes the same call, then the response is 404 and an audit row records the refusal without the target name."))
            neg = True
        if t["seed"]:
            acl.append(("happy", f"Given `make seed -- --reset`, when the demo loads, then manifests {', '.join(t['seed'])} are applied idempotently (second run changes 0 rows) and the feature is usable as `{S['owner']}`."))
        if t["metrics"]:
            acl.append(("nfr", f"Given `make verify-otel` after one pass of the flow, when the collector file exporter is read, then {', '.join(m.split(':')[0] for m in t['metrics'])} are present with `service.version` equal to `make version`."))
        if t["process"]:
            acl.append(("happy", f"Given a deploy of this build, when `{BASE}/health` loads, then `health-row-{t['process']}` shows status UP and parity `MATCH`."))
        runnable = bool(ops or t["screens"] or t["process"] or t["verify"])
        ver = t["verify"]
        if runnable and not ver:
            if ops:
                o = OPS[ops[0]]
                ver = f"on the seeded stack, mint a token with `hugo dev token --user {S['owner']}` and call `{o['method']} {BASE}{L.API_PREFIX}{o['path']}` through the ingress; expect the documented 2xx body, then confirm the side effect (row, event or command) with the acceptance query in VERIFICATION.md."
            else:
                errs.append(f"{tid}: runnable ticket without verify")
        if ver:
            acl.append(("happy", "Verify: " + ver))
        test = t["test"] or {"FL": "cd apps/hugo_app && flutter test", "WEB": "pnpm --filter web test", "EXT": "pnpm --filter extension test"}.get(t["lane"], f"go test ./{t['lock'].rstrip('/')}/...")
        acl.append(("nfr", f"Test: `{test}` exits 0 from a clean checkout and every AC above maps to one named test (`AC<n>` in the test name); `make ci-local` is green."))
        if len(acl) < 3: errs.append(f"{tid}: {len(acl)} ACs")
        if not neg: errs.append(f"{tid}: no negative/edge AC")
        acs = [dict(id=f"AC-{i}", kind=k, text=x) for i, (k, x) in enumerate(acl, 1)]
        steps = ["Read the linked spec pages and the blockers' merged PRs; stop if any blocker is not on main.",
                 "Write the failing tests named after each AC."]
        steps += [f"Create or change `{dpath(d)}`." for d in t["deliver"]]
        steps += ["Run the Test command and `make ci-local`; run the Verify step on `make up && make seed`.",
                  "Update `docs/spec/**`, docs and seed in the same PR; write RESULT.json."]
        notes_impl = " ".join(f"{i}. {s}" for i, s in enumerate(steps[:10], 1)) + (f" Traps: {t['traps']}" if t["traps"] else "")
        oos = []
        for u in ub[:2]: oos.append(f"{REG[u]['summary']} — owned by {u}.")
        if not oos:
            for d in t["_deps"][:1]:
                if d["tempId"] in REG: oos.append(f"{REG[d['tempId']]['summary']} — already delivered by {d['tempId']}; do not change it here.")
        if not oos: oos.append("Any behaviour not listed in the deliverables — raise a CR-nnn in docs/spec/CHANGES.md.")
        oos.append("Work that grows past 16 person-hours — stop and split into a CR-nnn follow-up (rule 11-ticket-size).")
        layer = t["layer"] or ("ui" if t["lane"] in ("FL", "WEB") else "full_stack" if t["lane"] in ("EXT", "PKG") else "backend")
        h = t["hours"]
        links = [dict(title="Harness preamble", url=f"{P}/spec/CURSOR_PREAMBLE.md"), dict(title="Runbook", url=f"{P}/plan/BUILD_PLAN.md")]
        for sp in lane[6]:
            links.append(dict(title=sp, url=f"{P}/spec/{sp}"))
        if ops: links.append(dict(title="OpenAPI (live)", url="api/openapi/hugo.v1.yaml"))
        for s in t["screens"] or []:
            links.append(dict(title=f"Screen {s}", url=f"{P}/ui/screens/{s}.html"))
        tk = dict(
            tempId=tid, summary=t["summary"], issueType="Task" if t["lane"] in ("INF", "CON", "VER") else "Story",
            priority=t["priority"] or ("Highest" if t["phase"] == "infra" else "High" if t["lane"] in ("AUTH", "TUN", "RUN", "POL", "API", "SEED") else "Medium"),
            labels=[f"lane:{t['lane']}", f"phase:{t['phase']}", f"release:{t['release']}", f"size:{size_of(h)}", f"pack:{L.SLUG}"],
            layer=layer, systems=[dict(system=lane[3], component=lane[4])], areasProposed=[t["lane"]],
            forgeRepo=L.REPO, forgeMode="cursor-cloud-agent", parentTempId=None,
            blockedByTempIds=[d["tempId"] for d in t["_deps"]], why=why, what=what, outOfScope=oos, acceptanceCriteria=acs,
            nfrs=[dict(id="NFR-1", text="No vendor telemetry SDK, no hand-written role check, no hand-written request/response type, no hard-coded version (rules 17-21).")],
            technicalDetails=dict(services=[t["lock"]] + t["extra_locks"],
                                  apiContract=(apifile + ": " + ", ".join(ops)) if ops else "none",
                                  dataMigration=t["migration"],
                                  idempotency="Mutations accept Idempotency-Key and are safe to retry; jobs claim work with a unique key." if t["phase"] != "ui" else "UI actions disable while pending and send Idempotency-Key.",
                                  configKeys=t["config"], vendors=t["vendors"], implementerNotes=notes_impl),
            featureFlag=None,
            releaseNotes=dict(title=t["summary"], description=(t["why"].strip()[:270]), impacts=[lane[0]],
                              audience="customer" if t["lane"] in ("FL", "WEB", "PKG", "EXT") else "internal", visibility="silent" if t["phase"] == "infra" else "announce"),
            userInterface=(dict(screens=[f"{P}/ui/screens/{s}.html" for s in t["screens"]], routes=[], designLink=f"{P}/ui/screens/{t['screens'][0]}.html",
                                states=["loading", "empty", "error", "ready", "offline"], accessibility="Labels on every control, focus order, text scales to 200%, status never by colour alone.",
                                browsers=["Chromium", "Firefox", "WebKit"] if t["lane"] == "WEB" else ["n/a (Flutter)"], visualBaseline=f"{P}/ui/screens/{t['screens'][0]}.png") if t["screens"] else None),
            logging=dict(events=[dict(name=f"{t['lane'].lower()}.{tid.lower().replace('-', '_')}", level="info", when="the main outcome of this ticket happens", fields=["account_id", "bot_id", "run_id", "outcome"])],
                         requiredFieldsEveryLine=["ts", "level", "msg", "service", "version", "commit", "trace_id", "span_id"],
                         neverLog=["tokens", "secrets", "passwords", "message content", "email on auth refusal"], retention="per environment collector policy"),
            metrics=dict(metrics=[dict(name=m.split(":")[0], type=m.split(":")[1], labels=["service.name", "deployment.environment"]) for m in (t["metrics"] or [])], dashboard="hugo-overview", alerts=[], sloTouched="none"),
            analyticsEvents=[],
            environment=dict(name="local compose stack (make up && make seed) and GCP dev", testData=f"Default seeded project: org `{S['org']}` ({S['org_name']}), bot `{S['bot']}`, persona `{S['owner']}` through {BASE}; other-tenant persona `owner@globex.test`. {t['fixtures'] or 'Fixtures under fixtures/data/ as listed in FIXTURES.md.'}"),
            dependenciesRisks=dict(dependsOn=[d["tempId"] for d in t["_deps"]], vendorsInTest=["none: hugo-fakes doubles only"], risks=t["traps"] or "Scope creep past the listed deliverables.", rollback="Revert the PR; migrations are expand-only so no data rollback is needed."),
            dependencies=t["_deps"], produces=t["_produces"], consumes=[d["provides"] for d in t["_deps"]],
            estimate=dict(personHours=h, size=size_of(h), complexity=min(5, 1 + int(h) // 4), basis=(f"{n} deliverables under {t['lock']}; " + (t["basis"] or f"{lane[0].lower()} work with tests and a Verify step"))[:200],
                          agentHours={"S": 4, "M": 7, "L": 11, "XL": 16}[size_of(h)]),
            notes=NOTES, links=links)
        tk["_meta"] = dict(lane=t["lane"], phase=t["phase"], release=t["release"], lock=[t["lock"]] + t["extra_locks"], ops=ops, screens=t["screens"] or [], process=t["process"], seed=t["seed"] or [], metrics=t["metrics"] or [])
        out.append(tk)
    if errs:
        raise SystemExit("TICKET BAR FAILED:\n  " + "\n  ".join(errs[:80]) + f"\n  ... {len(errs)} error(s)")
    return out

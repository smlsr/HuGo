"""Generated spec pages: OpenAPI, SQL, Casbin, SCHEMA.md, SCREENS.md, AUTH matrix, FUNCTION-CATALOG.md, VERSIONING.md."""
import json, re, sys, pathlib, collections, yaml
sys.path.insert(0, str(pathlib.Path(__file__).parent))
import layout as L
from model import api as API, schema as SCH, screens as SCR

SPEC = L.ROOT / "spec"
SKILL = pathlib.Path("/root/.claude/skills/synced/a6a12003-e36a-4974-96dc-f7037bacc8a0_625a9e34-24ac-495a-923f-c742f7ff3f80/build-pack/SKILL.md")
SCHEMA_TABLE = {"Account": "accounts", "ApiKey": "api_keys", "Device": "devices", "Bot": "bots", "Conversation": "conversations", "Run": "runs",
                "Approval": "approvals", "Channel": "channels", "Routine": "routines", "Skill": "skills", "TeachSession": "teach_recordings",
                "Computer": "computers", "SignInRequest": "sign_in_requests", "McpServer": "mcp_servers", "PluginInstall": "plugins_installed",
                "RegistryPlugin": "registry_plugins", "MemoryFile": "memory_files", "Blob": "blobs", "AuditEvent": "audit_events",
                "PolicyRule": "policy_rules", "PushToken": "push_tokens", "Plan": "plans", "OidcProvider": "oidc_providers", "WebhookEndpoint": "webhook_endpoints"}
HIDE = {"secret_ref", "secret_hash", "key_hash", "refresh_hash", "token", "ciphertext", "public_key", "account_id"}
OATYPE = {"ulid": {"type": "string", "pattern": "^[0-9A-HJKMNP-TV-Z]{26}$"}, "text": {"type": "string"}, "ts": {"type": "string", "format": "date-time"},
          "jsonb": {}, "bool": {"type": "boolean"}, "bigint": {"type": "integer", "format": "int64"}, "int": {"type": "integer"}, "bytea": {"type": "string", "format": "byte"}, "bigserial": {"type": "integer"}}
HEALTH_KEYS = ["status", "service", "version", "baseVersion", "build", "hash", "shortHash", "commit", "buildDate", "runtime", "os", "hostname", "startedAt", "uptimeSec"]

def ticket_for_ops():
    m = json.load(open(L.ROOT / "plan" / "model.json"))
    return {o: t["id"] for t in m for o in t["ops"]}

def components():
    tabs = SCH.all_tables()
    sch = {
        "Problem": {"type": "object", "required": ["type", "title", "status", "code"], "properties": {
            "type": {"type": "string"}, "title": {"type": "string"}, "status": {"type": "integer"}, "code": {"type": "string"},
            "detail": {"type": "string"}, "pointer": {"type": "string"}, "trace_id": {"type": "string"}}},
        "HealthInfo": {"type": "object", "required": HEALTH_KEYS, "properties": {k: {"type": "string"} for k in HEALTH_KEYS}},
        "FleetServiceRow": {"type": "object", "required": ["service", "program", "module", "kind", "status", "version", "versionMatch"], "properties": {
            **{k: {"type": "string"} for k in ["service", "program", "module", "kind", "status", "version", "baseVersion", "build", "hash", "shortHash", "buildDate", "go", "startedAt", "uptimeSec", "message"]},
            "latencyMs": {"type": "integer"}, "versionMatch": {"type": "boolean"}}},
        "FleetReport": {"type": "object", "required": ["status", "service", "mode", "checkedAt", "version", "allUp", "allVersionMatch", "totalServices", "upServices", "matchedServices", "services", "runnerd"], "properties": {
            **{k: {"type": "string"} for k in ["status", "service", "mode", "checkedAt", "version", "baseVersion", "build", "hash", "shortHash", "buildDate", "go", "startedAt", "uptimeSec", "schemaVersion", "skillsBundleVersion"]},
            "allUp": {"type": "boolean"}, "allVersionMatch": {"type": "boolean"}, "totalServices": {"type": "integer"}, "upServices": {"type": "integer"}, "matchedServices": {"type": "integer"},
            "services": {"type": "array", "items": {"$ref": "#/components/schemas/FleetServiceRow"}}, "runnerd": {"type": "array", "items": {"$ref": "#/components/schemas/FleetServiceRow"}}}},
    }
    for name, (owner, schema, _, _) in {t: v for t, v in API.TAGS.items()}.items():
        if schema in sch: continue
        t = SCHEMA_TABLE.get(schema)
        if t:
            props = {c[0]: dict(OATYPE[c[1]]) for c in tabs[t]["cols"] if c[0] not in HIDE}
            sch[schema] = {"type": "object", "description": f"Projection of table `{t}` (secret and tenant columns never returned).", "properties": props}
        else:
            sch[schema] = {"type": "object", "description": f"{schema}: fields are completed by the owning ticket before code (rule 18).", "additionalProperties": True}
    return sch

def op_obj(o, tickets):
    op = o["op"]; tag = o["tag"]; schema = API.TAGS[tag][1]
    ws = op.startswith("open")
    d = {"operationId": op, "tags": [tag], "summary": re.sub(r"([a-z])([A-Z])", r"\1 \2", op).lower().capitalize(),
         "x-audience": "internal" if tag in ("tunnel", "platform") else "external", "x-status": "planned", "x-ticket": tickets.get(op, "UNASSIGNED")}
    if o["obj"]:
        d["security"] = [{"scimBearer": []}] if tag == "scim" else [{"session": []}, {"apiKey": []}]
        d["x-authz"] = {"obj": o["obj"], "act": o["act"]}
    else:
        d["security"] = []; d["x-public-reason"] = API.PUBLIC[op]
    params = [{"name": p, "in": "path", "required": True, "schema": {"type": "string"}} for p in re.findall(r"\{(\w+)\}", o["path"])]
    if o["method"] == "GET" and (op.startswith(("list", "search")) or op.endswith("Events")):
        params += [{"$ref": "#/components/parameters/Cursor"}, {"$ref": "#/components/parameters/Limit"}]
    if op == "getFleetHealth": params.append({"name": "all", "in": "query", "schema": {"type": "boolean"}})
    if o["method"] in ("POST", "PUT", "PATCH", "DELETE") and not ws: params.append({"$ref": "#/components/parameters/IdempotencyKey"})
    if params: d["parameters"] = params
    ref = {"$ref": f"#/components/schemas/{'FleetReport' if op == 'getFleetHealth' else schema}"}
    if o["method"] in ("POST", "PUT", "PATCH") and not ws:
        d["requestBody"] = {"required": True, "content": {"application/json": {"schema": {"type": "object", "additionalProperties": True}, "example": {}}}}
    ok = {"description": "OK", "headers": {"X-Hugo-Version": {"$ref": "#/components/headers/Version"}, "X-RateLimit-Remaining": {"$ref": "#/components/headers/RateRemaining"}}}
    if ws: resp = {"101": {"description": "Switching Protocols (WebSocket); frames are defined in api/asyncapi/events.v1.yaml"}}
    elif o["method"] == "DELETE": resp = {"204": {"description": "Deleted"}}
    elif op.startswith(("list", "search")):
        resp = {"200": dict(ok, content={"application/json": {"schema": {"type": "object", "required": ["items"], "properties": {"items": {"type": "array", "items": ref}, "next_cursor": {"type": "string"}}}, "example": {"items": []}}})}
    else:
        resp = {"200": dict(ok, content={"application/json": {"schema": ref, "example": {}}})}
    for code, name in [("400", "BadRequest"), ("401", "Unauthorized"), ("403", "Forbidden"), ("404", "NotFound"), ("409", "Conflict"), ("422", "Validation"), ("429", "RateLimited"), ("500", "Internal"), ("503", "Unavailable")]:
        if code in ("401", "403") and not o["obj"] and code == "403": continue
        resp[code] = {"$ref": f"#/components/responses/{name}"}
    d["responses"] = resp
    return d

def openapi():
    out = SPEC / "openapi"; (out / "paths").mkdir(parents=True, exist_ok=True)
    tickets = ticket_for_ops()
    by_tag = collections.defaultdict(dict); owner = {}
    for o in API.ops():
        full = (o["path"] if o["tag"] == "scim" else L.API_PREFIX + o["path"])
        assert owner.setdefault(full, o["tag"]) == o["tag"], f"path {full} split across tags"
        by_tag[o["tag"]].setdefault(full, {})[o["method"].lower()] = op_obj(o, tickets)
    paths = {}
    for tag, items in by_tag.items():
        (out / "paths" / f"{tag}.yaml").write_text(yaml.safe_dump(items, sort_keys=False, width=140).replace("'#/components/", "'../hugo.v1.yaml#/components/"))
        for p in items:
            paths[p] = {"$ref": f"paths/{tag}.yaml#/{p.replace('~', '~0').replace('/', '~1')}"}
    problem = lambda desc, code: {"description": desc, "content": {"application/problem+json": {"schema": {"$ref": "#/components/schemas/Problem"}, "example": {"type": "about:blank", "title": desc, "status": 0, "code": code}}}}
    root = {
        "openapi": "3.1.0",
        "info": {"title": "HUGO API", "version": "v1", "description": "Single source of truth for every HUGO HTTP API (rule 18). hugo-cloud and hugod serve the same operations. Generated baseline; edit the live copy under api/openapi/."},
        "servers": [{"url": f"https://{L.DOMAIN_LOCAL}", "description": "local stack"}],
        "tags": [{"name": t} for t in API.TAGS],
        "paths": paths,
        "components": {
            "securitySchemes": {"session": {"type": "http", "scheme": "bearer", "bearerFormat": "JWT"}, "apiKey": {"type": "http", "scheme": "bearer", "description": "hugo_sk_ account API key"}, "scimBearer": {"type": "http", "scheme": "bearer"}},
            "parameters": {"Cursor": {"name": "cursor", "in": "query", "schema": {"type": "string"}}, "Limit": {"name": "limit", "in": "query", "schema": {"type": "integer", "minimum": 1, "maximum": 200, "default": 50}},
                           "IdempotencyKey": {"name": "Idempotency-Key", "in": "header", "schema": {"type": "string", "maxLength": 128}}},
            "headers": {"Version": {"schema": {"type": "string"}, "description": "5-part version of the build that served the request"}, "RateRemaining": {"schema": {"type": "integer"}}},
            "responses": {"BadRequest": problem("Bad request", "invalid_request"), "Unauthorized": problem("Unauthorized", "invalid_credentials"), "Forbidden": problem("Forbidden", "forbidden"),
                          "NotFound": problem("Not found", "not_found"), "Conflict": problem("Conflict", "conflict"), "Validation": problem("Validation failed", "validation_failed"),
                          "RateLimited": problem("Rate limited", "RATE_LIMITED"), "Internal": problem("Internal error", "internal"), "Unavailable": problem("Bot offline or upstream unavailable", "bot_offline")},
            "schemas": components()}}
    yaml.safe_dump(root, open(out / "hugo.v1.yaml", "w"), sort_keys=False, width=140)
    # internal.yaml: root and non-versioned endpoints of every process
    ip = {}
    for line in API.INTERNAL.strip().splitlines():
        m, path, op, proc, desc = line.split(None, 4)
        ws = op.startswith("open")
        ip.setdefault(path, {})[m.lower()] = {
            "operationId": op, "tags": [proc], "summary": desc, "x-audience": "internal", "x-status": "planned", "x-process": proc,
            "x-nonprod": "non-prod" in desc, "security": [], "x-public-reason": "liveness and test doubles are unauthenticated; fakes refuse to start in prod" if "box" not in op.lower() else "bearer HUGO_BOX_TOKEN checked in the WebSocket handshake",
            **({"parameters": [{"name": p, "in": "path", "required": True, "schema": {"type": "string"}} for p in re.findall(r"\{(\w+)\}", path)]} if "{" in path else {}),
            "responses": ({"101": {"description": "WebSocket"}} if ws else {"200": {"description": "OK", "content": {"application/json": {"schema": ({"$ref": "hugo.v1.yaml#/components/schemas/HealthInfo"} if op == "getHealthz" else {"type": "object", "additionalProperties": True}), "example": {}}}}}) | {"500": {"$ref": "hugo.v1.yaml#/components/responses/Internal"}}}
    yaml.safe_dump({"openapi": "3.1.0", "info": {"title": "HUGO internal and non-versioned endpoints", "version": "v1"}, "paths": ip}, open(out / "internal.yaml", "w"), sort_keys=False, width=140)
    return len(API.ops()), len(ip)

def sqlfiles():
    out = SPEC / "sql"; out.mkdir(exist_ok=True)
    for mig in SCH.TABLES: open(out / f"{mig}.sql", "w").write(SCH.sql(mig))
    md = ["# SCHEMA", "", "Every table. Generated from `tools/model/schema.py`; migrations are `HUGO/spec/sql/*.sql`, seeded to `db/migrations/`.", "",
          "Rules: ULID primary keys generated where the row is born; every tenant table carries `account_id` and has row-level security enabled; repositories take the account from context and refuse without it; migrations are expand-only and idempotent; `B` tables also exist in the bot SQLite store (`db/migrations/bot/`, same columns, JSONB as TEXT).", ""]
    for mig, tabs in SCH.TABLES.items():
        md += [f"## {mig}", "", "| Table | Scope | Columns (type, flags) |", "| --- | --- | --- |"]
        for name, (flags, cols) in tabs.items():
            scope = ("tenant" if "T" in flags else "global") + (" + bot" if "B" in flags else "")
            md.append(f"| `{name}` | {scope} | " + ", ".join(f"`{c.split(':')[0]}` {c.split(':')[1]}{' ' + '/'.join(c.split(':')[2:]) if len(c.split(':')) > 2 else ''}" for c in cols) + " |")
        md.append("")
    open(SPEC / "SCHEMA.md", "w").write("\n".join(md))

def casbin():
    out = SPEC / "casbin"; out.mkdir(exist_ok=True)
    open(out / "model.conf", "w").write("""[request_definition]
r = sub, dom, obj, act

[policy_definition]
p = sub, dom, obj, act, eft

[role_definition]
g = _, _, _

[policy_effect]
e = some(where (p.eft == allow)) && !some(where (p.eft == deny))

[matchers]
m = g(r.sub, p.sub, r.dom) && (p.dom == "*" || p.dom == r.dom) && keyMatch2(r.obj, p.obj) && r.act == p.act
""")
    rows = ["# p, role, domain, obj, act, eft   generated from tools/model/api.py; one row per matrix cell"]
    cells = API.matrix()
    for (obj, act), roles in sorted(cells.items()):
        for r in roles:
            rows.append(f"p, role:{r}, *, {obj}, {act}, allow")
    open(out / "policy.csv", "w").write("\n".join(rows) + "\n")
    return cells

def auth_tenancy(cells):
    roles = API.ROLES + ["operator"]
    m = ["| obj | act | " + " | ".join(roles) + " | operations |", "| --- | --- | " + " | ".join("---" for _ in roles) + " | --- |"]
    byc = collections.defaultdict(list)
    for o in API.ops():
        if o["obj"]: byc[(o["obj"], o["act"])].append(o["op"])
    for (obj, act), allowed in sorted(cells.items()):
        m.append(f"| `{obj}` | `{act}` | " + " | ".join("allow" if r in allowed else "deny" for r in roles) + " | " + ", ".join(byc[(obj, act)]) + " |")
    tmpl = open(L.TOOLS / "static" / "AUTH-TENANCY.tmpl.md").read()
    pub = "\n".join(f"| `{k}` | {v} |" for k, v in API.PUBLIC.items())
    open(SPEC / "AUTH-TENANCY.md", "w").write(tmpl.replace("{{MATRIX}}", "\n".join(m)).replace("{{PUBLIC}}", pub))

def screens():
    rows = SCR.rows()
    model = {m["id"]: m for m in json.load(open(L.ROOT / "plan" / "model.json"))}
    tix = collections.defaultdict(list)
    for t in model.values():
        for s in t["screens"]: tix[s].append(t["id"])
    md = ["# SCREENS", "", "Every screen of the Flutter app (F) and the React web app and portal (W). Design of record: `HUGO/ui/screens/<id>-<slug>.html` and `.png`.", "",
          "UX rules: five states on every screen (loading, empty, error, ready, offline); every clickable below has the `data-testid` (web) or widget `Key` (Flutter) shown and a user-event test asserting the stated result; actions the caller lacks in `getMyPermissions` are hidden or disabled; status is never shown by colour alone; the version footer `ui-version` is on every screen.", "",
          "Shell navigation: Roster · Approvals · Routines · Skills · Plugins · MCP · Companions · Devices · Models · Audit · Settings; portal adds Billing · Plan · Members · SSO · Policies · Publisher; operators add Operator.", ""]
    js = []
    for s in rows:
        key = f"{s['id']}-{s['slug']}"
        md += [f"## {s['id']} {s['title']}", "", f"- Route: `{s['route']}` · Clients: {s['clients']} · Tickets: {', '.join(tix[key])}", f"- Job: {s['job']}",
               f"- Binds to: {', '.join('`'+o+'`' for o in s['ops'])}", "- States: loading, empty, error, ready, offline", "", "| Clickable (test id) | Result |", "| --- | --- |"]
        md += [f"| `{k}` | {v} |" for k, v in s["clicks"].items()] + [""]
        js.append(dict(id=s["id"], slug=s["slug"], route=s["route"], title=s["title"], job=s["job"], tickets=tix[key], clients=s["clients"], ops=s["ops"], clickables=s["clicks"]))
    open(SPEC / "SCREENS.md", "w").write("\n".join(md))
    (L.ROOT / "ui" / "screens").mkdir(parents=True, exist_ok=True)
    json.dump(js, open(L.ROOT / "ui" / "screens" / "screens.json", "w"), indent=1)

def function_catalog():
    import common as C
    t = json.load(open(L.ROOT / "tickets" / "HUGO_TICKETS.json"))["tickets"]
    lanes = collections.defaultdict(list)
    for x in t: lanes[next(l.split(":")[1] for l in x["labels"] if l.startswith("lane:"))].append(x)
    md = ["# FUNCTION CATALOG", "", "Every function of HUGO grouped by area, with the ticket that delivers it. Generated from the ticket set.", ""]
    for ln, ts in lanes.items():
        md += [f"## {ln} — {C.LANES[ln][0]}", "", "| Ticket | Function | Hours | Release |", "| --- | --- | --- | --- |"]
        md += [f"| {x['tempId']} | {x['summary']} | {x['estimate']['personHours']} | {next(l.split(':')[1] for l in x['labels'] if l.startswith('release:'))} |" for x in ts] + [""]
    md += ["## Acceptance queries", "", "Q1 to Q10 in `00-FREEZE.md` map to: Q1 VER-ISOLATION; Q2 VER-INJECTION, POL-ENGINE; Q3 RTN-FIRE, VER-E2E-CORE; Q4 RUN-PARITY; Q5 VER-E2E-FAILOVER; Q6 INFER-PROXY, VER-E2E-CORE; Q7 API-ENTITLEMENTS; Q8 PLG-INSTALL; Q9 INF-FLEET, VER-DEPLOY-DRILLS; Q10 G-VERIFY.", ""]
    open(SPEC / "FUNCTION-CATALOG.md", "w").write("\n".join(md))

def versioning():
    s = SKILL.read_text()
    a = s.index("### V1. One version string"); b = s.index("## 15. SSO and RBAC reference")
    body = s[a:b].rstrip()
    body = (body.replace("<product>", L.SLUG).replace("<Product>", L.PRODUCT).replace("<PRODUCT>", L.SLUG.upper())
                .replace("<module>", L.MODULE).replace("'<api-client>'", "'@hugo/api-client-ts'"))
    head = open(L.TOOLS / "static" / "VERSIONING.head.md").read()
    open(SPEC / "VERSIONING.md", "w").write(head + "\n" + body + "\n")

if __name__ == "__main__":
    n, i = openapi(); sqlfiles(); cells = casbin(); auth_tenancy(cells); screens(); function_catalog(); versioning()
    print(f"openapi ops={n} internal paths={i} matrix cells={len(cells)} tables={len(SCH.all_tables())} screens={len(SCR.rows())}")

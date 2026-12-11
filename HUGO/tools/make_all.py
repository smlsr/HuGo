"""Regenerate the whole pack and validate it. Prints ALL CHECKS PASS or the failures. Usage: python3 HUGO/tools/make_all.py [--zip]"""
import json, sys, pathlib, subprocess, re, tempfile, shutil, ast, zipfile, datetime
HERE = pathlib.Path(__file__).parent; sys.path.insert(0, str(HERE))
import layout as L
R = L.ROOT; P = L.PACK; fails = []; rows = []
def ck(name, ok, detail=""):
    rows.append((name, "PASS" if ok else "FAIL", detail)); (fails.append(f"{name}: {detail}") if not ok else None)
def run(script, *a):
    r = subprocess.run([sys.executable, str(HERE / script), *a], capture_output=True, text=True, cwd=HERE)
    ck(f"generate {script}", r.returncode == 0, (r.stdout.strip().splitlines() or [""])[-1] if r.returncode == 0 else r.stderr.strip()[-400:])
for s in ["build.py", "gen_spec.py", "gen_plan.py", "gen_jira.py", "gen_rules.py", "gen_misc.py", "gen_screens.py", "gen_swimlane.py", "gen_buildmap.py"]: run(s)

import yaml
tk = json.load(open(R / "tickets" / "HUGO_TICKETS.json"))["tickets"]; ids = {t["tempId"] for t in tk}
graph = json.load(open(R / "plan" / "graph.json")); sched = json.load(open(R / "plan" / "schedule.json"))
# 1 parse everything
bad = []
for p in R.rglob("*"):
    if "__pycache__" in p.parts or not p.is_file(): continue
    try:
        if p.suffix == ".json": json.load(open(p))
        elif p.suffix in (".yaml", ".yml"): yaml.safe_load(open(p))
        elif p.suffix == ".py": ast.parse(p.read_text())
    except Exception as e: bad.append(f"{p.relative_to(R)}: {e}")
ck("every JSON/YAML/Python file parses", not bad, "; ".join(bad[:3]))
try:
    import sqlglot; n = 0; sb = []
    for p in sorted((R / "spec" / "sql").glob("*.sql")):
        try: n += len(sqlglot.parse(p.read_text(), read="postgres"))
        except Exception as e: sb.append(f"{p.name}: {str(e)[:120]}")
    ck("SQL migrations parse (sqlglot, postgres)", not sb, f"{n} statements" if not sb else "; ".join(sb[:2]))
except ImportError: ck("SQL migrations parse", False, "sqlglot not installed")
for sh in [R / "bootstrap.sh", R / "install" / "gcp" / "bootstrap.sh"]:
    r = subprocess.run(["bash", "-n", str(sh)], capture_output=True, text=True); ck(f"bash -n {sh.relative_to(R)}", r.returncode == 0, r.stderr[:200])
# 2 tickets
ck("ticket count >= 150", len(tk) >= 150, str(len(tk)))
ck("no ticket over 16 person-hours", max(t["estimate"]["personHours"] for t in tk) <= 16, f"max {max(t['estimate']['personHours'] for t in tk)}")
ck("every blocker exists", all(b in ids for t in tk for b in t["blockedByTempIds"]))
ck("every edge has a provides reason", all(e.get("provides") for e in graph["edges"]), f"{len(graph['edges'])} edges")
ck("ticket edges == graph edges", {(b, t["tempId"]) for t in tk for b in t["blockedByTempIds"]} == {(e["src"], e["dst"]) for e in graph["edges"]})
def live_ok(u):
    if (R.parent / u).exists(): return True
    return any(u.startswith(dst + "/") and (R / src / u[len(dst) + 1:]).exists() for src, dst in L.LIVE.items()) or (u.startswith("docs/spec/") and (R / "spec" / u[10:]).exists())
miss = sorted({l["url"] for t in tk for l in t["links"] if not live_ok(l["url"])})
ck("every ticket link exists", not miss, ", ".join(miss[:5]))
ui_miss = [t["tempId"] for t in tk if t.get("userInterface") and not all((R.parent / s).exists() for s in t["userInterface"]["screens"] + [t["userInterface"]["visualBaseline"]])]
ck("every UI ticket's screen HTML and PNG exist", not ui_miss, ", ".join(ui_miss[:5]))
ck("no lock path inside the pack", not [t["tempId"] for t in tk for s in t["technicalDetails"]["services"] if s.startswith(P + "/")])
ck("every ticket has Test AC and a negative/edge AC", all(any(a["text"].startswith("Test:") for a in t["acceptanceCriteria"]) and any(a["kind"] in ("negative", "edge") for a in t["acceptanceCriteria"]) for t in tk))
# 3 phase order and schedule
st = {t["id"]: t for t in sched["tickets"]}
ck("nothing starts before its blockers end", all(st[t["id"]]["start"] >= st[b]["end"] - 1e-6 for t in sched["tickets"] for b in t["blockedBy"]))
ev = sorted([(t["start"], 1) for t in sched["tickets"]] + [(t["end"], -1) for t in sched["tickets"]], key=lambda x: (x[0], x[1])); cur = peak = 0
for _, d in ev: cur += d; peak = max(peak, cur)
ck("agent cap held", peak <= sched["cap"], f"peak {peak} / cap {sched['cap']}")
g0 = st["G0-GATE"]["end"]; gapi = st["G-API"]["end"]
ck("phase order: services after G0, screens after G-API", all(t["start"] >= g0 - 1e-6 for t in sched["tickets"] if t["phase"] == "svc" and t["lane"] not in ("PKG", "EXT") or t["phase"] in ("ui", "verify")) and all(t["start"] >= gapi - 1e-6 for t in sched["tickets"] if t["phase"] == "ui"), f"G0 h+{g0:.0f}, G-API h+{gapi:.0f}")
def overlap(a, b): return any(x.startswith(y) or y.startswith(x) for x in a for y in b)
conf = [(a["id"], b["id"]) for i, a in enumerate(sched["tickets"]) for b in sched["tickets"][i + 1:] if a["start"] < b["end"] - 1e-6 and b["start"] < a["end"] - 1e-6 and overlap(a["locks"], b["locks"])]
ck("no two concurrent agents share a lock", not conf, str(conf[:3]))
# 4 OpenAPI
oa = yaml.safe_load(open(R / "spec" / "openapi" / "hugo.v1.yaml")); _pf = {}
for _p, _it in list(oa["paths"].items()):
    if "$ref" in _it:
        _f, _k = _it["$ref"].split("#/"); _pf.setdefault(_f, yaml.safe_load(open(R / "spec" / "openapi" / _f))); oa["paths"][_p] = _pf[_f][_k.replace("~1", "/").replace("~0", "~")]
ops = [(p, m, o) for p, it in oa["paths"].items() for m, o in it.items() if m in ("get", "post", "put", "patch", "delete")]
lint = [f"{m} {p}" for p, m, o in ops if not (o.get("operationId") and o.get("x-audience") and "security" in o and o.get("tags") and any(str(c).startswith(("4", "5")) or c == "default" for c in o["responses"]) and (o.get("x-authz") or o["security"] == []) and o.get("x-ticket") in ids)]
ck("OpenAPI own-lint: operationId, x-audience, security, tags, error response, x-authz, x-ticket", not lint, f"{len(ops)} operations" if not lint else ", ".join(lint[:4]))
opids = [o["operationId"] for _, _, o in ops]; ck("operationIds unique", len(opids) == len(set(opids)))
refs = set(re.findall(r"#/components/(\w+)/(\w+)", json.dumps(oa))); ck("path files reference components through the root document", "'#/components" not in "".join(p.read_text() for p in (R / "spec" / "openapi" / "paths").glob("*.yaml"))); ck("every $ref resolves", all(n in oa["components"].get(k, {}) for k, n in refs), f"{len(refs)} refs")
cited = {o for t in tk for o in re.findall(r"\b([a-z][A-Za-z]+)\b", t["technicalDetails"]["apiContract"]) if o in opids}
ck("every operation is delivered by a ticket", {o.get("x-ticket") for _, _, o in ops} <= ids)
pol = [l.split(",") for l in (R / "spec" / "casbin" / "policy.csv").read_text().splitlines() if l.startswith("p,")]
objs = {c[3].strip() for c in pol}; ck("every x-authz object has policy rows", all(o["x-authz"]["obj"] in objs for _, _, o in ops if o.get("x-authz")), f"{len(pol)} policy rows")
# 5 versioning, telemetry, turnkey
v = (R / "spec" / "VERSIONING.md").read_text(); ck("VERSIONING.md placeholders filled", not re.search(r"<product>|<Product>|<module>", v), f"{len(v)} chars; VER ids {len(set(re.findall(r'VER-\d+', v)))}")
ven = []
for p in R.rglob("*"):
    if p.is_file() and p.suffix in (".md", ".mdc", ".yaml", ".json", ".py", ".sh") and "__pycache__" not in p.parts and p.name != "make_all.py":
        for i, ln in enumerate(p.read_text(errors="ignore").splitlines(), 1):
            if re.search(r"datadog|dogstatsd|dd-trace", ln, re.I) and not re.search(r"\bno\b|never|forbid|fails|rules out|without|not |No Datadog|picks it up", ln, re.I): ven.append(f"{p.relative_to(R)}:{i}")
ck("no vendor telemetry except as a prohibition", not ven, ", ".join(ven[:4]))
hand = []
for f in ["spec/INSTALL.md", "spec/INFRA.md", "spec/CICD.md"]:
    for i, ln in enumerate((R / f).read_text().splitlines(), 1):
        if re.search(r"click (in|on) the console|manually (create|run|set)|by hand(?! is)", ln, re.I) and not re.search(r"never|no |not ", ln, re.I): hand.append(f"{f}:{i}")
ck("install pages contain no hand steps", not hand, ", ".join(hand[:4]))
# 6 rules
rd = R / "repo-root" / ".cursor" / "rules" / L.SLUG; al = sum(p.stat().st_size for p in rd.glob("*.mdc") if "alwaysApply: true" in p.read_text())
ck("always-on rules <= 8 KB, each rule < 500 lines, frontmatter present", al <= 8192 and all(len(p.read_text().splitlines()) < 500 and p.read_text().startswith("---\n") for p in rd.glob("*.mdc")), f"{al} bytes, {len(list(rd.glob('*.mdc')))} rules")
# 7 jira
j = json.load(open(R / "JIRA_IMPORT.json")); iss = j["projects"][0]["issues"]; ext = [i["externalId"] for i in iss]
ck("Jira: one issue per ticket, namespaced unique ids, warp label, links resolve, descriptions under limit",
   len(iss) == len(tk) and len(set(ext)) == len(ext) and all(e.startswith(L.NS + ".") for e in ext) and all(f"warp:{i['externalId']}" in i["labels"] for i in iss)
   and all(l["sourceId"] in set(ext) and l["destinationId"] in set(ext) for l in j["links"]) and len(j["links"]) == len(graph["edges"]) and max(len(i["description"]) for i in iss) < 32767, f"{len(iss)} issues, {len(j['links'])} links")
# 8 screens, testplan
sj = json.load(open(R / "ui" / "screens" / "screens.json")); ck("every screen has HTML + PNG and a ticket", all((R / "ui" / "screens" / f"{s['id']}-{s['slug']}.{e}").exists() for s in sj for e in ("html", "png")) and all(s["tickets"] and set(s["tickets"]) <= ids for s in sj), f"{len(sj)} screens")
tp = yaml.safe_load(open(R / "testplan" / "cases" / "api" / "operations.yaml"))["cases"]; cl = yaml.safe_load(open(R / "testplan" / "cases" / "ui" / "clickables.yaml"))["clickables"]
ck("test plan: an API case per operation, a case per clickable", {c["operationId"] for c in tp} == set(opids) and len(cl) == sum(len(s["clickables"]) for s in sj), f"{len(tp)} API cases, {len(cl)} clickables")
ck("plan artifacts exist", all((R / "plan" / f).exists() for f in ["BUILD_PLAN.md", "ORCHESTRATE.md", "CURSOR_PLAN.md", "DEPENDENCIES.md", "ESTIMATE.md", "CURSOR_SWIMLANE.pdf", "BUILD_MAP.html", "AGENT_AUDIT.md"]))
# 9 bootstrap on a scratch repo
tmp = pathlib.Path(tempfile.mkdtemp()); 
try:
    shutil.copytree(R, tmp / P, ignore=shutil.ignore_patterns("__pycache__"))
    r1 = subprocess.run(["bash", str(tmp / P / "bootstrap.sh")], capture_output=True, text=True)
    need = ["AGENTS.md", "CLAUDE.md", "VERSION", f".cursor/rules/{L.SLUG}/00-core.mdc", "docs/spec/00-FREEZE.md", "docs/spec/DECISIONS.md", "api/openapi/hugo.v1.yaml", "config/casbin/policy.csv", "tests/plan/TEST-PLAN.md", "install/gcp/bootstrap.sh"]
    need += [str(pathlib.Path(L.LIVE.get("spec/sql", "db/migrations")) / p.name) for p in (R / "spec" / "sql").glob("*.sql")]
    missing = [n for n in need if not (tmp / n).exists()]
    (tmp / "AGENTS.md").write_text("mine"); r2 = subprocess.run(["bash", str(tmp / P / "bootstrap.sh")], capture_output=True, text=True)
    r3 = subprocess.run(["bash", str(tmp / P / "bootstrap.sh"), "--check"], capture_output=True, text=True)
    ck("bootstrap on a scratch repo: installs, never overwrites, --check reports drift", r1.returncode == 0 and not missing and (tmp / "AGENTS.md").read_text() == "mine" and "drift: 1" in r3.stdout, (r1.stderr[-200:] or ", ".join(missing[:4]) or r3.stdout.strip()[-60:]))
    r4 = subprocess.run(["bash", str(tmp / "install" / "gcp" / "bootstrap.sh"), "--project", "demo-proj", "--region", "us-central1", "--repo", "o/r", "--dry-run"], capture_output=True, text=True)
    ck("gcp bootstrap --dry-run prints the service account, role and bucket commands", r4.returncode == 0 and "service-accounts create" in (r4.stdout + r4.stderr) and (r4.stdout + r4.stderr).count("add-iam-policy-binding") >= 20, (r4.stderr or r4.stdout)[-160:] if r4.returncode else f"{(r4.stdout + r4.stderr).count('add-iam-policy-binding')} bindings")
finally: shutil.rmtree(tmp, ignore_errors=True)
r = subprocess.run([sys.executable, str(HERE / "next.py"), "--merged", "INF-REPO", "--cap", "18"], capture_output=True, text=True); ck("next.py runs", r.returncode == 0 and "START" in r.stdout)
# report
open_items = ["ssokit not attached: copy it to HUGO/reference/ssokit/ and confirm AUTH-TENANCY method names (GAP G-001)", "redocly, spectral and oasdiff not run here: CON-OPENAPI-SYNC installs them in the repo",
              "no product code exists yet, so `make ci-local`, `make verify` and Playwright have not run", "Vertex partner models may need a terms acceptance that the API refuses (GAP G-011)"]
md = [f"# PACK VALIDATION", "", f"Generated {datetime.date.today()} by `python3 {P}/tools/make_all.py`.", "", f"**{'ALL CHECKS PASS' if not fails else str(len(fails)) + ' CHECK(S) FAILED'}** — {len(tk)} tickets, {len(graph['edges'])} edges, {sum(t['estimate']['personHours'] for t in tk)} person-hours, makespan {sched['makespanHours']:.0f} h at {sched['cap']} agents, critical path {sched['criticalPathHours']} h.", "",
      "| Check | Result | Detail |", "| --- | --- | --- |"] + [f"| {a} | {b} | {str(c).replace('|', '/')[:160]} |" for a, b, c in rows] + ["", "## Not checked here (open items)", ""] + [f"- {o}" for o in open_items]
(R / "plan" / "PACK-VALIDATION.md").write_text("\n".join(md) + "\n")
for a, b, c in rows: print(f"{b}  {a}  {str(c)[:110]}")
if fails: print(f"\n{len(fails)} FAILED"); sys.exit(1)
if "--zip" in sys.argv:
    z = R.parent / f"{P}.zip"; z.unlink(missing_ok=True)
    with zipfile.ZipFile(z, "w", zipfile.ZIP_DEFLATED) as zf:
        for p in sorted(R.rglob("*")):
            if p.is_file() and "__pycache__" not in p.parts: zf.write(p, pathlib.Path(P) / p.relative_to(R))
    print(f"zip: {z} {z.stat().st_size // 1024} KB")
print("\nALL CHECKS PASS"); print("open items:"); [print(" -", o) for o in open_items]

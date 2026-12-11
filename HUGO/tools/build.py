"""Assemble tickets from t_*.py, validate, compute graph, write outputs. Fails loudly."""
import json, sys, pathlib, collections, itertools
sys.path.insert(0, str(pathlib.Path(__file__).parent))
import layout as L, common as C
from model import api as API, screens as SCR
import t_infra, t_core, t_caps, t_ui  # noqa: registers tickets
import jsonschema

def gate_edges():
    R = C.REG
    svc = [i for i, t in R.items() if t["phase"] == "svc" and i != "G-API"]
    have = {C.bsplit(b)[0] for b in R["G-API"]["blockers"]}
    R["G-API"]["blockers"] += [i for i in svc if i not in have]
    later = [i for i, t in R.items() if t["phase"] in ("ui", "verify") and i != "G-VERIFY"]
    R["G-VERIFY"]["blockers"] += later

def main(write=True):
    gate_edges()
    tickets = C.finalize()
    by = {t["tempId"]: t for t in tickets}
    errs = []
    schema = json.load(open(L.TOOLS / "ticket.schema.json"))
    clean = [{k: v for k, v in t.items() if k != "_meta"} for t in tickets]
    batch = dict(projectKey=L.JIRA_KEY, defaultIssueType="Story", defaultLabels=[f"pack:{L.SLUG}"],
                 source=dict(prdTitle="HUGO: full product and engineering spec", prdVersion=L.BASE_VERSION, generatedAt="2026-12-10"), tickets=clean)
    jsonschema.validate(batch, schema)
    # graph: cycles + levels
    deps = {i: set(t["blockedByTempIds"]) for i, t in by.items()}
    level, state = {}, {}
    def visit(i, stack=()):
        if state.get(i) == 2: return level[i]
        if state.get(i) == 1: raise SystemExit("CYCLE: " + " -> ".join(stack + (i,)))
        state[i] = 1
        level[i] = 1 + max((visit(d, stack + (i,)) for d in deps[i]), default=0)
        state[i] = 2
        return level[i]
    for i in by: visit(i)
    anc = {}
    for i in sorted(by, key=lambda x: level[x]):
        a = set()
        for d in deps[i]: a |= {d} | anc[d]
        anc[i] = a
    # phase order (rule 24)
    for i, t in by.items():
        for d in deps[i]:
            if C.PHASE_ORDER[by[d]["_meta"]["phase"]] > C.PHASE_ORDER[t["_meta"]["phase"]]:
                errs.append(f"phase order: {i} ({t['_meta']['phase']}) depends on later-phase {d}")
        if t["_meta"]["phase"] == "svc" and i != "G0-GATE" and "G0-GATE" not in anc[i]: errs.append(f"{i}: svc ticket not behind gate:infra")
        if t["_meta"]["phase"] in ("ui", "verify") and "G-API" not in anc[i] and i != "G-API": errs.append(f"{i}: not behind gate:api")
    # consumed artifact produced by an ancestor
    prod = {}
    for i, t in by.items():
        for a in t["produces"]: prod.setdefault(a, i)
    for i, t in by.items():
        for d in t["dependencies"]:
            if prod.get(d["provides"]) not in anc[i]: errs.append(f"{i}: consumes {d['provides']} not produced by an ancestor")
    # lock conflicts between concurrent tickets (locks and deliverable paths)
    def overlap(a, b):
        a, b = a.rstrip("/") + "/", b.rstrip("/") + "/"
        return a.startswith(b) or b.startswith(a)
    APPEND_ONLY = ("docs/spec/", "cmd/hugo-cloud/wire.go", "cmd/hugod/wire.go")
    ids = list(by)
    paths = {i: [p for p in by[i]["produces"] if "/" in p and not p.startswith(("art:", "gate:"))] for i in ids}
    for a, b in itertools.combinations(ids, 2):
        if a in anc[b] or b in anc[a]: continue
        for la in by[a]["_meta"]["lock"]:
            if la.startswith(L.PACK + "/"): errs.append(f"{a}: lock inside pack {la}")
            for lb in by[b]["_meta"]["lock"]:
                if overlap(la, lb): errs.append(f"lock conflict {a} [{la}] vs {b} [{lb}]")
            for pb in paths[b]:
                if pb.startswith(la) and not pb.startswith(APPEND_ONLY): errs.append(f"path conflict: {b} writes {pb} inside lock of concurrent {a} [{la}]")
        for lb in by[b]["_meta"]["lock"]:
            for pa in paths[a]:
                if pa.startswith(lb) and not pa.startswith(APPEND_ONLY): errs.append(f"path conflict: {a} writes {pa} inside lock of concurrent {b} [{lb}]")
    # API coverage (rule 18): each operation delivered by exactly one ticket
    cover = collections.Counter(o for t in tickets for o in t["_meta"]["ops"])
    for o in API.ops():
        if cover[o["op"]] != 1: errs.append(f"operation {o['op']} delivered by {cover[o['op']]} tickets")
    # screens: each screen has its tickets
    scov = collections.Counter(s for t in tickets for s in t["_meta"]["screens"])
    for s in SCR.rows():
        need = len(s["clients"])
        if scov[f"{s['id']}-{s['slug']}"] != need: errs.append(f"screen {s['id']} covered by {scov[f'{s['id']}-{s['slug']}']} tickets, need {need}")
    # bars
    if len(tickets) < 150: errs.append(f"only {len(tickets)} tickets")
    for t in tickets:
        n_test = sum(1 for a in t["acceptanceCriteria"] if a["text"].startswith("Test:"))
        if n_test != 1: errs.append(f"{t['tempId']}: {n_test} test ACs")
        if (t["_meta"]["ops"] or t["_meta"]["screens"] or t["_meta"]["process"]) and not any(a["text"].startswith("Verify:") for a in t["acceptanceCriteria"]):
            errs.append(f"{t['tempId']}: runnable without Verify AC")
        if not t["outOfScope"]: errs.append(f"{t['tempId']}: empty outOfScope")
        if "acme" not in t["environment"]["testData"]: errs.append(f"{t['tempId']}: testData lacks default project")
    if errs:
        raise SystemExit("BUILD FAILED:\n  " + "\n  ".join(errs[:120]) + f"\n  ... {len(errs)} error(s)")
    unblocks = {i: sorted(j for j in by if i in deps[j]) for i in by}
    graph = dict(nodes=[dict(id=i, level=level[i], lane=by[i]["_meta"]["lane"], phase=by[i]["_meta"]["phase"], release=by[i]["_meta"]["release"],
                             hours=by[i]["estimate"]["personHours"], size=by[i]["estimate"]["size"], agentHours=by[i]["estimate"]["agentHours"],
                             summary=by[i]["summary"], locks=by[i]["_meta"]["lock"], screens=by[i]["_meta"]["screens"], unblocks=unblocks[i]) for i in by],
                 edges=[dict(src=d["tempId"], dst=i, provides=d["provides"], kind=d["kind"]) for i in by for d in by[i]["dependencies"]])
    if write:
        out = L.ROOT / "tickets"; (out / "batches").mkdir(parents=True, exist_ok=True)
        json.dump(batch, open(out / "HUGO_TICKETS.json", "w"), indent=1)
        lanes = collections.defaultdict(list)
        for t, c in zip(tickets, clean): lanes[t["_meta"]["lane"]].append(c)
        for ln, ts in lanes.items():
            json.dump(dict(batch, tickets=ts), open(out / "batches" / f"{ln}.json", "w"), indent=1)
        md = [f"# HUGO tickets ({len(tickets)})", "", "Generated by `tools/build.py`. Do not edit; change `tools/t_*.py` and rerun `tools/make_all.py`.", ""]
        for ln, ts in lanes.items():
            md += [f"## {ln} — {C.LANES[ln][0]} ({len(ts)})", ""]
            for t in ts:
                md += [f"### {t['tempId']} — {t['summary']}", "",
                       f"**{t['estimate']['personHours']} h ({t['estimate']['size']})** · level {level[t['tempId']]} · blocked by: {', '.join(t['blockedByTempIds'][:12]) or 'none'}{' …' if len(t['blockedByTempIds']) > 12 else ''} · locks: {', '.join('`'+s+'`' for s in t['technicalDetails']['services'])}", "",
                       f"**Why.** {t['why']}", "", t["what"], "", "**Acceptance criteria**", ""]
                md += [f"{n}. ({a['kind']}) {a['text']}" for n, a in enumerate(t["acceptanceCriteria"], 1)]
                md += ["", f"**Out of scope.** {' '.join(t['outOfScope'])}", "", f"**Notes for the implementer.** {t['technicalDetails']['implementerNotes']}", ""]
        open(out / "TICKETS.md", "w").write("\n".join(md))
        (L.ROOT / "plan").mkdir(exist_ok=True)
        json.dump(graph, open(L.ROOT / "plan" / "graph.json", "w"), indent=1)
        json.dump([dict(id=t["tempId"], **t["_meta"]) for t in tickets], open(L.ROOT / "plan" / "model.json", "w"), indent=1)
    return tickets, graph, level, anc

if __name__ == "__main__":
    t, g, lv, _ = main()
    hrs = sum(x["estimate"]["personHours"] for x in t)
    print(f"tickets={len(t)} edges={len(g['edges'])} levels={max(lv.values())} personHours={hrs} maxHours={max(x['estimate']['personHours'] for x in t)}")

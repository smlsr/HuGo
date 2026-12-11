"""JIRA_IMPORT.json (Jira JSON importer) + tickets/JIRA_IMPORT.csv + README. Namespaced externalIds: <ns>.<tempId>."""
import json, sys, csv, re, pathlib, argparse
sys.path.insert(0, str(pathlib.Path(__file__).parent))
import layout as L, common as C

def esc(s):
    s = re.sub(r"`([^`]*)`", lambda m: "{{" + m.group(1).replace("{", "(").replace("}", ")") + "}}", s)
    parts = re.split(r"(\{\{.*?\}\})", s)
    return "".join(p if p.startswith("{{") else re.sub(r"([*_\[\]|^~+#!{}])", r"\\\1", p) for p in parts)

def main(ns=None):
    ns = ns or L.NS
    tickets = json.load(open(L.ROOT / "tickets" / "HUGO_TICKETS.json"))["tickets"]
    sched = {t["id"]: t for t in json.load(open(L.ROOT / "plan" / "schedule.json"))["tickets"]}
    by = {t["tempId"]: t for t in tickets}
    issues, links, rows = [], [], []
    for t in tickets:
        i = t["tempId"]; s = sched[i]; ext = f"{ns}.{i}"; lane = s["lane"]
        d = ["{panel:title=Repo layout and start}", esc(f"Start a Cursor agent with: `Implement {i}`. The pack `HUGO/` is read-only; code lives at the repo root; the living spec is `docs/spec/`. Do not start until every blocker below is merged."), "{panel}",
             "h3. Plan", f"||Agent||Size||Person-hours||Planned start||Planned merge||Level||Critical||Release||", f"|{s['agent']}|{s['size']}|{t['estimate']['personHours']}|h+{s['start']:.0f}|h+{s['end']:.0f}|{s['level']}|{'yes' if s['critical'] else 'no'}|{s['release']}|",
             "h3. Blocked by", "||Ticket||Provides||Kind||"] + [f"|{esc(x['tempId'])}|{esc('`' + x['provides'] + '`')}|{x['kind']}|" for x in t["dependencies"][:40]] + (["|…|more in HUGO/plan/graph.json| |"] if len(t["dependencies"]) > 40 else []) + [
             "h3. Why", esc(t["why"]), "h3. What", esc(t["what"]), "h3. Acceptance criteria"] + [f"# ({a['kind']}) {esc(a['text'])}" for a in t["acceptanceCriteria"]] + [
             "h3. Out of scope"] + [f"* {esc(o)}" for o in t["outOfScope"]] + [
             "h3. Technical details", esc("Lock folders: " + ", ".join(f"`{x}`" for x in t["technicalDetails"]["services"])), esc("API contract: " + t["technicalDetails"]["apiContract"]), esc("Migration: " + t["technicalDetails"]["dataMigration"]),
             esc("Implementer notes: " + t["technicalDetails"]["implementerNotes"]), "h3. Test data", esc(t["environment"]["testData"]),
             "h3. References"] + [f"* [{esc(l['title'])}|{L.REPO_BROWSE}/{l['url']}] {esc('`' + l['url'] + '`')}" for l in t["links"]] + [
             "h3. Definition of done", "* Test command and {{make ci-local}} green; the Verify step ran on the seeded stack through the ingress with evidence in the PR",
             "* Spec-sync: {{docs/spec/**}}, technical and user docs updated in this PR, or trailer {{Spec-Impact: none}} with a reason (never for API changes)",
             "* Seed-sync: seed manifests and SEED.md updated when data or screens changed; {{make seed}} idempotent",
             "* OpenAPI updated first for any API change; {{make openapi-sync}} green", "* RESULT.json written; PR title {{[" + i + "] …}} with trailer {{Ticket: " + i + "}}"]
        desc = "\n".join(d)
        assert len(desc) < 32000, (i, len(desc))
        labels = [f"warp:{ext}", f"{L.SLUG}:{i}", f"import:{ns}", f"pack:{L.SLUG}", "owner:orchestrator", f"agent:orchestrator-{s['agent']}", f"size:{s['size']}", f"lane:{lane}", f"release:{s['release']}", f"phase:{s['phase']}"] + (["critical-path"] if s["critical"] else []) + ([f"gate:{i}"] if i.startswith("G") and "-" in i and i.split("-")[0] in ("G0", "G") else [])
        issues.append(dict(externalId=ext, issueType=t["issueType"], status="To Do", priority=t["priority"], summary=f"[{i}] {t['summary']}", description=desc, labels=labels, components=[C.LANES[lane][0]]))
        for b in t["blockedByTempIds"]:
            links.append(dict(name="Blocks", sourceId=f"{ns}.{b}", destinationId=ext))
        rows.append([ext, f"{ns}.EPIC-{lane}", "Task" if t["issueType"] == "Task" else "Story", f"[{i}] {t['summary']}", t["priority"], desc, labels, [f"{ns}.{b}" for b in t["blockedByTempIds"]]])
    out = dict(users=[], links=links, projects=[dict(name="HUGO", key=L.JIRA_KEY, type="software", description="HUGO build pack import " + ns,
               components=sorted({C.LANES[l][0] for l in C.LANES}), issues=issues)])
    # validation
    ids = [x["externalId"] for x in issues]
    assert len(ids) == len(set(ids)) == len(tickets) and all(x.startswith(ns + ".") for x in ids)
    assert all(any(l == f"warp:{x['externalId']}" for l in x["labels"]) for x in issues)
    idset = set(ids); assert all(l["sourceId"] in idset and l["destinationId"] in idset for l in links)
    assert all(" " not in l for x in issues for l in x["labels"])
    json.dump(out, open(L.ROOT / "JIRA_IMPORT.json", "w"), indent=1)
    maxl = max(len(r[6]) for r in rows); maxb = max(len(r[7]) for r in rows)
    with open(L.ROOT / "tickets" / "JIRA_IMPORT.csv", "w", newline="") as f:
        w = csv.writer(f); w.writerow(["Issue ID", "Parent", "Issue Type", "Summary", "Priority", "Description"] + ["Labels"] * maxl + ["Blocks"] * maxb)
        for lane in C.LANES: w.writerow([f"{ns}.EPIC-{lane}", "", "Epic", f"[{lane}] {C.LANES[lane][0]}", "High", f"Lane {lane}", f"warp:{ns}.EPIC-{lane}"] + [""] * (maxl - 1 + maxb))
        for r in rows: w.writerow(r[:6] + r[6] + [""] * (maxl - len(r[6])) + r[7] + [""] * (maxb - len(r[7])))
    open(L.ROOT / "tickets" / "JIRA_IMPORT_README.md", "w").write(f"""# Jira import

Two paths. Both use namespaced ids `{ns}.<TEMP_ID>` because Jira's importer remembers every externalId it has seen and silently skips repeats.

1. **JSON importer** (preferred): Jira settings → System → External system import → JSON → upload `HUGO/JIRA_IMPORT.json`. Creates project `{L.JIRA_KEY}` (or imports into it), {len(issues)} issues, {len(links)} `Blocks` links, one component per lane.
2. **CSV fallback**: `HUGO/tickets/JIRA_IMPORT.csv` (Issue ID, Parent = one epic per lane, repeated Labels and Blocks columns).

Field mapping: summary `[TEMP_ID] …`; description in wiki markup (layout panel, plan, blocked-by table, why, what, ACs, out of scope, technical details, references, definition of done); labels `warp:<externalId>`, `{L.SLUG}:<TEMP_ID>`, `import:{ns}`, `pack:{L.SLUG}`, `owner:`, `agent:`, `size:`, `lane:`, `release:`, `phase:`, `critical-path`.

Re-import of the same namespace is a no-op. To import a fresh set: `HUGO_IMPORT_NS=hugo-r2 python3 HUGO/tools/make_all.py`.

After import: no assignment needed for a single orchestrator; the `agent:` label is the planned agent slot, not a constraint.
""")
    print(f"jira: issues={len(issues)} links={len(links)} maxdesc={max(len(x['description']) for x in issues)}")

if __name__ == "__main__":
    ap = argparse.ArgumentParser(); ap.add_argument("--ns"); main(ap.parse_args().ns)

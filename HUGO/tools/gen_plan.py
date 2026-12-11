"""Schedule simulation (continuous merge, N agents) and the runbook, plan, dependencies and estimate documents."""
import json, sys, pathlib, collections, heapq
sys.path.insert(0, str(pathlib.Path(__file__).parent))
import layout as L

PLAN = L.ROOT / "plan"
GATES = {"G0-GATE": ("G0 Infra", "scripts/gates/g0.sh", "fix the red row named in gates/G0.json; its owner ticket is listed in docs/gates/G0.md; nothing in services starts until green"),
         "G-SEED": ("G-SEED", "scripts/gates/gseed.sh", "add the missing manifest named by seed_coverage.py; rerun"),
         "G-API": ("G-API", "scripts/gates/gapi.sh", "implement or fix the operationId named; screens do not start until green"),
         "G-VERIFY": ("G-VERIFY", "scripts/gates/gverify.sh", "open the case in verification/report.html; fix under a CR; rerun the area with make verify AREA=")}

def load():
    g = json.load(open(PLAN / "graph.json"))
    n = {x["id"]: x for x in g["nodes"]}
    deps = collections.defaultdict(list); why = {}
    for e in g["edges"]:
        deps[e["dst"]].append(e["src"]); why[(e["src"], e["dst"])] = e
    return g, n, deps, why

def cpm(n, deps):
    ef = {}
    def f(i):
        if i not in ef: ef[i] = n[i]["agentHours"] + max((f(d) for d in deps[i]), default=0)
        return ef[i]
    for i in n: f(i)
    total = max(ef.values())
    succ = collections.defaultdict(list)
    for i in n:
        for d in deps[i]: succ[d].append(i)
    lf = {}
    def b(i):
        if i not in lf: lf[i] = min((b(s) - n[s]["agentHours"] for s in succ[i]), default=total)
        return lf[i]
    for i in n: b(i)
    slack = {i: lf[i] - ef[i] for i in n}
    tail = {}
    def t(i):
        if i not in tail: tail[i] = n[i]["agentHours"] + max((t(s) for s in succ[i]), default=0)
        return tail[i]
    for i in n: t(i)
    return ef, slack, tail, succ, total

def simulate(n, deps, tail, succ, cap):
    done, running, t = set(), [], 0.0   # running heap of (end, id, agent)
    started = {}; free = list(range(1, cap + 1)); heapq.heapify(free)
    order = sorted(n, key=lambda i: -(tail[i] + len(succ[i])))
    steps = []; peak = 0
    while len(done) < len(n):
        ready = [i for i in order if i not in started and all(d in done for d in deps[i])]
        starts = []
        for i in ready:
            if not free: break
            a = heapq.heappop(free); started[i] = (t, t + n[i]["agentHours"], a)
            heapq.heappush(running, (t + n[i]["agentHours"], i, a)); starts.append(i)
        peak = max(peak, len(running))
        queued = [i for i in ready if i not in started]
        if starts or not steps: steps.append(dict(t=t, merges=[], starts=starts, queued=queued[:], running=len(running), free=len(free)))
        if not running: raise SystemExit("deadlock in schedule")
        end, i, a = heapq.heappop(running); merges = [i]; heapq.heappush(free, a)
        while running and running[0][0] == end:
            _, j, b = heapq.heappop(running); merges.append(j); heapq.heappush(free, b)
        t = end; done |= set(merges)
        steps.append(dict(t=t, merges=merges, starts=[], queued=[], running=len(running), free=len(free)))
    # merge consecutive (merge-only step followed by start step at same t)
    out = []
    for s in steps:
        if out and out[-1]["t"] == s["t"]:
            out[-1]["merges"] += s["merges"]; out[-1]["starts"] += s["starts"]; out[-1]["queued"] = s["queued"] or out[-1]["queued"]; out[-1]["running"] = s["running"]; out[-1]["free"] = s["free"]
        else: out.append(s)
    return started, out, t, peak

def clock(h, mode="24h"):
    if mode == "24h": return f"D{int(h // 24) + 1} {int(h % 24):02d}:{int(round((h % 1) * 60)):02d}"
    d, r = divmod(h, 9); return f"D{int(d) + 1} {8 + int(r):02d}:{int(round((r % 1) * 60)):02d}"

def main():
    g, n, deps, why = load()
    ef, slack, tail, succ, crit_len = cpm(n, deps)
    cap = L.AGENTS_PER_PERSON * len(L.PEOPLE)
    started, steps, makespan, peak = simulate(n, deps, tail, succ, cap)
    total_agent = sum(x["agentHours"] for x in n.values()); total_person = sum(x["hours"] for x in n.values())
    critical = {i for i in n if slack[i] == 0}
    grid = {}
    for c in (6, 12, 18, 24, 36):
        _, _, ms, pk = simulate(n, deps, tail, succ, c); grid[c] = (ms, pk)
    sched = dict(cap=cap, mode=L.MERGE_MODE, makespanHours=makespan, criticalPathHours=crit_len, totalAgentHours=total_agent, totalPersonHours=total_person, peakAgents=peak,
                 tickets=[dict(id=i, start=started[i][0], end=started[i][1], agent=started[i][2], lane=n[i]["lane"], phase=n[i]["phase"], release=n[i]["release"], size=n[i]["size"],
                               critical=i in critical, slack=slack[i], level=n[i]["level"], summary=n[i]["summary"], blockedBy=deps[i], unblocks=succ[i], locks=n[i]["locks"], screens=n[i]["screens"]) for i in sorted(n, key=lambda x: started[x])],
                 steps=steps, grid={str(k): dict(makespanHours=v[0], peak=v[1]) for k, v in grid.items()})
    json.dump(sched, open(PLAN / "schedule.json", "w"), indent=1)
    S = {t["id"]: t for t in sched["tickets"]}
    # ---- ESTIMATE.md
    hist = collections.Counter(x["size"] for x in n.values())
    est = ["# ESTIMATE", "", f"- Tickets: **{len(n)}** · person-hours: **{total_person}** · agent-hours (run + review fixes): **{total_agent}**",
           f"- Size histogram: S {hist['S']} · M {hist['M']} · L {hist['L']} · XL {hist['XL']} (cap 16 h; largest ticket {max(x['hours'] for x in n.values())} h)",
           f"- Critical path: **{crit_len} agent-hours**; lower bound at {cap} agents: {total_agent / cap:.0f} h; simulated makespan at {cap} agents: **{makespan:.0f} h**; peak concurrent agents {peak}", "",
           "## Finish grid (continuous merge)", "", "| Concurrent agents | Makespan (agent clock hours) | Calendar, agents running 24 h | Calendar, 9-hour supervised days | Peak agents used |", "| --- | --- | --- | --- | --- |"]
    for c, (ms, pk) in grid.items():
        est.append(f"| {c} | {ms:.0f} | {ms / 24:.1f} days | {ms / 9:.1f} days | {pk} |")
    est += ["", "Durations are the pack defaults per size (S/M/L/XL = 4/7/11/16 agent-hours including review fixes), not measurements. The build is chain-bound below the critical path: adding agents beyond the point where makespan equals the critical path does not help; cutting edges does.", "",
            "## Critical path", "", " → ".join(i for i in sorted(critical, key=lambda x: started[x][0])), ""]
    open(PLAN / "ESTIMATE.md", "w").write("\n".join(est))
    # ---- DEPENDENCIES.md
    dm = ["# DEPENDENCIES", "", "Per ticket: blocked by (with the artifact each blocker provides), unblocks, level, slack and critical-path flag. Source: `plan/graph.json`.", "",
          "| Ticket | Level | Slack h | Critical | Blocked by (provides) | Unblocks |", "| --- | --- | --- | --- | --- | --- |"]
    for i in sorted(n, key=lambda x: (n[x]["level"], x)):
        bb = "; ".join(f"{d} (`{why[(d, i)]['provides']}`, {why[(d, i)]['kind']})" for d in deps[i][:14]) + (f"; … {len(deps[i]) - 14} more (see graph.json)" if len(deps[i]) > 14 else "")
        dm.append(f"| {i} | {n[i]['level']} | {slack[i]:.0f} | {'yes' if i in critical else ''} | {bb or 'none'} | {', '.join(succ[i][:10])}{' …' if len(succ[i]) > 10 else ''} |")
    open(PLAN / "DEPENDENCIES.md", "w").write("\n".join(dm) + "\n")
    # ---- CURSOR_PLAN.md
    lv = collections.defaultdict(list)
    for i in n: lv[n[i]["level"]].append(i)
    cp = ["# CURSOR PLAN — dependency levels", "", "Agent rules: one ticket = one agent = one branch = one PR. Start with `Implement <ID>`. Never start a ticket whose blockers are not merged to main (`python3 HUGO/tools/next.py --merged … --running …`). Everything inside a level can run in parallel. Merge continuously through the merge queue.", "",
          "Day 0: create the repo, unzip `HUGO.zip` at the root, run `bash HUGO/bootstrap.sh`, commit, import `HUGO/JIRA_IMPORT.json`, open the Cursor project and confirm a cloud agent's context shows the rules, then tell the orchestrator: *read `HUGO/plan/ORCHESTRATE.md` and run it*.", ""]
    for l in sorted(lv):
        cp += [f"## Level {l} ({len(lv[l])} tickets in parallel)", ""]
        cp += [f"- **{i}** ({n[i]['size']}) {n[i]['summary']} — blockers: {', '.join(deps[i][:8]) or 'none'}{' …' if len(deps[i]) > 8 else ''}" for i in sorted(lv[l])] + [""]
    open(PLAN / "CURSOR_PLAN.md", "w").write("\n".join(cp))
    # ---- BUILD_PLAN.md (runbook)
    rb = ["# BUILD PLAN — the runbook", "",
          "## The numbers", "", f"- {len(n)} tickets · {total_person} person-hours · {total_agent} agent-hours",
          f"- {cap} concurrent agents, continuous merge: **{makespan:.0f} agent-clock hours** ({makespan / 24:.1f} days if agents run around the clock, {makespan / 9:.1f} supervised 9-hour days)",
          f"- Critical path {crit_len} h · peak agents {peak} · {len(steps)} steps", "",
          "## How to run it", "",
          "1. **Trigger = a merge.** There are no merge windows. When any PR merges, run `python3 HUGO/tools/next.py --merged <ids> --running <ids>` (or read the Tracker in `plan/BUILD_MAP.html`) and start every ticket it lists, up to the agent cap.",
          "2. **One ticket = one agent = one branch = one PR.** Start prompt: `Implement <TEMP_ID>`. The agent finds the ticket in `HUGO/tickets/HUGO_TICKETS.json`, checks its blockers are merged, and stops without code if one is not.",
          "3. **Before a PR opens:** `make ci-local` green, the ticket's Verify step run on `make up && make seed`, spec/docs/seed updated (or the Spec-Impact trailer), RESULT.json written.",
          "4. **Merging:** the cloud fast path (`fast-required`) is the only required check; green PRs go through the merge queue. Append-only shared files conflict by addition: keep both sides.",
          "5. **Deploys are separate.** Nothing here deploys. Deploy when you want: `make deploy ENV=dev REL=<build|hash|version|latest>`.",
          "6. **Releases are groups of tickets.** `make release-status` shows R0…R5; `make release-cut R=<n>` when a group is complete.",
          "7. **A gate ticket is a ticket.** Its agent runs the gate script and attaches the evidence file. If red, follow the if-red action; do not start tickets behind it.", "",
          "## Gates", "", "| Gate | Ticket | Check | If red |", "| --- | --- | --- | --- |"]
    for gid, (nm, chk, red) in GATES.items():
        rb.append(f"| {nm} | {gid} (step at {clock(S[gid]['start'])}) | `{chk}` | {red} |")
    rb += ["", "## Day 0", "", "1. Create the repo; set `HUGO_REPO`/`HUGO_MODULE` in `HUGO/tools/layout.py` if they differ and rerun `python3 HUGO/tools/make_all.py`.",
           "2. `bash HUGO/bootstrap.sh` (installs Cursor rules, AGENTS.md, CLAUDE.md, seeds `docs/spec/`, `api/openapi/`, `db/migrations/`, `config/casbin/`, `tests/plan/`, `install/`, `examples/`, `VERSION`). Commit.",
           "3. Copy `ssokit` unchanged into `HUGO/reference/ssokit/` (it was not attached to the pack) and run `go test ./...` there.",
           "4. Import `HUGO/JIRA_IMPORT.json` (namespace `" + L.NS + "`).", "5. GCP: run `install/gcp/bootstrap.sh --project <id> --region <region> --repo <owner/name>` once.",
           "6. Tell the Cursor project: *Read `HUGO/plan/ORCHESTRATE.md` and run the build.*", "",
           "## Every step", "", "Times are agent-clock hours from the start (D1 00:00), 24-hour clock. `green ≈` is the planned merge time.", ""]
    for k, s in enumerate(steps, 1):
        gate = [GATES[m][0] for m in s["merges"] if m in GATES]
        rb.append(f"### Step {k} — {clock(s['t'])}")
        if s["merges"]: rb.append(f"- Merge: {', '.join(s['merges'])}" + (f" → **gate {', '.join(gate)} passes; run its check**" if gate else ""))
        for i in s["starts"]:
            t = S[i]
            rb.append(f"- Start **{i}** on agent {t['agent']} ({t['size']}, green ≈ {clock(t['end'])}{', critical' if t['critical'] else ''}) — unblocked by {', '.join(d for d in deps[i] if d in s['merges']) or 'start'}; locks `{'`, `'.join(t['locks'])}`" + (f"; screens {', '.join(t['screens'])}" if t["screens"] else ""))
        if s["queued"]: rb.append(f"- Queued (ready, no free agent): {', '.join(s['queued'][:12])}{' …' if len(s['queued']) > 12 else ''}")
        rb.append(f"- Running after this step: {s['running']} · free agents: {s['free']}"); rb.append("")
    rb += ["## Agent sequences", ""]
    for a in range(1, cap + 1):
        seq = [t for t in sched["tickets"] if t["agent"] == a]
        rb.append(f"- Agent {a}: " + " → ".join(f"{t['id']} ({clock(t['start'])})" for t in seq))
    rb += ["", "## Trigger table", "", "| Ticket | Agent | Size | Start | Merge | Start when merged | Unlocks | Release |", "| --- | --- | --- | --- | --- | --- | --- | --- |"]
    for t in sched["tickets"]:
        rb.append(f"| {t['id']} | {t['agent']} | {t['size']} | {clock(t['start'])} | {clock(t['end'])} | {', '.join(t['blockedBy'][:6]) or '—'}{' …' if len(t['blockedBy']) > 6 else ''} | {', '.join(t['unblocks'][:5])}{' …' if len(t['unblocks']) > 5 else ''} | {t['release']} |")
    open(PLAN / "BUILD_PLAN.md", "w").write("\n".join(rb) + "\n")
    print(f"schedule: cap={cap} makespan={makespan:.0f}h critical={crit_len}h peak={peak} steps={len(steps)} grid=" + ", ".join(f"{c}:{v[0]:.0f}h" for c, v in grid.items()))
    return sched

if __name__ == "__main__":
    main()

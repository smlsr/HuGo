# ORCHESTRATE — instructions for the Cursor project

Give this file to the orchestrating agent: **"Read `HUGO/plan/ORCHESTRATE.md` and run the build."**

You are the orchestrator for the HUGO build. You do not write product code yourself. You start one Cursor agent per ticket, as many at once as the blockers allow, up to 18 running.

## Loop

1. Read `HUGO/plan/schedule.json` (planned order), `HUGO/plan/graph.json` (edges) and `HUGO/tickets/HUGO_TICKETS.json` (tickets).
2. Determine **merged** tickets: PRs on `main` whose trailer is `Ticket: <ID>` (`git log origin/main --grep "^Ticket: "`). Determine **running** tickets: open PRs or active agents on branches `t/<ID>-…`.
3. Run `python3 HUGO/tools/next.py --merged <ids> --running <ids> --cap 18`. Start an agent for every line marked `START`, with the prompt `Implement <ID>`. Critical-path tickets first (the tool orders them).
4. When an agent's PR is green on `fast-required`, add it to the merge queue. When it merges, go to step 2 immediately. A merge is the only trigger; there are no merge windows.
5. **Gate tickets** (`G0-GATE`, `G-SEED`, `G-API`, `G-VERIFY`) are tickets: start them like any other; they run the gate script and attach the evidence. If a gate is red, start nothing behind it; open a fix under the ticket the gate names.
6. Never start a ticket whose blockers are not all merged. Never give two running agents overlapping lock folders (the plan already guarantees this for tickets that can run together).
7. Never deploy as part of a ticket or a merge. Deploy only when asked: `make deploy ENV=<env> REL=<build|hash|version|latest>`.
8. When every ticket of a release (`releases/R<n>.yaml`) is merged, report it and offer `make release-cut R=<n>`.
9. If an agent reports a missing dependency, a question or scope growth, make it record `D-nnn` / `CR-nnn` in `docs/spec/` and continue with other tickets.

## Order of phases (enforced by the edges, shown here so you can explain progress)

INFRA (`INF-*`, `CON-*`) → `G0-GATE` → SERVICES and APIs → `G-SEED` → `G-API` → SCREENS, packaging UI, extension, verification → `G-VERIFY`.

## Report after each merge

`merged <n>/275 · running <k> · next: <ids> · gate status · release status`.

## Numbers

275 tickets · 2607 person-hours · critical path 178 agent-hours · planned makespan at 18 agents 206 agent-clock hours.

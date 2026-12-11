#!/usr/bin/env python3
"""What can start now. Usage: next.py --merged ID,ID --running ID,ID [--cap 18]
Rule (same as the build map and runbook): a ticket can start only when every blocker is merged to main."""
import argparse, json, pathlib
p = argparse.ArgumentParser(); p.add_argument("--merged", default=""); p.add_argument("--running", default=""); p.add_argument("--cap", type=int, default=18)
a = p.parse_args()
s = json.load(open(pathlib.Path(__file__).resolve().parent.parent / "plan" / "schedule.json"))
merged = {x for x in a.merged.replace(" ", ",").split(",") if x}; running = {x for x in a.running.replace(" ", ",").split(",") if x}
T = {t["id"]: t for t in s["tickets"]}
bad = (merged | running) - set(T)
if bad: raise SystemExit(f"unknown ticket ids: {sorted(bad)}")
ready = [t for t in s["tickets"] if t["id"] not in merged | running and all(b in merged for b in t["blockedBy"])]
ready.sort(key=lambda t: (not t["critical"], t["slack"], -len(t["unblocks"])))
free = max(0, a.cap - len(running))
print(f"merged {len(merged)}/{len(T)} · running {len(running)} · free agents {free} · ready {len(ready)}")
for i, t in enumerate(ready):
    tag = "START " if i < free else "queue "
    print(f"{tag}{t['id']:<22} {t['size']:<2} {'CRIT ' if t['critical'] else '     '}slack {t['slack']:>4.0f}h  unblocks {len(t['unblocks']):>3}  locks {', '.join(t['locks'])}")
waiting = [t for t in s["tickets"] if t["id"] not in merged | running and t not in ready]
if waiting[:5]: print("next up (waiting on): " + "; ".join(f"{t['id']} <- {', '.join(b for b in t['blockedBy'] if b not in merged)[:60]}" for t in waiting[:5]))

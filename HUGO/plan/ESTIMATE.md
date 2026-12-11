# ESTIMATE

- Tickets: **275** · person-hours: **2607** · agent-hours (run + review fixes): **2636**
- Size histogram: S 4 · M 119 · L 129 · XL 23 (cap 16 h; largest ticket 16 h)
- Critical path: **178 agent-hours**; lower bound at 18 agents: 146 h; simulated makespan at 18 agents: **206 h**; peak concurrent agents 18

## Finish grid (continuous merge)

| Concurrent agents | Makespan (agent clock hours) | Calendar, agents running 24 h | Calendar, 9-hour supervised days | Peak agents used |
| --- | --- | --- | --- | --- |
| 6 | 466 | 19.4 days | 51.8 days | 6 |
| 12 | 266 | 11.1 days | 29.6 days | 12 |
| 18 | 206 | 8.6 days | 22.9 days | 18 |
| 24 | 196 | 8.2 days | 21.8 days | 24 |
| 36 | 185 | 7.7 days | 20.6 days | 36 |

Durations are the pack defaults per size (S/M/L/XL = 4/7/11/16 agent-hours including review fixes), not measurements. The build is chain-bound below the critical path: adding agents beyond the point where makespan equals the critical path does not help; cutting edges does.

## Critical path

INF-REPO → INF-VERSION → INF-BUILDINFO-GO → INF-MAKE-BUILD → INF-IMAGES → INF-HELM → INF-DEPLOY → G0-GATE → RUN-CONTEXT → RUN-LOOP → RUN-PARK → POL-CARDS → SKL-STORE → PLG-INSTALL → PLG-REGISTRY-API → G-API → MOB-NATIVE → VER-E2E-CORE → FL-LIVE-COMPUTER → FL-BOT-PANEL → WEB-CHAT → WEB-LIVE-COMPUTER → FL-ROUTINES → FL-MCP-SERVERS → WEB-MCP-SERVERS → FL-CHAT → EXT-TAB → WEB-ROUTINES → G-VERIFY

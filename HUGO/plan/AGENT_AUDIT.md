# AGENT AUDIT

Agent walk: ten random tickets checked for whether an agent could build them from the ticket and its links alone. Mechanical checks are in PACK-VALIDATION.md.

| Ticket | Has exact files | Links resolve | Blockers explained | Test + Verify | Verdict |
| --- | --- | --- | --- | --- | --- |
| INFER-PROXY | yes | checked by make_all | 3 edges with `provides` | test yes / verify yes | buildable |
| ENG-HUGOINF | yes | checked by make_all | 2 edges with `provides` | test yes / verify n/a (not runnable) | buildable |
| FL-ROSTER | yes | checked by make_all | 2 edges with `provides` | test yes / verify yes | buildable |
| INF-TF-EDGE | yes | checked by make_all | 1 edges with `provides` | test yes / verify n/a (not runnable) | buildable |
| CON-PORTS-MISC | yes | checked by make_all | 1 edges with `provides` | test yes / verify n/a (not runnable) | buildable |
| G-VERIFY | yes | checked by make_all | 71 edges with `provides` | test yes / verify yes | buildable |
| INF-HUGOD-SKELETON | yes | checked by make_all | 4 edges with `provides` | test yes / verify yes | buildable |
| SEED-CORE | yes | checked by make_all | 5 edges with `provides` | test yes / verify n/a (not runnable) | buildable |
| INF-RELEASE | yes | checked by make_all | 1 edges with `provides` | test yes / verify n/a (not runnable) | buildable |
| MOB-NATIVE | yes | checked by make_all | 2 edges with `provides` | test yes / verify yes | buildable |

Known limits of this walk: ticket text is assembled from structured fields by `tools/common.py`; screen and API-resource tickets are generated from the screens and API models, so their depth equals the depth of those models. The spec pages DOMAIN-FLOWS.md and DESIGN.md carry the behaviour the tickets reference. `ssokit` method names are unverified (GAP G-001).

# SEED — the demo that makes every feature usable on first login

`make seed` (idempotent; `-- --reset` wipes and reloads). Default on in `local` and `dev` (into the real dev database), opt-in elsewhere with `SEED_DEMO=1`, never in prod unless asked. One manifest per entity under `seed/manifests/`, loaded in the order of `000-index.yaml`. Never hand-insert.

## Tenancy and personas

| Account | Plan | Personas (sign in through the fake IdP) |
| --- | --- | --- |
| `acme` Acme Robotics | pro | `owner@acme.test`, `admin@acme.test`, `member@acme.test`, `viewer@acme.test`, `approver@acme.test` |
| `globex` Globex | free | `owner@globex.test`, `admin@globex.test`, `member@globex.test`, `viewer@globex.test`, `approver@globex.test` |
| platform | — | `operator@hugo.test` |

**Default project for every Verify AC:** org `acme`, bot `atlas`, persona `owner@acme.test`, base URL `https://hugo.localtest.me`. Cross-tenant checks use `owner@globex.test`.

## Manifests

| File | Creates | Owner ticket |
| --- | --- | --- |
| `010-plans` | plans free, pro, team with entitlements | SEED-CORE |
| `020-accounts`, `030-users`, `040-grants`, `050-oidc` | accounts, eleven personas, grants and group mappings, fake OIDC provider | SEED-CORE |
| `110-bots` | atlas, scout, ledger, relay (acme); one bot (globex) | SEED-BOTS |
| `120-conversations` | three conversations with tool activity; channel `ops` | SEED-BOTS |
| `130-skills`, `140-routines`, `150-mcp`, `160-memory` | three skills; routines morning-brief and build-watch with history; MCP `fixture` and `fixture-oauth`; memory files and journal | SEED-BOTS |
| `210-devices`, `220-computers` | one host and one companion device; companions `Atlas box` and `Research box` (one below the plan limit) | SEED-OPS |
| `230-approvals`, `240-audit` | two open cards (send, pay), five answered; fifty audit rows with a valid chain | SEED-OPS |
| `250-billing`, `260-registry` | price list, funded acme balance, zero globex balance, thirty days of usage; publisher `acme`, plugin `acme/acme-crm` (one revoked version) | SEED-OPS |

Edge cases cited by ACs: zero balance (globex) for 402; plan limit for `companion_limit`; multi-account token for the chooser; revoked plugin version; an open pay card.

Seed-sync: a PR that adds or alters an entity, table, field, enum, role, screen, report or flow updates the manifests and this page in the same PR. Coverage is checked by `scripts/gates/seed_coverage.py` (G-SEED).

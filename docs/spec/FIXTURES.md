# FIXTURES

No test calls a live vendor. Doubles live in `hugo-fakes`; data under `fixtures/data/`.

| Area | Path | Contents |
| --- | --- | --- |
| LLM scripts | `fixtures/data/llm/*.yaml` | `default` (chat), `one-tool-call`, `three-step-browser`, `approval-send`, `injection-follow` keyed by last user message hash; usage 12 in / 7 out |
| IdP | `fixtures/data/idp/users.yaml`, `tokens/` | one subject per persona with groups; recorded id_tokens: good, expired, wrong issuer, wrong audience, bad signature, unverified e-mail, unknown user, multi-account, no groups |
| MCP | `/fake/mcp` + `fixtures/data/mcp/pastes/` | tools `echo`, `create_note`, `send_note`, `big_result`; 20 paste samples |
| Engines | `fixtures/data/engines/<driver>/` | recorded HTTP exchanges per driver |
| Sites | `/fake/sites/{crm,shop,login}` | CRM with 25 leads and Export; shop with a pay button; login with password + OTP |
| Providers | `/fake/providers/{fly,e2b}` | API doubles starting local containers |
| Sink | `/fake/sink/{name}` | records webhooks, mail, push for assertions |
| Plugins | `examples/plugins/acme-crm/` + ten invalid bundles | canonical example and negatives |
| Skills | `examples/skills/linkedin-post/` | canonical SKILL.md, manifest.json, replay.yaml |

Test tokens: `hugo dev token --user <email>` (local, ci, dev). Seed personas and data: SEED.md. Acceptance HIT/MISS bodies for Q1–Q10: `tests/plan/cases/acceptance/*.yaml`.

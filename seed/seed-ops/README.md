# SEED-OPS — Companions, Devices, Approvals, Audit, Billing Ledger, and Registry

Ticket: `SEED-OPS`
Index registration: `seed/manifests/000-index.yaml` (appended after `SEED-BOTS`)
Verification suite: `go test -race -count=1 ./internal/seed/... -run SEEDOPS`

`SEED-OPS` populates the operational control-plane data for the default verification tenant (`acme`, bot `atlas`, persona `owner@acme.test`) and the zero-balance cross-tenant account (`globex`, persona `owner@globex.test`) so devices, companion computers, the approvals inbox, the hash-chained audit trail, 30-day billing and usage reporting, and the signed plugin registry are immediately usable after `make seed` and stay 100% idempotent on repeat runs and `--reset`.

## Manifests

| Manifest | Depends on | Tables & natural keys | What it creates | Cited ACs |
| --- | --- | --- | --- | --- |
| `seed/manifests/210-devices.yaml` | `020-accounts` | `devices` `[account_id, name]` | Two active devices for `acme`: host desktop `acme-host-01` (`01J0SEED000000000000DEV001`, `kind: desktop`) and companion `acme-companion-01` (`01J0SEED000000000000DEV002`, `kind: companion`), each with a valid 32-byte Ed25519 public key (`base64:` encoded, zero private keys). | `SEED-OPS` AC-1, AC-2, AC-3, AC-4, `API-DEVICES`, `SYNC-TRANSPORT` |
| `seed/manifests/220-computers.yaml` | `020-accounts`, `210-devices` | `computers` `[account_id, name]` | Two companion computers for `acme` (`pro` plan limit `max_companions: 3`, seeded at limit minus one = `2`): `Atlas box` (`01J0SEED000000000000CMP001`, `provider: docker`, `role: primary`, `size: standard`, linked to `acme-companion-01`) and `Research box` (`01J0SEED000000000000CMP002`, `provider: fly`, `provider_ref: hugo-fake-acme/mach-research-01`, `role: companion`, `size: small`, `region: iad`). | `SEED-OPS` AC-1, AC-2, AC-3, AC-4, `API-ENTITLEMENTS` (`companion_limit`), `API-COMPUTER-CTRL`, `BOX-PROV-DOCKER`, `BOX-PROV-FLY` |
| `seed/manifests/230-approvals.yaml` | `020-accounts`, `030-users`, `110-bots`, `120-conversations`, `210-devices` | `approvals` `[account_id, run_id, tool_call_id]` | Seven approval cards for `acme`: two `open` cards (`send` email to `exec-team@acme.test`, `pay` `$149.00 USD` CRM export add-on, targeting `acme-host-01` via `detail.device_id` and without `expires_at` so they stay open and answerable offline via `202 Accepted`) and five `answered` cards (`change` `allow_once`, `publish` `allow_once`, `share` `allow_conversation`, `delete` `deny`, `exec` `allow_always`) answered by `owner@acme.test` and `approver@acme.test`. | `SEED-OPS` AC-1, AC-2, AC-3, AC-4, `POL-CARDS`, `API-APPROVALS`, `WEB-APPROVALS` |
| `seed/manifests/240-audit.yaml` | `020-accounts`, `030-users`, `110-bots`, `120-conversations` | `audit_events` `[account_id, id]` | Fifty tamper-evident `audit_events` rows (`01J0SEED000000000000ADT001`..`050`) for `acme` covering all ten canonical `policy/kinds` (`read`, `change`, `send`, `publish`, `delete`, `share`, `pay`, `credential_change`, `account_setting`, `exec`) with a verified SHA-256 hash chain rooted at `approvals.GenesisHash`. | `SEED-OPS` AC-1, AC-2, AC-3, AC-4, `POL-AUDIT`, `DB-APPROVALS`, `API-AUDIT`, `WEB-AUDIT` |
| `seed/manifests/250-billing.yaml` | `020-accounts`, `030-users`, `110-bots`, `120-conversations`, `220-computers` | `price_list` `[model]`; `credit_balances` `[account_id]`; `usage_budgets` `[account_id, bot_id]`; `usage_ledger` `[account_id, idempotency_key]` | 21 versioned `price_list` SKUs across all nine `UsageKind` values (`llm`, `router`, `embedding`, `multimodal`, `computer`, `browser`, `routine`, `mcp`, `storage`) including `gemini-3-flash-preview` and `gemini-3.1-pro-preview` (`CR-024`) with CR-010 and CR-012 metadata (non-overlapping with `255-xai-models.yaml`'s `xai/grok-*` keys); funded `$50.00` balance for `acme` and `$0.00` balance for `globex` (`402 insufficient_credit`); `$500.00` monthly budget (`80%` alert, hard-stop off) for `acme`; and 36 `usage_ledger` rows spanning 30 consecutive days (`2025-12-10`..`2026-01-08`) across `hugo_cloud` (billed), `byok` (`$0` billed + estimated provider cost), and `local` (`$0` billed + `$0` estimate), each costed with `meter.CalculateCost`. | `SEED-OPS` AC-1, AC-2, AC-3, AC-4, `CAP-BIL-METER`, `INFER-CREDITS`, `WEB-BILLING`, `CR-012`, `CR-024` |
| `seed/manifests/260-registry.yaml` | `020-accounts` | `publishers` `[namespace]`; `publisher_keys` `[id]`; `registry_plugins` `[name]`; `registry_versions` `[name, version]` | Publisher `acme` (`01J0SEED000000000000PVB001`, verified domain `acme.test`), active Ed25519 publisher key (`01J0SEED000000000000PKY001`), public plugin `acme/acme-crm`, and two signed versions: `1.3.0` (`revoked_at` set) and `1.4.0` (active, canonical digest matching `examples/plugins/acme-crm/` and verified against `publisher_keys` via `install.VerifyWithPublisherKeys`). | `SEED-OPS` AC-1, AC-2, AC-3, AC-4, `PLG-INSTALL`, `REG-API`, `API-PLUGINS`, `WEB-PLUGINS` |

## Record counts

- `210-devices.yaml`: `2` rows (`2` devices)
- `220-computers.yaml`: `2` rows (`2` computers)
- `230-approvals.yaml`: `7` rows (`2` open + `5` answered approvals)
- `240-audit.yaml`: `50` rows (`50` hash-chained audit events)
- `250-billing.yaml`: `60` rows (`21` price_list + `2` credit_balances + `1` usage_budgets + `36` usage_ledger)
- `260-registry.yaml`: `5` rows (`1` publisher + `1` publisher_key + `1` registry_plugin + `2` registry_versions)
- **Total `SEED-OPS` records**: `126`

## Running and verifying

```bash
# Run SEED-OPS unit, hash-chain, billing-meter, signature, idempotency, and reset tests
go test -race -count=1 ./internal/seed/... -run SEEDOPS

# Apply all seed manifests idempotently against the local stack
make seed
make seed          # second run reports 0 rows changed

# Wipe and reload cleanly
make seed -- --reset
```

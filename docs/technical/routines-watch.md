# Routine Watch Triggers (`internal/routines/watch`, `RTN-WATCH`)

Implements HUGO's watch trigger evaluator (`TriggerKind = "watch"`) for routines (`docs/spec/DESIGN.md` §14, `docs/spec/DOMAIN-FLOWS.md` F8).

## Capabilities

- **Four watch sources (`SourceKind`):**
  - `url`: HTTP `GET`/`HEAD` body hashing with redirect validation, bounded body reads (`1 MiB` default), `ports.SecretRef` resolution for sensitive headers via `ports.Secrets`, and query/userinfo redaction.
  - `command`: `ports.Box.Exec` stdout/stderr/exit-code hashing with workspace-confined `cwd` (`ports.BoxHomeDir`) and optional `ports.SecretRef` env resolution.
  - `files`: `ports.Box.Files().List` deterministic sorted folder listing hashing with `ports.BoxHomeDir` path confinement (`ports.ErrPathEscape`), recursive traversal, and `path.Match` glob filtering.
  - `mcp`: MCP tool invocation via `MCPCaller` (`NewRegistryMCPCaller(*registry.Manager)` enforcing per-bot server grants and per-tool `block` policies, plus `NewStaticMCPCaller`), canonicalizing text/resource/JSON `StructuredContent` outputs.
- **Interval validation (`5m` to `24h`):** `Spec.Validate`, `ValidateTrigger`, and `ValidateRoutine` enforce `MinInterval` (`5m`, `ErrIntervalTooShort`) and `MaxInterval` (`24h` / `1d`, `ErrIntervalTooLong`) across `interval` and `interval_seconds`.
- **Date/time template expansion:** `ExpandTemplate` and `ExpandArgs` evaluate `{{today}}`, `{{today+2d}}`, `{{today-7d}}`, `{{yesterday}}`, `{{tomorrow}}`, `{{now}}`, and `{{now+3h}}` (with optional `|date`, `|rfc3339`, `|unix` formats) in the trigger's IANA time zone (default `UTC`).
- **Change detection, untrusted diffs, and deduplicated fires:**
  - Unchanged ticks update `LastCheckedAt` and invoke zero dispatches / zero model calls.
  - On content hash change, computes a bounded UTF-8-safe diff, scrubs secrets/tokens/DSNs/headers, wraps the diff with `contextasm.WrapUntrusted("watch:<source>", diff)` and a `ports.ContentBlock{Untrusted: true}`, and claims a deterministic fire through `internal/routines/fire.Fire` with the new SHA-256 hex digest as `event_id`.
- **Observability & safety:** Emits `rtn.rtn_watch` structured logs (`account_id`, `bot_id`, `run_id`, `outcome`), `routines.watch.check` OTel spans, and `hugo.routine.fires` (`result`, `trigger_kind="watch"`) with zero entity IDs in metric attributes.

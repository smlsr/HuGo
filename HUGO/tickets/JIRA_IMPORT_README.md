# Jira import

Two paths. Both use namespaced ids `hugo-r1.<TEMP_ID>` because Jira's importer remembers every externalId it has seen and silently skips repeats.

1. **JSON importer** (preferred): Jira settings → System → External system import → JSON → upload `HUGO/JIRA_IMPORT.json`. Creates project `HUGO` (or imports into it), 275 issues, 980 `Blocks` links, one component per lane.
2. **CSV fallback**: `HUGO/tickets/JIRA_IMPORT.csv` (Issue ID, Parent = one epic per lane, repeated Labels and Blocks columns).

Field mapping: summary `[TEMP_ID] …`; description in wiki markup (layout panel, plan, blocked-by table, why, what, ACs, out of scope, technical details, references, definition of done); labels `warp:<externalId>`, `hugo:<TEMP_ID>`, `import:hugo-r1`, `pack:hugo`, `owner:`, `agent:`, `size:`, `lane:`, `release:`, `phase:`, `critical-path`.

Re-import of the same namespace is a no-op. To import a fresh set: `HUGO_IMPORT_NS=hugo-r2 python3 HUGO/tools/make_all.py`.

After import: no assignment needed for a single orchestrator; the `agent:` label is the planned agent slot, not a constraint.

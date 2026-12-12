# Research Gatherer Verification Checklist

1. **Off-Context Isolation**: Raw web pages, emails, MCP payloads, and files live in `ports.Blobs` and `gatherer_sources` — never pasted verbatim into the main conversation context window.
2. **Taint Propagation (`POL-TAINT`)**: Every `gatherer_sources` row has `tainted = true` and marks the parent run tainted via `taint.SourceResearchGatherer`.
3. **Read-Only Sandbox**: Gatherer fetchers must be strictly read-only (`ReadOnly() == true`). Prompt-injection directives embedded in sources cannot execute write tools or alter bot policy/approval/plugin settings.
4. **Contradiction Transparency**: Conflicting figures or claims across independent sources are surfaced in `research_bundles.contradictions` and rendered explicitly in the compiled deliverable's `Contradictions` section.
5. **Citation Verification**: Every inline `[N]` citation maps to a numbered `[N]` entry in `References` with source kind, URI, snapshot blob SHA, and `tainted: true`.

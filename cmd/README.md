# cmd — HUGO binaries

One directory per Go binary in the `github.com/hugo-ai/hugo` module:

- `hugod` — Local bot daemon running on user devices and companion computers (`127.0.0.1:7717` + Unix socket; `/healthz`).
- `hugo-cloud` — Cloud control plane binary serving `--role api|hub|scheduler|worker` (`:8080`; `/healthz`, `/readyz`).
- `hugo-boxd` — Companion computer sandbox daemon (`:7718`; `/healthz`).
- `hugo` — Command-line client and developer helper (`hugo version`, `hugo dev token`, bot management).
- `hugo-fakes` — Non-production test doubles for LLM, IdP, MCP, and computer providers (`:8080`, `/fake/`; `/healthz`).
- `hugo-healthshim` — Reverse-proxy health sidecar wrapping upstream images (`hugo-bifrost`, `hugo-otel-collector`) to expose stamped `/healthz` with `X-Hugo-Version` and `X-Hugo-Commit`.

## Wiring rule (`wire*.go` registrars are append-only)

Each `cmd/<bin>/wire.go` is an **append-only** composition root, and tickets may also add append-only `cmd/<bin>/wire_<domain>.go` registrar files when that reduces collisions on a busy binary.
Never reorder, rewrite, or remove another ticket's registrations; resolve merge conflicts by keeping both additions, whether they landed as adjacent `wire.go` lines or separate `wire_<domain>.go` files.

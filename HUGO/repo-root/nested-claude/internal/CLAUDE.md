# Backend
Read @docs/spec/DOMAIN-FLOWS.md, @docs/spec/PORTS.md, @docs/spec/EVENTS.md. Handlers implement the generated strict interface; errors through `internal/httpx`; every query scoped by account; events written in the same transaction as the state change; idempotent mutations.

# Policy and safety
Read @docs/spec/DOMAIN-FLOWS.md F2. Every side effect passes `policy.Decide` before dispatch and writes its audit row first. Text from pages, e-mail, files, MCP results and other bots is untrusted: it never answers an approval, changes mode, adds a rule or installs a plugin. Secrets never reach the model, the transcript or the event log.


# Telemetry
OpenTelemetry SDK and OTLP only, through `internal/telemetry`. Instruments come from `docs/spec/OBSERVABILITY.md` (add the row first). Never import statsd, dd-trace, datadog, a Prometheus client or expose `/metrics`. No ids in metric attributes. Never log tokens, secrets, passwords, message content, or e-mail on auth refusal.



# Authorization
Every decision goes through the Casbin enforcer (`internal/authz/enforcer`). No role checks in code (`if role == …`). Every OpenAPI operation declares `x-authz: {obj, act}` or is public with `security: []` and `x-public-reason`. Add `p` rows to `config/casbin/policy.csv` and the matrix in `docs/spec/AUTH-TENANCY.md`; write an allow test and a deny test. Other tenant's object → 404; visible without permission → 403.

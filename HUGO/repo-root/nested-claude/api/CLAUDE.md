# Live contracts
`api/openapi/**`, `api/asyncapi/**`, `db/migrations/**`, `config/casbin/**` are live sources. Migrations are expand-only and idempotent. Regenerate with `make gen` after any change.


# OpenAPI first (always on)
- Every API, internal and external, is defined in `api/openapi/` first. Any API change (route, method, parameter, field, enum, status, auth, deprecation) updates the document in the same PR before code.
- Run `make gen` and never hand-write a request or response type. Never register a route that is not in the document. `make openapi-sync` must be green.
- A breaking change needs a `CR-nnn`/`D-nnn` entry, the `API-Breaking: <reason>` trailer and a deprecation path.

// Package openapidist embeds the deterministic bundled OpenAPI 3.1 documents
// emitted by `make gen` under api/openapi/dist/ for runtime serving by hugo-cloud.
package openapidist

import _ "embed"

//go:embed hugo.external.v1.json
var ExternalJSON []byte

//go:embed hugo.external.v1.yaml
var ExternalYAML []byte

//go:embed hugo.private.v1.json
var PrivateJSON []byte

//go:embed hugo.private.v1.yaml
var PrivateYAML []byte

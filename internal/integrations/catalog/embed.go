package catalog

import "embed"

// embeddedManifests holds the validated Top-20 YAML integration manifests.
// Parity between catalog/integrations/*.yaml and manifests/*.yaml is enforced
// by unit tests so container builds (which only copy internal/, pkg/, cmd/)
// always carry the exact canonical catalog without runtime filesystem I/O.
//
//go:embed manifests/*.yaml
var embeddedManifests embed.FS

// Package releases embeds the default public client release catalog and
// changelog manifest used by GET /api/v1/public/platform-status.
package releases

import _ "embed"

//go:embed manifest.yaml
var DefaultManifestYAML []byte

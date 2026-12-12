// Package casbinconfig embeds HUGO's canonical Casbin RBAC model (model.conf)
// and policy matrix (policy.csv).
package casbinconfig

import (
	"embed"
	"io/fs"
)

//go:embed model.conf policy.csv
var files embed.FS

//go:embed model.conf
var ModelConf string

//go:embed policy.csv
var PolicyCSV string

// FS returns an fs.FS containing model.conf and policy.csv.
func FS() fs.FS {
	return files
}

package main

import (
	dmsapi "github.com/hugo-ai/hugo/internal/cloud/api/dms"
)

func init() {
	register(dmsapi.WireHugod)
}

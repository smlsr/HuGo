package main

import kvapi "github.com/hugo-ai/hugo/internal/cloud/api/kv"

func init() {
	register(kvapi.WireHugod)
}

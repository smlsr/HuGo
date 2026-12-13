package main

import (
	peerapi "github.com/hugo-ai/hugo/internal/cloud/api/peer"
)

func init() {
	register(peerapi.WireHugod)
}

package main

import (
	transfersapi "github.com/hugo-ai/hugo/internal/cloud/api/transfers"
)

func init() {
	register(transfersapi.WireHugod)
}

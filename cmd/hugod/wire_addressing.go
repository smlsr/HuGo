package main

import (
	addressesapi "github.com/hugo-ai/hugo/internal/cloud/api/addresses"
)

func init() {
	register(addressesapi.WireHugod)
}

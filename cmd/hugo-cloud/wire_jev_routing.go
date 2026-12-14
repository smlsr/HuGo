package main

import (
	jevroutingapi "github.com/hugo-ai/hugo/internal/cloud/api/jevrouting"
)

func init() {
	register(jevroutingapi.WireApp)
}

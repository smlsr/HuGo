package main

import calapi "github.com/hugo-ai/hugo/internal/cloud/api/calendar"

func init() {
	register(calapi.WireHugod)
}

package main

import (
	boardsapi "github.com/hugo-ai/hugo/internal/cloud/api/boards"
)

func init() {
	register(boardsapi.WireHugod)
}

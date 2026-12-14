package main

import (
	inferencetiersapi "github.com/hugo-ai/hugo/internal/cloud/api/inferencetiers"
)

func init() {
	register(inferencetiersapi.WireApp)
}

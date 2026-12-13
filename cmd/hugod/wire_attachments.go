package main

import (
	attachmentsapi "github.com/hugo-ai/hugo/internal/cloud/api/attachments"
)

func init() {
	register(attachmentsapi.WireHugod)
}

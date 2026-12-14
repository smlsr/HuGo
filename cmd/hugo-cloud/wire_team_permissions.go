package main

import (
	teampermissionsapi "github.com/hugo-ai/hugo/internal/cloud/api/teampermissions"
)

func init() {
	register(teampermissionsapi.WireApp)
}

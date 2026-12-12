//go:build !linux

package pty

import "fmt"

func startOSPTY(_ []string, _ string, _ []string, _, _ uint16) (osPTY, error) {
	return nil, fmt.Errorf("pty: interactive PTY is supported on Linux companion computers")
}

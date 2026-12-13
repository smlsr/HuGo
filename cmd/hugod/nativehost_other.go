//go:build !windows

package main

import "errors"

func deleteWindowsNativeHostRegistryKey(_ string) error {
	return errors.New("nativehost: windows registry removal requires running on Windows")
}

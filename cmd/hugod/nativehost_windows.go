//go:build windows

package main

import (
	"fmt"
	"syscall"
	"unsafe"
)

var (
	advapi32DLL       = syscall.NewLazyDLL("advapi32.dll")
	procRegDeleteTree = advapi32DLL.NewProc("RegDeleteTreeW")
)

func deleteWindowsNativeHostRegistryKey(keyPath string) error {
	root, subKey, err := parseWindowsRegistryKeyPath(keyPath)
	if err != nil {
		return err
	}
	var rootHandle syscall.Handle
	switch root {
	case "HKCU":
		rootHandle = syscall.HKEY_CURRENT_USER
	default:
		return fmt.Errorf("nativehost: unsupported windows registry root %q", root)
	}
	if findErr := procRegDeleteTree.Find(); findErr != nil {
		return fmt.Errorf("nativehost: advapi32 RegDeleteTreeW unavailable: %w", findErr)
	}
	subKeyPtr, err := syscall.UTF16PtrFromString(subKey)
	if err != nil {
		return fmt.Errorf("nativehost: invalid registry key path %s: %w", keyPath, err)
	}
	r1, _, _ := procRegDeleteTree.Call(
		uintptr(rootHandle),
		uintptr(unsafe.Pointer(subKeyPtr)),
	)
	code := uint32(r1)
	if code == win32ErrorSuccess {
		return nil
	}
	return mapWindowsRegistryDeleteErrno(code, keyPath, syscall.Errno(code))
}

package keychain

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/hugo-ai/hugo/pkg/ports"
)

const macOSPayloadPrefix = "b64v2:"

// CommandRunner executes an OS keychain helper process with stdin supplied
// without ever placing secret material on command-line argv.
type CommandRunner interface {
	Run(ctx context.Context, stdin []byte, name string, args ...string) (stdout []byte, exitCode int, err error)
}

type execCommandRunner struct{}

func (execCommandRunner) Run(ctx context.Context, stdin []byte, name string, args ...string) ([]byte, int, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	// Discard stderr so subprocess diagnostics can never leak secret echoes.
	cmd.Stderr = nil
	err := cmd.Run()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return out.Bytes(), exitErr.ExitCode(), err
		}
		return out.Bytes(), -1, err
	}
	return out.Bytes(), 0, nil
}

func defaultLookPath(file string) (string, error) {
	return exec.LookPath(file)
}

// --- macOS Keychain backend (`security`) ---

type macOSBackend struct {
	service string
	runner  CommandRunner
}

func newMacOSBackend(service string, runner CommandRunner) *macOSBackend {
	return &macOSBackend{service: service, runner: runner}
}

func (b *macOSBackend) Name() string { return "macos-keychain" }

func (b *macOSBackend) Get(ctx context.Context, key string) (string, error) {
	out, exitCode, err := b.runner.Run(ctx, nil, "security", "find-generic-password", "-s", b.service, "-a", key, "-w")
	if err != nil {
		// Exit code 44 is errSecItemNotFound on macOS security(1).
		if exitCode == 44 {
			return "", fmt.Errorf("%w: macos keychain key %q", ports.ErrNotFound, key)
		}
		return "", fmt.Errorf("keychain(macos): get %q failed (exit %d)", key, exitCode)
	}
	return decodeMacOSPayload(strings.TrimRight(string(out), "\r\n"))
}

func (b *macOSBackend) Put(ctx context.Context, key, value string) error {
	// Pass the secret strictly via stdin to `security -i` using hex-encoded `-X`
	// so secret bytes never appear in process argv (`ps`).
	encoded := encodeMacOSPayload(value)
	hexVal := hex.EncodeToString([]byte(encoded))
	script := fmt.Sprintf("add-generic-password -U -s %s -a %s -X %s\n",
		quoteSecurityArg(b.service),
		quoteSecurityArg(key),
		hexVal,
	)
	stdin := []byte(script)
	defer zeroBytes(stdin)

	_, exitCode, err := b.runner.Run(ctx, stdin, "security", "-i")
	if err != nil {
		return fmt.Errorf("keychain(macos): put %q failed (exit %d)", key, exitCode)
	}
	return nil
}

func (b *macOSBackend) Delete(ctx context.Context, key string) error {
	_, exitCode, err := b.runner.Run(ctx, nil, "security", "delete-generic-password", "-s", b.service, "-a", key)
	if err != nil {
		if exitCode == 44 {
			return fmt.Errorf("%w: macos keychain key %q", ports.ErrNotFound, key)
		}
		return fmt.Errorf("keychain(macos): delete %q failed (exit %d)", key, exitCode)
	}
	return nil
}

func encodeMacOSPayload(value string) string {
	sum := sha256.Sum256([]byte(value))
	return macOSPayloadPrefix + hex.EncodeToString(sum[:4]) + ":" + base64.StdEncoding.EncodeToString([]byte(value))
}

func decodeMacOSPayload(raw string) (string, error) {
	// `security find-generic-password -w` prints raw ASCII or hex-encoded UTF-8
	// when the stored password contained non-printable bytes.
	candidate := raw
	if !strings.HasPrefix(candidate, macOSPayloadPrefix) {
		if decodedHex, err := hex.DecodeString(candidate); err == nil && strings.HasPrefix(string(decodedHex), macOSPayloadPrefix) {
			candidate = string(decodedHex)
		} else {
			return raw, nil
		}
	}
	rest := strings.TrimPrefix(candidate, macOSPayloadPrefix)
	checkHex, b64, ok := strings.Cut(rest, ":")
	if !ok {
		return "", errors.New("keychain(macos): malformed payload")
	}
	plain, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return "", errors.New("keychain(macos): decode payload failed")
	}
	sum := sha256.Sum256(plain)
	if hex.EncodeToString(sum[:4]) != checkHex {
		return "", errors.New("keychain(macos): payload checksum mismatch")
	}
	return string(plain), nil
}

func quoteSecurityArg(s string) string {
	// security -i splits on whitespace and interprets double quotes & backslashes.
	escaped := strings.ReplaceAll(s, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	return `"` + escaped + `"`
}

// --- Linux Secret Service backend (`secret-tool`) ---

type linuxSecretToolBackend struct {
	service string
	runner  CommandRunner
}

func newLinuxSecretToolBackend(service string, runner CommandRunner) *linuxSecretToolBackend {
	return &linuxSecretToolBackend{service: service, runner: runner}
}

func (b *linuxSecretToolBackend) Name() string { return "linux-secret-tool" }

func (b *linuxSecretToolBackend) Get(ctx context.Context, key string) (string, error) {
	out, exitCode, err := b.runner.Run(ctx, nil, "secret-tool", "lookup", "service", b.service, "account", key)
	if err != nil {
		if exitCode == 1 {
			return "", fmt.Errorf("%w: linux keychain key %q", ports.ErrNotFound, key)
		}
		return "", fmt.Errorf("keychain(linux): get %q failed (exit %d)", key, exitCode)
	}
	if len(out) == 0 {
		return "", fmt.Errorf("%w: linux keychain key %q", ports.ErrNotFound, key)
	}
	return strings.TrimRight(string(out), "\r\n"), nil
}

func (b *linuxSecretToolBackend) Put(ctx context.Context, key, value string) error {
	// secret-tool store reads the secret value exclusively from stdin.
	stdin := []byte(value)
	defer zeroBytes(stdin)

	label := "HUGO Vault (" + b.service + "/" + key + ")"
	_, exitCode, err := b.runner.Run(ctx, stdin, "secret-tool", "store", "--label="+label, "service", b.service, "account", key)
	if err != nil {
		return fmt.Errorf("keychain(linux): put %q failed (exit %d)", key, exitCode)
	}
	return nil
}

func (b *linuxSecretToolBackend) Delete(ctx context.Context, key string) error {
	_, exitCode, err := b.runner.Run(ctx, nil, "secret-tool", "clear", "service", b.service, "account", key)
	if err != nil {
		if exitCode == 1 {
			return fmt.Errorf("%w: linux keychain key %q", ports.ErrNotFound, key)
		}
		return fmt.Errorf("keychain(linux): delete %q failed (exit %d)", key, exitCode)
	}
	return nil
}

// --- Windows Credential Manager backend (PowerShell via stdin, never argv) ---

type windowsCredManBackend struct {
	service    string
	powershell string
	runner     CommandRunner
}

func newWindowsCredManBackend(service, powershell string, runner CommandRunner) *windowsCredManBackend {
	return &windowsCredManBackend{
		service:    service,
		powershell: powershell,
		runner:     runner,
	}
}

func (b *windowsCredManBackend) Name() string { return "windows-credman" }

func (b *windowsCredManBackend) targetName(key string) string {
	return "hugo:" + b.service + ":" + key
}

func (b *windowsCredManBackend) Get(ctx context.Context, key string) (string, error) {
	script := buildWindowsCredScript("get", b.targetName(key), "")
	out, exitCode, err := b.runner.Run(ctx, []byte(script), b.powershell, "-NoProfile", "-NonInteractive", "-Command", "-")
	if err != nil {
		if exitCode == 44 {
			return "", fmt.Errorf("%w: windows credential %q", ports.ErrNotFound, key)
		}
		return "", fmt.Errorf("keychain(windows): get %q failed (exit %d)", key, exitCode)
	}
	b64 := strings.TrimSpace(string(out))
	if b64 == "" {
		return "", fmt.Errorf("%w: windows credential %q", ports.ErrNotFound, key)
	}
	plain, decErr := base64.StdEncoding.DecodeString(b64)
	if decErr != nil {
		return "", errors.New("keychain(windows): decode credential failed")
	}
	return string(plain), nil
}

func (b *windowsCredManBackend) Put(ctx context.Context, key, value string) error {
	b64Val := base64.StdEncoding.EncodeToString([]byte(value))
	script := []byte(buildWindowsCredScript("put", b.targetName(key), b64Val))
	defer zeroBytes(script)

	_, exitCode, err := b.runner.Run(ctx, script, b.powershell, "-NoProfile", "-NonInteractive", "-Command", "-")
	if err != nil {
		return fmt.Errorf("keychain(windows): put %q failed (exit %d)", key, exitCode)
	}
	return nil
}

func (b *windowsCredManBackend) Delete(ctx context.Context, key string) error {
	script := buildWindowsCredScript("delete", b.targetName(key), "")
	_, exitCode, err := b.runner.Run(ctx, []byte(script), b.powershell, "-NoProfile", "-NonInteractive", "-Command", "-")
	if err != nil {
		if exitCode == 44 {
			return fmt.Errorf("%w: windows credential %q", ports.ErrNotFound, key)
		}
		return fmt.Errorf("keychain(windows): delete %q failed (exit %d)", key, exitCode)
	}
	return nil
}

func buildWindowsCredScript(op, target, b64Secret string) string {
	targetB64 := base64.StdEncoding.EncodeToString([]byte(target))
	const pInvoke = `
$ErrorActionPreference = 'Stop'
Add-Type -TypeDefinition @"
using System;
using System.Runtime.InteropServices;
public static class HugoCredMan {
  [StructLayout(LayoutKind.Sequential, CharSet = CharSet.Unicode)]
  public struct CREDENTIAL {
    public uint Flags;
    public uint Type;
    public string TargetName;
    public string Comment;
    public System.Runtime.InteropServices.ComTypes.FILETIME LastWritten;
    public uint CredentialBlobSize;
    public IntPtr CredentialBlob;
    public uint Persist;
    public uint AttributeCount;
    public IntPtr Attributes;
    public string TargetAlias;
    public string UserName;
  }
  [DllImport("advapi32.dll", SetLastError = true, CharSet = CharSet.Unicode)]
  public static extern bool CredRead(string target, uint type, uint reserved, out IntPtr credPtr);
  [DllImport("advapi32.dll", SetLastError = true, CharSet = CharSet.Unicode)]
  public static extern bool CredWrite([In] ref CREDENTIAL userCredential, [In] uint flags);
  [DllImport("advapi32.dll", SetLastError = true, CharSet = CharSet.Unicode)]
  public static extern bool CredDelete(string target, uint type, uint flags);
  [DllImport("advapi32.dll", SetLastError = true)]
  public static extern void CredFree([In] IntPtr buffer);
}
"@
$target = [System.Text.Encoding]::UTF8.GetString([System.Convert]::FromBase64String('`
	switch op {
	case "put":
		return pInvoke + targetB64 + `'))
$bytes = [System.Convert]::FromBase64String('` + b64Secret + `')
$ptr = [System.Runtime.InteropServices.Marshal]::AllocCoTaskMem($bytes.Length)
try {
  [System.Runtime.InteropServices.Marshal]::Copy($bytes, 0, $ptr, $bytes.Length)
  $cred = New-Object HugoCredMan+CREDENTIAL
  $cred.Type = 1
  $cred.TargetName = $target
  $cred.CredentialBlobSize = [uint32]$bytes.Length
  $cred.CredentialBlob = $ptr
  $cred.Persist = 2
  $cred.UserName = 'hugo'
  if (-not [HugoCredMan]::CredWrite([ref]$cred, 0)) { exit 1 }
} finally {
  [System.Runtime.InteropServices.Marshal]::FreeCoTaskMem($ptr)
}
`
	case "delete":
		return pInvoke + targetB64 + `'))
if (-not [HugoCredMan]::CredDelete($target, 1, 0)) {
  if ([System.Runtime.InteropServices.Marshal]::GetLastWin32Error() -eq 1168) { exit 44 }
  exit 1
}
`
	default: // get
		return pInvoke + targetB64 + `'))
$ptr = [IntPtr]::Zero
if (-not [HugoCredMan]::CredRead($target, 1, 0, [ref]$ptr)) {
  if ([System.Runtime.InteropServices.Marshal]::GetLastWin32Error() -eq 1168) { exit 44 }
  exit 1
}
try {
  $cred = [System.Runtime.InteropServices.Marshal]::PtrToStructure($ptr, [Type][HugoCredMan+CREDENTIAL])
  $bytes = New-Object byte[] $cred.CredentialBlobSize
  if ($cred.CredentialBlobSize -gt 0) {
    [System.Runtime.InteropServices.Marshal]::Copy($cred.CredentialBlob, $bytes, 0, [int]$cred.CredentialBlobSize)
  }
  [Console]::Write([System.Convert]::ToBase64String($bytes))
} finally {
  [HugoCredMan]::CredFree($ptr)
}
`
	}
}

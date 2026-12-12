package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/telemetry"
)

const (
	// NativeHostName is the Chrome/Edge Native Messaging host identifier.
	NativeHostName = "ai.hugo.native_host"

	// NativeHostDescription appears in installed browser native messaging manifests.
	NativeHostDescription = "HUGO local daemon native messaging host"

	// maxNativeIncomingBytes caps extension -> host frames (4 MiB).
	maxNativeIncomingBytes = 4 << 20

	// maxNativeOutgoingBytes enforces Chrome's hard 1 MiB host -> extension frame cap.
	maxNativeOutgoingBytes = 1 << 20

	// maxNativeResponseBodyBytes leaves headroom inside Chrome's 1 MiB frame cap for envelope metadata.
	maxNativeResponseBodyBytes = (1 << 20) - (64 << 10)

	nativeHostHTTPTimeout = 30 * time.Second
)

var (
	// ErrNativeFrameTooLarge is returned when an incoming or outgoing Chrome Native Messaging frame exceeds limits.
	ErrNativeFrameTooLarge = errors.New("nativehost: frame exceeds size limit")

	// ErrInvalidExtensionID is returned when a Chrome extension ID is not 32 lowercase [a-p] characters.
	ErrInvalidExtensionID = errors.New("nativehost: extension id must be 32 lowercase characters in a-p")

	// ErrNonLoopbackTarget is returned when the HTTP fallback listen address is not strictly loopback.
	ErrNonLoopbackTarget = errors.New("nativehost: HTTP fallback target must be a loopback address")

	// ErrRegistryKeyNotFound indicates a Windows Registry key does not exist (treated as idempotent on uninstall).
	ErrRegistryKeyNotFound = errors.New("nativehost: windows registry key not found")
)

// NativeHostManifest matches Chrome/Edge/Brave Native Messaging host manifest JSON.
type NativeHostManifest struct {
	Name           string   `json:"name"`
	Description    string   `json:"description"`
	Path           string   `json:"path"`
	Type           string   `json:"type"`
	AllowedOrigins []string `json:"allowed_origins"`
}

// NativeHostInstallOptions configures writing the native messaging host manifest and launcher wrapper.
type NativeHostInstallOptions struct {
	GOOS           string
	HomeDir        string
	LocalAppData   string
	Browser        string
	ExtensionIDs   []string
	BinaryPath     string
	ManifestDir    string
	WrapperDir     string
	SocketPath     string
	DataDir        string
	RegistryWriter func(keyPath, manifestPath string) error
}

// NativeHostInstallResult reports installed manifest and wrapper paths.
type NativeHostInstallResult struct {
	HostName      string   `json:"host_name"`
	WrapperPath   string   `json:"wrapper_path"`
	ManifestPaths []string `json:"manifest_paths"`
	RegistryKeys  []string `json:"registry_keys,omitempty"`
	Origins       []string `json:"allowed_origins"`
}

// NativeRequest is one JSON envelope received from the browser extension over stdin.
type NativeRequest struct {
	ID      string            `json:"id"`
	Type    string            `json:"type"`
	Method  string            `json:"method,omitempty"`
	Path    string            `json:"path,omitempty"`
	Query   map[string]string `json:"query,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    json.RawMessage   `json:"body,omitempty"`
}

// NativeError describes a structured failure returned inside NativeResponse.
type NativeError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// NativeResponse is one JSON envelope written back to the browser extension over stdout.
type NativeResponse struct {
	ID      string            `json:"id"`
	OK      bool              `json:"ok"`
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    json.RawMessage   `json:"body,omitempty"`
	Version string            `json:"version"`
	Commit  string            `json:"commit"`
	Error   *NativeError      `json:"error,omitempty"`
}

// NativeBridgeConfig configures the native messaging stdio bridge to local hugod.
type NativeBridgeConfig struct {
	Client       *http.Client
	BaseURL      string
	SocketPath   string
	ListenAddr   string
	DataDir      string
	InstallToken string
	TokenLoader  func(ctx context.Context) (string, error)
	Logger       *slog.Logger
}

// ValidateExtensionID verifies that id is a valid 32-char Chrome extension ID ([a-p]{32}).
func ValidateExtensionID(id string) error {
	trimmed := strings.TrimSpace(id)
	if len(trimmed) != 32 {
		return ErrInvalidExtensionID
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] < 'a' || trimmed[i] > 'p' {
			return ErrInvalidExtensionID
		}
	}
	return nil
}

// NativeHostManifestPaths returns browser native messaging manifest file paths for the given OS and browser.
func NativeHostManifestPaths(goos, homeDir, localAppData, browser string) ([]string, error) {
	b := strings.ToLower(strings.TrimSpace(browser))
	if b == "" {
		b = "all"
	}
	filename := NativeHostName + ".json"

	switch goos {
	case "linux":
		if strings.TrimSpace(homeDir) == "" {
			return nil, errors.New("nativehost: home directory is required")
		}
		all := map[string]string{
			"chrome":   filepath.Join(homeDir, ".config", "google-chrome", "NativeMessagingHosts", filename),
			"chromium": filepath.Join(homeDir, ".config", "chromium", "NativeMessagingHosts", filename),
			"edge":     filepath.Join(homeDir, ".config", "microsoft-edge", "NativeMessagingHosts", filename),
			"brave":    filepath.Join(homeDir, ".config", "BraveSoftware", "Brave-Browser", "NativeMessagingHosts", filename),
		}
		return selectBrowserPaths(all, b)
	case "darwin":
		if strings.TrimSpace(homeDir) == "" {
			return nil, errors.New("nativehost: home directory is required")
		}
		appSupport := filepath.Join(homeDir, "Library", "Application Support")
		all := map[string]string{
			"chrome":   filepath.Join(appSupport, "Google", "Chrome", "NativeMessagingHosts", filename),
			"chromium": filepath.Join(appSupport, "Chromium", "NativeMessagingHosts", filename),
			"edge":     filepath.Join(appSupport, "Microsoft Edge", "NativeMessagingHosts", filename),
			"brave":    filepath.Join(appSupport, "BraveSoftware", "Brave-Browser", "NativeMessagingHosts", filename),
		}
		return selectBrowserPaths(all, b)
	case "windows":
		base := strings.TrimSpace(localAppData)
		if base == "" && strings.TrimSpace(homeDir) != "" {
			base = filepath.Join(homeDir, "AppData", "Local")
		}
		if base == "" {
			return nil, errors.New("nativehost: LOCALAPPDATA or home directory is required on Windows")
		}
		switch b {
		case "all", "chrome", "chromium", "edge", "brave":
			return []string{filepath.Join(base, "HUGO", "NativeMessagingHosts", filename)}, nil
		default:
			return nil, errors.New("nativehost: unsupported browser target")
		}
	default:
		return nil, errors.New("nativehost: unsupported operating system")
	}
}

func selectBrowserPaths(all map[string]string, browser string) ([]string, error) {
	if browser == "all" {
		keys := make([]string, 0, len(all))
		for k := range all {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out := make([]string, 0, len(keys))
		for _, k := range keys {
			out = append(out, all[k])
		}
		return out, nil
	}
	p, ok := all[browser]
	if !ok {
		return nil, errors.New("nativehost: unsupported browser target")
	}
	return []string{p}, nil
}

// NativeHostWindowsRegistryKeys returns the per-user HKCU Windows Registry keys
// required for Chromium-based browsers to discover the native messaging host manifest.
func NativeHostWindowsRegistryKeys(browser string) ([]string, error) {
	b := strings.ToLower(strings.TrimSpace(browser))
	if b == "" {
		b = "all"
	}
	all := map[string]string{
		"chrome":   `HKCU\Software\Google\Chrome\NativeMessagingHosts\` + NativeHostName,
		"chromium": `HKCU\Software\Chromium\NativeMessagingHosts\` + NativeHostName,
		"edge":     `HKCU\Software\Microsoft\Edge\NativeMessagingHosts\` + NativeHostName,
		"brave":    `HKCU\Software\BraveSoftware\Brave-Browser\NativeMessagingHosts\` + NativeHostName,
	}
	return selectBrowserPaths(all, b)
}

func writeWindowsNativeHostRegistryKey(keyPath, manifestPath string) error {
	if runtime.GOOS != "windows" {
		return errors.New("nativehost: windows registry registration requires running on Windows")
	}
	cmd := exec.Command("reg.exe", "add", keyPath, "/ve", "/t", "REG_SZ", "/d", manifestPath, "/f")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("nativehost: reg.exe add %s failed: %w (%s)", keyPath, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func isWindowsRegistryKeyAbsentOutput(out string) bool {
	lower := strings.ToLower(out)
	return strings.Contains(lower, "unable to find the specified registry key") ||
		strings.Contains(lower, "cannot find the file specified") ||
		strings.Contains(lower, "cannot find the path specified")
}

func deleteWindowsNativeHostRegistryKey(keyPath string) error {
	if runtime.GOOS != "windows" {
		return errors.New("nativehost: windows registry removal requires running on Windows")
	}
	queryCmd := exec.Command("reg.exe", "query", keyPath)
	if qOut, qErr := queryCmd.CombinedOutput(); qErr != nil {
		outStr := strings.TrimSpace(string(qOut))
		var exitErr *exec.ExitError
		if errors.As(qErr, &exitErr) && exitErr.ExitCode() == 1 {
			if isWindowsRegistryKeyAbsentOutput(outStr) || !strings.Contains(strings.ToLower(outStr), "access is denied") {
				return ErrRegistryKeyNotFound
			}
		}
		return fmt.Errorf("nativehost: reg.exe query %s failed: %w (%s)", keyPath, qErr, outStr)
	}
	cmd := exec.Command("reg.exe", "delete", keyPath, "/f")
	if out, err := cmd.CombinedOutput(); err != nil {
		outStr := strings.TrimSpace(string(out))
		if isWindowsRegistryKeyAbsentOutput(outStr) {
			return ErrRegistryKeyNotFound
		}
		return fmt.Errorf("nativehost: reg.exe delete %s failed: %w (%s)", keyPath, err, outStr)
	}
	return nil
}

// UninstallNativeHostRegistry removes HKCU NativeMessagingHosts registry keys on Windows.
// Absent keys (ErrRegistryKeyNotFound) are treated as idempotent no-ops, and all requested
// browsers are attempted even if one fails with a real error.
func UninstallNativeHostRegistry(goos, browser string, deleter func(keyPath string) error) ([]string, error) {
	targetOS := strings.TrimSpace(goos)
	if targetOS == "" {
		targetOS = runtime.GOOS
	}
	if targetOS != "windows" {
		return nil, nil
	}
	regKeys, err := NativeHostWindowsRegistryKeys(browser)
	if err != nil {
		return nil, err
	}
	if deleter == nil {
		deleter = deleteWindowsNativeHostRegistryKey
	}
	var removed []string
	var errs []error
	for _, key := range regKeys {
		delErr := deleter(key)
		if delErr == nil {
			removed = append(removed, key)
			continue
		}
		if errors.Is(delErr, ErrRegistryKeyNotFound) {
			continue
		}
		errs = append(errs, delErr)
	}
	return removed, errors.Join(errs...)
}

// InstallNativeHostManifest writes the native messaging launcher wrapper and browser manifest JSON atomically.
func InstallNativeHostManifest(opts NativeHostInstallOptions) (NativeHostInstallResult, error) {
	goos := strings.TrimSpace(opts.GOOS)
	if goos == "" {
		goos = runtime.GOOS
	}
	homeDir := strings.TrimSpace(opts.HomeDir)
	if homeDir == "" {
		if h, err := os.UserHomeDir(); err == nil {
			homeDir = h
		}
	}
	localAppData := strings.TrimSpace(opts.LocalAppData)
	if localAppData == "" {
		localAppData = os.Getenv("LOCALAPPDATA")
	}

	if len(opts.ExtensionIDs) == 0 {
		return NativeHostInstallResult{}, errors.New("nativehost: at least one extension id is required")
	}
	origins := make([]string, 0, len(opts.ExtensionIDs))
	seen := make(map[string]struct{}, len(opts.ExtensionIDs))
	for _, rawID := range opts.ExtensionIDs {
		id := strings.TrimSpace(rawID)
		if err := ValidateExtensionID(id); err != nil {
			return NativeHostInstallResult{}, err
		}
		origin := fmt.Sprintf("chrome-extension://%s/", id)
		if _, dup := seen[origin]; dup {
			continue
		}
		seen[origin] = struct{}{}
		origins = append(origins, origin)
	}
	sort.Strings(origins)

	binPath := strings.TrimSpace(opts.BinaryPath)
	if binPath == "" {
		exe, err := os.Executable()
		if err != nil {
			return NativeHostInstallResult{}, fmt.Errorf("nativehost: resolve hugod executable: %w", err)
		}
		binPath = exe
	}
	absBin, err := filepath.Abs(binPath)
	if err != nil {
		return NativeHostInstallResult{}, fmt.Errorf("nativehost: resolve absolute binary path: %w", err)
	}

	var manifestPaths []string
	if customDir := strings.TrimSpace(opts.ManifestDir); customDir != "" {
		absDir, absErr := filepath.Abs(customDir)
		if absErr != nil {
			return NativeHostInstallResult{}, fmt.Errorf("nativehost: resolve manifest dir: %w", absErr)
		}
		manifestPaths = []string{filepath.Join(absDir, NativeHostName+".json")}
	} else {
		manifestPaths, err = NativeHostManifestPaths(goos, homeDir, localAppData, opts.Browser)
		if err != nil {
			return NativeHostInstallResult{}, err
		}
	}

	wrapperDir := strings.TrimSpace(opts.WrapperDir)
	if wrapperDir == "" {
		if d := strings.TrimSpace(opts.DataDir); d != "" {
			wrapperDir = filepath.Join(d, "native-host")
		} else if homeDir != "" {
			wrapperDir = filepath.Join(homeDir, ".hugo", "native-host")
		} else {
			wrapperDir = filepath.Dir(manifestPaths[0])
		}
	}
	absWrapperDir, err := filepath.Abs(wrapperDir)
	if err != nil {
		return NativeHostInstallResult{}, fmt.Errorf("nativehost: resolve wrapper dir: %w", err)
	}
	if err := os.MkdirAll(absWrapperDir, 0o700); err != nil {
		return NativeHostInstallResult{}, fmt.Errorf("nativehost: create wrapper dir: %w", err)
	}

	wrapperPath, wrapperContent, wrapperMode := buildNativeHostWrapper(goos, absWrapperDir, absBin, opts.SocketPath, opts.DataDir)
	if err := writeFileAtomic(wrapperPath, []byte(wrapperContent), wrapperMode); err != nil {
		return NativeHostInstallResult{}, fmt.Errorf("nativehost: write wrapper: %w", err)
	}

	manifest := NativeHostManifest{
		Name:           NativeHostName,
		Description:    NativeHostDescription,
		Path:           wrapperPath,
		Type:           "stdio",
		AllowedOrigins: origins,
	}
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return NativeHostInstallResult{}, fmt.Errorf("nativehost: encode manifest: %w", err)
	}
	manifestBytes = append(manifestBytes, '\n')

	for _, mp := range manifestPaths {
		if err := os.MkdirAll(filepath.Dir(mp), 0o755); err != nil {
			return NativeHostInstallResult{}, fmt.Errorf("nativehost: create manifest directory: %w", err)
		}
		if err := writeFileAtomic(mp, manifestBytes, 0o644); err != nil {
			return NativeHostInstallResult{}, fmt.Errorf("nativehost: write manifest: %w", err)
		}
	}

	var registryKeys []string
	// Only mutate the live Windows HKCU registry on default OS installs (ManifestDir == "")
	// or when an explicit RegistryWriter is injected (for testing).
	if goos == "windows" && (strings.TrimSpace(opts.ManifestDir) == "" || opts.RegistryWriter != nil) {
		regKeys, regErr := NativeHostWindowsRegistryKeys(opts.Browser)
		if regErr != nil {
			return NativeHostInstallResult{}, regErr
		}
		writer := opts.RegistryWriter
		if writer == nil {
			writer = writeWindowsNativeHostRegistryKey
		}
		targetManifest := manifestPaths[0]
		for _, keyPath := range regKeys {
			if wErr := writer(keyPath, targetManifest); wErr != nil {
				return NativeHostInstallResult{}, wErr
			}
		}
		registryKeys = regKeys
	}

	return NativeHostInstallResult{
		HostName:      NativeHostName,
		WrapperPath:   wrapperPath,
		ManifestPaths: manifestPaths,
		RegistryKeys:  registryKeys,
		Origins:       origins,
	}, nil
}

func buildNativeHostWrapper(goos, wrapperDir, binPath, socketPath, dataDir string) (string, string, os.FileMode) {
	if goos == "windows" {
		wrapperPath := filepath.Join(wrapperDir, "hugod-native-host.cmd")
		var args []string
		args = append(args, "native-host")
		if s := strings.TrimSpace(socketPath); s != "" {
			args = append(args, "--socket", quoteCmdArg(s))
		}
		if d := strings.TrimSpace(dataDir); d != "" {
			args = append(args, "--data-dir", quoteCmdArg(d))
		}
		script := fmt.Sprintf("@echo off\r\n\"%s\" %s %%*\r\n", binPath, strings.Join(args, " "))
		return wrapperPath, script, 0o755
	}

	wrapperPath := filepath.Join(wrapperDir, "hugod-native-host")
	var b strings.Builder
	b.WriteString("#!/bin/sh\n")
	b.WriteString("exec ")
	b.WriteString(shellQuote(binPath))
	b.WriteString(" native-host")
	if s := strings.TrimSpace(socketPath); s != "" {
		b.WriteString(" --socket ")
		b.WriteString(shellQuote(s))
	}
	if d := strings.TrimSpace(dataDir); d != "" {
		b.WriteString(" --data-dir ")
		b.WriteString(shellQuote(d))
	}
	b.WriteString(" \"$@\"\n")
	return wrapperPath, b.String(), 0o755
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

func quoteCmdArg(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
}

func writeFileAtomic(target string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(target)
	tmp, err := os.CreateTemp(dir, ".hugo-nh-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, target); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// ReadNativeMessage reads one Chrome Native Messaging length-prefixed JSON frame from r.
func ReadNativeMessage(r io.Reader) ([]byte, error) {
	var lenBuf [4]byte
	if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
		return nil, err
	}
	frameLen := binary.NativeEndian.Uint32(lenBuf[:])
	if frameLen == 0 {
		return nil, errors.New("nativehost: empty frame")
	}
	if frameLen > maxNativeIncomingBytes {
		return nil, ErrNativeFrameTooLarge
	}
	payload := make([]byte, frameLen)
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, err
	}
	return payload, nil
}

// WriteNativeMessage writes one Chrome Native Messaging length-prefixed JSON frame to w.
func WriteNativeMessage(w io.Writer, msg any) error {
	payload, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	if len(payload) > maxNativeOutgoingBytes {
		return ErrNativeFrameTooLarge
	}
	var lenBuf [4]byte
	binary.NativeEndian.PutUint32(lenBuf[:], uint32(len(payload)))
	if _, err := w.Write(lenBuf[:]); err != nil {
		return err
	}
	_, err = w.Write(payload)
	return err
}

// ServeNativeHost runs the Chrome Native Messaging stdio bridge loop until EOF or context cancellation.
func ServeNativeHost(ctx context.Context, stdin io.Reader, stdout io.Writer, cfg NativeBridgeConfig) error {
	if ctx == nil {
		ctx = context.Background()
	}
	logger := cfg.Logger
	if logger == nil {
		logger = telemetry.NewLogger(serviceName, telemetry.WithLogOutput(io.Discard), telemetry.WithDisableOTelLogBridge())
	}

	client, baseURL, err := resolveNativeBridgeTransport(cfg)
	if err != nil {
		logger.WarnContext(ctx, "ext.ext_shell",
			slog.String("account_id", ""),
			slog.String("bot_id", ""),
			slog.String("run_id", ""),
			slog.String("outcome", "invalid_listen_addr"),
		)
		return err
	}
	tokenLoader := cfg.TokenLoader
	if tokenLoader == nil {
		staticTok := strings.TrimSpace(cfg.InstallToken)
		dataDir := resolveProbeDataDir(cfg.DataDir)
		tokenLoader = func(callCtx context.Context) (string, error) {
			if staticTok != "" {
				return staticTok, nil
			}
			ks := app.NewKeychainStore(dataDir)
			return ks.Get(callCtx, app.InstallTokenSecretRef)
		}
	}

	for {
		if err := ctx.Err(); err != nil {
			return nil
		}
		raw, err := ReadNativeMessage(stdin)
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return nil
			}
			resp := NativeResponse{
				OK:      false,
				Status:  http.StatusBadRequest,
				Version: buildinfo.FullVersion(),
				Commit:  buildinfo.ShortHash(),
				Error:   &NativeError{Code: "invalid_frame", Message: "invalid native messaging frame"},
			}
			_ = WriteNativeMessage(stdout, resp)
			logger.WarnContext(ctx, "ext.ext_shell",
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "invalid_frame"),
			)
			return err
		}

		var req NativeRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			resp := NativeResponse{
				OK:      false,
				Status:  http.StatusBadRequest,
				Version: buildinfo.FullVersion(),
				Commit:  buildinfo.ShortHash(),
				Error:   &NativeError{Code: "invalid_json", Message: "request must be a JSON object"},
			}
			if writeErr := WriteNativeMessage(stdout, resp); writeErr != nil {
				return writeErr
			}
			continue
		}

		resp := handleNativeRequest(ctx, client, baseURL, tokenLoader, logger, req)
		if err := WriteNativeMessage(stdout, resp); err != nil {
			if errors.Is(err, ErrNativeFrameTooLarge) {
				fallback := NativeResponse{
					ID:      req.ID,
					OK:      false,
					Status:  http.StatusBadGateway,
					Version: buildinfo.FullVersion(),
					Commit:  buildinfo.ShortHash(),
					Error:   &NativeError{Code: "response_too_large", Message: "response exceeds native messaging frame limit"},
				}
				if wErr := WriteNativeMessage(stdout, fallback); wErr != nil {
					return wErr
				}
				continue
			}
			return err
		}
	}
}

func resolveNativeBridgeTransport(cfg NativeBridgeConfig) (*http.Client, string, error) {
	if cfg.Client != nil {
		base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
		if base == "" {
			base = "http://hugod.local"
		}
		return cfg.Client, base, nil
	}
	dataDir := resolveProbeDataDir(cfg.DataDir)
	socketPath := resolveProbeSocket(cfg.SocketPath, dataDir)
	if socketPath != "" && !strings.EqualFold(socketPath, "none") {
		return newIPCClient(socketPath, nativeHostHTTPTimeout), "http://hugod.local", nil
	}
	listenAddr := strings.TrimSpace(cfg.ListenAddr)
	if listenAddr == "" {
		listenAddr = envOrDefault("HUGOD_LISTEN_ADDR", app.DefaultListenAddr)
	}
	if err := app.ValidateLoopbackAddr(listenAddr); err != nil {
		return nil, "", fmt.Errorf("%w: %v", ErrNonLoopbackTarget, err)
	}
	return &http.Client{Timeout: nativeHostHTTPTimeout}, "http://" + listenAddr, nil
}

func handleNativeRequest(
	ctx context.Context,
	client *http.Client,
	baseURL string,
	tokenLoader func(context.Context) (string, error),
	logger *slog.Logger,
	req NativeRequest,
) NativeResponse {
	baseResp := NativeResponse{
		ID:      req.ID,
		Version: buildinfo.FullVersion(),
		Commit:  buildinfo.ShortHash(),
	}

	reqType := strings.ToLower(strings.TrimSpace(req.Type))
	if reqType == "" {
		reqType = "api"
	}

	switch reqType {
	case "ping":
		return forwardLocalHTTP(ctx, client, baseURL, "", logger, req.ID, http.MethodGet, "/healthz", nil, nil, nil, false)
	case "api":
		method := strings.ToUpper(strings.TrimSpace(req.Method))
		if method == "" {
			method = http.MethodGet
		}
		if !isAllowedNativeMethod(method) {
			baseResp.Status = http.StatusMethodNotAllowed
			baseResp.Error = &NativeError{Code: "method_not_allowed", Message: "HTTP method not permitted over native messaging"}
			return baseResp
		}
		cleanPath, err := validateNativeAPIPath(req.Path)
		if err != nil {
			baseResp.Status = http.StatusBadRequest
			baseResp.Error = &NativeError{Code: "invalid_path", Message: err.Error()}
			return baseResp
		}
		needsAuth := strings.HasPrefix(cleanPath, "/api/v1/")
		var bearer string
		if needsAuth {
			tok, tokErr := tokenLoader(ctx)
			if tokErr != nil || strings.TrimSpace(tok) == "" {
				logger.WarnContext(ctx, "ext.ext_shell",
					slog.String("account_id", ""),
					slog.String("bot_id", ""),
					slog.String("run_id", ""),
					slog.String("outcome", "install_token_unavailable"),
				)
				baseResp.Status = http.StatusServiceUnavailable
				baseResp.Error = &NativeError{Code: "hugod_unavailable", Message: "local hugod install token is unavailable"}
				return baseResp
			}
			bearer = strings.TrimSpace(tok)
		}
		return forwardLocalHTTP(ctx, client, baseURL, bearer, logger, req.ID, method, cleanPath, req.Query, req.Headers, req.Body, needsAuth)
	default:
		baseResp.Status = http.StatusBadRequest
		baseResp.Error = &NativeError{Code: "unsupported_request_type", Message: "request type must be ping or api"}
		return baseResp
	}
}

func isAllowedNativeMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

func validateNativeAPIPath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || !strings.HasPrefix(trimmed, "/") {
		return "", errors.New("path must start with '/'")
	}
	if strings.ContainsAny(trimmed, "?#\r\n\\") || strings.Contains(trimmed, "://") {
		return "", errors.New("path must not contain query, fragment, scheme, or control characters")
	}
	// Reject explicit traversal segments before cleaning.
	for _, seg := range strings.Split(trimmed, "/") {
		if seg == ".." {
			return "", errors.New("path must not contain traversal segments")
		}
	}
	cleaned := path.Clean(trimmed)
	if cleaned == "/healthz" || cleaned == "/readyz" || cleaned == "/version" {
		return cleaned, nil
	}
	if cleaned == "/api/v1" || strings.HasPrefix(cleaned, "/api/v1/") {
		return cleaned, nil
	}
	return "", errors.New("path must target /healthz, /readyz, /version, or /api/v1/*")
}

func forwardLocalHTTP(
	ctx context.Context,
	client *http.Client,
	baseURL string,
	bearer string,
	logger *slog.Logger,
	reqID string,
	method string,
	cleanPath string,
	query map[string]string,
	reqHeaders map[string]string,
	body json.RawMessage,
	attachAuth bool,
) NativeResponse {
	resp := NativeResponse{
		ID:      reqID,
		Version: buildinfo.FullVersion(),
		Commit:  buildinfo.ShortHash(),
	}

	targetURL := baseURL + cleanPath
	if len(query) > 0 {
		q := url.Values{}
		for k, v := range query {
			if strings.TrimSpace(k) != "" {
				q.Set(k, v)
			}
		}
		if encoded := q.Encode(); encoded != "" {
			targetURL += "?" + encoded
		}
	}

	var bodyReader io.Reader
	if len(body) > 0 && string(bytes.TrimSpace(body)) != "null" {
		bodyReader = bytes.NewReader(body)
	}

	httpReq, err := http.NewRequestWithContext(ctx, method, targetURL, bodyReader)
	if err != nil {
		resp.Status = http.StatusBadRequest
		resp.Error = &NativeError{Code: "invalid_request", Message: "failed to construct local request"}
		return resp
	}

	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("X-Hugo-Platform", "extension")
	httpReq.Header.Set("X-Hugo-Client-Version", buildinfo.FullVersion())
	if bodyReader != nil {
		httpReq.Header.Set("Content-Type", "application/json")
	}
	// Forward strictly safe request headers; never allow caller-supplied Authorization to override keychain token.
	for k, v := range reqHeaders {
		lk := strings.ToLower(strings.TrimSpace(k))
		switch lk {
		case "idempotency-key", "x-request-id", "accept", "content-type", "x-hugo-client-version":
			if strings.TrimSpace(v) != "" {
				httpReq.Header.Set(k, strings.TrimSpace(v))
			}
		}
	}
	if attachAuth && bearer != "" {
		httpReq.Header.Set("Authorization", "Bearer "+bearer)
	}

	httpResp, err := client.Do(httpReq)
	if err != nil {
		logger.WarnContext(ctx, "ext.ext_shell",
			slog.String("account_id", ""),
			slog.String("bot_id", ""),
			slog.String("run_id", ""),
			slog.String("outcome", "hugod_unreachable"),
		)
		resp.Status = http.StatusServiceUnavailable
		resp.Error = &NativeError{Code: "hugod_unavailable", Message: "local hugod daemon is unreachable"}
		return resp
	}
	defer func() { _ = httpResp.Body.Close() }()

	respBody, err := io.ReadAll(io.LimitReader(httpResp.Body, maxNativeResponseBodyBytes+1))
	if err != nil {
		resp.Status = http.StatusBadGateway
		resp.Error = &NativeError{Code: "read_failed", Message: "failed to read response from hugod"}
		return resp
	}
	if len(respBody) > maxNativeResponseBodyBytes {
		resp.Status = http.StatusBadGateway
		resp.Error = &NativeError{Code: "response_too_large", Message: "response exceeds native messaging frame limit"}
		return resp
	}

	safeHeaders := map[string]string{}
	for _, key := range []string{"Content-Type", buildinfo.HeaderVersion, buildinfo.HeaderCommit, "X-Request-Id", "Link"} {
		if val := strings.TrimSpace(httpResp.Header.Get(key)); val != "" {
			safeHeaders[strings.ToLower(key)] = val
		}
	}
	if ver := httpResp.Header.Get(buildinfo.HeaderVersion); strings.TrimSpace(ver) != "" {
		resp.Version = strings.TrimSpace(ver)
	}
	if commit := httpResp.Header.Get(buildinfo.HeaderCommit); strings.TrimSpace(commit) != "" {
		resp.Commit = strings.TrimSpace(commit)
	}

	resp.Status = httpResp.StatusCode
	resp.OK = httpResp.StatusCode >= 200 && httpResp.StatusCode < 300
	resp.Headers = safeHeaders

	trimmedBody := bytes.TrimSpace(respBody)
	if len(trimmedBody) > 0 {
		if json.Valid(trimmedBody) {
			resp.Body = json.RawMessage(trimmedBody)
		} else {
			if encoded, mErr := json.Marshal(string(trimmedBody)); mErr == nil {
				resp.Body = encoded
			}
		}
	}
	if !resp.OK {
		resp.Error = &NativeError{
			Code:    "local_api_error",
			Message: fmt.Sprintf("hugod returned HTTP %d", httpResp.StatusCode),
		}
	}

	outcome := "native_api_ok"
	if cleanPath == "/healthz" {
		outcome = "native_ping_ok"
	} else if !resp.OK {
		outcome = "native_api_error"
	}
	logger.InfoContext(ctx, "ext.ext_shell",
		slog.String("account_id", ""),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	)
	return resp
}

// runNativeHost implements `hugod native-host [install] [flags]`.
func runNativeHost(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "install" {
		return runNativeHostInstall(args[1:], stdout, stderr)
	}

	// Filter out browser-injected positional args (chrome-extension://<id>/ and --parent-window=...).
	filtered := make([]string, 0, len(args))
	for _, a := range args {
		if strings.HasPrefix(a, "chrome-extension://") || strings.HasPrefix(a, "--parent-window=") {
			continue
		}
		filtered = append(filtered, a)
	}

	fs := flag.NewFlagSet("hugod native-host", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	socketFlag := fs.String("socket", os.Getenv("HUGOD_SOCKET"), "Unix socket or Windows named pipe path")
	listenFlag := fs.String("listen", os.Getenv("HUGOD_LISTEN_ADDR"), "loopback HTTP fallback when socket is 'none'")
	dataDirFlag := fs.String("data-dir", os.Getenv("HUGO_DATA_DIR"), "hugod data directory")

	if err := fs.Parse(filtered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printNativeHostUsage(stderr)
			return 0
		}
		fmt.Fprintf(stderr, "%s native-host: invalid flags\n", serviceName)
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "%s native-host: unexpected positional arguments\n", serviceName)
		return 2
	}

	logger := telemetry.NewLogger(serviceName, telemetry.WithLogOutput(stderr), telemetry.WithDisableOTelLogBridge())
	if err := ServeNativeHost(ctx, stdin, stdout, NativeBridgeConfig{
		SocketPath: strings.TrimSpace(*socketFlag),
		ListenAddr: strings.TrimSpace(*listenFlag),
		DataDir:    strings.TrimSpace(*dataDirFlag),
		Logger:     logger,
	}); err != nil {
		fmt.Fprintf(stderr, "%s native-host: bridge failed\n", serviceName)
		return 1
	}
	return 0
}

func runNativeHostInstall(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("hugod native-host install", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	browserFlag := fs.String("browser", "all", "browser target: chrome, chromium, edge, brave, or all")
	extIDsFlag := fs.String("extension-id", "", "comma-separated Chrome extension ID(s)")
	dirFlag := fs.String("dir", "", "override native messaging manifest directory")
	binFlag := fs.String("binary", "", "path to hugod binary (defaults to current executable)")
	wrapperDirFlag := fs.String("wrapper-dir", "", "directory for native host launcher script")
	socketFlag := fs.String("socket", os.Getenv("HUGOD_SOCKET"), "socket path passed to hugod native-host")
	dataDirFlag := fs.String("data-dir", os.Getenv("HUGO_DATA_DIR"), "data directory passed to hugod native-host")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printNativeHostUsage(stdout)
			return 0
		}
		fmt.Fprintf(stderr, "%s native-host install: invalid flags\n", serviceName)
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "%s native-host install: unexpected positional arguments\n", serviceName)
		return 2
	}

	var extIDs []string
	for _, part := range strings.Split(*extIDsFlag, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			extIDs = append(extIDs, trimmed)
		}
	}
	if len(extIDs) == 0 {
		fmt.Fprintf(stderr, "%s native-host install: --extension-id is required\n", serviceName)
		return 2
	}

	res, err := InstallNativeHostManifest(NativeHostInstallOptions{
		Browser:      strings.TrimSpace(*browserFlag),
		ExtensionIDs: extIDs,
		ManifestDir:  strings.TrimSpace(*dirFlag),
		BinaryPath:   strings.TrimSpace(*binFlag),
		WrapperDir:   strings.TrimSpace(*wrapperDirFlag),
		SocketPath:   strings.TrimSpace(*socketFlag),
		DataDir:      strings.TrimSpace(*dataDirFlag),
	})
	if err != nil {
		// Never echo raw flag values on error (G-024).
		if errors.Is(err, ErrInvalidExtensionID) {
			fmt.Fprintf(stderr, "%s native-host install: invalid extension id (must be 32 lowercase characters a-p)\n", serviceName)
			return 2
		}
		fmt.Fprintf(stderr, "%s native-host install: failed to install manifest\n", serviceName)
		return 1
	}

	_ = json.NewEncoder(stdout).Encode(res)
	return 0
}

func printNativeHostUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s native-host [--socket <path>] [--data-dir <dir>]\n", serviceName)
	fmt.Fprintf(w, "       %s native-host install --extension-id <id> [--browser chrome|chromium|edge|brave|all] [--dir <dir>]\n", serviceName)
}

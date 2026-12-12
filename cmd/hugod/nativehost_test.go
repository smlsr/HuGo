package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/buildinfo"
)

func encodeFrameForTest(t *testing.T, v any) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := WriteNativeMessage(&buf, v); err != nil {
		t.Fatalf("WriteNativeMessage: %v", err)
	}
	return buf.Bytes()
}

func decodeResponseForTest(t *testing.T, r io.Reader) NativeResponse {
	t.Helper()
	raw, err := ReadNativeMessage(r)
	if err != nil {
		t.Fatalf("ReadNativeMessage: %v", err)
	}
	var resp NativeResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("Unmarshal NativeResponse: %v (raw=%s)", err, string(raw))
	}
	return resp
}

func TestEXTSHELL_AC1_NativeHostBridgeListsSeededBotsFromLocalHugod(t *testing.T) {
	socketPath, _, dataDir, token, stop := startTestHugodServer(t)
	defer stop()

	// Seed the 4 canonical bots (atlas, scout, ledger, relay) into local hugod over IPC.
	ipcClient := newIPCClient(socketPath, 3*time.Second)
	for _, bot := range []struct{ id, name string }{
		{id: "atlas", name: "Atlas"},
		{id: "scout", name: "Scout"},
		{id: "ledger", name: "Ledger"},
		{id: "relay", name: "Relay"},
	} {
		payload, _ := json.Marshal(map[string]any{"id": bot.id, "name": bot.name})
		req, err := http.NewRequest(http.MethodPost, "http://hugod.local/api/v1/bots", bytes.NewReader(payload))
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := ipcClient.Do(req)
		if err != nil {
			t.Fatalf("seed bot %s: %v", bot.id, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("seed bot %s status = %d, want 200", bot.id, resp.StatusCode)
		}
	}

	// Build two native messaging requests: ping and GET /api/v1/bots.
	var stdin bytes.Buffer
	stdin.Write(encodeFrameForTest(t, NativeRequest{
		ID:   "req-ping",
		Type: "ping",
	}))
	stdin.Write(encodeFrameForTest(t, NativeRequest{
		ID:     "req-bots",
		Type:   "api",
		Method: http.MethodGet,
		Path:   "/api/v1/bots",
		Headers: map[string]string{
			// Caller-supplied Authorization must be ignored in favor of the local install token.
			"Authorization": "Bearer attacker_wrong_token",
		},
	}))

	var stdout bytes.Buffer
	err := ServeNativeHost(context.Background(), &stdin, &stdout, NativeBridgeConfig{
		SocketPath: socketPath,
		DataDir:    dataDir,
	})
	if err != nil {
		t.Fatalf("ServeNativeHost: %v", err)
	}

	// Ensure install token never leaks onto stdout.
	if bytes.Contains(stdout.Bytes(), []byte(token)) {
		t.Fatal("native host response leaked install token")
	}

	pingResp := decodeResponseForTest(t, &stdout)
	if pingResp.ID != "req-ping" || !pingResp.OK || pingResp.Status != http.StatusOK {
		t.Fatalf("ping response = %+v, want ok=true status=200", pingResp)
	}
	if pingResp.Version != buildinfo.FullVersion() {
		t.Fatalf("ping version = %q, want %q", pingResp.Version, buildinfo.FullVersion())
	}

	botsResp := decodeResponseForTest(t, &stdout)
	if botsResp.ID != "req-bots" || !botsResp.OK || botsResp.Status != http.StatusOK {
		t.Fatalf("bots response = %+v, want ok=true status=200", botsResp)
	}
	var list struct {
		Items []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"items"`
	}
	if err := json.Unmarshal(botsResp.Body, &list); err != nil {
		t.Fatalf("decode bots body: %v", err)
	}
	gotIDs := make(map[string]bool, len(list.Items))
	for _, b := range list.Items {
		gotIDs[b.ID] = true
	}
	for _, want := range []string{"atlas", "scout", "ledger", "relay"} {
		if !gotIDs[want] {
			t.Fatalf("missing seeded bot %q in native host response: %+v", want, list.Items)
		}
	}
}

func TestEXTSHELL_NativeHostRejectsDisallowedPathsAndMethods(t *testing.T) {
	var stdin bytes.Buffer
	stdin.Write(encodeFrameForTest(t, NativeRequest{
		ID:     "req-traversal",
		Type:   "api",
		Method: http.MethodGet,
		Path:   "/api/v1/bots/../../etc/passwd",
	}))
	stdin.Write(encodeFrameForTest(t, NativeRequest{
		ID:     "req-bad-path",
		Type:   "api",
		Method: http.MethodGet,
		Path:   "/metrics",
	}))
	stdin.Write(encodeFrameForTest(t, NativeRequest{
		ID:     "req-bad-method",
		Type:   "api",
		Method: "TRACE",
		Path:   "/api/v1/bots",
	}))

	var stdout bytes.Buffer
	err := ServeNativeHost(context.Background(), &stdin, &stdout, NativeBridgeConfig{
		InstallToken: "hugo_local_test_token",
	})
	if err != nil {
		t.Fatalf("ServeNativeHost: %v", err)
	}

	r1 := decodeResponseForTest(t, &stdout)
	if r1.OK || r1.Status != http.StatusBadRequest || r1.Error == nil || r1.Error.Code != "invalid_path" {
		t.Fatalf("traversal response = %+v, want 400 invalid_path", r1)
	}
	r2 := decodeResponseForTest(t, &stdout)
	if r2.OK || r2.Status != http.StatusBadRequest || r2.Error == nil || r2.Error.Code != "invalid_path" {
		t.Fatalf("disallowed path response = %+v, want 400 invalid_path", r2)
	}
	r3 := decodeResponseForTest(t, &stdout)
	if r3.OK || r3.Status != http.StatusMethodNotAllowed || r3.Error == nil || r3.Error.Code != "method_not_allowed" {
		t.Fatalf("bad method response = %+v, want 405 method_not_allowed", r3)
	}
}

func TestEXTSHELL_NativeHostManifestInstallAndOSPaths(t *testing.T) {
	extID := "abcdefghijklmnopabcdefghijklmnop"
	tmpDir := t.TempDir()
	manifestDir := filepath.Join(tmpDir, "manifests")
	wrapperDir := filepath.Join(tmpDir, "wrappers")
	fakeBin := filepath.Join(tmpDir, "hugod")

	res, err := InstallNativeHostManifest(NativeHostInstallOptions{
		GOOS:         runtime.GOOS,
		HomeDir:      tmpDir,
		ExtensionIDs: []string{extID, extID}, // deduplicated
		BinaryPath:   fakeBin,
		ManifestDir:  manifestDir,
		WrapperDir:   wrapperDir,
		SocketPath:   filepath.Join(tmpDir, "hugod.sock"),
		DataDir:      filepath.Join(tmpDir, "data"),
	})
	if err != nil {
		t.Fatalf("InstallNativeHostManifest: %v", err)
	}
	if res.HostName != NativeHostName {
		t.Fatalf("host name = %q, want %q", res.HostName, NativeHostName)
	}
	if len(res.ManifestPaths) != 1 {
		t.Fatalf("manifest paths = %v, want 1", res.ManifestPaths)
	}
	if len(res.Origins) != 1 || res.Origins[0] != "chrome-extension://"+extID+"/" {
		t.Fatalf("origins = %v, want single chrome-extension origin", res.Origins)
	}

	raw, err := os.ReadFile(res.ManifestPaths[0])
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	var manifest NativeHostManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatalf("unmarshal manifest: %v", err)
	}
	if manifest.Name != NativeHostName || manifest.Type != "stdio" || manifest.Path != res.WrapperPath {
		t.Fatalf("unexpected manifest: %+v", manifest)
	}

	wrapperData, err := os.ReadFile(res.WrapperPath)
	if err != nil {
		t.Fatalf("read wrapper: %v", err)
	}
	if !strings.Contains(string(wrapperData), "native-host") {
		t.Fatalf("wrapper missing native-host invocation: %s", string(wrapperData))
	}

	// Verify OS-specific manifest path resolution across Linux, macOS, and Windows.
	for _, tc := range []struct {
		goos    string
		browser string
		want    string
	}{
		{"linux", "chrome", filepath.Join("/home/u", ".config", "google-chrome", "NativeMessagingHosts", NativeHostName+".json")},
		{"linux", "chromium", filepath.Join("/home/u", ".config", "chromium", "NativeMessagingHosts", NativeHostName+".json")},
		{"darwin", "edge", filepath.Join("/Users/u", "Library", "Application Support", "Microsoft Edge", "NativeMessagingHosts", NativeHostName+".json")},
		{"windows", "chrome", filepath.Join("C:/LocalAppData", "HUGO", "NativeMessagingHosts", NativeHostName+".json")},
	} {
		home := "/home/u"
		if tc.goos == "darwin" {
			home = "/Users/u"
		}
		paths, pErr := NativeHostManifestPaths(tc.goos, home, "C:/LocalAppData", tc.browser)
		if pErr != nil {
			t.Fatalf("NativeHostManifestPaths(%s, %s): %v", tc.goos, tc.browser, pErr)
		}
		if len(paths) != 1 || paths[0] != tc.want {
			t.Fatalf("NativeHostManifestPaths(%s, %s) = %v, want [%s]", tc.goos, tc.browser, paths, tc.want)
		}
	}
}

func TestEXTSHELL_NativeHostFramingLimitsAndG024NoEcho(t *testing.T) {
	// Oversized incoming frame must fail cleanly.
	var hdr [4]byte
	binary.NativeEndian.PutUint32(hdr[:], maxNativeIncomingBytes+1)
	if _, err := ReadNativeMessage(bytes.NewReader(hdr[:])); err != ErrNativeFrameTooLarge {
		t.Fatalf("ReadNativeMessage oversized = %v, want ErrNativeFrameTooLarge", err)
	}

	// G-024: native-host CLI must never echo sentinel secret values in stderr or stdout.
	const sentinel = "hugo_secret_sentinel_nh_7c6b5a49"
	cases := [][]string{
		{"native-host", "--" + sentinel},
		{"native-host", sentinel},
		{"native-host", "install", "--" + sentinel},
		{"native-host", "install", "--extension-id", sentinel},
	}
	for _, args := range cases {
		var out, errBuf bytes.Buffer
		code := run(context.Background(), args, &out, &errBuf)
		if code != 2 {
			t.Fatalf("run(%v) exit = %d, want 2; stderr=%q", args, code, errBuf.String())
		}
		if strings.Contains(out.String(), sentinel) || strings.Contains(errBuf.String(), sentinel) {
			t.Fatalf("run(%v) echoed sentinel in output: stdout=%q stderr=%q", args, out.String(), errBuf.String())
		}
	}
}

func TestEXTSHELL_WindowsRegistryRegistrationAndUninstall(t *testing.T) {
	extID := "abcdefghijklmnopabcdefghijklmnop"
	tmpDir := t.TempDir()
	written := make(map[string]string)

	res, err := InstallNativeHostManifest(NativeHostInstallOptions{
		GOOS:         "windows",
		LocalAppData: tmpDir,
		Browser:      "all",
		ExtensionIDs: []string{extID},
		BinaryPath:   filepath.Join(tmpDir, "hugod.exe"),
		WrapperDir:   filepath.Join(tmpDir, "wrappers"),
		RegistryWriter: func(keyPath, manifestPath string) error {
			written[keyPath] = manifestPath
			return nil
		},
	})
	if err != nil {
		t.Fatalf("InstallNativeHostManifest(windows): %v", err)
	}
	if !strings.HasSuffix(res.WrapperPath, "hugod-native-host.cmd") {
		t.Fatalf("wrapper path = %q, want .cmd", res.WrapperPath)
	}
	if len(res.ManifestPaths) != 1 {
		t.Fatalf("manifest paths = %v, want 1", res.ManifestPaths)
	}
	wantKeys := []string{
		`HKCU\Software\BraveSoftware\Brave-Browser\NativeMessagingHosts\` + NativeHostName,
		`HKCU\Software\Google\Chrome\NativeMessagingHosts\` + NativeHostName,
		`HKCU\Software\Chromium\NativeMessagingHosts\` + NativeHostName,
		`HKCU\Software\Microsoft\Edge\NativeMessagingHosts\` + NativeHostName,
	}
	if len(res.RegistryKeys) != len(wantKeys) {
		t.Fatalf("registry keys = %v, want %v", res.RegistryKeys, wantKeys)
	}
	for i, k := range wantKeys {
		if res.RegistryKeys[i] != k {
			t.Fatalf("registry key[%d] = %q, want %q", i, res.RegistryKeys[i], k)
		}
		if written[k] != res.ManifestPaths[0] {
			t.Fatalf("registry value for %q = %q, want %q", k, written[k], res.ManifestPaths[0])
		}
	}

	// Verify single-browser registry key selection and error propagation.
	edgeKeys, err := NativeHostWindowsRegistryKeys("edge")
	if err != nil || len(edgeKeys) != 1 || edgeKeys[0] != `HKCU\Software\Microsoft\Edge\NativeMessagingHosts\`+NativeHostName {
		t.Fatalf("NativeHostWindowsRegistryKeys(edge) = %v, %v", edgeKeys, err)
	}
	if _, err := NativeHostWindowsRegistryKeys("safari"); err == nil {
		t.Fatal("expected error for unsupported browser")
	}

	// Verify registry cleanup helper removes every registered key.
	var deleted []string
	removed, err := UninstallNativeHostRegistry("windows", "all", func(keyPath string) error {
		deleted = append(deleted, keyPath)
		return nil
	})
	if err != nil {
		t.Fatalf("UninstallNativeHostRegistry: %v", err)
	}
	if len(removed) != len(wantKeys) || len(deleted) != len(wantKeys) {
		t.Fatalf("removed=%v deleted=%v, want %v", removed, deleted, wantKeys)
	}

	// Finding 3: Absent browser registry keys must be treated as idempotent no-ops
	// so remaining installed browsers are still cleaned up.
	var attempted []string
	partialRemoved, err := UninstallNativeHostRegistry("windows", "all", func(keyPath string) error {
		attempted = append(attempted, keyPath)
		if strings.Contains(keyPath, "Brave") || strings.Contains(keyPath, "Chromium") {
			return ErrRegistryKeyNotFound
		}
		return nil
	})
	if err != nil {
		t.Fatalf("UninstallNativeHostRegistry with absent keys returned unexpected error: %v", err)
	}
	if len(attempted) != len(wantKeys) {
		t.Fatalf("attempted %d keys (%v), want all %d keys", len(attempted), attempted, len(wantKeys))
	}
	if len(partialRemoved) != 2 {
		t.Fatalf("partialRemoved = %v, want 2 (Chrome and Edge)", partialRemoved)
	}

	// Real registry errors must still continue cleaning remaining keys and return joined errors.
	permErr := errors.New("access denied")
	attempted = nil
	errRemoved, err := UninstallNativeHostRegistry("windows", "all", func(keyPath string) error {
		attempted = append(attempted, keyPath)
		if strings.Contains(keyPath, "Brave") {
			return permErr
		}
		if strings.Contains(keyPath, "Chromium") {
			return ErrRegistryKeyNotFound
		}
		return nil
	})
	if !errors.Is(err, permErr) {
		t.Fatalf("UninstallNativeHostRegistry err = %v, want joined permErr", err)
	}
	if len(attempted) != len(wantKeys) {
		t.Fatalf("attempted = %v, want all %d keys despite real error on first key", attempted, len(wantKeys))
	}
	if len(errRemoved) != 2 {
		t.Fatalf("errRemoved = %v, want 2 remaining keys removed", errRemoved)
	}

	// Finding 4: ManifestDir override on Windows with nil RegistryWriter must NOT mutate live HKCU registry.
	overrideDir := filepath.Join(tmpDir, "override-manifests")
	overrideRes, err := InstallNativeHostManifest(NativeHostInstallOptions{
		GOOS:         "windows",
		LocalAppData: tmpDir,
		Browser:      "all",
		ExtensionIDs: []string{extID},
		BinaryPath:   filepath.Join(tmpDir, "hugod.exe"),
		ManifestDir:  overrideDir,
		WrapperDir:   filepath.Join(tmpDir, "override-wrappers"),
	})
	if err != nil {
		t.Fatalf("InstallNativeHostManifest(windows with ManifestDir override): %v", err)
	}
	if len(overrideRes.RegistryKeys) != 0 {
		t.Fatalf("ManifestDir override unexpectedly wrote live registry keys: %v", overrideRes.RegistryKeys)
	}
	if _, statErr := os.Stat(filepath.Join(overrideDir, NativeHostName+".json")); statErr != nil {
		t.Fatalf("expected manifest in override dir: %v", statErr)
	}
}

func TestWindowsRegistryKeyParsingAndErrnoMapping(t *testing.T) {
	root, subKey, err := parseWindowsRegistryKeyPath(`HKCU\Software\Google\Chrome\NativeMessagingHosts\` + NativeHostName)
	if err != nil {
		t.Fatalf("parseWindowsRegistryKeyPath(HKCU): %v", err)
	}
	if root != "HKCU" || subKey != `Software\Google\Chrome\NativeMessagingHosts\`+NativeHostName {
		t.Fatalf("parsed (%q, %q), unexpected", root, subKey)
	}

	rootFull, subKeyFull, err := parseWindowsRegistryKeyPath(`HKEY_CURRENT_USER\Software\Chromium\NativeMessagingHosts\` + NativeHostName)
	if err != nil || rootFull != "HKCU" || subKeyFull != `Software\Chromium\NativeMessagingHosts\`+NativeHostName {
		t.Fatalf("parseWindowsRegistryKeyPath(HKEY_CURRENT_USER) = (%q, %q, %v)", rootFull, subKeyFull, err)
	}

	if _, _, err := parseWindowsRegistryKeyPath(`HKLM\Software\Invalid`); err == nil {
		t.Fatal("expected error for unsupported HKLM root")
	}
	if _, _, err := parseWindowsRegistryKeyPath(`HKCU\`); err == nil {
		t.Fatal("expected error for empty subkey")
	}

	key := `HKCU\Software\BraveSoftware\Brave-Browser\NativeMessagingHosts\` + NativeHostName
	if err := mapWindowsRegistryDeleteErrno(win32ErrorSuccess, key, nil); err != nil {
		t.Fatalf("ERROR_SUCCESS mapped to unexpected err: %v", err)
	}
	if err := mapWindowsRegistryDeleteErrno(win32ErrorFileNotFound, key, errors.New("file not found")); !errors.Is(err, ErrRegistryKeyNotFound) {
		t.Fatalf("ERROR_FILE_NOT_FOUND mapped to %v, want ErrRegistryKeyNotFound", err)
	}
	if err := mapWindowsRegistryDeleteErrno(win32ErrorPathNotFound, key, errors.New("path not found")); !errors.Is(err, ErrRegistryKeyNotFound) {
		t.Fatalf("ERROR_PATH_NOT_FOUND mapped to %v, want ErrRegistryKeyNotFound", err)
	}
	// ERROR_ACCESS_DENIED (5) must return a real error regardless of localized text, never ErrRegistryKeyNotFound.
	localizedAccessDenied := errors.New("Zugriff verweigert")
	accessErr := mapWindowsRegistryDeleteErrno(5, key, localizedAccessDenied)
	if accessErr == nil {
		t.Fatal("ERROR_ACCESS_DENIED must return non-nil error")
	}
	if errors.Is(accessErr, ErrRegistryKeyNotFound) {
		t.Fatalf("ERROR_ACCESS_DENIED must never map to ErrRegistryKeyNotFound: %v", accessErr)
	}
	if !errors.Is(accessErr, localizedAccessDenied) {
		t.Fatalf("ERROR_ACCESS_DENIED err %v did not wrap cause", accessErr)
	}
}

func TestEXTSHELL_NativeHostRefusesNonLoopbackHTTPFallback(t *testing.T) {
	badTargets := []string{
		"0.0.0.0:7717",
		"10.0.0.5:7717",
		"192.168.1.20:7717",
		"example.com:7717",
		"not-a-host-port",
	}
	for _, target := range badTargets {
		tokenLoaded := false
		var stdin bytes.Buffer
		stdin.Write(encodeFrameForTest(t, NativeRequest{
			ID:     "req-1",
			Type:   "api",
			Method: http.MethodGet,
			Path:   "/api/v1/bots",
		}))
		var stdout bytes.Buffer
		err := ServeNativeHost(context.Background(), &stdin, &stdout, NativeBridgeConfig{
			SocketPath: "none",
			ListenAddr: target,
			TokenLoader: func(context.Context) (string, error) {
				tokenLoaded = true
				return "hugo_local_secret", nil
			},
		})
		if !errors.Is(err, ErrNonLoopbackTarget) {
			t.Fatalf("ServeNativeHost(listen=%q) err = %v, want ErrNonLoopbackTarget", target, err)
		}
		if tokenLoaded {
			t.Fatalf("ServeNativeHost(listen=%q) loaded install token despite non-loopback target", target)
		}
	}

	// Valid loopback HTTP fallback (127.0.0.1:<port>) must be allowed.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"ok"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	var stdin bytes.Buffer
	stdin.Write(encodeFrameForTest(t, NativeRequest{ID: "req-loopback", Type: "ping"}))
	var stdout bytes.Buffer
	err := ServeNativeHost(context.Background(), &stdin, &stdout, NativeBridgeConfig{
		SocketPath: "none",
		ListenAddr: strings.TrimPrefix(srv.URL, "http://"),
	})
	if err != nil {
		t.Fatalf("ServeNativeHost loopback HTTP fallback failed: %v", err)
	}
	resp := decodeResponseForTest(t, &stdout)
	if !resp.OK || resp.Status != http.StatusOK {
		t.Fatalf("loopback ping response = %+v, want ok=true status=200", resp)
	}
}

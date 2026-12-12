package cli_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/plugins/bundle"
	plugincli "github.com/hugo-ai/hugo/internal/plugins/cli"
	"github.com/hugo-ai/hugo/internal/plugins/install"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// memSecrets is a thread-safe in-memory ports.Secrets fake for hermetic tests.
type memSecrets struct {
	mu   sync.RWMutex
	data map[string]string
}

func newMemSecrets() *memSecrets {
	return &memSecrets{data: make(map[string]string)}
}

func (m *memSecrets) Get(_ context.Context, ref string) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	v, ok := m.data[ref]
	if !ok {
		return "", ports.ErrNotFound
	}
	return v, nil
}

func (m *memSecrets) Put(_ context.Context, ref, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[ref] = value
	return nil
}

var (
	hugoBinOnce sync.Once
	hugoBinDir  string
	hugoBinPath string
	hugoBinErr  error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if hugoBinDir != "" {
		_ = os.RemoveAll(hugoBinDir)
	}
	os.Exit(code)
}

func buildHugoBinary(t *testing.T) string {
	t.Helper()
	hugoBinOnce.Do(func() {
		dir, err := os.MkdirTemp("", "hugo-plg-cli-bin-*")
		if err != nil {
			hugoBinErr = err
			return
		}
		hugoBinDir = dir
		out := filepath.Join(dir, "hugo")
		cmd := exec.Command("go", "build", "-o", out, "../../../cmd/hugo")
		if raw, err := cmd.CombinedOutput(); err != nil {
			hugoBinErr = errors.New(string(raw))
			return
		}
		hugoBinPath = out
	})
	if hugoBinErr != nil {
		t.Fatalf("build hugo binary: %v", hugoBinErr)
	}
	return hugoBinPath
}

func runHugo(t *testing.T, bin, workDir, dataDir string, args ...string) (stdout, stderr string, exitCode int) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Dir = workDir
	cmd.Env = append(os.Environ(), "HUGO_DATA_DIR="+dataDir)
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return outBuf.String(), errBuf.String(), ee.ExitCode()
		}
		t.Fatalf("exec hugo %v: %v", args, err)
	}
	return outBuf.String(), errBuf.String(), 0
}

func newTestAPIClient(t *testing.T, srv *httptest.Server, bearer string) *gen.ClientWithResponses {
	t.Helper()
	opts := []gen.ClientOption{
		gen.WithHTTPClient(srv.Client()),
	}
	if bearer != "" {
		opts = append(opts, gen.WithRequestEditorFn(func(_ context.Context, req *http.Request) error {
			req.Header.Set("Authorization", "Bearer "+bearer)
			return nil
		}))
	}
	client, err := gen.NewClientWithResponses(srv.URL, opts...)
	if err != nil {
		t.Fatalf("NewClientWithResponses: %v", err)
	}
	return client
}

// TestAC1_InitValidatePackRoundTrip verifies AC-1:
// Given `hugo plugin init demo && hugo plugin pack`, when run, then
// `demo-0.1.0.hugoplugin` and `.sig` exist and validate.
func TestAC1_InitValidatePackRoundTrip(t *testing.T) {
	t.Run("cli_binary_init_then_pack_and_validate", func(t *testing.T) {
		bin := buildHugoBinary(t)
		workDir := t.TempDir()
		dataDir := t.TempDir()

		// Step 1: `hugo plugin init demo`
		stdout, stderr, code := runHugo(t, bin, workDir, dataDir, "plugin", "init", "demo")
		if code != 0 {
			t.Fatalf("hugo plugin init demo exit=%d stdout=%q stderr=%q", code, stdout, stderr)
		}

		// Verify minimal scaffold has plugin.json, mcp.json, hugo.json, one skill, README.md.
		for _, rel := range []string{
			"demo/plugin.json",
			"demo/mcp.json",
			"demo/hugo.json",
			"demo/skills/demo/SKILL.md",
			"demo/README.md",
		} {
			if _, err := os.Stat(filepath.Join(workDir, rel)); err != nil {
				t.Fatalf("expected scaffolded file %s: %v", rel, err)
			}
		}

		// Step 2: `hugo plugin validate demo`
		stdout, stderr, code = runHugo(t, bin, workDir, dataDir, "plugin", "validate", "demo")
		if code != 0 {
			t.Fatalf("hugo plugin validate demo exit=%d stdout=%q stderr=%q", code, stdout, stderr)
		}

		// Step 3: `hugo plugin pack` (from parent dir right after `hugo plugin init demo`, literal AC-1)
		stdout, stderr, code = runHugo(t, bin, workDir, dataDir, "plugin", "pack")
		if code != 0 {
			t.Fatalf("hugo plugin pack exit=%d stdout=%q stderr=%q", code, stdout, stderr)
		}

		archivePath := filepath.Join(workDir, "demo-0.1.0.hugoplugin")
		sigPath := archivePath + ".sig"
		if _, err := os.Stat(archivePath); err != nil {
			t.Fatalf("expected archive %s: %v", archivePath, err)
		}
		if _, err := os.Stat(sigPath); err != nil {
			t.Fatalf("expected signature %s: %v", sigPath, err)
		}

		// Step 4: `hugo plugin validate demo-0.1.0.hugoplugin --require-signature --json`
		stdout, stderr, code = runHugo(t, bin, workDir, dataDir, "--json", "plugin", "validate", archivePath, "--require-signature")
		if code != 0 {
			t.Fatalf("hugo plugin validate archive exit=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
		var valRes plugincli.ValidateResult
		if err := json.Unmarshal([]byte(stdout), &valRes); err != nil {
			t.Fatalf("parse validate json: %v (raw=%q)", err, stdout)
		}
		if !valRes.Valid || !valRes.Archive || !valRes.SignaturePresent || !valRes.SignatureVerified {
			t.Fatalf("unexpected validate result: %+v", valRes)
		}
		if valRes.Report == nil || valRes.Report.Name != "demo" || valRes.Report.Version != "0.1.0" {
			t.Fatalf("unexpected report identity: %+v", valRes.Report)
		}
		if len(valRes.Report.StdioServers) != 1 || len(valRes.Report.Skills) != 1 || len(valRes.Report.Skipped) != 0 {
			t.Fatalf("expected 1 MCP stdio server, 1 skill, 0 skipped; got stdio=%d remote=%d skills=%d skipped=%d",
				len(valRes.Report.StdioServers), len(valRes.Report.MCPServers), len(valRes.Report.Skills), len(valRes.Report.Skipped))
		}

		// Step 5: Direct library verification of the archive and Ed25519 `.sig` sidecar.
		b, err := bundle.Read(archivePath)
		if err != nil {
			t.Fatalf("bundle.Read(%s): %v", archivePath, err)
		}
		if _, err := bundle.Validate(context.Background(), b); err != nil {
			t.Fatalf("bundle.Validate(%s): %v", archivePath, err)
		}
		env, sigBytes, err := install.ReadSignatureFile(sigPath)
		if err != nil {
			t.Fatalf("install.ReadSignatureFile: %v", err)
		}
		if env.Digest != b.CanonicalDigest() {
			t.Fatalf("sig digest = %q, want %q", env.Digest, b.CanonicalDigest())
		}
		store := &plugincli.LocalKeychainStore{Dir: filepath.Join(dataDir, "keychain")}
		cands := plugincli.CandidatePublicKeys(context.Background(), store)
		if len(cands) == 0 {
			t.Fatalf("expected local pack public key in keychain")
		}
		if _, err := install.VerifyAny(b, sigBytes, cands); err != nil {
			t.Fatalf("install.VerifyAny: %v", err)
		}

		// Step 6: Tampered signature must fail validation closed.
		tamperedSig := filepath.Join(workDir, "tampered.sig")
		tamperedEnv := env
		badBytes := make([]byte, ed25519.SignatureSize)
		badBytes[0] = 0xAA
		tamperedEnv.Signature = base64.StdEncoding.EncodeToString(badBytes)
		if err := install.WriteSignatureFile(tamperedSig, tamperedEnv); err != nil {
			t.Fatalf("write tampered sig: %v", err)
		}
		_, stderr, code = runHugo(t, bin, workDir, dataDir, "plugin", "validate", archivePath, "--sig", tamperedSig)
		if code == 0 {
			t.Fatalf("expected tampered signature validation to fail, got exit 0")
		}
		if !strings.Contains(stderr, install.CodeBadSignature) {
			t.Fatalf("expected %q in stderr, got %q", install.CodeBadSignature, stderr)
		}
	})

	t.Run("service_roundtrip_and_remote_mcp_scaffold", func(t *testing.T) {
		ctx := context.Background()
		workDir := t.TempDir()
		secrets := newMemSecrets()
		svc := &plugincli.Service{
			Secrets: secrets,
			Resolver: bundle.ResolverFunc(func(_ context.Context, host string) ([]net.IPAddr, error) {
				if host == "mcp.demo.example" {
					return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
				}
				return nil, errors.New("unexpected host")
			}),
		}

		pluginDir := filepath.Join(workDir, "remote-demo")
		initRes, err := svc.Init(ctx, plugincli.ScaffoldOptions{
			Name:   "remote-demo",
			Dir:    pluginDir,
			MCPURL: "https://mcp.demo.example/mcp",
		})
		if err != nil {
			t.Fatalf("Init remote-demo: %v", err)
		}
		if initRes.Name != "remote-demo" || initRes.Version != "0.1.0" {
			t.Fatalf("unexpected init result: %+v", initRes)
		}

		valDir, err := svc.Validate(ctx, plugincli.ValidateOptions{Path: pluginDir})
		if err != nil {
			t.Fatalf("Validate dir: %v", err)
		}
		if len(valDir.Report.MCPServers) != 1 || len(valDir.Report.Skills) != 1 {
			t.Fatalf("expected 1 remote MCP server + 1 skill, got remote=%d skills=%d",
				len(valDir.Report.MCPServers), len(valDir.Report.Skills))
		}

		packRes, err := svc.Pack(ctx, plugincli.PackOptions{
			Path:   pluginDir,
			OutDir: workDir,
		})
		if err != nil {
			t.Fatalf("Pack: %v", err)
		}
		valArch, err := svc.Validate(ctx, plugincli.ValidateOptions{
			Path:             packRes.ArchivePath,
			RequireSignature: true,
		})
		if err != nil {
			t.Fatalf("Validate archive: %v", err)
		}
		if !valArch.SignatureVerified {
			t.Fatalf("expected verified signature on packed archive")
		}

		// Re-initializing without --force refuses to overwrite; --force succeeds.
		if _, err := svc.Init(ctx, plugincli.ScaffoldOptions{Name: "remote-demo", Dir: pluginDir}); !errors.Is(err, plugincli.ErrPluginExists) {
			t.Fatalf("expected ErrPluginExists without --force, got %v", err)
		}
		if _, err := svc.Init(ctx, plugincli.ScaffoldOptions{Name: "remote-demo", Dir: pluginDir, Force: true}); err != nil {
			t.Fatalf("expected --force overwrite to succeed, got %v", err)
		}
	})

	t.Run("cli_binary_pack_from_inside_plugin_directory", func(t *testing.T) {
		bin := buildHugoBinary(t)
		workDir := t.TempDir()
		dataDir := t.TempDir()

		if _, stderr, code := runHugo(t, bin, workDir, dataDir, "plugin", "init", "demo"); code != 0 {
			t.Fatalf("init failed: %q", stderr)
		}
		demoDir := filepath.Join(workDir, "demo")
		if _, stderr, code := runHugo(t, bin, demoDir, dataDir, "plugin", "validate"); code != 0 {
			t.Fatalf("validate inside demo failed: %q", stderr)
		}
		if _, stderr, code := runHugo(t, bin, demoDir, dataDir, "plugin", "pack"); code != 0 {
			t.Fatalf("pack inside demo failed: %q", stderr)
		}
		archivePath := filepath.Join(demoDir, "demo-0.1.0.hugoplugin")
		if _, stderr, code := runHugo(t, bin, demoDir, dataDir, "plugin", "validate", archivePath, "--require-signature"); code != 0 {
			t.Fatalf("validate archive inside demo failed: %q", stderr)
		}
	})
}

// TestAC2_PublishWithoutPublisherKeyExits2WithAddKeyCommand verifies AC-2:
// Given `publish` without a publisher key, when run, then it exits 2 with the
// command to add one. Also verifies `hugo plugin key add` + signed `publish`
// round-trip against a fake registry API.
func TestAC2_PublishWithoutPublisherKeyExits2WithAddKeyCommand(t *testing.T) {
	t.Run("cli_publish_without_publisher_key_exits_2", func(t *testing.T) {
		bin := buildHugoBinary(t)
		workDir := t.TempDir()
		dataDir := t.TempDir()

		// Init + pack creates a local dev pack key, NOT a publisher key.
		if _, stderr, code := runHugo(t, bin, workDir, dataDir, "plugin", "init", "demo"); code != 0 {
			t.Fatalf("init failed: exit=%d stderr=%q", code, stderr)
		}
		if _, stderr, code := runHugo(t, bin, workDir, dataDir, "plugin", "pack"); code != 0 {
			t.Fatalf("pack failed: exit=%d stderr=%q", code, stderr)
		}

		stdout, stderr, code := runHugo(t, bin, workDir, dataDir, "plugin", "publish")
		if code != 2 {
			t.Fatalf("hugo plugin publish without publisher key exit=%d, want 2; stdout=%q stderr=%q", code, stdout, stderr)
		}
		if !strings.Contains(stderr, plugincli.AddPublisherKeyCommand) {
			t.Fatalf("stderr = %q, want command %q to add a publisher key", stderr, plugincli.AddPublisherKeyCommand)
		}
		if strings.Contains(stderr, "PRIVATE KEY") {
			t.Fatalf("stderr leaked private key material: %q", stderr)
		}
	})

	t.Run("registry_reports_no_publisher_keys_exits_2", func(t *testing.T) {
		ctx := context.Background()
		workDir := t.TempDir()
		secrets := newMemSecrets()
		svc := &plugincli.Service{Secrets: secrets}

		if _, err := svc.Init(ctx, plugincli.ScaffoldOptions{Name: "demo", Dir: filepath.Join(workDir, "demo")}); err != nil {
			t.Fatalf("Init: %v", err)
		}
		packRes, err := svc.Pack(ctx, plugincli.PackOptions{Path: filepath.Join(workDir, "demo"), OutDir: workDir})
		if err != nil {
			t.Fatalf("Pack: %v", err)
		}
		_, priv, err := install.GenerateKeyPair()
		if err != nil {
			t.Fatalf("GenerateKeyPair: %v", err)
		}
		if _, _, err := plugincli.StorePublisherKey(ctx, secrets, priv, "acme"); err != nil {
			t.Fatalf("StorePublisherKey: %v", err)
		}

		for _, tc := range []struct {
			name   string
			status int
			body   string
		}{
			{name: "404_no_publisher", status: http.StatusNotFound, body: `{"code":"not_found","title":"Not Found","status":404}`},
			{name: "200_empty_keys", status: http.StatusOK, body: `{"id":"pub_acme","namespace":"acme","keys":[]}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/api/v1/registry/publishers/me" {
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(tc.status)
						_, _ = io.WriteString(w, tc.body)
						return
					}
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusInternalServerError)
				}))
				defer srv.Close()

				client := newTestAPIClient(t, srv, "test-token")
				_, err := svc.Publish(ctx, client, plugincli.PublishOptions{Path: packRes.ArchivePath})
				var exitErr *plugincli.ExitCodeError
				if !errors.As(err, &exitErr) {
					t.Fatalf("expected ExitCodeError, got %T: %v", err, err)
				}
				if exitErr.Code != 2 {
					t.Fatalf("exit code = %d, want 2", exitErr.Code)
				}
				if !strings.Contains(exitErr.Error(), plugincli.AddPublisherKeyCommand) {
					t.Fatalf("error = %q, want %q", exitErr.Error(), plugincli.AddPublisherKeyCommand)
				}
			})
		}
	})

	t.Run("key_add_then_publish_verifies_ed25519_signature", func(t *testing.T) {
		bin := buildHugoBinary(t)
		workDir := t.TempDir()
		dataDir := t.TempDir()

		var (
			mu            sync.Mutex
			registeredPub ed25519.PublicKey
			registeredID  string
			publishCalls  int
			publishedName string
			publishedVer  string
			verifiedSig   bool
		)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if gotAuth := r.Header.Get("Authorization"); gotAuth != "Bearer pub-secret-tok-123" {
				w.Header().Set("Content-Type", "application/problem+json")
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = io.WriteString(w, `{"code":"unauthorized","title":"Unauthorized","status":401,"detail":"bad token for owner@acme.test"}`)
				return
			}

			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/v1/registry/publishers/me":
				mu.Lock()
				hasKey := len(registeredPub) == ed25519.PublicKeySize
				keyID := registeredID
				mu.Unlock()
				keys := []map[string]any{}
				if hasKey {
					keys = append(keys, map[string]any{"id": keyID})
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"id":           "pub_01ACME",
					"publisher_id": "pub_01ACME",
					"namespace":    "acme",
					"name":         "acme",
					"keys":         keys,
				})

			case r.Method == http.MethodPost && r.URL.Path == "/api/v1/registry/publishers/pub_01ACME/keys":
				if strings.TrimSpace(r.Header.Get("Idempotency-Key")) == "" {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				var payload map[string]any
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				pubPEM, _ := payload["public_key"].(string)
				if strings.Contains(pubPEM, "PRIVATE KEY") {
					t.Errorf("registry received private key instead of public key")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				pub, err := install.ParsePublicKey([]byte(pubPEM))
				if err != nil {
					t.Errorf("invalid public key PEM: %v", err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				mu.Lock()
				registeredPub = pub
				registeredID, _ = payload["key_id"].(string)
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"publisher_id": "pub_01ACME",
					"name":         "acme",
				})

			case r.Method == http.MethodPost && r.URL.Path == "/api/v1/registry/publish":
				if strings.TrimSpace(r.Header.Get("Idempotency-Key")) == "" {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				var payload map[string]any
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				b64Archive, _ := payload["bundle_base64"].(string)
				archiveBytes, err := base64.StdEncoding.DecodeString(b64Archive)
				if err != nil {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				b, err := bundle.ReadTarZst(bytes.NewReader(archiveBytes))
				if err != nil {
					w.WriteHeader(http.StatusUnprocessableEntity)
					return
				}
				sigB64, _ := payload["signature"].(string)
				sigBytes, err := base64.StdEncoding.DecodeString(sigB64)
				if err != nil {
					w.WriteHeader(http.StatusUnprocessableEntity)
					return
				}
				mu.Lock()
				pub := registeredPub
				mu.Unlock()
				if err := install.Verify(b, sigBytes, pub); err != nil {
					t.Errorf("server failed to verify published Ed25519 signature: %v", err)
					w.WriteHeader(http.StatusUnprocessableEntity)
					return
				}
				mu.Lock()
				publishCalls++
				publishedName = b.Manifest.Name
				publishedVer = b.Manifest.Version
				verifiedSig = true
				mu.Unlock()

				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"name":         b.Manifest.Name,
					"publisher_id": "pub_01ACME",
					"listing":      payload["listing"],
				})

			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()

		// 1. Init and pack.
		if _, stderr, code := runHugo(t, bin, workDir, dataDir, "plugin", "init", "demo"); code != 0 {
			t.Fatalf("init failed: %q", stderr)
		}
		if _, stderr, code := runHugo(t, bin, workDir, dataDir, "plugin", "pack"); code != 0 {
			t.Fatalf("pack failed: %q", stderr)
		}

		// 2. Add publisher key via the exact command AC-2 printed (`hugo plugin key add`).
		stdout, stderr, code := runHugo(t, bin, workDir, dataDir,
			"--cloud", srv.URL, "--token", "pub-secret-tok-123", "--json",
			"plugin", "key", "add",
		)
		if code != 0 {
			t.Fatalf("hugo plugin key add exit=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
		if strings.Contains(stdout, "PRIVATE KEY") || strings.Contains(stderr, "PRIVATE KEY") {
			t.Fatalf("key add output leaked private key material")
		}
		var keyRes plugincli.AddPublisherKeyResult
		if err := json.Unmarshal([]byte(stdout), &keyRes); err != nil {
			t.Fatalf("parse key add json: %v (raw=%q)", err, stdout)
		}
		if !keyRes.Registered || keyRes.KeyID == "" || !strings.Contains(keyRes.PublicKey, "PUBLIC KEY") {
			t.Fatalf("unexpected key add result: %+v", keyRes)
		}

		// 3. Publish using the newly added publisher key.
		stdout, stderr, code = runHugo(t, bin, workDir, dataDir,
			"--cloud", srv.URL, "--token", "pub-secret-tok-123", "--json",
			"plugin", "publish",
		)
		if code != 0 {
			t.Fatalf("hugo plugin publish exit=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
		var pubRes plugincli.PublishResult
		if err := json.Unmarshal([]byte(stdout), &pubRes); err != nil {
			t.Fatalf("parse publish json: %v (raw=%q)", err, stdout)
		}
		if pubRes.Name != "demo" || pubRes.Version != "0.1.0" || pubRes.PublisherID != "pub_01ACME" {
			t.Fatalf("unexpected publish result: %+v", pubRes)
		}
		mu.Lock()
		gotCalls, gotVerified, gotName, gotVer := publishCalls, verifiedSig, publishedName, publishedVer
		mu.Unlock()
		if gotCalls != 1 || !gotVerified || gotName != "demo" || gotVer != "0.1.0" {
			t.Fatalf("server state mismatch: calls=%d verified=%t name=%q ver=%q", gotCalls, gotVerified, gotName, gotVer)
		}

		// 4. Auth refusal scrubs email from stderr.
		_, stderr, code = runHugo(t, bin, workDir, dataDir,
			"--cloud", srv.URL, "--token", "wrong-token",
			"plugin", "publish",
		)
		if code == 0 {
			t.Fatalf("expected auth refusal to fail")
		}
		if strings.Contains(stderr, "owner@acme.test") {
			t.Fatalf("auth refusal stderr leaked email address: %q", stderr)
		}

		// 5. Tampered explicit --sig fails closed without uploading.
		tamperedSig := filepath.Join(workDir, "bad-pub.sig")
		badSig := make([]byte, ed25519.SignatureSize)
		badSig[0] = 0x55
		if err := install.WriteSignatureFile(tamperedSig, install.SignatureEnvelope{
			Version:   install.SignatureEnvelopeVersion,
			Algorithm: install.SignatureAlgorithmEd25519,
			Digest:    pubRes.Digest,
			Signature: base64.StdEncoding.EncodeToString(badSig),
			KeyID:     keyRes.KeyID,
		}); err != nil {
			t.Fatalf("write bad sig: %v", err)
		}
		_, stderr, code = runHugo(t, bin, workDir, dataDir,
			"--cloud", srv.URL, "--token", "pub-secret-tok-123",
			"plugin", "publish", "--sig", tamperedSig,
		)
		if code == 0 {
			t.Fatalf("expected tampered --sig publish to fail")
		}
		if !strings.Contains(stderr, install.CodeBadSignature) {
			t.Fatalf("expected %q in stderr, got %q", install.CodeBadSignature, stderr)
		}
	})
}

// TestAC3_InstallAndSecurityAndTelemetryContracts verifies AC-3:
// clean hermetic execution covering `install` across local archive/dir,
// registry, and GitHub URLs, consent enforcement, G-024 zero-arg-echo error
// hygiene, invalid scaffold rejection, and structured `plg.plg_cli` telemetry.
func TestAC3_InstallAndSecurityAndTelemetryContracts(t *testing.T) {
	t.Run("install_local_registry_and_github_sources", func(t *testing.T) {
		ctx := context.Background()
		workDir := t.TempDir()
		secrets := newMemSecrets()

		var logBuf bytes.Buffer
		logger := telemetry.NewLogger("hugo-plugin-test",
			telemetry.WithLogOutput(&logBuf),
			telemetry.WithDisableOTelLogBridge(),
		)

		svc := &plugincli.Service{
			Secrets:   secrets,
			Logger:    logger,
			AccountID: "acc_acme",
			BotID:     "bot_atlas",
			RunID:     "run_01",
			Actor:     "owner@acme.test",
		}

		// Create and pack a local plugin first.
		pluginDir := filepath.Join(workDir, "demo")
		if _, err := svc.Init(ctx, plugincli.ScaffoldOptions{Name: "demo", Dir: pluginDir}); err != nil {
			t.Fatalf("Init: %v", err)
		}
		packRes, err := svc.Pack(ctx, plugincli.PackOptions{Path: pluginDir, OutDir: workDir})
		if err != nil {
			t.Fatalf("Pack: %v", err)
		}

		var (
			mu            sync.Mutex
			receivedCalls []map[string]any
		)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/v1/registry/plugins/acme/acme-crm":
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"name":         "acme-crm",
					"publisher_id": "acme",
					"description":  "Acme CRM plugin",
					"listing":      "public",
				})
			case r.Method == http.MethodPost && r.URL.Path == "/api/v1/plugins/install":
				if strings.TrimSpace(r.Header.Get("Idempotency-Key")) == "" {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				mu.Lock()
				receivedCalls = append(receivedCalls, body)
				mu.Unlock()
				name, _ := body["name"].(string)
				if name == "" {
					name, _ = body["repo"].(string)
				}
				ver, _ := body["version"].(string)
				if ver == "" {
					ver = "0.1.0"
				}
				digest, _ := body["digest"].(string)
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"name":         name,
					"version":      ver,
					"digest":       digest,
					"signature_ok": true,
				})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()
		client := newTestAPIClient(t, srv, "tok-install-secret-999")

		// 1. Consent required when neither --yes nor interactive confirmation accepts.
		var promptOut bytes.Buffer
		_, err = svc.Install(ctx, client, plugincli.InstallOptions{
			Source:     packRes.ArchivePath,
			ConfirmIn:  strings.NewReader("n\n"),
			ConfirmOut: &promptOut,
		})
		if !errors.Is(err, install.ErrConsentRequired) {
			t.Fatalf("declined consent err = %v, want ErrConsentRequired", err)
		}
		if !strings.Contains(promptOut.String(), "Install card:") {
			t.Fatalf("expected install card preview on promptOut, got %q", promptOut.String())
		}

		// 2. Local `.hugoplugin` archive with `--yes`.
		localRes, err := svc.Install(ctx, client, plugincli.InstallOptions{
			Source: packRes.ArchivePath,
			Yes:    true,
		})
		if err != nil {
			t.Fatalf("install local archive: %v", err)
		}
		if localRes.Source != plugincli.InstallSourceLocal || localRes.Name != "demo" || !localRes.SignatureOK {
			t.Fatalf("unexpected local install result: %+v", localRes)
		}

		// 3. Local folder with interactive `"y\n"` confirmation.
		dirRes, err := svc.Install(ctx, client, plugincli.InstallOptions{
			Source:     pluginDir,
			ConfirmIn:  strings.NewReader("y\n"),
			ConfirmOut: &bytes.Buffer{},
		})
		if err != nil {
			t.Fatalf("install local dir: %v", err)
		}
		if dirRes.Source != plugincli.InstallSourceLocal || dirRes.Name != "demo" {
			t.Fatalf("unexpected local dir install result: %+v", dirRes)
		}

		// 4. Registry plugin with publisher namespace and SemVer pin.
		regRes, err := svc.Install(ctx, client, plugincli.InstallOptions{
			Source: "acme/acme-crm@1.4.0",
			Yes:    true,
		})
		if err != nil {
			t.Fatalf("install registry plugin: %v", err)
		}
		if regRes.Source != plugincli.InstallSourceRegistry || regRes.Version != "1.4.0" {
			t.Fatalf("unexpected registry install result: %+v", regRes)
		}

		// 5. GitHub HTTPS URL.
		ghRes, err := svc.Install(ctx, client, plugincli.InstallOptions{
			Source: "https://github.com/acme/acme-crm/tree/main/plugin",
			Yes:    true,
		})
		if err != nil {
			t.Fatalf("install github plugin: %v", err)
		}
		if ghRes.Source != plugincli.InstallSourceGitHub || ghRes.Name != "acme-crm" {
			t.Fatalf("unexpected github install result: %+v", ghRes)
		}

		// 6. Unsafe GitHub URLs rejected before any API call.
		for _, badURL := range []string{
			"http://github.com/acme/acme-crm",
			"https://user:pass@github.com/acme/acme-crm",
			"https://github.com/acme/acme-crm/tree/main/../etc",
		} {
			if _, err := svc.Install(ctx, client, plugincli.InstallOptions{Source: badURL, Yes: true}); err == nil {
				t.Fatalf("expected unsafe GitHub URL %q to be rejected", badURL)
			}
		}

		mu.Lock()
		callCount := len(receivedCalls)
		mu.Unlock()
		if callCount != 4 {
			t.Fatalf("expected 4 install API calls, got %d", callCount)
		}

		// Verify structured plg.plg_cli telemetry events and zero secret leakage.
		rawLogs := logBuf.String()
		if !strings.Contains(rawLogs, `"msg":"plg.plg_cli"`) {
			t.Fatalf("expected plg.plg_cli log events, got %q", rawLogs)
		}
		for _, field := range []string{`"account_id":"acc_acme"`, `"bot_id":"bot_atlas"`, `"run_id":"run_01"`, `"outcome":"install_ok"`} {
			if !strings.Contains(rawLogs, field) {
				t.Fatalf("expected telemetry field %s in logs: %s", field, rawLogs)
			}
		}
		for _, forbidden := range []string{"PRIVATE KEY", "tok-install-secret-999"} {
			if strings.Contains(rawLogs, forbidden) {
				t.Fatalf("telemetry logs leaked secret %q: %s", forbidden, rawLogs)
			}
		}
	})

	t.Run("g024_plugin_subcommands_never_echo_raw_args_on_usage_error", func(t *testing.T) {
		bin := buildHugoBinary(t)
		workDir := t.TempDir()
		dataDir := t.TempDir()
		const sentinel = "hugo_plugin_secret_sentinel_9f8e7d6c"

		cases := [][]string{
			{"plugin", sentinel},
			{"plugin", "--" + sentinel},
			{"plugin", "init"},
			{"plugin", "init", "a", "b", sentinel},
			{"plugin", "init", "--" + sentinel},
			{"plugin", "validate", "a", sentinel},
			{"plugin", "validate", "--" + sentinel},
			{"plugin", "pack", "a", sentinel},
			{"plugin", "pack", "--" + sentinel},
			{"plugin", "publish", "a", sentinel},
			{"plugin", "publish", "--" + sentinel},
			{"plugin", "install"},
			{"plugin", "install", "a", sentinel},
			{"plugin", "install", "--" + sentinel},
			{"plugin", "key", sentinel},
			{"plugin", "key", "--" + sentinel},
			{"plugin", "key", "add", sentinel},
			{"plugin", "key", "add", "--" + sentinel},
		}
		for _, args := range cases {
			stdout, stderr, code := runHugo(t, bin, workDir, dataDir, args...)
			if code != 2 {
				t.Fatalf("args=%v exit=%d, want 2; stdout=%q stderr=%q", args, code, stdout, stderr)
			}
			if strings.Contains(stdout, sentinel) || strings.Contains(stderr, sentinel) {
				t.Fatalf("args=%v echoed sentinel secret! stdout=%q stderr=%q", args, stdout, stderr)
			}
		}
	})

	t.Run("scaffold_rejects_invalid_names_and_placeholders", func(t *testing.T) {
		workDir := t.TempDir()
		badNames := []string{"", "UPPER", "../escape", "bad..name", "${PLUGIN_NAME}", "-leading"}
		for _, name := range badNames {
			if _, err := plugincli.Scaffold(plugincli.ScaffoldOptions{Name: name, Dir: filepath.Join(workDir, "out")}); err == nil {
				t.Fatalf("expected Scaffold to reject invalid name %q", name)
			}
		}
		if _, err := plugincli.Scaffold(plugincli.ScaffoldOptions{
			Name:        "valid-name",
			Dir:         filepath.Join(workDir, "p1"),
			Description: "uses ${SECRET_TOKEN}",
		}); !errors.Is(err, bundle.ErrPlaceholderRejected) {
			t.Fatalf("expected ErrPlaceholderRejected for placeholder description, got %v", err)
		}
	})

	t.Run("cli_binary_install_and_opt_in_skill_scripts_consent", func(t *testing.T) {
		bin := buildHugoBinary(t)
		workDir := t.TempDir()
		dataDir := t.TempDir()

		if _, stderr, code := runHugo(t, bin, workDir, dataDir, "plugin", "init", "demo"); code != 0 {
			t.Fatalf("init failed: %q", stderr)
		}
		if _, stderr, code := runHugo(t, bin, workDir, dataDir, "plugin", "pack"); code != 0 {
			t.Fatalf("pack failed: %q", stderr)
		}
		archivePath := filepath.Join(workDir, "demo-0.1.0.hugoplugin")

		var lastConsent map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/api/v1/plugins/install" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if c, ok := body["consent"].(map[string]any); ok {
				lastConsent = c
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name":         "demo",
				"version":      "0.1.0",
				"digest":       body["digest"],
				"signature_ok": true,
			})
		}))
		defer srv.Close()

		stdout, stderr, code := runHugo(t, bin, workDir, dataDir,
			"--cloud", srv.URL, "--token", "tok-123", "--json",
			"plugin", "install", archivePath, "--yes",
		)
		if code != 0 {
			t.Fatalf("hugo plugin install exit=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
		if lastConsent == nil || lastConsent["accepted"] != true {
			t.Fatalf("expected accepted consent payload, got %+v", lastConsent)
		}
		if _, hasScripts := lastConsent["skill_scripts"]; hasScripts {
			t.Fatalf("skill_scripts must stay omitted unless --approve-scripts is passed: %+v", lastConsent)
		}
	})
}

package dev

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testSigningKeyHex(t *testing.T) (string, ed25519.PrivateKey) {
	t.Helper()
	seed := make([]byte, ed25519.SeedSize)
	if _, err := rand.Read(seed); err != nil {
		t.Fatalf("generate seed: %v", err)
	}
	return hex.EncodeToString(seed), ed25519.NewKeyFromSeed(seed)
}

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	root := filepath.Clean(filepath.Join(wd, "..", "..", ".."))
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("expected go.mod at repo root %s: %v", root, err)
	}
	return root
}

func TestAC1_MintTokenForSeededPersonaAndVerifyClaims(t *testing.T) {
	keyHex, priv := testSigningKeyHex(t)
	pub := priv.Public().(ed25519.PublicKey)

	var stdout, stderr bytes.Buffer
	env := map[string]string{
		envHugoEnv:           "local",
		envHugoBaseURL:       "https://hugo.localtest.me",
		envSessionSigningKey: keyHex,
	}

	code := RunToken(context.Background(), []string{"--user", "owner@acme.test"}, &stdout, &stderr, env)
	if code != 0 {
		t.Fatalf("RunToken exit code = %d, want 0; stderr=%q", code, stderr.String())
	}
	if stderr.Len() != 0 {
		t.Errorf("unexpected stderr: %q", stderr.String())
	}

	token := strings.TrimSpace(stdout.String())
	if token == "" {
		t.Fatalf("stdout token is empty")
	}
	if strings.Count(token, ".") != 2 {
		t.Fatalf("token %q does not have 3 JWT segments", token)
	}

	hdr, claims, err := VerifyToken(token, pub, time.Now().UTC())
	if err != nil {
		t.Fatalf("VerifyToken failed: %v", err)
	}

	if hdr.Alg != "EdDSA" {
		t.Errorf("header.alg = %q, want EdDSA", hdr.Alg)
	}
	if hdr.Typ != "JWT" {
		t.Errorf("header.typ = %q, want JWT", hdr.Typ)
	}
	if wantKid := KeyID(pub); hdr.Kid != wantKid {
		t.Errorf("header.kid = %q, want %q", hdr.Kid, wantKid)
	}

	if claims.Issuer != DefaultIssuer {
		t.Errorf("claims.iss = %q, want %q", claims.Issuer, DefaultIssuer)
	}
	if claims.Audience != DefaultAudience {
		t.Errorf("claims.aud = %q, want %q", claims.Audience, DefaultAudience)
	}
	if claims.Subject != "user:owner@acme.test" {
		t.Errorf("claims.sub = %q, want %q", claims.Subject, "user:owner@acme.test")
	}
	if claims.Email != "owner@acme.test" {
		t.Errorf("claims.email = %q, want %q", claims.Email, "owner@acme.test")
	}
	if claims.Account != "acme" {
		t.Errorf("claims.account = %q, want acme", claims.Account)
	}
	if claims.Acct != "acme" {
		t.Errorf("claims.acct = %q, want acme", claims.Acct)
	}
	if !strings.HasPrefix(claims.Session, "dev_sid_") {
		t.Errorf("claims.sid = %q, want prefix dev_sid_", claims.Session)
	}
	if claims.Env != "local" {
		t.Errorf("claims.env = %q, want local", claims.Env)
	}
	if claims.TokenUse != TokenUseTestSession {
		t.Errorf("claims.token_use = %q, want %q", claims.TokenUse, TokenUseTestSession)
	}
	if diff := claims.Expires - claims.IssuedAt; diff != 900 {
		t.Errorf("exp - iat = %d, want 900 (15m)", diff)
	}

	t.Run("custom_account_and_ttl_for_cross_tenant_persona", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		c := RunToken(context.Background(), []string{
			"--user", "OWNER@GLOBEX.TEST",
			"--account", "globex",
			"--ttl", "5m",
		}, &out, &errBuf, env)
		if c != 0 {
			t.Fatalf("RunToken exit = %d, want 0; stderr=%q", c, errBuf.String())
		}
		_, cl, err := VerifyToken(out.String(), pub, time.Now().UTC())
		if err != nil {
			t.Fatalf("VerifyToken failed: %v", err)
		}
		if cl.Email != "owner@globex.test" {
			t.Errorf("email = %q, want owner@globex.test", cl.Email)
		}
		if cl.Subject != "user:owner@globex.test" {
			t.Errorf("sub = %q, want user:owner@globex.test", cl.Subject)
		}
		if cl.Account != "globex" || cl.Acct != "globex" {
			t.Errorf("account/acct = %q/%q, want globex/globex", cl.Account, cl.Acct)
		}
		if diff := cl.Expires - cl.IssuedAt; diff != 300 {
			t.Errorf("exp - iat = %d, want 300 (5m)", diff)
		}
	})

	t.Run("key_encodings_and_dotenv_fallback", func(t *testing.T) {
		// 128-char hex full Ed25519 private key.
		fullHex := hex.EncodeToString(priv)
		gotPriv, err := ParseSigningKey(fullHex)
		if err != nil || !gotPriv.Equal(priv) {
			t.Fatalf("ParseSigningKey(fullHex) err=%v, equal=%v", err, gotPriv.Equal(priv))
		}

		// PKCS#8 PEM encoding.
		der, err := x509.MarshalPKCS8PrivateKey(priv)
		if err != nil {
			t.Fatalf("marshal pkcs8: %v", err)
		}
		pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
		gotPEM, err := ParseSigningKey(string(pemBytes))
		if err != nil || !gotPEM.Equal(priv) {
			t.Fatalf("ParseSigningKey(PEM) err=%v, equal=%v", err, gotPEM.Equal(priv))
		}

		// RawURL base64 seed.
		b64Seed := base64.RawURLEncoding.EncodeToString(priv.Seed())
		gotB64, err := ParseSigningKey(b64Seed)
		if err != nil || !gotB64.Equal(priv) {
			t.Fatalf("ParseSigningKey(base64) err=%v, equal=%v", err, gotB64.Equal(priv))
		}

		// Padded URL-safe base64 seed containing both '-' and '_' characters and '=' padding.
		urlSeed := []byte{
			0xfb, 0xff, 0xfe, 0xfb, 0xff, 0xfe, 0x01, 0x02,
			0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a,
			0x0b, 0x0c, 0x0d, 0x0e, 0x0f, 0x10, 0x11, 0x12,
			0x13, 0x14, 0x15, 0x16, 0x17, 0x18, 0x19, 0x1a,
		}
		paddedURLB64 := base64.URLEncoding.EncodeToString(urlSeed)
		if !strings.Contains(paddedURLB64, "-") || !strings.Contains(paddedURLB64, "_") || !strings.HasSuffix(paddedURLB64, "=") {
			t.Fatalf("expected padded URL-safe base64 with '-' and '_', got %q", paddedURLB64)
		}
		wantURLPriv := ed25519.NewKeyFromSeed(urlSeed)
		gotURLB64, err := ParseSigningKey(paddedURLB64)
		if err != nil || !gotURLB64.Equal(wantURLPriv) {
			t.Fatalf("ParseSigningKey(padded base64.URLEncoding) err=%v, equal=%v", err, gotURLB64.Equal(wantURLPriv))
		}

		// config/local.env fallback for both SESSION_SIGNING_KEY and HUGO_BASE_URL when absent from env.
		tmpDir := t.TempDir()
		cfgDir := filepath.Join(tmpDir, "config")
		if err := os.MkdirAll(cfgDir, 0o755); err != nil {
			t.Fatalf("mkdir config: %v", err)
		}
		const customBaseURL = "https://dev.hugo.localtest.me"
		envContent := "HUGO_ENV=local\nHUGO_BASE_URL=" + customBaseURL + "/\nSESSION_SIGNING_KEY=" + keyHex + "\n"
		if err := os.WriteFile(filepath.Join(cfgDir, "local.env"), []byte(envContent), 0o600); err != nil {
			t.Fatalf("write local.env: %v", err)
		}
		tok, err := MintToken(MintOptions{
			User:    "admin@acme.test",
			Account: "acme",
			Env:     "local",
			WorkDir: tmpDir,
		})
		if err != nil {
			t.Fatalf("MintToken from local.env failed: %v", err)
		}
		_, envClaims, err := VerifyToken(tok, pub, time.Now().UTC())
		if err != nil {
			t.Fatalf("VerifyToken for local.env key failed: %v", err)
		}
		if envClaims.Issuer != customBaseURL {
			t.Errorf("claims.iss from local.env = %q, want %q", envClaims.Issuer, customBaseURL)
		}

		// Explicit Issuer overrides HUGO_BASE_URL in config/local.env.
		overrideTok, err := MintToken(MintOptions{
			User:    "admin@acme.test",
			Account: "acme",
			Env:     "local",
			Issuer:  "https://override.hugo.test/",
			WorkDir: tmpDir,
		})
		if err != nil {
			t.Fatalf("MintToken with explicit issuer failed: %v", err)
		}
		_, overrideClaims, err := VerifyToken(overrideTok, pub, time.Now().UTC())
		if err != nil {
			t.Fatalf("VerifyToken for override issuer failed: %v", err)
		}
		if overrideClaims.Issuer != "https://override.hugo.test" {
			t.Errorf("claims.iss override = %q, want %q", overrideClaims.Issuer, "https://override.hugo.test")
		}

		// Placeholder __GENERATE_HEX32__ falls back to DefaultLocalSigningKey.
		placeholderDir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(placeholderDir, "config"), 0o755); err != nil {
			t.Fatalf("mkdir placeholder config: %v", err)
		}
		if err := os.WriteFile(filepath.Join(placeholderDir, "config", "local.env"), []byte("SESSION_SIGNING_KEY=__GENERATE_HEX32__\n"), 0o600); err != nil {
			t.Fatalf("write placeholder local.env: %v", err)
		}
		fallbackTok, err := MintToken(MintOptions{
			User:    "member@acme.test",
			Account: "acme",
			Env:     "local",
			WorkDir: placeholderDir,
		})
		if err != nil {
			t.Fatalf("MintToken fallback failed: %v", err)
		}
		defaultPub := DefaultLocalSigningKey().Public().(ed25519.PublicKey)
		if _, _, err := VerifyToken(fallbackTok, defaultPub, time.Now().UTC()); err != nil {
			t.Fatalf("VerifyToken with DefaultLocalSigningKey failed: %v", err)
		}
	})
}

func TestAC2_RefusesDisallowedEnvironmentsWithoutPrintingToken(t *testing.T) {
	keyHex, _ := testSigningKeyHex(t)
	disallowed := []string{"prod", "PROD", "production", "staging", "qa", "uat", "preview", "unknown"}

	for _, envName := range disallowed {
		t.Run("env_"+envName, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			env := map[string]string{
				envHugoEnv:           envName,
				envSessionSigningKey: keyHex,
			}

			code := RunToken(context.Background(), []string{"--user", "owner@acme.test"}, &stdout, &stderr, env)
			if code != 1 {
				t.Fatalf("RunToken(HUGO_ENV=%s) exit = %d, want 1", envName, code)
			}
			if stdout.Len() != 0 {
				t.Errorf("RunToken(HUGO_ENV=%s) wrote to stdout: %q", envName, stdout.String())
			}

			combined := stdout.String() + stderr.String()
			if strings.Contains(combined, "eyJ") {
				t.Errorf("RunToken(HUGO_ENV=%s) leaked JWT prefix in output: %q", envName, combined)
			}
			if strings.Contains(combined, "owner@acme.test") {
				t.Errorf("RunToken(HUGO_ENV=%s) leaked email on refusal: %q", envName, combined)
			}
			if strings.Contains(combined, keyHex) {
				t.Errorf("RunToken(HUGO_ENV=%s) leaked signing key on refusal", envName)
			}
			if !strings.Contains(stderr.String(), "refused") {
				t.Errorf("RunToken(HUGO_ENV=%s) stderr = %q, want refusal message", envName, stderr.String())
			}

			_, err := MintToken(MintOptions{
				User:       "owner@acme.test",
				Account:    "acme",
				Env:        envName,
				SigningKey: keyHex,
			})
			if !errors.Is(err, ErrEnvRefused) {
				t.Errorf("MintToken(Env=%s) err = %v, want ErrEnvRefused", envName, err)
			}
		})
	}
}

func TestAC3_AllowedEnvsTTLValidationAndCLIContract(t *testing.T) {
	keyHex, priv := testSigningKeyHex(t)
	pub := priv.Public().(ed25519.PublicKey)

	t.Run("allowed_envs_including_unset_default", func(t *testing.T) {
		cases := []struct {
			name    string
			rawEnv  string
			hasKey  bool
			wantEnv string
		}{
			{name: "unset_defaults_to_local", hasKey: false, wantEnv: "local"},
			{name: "empty_defaults_to_local", rawEnv: "", hasKey: true, wantEnv: "local"},
			{name: "local", rawEnv: "local", hasKey: true, wantEnv: "local"},
			{name: "ci", rawEnv: "ci", hasKey: true, wantEnv: "ci"},
			{name: "dev", rawEnv: "dev", hasKey: true, wantEnv: "dev"},
			{name: "CI_uppercase", rawEnv: "CI", hasKey: true, wantEnv: "ci"},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				env := map[string]string{envSessionSigningKey: keyHex}
				if tc.hasKey {
					env[envHugoEnv] = tc.rawEnv
				}
				var stdout, stderr bytes.Buffer
				code := RunToken(context.Background(), []string{"--user", "viewer@acme.test"}, &stdout, &stderr, env)
				if code != 0 {
					t.Fatalf("RunToken exit = %d, want 0; stderr=%q", code, stderr.String())
				}
				_, claims, err := VerifyToken(stdout.String(), pub, time.Now().UTC())
				if err != nil {
					t.Fatalf("VerifyToken failed: %v", err)
				}
				if claims.Env != tc.wantEnv {
					t.Errorf("claims.env = %q, want %q", claims.Env, tc.wantEnv)
				}
			})
		}
	})

	t.Run("flag_and_input_validation", func(t *testing.T) {
		env := map[string]string{
			envHugoEnv:           "ci",
			envSessionSigningKey: keyHex,
		}
		badArgSets := [][]string{
			{},
			{"--account", "acme"},
			{"--user", "not-an-email"},
			{"--user", "owner@acme.test", "--ttl", "0s"},
			{"--user", "owner@acme.test", "--ttl", "-5m"},
			{"--user", "owner@acme.test", "--ttl", "500ms"},
			{"--user", "owner@acme.test", "--ttl", "25h"},
			{"--user", "owner@acme.test", "--ttl", "invalid"},
			{"--user", "owner@acme.test", "--account", "bad account"},
			{"--user", "owner@acme.test", "extra-arg"},
		}
		for _, args := range badArgSets {
			var stdout, stderr bytes.Buffer
			code := RunToken(context.Background(), args, &stdout, &stderr, env)
			if code == 0 {
				t.Errorf("RunToken(%v) exited 0, want non-zero", args)
			}
			if stdout.Len() != 0 {
				t.Errorf("RunToken(%v) wrote to stdout: %q", args, stdout.String())
			}
			if strings.Contains(stderr.String(), "eyJ") {
				t.Errorf("RunToken(%v) leaked token on stderr: %q", args, stderr.String())
			}
		}
	})

	t.Run("cancelled_context_returns_error", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		var stdout, stderr bytes.Buffer
		code := RunToken(ctx, []string{"--user", "owner@acme.test"}, &stdout, &stderr, map[string]string{
			envHugoEnv:           "local",
			envSessionSigningKey: keyHex,
		})
		if code != 1 {
			t.Fatalf("RunToken(cancelled) exit = %d, want 1", code)
		}
		if stdout.Len() != 0 {
			t.Errorf("stdout = %q, want empty", stdout.String())
		}
	})

	t.Run("verify_rejects_expired_wrong_key_and_tampered_token", func(t *testing.T) {
		fixedNow := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
		tok, err := MintToken(MintOptions{
			User:       "owner@acme.test",
			Account:    "acme",
			TTL:        5 * time.Minute,
			Env:        "ci",
			SigningKey: keyHex,
			Now:        func() time.Time { return fixedNow },
		})
		if err != nil {
			t.Fatalf("MintToken: %v", err)
		}

		// Valid at t+4m59s.
		if _, _, err := VerifyToken(tok, pub, fixedNow.Add(4*time.Minute+59*time.Second)); err != nil {
			t.Fatalf("expected valid token before expiry: %v", err)
		}
		// Expired at t+5m.
		if _, _, err := VerifyToken(tok, pub, fixedNow.Add(5*time.Minute)); !errors.Is(err, ErrExpiredToken) {
			t.Errorf("expected ErrExpiredToken at expiry, got %v", err)
		}

		// Wrong public key.
		_, otherPriv := testSigningKeyHex(t)
		if _, _, err := VerifyToken(tok, otherPriv.Public().(ed25519.PublicKey), fixedNow); !errors.Is(err, ErrInvalidToken) {
			t.Errorf("expected ErrInvalidToken for wrong key, got %v", err)
		}

		// Nil or wrong-length public keys must return ErrInvalidKey without panicking.
		for _, badPub := range []ed25519.PublicKey{
			nil,
			{},
			make(ed25519.PublicKey, ed25519.PublicKeySize-1),
			make(ed25519.PublicKey, ed25519.PublicKeySize+1),
		} {
			if _, _, err := VerifyToken(tok, badPub, fixedNow); !errors.Is(err, ErrInvalidKey) {
				t.Errorf("VerifyToken(len=%d) err = %v, want ErrInvalidKey", len(badPub), err)
			}
		}

		// Tampered payload.
		parts := strings.Split(tok, ".")
		tamperedClaims := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"user:evil@acme.test","exp":9999999999}`))
		tampered := parts[0] + "." + tamperedClaims + "." + parts[2]
		if _, _, err := VerifyToken(tampered, pub, fixedNow); !errors.Is(err, ErrInvalidToken) {
			t.Errorf("expected ErrInvalidToken for tampered payload, got %v", err)
		}
	})

	t.Run("compiled_hugo_binary_version_and_dev_token", func(t *testing.T) {
		root := repoRoot(t)
		goBin := os.Getenv("GO")
		if goBin == "" {
			goBin = "go"
		}

		makeCmd := exec.Command("make", "--no-print-directory", "version")
		makeCmd.Dir = root
		wantVersionBytes, err := makeCmd.CombinedOutput()
		if err != nil {
			t.Fatalf("make version failed: %v\n%s", err, wantVersionBytes)
		}
		wantVersion := strings.TrimSpace(string(wantVersionBytes))

		ldCmd := exec.Command(filepath.Join(root, "scripts", "buildinfo.sh"), "--ldflags")
		ldCmd.Dir = root
		ldBytes, err := ldCmd.CombinedOutput()
		if err != nil {
			t.Fatalf("scripts/buildinfo.sh --ldflags failed: %v\n%s", err, ldBytes)
		}

		binPath := filepath.Join(t.TempDir(), "hugo")
		buildCmd := exec.Command(goBin, "build", "-trimpath", "-ldflags", strings.TrimSpace(string(ldBytes)), "-o", binPath, "./cmd/hugo")
		buildCmd.Dir = root
		if out, err := buildCmd.CombinedOutput(); err != nil {
			t.Fatalf("go build ./cmd/hugo failed: %v\n%s", err, out)
		}

		for _, verArg := range []string{"--version", "version"} {
			verCmd := exec.Command(binPath, verArg)
			verOut, err := verCmd.CombinedOutput()
			if err != nil {
				t.Fatalf("hugo %s failed: %v\n%s", verArg, err, verOut)
			}
			if got := strings.TrimSpace(string(verOut)); got != wantVersion {
				t.Errorf("hugo %s = %q, want %q", verArg, got, wantVersion)
			}
		}

		// Mint via compiled binary in local env.
		mintCmd := exec.Command(binPath, "dev", "token", "--user", "owner@acme.test", "--account", "acme", "--ttl", "15m")
		mintCmd.Env = append(os.Environ(), "HUGO_ENV=local", "SESSION_SIGNING_KEY="+keyHex)
		var mintOut, mintErr bytes.Buffer
		mintCmd.Stdout = &mintOut
		mintCmd.Stderr = &mintErr
		if err := mintCmd.Run(); err != nil {
			t.Fatalf("hugo dev token failed: %v; stderr=%q", err, mintErr.String())
		}
		_, cl, err := VerifyToken(mintOut.String(), pub, time.Now().UTC())
		if err != nil {
			t.Fatalf("VerifyToken on compiled CLI output failed: %v", err)
		}
		if cl.Email != "owner@acme.test" || cl.Account != "acme" || cl.Expires-cl.IssuedAt != 900 {
			t.Errorf("unexpected claims from compiled CLI: %+v", cl)
		}

		// Refuse via compiled binary in prod env.
		prodCmd := exec.Command(binPath, "dev", "token", "--user", "owner@acme.test")
		prodCmd.Env = append(os.Environ(), "HUGO_ENV=prod", "SESSION_SIGNING_KEY="+keyHex)
		var prodOut, prodErr bytes.Buffer
		prodCmd.Stdout = &prodOut
		prodCmd.Stderr = &prodErr
		err = prodCmd.Run()
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
			t.Fatalf("hugo dev token in prod: err=%v, want exit code 1", err)
		}
		if prodOut.Len() != 0 || strings.Contains(prodErr.String(), "eyJ") || strings.Contains(prodErr.String(), "owner@acme.test") {
			t.Errorf("prod refusal leaked data: stdout=%q stderr=%q", prodOut.String(), prodErr.String())
		}
	})
}

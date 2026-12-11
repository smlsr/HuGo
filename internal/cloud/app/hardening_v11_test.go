package app

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io/fs"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
)

func TestBugbotV11ConfigDotenvBoolsAndRedis(t *testing.T) {
	ctx := context.Background()
	writeEnv := func(t *testing.T, content string) string {
		t.Helper()
		p := filepath.Join(t.TempDir(), "x.env")
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	t.Run("v11_1_dotenv_errors_never_echo_paths_keys_or_lines", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "eyJhbGciOiJIUzI1NiJ9DotenvPathTok.env")
		cases := []struct {
			name, path string
			leak       string
			sentinel   error
		}{
			{"secret_shaped_key", writeEnv(t, "sk_live_DotenvKeyTok=\"unterminated\n"), "DotenvKeyTok", ports.ErrInvalidInput},
			{"pasted_dsn_line", writeEnv(t, "OK=1\npostgres://u:DotenvLineTok@h/db\n"), "DotenvLineTok", ports.ErrInvalidInput},
			{"token_path", missing, "DotenvPathTok", fs.ErrNotExist},
		}
		for _, tc := range cases {
			_, _, cfgErr := LoadConfigWithOptions(ctx, ConfigFlags{Role: "api", EnvFile: tc.path}, mapLookup(nil))
			_, dbErr := ResolveDatabaseURL(ctx, mapLookup(nil), "", tc.path)
			for fn, err := range map[string]error{"LoadConfigWithOptions": cfgErr, "ResolveDatabaseURL": dbErr} {
				if err == nil {
					t.Fatalf("%s %s: want error", tc.name, fn)
				}
				if strings.Contains(err.Error(), tc.leak) || strings.Contains(err.Error(), "eyJ") {
					t.Errorf("%s %s leaked: %q", tc.name, fn, err)
				}
				if !errors.Is(err, tc.sentinel) {
					t.Errorf("%s %s: %q does not wrap %v", tc.name, fn, err, tc.sentinel)
				}
			}
		}
		_, err := ResolveDatabaseURL(ctx, mapLookup(nil), "", writeEnv(t, "OK=1\nno_equals_here\n"))
		if err == nil || err.Error() != "env file: invalid line 2" {
			t.Errorf("malformed line error = %v, want fixed text naming line 2", err)
		}
	})

	t.Run("v11_1_malformed_booleans_fail_closed", func(t *testing.T) {
		for _, key := range []string{"HEALTH_PUBLIC_DETAIL", "SEED_DEMO", "OTEL_EXPORTER_OTLP_INSECURE"} {
			_, _, err := LoadConfigWithOptions(ctx, ConfigFlags{Role: "hub"}, mapLookup(map[string]string{"HUGO_ENV": "local", key: "yesBoolTok"}))
			if err == nil || !strings.Contains(err.Error(), key) || strings.Contains(err.Error(), "yesBoolTok") {
				t.Errorf("%s=yesBoolTok: err = %v, want key-only refusal", key, err)
			}
			cfg, _, err := LoadConfigWithOptions(ctx, ConfigFlags{Role: "hub"}, mapLookup(map[string]string{"HUGO_ENV": "local", key: "false"}))
			if err != nil {
				t.Fatalf("%s=false: %v", key, err)
			}
			switch key {
			case "HEALTH_PUBLIC_DETAIL":
				if cfg.HealthPublicDetail {
					t.Errorf("HEALTH_PUBLIC_DETAIL=false ignored")
				}
			case "SEED_DEMO":
				if cfg.SeedDemo {
					t.Errorf("SEED_DEMO=false ignored")
				}
			case "OTEL_EXPORTER_OTLP_INSECURE":
				if cfg.OTLPInsecure == nil || *cfg.OTLPInsecure {
					t.Errorf("OTEL_EXPORTER_OTLP_INSECURE=false ignored")
				}
			}
		}
	})

	t.Run("v11_1_process_redis_env_beats_dotenv", func(t *testing.T) {
		envFile := writeEnv(t, "REDIS_URL=redis://dotenv-redis:6379/0\nREDIS_CA_CERT=dotenv-ca\n")
		cfg, _, err := LoadConfigWithOptions(ctx, ConfigFlags{Role: "hub", EnvFile: envFile}, mapLookup(map[string]string{
			"HUGO_ENV": "local", "REDIS_HOST": "10.9.8.7", "REDIS_CA_PEM": "process-ca",
		}))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.RedisURL != "rediss://10.9.8.7:6379/0" {
			t.Errorf("RedisURL = %q, want process REDIS_HOST over dotenv REDIS_URL, as rediss:// because a CA is set", cfg.RedisURL)
		}
		if cfg.RedisTLSCAPEM != "process-ca" {
			t.Errorf("RedisTLSCAPEM = %q, want process REDIS_CA_PEM over dotenv REDIS_CA_CERT", cfg.RedisTLSCAPEM)
		}
	})

	t.Run("v11_1_synthesized_redis_url_uses_tls_when_configured", func(t *testing.T) {
		caFile := writeEnv(t, "x")
		for _, tc := range []struct {
			env  map[string]string
			want string
		}{
			{map[string]string{"REDIS_HOST": "r.internal"}, "redis://r.internal:6379/0"},
			{map[string]string{"REDIS_HOST": "r.internal", "REDIS_TLS_CA_FILE": caFile}, "rediss://r.internal:6379/0"},
			{map[string]string{"REDIS_HOST": "r.internal", "REDIS_CA_PEM": "pem"}, "rediss://r.internal:6379/0"},
			{map[string]string{"REDIS_HOST": "r.internal", "REDIS_PORT": "6380", "REDIS_SSLMODE": "require"}, "rediss://r.internal:6380/0?sslmode=require"},
			{map[string]string{"REDIS_HOST": "r.internal", "REDIS_SSLMODE": "disable"}, "redis://r.internal:6379/0"},
		} {
			tc.env["HUGO_ENV"] = "local"
			cfg, _, err := LoadConfigWithOptions(ctx, ConfigFlags{Role: "hub"}, mapLookup(tc.env))
			if err != nil {
				t.Fatalf("%v: %v", tc.env, err)
			}
			if cfg.RedisURL != tc.want {
				t.Errorf("%v: RedisURL = %q, want %q", tc.env, cfg.RedisURL, tc.want)
			}
		}
		_, _, err := LoadConfigWithOptions(ctx, ConfigFlags{Role: "hub"}, mapLookup(map[string]string{"HUGO_ENV": "local", "REDIS_HOST": "r", "REDIS_SSLMODE": "sslTok"}))
		if err == nil || strings.Contains(err.Error(), "sslTok") {
			t.Errorf("bad REDIS_SSLMODE: err = %v, want fixed refusal", err)
		}
	})

	t.Run("v11_1_ping_refuses_unknown_scheme_and_empty_host_before_dialing", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		var accepted atomic.Int32
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				accepted.Add(1)
				_ = c.Close()
			}
		}()
		for _, raw := range []string{"tls://:PingPw@" + ln.Addr().String(), "rediss+tls://:PingPw@" + ln.Addr().String(), "http://:PingPw@" + ln.Addr().String()} {
			err := pingRedis(ctx, raw)
			if err == nil || !strings.Contains(err.Error(), "unsupported URL scheme") || strings.Contains(err.Error(), "PingPw") {
				t.Errorf("pingRedis(%s scheme) = %v, want scheme refusal", strings.SplitN(raw, ":", 2)[0], err)
			}
		}
		if err := pingRedis(ctx, "redis://:PingPw@:6379/0"); err == nil || !strings.Contains(err.Error(), "invalid endpoint") {
			t.Errorf("empty host: err = %v, want invalid endpoint", err)
		}
		time.Sleep(50 * time.Millisecond)
		if n := accepted.Load(); n != 0 {
			t.Errorf("refused URLs still dialed %d time(s)", n)
		}
	})

	t.Run("v11_1_sslmode_require_with_custom_ca_checks_chain_not_hostname", func(t *testing.T) {
		caPEM, addr := redisTLSServerWithoutIPSAN(t)
		otherCA, _ := redisTLSServerWithoutIPSAN(t)
		base := "rediss://" + addr + "/0"
		if err := pingRedisWithTLS(ctx, base, "", caPEM); err == nil {
			t.Fatalf("verify-full against a certificate without the dialed IP must fail")
		}
		if err := pingRedisWithTLS(ctx, base+"?sslmode=require", "", caPEM); err != nil {
			t.Errorf("sslmode=require with the issuing CA: %v", err)
		}
		if err := pingRedisWithTLS(ctx, base+"?sslmode=require", "", otherCA); err == nil {
			t.Errorf("sslmode=require with an unrelated custom CA must fail chain verification")
		}
		if err := pingRedisWithTLS(ctx, base+"?sslmode=require", "", ""); err != nil {
			t.Errorf("sslmode=require without a custom CA stays encryption-only: %v", err)
		}
	})
}

// redisTLSServerWithoutIPSAN serves RESP over TLS with a certificate, issued
// by a fresh CA, that names only redis.internal, never 127.0.0.1.
func redisTLSServerWithoutIPSAN(t *testing.T) (caPEM, addr string) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	caTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "v11-ca"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		KeyUsage: x509.KeyUsageCertSign, BasicConstraintsValid: true, IsCA: true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert, _ := x509.ParseCertificate(caDER)
	srvKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	srvDER, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "redis.internal"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames: []string{"redis.internal"},
	}, caCert, &srvKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
		Certificates: []tls.Certificate{{Certificate: [][]byte{srvDER}, PrivateKey: srvKey}},
		MinVersion:   tls.VersionTLS12,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				cmd, err := readRESPArray(bufio.NewReader(c))
				if err == nil && len(cmd) > 0 && strings.EqualFold(cmd[0], "PING") {
					_, _ = c.Write([]byte("+PONG\r\n"))
				}
			}(c)
		}
	}()
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})), ln.Addr().String()
}

func TestBugbotV11MethodNotAllowedAllowAndNotFound(t *testing.T) {
	application, err := New(context.Background(), Config{Role: RoleHub, Env: "test"}, WithTelemetry(testTelemetry(t, "hugo-cloud-hub", nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = application.Close(context.Background()) })
	for _, tc := range []struct {
		method, path string
		code         int
		allow        string
	}{
		{http.MethodPost, "/version", http.StatusMethodNotAllowed, "GET, HEAD"},
		{http.MethodDelete, "/readyz", http.StatusMethodNotAllowed, "GET, HEAD"},
		{"FOO", "/version", http.StatusMethodNotAllowed, "GET, HEAD"},
		{http.MethodPost, "/api/v1/tunnel", http.StatusMethodNotAllowed, "GET"},
		{"FOO", "/no/such/route", http.StatusNotFound, ""},
		{"PROPFIND", "/api/v1/nothing", http.StatusNotFound, ""},
	} {
		rec := httptest.NewRecorder()
		application.Router.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != tc.code || rec.Header().Get("Allow") != tc.allow {
			t.Errorf("%s %s = %d Allow=%q, want %d Allow=%q", tc.method, tc.path, rec.Code, rec.Header().Get("Allow"), tc.code, tc.allow)
		}
	}
}

func TestBugbotV11ScrubFlagsPEMBearerAndTokenStart(t *testing.T) {
	cases := []struct {
		name  string
		in    string
		leaks []string
		keeps []string
	}{
		{"v11_3_companion_link", "HUGO_COMPANION_LINK=hcl_LinkTok next", []string{"LinkTok"}, []string{"HUGO_COMPANION_LINK=REDACTED next"}},
		{"v11_3_cli_flag_forms",
			"run --api-key ApiFlagTok --access-key 'AccessFlagTok' --private-key \"PrivFlagTok\" --database-url postgres://u:DbFlagTok@h/db --redis-url RedisFlagTok --session-signing-key=SignFlagTok --dsn DsnFlagTok",
			[]string{"ApiFlagTok", "AccessFlagTok", "PrivFlagTok", "DbFlagTok", "RedisFlagTok", "SignFlagTok", "DsnFlagTok"},
			[]string{"--api-key REDACTED", "--access-key 'REDACTED'", `--private-key "REDACTED"`, "--redis-url REDACTED", "--session-signing-key=REDACTED"}},
		{"v11_3_flag_usage_and_hints_kept",
			"pass connection strings via --dsn or DATABASE_URL; usage: [--dsn <dsn>] --api-key string --token --verbose",
			nil, []string{"via --dsn or DATABASE_URL", "[--dsn <dsn>]", "--api-key string", "--token --verbose"}},
		{"v11_3_pem_block",
			"key: -----BEGIN RSA PRIVATE KEY-----\nMIIEPemBodyTok\nAAAA\n-----END RSA PRIVATE KEY----- done",
			[]string{"PemBodyTok", "AAAA"}, []string{"key: [REDACTED] done"}},
		{"v11_3_unterminated_pem", "-----BEGIN PRIVATE KEY-----\\nMIIEscapedPemTok", []string{"EscapedPemTok"}, []string{"[REDACTED]"}},
		{"v11_3_bearer_colon_comma", "Authorization: Bearer abc:BearerColonTok,BearerCommaTok end; Basic dXNl:BasicTok",
			[]string{"BearerColonTok", "BearerCommaTok", "BasicTok"}, []string{"Bearer REDACTED end", "Basic REDACTED"}},
		{"v11_3_mid_word_scheme_rewinds_to_whitespace", "got pre=Fix,Tok_9pw://h/x end",
			[]string{"Fix", "Tok_9pw", "pre="}, []string{"got [REDACTED] end"}},
		{"v11_3_mid_word_scheme_rewinds_to_quote", `{"v":"aa,bbMidQuoteTok_x://h"}`,
			[]string{"MidQuoteTok", "aa,"}, []string{`{"v":"[REDACTED]"}`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ScrubText(tc.in)
			for _, l := range tc.leaks {
				if strings.Contains(got, l) {
					t.Errorf("leaked %q: %q", l, got)
				}
			}
			for _, k := range tc.keeps {
				if !strings.Contains(got, k) {
					t.Errorf("want %q in %q", k, got)
				}
			}
		})
	}

	t.Run("v11_3_scrub_writer_drops_streamed_pem_body", func(t *testing.T) {
		var out bytes.Buffer
		w := NewScrubWriter(&out)
		for _, line := range []string{"before\n", "-----BEGIN EC PRIVATE KEY-----\n", "MHcStreamPemTok1\n", "StreamPemTok2\n", "-----END EC PRIVATE KEY-----\n", "after\n"} {
			if _, err := w.Write([]byte(line)); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Flush(); err != nil {
			t.Fatal(err)
		}
		if got := out.String(); strings.Contains(got, "StreamPemTok") || got != "before\n[REDACTED]\nafter\n" {
			t.Errorf("streamed PEM = %q", got)
		}
	})
}

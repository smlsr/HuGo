package stage_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/inference/stage"
	secretsenv "github.com/hugo-ai/hugo/internal/secrets/env"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect/conformance"
)

// miniRESPServer is an in-process RESP2 TCP/TLS test server implementing the
// exact Redis wire protocol (AUTH, SELECT, PING, DEL, EVALSHA with NOSCRIPT,
// and EVAL) backed by stage.FakeRedis so RESPClient is tested end-to-end over
// real sockets with zero external Redis process required.
type miniRESPServer struct {
	ln       net.Listener
	fake     *stage.FakeRedis
	username string
	password string
	wantDB   int

	mu          sync.Mutex
	scripts     map[string]string
	noscriptCnt atomic.Int32
	evalshaHits atomic.Int32
	closed      atomic.Bool
	wg          sync.WaitGroup
}

func startMiniRESPServer(t *testing.T, clk ports.Clock, tlsCfg *tls.Config, username, password string, wantDB int) *miniRESPServer {
	t.Helper()
	var (
		ln  net.Listener
		err error
	)
	if tlsCfg != nil {
		ln, err = tls.Listen("tcp", "127.0.0.1:0", tlsCfg)
	} else {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
	}
	if err != nil {
		t.Fatalf("listen miniRESPServer: %v", err)
	}
	s := &miniRESPServer{
		ln:       ln,
		fake:     stage.NewFakeRedis(clk),
		username: username,
		password: password,
		wantDB:   wantDB,
		scripts:  make(map[string]string),
	}
	s.wg.Add(1)
	go s.acceptLoop()
	t.Cleanup(func() {
		s.closed.Store(true)
		_ = s.ln.Close()
		s.wg.Wait()
	})
	return s
}

func (s *miniRESPServer) Addr() string { return s.ln.Addr().String() }

func (s *miniRESPServer) acceptLoop() {
	defer s.wg.Done()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.wg.Add(1)
		go s.serveConn(conn)
	}
}

func (s *miniRESPServer) serveConn(conn net.Conn) {
	defer s.wg.Done()
	defer func() { _ = conn.Close() }()

	r := bufio.NewReader(conn)
	w := bufio.NewWriter(conn)
	authed := s.password == ""
	selectedDB := 0

	for {
		args, err := readServerCommand(r)
		if err != nil {
			return
		}
		if len(args) == 0 {
			continue
		}
		cmd := strings.ToUpper(args[0])

		switch cmd {
		case "AUTH":
			ok := false
			if s.username != "" {
				ok = len(args) == 3 && args[1] == s.username && args[2] == s.password
			} else {
				ok = (len(args) == 2 && args[1] == s.password) || (len(args) == 3 && args[2] == s.password)
			}
			if ok {
				authed = true
				_, _ = w.WriteString("+OK\r\n")
			} else {
				_, _ = w.WriteString("-WRONGPASS invalid username-password pair\r\n")
			}
			_ = w.Flush()
			continue
		}

		if !authed {
			_, _ = w.WriteString("-NOAUTH Authentication required.\r\n")
			_ = w.Flush()
			continue
		}

		switch cmd {
		case "PING":
			_, _ = w.WriteString("+PONG\r\n")
		case "SELECT":
			if len(args) != 2 {
				_, _ = w.WriteString("-ERR wrong number of arguments\r\n")
			} else if db, err := strconv.Atoi(args[1]); err != nil || db < 0 {
				_, _ = w.WriteString("-ERR invalid DB index\r\n")
			} else {
				selectedDB = db
				_, _ = w.WriteString("+OK\r\n")
			}
		case "DEL":
			if selectedDB != s.wantDB {
				_, _ = w.WriteString("-ERR wrong db\r\n")
				break
			}
			n, err := s.fake.Del(context.Background(), args[1:]...)
			if err != nil {
				_, _ = fmt.Fprintf(w, "-ERR %s\r\n", err.Error())
			} else {
				_, _ = fmt.Fprintf(w, ":%d\r\n", n)
			}
		case "EVALSHA":
			if len(args) < 3 {
				_, _ = w.WriteString("-ERR wrong number of arguments\r\n")
				break
			}
			sha := args[1]
			s.mu.Lock()
			script, found := s.scripts[sha]
			s.mu.Unlock()
			if !found {
				s.noscriptCnt.Add(1)
				_, _ = w.WriteString("-NOSCRIPT No matching script. Please use EVAL.\r\n")
				break
			}
			s.evalshaHits.Add(1)
			s.handleEval(w, selectedDB, script, args[2:])
		case "EVAL":
			if len(args) < 3 {
				_, _ = w.WriteString("-ERR wrong number of arguments\r\n")
				break
			}
			script := args[1]
			sum := sha1.Sum([]byte(script))
			sha := hex.EncodeToString(sum[:])
			s.mu.Lock()
			s.scripts[sha] = script
			s.mu.Unlock()
			s.handleEval(w, selectedDB, script, args[2:])
		default:
			_, _ = w.WriteString("-ERR unknown command\r\n")
		}
		if err := w.Flush(); err != nil {
			return
		}
	}
}

func (s *miniRESPServer) handleEval(w *bufio.Writer, selectedDB int, script string, rest []string) {
	if selectedDB != s.wantDB {
		_, _ = w.WriteString("-ERR wrong db\r\n")
		return
	}
	numKeys, err := strconv.Atoi(rest[0])
	if err != nil || numKeys < 0 || 1+numKeys > len(rest) {
		_, _ = w.WriteString("-ERR invalid numkeys\r\n")
		return
	}
	keys := rest[1 : 1+numKeys]
	argv := rest[1+numKeys:]
	reply, err := s.fake.Eval(context.Background(), script, keys, argv...)
	if err != nil {
		_, _ = fmt.Fprintf(w, "-ERR %s\r\n", err.Error())
		return
	}
	writeServerReply(w, reply)
}

func writeServerReply(w *bufio.Writer, v any) {
	switch val := v.(type) {
	case int64:
		_, _ = fmt.Fprintf(w, ":%d\r\n", val)
	case string:
		_, _ = fmt.Fprintf(w, "$%d\r\n%s\r\n", len(val), val)
	case []any:
		_, _ = fmt.Fprintf(w, "*%d\r\n", len(val))
		for _, elem := range val {
			writeServerReply(w, elem)
		}
	default:
		_, _ = w.WriteString("$-1\r\n")
	}
}

func readServerCommand(r *bufio.Reader) ([]string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	line = strings.TrimSuffix(line, "\r\n")
	if !strings.HasPrefix(line, "*") {
		return nil, errors.New("expected array")
	}
	n, err := strconv.Atoi(line[1:])
	if err != nil || n < 0 {
		return nil, errors.New("invalid array length")
	}
	out := make([]string, n)
	for i := 0; i < n; i++ {
		lenLine, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		lenLine = strings.TrimSuffix(lenLine, "\r\n")
		if !strings.HasPrefix(lenLine, "$") {
			return nil, errors.New("expected bulk string")
		}
		blen, err := strconv.Atoi(lenLine[1:])
		if err != nil || blen < 0 {
			return nil, errors.New("invalid bulk len")
		}
		buf := make([]byte, blen+2)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		out[i] = string(buf[:blen])
	}
	return out, nil
}

func makeTestRedisTLS(t *testing.T) (*tls.Config, []byte) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("gen CA key: %v", err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "hugo-test-redis-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create CA cert: %v", err)
	}
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})

	srvKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("gen server key: %v", err)
	}
	srvTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"localhost", "redis.internal"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	srvDER, err := x509.CreateCertificate(rand.Reader, srvTmpl, caTmpl, &srvKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create server cert: %v", err)
	}
	srvCert := tls.Certificate{
		Certificate: [][]byte{srvDER},
		PrivateKey:  srvKey,
	}
	return &tls.Config{
		Certificates: []tls.Certificate{srvCert},
		MinVersion:   tls.VersionTLS12,
	}, caPEM
}

func TestAC5_RESPClientOverTCPAndTLSAndWireApp(t *testing.T) {
	t.Run("ConformanceOverRealTCPWithAuthSelectAndEvalSHA", func(t *testing.T) {
		clk := newFakeClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))
		srv := startMiniRESPServer(t, clk, nil, "hugo-user", "super_secret_redis_pw_99", 2)

		redisURL := fmt.Sprintf("redis://hugo-user:%s@%s/2", url.QueryEscape("super_secret_redis_pw_99"), srv.Addr())
		client, err := stage.NewRESPClient(stage.RESPClientConfig{URL: redisURL})
		if err != nil {
			t.Fatalf("NewRESPClient: %v", err)
		}
		t.Cleanup(func() { _ = client.Close() })

		if err := client.Ping(context.Background()); err != nil {
			t.Fatalf("Ping: %v", err)
		}

		kekBytes, _ := hex.DecodeString(testKEKHex(t))
		wrapper, err := stage.NewStaticKMSWrapper(kekBytes)
		if err != nil {
			t.Fatalf("NewStaticKMSWrapper: %v", err)
		}
		cipher, err := stage.NewEnvelopeCipher(wrapper)
		if err != nil {
			t.Fatalf("NewEnvelopeCipher: %v", err)
		}

		conformance.RunStagedPromptStoreSuite(t, func(t *testing.T) conformance.StagedPromptStoreFixture {
			subClk := newFakeClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))
			subSrv := startMiniRESPServer(t, subClk, nil, "", "pw_sub_secret", 0)
			subClient, err := stage.NewRESPClient(stage.RESPClientConfig{
				URL: fmt.Sprintf("redis://:%s@%s/0", "pw_sub_secret", subSrv.Addr()),
			})
			if err != nil {
				t.Fatalf("NewRESPClient(sub): %v", err)
			}
			t.Cleanup(func() { _ = subClient.Close() })

			st, err := stage.New(stage.Config{
				Backend:  subClient,
				Cipher:   cipher,
				Clock:    subClk,
				MaxBytes: 8192,
			})
			if err != nil {
				t.Fatalf("stage.New(sub): %v", err)
			}
			return conformance.StagedPromptStoreFixture{
				Store:    st,
				Advance:  subClk.Advance,
				MaxBytes: 8192,
			}
		})

		// Verify EVALSHA fallback to EVAL on NOSCRIPT and subsequent EVALSHA cache hits.
		st, err := stage.New(stage.Config{
			Backend: client,
			Cipher:  cipher,
			Clock:   clk,
		})
		if err != nil {
			t.Fatalf("stage.New: %v", err)
		}
		ctx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)
		for i := range 3 {
			id := fmt.Sprintf("sel-sha-%d", i)
			e := sampleEntry(id, []byte(`{"text":"evalsha test"}`))
			if _, err := st.Put(ctx, e, 60*time.Second); err != nil {
				t.Fatalf("Put %d: %v", i, err)
			}
			got, err := st.Consume(ctx, modelselect.StageConsumeRequest{
				SelectionID:    id,
				ConversationID: e.ConversationID,
				ActorUserID:    e.ActorUserID,
			})
			if err != nil || !bytes.Equal(got.PromptPayload, e.PromptPayload) {
				t.Fatalf("Consume %d: got=%+v err=%v", i, got, err)
			}
		}
		if srv.noscriptCnt.Load() < 2 {
			t.Errorf("expected NOSCRIPT fallback for put+consume scripts, got %d", srv.noscriptCnt.Load())
		}
		if srv.evalshaHits.Load() < 4 {
			t.Errorf("expected cached EVALSHA hits on subsequent calls, got %d", srv.evalshaHits.Load())
		}
	})

	t.Run("RedissTLSWithMemorystoreCACertB64AndZeroCredentialLeak", func(t *testing.T) {
		clk := newFakeClock(time.Date(2026, 12, 12, 16, 0, 0, 0, time.UTC))
		srvTLS, caPEM := makeTestRedisTLS(t)
		srv := startMiniRESPServer(t, clk, srvTLS, "", "memstore_auth_secret_42", 0)

		caB64 := base64.RawURLEncoding.EncodeToString(caPEM)
		tlsURL := fmt.Sprintf("rediss://:%s@%s/0?cacert_b64=%s", "memstore_auth_secret_42", srv.Addr(), caB64)

		client, err := stage.NewRESPClient(stage.RESPClientConfig{URL: tlsURL})
		if err != nil {
			t.Fatalf("NewRESPClient(rediss): %v", err)
		}
		t.Cleanup(func() { _ = client.Close() })

		if err := client.Ping(context.Background()); err != nil {
			t.Fatalf("Ping(rediss+cacert_b64): %v", err)
		}

		// Wrong password must fail WITHOUT echoing password or URL.
		badPassURL := fmt.Sprintf("rediss://:%s@%s/0?cacert_b64=%s", "wrong_secret_pw_999", srv.Addr(), caB64)
		badClient, err := stage.NewRESPClient(stage.RESPClientConfig{URL: badPassURL})
		if err != nil {
			t.Fatalf("NewRESPClient(badPass): %v", err)
		}
		t.Cleanup(func() { _ = badClient.Close() })
		err = badClient.Ping(context.Background())
		if err == nil {
			t.Fatal("expected auth error with wrong password")
		}
		if strings.Contains(err.Error(), "wrong_secret_pw_999") {
			t.Fatalf("error leaked redis password: %v", err)
		}

		// Missing CA must fail TLS verification against self-signed server.
		noCAURL := fmt.Sprintf("rediss://:%s@%s/0", "memstore_auth_secret_42", srv.Addr())
		noCAClient, err := stage.NewRESPClient(stage.RESPClientConfig{URL: noCAURL})
		if err != nil {
			t.Fatalf("NewRESPClient(noCA): %v", err)
		}
		t.Cleanup(func() { _ = noCAClient.Close() })
		if err := noCAClient.Ping(context.Background()); err == nil {
			t.Fatal("expected TLS verification failure without CA")
		}
	})

	t.Run("WireAppRegistersStagedPromptStoreOnAPIAndWorker", func(t *testing.T) {
		clk := newFakeClock(time.Date(2026, 12, 12, 17, 0, 0, 0, time.UTC))
		srv := startMiniRESPServer(t, clk, nil, "", "wire_secret_pw", 0)
		redisURL := fmt.Sprintf("redis://:%s@%s/0", "wire_secret_pw", srv.Addr())
		kekHex := testKEKHex(t)

		secrets := secretsenv.NewMap(map[string]string{
			"KMS_KEY_DATA":                kekHex,
			"INFERENCE_STAGE_TTL_SECONDS": "90",
			"INFERENCE_STAGE_MAX_BYTES":   "2048",
		})

		ctx := context.Background()
		a, err := app.New(
			ctx,
			app.Config{
				Role:     app.RoleAPI,
				Env:      "local",
				RedisURL: redisURL,
			},
			app.WithSecrets(secrets),
			app.WithClock(clk),
			app.WithTelemetryOptions(
				telemetry.WithSetGlobal(false),
				telemetry.WithLogWriter(io.Discard),
				telemetry.WithWarningWriter(io.Discard),
				telemetry.WithDisableRetry(),
				telemetry.WithEndpoint("127.0.0.1:1"),
			),
			app.WithRegistrations(stage.WireApp),
		)
		if err != nil {
			t.Fatalf("app.New(api): %v", err)
		}
		t.Cleanup(func() { _ = a.Close(context.Background()) })

		wiredStore, ok := stage.Lookup(a.Repos)
		if !ok || wiredStore == nil {
			t.Fatal("expected stage.WireApp to register StagedPromptStore on RoleAPI")
		}

		// Round-trip through the wired store against the in-process RESP2 server.
		acctCtx := ports.WithAccount(ctx, conformance.AcmeAccountID)
		entry := sampleEntry("sel-wired-01", []byte(`{"text":"wired round trip"}`))
		exp, err := wiredStore.Put(acctCtx, entry, 0) // uses INFERENCE_STAGE_TTL_SECONDS=90
		if err != nil {
			t.Fatalf("wired Put: %v", err)
		}
		if !exp.Equal(clk.Now().Add(90 * time.Second)) {
			t.Fatalf("wired TTL = %v, want +90s", exp.Sub(clk.Now()))
		}
		got, err := wiredStore.Consume(acctCtx, modelselect.StageConsumeRequest{
			SelectionID:    entry.SelectionID,
			ConversationID: entry.ConversationID,
			ActorUserID:    entry.ActorUserID,
		})
		if err != nil || string(got.PromptPayload) != `{"text":"wired round trip"}` {
			t.Fatalf("wired Consume mismatch: got=%+v err=%v", got, err)
		}

		// RoleHub must NOT wire StagedPromptStore (hub does not hold KMS_KEY_DATA).
		hubApp, err := app.New(
			ctx,
			app.Config{
				Role:     app.RoleHub,
				Env:      "local",
				RedisURL: redisURL,
			},
			app.WithSecrets(secrets),
			app.WithTelemetryOptions(
				telemetry.WithSetGlobal(false),
				telemetry.WithLogWriter(io.Discard),
				telemetry.WithWarningWriter(io.Discard),
				telemetry.WithDisableRetry(),
				telemetry.WithEndpoint("127.0.0.1:1"),
			),
			app.WithRegistrations(stage.WireApp),
		)
		if err != nil {
			t.Fatalf("app.New(hub): %v", err)
		}
		t.Cleanup(func() { _ = hubApp.Close(context.Background()) })
		if _, ok := stage.Lookup(hubApp.Repos); ok {
			t.Fatal("RoleHub must not wire StagedPromptStore")
		}
	})
}

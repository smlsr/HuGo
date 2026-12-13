// Acceptance tests for SYNC-BLOBS.
package blobs_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/go-chi/chi/v5"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/resource"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/billing/meter"
	meterfake "github.com/hugo-ai/hugo/internal/billing/meter/fake"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/blobs"
	"github.com/hugo-ai/hugo/internal/cloud/blobs/gcs"
	"github.com/hugo-ai/hugo/internal/httpx"
	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/internal/store/prodcap"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	acmeAccountID   = "01J00000000000000000000010"
	globexAccountID = "01J00000000000000000000020"

	acmeOwnerID    = "01J00000000000000000000001"
	acmeApproverID = "01J00000000000000000000003"
	acmeViewerID   = "01J00000000000000000000004"
	globexOwnerID  = "01J00000000000000000000009"

	acmeDeviceID = "01J00000000000000000000101"
	acmeBotID    = "01J00000000000000000000201"
	acmeRunID    = "01J00000000000000000000301"

	testSigningKeyHex = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *syncBuffer) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Reset()
}

// testGCSDouble emulates fsouza/fake-gcs-server:1.52.3 for JSON API calls
// (including resumable uploads and media downloads, which bypass
// publicHostMatcher) and XML signed-URL endpoints (`PUT/GET /{bucket}/{object}`,
// which enforce publicHostMatcher when publicHost is set).
type testGCSDouble struct {
	mu             sync.RWMutex
	objects        map[string]testGCSObject
	uploads        map[string]testResumableSession
	uploadSeq      int
	publicHost     string
	failListStaged atomic.Bool
	server         *httptest.Server
}

type testResumableSession struct {
	bucket      string
	name        string
	contentType string
}

type testGCSObject struct {
	bucket      string
	name        string
	contentType string
	data        []byte
	createdAt   time.Time
}

func newTestGCSDouble(t *testing.T) *testGCSDouble {
	t.Helper()
	g := &testGCSDouble{
		objects: make(map[string]testGCSObject),
		uploads: make(map[string]testResumableSession),
	}
	g.server = httptest.NewServer(http.HandlerFunc(g.serveHTTP))
	t.Cleanup(g.server.Close)
	return g
}

func (g *testGCSDouble) has(bucket, name string) bool {
	g.mu.RLock()
	defer g.mu.RUnlock()
	_, ok := g.objects[bucket+"/"+name]
	return ok
}

func (g *testGCSDouble) serveHTTP(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	if strings.HasPrefix(p, "/upload/storage/v1/b/") {
		rest := strings.TrimPrefix(p, "/upload/storage/v1/b/")
		bucket, tail, ok := strings.Cut(rest, "/")
		if !ok || tail != "o" {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodPost {
			if r.URL.Query().Get("uploadType") == "resumable" {
				var meta struct {
					Name        string `json:"name"`
					ContentType string `json:"contentType"`
				}
				_ = json.NewDecoder(r.Body).Decode(&meta)
				name := r.URL.Query().Get("name")
				if name == "" {
					name = meta.Name
				}
				if name == "" {
					http.Error(w, "missing name", http.StatusBadRequest)
					return
				}
				ct := meta.ContentType
				if ct == "" {
					ct = r.Header.Get("X-Upload-Content-Type")
				}
				if ct == "" {
					ct = gcs.DefaultContentType
				}
				g.mu.Lock()
				if r.URL.Query().Get("ifGenerationMatch") == "0" {
					if _, exists := g.objects[bucket+"/"+name]; exists {
						g.mu.Unlock()
						http.Error(w, "precondition failed", http.StatusPreconditionFailed)
						return
					}
				}
				g.uploadSeq++
				uid := fmt.Sprintf("resumable-%08d", g.uploadSeq)
				g.uploads[uid] = testResumableSession{
					bucket:      bucket,
					name:        name,
					contentType: ct,
				}
				g.mu.Unlock()
				base := g.server.URL
				if g.publicHost != "" {
					base = "http://" + g.publicHost
				}
				loc := fmt.Sprintf("%s/upload/storage/v1/b/%s/o?uploadType=resumable&name=%s&upload_id=%s",
					base, url.PathEscape(bucket), url.PathEscape(name), uid)
				w.Header().Set("Location", loc)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{}`))
				return
			}

			name := r.URL.Query().Get("name")
			body, _ := io.ReadAll(r.Body)
			ct := r.Header.Get("Content-Type")
			if ct == "" {
				ct = gcs.DefaultContentType
			}
			obj := testGCSObject{bucket: bucket, name: name, contentType: ct, data: body, createdAt: time.Now().UTC()}
			g.mu.Lock()
			if r.URL.Query().Get("ifGenerationMatch") == "0" {
				if _, exists := g.objects[bucket+"/"+name]; exists {
					g.mu.Unlock()
					http.Error(w, "precondition failed", http.StatusPreconditionFailed)
					return
				}
			}
			g.objects[bucket+"/"+name] = obj
			g.mu.Unlock()
			g.writeMeta(w, obj)
			return
		}
		if r.Method == http.MethodPut {
			if r.URL.Query().Get("X-Goog-Signature") == "" {
				http.Error(w, "missing signature", http.StatusForbidden)
				return
			}
			uid := r.URL.Query().Get("upload_id")
			g.mu.RLock()
			sess, ok := g.uploads[uid]
			g.mu.RUnlock()
			if !ok || sess.bucket != bucket {
				http.Error(w, "upload session not found", http.StatusPreconditionFailed)
				return
			}
			body, _ := io.ReadAll(r.Body)
			if rng := strings.TrimSpace(r.Header.Get("X-Goog-Content-Length-Range")); rng != "" {
				minStr, maxStr, hasRange := strings.Cut(rng, ",")
				if !hasRange {
					http.Error(w, "invalid range", http.StatusBadRequest)
					return
				}
				minLen, err1 := strconv.ParseInt(strings.TrimSpace(minStr), 10, 64)
				maxLen, err2 := strconv.ParseInt(strings.TrimSpace(maxStr), 10, 64)
				if err1 != nil || err2 != nil || minLen < 0 || maxLen < minLen {
					http.Error(w, "invalid range", http.StatusBadRequest)
					return
				}
				if int64(len(body)) < minLen {
					http.Error(w, "upload smaller than signed range", http.StatusBadRequest)
					return
				}
				if int64(len(body)) > maxLen {
					http.Error(w, "upload exceeds signed range", http.StatusRequestEntityTooLarge)
					return
				}
			}
			ct := r.Header.Get("Content-Type")
			if ct == "" {
				ct = sess.contentType
			}
			g.mu.Lock()
			if _, stillActive := g.uploads[uid]; !stillActive {
				g.mu.Unlock()
				http.Error(w, "upload session already consumed", http.StatusPreconditionFailed)
				return
			}
			if strings.TrimSpace(r.Header.Get("X-Goog-If-Generation-Match")) == "0" {
				if _, exists := g.objects[bucket+"/"+sess.name]; exists {
					g.mu.Unlock()
					http.Error(w, "precondition failed", http.StatusPreconditionFailed)
					return
				}
			}
			delete(g.uploads, uid)
			obj := testGCSObject{
				bucket:      bucket,
				name:        sess.name,
				contentType: ct,
				data:        body,
				createdAt:   time.Now().UTC(),
			}
			g.objects[bucket+"/"+sess.name] = obj
			g.mu.Unlock()
			g.writeMeta(w, obj)
			return
		}
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if strings.HasPrefix(p, "/storage/v1/b/") {
		rest := strings.TrimPrefix(p, "/storage/v1/b/")

		if r.Method == http.MethodGet && strings.HasSuffix(rest, "/o") {
			if g.failListStaged.Load() {
				http.Error(w, "gcs list temporarily unavailable", http.StatusServiceUnavailable)
				return
			}
			bucket := strings.TrimSuffix(rest, "/o")
			prefix := r.URL.Query().Get("prefix")
			g.mu.RLock()
			items := make([]map[string]any, 0)
			for _, obj := range g.objects {
				if obj.bucket == bucket && strings.HasPrefix(obj.name, prefix) {
					items = append(items, map[string]any{
						"name":        obj.name,
						"bucket":      obj.bucket,
						"contentType": obj.contentType,
						"size":        strconv.Itoa(len(obj.data)),
						"timeCreated": obj.createdAt.UTC().Format(time.RFC3339Nano),
					})
				}
			}
			g.mu.RUnlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
			return
		}

		if r.Method == http.MethodPost && strings.Contains(rest, "/copyTo/b/") {
			left, right, ok := strings.Cut(rest, "/copyTo/b/")
			if !ok {
				http.NotFound(w, r)
				return
			}
			srcBucket, srcRaw, ok1 := strings.Cut(left, "/o/")
			dstBucket, dstRaw, ok2 := strings.Cut(right, "/o/")
			if !ok1 || !ok2 {
				http.NotFound(w, r)
				return
			}
			srcName, err1 := url.PathUnescape(srcRaw)
			dstName, err2 := url.PathUnescape(dstRaw)
			if err1 != nil || err2 != nil {
				http.Error(w, "bad name", http.StatusBadRequest)
				return
			}
			var override struct {
				ContentType string `json:"contentType"`
			}
			_ = json.NewDecoder(r.Body).Decode(&override)

			g.mu.Lock()
			srcObj, exists := g.objects[srcBucket+"/"+srcName]
			if !exists {
				g.mu.Unlock()
				http.NotFound(w, r)
				return
			}
			if r.URL.Query().Get("ifGenerationMatch") == "0" {
				if _, dstExists := g.objects[dstBucket+"/"+dstName]; dstExists {
					g.mu.Unlock()
					http.Error(w, "precondition failed", http.StatusPreconditionFailed)
					return
				}
			}
			ct := srcObj.contentType
			if override.ContentType != "" {
				ct = override.ContentType
			}
			cp := make([]byte, len(srcObj.data))
			copy(cp, srcObj.data)
			dstObj := testGCSObject{
				bucket:      dstBucket,
				name:        dstName,
				contentType: ct,
				data:        cp,
				createdAt:   time.Now().UTC(),
			}
			g.objects[dstBucket+"/"+dstName] = dstObj
			g.mu.Unlock()
			g.writeMeta(w, dstObj)
			return
		}

		bucket, after, ok := strings.Cut(rest, "/o/")
		if !ok {
			http.NotFound(w, r)
			return
		}
		name, err := url.PathUnescape(after)
		if err != nil {
			http.Error(w, "bad name", http.StatusBadRequest)
			return
		}
		switch r.Method {
		case http.MethodGet:
			g.mu.RLock()
			obj, ok := g.objects[bucket+"/"+name]
			g.mu.RUnlock()
			if !ok {
				http.NotFound(w, r)
				return
			}
			if r.URL.Query().Get("alt") == "media" {
				w.Header().Set("Content-Type", obj.contentType)
				w.Header().Set("Content-Length", strconv.Itoa(len(obj.data)))
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(obj.data)
				return
			}
			g.writeMeta(w, obj)
			return
		case http.MethodDelete:
			g.mu.Lock()
			_, ok := g.objects[bucket+"/"+name]
			delete(g.objects, bucket+"/"+name)
			g.mu.Unlock()
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}

	// XML signed URL endpoints: PUT/GET /{bucket}/{object}
	// Mirrors fsouza/fake-gcs-server publicHostMatcher.
	if g.publicHost != "" && r.Host != g.publicHost {
		http.NotFound(w, r)
		return
	}
	trimmed := strings.TrimPrefix(p, "/")
	bucket, name, ok := strings.Cut(trimmed, "/")
	if !ok || bucket == "" || name == "" {
		http.NotFound(w, r)
		return
	}
	if r.URL.Query().Get("X-Goog-Signature") == "" {
		http.Error(w, "missing signature", http.StatusForbidden)
		return
	}

	switch r.Method {
	case http.MethodPut:
		body, _ := io.ReadAll(r.Body)
		if rng := strings.TrimSpace(r.Header.Get("X-Goog-Content-Length-Range")); rng != "" {
			minStr, maxStr, ok := strings.Cut(rng, ",")
			if !ok {
				http.Error(w, "invalid range", http.StatusBadRequest)
				return
			}
			minLen, err1 := strconv.ParseInt(strings.TrimSpace(minStr), 10, 64)
			maxLen, err2 := strconv.ParseInt(strings.TrimSpace(maxStr), 10, 64)
			if err1 != nil || err2 != nil || minLen < 0 || maxLen < minLen {
				http.Error(w, "invalid range", http.StatusBadRequest)
				return
			}
			if int64(len(body)) < minLen {
				http.Error(w, "upload smaller than signed range", http.StatusBadRequest)
				return
			}
			if int64(len(body)) > maxLen {
				http.Error(w, "upload exceeds signed range", http.StatusRequestEntityTooLarge)
				return
			}
		}
		ct := r.Header.Get("Content-Type")
		if ct == "" {
			ct = gcs.DefaultContentType
		}
		g.mu.Lock()
		if strings.TrimSpace(r.Header.Get("X-Goog-If-Generation-Match")) == "0" {
			if _, exists := g.objects[bucket+"/"+name]; exists {
				g.mu.Unlock()
				http.Error(w, "precondition failed", http.StatusPreconditionFailed)
				return
			}
		}
		g.objects[bucket+"/"+name] = testGCSObject{
			bucket:      bucket,
			name:        name,
			contentType: ct,
			data:        body,
			createdAt:   time.Now().UTC(),
		}
		g.mu.Unlock()
		w.WriteHeader(http.StatusOK)
	case http.MethodGet:
		g.mu.RLock()
		obj, exists := g.objects[bucket+"/"+name]
		g.mu.RUnlock()
		if !exists {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", obj.contentType)
		w.Header().Set("Content-Length", strconv.Itoa(len(obj.data)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(obj.data)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (g *testGCSDouble) writeMeta(w http.ResponseWriter, obj testGCSObject) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"name":        obj.name,
		"bucket":      obj.bucket,
		"contentType": obj.contentType,
		"size":        strconv.Itoa(len(obj.data)),
		"timeCreated": obj.createdAt.UTC().Format(time.RFC3339Nano),
	})
}

type blobsFixture struct {
	coreStore    *corestore.Store
	devStore     *devices.Store
	prodStore    *prodcap.Store
	bilStore     *storebilling.Store
	usageMeter   *meter.Meter
	gcsDouble    *testGCSDouble
	gcsStore     *gcs.Store
	enforcer     *enforcer.Enforcer
	authn        *enforcer.JWTAuthenticator
	handler      *blobs.Handler
	router       http.Handler
	clock        *fakes.FakeClock
	logBuf       *syncBuffer
	logger       *slog.Logger
	metricReader *sdkmetric.ManualReader
	dbPath       string
}

func setupBlobsFixture(t *testing.T) *blobsFixture {
	t.Helper()
	ctx := context.Background()

	fixedNow := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(fixedNow)
	logBuf := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	dbPath := filepath.Join(t.TempDir(), "sync_blobs_test.db")
	runner, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	_ = runner.Close()

	core, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = core.Close() })
	if err := core.Migrate(ctx); err != nil {
		t.Fatalf("core.Migrate: %v", err)
	}
	sqlDB, err := core.DB().DB()
	if err != nil {
		t.Fatalf("core.DB().DB(): %v", err)
	}
	if err := devices.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("devices.MigrateSQLiteCloudTables: %v", err)
	}
	if err := prodcap.MigrateSQLite(ctx, sqlDB); err != nil {
		t.Fatalf("prodcap.MigrateSQLite: %v", err)
	}

	devStore, err := devices.NewStore(core.DB(), devices.DialectSQLite, devices.WithClock(clk), devices.WithLogger(logger))
	if err != nil {
		t.Fatalf("devices.NewStore: %v", err)
	}

	prodStore, err := prodcap.NewFromGORM(core.DB(), prodcap.DialectSQLite, prodcap.WithClock(clk), prodcap.WithLogger(logger))
	if err != nil {
		t.Fatalf("prodcap.NewFromGORM: %v", err)
	}

	bilStore, err := storebilling.New(storebilling.DialectSQLite, core.DB(), storebilling.WithClock(clk), storebilling.WithLogger(logger))
	if err != nil {
		t.Fatalf("storebilling.New: %v", err)
	}
	if err := bilStore.MigrateSQLite(ctx); err != nil {
		t.Fatalf("bilStore.MigrateSQLite: %v", err)
	}
	if err := meter.ApplySQLiteSchema(ctx, core.DB()); err != nil {
		t.Fatalf("meter.ApplySQLiteSchema: %v", err)
	}

	// Seed accounts, users, and devices matching seed/manifests.
	for _, acct := range []corestore.Account{
		{ID: acmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: fixedNow},
		{ID: globexAccountID, Name: "Globex Corp", Slug: "globex", PlanID: "pro", CreatedAt: fixedNow},
	} {
		if err := core.Accounts().Put(ctx, acct); err != nil {
			t.Fatalf("seed account %s: %v", acct.Slug, err)
		}
	}
	ownerAcmeName := "Owner Acme"
	approverAcmeName := "Approver Acme"
	viewerAcmeName := "Viewer Acme"
	ownerGlobexName := "Owner Globex"
	for _, u := range []corestore.User{
		{ID: acmeOwnerID, Email: "owner@acme.test", DisplayName: &ownerAcmeName, AuthType: "sso", Status: "active", CreatedAt: fixedNow},
		{ID: acmeApproverID, Email: "approver@acme.test", DisplayName: &approverAcmeName, AuthType: "sso", Status: "active", CreatedAt: fixedNow},
		{ID: acmeViewerID, Email: "viewer@acme.test", DisplayName: &viewerAcmeName, AuthType: "sso", Status: "active", CreatedAt: fixedNow},
		{ID: globexOwnerID, Email: "owner@globex.test", DisplayName: &ownerGlobexName, AuthType: "sso", Status: "active", CreatedAt: fixedNow},
	} {
		if err := core.Users().Put(ctx, u); err != nil {
			t.Fatalf("seed user %s: %v", u.Email, err)
		}
	}

	// Seed canonical Casbin policy rows from config/casbin/policy.csv.
	if _, err := authzload.NewLoader(core, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("load default policy.csv: %v", err)
	}

	// Set up OTel ManualReader and telemetry.Instruments.
	reader := sdkmetric.NewManualReader()
	res, err := resource.New(ctx,
		resource.WithAttributes(
			semconv.ServiceName("hugo-cloud-api"),
			semconv.ServiceVersion(buildinfo.FullVersion()),
			semconv.DeploymentEnvironment("ci"),
		),
	)
	if err != nil {
		t.Fatalf("resource.New: %v", err)
	}
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithResource(res), sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })

	instr, err := telemetry.NewInstruments(mp.Meter("github.com/hugo-ai/hugo/internal/billing/meter"))
	if err != nil {
		t.Fatalf("telemetry.NewInstruments: %v", err)
	}

	usageMeter, err := meter.New(
		bilStore,
		meter.WithClock(clk),
		meter.WithLogger(logger),
		meter.WithInstruments(instr),
	)
	if err != nil {
		t.Fatalf("meter.New: %v", err)
	}
	seedPriceList(t, ctx, usageMeter)

	enf, err := enforcer.New(enforcer.Config{
		DB:            core.DB(),
		Logger:        logger,
		MeterProvider: mp,
	})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	for _, grant := range [][3]string{
		{enforcer.SubjectForUser(acmeOwnerID), "role:owner", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeApproverID), "role:approver", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeViewerID), "role:viewer", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(globexOwnerID), "role:owner", enforcer.DomainForAccount(globexAccountID)},
	} {
		if _, err := enf.AddGroupingPolicy(ctx, grant[0], grant[1], grant[2]); err != nil {
			t.Fatalf("AddGroupingPolicy %v: %v", grant, err)
		}
	}

	authn, err := enforcer.NewJWTAuthenticator(enforcer.JWTAuthenticatorConfig{
		SigningKey: testSigningKeyHex,
		Env:        "local",
		Store:      core,
	})
	if err != nil {
		t.Fatalf("NewJWTAuthenticator: %v", err)
	}

	gcsDouble := newTestGCSDouble(t)
	gcsStore, err := gcs.New(gcs.Config{
		Bucket:       "blobs",
		EmulatorHost: gcsDouble.server.URL,
		Clock:        clk,
		Logger:       logger,
	})
	if err != nil {
		t.Fatalf("gcs.New: %v", err)
	}

	h, err := blobs.NewHandler(blobs.Config{
		Blobs:  gcsStore,
		Meta:   devStore.Blobs,
		Tiers:  prodStore.StorageObjectTiers(),
		TierTx: prodStore,
		Meter:  usageMeter,
		Clock:  clk,
		Logger: logger,
	})
	if err != nil {
		t.Fatalf("blobs.NewHandler: %v", err)
	}

	mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      enf,
		Authenticator: authn,
		Auditor:       enforcer.NewMemoryAuditRecorder(),
		Logger:        logger,
	})
	if err != nil {
		t.Fatalf("enforcer.NewMiddleware: %v", err)
	}

	r := chi.NewRouter()
	r.Use(mw.Handler)
	gen.HandlerFromMux(blobs.WrapServer(gen.Unimplemented{}, h), r)

	return &blobsFixture{
		coreStore:    core,
		devStore:     devStore,
		prodStore:    prodStore,
		bilStore:     bilStore,
		usageMeter:   usageMeter,
		gcsDouble:    gcsDouble,
		gcsStore:     gcsStore,
		enforcer:     enf,
		authn:        authn,
		handler:      h,
		router:       r,
		clock:        clk,
		logBuf:       logBuf,
		logger:       logger,
		metricReader: reader,
		dbPath:       dbPath,
	}
}

func seedPriceList(t *testing.T, ctx context.Context, cat ports.PriceCatalog) {
	t.Helper()
	p := filepath.Join("..", "..", "..", "fixtures", "data", "billing", "price_list.json")
	entries, err := meterfake.LoadPriceListFile(p)
	if err != nil {
		t.Fatalf("LoadPriceListFile(%s): %v", p, err)
	}
	for _, entry := range entries {
		if err := cat.UpsertPrice(ctx, entry); err != nil {
			t.Fatalf("UpsertPrice(%s): %v", entry.Model, err)
		}
	}
}

func mintToken(t *testing.T, email, accountSlug string) string {
	t.Helper()
	tok, err := dev.MintToken(dev.MintOptions{
		User:       email,
		Account:    accountSlug,
		Env:        "local",
		SigningKey: testSigningKeyHex,
		TTL:        5 * time.Minute,
	})
	if err != nil {
		t.Fatalf("dev.MintToken(%s, %s): %v", email, accountSlug, err)
	}
	return tok
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func doJSON(t *testing.T, router http.Handler, method, target, token string, body any, extraHeaders map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode request body: %v", err)
		}
	}
	req := httptest.NewRequest(method, target, &buf)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func putSignedURL(t *testing.T, uploadURL, method string, headers map[string]string, payload []byte) {
	t.Helper()
	if method == "" {
		method = http.MethodPut
	}
	req, err := http.NewRequest(method, uploadURL, bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("NewRequest signed PUT: %v", err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PUT signed URL: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("PUT signed URL status=%d body=%s", resp.StatusCode, string(body))
	}
}

func uploadAndFinalize(t *testing.T, fx *blobsFixture, token string, payload []byte, contentType string, deviceID, botID, runID string) gen.Blob {
	t.Helper()
	digest := sha256Hex(payload)
	size := int64(len(payload))
	reqBody := gen.CreateBlobUploadJSONRequestBody{
		"sha256":       digest,
		"size":         size,
		"content_type": contentType,
	}
	if deviceID != "" {
		reqBody["device_id"] = deviceID
	}
	if botID != "" {
		reqBody["bot_id"] = botID
	}
	if runID != "" {
		reqBody["run_id"] = runID
	}

	initRec := doJSON(t, fx.router, http.MethodPost, "/api/v1/blobs/uploads", token, reqBody, nil)
	if initRec.Code != http.StatusOK {
		t.Fatalf("initiate upload status=%d body=%s", initRec.Code, initRec.Body.String())
	}
	var initBlob gen.Blob
	if err := json.Unmarshal(initRec.Body.Bytes(), &initBlob); err != nil {
		t.Fatalf("decode initiate response: %v", err)
	}
	if initBlob.Exists {
		t.Fatalf("expected new blob Exists=false, got true")
	}
	if initBlob.UploadUrl == nil || *initBlob.UploadUrl == "" {
		t.Fatalf("expected non-empty upload_url on initiate")
	}

	hdrs := map[string]string{}
	if initBlob.UploadHeaders != nil {
		hdrs = *initBlob.UploadHeaders
	}
	method := http.MethodPut
	if initBlob.UploadMethod != nil {
		method = *initBlob.UploadMethod
	}
	putSignedURL(t, *initBlob.UploadUrl, method, hdrs, payload)

	reqBody["finalize"] = true
	finRec := doJSON(t, fx.router, http.MethodPost, "/api/v1/blobs/uploads", token, reqBody, nil)
	if finRec.Code != http.StatusOK {
		t.Fatalf("finalize upload status=%d body=%s", finRec.Code, finRec.Body.String())
	}
	var finBlob gen.Blob
	if err := json.Unmarshal(finRec.Body.Bytes(), &finBlob); err != nil {
		t.Fatalf("decode finalize response: %v", err)
	}
	return finBlob
}

// ============================================================================
// Named Acceptance Criterion Tests (SYNC-BLOBS AC-1..AC-7 + CR-009 + CR-012)
// ============================================================================

// TestAC1_ExistingBlobReturnsExistsTrueWithoutURL verifies AC-1:
// Given an existing blob, when `createBlobUpload` runs, then it returns
// `exists: true` and no URL is issued; and wrong-hash uploads are refused on finalize.
func TestAC1_ExistingBlobReturnsExistsTrueWithoutURL(t *testing.T) {
	fx := setupBlobsFixture(t)
	ownerTok := mintToken(t, "owner@acme.test", "acme")

	payload := []byte("deterministic blob content for AC-1 dedupe verification")
	digest := sha256Hex(payload)
	size := int64(len(payload))
	ct := "text/plain"

	finalized := uploadAndFinalize(t, fx, ownerTok, payload, ct, acmeDeviceID, acmeBotID, acmeRunID)
	if !finalized.Exists {
		t.Fatalf("finalized.Exists = false, want true")
	}
	if finalized.UploadUrl != nil {
		t.Fatalf("finalized.UploadUrl = %q, want nil", *finalized.UploadUrl)
	}

	// Repeat `createBlobUpload` for the existing blob: MUST return exists=true and NO URL issued.
	dedupeRec := doJSON(t, fx.router, http.MethodPost, "/api/v1/blobs/uploads", ownerTok, gen.CreateBlobUploadJSONRequestBody{
		"sha256":       digest,
		"size":         size,
		"content_type": ct,
	}, nil)
	if dedupeRec.Code != http.StatusOK {
		t.Fatalf("dedupe createBlobUpload status=%d body=%s", dedupeRec.Code, dedupeRec.Body.String())
	}
	var dedupeBlob gen.Blob
	if err := json.Unmarshal(dedupeRec.Body.Bytes(), &dedupeBlob); err != nil {
		t.Fatalf("decode dedupe response: %v", err)
	}
	if !dedupeBlob.Exists {
		t.Fatalf("dedupeBlob.Exists = false, want true")
	}
	if dedupeBlob.UploadUrl != nil {
		t.Fatalf("dedupeBlob.UploadUrl = %q, want nil (no URL issued on existing blob)", *dedupeBlob.UploadUrl)
	}
	if dedupeBlob.DownloadUrl != nil {
		t.Fatalf("dedupeBlob.DownloadUrl = %q, want nil (no URL issued on dedupe initiate)", *dedupeBlob.DownloadUrl)
	}
	if dedupeBlob.Size != size || dedupeBlob.Sha256 != digest {
		t.Fatalf("dedupeBlob size/sha mismatch: got size=%d sha=%s", dedupeBlob.Size, dedupeBlob.Sha256)
	}

	// Wrong-hash upload MUST be refused on finalize with 422, corrupt staging object purged, and NO metadata committed.
	declaredPayload := []byte("expected payload A")
	wrongPayload := []byte("tampered payload B")
	declaredSHA := sha256Hex(declaredPayload)
	declaredSize := int64(len(declaredPayload))

	initRec := doJSON(t, fx.router, http.MethodPost, "/api/v1/blobs/uploads", ownerTok, gen.CreateBlobUploadJSONRequestBody{
		"sha256":       declaredSHA,
		"size":         declaredSize,
		"content_type": ct,
	}, nil)
	if initRec.Code != http.StatusOK {
		t.Fatalf("wrong-hash initiate status=%d body=%s", initRec.Code, initRec.Body.String())
	}
	var initBlob gen.Blob
	if err := json.Unmarshal(initRec.Body.Bytes(), &initBlob); err != nil {
		t.Fatalf("decode wrong-hash initiate: %v", err)
	}
	hdrs := map[string]string{}
	if initBlob.UploadHeaders != nil {
		hdrs = *initBlob.UploadHeaders
	}
	putSignedURL(t, *initBlob.UploadUrl, http.MethodPut, hdrs, wrongPayload)

	finRec := doJSON(t, fx.router, http.MethodPost, "/api/v1/blobs/uploads", ownerTok, gen.CreateBlobUploadJSONRequestBody{
		"sha256":       declaredSHA,
		"size":         declaredSize,
		"content_type": ct,
		"finalize":     true,
	}, nil)
	if finRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("wrong-hash finalize status=%d body=%s, want 422", finRec.Code, finRec.Body.String())
	}
	var prob httpx.Problem
	if err := json.Unmarshal(finRec.Body.Bytes(), &prob); err != nil {
		t.Fatalf("decode 422 problem: %v", err)
	}
	if prob.Code != httpx.CodeValidationFailed || prob.Pointer != "/sha256" {
		t.Fatalf("wrong-hash problem = %+v, want code=%q pointer=/sha256", prob, httpx.CodeValidationFailed)
	}

	// Corrupt object must have been purged from GCS and never persisted to `blobs`.
	if fx.gcsDouble.has("blobs", ports.BlobObjectKey(acmeAccountID, declaredSHA)) {
		t.Fatalf("corrupt blob object was not purged from GCS after hash mismatch")
	}
	acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)
	if _, err := fx.devStore.Blobs.Get(acmeCtx, declaredSHA); err != ports.ErrNotFound {
		t.Fatalf("wrong-hash blob persisted to blobs table: err=%v, want ErrNotFound", err)
	}
}

// TestAC2_CrossTenantGetBlobReturns404 verifies AC-2:
// Given a blob in another tenant, when `getBlob` runs, then it returns 404.
func TestAC2_CrossTenantGetBlobReturns404(t *testing.T) {
	fx := setupBlobsFixture(t)
	acmeTok := mintToken(t, "owner@acme.test", "acme")
	globexTok := mintToken(t, "owner@globex.test", "globex")

	payload := []byte("acme confidential artifact bytes")
	digest := sha256Hex(payload)
	uploadAndFinalize(t, fx, acmeTok, payload, "application/octet-stream", "", "", "")

	// Cross-tenant GET (default redirect mode) -> 404.
	recRedirect := doJSON(t, fx.router, http.MethodGet, "/api/v1/blobs/"+digest, globexTok, nil, nil)
	if recRedirect.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant GET (redirect) status=%d body=%s, want 404", recRedirect.Code, recRedirect.Body.String())
	}
	if loc := recRedirect.Header().Get("Location"); loc != "" {
		t.Fatalf("cross-tenant 404 leaked Location header: %q", loc)
	}

	// Cross-tenant GET (JSON mode) -> 404.
	recJSON := doJSON(t, fx.router, http.MethodGet, "/api/v1/blobs/"+digest+"?redirect=false", globexTok, nil, map[string]string{
		"Accept": "application/json",
	})
	if recJSON.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant GET (json) status=%d body=%s, want 404", recJSON.Code, recJSON.Body.String())
	}
	var prob httpx.Problem
	if err := json.Unmarshal(recJSON.Body.Bytes(), &prob); err != nil {
		t.Fatalf("decode 404 problem: %v", err)
	}
	if prob.Code != httpx.CodeNotFound {
		t.Fatalf("cross-tenant problem code=%q, want %q", prob.Code, httpx.CodeNotFound)
	}

	// Cross-tenant createBlobUpload for the SAME sha must NOT leak Acme's existence.
	size := int64(len(payload))
	ct := "application/octet-stream"
	globexInit := doJSON(t, fx.router, http.MethodPost, "/api/v1/blobs/uploads", globexTok, gen.CreateBlobUploadJSONRequestBody{
		"sha256":       digest,
		"size":         size,
		"content_type": ct,
	}, nil)
	if globexInit.Code != http.StatusOK {
		t.Fatalf("globex initiate status=%d body=%s", globexInit.Code, globexInit.Body.String())
	}
	var gb gen.Blob
	if err := json.Unmarshal(globexInit.Body.Bytes(), &gb); err != nil {
		t.Fatalf("decode globex initiate: %v", err)
	}
	if gb.Exists {
		t.Fatalf("globex initiate leaked acme blob existence (Exists=true)")
	}
	if gb.UploadUrl == nil {
		t.Fatalf("globex upload URL missing")
	}
	gbParsed, err := url.Parse(*gb.UploadUrl)
	if err != nil {
		t.Fatalf("parse globex upload URL: %v", err)
	}
	gbTarget := gbParsed.Path
	if nameParam := gbParsed.Query().Get("name"); nameParam != "" {
		gbTarget = "/" + nameParam
	}
	if !strings.Contains(gbTarget, "/accounts/"+globexAccountID+"/staging/"+digest+"/") {
		t.Fatalf("globex upload URL not scoped to globex tenant staging prefix: url=%q target=%q", *gb.UploadUrl, gbTarget)
	}

	// Malformed sha on getBlob -> 404 without leaking internals.
	badRec := doJSON(t, fx.router, http.MethodGet, "/api/v1/blobs/not-a-valid-sha", acmeTok, nil, nil)
	if badRec.Code != http.StatusNotFound {
		t.Fatalf("malformed sha status=%d, want 404", badRec.Code)
	}
}

// TestAC3_OpenAPISyncAndContractValidation verifies AC-3:
// `createBlobUpload` and `getBlob` are marked `x-status: implemented` with
// `x-authz` in `api/openapi/hugo.v1.yaml` and real HTTP responses validate
// strictly against the OpenAPI contract.
func TestAC3_OpenAPISyncAndContractValidation(t *testing.T) {
	fx := setupBlobsFixture(t)
	ownerTok := mintToken(t, "owner@acme.test", "acme")

	specPath := filepath.Join("..", "..", "..", "api", "openapi", "hugo.v1.yaml")
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = true
	doc, err := loader.LoadFromFile(specPath)
	if err != nil {
		t.Fatalf("load OpenAPI spec %s: %v", specPath, err)
	}
	if err := doc.Validate(context.Background()); err != nil {
		t.Fatalf("OpenAPI doc validate: %v", err)
	}

	// Verify x-status: implemented on both operations.
	uploadsItem := doc.Paths.Find("/api/v1/blobs/uploads")
	if uploadsItem == nil || uploadsItem.Post == nil {
		t.Fatalf("POST /api/v1/blobs/uploads missing from OpenAPI spec")
	}
	if got := uploadsItem.Post.Extensions["x-status"]; got != "implemented" {
		t.Fatalf("createBlobUpload x-status = %v, want implemented", got)
	}
	getItem := doc.Paths.Find("/api/v1/blobs/{sha}")
	if getItem == nil || getItem.Get == nil {
		t.Fatalf("GET /api/v1/blobs/{sha} missing from OpenAPI spec")
	}
	if got := getItem.Get.Extensions["x-status"]; got != "implemented" {
		t.Fatalf("getBlob x-status = %v, want implemented", got)
	}

	validateExchange := func(name, specPathPattern string, pathParams map[string]string, req *http.Request, rec *httptest.ResponseRecorder) {
		t.Helper()
		item := doc.Paths.Find(specPathPattern)
		if item == nil {
			t.Fatalf("[%s] path %s not in OpenAPI spec", name, specPathPattern)
		}
		op := item.GetOperation(req.Method)
		if op == nil {
			t.Fatalf("[%s] operation %s %s not in OpenAPI spec", name, req.Method, specPathPattern)
		}
		route := &routers.Route{
			Spec:      doc,
			Path:      specPathPattern,
			PathItem:  item,
			Method:    req.Method,
			Operation: op,
		}
		reqValidation := &openapi3filter.RequestValidationInput{
			Request:    req,
			PathParams: pathParams,
			Route:      route,
			Options: &openapi3filter.Options{
				AuthenticationFunc: openapi3filter.NoopAuthenticationFunc,
			},
		}
		respValidation := &openapi3filter.ResponseValidationInput{
			RequestValidationInput: reqValidation,
			Status:                 rec.Code,
			Header:                 rec.Header().Clone(),
			Options: &openapi3filter.Options{
				IncludeResponseStatus: true,
			},
		}
		respValidation.SetBodyBytes(rec.Body.Bytes())
		if err := openapi3filter.ValidateResponse(context.Background(), respValidation); err != nil {
			t.Fatalf("[%s] OpenAPI response validation failed (status=%d body=%s): %v", name, rec.Code, rec.Body.String(), err)
		}
	}

	payload := []byte("openapi-contract-blob-payload")
	digest := sha256Hex(payload)
	size := int64(len(payload))
	ct := "text/plain"

	// 1. Initiate upload (200)
	initBody, _ := json.Marshal(gen.CreateBlobUploadJSONRequestBody{"sha256": digest, "size": size, "content_type": ct})
	initReq := httptest.NewRequest(http.MethodPost, "/api/v1/blobs/uploads", bytes.NewReader(initBody))
	initReq.Header.Set("Content-Type", "application/json")
	initReq.Header.Set("Authorization", "Bearer "+ownerTok)
	initRec := httptest.NewRecorder()
	fx.router.ServeHTTP(initRec, initReq)
	if initRec.Code != http.StatusOK {
		t.Fatalf("initiate status=%d body=%s", initRec.Code, initRec.Body.String())
	}
	validateExchange("createBlobUpload initiate", "/api/v1/blobs/uploads", nil, initReq, initRec)

	var initBlob gen.Blob
	_ = json.Unmarshal(initRec.Body.Bytes(), &initBlob)
	hdrs := map[string]string{}
	if initBlob.UploadHeaders != nil {
		hdrs = *initBlob.UploadHeaders
	}
	putSignedURL(t, *initBlob.UploadUrl, http.MethodPut, hdrs, payload)

	// 2. Finalize upload (200)
	finBody, _ := json.Marshal(gen.CreateBlobUploadJSONRequestBody{"sha256": digest, "size": size, "content_type": ct, "finalize": true})
	finReq := httptest.NewRequest(http.MethodPost, "/api/v1/blobs/uploads", bytes.NewReader(finBody))
	finReq.Header.Set("Content-Type", "application/json")
	finReq.Header.Set("Authorization", "Bearer "+ownerTok)
	finRec := httptest.NewRecorder()
	fx.router.ServeHTTP(finRec, finReq)
	if finRec.Code != http.StatusOK {
		t.Fatalf("finalize status=%d body=%s", finRec.Code, finRec.Body.String())
	}
	validateExchange("createBlobUpload finalize", "/api/v1/blobs/uploads", nil, finReq, finRec)

	// 3. Get blob redirect (302)
	getRedirReq := httptest.NewRequest(http.MethodGet, "/api/v1/blobs/"+digest, nil)
	getRedirReq.Header.Set("Authorization", "Bearer "+ownerTok)
	getRedirRec := httptest.NewRecorder()
	fx.router.ServeHTTP(getRedirRec, getRedirReq)
	if getRedirRec.Code != http.StatusFound {
		t.Fatalf("getBlob redirect status=%d, want 302", getRedirRec.Code)
	}
	validateExchange("getBlob 302", "/api/v1/blobs/{sha}", map[string]string{"sha": digest}, getRedirReq, getRedirRec)

	// 4. Get blob JSON (200)
	getJSONReq := httptest.NewRequest(http.MethodGet, "/api/v1/blobs/"+digest+"?redirect=false", nil)
	getJSONReq.Header.Set("Authorization", "Bearer "+ownerTok)
	getJSONReq.Header.Set("Accept", "application/json")
	getJSONRec := httptest.NewRecorder()
	fx.router.ServeHTTP(getJSONRec, getJSONReq)
	if getJSONRec.Code != http.StatusOK {
		t.Fatalf("getBlob json status=%d, want 200", getJSONRec.Code)
	}
	validateExchange("getBlob 200", "/api/v1/blobs/{sha}", map[string]string{"sha": digest}, getJSONReq, getJSONRec)

	// 5. Get missing blob (404)
	zeroSHA := strings.Repeat("0", 64)
	missReq := httptest.NewRequest(http.MethodGet, "/api/v1/blobs/"+zeroSHA, nil)
	missReq.Header.Set("Authorization", "Bearer "+ownerTok)
	missRec := httptest.NewRecorder()
	fx.router.ServeHTTP(missRec, missReq)
	if missRec.Code != http.StatusNotFound {
		t.Fatalf("getBlob missing status=%d, want 404", missRec.Code)
	}
	validateExchange("getBlob 404", "/api/v1/blobs/{sha}", map[string]string{"sha": zeroSHA}, missReq, missRec)
}

// TestAC4_SeededOwnerAllowedToReadBlob verifies AC-4:
// Given seeded persona `owner@acme.test`, when calling `getBlob` through
// Casbin middleware, then the enforcer allows the call (both 302 redirect
// following to real bytes and 200 JSON download URL).
func TestAC4_SeededOwnerAllowedToReadBlob(t *testing.T) {
	fx := setupBlobsFixture(t)
	ownerTok := mintToken(t, "owner@acme.test", "acme")

	payload := []byte("seeded owner@acme.test blob read verification")
	digest := sha256Hex(payload)
	uploadAndFinalize(t, fx, ownerTok, payload, "text/plain", acmeDeviceID, acmeBotID, acmeRunID)

	// 1. Default 302 redirect followed directly to object bytes.
	rec302 := doJSON(t, fx.router, http.MethodGet, "/api/v1/blobs/"+digest, ownerTok, nil, nil)
	if rec302.Code != http.StatusFound {
		t.Fatalf("owner@acme.test getBlob status=%d body=%s, want 302", rec302.Code, rec302.Body.String())
	}
	loc := rec302.Header().Get("Location")
	if loc == "" {
		t.Fatalf("302 response missing Location header")
	}
	if rec302.Header().Get("X-Hugo-Storage-Tier") != "cloud" {
		t.Fatalf("X-Hugo-Storage-Tier = %q, want cloud", rec302.Header().Get("X-Hugo-Storage-Tier"))
	}

	dlResp, err := http.Get(loc)
	if err != nil {
		t.Fatalf("follow signed GET redirect: %v", err)
	}
	got, err := io.ReadAll(dlResp.Body)
	_ = dlResp.Body.Close()
	if err != nil || dlResp.StatusCode != http.StatusOK {
		t.Fatalf("signed GET status=%d err=%v", dlResp.StatusCode, err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("downloaded bytes = %q, want %q", got, payload)
	}

	// 2. JSON response with Accept: application/json -> 200 with download_url.
	rec200 := doJSON(t, fx.router, http.MethodGet, "/api/v1/blobs/"+digest, ownerTok, nil, map[string]string{
		"Accept": "application/json",
	})
	if rec200.Code != http.StatusOK {
		t.Fatalf("owner@acme.test getBlob JSON status=%d body=%s, want 200", rec200.Code, rec200.Body.String())
	}
	var gotBlob gen.Blob
	if err := json.Unmarshal(rec200.Body.Bytes(), &gotBlob); err != nil {
		t.Fatalf("decode getBlob JSON: %v", err)
	}
	if gotBlob.DownloadUrl == nil || *gotBlob.DownloadUrl == "" {
		t.Fatalf("getBlob JSON missing download_url")
	}
}

// TestAC5_SeededApproverForbiddenAndGlobex404 verifies AC-5:
// Given seeded persona `approver@acme.test` (missing `blob:read` and `blob:write`),
// Casbin answers 403; `viewer@acme.test` is allowed `blob:read` but denied
// `blob:write` (403); `owner@globex.test` addressing Acme's blob gets 404.
func TestAC5_SeededApproverForbiddenAndGlobex404(t *testing.T) {
	fx := setupBlobsFixture(t)
	ownerTok := mintToken(t, "owner@acme.test", "acme")
	approverTok := mintToken(t, "approver@acme.test", "acme")
	viewerTok := mintToken(t, "viewer@acme.test", "acme")
	globexTok := mintToken(t, "owner@globex.test", "globex")

	payload := []byte("casbin-policy-boundary-blob")
	digest := sha256Hex(payload)
	size := int64(len(payload))
	ct := "application/octet-stream"
	uploadAndFinalize(t, fx, ownerTok, payload, ct, "", "", "")

	// approver@acme.test lacks blob:read -> 403 forbidden.
	appGet := doJSON(t, fx.router, http.MethodGet, "/api/v1/blobs/"+digest, approverTok, nil, nil)
	if appGet.Code != http.StatusForbidden {
		t.Fatalf("approver@acme.test getBlob status=%d body=%s, want 403", appGet.Code, appGet.Body.String())
	}
	var appProb httpx.Problem
	if err := json.Unmarshal(appGet.Body.Bytes(), &appProb); err != nil {
		t.Fatalf("decode approver 403 problem: %v", err)
	}
	if appProb.Code != httpx.CodeForbidden {
		t.Fatalf("approver 403 code=%q, want %q", appProb.Code, httpx.CodeForbidden)
	}

	// approver@acme.test lacks blob:write -> 403 forbidden.
	appPost := doJSON(t, fx.router, http.MethodPost, "/api/v1/blobs/uploads", approverTok, gen.CreateBlobUploadJSONRequestBody{
		"sha256": digest, "size": size, "content_type": ct,
	}, nil)
	if appPost.Code != http.StatusForbidden {
		t.Fatalf("approver@acme.test createBlobUpload status=%d, want 403", appPost.Code)
	}

	// viewer@acme.test has blob:read (allowed) but lacks blob:write (403).
	viewerGet := doJSON(t, fx.router, http.MethodGet, "/api/v1/blobs/"+digest, viewerTok, nil, nil)
	if viewerGet.Code != http.StatusFound {
		t.Fatalf("viewer@acme.test getBlob status=%d, want 302", viewerGet.Code)
	}
	viewerPost := doJSON(t, fx.router, http.MethodPost, "/api/v1/blobs/uploads", viewerTok, gen.CreateBlobUploadJSONRequestBody{
		"sha256": digest, "size": size, "content_type": ct,
	}, nil)
	if viewerPost.Code != http.StatusForbidden {
		t.Fatalf("viewer@acme.test createBlobUpload status=%d, want 403", viewerPost.Code)
	}

	// owner@globex.test addressing acme's blob -> 404 (other tenant object).
	globexGet := doJSON(t, fx.router, http.MethodGet, "/api/v1/blobs/"+digest, globexTok, nil, nil)
	if globexGet.Code != http.StatusNotFound {
		t.Fatalf("owner@globex.test getBlob(acme) status=%d, want 404", globexGet.Code)
	}

	// Auth refusal and blob logs must never leak email addresses.
	rawLogs := fx.logBuf.String()
	for _, forbidden := range []string{"approver@acme.test", "viewer@acme.test", "owner@globex.test", "owner@acme.test"} {
		if strings.Contains(rawLogs, forbidden) {
			t.Fatalf("email %q leaked into logs: %s", forbidden, rawLogs)
		}
	}
}

// TestAC6_IngressLikeUploadAndSideEffects verifies AC-6:
// Exercises the full wired `hugo-cloud` API app (`corestore.WireApp`,
// `prodcap.WireCloud`, `enforcer.WireApp`, `blobs.WireApp`) using a dev JWT
// minted for `owner@acme.test` (`POST /api/v1/blobs/uploads` -> PUT -> finalize
// -> `GET /api/v1/blobs/{sha}`) and confirms all DB rows and structured
// `tun.sync_blobs` log side effects.
func TestAC6_IngressLikeUploadAndSideEffects(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "cloud_wired_blobs.db")
	gcsDouble := newTestGCSDouble(t)

	// Prepare migrated SQLite DB with seeded acme org, user, Casbin policy, and price_list.
	fixedNow := time.Now().UTC().Truncate(time.Second)
	clk := fakes.NewFakeClock(fixedNow)
	runner, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	_ = runner.Close()

	core, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: dbPath})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = core.Close() })
	if err := core.Migrate(ctx); err != nil {
		t.Fatalf("core.Migrate: %v", err)
	}
	sqlDB, err := core.DB().DB()
	if err != nil {
		t.Fatalf("core.DB().DB(): %v", err)
	}
	if err := devices.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("devices.MigrateSQLiteCloudTables: %v", err)
	}
	if err := prodcap.MigrateSQLite(ctx, sqlDB); err != nil {
		t.Fatalf("prodcap.MigrateSQLite: %v", err)
	}
	bilStore, err := storebilling.New(storebilling.DialectSQLite, core.DB(), storebilling.WithClock(clk))
	if err != nil {
		t.Fatalf("storebilling.New: %v", err)
	}
	if err := bilStore.MigrateSQLite(ctx); err != nil {
		t.Fatalf("bilStore.MigrateSQLite: %v", err)
	}
	if err := meter.ApplySQLiteSchema(ctx, core.DB()); err != nil {
		t.Fatalf("meter.ApplySQLiteSchema: %v", err)
	}
	if err := core.Accounts().Put(ctx, corestore.Account{ID: acmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: fixedNow}); err != nil {
		t.Fatalf("seed acme account: %v", err)
	}
	ownerName := "Owner Acme"
	if err := core.Users().Put(ctx, corestore.User{ID: acmeOwnerID, Email: "owner@acme.test", DisplayName: &ownerName, AuthType: "sso", Status: "active", CreatedAt: fixedNow}); err != nil {
		t.Fatalf("seed acme owner: %v", err)
	}
	if _, err := authzload.NewLoader(core, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("LoadDefault policy: %v", err)
	}
	mSeed, err := meter.New(bilStore, meter.WithClock(clk))
	if err != nil {
		t.Fatalf("meter.New seed: %v", err)
	}
	seedPriceList(t, ctx, mSeed)
	enfSeed, err := enforcer.New(enforcer.Config{DB: core.DB()})
	if err != nil {
		t.Fatalf("enforcer.New seed: %v", err)
	}
	if _, err := enfSeed.AddGroupingPolicy(ctx, enforcer.SubjectForUser(acmeOwnerID), "role:owner", enforcer.DomainForAccount(acmeAccountID)); err != nil {
		t.Fatalf("seed owner grant: %v", err)
	}
	_ = enfSeed.Close(ctx)

	// Boot a real hugo-cloud API app wired with core.store -> prodcap -> enforcer -> blobs.
	t.Setenv("HUGO_ENV", "local")
	t.Setenv("SESSION_SIGNING_KEY", testSigningKeyHex)
	t.Setenv("STORAGE_EMULATOR_HOST", gcsDouble.server.URL)
	t.Setenv("BLOBS_BUCKET", "blobs")

	logBuf := &syncBuffer{}
	cloudApp, err := app.New(ctx, app.Config{
		Role:        app.RoleAPI,
		Env:         "local",
		BlobsBucket: "blobs",
	},
		app.WithClock(clk),
		app.WithTelemetryOptions(telemetry.WithLogWriter(logBuf)),
		app.WithRegistrations(
			func(a *app.App) {
				a.Repos.Register("core.store", core)
			},
			prodcap.WireCloud,
			enforcer.WireApp,
			blobs.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New(hugo-cloud api): %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })

	httpSrv := httptest.NewServer(cloudApp.Router)
	t.Cleanup(httpSrv.Close)

	// Mint dev JWT identically to `hugo dev token --user owner@acme.test`.
	token := mintToken(t, "owner@acme.test", "acme")
	payload := []byte("end-to-end hugo-cloud wired blob payload")
	digest := sha256Hex(payload)
	size := int64(len(payload))
	ct := "text/plain"
	devID := acmeDeviceID
	botID := acmeBotID
	runID := acmeRunID

	// 1. Initiate via HTTP on wired hugo-cloud server.
	reqBody, _ := json.Marshal(gen.CreateBlobUploadJSONRequestBody{
		"sha256":       digest,
		"size":         size,
		"content_type": ct,
		"device_id":    devID,
		"bot_id":       botID,
		"run_id":       runID,
	})
	initReq, _ := http.NewRequest(http.MethodPost, httpSrv.URL+"/api/v1/blobs/uploads", bytes.NewReader(reqBody))
	initReq.Header.Set("Authorization", "Bearer "+token)
	initReq.Header.Set("Content-Type", "application/json")
	initResp, err := http.DefaultClient.Do(initReq)
	if err != nil {
		t.Fatalf("POST /api/v1/blobs/uploads: %v", err)
	}
	initBytes, _ := io.ReadAll(initResp.Body)
	_ = initResp.Body.Close()
	if initResp.StatusCode != http.StatusOK {
		t.Fatalf("wired initiate status=%d body=%s", initResp.StatusCode, string(initBytes))
	}
	var initBlob gen.Blob
	if err := json.Unmarshal(initBytes, &initBlob); err != nil {
		t.Fatalf("decode wired initiate: %v", err)
	}
	if initBlob.Exists || initBlob.UploadUrl == nil {
		t.Fatalf("unexpected wired initiate response: %+v", initBlob)
	}

	// 2. PUT payload to signed URL.
	hdrs := map[string]string{}
	if initBlob.UploadHeaders != nil {
		hdrs = *initBlob.UploadHeaders
	}
	putSignedURL(t, *initBlob.UploadUrl, http.MethodPut, hdrs, payload)

	// 3. Finalize via HTTP.
	finBody, _ := json.Marshal(gen.CreateBlobUploadJSONRequestBody{
		"sha256":       digest,
		"size":         size,
		"content_type": ct,
		"finalize":     true,
		"device_id":    devID,
		"bot_id":       botID,
		"run_id":       runID,
	})
	finReq, _ := http.NewRequest(http.MethodPost, httpSrv.URL+"/api/v1/blobs/uploads", bytes.NewReader(finBody))
	finReq.Header.Set("Authorization", "Bearer "+token)
	finReq.Header.Set("Content-Type", "application/json")
	finResp, err := http.DefaultClient.Do(finReq)
	if err != nil {
		t.Fatalf("POST finalize: %v", err)
	}
	finBytes, _ := io.ReadAll(finResp.Body)
	_ = finResp.Body.Close()
	if finResp.StatusCode != http.StatusOK {
		t.Fatalf("wired finalize status=%d body=%s", finResp.StatusCode, string(finBytes))
	}

	// 4. GET blob via 302 redirect and follow to bytes.
	noRedirectClient := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	getReq, _ := http.NewRequest(http.MethodGet, httpSrv.URL+"/api/v1/blobs/"+digest, nil)
	getReq.Header.Set("Authorization", "Bearer "+token)
	getResp, err := noRedirectClient.Do(getReq)
	if err != nil {
		t.Fatalf("GET /api/v1/blobs/{sha}: %v", err)
	}
	_ = getResp.Body.Close()
	if getResp.StatusCode != http.StatusFound {
		t.Fatalf("wired GET status=%d, want 302", getResp.StatusCode)
	}
	loc := getResp.Header.Get("Location")
	if loc == "" {
		t.Fatalf("wired GET 302 missing Location header")
	}
	dlResp, err := http.Get(loc)
	if err != nil {
		t.Fatalf("download from Location: %v", err)
	}
	gotData, _ := io.ReadAll(dlResp.Body)
	_ = dlResp.Body.Close()
	if !bytes.Equal(gotData, payload) {
		t.Fatalf("downloaded bytes mismatch: got %q want %q", gotData, payload)
	}

	// 5. Verify structured `tun.sync_blobs` logs and zero secret/URL/email leakage.
	logs := logBuf.String()
	if !strings.Contains(logs, `"msg":"tun.sync_blobs"`) {
		t.Fatalf("expected structured tun.sync_blobs log event, got:\n%s", logs)
	}
	for _, wantField := range []string{`"account_id":"` + acmeAccountID + `"`, `"bot_id":"` + acmeBotID + `"`, `"run_id":"` + acmeRunID + `"`, `"outcome":"finalized"`} {
		if !strings.Contains(logs, wantField) {
			t.Fatalf("expected %s in tun.sync_blobs logs, got:\n%s", wantField, logs)
		}
	}
	for _, secret := range []string{"X-Goog-Signature", token, "owner@acme.test", testSigningKeyHex} {
		if strings.Contains(logs, secret) {
			t.Fatalf("sensitive string %q leaked into logs:\n%s", secret, logs)
		}
	}
}

// TestAC7_IdempotencyAndCleanLogging verifies AC-7:
// Idempotency-Key replays cached upload initiation responses safely, detects
// mismatched bodies with 409 idempotency_key_reuse, and rejects malformed keys
// with 400 invalid_request while never logging signed URLs or bearer tokens.
func TestAC7_IdempotencyAndCleanLogging(t *testing.T) {
	fx := setupBlobsFixture(t)
	ownerTok := mintToken(t, "owner@acme.test", "acme")

	payload1 := []byte("idempotent-payload-1")
	digest1 := sha256Hex(payload1)
	size1 := int64(len(payload1))
	ct := "application/octet-stream"

	// First call with Idempotency-Key.
	rec1 := doJSON(t, fx.router, http.MethodPost, "/api/v1/blobs/uploads", ownerTok, gen.CreateBlobUploadJSONRequestBody{
		"sha256": digest1, "size": size1, "content_type": ct,
	}, map[string]string{"Idempotency-Key": "upload-key-001"})
	if rec1.Code != http.StatusOK {
		t.Fatalf("first idempotent upload status=%d body=%s", rec1.Code, rec1.Body.String())
	}

	// Advance clock and replay with identical key + body -> MUST replay exact cached response.
	fx.clock.Advance(30 * time.Second)
	rec2 := doJSON(t, fx.router, http.MethodPost, "/api/v1/blobs/uploads", ownerTok, gen.CreateBlobUploadJSONRequestBody{
		"sha256": digest1, "size": size1, "content_type": ct,
	}, map[string]string{"Idempotency-Key": "upload-key-001"})
	if rec2.Code != http.StatusOK {
		t.Fatalf("replayed idempotent upload status=%d body=%s", rec2.Code, rec2.Body.String())
	}
	if rec1.Body.String() != rec2.Body.String() {
		t.Fatalf("idempotent replay body diverged:\nfirst:  %s\nsecond: %s", rec1.Body.String(), rec2.Body.String())
	}

	// Reuse same Idempotency-Key with different payload -> 409 idempotency_key_reuse.
	payload2 := []byte("different-payload-2")
	digest2 := sha256Hex(payload2)
	size2 := int64(len(payload2))
	recConflict := doJSON(t, fx.router, http.MethodPost, "/api/v1/blobs/uploads", ownerTok, gen.CreateBlobUploadJSONRequestBody{
		"sha256": digest2, "size": size2, "content_type": ct,
	}, map[string]string{"Idempotency-Key": "upload-key-001"})
	if recConflict.Code != http.StatusConflict {
		t.Fatalf("conflicting idempotency reuse status=%d body=%s, want 409", recConflict.Code, recConflict.Body.String())
	}

	// Invalid Idempotency-Key (>128 chars) -> 400 invalid_request.
	recBadKey := doJSON(t, fx.router, http.MethodPost, "/api/v1/blobs/uploads", ownerTok, gen.CreateBlobUploadJSONRequestBody{
		"sha256": digest2, "size": size2, "content_type": ct,
	}, map[string]string{"Idempotency-Key": strings.Repeat("k", 130)})
	if recBadKey.Code != http.StatusBadRequest {
		t.Fatalf("overlong idempotency key status=%d, want 400", recBadKey.Code)
	}

	// Confirm no forbidden telemetry SDKs or hand-rolled role checks exist in internal/cloud/blobs.
	for _, rel := range []string{"handlers.go", filepath.Join("gcs", "gcs.go")} {
		src, err := os.ReadFile(rel)
		if err != nil {
			t.Fatalf("ReadFile(%s): %v", rel, err)
		}
		text := string(src)
		for _, forbidden := range []string{"if role ==", "datadog", "dd-trace", "statsd", "prometheus"} {
			if strings.Contains(text, forbidden) {
				t.Fatalf("forbidden pattern %q found in %s", forbidden, rel)
			}
		}
	}
}

// TestAC_CR009_1_StorageTieringMetadataAndCloudDefault verifies CR-009 amendment:
// Companion blob writes default to `storage_tier=cloud` (`category=artifacts`),
// track `cloud_synced=false` on initiate and `cloud_synced=true` on finalize in
// `storage_object_tiers`, refresh `last_accessed_at` on `getBlob`, and expose
// signed download URLs without duplicating local copies.
func TestAC_CR009_1_StorageTieringMetadataAndCloudDefault(t *testing.T) {
	fx := setupBlobsFixture(t)
	ownerTok := mintToken(t, "owner@acme.test", "acme")
	acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)

	payload := []byte("companion artifact stored in cloud tier by default")
	digest := sha256Hex(payload)
	size := int64(len(payload))
	ct := "image/png"
	devID := acmeDeviceID

	// 1. Companion initiates upload omitting storage_tier & category -> defaults to cloud / artifacts.
	initRec := doJSON(t, fx.router, http.MethodPost, "/api/v1/blobs/uploads", ownerTok, gen.CreateBlobUploadJSONRequestBody{
		"sha256":       digest,
		"size":         size,
		"content_type": ct,
		"device_id":    devID,
	}, nil)
	if initRec.Code != http.StatusOK {
		t.Fatalf("CR-009 initiate status=%d body=%s", initRec.Code, initRec.Body.String())
	}
	var initBlob gen.Blob
	if err := json.Unmarshal(initRec.Body.Bytes(), &initBlob); err != nil {
		t.Fatalf("decode CR-009 initiate: %v", err)
	}
	if initBlob.StorageTier == nil || *initBlob.StorageTier != gen.StorageTierCloud {
		t.Fatalf("default storage_tier = %v, want cloud", initBlob.StorageTier)
	}
	if initBlob.Category == nil || *initBlob.Category != gen.Artifacts {
		t.Fatalf("default category = %v, want artifacts", initBlob.Category)
	}
	if initBlob.CloudSynced == nil || *initBlob.CloudSynced {
		t.Fatalf("initiate cloud_synced = %v, want false", initBlob.CloudSynced)
	}

	// Verify storage_object_tiers DB row exists with cloud_synced=false.
	page1, err := fx.prodStore.StorageObjectTiers().List(acmeCtx, ports.ListOpts{
		Filter: map[string]string{"device_id": devID, "blob_sha": digest},
	})
	if err != nil || len(page1.Items) != 1 {
		t.Fatalf("expected 1 storage_object_tiers row after initiate, got %d err=%v", len(page1.Items), err)
	}
	if page1.Items[0].Tier != "cloud" || page1.Items[0].CloudSynced {
		t.Fatalf("initiate tier row = %+v, want tier=cloud cloud_synced=false", page1.Items[0])
	}

	// 2. Upload bytes and finalize -> updates same row in-place to cloud_synced=true + returns download_url.
	hdrs := map[string]string{}
	if initBlob.UploadHeaders != nil {
		hdrs = *initBlob.UploadHeaders
	}
	putSignedURL(t, *initBlob.UploadUrl, http.MethodPut, hdrs, payload)

	fx.clock.Advance(2 * time.Minute)
	finRec := doJSON(t, fx.router, http.MethodPost, "/api/v1/blobs/uploads", ownerTok, gen.CreateBlobUploadJSONRequestBody{
		"sha256":       digest,
		"size":         size,
		"content_type": ct,
		"device_id":    devID,
		"finalize":     true,
	}, nil)
	if finRec.Code != http.StatusOK {
		t.Fatalf("CR-009 finalize status=%d body=%s", finRec.Code, finRec.Body.String())
	}
	var finBlob gen.Blob
	if err := json.Unmarshal(finRec.Body.Bytes(), &finBlob); err != nil {
		t.Fatalf("decode CR-009 finalize: %v", err)
	}
	if finBlob.CloudSynced == nil || !*finBlob.CloudSynced {
		t.Fatalf("finalize cloud_synced = %v, want true", finBlob.CloudSynced)
	}
	if finBlob.DownloadUrl == nil || *finBlob.DownloadUrl == "" {
		t.Fatalf("finalize missing signed download_url for companion streaming")
	}

	page2, err := fx.prodStore.StorageObjectTiers().List(acmeCtx, ports.ListOpts{
		Filter: map[string]string{"device_id": devID, "blob_sha": digest},
	})
	if err != nil || len(page2.Items) != 1 {
		t.Fatalf("expected 1 in-place updated tier row after finalize, got %d err=%v", len(page2.Items), err)
	}
	if page2.Items[0].ID != page1.Items[0].ID || !page2.Items[0].CloudSynced {
		t.Fatalf("finalize tier row = %+v, want same ID=%s and cloud_synced=true", page2.Items[0], page1.Items[0].ID)
	}

	// 3. Advance clock and read via getBlob -> last_accessed_at refreshes cleanly.
	fx.clock.Advance(10 * time.Minute)
	expectedAccess := fx.clock.Now().UTC()
	getRec := doJSON(t, fx.router, http.MethodGet, "/api/v1/blobs/"+digest+"?device_id="+devID+"&redirect=false", ownerTok, nil, nil)
	if getRec.Code != http.StatusOK {
		t.Fatalf("CR-009 getBlob status=%d body=%s", getRec.Code, getRec.Body.String())
	}
	var readBlob gen.Blob
	if err := json.Unmarshal(getRec.Body.Bytes(), &readBlob); err != nil {
		t.Fatalf("decode CR-009 getBlob: %v", err)
	}
	if readBlob.LastAccessedAt == nil || !readBlob.LastAccessedAt.Equal(expectedAccess) {
		t.Fatalf("readBlob.LastAccessedAt = %v, want %v", readBlob.LastAccessedAt, expectedAccess)
	}
	page3, err := fx.prodStore.StorageObjectTiers().List(acmeCtx, ports.ListOpts{
		Filter: map[string]string{"device_id": devID, "blob_sha": digest},
	})
	if err != nil || len(page3.Items) != 1 {
		t.Fatalf("list tier after read: len=%d err=%v", len(page3.Items), err)
	}
	if !page3.Items[0].LastAccessedAt.Equal(expectedAccess) {
		t.Fatalf("DB last_accessed_at = %v, want %v", page3.Items[0].LastAccessedAt, expectedAccess)
	}

	// 4. Explicit host/recordings/pinned=true metadata round-trips cleanly.
	recPayload := []byte("host-pinned-recording-chunk")
	recSHA := sha256Hex(recPayload)
	recSize := int64(len(recPayload))
	recInit := doJSON(t, fx.router, http.MethodPost, "/api/v1/blobs/uploads", ownerTok, gen.CreateBlobUploadJSONRequestBody{
		"sha256":       recSHA,
		"size":         recSize,
		"content_type": ct,
		"storage_tier": string(gen.StorageTierHost),
		"category":     string(gen.Recordings),
		"pinned":       true,
		"device_id":    devID,
	}, nil)
	if recInit.Code != http.StatusOK {
		t.Fatalf("host recording initiate status=%d body=%s", recInit.Code, recInit.Body.String())
	}
	var recInitBlob gen.Blob
	_ = json.Unmarshal(recInit.Body.Bytes(), &recInitBlob)
	if recInitBlob.StorageTier == nil || *recInitBlob.StorageTier != gen.StorageTierHost ||
		recInitBlob.Category == nil || *recInitBlob.Category != gen.Recordings ||
		recInitBlob.Pinned == nil || !*recInitBlob.Pinned {
		t.Fatalf("host recording tier metadata mismatch: %+v", recInitBlob)
	}
}

// TestAC_CR012_1_StorageMeteringAndOTelStorageBytes verifies CR-012 amendment:
// Blob upload finalization and signed GET egress record idempotent
// `kind=storage`, `call_kind=resource`, `provider=gcs`, `hosted_by=hugo_cloud`
// rows in `usage_ledger` with priced `billed_cost_micros > 0`, increment OTel
// `hugo.usage.storage_bytes{op=upload|egress,provider=gcs,hosted_by=hugo_cloud}`
// with zero entity IDs, and deduplicate replays without double-counting.
func TestAC_CR012_1_StorageMeteringAndOTelStorageBytes(t *testing.T) {
	fx := setupBlobsFixture(t)
	ownerTok := mintToken(t, "owner@acme.test", "acme")
	acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)

	// 1 MiB payload yields non-zero billed_cost_micros on both storage:gcs:standard
	// (20,000 micros/GB-month -> 21 micros) and storage:gcs:egress (120,000 micros/GB -> 126 micros).
	payload := bytes.Repeat([]byte("HUGO-BLOB-METER!"), 65536) // 1,048,576 bytes
	digest := sha256Hex(payload)
	size := int64(len(payload))
	ct := "application/octet-stream"

	// 1. Upload & finalize -> emits upload usage_ledger row + hugo.usage.storage_bytes{op=upload}.
	uploadAndFinalize(t, fx, ownerTok, payload, ct, acmeDeviceID, acmeBotID, acmeRunID)

	// Repeat finalize -> MUST deduplicate via `storage:<acct>:<sha>:upload` without double-counting.
	repeatFin := doJSON(t, fx.router, http.MethodPost, "/api/v1/blobs/uploads", ownerTok, gen.CreateBlobUploadJSONRequestBody{
		"sha256":       digest,
		"size":         size,
		"content_type": ct,
		"finalize":     true,
		"bot_id":       acmeBotID,
		"run_id":       acmeRunID,
	}, nil)
	if repeatFin.Code != http.StatusOK {
		t.Fatalf("repeat finalize status=%d body=%s", repeatFin.Code, repeatFin.Body.String())
	}

	// 2. Signed GET -> emits egress usage_ledger row + hugo.usage.storage_bytes{op=egress}.
	get1 := doJSON(t, fx.router, http.MethodGet, "/api/v1/blobs/"+digest, ownerTok, nil, nil)
	if get1.Code != http.StatusFound {
		t.Fatalf("first GET status=%d, want 302", get1.Code)
	}
	// Second GET -> MUST deduplicate via `storage:<acct>:<sha>:egress` without double-counting.
	get2 := doJSON(t, fx.router, http.MethodGet, "/api/v1/blobs/"+digest, ownerTok, nil, nil)
	if get2.Code != http.StatusFound {
		t.Fatalf("second GET status=%d, want 302", get2.Code)
	}

	// 3. Inspect usage_ledger rows for Acme directly and via UsageMeter.Summary.
	var rows []meter.UsageLedgerRow
	if err := fx.coreStore.DB().Where("account_id = ? AND kind = ?", acmeAccountID, string(ports.UsageKindStorage)).Find(&rows).Error; err != nil {
		t.Fatalf("query usage_ledger: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("expected exactly 2 deduplicated storage usage_ledger rows (upload + egress), got %d: %+v", len(rows), rows)
	}

	bySKU := map[string]meter.UsageLedgerRow{}
	for _, row := range rows {
		if row.SKU != nil {
			bySKU[*row.SKU] = row
		}
	}
	upRow, ok := bySKU[blobs.SKUStorageUpload]
	if !ok {
		t.Fatalf("missing %s row in usage_ledger", blobs.SKUStorageUpload)
	}
	if upRow.Kind != string(ports.UsageKindStorage) ||
		upRow.CallKind != string(ports.CallKindResource) ||
		upRow.Provider != "gcs" ||
		upRow.HostedBy != string(ports.HostedByHugoCloud) ||
		upRow.UnitKind != string(ports.UsageUnitGBMonth) ||
		upRow.Bytes != size ||
		upRow.BilledCostMicros <= 0 ||
		upRow.BotID == nil || *upRow.BotID != acmeBotID ||
		upRow.RunID == nil || *upRow.RunID != acmeRunID ||
		upRow.IdempotencyKey == nil || *upRow.IdempotencyKey != "storage:"+acmeAccountID+":"+digest+":upload" {
		t.Fatalf("unexpected upload usage_ledger row: %+v", upRow)
	}

	egRow, ok := bySKU[blobs.SKUStorageEgress]
	if !ok {
		t.Fatalf("missing %s row in usage_ledger", blobs.SKUStorageEgress)
	}
	if egRow.Kind != string(ports.UsageKindStorage) ||
		egRow.CallKind != string(ports.CallKindResource) ||
		egRow.Provider != "gcs" ||
		egRow.HostedBy != string(ports.HostedByHugoCloud) ||
		egRow.UnitKind != string(ports.UsageUnitGBEgress) ||
		egRow.Bytes != size ||
		egRow.BilledCostMicros <= 0 ||
		egRow.IdempotencyKey == nil || *egRow.IdempotencyKey != "storage:"+acmeAccountID+":"+digest+":egress" {
		t.Fatalf("unexpected egress usage_ledger row: %+v", egRow)
	}

	from := fx.clock.Now().Add(-time.Hour)
	to := fx.clock.Now().Add(time.Hour)
	summary, err := fx.usageMeter.Summary(acmeCtx, ports.UsageQuery{
		From:    &from,
		To:      &to,
		Kind:    ports.UsageKindStorage,
		GroupBy: ports.UsageGroupBySKU,
	})
	if err != nil {
		t.Fatalf("usageMeter.Summary: %v", err)
	}
	if summary.TotalEvents != 2 || summary.TotalBilledCostMicros != upRow.BilledCostMicros+egRow.BilledCostMicros {
		t.Fatalf("unexpected storage summary: %+v", summary)
	}

	// 4. Collect OTel metrics and verify hugo.usage.storage_bytes counts & bounded attributes.
	var rm metricdata.ResourceMetrics
	if err := fx.metricReader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("metricReader.Collect: %v", err)
	}

	storageBytesByOp := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != telemetry.MetricUsageStorageBytes {
				continue
			}
			sumData, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("hugo.usage.storage_bytes unexpected data type %T", m.Data)
			}
			for _, dp := range sumData.DataPoints {
				var op, provider, hostedBy string
				for _, kv := range dp.Attributes.ToSlice() {
					k := string(kv.Key)
					if k == "account_id" || k == "bot_id" || k == "run_id" || k == "sha256" || k == "user_id" {
						t.Fatalf("forbidden entity ID attribute %q found on %s", k, telemetry.MetricUsageStorageBytes)
					}
					switch k {
					case "op":
						op = kv.Value.AsString()
					case "provider":
						provider = kv.Value.AsString()
					case "hosted_by":
						hostedBy = kv.Value.AsString()
					}
				}
				if provider != "gcs" || hostedBy != string(ports.HostedByHugoCloud) {
					t.Fatalf("unexpected storage_bytes attrs: op=%q provider=%q hosted_by=%q", op, provider, hostedBy)
				}
				storageBytesByOp[op] += dp.Value
			}
		}
	}

	if storageBytesByOp["upload"] != size {
		t.Fatalf("hugo.usage.storage_bytes{op=upload} = %d, want %d (must not double-count replay)", storageBytesByOp["upload"], size)
	}
	if storageBytesByOp["egress"] != size {
		t.Fatalf("hugo.usage.storage_bytes{op=egress} = %d, want %d (must not double-count replay)", storageBytesByOp["egress"], size)
	}
}

// ============================================================================
// Round 1 Bugbot Regression Tests (Defects #1, #2, #4, #5, #6)
// ============================================================================

// TestBugbot1_PostFinalizeOverwriteAndConcurrentPurgeIsolation verifies Defect #1:
//  1. Upload URLs target isolated per-upload staging keys, so an earlier issued
//     `upload_url` cannot overwrite a canonical blob after another upload finalizes.
//  2. A concurrent corrupt upload failing SHA-256 verification purges ONLY its own
//     staging object and NEVER deletes an already-promoted canonical blob.
func TestBugbot1_PostFinalizeOverwriteAndConcurrentPurgeIsolation(t *testing.T) {
	fx := setupBlobsFixture(t)
	ownerTok := mintToken(t, "owner@acme.test", "acme")
	acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)

	payload := []byte("immutable canonical blob content!")
	digest := sha256Hex(payload)
	size := int64(len(payload))
	ct := "application/octet-stream"

	// Client A initiates upload -> receives staged upload URL #1.
	initA := doJSON(t, fx.router, http.MethodPost, "/api/v1/blobs/uploads", ownerTok, gen.CreateBlobUploadJSONRequestBody{
		"sha256": digest, "size": size, "content_type": ct,
	}, nil)
	if initA.Code != http.StatusOK {
		t.Fatalf("client A initiate status=%d body=%s", initA.Code, initA.Body.String())
	}
	var blobA gen.Blob
	_ = json.Unmarshal(initA.Body.Bytes(), &blobA)
	if blobA.UploadUrl == nil {
		t.Fatalf("client A upload_url missing")
	}
	parsedA, err := url.Parse(*blobA.UploadUrl)
	if err != nil {
		t.Fatalf("parse client A upload_url: %v", err)
	}
	targetA := parsedA.Path
	if nameParam := parsedA.Query().Get("name"); nameParam != "" {
		targetA = "/" + nameParam
	}
	if !strings.Contains(targetA, "/staging/"+digest+"/") {
		t.Fatalf("client A upload_url=%q target=%q does not target isolated staging key", *blobA.UploadUrl, targetA)
	}

	// Client B initiates upload -> receives distinct staged upload URL #2.
	initB := doJSON(t, fx.router, http.MethodPost, "/api/v1/blobs/uploads", ownerTok, gen.CreateBlobUploadJSONRequestBody{
		"sha256": digest, "size": size, "content_type": ct,
	}, nil)
	if initB.Code != http.StatusOK {
		t.Fatalf("client B initiate status=%d body=%s", initB.Code, initB.Body.String())
	}
	var blobB gen.Blob
	_ = json.Unmarshal(initB.Body.Bytes(), &blobB)
	if blobB.UploadUrl == nil || *blobB.UploadUrl == *blobA.UploadUrl {
		t.Fatalf("expected distinct per-upload staging URLs: A=%v B=%v", blobA.UploadUrl, blobB.UploadUrl)
	}

	// Client C initiates upload -> uploads corrupt bytes of same length before finalize.
	initC := doJSON(t, fx.router, http.MethodPost, "/api/v1/blobs/uploads", ownerTok, gen.CreateBlobUploadJSONRequestBody{
		"sha256": digest, "size": size, "content_type": ct,
	}, nil)
	var blobC gen.Blob
	_ = json.Unmarshal(initC.Body.Bytes(), &blobC)
	corrupt := bytes.Repeat([]byte("Z"), len(payload))
	putSignedURL(t, *blobC.UploadUrl, http.MethodPut, *blobC.UploadHeaders, corrupt)

	// Client B uploads valid bytes and finalizes -> promotes canonical blob.
	putSignedURL(t, *blobB.UploadUrl, http.MethodPut, *blobB.UploadHeaders, payload)
	finB := doJSON(t, fx.router, http.MethodPost, "/api/v1/blobs/uploads", ownerTok, gen.CreateBlobUploadJSONRequestBody{
		"sha256": digest, "size": size, "content_type": ct, "finalize": true,
	}, nil)
	if finB.Code != http.StatusOK {
		t.Fatalf("client B finalize status=%d body=%s", finB.Code, finB.Body.String())
	}

	// Now Client A attempts a post-finalize PUT of corrupt bytes using its earlier issued URL.
	putSignedURL(t, *blobA.UploadUrl, http.MethodPut, *blobA.UploadHeaders, corrupt)

	// Verify canonical blob is STILL present and holds exact verified bytes (uncorrupted!).
	rc, _, err := fx.gcsStore.Get(acmeCtx, digest)
	if err != nil {
		t.Fatalf("canonical blob missing after post-finalize stale PUT: %v", err)
	}
	gotBytes, _ := io.ReadAll(rc)
	_ = rc.Close()
	if !bytes.Equal(gotBytes, payload) {
		t.Fatalf("canonical blob overwritten by stale upload_url! got=%q want=%q", gotBytes, payload)
	}

	// Verify concurrent corrupt-upload finalize (before metadata commit) never purges a canonical blob:
	// start a separate digest where valid + corrupt staging objects both exist, and finalize succeeds
	// while purging ONLY the corrupt staging object.
	payload2 := []byte("concurrent-safe-blob-payload-data")
	digest2 := sha256Hex(payload2)
	size2 := int64(len(payload2))

	uGoodInit := doJSON(t, fx.router, http.MethodPost, "/api/v1/blobs/uploads", ownerTok, gen.CreateBlobUploadJSONRequestBody{
		"sha256": digest2, "size": size2, "content_type": ct,
	}, nil)
	var uGood gen.Blob
	_ = json.Unmarshal(uGoodInit.Body.Bytes(), &uGood)
	putSignedURL(t, *uGood.UploadUrl, http.MethodPut, *uGood.UploadHeaders, payload2)

	uBadInit := doJSON(t, fx.router, http.MethodPost, "/api/v1/blobs/uploads", ownerTok, gen.CreateBlobUploadJSONRequestBody{
		"sha256": digest2, "size": size2, "content_type": ct,
	}, nil)
	var uBad gen.Blob
	_ = json.Unmarshal(uBadInit.Body.Bytes(), &uBad)
	putSignedURL(t, *uBad.UploadUrl, http.MethodPut, *uBad.UploadHeaders, bytes.Repeat([]byte("Q"), len(payload2)))

	// Finalize discovers the bad newest staging object, purges ONLY that staging object,
	// and promotes the verified staging object to canonical!
	fin2 := doJSON(t, fx.router, http.MethodPost, "/api/v1/blobs/uploads", ownerTok, gen.CreateBlobUploadJSONRequestBody{
		"sha256": digest2, "size": size2, "content_type": ct, "finalize": true,
	}, nil)
	if fin2.Code != http.StatusOK {
		t.Fatalf("finalize with concurrent corrupt+valid staging status=%d body=%s, want 200", fin2.Code, fin2.Body.String())
	}
	rc2, _, err := fx.gcsStore.Get(acmeCtx, digest2)
	if err != nil {
		t.Fatalf("canonical blob2 missing: %v", err)
	}
	got2, _ := io.ReadAll(rc2)
	_ = rc2.Close()
	if !bytes.Equal(got2, payload2) {
		t.Fatalf("canonical blob2 mismatch: got=%q want=%q", got2, payload2)
	}
}

// TestBugbot2_EmulatorHostPublicURLFallback verifies Defect #2:
// When STORAGE_EMULATOR_HOST uses a Docker-internal service hostname
// (`http://fake-gcs-server:4443`) and STORAGE_PUBLIC_URL is unset, WireApp
// derives host-reachable `http://127.0.0.1:4443` signed URLs.
func TestBugbot2_EmulatorHostPublicURLFallback(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "cloud_emu_fallback.db")
	fixedNow := time.Now().UTC().Truncate(time.Second)
	clk := fakes.NewFakeClock(fixedNow)

	core, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: dbPath})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = core.Close() })
	if err := core.Migrate(ctx); err != nil {
		t.Fatalf("core.Migrate: %v", err)
	}
	sqlDB, _ := core.DB().DB()
	if err := devices.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("MigrateSQLiteCloudTables: %v", err)
	}
	if err := prodcap.MigrateSQLite(ctx, sqlDB); err != nil {
		t.Fatalf("prodcap.MigrateSQLite: %v", err)
	}
	if err := core.Accounts().Put(ctx, corestore.Account{ID: acmeAccountID, Name: "Acme", Slug: "acme", PlanID: "pro", CreatedAt: fixedNow}); err != nil {
		t.Fatalf("seed account: %v", err)
	}
	ownerName := "Owner Acme"
	if err := core.Users().Put(ctx, corestore.User{ID: acmeOwnerID, Email: "owner@acme.test", DisplayName: &ownerName, AuthType: "sso", Status: "active", CreatedAt: fixedNow}); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if _, err := authzload.NewLoader(core, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("LoadDefault: %v", err)
	}
	enfSeed, err := enforcer.New(enforcer.Config{DB: core.DB()})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	_, _ = enfSeed.AddGroupingPolicy(ctx, enforcer.SubjectForUser(acmeOwnerID), "role:owner", enforcer.DomainForAccount(acmeAccountID))
	_ = enfSeed.Close(ctx)

	gcsDouble := newTestGCSDouble(t)
	gcsDouble.publicHost = "fake-gcs-server:4443"
	origTransport := http.DefaultTransport
	if baseTr, ok := origTransport.(*http.Transport); ok {
		cloned := baseTr.Clone()
		cloned.DialContext = func(dialCtx context.Context, network, addr string) (net.Conn, error) {
			if addr == "fake-gcs-server:4443" || addr == "127.0.0.1:4443" {
				addr = gcsDouble.server.Listener.Addr().String()
			}
			return (&net.Dialer{}).DialContext(dialCtx, network, addr)
		}
		http.DefaultTransport = cloned
		t.Cleanup(func() { http.DefaultTransport = origTransport })
	}

	t.Setenv("HUGO_ENV", "local")
	t.Setenv("SESSION_SIGNING_KEY", testSigningKeyHex)
	t.Setenv("STORAGE_EMULATOR_HOST", "http://fake-gcs-server:4443")
	t.Setenv("STORAGE_PUBLIC_URL", "")
	t.Setenv("BLOBS_BUCKET", "blobs")

	cloudApp, err := app.New(ctx, app.Config{
		Role:        app.RoleAPI,
		Env:         "local",
		BlobsBucket: "blobs",
	},
		app.WithClock(clk),
		app.WithRegistrations(
			func(a *app.App) { a.Repos.Register("core.store", core) },
			prodcap.WireCloud,
			enforcer.WireApp,
			blobs.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })

	tok := mintToken(t, "owner@acme.test", "acme")
	payload := []byte("docker-fallback-check")
	digest := sha256Hex(payload)
	rec := doJSON(t, cloudApp.Router, http.MethodPost, "/api/v1/blobs/uploads", tok, gen.CreateBlobUploadJSONRequestBody{
		"sha256":       digest,
		"size":         int64(len(payload)),
		"content_type": "text/plain",
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("initiate status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out gen.Blob
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out.UploadUrl == nil || !strings.HasPrefix(*out.UploadUrl, "http://127.0.0.1:4443/upload/storage/v1/b/blobs/o?") {
		t.Fatalf("upload_url = %v, want host-reachable resumable URL http://127.0.0.1:4443/upload/storage/v1/b/blobs/o?...", out.UploadUrl)
	}

	// Execute real PUT against 127.0.0.1:4443 while emulator enforces -public-host fake-gcs-server:4443.
	putReq, _ := http.NewRequest(http.MethodPut, *out.UploadUrl, bytes.NewReader(payload))
	if out.UploadHeaders != nil {
		for k, v := range *out.UploadHeaders {
			putReq.Header.Set(k, v)
		}
	}
	putResp, err := http.DefaultClient.Do(putReq)
	if err != nil {
		t.Fatalf("PUT to host-reachable emulator upload_url: %v", err)
	}
	_ = putResp.Body.Close()
	if putResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT status=%d, want 200 (must not 404 against -public-host fake-gcs-server:4443)", putResp.StatusCode)
	}

	finRec := doJSON(t, cloudApp.Router, http.MethodPost, "/api/v1/blobs/uploads", tok, gen.CreateBlobUploadJSONRequestBody{
		"sha256":       digest,
		"size":         int64(len(payload)),
		"content_type": "text/plain",
		"finalize":     true,
	}, nil)
	if finRec.Code != http.StatusOK {
		t.Fatalf("finalize status=%d body=%s", finRec.Code, finRec.Body.String())
	}

	// GET /api/v1/blobs/{sha} 302 Location MUST work with Host: 127.0.0.1:4443 too.
	getRec := doJSON(t, cloudApp.Router, http.MethodGet, "/api/v1/blobs/"+digest, tok, nil, nil)
	if getRec.Code != http.StatusFound {
		t.Fatalf("GET redirect status=%d body=%s", getRec.Code, getRec.Body.String())
	}
	loc := getRec.Header().Get("Location")
	if !strings.HasPrefix(loc, "http://127.0.0.1:4443/storage/v1/b/blobs/o/") {
		t.Fatalf("302 Location = %q, want host-reachable JSON media URL http://127.0.0.1:4443/storage/v1/b/blobs/o/...", loc)
	}
	dlResp, err := http.DefaultClient.Get(loc)
	if err != nil {
		t.Fatalf("GET download Location: %v", err)
	}
	dlBody, _ := io.ReadAll(dlResp.Body)
	_ = dlResp.Body.Close()
	if dlResp.StatusCode != http.StatusOK || !bytes.Equal(dlBody, payload) {
		t.Fatalf("download Location returned (%d, %q), want (200, %q)", dlResp.StatusCode, dlBody, payload)
	}
}

// TestBugbot4_SignedUploadEnforcesDeclaredLength verifies Defect #4:
// Issued signed PUT URLs bind X-Goog-Content-Length-Range in X-Goog-SignedHeaders
// and reject oversized PUT writes directly at object storage before finalize.
func TestBugbot4_SignedUploadEnforcesDeclaredLength(t *testing.T) {
	fx := setupBlobsFixture(t)
	ownerTok := mintToken(t, "owner@acme.test", "acme")

	payload := []byte("16-byte-payload!")
	digest := sha256Hex(payload)
	rec := doJSON(t, fx.router, http.MethodPost, "/api/v1/blobs/uploads", ownerTok, gen.CreateBlobUploadJSONRequestBody{
		"sha256":       digest,
		"size":         int64(len(payload)),
		"content_type": "application/octet-stream",
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("initiate status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out gen.Blob
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out.UploadHeaders == nil || (*out.UploadHeaders)["X-Goog-Content-Length-Range"] != "16,16" {
		t.Fatalf("upload_headers = %v, want X-Goog-Content-Length-Range=16,16", out.UploadHeaders)
	}
	if (*out.UploadHeaders)["X-Goog-If-Generation-Match"] != "0" {
		t.Fatalf("upload_headers = %v, want X-Goog-If-Generation-Match=0", out.UploadHeaders)
	}
	u, err := url.Parse(*out.UploadUrl)
	if err != nil {
		t.Fatalf("url.Parse: %v", err)
	}
	if !strings.Contains(u.Query().Get("X-Goog-SignedHeaders"), "x-goog-content-length-range") {
		t.Fatalf("X-Goog-SignedHeaders=%q missing x-goog-content-length-range", u.Query().Get("X-Goog-SignedHeaders"))
	}

	// Sending 32 bytes against a 16-byte signed URL MUST fail at PUT time with 413.
	req, _ := http.NewRequest(http.MethodPut, *out.UploadUrl, bytes.NewReader(bytes.Repeat([]byte("A"), 32)))
	for k, v := range *out.UploadHeaders {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("oversized PUT: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized PUT status=%d, want 413", resp.StatusCode)
	}
}

// TestBugbot5_IdempotencyTTLNoTransientErrorCachingPrincipalScopeAndBound verifies Defect #5:
// 1. Idempotency TTL is strictly shorter than signed URL TTL so expired URLs are never replayed.
// 2. Transient 404 (pre-upload finalize) and 422 (hash mismatch) responses are NOT cached.
// 3. Idempotency keys are scoped per authenticated principal inside the same account.
// 4. Fallback in-memory idempotency store is bounded and evicts expired/oldest entries.
func TestBugbot5_IdempotencyTTLNoTransientErrorCachingPrincipalScopeAndBound(t *testing.T) {
	fx := setupBlobsFixture(t)
	ctx := context.Background()

	// Seed a second principal in the same `acme` account with blob:write (`role:owner`).
	const secondOwnerID = "01J00000000000000000000008"
	secondName := "Second Owner Acme"
	if err := fx.coreStore.Users().Put(ctx, corestore.User{
		ID: secondOwnerID, Email: "owner2@acme.test", DisplayName: &secondName,
		AuthType: "sso", Status: "active", CreatedAt: fx.clock.Now(),
	}); err != nil {
		t.Fatalf("seed second owner: %v", err)
	}
	if _, err := fx.enforcer.AddGroupingPolicy(ctx, enforcer.SubjectForUser(secondOwnerID), "role:owner", enforcer.DomainForAccount(acmeAccountID)); err != nil {
		t.Fatalf("grant second owner: %v", err)
	}

	owner1Tok := mintToken(t, "owner@acme.test", "acme")
	owner2Tok := mintToken(t, "owner2@acme.test", "acme")

	// 1. Idempotency TTL < min(uploadTTL=15m, downloadTTL=5m) -> 4m; advancing 4m1s MUST mint a fresh unexpired URL!
	p1 := []byte("idempotency-ttl-check")
	d1 := sha256Hex(p1)
	body1 := gen.CreateBlobUploadJSONRequestBody{
		"sha256": d1, "size": int64(len(p1)), "content_type": "text/plain",
	}
	r1 := doJSON(t, fx.router, http.MethodPost, "/api/v1/blobs/uploads", owner1Tok, body1, map[string]string{
		httpx.HeaderIdempotencyKey: "ttl-key-1",
	})
	if r1.Code != http.StatusOK {
		t.Fatalf("r1 status=%d body=%s", r1.Code, r1.Body.String())
	}
	var b1 gen.Blob
	_ = json.Unmarshal(r1.Body.Bytes(), &b1)

	fx.clock.Advance(4*time.Minute + time.Second)
	r2 := doJSON(t, fx.router, http.MethodPost, "/api/v1/blobs/uploads", owner1Tok, body1, map[string]string{
		httpx.HeaderIdempotencyKey: "ttl-key-1",
	})
	if r2.Code != http.StatusOK {
		t.Fatalf("r2 after expiry status=%d body=%s", r2.Code, r2.Body.String())
	}
	var b2 gen.Blob
	_ = json.Unmarshal(r2.Body.Bytes(), &b2)
	if *b2.UploadUrl == *b1.UploadUrl || !b2.UploadExpiresAt.After(*b1.UploadExpiresAt) {
		t.Fatalf("expected fresh unexpired upload_url after idempotency TTL elapsed: old=%v new=%v", b1.UploadExpiresAt, b2.UploadExpiresAt)
	}

	// 2. Pre-upload finalize (404) and wrong-hash finalize (422) MUST NOT be cached.
	p2 := []byte("retry-after-transient-err!")
	d2 := sha256Hex(p2)
	init2 := doJSON(t, fx.router, http.MethodPost, "/api/v1/blobs/uploads", owner1Tok, gen.CreateBlobUploadJSONRequestBody{
		"sha256": d2, "size": int64(len(p2)), "content_type": "text/plain",
	}, nil)
	var bInit2 gen.Blob
	_ = json.Unmarshal(init2.Body.Bytes(), &bInit2)

	finBody2 := gen.CreateBlobUploadJSONRequestBody{
		"sha256": d2, "size": int64(len(p2)), "content_type": "text/plain", "finalize": true,
	}
	// Finalize BEFORE PUT -> 404 (must NOT poison Idempotency-Key).
	preFin := doJSON(t, fx.router, http.MethodPost, "/api/v1/blobs/uploads", owner1Tok, finBody2, map[string]string{
		httpx.HeaderIdempotencyKey: "fin-retry-key",
	})
	if preFin.Code != http.StatusNotFound {
		t.Fatalf("pre-upload finalize status=%d, want 404", preFin.Code)
	}

	// Upload corrupt bytes -> finalize returns 422 (must NOT poison Idempotency-Key).
	putSignedURL(t, *bInit2.UploadUrl, http.MethodPut, *bInit2.UploadHeaders, bytes.Repeat([]byte("X"), len(p2)))
	badFin := doJSON(t, fx.router, http.MethodPost, "/api/v1/blobs/uploads", owner1Tok, finBody2, map[string]string{
		httpx.HeaderIdempotencyKey: "fin-retry-key",
	})
	if badFin.Code != http.StatusUnprocessableEntity {
		t.Fatalf("corrupt finalize status=%d, want 422", badFin.Code)
	}

	// Re-initiate, upload valid bytes, retry finalize with the EXACT SAME Idempotency-Key -> 200 OK!
	init2Retry := doJSON(t, fx.router, http.MethodPost, "/api/v1/blobs/uploads", owner1Tok, gen.CreateBlobUploadJSONRequestBody{
		"sha256": d2, "size": int64(len(p2)), "content_type": "text/plain",
	}, nil)
	var bInit2Retry gen.Blob
	_ = json.Unmarshal(init2Retry.Body.Bytes(), &bInit2Retry)
	putSignedURL(t, *bInit2Retry.UploadUrl, http.MethodPut, *bInit2Retry.UploadHeaders, p2)

	okFin := doJSON(t, fx.router, http.MethodPost, "/api/v1/blobs/uploads", owner1Tok, finBody2, map[string]string{
		httpx.HeaderIdempotencyKey: "fin-retry-key",
	})
	if okFin.Code != http.StatusOK {
		t.Fatalf("retry finalize after 404/422 with same Idempotency-Key status=%d body=%s, want 200", okFin.Code, okFin.Body.String())
	}

	// 3. Principal scoping: owner1 and owner2 in same account using SAME Idempotency-Key
	// with different payloads MUST NOT collide (409) or replay each other's URLs.
	pA := []byte("principal-a-payload")
	pB := []byte("principal-b-different-payload")
	resA := doJSON(t, fx.router, http.MethodPost, "/api/v1/blobs/uploads", owner1Tok, gen.CreateBlobUploadJSONRequestBody{
		"sha256": sha256Hex(pA), "size": int64(len(pA)), "content_type": "text/plain",
	}, map[string]string{httpx.HeaderIdempotencyKey: "shared-client-key"})
	if resA.Code != http.StatusOK {
		t.Fatalf("owner1 status=%d body=%s", resA.Code, resA.Body.String())
	}
	resB := doJSON(t, fx.router, http.MethodPost, "/api/v1/blobs/uploads", owner2Tok, gen.CreateBlobUploadJSONRequestBody{
		"sha256": sha256Hex(pB), "size": int64(len(pB)), "content_type": "text/plain",
	}, map[string]string{httpx.HeaderIdempotencyKey: "shared-client-key"})
	if resB.Code != http.StatusOK {
		t.Fatalf("owner2 same key different body status=%d body=%s, want 200 (principal-isolated)", resB.Code, resB.Body.String())
	}
	var bA, bB gen.Blob
	_ = json.Unmarshal(resA.Body.Bytes(), &bA)
	_ = json.Unmarshal(resB.Body.Bytes(), &bB)
	if bA.Sha256 == bB.Sha256 || *bA.UploadUrl == *bB.UploadUrl {
		t.Fatalf("principal idempotency cross-replay detected: A=%+v B=%+v", bA, bB)
	}

	// 4. Bounded fallback memory idempotency store evicts oldest entries cleanly.
	boundedH, err := blobs.NewHandler(blobs.Config{
		Blobs:                 fx.gcsStore,
		Meta:                  fx.devStore.Blobs,
		Clock:                 fx.clock,
		IdempotencyMaxEntries: 2,
	})
	if err != nil {
		t.Fatalf("NewHandler(bounded): %v", err)
	}
	boundedRouter := chi.NewRouter()
	mw, _ := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer: fx.enforcer, Authenticator: fx.authn, Auditor: enforcer.NewMemoryAuditRecorder(),
	})
	boundedRouter.Use(mw.Handler)
	gen.HandlerFromMux(blobs.WrapServer(gen.Unimplemented{}, boundedH), boundedRouter)

	for i := 0; i < 3; i++ {
		fx.clock.Advance(time.Second)
		data := []byte("bounded-entry-" + strconv.Itoa(i))
		rec := doJSON(t, boundedRouter, http.MethodPost, "/api/v1/blobs/uploads", owner1Tok, gen.CreateBlobUploadJSONRequestBody{
			"sha256": sha256Hex(data), "size": int64(len(data)), "content_type": "text/plain",
		}, map[string]string{httpx.HeaderIdempotencyKey: "k-" + strconv.Itoa(i)})
		if rec.Code != http.StatusOK {
			t.Fatalf("bounded key k-%d status=%d", i, rec.Code)
		}
	}
	// k-0 was oldest and evicted by maxEntries=2, so reusing k-0 with a different payload succeeds (200) instead of 409!
	evictedReuse := doJSON(t, boundedRouter, http.MethodPost, "/api/v1/blobs/uploads", owner1Tok, gen.CreateBlobUploadJSONRequestBody{
		"sha256": sha256Hex([]byte("brand-new-after-evict")), "size": int64(21), "content_type": "text/plain",
	}, map[string]string{httpx.HeaderIdempotencyKey: "k-0"})
	if evictedReuse.Code != http.StatusOK {
		t.Fatalf("evicted k-0 reuse status=%d, want 200", evictedReuse.Code)
	}
}

// TestBugbot6_TierMetadataPreservationAndDeviceIsolation verifies Defect #6:
//  1. Omitting storage_tier/category/pinned on finalize or deduped createBlobUpload
//     preserves existing non-default (host/recordings/pinned=true) values and updates
//     the existing row in place without creating duplicate `artifacts` rows.
//  2. GetBlob without `device_id` does NOT cross-mutate any device's `last_accessed_at`.
//  3. GetBlob with explicit `device_id` refreshes ONLY that device's row safely under concurrency.
func TestBugbot6_TierMetadataPreservationAndDeviceIsolation(t *testing.T) {
	fx := setupBlobsFixture(t)
	ownerTok := mintToken(t, "owner@acme.test", "acme")
	acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)

	const dev1 = acmeDeviceID
	const dev2 = "01J00000000000000000000102"
	payload := []byte("pinned-host-recording-segment-bytes")
	digest := sha256Hex(payload)
	size := int64(len(payload))
	ct := "video/mp4"

	// 1. Initiate with explicit storage_tier=host, category=recordings, pinned=true on dev1.
	initRec := doJSON(t, fx.router, http.MethodPost, "/api/v1/blobs/uploads", ownerTok, gen.CreateBlobUploadJSONRequestBody{
		"sha256":       digest,
		"size":         size,
		"content_type": ct,
		"storage_tier": string(gen.StorageTierHost),
		"category":     string(gen.Recordings),
		"pinned":       true,
		"device_id":    dev1,
	}, nil)
	if initRec.Code != http.StatusOK {
		t.Fatalf("initiate status=%d body=%s", initRec.Code, initRec.Body.String())
	}
	var initBlob gen.Blob
	_ = json.Unmarshal(initRec.Body.Bytes(), &initBlob)
	putSignedURL(t, *initBlob.UploadUrl, http.MethodPut, *initBlob.UploadHeaders, payload)

	// 2. Finalize on dev1 OMITTING storage_tier, category, and pinned -> MUST preserve host/recordings/pinned=true!
	fx.clock.Advance(1 * time.Minute)
	finRec := doJSON(t, fx.router, http.MethodPost, "/api/v1/blobs/uploads", ownerTok, gen.CreateBlobUploadJSONRequestBody{
		"sha256":       digest,
		"size":         size,
		"content_type": ct,
		"device_id":    dev1,
		"finalize":     true,
	}, nil)
	if finRec.Code != http.StatusOK {
		t.Fatalf("finalize status=%d body=%s", finRec.Code, finRec.Body.String())
	}
	var finBlob gen.Blob
	_ = json.Unmarshal(finRec.Body.Bytes(), &finBlob)
	if *finBlob.StorageTier != gen.StorageTierHost || *finBlob.Category != gen.Recordings || !*finBlob.Pinned {
		t.Fatalf("finalize clobbered tier metadata: tier=%v cat=%v pinned=%v", *finBlob.StorageTier, *finBlob.Category, *finBlob.Pinned)
	}

	// Verify there is STILL exactly 1 row (no duplicate `artifacts` row created!).
	rowsAfterFin, err := fx.prodStore.StorageObjectTiers().List(acmeCtx, ports.ListOpts{
		Filter: map[string]string{"device_id": dev1, "blob_sha": digest},
	})
	if err != nil || len(rowsAfterFin.Items) != 1 {
		t.Fatalf("expected 1 tier row after finalize, got %d err=%v", len(rowsAfterFin.Items), err)
	}
	rFin := rowsAfterFin.Items[0]
	if rFin.Tier != "host" || rFin.Category != "recordings" || !rFin.Pinned || !rFin.CloudSynced {
		t.Fatalf("DB tier row clobbered after finalize: %+v", rFin)
	}

	// 3. Deduped initiate on dev1 OMITTING optional fields -> MUST preserve host/recordings/pinned=true!
	fx.clock.Advance(1 * time.Minute)
	dedupeTime := fx.clock.Now().UTC()
	dedupeRec := doJSON(t, fx.router, http.MethodPost, "/api/v1/blobs/uploads", ownerTok, gen.CreateBlobUploadJSONRequestBody{
		"sha256":       digest,
		"size":         size,
		"content_type": ct,
		"device_id":    dev1,
	}, nil)
	if dedupeRec.Code != http.StatusOK {
		t.Fatalf("dedupe status=%d body=%s", dedupeRec.Code, dedupeRec.Body.String())
	}
	var dedupeBlob gen.Blob
	_ = json.Unmarshal(dedupeRec.Body.Bytes(), &dedupeBlob)
	if *dedupeBlob.StorageTier != gen.StorageTierHost || *dedupeBlob.Category != gen.Recordings || !*dedupeBlob.Pinned {
		t.Fatalf("dedupe clobbered tier metadata: tier=%v cat=%v pinned=%v", *dedupeBlob.StorageTier, *dedupeBlob.Category, *dedupeBlob.Pinned)
	}

	// Also create a second device row (dev2) with local_cache/artifacts/pinned=false.
	dedupeDev2 := doJSON(t, fx.router, http.MethodPost, "/api/v1/blobs/uploads", ownerTok, gen.CreateBlobUploadJSONRequestBody{
		"sha256":       digest,
		"size":         size,
		"content_type": ct,
		"storage_tier": string(gen.StorageTierLocalCache),
		"category":     string(gen.Artifacts),
		"pinned":       false,
		"device_id":    dev2,
	}, nil)
	if dedupeDev2.Code != http.StatusOK {
		t.Fatalf("dev2 dedupe status=%d", dedupeDev2.Code)
	}

	// 4. Advance clock and call GET /api/v1/blobs/{sha} WITHOUT device_id ->
	// MUST NOT touch dev1's or dev2's last_accessed_at!
	fx.clock.Advance(15 * time.Minute)
	noDevGet := doJSON(t, fx.router, http.MethodGet, "/api/v1/blobs/"+digest+"?redirect=false", ownerTok, nil, nil)
	if noDevGet.Code != http.StatusOK {
		t.Fatalf("GET without device_id status=%d body=%s", noDevGet.Code, noDevGet.Body.String())
	}
	rowsDev1Check, _ := fx.prodStore.StorageObjectTiers().List(acmeCtx, ports.ListOpts{
		Filter: map[string]string{"device_id": dev1, "blob_sha": digest},
	})
	if !rowsDev1Check.Items[0].LastAccessedAt.Equal(dedupeTime) {
		t.Fatalf("GET without device_id mutated dev1 last_accessed_at=%v, want untouched %v", rowsDev1Check.Items[0].LastAccessedAt, dedupeTime)
	}
	rowsDev2Check, _ := fx.prodStore.StorageObjectTiers().List(acmeCtx, ports.ListOpts{
		Filter: map[string]string{"device_id": dev2, "blob_sha": digest},
	})
	if !rowsDev2Check.Items[0].LastAccessedAt.Equal(dedupeTime) {
		t.Fatalf("GET without device_id mutated dev2 last_accessed_at=%v, want untouched %v", rowsDev2Check.Items[0].LastAccessedAt, dedupeTime)
	}

	// 5. GET with explicit device_id=dev1 refreshes ONLY dev1 (preserving host/recordings/pinned=true)
	// and leaves dev2 untouched, even under concurrent calls (-race).
	fx.clock.Advance(5 * time.Minute)
	explicitReadTime := fx.clock.Now().UTC()
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			if idx%2 == 0 {
				rec := doJSON(t, fx.router, http.MethodGet, "/api/v1/blobs/"+digest+"?device_id="+dev1+"&redirect=false", ownerTok, nil, nil)
				if rec.Code != http.StatusOK {
					t.Errorf("concurrent GET dev1 status=%d", rec.Code)
				}
			} else {
				rec := doJSON(t, fx.router, http.MethodPost, "/api/v1/blobs/uploads", ownerTok, gen.CreateBlobUploadJSONRequestBody{
					"sha256": digest, "size": size, "content_type": ct, "device_id": dev1, "finalize": true,
				}, nil)
				if rec.Code != http.StatusOK {
					t.Errorf("concurrent finalize dev1 status=%d", rec.Code)
				}
			}
		}(i)
	}
	wg.Wait()

	rowsDev1Final, _ := fx.prodStore.StorageObjectTiers().List(acmeCtx, ports.ListOpts{
		Filter: map[string]string{"device_id": dev1, "blob_sha": digest},
	})
	if len(rowsDev1Final.Items) != 1 ||
		rowsDev1Final.Items[0].Tier != "host" ||
		rowsDev1Final.Items[0].Category != "recordings" ||
		!rowsDev1Final.Items[0].Pinned ||
		!rowsDev1Final.Items[0].LastAccessedAt.Equal(explicitReadTime) {
		t.Fatalf("dev1 final tier row unexpected: %+v", rowsDev1Final.Items)
	}
	rowsDev2Final, _ := fx.prodStore.StorageObjectTiers().List(acmeCtx, ports.ListOpts{
		Filter: map[string]string{"device_id": dev2, "blob_sha": digest},
	})
	if !rowsDev2Final.Items[0].LastAccessedAt.Equal(dedupeTime) {
		t.Fatalf("dev2 was unexpectedly mutated by dev1 GET: got %v, want %v", rowsDev2Final.Items[0].LastAccessedAt, dedupeTime)
	}
}

type foreignTxSpy struct {
	calls atomic.Int32
}

func (s *foreignTxSpy) InTx(ctx context.Context, fn func(context.Context) error) error {
	s.calls.Add(1)
	return fn(ctx)
}

// TestRound2Bugbot2_WireAppPairsTierStoreWithMatchingProdcapTx verifies Round 2 Bugbot #2:
// When a different store (such as *mcpskills.Store in cmd/hugo-cloud/wire.go) sets a.Tx
// before prodcap registers StorageObjectTierRepo, blobs.WireApp MUST NOT bind TierTx to
// the mismatched a.Tx; it must pair StorageObjectTierRepo with its matching *prodcap.Store
// so List and Put execute inside one real SQL transaction (with Postgres RLS app.account_id).
func TestRound2Bugbot2_WireAppPairsTierStoreWithMatchingProdcapTx(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "round2_bugbot2_tiertx.db")
	fixedNow := time.Now().UTC().Truncate(time.Second)
	clk := fakes.NewFakeClock(fixedNow)

	core, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: dbPath})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = core.Close() })
	if err := core.Migrate(ctx); err != nil {
		t.Fatalf("core.Migrate: %v", err)
	}
	sqlDB, _ := core.DB().DB()
	if err := devices.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("MigrateSQLiteCloudTables: %v", err)
	}
	if err := prodcap.MigrateSQLite(ctx, sqlDB); err != nil {
		t.Fatalf("prodcap.MigrateSQLite: %v", err)
	}
	if err := core.Accounts().Put(ctx, corestore.Account{ID: acmeAccountID, Name: "Acme", Slug: "acme", PlanID: "pro", CreatedAt: fixedNow}); err != nil {
		t.Fatalf("seed account: %v", err)
	}
	ownerName := "Owner Acme"
	if err := core.Users().Put(ctx, corestore.User{ID: acmeOwnerID, Email: "owner@acme.test", DisplayName: &ownerName, AuthType: "sso", Status: "active", CreatedAt: fixedNow}); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if _, err := authzload.NewLoader(core, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("LoadDefault: %v", err)
	}
	enfSeed, err := enforcer.New(enforcer.Config{DB: core.DB()})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	_, _ = enfSeed.AddGroupingPolicy(ctx, enforcer.SubjectForUser(acmeOwnerID), "role:owner", enforcer.DomainForAccount(acmeAccountID))
	_ = enfSeed.Close(ctx)

	gcsDouble := newTestGCSDouble(t)
	foreignTx := &foreignTxSpy{}
	registeredProd, err := prodcap.NewFromGORM(core.DB(), prodcap.DialectSQLite, prodcap.WithClock(clk))
	if err != nil {
		t.Fatalf("prodcap.NewFromGORM: %v", err)
	}

	t.Setenv("HUGO_ENV", "local")
	t.Setenv("SESSION_SIGNING_KEY", testSigningKeyHex)
	t.Setenv("STORAGE_EMULATOR_HOST", gcsDouble.server.URL)
	t.Setenv("STORAGE_PUBLIC_URL", "")
	t.Setenv("BLOBS_BUCKET", "blobs")

	cloudApp, err := app.New(ctx, app.Config{
		Role:        app.RoleAPI,
		Env:         "local",
		BlobsBucket: "blobs",
	},
		app.WithClock(clk),
		app.WithRegistrations(
			func(a *app.App) {
				a.Repos.Register("core.store", core)
				// Simulate mcpskills.WireCloud setting a.Tx BEFORE prodcap registers its repo.
				a.Tx = foreignTx
				a.Repos.Register(prodcap.RepoNameStorageObjectTiers, registeredProd.StorageObjectTiers())
			},
			enforcer.WireApp,
			blobs.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })

	tok := mintToken(t, "owner@acme.test", "acme")
	payload := []byte("paired-prodcap-tx-payload")
	digest := sha256Hex(payload)
	const devID = "01J00000000000000000000091"

	initRec := doJSON(t, cloudApp.Router, http.MethodPost, "/api/v1/blobs/uploads", tok, gen.CreateBlobUploadJSONRequestBody{
		"sha256":       digest,
		"size":         int64(len(payload)),
		"content_type": "text/plain",
		"device_id":    devID,
	}, nil)
	if initRec.Code != http.StatusOK {
		t.Fatalf("initiate status=%d body=%s", initRec.Code, initRec.Body.String())
	}
	var initOut gen.Blob
	_ = json.Unmarshal(initRec.Body.Bytes(), &initOut)
	putReq, _ := http.NewRequest(http.MethodPut, *initOut.UploadUrl, bytes.NewReader(payload))
	for k, v := range *initOut.UploadHeaders {
		putReq.Header.Set(k, v)
	}
	putResp, err := http.DefaultClient.Do(putReq)
	if err != nil {
		t.Fatalf("PUT signed upload: %v", err)
	}
	_ = putResp.Body.Close()
	if putResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT status=%d, want 200", putResp.StatusCode)
	}

	finRec := doJSON(t, cloudApp.Router, http.MethodPost, "/api/v1/blobs/uploads", tok, gen.CreateBlobUploadJSONRequestBody{
		"sha256":       digest,
		"size":         int64(len(payload)),
		"content_type": "text/plain",
		"device_id":    devID,
		"storage_tier": "host",
		"category":     "recordings",
		"pinned":       true,
		"finalize":     true,
	}, nil)
	if finRec.Code != http.StatusOK {
		t.Fatalf("finalize status=%d body=%s", finRec.Code, finRec.Body.String())
	}

	// Mismatched a.Tx (mcpskills stand-in) MUST NEVER be invoked for tier mutations.
	if got := foreignTx.calls.Load(); got != 0 {
		t.Fatalf("mismatched foreign a.Tx was called %d times, want 0", got)
	}

	// Verify the storage_object_tiers row was persisted via the paired *prodcap.Store tx.
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	rows, err := registeredProd.StorageObjectTiers().List(acmeCtx, ports.ListOpts{
		Filter: map[string]string{"device_id": devID, "blob_sha": digest},
	})
	if err != nil {
		t.Fatalf("List storage_object_tiers: %v", err)
	}
	if len(rows.Items) != 1 || rows.Items[0].Tier != "host" || rows.Items[0].Category != "recordings" || !rows.Items[0].Pinned || !rows.Items[0].CloudSynced {
		t.Fatalf("persisted storage_object_tiers = %+v, want 1 row (host, recordings, pinned=true, cloud_synced=true)", rows.Items)
	}
}

// TestRound2Bugbot3_WireAppReadinessCheckAndLazyWorkloadIdentity verifies Round 2 Bugbot #3:
//  1. Hard configuration errors in blobs.WireApp MUST register a failing /readyz check so
//     the API never advertises Ready while /api/v1/blobs/* returns 501 Unimplemented.
//  2. Non-emulator Workload Identity startup (no static key / SigningEmail) MUST mount
//     blob routes and pass /readyz without blocking on eager metadata HTTP calls.
func TestRound2Bugbot3_WireAppReadinessCheckAndLazyWorkloadIdentity(t *testing.T) {
	setupCore := func(t *testing.T) *corestore.Store {
		t.Helper()
		ctx := context.Background()
		fixedNow := time.Now().UTC().Truncate(time.Second)
		core, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: filepath.Join(t.TempDir(), "r2b3.db")})
		if err != nil {
			t.Fatalf("corestore.Open: %v", err)
		}
		t.Cleanup(func() { _ = core.Close() })
		if err := core.Migrate(ctx); err != nil {
			t.Fatalf("core.Migrate: %v", err)
		}
		sqlDB, _ := core.DB().DB()
		if err := devices.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
			t.Fatalf("MigrateSQLiteCloudTables: %v", err)
		}
		if err := prodcap.MigrateSQLite(ctx, sqlDB); err != nil {
			t.Fatalf("prodcap.MigrateSQLite: %v", err)
		}
		if err := core.Accounts().Put(ctx, corestore.Account{ID: acmeAccountID, Name: "Acme", Slug: "acme", PlanID: "pro", CreatedAt: fixedNow}); err != nil {
			t.Fatalf("seed account: %v", err)
		}
		ownerName := "Owner Acme"
		if err := core.Users().Put(ctx, corestore.User{ID: acmeOwnerID, Email: "owner@acme.test", DisplayName: &ownerName, AuthType: "sso", Status: "active", CreatedAt: fixedNow}); err != nil {
			t.Fatalf("seed user: %v", err)
		}
		if _, err := authzload.NewLoader(core, nil).LoadDefault(ctx); err != nil {
			t.Fatalf("LoadDefault: %v", err)
		}
		enfSeed, err := enforcer.New(enforcer.Config{DB: core.DB()})
		if err != nil {
			t.Fatalf("enforcer.New: %v", err)
		}
		_, _ = enfSeed.AddGroupingPolicy(ctx, enforcer.SubjectForUser(acmeOwnerID), "role:owner", enforcer.DomainForAccount(acmeAccountID))
		_ = enfSeed.Close(ctx)
		return core
	}

	t.Run("hard_config_error_marks_readyz_not_ready", func(t *testing.T) {
		core := setupCore(t)
		t.Setenv("HUGO_ENV", "local")
		t.Setenv("SESSION_SIGNING_KEY", testSigningKeyHex)
		t.Setenv("STORAGE_EMULATOR_HOST", "")
		t.Setenv("GCS_SIGNING_EMAIL", "")
		t.Setenv("GCS_SIGNING_PRIVATE_KEY", "")
		t.Setenv("GCS_SERVICE_ACCOUNT_JSON", "")
		t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", "")

		cloudApp, err := app.New(context.Background(), app.Config{
			Role:        app.RoleAPI,
			Env:         "local",
			BlobsBucket: "INVALID!!BUCKET",
		}, app.WithRegistrations(
			func(a *app.App) { a.Repos.Register("core.store", core) },
			enforcer.WireApp,
			blobs.WireApp,
		))
		if err != nil {
			t.Fatalf("app.New: %v", err)
		}
		t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })

		rec := httptest.NewRecorder()
		cloudApp.Router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("GET /readyz with invalid blobs config status = %d, want 503 (body=%s)", rec.Code, rec.Body.String())
		}
		var body struct {
			Status string            `json:"status"`
			Checks map[string]string `json:"checks"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode /readyz: %v", err)
		}
		if body.Status != "not_ready" || body.Checks["blobs"] != "failed" {
			t.Fatalf("GET /readyz body = %+v, want status=not_ready and checks[blobs]=failed", body)
		}
	})

	t.Run("workload_identity_startup_mounts_routes_and_readyz_ok", func(t *testing.T) {
		core := setupCore(t)
		t.Setenv("HUGO_ENV", "local")
		t.Setenv("SESSION_SIGNING_KEY", testSigningKeyHex)
		t.Setenv("STORAGE_EMULATOR_HOST", "")
		t.Setenv("STORAGE_PUBLIC_URL", "")
		t.Setenv("GCS_SIGNING_EMAIL", "")
		t.Setenv("GCS_SIGNING_PRIVATE_KEY", "")
		t.Setenv("GCS_SERVICE_ACCOUNT_JSON", "")
		t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", "")

		cloudApp, err := app.New(context.Background(), app.Config{
			Role:        app.RoleAPI,
			Env:         "local",
			BlobsBucket: "hugo-prod-blobs",
		}, app.WithRegistrations(
			func(a *app.App) { a.Repos.Register("core.store", core) },
			enforcer.WireApp,
			blobs.WireApp,
		))
		if err != nil {
			t.Fatalf("app.New: %v", err)
		}
		t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })

		readyRec := httptest.NewRecorder()
		cloudApp.Router.ServeHTTP(readyRec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		if readyRec.Code != http.StatusOK {
			t.Fatalf("GET /readyz in Workload Identity mode = %d, want 200 (body=%s)", readyRec.Code, readyRec.Body.String())
		}

		// Blob routes MUST be mounted (not 501 Unimplemented); missing blob returns 404.
		tok := mintToken(t, "owner@acme.test", "acme")
		getRec := doJSON(t, cloudApp.Router, http.MethodGet, "/api/v1/blobs/"+strings.Repeat("f", 64), tok, nil, nil)
		if getRec.Code != http.StatusNotFound {
			t.Fatalf("GET /api/v1/blobs/{missing} status = %d, want 404 (not 501 Unimplemented); body=%s", getRec.Code, getRec.Body.String())
		}
	})
}

// TestRound2Bugbot4_ListStagedErrorReturns503NotFalse404 verifies Round 2 Bugbot #4:
// When a finalize request hits a replica whose in-memory stagingTracker does not hold
// the upload_id and ListStagedUploadIDs fails transiently, handleFinalizeStaged MUST
// return 503 Service Unavailable rather than swallowing the error into a false 404.
func TestRound2Bugbot4_ListStagedErrorReturns503NotFalse404(t *testing.T) {
	fx := setupBlobsFixture(t)
	ownerTok := mintToken(t, "owner@acme.test", "acme")

	payload := []byte("cross-replica-finalize-transient-list-error")
	digest := sha256Hex(payload)
	size := int64(len(payload))

	// 1. Replica A initiates the upload and client completes the staged PUT.
	initRec := doJSON(t, fx.router, http.MethodPost, "/api/v1/blobs/uploads", ownerTok, gen.CreateBlobUploadJSONRequestBody{
		"sha256":       digest,
		"size":         size,
		"content_type": "text/plain",
	}, nil)
	if initRec.Code != http.StatusOK {
		t.Fatalf("replica A initiate status=%d body=%s", initRec.Code, initRec.Body.String())
	}
	var initOut gen.Blob
	_ = json.Unmarshal(initRec.Body.Bytes(), &initOut)
	putReq, _ := http.NewRequest(http.MethodPut, *initOut.UploadUrl, bytes.NewReader(payload))
	for k, v := range *initOut.UploadHeaders {
		putReq.Header.Set(k, v)
	}
	putResp, err := http.DefaultClient.Do(putReq)
	if err != nil {
		t.Fatalf("PUT staged object: %v", err)
	}
	_ = putResp.Body.Close()
	if putResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT staged object status=%d, want 200", putResp.StatusCode)
	}

	// 2. Construct Replica B with an EMPTY in-memory stagingTracker sharing the
	// same GCS store, metadata repo, and authz enforcer.
	replicaBHandler, err := blobs.NewHandler(blobs.Config{
		Blobs:  fx.gcsStore,
		Meta:   fx.devStore.Blobs,
		Tiers:  fx.prodStore.StorageObjectTiers(),
		TierTx: fx.prodStore,
		Meter:  fx.usageMeter,
		Clock:  fx.clock,
		Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("blobs.NewHandler(replica B): %v", err)
	}
	replicaBMW, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      fx.enforcer,
		Authenticator: fx.authn,
		Auditor:       enforcer.NewMemoryAuditRecorder(),
		Logger:        slog.New(slog.NewJSONHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("enforcer.NewMiddleware(replica B): %v", err)
	}
	replicaBRouter := chi.NewRouter()
	replicaBRouter.Use(replicaBMW.Handler)
	gen.HandlerFromMux(blobs.WrapServer(gen.Unimplemented{}, replicaBHandler), replicaBRouter)

	// 3. Inject transient GCS listing failure -> Replica B MUST return 503 (NOT 404).
	fx.gcsDouble.failListStaged.Store(true)
	fin503 := doJSON(t, replicaBRouter, http.MethodPost, "/api/v1/blobs/uploads", ownerTok, gen.CreateBlobUploadJSONRequestBody{
		"sha256":       digest,
		"size":         size,
		"content_type": "text/plain",
		"finalize":     true,
	}, nil)
	if fin503.Code != http.StatusServiceUnavailable {
		t.Fatalf("finalize with failing ListStagedUploadIDs status=%d, want 503 (not false 404); body=%s", fin503.Code, fin503.Body.String())
	}
	var prob httpx.Problem
	if err := json.Unmarshal(fin503.Body.Bytes(), &prob); err != nil {
		t.Fatalf("decode 503 Problem: %v", err)
	}
	if prob.Code != httpx.CodeUnavailable {
		t.Fatalf("503 Problem code = %q, want %q", prob.Code, httpx.CodeUnavailable)
	}

	// 4. Once GCS listing recovers, the exact same finalize request on Replica B succeeds (200 OK).
	fx.gcsDouble.failListStaged.Store(false)
	finOK := doJSON(t, replicaBRouter, http.MethodPost, "/api/v1/blobs/uploads", ownerTok, gen.CreateBlobUploadJSONRequestBody{
		"sha256":       digest,
		"size":         size,
		"content_type": "text/plain",
		"finalize":     true,
	}, nil)
	if finOK.Code != http.StatusOK {
		t.Fatalf("finalize after ListStagedUploadIDs recovery status=%d body=%s", finOK.Code, finOK.Body.String())
	}

	// 5. Verify genuine missing upload (ListStagedUploadIDs succeeds with empty list)
	// STILL returns 404 Not Found.
	missingSHA := sha256Hex([]byte("never-uploaded-anywhere"))
	fin404 := doJSON(t, replicaBRouter, http.MethodPost, "/api/v1/blobs/uploads", ownerTok, gen.CreateBlobUploadJSONRequestBody{
		"sha256":       missingSHA,
		"size":         23,
		"content_type": "text/plain",
		"finalize":     true,
	}, nil)
	if fin404.Code != http.StatusNotFound {
		t.Fatalf("finalize genuinely missing object status=%d, want 404; body=%s", fin404.Code, fin404.Body.String())
	}
}

// TestRound3Bugbot1_WireAppSQLiteWithoutPreRegisteredProdcapPersistsTiers verifies Round 3 Bugbot:
// When blobs.WireApp wires against corestore on DialectSQLite without pre-registering
// prodcap in a.Repos, resolveTierStoreAndTx MUST unconditionally construct a paired
// *prodcap.Store over core.DB() (with zero HasTable startup probe) so storage_object_tiers
// rows persist and update end-to-end.
func TestRound3Bugbot1_WireAppSQLiteWithoutPreRegisteredProdcapPersistsTiers(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "round3_sqlite_no_prereg.db")
	fixedNow := time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(fixedNow)

	core, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: dbPath})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = core.Close() })
	if err := core.Migrate(ctx); err != nil {
		t.Fatalf("core.Migrate: %v", err)
	}
	sqlDB, _ := core.DB().DB()
	if err := devices.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("MigrateSQLiteCloudTables: %v", err)
	}
	if err := prodcap.MigrateSQLite(ctx, sqlDB); err != nil {
		t.Fatalf("prodcap.MigrateSQLite: %v", err)
	}
	if err := core.Accounts().Put(ctx, corestore.Account{ID: acmeAccountID, Name: "Acme", Slug: "acme", PlanID: "pro", CreatedAt: fixedNow}); err != nil {
		t.Fatalf("seed account: %v", err)
	}
	ownerName := "Owner Acme"
	if err := core.Users().Put(ctx, corestore.User{ID: acmeOwnerID, Email: "owner@acme.test", DisplayName: &ownerName, AuthType: "sso", Status: "active", CreatedAt: fixedNow}); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if _, err := authzload.NewLoader(core, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("LoadDefault: %v", err)
	}
	enfSeed, err := enforcer.New(enforcer.Config{DB: core.DB()})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	_, _ = enfSeed.AddGroupingPolicy(ctx, enforcer.SubjectForUser(acmeOwnerID), "role:owner", enforcer.DomainForAccount(acmeAccountID))
	_ = enfSeed.Close(ctx)

	gcsDouble := newTestGCSDouble(t)
	t.Setenv("HUGO_ENV", "local")
	t.Setenv("SESSION_SIGNING_KEY", testSigningKeyHex)
	t.Setenv("STORAGE_EMULATOR_HOST", gcsDouble.server.URL)
	t.Setenv("STORAGE_PUBLIC_URL", "")
	t.Setenv("BLOBS_BUCKET", "blobs")

	// Intentionally DO NOT register prodcap.store or prodcap.RepoNameStorageObjectTiers.
	cloudApp, err := app.New(ctx, app.Config{
		Role:        app.RoleAPI,
		Env:         "local",
		BlobsBucket: "blobs",
	},
		app.WithClock(clk),
		app.WithRegistrations(
			func(a *app.App) { a.Repos.Register("core.store", core) },
			enforcer.WireApp,
			blobs.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })

	tok := mintToken(t, "owner@acme.test", "acme")
	payload := []byte("sqlite-unconditional-prodcap-tier-persistence")
	digest := sha256Hex(payload)
	const devID = "01J00000000000000000000099"

	initRec := doJSON(t, cloudApp.Router, http.MethodPost, "/api/v1/blobs/uploads", tok, gen.CreateBlobUploadJSONRequestBody{
		"sha256":       digest,
		"size":         int64(len(payload)),
		"content_type": "text/plain",
		"device_id":    devID,
	}, nil)
	if initRec.Code != http.StatusOK {
		t.Fatalf("initiate status=%d body=%s", initRec.Code, initRec.Body.String())
	}
	var initOut gen.Blob
	_ = json.Unmarshal(initRec.Body.Bytes(), &initOut)
	putSignedURL(t, *initOut.UploadUrl, http.MethodPut, *initOut.UploadHeaders, payload)

	finRec := doJSON(t, cloudApp.Router, http.MethodPost, "/api/v1/blobs/uploads", tok, gen.CreateBlobUploadJSONRequestBody{
		"sha256":       digest,
		"size":         int64(len(payload)),
		"content_type": "text/plain",
		"device_id":    devID,
		"storage_tier": "host",
		"category":     "recordings",
		"pinned":       true,
		"finalize":     true,
	}, nil)
	if finRec.Code != http.StatusOK {
		t.Fatalf("finalize status=%d body=%s", finRec.Code, finRec.Body.String())
	}

	// Advance clock and GET with explicit device_id to prove read-path tier updates persist too.
	clk.Advance(10 * time.Minute)
	readTime := clk.Now().UTC()
	getRec := doJSON(t, cloudApp.Router, http.MethodGet, "/api/v1/blobs/"+digest+"?device_id="+devID+"&redirect=false", tok, nil, nil)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET blob status=%d body=%s", getRec.Code, getRec.Body.String())
	}

	verifyStore, err := prodcap.NewFromGORM(core.DB(), prodcap.DialectSQLite, prodcap.WithClock(clk))
	if err != nil {
		t.Fatalf("prodcap.NewFromGORM(verify): %v", err)
	}
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	rows, err := verifyStore.StorageObjectTiers().List(acmeCtx, ports.ListOpts{
		Filter: map[string]string{"device_id": devID, "blob_sha": digest},
	})
	if err != nil {
		t.Fatalf("List storage_object_tiers: %v", err)
	}
	if len(rows.Items) != 1 ||
		rows.Items[0].Tier != "host" ||
		rows.Items[0].Category != "recordings" ||
		!rows.Items[0].Pinned ||
		!rows.Items[0].CloudSynced ||
		!rows.Items[0].LastAccessedAt.Equal(readTime) {
		t.Fatalf("persisted storage_object_tiers = %+v, want 1 row (host, recordings, pinned=true, cloud_synced=true, last_accessed_at=%v)", rows.Items, readTime)
	}
}

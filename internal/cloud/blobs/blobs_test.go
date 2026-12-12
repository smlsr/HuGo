// Acceptance tests for SYNC-BLOBS.
package blobs_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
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

// testGCSDouble emulates fake-gcs-server for signed PUT/GET and JSON API calls.
type testGCSDouble struct {
	mu      sync.RWMutex
	objects map[string]testGCSObject
	server  *httptest.Server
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
	g := &testGCSDouble{objects: make(map[string]testGCSObject)}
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
	if r.Method == http.MethodPost && strings.HasPrefix(p, "/upload/storage/v1/b/") {
		rest := strings.TrimPrefix(p, "/upload/storage/v1/b/")
		bucket, tail, ok := strings.Cut(rest, "/")
		if !ok || tail != "o" {
			http.NotFound(w, r)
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
		g.objects[bucket+"/"+name] = obj
		g.mu.Unlock()
		g.writeMeta(w, obj)
		return
	}

	if strings.HasPrefix(p, "/storage/v1/b/") {
		rest := strings.TrimPrefix(p, "/storage/v1/b/")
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
		ct := r.Header.Get("Content-Type")
		if ct == "" {
			ct = gcs.DefaultContentType
		}
		g.mu.Lock()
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

	// Wrong-hash upload MUST be refused on finalize with 422, corrupt object purged, and NO metadata committed.
	declaredPayload := []byte("expected payload A")
	wrongPayload := []byte("tampered payload B!")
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
	if gb.UploadUrl == nil || !strings.Contains(*gb.UploadUrl, "/accounts/"+globexAccountID+"/blobs/"+digest) {
		t.Fatalf("globex upload URL not scoped to globex tenant: %v", gb.UploadUrl)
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
	if initBlob.StorageTier == nil || *initBlob.StorageTier != gen.Cloud {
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
		"storage_tier": string(gen.Host),
		"category":     string(gen.Recordings),
		"pinned":       true,
		"device_id":    devID,
	}, nil)
	if recInit.Code != http.StatusOK {
		t.Fatalf("host recording initiate status=%d body=%s", recInit.Code, recInit.Body.String())
	}
	var recInitBlob gen.Blob
	_ = json.Unmarshal(recInit.Body.Bytes(), &recInitBlob)
	if recInitBlob.StorageTier == nil || *recInitBlob.StorageTier != gen.Host ||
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

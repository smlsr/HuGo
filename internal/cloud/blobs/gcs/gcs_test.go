package gcs_test

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/cloud/blobs/gcs"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/conformance"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

// fakeGCSDouble implements both the GCS JSON API endpoints used by gcs.Store
// and the XML API signed-URL endpoints (`PUT/GET /{bucket}/{object}`) used by
// direct browser/companion uploads against `fake-gcs-server`.
type fakeGCSDouble struct {
	mu      sync.RWMutex
	objects map[string]fakeGCSObject
	server  *httptest.Server
}

type fakeGCSObject struct {
	bucket      string
	name        string
	contentType string
	data        []byte
	createdAt   time.Time
}

func newFakeGCSDouble(t *testing.T) *fakeGCSDouble {
	t.Helper()
	f := &fakeGCSDouble{
		objects: make(map[string]fakeGCSObject),
	}
	f.server = httptest.NewServer(http.HandlerFunc(f.serveHTTP))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeGCSDouble) key(bucket, name string) string {
	return bucket + "/" + name
}

func (f *fakeGCSDouble) serveHTTP(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	// 1. JSON upload endpoint: POST /upload/storage/v1/b/{bucket}/o?uploadType=media&name={object}
	if r.Method == http.MethodPost && strings.HasPrefix(p, "/upload/storage/v1/b/") {
		rest := strings.TrimPrefix(p, "/upload/storage/v1/b/")
		bucket, tail, ok := strings.Cut(rest, "/")
		if !ok || tail != "o" {
			http.NotFound(w, r)
			return
		}
		name := r.URL.Query().Get("name")
		if name == "" {
			http.Error(w, "missing object name", http.StatusBadRequest)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "read failed", http.StatusInternalServerError)
			return
		}
		ct := r.Header.Get("Content-Type")
		if ct == "" {
			ct = gcs.DefaultContentType
		}
		now := time.Now().UTC()
		f.mu.Lock()
		f.objects[f.key(bucket, name)] = fakeGCSObject{
			bucket:      bucket,
			name:        name,
			contentType: ct,
			data:        body,
			createdAt:   now,
		}
		f.mu.Unlock()
		f.writeMeta(w, fakeGCSObject{bucket: bucket, name: name, contentType: ct, data: body, createdAt: now})
		return
	}

	// 2. JSON object metadata / media / delete endpoint: /storage/v1/b/{bucket}/o/{escapedName}
	if strings.HasPrefix(p, "/storage/v1/b/") {
		rest := strings.TrimPrefix(p, "/storage/v1/b/")
		bucket, afterBucket, ok := strings.Cut(rest, "/o/")
		if !ok {
			http.NotFound(w, r)
			return
		}
		name, err := url.PathUnescape(afterBucket)
		if err != nil || name == "" {
			http.Error(w, "bad object name", http.StatusBadRequest)
			return
		}

		switch r.Method {
		case http.MethodGet:
			f.mu.RLock()
			obj, exists := f.objects[f.key(bucket, name)]
			f.mu.RUnlock()
			if !exists {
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
			f.writeMeta(w, obj)
			return
		case http.MethodDelete:
			f.mu.Lock()
			_, exists := f.objects[f.key(bucket, name)]
			delete(f.objects, f.key(bucket, name))
			f.mu.Unlock()
			if !exists {
				http.NotFound(w, r)
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
	}

	// 3. XML signed-URL endpoint: PUT/GET /{bucket}/{object...}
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
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "read error", http.StatusInternalServerError)
			return
		}
		ct := r.Header.Get("Content-Type")
		if ct == "" {
			ct = gcs.DefaultContentType
		}
		f.mu.Lock()
		f.objects[f.key(bucket, name)] = fakeGCSObject{
			bucket:      bucket,
			name:        name,
			contentType: ct,
			data:        body,
			createdAt:   time.Now().UTC(),
		}
		f.mu.Unlock()
		w.WriteHeader(http.StatusOK)
	case http.MethodGet:
		f.mu.RLock()
		obj, exists := f.objects[f.key(bucket, name)]
		f.mu.RUnlock()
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

func (f *fakeGCSDouble) writeMeta(w http.ResponseWriter, obj fakeGCSObject) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"name":        obj.name,
		"bucket":      obj.bucket,
		"contentType": obj.contentType,
		"size":        strconv.Itoa(len(obj.data)),
		"timeCreated": obj.createdAt.UTC().Format(time.RFC3339Nano),
	})
}

func (f *fakeGCSDouble) hasObject(bucket, name string) bool {
	f.mu.RLock()
	defer f.mu.RUnlock()
	_, ok := f.objects[f.key(bucket, name)]
	return ok
}

func TestGCSStore_ConformanceSuite(t *testing.T) {
	conformance.RunBlobsSuite(t, func(t *testing.T) ports.Blobs {
		t.Helper()
		srv := newFakeGCSDouble(t)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
		store, err := gcs.New(gcs.Config{
			Bucket:       "hugo-test-blobs",
			EmulatorHost: srv.server.URL,
			Clock:        clk,
		})
		if err != nil {
			t.Fatalf("gcs.New: %v", err)
		}
		return store
	})
}

func TestGCSStore_SignedPutAndGetRoundTrip(t *testing.T) {
	srv := newFakeGCSDouble(t)
	now := time.Date(2026, 12, 12, 15, 30, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(now)

	store, err := gcs.New(gcs.Config{
		Bucket:       "blobs",
		EmulatorHost: srv.server.URL,
		Clock:        clk,
	})
	if err != nil {
		t.Fatalf("gcs.New: %v", err)
	}

	acct := "01J00000000000000000000010"
	ctx := ports.WithAccount(context.Background(), acct)
	payload := []byte("hello signed gcs upload payload")
	sum := sha256.Sum256(payload)
	digest := hex.EncodeToString(sum[:])

	putSigned, err := store.SignUploadURL(ctx, ports.SignedUploadRequest{
		SHA256:      digest,
		Size:        int64(len(payload)),
		ContentType: "text/plain",
		TTL:         10 * time.Minute,
	})
	if err != nil {
		t.Fatalf("SignUploadURL: %v", err)
	}
	if putSigned.Exists {
		t.Fatalf("SignUploadURL Exists = true, want false")
	}
	if putSigned.Method != http.MethodPut {
		t.Fatalf("Method = %q, want PUT", putSigned.Method)
	}
	if !putSigned.ExpiresAt.Equal(now.Add(10 * time.Minute)) {
		t.Fatalf("ExpiresAt = %v, want %v", putSigned.ExpiresAt, now.Add(10*time.Minute))
	}
	if !strings.Contains(putSigned.URL, "/blobs/accounts/"+acct+"/blobs/"+digest) {
		t.Fatalf("signed PUT URL %q does not contain tenant-isolated object key", putSigned.URL)
	}

	// Execute real HTTP PUT directly against the signed URL.
	putReq, err := http.NewRequestWithContext(ctx, putSigned.Method, putSigned.URL, bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("NewRequest PUT: %v", err)
	}
	for k, v := range putSigned.Headers {
		putReq.Header.Set(k, v)
	}
	putResp, err := http.DefaultClient.Do(putReq)
	if err != nil {
		t.Fatalf("PUT signed URL: %v", err)
	}
	_ = putResp.Body.Close()
	if putResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT signed URL status = %d, want 200", putResp.StatusCode)
	}

	expectedObjName := ports.BlobObjectKey(acct, digest)
	if !srv.hasObject("blobs", expectedObjName) {
		t.Fatalf("object %q missing in fake GCS double", expectedObjName)
	}

	// Verify SignedUploadURL deduplicates once uploaded.
	dedupeResp, err := store.SignedUploadURL(ctx, ports.SignedUploadRequest{
		SHA256:      digest,
		Size:        int64(len(payload)),
		ContentType: "text/plain",
	})
	if err != nil {
		t.Fatalf("SignedUploadURL(dedupe): %v", err)
	}
	if !dedupeResp.Exists || dedupeResp.URL != "" {
		t.Fatalf("SignedUploadURL(dedupe) = %+v, want Exists=true and empty URL", dedupeResp)
	}

	// Issue signed GET URL and execute real HTTP GET.
	getSigned, err := store.SignedDownloadURL(ctx, digest, 5*time.Minute)
	if err != nil {
		t.Fatalf("SignedDownloadURL: %v", err)
	}
	if getSigned.Method != http.MethodGet {
		t.Fatalf("GET Method = %q, want GET", getSigned.Method)
	}
	if !getSigned.ExpiresAt.Equal(now.Add(5 * time.Minute)) {
		t.Fatalf("GET ExpiresAt = %v, want %v", getSigned.ExpiresAt, now.Add(5*time.Minute))
	}
	getResp, err := http.Get(getSigned.URL)
	if err != nil {
		t.Fatalf("GET signed URL: %v", err)
	}
	gotBytes, err := io.ReadAll(getResp.Body)
	_ = getResp.Body.Close()
	if err != nil {
		t.Fatalf("read signed GET body: %v", err)
	}
	if getResp.StatusCode != http.StatusOK {
		t.Fatalf("GET signed URL status = %d, want 200", getResp.StatusCode)
	}
	if !bytes.Equal(gotBytes, payload) {
		t.Fatalf("signed GET payload = %q, want %q", gotBytes, payload)
	}

	// Delete removes the object and returns ErrNotFound on repeat.
	if err := store.Delete(ctx, digest); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if err := store.Delete(ctx, digest); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("second Delete err = %v, want ErrNotFound", err)
	}
}

func TestGCSStore_RSAV4SignedURLFormatAndCryptoVerify(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}
	privPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(priv),
	})

	now := time.Date(2026, 12, 12, 16, 0, 0, 0, time.UTC)
	saJSON, err := json.Marshal(map[string]string{
		"type":         "service_account",
		"client_email": "blobs-signer@hugo-prod.iam.gserviceaccount.com",
		"private_key":  string(privPEM),
		"token_uri":    "https://oauth2.googleapis.com/token",
	})
	if err != nil {
		t.Fatalf("marshal saJSON: %v", err)
	}

	store, err := gcs.New(gcs.Config{
		Bucket:             "hugo-prod-blobs",
		ServiceAccountJSON: saJSON,
		Clock:              fakes.NewFakeClock(now),
	})
	if err != nil {
		t.Fatalf("gcs.New with SA JSON: %v", err)
	}

	acct := "01J00000000000000000000010"
	ctx := ports.WithAccount(context.Background(), acct)
	sum := sha256.Sum256([]byte("rsa-v4-test"))
	digest := hex.EncodeToString(sum[:])

	signed, err := store.SignedDownloadURL(ctx, digest, 5*time.Minute)
	if err != nil {
		t.Fatalf("SignedDownloadURL(RSA): %v", err)
	}

	parsed, err := url.Parse(signed.URL)
	if err != nil {
		t.Fatalf("url.Parse: %v", err)
	}
	if parsed.Scheme != "https" || parsed.Host != "storage.googleapis.com" {
		t.Fatalf("unexpected GCS URL host/scheme: %s://%s", parsed.Scheme, parsed.Host)
	}
	q := parsed.Query()
	if got := q.Get("X-Goog-Algorithm"); got != "GOOG4-RSA-SHA256" {
		t.Fatalf("X-Goog-Algorithm = %q, want GOOG4-RSA-SHA256", got)
	}
	if !strings.HasPrefix(q.Get("X-Goog-Credential"), "blobs-signer@hugo-prod.iam.gserviceaccount.com/20261212/auto/storage/goog4_request") {
		t.Fatalf("unexpected X-Goog-Credential: %q", q.Get("X-Goog-Credential"))
	}
	if got := q.Get("X-Goog-Date"); got != "20261212T160000Z" {
		t.Fatalf("X-Goog-Date = %q, want 20261212T160000Z", got)
	}
	if got := q.Get("X-Goog-Expires"); got != "300" {
		t.Fatalf("X-Goog-Expires = %q, want 300", got)
	}
	sigHex := q.Get("X-Goog-Signature")
	sigBytes, err := hex.DecodeString(sigHex)
	if err != nil || len(sigBytes) != 256 {
		t.Fatalf("expected 256-byte RSA signature hex, got len=%d err=%v", len(sigBytes), err)
	}

	// Independently verify RSA-SHA256 signature over the GCS V4 string-to-sign.
	canonicalQuery := strings.Join([]string{
		"X-Goog-Algorithm=" + url.QueryEscape(q.Get("X-Goog-Algorithm")),
		"X-Goog-Credential=" + url.QueryEscape(q.Get("X-Goog-Credential")),
		"X-Goog-Date=" + url.QueryEscape(q.Get("X-Goog-Date")),
		"X-Goog-Expires=" + url.QueryEscape(q.Get("X-Goog-Expires")),
		"X-Goog-SignedHeaders=" + url.QueryEscape(q.Get("X-Goog-SignedHeaders")),
	}, "&")
	canonicalRequest := strings.Join([]string{
		"GET",
		parsed.EscapedPath(),
		canonicalQuery,
		"host:storage.googleapis.com\n",
		"host",
		"UNSIGNED-PAYLOAD",
	}, "\n")
	crHash := sha256.Sum256([]byte(canonicalRequest))
	stringToSign := strings.Join([]string{
		"GOOG4-RSA-SHA256",
		"20261212T160000Z",
		"20261212/auto/storage/goog4_request",
		hex.EncodeToString(crHash[:]),
	}, "\n")
	stsHash := sha256.Sum256([]byte(stringToSign))
	if err := rsa.VerifyPKCS1v15(&priv.PublicKey, crypto.SHA256, stsHash[:], sigBytes); err != nil {
		t.Fatalf("RSA V4 signature verification failed: %v", err)
	}
}

func TestGCSStore_ValidationAndMaxSize(t *testing.T) {
	srv := newFakeGCSDouble(t)
	store, err := gcs.New(gcs.Config{
		Bucket:         "blobs",
		EmulatorHost:   srv.server.URL,
		MaxUploadBytes: 16,
	})
	if err != nil {
		t.Fatalf("gcs.New: %v", err)
	}

	// Path traversal account_id rejected.
	badCtx := ports.WithAccount(context.Background(), "../other")
	if _, err := store.Exists(badCtx, strings.Repeat("a", 64)); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("traversal account err = %v, want ErrInvalidInput", err)
	}

	// Oversized Put rejected.
	ctx := ports.WithAccount(context.Background(), "01J00000000000000000000010")
	if _, err := store.Put(ctx, bytes.NewReader(bytes.Repeat([]byte("x"), 32)), "application/octet-stream"); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("oversized Put err = %v, want ErrInvalidInput", err)
	}

	// Oversized SignUploadURL rejected.
	if _, err := store.SignUploadURL(ctx, ports.SignedUploadRequest{
		SHA256: strings.Repeat("a", 64),
		Size:   32,
	}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("oversized SignUploadURL err = %v, want ErrInvalidInput", err)
	}
}

package gcs_test

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/cloud/blobs/gcs"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/conformance"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

// fakeGCSDouble implements the GCS JSON API endpoints (including resumable
// uploads and media downloads, which do not require publicHostMatcher on
// fsouza/fake-gcs-server:1.52.3) and the XML API signed-URL endpoints
// (`PUT/GET /{bucket}/{object}`, which enforce publicHostMatcher when
// publicHost is configured).
type fakeGCSDouble struct {
	mu         sync.RWMutex
	objects    map[string]fakeGCSObject
	uploads    map[string]fakeResumableSession
	uploadSeq  int
	publicHost string
	server     *httptest.Server
}

type fakeResumableSession struct {
	bucket      string
	name        string
	contentType string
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
		uploads: make(map[string]fakeResumableSession),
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
	// 1. JSON upload endpoint:
	//    POST /upload/storage/v1/b/{bucket}/o?uploadType=media|resumable&name={object}
	//    PUT  /upload/storage/v1/b/{bucket}/o?uploadType=resumable&upload_id={id}
	// Matches fsouza/fake-gcs-server:1.52.3 (registered without publicHostMatcher).
	if strings.HasPrefix(p, "/upload/storage/v1/b/") {
		rest := strings.TrimPrefix(p, "/upload/storage/v1/b/")
		bucket, tail, ok := strings.Cut(rest, "/")
		if !ok || tail != "o" {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodPost {
			uploadType := r.URL.Query().Get("uploadType")
			if uploadType == "resumable" {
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
					http.Error(w, "missing object name", http.StatusBadRequest)
					return
				}
				ct := meta.ContentType
				if ct == "" {
					ct = r.Header.Get("X-Upload-Content-Type")
				}
				if ct == "" {
					ct = gcs.DefaultContentType
				}
				f.mu.Lock()
				if r.URL.Query().Get("ifGenerationMatch") == "0" {
					if _, exists := f.objects[f.key(bucket, name)]; exists {
						f.mu.Unlock()
						http.Error(w, "precondition failed", http.StatusPreconditionFailed)
						return
					}
				}
				f.uploadSeq++
				uid := fmt.Sprintf("resumable-%08d", f.uploadSeq)
				f.uploads[uid] = fakeResumableSession{
					bucket:      bucket,
					name:        name,
					contentType: ct,
				}
				f.mu.Unlock()
				base := f.server.URL
				if f.publicHost != "" {
					base = "http://" + f.publicHost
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
			if r.URL.Query().Get("ifGenerationMatch") == "0" {
				if _, exists := f.objects[f.key(bucket, name)]; exists {
					f.mu.Unlock()
					http.Error(w, "precondition failed", http.StatusPreconditionFailed)
					return
				}
			}
			obj := fakeGCSObject{
				bucket:      bucket,
				name:        name,
				contentType: ct,
				data:        body,
				createdAt:   now,
			}
			f.objects[f.key(bucket, name)] = obj
			f.mu.Unlock()
			f.writeMeta(w, obj)
			return
		}
		if r.Method == http.MethodPut {
			if r.URL.Query().Get("X-Goog-Signature") == "" {
				http.Error(w, "missing signature", http.StatusForbidden)
				return
			}
			uid := r.URL.Query().Get("upload_id")
			f.mu.RLock()
			sess, ok := f.uploads[uid]
			f.mu.RUnlock()
			if !ok || sess.bucket != bucket {
				http.Error(w, "upload session not found", http.StatusPreconditionFailed)
				return
			}
			body, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, "read failed", http.StatusInternalServerError)
				return
			}
			if rng := strings.TrimSpace(r.Header.Get("X-Goog-Content-Length-Range")); rng != "" {
				minStr, maxStr, hasRange := strings.Cut(rng, ",")
				if !hasRange {
					http.Error(w, "invalid content-length-range", http.StatusBadRequest)
					return
				}
				minLen, err1 := strconv.ParseInt(strings.TrimSpace(minStr), 10, 64)
				maxLen, err2 := strconv.ParseInt(strings.TrimSpace(maxStr), 10, 64)
				if err1 != nil || err2 != nil || minLen < 0 || maxLen < minLen {
					http.Error(w, "invalid content-length-range", http.StatusBadRequest)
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
			f.mu.Lock()
			if _, stillActive := f.uploads[uid]; !stillActive {
				f.mu.Unlock()
				http.Error(w, "upload session already consumed", http.StatusPreconditionFailed)
				return
			}
			if strings.TrimSpace(r.Header.Get("X-Goog-If-Generation-Match")) == "0" {
				if _, exists := f.objects[f.key(bucket, sess.name)]; exists {
					f.mu.Unlock()
					http.Error(w, "precondition failed", http.StatusPreconditionFailed)
					return
				}
			}
			delete(f.uploads, uid)
			obj := fakeGCSObject{
				bucket:      bucket,
				name:        sess.name,
				contentType: ct,
				data:        body,
				createdAt:   time.Now().UTC(),
			}
			f.objects[f.key(bucket, sess.name)] = obj
			f.mu.Unlock()
			f.writeMeta(w, obj)
			return
		}
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// 2. JSON object list / copy / metadata / media / delete endpoint: /storage/v1/b/{bucket}/o...
	if strings.HasPrefix(p, "/storage/v1/b/") {
		rest := strings.TrimPrefix(p, "/storage/v1/b/")

		// 2a. List objects: GET /storage/v1/b/{bucket}/o?prefix=...
		if r.Method == http.MethodGet && strings.HasSuffix(rest, "/o") {
			bucket := strings.TrimSuffix(rest, "/o")
			prefix := r.URL.Query().Get("prefix")
			f.mu.RLock()
			items := make([]map[string]any, 0)
			for _, obj := range f.objects {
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
			f.mu.RUnlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
			return
		}

		// 2b. Copy object: POST /storage/v1/b/{srcBucket}/o/{srcObj}/copyTo/b/{dstBucket}/o/{dstObj}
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
			if err1 != nil || err2 != nil || srcName == "" || dstName == "" {
				http.Error(w, "bad copy object name", http.StatusBadRequest)
				return
			}
			var override struct {
				ContentType string `json:"contentType"`
			}
			_ = json.NewDecoder(r.Body).Decode(&override)

			f.mu.Lock()
			srcObj, exists := f.objects[f.key(srcBucket, srcName)]
			if !exists {
				f.mu.Unlock()
				http.NotFound(w, r)
				return
			}
			if r.URL.Query().Get("ifGenerationMatch") == "0" {
				if _, dstExists := f.objects[f.key(dstBucket, dstName)]; dstExists {
					f.mu.Unlock()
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
			dstObj := fakeGCSObject{
				bucket:      dstBucket,
				name:        dstName,
				contentType: ct,
				data:        cp,
				createdAt:   time.Now().UTC(),
			}
			f.objects[f.key(dstBucket, dstName)] = dstObj
			f.mu.Unlock()
			f.writeMeta(w, dstObj)
			return
		}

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
	// Mirrors fsouza/fake-gcs-server publicHostMatcher: XML path-style routes
	// 404 when publicHost is set and r.Host does not match it.
	if f.publicHost != "" && r.Host != f.publicHost {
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
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "read error", http.StatusInternalServerError)
			return
		}
		if rng := strings.TrimSpace(r.Header.Get("X-Goog-Content-Length-Range")); rng != "" {
			minStr, maxStr, ok := strings.Cut(rng, ",")
			if !ok {
				http.Error(w, "invalid content-length-range", http.StatusBadRequest)
				return
			}
			minLen, err1 := strconv.ParseInt(strings.TrimSpace(minStr), 10, 64)
			maxLen, err2 := strconv.ParseInt(strings.TrimSpace(maxStr), 10, 64)
			if err1 != nil || err2 != nil || minLen < 0 || maxLen < minLen {
				http.Error(w, "invalid content-length-range", http.StatusBadRequest)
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
		f.mu.Lock()
		if strings.TrimSpace(r.Header.Get("X-Goog-If-Generation-Match")) == "0" {
			if _, exists := f.objects[f.key(bucket, name)]; exists {
				f.mu.Unlock()
				http.Error(w, "precondition failed", http.StatusPreconditionFailed)
				return
			}
		}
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
	parsedPut, err := url.Parse(putSigned.URL)
	if err != nil {
		t.Fatalf("url.Parse signed PUT URL: %v", err)
	}
	if parsedPut.Path != "/upload/storage/v1/b/blobs/o" || parsedPut.Query().Get("name") != ports.BlobObjectKey(acct, digest) {
		t.Fatalf("signed PUT URL %q does not target tenant-isolated object key %q", putSigned.URL, ports.BlobObjectKey(acct, digest))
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

func TestGCSStore_SignedUploadContentLengthAndWriteOnce(t *testing.T) {
	srv := newFakeGCSDouble(t)
	store, err := gcs.New(gcs.Config{
		Bucket:         "blobs",
		EmulatorHost:   srv.server.URL,
		MaxUploadBytes: 1024,
	})
	if err != nil {
		t.Fatalf("gcs.New: %v", err)
	}

	acct := "01J00000000000000000000010"
	ctx := ports.WithAccount(context.Background(), acct)
	payload := []byte("exact-length-payload")
	sum := sha256.Sum256(payload)
	digest := hex.EncodeToString(sum[:])

	// 1. Declared size > 0 binds exact X-Goog-Content-Length-Range and X-Goog-If-Generation-Match=0.
	signed, err := store.SignStagedUploadURL(ctx, "upload0000000001", ports.SignedUploadRequest{
		SHA256:      digest,
		Size:        int64(len(payload)),
		ContentType: "application/octet-stream",
		TTL:         5 * time.Minute,
	})
	if err != nil {
		t.Fatalf("SignStagedUploadURL: %v", err)
	}
	parsedURL, err := url.Parse(signed.URL)
	if err != nil {
		t.Fatalf("url.Parse: %v", err)
	}
	signedHdrs := parsedURL.Query().Get("X-Goog-SignedHeaders")
	for _, required := range []string{"content-type", "host", "x-goog-content-length-range", "x-goog-if-generation-match"} {
		if !strings.Contains(signedHdrs, required) {
			t.Fatalf("X-Goog-SignedHeaders=%q missing %q", signedHdrs, required)
		}
	}
	wantRange := strconv.Itoa(len(payload)) + "," + strconv.Itoa(len(payload))
	if got := signed.Headers["X-Goog-Content-Length-Range"]; got != wantRange {
		t.Fatalf("X-Goog-Content-Length-Range = %q, want %q", got, wantRange)
	}
	if got := signed.Headers["X-Goog-If-Generation-Match"]; got != "0" {
		t.Fatalf("X-Goog-If-Generation-Match = %q, want 0", got)
	}

	// Oversized PUT against exact-length signed URL MUST be rejected.
	bigReq, _ := http.NewRequestWithContext(ctx, signed.Method, signed.URL, bytes.NewReader(append(payload, []byte("extra")...)))
	for k, v := range signed.Headers {
		bigReq.Header.Set(k, v)
	}
	bigResp, err := http.DefaultClient.Do(bigReq)
	if err != nil {
		t.Fatalf("oversized PUT: %v", err)
	}
	_ = bigResp.Body.Close()
	if bigResp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized PUT status = %d, want 413", bigResp.StatusCode)
	}

	// Exact-size PUT succeeds once, then second PUT to same URL fails with 412.
	okReq, _ := http.NewRequestWithContext(ctx, signed.Method, signed.URL, bytes.NewReader(payload))
	for k, v := range signed.Headers {
		okReq.Header.Set(k, v)
	}
	okResp, err := http.DefaultClient.Do(okReq)
	if err != nil {
		t.Fatalf("exact PUT: %v", err)
	}
	_ = okResp.Body.Close()
	if okResp.StatusCode != http.StatusOK {
		t.Fatalf("exact PUT status = %d, want 200", okResp.StatusCode)
	}

	overwriteReq, _ := http.NewRequestWithContext(ctx, signed.Method, signed.URL, bytes.NewReader(payload))
	for k, v := range signed.Headers {
		overwriteReq.Header.Set(k, v)
	}
	overwriteResp, err := http.DefaultClient.Do(overwriteReq)
	if err != nil {
		t.Fatalf("repeat PUT: %v", err)
	}
	_ = overwriteResp.Body.Close()
	if overwriteResp.StatusCode != http.StatusPreconditionFailed {
		t.Fatalf("repeat PUT status = %d, want 412", overwriteResp.StatusCode)
	}

	// 2. Declared size == 0 binds bounded X-Goog-Content-Length-Range: 0,<maxUploadBytes>.
	zeroSigned, err := store.SignUploadURL(ctx, ports.SignedUploadRequest{
		SHA256:      digest,
		Size:        0,
		ContentType: "application/octet-stream",
	})
	if err != nil {
		t.Fatalf("SignUploadURL(size=0): %v", err)
	}
	if got := zeroSigned.Headers["X-Goog-Content-Length-Range"]; got != "0,1024" {
		t.Fatalf("size=0 X-Goog-Content-Length-Range = %q, want 0,1024", got)
	}
}

func TestGCSStore_StagedPromoteAtomicityAndIsolation(t *testing.T) {
	srv := newFakeGCSDouble(t)
	store, err := gcs.New(gcs.Config{
		Bucket:       "blobs",
		EmulatorHost: srv.server.URL,
	})
	if err != nil {
		t.Fatalf("gcs.New: %v", err)
	}

	acct := "01J00000000000000000000010"
	ctx := ports.WithAccount(context.Background(), acct)
	goodBytes := []byte("verified canonical content bytes")
	sum := sha256.Sum256(goodBytes)
	digest := hex.EncodeToString(sum[:])

	// Upload good bytes to staging upload A and corrupt bytes to staging upload B.
	u1, err := store.SignStagedUploadURL(ctx, "uploadgood000001", ports.SignedUploadRequest{
		SHA256: digest, Size: int64(len(goodBytes)), ContentType: "text/plain",
	})
	if err != nil {
		t.Fatalf("SignStagedUploadURL u1: %v", err)
	}
	u2, err := store.SignStagedUploadURL(ctx, "uploadbad0000002", ports.SignedUploadRequest{
		SHA256: digest, Size: int64(len(goodBytes)), ContentType: "text/plain",
	})
	if err != nil {
		t.Fatalf("SignStagedUploadURL u2: %v", err)
	}

	doPut := func(su ports.SignedURL, body []byte) {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, su.Method, su.URL, bytes.NewReader(body))
		for k, v := range su.Headers {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("PUT %s failed: err=%v status=%v", su.URL, err, resp)
		}
		_ = resp.Body.Close()
	}
	doPut(u1, goodBytes)
	corruptBytes := bytes.Repeat([]byte("X"), len(goodBytes))
	doPut(u2, corruptBytes)

	// ListStagedUploadIDs discovers both isolated staged uploads.
	ids, err := store.ListStagedUploadIDs(ctx, digest)
	if err != nil || len(ids) != 2 {
		t.Fatalf("ListStagedUploadIDs = %v (err=%v), want 2 IDs", ids, err)
	}

	// Promote upload A atomically to canonical key.
	if _, err := store.PromoteStaged(ctx, "uploadgood000001", digest, "text/plain"); err != nil {
		t.Fatalf("PromoteStaged(u1): %v", err)
	}
	// Attempting to promote corrupt upload B MUST NOT overwrite canonical object.
	if _, err := store.PromoteStaged(ctx, "uploadbad0000002", digest, "text/plain"); err != nil {
		t.Fatalf("PromoteStaged(u2) idempotent check: %v", err)
	}
	// Deleting staging upload B MUST NOT delete canonical object.
	if err := store.DeleteStaged(ctx, "uploadbad0000002", digest); err != nil {
		t.Fatalf("DeleteStaged(u2): %v", err)
	}

	rc, _, err := store.Get(ctx, digest)
	if err != nil {
		t.Fatalf("Get canonical blob after DeleteStaged: %v", err)
	}
	got, _ := io.ReadAll(rc)
	_ = rc.Close()
	if !bytes.Equal(got, goodBytes) {
		t.Fatalf("canonical blob corrupted: got %q, want %q", got, goodBytes)
	}
}

func TestGCSStore_EmulatorPublicEndpointFallback(t *testing.T) {
	// Internal Docker service hostname without PublicEndpoint -> 127.0.0.1:<port>.
	if got := gcs.DefaultEmulatorPublicEndpoint("http://fake-gcs-server:4443"); got != "http://127.0.0.1:4443" {
		t.Fatalf("DefaultEmulatorPublicEndpoint(fake-gcs-server) = %q, want http://127.0.0.1:4443", got)
	}
	if got := gcs.DefaultEmulatorPublicEndpoint("fake-gcs-server:4443"); got != "http://127.0.0.1:4443" {
		t.Fatalf("DefaultEmulatorPublicEndpoint(no scheme) = %q, want http://127.0.0.1:4443", got)
	}
	// Loopback, IP literals, and FQDNs remain unchanged.
	if got := gcs.DefaultEmulatorPublicEndpoint("http://127.0.0.1:49201"); got != "http://127.0.0.1:49201" {
		t.Fatalf("DefaultEmulatorPublicEndpoint(127.0.0.1) = %q, want unchanged", got)
	}
	if got := gcs.DefaultEmulatorPublicEndpoint("http://localhost:4443"); got != "http://localhost:4443" {
		t.Fatalf("DefaultEmulatorPublicEndpoint(localhost) = %q, want unchanged", got)
	}
	if got := gcs.DefaultEmulatorPublicEndpoint("https://gcs.hugo.localtest.me"); got != "https://gcs.hugo.localtest.me" {
		t.Fatalf("DefaultEmulatorPublicEndpoint(fqdn) = %q, want unchanged", got)
	}

	// Verify signed URLs from gcs.New with EmulatorHost=http://fake-gcs-server:4443
	// use http://127.0.0.1:4443 unless PublicEndpoint is explicitly overridden.
	double := newFakeGCSDouble(t)
	double.publicHost = "fake-gcs-server:4443"
	dialClient := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				if addr == "fake-gcs-server:4443" || addr == "127.0.0.1:4443" {
					addr = double.server.Listener.Addr().String()
				}
				return (&net.Dialer{}).DialContext(ctx, network, addr)
			},
		},
	}

	store, err := gcs.New(gcs.Config{
		Bucket:       "blobs",
		EmulatorHost: "http://fake-gcs-server:4443",
		HTTPClient:   dialClient,
	})
	if err != nil {
		t.Fatalf("gcs.New: %v", err)
	}
	ctx := ports.WithAccount(context.Background(), "01J00000000000000000000010")
	digest := strings.Repeat("a", 64)
	signedUp, err := store.SignStagedUploadURL(ctx, "uploadpub0000001", ports.SignedUploadRequest{
		SHA256: digest, Size: 10, ContentType: "text/plain",
	})
	if err != nil {
		t.Fatalf("SignStagedUploadURL: %v", err)
	}
	if !strings.HasPrefix(signedUp.URL, "http://127.0.0.1:4443/upload/storage/v1/b/blobs/o?") {
		t.Fatalf("emulator signed upload URL = %q, want http://127.0.0.1:4443/upload/storage/v1/b/blobs/o? prefix", signedUp.URL)
	}
	signedDown, err := store.SignedDownloadURL(ctx, digest, 5*time.Minute)
	if err != nil {
		t.Fatalf("SignedDownloadURL: %v", err)
	}
	if !strings.HasPrefix(signedDown.URL, "http://127.0.0.1:4443/storage/v1/b/blobs/o/") {
		t.Fatalf("emulator signed download URL = %q, want http://127.0.0.1:4443/storage/v1/b/blobs/o/ prefix", signedDown.URL)
	}

	// Explicit PublicEndpoint overrides the fallback.
	customStore, err := gcs.New(gcs.Config{
		Bucket:         "blobs",
		EmulatorHost:   "http://fake-gcs-server:4443",
		PublicEndpoint: "https://storage.hugo.localtest.me",
		HTTPClient:     dialClient,
	})
	if err != nil {
		t.Fatalf("gcs.New(custom public): %v", err)
	}
	customDown, err := customStore.SignedDownloadURL(ctx, digest, 5*time.Minute)
	if err != nil {
		t.Fatalf("custom SignedDownloadURL: %v", err)
	}
	if !strings.HasPrefix(customDown.URL, "https://storage.hugo.localtest.me/") {
		t.Fatalf("custom signed URL = %q, want https://storage.hugo.localtest.me/ prefix", customDown.URL)
	}
}

// TestRound2Bugbot1_EmulatorSignedURLsWorkWithMismatchedPublicHost verifies Round 2 Bugbot #1:
// Compose starts fake-gcs-server with `-public-host fake-gcs-server:4443`, so XML
// path-style `PUT/GET /{bucket}/{object}` 404 when host clients send Host: 127.0.0.1:4443.
// Emulator signed URLs MUST use the host-independent JSON resumable upload and
// JSON media download routes so both PUT and GET succeed with 200 OK on 127.0.0.1:4443.
func TestRound2Bugbot1_EmulatorSignedURLsWorkWithMismatchedPublicHost(t *testing.T) {
	double := newFakeGCSDouble(t)
	double.publicHost = "fake-gcs-server:4443"

	dialClient := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				if addr == "fake-gcs-server:4443" || addr == "127.0.0.1:4443" {
					addr = double.server.Listener.Addr().String()
				}
				return (&net.Dialer{}).DialContext(ctx, network, addr)
			},
		},
	}

	// Sanity-check: raw XML path-style PUT/GET with Host: 127.0.0.1:4443 MUST 404
	// against -public-host fake-gcs-server:4443 (the exact Compose bug).
	xmlReq, _ := http.NewRequest(http.MethodPut, "http://127.0.0.1:4443/blobs/accounts/a/blobs/deadbeef?X-Goog-Signature=sig", strings.NewReader("hi"))
	xmlResp, err := dialClient.Do(xmlReq)
	if err != nil {
		t.Fatalf("xml probe: %v", err)
	}
	_ = xmlResp.Body.Close()
	if xmlResp.StatusCode != http.StatusNotFound {
		t.Fatalf("raw XML PUT with mismatched Host status = %d, want 404", xmlResp.StatusCode)
	}

	store, err := gcs.New(gcs.Config{
		Bucket:       "blobs",
		EmulatorHost: "http://fake-gcs-server:4443",
		HTTPClient:   dialClient,
	})
	if err != nil {
		t.Fatalf("gcs.New: %v", err)
	}

	ctx := ports.WithAccount(context.Background(), "01J00000000000000000000010")
	payload := []byte("host-reachable-emulator-roundtrip")
	sum := sha256.Sum256(payload)
	digest := hex.EncodeToString(sum[:])

	signedUp, err := store.SignStagedUploadURL(ctx, "uploadr2b1000001", ports.SignedUploadRequest{
		SHA256:      digest,
		Size:        int64(len(payload)),
		ContentType: "application/octet-stream",
	})
	if err != nil {
		t.Fatalf("SignStagedUploadURL: %v", err)
	}
	if signedUp.Method != http.MethodPut {
		t.Fatalf("upload method = %q, want PUT", signedUp.Method)
	}
	if !strings.HasPrefix(signedUp.URL, "http://127.0.0.1:4443/") {
		t.Fatalf("upload URL = %q, want http://127.0.0.1:4443/ prefix", signedUp.URL)
	}

	putReq, err := http.NewRequest(signedUp.Method, signedUp.URL, bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("build PUT: %v", err)
	}
	for k, v := range signedUp.Headers {
		putReq.Header.Set(k, v)
	}
	putResp, err := dialClient.Do(putReq)
	if err != nil {
		t.Fatalf("execute signed PUT against 127.0.0.1:4443: %v", err)
	}
	_ = putResp.Body.Close()
	if putResp.StatusCode != http.StatusOK {
		t.Fatalf("signed PUT against -public-host fake-gcs-server:4443 status = %d, want 200", putResp.StatusCode)
	}

	if _, err := store.PromoteStaged(ctx, "uploadr2b1000001", digest, "application/octet-stream"); err != nil {
		t.Fatalf("PromoteStaged: %v", err)
	}

	signedDown, err := store.SignedDownloadURL(ctx, digest, 5*time.Minute)
	if err != nil {
		t.Fatalf("SignedDownloadURL: %v", err)
	}
	if !strings.HasPrefix(signedDown.URL, "http://127.0.0.1:4443/") {
		t.Fatalf("download URL = %q, want http://127.0.0.1:4443/ prefix", signedDown.URL)
	}

	getResp, err := dialClient.Get(signedDown.URL)
	if err != nil {
		t.Fatalf("execute signed GET against 127.0.0.1:4443: %v", err)
	}
	gotBody, _ := io.ReadAll(getResp.Body)
	_ = getResp.Body.Close()
	if getResp.StatusCode != http.StatusOK {
		t.Fatalf("signed GET against -public-host fake-gcs-server:4443 status = %d, want 200", getResp.StatusCode)
	}
	if !bytes.Equal(gotBody, payload) {
		t.Fatalf("signed GET body = %q, want %q", gotBody, payload)
	}
}

func TestGCSStore_WorkloadIdentityMetadataEmailAndFailClosed(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}
	const wiEmail = "hugo-cloud-wi@hugo-prod.iam.gserviceaccount.com"

	var (
		metaCalls       atomic.Int32
		sawSignBlobCall atomic.Bool
	)
	mockGCP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/computeMetadata/v1/instance/service-accounts/default/email":
			if r.Header.Get("Metadata-Flavor") != "Google" {
				http.Error(w, "missing Metadata-Flavor", http.StatusForbidden)
				return
			}
			metaCalls.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(wiEmail + "\n"))
		case r.URL.Path == "/computeMetadata/v1/instance/service-accounts/default/token":
			if r.Header.Get("Metadata-Flavor") != "Google" {
				http.Error(w, "missing Metadata-Flavor", http.StatusForbidden)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "wi-test-token",
				"expires_in":   3600,
			})
		case strings.HasSuffix(r.URL.Path, ":signBlob"):
			if r.Header.Get("Authorization") != "Bearer wi-test-token" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			sawSignBlobCall.Store(true)
			var body struct {
				Payload string `json:"payload"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			raw, _ := base64.StdEncoding.DecodeString(body.Payload)
			h := sha256.Sum256(raw)
			sig, signErr := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, h[:])
			if signErr != nil {
				http.Error(w, "sign failed", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{
				"signedBlob": base64.StdEncoding.EncodeToString(sig),
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(mockGCP.Close)

	now := time.Date(2026, 12, 12, 17, 0, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(now)
	ts := gcs.NewMetadataTokenSource(mockGCP.URL+"/computeMetadata/v1/instance/service-accounts/default/token", mockGCP.Client(), clk)

	// Non-emulator mode with NO SigningEmail and NO static private key MUST NOT
	// block startup with an eager metadata HTTP call; it resolves lazily on the
	// first signing request and caches the resolved IAMSignBlobSigner.
	store, err := gcs.New(gcs.Config{
		Bucket:                 "hugo-prod-blobs",
		TokenSource:            ts,
		MetadataEmailURL:       mockGCP.URL + "/computeMetadata/v1/instance/service-accounts/default/email",
		IAMCredentialsEndpoint: mockGCP.URL,
		HTTPClient:             mockGCP.Client(),
		Clock:                  clk,
	})
	if err != nil {
		t.Fatalf("gcs.New(Workload Identity): %v", err)
	}
	if metaCalls.Load() != 0 {
		t.Fatalf("gcs.New eagerly called metadata %d times at startup, want 0", metaCalls.Load())
	}

	ctx := ports.WithAccount(context.Background(), "01J00000000000000000000010")
	signed, err := store.SignedDownloadURL(ctx, strings.Repeat("b", 64), 5*time.Minute)
	if err != nil {
		t.Fatalf("SignedDownloadURL(Workload Identity): %v", err)
	}
	if metaCalls.Load() != 1 {
		t.Fatalf("metadata email calls after first sign = %d, want 1", metaCalls.Load())
	}
	if !sawSignBlobCall.Load() {
		t.Fatalf("expected IAM signBlob RPC to be invoked")
	}
	u, err := url.Parse(signed.URL)
	if err != nil {
		t.Fatalf("url.Parse: %v", err)
	}
	if !strings.HasPrefix(u.Query().Get("X-Goog-Credential"), wiEmail+"/") {
		t.Fatalf("X-Goog-Credential = %q, want prefix %q", u.Query().Get("X-Goog-Credential"), wiEmail+"/")
	}

	// Second signing call MUST reuse the cached signer without another metadata lookup.
	if _, err := store.SignedDownloadURL(ctx, strings.Repeat("c", 64), 5*time.Minute); err != nil {
		t.Fatalf("second SignedDownloadURL: %v", err)
	}
	if metaCalls.Load() != 1 {
		t.Fatalf("metadata email calls after cached sign = %d, want 1", metaCalls.Load())
	}
}

// TestRound2Bugbot3_LazyWorkloadIdentityMetadataRecovery verifies Round 2 Bugbot #3:
// Transient metadata failures during GKE Workload Identity warmup MUST NOT fail
// gcs.New at startup, MUST fail signing closed while unavailable, and MUST
// automatically retry and recover once the metadata endpoint comes online.
func TestRound2Bugbot3_LazyWorkloadIdentityMetadataRecovery(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}
	const wiEmail = "hugo-cloud-wi@hugo-prod.iam.gserviceaccount.com"

	var (
		metaHealthy atomic.Bool
		metaCalls   atomic.Int32
	)
	mockGCP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/computeMetadata/v1/instance/service-accounts/default/email":
			metaCalls.Add(1)
			if !metaHealthy.Load() {
				http.Error(w, "metadata warming up", http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(wiEmail + "\n"))
		case r.URL.Path == "/computeMetadata/v1/instance/service-accounts/default/token":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "wi-recovered-token",
				"expires_in":   3600,
			})
		case strings.HasSuffix(r.URL.Path, ":signBlob"):
			var body struct {
				Payload string `json:"payload"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			raw, _ := base64.StdEncoding.DecodeString(body.Payload)
			h := sha256.Sum256(raw)
			sig, _ := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, h[:])
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{
				"signedBlob": base64.StdEncoding.EncodeToString(sig),
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(mockGCP.Close)

	now := time.Date(2026, 12, 12, 17, 0, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(now)
	ts := gcs.NewMetadataTokenSource(mockGCP.URL+"/computeMetadata/v1/instance/service-accounts/default/token", mockGCP.Client(), clk)

	// 1. Metadata returns 503 at boot -> gcs.New MUST STILL SUCCEED!
	store, err := gcs.New(gcs.Config{
		Bucket:                 "hugo-prod-blobs",
		TokenSource:            ts,
		MetadataEmailURL:       mockGCP.URL + "/computeMetadata/v1/instance/service-accounts/default/email",
		IAMCredentialsEndpoint: mockGCP.URL,
		HTTPClient:             mockGCP.Client(),
		Clock:                  clk,
	})
	if err != nil {
		t.Fatalf("gcs.New during metadata 503 warmup failed: %v", err)
	}
	if metaCalls.Load() != 0 {
		t.Fatalf("expected 0 metadata calls during gcs.New, got %d", metaCalls.Load())
	}

	ctx := ports.WithAccount(context.Background(), "01J00000000000000000000010")
	digest := strings.Repeat("d", 64)

	// 2. While metadata is still returning 503, signing fails closed.
	if _, err := store.SignedDownloadURL(ctx, digest, 5*time.Minute); !errors.Is(err, ports.ErrUpstreamUnavailable) {
		t.Fatalf("SignedDownloadURL while metadata 503 err = %v, want ErrUpstreamUnavailable", err)
	}
	if metaCalls.Load() != 1 {
		t.Fatalf("metadata calls after failed sign = %d, want 1", metaCalls.Load())
	}

	// 3. Metadata recovers -> next signing call retries, succeeds, and caches signer.
	metaHealthy.Store(true)
	signed, err := store.SignedDownloadURL(ctx, digest, 5*time.Minute)
	if err != nil {
		t.Fatalf("SignedDownloadURL after metadata recovery failed: %v", err)
	}
	u, _ := url.Parse(signed.URL)
	if !strings.HasPrefix(u.Query().Get("X-Goog-Credential"), wiEmail+"/") {
		t.Fatalf("X-Goog-Credential = %q, want prefix %q", u.Query().Get("X-Goog-Credential"), wiEmail+"/")
	}
	if metaCalls.Load() != 2 {
		t.Fatalf("metadata calls after recovery = %d, want 2", metaCalls.Load())
	}

	// 4. Subsequent signing call uses cached signer (no extra metadata hit).
	if _, err := store.SignedDownloadURL(ctx, strings.Repeat("e", 64), 5*time.Minute); err != nil {
		t.Fatalf("SignedDownloadURL cached call failed: %v", err)
	}
	if metaCalls.Load() != 2 {
		t.Fatalf("metadata calls after cached call = %d, want 2", metaCalls.Load())
	}
}

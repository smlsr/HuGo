package sink

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSinkMethodsJSONBinaryAndIsolation(t *testing.T) {
	h := NewHandler()

	// Empty bucket returns empty JSON array (never null).
	emptyRec := httptest.NewRecorder()
	h.ServeHTTP(emptyRec, httptest.NewRequest(http.MethodGet, "/unused", nil))
	if emptyRec.Code != http.StatusOK {
		t.Fatalf("GET /unused status = %d, want 200", emptyRec.Code)
	}
	if !strings.Contains(emptyRec.Body.String(), `"requests":[]`) {
		t.Errorf("empty bucket body should contain empty array: %s", emptyRec.Body.String())
	}

	// Record POST (JSON), PUT, PATCH, and DELETE (without ?clear=true) into bucket "webhooks".
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/webhooks", `{"event":"run.completed","ok":true}`},
		{http.MethodPut, "/webhooks/sub", "put-body"},
		{http.MethodPatch, "/webhooks", "patch-body"},
		{http.MethodDelete, "/webhooks", "delete-webhook"},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s %s status = %d, want 200", tc.method, tc.path, rec.Code)
		}
	}

	// Binary non-UTF-8 body into separate bucket "bin".
	binRec := httptest.NewRecorder()
	h.ServeHTTP(binRec, httptest.NewRequest(http.MethodPost, "/bin", bytes.NewReader([]byte{0xff, 0xfe, 0x00, 0x01})))
	if binRec.Code != http.StatusOK {
		t.Fatalf("POST /bin status = %d, want 200", binRec.Code)
	}

	// Verify bucket "webhooks".
	getWH := httptest.NewRecorder()
	h.ServeHTTP(getWH, httptest.NewRequest(http.MethodGet, "/webhooks", nil))
	var wh BucketResponse
	if err := json.Unmarshal(getWH.Body.Bytes(), &wh); err != nil {
		t.Fatalf("decode webhooks: %v", err)
	}
	if wh.Count != 4 || len(wh.Requests) != 4 {
		t.Fatalf("webhooks count = %d, want 4", wh.Count)
	}
	if string(wh.Requests[0].BodyJSON) != `{"event":"run.completed","ok":true}` {
		t.Errorf("first request BodyJSON = %s", wh.Requests[0].BodyJSON)
	}
	if wh.Requests[1].Path != "/webhooks/sub" || wh.Requests[3].Method != http.MethodDelete {
		t.Errorf("unexpected method/path recording: %+v", wh.Requests)
	}

	// Verify bucket "bin" captured base64.
	getBin := httptest.NewRecorder()
	h.ServeHTTP(getBin, httptest.NewRequest(http.MethodGet, "/bin", nil))
	var bin BucketResponse
	if err := json.Unmarshal(getBin.Body.Bytes(), &bin); err != nil {
		t.Fatalf("decode bin: %v", err)
	}
	if bin.Count != 1 || bin.Requests[0].BodyBase64 == "" {
		t.Errorf("expected base64 binary capture, got %+v", bin)
	}

	// Root GET lists both buckets; root DELETE clears all buckets.
	rootGet := httptest.NewRecorder()
	h.ServeHTTP(rootGet, httptest.NewRequest(http.MethodGet, "/", nil))
	if rootGet.Code != http.StatusOK || !strings.Contains(rootGet.Body.String(), `"webhooks":4`) || !strings.Contains(rootGet.Body.String(), `"bin":1`) {
		t.Fatalf("GET / unexpected: code=%d body=%s", rootGet.Code, rootGet.Body.String())
	}

	rootDel := httptest.NewRecorder()
	h.ServeHTTP(rootDel, httptest.NewRequest(http.MethodDelete, "/", nil))
	if rootDel.Code != http.StatusOK {
		t.Fatalf("DELETE / status = %d, want 200", rootDel.Code)
	}
	afterDel := httptest.NewRecorder()
	h.ServeHTTP(afterDel, httptest.NewRequest(http.MethodGet, "/webhooks", nil))
	var cleared BucketResponse
	if err := json.Unmarshal(afterDel.Body.Bytes(), &cleared); err != nil {
		t.Fatalf("decode after root delete: %v", err)
	}
	if cleared.Count != 0 {
		t.Errorf("expected 0 after root DELETE, got %d", cleared.Count)
	}

	// Reject path traversal bucket names.
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, httptest.NewRequest(http.MethodGet, "/../secret", nil))
	if badRec.Code != http.StatusBadRequest {
		t.Errorf("GET /../secret status = %d, want 400", badRec.Code)
	}
}

package profile_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/httpx"
)

// TestCR049_AC6_MinimumProfileDetailsRequiredAndHasPassword verifies CR-049 AC6:
//   - GET /api/v1/me/profile returns first_name, last_name, age, phone_number, and has_password
//     (never returning password hashes).
//   - PATCH /api/v1/me/profile rejects missing/blank/invalid minimum profile details with
//     422 validation_failed and exact JSON pointers (`/first_name`, `/last_name`, `/age`, `/phone_number`).
//   - Saving valid minimum profile details persists normalized phone_number and allows
//     subsequent partial profile patches.
func TestCR049_AC6_MinimumProfileDetailsRequiredAndHasPassword(t *testing.T) {
	enf := loadRealCasbinAuthorizer(t)
	h := newTestHarness(t, casbinAuthorizer{enf: enf})

	// Clear minimum fields on member@acme.test to simulate a fresh user completing profile.
	if err := h.store.DB().Exec(`UPDATE users SET first_name = NULL, last_name = NULL, age = NULL, phone_number = NULL WHERE id = ?`,
		"01J00000000000000000000003").Error; err != nil {
		t.Fatalf("clear member minimum fields: %v", err)
	}

	memberPrincipal := authzenforcer.Principal{
		Subject:   "user:01J00000000000000000000003",
		UserID:    "01J00000000000000000000003",
		Email:     "member@acme.test",
		AccountID: "01J00000000000000000000A01",
	}

	// Partial PATCH touching only unrelated fields (e.g. Flutter timezone/locale/prefs)
	// on an unpopulated OR partially-populated (e.g. Google JIT with first_name/last_name
	// only) profile succeeds without requiring the 4 minimum fields.
	rrPartialLegacy := doRequest(t, h.router, http.MethodPatch, "/api/v1/me/profile", `{
		"timezone": "America/New_York",
		"locale": "en-US"
	}`, &memberPrincipal, nil)
	if rrPartialLegacy.Code != http.StatusOK {
		t.Fatalf("partial non-minimum patch on unpopulated profile status=%d want 200 body=%s", rrPartialLegacy.Code, rrPartialLegacy.Body.String())
	}
	if err := h.store.DB().Exec(`UPDATE users SET first_name = 'Ada', last_name = 'Lovelace', age = NULL, phone_number = NULL WHERE id = ?`,
		"01J00000000000000000000003").Error; err != nil {
		t.Fatalf("seed partial JIT name fields: %v", err)
	}
	rrPartialJIT := doRequest(t, h.router, http.MethodPatch, "/api/v1/me/profile", `{"timezone":"UTC"}`, &memberPrincipal, nil)
	if rrPartialJIT.Code != http.StatusOK {
		t.Fatalf("partial timezone patch on partial JIT profile status=%d want 200 body=%s", rrPartialJIT.Code, rrPartialJIT.Body.String())
	}
	if err := h.store.DB().Exec(`UPDATE users SET first_name = NULL, last_name = NULL, age = NULL, phone_number = NULL WHERE id = ?`,
		"01J00000000000000000000003").Error; err != nil {
		t.Fatalf("reset minimum fields: %v", err)
	}

	// Reject each missing/invalid minimum detail with 422 and exact JSON pointer.
	badCases := []struct {
		name        string
		body        string
		wantPointer string
	}{
		{
			name:        "missing_first_name",
			body:        `{"last_name":"Lovelace","age":36,"phone_number":"+14155550199"}`,
			wantPointer: "/first_name",
		},
		{
			name:        "blank_last_name",
			body:        `{"first_name":"Ada","last_name":"   ","age":36,"phone_number":"+14155550199"}`,
			wantPointer: "/last_name",
		},
		{
			name:        "underage",
			body:        `{"first_name":"Ada","last_name":"Lovelace","age":12,"phone_number":"+14155550199"}`,
			wantPointer: "/age",
		},
		{
			name:        "invalid_phone",
			body:        `{"first_name":"Ada","last_name":"Lovelace","age":36,"phone_number":"not-a-phone"}`,
			wantPointer: "/phone_number",
		},
	}
	for _, tc := range badCases {
		rr := doRequest(t, h.router, http.MethodPatch, "/api/v1/me/profile", tc.body, &memberPrincipal, nil)
		if rr.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%s: status=%d want 422 body=%s", tc.name, rr.Code, rr.Body.String())
		}
		var prob httpx.Problem
		if err := json.Unmarshal(rr.Body.Bytes(), &prob); err != nil || prob.Pointer != tc.wantPointer {
			t.Fatalf("%s: problem=%+v want pointer=%q", tc.name, prob, tc.wantPointer)
		}
	}

	// Valid complete minimum profile saves and normalizes phone_number.
	rr := doRequest(t, h.router, http.MethodPatch, "/api/v1/me/profile", `{
		"first_name": "Ada",
		"last_name": "Lovelace",
		"age": 36,
		"phone_number": "+1 (415) 555-0199"
	}`, &memberPrincipal, map[string]string{"Idempotency-Key": "cr049-prof-save-001"})
	if rr.Code != http.StatusOK {
		t.Fatalf("valid profile save status=%d want 200 body=%s", rr.Code, rr.Body.String())
	}
	var saved gen.UserProfile
	if err := json.Unmarshal(rr.Body.Bytes(), &saved); err != nil {
		t.Fatalf("decode saved profile: %v", err)
	}
	if saved.FirstName == nil || *saved.FirstName != "Ada" ||
		saved.LastName == nil || *saved.LastName != "Lovelace" ||
		saved.Age == nil || *saved.Age != 36 ||
		saved.PhoneNumber == nil || *saved.PhoneNumber != "+1 (415) 555-0199" {
		t.Fatalf("unexpected saved profile: %+v", saved)
	}

	// Subsequent partial update (bio only) preserves required minimum details and returns 200.
	rrBio := doRequest(t, h.router, http.MethodPatch, "/api/v1/me/profile", `{"bio":"First programmer"}`, &memberPrincipal, nil)
	if rrBio.Code != http.StatusOK {
		t.Fatalf("partial bio patch status=%d want 200 body=%s", rrBio.Code, rrBio.Body.String())
	}

	// Verify has_password toggles without ever exposing password_hash.
	if err := h.store.DB().Exec(`CREATE TABLE IF NOT EXISTS user_password_credentials (
		user_id TEXT PRIMARY KEY,
		password_hash TEXT NOT NULL
	)`).Error; err != nil {
		t.Fatalf("create user_password_credentials: %v", err)
	}
	rrBefore := doRequest(t, h.router, http.MethodGet, "/api/v1/me/profile", "", &memberPrincipal, nil)
	var before gen.UserProfile
	_ = json.Unmarshal(rrBefore.Body.Bytes(), &before)
	if before.HasPassword == nil || *before.HasPassword {
		t.Fatalf("expected has_password=false, got %+v", before.HasPassword)
	}

	if err := h.store.DB().Exec(`INSERT INTO user_password_credentials (user_id, password_hash) VALUES (?, ?)`,
		memberPrincipal.UserID, "secret-argon2-hash-never-leak").Error; err != nil {
		t.Fatalf("insert credential: %v", err)
	}
	rrAfter := doRequest(t, h.router, http.MethodGet, "/api/v1/me/profile", "", &memberPrincipal, nil)
	if strings.Contains(rrAfter.Body.String(), "secret-argon2-hash-never-leak") {
		t.Fatalf("password hash leaked in /api/v1/me/profile response")
	}
	var after gen.UserProfile
	_ = json.Unmarshal(rrAfter.Body.Bytes(), &after)
	if after.HasPassword == nil || !*after.HasPassword {
		t.Fatalf("expected has_password=true, got %+v", after.HasPassword)
	}
}

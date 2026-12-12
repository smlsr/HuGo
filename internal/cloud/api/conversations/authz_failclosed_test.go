package conversations

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// TestAuthorizeFailsClosedWhenEnforcerNilInCloudMode verifies defense-in-depth:
// even if a cloud-mode Handler has a nil enforcer, authorize() MUST fail closed
// (HTTP 500) and never allow the request through.
func TestAuthorizeFailsClosedWhenEnforcerNilInCloudMode(t *testing.T) {
	h := &Handler{
		clock:     ports.RealClock{},
		localMode: false,
		enforcer:  nil,
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/bots/01J00000000000000000000101/conversations", nil)
	ctx := authzenforcer.WithPrincipal(context.Background(), authzenforcer.Principal{
		Subject:   "user:01J00000000000000000000011",
		UserID:    "01J00000000000000000000011",
		AccountID: "01J00000000000000000000010",
	})
	req = req.WithContext(ctx)

	rec := httptest.NewRecorder()
	_, _, allowed := h.authorize(rec, req, "read", "listConversations")
	if allowed {
		t.Fatalf("expected authorize() to fail closed when enforcer is nil in cloud mode")
	}
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("authorize() status=%d want 500 body=%s", rec.Code, rec.Body.String())
	}
}

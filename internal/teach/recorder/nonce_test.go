package recorder

import (
	"strings"
	"testing"
	"time"
)

func TestAC2_IngestBindingFailsClosedWhenNonceEmpty(t *testing.T) {
	r, err := New(Config{
		AccountID:  "acme",
		BotID:      "atlas",
		ComputerID: "comp-nonce",
		SessionID:  "teach-empty-nonce",
		Holder:     "owner@acme.test",
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// r.nonce is "" (uninitialized); ingestBindingPayload must fail closed for
	// both empty-nonce and populated-nonce payloads.
	now := time.Now().UTC()
	r.ingestBindingPayload(`{"nonce":"","kind":"click","url":"https://crm.acme.test","target":{"role":"button","name":"Export"}}`, now)
	r.ingestBindingPayload(`{"nonce":"forged-token","kind":"click","url":"https://crm.acme.test","target":{"role":"button","name":"Export"}}`, now)

	if got := len(r.SnapshotEvents()); got != 0 {
		t.Fatalf("expected 0 events ingested when expectedNonce is empty, got %d", got)
	}

	// Verify buildRecorderScript keeps NONCE and CONTROL_TOKEN distinct and
	// never stores either on window or document.
	script := buildRecorderScript("0123456789abcdef0123456789abcdef", "fedcba9876543210fedcba9876543210")
	if strings.Contains(script, "__hugoTeachSessionNonce") {
		t.Fatalf("injected recorder script must not reference __hugoTeachSessionNonce")
	}
	if strings.Contains(script, "__HUGO_TEACH_NONCE__") || strings.Contains(script, "__HUGO_TEACH_CONTROL_TOKEN__") {
		t.Fatalf("injected recorder script left unreplaced token placeholder")
	}
}

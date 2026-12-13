package fake_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
	"github.com/hugo-ai/hugo/pkg/ports/collab/fake"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	acme  = "01J0000000000000000000ACME"
	other = "01J000000000000000000OTHER"
	atlas = "01J000000000000000000AT1A5"
	scout = "01J000000000000000000SC0UT"
)

func acmeCtx() context.Context  { return ports.WithAccount(context.Background(), acme) }
func otherCtx() context.Context { return ports.WithAccount(context.Background(), other) }

func TestPromptResolverRendersAndIsTenantScoped(t *testing.T) {
	r := fake.NewPromptResolver()
	r.SetSlot(acme, "turn.clock", collab.PlacementUserPrefix, "Now: {{weekday}}")

	got, err := r.Render(acmeCtx(), collab.PromptScope{BotID: atlas}, "turn.clock", map[string]any{"weekday": "Saturday"})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if got.Text != "Now: Saturday" || got.Placement != collab.PlacementUserPrefix || len(got.SHA256) != 64 {
		t.Fatalf("unexpected render %+v", got)
	}
	if _, err := r.Render(otherCtx(), collab.PromptScope{}, "turn.clock", nil); !errors.Is(err, collab.ErrUnknownSlot) {
		t.Fatalf("other tenant render err = %v, want ErrUnknownSlot", err)
	}
	if _, err := r.Render(context.Background(), collab.PromptScope{}, "turn.clock", nil); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("no account err = %v, want ErrMissingAccount", err)
	}

	// Single-pass rendering must not re-expand placeholders injected via another variable's value.
	r.SetSlot(acme, "turn.single_pass", collab.PlacementUserPrefix, "{{a}} | {{b}} | {{missing}}")
	single, err := r.Render(acmeCtx(), collab.PromptScope{}, "turn.single_pass", map[string]any{
		"a": "{{b}}",
		"b": "SECRET",
	})
	if err != nil {
		t.Fatalf("Render single pass: %v", err)
	}
	if single.Text != "{{b}} | SECRET | {{missing}}" {
		t.Fatalf("single pass text = %q, want %q", single.Text, "{{b}} | SECRET | {{missing}}")
	}
}

func TestKVSnapshotScopesAndBudget(t *testing.T) {
	kv := fake.NewKVSnapshot()
	raw := []byte(`"Acme"`)
	kv.Pin(acme, "", "", collab.KVEntry{Namespace: "account", Key: "org.name", Value: raw, Version: 2})
	raw[1] = 'X' // caller mutation after Pin must not corrupt stored entry

	kv.Pin(acme, atlas, "", collab.KVEntry{Namespace: "bot", Key: "report.last_sent_at", Value: []byte(`"2026-12-10"`), Version: 4})
	kv.Pin(acme, atlas, "", collab.KVEntry{Namespace: "bot", Key: "report.last_sent_at", Value: []byte(`"2026-12-11"`), Version: 5})
	kv.Pin(acme, atlas, "", collab.KVEntry{Namespace: "bot", Key: "report.last_sent_at", Value: []byte(`"stale"`), Version: 3})
	kv.Pin(acme, atlas, "q3-report", collab.KVEntry{Namespace: "task", Key: "draft", Value: []byte(`1`), Version: 1})
	kv.Pin(acme, scout, "", collab.KVEntry{Namespace: "bot", Key: "secret.plan", Value: []byte(`0`), Version: 9})

	snap, err := kv.Pinned(acmeCtx(), atlas, "", 0)
	if err != nil {
		t.Fatalf("Pinned: %v", err)
	}
	if len(snap.Entries) != 2 || snap.SnapshotVersion != 5 {
		t.Fatalf("atlas snapshot = %+v, want 2 deduplicated entries at version 5", snap)
	}
	if string(snap.Entries[0].Value) != `"Acme"` || string(snap.Entries[1].Value) != `"2026-12-11"` {
		t.Fatalf("unexpected entry values = %q, %q", snap.Entries[0].Value, snap.Entries[1].Value)
	}
	// Mutating returned slice must not corrupt subsequent reads.
	snap.Entries[0].Value[1] = 'Z'
	snap2, _ := kv.Pinned(acmeCtx(), atlas, "", 0)
	if string(snap2.Entries[0].Value) != `"Acme"` {
		t.Fatalf("returned slice mutation leaked into fake: %q", snap2.Entries[0].Value)
	}

	small, _ := kv.Pinned(acmeCtx(), atlas, "q3-report", 20)
	if !small.Truncated {
		t.Fatalf("expected truncation under a 20 byte budget: %+v", small)
	}
	if none, _ := kv.Pinned(otherCtx(), atlas, "", 0); len(none.Entries) != 0 {
		t.Fatalf("other tenant saw %d entries", len(none.Entries))
	}
}

func TestCalendarWindowTimezoneChainAndAgenda(t *testing.T) {
	cal := fake.NewCalendarWindow()
	at := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)

	clk, err := cal.Clock(acmeCtx(), atlas, "", "", at)
	if err != nil || clk.Timezone != "UTC" || clk.TimezoneSource != collab.TimezoneSourceDefault {
		t.Fatalf("default clock = %+v, %v", clk, err)
	}
	cal.SetAccountZone(acme, "Europe/London")
	cal.SetBotZone(acme, atlas, "America/New_York")
	clk, _ = cal.Clock(acmeCtx(), atlas, "", "", at)
	if clk.TimezoneSource != collab.TimezoneSourceBot || clk.UTCOffset != "-05:00" || clk.Weekday != "Saturday" {
		t.Fatalf("bot clock = %+v", clk)
	}
	clk, _ = cal.Clock(acmeCtx(), scout, "", "", at)
	if clk.TimezoneSource != collab.TimezoneSourceAccount {
		t.Fatalf("scout clock source = %q, want %q", clk.TimezoneSource, collab.TimezoneSourceAccount)
	}
	// Bot zone in acme must not leak to another tenant using the same bot ID.
	otherClk, err := cal.Clock(otherCtx(), atlas, "", "", at)
	if err != nil || otherClk.Timezone != "UTC" || otherClk.TimezoneSource != collab.TimezoneSourceDefault {
		t.Fatalf("other tenant clock leaked bot zone: %+v, %v", otherClk, err)
	}

	cal.Add(acme, atlas, collab.CalendarItem{ID: "late", Kind: "event", StartsAt: at.Add(72 * time.Hour)})
	cal.Add(acme, atlas, collab.CalendarItem{ID: "b", Kind: "routine_fire", StartsAt: at.Add(2 * time.Hour)})
	cal.Add(acme, atlas, collab.CalendarItem{ID: "a", Kind: "check_back", StartsAt: at.Add(time.Hour)})
	items, err := cal.Upcoming(acmeCtx(), atlas, at, 48*time.Hour, 5)
	if err != nil || len(items) != 2 || items[0].ID != "a" {
		t.Fatalf("Upcoming = %+v, %v", items, err)
	}
}

func TestAttachmentStoreDirectionsAndTenancy(t *testing.T) {
	s := fake.NewAttachmentStore()
	sha := "0000000000000000000000000000000000000000000000000000000000000001"
	if _, err := s.Attach(acmeCtx(), collab.AttachRequest{RunID: "run-1", Direction: collab.AttachmentIn, BlobSHA256: sha, Filename: "brief.pdf"}); err != nil {
		t.Fatalf("Attach in: %v", err)
	}
	if _, err := s.Attach(acmeCtx(), collab.AttachRequest{RunID: "run-1", Direction: collab.AttachmentOut, BlobSHA256: sha, Filename: "report.md", Tainted: true}); err != nil {
		t.Fatalf("Attach out: %v", err)
	}
	if _, err := s.Attach(acmeCtx(), collab.AttachRequest{RunID: "run-1"}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("missing blob err = %v, want ErrInvalidInput", err)
	}
	outs, _ := s.ListForRun(acmeCtx(), "run-1", collab.AttachmentOut)
	if len(outs) != 1 || outs[0].Filename != "report.md" || !outs[0].Tainted {
		t.Fatalf("outputs = %+v", outs)
	}
	if all, _ := s.ListForRun(otherCtx(), "run-1", ""); len(all) != 0 {
		t.Fatalf("other tenant saw %d attachments", len(all))
	}
}

func TestAddressResolverResolveDirectoryAndNotFound(t *testing.T) {
	r := fake.NewAddressResolver()
	r.Register(acme, collab.Endpoint{Address: "@atlas", AccountID: acme, BotID: atlas, InboundMode: "approve_requests"})
	r.Register(acme, collab.Endpoint{Address: "@scout", AccountID: acme, BotID: scout, PeerCard: "Finds sources", InboundMode: "allow_all"})

	e, err := r.Resolve(acmeCtx(), "@scout")
	if err != nil || e.BotID != scout {
		t.Fatalf("Resolve = %+v, %v", e, err)
	}
	if _, err := r.Resolve(otherCtx(), "@scout"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant resolve err = %v, want ErrNotFound", err)
	}
	dir, _ := r.Directory(acmeCtx(), atlas, 0)
	if len(dir) != 1 || dir[0].Address != "@scout" {
		t.Fatalf("Directory = %+v", dir)
	}
}

func TestPeerGateModesGrantsAndHopGuard(t *testing.T) {
	now := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)
	g := fake.NewPeerGate(fakes.NewFakeClock(now))
	from := collab.Endpoint{Address: "@scout", AccountID: acme, BotID: scout}
	crossFrom := collab.Endpoint{Address: "@globex:nova", AccountID: other, BotID: "01J0000000000000000000N0VA"}
	to := func(mode string) collab.Endpoint {
		return collab.Endpoint{Address: "@atlas", AccountID: acme, BotID: atlas, InboundMode: mode}
	}

	// Missing or blank sender AccountID must fail closed even on allow_all.
	for _, blankAcct := range []string{"", "   "} {
		missingFrom := collab.Endpoint{Address: "@scout", AccountID: blankAcct, BotID: scout}
		if _, err := g.Admit(acmeCtx(), collab.PeerDelivery{From: missingFrom, To: to("allow_all")}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("empty From.AccountID (%q) err = %v, want ErrInvalidInput", blankAcct, err)
		}
	}

	// Same-account allow_all delivers immediately.
	d, err := g.Admit(acmeCtx(), collab.PeerDelivery{From: from, To: to("allow_all")})
	if err != nil || d.Outcome != collab.GateDelivered {
		t.Fatalf("allow_all = %+v, %v", d, err)
	}
	// Cross-account first contact is held even on allow_all until granted (D-086).
	d, err = g.Admit(acmeCtx(), collab.PeerDelivery{From: crossFrom, To: to("allow_all")})
	if err != nil || d.Outcome != collab.GateHeld || d.RequestID == "" || d.ExpiresAt == nil || !d.ExpiresAt.Equal(now.Add(24*time.Hour)) {
		t.Fatalf("cross-account allow_all = %+v, %v, want GateHeld with 24h expiry", d, err)
	}
	// Unattended sender uses 30m expiry.
	d, err = g.Admit(acmeCtx(), collab.PeerDelivery{From: crossFrom, To: to("allow_all"), SenderUnattended: true})
	if err != nil || d.Outcome != collab.GateHeld || d.ExpiresAt == nil || !d.ExpiresAt.Equal(now.Add(30*time.Minute)) {
		t.Fatalf("unattended hold = %+v, %v, want GateHeld with 30m expiry", d, err)
	}
	// A grant in another tenant must not unlock acme.
	g.Grant(other, "@globex:nova", atlas)
	d, err = g.Admit(acmeCtx(), collab.PeerDelivery{From: crossFrom, To: to("allow_all")})
	if err != nil || d.Outcome != collab.GateHeld {
		t.Fatalf("other-tenant grant leaked: %+v, %v", d, err)
	}
	g.Grant(acme, "@globex:nova", atlas)
	d, err = g.Admit(acmeCtx(), collab.PeerDelivery{From: crossFrom, To: to("allow_all")})
	if err != nil || d.Outcome != collab.GateDelivered {
		t.Fatalf("granted cross-account allow_all = %+v, %v, want delivered", d, err)
	}

	// deny_all refuses.
	if _, err := g.Admit(acmeCtx(), collab.PeerDelivery{From: from, To: to("deny_all")}); !errors.Is(err, collab.ErrPeerRefused) {
		t.Fatalf("deny_all err = %v, want ErrPeerRefused", err)
	}
	// Caller tenant mismatch on target returns ErrNotFound.
	if _, err := g.Admit(otherCtx(), collab.PeerDelivery{From: from, To: to("allow_all")}); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant target err = %v, want ErrNotFound", err)
	}
	// approve_requests holds until granted in the target's account.
	d, err = g.Admit(acmeCtx(), collab.PeerDelivery{From: from, To: to("approve_requests")})
	if err != nil || d.Outcome != collab.GateHeld || d.RequestID == "" || d.ExpiresAt == nil {
		t.Fatalf("approve_requests = %+v, %v", d, err)
	}
	g.Grant(acme, "@scout", atlas)
	d, _ = g.Admit(acmeCtx(), collab.PeerDelivery{From: from, To: to("approve_requests")})
	if d.Outcome != collab.GateDelivered {
		t.Fatalf("granted approve_requests = %+v, want delivered", d)
	}
	if _, err := g.Admit(acmeCtx(), collab.PeerDelivery{From: from, To: to("allow_all"), Hop: 21}); !errors.Is(err, collab.ErrPeerRefused) {
		t.Fatalf("hop 21 err = %v, want ErrPeerRefused", err)
	}

	// Nil clock falls back cleanly to time.Now without panicking.
	nilClockGate := fake.NewPeerGate(nil)
	d, err = nilClockGate.Admit(acmeCtx(), collab.PeerDelivery{From: from, To: to("approve_requests")})
	if err != nil || d.Outcome != collab.GateHeld || d.ExpiresAt == nil {
		t.Fatalf("nil clock gate = %+v, %v", d, err)
	}
}

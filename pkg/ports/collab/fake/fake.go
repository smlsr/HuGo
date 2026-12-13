// Package fake provides deterministic, concurrency-safe in-memory fakes for
// every port in pkg/ports/collab. Each fake is tenant-scoped through
// ports.RequireAccount and returns ports.ErrNotFound across tenants.
package fake

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
)

var placeholderRe = regexp.MustCompile(`\{\{([^{}]+)\}\}`)

// PromptResolver renders slot templates with a single-pass {{name}} substitution.
// Slots are registered per account with SetSlot.
type PromptResolver struct {
	mu    sync.Mutex
	slots map[string]map[string]fakeSlot
}

type fakeSlot struct {
	placement collab.PromptPlacement
	template  string
}

// NewPromptResolver returns an empty resolver.
func NewPromptResolver() *PromptResolver {
	return &PromptResolver{slots: map[string]map[string]fakeSlot{}}
}

// SetSlot registers slotID for accountID.
func (r *PromptResolver) SetSlot(accountID, slotID string, placement collab.PromptPlacement, template string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.slots[accountID] == nil {
		r.slots[accountID] = map[string]fakeSlot{}
	}
	r.slots[accountID][slotID] = fakeSlot{placement: placement, template: template}
}

// Render implements collab.PromptResolver using single-pass placeholder
// substitution so variable values containing {{other}} are never re-expanded.
func (r *PromptResolver) Render(ctx context.Context, _ collab.PromptScope, slotID string, vars map[string]any) (collab.RenderedSlot, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return collab.RenderedSlot{}, err
	}
	r.mu.Lock()
	s, ok := r.slots[acct][slotID]
	r.mu.Unlock()
	if !ok {
		return collab.RenderedSlot{}, collab.ErrUnknownSlot
	}
	text := placeholderRe.ReplaceAllStringFunc(s.template, func(match string) string {
		key := match[2 : len(match)-2]
		if v, exists := vars[key]; exists {
			return fmt.Sprint(v)
		}
		return match
	})
	sum := sha256.Sum256([]byte(text))
	return collab.RenderedSlot{
		SlotID:    slotID,
		Placement: s.placement,
		Text:      text,
		SHA256:    hex.EncodeToString(sum[:]),
		Bytes:     len(text),
	}, nil
}

// KVSnapshot serves pinned entries registered with Pin.
type KVSnapshot struct {
	mu      sync.Mutex
	entries map[string][]kvRow
}

type kvRow struct {
	botID    string
	taskSlug string
	entry    collab.KVEntry
}

func cloneKVEntry(e collab.KVEntry) collab.KVEntry {
	e.Value = bytes.Clone(e.Value)
	return e
}

// NewKVSnapshot returns an empty snapshot source.
func NewKVSnapshot() *KVSnapshot {
	return &KVSnapshot{entries: map[string][]kvRow{}}
}

// Pin adds or updates a pinned entry. botID and taskSlug are empty for
// account-namespace entries. Re-pinning the same (botID, taskSlug, Namespace,
// Key) replaces the stored entry when e.Version is higher and ignores stale
// versions.
func (k *KVSnapshot) Pin(accountID, botID, taskSlug string, e collab.KVEntry) {
	cloned := cloneKVEntry(e)
	k.mu.Lock()
	defer k.mu.Unlock()
	rows := k.entries[accountID]
	for i := range rows {
		if rows[i].botID == botID && rows[i].taskSlug == taskSlug &&
			rows[i].entry.Namespace == cloned.Namespace && rows[i].entry.Key == cloned.Key {
			if cloned.Version > rows[i].entry.Version {
				rows[i].entry = cloned
			}
			return
		}
	}
	k.entries[accountID] = append(rows, kvRow{botID: botID, taskSlug: taskSlug, entry: cloned})
}

// Pinned implements collab.KVSnapshot.
func (k *KVSnapshot) Pinned(ctx context.Context, botID, taskSlug string, maxBytes int) (collab.KVPinned, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return collab.KVPinned{}, err
	}
	k.mu.Lock()
	rows := make([]kvRow, len(k.entries[acct]))
	for i, r := range k.entries[acct] {
		rows[i] = kvRow{botID: r.botID, taskSlug: r.taskSlug, entry: cloneKVEntry(r.entry)}
	}
	k.mu.Unlock()
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].entry.Namespace != rows[j].entry.Namespace {
			return rows[i].entry.Namespace < rows[j].entry.Namespace
		}
		return rows[i].entry.Key < rows[j].entry.Key
	})
	var out collab.KVPinned
	used := 0
	for _, r := range rows {
		visible := r.botID == "" || (r.botID == botID && (r.taskSlug == "" || r.taskSlug == taskSlug))
		if !visible {
			continue
		}
		size := len(r.entry.Key) + len(r.entry.Value)
		if maxBytes > 0 && used+size > maxBytes {
			out.Truncated = true
			break
		}
		used += size
		out.Entries = append(out.Entries, r.entry)
		if r.entry.Version > out.SnapshotVersion {
			out.SnapshotVersion = r.entry.Version
		}
	}
	return out, nil
}

type botZoneKey struct {
	accountID string
	botID     string
}

// CalendarWindow resolves the timezone chain from fixed per-bot and
// per-account zones and serves registered items.
type CalendarWindow struct {
	mu        sync.Mutex
	botZones  map[botZoneKey]string
	acctZones map[string]string
	items     map[string][]calRow
}

type calRow struct {
	botID string
	item  collab.CalendarItem
}

// NewCalendarWindow returns an empty calendar.
func NewCalendarWindow() *CalendarWindow {
	return &CalendarWindow{
		botZones:  map[botZoneKey]string{},
		acctZones: map[string]string{},
		items:     map[string][]calRow{},
	}
}

// SetBotZone sets bots.timezone for (accountID, botID).
func (c *CalendarWindow) SetBotZone(accountID, botID, tz string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.botZones[botZoneKey{accountID: accountID, botID: botID}] = tz
}

// SetAccountZone sets the account default timezone.
func (c *CalendarWindow) SetAccountZone(accountID, tz string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.acctZones[accountID] = tz
}

// Add registers an item for botID.
func (c *CalendarWindow) Add(accountID, botID string, item collab.CalendarItem) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.items[accountID] = append(c.items[accountID], calRow{botID: botID, item: item})
}

// Clock implements collab.CalendarWindow. The fake skips the override, task
// and user_profile links of the chain.
func (c *CalendarWindow) Clock(ctx context.Context, botID, _, _ string, at time.Time) (collab.LocalClock, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return collab.LocalClock{}, err
	}
	c.mu.Lock()
	tz, source := c.botZones[botZoneKey{accountID: acct, botID: botID}], collab.TimezoneSourceBot
	if tz == "" {
		tz, source = c.acctZones[acct], collab.TimezoneSourceAccount
	}
	c.mu.Unlock()
	if tz == "" {
		tz, source = "UTC", collab.TimezoneSourceDefault
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return collab.LocalClock{}, fmt.Errorf("collab fake: load location %q: %w", tz, err)
	}
	local := at.In(loc)
	return collab.LocalClock{
		Now:            local,
		Timezone:       tz,
		TimezoneSource: source,
		UTCOffset:      local.Format("-07:00"),
		Weekday:        local.Weekday().String(),
	}, nil
}

// Upcoming implements collab.CalendarWindow.
func (c *CalendarWindow) Upcoming(ctx context.Context, botID string, from time.Time, horizon time.Duration, limit int) ([]collab.CalendarItem, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	rows := append([]calRow(nil), c.items[acct]...)
	c.mu.Unlock()
	end := from.Add(horizon)
	var out []collab.CalendarItem
	for _, r := range rows {
		if r.botID != botID || r.item.StartsAt.Before(from) || !r.item.StartsAt.Before(end) {
			continue
		}
		out = append(out, r.item)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].StartsAt.Before(out[j].StartsAt) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// AttachmentStore keeps attachments in memory with sequential ids.
type AttachmentStore struct {
	mu   sync.Mutex
	seq  int
	rows map[string][]collab.Attachment
}

// NewAttachmentStore returns an empty store.
func NewAttachmentStore() *AttachmentStore {
	return &AttachmentStore{rows: map[string][]collab.Attachment{}}
}

// Attach implements collab.AttachmentStore.
func (s *AttachmentStore) Attach(ctx context.Context, req collab.AttachRequest) (collab.Attachment, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return collab.Attachment{}, err
	}
	if req.RunID == "" || req.BlobSHA256 == "" {
		return collab.Attachment{}, fmt.Errorf("collab fake: run id and blob are required: %w", ports.ErrInvalidInput)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	a := collab.Attachment{
		ID:         fmt.Sprintf("att-%04d", s.seq),
		RunID:      req.RunID,
		Direction:  req.Direction,
		Role:       req.Role,
		Source:     req.Source,
		BlobSHA256: req.BlobSHA256,
		Filename:   req.Filename,
		MimeType:   req.MimeType,
		SizeBytes:  req.SizeBytes,
		Tainted:    req.Tainted,
	}
	s.rows[acct] = append(s.rows[acct], a)
	return a, nil
}

// ListForRun implements collab.AttachmentStore. An empty dir lists both directions.
func (s *AttachmentStore) ListForRun(ctx context.Context, runID string, dir collab.AttachmentDirection) ([]collab.Attachment, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []collab.Attachment
	for _, a := range s.rows[acct] {
		if a.RunID == runID && (dir == "" || a.Direction == dir) {
			out = append(out, a)
		}
	}
	return out, nil
}

// AddressResolver resolves registered endpoints by exact address.
type AddressResolver struct {
	mu        sync.Mutex
	endpoints map[string]map[string]collab.Endpoint
}

// NewAddressResolver returns an empty resolver.
func NewAddressResolver() *AddressResolver {
	return &AddressResolver{endpoints: map[string]map[string]collab.Endpoint{}}
}

// Register makes e resolvable from accountID.
func (r *AddressResolver) Register(accountID string, e collab.Endpoint) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.endpoints[accountID] == nil {
		r.endpoints[accountID] = map[string]collab.Endpoint{}
	}
	r.endpoints[accountID][e.Address] = e
}

// Resolve implements collab.AddressResolver.
func (r *AddressResolver) Resolve(ctx context.Context, address string) (collab.Endpoint, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return collab.Endpoint{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.endpoints[acct][address]
	if !ok {
		return collab.Endpoint{}, ports.ErrNotFound
	}
	return e, nil
}

// Directory implements collab.AddressResolver, excluding fromBotID itself.
func (r *AddressResolver) Directory(ctx context.Context, fromBotID string, maxBytes int) ([]collab.Endpoint, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	all := make([]collab.Endpoint, 0, len(r.endpoints[acct]))
	for _, e := range r.endpoints[acct] {
		if e.BotID != fromBotID || e.TaskSlug != "" {
			all = append(all, e)
		}
	}
	r.mu.Unlock()
	sort.Slice(all, func(i, j int) bool { return all[i].Address < all[j].Address })
	var out []collab.Endpoint
	used := 0
	for _, e := range all {
		size := len(e.Address) + len(e.PeerCard)
		if maxBytes > 0 && used+size > maxBytes {
			break
		}
		used += size
		out = append(out, e)
	}
	return out, nil
}

type peerGrantKey struct {
	accountID   string
	fromAddress string
	toBotID     string
}

// PeerGate applies the target's InboundMode, cross-account first-contact hold,
// tenant-scoped grants and the hop guard. Grants are registered with Grant and
// turn a held delivery into a delivered one.
type PeerGate struct {
	mu     sync.Mutex
	seq    int
	grants map[peerGrantKey]bool
	now    func() time.Time
	MaxHop int
}

// NewPeerGate returns a gate using clock for card expiry (or time.Now if nil).
func NewPeerGate(clock ports.Clock) *PeerGate {
	nowFn := time.Now
	if clock != nil {
		nowFn = clock.Now
	}
	return &PeerGate{grants: map[peerGrantKey]bool{}, now: nowFn, MaxHop: 20}
}

// SetMaxHop configures the maximum allowed hop count safely under the gate lock.
func (g *PeerGate) SetMaxHop(maxHop int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.MaxHop = maxHop
}

// Grant records an always_allow grant from sender to target within accountID.
func (g *PeerGate) Grant(accountID, fromAddress, toBotID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.grants[peerGrantKey{accountID: accountID, fromAddress: fromAddress, toBotID: toBotID}] = true
}

// Admit implements collab.PeerGate.
func (g *PeerGate) Admit(ctx context.Context, d collab.PeerDelivery) (collab.GateDecision, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return collab.GateDecision{}, err
	}
	if d.To.AccountID != acct {
		return collab.GateDecision{}, ports.ErrNotFound
	}
	if strings.TrimSpace(d.From.AccountID) == "" {
		return collab.GateDecision{}, fmt.Errorf("collab fake: sender account id is required: %w", ports.ErrInvalidInput)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if d.Hop > g.MaxHop {
		return collab.GateDecision{}, collab.ErrPeerRefused
	}
	crossAccount := d.From.AccountID != acct
	hasGrant := g.grants[peerGrantKey{accountID: acct, fromAddress: d.From.Address, toBotID: d.To.BotID}]
	hold := func() collab.GateDecision {
		g.seq++
		ttl := 24 * time.Hour
		if d.SenderUnattended {
			ttl = 30 * time.Minute
		}
		exp := g.now().Add(ttl)
		return collab.GateDecision{Outcome: collab.GateHeld, RequestID: fmt.Sprintf("pr-%04d", g.seq), ExpiresAt: &exp}
	}
	switch d.To.InboundMode {
	case "deny_all":
		return collab.GateDecision{}, collab.ErrPeerRefused
	case "allow_all":
		if !crossAccount || hasGrant {
			return collab.GateDecision{Outcome: collab.GateDelivered}, nil
		}
		return hold(), nil
	default:
		if hasGrant {
			return collab.GateDecision{Outcome: collab.GateDelivered}, nil
		}
		return hold(), nil
	}
}

var (
	_ collab.PromptResolver  = (*PromptResolver)(nil)
	_ collab.KVSnapshot      = (*KVSnapshot)(nil)
	_ collab.CalendarWindow  = (*CalendarWindow)(nil)
	_ collab.AttachmentStore = (*AttachmentStore)(nil)
	_ collab.AddressResolver = (*AddressResolver)(nil)
	_ collab.PeerGate        = (*PeerGate)(nil)
)

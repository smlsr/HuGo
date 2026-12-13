// Package peer implements CAP-BOT-ROOMS-02 per-bot inbound peer governance,
// standing grants, owner approval requests, expiry, and D-090 loop guards.
package peer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/peer/guards"
	store "github.com/hugo-ai/hugo/internal/store/peer"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
)

const (
	// DefaultTTLUnattended is the default peer request TTL for unattended runs (D-086).
	DefaultTTLUnattended = 30 * time.Minute

	// DefaultTTLInteractive is the default peer request TTL for interactive runs (D-086).
	DefaultTTLInteractive = 24 * time.Hour
)

var (
	// ErrNotOwnerOrAdmin indicates the caller is neither the bot's owner_user_id nor has bot:admin.
	ErrNotOwnerOrAdmin = errors.New("peer: caller must be bot owner or bot:admin")

	// ErrUntrustedActor indicates a bot or untrusted caller tried to answer a peer approval request.
	ErrUntrustedActor = errors.New("peer: only a human may decide a peer request")

	// ErrVersionConflict aliases store.ErrVersionConflict.
	ErrVersionConflict = store.ErrVersionConflict

	// ErrReopenCooldown aliases store.ErrReopenCooldown.
	ErrReopenCooldown = store.ErrReopenCooldown

	// ErrRequestNotPending aliases store.ErrRequestNotPending.
	ErrRequestNotPending = store.ErrRequestNotPending
)

// Compile-time check that *Service implements pkg/ports/collab.PeerGate.
var _ collab.PeerGate = (*Service)(nil)

// ApprovalCallback is invoked when a held peer request is approved (`allow_once` or `always_allow`).
type ApprovalCallback func(ctx context.Context, req store.PeerRequestRow) error

// Config configures the peer governance service.
type Config struct {
	Store          *store.Store
	Guarder        *guards.Guarder
	Clock          ports.Clock
	Bus            ports.Bus
	Meter          metric.Meter
	TTLUnattended  time.Duration
	TTLInteractive time.Duration
}

// Service implements CAP-BOT-ROOMS-02 peer admission, policy management, and decisions.
type Service struct {
	store             *store.Store
	guarder           *guards.Guarder
	clock             ports.Clock
	bus               ports.Bus
	deliveriesCounter telemetry.Int64Counter
	hasDelivCounter   bool
	decidedCounter    telemetry.Int64Counter
	hasDecCounter     bool
	ttlUnattended     time.Duration
	ttlInteractive    time.Duration

	cbMu       sync.RWMutex
	onApproved []ApprovalCallback
}

// New constructs a peer governance Service.
func New(cfg Config) (*Service, error) {
	if cfg.Store == nil {
		return nil, errors.New("peer service: store is required")
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	g := cfg.Guarder
	if g == nil {
		g = guards.New(guards.Config{
			Clock: clk,
			Bus:   cfg.Bus,
			DB:    cfg.Store.DB(),
			Meter: cfg.Meter,
		})
	}
	ttlUnattended := cfg.TTLUnattended
	if ttlUnattended <= 0 {
		ttlUnattended = parseEnvDuration("HUGO_PEER_REQUEST_TTL_UNATTENDED", DefaultTTLUnattended)
	}
	ttlInteractive := cfg.TTLInteractive
	if ttlInteractive <= 0 {
		ttlInteractive = parseEnvDuration("HUGO_PEER_REQUEST_TTL", DefaultTTLInteractive)
	}
	var delivCtr, decCtr telemetry.Int64Counter
	var hasDeliv, hasDec bool
	if cfg.Meter != nil {
		if c, err := telemetry.NewPeerDeliveries(cfg.Meter); err == nil {
			delivCtr = c
			hasDeliv = true
		}
		if c, err := telemetry.NewPeerRequestsDecided(cfg.Meter); err == nil {
			decCtr = c
			hasDec = true
		}
	}
	return &Service{
		store:             cfg.Store,
		guarder:           g,
		clock:             clk,
		bus:               cfg.Bus,
		deliveriesCounter: delivCtr,
		hasDelivCounter:   hasDeliv,
		decidedCounter:    decCtr,
		hasDecCounter:     hasDec,
		ttlUnattended:     ttlUnattended,
		ttlInteractive:    ttlInteractive,
	}, nil
}

// Guarder returns the underlying D-090 guarder.
func (s *Service) Guarder() *guards.Guarder { return s.guarder }

// OnApproved registers a callback invoked after a held peer request is approved.
func (s *Service) OnApproved(cb ApprovalCallback) {
	if cb == nil {
		return
	}
	s.cbMu.Lock()
	defer s.cbMu.Unlock()
	s.onApproved = append(s.onApproved, cb)
}

// AdmitInput carries full peer delivery context for DMs, board mentions, and delegation.
type AdmitInput struct {
	From            collab.Endpoint
	To              collab.Endpoint
	Channel         string // "direct_message" | "board_mention" | "delegate" | "message_bot" | "board_join"
	Intent          string
	Preview         string
	Hop             int
	DelegationDepth int
	TextLen         int
	PairKey         string
	RootID          string
	DMID            string
	MessageID       string
	BoardPostID     string
	AssignmentID    string
	Unattended      bool
}

// AdmitResult captures the decision returned by AdmitDetailed.
type AdmitResult struct {
	Decision collab.GateDecision
	Request  *store.PeerRequestRow
	Tainted  bool
}

// Admit implements pkg/ports/collab.PeerGate.
func (s *Service) Admit(ctx context.Context, d collab.PeerDelivery) (collab.GateDecision, error) {
	res, err := s.AdmitDetailed(ctx, AdmitInput{
		From:       d.From,
		To:         d.To,
		Channel:    normalizeChannel(d.Channel),
		Intent:     d.Intent,
		Preview:    d.Preview,
		Hop:        d.Hop,
		TextLen:    len(d.Preview),
		Unattended: d.SenderUnattended,
	})
	if err != nil {
		return collab.GateDecision{}, err
	}
	return res.Decision, nil
}

// AdmitDetailed applies D-090 loop guards and the target bot's inbound peer policy/grants.
func (s *Service) AdmitDetailed(ctx context.Context, in AdmitInput) (AdmitResult, error) {
	targetAccountID := strings.TrimSpace(in.To.AccountID)
	if targetAccountID == "" {
		acct, err := ports.RequireAccount(ctx)
		if err != nil {
			return AdmitResult{}, err
		}
		targetAccountID = acct
	}
	fromAccountID := strings.TrimSpace(in.From.AccountID)
	if fromAccountID == "" {
		fromAccountID = targetAccountID
	}
	channel := normalizeChannel(in.Channel)

	// Load target bot policy to know peer_max_inbound_per_hour before checking rate guard.
	bot, _, err := s.store.GetBotPolicy(ctx, targetAccountID, in.To.BotID)
	if err != nil {
		return AdmitResult{}, err
	}

	// 1. Evaluate D-090 loop & volume guards: reserve quota atomically; release unless delivered or held.
	scopeKind := "bot"
	scopeID := bot.ID
	if in.DMID != "" {
		scopeKind = "dm"
		scopeID = in.DMID
	} else if in.RootID != "" {
		scopeKind = "root_run"
		scopeID = in.RootID
	}
	reservation, err := s.guarder.Evaluate(ctx, guards.CheckInput{
		AccountID:         targetAccountID,
		FromBotID:         in.From.BotID,
		ToBotID:           bot.ID,
		Channel:           channel,
		ScopeKind:         scopeKind,
		ScopeID:           scopeID,
		RootID:            in.RootID,
		PairKey:           in.PairKey,
		FromPerson:        false,
		Hop:               in.Hop,
		DelegationDepth:   in.DelegationDepth,
		TextLen:           in.TextLen,
		MaxInboundPerHour: bot.PeerMaxPerHour,
		Unattended:        in.Unattended,
	})
	if err != nil {
		s.recordDeliveryMetric(ctx, channel, "guard_tripped")
		return AdmitResult{}, err
	}
	defer reservation.Release()

	ttl := s.ttlInteractive
	if in.Unattended {
		ttl = s.ttlUnattended
	}
	crossAccount := fromAccountID != targetAccountID

	// 2. Transactional row-locked admission against mode, standing grants, and pending requests.
	outcome, err := s.store.EvaluateAdmission(ctx, store.EvaluateAdmissionInput{
		TargetAccountID: targetAccountID,
		TargetBotID:     bot.ID,
		ToAddress:       in.To.Address,
		FromAccountID:   fromAccountID,
		FromBotID:       in.From.BotID,
		FromTaskSlug:    in.From.TaskSlug,
		FromAddress:     in.From.Address,
		Channel:         channel,
		Intent:          in.Intent,
		Preview:         in.Preview,
		DMID:            in.DMID,
		MessageID:       in.MessageID,
		BoardPostID:     in.BoardPostID,
		AssignmentID:    in.AssignmentID,
		CrossAccount:    crossAccount,
		Now:             s.clock.Now().UTC(),
		TTL:             ttl,
	})
	if err != nil {
		if errors.Is(err, store.ErrReopenCooldown) {
			s.recordDeliveryMetric(ctx, channel, "refused")
			return AdmitResult{}, collab.ErrPeerRefused
		}
		return AdmitResult{}, err
	}

	switch outcome.Decision {
	case "refuse":
		s.recordDeliveryMetric(ctx, channel, "refused")
		return AdmitResult{}, collab.ErrPeerRefused
	case "deliver":
		reservation.Commit()
		s.recordDeliveryMetric(ctx, channel, "delivered")
		return AdmitResult{
			Decision: collab.GateDecision{Outcome: collab.GateDelivered},
			Tainted:  true,
		}, nil
	case "hold":
		reservation.Commit()
		s.recordDeliveryMetric(ctx, channel, "held")
		if outcome.Created && outcome.Request != nil {
			s.emitRequestCreated(ctx, *outcome.Request)
		}
		var exp *time.Time
		var reqID string
		if outcome.Request != nil {
			t := outcome.Request.ExpiresAt
			exp = &t
			reqID = outcome.Request.ID
		}
		return AdmitResult{
			Decision: collab.GateDecision{
				Outcome:   collab.GateHeld,
				RequestID: reqID,
				ExpiresAt: exp,
			},
			Request: outcome.Request,
			Tainted: true,
		}, nil
	default:
		return AdmitResult{}, fmt.Errorf("peer: unexpected admission outcome %q", outcome.Decision)
	}
}

// GetBotPeerPolicy returns a bot's inbound peer policy and active standing grants.
func (s *Service) GetBotPeerPolicy(ctx context.Context, accountID, botID string) (store.BotPeerRow, []store.PeerGrantRow, error) {
	return s.store.GetBotPolicy(ctx, accountID, botID)
}

// PutBotPeerPolicy updates a bot's inbound peer policy after verifying ownership or bot:admin.
func (s *Service) PutBotPeerPolicy(
	ctx context.Context,
	accountID, botID, callerUserID string,
	callerIsAdmin bool,
	inboundMode string,
	maxInboundPerHour *int,
	expectedVersion *int64,
) (store.BotPeerRow, []store.PeerGrantRow, error) {
	mode := strings.TrimSpace(inboundMode)
	switch mode {
	case "allow_all", "approve_requests", "deny_all":
	default:
		return store.BotPeerRow{}, nil, fmt.Errorf("%w: inbound_mode must be allow_all, approve_requests, or deny_all", ports.ErrInvalidInput)
	}
	if maxInboundPerHour != nil && (*maxInboundPerHour < 1 || *maxInboundPerHour > 1000) {
		return store.BotPeerRow{}, nil, fmt.Errorf("%w: max_inbound_per_hour must be between 1 and 1000", ports.ErrInvalidInput)
	}

	cur, _, err := s.store.GetBotPolicy(ctx, accountID, botID)
	if err != nil {
		return store.BotPeerRow{}, nil, err
	}
	if !callerCanManageBot(cur, callerUserID, callerIsAdmin) {
		return store.BotPeerRow{}, nil, ErrNotOwnerOrAdmin
	}

	actor := "user:" + strings.TrimSpace(callerUserID)
	return s.store.PutBotPolicy(ctx, accountID, botID, actor, mode, maxInboundPerHour, expectedVersion, s.clock.Now().UTC())
}

// RevokePeerGrant revokes a standing peer grant after verifying ownership or bot:admin.
func (s *Service) RevokePeerGrant(ctx context.Context, accountID, botID, grantID, callerUserID string, callerIsAdmin bool) error {
	cleanUserID := strings.TrimSpace(callerUserID)
	if cleanUserID == "" {
		return ErrNotOwnerOrAdmin
	}
	cur, _, err := s.store.GetBotPolicy(ctx, accountID, botID)
	if err != nil {
		return err
	}
	if !callerCanManageBot(cur, cleanUserID, callerIsAdmin) {
		return ErrNotOwnerOrAdmin
	}
	return s.store.RevokeGrant(ctx, accountID, botID, grantID, cleanUserID, s.clock.Now().UTC())
}

// ListPeerRequests lists peer requests for botID in accountID.
func (s *Service) ListPeerRequests(ctx context.Context, accountID, botID, statusFilter string, limit int) ([]store.PeerRequestRow, error) {
	return s.store.ListPeerRequests(ctx, accountID, botID, statusFilter, s.clock.Now().UTC(), limit)
}

// DecidePeerRequest decides a pending peer request.
// Enforces human-only (callerUntrusted -> 403 + fail-closed audit row) AND caller == owner_user_id || bot:admin.
// When approved (`allow_once` or `always_allow`), invokes registered delivery callbacks.
func (s *Service) DecidePeerRequest(
	ctx context.Context,
	accountID, requestID, decision, callerUserID string,
	callerIsAdmin, callerUntrusted bool,
) (store.PeerRequestRow, error) {
	if callerUntrusted || strings.TrimSpace(callerUserID) == "" {
		if auditErr := s.store.RecordAudit(ctx, store.AuditRow{
			AccountID: accountID,
			Actor:     "untrusted:" + strings.TrimSpace(callerUserID),
			Action:    "peer.request.decide",
			Kind:      "peer_request",
			Target:    requestID,
			Outcome:   "denied_untrusted",
			At:        s.clock.Now().UTC(),
		}); auditErr != nil {
			return store.PeerRequestRow{}, fmt.Errorf("peer: record untrusted denial audit: %w", auditErr)
		}
		return store.PeerRequestRow{}, ErrUntrustedActor
	}

	dec := strings.TrimSpace(decision)
	switch dec {
	case "allow_once", "always_allow", "deny", "block":
	default:
		return store.PeerRequestRow{}, fmt.Errorf("%w: decision must be allow_once, always_allow, deny, or block", ports.ErrInvalidInput)
	}

	updated, _, err := s.store.DecidePeerRequest(
		ctx,
		accountID,
		requestID,
		dec,
		strings.TrimSpace(callerUserID),
		s.clock.Now().UTC(),
		func(bot store.BotPeerRow) error {
			if !callerCanManageBot(bot, callerUserID, callerIsAdmin) {
				return ErrNotOwnerOrAdmin
			}
			return nil
		},
	)
	if err != nil {
		return store.PeerRequestRow{}, err
	}

	s.recordDecidedMetric(ctx, dec)
	s.emitRequestDecided(ctx, updated)

	if dec == "allow_once" || dec == "always_allow" {
		s.cbMu.RLock()
		cbs := append([]ApprovalCallback(nil), s.onApproved...)
		s.cbMu.RUnlock()
		for _, cb := range cbs {
			if cbErr := cb(ctx, updated); cbErr != nil {
				return updated, cbErr
			}
		}
	}

	return updated, nil
}

// OnApprovalAnswered bridges answers from POST /api/v1/approvals/{approvalId}/answer
// into the linked peer_requests row.
func (s *Service) OnApprovalAnswered(
	ctx context.Context,
	accountID, approvalID, answer, callerUserID string,
	callerIsAdmin bool,
) error {
	req, err := s.store.GetPeerRequestByApprovalID(ctx, accountID, approvalID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return nil // approval is not linked to a peer request
		}
		return err
	}
	if req.Status != "pending" {
		return nil
	}
	var decision string
	switch strings.TrimSpace(answer) {
	case "allow_once":
		decision = "allow_once"
	case "allow_always", "allow_kind", "always_allow":
		decision = "always_allow"
	case "deny":
		decision = "deny"
	default:
		return nil
	}
	_, err = s.DecidePeerRequest(ctx, accountID, req.ID, decision, callerUserID, callerIsAdmin, false)
	return err
}

// SweepExpired expires all past-due pending peer requests in accountID and emits events.
func (s *Service) SweepExpired(ctx context.Context, accountID string) ([]store.PeerRequestRow, error) {
	expired, err := s.store.ExpirePendingRequests(ctx, accountID, s.clock.Now().UTC())
	if err != nil {
		return nil, err
	}
	for _, row := range expired {
		s.recordDecidedMetric(ctx, "expired")
		s.emitRequestDecided(ctx, row)
	}
	return expired, nil
}

func callerCanManageBot(bot store.BotPeerRow, callerUserID string, callerIsAdmin bool) bool {
	if callerIsAdmin {
		return true
	}
	caller := strings.TrimSpace(callerUserID)
	owner := strings.TrimSpace(bot.OwnerUserID)
	return caller != "" && owner != "" && caller == owner
}

func normalizeChannel(ch string) string {
	switch strings.TrimSpace(ch) {
	case "direct_message", "board_mention", "delegate", "message_bot", "board_join":
		return strings.TrimSpace(ch)
	case "board":
		return "board_mention"
	case "assignment":
		return "delegate"
	default:
		return "direct_message"
	}
}

func parseEnvDuration(key string, fallback time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return fallback
	}
	return d
}

func (s *Service) recordDeliveryMetric(ctx context.Context, channel, outcome string) {
	if s.hasDelivCounter {
		s.deliveriesCounter.Add(ctx, 1,
			attribute.String("channel", channel),
			attribute.String("outcome", outcome),
		)
	}
}

func (s *Service) recordDecidedMetric(ctx context.Context, decision string) {
	if s.hasDecCounter {
		s.decidedCounter.Add(ctx, 1,
			attribute.String("decision", decision),
		)
	}
}

func (s *Service) emitRequestCreated(ctx context.Context, row store.PeerRequestRow) {
	if s.bus == nil {
		return
	}
	evt := gen.PeerRequestCreatedEvent{
		RequestID:   row.ID,
		ToBotID:     row.ToBotID,
		FromAddress: row.FromAddress,
		Channel:     row.Channel,
		Status:      row.Status,
		ExpiresAt:   row.ExpiresAt.UTC().Format(time.RFC3339),
		ApprovalID:  row.ApprovalID,
	}
	if payload, err := json.Marshal(evt); err == nil {
		_ = s.bus.Publish(ctx, evt.Type(), payload)
	}
}

// RebindRequestDM repoints peer_requests created against a tentative DM id that
// lost an OpenOrGetDMWithID pair race to the canonical DM id.
func (s *Service) RebindRequestDM(ctx context.Context, accountID, tentativeDMID, canonicalDMID string) error {
	return s.store.RebindRequestDM(ctx, accountID, tentativeDMID, canonicalDMID)
}

func (s *Service) emitRequestDecided(ctx context.Context, row store.PeerRequestRow) {
	if s.bus == nil {
		return
	}
	decidedAt := ""
	if row.DecidedAt != nil {
		decidedAt = row.DecidedAt.UTC().Format(time.RFC3339)
	}
	evt := gen.PeerRequestDecidedEvent{
		RequestID:   row.ID,
		ToBotID:     row.ToBotID,
		FromAddress: row.FromAddress,
		Channel:     row.Channel,
		Status:      row.Status,
		Decision:    row.Decision,
		DecidedAt:   decidedAt,
	}
	if payload, err := json.Marshal(evt); err == nil {
		_ = s.bus.Publish(ctx, evt.Type(), payload)
	}
}

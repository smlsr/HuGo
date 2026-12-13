package dms

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/addressing"
	"github.com/hugo-ai/hugo/internal/peer"
	"github.com/hugo-ai/hugo/internal/peer/guards"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	store "github.com/hugo-ai/hugo/internal/store/dms"
	peerstore "github.com/hugo-ai/hugo/internal/store/peer"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
)

const MaxDMTextChars = guards.DefaultMaxTextChars

var (
	// ErrDMClosed is returned when trying to send a message into a closed DM (409 Conflict).
	ErrDMClosed = fmt.Errorf("%w: direct message conversation is closed", ports.ErrConflict)

	// ErrForbidden is returned when a caller lacks identity or permission for a DM action (403 Forbidden).
	ErrForbidden = errors.New("dms: forbidden")
)

// Config configures the CAP-BOT-ROOMS-03 direct message service.
type Config struct {
	Store    *store.Store
	Resolver collab.AddressResolver
	PeerGate collab.PeerGate
	PeerSvc  *peer.Service // optional rich peer service for detailed admission & approval callback wiring
	Clock    ports.Clock
	Bus      ports.Bus
	Wake     WakeCallback
}

// Service implements CAP-BOT-ROOMS-03 1:1 agent direct message operations.
type Service struct {
	store    *store.Store
	resolver collab.AddressResolver
	peerGate collab.PeerGate
	peerSvc  *peer.Service
	clock    ports.Clock
	bus      ports.Bus

	wakeMu sync.RWMutex
	wake   WakeCallback
}

// New constructs a DM Service and subscribes to PeerSvc approval callbacks when provided.
func New(cfg Config) (*Service, error) {
	if cfg.Store == nil {
		return nil, errors.New("dms service: store is required")
	}
	if cfg.Resolver == nil {
		return nil, errors.New("dms service: address resolver is required")
	}
	if cfg.PeerGate == nil && cfg.PeerSvc == nil {
		return nil, errors.New("dms service: peer gate is required")
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	gate := cfg.PeerGate
	if gate == nil {
		gate = cfg.PeerSvc
	}
	s := &Service{
		store:    cfg.Store,
		resolver: cfg.Resolver,
		peerGate: gate,
		peerSvc:  cfg.PeerSvc,
		clock:    clk,
		bus:      cfg.Bus,
		wake:     cfg.Wake,
	}
	if cfg.PeerSvc != nil {
		cfg.PeerSvc.OnApproved(s.onPeerRequestApproved)
	}
	return s, nil
}

// SetWakeCallback installs or replaces the recipient wake callback.
func (s *Service) SetWakeCallback(cb WakeCallback) {
	s.wakeMu.Lock()
	defer s.wakeMu.Unlock()
	s.wake = cb
}

// OpenInput describes a request to open (or reuse) a 1:1 DM and send the first message.
type OpenInput struct {
	AccountID    string
	FromAddress  string
	ToAddress    string
	Intent       string
	Text         string
	Data         map[string]any
	ArtifactRefs []store.ArtifactRefRow
	Reply        string
	RootID       string
	Unattended   bool
}

// OpenResult captures the result of OpenDirectMessage.
type OpenResult struct {
	DM          store.DMRow
	Delivery    string // "delivered" | "pending_approval"
	Message     store.MessageRow
	PeerRequest *peerstore.PeerRequestRow
	Envelope    *Envelope
}

// SendInput describes a follow-up message in an existing DM.
type SendInput struct {
	AccountID    string
	DMID         string
	FromAddress  string // empty when the human owner posts directly (trusted, resets hop to 0)
	ActorUserID  string // used as provenance label when FromAddress == ""
	Intent       string
	Text         string
	Data         map[string]any
	ArtifactRefs []store.ArtifactRefRow
	Reply        string
	RootID       string
	Unattended   bool
}

// SendResult captures the result of SendDirectMessage.
type SendResult struct {
	DM          store.DMRow
	Delivery    string // "delivered" | "pending_approval"
	Message     store.MessageRow
	PeerRequest *peerstore.PeerRequestRow
	Envelope    *Envelope
}

// OpenDirectMessage opens or reuses the 1:1 DM for the unordered pair (from_address, to_address)
// and sends the first message through the recipient's PeerGate.
func (s *Service) OpenDirectMessage(ctx context.Context, in OpenInput) (OpenResult, error) {
	accountID := strings.TrimSpace(in.AccountID)
	if accountID == "" {
		var err error
		accountID, err = ports.RequireAccount(ctx)
		if err != nil {
			return OpenResult{}, err
		}
	}
	if strings.TrimSpace(in.FromAddress) == "" || strings.TrimSpace(in.ToAddress) == "" {
		return OpenResult{}, fmt.Errorf("%w: from_address and to_address are required", ports.ErrInvalidInput)
	}
	if err := validateDMText(in.Text); err != nil {
		return OpenResult{}, err
	}
	intent := normalizeIntent(in.Intent)
	reply := normalizeReply(in.Reply)

	acctCtx := ports.WithAccount(ctx, accountID)
	fromEP, err := s.resolver.Resolve(acctCtx, in.FromAddress)
	if err != nil {
		return OpenResult{}, ports.ErrNotFound
	}
	if fromEP.AccountID != accountID {
		return OpenResult{}, ports.ErrNotFound
	}
	toEP, err := s.resolver.Resolve(acctCtx, in.ToAddress)
	if err != nil {
		return OpenResult{}, ports.ErrNotFound
	}
	if fromEP.AccountID == toEP.AccountID && fromEP.BotID == toEP.BotID && fromEP.TaskSlug == toEP.TaskSlug {
		return OpenResult{}, fmt.Errorf("%w: cannot open a direct message to the same endpoint", ports.ErrInvalidInput)
	}

	now := s.clock.Now().UTC().Truncate(time.Microsecond)
	pairKey := store.CanonicalPairKey(
		fromEP.AccountID, fromEP.BotID, fromEP.TaskSlug,
		toEP.AccountID, toEP.BotID, toEP.TaskSlug,
	)

	existingDM, found, err := s.store.FindDMByPairKey(acctCtx, accountID, pairKey)
	if err != nil {
		return OpenResult{}, err
	}
	if found && existingDM.Status == "closed" {
		return OpenResult{}, ErrDMClosed
	}

	dmID := existingDM.ID
	existingHop := existingDM.Hop
	if !found {
		dmID = corestore.NewULID()
		existingHop = 0
	}
	nextHop := guards.EffectiveHop(existingHop, false)
	msgID := corestore.NewULID()

	// Run peer gate FIRST before persisting any new DM row so refused/deny_all never leaves a stub DM.
	admitRes, err := s.admitPeerDelivery(acctCtx, fromEP, toEP, dmID, msgID, pairKey, intent, in.Text, nextHop, in.RootID, in.Unattended)
	if err != nil {
		return OpenResult{}, err
	}

	var msgDelivery, respDelivery, dmStatus, peerReqID string
	switch admitRes.Decision.Outcome {
	case collab.GateDelivered:
		msgDelivery = "delivered"
		respDelivery = "delivered"
		dmStatus = "open"
	case collab.GateHeld:
		msgDelivery = "held"
		respDelivery = "pending_approval"
		dmStatus = "pending"
		peerReqID = admitRes.Decision.RequestID
	default:
		return OpenResult{}, collab.ErrPeerRefused
	}

	dm := existingDM
	if !found {
		dm, _, err = s.store.OpenOrGetDMWithID(
			acctCtx,
			accountID,
			dmID,
			store.EndpointInput{
				AccountID: fromEP.AccountID,
				BotID:     fromEP.BotID,
				TaskSlug:  fromEP.TaskSlug,
				Address:   fromEP.Address,
			},
			store.EndpointInput{
				AccountID: toEP.AccountID,
				BotID:     toEP.BotID,
				TaskSlug:  toEP.TaskSlug,
				Address:   toEP.Address,
			},
			dmStatus,
			now,
		)
		if err != nil {
			return OpenResult{}, err
		}
		if dm.Status == "closed" {
			return OpenResult{}, ErrDMClosed
		}
	}
	if s.peerSvc != nil &&
		admitRes.Request != nil &&
		admitRes.Request.DMID != "" &&
		admitRes.Request.DMID != dm.ID &&
		peerRequestMatchesTarget(admitRes.Request, toEP) {
		if err := s.peerSvc.RebindRequestDM(acctCtx, toEP.AccountID, admitRes.Request.DMID, dm.ID); err != nil {
			return OpenResult{}, err
		}
		admitRes.Request.DMID = dm.ID
	}

	savedMsg, updatedDM, err := s.store.AppendMessage(acctCtx, accountID, dm.ID, store.MessageRow{
		ID:            msgID,
		DMID:          dm.ID,
		AccountID:     accountID,
		FromAddress:   fromEP.Address,
		ToAddress:     toEP.Address,
		Intent:        intent,
		Text:          in.Text,
		Data:          in.Data,
		ArtifactRefs:  in.ArtifactRefs,
		Reply:         reply,
		Hop:           nextHop,
		Tainted:       true,
		Delivery:      msgDelivery,
		PeerRequestID: peerReqID,
		CreatedAt:     now,
	}, dmStatus)
	if err != nil {
		return OpenResult{}, err
	}

	s.emitDMCreated(acctCtx, updatedDM.ID, savedMsg)

	var envPtr *Envelope
	if msgDelivery == "delivered" {
		env := BuildBotMessageEnvelope(
			updatedDM.ID, savedMsg.ID, fromEP.Address, toEP.Address,
			toEP.AccountID, toEP.BotID, toEP.TaskSlug,
			intent, reply, in.Text, in.Data, nextHop, true,
		)
		envPtr = &env
		s.dispatchWake(acctCtx, env)
	}

	return OpenResult{
		DM:          updatedDM,
		Delivery:    respDelivery,
		Message:     savedMsg,
		PeerRequest: admitRes.Request,
		Envelope:    envPtr,
	}, nil
}

// SendDirectMessage appends a follow-up message to an existing DM.
// When FromAddress is empty, the message is treated as a trusted human owner message (tainted=false, hop=0).
func (s *Service) SendDirectMessage(ctx context.Context, in SendInput) (SendResult, error) {
	accountID := strings.TrimSpace(in.AccountID)
	if accountID == "" {
		var err error
		accountID, err = ports.RequireAccount(ctx)
		if err != nil {
			return SendResult{}, err
		}
	}
	if err := validateDMText(in.Text); err != nil {
		return SendResult{}, err
	}
	intent := normalizeIntent(in.Intent)
	reply := normalizeReply(in.Reply)

	acctCtx := ports.WithAccount(ctx, accountID)
	dm, err := s.store.GetDM(acctCtx, accountID, in.DMID)
	if err != nil {
		return SendResult{}, err
	}
	if dm.Status == "closed" {
		return SendResult{}, ErrDMClosed
	}

	now := s.clock.Now().UTC()
	msgID := corestore.NewULID()

	// Case 1: Person message (from_address omitted) -> trusted, resets hop to 0, wakes recipient immediately.
	if strings.TrimSpace(in.FromAddress) == "" {
		actorUID := strings.TrimSpace(in.ActorUserID)
		if actorUID == "" {
			return SendResult{}, fmt.Errorf("%w: authenticated user identity is required to send person messages", ErrForbidden)
		}
		fromLabel := "user:" + actorUID
		target := dm.Recipient
		if target.ParticipantAccountID != accountID && dm.Initiator.ParticipantAccountID == accountID {
			target = dm.Initiator
		}
		// Reset ping-pong guard window for this DM pair on person intervention.
		if s.peerSvc != nil {
			s.peerSvc.Guarder().RecordToolSuccess(dm.PairKey, in.RootID)
		}
		savedMsg, updatedDM, err := s.store.AppendMessage(acctCtx, accountID, dm.ID, store.MessageRow{
			ID:           msgID,
			DMID:         dm.ID,
			AccountID:    accountID,
			FromAddress:  fromLabel,
			ToAddress:    target.Address,
			Intent:       intent,
			Text:         in.Text,
			Data:         in.Data,
			ArtifactRefs: in.ArtifactRefs,
			Reply:        reply,
			Hop:          0,
			Tainted:      false,
			Delivery:     "delivered",
			CreatedAt:    now,
		}, "open")
		if err != nil {
			return SendResult{}, err
		}
		s.emitDMCreated(acctCtx, updatedDM.ID, savedMsg)

		env := BuildBotMessageEnvelope(
			updatedDM.ID, savedMsg.ID, fromLabel, target.Address,
			target.ParticipantAccountID, target.ParticipantBotID, target.TaskSlug,
			intent, reply, in.Text, in.Data, 0, false,
		)
		s.dispatchWake(acctCtx, env)

		return SendResult{
			DM:       updatedDM,
			Delivery: "delivered",
			Message:  savedMsg,
			Envelope: &env,
		}, nil
	}

	// Case 2: Bot/task sender -> resolve sender, verify participant, route through recipient's PeerGate.
	fromEP, err := s.resolver.Resolve(acctCtx, in.FromAddress)
	if err != nil || fromEP.AccountID != accountID {
		return SendResult{}, ports.ErrNotFound
	}
	var toPart store.ParticipantRow
	switch {
	case matchesParticipant(fromEP, dm.Initiator):
		toPart = dm.Recipient
	case matchesParticipant(fromEP, dm.Recipient):
		toPart = dm.Initiator
	default:
		// Non-participant sender gets 404.
		return SendResult{}, ports.ErrNotFound
	}
	toEP := collab.Endpoint{
		Address:   toPart.Address,
		AccountID: toPart.ParticipantAccountID,
		BotID:     toPart.ParticipantBotID,
		TaskSlug:  toPart.TaskSlug,
	}

	nextHop := guards.EffectiveHop(dm.Hop, false)
	admitRes, err := s.admitPeerDelivery(acctCtx, fromEP, toEP, dm.ID, msgID, dm.PairKey, intent, in.Text, nextHop, in.RootID, in.Unattended)
	if err != nil {
		return SendResult{}, err
	}

	var msgDelivery, respDelivery, dmStatus, peerReqID string
	switch admitRes.Decision.Outcome {
	case collab.GateDelivered:
		msgDelivery = "delivered"
		respDelivery = "delivered"
		dmStatus = "open"
	case collab.GateHeld:
		msgDelivery = "held"
		respDelivery = "pending_approval"
		dmStatus = "pending"
		peerReqID = admitRes.Decision.RequestID
	default:
		return SendResult{}, collab.ErrPeerRefused
	}

	savedMsg, updatedDM, err := s.store.AppendMessage(acctCtx, accountID, dm.ID, store.MessageRow{
		ID:            msgID,
		DMID:          dm.ID,
		AccountID:     accountID,
		FromAddress:   fromEP.Address,
		ToAddress:     toEP.Address,
		Intent:        intent,
		Text:          in.Text,
		Data:          in.Data,
		ArtifactRefs:  in.ArtifactRefs,
		Reply:         reply,
		Hop:           nextHop,
		Tainted:       true,
		Delivery:      msgDelivery,
		PeerRequestID: peerReqID,
		CreatedAt:     now,
	}, dmStatus)
	if err != nil {
		return SendResult{}, err
	}

	s.emitDMCreated(acctCtx, updatedDM.ID, savedMsg)

	var envPtr *Envelope
	if msgDelivery == "delivered" {
		env := BuildBotMessageEnvelope(
			updatedDM.ID, savedMsg.ID, fromEP.Address, toEP.Address,
			toEP.AccountID, toEP.BotID, toEP.TaskSlug,
			intent, reply, in.Text, in.Data, nextHop, true,
		)
		envPtr = &env
		s.dispatchWake(acctCtx, env)
	}

	return SendResult{
		DM:          updatedDM,
		Delivery:    respDelivery,
		Message:     savedMsg,
		PeerRequest: admitRes.Request,
		Envelope:    envPtr,
	}, nil
}

// ListBotDirectMessages returns keyset-paginated 1:1 DMs for botID (optionally filtered by taskSlug and status).
func (s *Service) ListBotDirectMessages(ctx context.Context, accountID, botID, taskSlug, status, cursor string, limit int) ([]store.DMRow, string, error) {
	return s.store.ListBotDMs(ctx, accountID, botID, taskSlug, status, cursor, limit)
}

// GetDirectMessage returns one DM if callerAccountID is a participant.
func (s *Service) GetDirectMessage(ctx context.Context, accountID, dmID string) (store.DMRow, error) {
	return s.store.GetDM(ctx, accountID, dmID)
}

// ListDirectMessageMessages returns keyset-paginated messages of dmID if callerAccountID is a participant.
func (s *Service) ListDirectMessageMessages(ctx context.Context, accountID, dmID, cursor string, limit int) ([]store.MessageRow, string, error) {
	return s.store.ListMessages(ctx, accountID, dmID, cursor, limit)
}

// CloseDirectMessage closes dmID so no further messages can be sent (409).
func (s *Service) CloseDirectMessage(ctx context.Context, accountID, dmID, reason string) (store.DMRow, error) {
	return s.store.CloseDM(ctx, accountID, dmID, reason, s.clock.Now().UTC())
}

// onPeerRequestApproved is invoked when the recipient owner approves a held DM peer request.
func (s *Service) onPeerRequestApproved(ctx context.Context, req peerstore.PeerRequestRow) error {
	if req.Channel != "direct_message" || strings.TrimSpace(req.DMID) == "" {
		return nil
	}
	deliveredMsg, updatedDM, transitioned, err := s.store.MarkMessageDelivered(ctx, req.AccountID, req.DMID, req.MessageID, req.ID)
	if err != nil {
		return err
	}
	if !transitioned {
		return nil
	}
	s.emitDMCreated(ctx, updatedDM.ID, deliveredMsg)

	var toPart store.ParticipantRow
	switch {
	case matchParticipantToRequest(updatedDM.Initiator, req):
		toPart = updatedDM.Initiator
	case matchParticipantToRequest(updatedDM.Recipient, req):
		toPart = updatedDM.Recipient
	default:
		return nil
	}
	env := BuildBotMessageEnvelope(
		updatedDM.ID, deliveredMsg.ID, deliveredMsg.FromAddress, toPart.Address,
		toPart.ParticipantAccountID, toPart.ParticipantBotID, toPart.TaskSlug,
		deliveredMsg.Intent, deliveredMsg.Reply, deliveredMsg.Text, deliveredMsg.Data,
		deliveredMsg.Hop, true,
	)
	s.dispatchWake(ctx, env)
	return nil
}

func peerRequestMatchesTarget(req *peerstore.PeerRequestRow, toEP collab.Endpoint) bool {
	if req == nil || strings.TrimSpace(req.DMID) == "" {
		return false
	}
	reqTo := strings.TrimSpace(req.ToAddress)
	if reqTo == "" {
		return strings.TrimSpace(toEP.TaskSlug) == ""
	}
	if parsed, err := addressing.ParseAddress(reqTo); err == nil {
		return strings.EqualFold(strings.TrimSpace(parsed.TaskSlug), strings.TrimSpace(toEP.TaskSlug))
	}
	return strings.EqualFold(reqTo, strings.TrimSpace(toEP.Address))
}

func matchParticipantToRequest(p store.ParticipantRow, req peerstore.PeerRequestRow) bool {
	reqAddr := strings.TrimSpace(req.ToAddress)
	if reqAddr != "" && strings.EqualFold(strings.TrimSpace(p.Address), reqAddr) {
		return true
	}
	if strings.TrimSpace(p.ParticipantAccountID) != strings.TrimSpace(req.AccountID) ||
		strings.TrimSpace(p.ParticipantBotID) != strings.TrimSpace(req.ToBotID) {
		return false
	}
	if reqAddr != "" {
		if parsed, err := addressing.ParseAddress(reqAddr); err == nil {
			expectedKind := "bot"
			expectedID := strings.TrimSpace(req.ToBotID)
			if parsed.TaskSlug != "" {
				expectedKind = "task"
				expectedID = strings.TrimSpace(req.ToBotID) + "/" + strings.ToLower(strings.TrimSpace(parsed.TaskSlug))
			}
			return strings.EqualFold(strings.TrimSpace(p.ParticipantKind), expectedKind) &&
				strings.EqualFold(strings.TrimSpace(p.ParticipantID), expectedID) &&
				strings.EqualFold(strings.TrimSpace(p.TaskSlug), parsed.TaskSlug)
		}
	}
	return strings.TrimSpace(p.ParticipantKind) == "bot" && strings.TrimSpace(p.TaskSlug) == ""
}

func (s *Service) admitPeerDelivery(
	ctx context.Context,
	fromEP, toEP collab.Endpoint,
	dmID, messageID, pairKey, intent, text string,
	hop int,
	rootID string,
	unattended bool,
) (peer.AdmitResult, error) {
	if s.peerSvc != nil {
		return s.peerSvc.AdmitDetailed(ctx, peer.AdmitInput{
			From:       fromEP,
			To:         toEP,
			Channel:    "direct_message",
			Intent:     intent,
			Preview:    text,
			Hop:        hop,
			TextLen:    len([]rune(text)),
			PairKey:    pairKey,
			RootID:     rootID,
			DMID:       dmID,
			MessageID:  messageID,
			Unattended: unattended,
		})
	}
	dec, err := s.peerGate.Admit(ctx, collab.PeerDelivery{
		From:             fromEP,
		To:               toEP,
		Channel:          "direct_message",
		Intent:           intent,
		Preview:          text,
		Hop:              hop,
		SenderUnattended: unattended,
	})
	if err != nil {
		return peer.AdmitResult{}, err
	}
	return peer.AdmitResult{Decision: dec, Tainted: true}, nil
}

func (s *Service) dispatchWake(ctx context.Context, env Envelope) {
	s.wakeMu.RLock()
	cb := s.wake
	s.wakeMu.RUnlock()
	if cb != nil {
		_ = cb(ctx, env)
	}
}

func (s *Service) emitDMCreated(ctx context.Context, dmID string, msg store.MessageRow) {
	if s.bus == nil {
		return
	}
	evt := gen.DmMessageCreatedEvent{
		DmID:            dmID,
		MessageID:       msg.ID,
		FromAddress:     msg.FromAddress,
		ToAddress:       msg.ToAddress,
		Intent:          msg.Intent,
		Delivery:        msg.Delivery,
		Hop:             int32(msg.Hop),
		AttachmentCount: int32(len(msg.ArtifactRefs)),
	}
	if payload, err := json.Marshal(evt); err == nil {
		_ = s.bus.Publish(ctx, evt.Type(), payload)
	}
}

func matchesParticipant(ep collab.Endpoint, p store.ParticipantRow) bool {
	if strings.TrimSpace(ep.AccountID) != strings.TrimSpace(p.ParticipantAccountID) {
		return false
	}
	if strings.TrimSpace(ep.BotID) != strings.TrimSpace(p.ParticipantBotID) {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(ep.TaskSlug), strings.TrimSpace(p.TaskSlug))
}

func validateDMText(text string) error {
	if strings.TrimSpace(text) == "" {
		return fmt.Errorf("%w: text is required", ports.ErrInvalidInput)
	}
	if len([]rune(text)) > MaxDMTextChars {
		return fmt.Errorf("%w: text exceeds %d characters (attach longer content as an artifact)", ports.ErrInvalidInput, MaxDMTextChars)
	}
	return nil
}

func normalizeIntent(in string) string {
	switch strings.TrimSpace(in) {
	case "request", "question", "result", "status", "fyi":
		return strings.TrimSpace(in)
	default:
		return "question"
	}
}

func normalizeReply(in string) string {
	switch strings.TrimSpace(in) {
	case "resume", "poll", "none":
		return strings.TrimSpace(in)
	default:
		return "resume"
	}
}

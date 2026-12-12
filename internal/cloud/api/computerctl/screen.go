package computerctl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"go.opentelemetry.io/otel/attribute"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/computer/lifecycle"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// ScreenWSMessage is the server-to-client WebSocket JSON envelope on
// GET /api/v1/computers/{computerId}/screen.
type ScreenWSMessage struct {
	Type       string             `json:"type"` // "ready" | "frame" | "input_ack" | "takeover_ack" | "handback_ack" | "pong" | "error"
	SessionID  string             `json:"session_id,omitempty"`
	ComputerID string             `json:"computer_id,omitempty"`
	Capability string             `json:"capability,omitempty"`
	Holder     string             `json:"holder,omitempty"`
	Fence      uint64             `json:"fence,omitempty"`
	ExpiresAt  *time.Time         `json:"expires_at,omitempty"`
	Frame      *ports.ScreenFrame `json:"frame,omitempty"`
	Accepted   bool               `json:"accepted,omitempty"`
	Code       string             `json:"code,omitempty"`
	Message    string             `json:"message,omitempty"`
}

// screenClientMessage is the client-to-server WebSocket JSON envelope on
// GET /api/v1/computers/{computerId}/screen. Any holder/actor fields sent by
// clients are intentionally omitted and never trusted; takeover holder and
// audit actor are derived strictly from the authenticated human principal.
type screenClientMessage struct {
	Type  string              `json:"type"` // "input" | "takeover" | "handback" | "ping"
	Input *ports.InputRequest `json:"input,omitempty"`
	Force bool                `json:"force,omitempty"`

	// Convenience top-level input fields when clients omit the nested "input" object.
	Kind      ports.InputKind `json:"kind,omitempty"`
	X         int             `json:"x,omitempty"`
	Y         int             `json:"y,omitempty"`
	Button    string          `json:"button,omitempty"`
	DeltaX    int             `json:"delta_x,omitempty"`
	DeltaY    int             `json:"delta_y,omitempty"`
	Key       string          `json:"key,omitempty"`
	Text      string          `json:"text,omitempty"`
	Modifiers []string        `json:"modifiers,omitempty"`
}

// OpenComputerScreen handles GET /api/v1/computers/{computerId}/screen.
//
// Authorization & capability model:
//   - HTTP upgrade requires Casbin (computer, read) (enforced by middleware and
//     verified against the tenant-scoped computer row; cross-tenant callers
//     receive 404 problem+json without leaking existence).
//   - Interactive control and takeover additionally require BOTH Casbin
//     (computer, control) AND an authenticated interactive human session
//     principal (bots, API keys, devices, services, and untrusted callers are
//     refused control/takeover and downgraded to view-only).
//   - View-only sessions (e.g. viewer@acme.test) receive live frames from the
//     companion box opened with ports.ScreenCapabilityView; any input or
//     takeover frame is dropped, answered with {"type":"error","code":"forbidden"},
//     and written to the refusal audit log.
//   - Control sessions acquire a fenced single-controller takeover lease whose
//     holder is derived strictly from the authenticated human principal and
//     record hash-chained start/end audit events.
func (h *Handler) OpenComputerScreen(w http.ResponseWriter, r *http.Request, computerId string, params gen.OpenComputerScreenParams) {
	ctx, span := h.startSpan(r.Context(), "computerctl.open_screen", attribute.String("op", "openComputerScreen"))
	defer span.End()
	r = r.WithContext(ctx)

	principal, ok := h.requirePrincipal(w, r)
	if !ok {
		return
	}

	// Defense-in-depth: verify Casbin (computer, read) before opening screen.
	if h.enforcer != nil {
		canRead, rErr := h.enforcer.Enforce(ctx, principal.Subject, principal.Domain(), "computer", "read")
		if rErr != nil {
			h.logOutcome(ctx, principal.AccountID, "", "", "authz_error")
			httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("authorization enforcer unavailable"))
			return
		}
		if !canRead {
			h.recordAuthzRefusal(ctx, principal, "read", "openComputerScreen", http.StatusForbidden, "policy_deny")
			h.logOutcome(ctx, principal.AccountID, "", "", "forbidden")
			httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("permission denied"))
			return
		}
	}

	comp, ok := h.lookupComputer(w, r, principal, computerId, "read")
	if !ok {
		return
	}

	box, ok := h.resolveBox(w, r, principal, comp)
	if !ok {
		return
	}

	// Determine control capability strictly through Casbin (zero role checks)
	// plus human interactive session validation.
	canControlPolicy, err := h.enforceControl(ctx, principal)
	if err != nil {
		h.logOutcome(ctx, principal.AccountID, "", "", "authz_error")
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("authorization enforcer unavailable"))
		return
	}

	humanHolder, humanErr := validateHumanTakeoverPrincipal(principal)
	humanAllowed := canControlPolicy && humanErr == nil

	requestedCap := ports.ScreenCapabilityView
	if params.Capability != nil {
		switch *params.Capability {
		case gen.Control:
			requestedCap = ports.ScreenCapabilityControl
		case gen.View:
			requestedCap = ports.ScreenCapabilityView
		default:
			httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("capability must be 'view' or 'control'"))
			return
		}
	} else if humanAllowed {
		requestedCap = ports.ScreenCapabilityControl
	}

	effectiveCap := ports.ScreenCapabilityView
	if requestedCap == ports.ScreenCapabilityControl && humanAllowed {
		effectiveCap = ports.ScreenCapabilityControl
	}

	mode := ports.ScreenModeDesktop
	if params.Mode != nil {
		switch *params.Mode {
		case gen.Desktop:
			mode = ports.ScreenModeDesktop
		case gen.Browser:
			mode = ports.ScreenModeBrowser
		default:
			httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("mode must be 'desktop' or 'browser'"))
			return
		}
	}

	fps := defaultScreenFPS
	if params.Fps != nil {
		if *params.Fps < 1 || *params.Fps > maxScreenFPS {
			httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, fmt.Errorf("fps must be between 1 and %d", maxScreenFPS))
			return
		}
		fps = *params.Fps
	}

	if params.Quality != nil {
		if *params.Quality < minScreenQuality || *params.Quality > maxScreenQuality {
			httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, fmt.Errorf("quality must be between %d and %d", minScreenQuality, maxScreenQuality))
			return
		}
	}

	botID := ""
	if params.BotId != nil {
		botID = strings.TrimSpace(*params.BotId)
	}
	leaseBotKey := botID
	if leaseBotKey == "" {
		leaseBotKey = comp.ID
	}

	tenantCtx := ports.WithAccount(ctx, principal.AccountID)

	// Open the companion box screen session BEFORE upgrading to WebSocket so
	// offline/error responses return proper HTTP 503/4xx problem+json.
	screenSess, err := box.Screen().Open(tenantCtx, ports.ScreenOpenRequest{
		BotID:      leaseBotKey,
		Mode:       mode,
		Capability: effectiveCap,
		MaxFPS:     fps,
	})
	if err != nil {
		h.logOutcome(ctx, principal.AccountID, botID, "", "screen_open_failed")
		h.writeBoxError(w, r, err)
		return
	}

	var (
		activeLease   lifecycle.Lease
		boxLeaseFence uint64
		hasLease      bool
	)
	if effectiveCap == ports.ScreenCapabilityControl {
		lease, leaseErr := h.leases.Acquire(tenantCtx, lifecycle.LeaseRequest{
			ComputerID: comp.ID,
			BotID:      leaseBotKey,
			Holder:     humanHolder,
			Kind:       lifecycle.LeaseKindTakeover,
			TTL:        defaultLeaseTTL,
		})
		if leaseErr != nil {
			_ = box.Screen().Revoke(context.WithoutCancel(tenantCtx), ports.ScreenRevokeRequest{SessionID: screenSess.SessionID})
			h.logOutcome(ctx, principal.AccountID, botID, "", "lease_acquire_failed")
			h.writeBoxError(w, r, leaseErr)
			return
		}
		boxLease, blErr := box.Screen().AcquireLease(tenantCtx, ports.ScreenLeaseRequest{
			BotID:      leaseBotKey,
			Holder:     humanHolder,
			Kind:       string(lifecycle.LeaseKindTakeover),
			TTLSeconds: int(defaultLeaseTTL / time.Second),
		})
		if blErr != nil {
			_ = h.leases.Release(context.WithoutCancel(tenantCtx), comp.ID, leaseBotKey, lease.Fence)
			_ = box.Screen().Revoke(context.WithoutCancel(tenantCtx), ports.ScreenRevokeRequest{SessionID: screenSess.SessionID})
			h.logOutcome(ctx, principal.AccountID, botID, "", "box_lease_acquire_failed")
			h.writeBoxError(w, r, blErr)
			return
		}
		activeLease = lease
		if boxLease != nil && boxLease.Fence > 0 {
			boxLeaseFence = boxLease.Fence
		} else {
			boxLeaseFence = lease.Fence
		}
		hasLease = true

		// Fail-closed: record control session start audit row BEFORE upgrading.
		if _, auditErr := h.recordAudit(tenantCtx, AuditEvent{
			AccountID: principal.AccountID,
			Actor:     humanHolder,
			BotID:     botID,
			Action:    "computer.screen.control.start",
			Kind:      "change",
			Target:    fmt.Sprintf("computer:%s/screen:%s", comp.ID, screenSess.SessionID),
			Outcome:   "allow",
		}); auditErr != nil {
			_ = box.Screen().ReleaseLease(context.WithoutCancel(tenantCtx), ports.ScreenReleaseLeaseRequest{BotID: leaseBotKey, Fence: boxLeaseFence})
			_ = h.leases.Release(context.WithoutCancel(tenantCtx), comp.ID, leaseBotKey, activeLease.Fence)
			_ = box.Screen().Revoke(context.WithoutCancel(tenantCtx), ports.ScreenRevokeRequest{SessionID: screenSess.SessionID})
			h.logOutcome(ctx, principal.AccountID, botID, "", "audit_failed")
			httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("audit log unavailable"))
			return
		}
	}

	wsConn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
	})
	if err != nil {
		if hasLease {
			_ = box.Screen().ReleaseLease(context.WithoutCancel(tenantCtx), ports.ScreenReleaseLeaseRequest{BotID: leaseBotKey, Fence: boxLeaseFence})
			_ = h.leases.Release(context.WithoutCancel(tenantCtx), comp.ID, leaseBotKey, activeLease.Fence)
			_, _ = h.recordAudit(tenantCtx, AuditEvent{
				AccountID: principal.AccountID,
				Actor:     humanHolder,
				BotID:     botID,
				Action:    "computer.screen.control.end",
				Kind:      "change",
				Target:    fmt.Sprintf("computer:%s/screen:%s", comp.ID, screenSess.SessionID),
				Outcome:   "upgrade_failed",
			})
		}
		_ = box.Screen().Revoke(context.WithoutCancel(tenantCtx), ports.ScreenRevokeRequest{SessionID: screenSess.SessionID})
		return
	}
	wsConn.SetReadLimit(maxWSMessageBytes)

	sessCtx, cancelSess := context.WithCancel(tenantCtx)
	defer cancelSess()

	var (
		stateMu         sync.Mutex
		writeMu         sync.Mutex
		curCap          = effectiveCap
		curLease        = activeLease
		curBoxFence     = boxLeaseFence
		curHasLease     = hasLease
		everHeldControl = hasLease
		endAudited      bool
	)

	writeJSON := func(msg ScreenWSMessage) error {
		payload, mErr := json.Marshal(msg)
		if mErr != nil {
			return mErr
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		return wsConn.Write(sessCtx, websocket.MessageText, payload)
	}

	auditControlEnd := func(outcome string) {
		stateMu.Lock()
		if endAudited || !everHeldControl {
			stateMu.Unlock()
			return
		}
		endAudited = true
		stateMu.Unlock()

		_, _ = h.recordAudit(tenantCtx, AuditEvent{
			AccountID: principal.AccountID,
			Actor:     humanHolder,
			BotID:     botID,
			Action:    "computer.screen.control.end",
			Kind:      "change",
			Target:    fmt.Sprintf("computer:%s/screen:%s", comp.ID, screenSess.SessionID),
			Outcome:   outcome,
		})
	}

	defer func() {
		cancelSess()
		stateMu.Lock()
		releaseLease := curHasLease
		leaseFence := curLease.Fence
		boxFence := curBoxFence
		curHasLease = false
		stateMu.Unlock()

		cleanupCtx, cleanupCancel := context.WithTimeout(context.WithoutCancel(tenantCtx), auditWriteTimeout)
		defer cleanupCancel()
		if releaseLease {
			_ = box.Screen().ReleaseLease(cleanupCtx, ports.ScreenReleaseLeaseRequest{BotID: leaseBotKey, Fence: boxFence})
			_ = h.leases.Release(cleanupCtx, comp.ID, leaseBotKey, leaseFence)
		}
		_ = box.Screen().Revoke(cleanupCtx, ports.ScreenRevokeRequest{SessionID: screenSess.SessionID})
		auditControlEnd("closed")
		_ = wsConn.Close(websocket.StatusNormalClosure, "screen session closed")
		h.logOutcome(ctx, principal.AccountID, botID, "", "screen_closed")
	}()

	readyMsg := ScreenWSMessage{
		Type:       "ready",
		SessionID:  screenSess.SessionID,
		ComputerID: comp.ID,
		Capability: string(effectiveCap),
	}
	if hasLease {
		readyMsg.Holder = activeLease.Holder
		readyMsg.Fence = activeLease.Fence
		exp := activeLease.ExpiresAt
		readyMsg.ExpiresAt = &exp
	}
	if err := writeJSON(readyMsg); err != nil {
		return
	}
	h.logOutcome(ctx, principal.AccountID, botID, "", "screen_opened_"+string(effectiveCap))

	var wg sync.WaitGroup
	if humanAllowed {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ticker := time.NewTicker(defaultLeaseRenewWindow)
			defer ticker.Stop()
			for {
				select {
				case <-sessCtx.Done():
					return
				case <-ticker.C:
					stateMu.Lock()
					held := curHasLease
					fence := curLease.Fence
					stateMu.Unlock()
					if !held {
						continue
					}
					renewed, rErr := h.leases.Renew(sessCtx, comp.ID, leaseBotKey, fence, defaultLeaseTTL)
					if rErr != nil {
						stateMu.Lock()
						curHasLease = false
						curCap = ports.ScreenCapabilityView
						stateMu.Unlock()
						_ = writeJSON(ScreenWSMessage{
							Type:    "error",
							Code:    codeLeaseLost,
							Message: "screen control lease lost",
						})
						continue
					}
					stateMu.Lock()
					curLease = renewed
					stateMu.Unlock()
				}
			}
		}()
	}

	// Stream screen frames from the companion box concurrently.
	frameCh := make(chan ports.ScreenFrame, 16)
	wg.Add(2)
	go func() {
		defer wg.Done()
		_ = box.Screen().Frames(sessCtx, screenSess.SessionID, frameCh)
	}()
	go func() {
		defer wg.Done()
		for {
			select {
			case <-sessCtx.Done():
				return
			case frame, open := <-frameCh:
				if !open {
					return
				}
				f := frame
				if err := writeJSON(ScreenWSMessage{
					Type:  "frame",
					Frame: &f,
				}); err != nil {
					cancelSess()
					return
				}
			}
		}
	}()

	for {
		msgType, data, err := wsConn.Read(sessCtx)
		if err != nil {
			break
		}
		if msgType != websocket.MessageText && msgType != websocket.MessageBinary {
			continue
		}

		var env screenClientMessage
		if err := json.Unmarshal(data, &env); err != nil {
			_ = writeJSON(ScreenWSMessage{
				Type:    "error",
				Code:    httpx.CodeInvalidRequest,
				Message: "malformed screen message",
			})
			continue
		}

		msgKind := strings.ToLower(strings.TrimSpace(env.Type))
		if msgKind == "" && (env.Input != nil || env.Kind != "") {
			msgKind = "input"
		}

		switch msgKind {
		case "ping":
			_ = writeJSON(ScreenWSMessage{Type: "pong"})

		case "input":
			stateMu.Lock()
			capNow := curCap
			held := curHasLease
			fence := curLease.Fence
			boxFence := curBoxFence
			stateMu.Unlock()

			// Enforce view-only vs control separation AND human-session invariant.
			if capNow != ports.ScreenCapabilityControl || !humanAllowed || !held {
				reason := "view_only_input_denied"
				msg := "computer control permission required"
				if canControlPolicy && humanErr != nil {
					reason = "non_human_control_denied"
					msg = ErrHumanSessionRequired.Error()
				}
				h.recordAuthzRefusal(sessCtx, principal, "control", "openComputerScreen.input", http.StatusForbidden, reason)
				h.logOutcome(sessCtx, principal.AccountID, botID, "", "screen_input_forbidden")
				_ = writeJSON(ScreenWSMessage{
					Type:    "error",
					Code:    httpx.CodeForbidden,
					Message: msg,
				})
				continue
			}

			if _, err := h.leases.Validate(sessCtx, comp.ID, leaseBotKey, fence); err != nil {
				stateMu.Lock()
				curHasLease = false
				curCap = ports.ScreenCapabilityView
				stateMu.Unlock()
				_ = writeJSON(ScreenWSMessage{
					Type:    "error",
					Code:    codeLeaseLost,
					Message: "screen control lease lost",
				})
				continue
			}

			inReq := extractInputRequest(env)
			if inReq.Kind == "" {
				_ = writeJSON(ScreenWSMessage{
					Type:    "error",
					Code:    httpx.CodeInvalidRequest,
					Message: "input.kind is required",
				})
				continue
			}
			inReq.BotID = leaseBotKey
			inReq.SessionID = screenSess.SessionID
			inReq.Fence = boxFence

			res, inErr := box.Input(sessCtx, inReq)
			if inErr != nil {
				errCode := httpx.CodeInvalidRequest
				errMsg := "input rejected"
				switch {
				case errors.Is(inErr, ports.ErrBoxLeaseLost):
					errCode = codeLeaseLost
					errMsg = "screen control lease lost"
				case errors.Is(inErr, ports.ErrBoxForbidden):
					errCode = httpx.CodeForbidden
					errMsg = "computer control permission required"
				case errors.Is(inErr, ports.ErrComputerNotRunning), errors.Is(inErr, ports.ErrBotOffline):
					errCode = codeComputerNotRunning
					errMsg = "companion computer offline"
				}
				_ = writeJSON(ScreenWSMessage{
					Type:    "error",
					Code:    errCode,
					Message: errMsg,
				})
				continue
			}

			accepted := true
			outFence := fence
			if res != nil {
				accepted = res.Accepted
				if res.Fence != 0 {
					outFence = res.Fence
				}
			}
			_ = writeJSON(ScreenWSMessage{
				Type:     "input_ack",
				Accepted: accepted,
				Fence:    outFence,
			})

		case "takeover":
			// Takeover requires BOTH Casbin computer:control AND an authenticated
			// interactive human session. Any holder/actor fields sent by the
			// client are ignored; the lease holder is strictly humanHolder.
			allowedNow, enfErr := h.enforceControl(sessCtx, principal)
			if enfErr != nil || !allowedNow || humanErr != nil {
				reason := "takeover_policy_denied"
				msg := "computer control permission required"
				if allowedNow && humanErr != nil {
					reason = "non_human_takeover_denied"
					msg = ErrHumanSessionRequired.Error()
				}
				h.recordAuthzRefusal(sessCtx, principal, "control", "openComputerScreen.takeover", http.StatusForbidden, reason)
				h.logOutcome(sessCtx, principal.AccountID, botID, "", "screen_takeover_forbidden")
				_ = writeJSON(ScreenWSMessage{
					Type:    "error",
					Code:    httpx.CodeForbidden,
					Message: msg,
				})
				continue
			}

			lease, leaseErr := h.leases.Acquire(sessCtx, lifecycle.LeaseRequest{
				ComputerID: comp.ID,
				BotID:      leaseBotKey,
				Holder:     humanHolder,
				Kind:       lifecycle.LeaseKindTakeover,
				TTL:        defaultLeaseTTL,
				Force:      env.Force,
			})
			if leaseErr != nil {
				code := codeLeaseHeld
				if errors.Is(leaseErr, ports.ErrInvalidInput) {
					code = httpx.CodeInvalidRequest
				}
				_ = writeJSON(ScreenWSMessage{
					Type:    "error",
					Code:    code,
					Message: "unable to acquire screen takeover lease",
				})
				continue
			}

			boxLease, blErr := box.Screen().AcquireLease(sessCtx, ports.ScreenLeaseRequest{
				BotID:      leaseBotKey,
				Holder:     humanHolder,
				Kind:       string(lifecycle.LeaseKindTakeover),
				TTLSeconds: int(defaultLeaseTTL / time.Second),
			})
			if blErr != nil {
				_ = h.leases.Release(context.WithoutCancel(sessCtx), comp.ID, leaseBotKey, lease.Fence)
				_ = writeJSON(ScreenWSMessage{
					Type:    "error",
					Code:    codeLeaseHeld,
					Message: "unable to acquire companion screen takeover lease",
				})
				continue
			}
			newBoxFence := lease.Fence
			if boxLease != nil && boxLease.Fence > 0 {
				newBoxFence = boxLease.Fence
			}

			if _, auditErr := h.recordAudit(sessCtx, AuditEvent{
				AccountID: principal.AccountID,
				Actor:     humanHolder,
				BotID:     botID,
				Action:    "computer.screen.takeover.start",
				Kind:      "change",
				Target:    fmt.Sprintf("computer:%s/screen:%s", comp.ID, screenSess.SessionID),
				Outcome:   "allow",
			}); auditErr != nil {
				_ = box.Screen().ReleaseLease(context.WithoutCancel(sessCtx), ports.ScreenReleaseLeaseRequest{BotID: leaseBotKey, Fence: newBoxFence})
				_ = h.leases.Release(context.WithoutCancel(sessCtx), comp.ID, leaseBotKey, lease.Fence)
				_ = writeJSON(ScreenWSMessage{
					Type:    "error",
					Code:    httpx.CodeUnavailable,
					Message: "audit log unavailable",
				})
				continue
			}

			stateMu.Lock()
			curLease = lease
			curBoxFence = newBoxFence
			curHasLease = true
			everHeldControl = true
			curCap = ports.ScreenCapabilityControl
			endAudited = false
			stateMu.Unlock()

			exp := lease.ExpiresAt
			h.logOutcome(sessCtx, principal.AccountID, botID, "", "screen_takeover_acquired")
			_ = writeJSON(ScreenWSMessage{
				Type:       "takeover_ack",
				Capability: string(ports.ScreenCapabilityControl),
				Holder:     lease.Holder,
				Fence:      lease.Fence,
				ExpiresAt:  &exp,
			})

		case "handback":
			stateMu.Lock()
			held := curHasLease
			fence := curLease.Fence
			boxFence := curBoxFence
			curHasLease = false
			curCap = ports.ScreenCapabilityView
			stateMu.Unlock()

			if held {
				_ = box.Screen().ReleaseLease(sessCtx, ports.ScreenReleaseLeaseRequest{BotID: leaseBotKey, Fence: boxFence})
				_ = h.leases.Release(sessCtx, comp.ID, leaseBotKey, fence)
				_, _ = h.recordAudit(sessCtx, AuditEvent{
					AccountID: principal.AccountID,
					Actor:     humanHolder,
					BotID:     botID,
					Action:    "computer.screen.takeover.end",
					Kind:      "change",
					Target:    fmt.Sprintf("computer:%s/screen:%s", comp.ID, screenSess.SessionID),
					Outcome:   "handback",
				})
				auditControlEnd("handback")
				h.logOutcome(sessCtx, principal.AccountID, botID, "", "screen_handback")
			}
			_ = writeJSON(ScreenWSMessage{
				Type:       "handback_ack",
				Capability: string(ports.ScreenCapabilityView),
			})

		default:
			_ = writeJSON(ScreenWSMessage{
				Type:    "error",
				Code:    httpx.CodeInvalidRequest,
				Message: "unsupported screen message type",
			})
		}
	}

	cancelSess()
	wg.Wait()
}

func extractInputRequest(env screenClientMessage) ports.InputRequest {
	if env.Input != nil {
		return *env.Input
	}
	return ports.InputRequest{
		Kind:      env.Kind,
		X:         env.X,
		Y:         env.Y,
		Button:    env.Button,
		DeltaX:    env.DeltaX,
		DeltaY:    env.DeltaY,
		Key:       env.Key,
		Text:      env.Text,
		Modifiers: env.Modifiers,
	}
}

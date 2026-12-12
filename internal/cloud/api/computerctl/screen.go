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
//     receive 404 problem+json without leaking existence) plus strict WebSocket
//     Origin verification when an Origin header is present.
//   - Interactive control and takeover additionally require Casbin
//     (computer, control), an authenticated interactive human session principal
//     (bots, API keys, devices, services, and untrusted callers are refused
//     control/takeover and downgraded to view-only), F2 Policy.Decide allow, and
//     fail-closed hash-chained audit persistence BEFORE any lease preemption.
//   - View-only sessions (e.g. viewer@acme.test) receive live frames from the
//     companion box opened with ports.ScreenCapabilityView; any input or
//     takeover frame is dropped, answered with {"type":"error","code":"forbidden"},
//     and written to the refusal audit log.
//   - Control sessions acquire a fenced single-controller takeover lease on both
//     cloud LeaseManager and companion BoxScreen, continuously renewing both and
//     re-checking live Casbin policy on every input frame and renewal tick.
func (h *Handler) OpenComputerScreen(w http.ResponseWriter, r *http.Request, computerId string, params gen.OpenComputerScreenParams) {
	ctx, span := h.startSpan(r.Context(), "computerctl.open_screen", attribute.String("op", "openComputerScreen"))
	defer span.End()
	r = r.WithContext(ctx)

	principal, ok := h.requirePrincipal(w, r)
	if !ok {
		return
	}

	// Reject cross-origin browser CSRF before opening box sessions or leases.
	if !h.validateWSOrigin(w, r) {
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

	rawBotID := ""
	if params.BotId != nil {
		rawBotID = *params.BotId
	}
	botID, ok := h.validateOptionalBotID(w, r, principal, rawBotID, "read")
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
		h.logOutcome(ctx, principal.AccountID, botID, "", "authz_error")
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

	leaseBotKey := botID
	if leaseBotKey == "" {
		leaseBotKey = comp.ID
	}

	tenantCtx := ports.WithAccount(ctx, principal.AccountID)

	// When opening directly in control mode, enforce F2 Policy.Decide and
	// persist the fail-closed start audit row BEFORE opening a control session
	// or preempting any active bot lease.
	if effectiveCap == ports.ScreenCapabilityControl {
		if !h.requirePolicyOrWriteError(w, r, principal, botID, "computer.screen.takeover", ports.ActionKindChange, fmt.Sprintf("computer:%s/screen", comp.ID), map[string]string{
			"computer_id": comp.ID,
			"mode":        string(mode),
		}) {
			return
		}
		if _, auditErr := h.recordAudit(tenantCtx, AuditEvent{
			AccountID: principal.AccountID,
			Actor:     humanHolder,
			BotID:     botID,
			Action:    "computer.screen.control.start",
			Kind:      "change",
			Target:    fmt.Sprintf("computer:%s/screen", comp.ID),
			Outcome:   "allow",
		}); auditErr != nil {
			h.logOutcome(ctx, principal.AccountID, botID, "", "audit_failed")
			httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, ErrAuditUnavailable)
			return
		}
	}

	// Open the companion box screen session BEFORE upgrading to WebSocket so
	// offline/error responses return proper HTTP 503/4xx problem+json.
	screenSess, err := box.Screen().Open(tenantCtx, ports.ScreenOpenRequest{
		BotID:      leaseBotKey,
		Mode:       mode,
		Capability: effectiveCap,
		MaxFPS:     fps,
	})
	if err != nil {
		if effectiveCap == ports.ScreenCapabilityControl {
			_, _ = h.recordAudit(tenantCtx, AuditEvent{
				AccountID: principal.AccountID,
				Actor:     humanHolder,
				BotID:     botID,
				Action:    "computer.screen.control.end",
				Kind:      "change",
				Target:    fmt.Sprintf("computer:%s/screen", comp.ID),
				Outcome:   "open_failed",
			})
		}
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
			_, _ = h.recordAudit(tenantCtx, AuditEvent{
				AccountID: principal.AccountID,
				Actor:     humanHolder,
				BotID:     botID,
				Action:    "computer.screen.control.end",
				Kind:      "change",
				Target:    fmt.Sprintf("computer:%s/screen:%s", comp.ID, screenSess.SessionID),
				Outcome:   "lease_failed",
			})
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
			_, _ = h.recordAudit(tenantCtx, AuditEvent{
				AccountID: principal.AccountID,
				Actor:     humanHolder,
				BotID:     botID,
				Action:    "computer.screen.control.end",
				Kind:      "change",
				Target:    fmt.Sprintf("computer:%s/screen:%s", comp.ID, screenSess.SessionID),
				Outcome:   "box_lease_failed",
			})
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
	}

	wsConn, err := websocket.Accept(w, r, h.wsAcceptOptions())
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
		wg              sync.WaitGroup
		curSessionID    = screenSess.SessionID
		curSessionCap   = effectiveCap
		curCap          = effectiveCap
		curLease        = activeLease
		curBoxFence     = boxLeaseFence
		curHasLease     = hasLease
		everHeldControl = hasLease
		endAudited      bool
		frameCancel     context.CancelFunc
	)

	writeJSON := func(msg ScreenWSMessage) error {
		payload, mErr := json.Marshal(msg)
		if mErr != nil {
			return mErr
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		writeCtx, cancelWrite := context.WithTimeout(sessCtx, wsWriteTimeout)
		defer cancelWrite()
		return wsConn.Write(writeCtx, websocket.MessageText, payload)
	}

	auditControlEnd := func(sessionID, outcome string) {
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
			Target:    fmt.Sprintf("computer:%s/screen:%s", comp.ID, sessionID),
			Outcome:   outcome,
		})
	}

	releaseActiveControl := func(releaseCtx context.Context, outcome string) {
		stateMu.Lock()
		held := curHasLease
		leaseFence := curLease.Fence
		boxFence := curBoxFence
		sid := curSessionID
		curHasLease = false
		curCap = ports.ScreenCapabilityView
		stateMu.Unlock()

		if !held {
			return
		}
		_ = box.Screen().ReleaseLease(releaseCtx, ports.ScreenReleaseLeaseRequest{BotID: leaseBotKey, Fence: boxFence})
		_ = h.leases.Release(releaseCtx, comp.ID, leaseBotKey, leaseFence)
		auditControlEnd(sid, outcome)
	}

	startFramePump := func(sessionID string) {
		pumpCtx, cancelPump := context.WithCancel(sessCtx)
		stateMu.Lock()
		prevCancel := frameCancel
		frameCancel = cancelPump
		stateMu.Unlock()
		if prevCancel != nil {
			prevCancel()
		}

		frameCh := make(chan ports.ScreenFrame, 16)
		wg.Add(2)
		go func() {
			defer wg.Done()
			_ = box.Screen().Frames(pumpCtx, sessionID, frameCh)
		}()
		go func() {
			defer wg.Done()
			for {
				select {
				case <-pumpCtx.Done():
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
	}

	defer func() {
		cancelSess()
		stateMu.Lock()
		prevCancel := frameCancel
		frameCancel = nil
		sid := curSessionID
		stateMu.Unlock()
		if prevCancel != nil {
			prevCancel()
		}

		cleanupCtx, cleanupCancel := context.WithTimeout(context.WithoutCancel(tenantCtx), auditWriteTimeout)
		defer cleanupCancel()
		releaseActiveControl(cleanupCtx, "closed")
		_ = box.Screen().Revoke(cleanupCtx, ports.ScreenRevokeRequest{SessionID: sid})
		auditControlEnd(sid, "closed")
		wg.Wait()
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

	// Background renewal goroutine: re-evaluates live Casbin computer:control
	// and renews BOTH cloud LeaseManager AND companion BoxScreen leases.
	if humanAllowed {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ticker := time.NewTicker(h.leaseRenewInterval)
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

					// Live Casbin re-check on renewal tick (fail closed on revocation/error).
					allowedNow, enfErr := h.enforceControl(sessCtx, principal)
					if enfErr != nil || !allowedNow {
						reason := "policy_revoked"
						if enfErr != nil {
							reason = "authz_error"
						}
						h.recordAuthzRefusal(sessCtx, principal, "control", "openComputerScreen.renew", http.StatusForbidden, reason)
						releaseCtx, cancelRel := context.WithTimeout(context.WithoutCancel(tenantCtx), auditWriteTimeout)
						releaseActiveControl(releaseCtx, "revoked")
						cancelRel()
						_ = writeJSON(ScreenWSMessage{
							Type:    "error",
							Code:    httpx.CodeForbidden,
							Message: "computer control permission revoked",
						})
						continue
					}

					renewed, rErr := h.leases.Renew(sessCtx, comp.ID, leaseBotKey, fence, defaultLeaseTTL)
					if rErr != nil {
						releaseCtx, cancelRel := context.WithTimeout(context.WithoutCancel(tenantCtx), auditWriteTimeout)
						releaseActiveControl(releaseCtx, "lease_lost")
						cancelRel()
						_ = writeJSON(ScreenWSMessage{
							Type:    "error",
							Code:    codeLeaseLost,
							Message: "screen control lease lost",
						})
						continue
					}

					// Renew/extend the companion box lease before defaultLeaseTTL expires.
					boxLease, blErr := box.Screen().AcquireLease(sessCtx, ports.ScreenLeaseRequest{
						BotID:      leaseBotKey,
						Holder:     humanHolder,
						Kind:       string(lifecycle.LeaseKindTakeover),
						TTLSeconds: int(defaultLeaseTTL / time.Second),
					})
					if blErr != nil {
						releaseCtx, cancelRel := context.WithTimeout(context.WithoutCancel(tenantCtx), auditWriteTimeout)
						releaseActiveControl(releaseCtx, "box_lease_lost")
						cancelRel()
						_ = writeJSON(ScreenWSMessage{
							Type:    "error",
							Code:    codeLeaseLost,
							Message: "companion screen control lease lost",
						})
						continue
					}

					stateMu.Lock()
					if curHasLease && curLease.Fence == fence {
						curLease = renewed
						if boxLease != nil && boxLease.Fence > 0 {
							curBoxFence = boxLease.Fence
						}
					}
					stateMu.Unlock()
				}
			}
		}()
	}

	// Start initial frame stream pump for the opened session.
	startFramePump(screenSess.SessionID)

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
			sessCapNow := curSessionCap
			held := curHasLease
			fence := curLease.Fence
			boxFence := curBoxFence
			sid := curSessionID
			stateMu.Unlock()

			// Enforce view-only vs control separation AND human-session invariant.
			if capNow != ports.ScreenCapabilityControl || sessCapNow != ports.ScreenCapabilityControl || !humanAllowed || !held {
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

			// Live Casbin computer:control check on every active input frame.
			allowedNow, enfErr := h.enforceControl(sessCtx, principal)
			if enfErr != nil || !allowedNow {
				reason := "policy_revoked"
				if enfErr != nil {
					reason = "authz_error"
				}
				h.recordAuthzRefusal(sessCtx, principal, "control", "openComputerScreen.input", http.StatusForbidden, reason)
				releaseCtx, cancelRel := context.WithTimeout(context.WithoutCancel(tenantCtx), auditWriteTimeout)
				releaseActiveControl(releaseCtx, "revoked")
				cancelRel()
				h.logOutcome(sessCtx, principal.AccountID, botID, "", "screen_input_revoked")
				_ = writeJSON(ScreenWSMessage{
					Type:    "error",
					Code:    httpx.CodeForbidden,
					Message: "computer control permission revoked",
				})
				continue
			}

			if _, err := h.leases.Validate(sessCtx, comp.ID, leaseBotKey, fence); err != nil {
				releaseCtx, cancelRel := context.WithTimeout(context.WithoutCancel(tenantCtx), auditWriteTimeout)
				releaseActiveControl(releaseCtx, "lease_lost")
				cancelRel()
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
			inReq.SessionID = sid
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
			// Takeover requires Casbin computer:control, an authenticated
			// interactive human session, F2 Policy.Decide allow, and fail-closed
			// start audit BEFORE preempting any lease. Any holder/actor fields
			// sent by the client are ignored; holder is strictly humanHolder.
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

			if polErr := h.evaluatePolicy(sessCtx, principal, botID, "computer.screen.takeover", ports.ActionKindChange, fmt.Sprintf("computer:%s/screen", comp.ID), map[string]string{
				"computer_id": comp.ID,
			}); polErr != nil {
				code := httpx.CodeUnavailable
				msg := "policy engine unavailable"
				if errors.Is(polErr, ErrPolicyDenied) {
					code = httpx.CodeForbidden
					msg = ErrPolicyDenied.Error()
					h.recordAuthzRefusal(sessCtx, principal, "control", "openComputerScreen.takeover", http.StatusForbidden, "f2_policy_deny")
				}
				h.logOutcome(sessCtx, principal.AccountID, botID, "", "screen_takeover_policy_denied")
				_ = writeJSON(ScreenWSMessage{
					Type:    "error",
					Code:    code,
					Message: msg,
				})
				continue
			}

			// Repeat takeover by the current control holder is idempotent:
			// renew leases cleanly without releasing the held lease.
			stateMu.Lock()
			alreadyHeld := curHasLease && curLease.Holder == humanHolder && curSessionCap == ports.ScreenCapabilityControl
			existingLease := curLease
			existingSid := curSessionID
			existingSessCap := curSessionCap
			stateMu.Unlock()

			if alreadyHeld {
				renewed, rErr := h.leases.Renew(sessCtx, comp.ID, leaseBotKey, existingLease.Fence, defaultLeaseTTL)
				if rErr == nil {
					boxLease, blErr := box.Screen().AcquireLease(sessCtx, ports.ScreenLeaseRequest{
						BotID:      leaseBotKey,
						Holder:     humanHolder,
						Kind:       string(lifecycle.LeaseKindTakeover),
						TTLSeconds: int(defaultLeaseTTL / time.Second),
					})
					if blErr == nil {
						stateMu.Lock()
						if curHasLease && curLease.Fence == existingLease.Fence {
							curLease = renewed
							if boxLease != nil && boxLease.Fence > 0 {
								curBoxFence = boxLease.Fence
							}
						}
						stateMu.Unlock()
						exp := renewed.ExpiresAt
						_ = writeJSON(ScreenWSMessage{
							Type:       "takeover_ack",
							SessionID:  existingSid,
							Capability: string(ports.ScreenCapabilityControl),
							Holder:     renewed.Holder,
							Fence:      renewed.Fence,
							ExpiresAt:  &exp,
						})
						continue
					}
				}
				// Existing lease expired or was preempted externally; fall through to fresh takeover.
			}

			// Fail-closed: persist start audit row BEFORE preempting any active bot lease.
			if _, auditErr := h.recordAudit(sessCtx, AuditEvent{
				AccountID: principal.AccountID,
				Actor:     humanHolder,
				BotID:     botID,
				Action:    "computer.screen.takeover.start",
				Kind:      "change",
				Target:    fmt.Sprintf("computer:%s/screen:%s", comp.ID, existingSid),
				Outcome:   "allow",
			}); auditErr != nil {
				_ = writeJSON(ScreenWSMessage{
					Type:    "error",
					Code:    httpx.CodeUnavailable,
					Message: ErrAuditUnavailable.Error(),
				})
				continue
			}

			// Upgrade view-only box screen session to a control-capable session so
			// box.Input receives a control-authorized SessionID.
			var (
				newSess      *ports.ScreenSession
				openedNewBox bool
			)
			targetSessionID := existingSid
			if existingSessCap != ports.ScreenCapabilityControl {
				var openErr error
				newSess, openErr = box.Screen().Open(sessCtx, ports.ScreenOpenRequest{
					BotID:      leaseBotKey,
					Mode:       mode,
					Capability: ports.ScreenCapabilityControl,
					MaxFPS:     fps,
				})
				if openErr != nil {
					_ = writeJSON(ScreenWSMessage{
						Type:    "error",
						Code:    codeComputerNotRunning,
						Message: "unable to open companion control screen session",
					})
					continue
				}
				targetSessionID = newSess.SessionID
				openedNewBox = true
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
				if openedNewBox {
					_ = box.Screen().Revoke(context.WithoutCancel(sessCtx), ports.ScreenRevokeRequest{SessionID: newSess.SessionID})
				}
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
				if openedNewBox {
					_ = box.Screen().Revoke(context.WithoutCancel(sessCtx), ports.ScreenRevokeRequest{SessionID: newSess.SessionID})
				}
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

			stateMu.Lock()
			oldSessionID := curSessionID
			if openedNewBox {
				curSessionID = newSess.SessionID
				curSessionCap = ports.ScreenCapabilityControl
			}
			curLease = lease
			curBoxFence = newBoxFence
			curHasLease = true
			everHeldControl = true
			curCap = ports.ScreenCapabilityControl
			endAudited = false
			stateMu.Unlock()

			if openedNewBox {
				startFramePump(newSess.SessionID)
				if oldSessionID != "" && oldSessionID != newSess.SessionID {
					_ = box.Screen().Revoke(context.WithoutCancel(sessCtx), ports.ScreenRevokeRequest{SessionID: oldSessionID})
				}
			}

			exp := lease.ExpiresAt
			h.logOutcome(sessCtx, principal.AccountID, botID, "", "screen_takeover_acquired")
			_ = writeJSON(ScreenWSMessage{
				Type:       "takeover_ack",
				SessionID:  targetSessionID,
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
			sid := curSessionID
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
					Target:    fmt.Sprintf("computer:%s/screen:%s", comp.ID, sid),
					Outcome:   "handback",
				})
				auditControlEnd(sid, "handback")
				h.logOutcome(sessCtx, principal.AccountID, botID, "", "screen_handback")
			}
			_ = writeJSON(ScreenWSMessage{
				Type:       "handback_ack",
				SessionID:  sid,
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

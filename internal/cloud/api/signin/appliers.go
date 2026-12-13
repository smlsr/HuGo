package signin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/computers"
	"github.com/hugo-ai/hugo/pkg/ports"
	portprodcap "github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

// BotActions receives sign-in lifecycle transitions on a local hugod bot host
// so parked runs resume (or cancel) when the human completes or cancels sign-in.
type BotActions interface {
	OnTakeOver(ctx context.Context, req computers.SignInRequest, holder string, input gen.SignInTakeOverInput) error
	OnFinish(ctx context.Context, req computers.SignInRequest, actor, note string) error
	OnCancel(ctx context.Context, req computers.SignInRequest, actor, reason string) error
}

// BotActionsFunc adapts optional callbacks to BotActions.
type BotActionsFunc struct {
	TakeOver func(ctx context.Context, req computers.SignInRequest, holder string, input gen.SignInTakeOverInput) error
	Finish   func(ctx context.Context, req computers.SignInRequest, actor, note string) error
	Cancel   func(ctx context.Context, req computers.SignInRequest, actor, reason string) error
}

func (f BotActionsFunc) OnTakeOver(ctx context.Context, req computers.SignInRequest, holder string, input gen.SignInTakeOverInput) error {
	if f.TakeOver == nil {
		return nil
	}
	return f.TakeOver(ctx, req, holder, input)
}

func (f BotActionsFunc) OnFinish(ctx context.Context, req computers.SignInRequest, actor, note string) error {
	if f.Finish == nil {
		return nil
	}
	return f.Finish(ctx, req, actor, note)
}

func (f BotActionsFunc) OnCancel(ctx context.Context, req computers.SignInRequest, actor, reason string) error {
	if f.Cancel == nil {
		return nil
	}
	return f.Cancel(ctx, req, actor, reason)
}

// BotDeps supplies local hugod dependencies for command appliers and local HTTP
// handlers serving the same seven OpenAPI operations on hugod.
type BotDeps struct {
	SignInRequests     ports.SignInRequestRepo[computers.SignInRequest]
	Computers          ports.ComputerRepo[computers.Computer]
	LiveViews          LiveViewStore
	MFAPolicies        MFASitePolicyStore
	MFABroker          portprodcap.MFABroker
	Bus                ports.Bus
	Clock              ports.Clock
	Logger             *slog.Logger
	Enforcer           *enforcer.Enforcer
	Auditor            enforcer.AuditRecorder
	CrossTenantChecker CrossTenantChecker
	Actions            BotActions
}

// signInCommandPayload is the non-secret wire payload persisted inside cloud-to-bot
// commands (`signin.take_over`, `signin.finish`, `signin.cancel`). It NEVER carries
// live_view_url, MFA codes, cookies, passwords, or TOTP secrets.
type signInCommandPayload struct {
	RequestID   string `json:"request_id"`
	BotID       string `json:"bot_id,omitempty"`
	ComputerID  string `json:"computer_id,omitempty"`
	Site        string `json:"site,omitempty"`
	Actor       string `json:"actor,omitempty"`
	HandoffMode string `json:"handoff_mode,omitempty"`
	Note        string `json:"note,omitempty"`
}

// RegisterAppliers registers bot-side ports.CommandApplier callbacks on appliers
// for `signin.take_over`, `signin.finish`, and `signin.cancel` so queued cloud
// commands replay idempotently on hugod after reconnect.
func RegisterAppliers(appliers ports.Appliers, deps BotDeps) error {
	if appliers == nil {
		return fmt.Errorf("signin: appliers registry is required: %w", ports.ErrInvalidInput)
	}
	if deps.SignInRequests == nil {
		return fmt.Errorf("signin: SignInRequests repository is required: %w", ports.ErrInvalidInput)
	}

	clk := deps.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	applyTransition := func(targetStatus string) ports.CommandApplier {
		return func(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
			acct, err := ports.RequireAccount(ctx)
			if err != nil {
				return ports.CommandResult{}, err
			}
			if cmd.AccountID != "" && cmd.AccountID != acct {
				return ports.CommandResult{Rejected: true, Reason: "not_found"}, nil
			}

			var payload signInCommandPayload
			if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
				return ports.CommandResult{Rejected: true, Reason: "invalid_payload"}, nil
			}
			reqID := strings.TrimSpace(payload.RequestID)
			if !computers.IsValidULID(reqID) {
				return ports.CommandResult{Rejected: true, Reason: "invalid_request_id"}, nil
			}

			row, err := deps.SignInRequests.Get(ctx, reqID)
			if err != nil {
				if errors.Is(err, ports.ErrNotFound) {
					return ports.CommandResult{Rejected: true, Reason: "not_found"}, nil
				}
				return ports.CommandResult{}, err
			}
			if row.AccountID != "" && row.AccountID != acct {
				return ports.CommandResult{Rejected: true, Reason: "not_found"}, nil
			}

			// Idempotent replay: already at target state succeeds without re-triggering side effects.
			if row.Status == targetStatus {
				logApplier(ctx, logger, acct, row.BotID, cmd.Type, "idempotent_noop")
				ack, _ := json.Marshal(gen.SigninFinishedEvent{
					RequestID:  row.ID,
					Site:       row.Site,
					ComputerID: row.ComputerID,
					Status:     row.Status,
				})
				return ports.CommandResult{Data: ack}, nil
			}
			// Reject contradictory terminal transitions.
			if (row.Status == StatusFinished || row.Status == StatusCancelled) && row.Status != targetStatus {
				logApplier(ctx, logger, acct, row.BotID, cmd.Type, "conflict")
				return ports.CommandResult{Rejected: true, Reason: "already_closed"}, nil
			}

			// Run BotActions BEFORE persisting targetStatus so transient errors can
			// safely retry instead of wedging the row and turning retries into no-ops.
			if deps.Actions != nil {
				switch targetStatus {
				case StatusTakenOver:
					var takeIn gen.SignInTakeOverInput
					if payload.HandoffMode != "" {
						m := gen.SignInTakeOverInputHandoffMode(payload.HandoffMode)
						takeIn.HandoffMode = &m
					}
					if err := deps.Actions.OnTakeOver(ctx, row, payload.Actor, takeIn); err != nil {
						return ports.CommandResult{}, err
					}
				case StatusFinished:
					if err := deps.Actions.OnFinish(ctx, row, payload.Actor, payload.Note); err != nil {
						return ports.CommandResult{}, err
					}
				case StatusCancelled:
					if err := deps.Actions.OnCancel(ctx, row, payload.Actor, payload.Note); err != nil {
						return ports.CommandResult{}, err
					}
				}
			}

			if updater, ok := deps.SignInRequests.(SignInStatusUpdater); ok {
				if err := updater.UpdateStatus(ctx, row.ID, targetStatus); err != nil {
					return ports.CommandResult{}, err
				}
			} else {
				row.Status = targetStatus
				if err := deps.SignInRequests.Put(ctx, row); err != nil {
					return ports.CommandResult{}, err
				}
			}
			row.Status = targetStatus

			ack, _ := json.Marshal(gen.SigninFinishedEvent{
				RequestID:  row.ID,
				Site:       row.Site,
				ComputerID: row.ComputerID,
				Status:     row.Status,
			})
			if (targetStatus == StatusFinished || targetStatus == StatusCancelled) && deps.Bus != nil {
				_ = deps.Bus.Publish(ctx, string(gen.EventTypeSigninFinished), ack)
			}

			_ = clk
			logApplier(ctx, logger, acct, row.BotID, cmd.Type, "applied")
			return ports.CommandResult{Data: ack}, nil
		}
	}

	if err := appliers.Register(CommandTypeSignInTakeOver, applyTransition(StatusTakenOver)); err != nil {
		return err
	}
	if err := appliers.Register(CommandTypeSignInFinish, applyTransition(StatusFinished)); err != nil {
		return err
	}
	if err := appliers.Register(CommandTypeSignInCancel, applyTransition(StatusCancelled)); err != nil {
		return err
	}
	return nil
}

// NewLocalHandler builds a local hugod Handler serving the exact same seven
// OpenAPI signin and MFA operations directly on the bot host (no tunnel forwarder).
func NewLocalHandler(deps BotDeps) *Handler {
	mfaBroker := deps.MFABroker
	if mfaBroker == nil && deps.MFAPolicies != nil {
		mfaBroker = NewEphemeralHITLMFABroker(deps.MFAPolicies, deps.Clock)
	}
	return NewHandler(HandlerConfig{
		LocalMode:          true,
		SignInRequests:     deps.SignInRequests,
		Computers:          deps.Computers,
		LiveViews:          deps.LiveViews,
		MFAPolicies:        deps.MFAPolicies,
		MFABroker:          mfaBroker,
		Bus:                deps.Bus,
		Clock:              deps.Clock,
		Logger:             deps.Logger,
		Enforcer:           deps.Enforcer,
		Auditor:            deps.Auditor,
		CrossTenantChecker: deps.CrossTenantChecker,
		BotActions:         deps.Actions,
	})
}

// TunnelHeaderMiddleware hydrates tenant account and actor context from
// cloud-to-bot tunnel headers (`X-Hugo-Account`, `X-Hugo-Actor`) EXCLUSIVELY on
// authenticated `botapp.TransportTunnel` streams. On loopback or socket
// transports, spoofed `X-Hugo-Account` and `X-Hugo-Actor` headers are stripped
// and ignored. On `TransportTunnel`, missing or empty account/actor headers
// fail closed with HTTP 401.
func TunnelHeaderMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		if botapp.TransportFromContext(ctx) != botapp.TransportTunnel {
			// Never trust forwarded identity headers outside authenticated yamux tunnel streams.
			if r.Header.Get("X-Hugo-Account") != "" || r.Header.Get("X-Hugo-Actor") != "" {
				cloned := r.Clone(ctx)
				cloned.Header = r.Header.Clone()
				cloned.Header.Del("X-Hugo-Account")
				cloned.Header.Del("X-Hugo-Actor")
				next.ServeHTTP(w, cloned)
				return
			}
			next.ServeHTTP(w, r)
			return
		}

		acct := strings.TrimSpace(r.Header.Get("X-Hugo-Account"))
		actor := strings.TrimSpace(r.Header.Get("X-Hugo-Actor"))
		if acct == "" || actor == "" {
			httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, enforcer.ErrUnauthenticated)
			return
		}

		if existingAcct, hasAcct := ports.AccountFromContext(ctx); !hasAcct {
			ctx = ports.WithAccount(ctx, acct)
		} else if strings.TrimSpace(existingAcct) != acct {
			httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, enforcer.ErrUnauthenticated)
			return
		}
		if existingPrincipal, hasPrincipal := enforcer.PrincipalFromContext(ctx); !hasPrincipal {
			ctx = enforcer.WithPrincipal(ctx, enforcer.Principal{
				Subject:   actor,
				UserID:    strings.TrimPrefix(actor, enforcer.UserSubjectPrefix),
				AccountID: acct,
			})
		} else if strings.TrimSpace(existingPrincipal.AccountID) != acct {
			httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, enforcer.ErrUnauthenticated)
			return
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// MountLocal registers the seven OpenAPI signin and MFA routes on a hugod Chi
// router using the generated OpenAPI server wrapper.
func MountLocal(r chi.Router, h *Handler, mws ...gen.MiddlewareFunc) error {
	if r == nil || h == nil {
		return errors.New("signin: router and handler are required")
	}
	gen.MountPlanned(r, WrapServer(gen.Unimplemented{}, h), gen.WithPlannedMiddlewares(mws...))
	return nil
}

func logApplier(ctx context.Context, logger *slog.Logger, accountID, botID, cmdType, outcome string) {
	if logger == nil {
		return
	}
	logger.InfoContext(ctx, LogEvent,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", ""),
		slog.String("op", cmdType),
		slog.String("outcome", outcome),
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.ShortHash()),
	)
}

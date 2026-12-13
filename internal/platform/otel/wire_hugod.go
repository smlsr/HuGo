package otel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/platformadmin"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// CommandReloadOtel is the command type for bot-side OTel collector reloads.
	CommandReloadOtel = "platform.otel.reload"
	// CommandRestartOtel is the command type for bot-side OTel collector restarts.
	CommandRestartOtel = "platform.otel.restart"

	hugodDefaultAuditAccountID = "platform"
)

var (
	hugodMu          sync.RWMutex
	hugodSupervisors = map[*botapp.App]*Service{}
)

// ReloadForCommand executes a command-driven OTel collector reload while
// propagating the incoming command actor, reason, and metadata to the audit sink.
func (s *Service) ReloadForCommand(ctx context.Context, cmd ports.Command) (StatusSnapshot, error) {
	return s.reload(ctx, commandActor(cmd), commandReason(cmd), commandMeta(cmd))
}

// RestartForCommand executes a command-driven OTel collector restart while
// propagating the incoming command actor, reason, and metadata to the audit sink.
func (s *Service) RestartForCommand(ctx context.Context, cmd ports.Command) (StatusSnapshot, error) {
	return s.restart(ctx, commandActor(cmd), commandReason(cmd), commandMeta(cmd))
}

func commandActor(cmd ports.Command) string {
	return fmt.Sprintf("hugod:device:%s:cseq:%d", strings.TrimSpace(cmd.DeviceID), cmd.CSeq)
}

func commandReason(cmd ports.Command) string {
	var p struct {
		Reason string `json:"reason"`
	}
	_ = json.Unmarshal(cmd.Payload, &p)
	return SanitizeText(strings.TrimSpace(p.Reason))
}

func commandMeta(cmd ports.Command) platformadmin.JSONMap {
	return platformadmin.JSONMap{
		"command_type": cmd.Type,
		"command_cseq": cmd.CSeq,
		"device_id":    cmd.DeviceID,
		"account_id":   cmd.AccountID,
	}
}

func commandResult(_ StatusSnapshot, err error) (ports.CommandResult, error) {
	var unhealthy *CollectorUnhealthyError
	var invalid *ValidationFailedError
	switch {
	case err == nil:
		return ports.CommandResult{}, nil
	case errors.Is(err, ErrAuditUnavailable):
		return ports.CommandResult{Rejected: true, Reason: "platform_otel_audit_unavailable"}, nil
	case errors.As(err, &unhealthy), errors.As(err, &invalid), errors.Is(err, ErrCollectorWiring):
		return ports.CommandResult{Rejected: true, Reason: SanitizeText(err.Error())}, nil
	default:
		return ports.CommandResult{}, err
	}
}

// newHugodAuditMirror writes a hash-chained pre-mutation AuditEventRecord into
// hugod's local AuditEvents repository before any collector mutation/signal.
func newHugodAuditMirror(repo ports.AuditEventRepo[botapp.AuditEventRecord], clk ports.Clock) AuditMirrorFunc {
	if repo == nil {
		return nil
	}
	if clk == nil {
		clk = ports.RealClock{}
	}
	var mu sync.Mutex
	return func(ctx context.Context, ev platformadmin.PlatformAdminAudit) error {
		mu.Lock()
		defer mu.Unlock()

		acct := strings.TrimSpace(metaString(ev.Metadata, "account_id"))
		if acct == "" {
			if ctxAcct, ok := ports.AccountFromContext(ctx); ok && strings.TrimSpace(ctxAcct) != "" {
				acct = strings.TrimSpace(ctxAcct)
			} else {
				acct = hugodDefaultAuditAccountID
			}
		}
		acctCtx := ports.WithAccount(ctx, acct)

		tailID, prevHash, err := latestBotAuditState(acctCtx, repo)
		if err != nil {
			return fmt.Errorf("hugod otel audit lookup tail: %w", err)
		}

		at := ev.At.UTC().Truncate(time.Microsecond)
		if at.IsZero() {
			at = clk.Now().UTC().Truncate(time.Microsecond)
		}
		// Always mint a strictly monotonic ULID (> tailID) so lexicographical
		// id ASC scans (SQLiteAuditEventRepo.List / SQLiteRepoAdapter.Verify)
		// preserve the exact append hash chain within a millisecond or under clock skew.
		id, err := approvals.NextMonotonicULID(at, tailID)
		if err != nil {
			return fmt.Errorf("hugod otel audit mint monotonic ulid: %w", err)
		}
		kind := string(ports.ActionKindAccountSetting)
		target := ev.ResourceType + ":" + ev.ResourceID
		if dev := strings.TrimSpace(metaString(ev.Metadata, "device_id")); dev != "" {
			target = target + ":device:" + dev
		}

		chainEv := approvals.AuditEvent{
			ID:        id,
			AccountID: acct,
			At:        at,
			Actor:     ev.Actor,
			Action:    ev.Action,
			Kind:      &kind,
			Target:    &target,
			Outcome:   ev.Outcome,
			HashPrev:  prevHash,
		}
		hash := approvals.ComputeAuditHash(prevHash, chainEv)

		rec := botapp.AuditEventRecord{
			ID:        id,
			AccountID: acct,
			At:        at,
			Actor:     ev.Actor,
			Action:    ev.Action,
			Kind:      kind,
			Target:    target,
			Outcome:   ev.Outcome,
			HashPrev:  prevHash,
			Hash:      hash,
		}
		if err := repo.Put(acctCtx, rec); err != nil {
			return fmt.Errorf("hugod otel audit put: %w", err)
		}
		return nil
	}
}

func latestBotAuditState(ctx context.Context, repo ports.AuditEventRepo[botapp.AuditEventRecord]) (tailID, prevHash string, err error) {
	prevHash = approvals.GenesisHash
	cursor := ""
	for {
		page, listErr := repo.List(ctx, ports.ListOpts{Cursor: cursor, Limit: 200})
		if listErr != nil {
			return "", "", listErr
		}
		if len(page.Items) > 0 {
			last := page.Items[len(page.Items)-1]
			tailID = strings.TrimSpace(last.ID)
			if last.Hash != "" {
				prevHash = last.Hash
			}
		}
		if page.NextCursor == "" || len(page.Items) == 0 {
			return tailID, prevHash, nil
		}
		cursor = page.NextCursor
	}
}

// WireHugod attaches the Platform OTel Collector supervisor to a hugod App
// lifecycle, wiring MirrorAudit to a.Repos.AuditEvents when present (or failing
// closed with platform_otel_audit_unavailable when no audit sink is configured),
// registering bot-side reload/restart command appliers, and cleaning up on close.
func WireHugod(a *botapp.App) error {
	if a == nil {
		return fmt.Errorf("platform otel: hugod app is nil")
	}

	var mirror AuditMirrorFunc
	if a.Repos.AuditEvents != nil {
		mirror = newHugodAuditMirror(a.Repos.AuditEvents, a.Clock)
	}

	svc := NewService(Config{
		MirrorAudit:         mirror,
		ConfigPath:          strings.TrimSpace(os.Getenv("OTEL_RUNTIME_CONFIG_PATH")),
		PIDFile:             strings.TrimSpace(os.Getenv("OTEL_PID_FILE")),
		HealthzURL:          strings.TrimSpace(os.Getenv("OTEL_HEALTHZ_URL")),
		ReloadMode:          strings.TrimSpace(os.Getenv("OTEL_CONFIG_RELOAD_MODE")),
		DefaultProjectID:    strings.TrimSpace(os.Getenv("OTEL_GCP_PROJECT_ID")),
		DefaultExporterMode: defaultExporterModeFromEnv(),
		Clock:               a.Clock,
		Logger:              a.Logger,
	})

	hugodMu.Lock()
	hugodSupervisors[a] = svc
	hugodMu.Unlock()

	a.AddCloseHook(func(_ context.Context) error {
		hugodMu.Lock()
		delete(hugodSupervisors, a)
		hugodMu.Unlock()
		return nil
	})

	if a.Appliers != nil {
		if err := a.Appliers.Register(CommandReloadOtel, func(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
			return commandResult(svc.ReloadForCommand(ctx, cmd))
		}); err != nil {
			return fmt.Errorf("platform otel: register %s: %w", CommandReloadOtel, err)
		}
		if err := a.Appliers.Register(CommandRestartOtel, func(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
			return commandResult(svc.RestartForCommand(ctx, cmd))
		}); err != nil {
			return fmt.Errorf("platform otel: register %s: %w", CommandRestartOtel, err)
		}
	}
	return nil
}

// ForHugodApp returns the Platform OTel supervisor wired onto a, or nil if
// WireHugod has not been called for a.
func ForHugodApp(a *botapp.App) *Service {
	if a == nil {
		return nil
	}
	hugodMu.RLock()
	defer hugodMu.RUnlock()
	return hugodSupervisors[a]
}

func defaultExporterModeFromEnv() string {
	env := strings.ToLower(strings.TrimSpace(os.Getenv("HUGO_ENV")))
	if env == "local" || env == "test" {
		return ExporterModeFile
	}
	return ExporterModeGoogleCloud
}

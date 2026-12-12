package selection

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/agent/park"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/engine/hugoinference"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/engine/xai"
	policyengine "github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/internal/store/modelprofiles"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// CloudURLSecretEnv overrides the hugo-cloud origin URL for F22 calls.
	CloudURLSecretEnv = "HUGO_CLOUD_URL"

	// CloudTokenSecretRef is the ports.Secrets ref read for paired cloud bearer auth.
	CloudTokenSecretRef = "keychain:hugod/cloud_device_token"
)

type wiredBundle struct {
	orch     *Orchestrator
	parkMgr  *park.Manager
	registry *registry.Registry
	tools    *loop.ToolRegistry
}

var (
	wiredMu sync.RWMutex
	wired   = make(map[*app.App]*wiredBundle)
)

// Wire constructs and attaches a hybrid F22 selection Orchestrator onto hugod's
// App composition root (cmd/hugod/wire.go), backed by the synced local SQLite
// account_model_policies store (CAP-MDL-SCHEMA), ENG-CATALOG registry,
// policy-gated & audited park.Manager (internal/agent/park + internal/policy/engine),
// and hugo-cloud HTTP client.
//
// Downstream registrars may customize or replace the local runner after startup
// via FromApp(a).SetLocalRunner / SetLocalRunnerResolver, or register local tools
// onto ToolsFromApp(a).
func Wire(a *app.App) error {
	if a == nil {
		return fmt.Errorf("selection: app is nil")
	}

	mpStore, ok := modelprofiles.LookupBotStore(a)
	if !ok || mpStore == nil {
		// Lightweight bootstrap apps without a SQLite store skip orchestrator wiring.
		return nil
	}

	reg := xai.RegistryFromApp(a)
	if reg == nil {
		reg = registry.New(
			registry.WithSecrets(a.Secrets),
			registry.WithClock(a.Clock),
			registry.WithLogger(a.Logger),
		)
	}

	var (
		localRunner LocalRunExecutor
		parkMgr     *park.Manager
		toolReg     *loop.ToolRegistry
	)
	if evLog := eventlog.FromApp(a); evLog != nil {
		toolReg = loop.NewToolRegistry()
		pol := policyengine.New(
			policyengine.WithLogger(a.Logger),
			policyengine.WithTelemetry(a.Telemetry),
		)
		var auditRec loop.AuditRecorder
		if a.Repos.AuditEvents != nil {
			auditRec = &appAuditRecorder{repo: a.Repos.AuditEvents, clock: a.Clock}
		} else {
			auditRec = loop.NewMemoryAuditRecorder()
		}

		if a.Store != nil && a.Store.DB() != nil {
			cpStore, err := park.NewSQLiteStore(context.Background(), a.Store.DB(), a.Clock)
			if err != nil {
				return fmt.Errorf("selection: init checkpoint store: %w", err)
			}
			mgr, err := park.NewManager(park.ManagerConfig{
				Store:     cpStore,
				Events:    evLog,
				Tools:     toolReg,
				Policy:    pol,
				Audit:     auditRec,
				Registry:  reg,
				Clock:     a.Clock,
				Telemetry: a.Telemetry,
			})
			if err != nil {
				return fmt.Errorf("selection: init park manager: %w", err)
			}
			parkMgr = mgr
			localRunner = NewParkManagerExecutor(mgr)
		} else {
			runner, err := loop.NewRunner(loop.RunnerConfig{
				Events:    evLog,
				Tools:     toolReg,
				Policy:    pol,
				Audit:     auditRec,
				Registry:  reg,
				Clock:     a.Clock,
				Telemetry: a.Telemetry,
			})
			if err != nil {
				return fmt.Errorf("selection: build local run loop: %w", err)
			}
			localRunner = runner
		}
	}

	cloudURL := strings.TrimSpace(os.Getenv(CloudURLSecretEnv))
	if cloudURL == "" {
		cloudURL = hugoinference.DefaultBaseURL
	}
	cloudClient, err := NewCloudClient(CloudClientConfig{
		BaseURL: cloudURL,
		TokenProvider: func(ctx context.Context) (string, error) {
			if a.Secrets == nil {
				return "", nil
			}
			tok, getErr := a.Secrets.Get(ctx, CloudTokenSecretRef)
			if errors.Is(getErr, ports.ErrNotFound) {
				return "", nil
			}
			return tok, getErr
		},
	})
	if err != nil {
		return fmt.Errorf("selection: build cloud client: %w", err)
	}

	orch, err := NewOrchestrator(OrchestratorConfig{
		Registry:      reg,
		Policies:      mpStore.Policies(),
		CloudSelector: cloudClient,
		CloudRunner:   cloudClient,
		Evictor:       cloudClient,
		LocalRunner:   localRunner,
		Receipts:      mpStore.Receipts(),
		Clock:         a.Clock,
		Logger:        a.Logger,
	})
	if err != nil {
		return fmt.Errorf("selection: build orchestrator: %w", err)
	}

	wiredMu.Lock()
	wired[a] = &wiredBundle{
		orch:     orch,
		parkMgr:  parkMgr,
		registry: reg,
		tools:    toolReg,
	}
	wiredMu.Unlock()

	a.AddCloseHook(func(context.Context) error {
		wiredMu.Lock()
		delete(wired, a)
		wiredMu.Unlock()
		return nil
	})
	return nil
}

// FromApp returns the selection Orchestrator wired onto a by Wire, or nil if none.
func FromApp(a *app.App) *Orchestrator {
	if a == nil {
		return nil
	}
	wiredMu.RLock()
	defer wiredMu.RUnlock()
	if b := wired[a]; b != nil {
		return b.orch
	}
	return nil
}

// ParkManagerFromApp returns the policy-gated, audited *park.Manager wired for
// local:* selection execution on a, or nil if none.
func ParkManagerFromApp(a *app.App) *park.Manager {
	if a == nil {
		return nil
	}
	wiredMu.RLock()
	defer wiredMu.RUnlock()
	if b := wired[a]; b != nil {
		return b.parkMgr
	}
	return nil
}

// RegistryFromApp returns the ENG-CATALOG *registry.Registry bound to the
// selection Orchestrator on a, or nil if none.
func RegistryFromApp(a *app.App) *registry.Registry {
	if a == nil {
		return nil
	}
	wiredMu.RLock()
	defer wiredMu.RUnlock()
	if b := wired[a]; b != nil {
		return b.registry
	}
	return nil
}

// ToolsFromApp returns the *loop.ToolRegistry bound to the wired local runner on a, or nil.
func ToolsFromApp(a *app.App) *loop.ToolRegistry {
	if a == nil {
		return nil
	}
	wiredMu.RLock()
	defer wiredMu.RUnlock()
	if b := wired[a]; b != nil {
		return b.tools
	}
	return nil
}

// appAuditRecorder persists pre-dispatch tool audit entries into hugod's SQLite
// audit_events repository so policy-gated local:* turns never skip audit.
type appAuditRecorder struct {
	repo  ports.AuditEventRepo[app.AuditEventRecord]
	clock ports.Clock
	seq   atomic.Uint64
}

func (r *appAuditRecorder) Record(ctx context.Context, entry loop.AuditEntry) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	id := strings.TrimSpace(entry.ID)
	if id == "" {
		var raw [8]byte
		if _, err := rand.Read(raw[:]); err == nil {
			id = "aud_" + hex.EncodeToString(raw[:])
		} else {
			id = fmt.Sprintf("aud_%d", r.seq.Add(1))
		}
	}
	at := entry.At
	if at.IsZero() {
		if r.clock != nil {
			at = r.clock.Now().UTC()
		} else {
			at = ports.RealClock{}.Now().UTC()
		}
	}
	acct := strings.TrimSpace(entry.AccountID)
	if acct == "" {
		if a, ok := ports.AccountFromContext(ctx); ok {
			acct = a
		}
	}
	rec := app.AuditEventRecord{
		ID:        id,
		AccountID: acct,
		At:        at,
		Actor:     entry.Origin,
		BotID:     entry.BotID,
		RunID:     entry.RunID,
		Action:    entry.ToolName,
		Kind:      string(entry.Kind),
		Target:    entry.CallID,
		RuleID:    entry.Decision.RuleID,
		Outcome:   entry.Outcome,
	}
	if err := r.repo.Put(ports.WithAccount(ctx, acct), rec); err != nil {
		return "", err
	}
	return id, nil
}

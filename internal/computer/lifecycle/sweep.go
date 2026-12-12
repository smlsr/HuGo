package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/internal/store/computers"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultSweepInterval is the cadence of the orphan cleanup sweep job.
	DefaultSweepInterval = time.Hour

	// DefaultOrphanGracePeriod is how long a provider machine must lack a
	// matching computers row before the sweep destroys it.
	DefaultOrphanGracePeriod = 24 * time.Hour

	// LabelManaged marks provider machines created and owned by HUGO.
	LabelManaged = "hugo.managed"
	// LabelAccountID identifies the owning tenant account on a provider machine.
	LabelAccountID = "account_id"
	// LabelComputerID identifies the computers table row ID on a provider machine.
	LabelComputerID = "computer_id"
)

// ComputerLookup reports whether a provider machine has a live matching row in
// the computers store. Returning a non-nil error prevents the sweeper from
// treating the machine as an orphan.
type ComputerLookup interface {
	Exists(ctx context.Context, machine ports.MachineInfo) (bool, error)
}

// RepoComputerLookup checks machine ownership against a tenant-scoped
// ports.ComputerRepo using the machine's account_id and computer_id labels
// with a paginated fallback match on (provider, provider_ref).
type RepoComputerLookup struct {
	repo ports.ComputerRepo[computers.Computer]
}

// NewRepoComputerLookup wraps repo as a ComputerLookup.
func NewRepoComputerLookup(repo ports.ComputerRepo[computers.Computer]) *RepoComputerLookup {
	return &RepoComputerLookup{repo: repo}
}

// Exists checks whether machine matches a non-gone computers row.
func (l *RepoComputerLookup) Exists(ctx context.Context, machine ports.MachineInfo) (bool, error) {
	if l.repo == nil {
		return false, fmt.Errorf("lifecycle: computer repo is nil: %w", ports.ErrInvalidInput)
	}
	accountID := machine.Labels[LabelAccountID]
	if accountID == "" {
		// A HUGO-managed machine with no account_id attribution has no valid tenant row.
		return false, nil
	}
	acctCtx := ports.WithAccount(ctx, accountID)

	if compID := machine.Labels[LabelComputerID]; compID != "" {
		comp, err := l.repo.Get(acctCtx, compID)
		if err == nil {
			if matchesMachine(&comp, machine.Ref) {
				return true, nil
			}
		} else if !errors.Is(err, ports.ErrNotFound) {
			return false, err
		}
	}

	cursor := ""
	for {
		page, err := l.repo.List(acctCtx, ports.ListOpts{
			Limit:  ports.MaxPageLimit,
			Cursor: cursor,
		})
		if err != nil {
			return false, err
		}
		for i := range page.Items {
			if matchesMachine(&page.Items[i], machine.Ref) {
				return true, nil
			}
		}
		if page.NextCursor == "" || page.NextCursor == cursor {
			return false, nil
		}
		cursor = page.NextCursor
	}
}

func matchesMachine(comp *computers.Computer, ref ports.Ref) bool {
	if comp == nil || ports.State(comp.State) == ports.StateGone {
		return false
	}
	if comp.Provider != ref.Provider {
		return false
	}
	return comp.ProviderRef != nil && *comp.ProviderRef == ref.ProviderRef
}

// SweepConfig configures an orphan cleanup Sweeper.
type SweepConfig struct {
	// Providers lists the computer providers to inspect. Providers that do not
	// implement ports.ProviderLister are skipped safely.
	Providers []ports.Provider

	// Lookup determines whether a provider machine has a matching computers row.
	// If nil and Repo is set, NewRepoComputerLookup(Repo) is used.
	Lookup ComputerLookup

	// Repo is a convenience alternative to Lookup using RepoComputerLookup.
	Repo ports.ComputerRepo[computers.Computer]

	// Labels filters provider machines returned by ProviderLister.List.
	// Defaults to {"hugo.managed": "true"} when nil.
	Labels map[string]string

	// Interval is the Run loop cadence. Defaults to DefaultSweepInterval (1h).
	Interval time.Duration

	// OrphanGracePeriod is how long a machine must lack a computers row before
	// being destroyed. Defaults to DefaultOrphanGracePeriod (24h).
	OrphanGracePeriod time.Duration

	// Clock controls orphan timestamps and the hourly Run loop. Defaults to ports.RealClock.
	Clock ports.Clock

	// Logger receives structured box.prov_lifecycle logs. Defaults to slog.Default().
	Logger *slog.Logger

	// OnSweep is an optional callback invoked after each SweepOnce executed by Run.
	OnSweep func(SweepReport)
}

// SweepReport summarizes one execution of SweepOnce.
type SweepReport struct {
	Checked          int
	Live             int
	OrphansTracked   int
	OrphansPending   int
	Destroyed        int
	DestroyedRefs    []ports.Ref
	ProvidersSkipped int
	Errors           []error
}

type machineKey struct {
	provider    string
	providerRef string
}

// Sweeper runs an hourly cleanup job that lists HUGO-managed provider machines
// by label and destroys any machine without a matching computers row for 24 h.
type Sweeper struct {
	providers   []ports.Provider
	lookup      ComputerLookup
	labels      map[string]string
	interval    time.Duration
	orphanGrace time.Duration
	clock       ports.Clock
	logger      *slog.Logger
	onSweep     func(SweepReport)

	runMu     sync.Mutex
	mu        sync.Mutex
	firstSeen map[machineKey]time.Time
}

// NewSweeper constructs a Sweeper from cfg.
func NewSweeper(cfg SweepConfig) (*Sweeper, error) {
	lookup := cfg.Lookup
	if lookup == nil && cfg.Repo != nil {
		lookup = NewRepoComputerLookup(cfg.Repo)
	}
	if lookup == nil {
		return nil, fmt.Errorf("lifecycle: sweep lookup or repo is required: %w", ports.ErrInvalidInput)
	}

	providers := make([]ports.Provider, 0, len(cfg.Providers))
	seenProviders := make(map[string]struct{}, len(cfg.Providers))
	for _, p := range cfg.Providers {
		if p == nil || p.ID() == "" {
			return nil, fmt.Errorf("lifecycle: provider must be non-nil with non-empty ID: %w", ports.ErrInvalidInput)
		}
		if _, dup := seenProviders[p.ID()]; dup {
			return nil, fmt.Errorf("lifecycle: duplicate provider ID %q: %w", p.ID(), ports.ErrInvalidInput)
		}
		seenProviders[p.ID()] = struct{}{}
		providers = append(providers, p)
	}

	var labels map[string]string
	if cfg.Labels == nil {
		labels = map[string]string{LabelManaged: "true"}
	} else {
		labels = maps.Clone(cfg.Labels)
	}

	interval := cfg.Interval
	if interval <= 0 {
		interval = DefaultSweepInterval
	}
	grace := cfg.OrphanGracePeriod
	if grace <= 0 {
		grace = DefaultOrphanGracePeriod
	}
	clock := cfg.Clock
	if clock == nil {
		clock = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}

	return &Sweeper{
		providers:   providers,
		lookup:      lookup,
		labels:      labels,
		interval:    interval,
		orphanGrace: grace,
		clock:       clock,
		logger:      logger,
		onSweep:     cfg.OnSweep,
		firstSeen:   make(map[machineKey]time.Time),
	}, nil
}

// SweepOnce inspects all registered providers that implement ports.ProviderLister
// and destroys any machine that has lacked a computers row for OrphanGracePeriod.
func (s *Sweeper) SweepOnce(ctx context.Context) SweepReport {
	s.runMu.Lock()
	defer s.runMu.Unlock()

	var report SweepReport
	now := s.clock.Now().UTC()

	for _, provider := range s.providers {
		if err := ctx.Err(); err != nil {
			report.Errors = append(report.Errors, err)
			return report
		}

		lister, ok := provider.(ports.ProviderLister)
		if !ok {
			report.ProvidersSkipped++
			continue
		}

		machines, err := lister.List(ctx, maps.Clone(s.labels))
		if err != nil {
			report.Errors = append(report.Errors, fmt.Errorf("list provider %s: %w", provider.ID(), err))
			continue
		}

		seen := make(map[machineKey]struct{}, len(machines))
		for _, m := range machines {
			if m.State == ports.StateGone {
				continue
			}
			key := machineKey{provider: m.Ref.Provider, providerRef: m.Ref.ProviderRef}
			seen[key] = struct{}{}
			report.Checked++

			exists, err := s.lookup.Exists(ctx, m)
			if err != nil {
				// Never destroy when DB lookup fails transiently.
				report.Errors = append(report.Errors, fmt.Errorf("lookup %s/%s: %w", m.Ref.Provider, m.Ref.ProviderRef, err))
				continue
			}

			if exists {
				s.mu.Lock()
				delete(s.firstSeen, key)
				s.mu.Unlock()
				report.Live++
				continue
			}

			s.mu.Lock()
			first, tracked := s.firstSeen[key]
			if !tracked {
				s.firstSeen[key] = now
				s.mu.Unlock()
				report.OrphansTracked++
				continue
			}
			elapsed := now.Sub(first)
			s.mu.Unlock()

			if elapsed < s.orphanGrace {
				report.OrphansPending++
				continue
			}

			if err := provider.Destroy(ctx, m.Ref); err != nil && !errors.Is(err, ports.ErrComputerNotFound) {
				report.Errors = append(report.Errors, fmt.Errorf("destroy orphan %s/%s: %w", m.Ref.Provider, m.Ref.ProviderRef, err))
				continue
			}

			s.mu.Lock()
			delete(s.firstSeen, key)
			s.mu.Unlock()
			report.Destroyed++
			report.DestroyedRefs = append(report.DestroyedRefs, m.Ref)

			s.logger.InfoContext(ctx, lifecycleLogEvent,
				slog.String("account_id", m.Labels[LabelAccountID]),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "orphan_destroyed"),
				slog.String("provider", m.Ref.Provider),
			)
		}

		// Garbage-collect tracked entries for machines no longer present on this provider.
		s.mu.Lock()
		for k := range s.firstSeen {
			if k.provider == provider.ID() {
				if _, stillPresent := seen[k]; !stillPresent {
					delete(s.firstSeen, k)
				}
			}
		}
		s.mu.Unlock()
	}

	s.logger.InfoContext(ctx, lifecycleLogEvent,
		slog.String("account_id", ""),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", "sweep_complete"),
		slog.Int("checked", report.Checked),
		slog.Int("destroyed", report.Destroyed),
	)
	return report
}

// Run executes an immediate sweep and then runs SweepOnce every Interval until
// ctx is canceled.
func (s *Sweeper) Run(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	for {
		report := s.SweepOnce(ctx)
		timerCh := s.clock.After(s.interval)
		if s.onSweep != nil {
			s.onSweep(report)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timerCh:
			if ctx.Err() != nil {
				return ctx.Err()
			}
		}
	}
}

package manager

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"sync"
	"time"

	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	storeprodcap "github.com/hugo-ai/hugo/internal/store/prodcap"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

// DaemonConfig configures the hugod local cache quota sweep daemon.
type DaemonConfig struct {
	Manager  *Manager
	Interval time.Duration
	Logger   *slog.Logger
}

// Daemon periodically inspects tracked devices in the local store and runs
// LRU eviction whenever local_cache exceeds cache_cap_bytes.
type Daemon struct {
	manager  *Manager
	interval time.Duration
	logger   *slog.Logger

	mu      sync.Mutex
	cancel  context.CancelFunc
	done    chan struct{}
	started bool
}

// NewDaemon creates a local cache quota daemon around cfg.Manager.
func NewDaemon(cfg DaemonConfig) (*Daemon, error) {
	if cfg.Manager == nil {
		return nil, fmt.Errorf("cache daemon: manager is required")
	}
	interval := cfg.Interval
	if interval <= 0 {
		interval = DefaultEvictionInterval
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Daemon{
		manager:  cfg.Manager,
		interval: interval,
		logger:   logger,
	}, nil
}

// Start launches the background eviction loop. Calling Start more than once is a no-op.
func (d *Daemon) Start(parent context.Context) {
	d.mu.Lock()
	if d.started {
		d.mu.Unlock()
		return
	}
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	d.cancel = cancel
	d.done = done
	d.started = true
	d.mu.Unlock()

	go func() {
		defer close(done)
		ticker := time.NewTicker(d.interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if _, err := d.RunOnce(ctx); err != nil && ctx.Err() == nil {
					d.logger.WarnContext(ctx, "quota daemon sweep error",
						"event", LogEvent,
						"error", err.Error(),
					)
				}
			}
		}
	}()
}

// RunOnce performs one quota sweep across every (account_id, device_id) pair
// present in storage_policies or storage_object_tiers.
func (d *Daemon) RunOnce(ctx context.Context) ([]prodcap.EvictionResult, error) {
	type target struct {
		AccountID string
		DeviceID  string
	}
	seen := make(map[target]struct{})

	var policies []storeprodcap.StoragePolicy
	if err := d.manager.store.DB().WithContext(ctx).
		Select("account_id", "device_id").
		Find(&policies).Error; err != nil {
		return nil, err
	}
	for _, p := range policies {
		if p.AccountID != "" && len(p.DeviceID) == 26 {
			seen[target{AccountID: p.AccountID, DeviceID: p.DeviceID}] = struct{}{}
		}
	}

	var tiers []storeprodcap.StorageObjectTier
	if err := d.manager.store.DB().WithContext(ctx).
		Select("DISTINCT account_id, device_id").
		Where("tier = ?", string(prodcap.StorageTierLocalCache)).
		Find(&tiers).Error; err != nil {
		return nil, err
	}
	for _, t := range tiers {
		if t.AccountID != "" && len(t.DeviceID) == 26 {
			seen[target{AccountID: t.AccountID, DeviceID: t.DeviceID}] = struct{}{}
		}
	}

	results := make([]prodcap.EvictionResult, 0, len(seen))
	for tgt := range seen {
		if ctx.Err() != nil {
			return results, ctx.Err()
		}
		acctCtx := ports.WithAccount(ctx, tgt.AccountID)
		res, err := d.manager.RunEviction(acctCtx, tgt.DeviceID)
		if err != nil {
			return results, err
		}
		results = append(results, res)
	}
	return results, nil
}

// Close stops the background eviction loop and waits for it to exit.
func (d *Daemon) Close(ctx context.Context) error {
	d.mu.Lock()
	if !d.started {
		d.mu.Unlock()
		return nil
	}
	cancel := d.cancel
	done := d.done
	d.started = false
	d.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

var wiredManagers sync.Map // *botapp.App -> *Manager

// FromApp returns the CacheManager wired into a hugod App, or nil if none.
func FromApp(a *botapp.App) *Manager {
	if a == nil {
		return nil
	}
	v, ok := wiredManagers.Load(a)
	if !ok {
		return nil
	}
	m, _ := v.(*Manager)
	return m
}

// WireApp attaches the local cache Manager and periodic quota Daemon to a
// hugod App. Intended to be registered from cmd/hugod/wire.go.
func WireApp(a *botapp.App) error {
	if a == nil || a.Store == nil || a.Store.DB() == nil {
		return nil
	}
	st, err := storeprodcap.New(a.Store.DB(), storeprodcap.DialectSQLite,
		storeprodcap.WithLogger(a.Logger),
		storeprodcap.WithClock(a.Clock),
	)
	if err != nil {
		return fmt.Errorf("cache manager wire hugod: open prodcap store: %w", err)
	}

	var cacheDir, authProfilesDir string
	if a.Config.DataDir != "" {
		cacheDir = filepath.Join(a.Config.DataDir, "cache")
		authProfilesDir = filepath.Join(a.Config.DataDir, ProtectedAuthProfilesDir)
	}

	var clockFn func() time.Time
	if a.Clock != nil {
		clockFn = a.Clock.Now
	}
	mgr, err := New(Config{
		Store:           st,
		CacheDir:        cacheDir,
		AuthProfilesDir: authProfilesDir,
		IsHost:          true,
		Clock:           clockFn,
		Logger:          a.Logger,
	})
	if err != nil {
		return fmt.Errorf("cache manager wire hugod: new manager: %w", err)
	}
	if err := mgr.EnsureLayout(); err != nil {
		return fmt.Errorf("cache manager wire hugod: ensure layout: %w", err)
	}

	daemon, err := NewDaemon(DaemonConfig{
		Manager:  mgr,
		Interval: DefaultEvictionInterval,
		Logger:   a.Logger,
	})
	if err != nil {
		return fmt.Errorf("cache manager wire hugod: new daemon: %w", err)
	}
	daemon.Start(context.Background())

	wiredManagers.Store(a, mgr)
	a.AddCloseHook(func(ctx context.Context) error {
		wiredManagers.Delete(a)
		return daemon.Close(ctx)
	})
	return nil
}

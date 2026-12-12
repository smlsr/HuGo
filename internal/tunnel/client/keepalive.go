package client

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/internal/auth/devices"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Pinger abstracts yamux.Session's Ping/Close operations for deterministic
// keepalive unit tests.
type Pinger interface {
	Ping() (time.Duration, error)
	Close() error
}

// KeepAliveConfig configures the per-session keepalive ping loop (20s) and
// bot writer lease renewal hook (15s).
type KeepAliveConfig struct {
	// PingInterval is the cadence of yamux keepalive pings (default 20s).
	PingInterval time.Duration

	// PingTimeout bounds a single Ping round-trip before failing the session (default 10s).
	PingTimeout time.Duration

	// LeaseRenewInterval is the cadence of OnLeaseRenew calls (default 15s).
	LeaseRenewInterval time.Duration

	// Clock drives all timers for deterministic testing (default ports.RealClock{}).
	Clock ports.Clock

	// Pinger is the active yamux session to ping and close on timeout.
	Pinger Pinger

	// Info describes the authenticated tunnel session handed to lease hooks.
	Info SessionInfo

	// Logger records structured tun.tun_client events (zero secrets).
	Logger *slog.Logger

	// OnPing is called after each successful yamux Ping with its measured RTT.
	OnPing func(rtt time.Duration)

	// OnLeaseRenew is invoked upon session start and every LeaseRenewInterval
	// while the session remains healthy.
	OnLeaseRenew func(ctx context.Context, info SessionInfo) error

	// OnLeaseRenewError is called when OnLeaseRenew returns a non-fatal error.
	OnLeaseRenewError func(ctx context.Context, info SessionInfo, err error)
}

// runKeepAlive runs two coordinated per-session loops under ctx:
//  1. yamux Ping every PingInterval (default 20s), failing with
//     ErrKeepaliveTimeout if Ping returns an error or exceeds PingTimeout.
//  2. optional OnLeaseRenew hook immediately upon connect and every
//     LeaseRenewInterval (default 15s) while connected.
//
// All goroutines spawned by runKeepAlive exit cleanly before it returns.
func runKeepAlive(ctx context.Context, cfg KeepAliveConfig) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if cfg.Pinger == nil {
		return nil
	}

	pingInterval := cfg.PingInterval
	if pingInterval <= 0 {
		pingInterval = DefaultKeepAliveInterval
	}
	pingTimeout := cfg.PingTimeout
	if pingTimeout <= 0 {
		pingTimeout = DefaultPingTimeout
	}
	leaseInterval := cfg.LeaseRenewInterval
	if leaseInterval <= 0 {
		leaseInterval = DefaultLeaseRenewInterval
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	loopCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var (
		wg       sync.WaitGroup
		errMu    sync.Mutex
		firstErr error
	)
	recordErr := func(err error) {
		if err == nil {
			return
		}
		errMu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		errMu.Unlock()
		cancel()
	}

	// Loop 1: yamux keepalive ping every PingInterval (20s).
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-loopCtx.Done():
				return
			case <-clk.After(pingInterval):
			}

			rtt, err := pingWithTimeout(loopCtx, cfg.Pinger, clk, pingTimeout)
			if err != nil {
				if loopCtx.Err() != nil {
					return
				}
				logger.LogAttrs(loopCtx, slog.LevelWarn, LogEvent,
					slog.String("account_id", cfg.Info.AccountID),
					slog.String("bot_id", ""),
					slog.String("run_id", ""),
					slog.String("outcome", "keepalive_failed"),
					slog.String("reason", ReasonKeepaliveTimeout),
				)
				recordErr(ErrKeepaliveTimeout)
				return
			}
			if cfg.OnPing != nil {
				cfg.OnPing(rtt)
			}
		}
	}()

	// Loop 2: optional bot writer lease renewal hook (default every 15s).
	if cfg.OnLeaseRenew != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()

			invoke := func() bool {
				err := cfg.OnLeaseRenew(loopCtx, cfg.Info)
				if err == nil {
					return true
				}
				if loopCtx.Err() != nil {
					return false
				}
				if errors.Is(err, ErrDeviceRevoked) || errors.Is(err, devices.ErrDeviceRevoked) {
					var revErr *RevokedError
					if errors.As(err, &revErr) && revErr != nil {
						cp := *revErr
						if cp.DeviceID == "" {
							cp.DeviceID = cfg.Info.DeviceID
						}
						if cp.Code == "" {
							cp.Code = devices.CodeDeviceRevoked
						}
						if cp.Reason == "" {
							cp.Reason = devices.CodeDeviceRevoked
						}
						recordErr(&cp)
					} else {
						recordErr(&RevokedError{
							DeviceID: cfg.Info.DeviceID,
							Code:     devices.CodeDeviceRevoked,
							Reason:   devices.CodeDeviceRevoked,
						})
					}
					return false
				}
				logger.LogAttrs(loopCtx, slog.LevelWarn, LogEvent,
					slog.String("account_id", cfg.Info.AccountID),
					slog.String("bot_id", ""),
					slog.String("run_id", ""),
					slog.String("outcome", "lease_renew_error"),
				)
				if cfg.OnLeaseRenewError != nil {
					cfg.OnLeaseRenewError(loopCtx, cfg.Info, err)
				}
				return true
			}

			// Initial renewal on session establishment so active bot leases stay fresh immediately.
			if !invoke() {
				return
			}

			for {
				select {
				case <-loopCtx.Done():
					return
				case <-clk.After(leaseInterval):
				}
				if !invoke() {
					return
				}
			}
		}()
	}

	wg.Wait()
	return firstErr
}

type pingResult struct {
	rtt time.Duration
	err error
}

// pingWithTimeout executes p.Ping() bounded by timeout and ctx cancellation.
// If timeout or ctx fires first, p.Close() is invoked to unblock p.Ping() so
// the worker goroutine always exits before pingWithTimeout returns.
func pingWithTimeout(ctx context.Context, p Pinger, clk ports.Clock, timeout time.Duration) (time.Duration, error) {
	ch := make(chan pingResult, 1)
	go func() {
		rtt, err := p.Ping()
		ch <- pingResult{rtt: rtt, err: err}
	}()

	select {
	case res := <-ch:
		return res.rtt, res.err
	case <-clk.After(timeout):
		_ = p.Close()
		<-ch
		return 0, ErrKeepaliveTimeout
	case <-ctx.Done():
		_ = p.Close()
		<-ch
		return 0, ctx.Err()
	}
}

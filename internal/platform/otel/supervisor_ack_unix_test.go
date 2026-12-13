//go:build unix

package otel_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	platformotel "github.com/hugo-ai/hugo/internal/platform/otel"
)

func readReqKV(path string) map[string]string {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	out := map[string]string{}
	for _, line := range strings.Split(string(b), "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			out[k] = v
		}
	}
	return out
}

func TestAC1_EntrypointAckGatesPostSignalHealthz(t *testing.T) {
	// Do not t.Parallel(): manipulates process-wide SIGHUP / SIGUSR1 handlers.
	ctx := context.Background()
	store := openTestPlatformStore(t)

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "collector.yaml")
	pidPath := filepath.Join(dir, "otelcol.pid")
	if err := os.WriteFile(pidPath, []byte(fmt.Sprintf("%d\n", os.Getpid())), 0o644); err != nil {
		t.Fatalf("write pid file: %v", err)
	}

	// Healthz server answers 200 OK THROUGHOUT to prove pre-signal 200 cannot
	// bypass entrypoint ack gating.
	healthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"service":"hugo-otel-collector","status":"ok"}`))
	}))
	t.Cleanup(healthSrv.Close)

	sigCh := make(chan os.Signal, 16)
	signal.Notify(sigCh, syscall.SIGHUP, syscall.SIGUSR1)
	t.Cleanup(func() { signal.Stop(sigCh) })

	type ackPlan struct {
		skip    bool
		outcome string
		mode    string
		digest  string // empty => compute actual file digest
	}
	var (
		planMu sync.Mutex
		plans  []ackPlan
	)
	setPlans := func(p ...ackPlan) {
		planMu.Lock()
		plans = append([]ackPlan(nil), p...)
		planMu.Unlock()
	}

	stopFake := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stopFake:
				return
			case <-sigCh:
				planMu.Lock()
				var p ackPlan
				if len(plans) > 0 {
					p = plans[0]
					plans = plans[1:]
				} else {
					p = ackPlan{outcome: "ok", mode: "sighup"}
				}
				planMu.Unlock()
				if p.skip {
					continue
				}
				req := readReqKV(pidPath + ".req")
				dig := p.digest
				if dig == "" {
					if b, err := os.ReadFile(cfgPath); err == nil {
						dig = platformotel.ConfigDigest(string(b))
					}
				}
				ackText := fmt.Sprintf("nonce=%s\naction=%s\noutcome=%s\nmode=%s\nconfig=%s\ndigest=%s\notel_pid=%d\n",
					req["nonce"], req["action"], p.outcome, p.mode, cfgPath, dig, os.Getpid())
				_ = platformotel.WriteConfigAtomic(pidPath+".ack", []byte(ackText), 0o644)
			}
		}
	}()
	t.Cleanup(func() {
		close(stopFake)
		wg.Wait()
	})

	svc := platformotel.NewService(platformotel.Config{
		Store:               store,
		ConfigPath:          cfgPath,
		PIDFile:             pidPath,
		HealthzURL:          healthSrv.URL + "/healthz",
		ReloadMode:          platformotel.ReloadModeSighupThenRestart,
		DefaultProjectID:    platformotel.DefaultProjectID,
		DefaultExporterMode: platformotel.ExporterModeGoogleCloud,
		AckTimeout:          200 * time.Millisecond,
		MutationTimeout:     2 * time.Second,
		HealthProbeTimeout:  200 * time.Millisecond,
		HealthProbeInterval: 10 * time.Millisecond,
		HealthProbeAttempts: 3,
	})

	baseYAML := platformotel.DefaultCloudConfigYAML("hugo-517401")
	if _, err := svc.PutConfig(ctx, "operator@hugo.test", platformotel.ConfigInput{
		ConfigText:   baseYAML,
		ExporterMode: platformotel.ExporterModeGoogleCloud,
		ProjectID:    "hugo-517401",
		Reason:       "ack test baseline",
	}); err != nil {
		t.Fatalf("PutConfig baseline: %v", err)
	}

	// (a) ack ok + matching digest -> success with mode from ack.
	setPlans(ackPlan{outcome: "ok", mode: "sighup"})
	st, err := svc.Reload(ctx, "operator@hugo.test", "ack ok sighup")
	if err != nil {
		t.Fatalf("(a) expected reload ok, got %v", err)
	}
	if st.Health != "ok" || st.LastActionMode != "sighup" || st.RestartCount != 0 {
		t.Fatalf("(a) unexpected status: %+v", st)
	}

	// (b) ack failed -> CollectorUnhealthyError even though healthz is 200 throughout!
	// Forward fails via ack failed (and under sighup_then_restart fallback restart also fails),
	// rollback acks ok to restore baseline.
	badYAML := baseYAML + "# ack failed test\n"
	if _, err := svc.PutConfig(ctx, "operator@hugo.test", platformotel.ConfigInput{
		ConfigText:   badYAML,
		ExporterMode: platformotel.ExporterModeGoogleCloud,
		ProjectID:    "hugo-517401",
		ReloadMode:   platformotel.ReloadModeSighupOnly,
	}); err != nil {
		t.Fatalf("(b) PutConfig: %v", err)
	}
	setPlans(
		ackPlan{outcome: "failed", mode: "sighup"},
		ackPlan{outcome: "ok", mode: "sighup"}, // rollback recovery
	)
	_, err = svc.Reload(ctx, "operator@hugo.test", "ack failed")
	var unhealthy *platformotel.CollectorUnhealthyError
	if !errors.As(err, &unhealthy) {
		t.Fatalf("(b) expected CollectorUnhealthyError when ack=failed despite 200 healthz, got %v", err)
	}
	if !unhealthy.RolledBack {
		t.Fatalf("(b) expected RolledBack=true after rollback recovery ack, got %+v", unhealthy)
	}

	// (c) no ack within AckTimeout (200ms) -> fail closed!
	noAckYAML := baseYAML + "# no ack timeout test\n"
	if _, err := svc.PutConfig(ctx, "operator@hugo.test", platformotel.ConfigInput{
		ConfigText:   noAckYAML,
		ExporterMode: platformotel.ExporterModeGoogleCloud,
		ProjectID:    "hugo-517401",
		ReloadMode:   platformotel.ReloadModeSighupOnly,
	}); err != nil {
		t.Fatalf("(c) PutConfig: %v", err)
	}
	setPlans(
		ackPlan{skip: true},                    // forward times out
		ackPlan{outcome: "ok", mode: "sighup"}, // rollback recovery
	)
	_, err = svc.Reload(ctx, "operator@hugo.test", "missing ack")
	if !errors.As(err, &unhealthy) {
		t.Fatalf("(c) expected CollectorUnhealthyError on missing ack, got %v", err)
	}
	if !strings.Contains(unhealthy.Detail, "did not acknowledge") {
		t.Fatalf("(c) expected ack timeout detail, got %q", unhealthy.Detail)
	}

	// (d) digest mismatch in ack -> fail closed!
	mismatchYAML := baseYAML + "# digest mismatch test\n"
	if _, err := svc.PutConfig(ctx, "operator@hugo.test", platformotel.ConfigInput{
		ConfigText:   mismatchYAML,
		ExporterMode: platformotel.ExporterModeGoogleCloud,
		ProjectID:    "hugo-517401",
		ReloadMode:   platformotel.ReloadModeSighupOnly,
	}); err != nil {
		t.Fatalf("(d) PutConfig: %v", err)
	}
	setPlans(
		ackPlan{outcome: "ok", mode: "sighup", digest: "sha256:0000000000000000000000000000000000000000000000000000000000000000"},
		ackPlan{outcome: "ok", mode: "sighup"}, // rollback recovery
	)
	_, err = svc.Reload(ctx, "operator@hugo.test", "digest mismatch")
	if !errors.As(err, &unhealthy) {
		t.Fatalf("(d) expected CollectorUnhealthyError on digest mismatch, got %v", err)
	}
	if !strings.Contains(unhealthy.Detail, "digest") {
		t.Fatalf("(d) expected digest mismatch detail, got %q", unhealthy.Detail)
	}

	// (e) ack reports mode=supervised_restart -> RestartCount incremented by 1.
	fallbackYAML := baseYAML + "# internal entrypoint restart fallback\n"
	if _, err := svc.PutConfig(ctx, "operator@hugo.test", platformotel.ConfigInput{
		ConfigText:   fallbackYAML,
		ExporterMode: platformotel.ExporterModeGoogleCloud,
		ProjectID:    "hugo-517401",
		ReloadMode:   platformotel.ReloadModeSighupThenRestart,
	}); err != nil {
		t.Fatalf("(e) PutConfig: %v", err)
	}
	setPlans(ackPlan{outcome: "ok", mode: "supervised_restart"})
	st, err = svc.Reload(ctx, "operator@hugo.test", "entrypoint fallback restart")
	if err != nil {
		t.Fatalf("(e) expected reload ok via supervised_restart, got %v", err)
	}
	if st.LastActionMode != "supervised_restart" || st.RestartCount < 1 {
		t.Fatalf("(e) expected supervised_restart with RestartCount>=1, got %+v", st)
	}
}

package otel

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"time"
)

const (
	defaultAckTimeout      = 30 * time.Second
	defaultMutationTimeout = 2 * time.Minute
	collectorActionReload  = "reload"
	collectorActionRestart = "restart"
	actionModeSighup       = "sighup"
	actionModeRestart      = "supervised_restart"
)

type collectorAck struct {
	Nonce   string
	Action  string
	Outcome string
	Mode    string
	Config  string
	Digest  string
}

func newNonce() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func readAck(path string) (collectorAck, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return collectorAck{}, false
	}
	var a collectorAck
	for _, line := range strings.Split(string(b), "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		switch k {
		case "nonce":
			a.Nonce = v
		case "action":
			a.Action = v
		case "outcome":
			a.Outcome = v
		case "mode":
			a.Mode = v
		case "config":
			a.Config = v
		case "digest":
			a.Digest = v
		}
	}
	return a, a.Nonce != ""
}

// requestCollectorAction asks the collector entrypoint to reload or restart
// using the nonce request/ack file protocol next to PIDFile, returning only
// after the entrypoint acknowledges this exact nonce (and matching config
// digest when expectDigest is non-empty).
func (s *Service) requestCollectorAction(ctx context.Context, action, reloadMode, expectDigest string) (collectorAck, error) {
	nonce, err := newNonce()
	if err != nil {
		return collectorAck{}, fmt.Errorf("generate collector request nonce: %w", err)
	}
	req := fmt.Sprintf("nonce=%s\naction=%s\nmode=%s\n", nonce, action, reloadMode)
	if err := WriteConfigAtomic(s.cfg.PIDFile+".req", []byte(req), 0o644); err != nil {
		return collectorAck{}, fmt.Errorf("write collector request: %w", err)
	}
	pid, err := ReadPIDFile(s.cfg.PIDFile)
	if err != nil {
		return collectorAck{}, err
	}
	send := SendSIGHUP
	if action == collectorActionRestart {
		send = SendRestartSignal
	}
	if err := send(pid); err != nil {
		return collectorAck{}, err
	}

	ackPath := s.cfg.PIDFile + ".ack"
	deadline := time.Now().Add(s.cfg.AckTimeout)
	for {
		if ack, ok := readAck(ackPath); ok && ack.Nonce == nonce {
			if ack.Outcome != "ok" {
				return ack, fmt.Errorf("collector entrypoint reported %q for %s (mode=%s)", ack.Outcome, action, ack.Mode)
			}
			if expectDigest != "" && ack.Digest != expectDigest {
				return ack, fmt.Errorf("collector applied config digest %q, want %q", ack.Digest, expectDigest)
			}
			return ack, nil
		}
		if !time.Now().Before(deadline) {
			return collectorAck{}, fmt.Errorf("collector entrypoint did not acknowledge %s within %s", action, s.cfg.AckTimeout)
		}
		timer := time.NewTimer(s.cfg.HealthProbeInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return collectorAck{}, ctx.Err()
		case <-timer.C:
		}
	}
}

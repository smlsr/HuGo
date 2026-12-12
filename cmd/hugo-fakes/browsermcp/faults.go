package browsermcp

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	faultRateLimit   = "429"
	faultTimeout     = "timeout"
	faultCaptcha     = "captcha"
	faultHostOffline = "host_offline"
	retryAfterSec    = 1
)

func requestedFault(r *http.Request) string {
	if v := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("fault"))); v != "" {
		return v
	}
	return strings.ToLower(strings.TrimSpace(r.Header.Get(headerFakeFault)))
}

func isFaultForced(r *http.Request) bool {
	v := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("fault_force")))
	return v == "true" || v == "1"
}

// handleTransportFault intercepts HTTP-level deterministic faults
// (?fault=429|timeout|host_offline) and invalid fault names. ?fault=captcha is
// returned as false here so protocol handlers can attach a signed live_view_url
// bound to the session/context.
func (h *Handler) handleTransportFault(w http.ResponseWriter, r *http.Request, backend string) bool {
	fault := requestedFault(r)
	if fault == "" || fault == faultCaptcha {
		return false
	}

	switch fault {
	case faultRateLimit:
		w.Header().Set("Retry-After", strconv.Itoa(retryAfterSec))
		writeJSON(w, http.StatusTooManyRequests, map[string]any{
			"code":        http.StatusTooManyRequests,
			"error":       "rate_limit_exceeded",
			"retry_after": retryAfterSec,
			"backend":     backend,
			"message":     fmt.Sprintf("rate limit exceeded for %s (injected fault=429)", backend),
		})
		return true

	case faultTimeout:
		h.waitForTimeoutFault(r)
		if r.Context().Err() != nil {
			// Still write 504 if the writer is open; callers with short deadlines
			// will observe context.DeadlineExceeded on the client side.
			writeJSON(w, http.StatusGatewayTimeout, map[string]any{
				"code":    http.StatusGatewayTimeout,
				"error":   "gateway_timeout",
				"backend": backend,
				"message": fmt.Sprintf("request timed out for %s (injected fault=timeout)", backend),
			})
			return true
		}
		writeJSON(w, http.StatusGatewayTimeout, map[string]any{
			"code":    http.StatusGatewayTimeout,
			"error":   "gateway_timeout",
			"backend": backend,
			"message": fmt.Sprintf("upstream browser backend %s timed out (injected fault=timeout)", backend),
		})
		return true

	case faultHostOffline:
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"code":    http.StatusServiceUnavailable,
			"error":   "host_offline",
			"reason":  "host_offline_local_only",
			"backend": backend,
			"message": fmt.Sprintf("paired local host hugod is offline for %s (injected fault=host_offline)", backend),
		})
		return true

	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"code":    http.StatusBadRequest,
			"error":   "invalid_fault",
			"message": fmt.Sprintf("unsupported fault mode %q (expected 429, timeout, captcha, or host_offline)", fault),
		})
		return true
	}
}

func (h *Handler) waitForTimeoutFault(r *http.Request) {
	if rawDelay := strings.TrimSpace(r.URL.Query().Get("delay_ms")); rawDelay != "" {
		if ms, err := strconv.Atoi(rawDelay); err == nil && ms > 0 {
			if ms > maxDelayFaultMillis {
				ms = maxDelayFaultMillis
			}
			timer := time.NewTimer(time.Duration(ms) * time.Millisecond)
			defer timer.Stop()
			select {
			case <-r.Context().Done():
			case <-timer.C:
			}
			return
		}
	}

	// If the caller supplied a context deadline, wait until it fires (bounded by
	// TimeoutFaultMaxWait) so client timeout/failover paths experience a real wait.
	// When no deadline is set (e.g. plain httptest.NewRequest), return immediately
	// with HTTP 504 so unit tests never hang.
	if _, hasDeadline := r.Context().Deadline(); hasDeadline {
		timer := time.NewTimer(h.cfg.TimeoutFaultMaxWait)
		defer timer.Stop()
		select {
		case <-r.Context().Done():
		case <-timer.C:
		}
	}
}

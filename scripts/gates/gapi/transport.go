package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

type observed501 struct {
	Method       string
	URL          string
	HeaderTicket string
	BodyOpID     string
	BodyTicket   string
	BodyDetail   string
}

type readCloserWrap struct {
	io.Reader
	io.Closer
}

type notImplementedTransport struct {
	base http.RoundTripper

	mu   sync.Mutex
	hits []observed501
}

func (t *notImplementedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	resp, err := base.RoundTrip(req)
	if err != nil || resp == nil {
		return resp, err
	}
	if resp.StatusCode != http.StatusNotImplemented {
		return resp, nil
	}

	hit := observed501{
		Method:       strings.ToUpper(req.Method),
		URL:          req.URL.String(),
		HeaderTicket: strings.TrimSpace(resp.Header.Get("X-Ticket")),
	}
	if resp.Body != nil {
		origBody := resp.Body
		peeked, readErr := io.ReadAll(io.LimitReader(origBody, maxPeek501Bytes))
		resp.Body = readCloserWrap{
			Reader: io.MultiReader(bytes.NewReader(peeked), origBody),
			Closer: origBody,
		}
		if readErr == nil && len(bytes.TrimSpace(peeked)) > 0 {
			var payload map[string]any
			if jsonErr := json.Unmarshal(peeked, &payload); jsonErr == nil {
				if v, ok := payload["operation_id"].(string); ok {
					hit.BodyOpID = strings.TrimSpace(v)
				}
				if hit.BodyOpID == "" {
					if v, ok := payload["operationId"].(string); ok {
						hit.BodyOpID = strings.TrimSpace(v)
					}
				}
				if v, ok := payload["x-ticket"].(string); ok {
					hit.BodyTicket = strings.TrimSpace(v)
				}
				if hit.BodyTicket == "" {
					if v, ok := payload["ticket"].(string); ok {
						hit.BodyTicket = strings.TrimSpace(v)
					}
				}
				if v, ok := payload["detail"].(string); ok {
					hit.BodyDetail = strings.TrimSpace(v)
				}
			}
		}
	}

	t.mu.Lock()
	t.hits = append(t.hits, hit)
	t.mu.Unlock()
	return resp, nil
}

func (t *notImplementedTransport) snapshot() []observed501 {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]observed501, len(t.hits))
	copy(out, t.hits)
	return out
}

func shouldSkipTLSVerify(cfg Config) bool {
	if cfg.InsecureSkipVerify != nil {
		return *cfg.InsecureSkipVerify
	}
	env := strings.ToLower(strings.TrimSpace(cfg.Env))
	if env == "local" || env == "ci" || env == "dev" {
		return true
	}
	if u, err := url.Parse(cfg.BaseURL); err == nil {
		host := strings.ToLower(u.Hostname())
		if host == "localhost" || host == "127.0.0.1" || strings.HasSuffix(host, ".localtest.me") {
			return true
		}
	}
	return false
}

func wrapHTTPClient(cfg Config) (*http.Client, *notImplementedTransport) {
	obs := &notImplementedTransport{}
	if cfg.HTTPClient != nil {
		cloned := *cfg.HTTPClient
		base := cloned.Transport
		if base == nil {
			base = http.DefaultTransport
		}
		obs.base = base
		cloned.Transport = obs
		if cloned.Timeout <= 0 {
			cloned.Timeout = cfg.Timeout
		}
		if cloned.CheckRedirect == nil {
			cloned.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			}
		}
		return &cloned, obs
	}

	insecure := shouldSkipTLSVerify(cfg)
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: insecure}, //nolint:gosec // local/ci/dev self-signed ingress CA only
		// Force HTTP/1.1 so RFC 6455 WebSocket 101 upgrades work over TLS.
		TLSNextProto: make(map[string]func(string, *tls.Conn) http.RoundTripper),
		DialContext: func(dialCtx context.Context, network, addr string) (net.Conn, error) {
			conn, err := dialer.DialContext(dialCtx, network, addr)
			if err == nil {
				return conn, nil
			}
			host, port, splitErr := net.SplitHostPort(addr)
			if splitErr == nil && strings.HasSuffix(strings.ToLower(host), ".localtest.me") {
				return dialer.DialContext(dialCtx, network, net.JoinHostPort("127.0.0.1", port))
			}
			return nil, err
		},
	}
	obs.base = tr
	return &http.Client{
		Timeout:   cfg.Timeout,
		Transport: obs,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}, obs
}

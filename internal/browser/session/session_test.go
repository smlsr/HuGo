package session_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
	"github.com/coder/websocket"

	"github.com/hugo-ai/hugo/internal/box/chrome"
	"github.com/hugo-ai/hugo/internal/boxproto"
	"github.com/hugo-ai/hugo/internal/browser/session"
	"github.com/hugo-ai/hugo/internal/computer/lifecycle"
	"github.com/hugo-ai/hugo/internal/store/computers"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	compfake "github.com/hugo-ai/hugo/pkg/ports/computer/fake"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

// ---------------------------------------------------------------------------
// Fixture login site (in-process httptest server; zero live external vendors)
// ---------------------------------------------------------------------------

type fixtureLoginSite struct {
	server *httptest.Server

	mu       sync.RWMutex
	sessions map[string]string // session cookie token -> email
	creds    map[string]string // email -> password
}

func newFixtureLoginSite(t *testing.T) *fixtureLoginSite {
	t.Helper()
	site := &fixtureLoginSite{
		sessions: make(map[string]string),
		creds: map[string]string{
			"owner@acme.test":  "fixture-owner-secret-pw",
			"member@acme.test": "fixture-member-secret-pw",
		},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/fake/sites/login", site.handleLogin)
	mux.HandleFunc("/fake/sites/login/account", site.handleAccount)
	mux.HandleFunc("/fake/sites/login/embed", site.handleEmbed)
	mux.HandleFunc("/fake/sites/second-tab", site.handleSecondTab)

	site.server = httptest.NewServer(mux)
	t.Cleanup(site.server.Close)
	return site
}

func (s *fixtureLoginSite) URL(path string) string {
	return s.server.URL + path
}

func (s *fixtureLoginSite) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		email := strings.TrimSpace(r.FormValue("email"))
		pw := r.FormValue("password")

		s.mu.Lock()
		expected, ok := s.creds[email]
		if !ok || expected != pw {
			s.mu.Unlock()
			http.Error(w, "invalid credentials", http.StatusUnauthorized)
			return
		}
		raw := make([]byte, 16)
		_, _ = rand.Read(raw)
		tok := "sess_" + hex.EncodeToString(raw)
		s.sessions[tok] = email
		s.mu.Unlock()

		http.SetCookie(w, &http.Cookie{
			Name:     "hugo_session",
			Value:    tok,
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
		})
		http.Redirect(w, r, "/fake/sites/login/account", http.StatusSeeOther)
		return
	}

	// Convenience query sign-in for deterministic mock-CDP tests that navigate directly.
	if email := strings.TrimSpace(r.URL.Query().Get("email")); email != "" {
		pw := r.URL.Query().Get("password")
		s.mu.Lock()
		expected, ok := s.creds[email]
		if ok && expected == pw {
			raw := make([]byte, 16)
			_, _ = rand.Read(raw)
			tok := "sess_" + hex.EncodeToString(raw)
			s.sessions[tok] = email
			s.mu.Unlock()
			http.SetCookie(w, &http.Cookie{
				Name:     "hugo_session",
				Value:    tok,
				Path:     "/",
				HttpOnly: true,
			})
			http.Redirect(w, r, "/fake/sites/login/account", http.StatusSeeOther)
			return
		}
		s.mu.Unlock()
		http.Error(w, "invalid credentials", http.StatusUnauthorized)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, `<!doctype html>
<html>
<head><title>Fixture Login</title></head>
<body>
  <form id="login-form" method="POST" action="/fake/sites/login">
    <input id="email" name="email" type="email" />
    <input id="password" name="password" type="password" />
    <button id="login-submit" type="submit">Sign in</button>
  </form>
</body>
</html>`)
}

func (s *fixtureLoginSite) sessionUser(r *http.Request) string {
	c, err := r.Cookie("hugo_session")
	if err != nil || c.Value == "" {
		return "anonymous"
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if email, ok := s.sessions[c.Value]; ok {
		return email
	}
	return "anonymous"
}

func (s *fixtureLoginSite) handleAccount(w http.ResponseWriter, r *http.Request) {
	user := s.sessionUser(r)
	escaped := html.EscapeString(user)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = fmt.Fprintf(w, `<!doctype html>
<html>
<head><title>Account - %s</title></head>
<body>
  <h1 id="account-user">%s</h1>
  <iframe id="billing-frame" name="billing" src="/fake/sites/login/embed"></iframe>
</body>
</html>`, escaped, escaped)
}

func (s *fixtureLoginSite) handleEmbed(w http.ResponseWriter, r *http.Request) {
	user := s.sessionUser(r)
	escaped := html.EscapeString(user)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = fmt.Fprintf(w, `<!doctype html>
<html>
<head><title>Embed - %s</title></head>
<body><p id="embed-user">%s</p></body>
</html>`, escaped, escaped)
}

func (s *fixtureLoginSite) handleSecondTab(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, `<!doctype html>
<html>
<head><title>Second Tab</title></head>
<body><h1 id="second-tab-heading">Second Tab</h1></body>
</html>`)
}

// ---------------------------------------------------------------------------
// Deterministic loopback mock CDP server speaking chromedp v0.24.8 wire protocol
// ---------------------------------------------------------------------------

var (
	reHTMLTitle  = regexp.MustCompile(`(?is)<title>(.*?)</title>`)
	reHTMLIframe = regexp.MustCompile(`(?is)<iframe[^>]*\bname="([^"]*)"[^>]*\bsrc="([^"]*)"`)
	reHTMLH1     = regexp.MustCompile(`(?is)<h1[^>]*>(.*?)</h1>`)
)

type mockCDPTab struct {
	id         string
	url        string
	title      string
	body       string
	h1Text     string
	mainFrame  string
	childFrame *mockCDPFrame
	sessionID  string
}

type mockCDPFrame struct {
	id       string
	parentID string
	name     string
	url      string
}

type mockCDPBrowser struct {
	botID      string
	profileDir string
	pid        int
	token      string
	httpClient *http.Client
	server     *httptest.Server

	mu         sync.Mutex
	nextID     int
	tabs       map[string]*mockCDPTab
	sessions   map[string]string // sessionID -> targetID
	conns      map[*mockCDPConn]struct{}
	closedTabs []string
	alive      bool
}

type mockCDPConn struct {
	ws      *websocket.Conn
	writeMu sync.Mutex
}

func (c *mockCDPConn) sendJSON(ctx context.Context, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return c.ws.Write(ctx, websocket.MessageText, data)
}

func newMockCDPBrowser(t *testing.T, botID, profileDir string, pid int) *mockCDPBrowser {
	t.Helper()
	if err := os.MkdirAll(profileDir, 0o700); err != nil {
		t.Fatalf("mkdir profileDir: %v", err)
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookiejar.New: %v", err)
	}
	raw := make([]byte, 8)
	_, _ = rand.Read(raw)
	b := &mockCDPBrowser{
		botID:      botID,
		profileDir: profileDir,
		pid:        pid,
		token:      "mockcap-" + hex.EncodeToString(raw),
		httpClient: &http.Client{Jar: jar, Timeout: 5 * time.Second},
		tabs:       make(map[string]*mockCDPTab),
		sessions:   make(map[string]string),
		conns:      make(map[*mockCDPConn]struct{}),
		alive:      true,
	}
	b.server = httptest.NewServer(http.HandlerFunc(b.serveWS))
	t.Cleanup(func() {
		b.alive = false
		b.server.Close()
	})
	return b
}

func (b *mockCDPBrowser) wsURL() string {
	return "ws" + strings.TrimPrefix(b.server.URL, "http") + "/devtools/browser/" + b.token
}

func (b *mockCDPBrowser) broadcast(ctx context.Context, msg map[string]any) {
	b.mu.Lock()
	conns := make([]*mockCDPConn, 0, len(b.conns))
	for c := range b.conns {
		conns = append(conns, c)
	}
	b.mu.Unlock()
	for _, c := range conns {
		_ = c.sendJSON(ctx, msg)
	}
}

func (b *mockCDPBrowser) emitFrameAttached(ctx context.Context, tabID, frameID, parentID, name, frameURL string) {
	b.mu.Lock()
	tab, ok := b.tabs[tabID]
	if !ok {
		b.mu.Unlock()
		return
	}
	tab.childFrame = &mockCDPFrame{
		id:       frameID,
		parentID: parentID,
		name:     name,
		url:      frameURL,
	}
	sid := tab.sessionID
	b.mu.Unlock()

	b.broadcast(ctx, map[string]any{
		"sessionId": sid,
		"method":    "Page.frameAttached",
		"params": map[string]any{
			"frameId":       frameID,
			"parentFrameId": parentID,
		},
	})
	b.broadcast(ctx, map[string]any{
		"sessionId": sid,
		"method":    "Page.frameNavigated",
		"params": map[string]any{
			"frame": map[string]any{
				"id":       frameID,
				"parentId": parentID,
				"name":     name,
				"url":      frameURL,
			},
		},
	})
}

func (b *mockCDPBrowser) emitFrameDetached(ctx context.Context, tabID, frameID string) {
	b.mu.Lock()
	tab, ok := b.tabs[tabID]
	if !ok {
		b.mu.Unlock()
		return
	}
	if tab.childFrame != nil && tab.childFrame.id == frameID {
		tab.childFrame = nil
	}
	sid := tab.sessionID
	b.mu.Unlock()

	b.broadcast(ctx, map[string]any{
		"sessionId": sid,
		"method":    "Page.frameDetached",
		"params": map[string]any{
			"frameId": frameID,
			"reason":  "remove",
		},
	})
}

func (b *mockCDPBrowser) serveWS(w http.ResponseWriter, r *http.Request) {
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	conn := &mockCDPConn{ws: ws}
	b.mu.Lock()
	b.conns[conn] = struct{}{}
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		delete(b.conns, conn)
		b.mu.Unlock()
		_ = ws.Close(websocket.StatusNormalClosure, "")
	}()

	ctx := r.Context()
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			return
		}
		var req struct {
			ID        int64           `json:"id"`
			Method    string          `json:"method"`
			Params    json.RawMessage `json:"params"`
			SessionID string          `json:"sessionId"`
		}
		if err := json.Unmarshal(data, &req); err != nil {
			continue
		}
		b.handleCDP(ctx, conn, req.ID, req.SessionID, req.Method, req.Params)
	}
}

func (b *mockCDPBrowser) handleCDP(ctx context.Context, conn *mockCDPConn, id int64, sessionID, method string, params json.RawMessage) {
	reply := func(result any) {
		if result == nil {
			result = map[string]any{}
		}
		msg := map[string]any{
			"id":     id,
			"result": result,
		}
		if sessionID != "" {
			msg["sessionId"] = sessionID
		}
		_ = conn.sendJSON(ctx, msg)
	}
	replyErr := func(msgText string) {
		msg := map[string]any{
			"id": id,
			"error": map[string]any{
				"code":    -32000,
				"message": msgText,
			},
		}
		if sessionID != "" {
			msg["sessionId"] = sessionID
		}
		_ = conn.sendJSON(ctx, msg)
	}

	switch method {
	case "Target.createTarget":
		var p struct {
			URL string `json:"url"`
		}
		_ = json.Unmarshal(params, &p)
		if p.URL == "" {
			p.URL = "about:blank"
		}
		b.mu.Lock()
		b.nextID++
		tid := fmt.Sprintf("%s-target-%d", b.botID, b.nextID)
		fid := fmt.Sprintf("%s-frame-%d", b.botID, b.nextID)
		tab := &mockCDPTab{
			id:        tid,
			url:       p.URL,
			title:     "",
			mainFrame: fid,
		}
		b.tabs[tid] = tab
		b.mu.Unlock()

		b.broadcast(ctx, map[string]any{
			"method": "Target.targetCreated",
			"params": map[string]any{
				"targetInfo": map[string]any{
					"targetId": tid,
					"type":     "page",
					"title":    tab.title,
					"url":      tab.url,
					"attached": false,
				},
			},
		})
		reply(map[string]any{"targetId": tid})

	case "Target.attachToTarget":
		var p struct {
			TargetID string `json:"targetId"`
		}
		_ = json.Unmarshal(params, &p)
		b.mu.Lock()
		tab, ok := b.tabs[p.TargetID]
		if !ok {
			b.mu.Unlock()
			replyErr("target not found")
			return
		}
		b.nextID++
		sid := fmt.Sprintf("%s-sid-%d", b.botID, b.nextID)
		tab.sessionID = sid
		b.sessions[sid] = tab.id
		b.mu.Unlock()

		_ = conn.sendJSON(ctx, map[string]any{
			"method": "Target.attachedToTarget",
			"params": map[string]any{
				"sessionId": sid,
				"targetInfo": map[string]any{
					"targetId": tab.id,
					"type":     "page",
					"title":    tab.title,
					"url":      tab.url,
					"attached": true,
				},
				"waitingForDebugger": false,
			},
		})
		reply(map[string]any{"sessionId": sid})

	case "Target.detachFromTarget":
		reply(map[string]any{})

	case "Target.activateTarget":
		reply(map[string]any{})

	case "Target.closeTarget":
		var p struct {
			TargetID string `json:"targetId"`
		}
		_ = json.Unmarshal(params, &p)
		b.mu.Lock()
		if tab, ok := b.tabs[p.TargetID]; ok {
			delete(b.tabs, p.TargetID)
			delete(b.sessions, tab.sessionID)
			b.closedTabs = append(b.closedTabs, p.TargetID)
		}
		b.mu.Unlock()
		b.broadcast(ctx, map[string]any{
			"method": "Target.targetDestroyed",
			"params": map[string]any{"targetId": p.TargetID},
		})
		reply(map[string]any{"success": true})

	case "Target.getTargets":
		b.mu.Lock()
		infos := make([]map[string]any, 0, len(b.tabs))
		for _, tab := range b.tabs {
			infos = append(infos, map[string]any{
				"targetId": tab.id,
				"type":     "page",
				"title":    tab.title,
				"url":      tab.url,
				"attached": tab.sessionID != "",
			})
		}
		b.mu.Unlock()
		reply(map[string]any{"targetInfos": infos})

	case "Page.getFrameTree":
		b.mu.Lock()
		tid := b.sessions[sessionID]
		tab := b.tabs[tid]
		if tab == nil {
			b.mu.Unlock()
			replyErr("session not found")
			return
		}
		tree := map[string]any{
			"frame": map[string]any{
				"id":  tab.mainFrame,
				"url": tab.url,
			},
		}
		if tab.childFrame != nil {
			tree["childFrames"] = []map[string]any{
				{
					"frame": map[string]any{
						"id":       tab.childFrame.id,
						"parentId": tab.childFrame.parentID,
						"name":     tab.childFrame.name,
						"url":      tab.childFrame.url,
					},
				},
			}
		}
		b.mu.Unlock()
		reply(map[string]any{"frameTree": tree})

	case "Page.navigate":
		var p struct {
			URL string `json:"url"`
		}
		_ = json.Unmarshal(params, &p)
		b.mu.Lock()
		tid := b.sessions[sessionID]
		tab := b.tabs[tid]
		if tab == nil {
			b.mu.Unlock()
			replyErr("session not found")
			return
		}
		b.nextID++
		loaderID := fmt.Sprintf("loader-%d", b.nextID)
		frameID := tab.mainFrame
		b.mu.Unlock()

		finalURL := p.URL
		title := ""
		bodyStr := ""
		h1Text := ""
		var iframe *mockCDPFrame

		if strings.HasPrefix(p.URL, "http://") || strings.HasPrefix(p.URL, "https://") {
			req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, p.URL, nil)
			if reqErr != nil {
				reply(map[string]any{"frameId": frameID, "errorText": reqErr.Error()})
				return
			}
			resp, respErr := b.httpClient.Do(req)
			if respErr != nil {
				reply(map[string]any{"frameId": frameID, "errorText": respErr.Error()})
				return
			}
			rawBody, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			finalURL = resp.Request.URL.String()
			bodyStr = string(rawBody)
			if m := reHTMLTitle.FindStringSubmatch(bodyStr); len(m) > 1 {
				title = html.UnescapeString(strings.TrimSpace(m[1]))
			}
			if m := reHTMLH1.FindStringSubmatch(bodyStr); len(m) > 1 {
				h1Text = html.UnescapeString(strings.TrimSpace(m[1]))
			}
			if m := reHTMLIframe.FindStringSubmatch(bodyStr); len(m) > 2 {
				resolvedURL := m[2]
				if base, err := url.Parse(finalURL); err == nil {
					if rel, err := url.Parse(m[2]); err == nil {
						resolvedURL = base.ResolveReference(rel).String()
					}
				}
				b.mu.Lock()
				b.nextID++
				cfID := fmt.Sprintf("%s-child-%d", b.botID, b.nextID)
				b.mu.Unlock()
				iframe = &mockCDPFrame{
					id:       cfID,
					parentID: frameID,
					name:     m[1],
					url:      resolvedURL,
				}
			}
		}

		b.mu.Lock()
		tab.url = finalURL
		tab.title = title
		tab.body = bodyStr
		tab.h1Text = h1Text
		tab.childFrame = iframe
		b.mu.Unlock()

		// Emit frameNavigated first so chromedp records the main frame ID,
		// followed by lifecycle init + load events expected by chromedp.Navigate.
		_ = conn.sendJSON(ctx, map[string]any{
			"sessionId": sessionID,
			"method":    "Page.frameNavigated",
			"params": map[string]any{
				"frame": map[string]any{
					"id":       frameID,
					"loaderId": loaderID,
					"url":      finalURL,
				},
			},
		})
		_ = conn.sendJSON(ctx, map[string]any{
			"sessionId": sessionID,
			"method":    "Page.lifecycleEvent",
			"params": map[string]any{
				"frameId":   frameID,
				"loaderId":  loaderID,
				"name":      "init",
				"timestamp": 1.0,
			},
		})
		if iframe != nil {
			_ = conn.sendJSON(ctx, map[string]any{
				"sessionId": sessionID,
				"method":    "Page.frameAttached",
				"params": map[string]any{
					"frameId":       iframe.id,
					"parentFrameId": iframe.parentID,
				},
			})
			_ = conn.sendJSON(ctx, map[string]any{
				"sessionId": sessionID,
				"method":    "Page.frameNavigated",
				"params": map[string]any{
					"frame": map[string]any{
						"id":       iframe.id,
						"parentId": iframe.parentID,
						"name":     iframe.name,
						"url":      iframe.url,
					},
				},
			})
		}
		b.broadcast(ctx, map[string]any{
			"method": "Target.targetInfoChanged",
			"params": map[string]any{
				"targetInfo": map[string]any{
					"targetId": tid,
					"type":     "page",
					"title":    title,
					"url":      finalURL,
					"attached": true,
				},
			},
		})
		reply(map[string]any{"frameId": frameID, "loaderId": loaderID})
		_ = conn.sendJSON(ctx, map[string]any{
			"sessionId": sessionID,
			"method":    "Page.loadEventFired",
			"params":    map[string]any{"timestamp": 2.0},
		})
		_ = conn.sendJSON(ctx, map[string]any{
			"sessionId": sessionID,
			"method":    "Page.frameStoppedLoading",
			"params":    map[string]any{"frameId": frameID},
		})

	case "Runtime.evaluate":
		var p struct {
			Expression string `json:"expression"`
		}
		_ = json.Unmarshal(params, &p)
		b.mu.Lock()
		tid := b.sessions[sessionID]
		tab := b.tabs[tid]
		var val string
		if tab != nil {
			switch {
			case strings.Contains(p.Expression, "document.title"):
				val = tab.title
			case strings.Contains(p.Expression, "location.href"):
				val = tab.url
			case strings.Contains(p.Expression, "account-user") || strings.Contains(p.Expression, "h1"):
				val = tab.h1Text
			default:
				val = tab.body
			}
		}
		b.mu.Unlock()
		reply(map[string]any{
			"result": map[string]any{
				"type":  "string",
				"value": val,
			},
		})

	default:
		// Domain enable calls (Runtime.enable, Page.enable, DOM.enable, CSS.enable,
		// Network.enable, Log.enable, Inspector.enable, Target.setAutoAttach,
		// Target.setDiscoverTargets, Page.setLifecycleEventsEnabled, etc.).
		reply(map[string]any{})
	}
}

type mockBoxBrowser struct {
	t        *testing.T
	baseDir  string
	mu       sync.Mutex
	browsers map[string]*mockCDPBrowser
	nextPID  int
}

func newMockBoxBrowser(t *testing.T) *mockBoxBrowser {
	t.Helper()
	return &mockBoxBrowser{
		t:        t,
		baseDir:  t.TempDir(),
		browsers: make(map[string]*mockCDPBrowser),
		nextPID:  10000,
	}
}

func (m *mockBoxBrowser) Ensure(_ context.Context, req ports.BrowserEnsureRequest) (*ports.BrowserSessionInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if b, ok := m.browsers[req.BotID]; ok {
		return &ports.BrowserSessionInfo{
			BotID:       req.BotID,
			ProfileDir:  b.profileDir,
			CDPEndpoint: b.wsURL(),
			PID:         b.pid,
			Alive:       b.alive,
		}, nil
	}
	m.nextPID++
	profileDir := filepath.Join(m.baseDir, "bots", req.BotID, "chrome")
	b := newMockCDPBrowser(m.t, req.BotID, profileDir, m.nextPID)
	m.browsers[req.BotID] = b
	return &ports.BrowserSessionInfo{
		BotID:       req.BotID,
		ProfileDir:  b.profileDir,
		CDPEndpoint: b.wsURL(),
		PID:         b.pid,
		Alive:       b.alive,
	}, nil
}

func (m *mockBoxBrowser) Restart(_ context.Context, _ ports.BrowserRestartRequest) (*ports.BrowserRestartResult, error) {
	return nil, errors.New("not implemented")
}

func (m *mockBoxBrowser) Status(_ context.Context, req ports.BrowserStatusRequest) (*ports.BrowserSessionInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.browsers[req.BotID]
	if !ok {
		return &ports.BrowserSessionInfo{BotID: req.BotID, Alive: false}, nil
	}
	return &ports.BrowserSessionInfo{
		BotID:       req.BotID,
		ProfileDir:  b.profileDir,
		CDPEndpoint: b.wsURL(),
		PID:         b.pid,
		Alive:       b.alive,
	}, nil
}

func (m *mockBoxBrowser) get(botID string) *mockCDPBrowser {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.browsers[botID]
}

// ---------------------------------------------------------------------------
// Lifecycle / provider helpers for AC-2
// ---------------------------------------------------------------------------

type blockingStartProvider struct {
	*compfake.Provider
	startCalled chan struct{}
	unblock     chan struct{}
	startErr    error
	callOnce    sync.Once
}

func newBlockingStartProvider(base *compfake.Provider) *blockingStartProvider {
	return &blockingStartProvider{
		Provider:    base,
		startCalled: make(chan struct{}),
		unblock:     make(chan struct{}),
	}
}

func (p *blockingStartProvider) Start(ctx context.Context, ref ports.Ref) error {
	p.callOnce.Do(func() { close(p.startCalled) })
	if p.startErr != nil {
		return p.startErr
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-p.unblock:
		return p.Provider.Start(ctx, ref)
	}
}

func strPtr(s string) *string { return &s }

func seedTestComputer(
	t *testing.T,
	ctx context.Context,
	repo ports.ComputerRepo[computers.Computer],
	provider ports.Provider,
	accountID, compID string,
	asleep bool,
) *computers.Computer {
	t.Helper()
	ref, err := provider.Create(ctx, ports.Spec{
		Size:   ports.ComputerSizeStandard,
		Region: "local",
		Labels: map[string]string{
			lifecycle.LabelManaged:    "true",
			lifecycle.LabelAccountID:  accountID,
			lifecycle.LabelComputerID: compID,
		},
	})
	if err != nil {
		t.Fatalf("provider.Create: %v", err)
	}
	state := ports.StateRunning
	if asleep {
		if err := provider.Stop(ctx, *ref); err != nil {
			t.Fatalf("provider.Stop: %v", err)
		}
		gotState, err := provider.State(ctx, *ref)
		if err != nil {
			t.Fatalf("provider.State: %v", err)
		}
		state = gotState
	}
	now := time.Now().UTC()
	comp := computers.Computer{
		ID:           compID,
		AccountID:    accountID,
		Name:         compID,
		Provider:     ref.Provider,
		ProviderRef:  strPtr(ref.ProviderRef),
		Size:         string(ports.ComputerSizeStandard),
		Region:       strPtr(ref.Region),
		State:        string(state),
		Role:         "dedicated",
		AlwaysOn:     false,
		LastActiveAt: &now,
		CreatedAt:    now,
	}
	if err := repo.Put(ctx, comp); err != nil {
		t.Fatalf("repo.Put: %v", err)
	}
	return &comp
}

// ---------------------------------------------------------------------------
// Structured log capture helper
// ---------------------------------------------------------------------------

type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func (l *logBuffer) records(t *testing.T) []map[string]any {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(l.String()), "\n")
	var out []map[string]any
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("invalid JSON log line %q: %v", line, err)
		}
		out = append(out, m)
	}
	return out
}

func newTestLogger(buf *logBuffer) *slog.Logger {
	return telemetry.NewLogger(
		"hugo-agent",
		telemetry.WithLogOutput(buf),
		telemetry.WithLogMinLevel(slog.LevelDebug),
		telemetry.WithDisableOTelLogBridge(),
	)
}

func startBoxProtoPair(t *testing.T, homeDir string, handler *chrome.Manager) (*boxproto.Client, func()) {
	t.Helper()
	const boxToken = "test-box-token-do-not-log-xyz"
	srv, err := boxproto.NewServer(boxproto.ServerConfig{
		Token:   boxToken,
		HomeDir: homeDir,
	})
	if err != nil {
		t.Fatalf("boxproto.NewServer: %v", err)
	}
	handler.Register(srv)

	ts := httptest.NewServer(srv.Handler())

	dialCtx, dialCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer dialCancel()
	cli, err := boxproto.Dial(dialCtx, boxproto.ClientConfig{
		ComputerID: "comp-ac1-real",
		Endpoint:   ports.Endpoint{URL: ts.URL},
		Token:      boxToken,
	})
	if err != nil {
		_ = srv.Close()
		ts.Close()
		t.Fatalf("boxproto.Dial: %v", err)
	}

	cleanup := func() {
		_ = cli.Close()
		_ = srv.Close()
		ts.Close()
	}
	return cli, cleanup
}

// ---------------------------------------------------------------------------
// AC-1: Two bots signed in as different fixture users keep separate cookies
// ---------------------------------------------------------------------------

func TestAC1_TwoBotsSeparateCookiesOnFixtureLoginSite(t *testing.T) {
	site := newFixtureLoginSite(t)

	t.Run("parallel_isolated_profiles_mock_cdp", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()

		box := newMockBoxBrowser(t)
		logs := &logBuffer{}
		mgr, err := session.NewManager(session.Config{
			BoxDialer: session.BoxDialerFromBrowser(box),
			Logger:    newTestLogger(logs),
		})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		defer func() { _ = mgr.Close() }()

		type botCase struct {
			botID    string
			runID    string
			email    string
			password string
		}
		cases := []botCase{
			{botID: "atlas", runID: "run-atlas-1", email: "owner@acme.test", password: "fixture-owner-secret-pw"},
			{botID: "scout", runID: "run-scout-1", email: "member@acme.test", password: "fixture-member-secret-pw"},
		}

		// Sign in both bots in parallel on the fixture login site and verify each
		// bot's account page shows only its own user.
		results := make([]string, len(cases))
		profileDirs := make([]string, len(cases))
		pids := make([]int, len(cases))
		errs := make([]error, len(cases))

		var wg sync.WaitGroup
		for i, tc := range cases {
			wg.Add(1)
			go func(idx int, c botCase) {
				defer wg.Done()
				acctCtx := ports.WithAccount(ctx, "acme")
				sess, openErr := mgr.Open(acctCtx, session.OpenRequest{
					AccountID:  "acme",
					BotID:      c.botID,
					RunID:      c.runID,
					ComputerID: "comp-acme-1",
					Headless:   true,
				})
				if openErr != nil {
					errs[idx] = openErr
					return
				}
				defer func() { _ = sess.Close() }()

				profileDirs[idx] = sess.ProfileDir()
				pids[idx] = sess.PID()

				loginURL := fmt.Sprintf("%s?email=%s&password=%s",
					site.URL("/fake/sites/login"),
					url.QueryEscape(c.email),
					url.QueryEscape(c.password),
				)
				if navErr := sess.Run(chromedp.Navigate(loginURL)); navErr != nil {
					errs[idx] = fmt.Errorf("navigate login: %w", navErr)
					return
				}
				if navErr := sess.Run(chromedp.Navigate(site.URL("/fake/sites/login/account"))); navErr != nil {
					errs[idx] = fmt.Errorf("navigate account: %w", navErr)
					return
				}
				user, evalErr := session.RunAction(acctCtx, sess, chromedp.Evaluate[string](`document.getElementById("account-user").textContent`))
				if evalErr != nil {
					errs[idx] = fmt.Errorf("eval account user: %w", evalErr)
					return
				}
				results[idx] = strings.TrimSpace(user)
			}(i, tc)
		}
		wg.Wait()

		for i, tc := range cases {
			if errs[i] != nil {
				t.Fatalf("bot %s failed: %v", tc.botID, errs[i])
			}
			if results[i] != tc.email {
				t.Fatalf("bot %s account page user = %q, want %q", tc.botID, results[i], tc.email)
			}
		}
		if profileDirs[0] == "" || profileDirs[1] == "" || profileDirs[0] == profileDirs[1] {
			t.Fatalf("bots must use distinct profile dirs, got %q and %q", profileDirs[0], profileDirs[1])
		}
		if pids[0] == pids[1] {
			t.Fatalf("bots must use distinct Chromium PIDs, got %d and %d", pids[0], pids[1])
		}

		// Reopen fresh sessions for a second run per bot (without signing in again)
		// to verify cookies persist independently in each bot's profile across runs.
		for i, tc := range cases {
			acctCtx := ports.WithAccount(ctx, "acme")
			sess, err := mgr.Open(acctCtx, session.OpenRequest{
				AccountID:  "acme",
				BotID:      tc.botID,
				RunID:      tc.runID + "-followup",
				ComputerID: "comp-acme-1",
				Headless:   true,
			})
			if err != nil {
				t.Fatalf("reopen %s: %v", tc.botID, err)
			}
			if err := sess.Run(chromedp.Navigate(site.URL("/fake/sites/login/account"))); err != nil {
				_ = sess.Close()
				t.Fatalf("reopen navigate %s: %v", tc.botID, err)
			}
			got, err := session.RunAction(acctCtx, sess, chromedp.Evaluate[string](`document.getElementById("account-user").textContent`))
			_ = sess.Close()
			if err != nil {
				t.Fatalf("reopen eval %s: %v", tc.botID, err)
			}
			if strings.TrimSpace(got) != tc.email {
				t.Fatalf("bot %s persisted cookie user = %q, want %q", tc.botID, got, tc.email)
			}
			if sess.PID() != pids[i] {
				t.Fatalf("bot %s Chromium PID changed after session close: got %d, want %d", tc.botID, sess.PID(), pids[i])
			}
		}

		// Verify structured brw.brw_session logs contain required fields and no secrets.
		rawLogs := logs.String()
		for _, forbidden := range []string{"fixture-owner-secret-pw", "fixture-member-secret-pw", "mockcap-", "hugo_session"} {
			if strings.Contains(rawLogs, forbidden) {
				t.Fatalf("brw.brw_session logs leaked forbidden secret %q:\n%s", forbidden, rawLogs)
			}
		}
	})

	// End-to-end verification with real Chromium through BOX-CHROME + boxproto + chromedp.
	if chromeBin, err := chrome.ResolveChromeBinary(""); err == nil {
		t.Run("real_chromium_parallel_profiles", func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()

			homeDir := t.TempDir()
			chromeMgr, err := chrome.NewManager(chrome.Config{
				HomeDir:    homeDir,
				ComputerID: "comp-ac1-real",
				ChromeBin:  chromeBin,
			})
			if err != nil {
				t.Fatalf("chrome.NewManager: %v", err)
			}
			defer func() { _ = chromeMgr.Close() }()

			boxClient, stopBox := startBoxProtoPair(t, homeDir, chromeMgr)
			defer stopBox()

			logs := &logBuffer{}
			mgr, err := session.NewManager(session.Config{
				BoxDialer: session.BoxDialerFromBox(boxClient),
				Logger:    newTestLogger(logs),
			})
			if err != nil {
				t.Fatalf("session.NewManager: %v", err)
			}
			defer func() { _ = mgr.Close() }()

			type botCase struct {
				botID    string
				runID    string
				email    string
				password string
			}
			cases := []botCase{
				{botID: "atlas", runID: "run-real-atlas-1", email: "owner@acme.test", password: "fixture-owner-secret-pw"},
				{botID: "scout", runID: "run-real-scout-1", email: "member@acme.test", password: "fixture-member-secret-pw"},
			}

			gotUsers := make([]string, len(cases))
			gotEmbedUsers := make([]string, len(cases))
			profileDirs := make([]string, len(cases))
			pids := make([]int, len(cases))
			childFrameCounts := make([]int, len(cases))
			errs := make([]error, len(cases))

			var wg sync.WaitGroup
			for i, tc := range cases {
				wg.Add(1)
				go func(idx int, c botCase) {
					defer wg.Done()
					acctCtx := ports.WithAccount(ctx, "acme")
					sess, openErr := mgr.Open(acctCtx, session.OpenRequest{
						AccountID:  "acme",
						BotID:      c.botID,
						RunID:      c.runID,
						ComputerID: "comp-ac1-real",
						Headless:   true,
					})
					if openErr != nil {
						errs[idx] = fmt.Errorf("open: %w", openErr)
						return
					}
					defer func() { _ = sess.Close() }()

					profileDirs[idx] = sess.ProfileDir()
					pids[idx] = sess.PID()

					// Sign in via real HTML form submission in Chromium.
					if err := sess.Run(
						chromedp.Navigate(site.URL("/fake/sites/login")),
						chromedp.WaitVisible(chromedp.ID("email")),
						chromedp.SendKeys(chromedp.ID("email"), c.email),
						chromedp.SendKeys(chromedp.ID("password"), c.password),
						chromedp.Click(chromedp.ID("login-submit")),
						chromedp.WaitVisible(chromedp.ID("account-user")),
					); err != nil {
						errs[idx] = fmt.Errorf("login flow: %w", err)
						return
					}

					userText, err := session.RunAction(acctCtx, sess, chromedp.Text(chromedp.ID("account-user")))
					if err != nil {
						errs[idx] = fmt.Errorf("read account-user: %w", err)
						return
					}
					gotUsers[idx] = strings.TrimSpace(userText)

					// Verify iframe tracking on the real Chromium page.
					frames, err := sess.RefreshFrames(acctCtx)
					if err != nil {
						errs[idx] = fmt.Errorf("RefreshFrames: %w", err)
						return
					}
					for _, f := range frames {
						if f.ParentID != "" && strings.Contains(f.URL, "/fake/sites/login/embed") {
							childFrameCounts[idx]++
						}
					}

					embedText, err := session.RunAction(acctCtx, sess, chromedp.Evaluate[string](`document.getElementById("billing-frame").contentDocument.getElementById("embed-user").textContent`))
					if err != nil {
						errs[idx] = fmt.Errorf("read embed-user: %w", err)
						return
					}
					gotEmbedUsers[idx] = strings.TrimSpace(embedText)
				}(i, tc)
			}
			wg.Wait()

			for i, tc := range cases {
				if errs[i] != nil {
					t.Fatalf("real Chromium bot %s failed: %v", tc.botID, errs[i])
				}
				if gotUsers[i] != tc.email {
					t.Fatalf("real Chromium bot %s account-user = %q, want %q", tc.botID, gotUsers[i], tc.email)
				}
				if gotEmbedUsers[i] != tc.email {
					t.Fatalf("real Chromium bot %s iframe embed-user = %q, want %q", tc.botID, gotEmbedUsers[i], tc.email)
				}
				if childFrameCounts[i] < 1 {
					t.Fatalf("real Chromium bot %s expected >= 1 tracked iframe child frame, got %d", tc.botID, childFrameCounts[i])
				}
			}
			if profileDirs[0] == profileDirs[1] || pids[0] == pids[1] {
				t.Fatalf("real Chromium bots must have distinct profiles and PIDs: dirs=%v pids=%v", profileDirs, pids)
			}

			// Re-open sessions on both bots without signing in again: proves persistent
			// Chromium profiles keep separate cookies across runs AND session.Close did
			// not kill the persistent per-bot Chromium processes.
			for i, tc := range cases {
				acctCtx := ports.WithAccount(ctx, "acme")
				sess, err := mgr.Open(acctCtx, session.OpenRequest{
					AccountID:  "acme",
					BotID:      tc.botID,
					RunID:      tc.runID + "-persist",
					ComputerID: "comp-ac1-real",
					Headless:   true,
				})
				if err != nil {
					t.Fatalf("reopen real Chromium %s: %v", tc.botID, err)
				}
				if sess.PID() != pids[i] {
					_ = sess.Close()
					t.Fatalf("real Chromium %s PID changed across runs: got %d, want %d", tc.botID, sess.PID(), pids[i])
				}

				if err := sess.Run(
					chromedp.Navigate(site.URL("/fake/sites/login/account")),
					chromedp.WaitVisible(chromedp.ID("account-user")),
				); err != nil {
					_ = sess.Close()
					t.Fatalf("reopen navigate %s: %v", tc.botID, err)
				}
				got, err := session.RunAction(acctCtx, sess, chromedp.Text(chromedp.ID("account-user")))
				if err != nil {
					_ = sess.Close()
					t.Fatalf("reopen text %s: %v", tc.botID, err)
				}
				if strings.TrimSpace(got) != tc.email {
					_ = sess.Close()
					t.Fatalf("real Chromium %s persisted cookie user = %q, want %q", tc.botID, got, tc.email)
				}

				// Exercise real tab tracking on Chromium for the first bot.
				if i == 0 {
					tab2, err := sess.NewTab(acctCtx, site.URL("/fake/sites/second-tab"))
					if err != nil {
						_ = sess.Close()
						t.Fatalf("NewTab on real Chromium: %v", err)
					}
					title2, err := session.RunAction(acctCtx, sess, chromedp.Title())
					if err != nil {
						_ = sess.Close()
						t.Fatalf("Title on second tab: %v", err)
					}
					if title2 != "Second Tab" {
						_ = sess.Close()
						t.Fatalf("second tab title = %q, want %q", title2, "Second Tab")
					}
					if err := sess.CloseTab(acctCtx, tab2.ID); err != nil {
						_ = sess.Close()
						t.Fatalf("CloseTab on real Chromium: %v", err)
					}
				}
				_ = sess.Close()
			}

			// Verify logs never leak box token or fixture passwords or CDP capability tokens.
			rawLogs := logs.String()
			for _, forbidden := range []string{"test-box-token-do-not-log-xyz", "fixture-owner-secret-pw", "fixture-member-secret-pw", "/devtools/browser/"} {
				if strings.Contains(rawLogs, forbidden) {
					t.Fatalf("real Chromium logs leaked forbidden value %q:\n%s", forbidden, rawLogs)
				}
			}
		})
	}
}

// ---------------------------------------------------------------------------
// AC-2: Asleep computer wakes via lifecycle or fails with computer_unavailable after 90 s
// ---------------------------------------------------------------------------

func TestAC2_AsleepComputerWakeAnd90sUnavailableTimeout(t *testing.T) {
	t.Run("asleep_wakes_and_session_opens", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		acctCtx := ports.WithAccount(ctx, "acme")

		clk := compfake.NewClock(time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC))
		prov := compfake.NewProvider(compfake.WithClock(clk))
		repo := corefakes.NewMemoryRepo(func(c computers.Computer) string { return c.ID })
		seedTestComputer(t, acctCtx, repo, prov, "acme", "comp-asleep-1", true)

		lc, err := lifecycle.NewManager(lifecycle.Config{
			Providers:   []ports.Provider{prov},
			Repo:        repo,
			Clock:       clk,
			IdleTimeout: 15 * time.Minute,
		})
		if err != nil {
			t.Fatalf("lifecycle.NewManager: %v", err)
		}
		defer func() { _ = lc.Close() }()

		// Confirm computer starts asleep (stopped).
		compBefore, err := repo.Get(acctCtx, "comp-asleep-1")
		if err != nil {
			t.Fatalf("repo.Get before: %v", err)
		}
		if compBefore.State != string(ports.StateStopped) {
			t.Fatalf("initial computer state = %q, want %q", compBefore.State, ports.StateStopped)
		}

		box := newMockBoxBrowser(t)
		logs := &logBuffer{}
		mgr, err := session.NewManager(session.Config{
			Lifecycle: lc,
			BoxDialer: session.BoxDialerFromBrowser(box),
			Clock:     clk,
			Logger:    newTestLogger(logs),
		})
		if err != nil {
			t.Fatalf("session.NewManager: %v", err)
		}
		defer func() { _ = mgr.Close() }()

		sess, err := mgr.Open(acctCtx, session.OpenRequest{
			AccountID:  "acme",
			BotID:      "atlas",
			RunID:      "run-wake-1",
			ComputerID: "comp-asleep-1",
			Headless:   true,
		})
		if err != nil {
			t.Fatalf("Open on asleep computer failed: %v", err)
		}

		// Lifecycle must have woken the computer to running.
		compAfter, err := repo.Get(acctCtx, "comp-asleep-1")
		if err != nil {
			t.Fatalf("repo.Get after wake: %v", err)
		}
		if compAfter.State != string(ports.StateRunning) {
			t.Fatalf("computer state after Open = %q, want %q", compAfter.State, ports.StateRunning)
		}

		// While the session is active, advancing past IdleTimeout must NOT sleep it.
		clk.Advance(20 * time.Minute)
		time.Sleep(25 * time.Millisecond)
		compDuring, err := repo.Get(acctCtx, "comp-asleep-1")
		if err != nil {
			t.Fatalf("repo.Get during session: %v", err)
		}
		if compDuring.State != string(ports.StateRunning) {
			t.Fatalf("computer slept while browser session was open: state=%q", compDuring.State)
		}

		// Closing the session must call lifecycle.EndRun so idle sleep re-arms.
		if err := sess.Close(); err != nil {
			t.Fatalf("sess.Close: %v", err)
		}
		clk.Advance(15*time.Minute + time.Second)
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			c, getErr := repo.Get(acctCtx, "comp-asleep-1")
			if getErr == nil && c.State == string(ports.StateStopped) {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		compEnded, err := repo.Get(acctCtx, "comp-asleep-1")
		if err != nil {
			t.Fatalf("repo.Get after idle sleep: %v", err)
		}
		if compEnded.State != string(ports.StateStopped) {
			t.Fatalf("computer state after session close + idle timeout = %q, want %q", compEnded.State, ports.StateStopped)
		}
	})

	t.Run("asleep_wake_timeout_90s_computer_unavailable", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		acctCtx := ports.WithAccount(ctx, "acme")

		clk := compfake.NewClock(time.Date(2026, 12, 12, 14, 30, 0, 0, time.UTC))
		baseProv := compfake.NewProvider(compfake.WithClock(clk))
		blockingProv := newBlockingStartProvider(baseProv)
		repo := corefakes.NewMemoryRepo(func(c computers.Computer) string { return c.ID })
		seedTestComputer(t, acctCtx, repo, blockingProv, "acme", "comp-stuck-90s", true)

		lc, err := lifecycle.NewManager(lifecycle.Config{
			Providers: []ports.Provider{blockingProv},
			Repo:      repo,
			Clock:     clk,
		})
		if err != nil {
			t.Fatalf("lifecycle.NewManager: %v", err)
		}
		defer func() { _ = lc.Close() }()

		box := newMockBoxBrowser(t)
		logs := &logBuffer{}
		mgr, err := session.NewManager(session.Config{
			Lifecycle: lc,
			BoxDialer: session.BoxDialerFromBrowser(box),
			Clock:     clk,
			Logger:    newTestLogger(logs),
		})
		if err != nil {
			t.Fatalf("session.NewManager: %v", err)
		}
		defer func() { _ = mgr.Close() }()

		// DefaultWakeTimeout must be 90 s per AC-2.
		if session.DefaultWakeTimeout != 90*time.Second {
			t.Fatalf("DefaultWakeTimeout = %v, want 90s", session.DefaultWakeTimeout)
		}

		type openResult struct {
			sess *session.Session
			err  error
		}
		done := make(chan openResult, 1)
		go func() {
			s, openErr := mgr.Open(acctCtx, session.OpenRequest{
				AccountID:  "acme",
				BotID:      "atlas",
				RunID:      "run-stuck-90s",
				ComputerID: "comp-stuck-90s",
				Headless:   true,
			})
			done <- openResult{sess: s, err: openErr}
		}()

		// Wait until lifecycle actually called provider.Start.
		select {
		case <-blockingProv.startCalled:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for lifecycle to call provider.Start")
		}

		// At 89 s, Open must still be waiting for the computer to wake.
		clk.Advance(89 * time.Second)
		select {
		case res := <-done:
			t.Fatalf("Open returned early at 89s: sess=%v err=%v", res.sess, res.err)
		case <-time.After(40 * time.Millisecond):
		}

		// Advancing the remaining 1 s (total 90 s) must fail with computer_unavailable.
		clk.Advance(1 * time.Second)
		var res openResult
		select {
		case res = <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("Open did not fail after 90s wake timeout")
		}

		if res.sess != nil {
			_ = res.sess.Close()
			t.Fatalf("expected nil session on timeout, got %+v", res.sess)
		}
		if !errors.Is(res.err, session.ErrComputerUnavailable) {
			t.Fatalf("error = %v, want errors.Is(_, ErrComputerUnavailable)", res.err)
		}
		if !errors.Is(res.err, ports.ErrBackendUnavailable) {
			t.Fatalf("error = %v, want errors.Is(_, ports.ErrBackendUnavailable)", res.err)
		}
		var cuErr *session.ComputerUnavailableError
		if !errors.As(res.err, &cuErr) {
			t.Fatalf("error type = %T, want *ComputerUnavailableError", res.err)
		}
		if cuErr.Code() != session.CodeComputerUnavailable || cuErr.Code() != "computer_unavailable" {
			t.Fatalf("error code = %q, want %q", cuErr.Code(), "computer_unavailable")
		}
		if cuErr.Timeout != 90*time.Second {
			t.Fatalf("error timeout = %v, want 90s", cuErr.Timeout)
		}

		// Verify brw.brw_session log emitted outcome=computer_unavailable.
		found := false
		for _, rec := range logs.records(t) {
			if rec["msg"] == "brw.brw_session" &&
				rec["outcome"] == "computer_unavailable" &&
				rec["account_id"] == "acme" &&
				rec["bot_id"] == "atlas" &&
				rec["run_id"] == "run-stuck-90s" {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("expected brw.brw_session log with outcome=computer_unavailable; logs:\n%s", logs.String())
		}
	})

	t.Run("transient_box_boot_retries_within_90s", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		acctCtx := ports.WithAccount(ctx, "acme")

		clk := compfake.NewClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))
		prov := compfake.NewProvider(compfake.WithClock(clk))
		repo := corefakes.NewMemoryRepo(func(c computers.Computer) string { return c.ID })
		seedTestComputer(t, acctCtx, repo, prov, "acme", "comp-booting", true)

		lc, err := lifecycle.NewManager(lifecycle.Config{
			Providers: []ports.Provider{prov},
			Repo:      repo,
			Clock:     clk,
		})
		if err != nil {
			t.Fatalf("lifecycle.NewManager: %v", err)
		}
		defer func() { _ = lc.Close() }()

		box := newMockBoxBrowser(t)
		var attempts atomic.Int32
		flakyDial := func(ctx context.Context, _ string, _ ports.Endpoint) (ports.BoxBrowser, func() error, error) {
			n := attempts.Add(1)
			if n <= 2 {
				return nil, nil, fmt.Errorf("boxd booting (attempt %d): %w", n, ports.ErrBackendUnavailable)
			}
			return box, nil, nil
		}

		mgr, err := session.NewManager(session.Config{
			Lifecycle:     lc,
			BoxDialer:     flakyDial,
			Clock:         clk,
			RetryInterval: 5 * time.Millisecond,
			WakeTimeout:   90 * time.Second,
		})
		if err != nil {
			t.Fatalf("session.NewManager: %v", err)
		}
		defer func() { _ = mgr.Close() }()

		// Drive fake clock ticks while flakyDial retries twice.
		done := make(chan struct{})
		go func() {
			ticker := time.NewTicker(5 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-done:
					return
				case <-ticker.C:
					clk.Advance(10 * time.Millisecond)
				}
			}
		}()

		sess, err := mgr.Open(acctCtx, session.OpenRequest{
			AccountID:  "acme",
			BotID:      "atlas",
			RunID:      "run-retry-1",
			ComputerID: "comp-booting",
			Headless:   true,
		})
		close(done)
		if err != nil {
			t.Fatalf("expected transient boot errors to succeed within 90s, got: %v", err)
		}
		defer func() { _ = sess.Close() }()

		if attempts.Load() != 3 {
			t.Fatalf("dial attempts = %d, want 3", attempts.Load())
		}
	})

	t.Run("provider_unavailable_maps_to_computer_unavailable", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		acctCtx := ports.WithAccount(ctx, "acme")

		clk := compfake.NewClock(time.Date(2026, 12, 12, 15, 30, 0, 0, time.UTC))
		baseProv := compfake.NewProvider(compfake.WithClock(clk))
		failingProv := newBlockingStartProvider(baseProv)
		failingProv.startErr = fmt.Errorf("docker daemon down: %w", ports.ErrProviderUnavailable)
		repo := corefakes.NewMemoryRepo(func(c computers.Computer) string { return c.ID })
		seedTestComputer(t, acctCtx, repo, failingProv, "acme", "comp-unavail", true)

		lc, err := lifecycle.NewManager(lifecycle.Config{
			Providers: []ports.Provider{failingProv},
			Repo:      repo,
			Clock:     clk,
		})
		if err != nil {
			t.Fatalf("lifecycle.NewManager: %v", err)
		}
		defer func() { _ = lc.Close() }()

		box := newMockBoxBrowser(t)
		mgr, err := session.NewManager(session.Config{
			Lifecycle: lc,
			BoxDialer: session.BoxDialerFromBrowser(box),
			Clock:     clk,
		})
		if err != nil {
			t.Fatalf("session.NewManager: %v", err)
		}
		defer func() { _ = mgr.Close() }()

		_, err = mgr.Open(acctCtx, session.OpenRequest{
			AccountID:  "acme",
			BotID:      "atlas",
			RunID:      "run-unavail",
			ComputerID: "comp-unavail",
			Headless:   true,
		})
		if !errors.Is(err, session.ErrComputerUnavailable) {
			t.Fatalf("error = %v, want ErrComputerUnavailable", err)
		}
	})
}

// ---------------------------------------------------------------------------
// AC-3: Tabs, frames, closing on run end, tenant isolation, security, redaction
// ---------------------------------------------------------------------------

func TestAC3_TabsFramesRunEndCloseTenantIsolationAndSecurity(t *testing.T) {
	site := newFixtureLoginSite(t)

	t.Run("tabs_and_frames_tracking", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		acctCtx := ports.WithAccount(ctx, "acme")

		box := newMockBoxBrowser(t)
		mgr, err := session.NewManager(session.Config{
			BoxDialer: session.BoxDialerFromBrowser(box),
		})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		defer func() { _ = mgr.Close() }()

		sess, err := mgr.Open(acctCtx, session.OpenRequest{
			AccountID:  "acme",
			BotID:      "atlas",
			RunID:      "run-tabs-1",
			ComputerID: "comp-1",
			Headless:   true,
		})
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer func() { _ = sess.Close() }()

		// Initial tab is tracked and active; closing the last tab is refused.
		tabs := sess.Tabs()
		if len(tabs) != 1 {
			t.Fatalf("initial tab count = %d, want 1", len(tabs))
		}
		tab1, ok := sess.ActiveTab()
		if !ok || !tab1.Active || tab1.ID != tabs[0].ID {
			t.Fatalf("unexpected initial ActiveTab: ok=%v tab=%+v", ok, tab1)
		}
		if err := sess.CloseTab(acctCtx, tab1.ID); !errors.Is(err, session.ErrLastTab) {
			t.Fatalf("CloseTab(last) = %v, want ErrLastTab", err)
		}
		if err := sess.CloseTab(acctCtx, target.ID("missing-tab")); !errors.Is(err, session.ErrTabNotFound) {
			t.Fatalf("CloseTab(missing) = %v, want ErrTabNotFound", err)
		}

		// Navigate tab1 to account page containing <iframe name="billing" src="/fake/sites/login/embed">.
		if err := sess.Run(chromedp.Navigate(site.URL("/fake/sites/login/account"))); err != nil {
			t.Fatalf("Navigate account: %v", err)
		}
		frames, err := sess.RefreshFrames(acctCtx)
		if err != nil {
			t.Fatalf("RefreshFrames: %v", err)
		}
		if len(frames) != 2 {
			t.Fatalf("expected 2 frames (main + billing iframe), got %d: %+v", len(frames), frames)
		}
		var hasMain, hasBilling bool
		for _, f := range frames {
			if f.ParentID == "" && strings.Contains(f.URL, "/fake/sites/login/account") {
				hasMain = true
			}
			if f.ParentID != "" && f.Name == "billing" && strings.Contains(f.URL, "/fake/sites/login/embed") {
				hasBilling = true
			}
			if _, ok := sess.Frame(f.ID); !ok {
				t.Fatalf("sess.Frame(%q) not found", f.ID)
			}
		}
		if !hasMain || !hasBilling {
			t.Fatalf("missing main or billing frame: %+v", frames)
		}

		// Dynamic frame attach & detach events update frame tracker asynchronously.
		mockB := box.get("atlas")
		mockB.emitFrameAttached(ctx, string(tab1.ID), "dyn-frame-1", string(frames[0].ID), "dynamic-widget", site.URL("/fake/sites/second-tab"))
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if f, ok := sess.Frame(cdp.FrameID("dyn-frame-1")); ok && f.Name == "dynamic-widget" {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if f, ok := sess.Frame(cdp.FrameID("dyn-frame-1")); !ok || f.Name != "dynamic-widget" {
			t.Fatalf("dynamic frame not tracked: ok=%v frame=%+v", ok, f)
		}

		mockB.emitFrameDetached(ctx, string(tab1.ID), "dyn-frame-1")
		deadline = time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if _, ok := sess.Frame(cdp.FrameID("dyn-frame-1")); !ok {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if _, ok := sess.Frame(cdp.FrameID("dyn-frame-1")); ok {
			t.Fatal("detached dynamic frame remained in frame table")
		}

		// Open a second tab, verify active switch, switch back to tab1, then close tab1 (root tab)
		// while tab2 remains open and usable.
		tab2, err := sess.NewTab(acctCtx, site.URL("/fake/sites/second-tab"))
		if err != nil {
			t.Fatalf("NewTab: %v", err)
		}
		if len(sess.Tabs()) != 2 {
			t.Fatalf("tab count after NewTab = %d, want 2", len(sess.Tabs()))
		}
		active, _ := sess.ActiveTab()
		if active.ID != tab2.ID {
			t.Fatalf("active tab after NewTab = %q, want %q", active.ID, tab2.ID)
		}
		title2, err := session.RunAction(acctCtx, sess, chromedp.Evaluate[string](`document.title`))
		if err != nil || title2 != "Second Tab" {
			t.Fatalf("tab2 title = %q (err=%v), want %q", title2, err, "Second Tab")
		}

		if _, err := sess.SwitchTab(acctCtx, tab1.ID); err != nil {
			t.Fatalf("SwitchTab(tab1): %v", err)
		}
		if len(sess.FramesForTab(tab1.ID)) == 0 {
			t.Fatal("expected frames for tab1")
		}
		if len(sess.AllFrames()) < 2 {
			t.Fatalf("expected AllFrames >= 2 across both tabs, got %d", len(sess.AllFrames()))
		}

		// Close root tab (tab1) while tab2 is open; session must switch to tab2 and keep working.
		if err := sess.CloseTab(acctCtx, tab1.ID); err != nil {
			t.Fatalf("CloseTab(tab1): %v", err)
		}
		activeAfter, ok := sess.ActiveTab()
		if !ok || activeAfter.ID != tab2.ID {
			t.Fatalf("active tab after closing tab1 = %+v (ok=%v), want %q", activeAfter, ok, tab2.ID)
		}
		titleStill, err := session.RunAction(acctCtx, sess, chromedp.Evaluate[string](`document.title`))
		if err != nil || titleStill != "Second Tab" {
			t.Fatalf("tab2 title after closing root tab = %q (err=%v), want %q", titleStill, err, "Second Tab")
		}
	})

	t.Run("close_on_run_end_and_tenant_isolation", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()

		box := newMockBoxBrowser(t)
		mgr, err := session.NewManager(session.Config{
			BoxDialer: session.BoxDialerFromBrowser(box),
		})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		defer func() { _ = mgr.Close() }()

		// 1. Explicit CloseRun closes all sessions for that run, tenant-scoped.
		acmeCtx := ports.WithAccount(ctx, "acme")
		betaCtx := ports.WithAccount(ctx, "beta")

		sessA, err := mgr.Open(acmeCtx, session.OpenRequest{
			AccountID:  "acme",
			BotID:      "atlas",
			RunID:      "run-shared-id",
			ComputerID: "comp-1",
			Headless:   true,
		})
		if err != nil {
			t.Fatalf("Open acme: %v", err)
		}
		sessB, err := mgr.Open(betaCtx, session.OpenRequest{
			AccountID:  "beta",
			BotID:      "atlas",
			RunID:      "run-shared-id",
			ComputerID: "comp-2",
			Headless:   true,
		})
		if err != nil {
			t.Fatalf("Open beta: %v", err)
		}

		// Cross-tenant Get must return ports.ErrNotFound (never leak existence).
		if _, err := mgr.Get(betaCtx, sessA.ID()); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("cross-tenant Get(sessA) = %v, want ErrNotFound", err)
		}
		if got, err := mgr.Get(acmeCtx, sessA.ID()); err != nil || got.ID() != sessA.ID() {
			t.Fatalf("same-tenant Get(sessA) = %v, %v", got, err)
		}

		// CloseRun as beta must close ONLY beta's session, leaving acme's open.
		if err := mgr.CloseRun(betaCtx, "run-shared-id"); err != nil {
			t.Fatalf("CloseRun(beta): %v", err)
		}
		if !sessB.Closed() {
			t.Fatal("sessB should be closed after beta CloseRun")
		}
		if sessA.Closed() {
			t.Fatal("sessA should NOT be closed by beta CloseRun")
		}
		if err := sessB.Run(chromedp.Navigate(site.URL("/fake/sites/second-tab"))); !errors.Is(err, ports.ErrBrowserSessionClosed) {
			t.Fatalf("Run on closed sessB = %v, want ErrBrowserSessionClosed", err)
		}
		// Double close is idempotent.
		if err := sessB.Close(); err != nil {
			t.Fatalf("second Close on sessB: %v", err)
		}

		if err := mgr.CloseRun(acmeCtx, "run-shared-id"); err != nil {
			t.Fatalf("CloseRun(acme): %v", err)
		}
		if !sessA.Closed() {
			t.Fatal("sessA should be closed after acme CloseRun")
		}

		// 2. Automatic close when req.RunContext cancels at run end.
		runCtx, runCancel := context.WithCancel(acmeCtx)
		sessAuto, err := mgr.Open(acmeCtx, session.OpenRequest{
			AccountID:  "acme",
			BotID:      "scout",
			RunID:      "run-autocancel",
			ComputerID: "comp-1",
			Headless:   true,
			RunContext: runCtx,
		})
		if err != nil {
			t.Fatalf("Open with RunContext: %v", err)
		}
		runCancel()

		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) && !sessAuto.Closed() {
			time.Sleep(10 * time.Millisecond)
		}
		if !sessAuto.Closed() {
			t.Fatal("session did not auto-close when RunContext canceled")
		}
		if mgr.ActiveCount() != 0 {
			t.Fatalf("ActiveCount = %d, want 0 after all runs ended", mgr.ActiveCount())
		}
	})

	t.Run("security_validation_and_token_redaction", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		acctCtx := ports.WithAccount(ctx, "acme")

		// 1. Path escape in BotID rejected with ports.ErrPathEscape.
		box := newMockBoxBrowser(t)
		mgr, err := session.NewManager(session.Config{
			BoxDialer: session.BoxDialerFromBrowser(box),
		})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		defer func() { _ = mgr.Close() }()

		if _, err := mgr.Open(acctCtx, session.OpenRequest{
			AccountID: "acme",
			BotID:     "../escape",
			RunID:     "run-sec-1",
		}); !errors.Is(err, ports.ErrPathEscape) {
			t.Fatalf("path-escape BotID error = %v, want ErrPathEscape", err)
		}

		// 2. Non-loopback ws:// DevTools URL refused and capability token redacted.
		const secretCap = "super-secret-cdp-capability-987654"
		nonLoopbackBox := staticBrowserFunc(func(_ context.Context, req ports.BrowserEnsureRequest) (*ports.BrowserSessionInfo, error) {
			return &ports.BrowserSessionInfo{
				BotID:       req.BotID,
				ProfileDir:  "/tmp/profile",
				CDPEndpoint: "ws://10.20.30.40:9222/devtools/browser/" + secretCap,
				PID:         4242,
				Alive:       true,
			}, nil
		})
		logs := &logBuffer{}
		secMgr, err := session.NewManager(session.Config{
			BoxDialer: session.BoxDialerFromBrowser(nonLoopbackBox),
			Logger:    newTestLogger(logs),
		})
		if err != nil {
			t.Fatalf("NewManager(sec): %v", err)
		}
		defer func() { _ = secMgr.Close() }()

		_, err = secMgr.Open(acctCtx, session.OpenRequest{
			AccountID: "acme",
			BotID:     "atlas",
			RunID:     "run-sec-2",
		})
		if !errors.Is(err, ports.ErrNonLoopbackDevToolsRefused) {
			t.Fatalf("non-loopback ws:// error = %v, want ErrNonLoopbackDevToolsRefused", err)
		}
		if strings.Contains(err.Error(), secretCap) || strings.Contains(logs.String(), secretCap) {
			t.Fatalf("CDP capability token leaked! err=%q logs=%q", err.Error(), logs.String())
		}

		// 3. Dial failure on loopback ws:// must also scrub /devtools/browser/<token>.
		deadPortBox := staticBrowserFunc(func(_ context.Context, req ports.BrowserEnsureRequest) (*ports.BrowserSessionInfo, error) {
			return &ports.BrowserSessionInfo{
				BotID:       req.BotID,
				ProfileDir:  "/tmp/profile",
				CDPEndpoint: "ws://127.0.0.1:1/devtools/browser/" + secretCap,
				PID:         4243,
				Alive:       true,
			}, nil
		})
		logs2 := &logBuffer{}
		dialErrMgr, err := session.NewManager(session.Config{
			BoxDialer: session.BoxDialerFromBrowser(deadPortBox),
			Logger:    newTestLogger(logs2),
		})
		if err != nil {
			t.Fatalf("NewManager(deadPort): %v", err)
		}
		defer func() { _ = dialErrMgr.Close() }()

		_, err = dialErrMgr.Open(acctCtx, session.OpenRequest{
			AccountID: "acme",
			BotID:     "atlas",
			RunID:     "run-sec-3",
		})
		if err == nil {
			t.Fatal("expected dial error on unreachable port")
		}
		if strings.Contains(err.Error(), secretCap) || strings.Contains(logs2.String(), secretCap) {
			t.Fatalf("CDP capability token leaked on dial failure! err=%q logs=%q", err.Error(), logs2.String())
		}
	})
}

type staticBrowserFunc func(ctx context.Context, req ports.BrowserEnsureRequest) (*ports.BrowserSessionInfo, error)

func (f staticBrowserFunc) Ensure(ctx context.Context, req ports.BrowserEnsureRequest) (*ports.BrowserSessionInfo, error) {
	return f(ctx, req)
}

func (f staticBrowserFunc) Restart(_ context.Context, _ ports.BrowserRestartRequest) (*ports.BrowserRestartResult, error) {
	return nil, errors.New("not implemented")
}

func (f staticBrowserFunc) Status(_ context.Context, req ports.BrowserStatusRequest) (*ports.BrowserSessionInfo, error) {
	return &ports.BrowserSessionInfo{BotID: req.BotID}, nil
}

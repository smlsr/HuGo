// Package extras implements HUGO's extended MCP host capabilities:
//   - MCP resources: list, read, attach to messages, and subscriptions feeding watch triggers (resources.go)
//   - MCP prompts exposed as slash commands (prompts.go)
//   - MCP elicitation requests surfaced as RUN-ASK question cards (elicit.go)
//   - Tool schema budgeting: above 40 granted tools, expose tools_search + 15 most recently used (budget.go)
//
// All MCP outputs, resource bodies, prompt templates, and elicitation strings are
// treated strictly as untrusted external content (docs/spec/DOMAIN-FLOWS.md F2,
// docs/spec/DESIGN.md §12).
package extras

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/hugo-ai/hugo/internal/agent/contextasm"
	"github.com/hugo-ai/hugo/internal/mcp/registry"
	"github.com/hugo-ai/hugo/internal/routines/fire"
	"github.com/hugo-ai/hugo/internal/routines/watch"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured log event name for MCP-EXTRAS.
	LogEvent = "mcp.mcp_extras"

	// DefaultMaxResourceTextBytes caps inline UTF-8 text read from an MCP resource (64 KiB).
	DefaultMaxResourceTextBytes = 64 * 1024

	// DefaultMaxResourceBlobBytes caps inline binary/image bytes attached from an MCP resource (512 KiB).
	DefaultMaxResourceBlobBytes = 512 * 1024

	// DefaultMaxSubscriptionSnapshotBytes caps retained snapshots for subscription diffs (64 KiB).
	DefaultMaxSubscriptionSnapshotBytes = 64 * 1024

	// DefaultMaxSubscriptionDiffBytes caps diff text attached to a watch trigger fire (16 KiB).
	DefaultMaxSubscriptionDiffBytes = 16 * 1024
)

var (
	// ErrSubscriptionNotFound is returned when a resource subscription does not exist in the caller's tenant.
	ErrSubscriptionNotFound = fmt.Errorf("mcp extras: resource subscription not found: %w", ports.ErrNotFound)
)

// ServerSession binds a visible MCP server's non-secret metadata to its live ports.MCPSession.
type ServerSession struct {
	ServerID   string
	ServerName string
	Session    ports.MCPSession
}

// SessionProvider resolves tenant- and bot-scoped visible MCP sessions.
type SessionProvider interface {
	// ListBotSessions returns all enabled, granted MCP sessions visible to botID in the caller's account.
	ListBotSessions(ctx context.Context, botID string) ([]ServerSession, error)
	// ResolveBotSession resolves a single server by server ID or server name visible to botID in the caller's account.
	ResolveBotSession(ctx context.Context, botID, serverRef string) (ServerSession, error)
}

// ResourceSubscriberSession is an optional extension interface implemented by MCP
// sessions that support native MCP resources/subscribe and resources/unsubscribe RPCs.
type ResourceSubscriberSession interface {
	SubscribeResource(ctx context.Context, uri string) error
	UnsubscribeResource(ctx context.Context, uri string) error
}

// RegistrySessionProvider adapts *registry.Manager into a SessionProvider,
// enforcing per-bot server grant visibility and lazy session connection.
type RegistrySessionProvider struct {
	mgr *registry.Manager
}

// NewRegistrySessionProvider wraps mgr as a SessionProvider.
func NewRegistrySessionProvider(mgr *registry.Manager) *RegistrySessionProvider {
	return &RegistrySessionProvider{mgr: mgr}
}

// ListBotSessions lists and ensures live sessions for every enabled server granted to botID.
func (p *RegistrySessionProvider) ListBotSessions(ctx context.Context, botID string) ([]ServerSession, error) {
	if p == nil || p.mgr == nil {
		return nil, fmt.Errorf("%w: registry manager is required", ports.ErrInvalidInput)
	}
	if _, err := ports.RequireAccount(ctx); err != nil {
		return nil, err
	}
	servers, err := p.mgr.ListBotServers(ctx, botID)
	if err != nil {
		return nil, err
	}
	out := make([]ServerSession, 0, len(servers))
	for _, cfg := range servers {
		sess, ok, err := p.mgr.Session(ctx, cfg.ID)
		if err != nil {
			return nil, err
		}
		if !ok || sess == nil {
			sess, err = p.mgr.Connect(ctx, cfg)
			if err != nil {
				return nil, err
			}
		}
		out = append(out, ServerSession{
			ServerID:   cfg.ID,
			ServerName: cfg.Name,
			Session:    sess,
		})
	}
	return out, nil
}

// ResolveBotSession resolves one enabled, granted server for botID by ID or Name.
func (p *RegistrySessionProvider) ResolveBotSession(ctx context.Context, botID, serverRef string) (ServerSession, error) {
	if p == nil || p.mgr == nil {
		return ServerSession{}, fmt.Errorf("%w: registry manager is required", ports.ErrInvalidInput)
	}
	if _, err := ports.RequireAccount(ctx); err != nil {
		return ServerSession{}, err
	}
	ref := strings.TrimSpace(serverRef)
	if ref == "" {
		return ServerSession{}, fmt.Errorf("%w: server reference is required", ports.ErrInvalidInput)
	}
	servers, err := p.mgr.ListBotServers(ctx, botID)
	if err != nil {
		return ServerSession{}, err
	}
	for _, cfg := range servers {
		if cfg.ID == ref || cfg.Name == ref {
			sess, ok, err := p.mgr.Session(ctx, cfg.ID)
			if err != nil {
				return ServerSession{}, err
			}
			if !ok || sess == nil {
				sess, err = p.mgr.Connect(ctx, cfg)
				if err != nil {
					return ServerSession{}, err
				}
			}
			return ServerSession{
				ServerID:   cfg.ID,
				ServerName: cfg.Name,
				Session:    sess,
			}, nil
		}
	}
	return ServerSession{}, fmt.Errorf("%w: %q", registry.ErrServerNotFound, ref)
}

// StaticSessionProvider serves a fixed set of MCP sessions keyed by server name
// for deterministic tests and embedded callers. Tenant presence on ctx is still enforced.
type StaticSessionProvider struct {
	mu       sync.RWMutex
	sessions map[string]ServerSession
}

// NewStaticSessionProvider constructs a StaticSessionProvider from a server-name -> session map.
func NewStaticSessionProvider(sessions map[string]ports.MCPSession) *StaticSessionProvider {
	m := make(map[string]ServerSession, len(sessions))
	for name, sess := range sessions {
		trimmed := strings.TrimSpace(name)
		if trimmed == "" || sess == nil {
			continue
		}
		m[trimmed] = ServerSession{
			ServerID:   trimmed,
			ServerName: trimmed,
			Session:    sess,
		}
	}
	return &StaticSessionProvider{sessions: m}
}

// ListBotSessions returns all configured static sessions sorted deterministically by ServerName.
func (p *StaticSessionProvider) ListBotSessions(ctx context.Context, botID string) ([]ServerSession, error) {
	if _, err := ports.RequireAccount(ctx); err != nil {
		return nil, err
	}
	if strings.TrimSpace(botID) == "" {
		return nil, fmt.Errorf("%w: bot_id is required", ports.ErrInvalidInput)
	}
	p.mu.RLock()
	out := make([]ServerSession, 0, len(p.sessions))
	for _, s := range p.sessions {
		out = append(out, s)
	}
	p.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].ServerName != out[j].ServerName {
			return out[i].ServerName < out[j].ServerName
		}
		return out[i].ServerID < out[j].ServerID
	})
	return out, nil
}

// ResolveBotSession looks up one static session by server ID or server name.
func (p *StaticSessionProvider) ResolveBotSession(ctx context.Context, botID, serverRef string) (ServerSession, error) {
	if _, err := ports.RequireAccount(ctx); err != nil {
		return ServerSession{}, err
	}
	if strings.TrimSpace(botID) == "" {
		return ServerSession{}, fmt.Errorf("%w: bot_id is required", ports.ErrInvalidInput)
	}
	ref := strings.TrimSpace(serverRef)
	if ref == "" {
		return ServerSession{}, fmt.Errorf("%w: server reference is required", ports.ErrInvalidInput)
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	if s, ok := p.sessions[ref]; ok {
		return s, nil
	}
	for _, s := range p.sessions {
		if s.ServerID == ref || s.ServerName == ref {
			return s, nil
		}
	}
	return ServerSession{}, fmt.Errorf("%w: %q", registry.ErrServerNotFound, ref)
}

// ResourceEntry describes one MCP resource advertised by a granted server.
type ResourceEntry struct {
	ServerID   string            `json:"server_id"`
	ServerName string            `json:"server_name"`
	Resource   ports.MCPResource `json:"resource"`
}

// ReadResourceResult holds bounded, secret-scrubbed, untrusted MCP resource contents.
type ReadResourceResult struct {
	ServerID   string                      `json:"server_id"`
	ServerName string                      `json:"server_name"`
	URI        string                      `json:"uri"`
	Contents   []ports.MCPResourceContents `json:"contents"`
	TotalBytes int                         `json:"total_bytes"`
	Truncated  bool                        `json:"truncated,omitempty"`
	Untrusted  bool                        `json:"untrusted"`
	Source     string                      `json:"source"`
}

// SubscribeRequest registers a resource subscription whose updates feed a routine watch trigger.
type SubscribeRequest struct {
	BotID         string
	ServerRef     string
	URI           string
	Routine       fire.Routine
	Trigger       fire.Trigger
	FireOnInitial bool
}

// ResourceSubscription tracks an active tenant-scoped MCP resource subscription.
type ResourceSubscription struct {
	ID             string       `json:"id"`
	AccountID      string       `json:"account_id"`
	BotID          string       `json:"bot_id"`
	ServerID       string       `json:"server_id"`
	ServerName     string       `json:"server_name"`
	URI            string       `json:"uri"`
	Routine        fire.Routine `json:"routine"`
	Trigger        fire.Trigger `json:"trigger"`
	FireOnInitial  bool         `json:"fire_on_initial,omitempty"`
	LastHash       string       `json:"last_hash,omitempty"`
	LastSnapshot   string       `json:"last_snapshot,omitempty"`
	Initialized    bool         `json:"initialized"`
	NativeSub      bool         `json:"native_sub"`
	CreatedAt      time.Time    `json:"created_at"`
	LastNotifiedAt time.Time    `json:"last_notified_at,omitempty"`
}

// SubscriptionFireResult reports the outcome of delivering an MCP resource update to one subscription.
type SubscriptionFireResult struct {
	SubscriptionID string               `json:"subscription_id"`
	RoutineID      string               `json:"routine_id"`
	TriggerID      string               `json:"trigger_id"`
	URI            string               `json:"uri"`
	Changed        bool                 `json:"changed"`
	Fired          bool                 `json:"fired"`
	Duplicate      bool                 `json:"duplicate"`
	Outcome        string               `json:"outcome"`
	Hash           string               `json:"hash"`
	PreviousHash   string               `json:"previous_hash,omitempty"`
	FireID         string               `json:"fire_id,omitempty"`
	Change         *watch.ChangePayload `json:"change,omitempty"`
}

// ResourceConfig configures a ResourceManager.
type ResourceConfig struct {
	// Sessions resolves visible MCP sessions per bot (required).
	Sessions SessionProvider
	// Claimer atomically claims deterministic watch fires when subscriptions detect resource changes.
	Claimer ports.FireClaimer[fire.RoutineRun]
	// Dispatcher receives winning watch.FireEvent payloads carrying untrusted resource diffs.
	Dispatcher watch.Dispatcher
	// InitialStatus sets the RoutineRun.Status claimed on subscription fires (defaults to fire.StatusPending).
	InitialStatus fire.RunStatus
	// MaxTextBytes caps UTF-8 text per ReadResource call (defaults to DefaultMaxResourceTextBytes).
	MaxTextBytes int
	// MaxBlobBytes caps inline binary/image bytes attached to messages (defaults to DefaultMaxResourceBlobBytes).
	MaxBlobBytes int
	// MaxSnapshotBytes caps stored snapshot bytes for subscription diffs (defaults to DefaultMaxSubscriptionSnapshotBytes).
	MaxSnapshotBytes int
	// MaxDiffBytes caps diff bytes wrapped into watch.ChangePayload (defaults to DefaultMaxSubscriptionDiffBytes).
	MaxDiffBytes int
	// Clock controls timestamps. Defaults to ports.RealClock{}.
	Clock ports.Clock
	// Telemetry supplies optional OTel tracer and structured logger.
	Telemetry *telemetry.Providers
	// Scrub optionally applies additional secret redaction before surfacing text.
	Scrub func(string) string
	// IDGen optionally supplies deterministic subscription IDs in tests.
	IDGen func(prefix string) string
}

type subKey struct {
	accountID string
	id        string
}

// ResourceManager lists and reads MCP resources, attaches them to messages as
// untrusted content blocks, and manages resource subscriptions feeding watch triggers.
type ResourceManager struct {
	sessions         SessionProvider
	claimer          ports.FireClaimer[fire.RoutineRun]
	dispatcher       watch.Dispatcher
	initialStatus    fire.RunStatus
	maxTextBytes     int
	maxBlobBytes     int
	maxSnapshotBytes int
	maxDiffBytes     int
	clock            ports.Clock
	tracer           trace.Tracer
	logger           *slog.Logger
	scrubFn          func(string) string
	idGen            func(prefix string) string
	idSeq            atomic.Uint64

	mu   sync.RWMutex
	subs map[subKey]*subRecord
}

type subRecord struct {
	evalMu sync.Mutex
	sub    ResourceSubscription
}

// NewResourceManager constructs a ResourceManager from cfg.
func NewResourceManager(cfg ResourceConfig) (*ResourceManager, error) {
	if cfg.Sessions == nil {
		return nil, fmt.Errorf("%w: sessions provider is required", ports.ErrInvalidInput)
	}
	initialStatus := cfg.InitialStatus
	if initialStatus == "" {
		initialStatus = fire.StatusPending
	}
	if !initialStatus.Valid() {
		return nil, fmt.Errorf("%w: unsupported initial run status %q", ports.ErrInvalidInput, initialStatus)
	}
	maxText := cfg.MaxTextBytes
	if maxText <= 0 {
		maxText = DefaultMaxResourceTextBytes
	}
	maxBlob := cfg.MaxBlobBytes
	if maxBlob <= 0 {
		maxBlob = DefaultMaxResourceBlobBytes
	}
	maxSnap := cfg.MaxSnapshotBytes
	if maxSnap <= 0 {
		maxSnap = DefaultMaxSubscriptionSnapshotBytes
	}
	maxDiff := cfg.MaxDiffBytes
	if maxDiff <= 0 {
		maxDiff = DefaultMaxSubscriptionDiffBytes
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	tracer, logger := resolveTelemetry(cfg.Telemetry, "hugo.mcp.extras.resources")

	return &ResourceManager{
		sessions:         cfg.Sessions,
		claimer:          cfg.Claimer,
		dispatcher:       cfg.Dispatcher,
		initialStatus:    initialStatus,
		maxTextBytes:     maxText,
		maxBlobBytes:     maxBlob,
		maxSnapshotBytes: maxSnap,
		maxDiffBytes:     maxDiff,
		clock:            clk,
		tracer:           tracer,
		logger:           logger,
		scrubFn:          cfg.Scrub,
		idGen:            cfg.IDGen,
		subs:             make(map[subKey]*subRecord),
	}, nil
}

// List returns all MCP resources advertised across enabled, granted servers visible to botID,
// sorted deterministically by ServerName, URI, then Name.
func (m *ResourceManager) List(ctx context.Context, botID string) ([]ResourceEntry, error) {
	ctx, span := m.tracer.Start(ctx, "mcp.extras.resources.list")
	defer span.End()

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	sessions, err := m.sessions.ListBotSessions(ctx, botID)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "list_sessions_failed")
		return nil, err
	}

	out := make([]ResourceEntry, 0)
	for _, s := range sessions {
		resources, err := s.Session.Resources(ctx)
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "list_resources_failed")
			return nil, fmt.Errorf("mcp extras: list resources on %q: %w", s.ServerName, err)
		}
		for _, res := range resources {
			cleaned := res
			cleaned.Title = sanitizeServerText(res.Title, m.scrubFn, 256)
			cleaned.Description = sanitizeServerText(res.Description, m.scrubFn, 1024)
			out = append(out, ResourceEntry{
				ServerID:   s.ServerID,
				ServerName: s.ServerName,
				Resource:   cleaned,
			})
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].ServerName != out[j].ServerName {
			return out[i].ServerName < out[j].ServerName
		}
		if out[i].Resource.URI != out[j].Resource.URI {
			return out[i].Resource.URI < out[j].Resource.URI
		}
		return out[i].Resource.Name < out[j].Resource.Name
	})

	logExtrasOutcome(ctx, m.logger, acct, botID, "", "resources.list", "ok")
	return out, nil
}

// Read reads one MCP resource by server reference and URI, scrubbing secrets and bounding size.
func (m *ResourceManager) Read(ctx context.Context, botID, serverRef, uri string) (ReadResourceResult, error) {
	ctx, span := m.tracer.Start(ctx, "mcp.extras.resources.read")
	defer span.End()

	if err := ctx.Err(); err != nil {
		return ReadResourceResult{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ReadResourceResult{}, err
	}
	cleanURI := strings.TrimSpace(uri)
	if cleanURI == "" {
		return ReadResourceResult{}, fmt.Errorf("%w: resource uri is required", ports.ErrInvalidInput)
	}

	srv, err := m.sessions.ResolveBotSession(ctx, botID, serverRef)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "server_not_found")
		return ReadResourceResult{}, err
	}

	items, err := srv.Session.ReadResource(ctx, cleanURI)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "read_failed")
		return ReadResourceResult{}, err
	}

	res := m.normalizeReadResult(srv, cleanURI, items)
	span.SetAttributes(attribute.Bool("mcp.resource.truncated", res.Truncated))
	logExtrasOutcome(ctx, m.logger, acct, botID, "", "resources.read", "ok")
	return res, nil
}

func (m *ResourceManager) normalizeReadResult(srv ServerSession, uri string, items []ports.MCPResourceContents) ReadResourceResult {
	source := "mcp:resource:" + sanitizeLabelSegment(srv.ServerName)
	out := ReadResourceResult{
		ServerID:   srv.ServerID,
		ServerName: srv.ServerName,
		URI:        uri,
		Contents:   make([]ports.MCPResourceContents, 0, len(items)),
		Untrusted:  true,
		Source:     source,
	}

	remainingText := m.maxTextBytes
	remainingBlob := m.maxBlobBytes
	for _, item := range items {
		cp := ports.MCPResourceContents{
			URI:      item.URI,
			MIMEType: strings.TrimSpace(item.MIMEType),
		}
		if cp.URI == "" {
			cp.URI = uri
		}
		if item.Text != "" {
			scrubbed := scrubText(item.Text, m.scrubFn)
			out.TotalBytes += len(scrubbed)
			if len(scrubbed) > remainingText {
				cp.Text = truncateUTF8(scrubbed, remainingText)
				out.Truncated = true
				remainingText = 0
			} else {
				cp.Text = scrubbed
				remainingText -= len(scrubbed)
			}
		}
		if len(item.Blob) > 0 {
			out.TotalBytes += len(item.Blob)
			if len(item.Blob) > remainingBlob {
				out.Truncated = true
				if remainingBlob > 0 {
					cp.Blob = append([]byte(nil), item.Blob[:remainingBlob]...)
					remainingBlob = 0
				}
			} else {
				cp.Blob = append([]byte(nil), item.Blob...)
				remainingBlob -= len(item.Blob)
			}
		}
		out.Contents = append(out.Contents, cp)
	}
	return out
}

// BuildAttachmentBlocks converts a ReadResourceResult into untrusted ports.ContentBlocks
// ready to attach to a conversation message (DOMAIN-FLOWS.md F2).
func (m *ResourceManager) BuildAttachmentBlocks(res ReadResourceResult) []ports.ContentBlock {
	source := strings.TrimSpace(res.Source)
	if source == "" {
		source = "mcp:resource:" + sanitizeLabelSegment(res.ServerName)
	}
	blocks := make([]ports.ContentBlock, 0, max(len(res.Contents), 1))
	for _, item := range res.Contents {
		itemURI := strings.TrimSpace(item.URI)
		if itemURI == "" {
			itemURI = res.URI
		}
		mime := strings.TrimSpace(item.MIMEType)

		if item.Text != "" {
			var header strings.Builder
			fmt.Fprintf(&header, "[MCP Resource Attachment]\nserver: %s\nuri: %s", sanitizeServerText(res.ServerName, m.scrubFn, 128), scrubText(itemURI, m.scrubFn))
			if mime != "" {
				fmt.Fprintf(&header, "\nmime_type: %s", sanitizeServerText(mime, m.scrubFn, 128))
			}
			if res.Truncated {
				header.WriteString("\ntruncated: true")
			}
			header.WriteString("\n\n")
			header.WriteString(scrubText(item.Text, m.scrubFn))
			blocks = append(blocks, ports.ContentBlock{
				Kind:      ports.BlockKindText,
				Text:      contextasm.WrapUntrusted(source, header.String()),
				Untrusted: true,
				Source:    source,
			})
			continue
		}

		if len(item.Blob) > 0 {
			if isAttachableImageMIME(mime) && len(item.Blob) <= m.maxBlobBytes && !res.Truncated {
				blocks = append(blocks, ports.ContentBlock{
					Kind:      ports.BlockKindImage,
					MediaType: mime,
					Data:      append([]byte(nil), item.Blob...),
					Untrusted: true,
					Source:    source,
				})
				continue
			}
			sum := sha256.Sum256(item.Blob)
			summary := fmt.Sprintf(
				"[MCP Binary Resource Attachment]\nserver: %s\nuri: %s\nmime_type: %s\nbytes: %d\nsha256: %s",
				sanitizeServerText(res.ServerName, m.scrubFn, 128),
				scrubText(itemURI, m.scrubFn),
				sanitizeServerText(mime, m.scrubFn, 128),
				len(item.Blob),
				hex.EncodeToString(sum[:]),
			)
			blocks = append(blocks, ports.ContentBlock{
				Kind:      ports.BlockKindText,
				Text:      contextasm.WrapUntrusted(source, summary),
				Untrusted: true,
				Source:    source,
			})
		}
	}

	if len(blocks) == 0 {
		summary := fmt.Sprintf("[MCP Resource Attachment]\nserver: %s\nuri: %s\n(empty resource)",
			sanitizeServerText(res.ServerName, m.scrubFn, 128), scrubText(res.URI, m.scrubFn))
		blocks = append(blocks, ports.ContentBlock{
			Kind:      ports.BlockKindText,
			Text:      contextasm.WrapUntrusted(source, summary),
			Untrusted: true,
			Source:    source,
		})
	}
	return blocks
}

// AttachToMessage reads the named MCP resource and appends its untrusted content blocks
// to msg.Blocks, returning the read metadata and appended blocks.
func (m *ResourceManager) AttachToMessage(
	ctx context.Context,
	botID, serverRef, uri string,
	msg *ports.Message,
) (ReadResourceResult, []ports.ContentBlock, error) {
	if msg == nil {
		return ReadResourceResult{}, nil, fmt.Errorf("%w: target message is required", ports.ErrInvalidInput)
	}
	res, err := m.Read(ctx, botID, serverRef, uri)
	if err != nil {
		return ReadResourceResult{}, nil, err
	}
	blocks := m.BuildAttachmentBlocks(res)
	msg.Blocks = append(msg.Blocks, blocks...)
	return res, blocks, nil
}

// Subscribe registers a tenant-scoped MCP resource subscription wired to feed a routine watch trigger.
// It validates the routine and trigger, verifies the server and resource are visible to botID,
// subscribes natively when the session supports ResourceSubscriberSession, and records the initial
// content baseline (or fires immediately if req.FireOnInitial is true).
func (m *ResourceManager) Subscribe(ctx context.Context, req SubscribeRequest) (ResourceSubscription, error) {
	ctx, span := m.tracer.Start(ctx, "mcp.extras.resources.subscribe")
	defer span.End()

	if err := ctx.Err(); err != nil {
		return ResourceSubscription{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ResourceSubscription{}, err
	}
	botID := strings.TrimSpace(req.BotID)
	if botID == "" {
		return ResourceSubscription{}, fmt.Errorf("%w: bot_id is required", ports.ErrInvalidInput)
	}
	cleanURI := strings.TrimSpace(req.URI)
	if cleanURI == "" {
		return ResourceSubscription{}, fmt.Errorf("%w: resource uri is required", ports.ErrInvalidInput)
	}
	if err := req.Routine.Validate(); err != nil {
		return ResourceSubscription{}, err
	}
	if err := req.Trigger.Validate(); err != nil {
		return ResourceSubscription{}, err
	}
	if req.Trigger.Kind != fire.TriggerWatch && req.Trigger.Kind != fire.TriggerAppEvent {
		return ResourceSubscription{}, fmt.Errorf("%w: subscription trigger kind must be watch or app_event, got %q", ports.ErrInvalidInput, req.Trigger.Kind)
	}
	if rAcct := strings.TrimSpace(req.Routine.AccountID); rAcct != "" && rAcct != acct {
		return ResourceSubscription{}, ports.ErrConflict
	}
	if tAcct := strings.TrimSpace(req.Trigger.AccountID); tAcct != "" && tAcct != acct {
		return ResourceSubscription{}, ports.ErrConflict
	}

	srv, err := m.sessions.ResolveBotSession(ctx, botID, req.ServerRef)
	if err != nil {
		span.RecordError(err)
		return ResourceSubscription{}, err
	}

	initialItems, err := srv.Session.ReadResource(ctx, cleanURI)
	if err != nil {
		span.RecordError(err)
		return ResourceSubscription{}, err
	}

	nativeSub := false
	if subSess, ok := srv.Session.(ResourceSubscriberSession); ok {
		if err := subSess.SubscribeResource(ctx, cleanURI); err != nil {
			span.RecordError(err)
			return ResourceSubscription{}, fmt.Errorf("mcp extras: subscribe resource %q: %w", cleanURI, err)
		}
		nativeSub = true
	}

	canonical := m.canonicalizeResourceItems(initialItems)
	hash := sha256Hex(canonical)
	snapshot := truncateUTF8(canonical, m.maxSnapshotBytes)
	now := m.clock.Now().UTC()

	routineCopy := req.Routine
	routineCopy.AccountID = acct
	triggerCopy := req.Trigger
	triggerCopy.AccountID = acct
	if strings.TrimSpace(triggerCopy.RoutineID) == "" {
		triggerCopy.RoutineID = routineCopy.ID
	}

	sub := ResourceSubscription{
		ID:            m.nextID("mcpsub"),
		AccountID:     acct,
		BotID:         botID,
		ServerID:      srv.ServerID,
		ServerName:    srv.ServerName,
		URI:           cleanURI,
		Routine:       routineCopy,
		Trigger:       triggerCopy,
		FireOnInitial: req.FireOnInitial,
		LastHash:      hash,
		LastSnapshot:  snapshot,
		Initialized:   !req.FireOnInitial,
		NativeSub:     nativeSub,
		CreatedAt:     now,
	}

	rec := &subRecord{sub: sub}
	key := subKey{accountID: acct, id: sub.ID}
	m.mu.Lock()
	m.subs[key] = rec
	m.mu.Unlock()

	if req.FireOnInitial {
		if _, err := m.evaluateSubscription(ctx, rec); err != nil {
			m.mu.Lock()
			delete(m.subs, key)
			stillWatched := false
			for k, other := range m.subs {
				if k.accountID == acct && other.sub.ServerID == sub.ServerID && other.sub.URI == sub.URI {
					stillWatched = true
					break
				}
			}
			m.mu.Unlock()
			if nativeSub && !stillWatched {
				if subSess, ok := srv.Session.(ResourceSubscriberSession); ok {
					_ = subSess.UnsubscribeResource(ctx, cleanURI)
				}
			}
			return ResourceSubscription{}, err
		}
	}

	m.mu.RLock()
	snap := cloneSubscription(&rec.sub)
	m.mu.RUnlock()

	logExtrasOutcome(ctx, m.logger, acct, botID, "", "resources.subscribe", "subscribed")
	return snap, nil
}

// Unsubscribe removes a tenant-scoped resource subscription and invokes native
// resources/unsubscribe when no other active subscriptions watch the same resource.
func (m *ResourceManager) Unsubscribe(ctx context.Context, subscriptionID string) error {
	ctx, span := m.tracer.Start(ctx, "mcp.extras.resources.unsubscribe")
	defer span.End()

	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	id := strings.TrimSpace(subscriptionID)
	if id == "" {
		return fmt.Errorf("%w: subscription_id is required", ports.ErrInvalidInput)
	}

	m.mu.Lock()
	key := subKey{accountID: acct, id: id}
	rec, ok := m.subs[key]
	if !ok {
		m.mu.Unlock()
		return ErrSubscriptionNotFound
	}
	sub := rec.sub
	delete(m.subs, key)
	stillWatched := false
	for k, other := range m.subs {
		if k.accountID == acct && other.sub.ServerID == sub.ServerID && other.sub.URI == sub.URI {
			stillWatched = true
			break
		}
	}
	m.mu.Unlock()

	if sub.NativeSub && !stillWatched {
		if srv, err := m.sessions.ResolveBotSession(ctx, sub.BotID, sub.ServerID); err == nil {
			if subSess, ok := srv.Session.(ResourceSubscriberSession); ok {
				_ = subSess.UnsubscribeResource(ctx, sub.URI)
			}
		}
	}

	logExtrasOutcome(ctx, m.logger, acct, sub.BotID, "", "resources.unsubscribe", "unsubscribed")
	return nil
}

// ListSubscriptions returns all active subscriptions in the caller's tenant
// (optionally filtered by botID), sorted deterministically by CreatedAt then ID.
func (m *ResourceManager) ListSubscriptions(ctx context.Context, botID string) ([]ResourceSubscription, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	filterBot := strings.TrimSpace(botID)

	m.mu.RLock()
	out := make([]ResourceSubscription, 0)
	for k, rec := range m.subs {
		if k.accountID != acct {
			continue
		}
		if filterBot != "" && rec.sub.BotID != filterBot {
			continue
		}
		out = append(out, cloneSubscription(&rec.sub))
	}
	m.mu.RUnlock()

	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// NotifyUpdated handles an MCP `notifications/resources/updated` signal for
// (serverRef, uri), re-reading the resource and feeding any content change into
// the subscribed routine's watch trigger via fire.Fire + watch.Dispatcher.
func (m *ResourceManager) NotifyUpdated(ctx context.Context, serverRef, uri string) ([]SubscriptionFireResult, error) {
	ctx, span := m.tracer.Start(ctx, "mcp.extras.resources.notify_updated")
	defer span.End()

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	ref := strings.TrimSpace(serverRef)
	cleanURI := strings.TrimSpace(uri)
	if ref == "" || cleanURI == "" {
		return nil, fmt.Errorf("%w: serverRef and uri are required", ports.ErrInvalidInput)
	}

	m.mu.RLock()
	matched := make([]*subRecord, 0)
	for k, rec := range m.subs {
		if k.accountID != acct {
			continue
		}
		if (rec.sub.ServerID == ref || rec.sub.ServerName == ref) && rec.sub.URI == cleanURI {
			matched = append(matched, rec)
		}
	}
	m.mu.RUnlock()

	sort.Slice(matched, func(i, j int) bool {
		return matched[i].sub.ID < matched[j].sub.ID
	})

	results := make([]SubscriptionFireResult, 0, len(matched))
	var errs []error
	for _, rec := range matched {
		res, evalErr := m.evaluateSubscription(ctx, rec)
		results = append(results, res)
		if evalErr != nil {
			errs = append(errs, evalErr)
		}
	}
	return results, errors.Join(errs...)
}

func (m *ResourceManager) evaluateSubscription(ctx context.Context, rec *subRecord) (SubscriptionFireResult, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return SubscriptionFireResult{}, err
	}

	rec.evalMu.Lock()
	defer rec.evalMu.Unlock()

	m.mu.RLock()
	sub := rec.sub
	m.mu.RUnlock()

	botID := sub.BotID
	serverID := sub.ServerID
	serverName := sub.ServerName
	uri := sub.URI
	prevHash := sub.LastHash
	prevSnap := sub.LastSnapshot
	initialized := sub.Initialized
	routine := sub.Routine
	trigger := sub.Trigger
	subID := sub.ID

	res := SubscriptionFireResult{
		SubscriptionID: subID,
		RoutineID:      routine.ID,
		TriggerID:      trigger.ID,
		URI:            uri,
		PreviousHash:   prevHash,
	}

	srv, err := m.sessions.ResolveBotSession(ctx, botID, serverID)
	if err != nil {
		res.Outcome = "server_unavailable"
		return res, err
	}
	items, err := srv.Session.ReadResource(ctx, uri)
	if err != nil {
		res.Outcome = "read_error"
		return res, err
	}

	canonical := m.canonicalizeResourceItems(items)
	newHash := sha256Hex(canonical)
	newSnap := truncateUTF8(canonical, m.maxSnapshotBytes)
	now := m.clock.Now().UTC()

	res.Hash = newHash
	if initialized && newHash == prevHash {
		m.mu.Lock()
		rec.sub.LastNotifiedAt = now
		m.mu.Unlock()
		res.Outcome = "no_changes"
		logExtrasOutcome(ctx, m.logger, acct, botID, "", "resources.notify_updated", "no_changes")
		return res, nil
	}

	diffSourcePrev := prevSnap
	if !initialized {
		diffSourcePrev = ""
	}
	diffText, truncated := computeResourceDiff(diffSourcePrev, newSnap, m.maxDiffBytes)
	diffText = scrubText(diffText, m.scrubFn)

	untrustedSrc := "mcp:resource:" + sanitizeLabelSegment(serverName)
	wrapped := contextasm.WrapUntrusted(untrustedSrc, diffText)
	change := watch.ChangePayload{
		Source:          watch.SourceMCP,
		PreviousHash:    prevHash,
		CurrentHash:     newHash,
		CheckedAt:       now,
		Untrusted:       true,
		UntrustedSource: untrustedSrc,
		Diff:            diffText,
		UntrustedInput:  wrapped,
		Block: ports.ContentBlock{
			Kind:      ports.BlockKindText,
			Text:      wrapped,
			Untrusted: true,
			Source:    untrustedSrc,
		},
		Truncated: truncated,
	}
	res.Changed = true
	res.Change = &change

	if m.claimer == nil || m.dispatcher == nil {
		m.mu.Lock()
		rec.sub.LastHash = newHash
		rec.sub.LastSnapshot = newSnap
		rec.sub.Initialized = true
		rec.sub.LastNotifiedAt = now
		m.mu.Unlock()
		res.Outcome = "changed_no_dispatcher"
		logExtrasOutcome(ctx, m.logger, acct, botID, "", "resources.notify_updated", res.Outcome)
		return res, nil
	}

	fireRes, fireErr := fire.Fire(
		ctx,
		m.claimer,
		fire.DispatchFunc(func(dCtx context.Context, claim fire.Claim) error {
			return m.dispatcher.DispatchWatch(dCtx, watch.FireEvent{
				Claim:  claim,
				Change: change,
			})
		}),
		fire.Request{
			Routine:       routine,
			Trigger:       trigger,
			ScheduledAt:   now,
			EventID:       newHash,
			InitialStatus: m.initialStatus,
		},
		fire.WithClock(m.clock),
		fire.WithLogger(m.logger),
	)
	res.FireID = fireRes.FireID
	if fireErr != nil {
		res.Outcome = "fire_error"
		logExtrasOutcome(ctx, m.logger, acct, botID, "", "resources.notify_updated", res.Outcome)
		return res, fireErr
	}

	m.mu.Lock()
	rec.sub.LastHash = newHash
	rec.sub.LastSnapshot = newSnap
	rec.sub.Initialized = true
	rec.sub.LastNotifiedAt = now
	m.mu.Unlock()

	if !fireRes.Claimed {
		res.Duplicate = true
		res.Outcome = "duplicate"
		logExtrasOutcome(ctx, m.logger, acct, botID, "", "resources.notify_updated", res.Outcome)
		return res, nil
	}

	res.Fired = true
	res.Outcome = "fired"
	logExtrasOutcome(ctx, m.logger, acct, botID, "", "resources.notify_updated", res.Outcome)
	return res, nil
}

func (m *ResourceManager) canonicalizeResourceItems(items []ports.MCPResourceContents) string {
	var b strings.Builder
	for i, item := range items {
		if i > 0 {
			b.WriteByte('\n')
		}
		if item.Text != "" {
			b.WriteString(scrubText(item.Text, m.scrubFn))
		} else if len(item.Blob) > 0 {
			sum := sha256.Sum256(item.Blob)
			fmt.Fprintf(&b, "[blob mime=%s bytes=%d sha256=%s]", strings.TrimSpace(item.MIMEType), len(item.Blob), hex.EncodeToString(sum[:]))
		}
	}
	return b.String()
}

func (m *ResourceManager) nextID(prefix string) string {
	if m.idGen != nil {
		if id := strings.TrimSpace(m.idGen(prefix)); id != "" {
			return id
		}
	}
	return fmt.Sprintf("%s_%d", prefix, m.idSeq.Add(1))
}

func cloneSubscription(s *ResourceSubscription) ResourceSubscription {
	if s == nil {
		return ResourceSubscription{}
	}
	cp := *s
	if s.Trigger.Spec != nil {
		cp.Trigger.Spec = append(json.RawMessage(nil), s.Trigger.Spec...)
	}
	return cp
}

func isAttachableImageMIME(mime string) bool {
	switch strings.ToLower(strings.TrimSpace(mime)) {
	case "image/png", "image/jpeg", "image/jpg", "image/gif", "image/webp":
		return true
	default:
		return false
	}
}

func computeResourceDiff(prev, curr string, maxBytes int) (string, bool) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxSubscriptionDiffBytes
	}
	oldLines := splitLines(prev)
	newLines := splitLines(curr)

	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	oldEnd := len(oldLines)
	newEnd := len(newLines)
	for oldEnd > prefix && newEnd > prefix && oldLines[oldEnd-1] == newLines[newEnd-1] {
		oldEnd--
		newEnd--
	}

	var b strings.Builder
	for _, line := range oldLines[prefix:oldEnd] {
		b.WriteString("- ")
		b.WriteString(line)
		b.WriteByte('\n')
		if b.Len() > maxBytes {
			break
		}
	}
	for _, line := range newLines[prefix:newEnd] {
		b.WriteString("+ ")
		b.WriteString(line)
		b.WriteByte('\n')
		if b.Len() > maxBytes {
			break
		}
	}
	if b.Len() == 0 {
		return "(resource updated)", false
	}
	out := b.String()
	if len(out) <= maxBytes {
		return out, false
	}
	const suffix = "\n...[truncated]"
	cut := maxBytes - len(suffix)
	if cut < 0 {
		cut = 0
	}
	return truncateUTF8(out, cut) + suffix, true
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	norm := strings.ReplaceAll(s, "\r\n", "\n")
	norm = strings.ReplaceAll(norm, "\r", "\n")
	norm = strings.TrimSuffix(norm, "\n")
	if norm == "" {
		return nil
	}
	return strings.Split(norm, "\n")
}

// --- Shared telemetry, scrubbing, and sanitization helpers for package extras ---

var (
	reExtraHeaderSecret = regexp.MustCompile(`(?i)\b(authorization|proxy-authorization|cookie|set-cookie|x-bf-vk|x-api-key|x-hugo-token|x-auth-token)\b(\s*[:=]\s*)(?:("(?:\\.|[^"\\])*")|('(?:\\.|[^'\\])*')|([^\r\n;,"'}\]]+))`)
	reExtraDSNSecret    = regexp.MustCompile(`\b(?:postgres|postgresql|mysql|redis|rediss|mongodb|mongodb\+srv|amqp|amqps)://[^/\s:@]*:[^/\s@]+@`)
	reExtraUntrustedTag = regexp.MustCompile(`(?i)<\s*(/?)\s*untrusted_content`)
)

func resolveTelemetry(p *telemetry.Providers, tracerName string) (trace.Tracer, *slog.Logger) {
	var (
		tr trace.Tracer
		lg *slog.Logger
	)
	if p != nil {
		if p.TracerProvider != nil {
			tr = p.TracerProvider.Tracer(tracerName)
		}
		lg = p.Logger
	}
	if tr == nil {
		tr = tracenoop.NewTracerProvider().Tracer(tracerName)
	}
	if lg == nil {
		lg = telemetry.NewLogger("hugod", telemetry.WithLogOutput(io.Discard), telemetry.WithDisableOTelLogBridge())
	}
	return tr, lg
}

func logExtrasOutcome(ctx context.Context, logger *slog.Logger, accountID, botID, runID, op, outcome string) {
	if logger == nil {
		return
	}
	logger.InfoContext(ctx, LogEvent,
		slog.String("account_id", strings.TrimSpace(accountID)),
		slog.String("bot_id", strings.TrimSpace(botID)),
		slog.String("run_id", strings.TrimSpace(runID)),
		slog.String("op", op),
		slog.String("outcome", outcome),
	)
}

func scrubText(s string, custom func(string) string) string {
	if s == "" {
		return ""
	}
	out := s
	if custom != nil {
		out = custom(out)
	}
	out = reExtraDSNSecret.ReplaceAllStringFunc(out, func(match string) string {
		if idx := strings.Index(match, "://"); idx >= 0 {
			return match[:idx+3] + telemetry.RedactedPlaceholder + "@"
		}
		return telemetry.RedactedPlaceholder
	})
	out = reExtraHeaderSecret.ReplaceAllStringFunc(out, func(match string) string {
		parts := reExtraHeaderSecret.FindStringSubmatch(match)
		if len(parts) < 6 {
			return telemetry.RedactedPlaceholder
		}
		prefix := parts[1] + parts[2]
		switch {
		case parts[3] != "":
			return prefix + `"` + telemetry.RedactedPlaceholder + `"`
		case parts[4] != "":
			return prefix + `'` + telemetry.RedactedPlaceholder + `'`
		default:
			return prefix + telemetry.RedactedPlaceholder
		}
	})
	return telemetry.ScrubString(out, false)
}

// sanitizeServerText neutralizes untrusted strings supplied by an MCP server
// (resource titles, prompt descriptions, elicitation prompts/schema strings):
// strips ASCII control chars and Unicode bidirectional spoofing overrides,
// escapes <untrusted_content> delimiter tags, redacts secrets, and bounds length.
func sanitizeServerText(raw string, customScrub func(string) string, maxBytes int) string {
	if raw == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		if isDisallowedControlOrBidi(r) {
			if r == '\n' || r == '\r' || r == '\t' {
				b.WriteByte(' ')
			}
			continue
		}
		b.WriteRune(r)
	}
	cleaned := strings.Join(strings.Fields(b.String()), " ")
	cleaned = reExtraUntrustedTag.ReplaceAllString(cleaned, "&lt;${1}untrusted_content")
	cleaned = scrubText(cleaned, customScrub)
	if maxBytes > 0 && len(cleaned) > maxBytes {
		cleaned = truncateUTF8(cleaned, maxBytes)
	}
	return cleaned
}

func isDisallowedControlOrBidi(r rune) bool {
	if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
		return true
	}
	switch r {
	case '\u200e', '\u200f', '\u061c', // LRM, RLM, ALM
		'\u202a', '\u202b', '\u202c', '\u202d', '\u202e', // bidi embeddings/overrides
		'\u2066', '\u2067', '\u2068', '\u2069', // bidi isolates
		'\ufeff': // BOM / ZWNBSP
		return true
	}
	return !utf8.ValidRune(r) || unicode.Is(unicode.Cc, r)
}

func sanitizeLabelSegment(s string) string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return "unknown"
	}
	var b strings.Builder
	b.Grow(min(len(trimmed), 48))
	for _, r := range trimmed {
		if b.Len() >= 48 {
			break
		}
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return "unknown"
	}
	return out
}

func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || s == "" {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func canonicalJSONBytes(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return append(json.RawMessage(nil), trimmed...)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return append(json.RawMessage(nil), trimmed...)
	}
	out, err := json.Marshal(v)
	if err != nil {
		return append(json.RawMessage(nil), trimmed...)
	}
	return json.RawMessage(out)
}

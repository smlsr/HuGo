// Package extract implements HUGO's policy-gated, audit-first browser
// structured extraction (`browser_extract`), on-demand screenshot capture
// (`browser_screenshot`), workspace-confined file upload and download
// (`browser_upload`, `browser_download`), and tab management (`browser_tabs`)
// tools over HUGO's accessibility snapshot and CR-007 multi-backend browser
// stack (docs/spec/DESIGN.md §10.1, §10.4, §15; docs/spec/DOMAIN-FLOWS.md F2,
// F6, F15; ticket BRW-EXTRACT).
//
// Invariants:
//   - `browser_extract` reads strictly from normalized, sensitive-masked
//     accessibility snapshots with zero model calls and never exposes raw HTML
//     or sensitive field values.
//   - `browser_screenshot` enforces CR-007 `snapshot_first`, `screenshot_mode`,
//     and the context image cap (default 3) and rejects non-image/HTML payloads.
//   - `browser_upload` and `browser_download` strictly confine paths inside the
//     bot's workspace root via `os.OpenRoot` + symlink checks, refusing
//     traversal, symlink escapes, NUL/control characters, and paths outside the
//     workspace with `ports.ErrPathEscape` before any browser dispatch.
//   - Every operation enforces fail-closed `policy.Decide` + pre-dispatch audit,
//     taints the active run via `internal/policy/taint`, and emits secret-free
//     `brw.brw_extract` logs and OTel `hugo.tool.calls` / `hugo.policy.decisions`
//     metrics with zero entity IDs in metric attributes.
package extract

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/netip"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/dom"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/browser/actions"
	"github.com/hugo-ai/hugo/internal/browser/session"
	"github.com/hugo-ai/hugo/internal/browser/snapshot"
	policyengine "github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// ToolBrowserExtract extracts structured rows from an accessibility table or list.
	ToolBrowserExtract = "browser_extract"
	// ToolBrowserScreenshot captures an on-demand screenshot subject to CR-007 policy caps.
	ToolBrowserScreenshot = "browser_screenshot"
	// ToolBrowserUpload attaches workspace-confined files to a live file input ref.
	ToolBrowserUpload = "browser_upload"
	// ToolBrowserDownload triggers and saves a file download inside the bot workspace.
	ToolBrowserDownload = "browser_download"
	// ToolBrowserTabs lists or manages visible/consented browser tabs.
	ToolBrowserTabs = "browser_tabs"

	extractLogEvent    = "brw.brw_extract"
	defaultServiceName = "hugod"
	tracerName         = "github.com/hugo-ai/hugo/internal/browser/extract"

	// DefaultDownloadsSubdir is the workspace-relative directory where downloads
	// land when no explicit dest_path is supplied.
	DefaultDownloadsSubdir = "downloads"
	// DefaultMaxExtractRows bounds rows returned by a single browser_extract call.
	DefaultMaxExtractRows = 10000
	// DefaultMaxSchemaFields bounds fields declared in a browser_extract schema.
	DefaultMaxSchemaFields = 64
	// DefaultMaxScreenshotBytes caps accepted screenshot payload size (10 MiB).
	DefaultMaxScreenshotBytes = 10 * 1024 * 1024
	// DefaultMaxDownloadBytes caps accepted downloaded file size (100 MiB).
	DefaultMaxDownloadBytes = 100 * 1024 * 1024

	defaultOpTimeout = 30 * time.Second
)

var (
	// ErrPolicyDenied aliases actions.ErrPolicyDenied for fail-closed policy denials.
	ErrPolicyDenied = actions.ErrPolicyDenied
	// ErrApprovalDenied aliases actions.ErrApprovalDenied when human approval is missing or denied.
	ErrApprovalDenied = actions.ErrApprovalDenied
	// ErrAuditUnavailable aliases actions.ErrAuditUnavailable when pre-dispatch audit fails or is nil.
	ErrAuditUnavailable = actions.ErrAuditUnavailable
	// ErrPathEscape aliases ports.ErrPathEscape for paths escaping the bot workspace.
	ErrPathEscape = ports.ErrPathEscape
	// ErrStaleRef aliases snapshot.ErrStaleRef for stale or unknown element refs.
	ErrStaleRef = snapshot.ErrStaleRef
	// ErrSiteBlocked aliases ports.ErrSiteBlocked for non-overridable sensitive-site blocks.
	ErrSiteBlocked = ports.ErrSiteBlocked
	// ErrNoBrowserTarget aliases actions.ErrNoBrowserTarget when no browser handle is available.
	ErrNoBrowserTarget = actions.ErrNoBrowserTarget
	// ErrScreenshotDisabled aliases snapshot.ErrScreenshotDisabled.
	ErrScreenshotDisabled = snapshot.ErrScreenshotDisabled
	// ErrScreenshotBudgetExceeded aliases snapshot.ErrScreenshotBudgetExceeded.
	ErrScreenshotBudgetExceeded = snapshot.ErrScreenshotBudgetExceeded
	// ErrSnapshotFirstRequired aliases snapshot.ErrSnapshotFirstRequired.
	ErrSnapshotFirstRequired = snapshot.ErrSnapshotFirstRequired
	// ErrTabNotFound aliases session.ErrTabNotFound.
	ErrTabNotFound = session.ErrTabNotFound
	// ErrLastTab aliases session.ErrLastTab.
	ErrLastTab = session.ErrLastTab
	// ErrInvalidSchema indicates an empty or malformed browser_extract schema.
	ErrInvalidSchema = fmt.Errorf("%w: invalid extract schema", ports.ErrInvalidInput)
	// ErrWorkspaceNotConfigured indicates browser_upload or browser_download was called without a workspace root.
	ErrWorkspaceNotConfigured = fmt.Errorf("%w: workspace root is not configured", ports.ErrPathEscape)
)

// Config configures a browser extract Service.
//
// Policy and Audit are strictly fail-closed: leaving Policy nil causes every
// operation to fail with ErrPolicyDenied, and leaving Audit nil causes every
// operation to fail with ErrAuditUnavailable before touching any browser or file.
type Config struct {
	// Actions optionally shares an existing actions.Service (reusing its Snapshots).
	Actions *actions.Service
	// Snapshots optionally overrides the snapshot.Service (defaults to Actions.Snapshots() or a fresh service).
	Snapshots *snapshot.Service
	// Policy evaluates F2 policy decisions before dispatch (required, fail-closed).
	Policy ports.Policy
	// Approvals awaits human consent when Policy returns ask.
	Approvals ports.Approvals
	// Audit writes a pre-dispatch audit row before any browser or workspace side effect (required, fail-closed).
	Audit actions.AuditRecorder
	// Router resolves CR-007 multi-backend routing decisions when a session is not pre-supplied.
	Router ports.BrowserRouter
	// Backends supplies registered ports.BrowserBackend instances for router-selected session opening.
	Backends map[ports.BrowserBackendKind]ports.BrowserBackend
	// SessionOpener optionally overrides opening a router-selected BrowserSession.
	SessionOpener actions.SessionOpener
	// Scrubber redacts known runtime secrets from extracted text and error messages.
	Scrubber ports.SecretScrubber
	// TaintTracker records untrusted browser taint on the active run.
	TaintTracker *taint.Tracker
	// WorkspaceRoot is the canonical directory confining browser_upload and browser_download.
	WorkspaceRoot string
	// DownloadStagingDir optionally names a trusted temporary download staging
	// directory from which completed browser downloads may be moved into WorkspaceRoot.
	DownloadStagingDir string
	// MaxExtractRows bounds rows returned by browser_extract (default DefaultMaxExtractRows).
	MaxExtractRows int
	// MaxScreenshotBytes bounds screenshot bytes accepted (default DefaultMaxScreenshotBytes).
	MaxScreenshotBytes int
	// MaxDownloadBytes bounds downloaded file size accepted (default DefaultMaxDownloadBytes).
	MaxDownloadBytes int64
	// OpTimeout bounds per-operation backend calls (default 30s).
	OpTimeout time.Duration
	// Clock overrides time.Now (defaults to ports.RealClock{}).
	Clock ports.Clock
	// Telemetry optionally supplies shared OTel TracerProvider / Instruments / Logger.
	Telemetry *telemetry.Providers
	// Instruments optionally overrides OTel instruments directly.
	Instruments *telemetry.Instruments
	// Logger overrides the structured HUGO logger.
	Logger *slog.Logger
}

// Target identifies the active run, tenant, workspace, routing context, and
// browser handle targeted by an extract/screenshot/files/tabs call.
type Target struct {
	AccountID        string
	BotID            string
	ConversationID   string
	RunID            string
	Origin           string
	Mode             ports.PolicyMode
	Tainted          bool
	CallID           string
	BrowserID        string
	CurrentURL       string
	Placement        string
	HostOnline       *bool
	PreferredBackend ports.BrowserBackendKind
	RoutingMode      ports.BrowserRoutingMode
	RouteDecision    *ports.RouteDecision
	BrowserSession   ports.BrowserSession
	CDPSession       snapshot.CDPRunner
	// TabSession optionally supplies a *session.Session or TabController for CDP tab management.
	TabSession TabController
	// WorkspaceRoot optionally overrides Config.WorkspaceRoot for this call.
	WorkspaceRoot string
}

func (t Target) browserID() string {
	if id := strings.TrimSpace(t.BrowserID); id != "" {
		return id
	}
	if t.BrowserSession != nil && strings.TrimSpace(t.BrowserSession.ID()) != "" {
		return strings.TrimSpace(t.BrowserSession.ID())
	}
	if t.CDPSession != nil && strings.TrimSpace(t.CDPSession.ID()) != "" {
		return strings.TrimSpace(t.CDPSession.ID())
	}
	if id := strings.TrimSpace(t.BotID); id != "" {
		return id
	}
	return "default"
}

// TargetResolver resolves the active Target for a loop.ToolRegistry tool call.
type TargetResolver func(ctx context.Context, tc loop.ToolContext) (Target, error)

type routeContext struct {
	backendKind ports.BrowserBackendKind
	tier        ports.BrowserTier
	routingMode ports.BrowserRoutingMode
	decision    *ports.RouteDecision
}

type executionPlan struct {
	sess         ports.BrowserSession
	cdpRunner    snapshot.CDPRunner
	routeMeta    routeContext
	refBrowserID string
	resolvedURL  string
	needsOpen    bool
}

// Service coordinates browser_extract, browser_screenshot, browser_upload,
// browser_download, and browser_tabs with F2 policy+audit, CR-007 routing
// metadata, untrusted browser tainting, and workspace path confinement.
type Service struct {
	actions            *actions.Service
	snapshots          *snapshot.Service
	policy             ports.Policy
	policyEmitsMetrics bool
	policyIsTaintGuard bool
	approvals          ports.Approvals
	audit              actions.AuditRecorder
	router             ports.BrowserRouter
	backends           map[ports.BrowserBackendKind]ports.BrowserBackend
	sessionOpener      actions.SessionOpener
	scrubber           ports.SecretScrubber
	taintTracker       *taint.Tracker
	workspaceRoot      string
	downloadStagingDir string
	maxExtractRows     int
	maxScreenshotBytes int
	maxDownloadBytes   int64
	opTimeout          time.Duration
	clock              ports.Clock
	tracer             trace.Tracer
	instruments        *telemetry.Instruments
	logger             *slog.Logger

	mu                sync.RWMutex
	sessions          map[string]ports.BrowserSession
	sessionBrowserIDs map[string]string
}

// NewService constructs a browser extract Service from cfg.
func NewService(cfg Config) *Service {
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	snaps := cfg.Snapshots
	if snaps == nil && cfg.Actions != nil {
		snaps = cfg.Actions.Snapshots()
	}
	if snaps == nil {
		snapCfg := snapshot.Config{Clock: clk}
		if cfg.TaintTracker != nil {
			snapCfg.Taint = cfg.TaintTracker
		}
		snaps = snapshot.NewService(snapCfg)
	}
	logger := cfg.Logger
	if logger == nil && cfg.Telemetry != nil && cfg.Telemetry.Logger != nil {
		logger = cfg.Telemetry.Logger
	}
	if logger == nil {
		logger = telemetry.NewLogger(
			defaultServiceName,
			telemetry.WithLogOutput(io.Discard),
			telemetry.WithDisableOTelLogBridge(),
		)
	}
	var tracer trace.Tracer
	instruments := cfg.Instruments
	if cfg.Telemetry != nil {
		if cfg.Telemetry.TracerProvider != nil {
			tracer = cfg.Telemetry.TracerProvider.Tracer(tracerName)
		}
		if instruments == nil {
			if cfg.Telemetry.Instruments != nil {
				instruments = cfg.Telemetry.Instruments
			} else if cfg.Telemetry.MeterProvider != nil {
				if inst, err := telemetry.NewInstruments(cfg.Telemetry.MeterProvider.Meter(telemetry.InstrumentationName)); err == nil {
					instruments = inst
				}
			}
		}
	}
	if tracer == nil {
		tracer = otel.Tracer(tracerName)
	}

	maxRows := cfg.MaxExtractRows
	if maxRows <= 0 {
		maxRows = DefaultMaxExtractRows
	}
	maxShotBytes := cfg.MaxScreenshotBytes
	if maxShotBytes <= 0 {
		maxShotBytes = DefaultMaxScreenshotBytes
	}
	maxDLBytes := cfg.MaxDownloadBytes
	if maxDLBytes <= 0 {
		maxDLBytes = DefaultMaxDownloadBytes
	}
	opTimeout := cfg.OpTimeout
	if opTimeout <= 0 {
		opTimeout = defaultOpTimeout
	}

	var backends map[ports.BrowserBackendKind]ports.BrowserBackend
	if len(cfg.Backends) > 0 {
		backends = make(map[ports.BrowserBackendKind]ports.BrowserBackend, len(cfg.Backends))
		for k, v := range cfg.Backends {
			if v != nil {
				backends[k] = v
			}
		}
	}

	policyEmitsMetrics, policyIsTaintGuard := detectPolicyDecisionMetrics(cfg.Policy)

	return &Service{
		actions:            cfg.Actions,
		snapshots:          snaps,
		policy:             cfg.Policy,
		policyEmitsMetrics: policyEmitsMetrics,
		policyIsTaintGuard: policyIsTaintGuard,
		approvals:          cfg.Approvals,
		audit:              cfg.Audit,
		router:             cfg.Router,
		backends:           backends,
		sessionOpener:      cfg.SessionOpener,
		scrubber:           cfg.Scrubber,
		taintTracker:       cfg.TaintTracker,
		workspaceRoot:      strings.TrimSpace(cfg.WorkspaceRoot),
		downloadStagingDir: strings.TrimSpace(cfg.DownloadStagingDir),
		maxExtractRows:     maxRows,
		maxScreenshotBytes: maxShotBytes,
		maxDownloadBytes:   maxDLBytes,
		opTimeout:          opTimeout,
		clock:              clk,
		tracer:             tracer,
		instruments:        instruments,
		logger:             logger,
		sessions:           make(map[string]ports.BrowserSession),
		sessionBrowserIDs:  make(map[string]string),
	}
}

// Snapshots returns the underlying snapshot.Service shared by this Service.
func (s *Service) Snapshots() *snapshot.Service {
	return s.snapshots
}

// FieldSpec describes one typed field extracted for each row by browser_extract.
type FieldSpec struct {
	Name     string   `json:"name"`
	Type     string   `json:"type,omitempty"`
	Header   string   `json:"header,omitempty"`
	Aliases  []string `json:"aliases,omitempty"`
	Column   *int     `json:"column,omitempty"`
	Required bool     `json:"required,omitempty"`
}

// Schema defines the ordered output fields for deterministic browser_extract.
type Schema struct {
	Fields []FieldSpec `json:"fields"`
}

// ExtractRequest configures browser_extract(ref, schema).
type ExtractRequest struct {
	// Ref optionally targets a specific table, grid, list, or container ref from browser_snapshot.
	Ref string `json:"ref,omitempty"`
	// Schema accepts a JSON Schema object/array, ordered fields object, or flat field-type map.
	Schema json.RawMessage `json:"schema,omitempty"`
	// ParsedSchema allows Go callers to supply a pre-built Schema directly.
	ParsedSchema *Schema `json:"-"`
	// MaxRows optionally caps returned rows (bounded by Service.maxExtractRows).
	MaxRows int `json:"max_rows,omitempty"`
	// Snapshot optionally supplies an already-captured normalized snapshot for offline/deterministic extraction.
	Snapshot *snapshot.Snapshot `json:"-"`
}

// ExtractResult holds structured rows extracted deterministically from an
// accessibility table or list with zero model calls and zero raw HTML.
type ExtractResult struct {
	OK          bool                     `json:"ok"`
	Action      string                   `json:"action"`
	URL         string                   `json:"url,omitempty"`
	Ref         string                   `json:"ref,omitempty"`
	BackendKind ports.BrowserBackendKind `json:"browser_backend,omitempty"`
	Tier        ports.BrowserTier        `json:"browser_tier,omitempty"`
	RoutingMode ports.BrowserRoutingMode `json:"routing_mode,omitempty"`
	ActionKind  ports.ActionKind         `json:"action_kind,omitempty"`
	AuditID     string                   `json:"audit_id,omitempty"`
	Rows        []map[string]any         `json:"rows"`
	RowCount    int                      `json:"row_count"`
	Truncated   bool                     `json:"truncated,omitempty"`
	Summary     string                   `json:"summary"`
	Tainted     bool                     `json:"tainted"`
}

// ScreenshotRequest configures browser_screenshot(ref?).
type ScreenshotRequest struct {
	Ref      string           `json:"ref,omitempty"`
	FullPage bool             `json:"full_page,omitempty"`
	Format   string           `json:"format,omitempty"`
	Policy   *snapshot.Policy `json:"-"`
}

// ScreenshotResult holds a validated on-demand screenshot image and policy cap metadata.
type ScreenshotResult struct {
	OK           bool                     `json:"ok"`
	Action       string                   `json:"action"`
	URL          string                   `json:"url,omitempty"`
	Ref          string                   `json:"ref,omitempty"`
	BackendKind  ports.BrowserBackendKind `json:"browser_backend,omitempty"`
	Tier         ports.BrowserTier        `json:"browser_tier,omitempty"`
	RoutingMode  ports.BrowserRoutingMode `json:"routing_mode,omitempty"`
	ActionKind   ports.ActionKind         `json:"action_kind,omitempty"`
	AuditID      string                   `json:"audit_id,omitempty"`
	MIMEType     string                   `json:"mime_type"`
	Data         []byte                   `json:"-"`
	Width        int                      `json:"width,omitempty"`
	Height       int                      `json:"height,omitempty"`
	Bytes        int                      `json:"bytes"`
	ContextCount int                      `json:"context_count"`
	ContextLimit int                      `json:"context_limit"`
	Summary      string                   `json:"summary"`
	Tainted      bool                     `json:"tainted"`
}

// ParseSchema parses a browser_extract schema JSON payload while preserving
// JSON property declaration order.
//
// Supported forms:
//  1. JSON Schema array: `{"type":"array","items":{"type":"object","properties":{...},"required":[...]}}`
//  2. JSON Schema object: `{"type":"object","properties":{...},"required":[...]}`
//  3. Explicit ordered fields: `{"fields":[{"name":"lead","type":"string",...}]}`
//  4. Shorthand field map: `{"lead":"string","status":"string","value":"number"}`
func ParseSchema(raw json.RawMessage) (Schema, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return Schema{}, fmt.Errorf("%w: schema is required", ErrInvalidSchema)
	}
	if trimmed[0] != '{' {
		return Schema{}, fmt.Errorf("%w: schema must be a JSON object", ErrInvalidSchema)
	}

	topEntries, err := parseOrderedJSONObject(trimmed)
	if err != nil {
		return Schema{}, fmt.Errorf("%w: %v", ErrInvalidSchema, err)
	}
	if len(topEntries) == 0 {
		return Schema{}, fmt.Errorf("%w: schema must declare at least one field", ErrInvalidSchema)
	}

	topMap := make(map[string]json.RawMessage, len(topEntries))
	for _, e := range topEntries {
		topMap[e.Key] = e.Value
	}

	// Form 3: explicit {"fields": [...]} — ONLY when "fields" is a JSON array,
	// so shorthand column maps like {"fields":"string","status":"string"} work.
	if fieldsRaw, ok := topMap["fields"]; ok {
		fieldsTrim := bytes.TrimSpace(fieldsRaw)
		if len(fieldsTrim) > 0 && fieldsTrim[0] == '[' {
			var fields []FieldSpec
			if err := json.Unmarshal(fieldsTrim, &fields); err != nil {
				return Schema{}, fmt.Errorf("%w: invalid fields array: %v", ErrInvalidSchema, err)
			}
			return validateSchema(Schema{Fields: fields})
		}
	}

	topType := parseJSONStringValue(topMap["type"])

	// Form 1: JSON Schema array {"type":"array","items":{...}} or {"items":{"properties":{...}}}.
	// Shorthand column maps like {"items":"number"} or {"items":{"type":"number"}} fall through to Form 4.
	if itemsRaw, ok := topMap["items"]; ok {
		itemsTrim := bytes.TrimSpace(itemsRaw)
		if isStructuralItemsWrapper(topType, itemsTrim) {
			return parseObjectSchemaNode(itemsTrim)
		}
	}

	// Form 2: JSON Schema object {"properties":{...}}.
	// Shorthand column maps like {"properties":"string"} or {"properties":{"type":"string"}} fall through to Form 4.
	if propsRaw, hasProps := topMap["properties"]; hasProps {
		propsTrim := bytes.TrimSpace(propsRaw)
		if isStructuralPropertiesWrapper(topType, propsTrim) {
			return parseObjectSchemaNode(trimmed)
		}
	}

	// Reject malformed JSON Schema declaring type=object/array without properties/items.
	switch strings.ToLower(strings.TrimSpace(topType)) {
	case "object", "array":
		return Schema{}, fmt.Errorf("%w: %s schema must declare properties or items", ErrInvalidSchema, topType)
	}

	// Form 4: Flat field map {"lead":"string","status":"string","value":"number"}
	// or {"lead":{"type":"string","header":"Lead"}}.
	fields, err := parsePropertyEntries(topEntries, nil)
	if err != nil {
		return Schema{}, err
	}
	return validateSchema(Schema{Fields: fields})
}

func parseJSONStringValue(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return ""
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return ""
	}
	return strings.TrimSpace(s)
}

func isStructuralItemsWrapper(topType string, itemsTrim []byte) bool {
	if len(itemsTrim) == 0 || itemsTrim[0] != '{' {
		return false
	}
	if strings.EqualFold(topType, "array") {
		return true
	}
	entries, err := parseOrderedJSONObject(itemsTrim)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.Key == "properties" {
			return true
		}
	}
	return false
}

func isStructuralPropertiesWrapper(topType string, propsTrim []byte) bool {
	if len(propsTrim) == 0 || propsTrim[0] != '{' {
		return false
	}
	if strings.EqualFold(topType, "object") {
		return true
	}
	entries, err := parseOrderedJSONObject(propsTrim)
	if err != nil {
		return false
	}
	// If the object looks like a single FieldSpec property descriptor (e.g.
	// {"type":"string","header":"Properties"}), treat "properties" as a shorthand
	// column name rather than a JSON Schema properties wrapper.
	if looksLikeSingleFieldSpecObject(entries) {
		return false
	}
	return true
}

func looksLikeSingleFieldSpecObject(entries []orderedKV) bool {
	if len(entries) == 0 {
		return false
	}
	hasType := false
	for _, e := range entries {
		switch e.Key {
		case "type":
			typ, err := parseSchemaTypeField(e.Value)
			if err != nil || normalizeFieldType(typ) == "" {
				return false
			}
			hasType = true
		case "title", "header", "aliases", "column", "required", "description":
		default:
			return false
		}
	}
	return hasType
}

func parseSchemaTypeField(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", nil
	}
	switch trimmed[0] {
	case '"':
		var t string
		if err := json.Unmarshal(trimmed, &t); err != nil {
			return "", err
		}
		return strings.TrimSpace(t), nil
	case '[':
		var types []string
		if err := json.Unmarshal(trimmed, &types); err != nil {
			return "", err
		}
		var nonNull []string
		for _, item := range types {
			norm := strings.ToLower(strings.TrimSpace(item))
			if norm == "" || norm == "null" {
				continue
			}
			if !slices.Contains(nonNull, norm) {
				nonNull = append(nonNull, norm)
			}
		}
		if len(nonNull) != 1 {
			return "", fmt.Errorf("type array must contain exactly one non-null primitive type, got %v", types)
		}
		return nonNull[0], nil
	default:
		return "", fmt.Errorf("type must be a string or nullable type array")
	}
}

func parseObjectSchemaNode(raw json.RawMessage) (Schema, error) {
	entries, err := parseOrderedJSONObject(raw)
	if err != nil {
		return Schema{}, fmt.Errorf("%w: %v", ErrInvalidSchema, err)
	}
	kv := make(map[string]json.RawMessage, len(entries))
	for _, e := range entries {
		kv[e.Key] = e.Value
	}
	propsRaw, ok := kv["properties"]
	if !ok {
		return Schema{}, fmt.Errorf("%w: object schema must declare properties", ErrInvalidSchema)
	}
	propEntries, err := parseOrderedJSONObject(propsRaw)
	if err != nil {
		return Schema{}, fmt.Errorf("%w: invalid properties object: %v", ErrInvalidSchema, err)
	}

	reqSet := make(map[string]bool)
	if reqRaw, ok := kv["required"]; ok {
		var reqNames []string
		if err := json.Unmarshal(reqRaw, &reqNames); err != nil {
			return Schema{}, fmt.Errorf("%w: invalid required list: %v", ErrInvalidSchema, err)
		}
		for _, rn := range reqNames {
			reqSet[strings.TrimSpace(rn)] = true
		}
	}

	fields, err := parsePropertyEntries(propEntries, reqSet)
	if err != nil {
		return Schema{}, err
	}
	return validateSchema(Schema{Fields: fields})
}

func parsePropertyEntries(entries []orderedKV, reqSet map[string]bool) ([]FieldSpec, error) {
	fields := make([]FieldSpec, 0, len(entries))
	for _, e := range entries {
		name := strings.TrimSpace(e.Key)
		if name == "" {
			return nil, fmt.Errorf("%w: field name cannot be empty", ErrInvalidSchema)
		}
		valTrim := bytes.TrimSpace(e.Value)
		if len(valTrim) == 0 {
			return nil, fmt.Errorf("%w: field %q has empty specification", ErrInvalidSchema, name)
		}
		fs := FieldSpec{
			Name:     name,
			Type:     "string",
			Required: reqSet[name],
		}
		switch valTrim[0] {
		case '"':
			var t string
			if err := json.Unmarshal(valTrim, &t); err != nil {
				return nil, fmt.Errorf("%w: field %q type: %v", ErrInvalidSchema, name, err)
			}
			fs.Type = t
		case '[':
			t, err := parseSchemaTypeField(valTrim)
			if err != nil {
				return nil, fmt.Errorf("%w: field %q type: %v", ErrInvalidSchema, name, err)
			}
			fs.Type = t
		case '{':
			var spec struct {
				Type     json.RawMessage `json:"type"`
				Title    string          `json:"title"`
				Header   string          `json:"header"`
				Aliases  []string        `json:"aliases"`
				Column   *int            `json:"column"`
				Required *bool           `json:"required"`
			}
			if err := json.Unmarshal(valTrim, &spec); err != nil {
				return nil, fmt.Errorf("%w: field %q spec: %v", ErrInvalidSchema, name, err)
			}
			if len(bytes.TrimSpace(spec.Type)) > 0 {
				t, err := parseSchemaTypeField(spec.Type)
				if err != nil {
					return nil, fmt.Errorf("%w: field %q type: %v", ErrInvalidSchema, name, err)
				}
				if t != "" {
					fs.Type = t
				}
			}
			fs.Header = firstNonEmpty(spec.Header, spec.Title)
			fs.Aliases = spec.Aliases
			fs.Column = spec.Column
			if spec.Required != nil {
				fs.Required = *spec.Required
			}
		default:
			return nil, fmt.Errorf("%w: field %q must be a type string, nullable type array, or property object", ErrInvalidSchema, name)
		}
		fields = append(fields, fs)
	}
	return fields, nil
}

func validateSchema(sc Schema) (Schema, error) {
	if len(sc.Fields) == 0 {
		return Schema{}, fmt.Errorf("%w: schema must declare at least one field", ErrInvalidSchema)
	}
	if len(sc.Fields) > DefaultMaxSchemaFields {
		return Schema{}, fmt.Errorf("%w: schema exceeds max %d fields", ErrInvalidSchema, DefaultMaxSchemaFields)
	}
	seen := make(map[string]struct{}, len(sc.Fields))
	out := make([]FieldSpec, len(sc.Fields))
	for i, f := range sc.Fields {
		name := strings.TrimSpace(f.Name)
		if name == "" {
			return Schema{}, fmt.Errorf("%w: field %d has empty name", ErrInvalidSchema, i)
		}
		key := strings.ToLower(name)
		if _, dup := seen[key]; dup {
			return Schema{}, fmt.Errorf("%w: duplicate field %q", ErrInvalidSchema, name)
		}
		seen[key] = struct{}{}

		typ := normalizeFieldType(f.Type)
		if typ == "" {
			return Schema{}, fmt.Errorf("%w: unsupported type %q on field %q", ErrInvalidSchema, f.Type, name)
		}
		if f.Column != nil && *f.Column < 0 {
			return Schema{}, fmt.Errorf("%w: negative column index on field %q", ErrInvalidSchema, name)
		}
		out[i] = FieldSpec{
			Name:     name,
			Type:     typ,
			Header:   strings.TrimSpace(f.Header),
			Aliases:  slices.Clone(f.Aliases),
			Column:   f.Column,
			Required: f.Required,
		}
	}
	return Schema{Fields: out}, nil
}

func normalizeFieldType(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "string", "text":
		return "string"
	case "number", "float", "decimal":
		return "number"
	case "integer", "int":
		return "integer"
	case "boolean", "bool":
		return "boolean"
	default:
		return ""
	}
}

type orderedKV struct {
	Key   string
	Value json.RawMessage
}

func parseOrderedJSONObject(raw json.RawMessage) ([]orderedKV, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return nil, errors.New("expected JSON object")
	}
	var out []orderedKV
	for dec.More() {
		ktok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := ktok.(string)
		if !ok {
			return nil, errors.New("expected string key")
		}
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return nil, err
		}
		out = append(out, orderedKV{Key: key, Value: val})
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	return out, nil
}

// Extract runs `browser_extract(ref, schema)` deterministically over the page's
// normalized accessibility snapshot with zero model calls, fail-closed policy
// and pre-dispatch audit, sensitive-site checks, secret scrubbing, and browser
// taint propagation.
func (s *Service) Extract(ctx context.Context, target Target, req ExtractRequest) (ExtractResult, error) {
	ctx, span := s.tracer.Start(ctx, "browser.extract")
	defer span.End()

	if err := ctx.Err(); err != nil {
		return ExtractResult{}, err
	}

	var schema Schema
	var schemaErr error
	if req.ParsedSchema != nil {
		schema, schemaErr = validateSchema(*req.ParsedSchema)
	} else {
		schema, schemaErr = ParseSchema(req.Schema)
	}
	if schemaErr != nil {
		return ExtractResult{}, schemaErr
	}

	if err := s.requirePolicyAndAudit(); err != nil {
		s.recordPolicyMetric(ctx, ports.ActionKindRead, ports.PolicyOutcomeDeny, "fail_closed")
		s.emitLog(ctx, target, ToolBrowserExtract, routeContext{}, ports.ActionKindRead, "denied")
		s.recordToolMetric(ctx, "denied")
		return ExtractResult{}, err
	}

	initialURL := strings.TrimSpace(target.CurrentURL)
	if initialURL == "" && req.Snapshot != nil {
		initialURL = strings.TrimSpace(req.Snapshot.URL)
	}
	if initialURL != "" && (isBlockedBrowserURL(initialURL) || isDisallowedRedirectScheme(initialURL)) {
		rm := fallbackRouteMeta(target)
		blockedInfo := actions.BuildPageInfo(initialURL, nil, "", nil, false)
		callArgs, _ := json.Marshal(map[string]any{
			"ref":         snapshot.NormalizeRef(req.Ref),
			"field_count": len(schema.Fields),
		})
		call := ports.ToolCall{ID: target.CallID, Name: ToolBrowserExtract, Arguments: callArgs}
		ann := &ports.ToolAnnotations{ReadOnlyHint: true}
		_, _, _ = s.recordBlockedSite(ctx, target, rm, blockedInfo, call, ann)
		s.emitLog(ctx, target, ToolBrowserExtract, rm, ports.ActionKindRead, "blocked")
		s.recordToolMetric(ctx, "blocked")
		return ExtractResult{}, ErrSiteBlocked
	}

	var (
		plan      executionPlan
		routeMeta routeContext
		browserID string
	)
	if req.Snapshot != nil {
		routeMeta = fallbackRouteMeta(target)
		if routeMeta.backendKind == "" && req.Snapshot.BackendKind != "" {
			routeMeta.backendKind = req.Snapshot.BackendKind
		}
		if routeMeta.tier == "" && req.Snapshot.Tier != "" {
			routeMeta.tier = req.Snapshot.Tier
		}
		browserID = target.browserID()
	} else {
		var planErr error
		plan, planErr = s.planExecutionTarget(ctx, target, initialURL)
		if planErr != nil {
			if errors.Is(planErr, ports.ErrSiteBlocked) {
				blockedURL := firstNonEmpty(plan.resolvedURL, initialURL)
				blockedInfo := actions.BuildPageInfo(blockedURL, nil, "", nil, false)
				callArgs, _ := json.Marshal(map[string]any{
					"ref":         snapshot.NormalizeRef(req.Ref),
					"field_count": len(schema.Fields),
				})
				call := ports.ToolCall{ID: target.CallID, Name: ToolBrowserExtract, Arguments: callArgs}
				ann := &ports.ToolAnnotations{ReadOnlyHint: true}
				_, _, _ = s.recordBlockedSite(ctx, target, plan.routeMeta, blockedInfo, call, ann)
				s.emitLog(ctx, target, ToolBrowserExtract, plan.routeMeta, ports.ActionKindRead, "blocked")
				s.recordToolMetric(ctx, "blocked")
				return ExtractResult{}, ErrSiteBlocked
			}
			s.emitLog(ctx, target, ToolBrowserExtract, plan.routeMeta, ports.ActionKindRead, "error")
			s.recordToolMetric(ctx, "error")
			return ExtractResult{}, planErr
		}
		routeMeta = plan.routeMeta
		browserID = plan.refBrowserID
		if plan.resolvedURL != "" && (initialURL == "" || isAboutBlank(initialURL)) {
			initialURL = plan.resolvedURL
		}
	}

	normRef := snapshot.NormalizeRef(req.Ref)
	var refPtr *snapshot.RefTarget
	if normRef != "" && req.Snapshot == nil && !plan.needsOpen {
		rt, refErr := s.snapshots.ResolveRef(browserID, normRef)
		if refErr != nil {
			s.emitLog(ctx, target, ToolBrowserExtract, routeMeta, ports.ActionKindRead, "stale_ref")
			s.recordToolMetric(ctx, "stale_ref")
			return ExtractResult{}, refErr
		}
		refPtr = &rt
	}

	pageInfo := actions.BuildPageInfo(initialURL, refPtr, "", nil, false)
	callArgs, _ := json.Marshal(map[string]any{
		"ref":         normRef,
		"field_count": len(schema.Fields),
	})
	call := ports.ToolCall{
		ID:        target.CallID,
		Name:      ToolBrowserExtract,
		Arguments: callArgs,
	}
	ann := &ports.ToolAnnotations{ReadOnlyHint: true}

	decision, auditID, err := s.authorizeAndAudit(ctx, target, routeMeta, pageInfo, call, ann, true)
	if err != nil {
		s.emitLog(ctx, target, ToolBrowserExtract, routeMeta, decision.Kind, outcomeLabel(err))
		s.recordToolMetric(ctx, outcomeLabel(err))
		return ExtractResult{}, err
	}

	var snap snapshot.Snapshot
	var openedSess ports.BrowserSession
	snapBrowserID := browserID
	if req.Snapshot != nil {
		snap = *req.Snapshot
	} else {
		sess, cdpRunner, effRoute, effBrowserID, acqErr := s.acquireExecutionTarget(ctx, target, plan, initialURL)
		if acqErr != nil {
			s.emitLog(ctx, target, ToolBrowserExtract, routeMeta, decision.Kind, "error")
			s.recordToolMetric(ctx, "error")
			return ExtractResult{}, s.scrubError(acqErr)
		}
		routeMeta = effRoute
		browserID = effBrowserID
		snapBrowserID = effBrowserID
		if plan.needsOpen && sess != nil {
			openedSess = sess
		}
		switch {
		case sess != nil:
			snapBrowserID = snapshotBrowserKey(sess.ID())
		case cdpRunner != nil:
			snapBrowserID = cdpSnapshotBrowserKey(cdpRunner, target.BotID)
		}

		// When plan.needsOpen opened a session, resolve normRef against the exact
		// snapshot key of the acquired session (whose ID may differ from target.BrowserID).
		if plan.needsOpen && normRef != "" && refPtr == nil {
			rt, refErr := s.snapshots.ResolveRef(snapBrowserID, normRef)
			if refErr != nil {
				s.emitLog(ctx, target, ToolBrowserExtract, routeMeta, decision.Kind, "stale_ref")
				s.recordToolMetric(ctx, "stale_ref")
				return ExtractResult{}, refErr
			}
			refPtr = &rt
		}

		callCtx, cancel := s.deriveTimeout(ctx)
		defer cancel()

		snapOpts := snapshot.Options{
			AccountID: target.AccountID,
			BotID:     target.BotID,
			RunID:     target.RunID,
		}
		var snapErr error
		switch {
		case sess != nil:
			snap, snapErr = s.snapshots.CaptureFromBackendSession(callCtx, sess, snapOpts)
		case cdpRunner != nil:
			snap, snapErr = s.snapshots.CaptureCDP(callCtx, cdpRunner, snapOpts)
		default:
			snapErr = ErrNoBrowserTarget
		}
		if snapErr != nil {
			s.emitLog(ctx, target, ToolBrowserExtract, routeMeta, decision.Kind, "error")
			s.recordToolMetric(ctx, "error")
			return ExtractResult{}, s.scrubError(snapErr)
		}
	}

	// Enforce blocked-site / disallowed-scheme check BEFORE caching snapshot in actions.Service.
	if snap.URL != "" && (isBlockedBrowserURL(snap.URL) || isDisallowedRedirectScheme(snap.URL)) {
		for _, id := range collectBrowserAliasIDs(target.browserID(), browserID, snapBrowserID) {
			s.snapshots.DeleteBrowser(id)
			if s.actions != nil {
				s.actions.ClearPageState(id)
			}
		}
		if openedSess != nil {
			s.evictAndCloseSession(target.browserID(), openedSess)
		}
		blockedInfo := actions.BuildPageInfo(snap.URL, nil, "", nil, false)
		_, _, _ = s.recordBlockedSite(ctx, target, routeMeta, blockedInfo, call, ann)
		s.emitLog(ctx, target, ToolBrowserExtract, routeMeta, decision.Kind, "blocked")
		s.recordToolMetric(ctx, "blocked")
		return ExtractResult{}, ErrSiteBlocked
	}

	if req.Snapshot == nil && s.actions != nil {
		s.actions.RecordSnapshot(snapBrowserID, snap)
		if tbID := target.browserID(); tbID != snapBrowserID {
			s.actions.RecordSnapshot(tbID, snap)
		}
	}

	maxRows := s.maxExtractRows
	if req.MaxRows > 0 && req.MaxRows < maxRows {
		maxRows = req.MaxRows
	}

	rows, truncated, extractErr := extractRowsFromSnapshot(snap, normRef, schema, maxRows, s.scrubber)
	if extractErr != nil {
		outcome := "error"
		if snapshot.IsStaleRef(extractErr) {
			outcome = "stale_ref"
		}
		s.emitLog(ctx, target, ToolBrowserExtract, routeMeta, decision.Kind, outcome)
		s.recordToolMetric(ctx, outcome)
		return ExtractResult{}, extractErr
	}

	s.recordBrowserTaint(target, routeMeta.backendKind, ToolBrowserExtract)

	cleanURL, _, _ := actions.SanitizePageURL(firstNonEmpty(snap.URL, pageInfo.URL))
	if rows == nil {
		rows = []map[string]any{}
	}
	res := ExtractResult{
		OK:          true,
		Action:      ToolBrowserExtract,
		URL:         cleanURL,
		Ref:         normRef,
		BackendKind: routeMeta.backendKind,
		Tier:        routeMeta.tier,
		RoutingMode: routeMeta.routingMode,
		ActionKind:  decision.Kind,
		AuditID:     auditID,
		Rows:        rows,
		RowCount:    len(rows),
		Truncated:   truncated,
		Summary:     fmt.Sprintf("Extracted %d row(s) across %d field(s)", len(rows), len(schema.Fields)),
		Tainted:     true,
	}
	span.SetStatus(codes.Ok, "ok")
	s.emitLog(ctx, target, ToolBrowserExtract, routeMeta, decision.Kind, "ok", slog.Int("row_count", len(rows)))
	s.recordToolMetric(ctx, "ok")
	return res, nil
}

// ExtractFromSnapshot deterministically extracts structured rows matching schema
// from an already-normalized accessibility Snapshot without any model call.
// Sensitive nodes and secret values are never included in the output.
func ExtractFromSnapshot(
	snap snapshot.Snapshot,
	ref string,
	schema Schema,
	maxRows int,
	scrubber ports.SecretScrubber,
) ([]map[string]any, error) {
	valid, err := validateSchema(schema)
	if err != nil {
		return nil, err
	}
	if maxRows <= 0 {
		maxRows = DefaultMaxExtractRows
	}
	rows, _, err := extractRowsFromSnapshot(snap, snapshot.NormalizeRef(ref), valid, maxRows, scrubber)
	return rows, err
}

func extractRowsFromSnapshot(
	snap snapshot.Snapshot,
	normRef string,
	schema Schema,
	maxRows int,
	scrubber ports.SecretScrubber,
) ([]map[string]any, bool, error) {
	// Defense-in-depth sensitive-node masking pass so even directly constructed
	// snapshots cannot leak password/OTP/token values.
	maskedNodes, _ := snapshot.MaskNodes(snap.Nodes)

	var container *snapshot.Node
	if normRef != "" {
		found, ok := findMaskedNodeByRef(maskedNodes, normRef)
		if !ok {
			return nil, false, &snapshot.StaleRefError{
				Code:    snapshot.StaleRefCode,
				Ref:     normRef,
				Reason:  "not_in_snapshot",
				Message: fmt.Sprintf("%s: element [%s] is not present in the accessibility snapshot; call browser_snapshot to refresh element refs", snapshot.StaleRefCode, normRef),
			}
		}
		container = found
	} else {
		container = findPrimaryDataContainer(maskedNodes)
	}

	if container == nil {
		return []map[string]any{}, false, nil
	}

	// If the targeted container is a wrapper (e.g. main/region/section), descend
	// into the primary table/list inside it when it has no direct row/item children.
	if !isTableOrListRole(container.Role) && !isRowOrItemRole(container.Role) {
		if inner := findPrimaryDataContainer(container.Children); inner != nil {
			container = inner
		}
	}

	headers, dataNodes := collectHeadersAndRows(*container)
	colMap := resolveColumnMapping(schema.Fields, headers)

	rows := make([]map[string]any, 0, min(len(dataNodes), maxRows))
	truncated := false
	for _, rn := range dataNodes {
		if rn.Sensitive {
			continue
		}
		if len(rows) >= maxRows {
			truncated = true
			break
		}
		obj := extractSingleRow(rn, schema.Fields, colMap, scrubber)
		if len(obj) == 0 {
			continue
		}
		rows = append(rows, obj)
	}
	return rows, truncated, nil
}

func findMaskedNodeByRef(nodes []snapshot.Node, normRef string) (*snapshot.Node, bool) {
	for i := range nodes {
		if snapshot.NormalizeRef(nodes[i].Ref) == normRef || snapshot.NormalizeRef(nodes[i].NativeRef) == normRef {
			return &nodes[i], true
		}
		if found, ok := findMaskedNodeByRef(nodes[i].Children, normRef); ok {
			return found, true
		}
	}
	return nil, false
}

func findPrimaryDataContainer(nodes []snapshot.Node) *snapshot.Node {
	var bestTable *snapshot.Node
	bestTableRows := -1
	var bestList *snapshot.Node
	bestListItems := -1

	var walk func(ns []snapshot.Node)
	walk = func(ns []snapshot.Node) {
		for i := range ns {
			n := &ns[i]
			if n.Sensitive {
				continue
			}
			role := strings.ToLower(strings.TrimSpace(n.Role))
			switch role {
			case "table", "grid", "treegrid":
				_, dataRows := collectHeadersAndRows(*n)
				if len(dataRows) > bestTableRows {
					bestTableRows = len(dataRows)
					bestTable = n
				}
			case "list", "listbox", "menu", "tree", "feed":
				_, items := collectHeadersAndRows(*n)
				if len(items) > bestListItems {
					bestListItems = len(items)
					bestList = n
				}
			}
			if len(n.Children) > 0 {
				walk(n.Children)
			}
		}
	}
	walk(nodes)

	if bestTable != nil {
		return bestTable
	}
	return bestList
}

func isTableOrListRole(role string) bool {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "table", "grid", "treegrid", "rowgroup", "list", "listbox", "menu", "tree", "feed":
		return true
	default:
		return false
	}
}

func isRowOrItemRole(role string) bool {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "row", "listitem", "option", "menuitem", "treeitem", "article":
		return true
	default:
		return false
	}
}

func isCellRole(role string) bool {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "cell", "gridcell", "rowheader":
		return true
	default:
		return false
	}
}

func isColumnHeaderRole(role string) bool {
	return strings.EqualFold(strings.TrimSpace(role), "columnheader")
}

func collectHeadersAndRows(container snapshot.Node) (headers []string, rows []snapshot.Node) {
	role := strings.ToLower(strings.TrimSpace(container.Role))
	if isRowOrItemRole(role) {
		return nil, []snapshot.Node{container}
	}

	var allRows []snapshot.Node
	var walk func(children []snapshot.Node)
	walk = func(children []snapshot.Node) {
		for _, ch := range children {
			if ch.Sensitive {
				continue
			}
			cr := strings.ToLower(strings.TrimSpace(ch.Role))
			switch {
			case isRowOrItemRole(cr):
				allRows = append(allRows, ch)
			case isColumnHeaderRole(cr):
				if label := nodeReadableText(ch); label != "" {
					headers = append(headers, label)
				}
			case cr == "rowgroup" || cr == "generic" || cr == "group" || cr == "table" || cr == "grid" || cr == "list" || cr == "listbox":
				walk(ch.Children)
			}
		}
	}
	walk(container.Children)

	for _, r := range allRows {
		if headerCells, ok := rowAsColumnHeaders(r); ok {
			if len(headers) == 0 {
				headers = headerCells
			}
			continue
		}
		rows = append(rows, r)
	}
	return headers, rows
}

func rowAsColumnHeaders(row snapshot.Node) ([]string, bool) {
	if len(row.Children) == 0 {
		return nil, false
	}
	var hdrs []string
	for _, ch := range row.Children {
		if !isColumnHeaderRole(ch.Role) {
			return nil, false
		}
		hdrs = append(hdrs, nodeReadableText(ch))
	}
	return hdrs, len(hdrs) > 0
}

func resolveColumnMapping(fields []FieldSpec, headers []string) []int {
	mapping := make([]int, len(fields))
	for i := range mapping {
		mapping[i] = -1
	}

	used := make(map[int]bool)

	// 1. Honor explicit 0-based column indices first.
	for i, f := range fields {
		if f.Column != nil {
			mapping[i] = *f.Column
			used[*f.Column] = true
		}
	}

	// 2. Match headers by exact normalized name, then aliases, then substring.
	if len(headers) > 0 {
		normHeaders := make([]string, len(headers))
		for hi, h := range headers {
			normHeaders[hi] = normalizeHeaderToken(h)
		}

		for i, f := range fields {
			if mapping[i] >= 0 {
				continue
			}
			candidates := fieldMatchCandidates(f)
			if idx := matchHeaderExact(candidates, normHeaders, used); idx >= 0 {
				mapping[i] = idx
				used[idx] = true
			}
		}
		for i, f := range fields {
			if mapping[i] >= 0 {
				continue
			}
			candidates := fieldMatchCandidates(f)
			if idx := matchHeaderContains(candidates, normHeaders, used); idx >= 0 {
				mapping[i] = idx
				used[idx] = true
			}
		}
	}

	// 3. Assign remaining fields sequentially to unused positional columns.
	nextCol := 0
	for i := range fields {
		if mapping[i] >= 0 {
			continue
		}
		for used[nextCol] {
			nextCol++
		}
		mapping[i] = nextCol
		used[nextCol] = true
		nextCol++
	}
	return mapping
}

func fieldMatchCandidates(f FieldSpec) []string {
	var out []string
	add := func(s string) {
		n := normalizeHeaderToken(s)
		if n != "" && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	add(f.Header)
	add(f.Name)
	for _, a := range f.Aliases {
		add(a)
	}
	return out
}

func normalizeHeaderToken(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func matchHeaderExact(candidates, normHeaders []string, used map[int]bool) int {
	for _, c := range candidates {
		for idx, h := range normHeaders {
			if used[idx] || h == "" {
				continue
			}
			if h == c {
				return idx
			}
		}
	}
	return -1
}

func matchHeaderContains(candidates, normHeaders []string, used map[int]bool) int {
	for _, c := range candidates {
		if len(c) < 2 {
			continue
		}
		for idx, h := range normHeaders {
			if used[idx] || h == "" {
				continue
			}
			if strings.Contains(h, c) || strings.Contains(c, h) {
				return idx
			}
		}
	}
	return -1
}

var (
	reMultiSpace = regexp.MustCompile(`\s{2,}`)
	reKeyValue   = regexp.MustCompile(`(?i)([a-z0-9_ -]{1,40})\s*[:=]\s*([^,;|]+)`)
)

func extractSingleRow(
	row snapshot.Node,
	fields []FieldSpec,
	colMap []int,
	scrubber ports.SecretScrubber,
) map[string]any {
	cells := extractRowCells(row, len(fields))

	// Check for explicit key:value pairs inside single composite row text when
	// delimiter splitting produced fewer parts than fields.
	var kvMap map[string]string
	if len(cells) < len(fields) {
		rawText := nodeReadableText(row)
		if parsedKV := parseKeyValuePairs(rawText); len(parsedKV) >= 2 {
			kvMap = parsedKV
		}
	}

	out := make(map[string]any, len(fields))
	hasAny := false
	for i, f := range fields {
		rawVal := ""
		if kvMap != nil {
			for _, cand := range fieldMatchCandidates(f) {
				if v, ok := kvMap[cand]; ok {
					rawVal = v
					break
				}
			}
		}
		if rawVal == "" {
			colIdx := colMap[i]
			if colIdx >= 0 && colIdx < len(cells) {
				rawVal = cells[colIdx]
			}
		}
		cleanVal := sanitizeExtractedText(rawVal, scrubber)
		if cleanVal != "" {
			hasAny = true
		}
		out[f.Name] = coerceFieldValue(cleanVal, f.Type)
	}
	if !hasAny {
		return nil
	}
	return out
}

func extractRowCells(row snapshot.Node, expectedFields int) []string {
	// 1. Structured table cells (`cell`, `gridcell`, `rowheader`).
	var structured []string
	var collectCells func(children []snapshot.Node)
	collectCells = func(children []snapshot.Node) {
		for _, ch := range children {
			if isCellRole(ch.Role) {
				if ch.Sensitive {
					structured = append(structured, "")
				} else {
					structured = append(structured, nodeReadableText(ch))
				}
				continue
			}
			if ch.Sensitive {
				continue
			}
			if len(ch.Children) > 0 && !isRowOrItemRole(ch.Role) {
				collectCells(ch.Children)
			}
		}
	}
	collectCells(row.Children)
	if len(structured) > 0 {
		return structured
	}

	// 2. Non-sensitive direct child elements when a row/listitem decomposes into
	// multiple child widgets (e.g. link + status + text).
	if len(row.Children) > 1 {
		childVals := make([]string, 0, len(row.Children))
		for _, ch := range row.Children {
			if ch.Sensitive {
				childVals = append(childVals, "")
				continue
			}
			if txt := nodeReadableText(ch); txt != "" {
				childVals = append(childVals, txt)
			}
		}
		if len(childVals) >= 2 {
			return childVals
		}
	}

	// 3. Composite row/listitem accessible text (matches crm_leads.golden.txt,
	// hugo-fakes CRM rows, and DESIGN.md §10.1 compact row trees).
	text := nodeReadableText(row)
	if text == "" {
		return nil
	}
	if expectedFields <= 1 {
		return []string{text}
	}
	return splitCompositeRowText(text, expectedFields)
}

func splitCompositeRowText(text string, expectedFields int) []string {
	// Priority order: pipe (`|`) -> tab (`\t`) -> em/en dash (` — ` / ` – `) ->
	// double-space (`  `) -> semicolon (`;`) -> comma (`,`) when count matches.
	if strings.Contains(text, "|") {
		if parts := cleanSplit(strings.Split(text, "|")); len(parts) >= 2 {
			return parts
		}
	}
	if strings.Contains(text, "\t") {
		if parts := cleanSplit(strings.Split(text, "\t")); len(parts) >= 2 {
			return parts
		}
	}
	if strings.Contains(text, " — ") {
		if parts := cleanSplit(strings.Split(text, " — ")); len(parts) >= 2 {
			return parts
		}
	}
	if strings.Contains(text, " – ") {
		if parts := cleanSplit(strings.Split(text, " – ")); len(parts) >= 2 {
			return parts
		}
	}
	if parts := cleanSplit(reMultiSpace.Split(text, -1)); len(parts) >= 2 {
		return parts
	}
	if strings.Contains(text, ";") {
		if parts := cleanSplit(strings.Split(text, ";")); len(parts) >= 2 {
			return parts
		}
	}
	if strings.Contains(text, ",") {
		if parts := cleanSplit(strings.Split(text, ",")); len(parts) == expectedFields {
			return parts
		}
	}
	return []string{text}
}

func cleanSplit(raw []string) []string {
	out := make([]string, 0, len(raw))
	for _, p := range raw {
		trimmed := strings.TrimSpace(p)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func parseKeyValuePairs(text string) map[string]string {
	matches := reKeyValue.FindAllStringSubmatch(text, -1)
	if len(matches) == 0 {
		return nil
	}
	out := make(map[string]string, len(matches))
	for _, m := range matches {
		k := normalizeHeaderToken(m[1])
		v := strings.TrimSpace(m[2])
		if k != "" && v != "" {
			out[k] = v
		}
	}
	return out
}

func isValueControlRole(role string) bool {
	switch role {
	case "textbox", "searchbox", "combobox", "spinbutton", "listbox", "slider", "input", "textarea", "select":
		return true
	default:
		return false
	}
}

func isToggleControlRole(role string) bool {
	switch role {
	case "checkbox", "radio", "switch", "menuitemcheckbox", "menuitemradio":
		return true
	default:
		return false
	}
}

func nodeReadableText(n snapshot.Node) string {
	if n.Sensitive {
		return ""
	}
	if snapshot.IsSensitiveField(snapshot.FieldSignals{
		Role:     n.Role,
		Type:     n.InputType,
		Label:    n.Name,
		Value:    n.Value,
		Explicit: n.Sensitive,
	}) {
		return ""
	}
	role := strings.ToLower(strings.TrimSpace(n.Role))
	if isToggleControlRole(role) {
		if val := strings.TrimSpace(n.Value); val != "" {
			return val
		}
		for _, st := range n.State {
			switch strings.ToLower(strings.TrimSpace(st)) {
			case "checked", "selected", "pressed", "on":
				return "true"
			case "unchecked", "not-checked", "off":
				return "false"
			}
		}
		return "false"
	}
	if isValueControlRole(role) {
		if val := strings.TrimSpace(n.Value); val != "" {
			return val
		}
		if name := strings.TrimSpace(n.Name); name != "" {
			return name
		}
	} else {
		if name := strings.TrimSpace(n.Name); name != "" {
			return name
		}
		if val := strings.TrimSpace(n.Value); val != "" {
			return val
		}
	}
	if len(n.Children) == 0 {
		return ""
	}
	parts := make([]string, 0, len(n.Children))
	for _, ch := range n.Children {
		if txt := nodeReadableText(ch); txt != "" {
			parts = append(parts, txt)
		}
	}
	return strings.TrimSpace(strings.Join(parts, " "))
}

func sanitizeExtractedText(raw string, scrubber ports.SecretScrubber) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if scrubber != nil {
		s = scrubber.ScrubString(s)
	}
	s = telemetry.ScrubString(s, false)
	return strings.TrimSpace(s)
}

func coerceFieldValue(raw, fieldType string) any {
	switch fieldType {
	case "integer":
		if iv, ok := parseFlexibleInt(raw); ok {
			return iv
		}
		return raw
	case "number":
		if fv, ok := parseFlexibleFloat(raw); ok {
			return fv
		}
		return raw
	case "boolean":
		if bv, ok := parseFlexibleBool(raw); ok {
			return bv
		}
		return raw
	default:
		return raw
	}
}

func normalizeNumericLiteral(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	neg := false
	if strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")") && len(s) > 2 {
		neg = true
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	s = strings.TrimLeft(s, "$€£¥+")
	s = strings.TrimRight(s, "%")
	s = strings.ReplaceAll(s, ",", "")
	s = strings.ReplaceAll(s, "_", "")
	s = strings.TrimSpace(s)
	if neg && s != "" && !strings.HasPrefix(s, "-") {
		s = "-" + s
	}
	return s
}

func parseFlexibleInt(raw string) (int64, bool) {
	norm := normalizeNumericLiteral(raw)
	if norm == "" {
		return 0, false
	}
	if iv, err := strconv.ParseInt(norm, 10, 64); err == nil {
		return iv, true
	}
	if fv, err := strconv.ParseFloat(norm, 64); err == nil &&
		!math.IsNaN(fv) && !math.IsInf(fv, 0) &&
		fv >= -9223372036854775808.0 && fv < 9223372036854775808.0 &&
		fv == float64(int64(fv)) {
		return int64(fv), true
	}
	return 0, false
}

func parseFlexibleFloat(raw string) (float64, bool) {
	norm := normalizeNumericLiteral(raw)
	if norm == "" {
		return 0, false
	}
	fv, err := strconv.ParseFloat(norm, 64)
	if err != nil || math.IsNaN(fv) || math.IsInf(fv, 0) {
		return 0, false
	}
	return fv, true
}

func parseFlexibleBool(raw string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "true", "yes", "y", "1", "on", "checked", "enabled":
		return true, true
	case "false", "no", "n", "0", "off", "unchecked", "disabled":
		return false, true
	default:
		return false, false
	}
}

// Screenshot runs `browser_screenshot` with fail-closed policy+audit, live ref
// validation (when ref is supplied), CR-007 `snapshot_first`, `screenshot_mode`,
// and context image cap (default 3) enforcement, and image payload validation so
// raw HTML or secrets are never exposed.
func (s *Service) Screenshot(ctx context.Context, target Target, req ScreenshotRequest) (ScreenshotResult, error) {
	ctx, span := s.tracer.Start(ctx, "browser.extract.screenshot")
	defer span.End()

	if err := ctx.Err(); err != nil {
		return ScreenshotResult{}, err
	}

	format := strings.ToLower(strings.TrimSpace(req.Format))
	switch format {
	case "", "png", "jpeg", "webp":
	default:
		return ScreenshotResult{}, fmt.Errorf("%w: unsupported screenshot format %q (allowed: png, jpeg, webp)", ports.ErrInvalidInput, req.Format)
	}

	if err := s.requirePolicyAndAudit(); err != nil {
		s.recordPolicyMetric(ctx, ports.ActionKindRead, ports.PolicyOutcomeDeny, "fail_closed")
		s.emitLog(ctx, target, ToolBrowserScreenshot, routeContext{}, ports.ActionKindRead, "denied")
		s.recordToolMetric(ctx, "denied")
		return ScreenshotResult{}, err
	}

	normRef := snapshot.NormalizeRef(req.Ref)
	callArgs, _ := json.Marshal(map[string]any{
		"ref":       normRef,
		"full_page": req.FullPage,
	})
	call := ports.ToolCall{
		ID:        target.CallID,
		Name:      ToolBrowserScreenshot,
		Arguments: callArgs,
	}
	ann := &ports.ToolAnnotations{ReadOnlyHint: true}

	// Inspect both caller-provided CurrentURL and the live browser/tab/CDP/cached URL
	// before routing, policy evaluation, or capture so sensitive/disallowed pages
	// always fail closed.
	liveURL := s.resolveLiveBrowserURL(ctx, target, nil, nil)
	if liveURL != "" && (isBlockedBrowserURL(liveURL) || isDisallowedRedirectScheme(liveURL)) {
		rm := fallbackRouteMeta(target)
		blockedInfo := actions.BuildPageInfo(liveURL, nil, "", nil, false)
		_, _, _ = s.recordBlockedSite(ctx, target, rm, blockedInfo, call, ann)
		s.emitLog(ctx, target, ToolBrowserScreenshot, rm, ports.ActionKindRead, "blocked")
		s.recordToolMetric(ctx, "blocked")
		return ScreenshotResult{}, ErrSiteBlocked
	}

	plan, err := s.planExecutionTarget(ctx, target, liveURL)
	if err != nil {
		if errors.Is(err, ports.ErrSiteBlocked) {
			blockedURL := firstNonEmpty(plan.resolvedURL, liveURL)
			blockedInfo := actions.BuildPageInfo(blockedURL, nil, "", nil, false)
			_, _, _ = s.recordBlockedSite(ctx, target, plan.routeMeta, blockedInfo, call, ann)
			s.emitLog(ctx, target, ToolBrowserScreenshot, plan.routeMeta, ports.ActionKindRead, "blocked")
			s.recordToolMetric(ctx, "blocked")
			return ScreenshotResult{}, ErrSiteBlocked
		}
		s.emitLog(ctx, target, ToolBrowserScreenshot, plan.routeMeta, ports.ActionKindRead, "error")
		s.recordToolMetric(ctx, "error")
		return ScreenshotResult{}, err
	}
	routeMeta := plan.routeMeta
	browserID := plan.refBrowserID
	if plan.resolvedURL != "" && (liveURL == "" || isAboutBlank(liveURL)) {
		liveURL = plan.resolvedURL
	}

	// If planning matched a cached/routed session not directly on target, inspect its
	// live URL too before policy evaluation so PolicyRequest.Site/Target reflect it.
	if plan.sess != nil && plan.sess != target.BrowserSession {
		if sessURL := s.resolveLiveBrowserURL(ctx, target, plan.sess, nil); sessURL != "" {
			if isBlockedBrowserURL(sessURL) || isDisallowedRedirectScheme(sessURL) {
				blockedInfo := actions.BuildPageInfo(sessURL, nil, "", nil, false)
				_, _, _ = s.recordBlockedSite(ctx, target, routeMeta, blockedInfo, call, ann)
				s.emitLog(ctx, target, ToolBrowserScreenshot, routeMeta, ports.ActionKindRead, "blocked")
				s.recordToolMetric(ctx, "blocked")
				return ScreenshotResult{}, ErrSiteBlocked
			}
			if !isAboutBlank(sessURL) || liveURL == "" {
				liveURL = sessURL
			}
		}
	}

	var refPtr *snapshot.RefTarget
	if normRef != "" && !plan.needsOpen {
		rt, refErr := s.snapshots.ResolveRef(browserID, normRef)
		if refErr != nil {
			s.emitLog(ctx, target, ToolBrowserScreenshot, routeMeta, ports.ActionKindRead, "stale_ref")
			s.recordToolMetric(ctx, "stale_ref")
			return ScreenshotResult{}, refErr
		}
		refPtr = &rt
	}

	effPolicy := resolveScreenshotPolicy(req.Policy, routeMeta.decision)

	pageInfo := actions.BuildPageInfo(liveURL, refPtr, "", nil, false)

	decision, auditID, err := s.authorizeAndAudit(ctx, target, routeMeta, pageInfo, call, ann, true)
	if err != nil {
		s.emitLog(ctx, target, ToolBrowserScreenshot, routeMeta, decision.Kind, outcomeLabel(err))
		s.recordToolMetric(ctx, outcomeLabel(err))
		return ScreenshotResult{}, err
	}

	// Pre-check screenshot routing policy before opening a new remote session.
	// When plan.needsOpen is true, only enforce browser-independent mode refusal
	// (screenshot_mode=disabled) before opening so a session whose own ID already
	// has a snapshot in snapshot.Service is checked against its real snapBrowserID
	// immediately after acquireExecutionTarget.
	if !plan.needsOpen {
		if err := s.snapshots.CheckScreenshotAllowed(browserID, effPolicy); err != nil {
			s.emitLog(ctx, target, ToolBrowserScreenshot, routeMeta, decision.Kind, "denied")
			s.recordToolMetric(ctx, "denied")
			return ScreenshotResult{}, err
		}
	} else if effPolicy != nil && effPolicy.ScreenshotMode == ports.BrowserScreenshotDisabled {
		if err := s.snapshots.CheckScreenshotAllowed(browserID, effPolicy); err != nil {
			s.emitLog(ctx, target, ToolBrowserScreenshot, routeMeta, decision.Kind, "denied")
			s.recordToolMetric(ctx, "denied")
			return ScreenshotResult{}, err
		}
	}

	sess, cdpRunner, routeMeta, effBrowserID, acqErr := s.acquireExecutionTarget(ctx, target, plan, liveURL)
	if acqErr != nil {
		s.emitLog(ctx, target, ToolBrowserScreenshot, routeMeta, decision.Kind, "error")
		s.recordToolMetric(ctx, "error")
		return ScreenshotResult{}, s.scrubError(acqErr)
	}
	var openedSess ports.BrowserSession
	if plan.needsOpen && sess != nil {
		openedSess = sess
	}
	snapBrowserID := effBrowserID
	switch {
	case sess != nil:
		snapBrowserID = snapshotBrowserKey(sess.ID())
	case cdpRunner != nil:
		snapBrowserID = cdpSnapshotBrowserKey(cdpRunner, target.BotID)
	}

	callCtx, cancel := s.deriveTimeout(ctx)
	defer cancel()

	// Re-check live URL after session acquisition (pre-capture) to catch redirects
	// or newly opened sessions landing on a sensitive/disallowed URL.
	preCaptureURL := s.resolveLiveBrowserURL(callCtx, target, sess, cdpRunner)
	if preCaptureURL != "" && (isBlockedBrowserURL(preCaptureURL) || isDisallowedRedirectScheme(preCaptureURL)) {
		for _, id := range collectBrowserAliasIDs(target.browserID(), browserID, snapBrowserID) {
			s.snapshots.DeleteBrowser(id)
			if s.actions != nil {
				s.actions.ClearPageState(id)
			}
		}
		if openedSess != nil {
			s.evictAndCloseSession(target.browserID(), openedSess)
		}
		blockedInfo := actions.BuildPageInfo(preCaptureURL, nil, "", nil, false)
		_, _, _ = s.recordBlockedSite(ctx, target, routeMeta, blockedInfo, call, ann)
		s.emitLog(ctx, target, ToolBrowserScreenshot, routeMeta, decision.Kind, "blocked")
		s.recordToolMetric(ctx, "blocked")
		return ScreenshotResult{}, ErrSiteBlocked
	}
	if preCaptureURL != "" && !isAboutBlank(preCaptureURL) {
		pageInfo = actions.BuildPageInfo(preCaptureURL, refPtr, "", nil, false)
	}

	// Resolve ref and re-check screenshot allowance against the exact snapshot key
	// of the acquired session (critical when plan.needsOpen opened a session with
	// its own ID or when a session reports an empty ID).
	if normRef != "" && refPtr == nil {
		rt, refErr := s.snapshots.ResolveRef(snapBrowserID, normRef)
		if refErr != nil {
			s.emitLog(ctx, target, ToolBrowserScreenshot, routeMeta, decision.Kind, "stale_ref")
			s.recordToolMetric(ctx, "stale_ref")
			return ScreenshotResult{}, refErr
		}
		refPtr = &rt
	}
	if plan.needsOpen || snapBrowserID != browserID {
		if err := s.snapshots.CheckScreenshotAllowed(snapBrowserID, effPolicy); err != nil {
			s.emitLog(ctx, target, ToolBrowserScreenshot, routeMeta, decision.Kind, "denied")
			s.recordToolMetric(ctx, "denied")
			return ScreenshotResult{}, err
		}
	}

	dispatchRef := normRef
	if refPtr != nil && strings.TrimSpace(refPtr.NativeRef) != "" {
		dispatchRef = refPtr.NativeRef
	}

	shotOpts := ports.BrowserScreenshotOpts{
		FullPage: req.FullPage,
		Ref:      dispatchRef,
		Format:   format,
	}
	snapCallOpts := snapshot.Options{
		AccountID: target.AccountID,
		BotID:     target.BotID,
		RunID:     target.RunID,
		Policy:    effPolicy,
	}

	var shot ports.BrowserScreenshot
	var shotErr error
	switch {
	case sess != nil:
		shot, shotErr = s.snapshots.CaptureScreenshotBackend(callCtx, sess, shotOpts, snapCallOpts)
	case cdpRunner != nil:
		adapter := &cdpScreenshotSession{
			runner:    cdpRunner,
			botID:     target.BotID,
			refTarget: refPtr,
		}
		shot, shotErr = s.snapshots.CaptureScreenshotBackend(callCtx, adapter, shotOpts, snapCallOpts)
	default:
		shotErr = ErrNoBrowserTarget
	}
	if shotErr != nil {
		if snapshot.IsStaleRef(shotErr) {
			s.emitLog(ctx, target, ToolBrowserScreenshot, routeMeta, decision.Kind, "stale_ref")
			s.recordToolMetric(ctx, "stale_ref")
			return ScreenshotResult{}, shotErr
		}
		outcome := "error"
		var polErr *snapshot.ScreenshotPolicyError
		if errors.As(shotErr, &polErr) || errors.Is(shotErr, ports.ErrScreenshotDisabled) {
			outcome = "denied"
		}
		s.emitLog(ctx, target, ToolBrowserScreenshot, routeMeta, decision.Kind, outcome)
		s.recordToolMetric(ctx, outcome)
		return ScreenshotResult{}, s.scrubError(shotErr)
	}

	// Post-capture live URL check: if the page navigated to a sensitive or
	// disallowed URL during capture, fail closed before returning any bytes.
	postCaptureURL := s.resolveLiveBrowserURL(callCtx, target, sess, cdpRunner)
	if postCaptureURL != "" && (isBlockedBrowserURL(postCaptureURL) || isDisallowedRedirectScheme(postCaptureURL)) {
		s.snapshots.ReleaseScreenshotSlot(snapBrowserID)
		for _, id := range collectBrowserAliasIDs(target.browserID(), browserID, snapBrowserID) {
			s.snapshots.DeleteBrowser(id)
			if s.actions != nil {
				s.actions.ClearPageState(id)
			}
		}
		if openedSess != nil {
			s.evictAndCloseSession(target.browserID(), openedSess)
		}
		blockedInfo := actions.BuildPageInfo(postCaptureURL, nil, "", nil, false)
		_, _, _ = s.recordBlockedSite(ctx, target, routeMeta, blockedInfo, call, ann)
		s.emitLog(ctx, target, ToolBrowserScreenshot, routeMeta, decision.Kind, "blocked")
		s.recordToolMetric(ctx, "blocked")
		return ScreenshotResult{}, ErrSiteBlocked
	}
	if postCaptureURL != "" && !isAboutBlank(postCaptureURL) {
		pageInfo = actions.BuildPageInfo(postCaptureURL, refPtr, "", nil, false)
	}

	// Never expose raw HTML or invalid/oversized payloads through browser_screenshot.
	if err := validateScreenshotPayload(shot, s.maxScreenshotBytes); err != nil {
		s.snapshots.ReleaseScreenshotSlot(snapBrowserID)
		s.emitLog(ctx, target, ToolBrowserScreenshot, routeMeta, decision.Kind, "error")
		s.recordToolMetric(ctx, "error")
		return ScreenshotResult{}, err
	}

	s.recordBrowserTaint(target, routeMeta.backendKind, ToolBrowserScreenshot)

	mimeType := firstNonEmpty(shot.MIMEType, "image/png")
	limit := snapshot.DefaultMaxContextScreenshots
	if effPolicy != nil && effPolicy.MaxContextScreenshots > 0 {
		limit = effPolicy.MaxContextScreenshots
	}
	count := s.snapshots.ScreenshotCount(snapBrowserID)

	res := ScreenshotResult{
		OK:           true,
		Action:       ToolBrowserScreenshot,
		URL:          pageInfo.URL,
		Ref:          normRef,
		BackendKind:  routeMeta.backendKind,
		Tier:         routeMeta.tier,
		RoutingMode:  routeMeta.routingMode,
		ActionKind:   decision.Kind,
		AuditID:      auditID,
		MIMEType:     mimeType,
		Data:         slices.Clone(shot.Data),
		Width:        shot.Width,
		Height:       shot.Height,
		Bytes:        len(shot.Data),
		ContextCount: count,
		ContextLimit: limit,
		Summary:      fmt.Sprintf("Captured %s screenshot (%d bytes, %d/%d in context)", mimeType, len(shot.Data), count, limit),
		Tainted:      true,
	}
	span.SetStatus(codes.Ok, "ok")
	s.emitLog(ctx, target, ToolBrowserScreenshot, routeMeta, decision.Kind, "ok", slog.Int("bytes", len(shot.Data)))
	s.recordToolMetric(ctx, "ok")
	return res, nil
}

func resolveScreenshotPolicy(override *snapshot.Policy, dec *ports.RouteDecision) *snapshot.Policy {
	if override != nil {
		cp := *override
		return &cp
	}
	if dec == nil {
		return nil
	}
	sf := dec.SnapshotFirst
	mode := dec.ScreenshotMode
	if mode == "" {
		mode = ports.BrowserScreenshotOnDemand
	}
	return &snapshot.Policy{
		SnapshotFirst:         &sf,
		ScreenshotMode:        mode,
		MaxContextScreenshots: snapshot.DefaultMaxContextScreenshots,
	}
}

func validateScreenshotPayload(shot ports.BrowserScreenshot, maxBytes int) error {
	if len(shot.Data) == 0 {
		return fmt.Errorf("%w: screenshot payload is empty", ports.ErrBackendUnavailable)
	}
	if maxBytes > 0 && len(shot.Data) > maxBytes {
		return fmt.Errorf("%w: screenshot exceeds max %d bytes", ports.ErrInvalidInput, maxBytes)
	}
	mime := strings.ToLower(strings.TrimSpace(shot.MIMEType))
	if mime != "" {
		if !strings.HasPrefix(mime, "image/") || strings.Contains(mime, "svg") || strings.Contains(mime, "html") {
			return fmt.Errorf("%w: disallowed screenshot mime type %q", ports.ErrInvalidInput, shot.MIMEType)
		}
	}
	// Reject HTML/script payloads regardless of declared MIME type.
	prefix := strings.ToLower(strings.TrimSpace(string(shot.Data[:min(len(shot.Data), 64)])))
	if strings.HasPrefix(prefix, "<!doctype") ||
		strings.HasPrefix(prefix, "<html") ||
		strings.HasPrefix(prefix, "<script") ||
		strings.HasPrefix(prefix, "<svg") ||
		strings.HasPrefix(prefix, "<?xml") {
		return fmt.Errorf("%w: screenshot payload must be a raster image, not markup", ports.ErrInvalidInput)
	}
	return nil
}

// RegisterTools registers browser_extract, browser_screenshot, browser_upload,
// browser_download, and browser_tabs on reg with untrusted browser provenance,
// JSON schemas, and secret-free event-log summaries.
func (s *Service) RegisterTools(reg *loop.ToolRegistry, resolve TargetResolver) error {
	if reg == nil {
		return fmt.Errorf("%w: tool registry is required", ports.ErrInvalidInput)
	}
	if resolve == nil {
		return fmt.Errorf("%w: target resolver is required", ports.ErrInvalidInput)
	}

	type toolSpec struct {
		name    string
		desc    string
		schema  json.RawMessage
		ann     *ports.ToolAnnotations
		kind    ports.ActionKind
		replace bool
		handler loop.ToolHandler
	}

	specs := []toolSpec{
		{
			name:    ToolBrowserExtract,
			desc:    "Deterministically extract structured rows matching a schema from an accessibility table or list without another model call.",
			schema:  json.RawMessage(`{"type":"object","properties":{"ref":{"type":"string"},"schema":{"type":"object"},"max_rows":{"type":"integer","minimum":1}},"required":["schema"]}`),
			ann:     &ports.ToolAnnotations{ReadOnlyHint: true},
			kind:    ports.ActionKindRead,
			handler: s.makeExtractHandler(resolve),
		},
		{
			name:    ToolBrowserScreenshot,
			desc:    "Capture an on-demand raster screenshot when permitted by routing policy (subject to snapshot_first, screenshot_mode, and context image caps).",
			schema:  json.RawMessage(`{"type":"object","properties":{"ref":{"type":"string"},"full_page":{"type":"boolean"},"format":{"type":"string","enum":["png","jpeg","webp"]}}}`),
			ann:     &ports.ToolAnnotations{ReadOnlyHint: true},
			kind:    ports.ActionKindRead,
			replace: true,
			handler: s.makeScreenshotHandler(resolve),
		},
		{
			name:    ToolBrowserUpload,
			desc:    "Attach one or more files strictly inside the bot workspace to a live file-input ref from browser_snapshot.",
			schema:  json.RawMessage(`{"type":"object","properties":{"ref":{"type":"string"},"paths":{"type":"array","items":{"type":"string"},"minItems":1}},"required":["ref","paths"]}`),
			ann:     &ports.ToolAnnotations{ReadOnlyHint: false, OpenWorldHint: boolPtr(true)},
			kind:    ports.ActionKindChange,
			handler: s.makeUploadHandler(resolve),
		},
		{
			name:    ToolBrowserDownload,
			desc:    "Trigger and save a browser file download strictly inside the bot workspace.",
			schema:  json.RawMessage(`{"type":"object","properties":{"ref":{"type":"string"},"dest_path":{"type":"string"},"filename":{"type":"string"}}}`),
			ann:     &ports.ToolAnnotations{ReadOnlyHint: false, OpenWorldHint: boolPtr(true)},
			kind:    ports.ActionKindChange,
			handler: s.makeDownloadHandler(resolve),
		},
		{
			name:    ToolBrowserTabs,
			desc:    "List visible/consented browser tabs or open, switch, or close a tab.",
			schema:  json.RawMessage(`{"type":"object","properties":{"action":{"type":"string","enum":["list","new","switch","close"]},"tab_id":{"type":"string"},"url":{"type":"string"}}}`),
			ann:     &ports.ToolAnnotations{ReadOnlyHint: false, OpenWorldHint: boolPtr(true)},
			kind:    ports.ActionKindChange,
			handler: s.makeTabsHandler(resolve),
		},
	}

	for _, sp := range specs {
		opts := []loop.ToolOption{
			loop.WithDescription(sp.desc),
			loop.WithInputSchema(sp.schema),
			loop.WithClass(loop.ToolClassBuiltin),
			loop.WithUntrusted(string(taint.SourceBrowser)),
			loop.WithActionKind(sp.kind),
		}
		var err error
		if sp.replace {
			err = reg.Replace(sp.name, sp.handler, sp.ann, opts...)
		} else {
			err = reg.Register(sp.name, sp.handler, sp.ann, opts...)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) makeExtractHandler(resolve TargetResolver) loop.ToolHandler {
	return func(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		var args ExtractRequest
		if err := decodeToolArgs(tc.Call.Arguments, &args); err != nil {
			return invalidArgsResult(ToolBrowserExtract, err), nil
		}
		target, err := resolveWithToolContext(ctx, resolve, tc)
		if err != nil {
			return errorToolResult(ToolBrowserExtract, err), nil
		}
		res, err := s.Extract(ctx, target, args)
		if err != nil {
			return errorToolResult(ToolBrowserExtract, err), nil
		}
		payload, err := json.Marshal(res)
		if err != nil {
			return errorToolResult(ToolBrowserExtract, fmt.Errorf("marshal extract result: %w", err)), nil
		}
		return loop.ToolResult{
			Content:   string(payload),
			Untrusted: true,
			Source:    string(taint.SourceBrowser),
			Summary:   snapshot.SanitizeForEventLog(res.Summary),
			Metadata: map[string]string{
				"action":          res.Action,
				"browser_backend": string(res.BackendKind),
				"row_count":       strconv.Itoa(res.RowCount),
				"audit_id":        res.AuditID,
				"tainted":         "true",
			},
		}, nil
	}
}

func (s *Service) makeScreenshotHandler(resolve TargetResolver) loop.ToolHandler {
	return func(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		var args ScreenshotRequest
		if err := decodeToolArgs(tc.Call.Arguments, &args); err != nil {
			return invalidArgsResult(ToolBrowserScreenshot, err), nil
		}
		target, err := resolveWithToolContext(ctx, resolve, tc)
		if err != nil {
			return errorToolResult(ToolBrowserScreenshot, err), nil
		}
		res, err := s.Screenshot(ctx, target, args)
		if err != nil {
			return errorToolResult(ToolBrowserScreenshot, err), nil
		}
		dataURI := fmt.Sprintf("data:%s;base64,%s", res.MIMEType, base64.StdEncoding.EncodeToString(res.Data))
		return loop.ToolResult{
			Content:   dataURI,
			Untrusted: true,
			Source:    string(taint.SourceBrowser),
			Summary:   snapshot.SanitizeForEventLog(res.Summary),
			Metadata: map[string]string{
				"action":          res.Action,
				"browser_backend": string(res.BackendKind),
				"mime_type":       res.MIMEType,
				"bytes":           strconv.Itoa(res.Bytes),
				"context_count":   strconv.Itoa(res.ContextCount),
				"context_limit":   strconv.Itoa(res.ContextLimit),
				"audit_id":        res.AuditID,
				"tainted":         "true",
			},
		}, nil
	}
}

func (s *Service) makeUploadHandler(resolve TargetResolver) loop.ToolHandler {
	return func(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		var args UploadRequest
		if err := decodeToolArgs(tc.Call.Arguments, &args); err != nil {
			return invalidArgsResult(ToolBrowserUpload, err), nil
		}
		target, err := resolveWithToolContext(ctx, resolve, tc)
		if err != nil {
			return errorToolResult(ToolBrowserUpload, err), nil
		}
		res, err := s.Upload(ctx, target, args)
		if err != nil {
			return errorToolResult(ToolBrowserUpload, err), nil
		}
		payload, err := json.Marshal(res)
		if err != nil {
			return errorToolResult(ToolBrowserUpload, fmt.Errorf("marshal upload result: %w", err)), nil
		}
		return loop.ToolResult{
			Content:   string(payload),
			Untrusted: true,
			Source:    string(taint.SourceBrowser),
			Summary:   snapshot.SanitizeForEventLog(res.Summary),
			Metadata: map[string]string{
				"action":          res.Action,
				"browser_backend": string(res.BackendKind),
				"file_count":      strconv.Itoa(len(res.WorkspacePaths)),
				"audit_id":        res.AuditID,
				"tainted":         "true",
			},
		}, nil
	}
}

func (s *Service) makeDownloadHandler(resolve TargetResolver) loop.ToolHandler {
	return func(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		var args DownloadRequest
		if err := decodeToolArgs(tc.Call.Arguments, &args); err != nil {
			return invalidArgsResult(ToolBrowserDownload, err), nil
		}
		target, err := resolveWithToolContext(ctx, resolve, tc)
		if err != nil {
			return errorToolResult(ToolBrowserDownload, err), nil
		}
		res, err := s.Download(ctx, target, args)
		if err != nil {
			return errorToolResult(ToolBrowserDownload, err), nil
		}
		payload, err := json.Marshal(res)
		if err != nil {
			return errorToolResult(ToolBrowserDownload, fmt.Errorf("marshal download result: %w", err)), nil
		}
		return loop.ToolResult{
			Content:   string(payload),
			Untrusted: true,
			Source:    string(taint.SourceBrowser),
			Summary:   snapshot.SanitizeForEventLog(res.Summary),
			Metadata: map[string]string{
				"action":          res.Action,
				"browser_backend": string(res.BackendKind),
				"workspace_path":  res.WorkspacePath,
				"bytes":           strconv.FormatInt(res.Size, 10),
				"audit_id":        res.AuditID,
				"tainted":         "true",
			},
		}, nil
	}
}

func (s *Service) makeTabsHandler(resolve TargetResolver) loop.ToolHandler {
	return func(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		var args TabsRequest
		if err := decodeToolArgs(tc.Call.Arguments, &args); err != nil {
			return invalidArgsResult(ToolBrowserTabs, err), nil
		}
		target, err := resolveWithToolContext(ctx, resolve, tc)
		if err != nil {
			return errorToolResult(ToolBrowserTabs, err), nil
		}
		res, err := s.Tabs(ctx, target, args)
		if err != nil {
			return errorToolResult(ToolBrowserTabs, err), nil
		}
		payload, err := json.Marshal(res)
		if err != nil {
			return errorToolResult(ToolBrowserTabs, fmt.Errorf("marshal tabs result: %w", err)), nil
		}
		return loop.ToolResult{
			Content:   string(payload),
			Untrusted: true,
			Source:    string(taint.SourceBrowser),
			Summary:   snapshot.SanitizeForEventLog(res.Summary),
			Metadata: map[string]string{
				"action":          res.Action,
				"browser_backend": string(res.BackendKind),
				"tab_count":       strconv.Itoa(len(res.Tabs)),
				"audit_id":        res.AuditID,
				"tainted":         "true",
			},
		}, nil
	}
}

// --- Shared policy, audit, routing, taint, and telemetry helpers ---

func (s *Service) requirePolicyAndAudit() error {
	if s.policy == nil {
		return &actions.PolicyDeniedError{
			Outcome: ports.PolicyOutcomeDeny,
			Step:    "fail_closed",
			Reason:  "policy engine is not configured",
		}
	}
	if s.audit == nil {
		return fmt.Errorf("%w: audit recorder is not configured", ErrAuditUnavailable)
	}
	return nil
}

func (s *Service) authorizeAndAudit(
	ctx context.Context,
	target Target,
	routeMeta routeContext,
	pageInfo actions.PageInfo,
	call ports.ToolCall,
	ann *ports.ToolAnnotations,
	readOnly bool,
) (ports.PolicyDecision, string, error) {
	if err := s.requirePolicyAndAudit(); err != nil {
		return ports.PolicyDecision{Outcome: ports.PolicyOutcomeDeny}, "", err
	}

	kind := pageInfo.Classify(call, ann)
	tainted := target.Tainted
	if !tainted && s.taintTracker != nil && strings.TrimSpace(target.RunID) != "" {
		if t, tErr := s.taintTracker.Tainted(ctx, target.RunID); tErr == nil && t {
			tainted = true
		}
	}

	meta := pageInfo.Metadata()
	meta["browser_backend"] = string(routeMeta.backendKind)
	meta["browser_tier"] = string(routeMeta.tier)
	meta["routing_mode"] = string(routeMeta.routingMode)

	accountID := resolveAccountID(ctx, target.AccountID)
	mode := target.Mode
	if mode == "" {
		mode = ports.PolicyModeAsk
	}

	polReq := ports.PolicyRequest{
		AccountID:      accountID,
		BotID:          strings.TrimSpace(target.BotID),
		ConversationID: strings.TrimSpace(target.ConversationID),
		RunID:          strings.TrimSpace(target.RunID),
		Origin:         strings.TrimSpace(target.Origin),
		Mode:           mode,
		Tainted:        tainted,
		Call:           call,
		Kind:           kind,
		Site:           pageInfo.Site,
		Target:         firstNonEmpty(pageInfo.URL, pageInfo.URLPath),
		ReadOnlyHint:   readOnly,
		Metadata:       meta,
	}

	decision, polErr := s.policy.Decide(ctx, polReq)
	if polErr != nil {
		denyDec := ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeDeny,
			Kind:    kind,
			Step:    "policy_error",
			Reason:  "policy evaluation failed",
		}
		_, _ = s.recordAuditRow(ctx, accountID, target, routeMeta, pageInfo, call, denyDec, "", "", "denied")
		if !s.policyEmitsMetrics {
			s.recordPolicyMetric(ctx, kind, ports.PolicyOutcomeDeny, denyDec.Step)
		}
		return denyDec, "", &actions.PolicyDeniedError{
			Outcome: ports.PolicyOutcomeDeny,
			Kind:    kind,
			Step:    "policy_error",
			Reason:  polErr.Error(),
			Cause:   polErr,
		}
	}

	if decision.Kind == "" {
		decision.Kind = kind
	}
	taintShortCircuit := s.policyIsTaintGuard && decision.Step == taint.StepTaint &&
		(strings.HasPrefix(decision.RuleID, "taint_hard_block:") ||
			strings.HasPrefix(decision.RuleID, "hard_block:") ||
			decision.Reason == taint.ReasonHardBlock)
	if !s.policyEmitsMetrics || taintShortCircuit {
		s.recordPolicyMetric(ctx, decision.Kind, decision.Outcome, decision.Step)
	}

	var (
		approvalID     string
		approvalAnswer ports.ApprovalAnswerKind
	)

	switch decision.Outcome {
	case ports.PolicyOutcomeAllow:
	case ports.PolicyOutcomeDeny:
		_, _ = s.recordAuditRow(ctx, accountID, target, routeMeta, pageInfo, call, decision, "", "", "denied")
		return decision, "", &actions.PolicyDeniedError{
			Outcome: decision.Outcome,
			Kind:    decision.Kind,
			RuleID:  decision.RuleID,
			Step:    decision.Step,
			Reason:  decision.Reason,
		}
	case ports.PolicyOutcomeAsk:
		if s.approvals == nil {
			denyDec := decision
			denyDec.Outcome = ports.PolicyOutcomeDeny
			denyDec.Reason = firstNonEmpty(decision.Reason, "approvals handler is not configured")
			_, _ = s.recordAuditRow(ctx, accountID, target, routeMeta, pageInfo, call, denyDec, "", "", "approval_denied")
			return decision, "", &actions.PolicyDeniedError{
				Outcome: ports.PolicyOutcomeAsk,
				Kind:    decision.Kind,
				RuleID:  decision.RuleID,
				Step:    decision.Step,
				Reason:  "approvals handler is not configured",
				Cause:   ErrApprovalDenied,
			}
		}
		ans, awaitErr := s.approvals.Await(ctx, ports.ApprovalRequest{
			AccountID:      accountID,
			BotID:          strings.TrimSpace(target.BotID),
			ConversationID: strings.TrimSpace(target.ConversationID),
			RunID:          strings.TrimSpace(target.RunID),
			Call:           call,
			Decision:       decision,
			Summary:        fmt.Sprintf("Approve %s (%s) on %s", call.Name, decision.Kind, firstNonEmpty(pageInfo.Site, pageInfo.URLPath, "browser")),
			Metadata:       meta,
		})
		if awaitErr != nil {
			_, _ = s.recordAuditRow(ctx, accountID, target, routeMeta, pageInfo, call, decision, "", ports.ApprovalDeny, "approval_denied")
			return decision, "", &actions.PolicyDeniedError{
				Outcome: ports.PolicyOutcomeAsk,
				Kind:    decision.Kind,
				RuleID:  decision.RuleID,
				Step:    decision.Step,
				Reason:  awaitErr.Error(),
				Cause:   fmt.Errorf("%w: %v", ErrApprovalDenied, awaitErr),
			}
		}
		approvalID = ans.ApprovalID
		approvalAnswer = ans.Kind
		if !ans.Allowed || !ans.Kind.Allowed() {
			_, _ = s.recordAuditRow(ctx, accountID, target, routeMeta, pageInfo, call, decision, approvalID, approvalAnswer, "approval_denied")
			return decision, "", &actions.PolicyDeniedError{
				Outcome: ports.PolicyOutcomeAsk,
				Kind:    decision.Kind,
				RuleID:  decision.RuleID,
				Step:    decision.Step,
				Reason:  "denied by approver",
				Cause:   ErrApprovalDenied,
			}
		}
	default:
		denyDec := ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeDeny,
			Kind:    decision.Kind,
			Step:    "fail_closed",
			Reason:  fmt.Sprintf("unknown policy outcome %q", decision.Outcome),
		}
		_, _ = s.recordAuditRow(ctx, accountID, target, routeMeta, pageInfo, call, denyDec, "", "", "denied")
		return denyDec, "", &actions.PolicyDeniedError{
			Outcome: ports.PolicyOutcomeDeny,
			Kind:    decision.Kind,
			Step:    "fail_closed",
			Reason:  denyDec.Reason,
		}
	}

	auditID, auditErr := s.recordAuditRow(ctx, accountID, target, routeMeta, pageInfo, call, decision, approvalID, approvalAnswer, "allowed")
	if auditErr != nil {
		return decision, "", fmt.Errorf("%w: %v", ErrAuditUnavailable, auditErr)
	}
	return decision, auditID, nil
}

func (s *Service) recordBlockedSite(
	ctx context.Context,
	target Target,
	routeMeta routeContext,
	pageInfo actions.PageInfo,
	call ports.ToolCall,
	ann *ports.ToolAnnotations,
) (ports.PolicyDecision, string, error) {
	kind := pageInfo.Classify(call, ann)
	dec := ports.PolicyDecision{
		Outcome: ports.PolicyOutcomeDeny,
		Kind:    kind,
		RuleID:  "hard_block:sensitive_site",
		Step:    "hard_block",
		Reason:  "blocked sensitive or restricted browser site",
	}
	s.recordPolicyMetric(ctx, kind, ports.PolicyOutcomeDeny, "hard_block")
	if s.audit == nil {
		return dec, "", ErrAuditUnavailable
	}
	accountID := resolveAccountID(ctx, target.AccountID)
	id, err := s.recordAuditRow(ctx, accountID, target, routeMeta, pageInfo, call, dec, "", "", "blocked")
	return dec, id, err
}

func (s *Service) recordPathEscapeRefusal(
	ctx context.Context,
	target Target,
	toolName string,
	pageInfo actions.PageInfo,
	call ports.ToolCall,
) {
	rm := fallbackRouteMeta(target)
	dec := ports.PolicyDecision{
		Outcome: ports.PolicyOutcomeDeny,
		Kind:    ports.ActionKindChange,
		RuleID:  "hard_block:workspace_path_escape",
		Step:    "hard_block",
		Reason:  "path outside bot workspace refused",
	}
	s.recordPolicyMetric(ctx, ports.ActionKindChange, ports.PolicyOutcomeDeny, "hard_block")
	if s.audit != nil {
		accountID := resolveAccountID(ctx, target.AccountID)
		_, _ = s.recordAuditRow(ctx, accountID, target, rm, pageInfo, call, dec, "", "", "path_escape")
	}
	s.emitLog(ctx, target, toolName, rm, ports.ActionKindChange, "path_escape")
	s.recordToolMetric(ctx, "denied")
}

func (s *Service) recordAuditRow(
	ctx context.Context,
	accountID string,
	target Target,
	routeMeta routeContext,
	pageInfo actions.PageInfo,
	call ports.ToolCall,
	decision ports.PolicyDecision,
	approvalID string,
	approvalAnswer ports.ApprovalAnswerKind,
	outcome string,
) (string, error) {
	if s.audit == nil {
		return "", fmt.Errorf("%w: audit recorder is not configured", ErrAuditUnavailable)
	}
	actor := ""
	if strings.TrimSpace(target.BotID) != "" {
		actor = "bot:" + strings.TrimSpace(target.BotID)
	}
	return s.audit.Record(ctx, actions.AuditEntry{
		AccountID:      accountID,
		BotID:          strings.TrimSpace(target.BotID),
		ConversationID: strings.TrimSpace(target.ConversationID),
		RunID:          strings.TrimSpace(target.RunID),
		Actor:          actor,
		Origin:         strings.TrimSpace(target.Origin),
		CallID:         strings.TrimSpace(call.ID),
		ToolName:       call.Name,
		Kind:           decision.Kind,
		Decision:       decision,
		ApprovalID:     approvalID,
		ApprovalAnswer: approvalAnswer,
		Target:         firstNonEmpty(pageInfo.URL, pageInfo.URLPath),
		BrowserBackend: routeMeta.backendKind,
		BrowserTier:    routeMeta.tier,
		RoutingMode:    routeMeta.routingMode,
		Outcome:        outcome,
		At:             s.clock.Now().UTC(),
	})
}

func snapshotBrowserKey(id string) string {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" {
		return "default"
	}
	return trimmed
}

// cdpSnapshotBrowserKey matches snapshot.Service.CaptureCDP's browser-key
// derivation: normalize runner.ID(), and when it resolves to "default" while a
// non-empty BotID is available (from target.BotID or runner.BotID()), key by
// that BotID so refs, snapshot_first, and screenshot budgets never drift.
func cdpSnapshotBrowserKey(runner snapshot.CDPRunner, targetBotID string) string {
	if runner == nil {
		return "default"
	}
	browserID := snapshotBrowserKey(runner.ID())
	botID := firstNonEmpty(targetBotID, runner.BotID())
	if botID != "" && browserID == "default" {
		return botID
	}
	return browserID
}

func decisionAllowsBackend(dec ports.RouteDecision, kind ports.BrowserBackendKind) bool {
	if dec.BackendKind == "" && len(dec.FallbackOrder) == 0 {
		return true
	}
	if dec.BackendKind == kind {
		return true
	}
	return slices.Contains(dec.FallbackOrder, kind)
}

type planOptions struct {
	requireBrowserSession bool
	preserveAboutBlank    bool
	allowBlockedLiveTab   bool
}

func preAttachedSessionAllowed(
	dec ports.RouteDecision,
	kind ports.BrowserBackendKind,
	callerPreferred ports.BrowserBackendKind,
	explicitDecision bool,
) bool {
	if decisionAllowsBackend(dec, kind) {
		return true
	}
	if explicitDecision || callerPreferred != "" {
		return false
	}
	if dec.Locked || strings.TrimSpace(dec.MatchedRuleID) != "" {
		return false
	}
	if dec.Mode != ports.BrowserRoutingModeAuto {
		return false
	}
	if !strings.EqualFold(strings.TrimSpace(dec.MatchedScope), "default") {
		return false
	}
	if (dec.Tier == "" || dec.Tier == ports.BrowserTierStateless) &&
		(dec.BackendKind == ports.BrowserBackendPlaywrightMCP || dec.BackendKind == ports.BrowserBackendBoxChromeDP) {
		return true
	}
	return false
}

func (s *Service) resolveSnapshotBrowserID(target Target) string {
	switch {
	case target.BrowserSession != nil:
		return snapshotBrowserKey(target.BrowserSession.ID())
	case target.CDPSession != nil:
		return cdpSnapshotBrowserKey(target.CDPSession, target.BotID)
	}
	logicalID := target.browserID()
	s.mu.RLock()
	aliased := s.sessionBrowserIDs[logicalID]
	s.mu.RUnlock()
	if aliased != "" {
		return aliased
	}
	return snapshotBrowserKey(logicalID)
}

// routerBlankFallbackURL is an RFC 2606 non-routable placeholder used solely
// when s.router.Resolve rejects "about:blank" because ports.IsSensitiveBrowserURL
// blocks the "about:" prefix, allowing org/bot routing policy, offline checks
// (ErrHostOfflineLocalOnly), and preAttachedSessionAllowed to still run.
const routerBlankFallbackURL = "https://blank.invalid/"

func (s *Service) resolveRouterURL(ctx context.Context, req ports.RouteRequest) (ports.RouteDecision, error) {
	dec, err := s.router.Resolve(ctx, req)
	if err != nil && isAboutBlank(req.URL) && errors.Is(err, ports.ErrSiteBlocked) {
		fallbackReq := req
		fallbackReq.URL = routerBlankFallbackURL
		return s.router.Resolve(ctx, fallbackReq)
	}
	return dec, err
}

func (s *Service) planExecutionTarget(ctx context.Context, target Target, actionURL string) (executionPlan, error) {
	return s.planExecutionTargetWithOptions(ctx, target, actionURL, planOptions{})
}

func (s *Service) planExecutionTargetWithOptions(
	ctx context.Context,
	target Target,
	actionURL string,
	opts planOptions,
) (executionPlan, error) {
	cachedSess, cachedKind := s.findAnyCachedSessionWithKind(target.browserID())
	var existingSess ports.BrowserSession
	if target.BrowserSession != nil {
		existingSess = target.BrowserSession
	} else if cachedSess != nil {
		existingSess = cachedSess
	}
	hasExistingBrowserSession := existingSess != nil
	hasExisting := hasExistingBrowserSession || (!opts.requireBrowserSession && target.CDPSession != nil)
	canAllowBlockedLiveTab := opts.allowBlockedLiveTab && hasExistingBrowserSession

	// Resolve effective live routeURL when actionURL is omitted or about:blank,
	// and validate it against the sensitive-site blocklist and disallowed schemes
	// BEFORE calling s.router.Resolve or touching any session handle.
	// - preserveAboutBlank (explicit Tabs new/switch to about:blank): keep
	//   "about:blank" for s.router.Resolve / policy / audit while still failing
	//   closed if the live active tab is on a blocked site or disallowed scheme.
	// - canAllowBlockedLiveTab (Tabs list or blocked-tab close on an existing
	//   BrowserSession with omitted CurrentURL): read the BrowserSession's active
	//   tab directly (never letting stale actions.CachedURL / CDPSession erase a
	//   non-blocked BrowserSession tab) and substitute "about:blank" when blocked
	//   so s.router.Resolve still enforces backend/offline policy.
	routeURL := strings.TrimSpace(actionURL)
	if opts.preserveAboutBlank && isAboutBlank(routeURL) {
		var live string
		if opts.requireBrowserSession && existingSess != nil {
			live = activeBrowserSessionURL(ctx, existingSess)
		}
		if live == "" {
			live = s.resolveLiveBrowserURL(ctx, target, nil, nil)
		}
		if live != "" && (isBlockedBrowserURL(live) || isDisallowedRedirectScheme(live)) {
			return executionPlan{
				routeMeta:    fallbackRouteMeta(target),
				refBrowserID: s.resolveSnapshotBrowserID(target),
				resolvedURL:  live,
			}, ports.ErrSiteBlocked
		}
		routeURL = "about:blank"
	} else if canAllowBlockedLiveTab && routeURL == "" {
		sessLive := activeBrowserSessionURL(ctx, existingSess)
		switch {
		case sessLive != "" && (isBlockedBrowserURL(sessLive) || isDisallowedRedirectScheme(sessLive)):
			routeURL = "about:blank"
		case sessLive != "" && !isAboutBlank(sessLive):
			routeURL = sessLive
		case isAboutBlank(sessLive):
			routeURL = "about:blank"
		default:
			if live := s.resolveLiveBrowserURL(ctx, target, nil, nil); live != "" && !isAboutBlank(live) {
				routeURL = live
			}
		}
	} else if routeURL == "" || isAboutBlank(routeURL) {
		if live := s.resolveLiveBrowserURL(ctx, target, nil, nil); live != "" && !isAboutBlank(live) {
			routeURL = live
		} else {
			routeURL = ""
		}
	}
	if routeURL != "" && (isBlockedBrowserURL(routeURL) || isDisallowedRedirectScheme(routeURL)) {
		return executionPlan{
			routeMeta:    fallbackRouteMeta(target),
			refBrowserID: s.resolveSnapshotBrowserID(target),
			resolvedURL:  routeURL,
		}, ports.ErrSiteBlocked
	}

	// Resolve routing policy whenever target.RouteDecision is given or s.router
	// is configured with a non-empty route URL (or when opening a new session).
	// Never synthesize RouteRequest.PreferredBackend from a pre-attached handle
	// and never call s.router.Resolve with an empty URL on blank sessions.
	var resolvedDec *ports.RouteDecision
	explicitDecision := target.RouteDecision != nil
	if explicitDecision {
		cp := *target.RouteDecision
		resolvedDec = &cp
	} else if s.router != nil {
		if routeURL != "" {
			hostOnline := true
			if target.HostOnline != nil {
				hostOnline = *target.HostOnline
			}
			routeReq := ports.RouteRequest{
				AccountID:        resolveAccountID(ctx, target.AccountID),
				BotID:            strings.TrimSpace(target.BotID),
				URL:              routeURL,
				RunOrigin:        strings.TrimSpace(target.Origin),
				Placement:        strings.TrimSpace(target.Placement),
				HostOnline:       hostOnline,
				PreferredBackend: target.PreferredBackend,
			}
			dec, err := s.resolveRouterURL(ctx, routeReq)
			if err != nil && canAllowBlockedLiveTab && errors.Is(err, ports.ErrSiteBlocked) && !isAboutBlank(routeURL) {
				routeURL = "about:blank"
				routeReq.URL = routeURL
				dec, err = s.resolveRouterURL(ctx, routeReq)
			}
			if err != nil {
				return executionPlan{
					routeMeta:    fallbackRouteMeta(target),
					refBrowserID: s.resolveSnapshotBrowserID(target),
					resolvedURL:  routeURL,
				}, err
			}
			resolvedDec = &dec
		} else if !hasExisting {
			return executionPlan{
				routeMeta:    fallbackRouteMeta(target),
				refBrowserID: s.resolveSnapshotBrowserID(target),
				resolvedURL:  routeURL,
			}, fmt.Errorf("%w: browser routing requires a non-empty target URL when opening a new session", ports.ErrInvalidInput)
		}
	}

	if target.BrowserSession != nil {
		kind := target.BrowserSession.BackendKind()
		if kind == "" {
			kind = ports.BrowserBackendPlaywrightMCP
		}
		if resolvedDec == nil || preAttachedSessionAllowed(*resolvedDec, kind, target.PreferredBackend, explicitDecision) {
			rm := routeContext{
				backendKind: kind,
				tier:        kind.DefaultTier(),
				routingMode: target.RoutingMode,
				decision:    resolvedDec,
			}
			if resolvedDec != nil {
				if resolvedDec.Tier != "" && kind == resolvedDec.BackendKind {
					rm.tier = resolvedDec.Tier
				}
				if rm.routingMode == "" {
					rm.routingMode = resolvedDec.Mode
				}
			}
			if rm.routingMode == "" {
				rm.routingMode = ports.BrowserRoutingModeAuto
			}
			return executionPlan{
				sess:         target.BrowserSession,
				routeMeta:    rm,
				refBrowserID: snapshotBrowserKey(target.BrowserSession.ID()),
				resolvedURL:  routeURL,
			}, nil
		}
	}

	if target.CDPSession != nil && !opts.requireBrowserSession {
		kind := ports.BrowserBackendBoxChromeDP
		if resolvedDec == nil || preAttachedSessionAllowed(*resolvedDec, kind, target.PreferredBackend, explicitDecision) {
			rm := routeContext{
				backendKind: kind,
				tier:        ports.BrowserTierStateless,
				routingMode: target.RoutingMode,
				decision:    resolvedDec,
			}
			if resolvedDec != nil {
				if resolvedDec.Tier != "" && kind == resolvedDec.BackendKind {
					rm.tier = resolvedDec.Tier
				}
				if rm.routingMode == "" {
					rm.routingMode = resolvedDec.Mode
				}
			}
			if rm.routingMode == "" {
				rm.routingMode = ports.BrowserRoutingModeAuto
			}
			return executionPlan{
				cdpRunner:    target.CDPSession,
				routeMeta:    rm,
				refBrowserID: cdpSnapshotBrowserKey(target.CDPSession, target.BotID),
				resolvedURL:  routeURL,
			}, nil
		}
	}

	if resolvedDec != nil {
		dec := *resolvedDec
		rm := routeContext{
			backendKind: dec.BackendKind,
			tier:        dec.Tier,
			routingMode: dec.Mode,
			decision:    &dec,
		}
		if rm.tier == "" {
			rm.tier = rm.backendKind.DefaultTier()
		}
		if sess, hitKind := s.findCachedSession(target.browserID(), dec); sess != nil {
			if hitKind != "" {
				rm.backendKind = hitKind
				if hitKind != dec.BackendKind || rm.tier == "" {
					rm.tier = hitKind.DefaultTier()
				}
			}
			return executionPlan{
				sess:         sess,
				routeMeta:    rm,
				refBrowserID: snapshotBrowserKey(sess.ID()),
				resolvedURL:  routeURL,
			}, nil
		}
		return executionPlan{
			routeMeta:    rm,
			refBrowserID: s.resolveSnapshotBrowserID(target),
			resolvedURL:  routeURL,
			needsOpen:    true,
		}, nil
	}

	if cachedSess != nil {
		kind := cachedKind
		if kind == "" {
			kind = cachedSess.BackendKind()
		}
		if kind == "" {
			kind = ports.BrowserBackendPlaywrightMCP
		}
		rm := routeContext{
			backendKind: kind,
			tier:        kind.DefaultTier(),
			routingMode: target.RoutingMode,
		}
		if rm.routingMode == "" {
			rm.routingMode = ports.BrowserRoutingModeAuto
		}
		return executionPlan{
			sess:         cachedSess,
			routeMeta:    rm,
			refBrowserID: snapshotBrowserKey(cachedSess.ID()),
			resolvedURL:  routeURL,
		}, nil
	}

	if target.CDPSession != nil {
		return executionPlan{
			cdpRunner:    target.CDPSession,
			routeMeta:    fallbackRouteMeta(target),
			refBrowserID: cdpSnapshotBrowserKey(target.CDPSession, target.BotID),
			resolvedURL:  routeURL,
		}, nil
	}

	return executionPlan{
		routeMeta:    fallbackRouteMeta(target),
		refBrowserID: s.resolveSnapshotBrowserID(target),
		resolvedURL:  routeURL,
	}, ErrNoBrowserTarget
}

func (s *Service) acquireExecutionTarget(
	ctx context.Context,
	target Target,
	plan executionPlan,
	actionURL string,
) (ports.BrowserSession, snapshot.CDPRunner, routeContext, string, error) {
	if !plan.needsOpen {
		return plan.sess, plan.cdpRunner, plan.routeMeta, plan.refBrowserID, nil
	}
	if plan.routeMeta.decision == nil {
		return nil, nil, plan.routeMeta, plan.refBrowserID, ErrNoBrowserTarget
	}
	dec := *plan.routeMeta.decision
	if s.sessionOpener != nil {
		actTarget := actions.Target{
			AccountID:        target.AccountID,
			BotID:            target.BotID,
			ConversationID:   target.ConversationID,
			RunID:            target.RunID,
			Origin:           target.Origin,
			Mode:             target.Mode,
			Tainted:          target.Tainted,
			CallID:           target.CallID,
			BrowserID:        target.BrowserID,
			CurrentURL:       target.CurrentURL,
			Placement:        target.Placement,
			HostOnline:       target.HostOnline,
			PreferredBackend: target.PreferredBackend,
			RoutingMode:      target.RoutingMode,
			RouteDecision:    &dec,
		}
		sess, err := s.sessionOpener(ctx, dec, actTarget)
		if err != nil {
			return nil, nil, plan.routeMeta, plan.refBrowserID, err
		}
		cacheKind := dec.BackendKind
		if sess.BackendKind() != "" {
			cacheKind = sess.BackendKind()
		}
		s.cacheSession(target.browserID(), cacheKind, sess)
		rm := plan.routeMeta
		if sess.BackendKind() != "" {
			rm.backendKind = sess.BackendKind()
			if rm.backendKind != dec.BackendKind || rm.tier == "" {
				rm.tier = rm.backendKind.DefaultTier()
			}
		}
		return sess, nil, rm, snapshotBrowserKey(sess.ID()), nil
	}

	order := make([]ports.BrowserBackendKind, 0, 1+len(dec.FallbackOrder))
	if dec.BackendKind != "" {
		order = append(order, dec.BackendKind)
	}
	for _, k := range dec.FallbackOrder {
		if k != "" && !slices.Contains(order, k) {
			order = append(order, k)
		}
	}

	var lastErr error
	for _, kind := range order {
		backend := s.backends[kind]
		if backend == nil {
			continue
		}
		siteOrigin := extractOrigin(actionURL)
		sess, err := backend.Open(ctx, ports.BrowserOpenRequest{
			AccountID:         resolveAccountID(ctx, target.AccountID),
			BotID:             strings.TrimSpace(target.BotID),
			RunID:             strings.TrimSpace(target.RunID),
			BackendID:         dec.BackendID,
			SiteOrigin:        siteOrigin,
			StickyProxy:       dec.StickyProxy,
			ProxyCountry:      dec.ProxyCountry,
			PersistentContext: dec.PersistentContext,
			SnapshotFirst:     dec.SnapshotFirst,
			ScreenshotMode:    dec.ScreenshotMode,
		})
		if err == nil {
			s.cacheSession(target.browserID(), kind, sess)
			rm := plan.routeMeta
			rm.backendKind = kind
			if kind != dec.BackendKind || rm.tier == "" {
				rm.tier = kind.DefaultTier()
			}
			return sess, nil, rm, snapshotBrowserKey(sess.ID()), nil
		}
		lastErr = err
		if dec.Mode == ports.BrowserRoutingModeLocalOnly {
			break
		}
	}
	if lastErr != nil {
		return nil, nil, plan.routeMeta, plan.refBrowserID, lastErr
	}
	return nil, nil, plan.routeMeta, plan.refBrowserID, ErrNoBrowserTarget
}

func (s *Service) findCachedSession(browserID string, dec ports.RouteDecision) (ports.BrowserSession, ports.BrowserBackendKind) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if dec.BackendKind != "" {
		if sess, ok := s.sessions[browserID+"::"+string(dec.BackendKind)]; ok && sess != nil {
			return sess, dec.BackendKind
		}
	}
	for _, kind := range dec.FallbackOrder {
		if kind == "" {
			continue
		}
		if sess, ok := s.sessions[browserID+"::"+string(kind)]; ok && sess != nil {
			return sess, kind
		}
	}
	return nil, ""
}

func (s *Service) findAnyCachedSession(browserID string) ports.BrowserSession {
	sess, _ := s.findAnyCachedSessionWithKind(browserID)
	return sess
}

func (s *Service) findAnyCachedSessionWithKind(browserID string) (ports.BrowserSession, ports.BrowserBackendKind) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	prefix := browserID + "::"
	for k, sess := range s.sessions {
		if strings.HasPrefix(k, prefix) && sess != nil {
			kind := ports.BrowserBackendKind(strings.TrimPrefix(k, prefix))
			if kind == "" {
				kind = sess.BackendKind()
			}
			return sess, kind
		}
	}
	return nil, ""
}

func (s *Service) cacheSession(browserID string, kind ports.BrowserBackendKind, sess ports.BrowserSession) {
	if sess == nil {
		return
	}
	s.mu.Lock()
	s.sessions[browserID+"::"+string(kind)] = sess
	s.sessionBrowserIDs[browserID] = snapshotBrowserKey(sess.ID())
	s.mu.Unlock()
}

func (s *Service) evictAndCloseSession(browserID string, sess ports.BrowserSession) {
	if sess == nil {
		return
	}
	s.mu.Lock()
	for k, existing := range s.sessions {
		if existing == sess {
			delete(s.sessions, k)
		}
	}
	if s.sessionBrowserIDs[browserID] == snapshotBrowserKey(sess.ID()) {
		delete(s.sessionBrowserIDs, browserID)
	}
	s.mu.Unlock()
	_ = sess.Close()
}

func (s *Service) resolveLiveBrowserURL(
	ctx context.Context,
	target Target,
	sess ports.BrowserSession,
	cdpRunner snapshot.CDPRunner,
) string {
	candidates := make([]string, 0, 6)
	addCandidate := func(u string) {
		u = strings.TrimSpace(u)
		if u != "" {
			candidates = append(candidates, u)
		}
	}

	// 1. Live active tab from BrowserSession (acquired, pre-attached, or cached).
	candidateSess := sess
	if candidateSess == nil {
		candidateSess = target.BrowserSession
	}
	if candidateSess == nil {
		candidateSess = s.findAnyCachedSession(target.browserID())
	}
	if candidateSess != nil {
		addCandidate(activeBrowserSessionURL(ctx, candidateSess))
	}

	// 2. Live active tab from TabController.
	if target.TabSession != nil {
		addCandidate(activeTabControllerURL(target.TabSession))
	}

	// 3. Live document URL from CDP runner (acquired or pre-attached).
	candidateCDP := cdpRunner
	if candidateCDP == nil {
		candidateCDP = target.CDPSession
	}
	if candidateCDP != nil {
		addCandidate(readCDPLiveURL(ctx, candidateCDP))
	}

	// 4. Last cached page URL from actions.Service.
	if s.actions != nil {
		var aliasSeed []string
		aliasSeed = append(aliasSeed, target.browserID(), s.resolveSnapshotBrowserID(target))
		if candidateSess != nil {
			aliasSeed = append(aliasSeed, snapshotBrowserKey(candidateSess.ID()))
		}
		if candidateCDP != nil {
			aliasSeed = append(aliasSeed, cdpSnapshotBrowserKey(candidateCDP, target.BotID), snapshotBrowserKey(candidateCDP.ID()))
		}
		for _, id := range collectBrowserAliasIDs(aliasSeed...) {
			if u := s.actions.CachedURL(id); u != "" {
				addCandidate(u)
				break
			}
		}
	}

	// 5. Caller-provided target.CurrentURL.
	addCandidate(target.CurrentURL)

	// Fail closed: if ANY live or declared URL source is blocked or uses a
	// disallowed scheme, surface it immediately so it cannot be masked by a
	// spoofed or stale CurrentURL.
	for _, u := range candidates {
		if isBlockedBrowserURL(u) || isDisallowedRedirectScheme(u) {
			return u
		}
	}
	// Prefer the first non-about:blank URL in live priority order.
	for _, u := range candidates {
		if !isAboutBlank(u) {
			return u
		}
	}
	if len(candidates) > 0 {
		return candidates[0]
	}
	return ""
}

func activeBrowserSessionURL(ctx context.Context, sess ports.BrowserSession) string {
	if sess == nil {
		return ""
	}
	tabs, err := sess.Tabs(ctx)
	if err != nil || len(tabs) == 0 {
		return ""
	}
	for _, tab := range tabs {
		if tab.Active && strings.TrimSpace(tab.URL) != "" {
			return strings.TrimSpace(tab.URL)
		}
	}
	if len(tabs) == 1 {
		return strings.TrimSpace(tabs[0].URL)
	}
	return ""
}

func activeTabControllerURL(ctrl TabController) string {
	if ctrl == nil {
		return ""
	}
	tabs := ctrl.Tabs()
	for _, tab := range tabs {
		if tab.Active && strings.TrimSpace(tab.URL) != "" {
			return strings.TrimSpace(tab.URL)
		}
	}
	if len(tabs) == 1 {
		return strings.TrimSpace(tabs[0].URL)
	}
	return ""
}

func readCDPLiveURL(ctx context.Context, runner snapshot.CDPRunner) string {
	if runner == nil {
		return ""
	}
	var liveURL string
	_ = runner.RunContext(ctx, chromedp.Func(func(tCtx context.Context, _ *chromedp.Target) error {
		retByVal := true
		silent := true
		res, err := chromedp.Call(tCtx, runtime.Evaluate, runtime.EvaluateParams{
			Expression:    `typeof location !== "undefined" ? (location.href || "") : ""`,
			ReturnByValue: &retByVal,
			Silent:        &silent,
		})
		if err != nil || res.Result == nil || len(res.Result.Value) == 0 {
			return err
		}
		var u string
		if err := json.Unmarshal(res.Result.Value, &u); err != nil {
			return nil
		}
		liveURL = strings.TrimSpace(u)
		return nil
	}))
	return liveURL
}

// cdpScreenshotSession adapts snapshot.CDPRunner to ports.BrowserSession so
// snapshot.Service.CaptureScreenshotBackend enforces snapshot_first,
// screenshot_mode, context budget, slot release, and taint while supporting
// CDP element clipping (opts.Ref) and requested image format (png/jpeg/webp).
type cdpScreenshotSession struct {
	runner    snapshot.CDPRunner
	botID     string
	refTarget *snapshot.RefTarget
}

func (a *cdpScreenshotSession) ID() string {
	return cdpSnapshotBrowserKey(a.runner, a.botID)
}

func (a *cdpScreenshotSession) BackendKind() ports.BrowserBackendKind {
	return ports.BrowserBackendBoxChromeDP
}

func (a *cdpScreenshotSession) RemoteSessionID() string { return "" }
func (a *cdpScreenshotSession) RemoteContextID() string { return "" }
func (a *cdpScreenshotSession) Navigate(context.Context, string, ports.BrowserNavigateOpts) (ports.BrowserPageInfo, error) {
	return ports.BrowserPageInfo{}, ports.ErrBackendUnavailable
}
func (a *cdpScreenshotSession) Snapshot(context.Context, ports.BrowserSnapshotOpts) (ports.BrowserSnapshot, error) {
	return ports.BrowserSnapshot{}, ports.ErrBackendUnavailable
}
func (a *cdpScreenshotSession) Click(context.Context, string, ports.BrowserClickOpts) error {
	return ports.ErrBackendUnavailable
}
func (a *cdpScreenshotSession) Type(context.Context, string, string, ports.BrowserTypeOpts) error {
	return ports.ErrBackendUnavailable
}
func (a *cdpScreenshotSession) Select(context.Context, string, []string) error {
	return ports.ErrBackendUnavailable
}
func (a *cdpScreenshotSession) Press(context.Context, string) error {
	return ports.ErrBackendUnavailable
}
func (a *cdpScreenshotSession) Extract(context.Context, ports.BrowserExtractRequest) (ports.BrowserExtractResult, error) {
	return ports.BrowserExtractResult{}, ports.ErrBackendUnavailable
}
func (a *cdpScreenshotSession) Wait(context.Context, ports.BrowserWaitOpts) error {
	return ports.ErrBackendUnavailable
}
func (a *cdpScreenshotSession) Tabs(context.Context) ([]ports.BrowserTab, error) {
	return nil, ports.ErrBackendUnavailable
}
func (a *cdpScreenshotSession) Upload(context.Context, ports.BrowserUploadRequest) error {
	return ports.ErrBackendUnavailable
}
func (a *cdpScreenshotSession) Download(context.Context, ports.BrowserDownloadRequest) (ports.BrowserDownloadResult, error) {
	return ports.BrowserDownloadResult{}, ports.ErrBackendUnavailable
}
func (a *cdpScreenshotSession) LiveView(context.Context) (ports.LiveViewHandoff, error) {
	return ports.LiveViewHandoff{}, ports.ErrBackendUnavailable
}
func (a *cdpScreenshotSession) Close() error { return nil }

func (a *cdpScreenshotSession) Screenshot(ctx context.Context, opts ports.BrowserScreenshotOpts) (ports.BrowserScreenshot, error) {
	if a.runner == nil {
		return ports.BrowserScreenshot{}, fmt.Errorf("%w: cdp browser session is required", ports.ErrInvalidInput)
	}

	cdpFormat := page.CaptureScreenshotFormatPng
	mimeType := "image/png"
	switch strings.ToLower(strings.TrimSpace(opts.Format)) {
	case "", "png":
		cdpFormat = page.CaptureScreenshotFormatPng
		mimeType = "image/png"
	case "jpeg":
		cdpFormat = page.CaptureScreenshotFormatJpeg
		mimeType = "image/jpeg"
	case "webp":
		cdpFormat = page.CaptureScreenshotFormatWebp
		mimeType = "image/webp"
	default:
		return ports.BrowserScreenshot{}, fmt.Errorf("%w: unsupported screenshot format %q", ports.ErrInvalidInput, opts.Format)
	}

	params := page.CaptureScreenshotParams{
		Format: cdpFormat,
	}
	if opts.FullPage {
		beyond := true
		params.CaptureBeyondViewport = &beyond
	}

	var res page.CaptureScreenshotResult
	err := a.runner.RunContext(ctx, chromedp.Func(func(tCtx context.Context, _ *chromedp.Target) error {
		if a.refTarget != nil {
			if a.refTarget.BackendNodeID <= 0 {
				return &snapshot.StaleRefError{
					Code:    snapshot.StaleRefCode,
					Ref:     a.refTarget.Ref,
					Reason:  "missing_backend_node_id",
					Message: fmt.Sprintf("%s: element [%s] has no live DOM backend node id; call browser_snapshot to refresh element refs", snapshot.StaleRefCode, a.refTarget.Ref),
				}
			}
			_, _ = chromedp.Call(tCtx, dom.Enable, dom.EnableParams{})
			boxRes, boxErr := chromedp.Call(tCtx, dom.GetBoxModel, dom.GetBoxModelParams{
				BackendNodeID: a.refTarget.BackendNodeID,
			})
			if boxErr != nil {
				if isCDPNodeMissingError(boxErr) {
					return &snapshot.StaleRefError{
						Code:    snapshot.StaleRefCode,
						Ref:     a.refTarget.Ref,
						Reason:  "node_gone",
						Message: fmt.Sprintf("%s: element [%s] is no longer present in the DOM; call browser_snapshot to refresh element refs", snapshot.StaleRefCode, a.refTarget.Ref),
					}
				}
				return fmt.Errorf("cdp: DOM.getBoxModel: %w", boxErr)
			}
			clip, ok := viewportFromBoxModel(boxRes.Model)
			if !ok {
				return &snapshot.StaleRefError{
					Code:    snapshot.StaleRefCode,
					Ref:     a.refTarget.Ref,
					Reason:  "empty_box",
					Message: fmt.Sprintf("%s: element [%s] has no visible layout box; call browser_snapshot to refresh element refs", snapshot.StaleRefCode, a.refTarget.Ref),
				}
			}
			// DOM.getBoxModel quads are layout-viewport-relative, while
			// Page.captureScreenshot clip coordinates are document/CSS-page-relative.
			metrics, metricsErr := chromedp.Call(tCtx, page.GetLayoutMetrics, cdp.Empty{})
			if metricsErr != nil && tCtx.Err() != nil {
				return metricsErr
			}
			if metricsErr == nil && metrics.CSSLayoutViewport != nil {
				clip.X += float64(metrics.CSSLayoutViewport.PageX)
				clip.Y += float64(metrics.CSSLayoutViewport.PageY)
			}
			params.Clip = &clip
			beyond := true
			params.CaptureBeyondViewport = &beyond
		}
		var callErr error
		res, callErr = chromedp.Call(tCtx, page.CaptureScreenshot, params)
		return callErr
	}))
	if err != nil {
		if snapshot.IsStaleRef(err) {
			return ports.BrowserScreenshot{}, err
		}
		if a.refTarget != nil && isCDPNodeMissingError(err) {
			return ports.BrowserScreenshot{}, &snapshot.StaleRefError{
				Code:    snapshot.StaleRefCode,
				Ref:     a.refTarget.Ref,
				Reason:  "node_gone",
				Message: fmt.Sprintf("%s: element [%s] is no longer present in the DOM; call browser_snapshot to refresh element refs", snapshot.StaleRefCode, a.refTarget.Ref),
			}
		}
		return ports.BrowserScreenshot{}, fmt.Errorf("cdp: Page.captureScreenshot: %w", err)
	}

	return ports.BrowserScreenshot{
		MIMEType: mimeType,
		Data:     slices.Clone(res.Data),
		Tainted:  true,
	}, nil
}

func viewportFromBoxModel(model *dom.BoxModel) (page.Viewport, bool) {
	if model == nil {
		return page.Viewport{}, false
	}
	for _, q := range []dom.Quad{model.Border, model.Content, model.Padding, model.Margin} {
		if len(q) < 8 {
			continue
		}
		minX, maxX := q[0], q[0]
		minY, maxY := q[1], q[1]
		for i := 2; i < 8; i += 2 {
			if q[i] < minX {
				minX = q[i]
			}
			if q[i] > maxX {
				maxX = q[i]
			}
			if q[i+1] < minY {
				minY = q[i+1]
			}
			if q[i+1] > maxY {
				maxY = q[i+1]
			}
		}
		w := maxX - minX
		h := maxY - minY
		if w > 0 && h > 0 && !math.IsNaN(minX) && !math.IsNaN(minY) && !math.IsNaN(w) && !math.IsNaN(h) {
			return page.Viewport{
				X:      minX,
				Y:      minY,
				Width:  w,
				Height: h,
				Scale:  1,
			}, true
		}
	}
	return page.Viewport{}, false
}

func fallbackRouteMeta(target Target) routeContext {
	rm := routeContext{
		routingMode: target.RoutingMode,
		decision:    target.RouteDecision,
	}
	if target.RouteDecision != nil {
		rm.backendKind = target.RouteDecision.BackendKind
		rm.tier = target.RouteDecision.Tier
		if rm.routingMode == "" {
			rm.routingMode = target.RouteDecision.Mode
		}
	}
	if rm.backendKind == "" {
		switch {
		case target.BrowserSession != nil:
			rm.backendKind = target.BrowserSession.BackendKind()
		case target.CDPSession != nil:
			rm.backendKind = ports.BrowserBackendBoxChromeDP
		case target.PreferredBackend != "":
			rm.backendKind = target.PreferredBackend
		}
	}
	if rm.tier == "" && rm.backendKind != "" {
		rm.tier = rm.backendKind.DefaultTier()
	}
	if rm.routingMode == "" {
		rm.routingMode = ports.BrowserRoutingModeAuto
	}
	return rm
}

func (s *Service) recordBrowserTaint(target Target, backend ports.BrowserBackendKind, toolName string) {
	if s.taintTracker == nil || strings.TrimSpace(target.RunID) == "" {
		return
	}
	_, _ = s.taintTracker.RecordToolResult(context.Background(), taint.ToolObservation{
		AccountID:      strings.TrimSpace(target.AccountID),
		BotID:          strings.TrimSpace(target.BotID),
		RunID:          strings.TrimSpace(target.RunID),
		ToolName:       toolName,
		BrowserBackend: string(backend),
		Source:         taint.SourceBrowser,
		Untrusted:      true,
	})
}

func (s *Service) emitLog(
	ctx context.Context,
	target Target,
	tool string,
	routeMeta routeContext,
	kind ports.ActionKind,
	outcome string,
	extra ...slog.Attr,
) {
	if s.logger == nil {
		return
	}
	accountID := resolveAccountID(ctx, target.AccountID)
	attrs := make([]any, 0, 8+len(extra))
	attrs = append(attrs,
		slog.String("account_id", accountID),
		slog.String("bot_id", strings.TrimSpace(target.BotID)),
		slog.String("run_id", strings.TrimSpace(target.RunID)),
		slog.String("tool", tool),
		slog.String("action_kind", string(kind)),
		slog.String("browser_backend", string(routeMeta.backendKind)),
		slog.String("browser_tier", string(routeMeta.tier)),
		slog.String("routing_mode", string(routeMeta.routingMode)),
		slog.String("outcome", outcome),
	)
	for _, a := range extra {
		attrs = append(attrs, a)
	}
	s.logger.InfoContext(ctx, extractLogEvent, attrs...)
}

func (s *Service) recordToolMetric(ctx context.Context, outcome string) {
	if s.instruments == nil {
		return
	}
	s.instruments.ToolCalls.Add(ctx, 1,
		attribute.String("tool_class", string(loop.ToolClassBuiltin)),
		attribute.String("outcome", outcome),
	)
}

func (s *Service) recordPolicyMetric(ctx context.Context, kind ports.ActionKind, outcome ports.PolicyOutcome, step string) {
	if s.instruments == nil {
		return
	}
	outcomeAttr := string(outcome)
	if outcomeAttr == "" {
		outcomeAttr = "unset"
	}
	kindAttr := string(kind)
	if kindAttr == "" {
		kindAttr = "unknown"
	}
	stepAttr := strings.TrimSpace(step)
	if stepAttr == "" {
		stepAttr = "unknown"
	}
	s.instruments.PolicyDecisions.Add(ctx, 1,
		attribute.String("outcome", outcomeAttr),
		attribute.String("kind", kindAttr),
		attribute.String("step", stepAttr),
	)
}

func (s *Service) deriveTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		return context.WithTimeout(context.Background(), s.opTimeout)
	}
	if _, hasDeadline := ctx.Deadline(); hasDeadline {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, s.opTimeout)
}

func (s *Service) scrubError(err error) error {
	if err == nil {
		return nil
	}
	raw := err.Error()
	cleaned := raw
	if s.scrubber != nil {
		cleaned = s.scrubber.ScrubString(cleaned)
	}
	cleaned = telemetry.ScrubString(cleaned, false)
	if cleaned == raw {
		return err
	}
	return errors.New(cleaned)
}

type decisionMetricsReporter interface {
	DecisionMetricsInstrumented() bool
}

var (
	policyEnginePtrType = reflect.TypeOf((*policyengine.Engine)(nil))
	taintGuardPtrType   = reflect.TypeOf((*taint.Guard)(nil))
)

func detectPolicyDecisionMetrics(p ports.Policy) (emitsMetrics bool, isTaintGuard bool) {
	if p == nil {
		return false, false
	}
	visited := make(map[uintptr]struct{})
	var walk func(v reflect.Value, depth int) (bool, bool)
	walk = func(v reflect.Value, depth int) (bool, bool) {
		if !v.IsValid() || depth > 8 {
			return false, false
		}
		for v.Kind() == reflect.Interface {
			if v.IsNil() {
				return false, false
			}
			v = v.Elem()
		}
		guardHere := v.Type() == taintGuardPtrType
		if v.Type() == policyEnginePtrType {
			if v.IsNil() {
				return false, false
			}
			dc := v.Elem().FieldByName("decisionsCounter")
			return dc.IsValid() && !dc.IsZero(), false
		}
		if v.CanInterface() {
			if rep, ok := v.Interface().(decisionMetricsReporter); ok {
				return rep.DecisionMetricsInstrumented(), guardHere
			}
		}
		if v.Kind() == reflect.Pointer {
			if v.IsNil() {
				return false, guardHere
			}
			ptr := v.Pointer()
			if _, seen := visited[ptr]; seen {
				return false, guardHere
			}
			visited[ptr] = struct{}{}
			v = v.Elem()
		}
		if v.Kind() != reflect.Struct {
			return false, guardHere
		}
		for _, fieldName := range []string{"inner", "Inner", "policy", "Policy", "delegate", "Delegate", "wrapped", "Wrapped"} {
			if f := v.FieldByName(fieldName); f.IsValid() {
				if e, g := walk(f, depth+1); e || g {
					return e, guardHere || g
				}
			}
		}
		return false, guardHere
	}
	return walk(reflect.ValueOf(p), 0)
}

func isAboutBlank(rawURL string) bool {
	return strings.EqualFold(strings.TrimSpace(rawURL), "about:blank")
}

func isBlockedBrowserURL(rawURL string) bool {
	if isAboutBlank(rawURL) {
		return false
	}
	if ports.IsSensitiveBrowserURL(rawURL) {
		return true
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if idx := strings.IndexByte(host, '%'); idx >= 0 {
		host = host[:idx]
	}
	switch host {
	case "metadata",
		"metadata.google.internal",
		"metadata.goog",
		"metadata.azure.internal",
		"metadata.tencentyun.com",
		"metadata.packet.net",
		"metadata.platformequinix.com",
		"instance-data",
		"instance-data.ec2.internal":
		return true
	}
	if strings.HasSuffix(host, ".metadata.google.internal") ||
		strings.HasSuffix(host, ".metadata.goog") ||
		strings.HasSuffix(host, ".instance-data.ec2.internal") {
		return true
	}
	if addr, ok := parseMaybeObfuscatedIP(host); ok {
		addr = addr.WithZone("").Unmap()
		if addr.IsUnspecified() ||
			addr.IsLinkLocalUnicast() ||
			addr.IsLinkLocalMulticast() ||
			addr == netip.MustParseAddr("169.254.169.254") ||
			addr == netip.MustParseAddr("100.100.100.200") ||
			addr == netip.MustParseAddr("192.0.0.192") ||
			addr == netip.MustParseAddr("fd00:ec2::254") {
			return true
		}
	}
	return false
}

func parseMaybeObfuscatedIP(host string) (netip.Addr, bool) {
	clean := strings.TrimSpace(host)
	if clean == "" {
		return netip.Addr{}, false
	}
	if addr, err := netip.ParseAddr(clean); err == nil {
		return addr, true
	}
	parts := strings.Split(clean, ".")
	if len(parts) < 1 || len(parts) > 4 {
		return netip.Addr{}, false
	}
	vals := make([]uint64, len(parts))
	for i, part := range parts {
		v, ok := parseInetAtonPart(part)
		if !ok {
			return netip.Addr{}, false
		}
		vals[i] = v
	}
	var ip uint32
	switch len(vals) {
	case 1:
		if vals[0] > 0xffffffff {
			return netip.Addr{}, false
		}
		ip = uint32(vals[0])
	case 2:
		if vals[0] > 0xff || vals[1] > 0xffffff {
			return netip.Addr{}, false
		}
		ip = uint32(vals[0]<<24 | vals[1])
	case 3:
		if vals[0] > 0xff || vals[1] > 0xff || vals[2] > 0xffff {
			return netip.Addr{}, false
		}
		ip = uint32(vals[0]<<24 | vals[1]<<16 | vals[2])
	case 4:
		if vals[0] > 0xff || vals[1] > 0xff || vals[2] > 0xff || vals[3] > 0xff {
			return netip.Addr{}, false
		}
		ip = uint32(vals[0]<<24 | vals[1]<<16 | vals[2]<<8 | vals[3])
	}
	return netip.AddrFrom4([4]byte{byte(ip >> 24), byte(ip >> 16), byte(ip >> 8), byte(ip)}), true
}

func parseInetAtonPart(part string) (uint64, bool) {
	if part == "" || strings.ContainsAny(part, "+-_") {
		return 0, false
	}
	switch {
	case len(part) >= 2 && (strings.HasPrefix(part, "0x") || strings.HasPrefix(part, "0X")):
		if len(part) == 2 {
			return 0, false
		}
		v, err := strconv.ParseUint(part[2:], 16, 64)
		return v, err == nil
	case len(part) > 1 && part[0] == '0':
		v, err := strconv.ParseUint(part[1:], 8, 64)
		return v, err == nil
	default:
		v, err := strconv.ParseUint(part, 10, 64)
		return v, err == nil
	}
}

func isDisallowedRedirectScheme(rawURL string) bool {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" || strings.EqualFold(trimmed, "about:blank") {
		return false
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return false
	default:
		return true
	}
}

func extractOrigin(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
}

func resolveAccountID(ctx context.Context, explicit string) string {
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		return trimmed
	}
	if ctx != nil {
		if acct, ok := ports.AccountFromContext(ctx); ok {
			return acct
		}
	}
	return ""
}

func resolveWithToolContext(ctx context.Context, resolve TargetResolver, tc loop.ToolContext) (Target, error) {
	target, err := resolve(ctx, tc)
	if err != nil {
		return Target{}, err
	}
	if target.AccountID == "" {
		target.AccountID = tc.AccountID
	}
	if target.BotID == "" {
		target.BotID = tc.BotID
	}
	if target.ConversationID == "" {
		target.ConversationID = tc.ConversationID
	}
	if target.RunID == "" {
		target.RunID = tc.RunID
	}
	if target.Origin == "" {
		target.Origin = tc.Origin
	}
	if target.CallID == "" {
		target.CallID = tc.Call.ID
	}
	return target, nil
}

func decodeToolArgs(raw json.RawMessage, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if trimmed[0] != '{' {
		return fmt.Errorf("%w: tool arguments must be a JSON object", ports.ErrInvalidInput)
	}
	if err := json.Unmarshal(trimmed, dst); err != nil {
		return fmt.Errorf("%w: %v", ports.ErrInvalidInput, err)
	}
	return nil
}

func invalidArgsResult(toolName string, err error) loop.ToolResult {
	payload, _ := json.Marshal(map[string]any{
		"ok":      false,
		"action":  toolName,
		"error":   "invalid_arguments",
		"message": snapshot.SanitizeForEventLog(err.Error()),
	})
	return loop.ToolResult{
		Content:   string(payload),
		IsError:   true,
		Untrusted: true,
		Source:    string(taint.SourceBrowser),
		Summary:   fmt.Sprintf("Invalid %s arguments", toolName),
	}
}

func errorToolResult(toolName string, err error) loop.ToolResult {
	code := "error"
	switch {
	case errors.Is(err, ErrPathEscape):
		code = "path_escape"
	case snapshot.IsStaleRef(err):
		code = snapshot.StaleRefCode
	case errors.Is(err, ErrSiteBlocked):
		code = "site_blocked"
	case errors.Is(err, ErrAuditUnavailable):
		code = "audit_unavailable"
	case errors.Is(err, ErrPolicyDenied):
		code = "policy_denied"
	case errors.Is(err, ErrScreenshotDisabled):
		code = "screenshot_disabled"
	case errors.Is(err, ErrScreenshotBudgetExceeded):
		code = "screenshot_budget_exceeded"
	case errors.Is(err, ErrSnapshotFirstRequired):
		code = "snapshot_first_required"
	case errors.Is(err, ErrInvalidSchema):
		code = "invalid_schema"
	case errors.Is(err, ErrLastTab):
		code = "last_tab"
	case errors.Is(err, ErrTabNotFound):
		code = "tab_not_found"
	}
	payload, _ := json.Marshal(map[string]any{
		"ok":      false,
		"action":  toolName,
		"error":   code,
		"message": snapshot.SanitizeForEventLog(err.Error()),
	})
	return loop.ToolResult{
		Content:   string(payload),
		IsError:   true,
		Untrusted: true,
		Source:    string(taint.SourceBrowser),
		Summary:   fmt.Sprintf("%s refused (%s)", toolName, code),
		Metadata: map[string]string{
			"action":     toolName,
			"error_code": code,
			"tainted":    "true",
		},
	}
}

func outcomeLabel(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, ErrPathEscape):
		return "path_escape"
	case errors.Is(err, ErrSiteBlocked):
		return "blocked"
	case errors.Is(err, ErrAuditUnavailable):
		return "audit_unavailable"
	case errors.Is(err, ErrPolicyDenied), errors.Is(err, ErrApprovalDenied):
		return "denied"
	case snapshot.IsStaleRef(err):
		return "stale_ref"
	default:
		return "error"
	}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func boolPtr(v bool) *bool { return &v }

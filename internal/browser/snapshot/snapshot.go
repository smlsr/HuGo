// Package snapshot implements HUGO's browser_snapshot accessibility-tree
// builder, per-browser stable element refs, sensitive-field redaction,
// CR-007 multi-backend Browser MCP payload normalization, untrusted DOM
// tainting, and snapshot_first / screenshot_mode routing policy enforcement.
package snapshot

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/accessibility"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/dom"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/browser/session"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultMaxNodes caps the number of emitted accessibility nodes in a single
	// snapshot to keep model context bounded.
	DefaultMaxNodes = 2000

	// DefaultMaxContextScreenshots caps screenshots held in model context
	// (docs/spec/DESIGN.md §10.4, CR-007).
	DefaultMaxContextScreenshots = 3

	// ToolNameSnapshot is the model-facing tool name for accessibility snapshots.
	ToolNameSnapshot = "browser_snapshot"

	// ToolNameScreenshot is the model-facing tool name for page screenshots.
	ToolNameScreenshot = "browser_screenshot"

	snapshotLogEvent   = "brw.brw_snapshot"
	defaultServiceName = "hugod"
	tracerName         = "github.com/hugo-ai/hugo/internal/browser/snapshot"
)

var (
	// ErrScreenshotDisabled is returned when routing policy sets screenshot_mode=disabled.
	// It aliases ports.ErrScreenshotDisabled so errors.Is matches both.
	ErrScreenshotDisabled = ports.ErrScreenshotDisabled

	// ErrScreenshotBudgetExceeded is returned when a browser session has already
	// placed DefaultMaxContextScreenshots (3) images into context.
	ErrScreenshotBudgetExceeded = errors.New("snapshot: screenshot context budget exceeded (max 3 images); use browser_snapshot instead")

	// ErrSnapshotFirstRequired is returned when routing policy enforces
	// snapshot_first=true under screenshot_mode=on_demand and browser_screenshot
	// is invoked before browser_snapshot.
	ErrSnapshotFirstRequired = errors.New("snapshot: snapshot_first policy requires browser_snapshot before browser_screenshot")
)

// ScreenshotPolicyError describes a deterministic routing-policy refusal for
// browser_screenshot with an actionable directive pointing the model to
// browser_snapshot.
type ScreenshotPolicyError struct {
	Code    string
	Mode    ports.BrowserScreenshotMode
	Count   int
	Limit   int
	Message string
	cause   error
}

// Error implements error.
func (e *ScreenshotPolicyError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

// Unwrap allows matching ErrScreenshotDisabled / ports.ErrScreenshotDisabled,
// ErrScreenshotBudgetExceeded, or ErrSnapshotFirstRequired via errors.Is.
func (e *ScreenshotPolicyError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}

// Policy controls snapshot-first and screenshot routing behavior (CR-007).
type Policy struct {
	// SnapshotFirst enforces calling browser_snapshot before on-demand screenshots.
	// Nil defaults to true.
	SnapshotFirst *bool

	// ScreenshotMode selects on_demand (default), disabled, or always.
	ScreenshotMode ports.BrowserScreenshotMode

	// MaxContextScreenshots caps screenshots held in model context.
	// Non-positive values default to DefaultMaxContextScreenshots (3).
	MaxContextScreenshots int
}

// PolicyFromRouting builds a snapshot Policy from a ports.BrowserRoutingPolicy.
func PolicyFromRouting(rp ports.BrowserRoutingPolicy) Policy {
	sf := rp.SnapshotFirst
	mode := rp.ScreenshotMode
	if mode == "" {
		mode = ports.BrowserScreenshotOnDemand
	}
	return Policy{
		SnapshotFirst:         &sf,
		ScreenshotMode:        mode,
		MaxContextScreenshots: DefaultMaxContextScreenshots,
	}
}

func (p Policy) effectiveSnapshotFirst() bool {
	if p.SnapshotFirst == nil {
		return true
	}
	return *p.SnapshotFirst
}

func (p Policy) effectiveScreenshotMode() ports.BrowserScreenshotMode {
	switch p.ScreenshotMode {
	case ports.BrowserScreenshotOnDemand, ports.BrowserScreenshotDisabled, ports.BrowserScreenshotAlways:
		return p.ScreenshotMode
	default:
		return ports.BrowserScreenshotOnDemand
	}
}

func (p Policy) effectiveMaxScreenshots() int {
	if p.MaxContextScreenshots <= 0 {
		return DefaultMaxContextScreenshots
	}
	return p.MaxContextScreenshots
}

// TaintRecorder records untrusted browser read observations into a run's taint
// tracker (*internal/policy/taint.Tracker satisfies this interface directly).
type TaintRecorder interface {
	RecordToolResult(ctx context.Context, obs taint.ToolObservation) (bool, error)
}

// CDPRunner is the minimal subset of *session.Session needed to capture
// Accessibility.getFullAXTree snapshots, describe DOM attributes, and capture
// on-demand screenshots over chromedp.
type CDPRunner interface {
	ID() string
	AccountID() string
	BotID() string
	RunID() string
	Context() context.Context
	RunContext(ctx context.Context, actions ...chromedp.Action[chromedp.Void]) error
	AllFrames() []session.FrameInfo
	RefreshFrames(ctx context.Context) ([]session.FrameInfo, error)
}

var _ CDPRunner = (*session.Session)(nil)

// Node is HUGO's canonical compact accessibility-tree node returned to the
// model and normalized across box-chromedp, playwright-mcp,
// chrome-devtools-mcp, browserbase-mcp, and kernel-mcp.
type Node struct {
	Ref           string            `json:"ref,omitempty"`
	Role          string            `json:"role"`
	Name          string            `json:"name,omitempty"`
	Value         string            `json:"value,omitempty"`
	State         []string          `json:"state,omitempty"`
	InputType     string            `json:"input_type,omitempty"`
	Sensitive     bool              `json:"sensitive,omitempty"`
	Interactive   bool              `json:"interactive,omitempty"`
	FrameID       cdp.FrameID       `json:"frame_id,omitempty"`
	BackendNodeID cdp.BackendNodeID `json:"-"`
	NativeRef     string            `json:"-"`
	Children      []Node            `json:"children,omitempty"`
}

// Snapshot is the normalized, sensitive-redacted, taint-marked accessibility
// snapshot of a browser page (including iframes).
type Snapshot struct {
	Title          string                      `json:"title"`
	URL            string                      `json:"url"`
	BackendKind    ports.BrowserBackendKind    `json:"backend_kind"`
	Tier           ports.BrowserTier           `json:"tier"`
	Nodes          []Node                      `json:"nodes"`
	Compact        string                      `json:"compact"`
	Tainted        bool                        `json:"tainted"`
	SnapshotFirst  bool                        `json:"snapshot_first"`
	ScreenshotMode ports.BrowserScreenshotMode `json:"screenshot_mode"`
	NodeCount      int                         `json:"node_count"`
	Truncated      bool                        `json:"truncated,omitempty"`
	CapturedAt     time.Time                   `json:"captured_at"`
}

// ToPortsSnapshot converts Snapshot into the transport-agnostic ports.BrowserSnapshot
// contract with Tainted forced true and sensitive inputs guaranteed masked.
func (s Snapshot) ToPortsSnapshot() ports.BrowserSnapshot {
	tier := s.Tier
	if tier == "" && s.BackendKind != "" {
		tier = s.BackendKind.DefaultTier()
	}
	return ports.BrowserSnapshot{
		Page: ports.BrowserPageInfo{
			URL:   s.URL,
			Title: s.Title,
		},
		BackendKind: s.BackendKind,
		Tier:        tier,
		Nodes:       MaskBrowserNodes(NodesToPorts(s.Nodes)),
		Tainted:     true,
		CapturedAt:  s.CapturedAt,
	}
}

// NodesToPorts converts canonical snapshot Nodes into ports.BrowserNode trees.
func NodesToPorts(nodes []Node) []ports.BrowserNode {
	if len(nodes) == 0 {
		return nil
	}
	out := make([]ports.BrowserNode, len(nodes))
	for i, n := range nodes {
		val := n.Value
		if n.Sensitive {
			val = ""
		}
		var checked *bool
		disabled := false
		for _, st := range n.State {
			switch st {
			case "disabled":
				disabled = true
			case "checked":
				t := true
				checked = &t
			}
		}
		bn := ports.BrowserNode{
			Ref:       n.Ref,
			Role:      n.Role,
			Name:      n.Name,
			Value:     val,
			InputType: n.InputType,
			Sensitive: n.Sensitive,
			Disabled:  disabled,
			Checked:   checked,
		}
		if len(n.Children) > 0 && !n.Sensitive {
			bn.Children = NodesToPorts(n.Children)
		}
		out[i] = bn
	}
	return out
}

// FindByRef searches the snapshot tree for a node matching ref ("e12" or "[e12]").
func (s Snapshot) FindByRef(ref string) (*Node, bool) {
	norm := NormalizeRef(ref)
	if norm == "" {
		return nil, false
	}
	return findNodeByRef(s.Nodes, norm)
}

func findNodeByRef(nodes []Node, norm string) (*Node, bool) {
	for i := range nodes {
		if nodes[i].Ref == norm {
			cp := cloneNode(nodes[i])
			return &cp, true
		}
		if found, ok := findNodeByRef(nodes[i].Children, norm); ok {
			return found, true
		}
	}
	return nil, false
}

// FindByRoleAndName searches the snapshot tree for the first node matching
// role and name (case-insensitive on role, exact trimmed match on name).
func (s Snapshot) FindByRoleAndName(role, name string) (*Node, bool) {
	return findNodeByRoleAndName(s.Nodes, strings.ToLower(strings.TrimSpace(role)), strings.TrimSpace(name))
}

func findNodeByRoleAndName(nodes []Node, role, name string) (*Node, bool) {
	for i := range nodes {
		if strings.EqualFold(nodes[i].Role, role) && strings.TrimSpace(nodes[i].Name) == name {
			cp := cloneNode(nodes[i])
			return &cp, true
		}
		if found, ok := findNodeByRoleAndName(nodes[i].Children, role, name); ok {
			return found, true
		}
	}
	return nil, false
}

// FormatCompact renders the canonical compact accessibility tree described in
// docs/spec/DESIGN.md §10.1. Sensitive node values are never emitted.
func (s Snapshot) FormatCompact() string {
	var b strings.Builder
	title := sanitizeCompactInline(s.Title)
	rawURL := sanitizeCompactInline(s.URL)
	fmt.Fprintf(&b, "page %q", title)
	if rawURL != "" {
		fmt.Fprintf(&b, "  url %s", rawURL)
	}
	for _, n := range s.Nodes {
		writeCompactNode(&b, n, 1)
	}
	return b.String()
}

func writeCompactNode(b *strings.Builder, n Node, depth int) {
	b.WriteByte('\n')
	for range depth {
		b.WriteString("  ")
	}
	role := sanitizeCompactInline(n.Role)
	if role == "" {
		role = "generic"
	}
	b.WriteString(role)
	if name := sanitizeCompactInline(n.Name); name != "" {
		fmt.Fprintf(b, " %q", name)
	}
	if n.Ref != "" {
		fmt.Fprintf(b, " [%s]", NormalizeRef(n.Ref))
	}
	if !n.Sensitive && n.Value != "" {
		fmt.Fprintf(b, " value=%q", sanitizeCompactInline(n.Value))
	}
	if len(n.State) > 0 {
		fmt.Fprintf(b, " (%s)", strings.Join(n.State, ", "))
	}
	if n.Sensitive {
		// Never descend into sensitive nodes.
		return
	}
	for _, child := range n.Children {
		writeCompactNode(b, child, depth+1)
	}
}

func sanitizeCompactInline(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\t", " ")
	return strings.TrimSpace(s)
}

// Options configures a single snapshot capture or normalization call.
type Options struct {
	AccountID       string
	BotID           string
	RunID           string
	TabID           string
	MaxNodes        int
	InteractiveOnly bool
	IncludeIframes  *bool
	Policy          *Policy
}

func (o Options) includeIframes() bool {
	if o.IncludeIframes == nil {
		return true
	}
	return *o.IncludeIframes
}

func (o Options) effectiveMaxNodes() int {
	if o.MaxNodes <= 0 {
		return DefaultMaxNodes
	}
	return o.MaxNodes
}

// DOMAttributes holds DOM-level attributes inspected for sensitive-field
// detection (type, autocomplete, name, id, placeholder, aria-label, etc.).
type DOMAttributes struct {
	TagName      string
	Type         string
	Autocomplete string
	Name         string
	ID           string
	Placeholder  string
	AriaLabel    string
	Description  string
	Title        string
	FrameID      cdp.FrameID
	Extra        map[string]string
}

// FrameAXTree represents one frame's raw CDP Accessibility.getFullAXTree output.
type FrameAXTree struct {
	FrameID  cdp.FrameID
	ParentID cdp.FrameID
	Name     string
	URL      string
	Nodes    []*accessibility.Node
}

// Config configures a Snapshot Service.
type Config struct {
	Clock  ports.Clock
	Logger *slog.Logger
	Meter  metric.Meter
	Taint  TaintRecorder
	Policy Policy
	Refs   *RefRegistry
}

type browserPolicyState struct {
	hasSnapshot      bool
	screenshotsTaken int
}

// Service captures and normalizes accessibility snapshots across box-chromedp
// and all four CR-007 Browser MCP backends, owns per-browser RefStores, marks
// untrusted DOM taint, enforces snapshot_first + screenshot_mode policies, and
// emits structured brw.brw_snapshot logs without secrets.
type Service struct {
	clock     ports.Clock
	logger    *slog.Logger
	tracer    trace.Tracer
	toolCalls telemetry.Int64Counter
	taint     TaintRecorder
	policy    Policy
	refs      *RefRegistry

	stateMu sync.Mutex
	states  map[string]*browserPolicyState
}

// NewService constructs a Snapshot Service with safe defaults (snapshot_first=true,
// screenshot_mode=on_demand, max 3 screenshots in context).
func NewService(cfg Config) *Service {
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = telemetry.NewLogger(defaultServiceName, telemetry.WithLogOutput(io.Discard), telemetry.WithLogMinLevel(slog.LevelInfo))
	}
	refs := cfg.Refs
	if refs == nil {
		refs = NewRefRegistry(clk)
	}
	var toolCalls telemetry.Int64Counter
	if cfg.Meter != nil {
		if c, err := telemetry.NewToolCalls(cfg.Meter); err == nil {
			toolCalls = c
		}
	}
	return &Service{
		clock:     clk,
		logger:    logger,
		tracer:    otel.Tracer(tracerName),
		toolCalls: toolCalls,
		taint:     cfg.Taint,
		policy:    cfg.Policy,
		refs:      refs,
		states:    make(map[string]*browserPolicyState),
	}
}

// Refs returns the per-browser RefStore owning the single monotonic ref counter
// for browserID.
func (s *Service) Refs(browserID string) *RefStore {
	return s.refs.ForBrowser(browserID)
}

// ResolveRef resolves a ref ("e12" or "[e12]") for browserID or returns a
// *StaleRefError instructing the model to call browser_snapshot again.
func (s *Service) ResolveRef(browserID, ref string) (RefTarget, error) {
	return s.refs.ForBrowser(browserID).Resolve(ref)
}

// DeleteBrowser cleans up RefStore and screenshot policy state when a browser closes.
func (s *Service) DeleteBrowser(browserID string) {
	id := normalizeBrowserKey(browserID)
	s.refs.DeleteBrowser(id)
	s.stateMu.Lock()
	delete(s.states, id)
	s.stateMu.Unlock()
}

// ScreenshotCount returns how many screenshots are currently counted in context
// for browserID.
func (s *Service) ScreenshotCount(browserID string) int {
	id := normalizeBrowserKey(browserID)
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if st, ok := s.states[id]; ok {
		return st.screenshotsTaken
	}
	return 0
}

// ReleaseScreenshotSlot decrements the active context screenshot counter for
// browserID (for example when context compaction replaces an older screenshot
// with a text note).
func (s *Service) ReleaseScreenshotSlot(browserID string) {
	id := normalizeBrowserKey(browserID)
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if st, ok := s.states[id]; ok && st.screenshotsTaken > 0 {
		st.screenshotsTaken--
	}
}

func (s *Service) getOrCreateStateLocked(browserID string) *browserPolicyState {
	id := normalizeBrowserKey(browserID)
	st, ok := s.states[id]
	if !ok {
		st = &browserPolicyState{}
		s.states[id] = st
	}
	return st
}

func (s *Service) recordSnapshotTaken(browserID string) {
	s.stateMu.Lock()
	st := s.getOrCreateStateLocked(browserID)
	st.hasSnapshot = true
	s.stateMu.Unlock()
}

func (s *Service) effectivePolicy(override *Policy) Policy {
	if override != nil {
		return *override
	}
	return s.policy
}

// CheckScreenshotAllowed validates whether browser_screenshot is permitted for
// browserID under the effective routing policy without consuming a slot.
func (s *Service) CheckScreenshotAllowed(browserID string, override *Policy) error {
	pol := s.effectivePolicy(override)
	mode := pol.effectiveScreenshotMode()
	limit := pol.effectiveMaxScreenshots()

	if mode == ports.BrowserScreenshotDisabled {
		return &ScreenshotPolicyError{
			Code:    "screenshot_disabled",
			Mode:    mode,
			Limit:   limit,
			Message: "policy_refusal: browser_screenshot is disabled by routing policy (screenshot_mode=disabled); use browser_snapshot to inspect the page accessibility tree instead",
			cause:   ErrScreenshotDisabled,
		}
	}

	s.stateMu.Lock()
	st := s.getOrCreateStateLocked(browserID)
	hasSnap := st.hasSnapshot
	taken := st.screenshotsTaken
	s.stateMu.Unlock()

	if mode == ports.BrowserScreenshotOnDemand && pol.effectiveSnapshotFirst() && !hasSnap {
		return &ScreenshotPolicyError{
			Code:    "snapshot_first_required",
			Mode:    mode,
			Count:   taken,
			Limit:   limit,
			Message: "policy_refusal: routing policy snapshot_first=true requires calling browser_snapshot before browser_screenshot; call browser_snapshot first",
			cause:   ErrSnapshotFirstRequired,
		}
	}

	if taken >= limit {
		return &ScreenshotPolicyError{
			Code:    "screenshot_budget_exceeded",
			Mode:    mode,
			Count:   taken,
			Limit:   limit,
			Message: fmt.Sprintf("policy_refusal: browser_screenshot context cap reached (%d/%d images in context); use browser_snapshot instead", taken, limit),
			cause:   ErrScreenshotBudgetExceeded,
		}
	}

	return nil
}

// reserveScreenshotSlot atomically checks and reserves one screenshot context slot.
func (s *Service) reserveScreenshotSlot(browserID string, override *Policy) error {
	pol := s.effectivePolicy(override)
	mode := pol.effectiveScreenshotMode()
	limit := pol.effectiveMaxScreenshots()

	if mode == ports.BrowserScreenshotDisabled {
		return &ScreenshotPolicyError{
			Code:    "screenshot_disabled",
			Mode:    mode,
			Limit:   limit,
			Message: "policy_refusal: browser_screenshot is disabled by routing policy (screenshot_mode=disabled); use browser_snapshot to inspect the page accessibility tree instead",
			cause:   ErrScreenshotDisabled,
		}
	}

	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	st := s.getOrCreateStateLocked(browserID)

	if mode == ports.BrowserScreenshotOnDemand && pol.effectiveSnapshotFirst() && !st.hasSnapshot {
		return &ScreenshotPolicyError{
			Code:    "snapshot_first_required",
			Mode:    mode,
			Count:   st.screenshotsTaken,
			Limit:   limit,
			Message: "policy_refusal: routing policy snapshot_first=true requires calling browser_snapshot before browser_screenshot; call browser_snapshot first",
			cause:   ErrSnapshotFirstRequired,
		}
	}

	if st.screenshotsTaken >= limit {
		return &ScreenshotPolicyError{
			Code:    "screenshot_budget_exceeded",
			Mode:    mode,
			Count:   st.screenshotsTaken,
			Limit:   limit,
			Message: fmt.Sprintf("policy_refusal: browser_screenshot context cap reached (%d/%d images in context); use browser_snapshot instead", st.screenshotsTaken, limit),
			cause:   ErrScreenshotBudgetExceeded,
		}
	}

	st.screenshotsTaken++
	return nil
}

// CaptureCDP captures the full accessibility tree (including iframes) over CDP
// `Accessibility.getFullAXTree`, enriches input/iframe attributes via
// `DOM.describeNode`, masks sensitive field values, assigns stable per-browser
// refs, records untrusted DOM taint, and emits a structured brw.brw_snapshot log.
func (s *Service) CaptureCDP(ctx context.Context, runner CDPRunner, opts Options) (Snapshot, error) {
	if runner == nil {
		return Snapshot{}, fmt.Errorf("%w: cdp browser session is required", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}

	accountID := firstNonEmpty(opts.AccountID, runner.AccountID())
	botID := firstNonEmpty(opts.BotID, runner.BotID())
	runID := firstNonEmpty(opts.RunID, runner.RunID())
	browserID := normalizeBrowserKey(runner.ID())
	if botID != "" && browserID == "default" {
		browserID = botID
	}

	ctx, span := s.tracer.Start(ctx, "browser.snapshot.cdp",
		trace.WithAttributes(attribute.String("backend_kind", string(ports.BrowserBackendBoxChromeDP))),
	)
	defer span.End()

	// Discover active frames (main frame + iframes). If RefreshFrames fails on a
	// minimal CDP server, fall back to cached frames without failing the snapshot.
	frames, refreshErr := runner.RefreshFrames(ctx)
	if refreshErr != nil {
		if ctx.Err() != nil {
			s.emitOutcome(ctx, accountID, botID, runID, ports.BrowserBackendBoxChromeDP, "error", 0, 0, 0)
			span.RecordError(ctx.Err())
			span.SetStatus(codes.Error, "context cancelled")
			return Snapshot{}, ctx.Err()
		}
		frames = runner.AllFrames()
	}

	var mainFrame session.FrameInfo
	var childFrames []session.FrameInfo
	for _, f := range frames {
		if f.ParentID == "" && mainFrame.ID == "" {
			mainFrame = f
		} else if f.ID != "" {
			childFrames = append(childFrames, f)
		}
	}

	var frameTrees []FrameAXTree
	var domAttrs map[cdp.BackendNodeID]DOMAttributes
	pageInfo := ports.BrowserPageInfo{
		URL:   mainFrame.URL,
		Title: mainFrame.Name,
	}

	err := runner.RunContext(ctx, chromedp.Func(func(tCtx context.Context, _ *chromedp.Target) error {
		// Best-effort domain enablement so AXNodeIDs and DOM.describeNode stay warm.
		_, _ = chromedp.Call(tCtx, accessibility.Enable, cdp.Empty{})
		_, _ = chromedp.Call(tCtx, dom.Enable, dom.EnableParams{})

		mainAX, axErr := chromedp.Call(tCtx, accessibility.GetFullAXTree, accessibility.GetFullAXTreeParams{})
		if axErr != nil {
			return fmt.Errorf("snapshot: Accessibility.getFullAXTree: %w", axErr)
		}

		frameTrees = []FrameAXTree{{
			FrameID: mainFrame.ID,
			Name:    mainFrame.Name,
			URL:     mainFrame.URL,
			Nodes:   mainAX.Nodes,
		}}

		// Fetch child iframe AX trees when requested.
		if opts.includeIframes() {
			seenFrames := collectAXFrameIDs(mainAX.Nodes)
			for _, cf := range childFrames {
				if cf.ID == "" || cf.ID == mainFrame.ID {
					continue
				}
				// If the main AX tree already included nodes inside this child frame's
				// document, skip re-fetching to prevent duplicate subtrees.
				if seenFrames[cf.ID] {
					continue
				}
				childAX, childErr := chromedp.Call(
					tCtx,
					accessibility.GetFullAXTree,
					accessibility.GetFullAXTreeParams{FrameID: cf.ID},
				)
				if childErr != nil {
					if tCtx.Err() != nil {
						return tCtx.Err()
					}
					// Cross-origin or detached transient iframe: skip cleanly instead of
					// aborting the entire page snapshot.
					continue
				}
				if len(childAX.Nodes) > 0 {
					frameTrees = append(frameTrees, FrameAXTree{
						FrameID:  cf.ID,
						ParentID: cf.ParentID,
						Name:     cf.Name,
						URL:      cf.URL,
						Nodes:    childAX.Nodes,
					})
				}
			}
		}

		// Enrich input-capable nodes and iframe owners with DOM attributes via
		// DOM.describeNode so sensitive.go sees type, autocomplete, name, id,
		// placeholder, and aria-label / title.
		domAttrs = describeSensitiveCandidates(tCtx, frameTrees)

		if pageInfo.Title == "" || pageInfo.URL == "" {
			extractPageMetaFromAX(mainAX.Nodes, &pageInfo)
		}
		if pageInfo.Title == "" || pageInfo.URL == "" {
			evalTitle, evalURL := readPageTitleAndURL(tCtx)
			if pageInfo.Title == "" {
				pageInfo.Title = evalTitle
			}
			if pageInfo.URL == "" {
				pageInfo.URL = evalURL
			}
		}
		return nil
	}))
	if err != nil {
		s.emitOutcome(ctx, accountID, botID, runID, ports.BrowserBackendBoxChromeDP, "error", 0, 0, 0)
		span.RecordError(err)
		span.SetStatus(codes.Error, "cdp snapshot failed")
		return Snapshot{}, err
	}

	buildOpts := opts
	buildOpts.AccountID = accountID
	buildOpts.BotID = botID
	buildOpts.RunID = runID

	return s.BuildFromAXTrees(ctx, browserID, ports.BrowserBackendBoxChromeDP, pageInfo, frameTrees, domAttrs, buildOpts)
}

func collectAXFrameIDs(nodes []*accessibility.Node) map[cdp.FrameID]bool {
	seen := make(map[cdp.FrameID]bool)
	for _, n := range nodes {
		if n == nil || n.FrameID == "" {
			continue
		}
		role := normalizeAXRole(axValueString(n.Role))
		// Only treat a frame as already embedded if its inner document/RootWebArea
		// is present, not merely the outer <iframe> host element.
		if role == "rootwebarea" || role == "webarea" || role == "document" {
			seen[n.FrameID] = true
		}
	}
	return seen
}

func describeSensitiveCandidates(tCtx context.Context, trees []FrameAXTree) map[cdp.BackendNodeID]DOMAttributes {
	attrs := make(map[cdp.BackendNodeID]DOMAttributes)
	seen := make(map[cdp.BackendNodeID]bool)

	for _, ft := range trees {
		for _, n := range ft.Nodes {
			if n == nil || n.Ignored || n.BackendDOMNodeID <= 0 {
				continue
			}
			if seen[n.BackendDOMNodeID] {
				continue
			}
			role := normalizeAXRole(axValueString(n.Role))
			hasVal := strings.TrimSpace(axValueString(n.Value)) != ""
			if !needsDOMDescribe(role, hasVal) {
				continue
			}
			seen[n.BackendDOMNodeID] = true

			depth := int64(0)
			desc, err := chromedp.Call(tCtx, dom.DescribeNode, dom.DescribeNodeParams{
				BackendNodeID: n.BackendDOMNodeID,
				Depth:         &depth,
			})
			if err != nil {
				if tCtx.Err() != nil {
					return attrs
				}
				continue
			}
			if desc.Node != nil {
				attrs[n.BackendDOMNodeID] = parseCDPNodeAttributes(desc.Node)
			}
		}
	}
	return attrs
}

func needsDOMDescribe(role string, hasValue bool) bool {
	if hasValue {
		return true
	}
	switch role {
	case "textbox", "searchbox", "combobox", "spinbutton", "password", "input", "textarea", "textfield", "iframe":
		return true
	default:
		return false
	}
}

func parseCDPNodeAttributes(dn *cdp.Node) DOMAttributes {
	out := DOMAttributes{
		TagName: strings.ToLower(strings.TrimSpace(dn.LocalName)),
		FrameID: dn.FrameID,
	}
	if out.FrameID == "" && dn.ContentDocument != nil {
		out.FrameID = dn.ContentDocument.FrameID
	}
	if out.TagName == "" {
		out.TagName = strings.ToLower(strings.TrimSpace(dn.NodeName))
	}
	for i := 0; i+1 < len(dn.Attributes); i += 2 {
		k := strings.ToLower(strings.TrimSpace(dn.Attributes[i]))
		v := dn.Attributes[i+1]
		switch k {
		case "type":
			out.Type = v
		case "autocomplete":
			out.Autocomplete = v
		case "name":
			out.Name = v
		case "id":
			out.ID = v
		case "placeholder":
			out.Placeholder = v
		case "aria-label":
			out.AriaLabel = v
		case "aria-description":
			out.Description = v
		case "title":
			out.Title = v
		case "data-testid", "aria-roledescription", "inputmode":
			if out.Extra == nil {
				out.Extra = make(map[string]string)
			}
			out.Extra[k] = v
		}
	}
	return out
}

func readPageTitleAndURL(tCtx context.Context) (string, string) {
	retByVal := true
	silent := true
	res, err := chromedp.Call(tCtx, runtime.Evaluate, runtime.EvaluateParams{
		Expression:    `({title: typeof document !== "undefined" ? (document.title || "") : "", url: typeof location !== "undefined" ? (location.href || "") : ""})`,
		ReturnByValue: &retByVal,
		Silent:        &silent,
	})
	if err != nil || res.Result == nil || len(res.Result.Value) == 0 {
		return "", ""
	}
	var meta struct {
		Title string `json:"title"`
		URL   string `json:"url"`
	}
	if err := json.Unmarshal([]byte(res.Result.Value), &meta); err != nil {
		return "", ""
	}
	return strings.TrimSpace(meta.Title), strings.TrimSpace(meta.URL)
}

func extractPageMetaFromAX(nodes []*accessibility.Node, info *ports.BrowserPageInfo) {
	for _, n := range nodes {
		if n == nil {
			continue
		}
		role := normalizeAXRole(axValueString(n.Role))
		if role != "rootwebarea" && role != "webarea" && role != "document" {
			continue
		}
		if info.Title == "" {
			info.Title = strings.TrimSpace(axValueString(n.Name))
		}
		if info.URL == "" {
			for _, prop := range n.Properties {
				if prop != nil && strings.EqualFold(string(prop.Name), "url") {
					if u := strings.TrimSpace(axValueString(prop.Value)); u != "" {
						info.URL = u
						break
					}
				}
			}
		}
		if info.Title != "" && info.URL != "" {
			return
		}
	}
}

// BuildFromAXTrees transforms one or more raw CDP Accessibility.getFullAXTree
// frame payloads (plus optional DOM attributes) into HUGO's canonical Snapshot
// with stable per-browser refs, sensitive-field masking, iframe grafting,
// untrusted DOM taint marking, and structured brw.brw_snapshot logging.
func (s *Service) BuildFromAXTrees(
	ctx context.Context,
	browserID string,
	backendKind ports.BrowserBackendKind,
	pageInfo ports.BrowserPageInfo,
	frames []FrameAXTree,
	domAttrs map[cdp.BackendNodeID]DOMAttributes,
	opts Options,
) (Snapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if backendKind == "" {
		backendKind = ports.BrowserBackendBoxChromeDP
	}
	bID := normalizeBrowserKey(browserID)
	pol := s.effectivePolicy(opts.Policy)

	// Index child iframe trees by FrameID so host <iframe> nodes can graft them
	// directly in document order.
	childByFrame := make(map[cdp.FrameID]FrameAXTree)
	var childOrder []cdp.FrameID
	for i := 1; i < len(frames); i++ {
		ft := frames[i]
		if ft.FrameID == "" {
			continue
		}
		if _, dup := childByFrame[ft.FrameID]; !dup {
			childByFrame[ft.FrameID] = ft
			childOrder = append(childOrder, ft.FrameID)
		}
	}
	attachedFrames := make(map[cdp.FrameID]bool)

	builder := &axTreeBuilder{
		domAttrs:       domAttrs,
		childByFrame:   childByFrame,
		attachedFrames: attachedFrames,
	}

	var rawNodes []Node
	if len(frames) > 0 {
		if pageInfo.Title == "" || pageInfo.URL == "" {
			extractPageMetaFromAX(frames[0].Nodes, &pageInfo)
		}
		rawNodes = builder.buildFrame(frames[0], false)
	}

	// Attach any remaining child iframes whose host element did not expose FrameID.
	for _, fid := range childOrder {
		if attachedFrames[fid] {
			continue
		}
		ft := childByFrame[fid]
		iframeChildren := builder.buildFrame(ft, true)
		if len(iframeChildren) == 0 {
			continue
		}
		attachedFrames[fid] = true
		iframeName := firstNonEmpty(ft.Name, ft.URL)
		rawNodes = append(rawNodes, Node{
			Role:     "iframe",
			Name:     iframeName,
			FrameID:  ft.FrameID,
			Children: iframeChildren,
		})
	}

	return s.finalizeSnapshot(ctx, bID, backendKind, pageInfo, rawNodes, len(frames), builder.sensitiveMasked, pol, opts)
}

type axTreeBuilder struct {
	domAttrs        map[cdp.BackendNodeID]DOMAttributes
	childByFrame    map[cdp.FrameID]FrameAXTree
	attachedFrames  map[cdp.FrameID]bool
	sensitiveMasked int
}

func (b *axTreeBuilder) buildFrame(ft FrameAXTree, isChildFrame bool) []Node {
	if len(ft.Nodes) == 0 {
		return nil
	}

	byID := make(map[accessibility.NodeID]*accessibility.Node, len(ft.Nodes))
	childrenByID := make(map[accessibility.NodeID][]accessibility.NodeID, len(ft.Nodes))
	childSeen := make(map[accessibility.NodeID]map[accessibility.NodeID]bool, len(ft.Nodes))
	hasParent := make(map[accessibility.NodeID]bool, len(ft.Nodes))

	addChild := func(parent, child accessibility.NodeID) {
		if parent == "" || child == "" || parent == child {
			return
		}
		if childSeen[parent] == nil {
			childSeen[parent] = make(map[accessibility.NodeID]bool)
		}
		if childSeen[parent][child] {
			return
		}
		childSeen[parent][child] = true
		childrenByID[parent] = append(childrenByID[parent], child)
		hasParent[child] = true
	}

	for _, n := range ft.Nodes {
		if n == nil {
			continue
		}
		byID[n.NodeID] = n
	}
	for _, n := range ft.Nodes {
		if n == nil {
			continue
		}
		for _, cid := range n.ChildIDs {
			if _, ok := byID[cid]; ok {
				addChild(n.NodeID, cid)
			}
		}
		if n.ParentID != "" {
			if _, ok := byID[n.ParentID]; ok {
				addChild(n.ParentID, n.NodeID)
			}
		}
	}

	var roots []*accessibility.Node
	for _, n := range ft.Nodes {
		if n == nil {
			continue
		}
		if !hasParent[n.NodeID] {
			roots = append(roots, n)
		}
	}
	if len(roots) == 0 && ft.Nodes[0] != nil {
		roots = append(roots, ft.Nodes[0])
	}

	visited := make(map[accessibility.NodeID]bool, len(ft.Nodes))
	var out []Node
	for _, r := range roots {
		out = append(out, b.visitNode(r, byID, childrenByID, visited, ft.FrameID, "", isChildFrame)...)
	}
	return out
}

func (b *axTreeBuilder) visitNode(
	ax *accessibility.Node,
	byID map[accessibility.NodeID]*accessibility.Node,
	childrenByID map[accessibility.NodeID][]accessibility.NodeID,
	visited map[accessibility.NodeID]bool,
	frameID cdp.FrameID,
	parentName string,
	isChildFrame bool,
) []Node {
	if ax == nil || visited[ax.NodeID] {
		return nil
	}
	visited[ax.NodeID] = true

	effFrame := frameID
	if ax.FrameID != "" {
		effFrame = ax.FrameID
	}

	role := normalizeAXRole(axValueString(ax.Role))
	if role == "" && ax.ChromeRole != nil {
		role = normalizeAXRole(axValueString(ax.ChromeRole))
	}

	// Unwrap ignored nodes and root document wrappers while hoisting descendants.
	if ax.Ignored || role == "rootwebarea" || role == "webarea" || role == "document" || role == "inlinetextbox" || role == "linebreak" {
		// Still graft an embedded iframe if an ignored/wrapper node references a child frame.
		if ax.FrameID != "" && !b.attachedFrames[ax.FrameID] {
			if cf, ok := b.childByFrame[ax.FrameID]; ok {
				b.attachedFrames[ax.FrameID] = true
				return []Node{{
					Role:          "iframe",
					Name:          firstNonEmpty(cf.Name, axValueString(ax.Name), cf.URL),
					FrameID:       cf.FrameID,
					BackendNodeID: ax.BackendDOMNodeID,
					Children:      b.buildFrame(cf, true),
				}}
			}
		}
		var hoisted []Node
		for _, cid := range childrenByID[ax.NodeID] {
			hoisted = append(hoisted, b.visitNode(byID[cid], byID, childrenByID, visited, effFrame, parentName, isChildFrame)...)
		}
		return hoisted
	}

	name := strings.TrimSpace(axValueString(ax.Name))
	desc := strings.TrimSpace(axValueString(ax.Description))
	rawVal := axValueString(ax.Value)

	var da DOMAttributes
	if ax.BackendDOMNodeID > 0 && b.domAttrs != nil {
		da = b.domAttrs[ax.BackendDOMNodeID]
	}

	axAutocomplete, axInputType, states := extractAXProperties(ax.Properties, role)
	inputType := firstNonEmpty(da.Type, axInputType)
	autocomplete := firstNonEmpty(da.Autocomplete, axAutocomplete)
	label := firstNonEmpty(name, da.AriaLabel, da.Title)

	// Detect sensitive inputs across ALL six signals: type, autocomplete, name,
	// id, placeholder, and label/description.
	sig := FieldSignals{
		Role:         role,
		TagName:      da.TagName,
		Type:         inputType,
		Autocomplete: autocomplete,
		Name:         da.Name,
		ID:           da.ID,
		Placeholder:  da.Placeholder,
		Label:        label,
		Description:  firstNonEmpty(desc, da.Description),
		Value:        rawVal,
		ExtraAttrs:   da.Extra,
	}
	sensitive := IsSensitiveField(sig)
	value := rawVal
	if sensitive {
		value = ""
		b.sensitiveMasked++
	}

	// Prune redundant StaticText whose text equals the parent's accessible name.
	if role == "text" {
		if name == "" || (parentName != "" && strings.EqualFold(name, parentName)) {
			return nil
		}
		if looksLikeSensitiveValue(name) {
			b.sensitiveMasked++
			return nil
		}
	}

	// Build children unless sensitive (never include text mirrors inside sensitive inputs).
	var children []Node
	if !sensitive {
		childParentName := name
		if childParentName == "" {
			childParentName = parentName
		}
		for _, cid := range childrenByID[ax.NodeID] {
			children = append(children, b.visitNode(byID[cid], byID, childrenByID, visited, effFrame, childParentName, isChildFrame)...)
		}

		// Graft child iframe AX tree onto this host <iframe> node when matched.
		if role == "iframe" {
			targetFrame := ax.FrameID
			if targetFrame == "" {
				targetFrame = da.FrameID
			}
			if targetFrame != "" && !b.attachedFrames[targetFrame] {
				if cf, ok := b.childByFrame[targetFrame]; ok {
					b.attachedFrames[targetFrame] = true
					children = append(children, b.buildFrame(cf, true)...)
					if name == "" {
						name = firstNonEmpty(cf.Name, cf.URL)
					}
					effFrame = cf.FrameID
				}
			}
		}
	}

	// Compact structural wrappers (generic/none/presentation) that carry no name,
	// value, states, or sensitive flag by hoisting their children.
	if isCompactableWrapper(role) && name == "" && value == "" && len(states) == 0 && !sensitive {
		return children
	}

	nativeRef := ""
	if ax.BackendDOMNodeID == 0 && ax.NodeID != "" {
		nativeRef = NormalizeRef(string(ax.NodeID))
	}

	return []Node{{
		Role:          role,
		Name:          label,
		Value:         value,
		State:         states,
		InputType:     strings.ToLower(strings.TrimSpace(inputType)),
		Sensitive:     sensitive,
		Interactive:   isInteractiveRole(role),
		FrameID:       effFrame,
		BackendNodeID: ax.BackendDOMNodeID,
		NativeRef:     nativeRef,
		Children:      children,
	}}
}

func isCompactableWrapper(role string) bool {
	switch role {
	case "generic", "none", "presentation", "layouttable", "layouttablerow", "layouttablecell", "paragraph", "section", "group":
		return true
	default:
		return false
	}
}

func isInteractiveRole(role string) bool {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "button", "link", "textbox", "searchbox", "combobox", "listbox", "option",
		"checkbox", "radio", "switch", "slider", "spinbutton", "tab",
		"menuitem", "menuitemcheckbox", "menuitemradio", "treeitem", "input", "textarea", "password":
		return true
	default:
		return false
	}
}

func shouldAssignRef(n Node) bool {
	if n.Interactive || n.Sensitive {
		return true
	}
	if n.NativeRef != "" {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(n.Role)) {
	case "table", "grid", "row", "cell", "gridcell", "columnheader", "rowheader",
		"heading", "iframe", "dialog", "alertdialog", "form", "status", "alert",
		"listitem", "img", "navigation", "main", "region":
		return n.BackendNodeID > 0 || n.Name != "" || len(n.Children) > 0
	default:
		return n.BackendNodeID > 0 && n.Name != ""
	}
}

func normalizeAXRole(raw string) string {
	r := strings.ToLower(strings.TrimSpace(raw))
	switch r {
	case "statictext":
		return "text"
	case "genericcontainer":
		return "generic"
	case "iframepresentational":
		return "iframe"
	case "textfield", "textinput":
		return "textbox"
	case "comboboxgrouping", "comboboxmenubutton":
		return "combobox"
	case "pushbutton":
		return "button"
	default:
		return r
	}
}

func axValueString(v *accessibility.Value) string {
	if v == nil || len(v.Value) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal([]byte(v.Value), &s); err == nil {
		return s
	}
	var b bool
	if err := json.Unmarshal([]byte(v.Value), &b); err == nil {
		if b {
			return "true"
		}
		return "false"
	}
	var num float64
	if err := json.Unmarshal([]byte(v.Value), &num); err == nil {
		return strconv.FormatFloat(num, 'f', -1, 64)
	}
	return ""
}

func axValueBool(v *accessibility.Value) (bool, bool) {
	if v == nil || len(v.Value) == 0 {
		return false, false
	}
	var b bool
	if err := json.Unmarshal([]byte(v.Value), &b); err == nil {
		return b, true
	}
	var s string
	if err := json.Unmarshal([]byte(v.Value), &s); err == nil {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "true":
			return true, true
		case "false":
			return false, true
		}
	}
	return false, false
}

func extractAXProperties(props []*accessibility.Property, role string) (autocomplete, inputType string, states []string) {
	for _, p := range props {
		if p == nil || p.Value == nil {
			continue
		}
		name := strings.ToLower(strings.TrimSpace(string(p.Name)))
		switch name {
		case "autocomplete":
			if val := strings.TrimSpace(axValueString(p.Value)); val != "" && val != "none" {
				autocomplete = val
			}
		case "inputtype":
			inputType = strings.TrimSpace(axValueString(p.Value))
		case "disabled":
			if b, ok := axValueBool(p.Value); ok && b {
				states = append(states, "disabled")
			}
		case "checked":
			val := strings.ToLower(strings.TrimSpace(axValueString(p.Value)))
			if val == "true" {
				states = append(states, "checked")
			} else if val == "mixed" {
				states = append(states, "mixed")
			}
		case "selected":
			if b, ok := axValueBool(p.Value); ok && b {
				states = append(states, "selected")
			}
		case "expanded":
			if b, ok := axValueBool(p.Value); ok {
				if b {
					states = append(states, "expanded")
				} else {
					states = append(states, "collapsed")
				}
			}
		case "pressed":
			val := strings.ToLower(strings.TrimSpace(axValueString(p.Value)))
			if val == "true" {
				states = append(states, "pressed")
			} else if val == "mixed" {
				states = append(states, "mixed")
			}
		case "focused":
			if b, ok := axValueBool(p.Value); ok && b {
				states = append(states, "focused")
			}
		case "required":
			if b, ok := axValueBool(p.Value); ok && b {
				states = append(states, "required")
			}
		case "readonly":
			if b, ok := axValueBool(p.Value); ok && b {
				states = append(states, "readonly")
			}
		case "invalid":
			val := strings.ToLower(strings.TrimSpace(axValueString(p.Value)))
			if val != "" && val != "false" {
				states = append(states, "invalid")
			}
		case "modal":
			if b, ok := axValueBool(p.Value); ok && b {
				states = append(states, "modal")
			}
		case "multiselectable":
			if b, ok := axValueBool(p.Value); ok && b {
				states = append(states, "multiselectable")
			}
		case "current":
			val := strings.ToLower(strings.TrimSpace(axValueString(p.Value)))
			if val != "" && val != "false" {
				states = append(states, "current")
			}
		case "level":
			if role == "heading" {
				if val := strings.TrimSpace(axValueString(p.Value)); val != "" {
					states = append(states, "level="+val)
				}
			}
		}
	}
	if len(states) > 1 {
		slices.Sort(states)
		states = slices.Compact(states)
	}
	return autocomplete, inputType, states
}

// CaptureFromBackendSession calls sess.Snapshot on any ports.BrowserSession
// (playwright-mcp, playwright-persistent-mcp, chrome-devtools-mcp,
// browserbase-mcp, kernel-mcp, custom-mcp-browser, or box-chromedp) and
// normalizes it into HUGO's canonical Snapshot with stable per-browser refs,
// sensitive-input redaction, and untrusted DOM taint marking.
func (s *Service) CaptureFromBackendSession(ctx context.Context, sess ports.BrowserSession, opts Options) (Snapshot, error) {
	if sess == nil {
		return Snapshot{}, fmt.Errorf("%w: browser session is required", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	raw, err := sess.Snapshot(ctx, ports.BrowserSnapshotOpts{
		MaxNodes: opts.MaxNodes,
	})
	if err != nil {
		s.emitOutcome(ctx, opts.AccountID, opts.BotID, opts.RunID, sess.BackendKind(), "error", 0, 0, 0)
		return Snapshot{}, err
	}
	return s.NormalizeBrowserSnapshot(ctx, sess.ID(), sess.BackendKind(), raw, opts)
}

// NormalizeBrowserSnapshot normalizes a ports.BrowserSnapshot emitted by any
// BrowserBackend (playwright-mcp, chrome-devtools-mcp, browserbase-mcp,
// kernel-mcp, box-chromedp, custom-mcp-browser) into HUGO's canonical Snapshot
// with stable per-browser [eN] refs, sensitive-field masking, and Tainted=true.
func (s *Service) NormalizeBrowserSnapshot(
	ctx context.Context,
	browserID string,
	backendKind ports.BrowserBackendKind,
	raw ports.BrowserSnapshot,
	opts Options,
) (Snapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if backendKind == "" {
		backendKind = raw.BackendKind
	}
	if backendKind == "" {
		backendKind = ports.BrowserBackendPlaywrightMCP
	}
	bID := normalizeBrowserKey(browserID)
	pol := s.effectivePolicy(opts.Policy)

	var sensitiveMasked int
	rawNodes := convertPortsNodes(raw.Nodes, &sensitiveMasked)
	return s.finalizeSnapshot(ctx, bID, backendKind, raw.Page, rawNodes, 1, sensitiveMasked, pol, opts)
}

func convertPortsNodes(nodes []ports.BrowserNode, masked *int) []Node {
	if len(nodes) == 0 {
		return nil
	}
	out := make([]Node, 0, len(nodes))
	for _, bn := range nodes {
		role := normalizeAXRole(bn.Role)
		if role == "" {
			role = "generic"
		}
		var states []string
		if bn.Disabled {
			states = append(states, "disabled")
		}
		if bn.Checked != nil && *bn.Checked {
			states = append(states, "checked")
		}
		sig := FieldSignals{
			Role:     role,
			Type:     bn.InputType,
			Label:    bn.Name,
			Value:    bn.Value,
			Explicit: bn.Sensitive,
		}
		sensitive := IsSensitiveField(sig)
		val := bn.Value
		if sensitive {
			val = ""
			*masked++
		}
		n := Node{
			Role:        role,
			Name:        strings.TrimSpace(bn.Name),
			Value:       val,
			State:       states,
			InputType:   strings.ToLower(strings.TrimSpace(bn.InputType)),
			Sensitive:   sensitive,
			Interactive: isInteractiveRole(role),
			NativeRef:   NormalizeRef(bn.Ref),
		}
		if !sensitive && len(bn.Children) > 0 {
			n.Children = convertPortsNodes(bn.Children, masked)
		}
		out = append(out, n)
	}
	return out
}

// NormalizeCDPJSON decodes a raw CDP Accessibility.getFullAXTree JSON payload
// ({"nodes": [...]} or a bare JSON array of AX nodes) into HUGO's canonical
// Snapshot with stable refs, sensitive masking, and untrusted taint marking.
func (s *Service) NormalizeCDPJSON(
	ctx context.Context,
	browserID string,
	backendKind ports.BrowserBackendKind,
	rawJSON []byte,
	pageInfo ports.BrowserPageInfo,
	opts Options,
) (Snapshot, error) {
	trimmed := strings.TrimSpace(string(rawJSON))
	if trimmed == "" {
		return Snapshot{}, fmt.Errorf("%w: empty CDP accessibility payload", ports.ErrInvalidInput)
	}
	var result accessibility.GetFullAXTreeResult
	if strings.HasPrefix(trimmed, "[") {
		if err := json.Unmarshal([]byte(trimmed), &result.Nodes); err != nil {
			return Snapshot{}, fmt.Errorf("%w: invalid CDP AX nodes array: %v", ports.ErrInvalidInput, err)
		}
	} else {
		if err := json.Unmarshal([]byte(trimmed), &result); err != nil {
			return Snapshot{}, fmt.Errorf("%w: invalid CDP AX tree JSON: %v", ports.ErrInvalidInput, err)
		}
	}
	return s.BuildFromAXTrees(ctx, browserID, backendKind, pageInfo, []FrameAXTree{{Nodes: result.Nodes}}, nil, opts)
}

// wireMCPSnapshotNode mirrors JSON accessibility-tree nodes emitted by
// playwright-mcp, chrome-devtools-mcp, browserbase-mcp, and kernel-mcp doubles
// and upstream servers.
type wireMCPSnapshotNode struct {
	Ref          string                `json:"ref"`
	UID          string                `json:"uid"`
	ID           string                `json:"id"`
	Role         string                `json:"role"`
	Name         string                `json:"name"`
	Label        string                `json:"label"`
	Value        string                `json:"value"`
	InputType    string                `json:"input_type"`
	Type         string                `json:"type"`
	Autocomplete string                `json:"autocomplete"`
	HTMLName     string                `json:"html_name"`
	ElementID    string                `json:"element_id"`
	Placeholder  string                `json:"placeholder"`
	Description  string                `json:"description"`
	Sensitive    bool                  `json:"sensitive"`
	Interactive  bool                  `json:"interactive"`
	Disabled     bool                  `json:"disabled"`
	Checked      *bool                 `json:"checked"`
	State        []string              `json:"state"`
	Children     []wireMCPSnapshotNode `json:"children"`
}

type wireMCPSnapshotPayload struct {
	URL         string                `json:"url"`
	Title       string                `json:"title"`
	BackendKind string                `json:"backend_kind"`
	TabID       string                `json:"tab_id"`
	CompactTree string                `json:"compact_tree"`
	Tainted     bool                  `json:"tainted"`
	Nodes       []wireMCPSnapshotNode `json:"nodes"`
	AXNodes     []*accessibility.Node `json:"ax_nodes"`
}

// NormalizeMCPResult normalizes a raw ports.MCPToolResult returned by
// playwright-mcp, playwright-persistent-mcp, chrome-devtools-mcp,
// browserbase-mcp, or kernel-mcp into HUGO's canonical Snapshot with stable
// [eN] refs, sensitive-field masking, and Tainted=true.
//
// It handles:
//   - Structured JSON payloads (`StructuredContent` or JSON text content)
//   - Raw CDP `Accessibility.getFullAXTree` JSON (`nodes` with `nodeId`/`role.value`)
//   - HUGO compact text lines (`- [e2] textbox "Email" value="..."`)
//   - @playwright/mcp YAML snapshots (`- textbox "Password" [ref=e3]: ...`)
//   - chrome-devtools-mcp `take_snapshot` lines (`uid=1_3 button "Export"`)
func (s *Service) NormalizeMCPResult(
	ctx context.Context,
	browserID string,
	backendKind ports.BrowserBackendKind,
	res *ports.MCPToolResult,
	opts Options,
) (Snapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if res == nil {
		return Snapshot{}, fmt.Errorf("%w: MCP tool result is nil", ports.ErrInvalidInput)
	}
	if backendKind == "" {
		backendKind = ports.BrowserBackendPlaywrightMCP
	}
	bID := normalizeBrowserKey(browserID)
	pol := s.effectivePolicy(opts.Policy)

	// 1. Try StructuredContent first.
	if len(res.StructuredContent) > 0 {
		if snap, ok, normErr := s.tryNormalizeJSONPayload(ctx, bID, backendKind, res.StructuredContent, pol, opts); ok {
			return snap, normErr
		}
	}

	// 2. Inspect text content blocks (either JSON or YAML/compact text).
	var textBlocks []string
	for _, blk := range res.Content {
		txt := strings.TrimSpace(blk.Text)
		if txt == "" {
			continue
		}
		if strings.HasPrefix(txt, "{") || strings.HasPrefix(txt, "[") {
			if snap, ok, normErr := s.tryNormalizeJSONPayload(ctx, bID, backendKind, []byte(txt), pol, opts); ok {
				return snap, normErr
			}
		}
		textBlocks = append(textBlocks, blk.Text)
	}

	if len(textBlocks) == 0 {
		return s.finalizeSnapshot(ctx, bID, backendKind, ports.BrowserPageInfo{}, nil, 1, 0, pol, opts)
	}

	combined := strings.Join(textBlocks, "\n")
	pageInfo, rawNodes, masked := parseTextAccessibilityTree(combined)
	return s.finalizeSnapshot(ctx, bID, backendKind, pageInfo, rawNodes, 1, masked, pol, opts)
}

func (s *Service) tryNormalizeJSONPayload(
	ctx context.Context,
	browserID string,
	backendKind ports.BrowserBackendKind,
	raw []byte,
	pol Policy,
	opts Options,
) (Snapshot, bool, error) {
	// Detect raw CDP Accessibility.getFullAXTree shape (`nodeId` or object-typed `role`).
	if looksLikeCDPAXJSON(raw) {
		snap, err := s.NormalizeCDPJSON(ctx, browserID, backendKind, raw, ports.BrowserPageInfo{}, opts)
		return snap, true, err
	}

	var payload wireMCPSnapshotPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return Snapshot{}, false, nil
	}
	if len(payload.AXNodes) > 0 {
		pageInfo := ports.BrowserPageInfo{URL: payload.URL, Title: payload.Title}
		snap, err := s.BuildFromAXTrees(ctx, browserID, backendKind, pageInfo, []FrameAXTree{{Nodes: payload.AXNodes}}, nil, opts)
		return snap, true, err
	}
	if len(payload.Nodes) == 0 && payload.CompactTree == "" && payload.URL == "" && payload.Title == "" {
		return Snapshot{}, false, nil
	}

	if opts.TabID == "" && payload.TabID != "" {
		opts.TabID = payload.TabID
	}

	pageInfo := ports.BrowserPageInfo{
		URL:   strings.TrimSpace(payload.URL),
		Title: strings.TrimSpace(payload.Title),
	}

	var masked int
	var nodes []Node
	if len(payload.Nodes) > 0 {
		nodes = convertWireMCPNodes(payload.Nodes, &masked)
	} else if payload.CompactTree != "" {
		parsedPage, parsedNodes, parsedMasked := parseTextAccessibilityTree(payload.CompactTree)
		if pageInfo.URL == "" {
			pageInfo.URL = parsedPage.URL
		}
		if pageInfo.Title == "" {
			pageInfo.Title = parsedPage.Title
		}
		nodes = parsedNodes
		masked = parsedMasked
	}

	snap, err := s.finalizeSnapshot(ctx, browserID, backendKind, pageInfo, nodes, 1, masked, pol, opts)
	return snap, true, err
}

func looksLikeCDPAXJSON(raw []byte) bool {
	var probe struct {
		Nodes []struct {
			NodeID string          `json:"nodeId"`
			Role   json.RawMessage `json:"role"`
		} `json:"nodes"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil || len(probe.Nodes) == 0 {
		return false
	}
	first := probe.Nodes[0]
	if first.NodeID != "" {
		return true
	}
	trimmedRole := strings.TrimSpace(string(first.Role))
	return strings.HasPrefix(trimmedRole, "{")
}

func convertWireMCPNodes(nodes []wireMCPSnapshotNode, masked *int) []Node {
	if len(nodes) == 0 {
		return nil
	}
	out := make([]Node, 0, len(nodes))
	for _, wn := range nodes {
		role := normalizeAXRole(wn.Role)
		if role == "" {
			role = "generic"
		}
		label := firstNonEmpty(strings.TrimSpace(wn.Name), strings.TrimSpace(wn.Label))
		inputType := firstNonEmpty(wn.InputType, wn.Type)
		nativeRef := NormalizeRef(firstNonEmpty(wn.Ref, wn.UID))

		var states []string
		states = append(states, wn.State...)
		if wn.Disabled && !slices.Contains(states, "disabled") {
			states = append(states, "disabled")
		}
		if wn.Checked != nil && *wn.Checked && !slices.Contains(states, "checked") {
			states = append(states, "checked")
		}
		if len(states) > 1 {
			slices.Sort(states)
			states = slices.Compact(states)
		}

		sig := FieldSignals{
			Role:         role,
			Type:         inputType,
			Autocomplete: wn.Autocomplete,
			Name:         wn.HTMLName,
			ID:           firstNonEmpty(wn.ElementID, wn.ID),
			Placeholder:  wn.Placeholder,
			Label:        label,
			Description:  wn.Description,
			Value:        wn.Value,
			Explicit:     wn.Sensitive,
		}
		sensitive := IsSensitiveField(sig)
		val := wn.Value
		if sensitive {
			val = ""
			*masked++
		}

		n := Node{
			Role:        role,
			Name:        label,
			Value:       val,
			State:       states,
			InputType:   strings.ToLower(strings.TrimSpace(inputType)),
			Sensitive:   sensitive,
			Interactive: wn.Interactive || isInteractiveRole(role),
			NativeRef:   nativeRef,
		}
		if !sensitive && len(wn.Children) > 0 {
			n.Children = convertWireMCPNodes(wn.Children, masked)
		}
		out = append(out, n)
	}
	return out
}

var (
	rePageHeaderLine = regexp.MustCompile(`^page\s+"([^"]*)"(?:\s+url\s+(\S+))?`)
	reBracketRef     = regexp.MustCompile(`^-\s*\[([^\]]+)\]\s+([A-Za-z0-9_-]+)(?:\s+"([^"]*)")?(.*)$`)
	rePlaywrightYAML = regexp.MustCompile(`^-\s*([A-Za-z0-9_-]+)(?:\s+"([^"]*)")?(?:.*?\[ref=([^\]]+)\])?(.*)$`)
	reDevToolsUID    = regexp.MustCompile(`^uid=([^\s]+)\s+([A-Za-z0-9_-]+)(?:\s+"([^"]*)")?(.*)$`)
	reInlineValue    = regexp.MustCompile(`value="([^"]*)"`)
	reYAMLColonValue = regexp.MustCompile(`:\s*(.+)$`)
)

func parseTextAccessibilityTree(text string) (ports.BrowserPageInfo, []Node, int) {
	var pageInfo ports.BrowserPageInfo
	var nodes []Node
	masked := 0

	for rawLine := range strings.SplitSeq(text, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "```") {
			continue
		}
		if m := rePageHeaderLine.FindStringSubmatch(line); len(m) >= 2 {
			if pageInfo.Title == "" {
				pageInfo.Title = m[1]
			}
			if len(m) >= 3 && pageInfo.URL == "" {
				pageInfo.URL = strings.TrimSpace(m[2])
			}
			continue
		}
		if after, ok := strings.CutPrefix(line, "Page URL:"); ok {
			pageInfo.URL = strings.TrimSpace(after)
			continue
		}
		if after, ok := strings.CutPrefix(line, "Page Title:"); ok {
			pageInfo.Title = strings.TrimSpace(after)
			continue
		}

		var ref, role, name, tail string
		switch {
		case reBracketRef.MatchString(line):
			m := reBracketRef.FindStringSubmatch(line)
			ref, role, name, tail = m[1], m[2], m[3], m[4]
		case reDevToolsUID.MatchString(line):
			m := reDevToolsUID.FindStringSubmatch(line)
			ref, role, name, tail = m[1], m[2], m[3], m[4]
		case rePlaywrightYAML.MatchString(line):
			m := rePlaywrightYAML.FindStringSubmatch(line)
			role, name, ref, tail = m[1], m[2], m[3], m[4]
		default:
			continue
		}

		role = normalizeAXRole(role)
		if role == "" {
			continue
		}
		val := ""
		if vm := reInlineValue.FindStringSubmatch(tail); len(vm) == 2 {
			val = vm[1]
		} else if cm := reYAMLColonValue.FindStringSubmatch(tail); len(cm) == 2 {
			candidate := strings.Trim(strings.TrimSpace(cm[1]), `"'`)
			if candidate != "" && !strings.HasPrefix(candidate, "[") {
				val = candidate
			}
		}

		explicitSensitive := strings.Contains(strings.ToLower(tail), "[sensitive]") || strings.Contains(strings.ToLower(tail), "(sensitive)")
		sig := FieldSignals{
			Role:     role,
			Label:    name,
			Value:    val,
			Explicit: explicitSensitive,
		}
		sensitive := IsSensitiveField(sig)
		if sensitive {
			val = ""
			masked++
		}

		nodes = append(nodes, Node{
			Role:        role,
			Name:        strings.TrimSpace(name),
			Value:       val,
			Sensitive:   sensitive,
			Interactive: isInteractiveRole(role),
			NativeRef:   NormalizeRef(ref),
		})
	}
	return pageInfo, nodes, masked
}

func (s *Service) finalizeSnapshot(
	ctx context.Context,
	browserID string,
	backendKind ports.BrowserBackendKind,
	pageInfo ports.BrowserPageInfo,
	rawNodes []Node,
	frameCount int,
	initialMasked int,
	pol Policy,
	opts Options,
) (Snapshot, error) {
	// Always perform a final defense-in-depth sensitive redaction pass.
	nodes, extraMasked := MaskNodes(rawNodes)
	totalMasked := initialMasked + extraMasked

	if opts.InteractiveOnly {
		nodes = filterInteractiveNodes(nodes)
	}

	maxNodes := opts.effectiveMaxNodes()
	var truncated bool
	var totalCount int
	nodes, totalCount, truncated = truncateNodes(nodes, maxNodes)

	// Reconcile stable refs through this browser's single RefStore.
	refStore := s.refs.ForBrowser(browserID)
	batch := refStore.BeginSnapshot()
	assignStableRefs(nodes, batch, backendKind, opts.TabID, "")
	batch.Commit()

	// Mark snapshot taken so snapshot_first policy permits on-demand screenshots.
	s.recordSnapshotTaken(browserID)

	// Record untrusted DOM taint in the run's taint tracker (DOMAIN-FLOWS.md F2/F15).
	if s.taint != nil {
		_, _ = s.taint.RecordToolResult(ctx, taint.ToolObservation{
			AccountID:      opts.AccountID,
			BotID:          opts.BotID,
			RunID:          opts.RunID,
			ToolName:       ToolNameSnapshot,
			BrowserBackend: string(backendKind),
			Source:         taint.SourceBrowser,
			Untrusted:      true,
		})
	}

	snap := Snapshot{
		Title:          strings.TrimSpace(pageInfo.Title),
		URL:            strings.TrimSpace(pageInfo.URL),
		BackendKind:    backendKind,
		Tier:           backendKind.DefaultTier(),
		Nodes:          nodes,
		Tainted:        true,
		SnapshotFirst:  pol.effectiveSnapshotFirst(),
		ScreenshotMode: pol.effectiveScreenshotMode(),
		NodeCount:      totalCount,
		Truncated:      truncated,
		CapturedAt:     s.clock.Now().UTC(),
	}
	snap.Compact = snap.FormatCompact()

	s.emitOutcome(ctx, opts.AccountID, opts.BotID, opts.RunID, backendKind, "ok", totalCount, frameCount, totalMasked)
	return snap, nil
}

func assignStableRefs(nodes []Node, batch *RefBatch, backendKind ports.BrowserBackendKind, tabID, pathPrefix string) {
	roleOrdinal := make(map[string]int, len(nodes))
	for i := range nodes {
		n := &nodes[i]
		roleKey := n.Role + "|" + n.Name
		ord := roleOrdinal[roleKey]
		roleOrdinal[roleKey] = ord + 1

		nodePath := fmt.Sprintf("%s/%s#%d", pathPrefix, roleKey, ord)
		if shouldAssignRef(*n) {
			key := buildNodeKey(*n, backendKind, tabID, nodePath)
			ref := batch.Assign(RefTarget{
				Key:           key,
				FrameID:       n.FrameID,
				BackendNodeID: n.BackendNodeID,
				NativeRef:     n.NativeRef,
				BackendKind:   backendKind,
				Role:          n.Role,
				Name:          n.Name,
				Sensitive:     n.Sensitive,
			})
			n.Ref = ref
		}
		if len(n.Children) > 0 && !n.Sensitive {
			assignStableRefs(n.Children, batch, backendKind, tabID, nodePath)
		}
	}
}

func buildNodeKey(n Node, backendKind ports.BrowserBackendKind, tabID, nodePath string) NodeKey {
	if n.BackendNodeID > 0 {
		return NodeKey{
			FrameID:       n.FrameID,
			BackendNodeID: n.BackendNodeID,
		}
	}
	if n.NativeRef != "" {
		return NodeKey{
			FrameID:     n.FrameID,
			ExternalKey: fmt.Sprintf("mcp:%s:%s:%s:%s", backendKind, tabID, n.NativeRef, n.Role),
		}
	}
	return NodeKey{
		FrameID:     n.FrameID,
		ExternalKey: fmt.Sprintf("path:%s:%s:%s", backendKind, tabID, nodePath),
	}
}

func filterInteractiveNodes(nodes []Node) []Node {
	var out []Node
	for _, n := range nodes {
		children := filterInteractiveNodes(n.Children)
		if n.Interactive {
			cp := cloneNode(n)
			cp.Children = children
			out = append(out, cp)
		} else if len(children) > 0 {
			out = append(out, children...)
		}
	}
	return out
}

func truncateNodes(nodes []Node, limit int) ([]Node, int, bool) {
	if limit <= 0 {
		return nodes, countNodes(nodes), false
	}
	remaining := limit
	truncated := false
	var walk func(in []Node) []Node
	walk = func(in []Node) []Node {
		var out []Node
		for _, n := range in {
			if remaining <= 0 {
				truncated = true
				break
			}
			remaining--
			cp := n
			cp.Children = nil
			if len(n.Children) > 0 {
				if remaining > 0 {
					cp.Children = walk(n.Children)
				} else {
					truncated = true
				}
			}
			out = append(out, cp)
		}
		return out
	}
	res := walk(nodes)
	return res, limit - remaining, truncated
}

func countNodes(nodes []Node) int {
	total := 0
	for _, n := range nodes {
		total++
		total += countNodes(n.Children)
	}
	return total
}

// CaptureScreenshotCDP enforces snapshot_first, screenshot_mode, and the
// 3-image context budget before calling CDP Page.captureScreenshot.
func (s *Service) CaptureScreenshotCDP(
	ctx context.Context,
	runner CDPRunner,
	opts ports.BrowserScreenshotOpts,
	callOpts Options,
) (ports.BrowserScreenshot, error) {
	if runner == nil {
		return ports.BrowserScreenshot{}, fmt.Errorf("%w: cdp browser session is required", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	accountID := firstNonEmpty(callOpts.AccountID, runner.AccountID())
	botID := firstNonEmpty(callOpts.BotID, runner.BotID())
	runID := firstNonEmpty(callOpts.RunID, runner.RunID())
	browserID := normalizeBrowserKey(runner.ID())

	if err := s.reserveScreenshotSlot(browserID, callOpts.Policy); err != nil {
		s.emitOutcome(ctx, accountID, botID, runID, ports.BrowserBackendBoxChromeDP, "denied", 0, 0, 0)
		return ports.BrowserScreenshot{}, err
	}

	params := page.CaptureScreenshotParams{
		Format: page.CaptureScreenshotFormatPng,
	}
	if opts.FullPage {
		beyond := true
		params.CaptureBeyondViewport = &beyond
	}

	var res page.CaptureScreenshotResult
	if err := runner.RunContext(ctx, chromedp.Func(func(tCtx context.Context, _ *chromedp.Target) error {
		var callErr error
		res, callErr = chromedp.Call(tCtx, page.CaptureScreenshot, params)
		return callErr
	})); err != nil {
		s.ReleaseScreenshotSlot(browserID)
		s.emitOutcome(ctx, accountID, botID, runID, ports.BrowserBackendBoxChromeDP, "error", 0, 0, 0)
		return ports.BrowserScreenshot{}, fmt.Errorf("snapshot: Page.captureScreenshot: %w", err)
	}

	if s.taint != nil {
		_, _ = s.taint.RecordToolResult(ctx, taint.ToolObservation{
			AccountID:      accountID,
			BotID:          botID,
			RunID:          runID,
			ToolName:       ToolNameScreenshot,
			BrowserBackend: string(ports.BrowserBackendBoxChromeDP),
			Source:         taint.SourceBrowser,
			Untrusted:      true,
		})
	}

	s.emitOutcome(ctx, accountID, botID, runID, ports.BrowserBackendBoxChromeDP, "ok", 0, 1, 0)
	return ports.BrowserScreenshot{
		MIMEType: "image/png",
		Data:     slices.Clone(res.Data),
		Tainted:  true,
	}, nil
}

// CaptureScreenshotBackend enforces snapshot_first, screenshot_mode, and the
// 3-image context budget before invoking sess.Screenshot on any ports.BrowserSession.
func (s *Service) CaptureScreenshotBackend(
	ctx context.Context,
	sess ports.BrowserSession,
	opts ports.BrowserScreenshotOpts,
	callOpts Options,
) (ports.BrowserScreenshot, error) {
	if sess == nil {
		return ports.BrowserScreenshot{}, fmt.Errorf("%w: browser session is required", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	browserID := normalizeBrowserKey(sess.ID())

	if err := s.reserveScreenshotSlot(browserID, callOpts.Policy); err != nil {
		s.emitOutcome(ctx, callOpts.AccountID, callOpts.BotID, callOpts.RunID, sess.BackendKind(), "denied", 0, 0, 0)
		return ports.BrowserScreenshot{}, err
	}

	shot, err := sess.Screenshot(ctx, opts)
	if err != nil {
		s.ReleaseScreenshotSlot(browserID)
		s.emitOutcome(ctx, callOpts.AccountID, callOpts.BotID, callOpts.RunID, sess.BackendKind(), "error", 0, 0, 0)
		return ports.BrowserScreenshot{}, err
	}

	if s.taint != nil {
		_, _ = s.taint.RecordToolResult(ctx, taint.ToolObservation{
			AccountID:      callOpts.AccountID,
			BotID:          callOpts.BotID,
			RunID:          callOpts.RunID,
			ToolName:       ToolNameScreenshot,
			BrowserBackend: string(sess.BackendKind()),
			Source:         taint.SourceBrowser,
			Untrusted:      true,
		})
	}

	shot.Tainted = true
	s.emitOutcome(ctx, callOpts.AccountID, callOpts.BotID, callOpts.RunID, sess.BackendKind(), "ok", 0, 1, 0)
	return shot, nil
}

// ToolTarget identifies which browser backend session serves a tool call
// dispatched through loop.ToolRegistry. Either CDP or Backend must be set.
type ToolTarget struct {
	CDP     CDPRunner
	Backend ports.BrowserSession
	Policy  *Policy
}

// ToolTargetResolver resolves the active browser session for a run/tool call.
type ToolTargetResolver func(ctx context.Context, tc loop.ToolContext) (ToolTarget, error)

// RegisterTools registers browser_snapshot and browser_screenshot onto reg with
// loop.ToolClassBuiltin, ActionRead, untrusted browser taint markers, safe
// secret-free event-log summaries, and CR-007 screenshot policy enforcement.
func (s *Service) RegisterTools(reg *loop.ToolRegistry, resolve ToolTargetResolver) error {
	if reg == nil {
		return fmt.Errorf("%w: tool registry is required", ports.ErrInvalidInput)
	}
	if resolve == nil {
		return fmt.Errorf("%w: tool target resolver is required", ports.ErrInvalidInput)
	}

	snapshotSchema := json.RawMessage(`{"type":"object","properties":{"max_nodes":{"type":"integer","minimum":1},"interactive_only":{"type":"boolean"}}}`)
	screenshotSchema := json.RawMessage(`{"type":"object","properties":{"full_page":{"type":"boolean"}}}`)

	if err := reg.Register(
		ToolNameSnapshot,
		s.snapshotToolHandler(resolve),
		&ports.ToolAnnotations{ReadOnlyHint: true},
		loop.WithDescription("Capture the compact accessibility tree of the current browser page (including iframes) with stable element refs and sensitive-input redaction."),
		loop.WithInputSchema(snapshotSchema),
		loop.WithClass(loop.ToolClassBuiltin),
		loop.WithUntrusted(string(taint.SourceBrowser)),
		loop.WithActionKind(ports.ActionKindRead),
	); err != nil {
		return err
	}

	if err := reg.Register(
		ToolNameScreenshot,
		s.screenshotToolHandler(resolve),
		&ports.ToolAnnotations{ReadOnlyHint: true},
		loop.WithDescription("Capture an on-demand screenshot when permitted by routing policy (subject to snapshot_first, screenshot_mode, and the 3-image context budget)."),
		loop.WithInputSchema(screenshotSchema),
		loop.WithClass(loop.ToolClassBuiltin),
		loop.WithUntrusted(string(taint.SourceBrowser)),
		loop.WithActionKind(ports.ActionKindRead),
	); err != nil {
		return err
	}

	return nil
}

func (s *Service) snapshotToolHandler(resolve ToolTargetResolver) loop.ToolHandler {
	return func(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		var args struct {
			MaxNodes        int  `json:"max_nodes"`
			InteractiveOnly bool `json:"interactive_only"`
		}
		if len(tc.Call.Arguments) > 0 {
			if err := json.Unmarshal(tc.Call.Arguments, &args); err != nil {
				return loop.ToolResult{
					Content:   fmt.Sprintf("invalid browser_snapshot arguments: %v", err),
					IsError:   true,
					Untrusted: true,
					Source:    string(taint.SourceBrowser),
					Summary:   "Invalid browser_snapshot arguments",
				}, nil
			}
		}

		target, err := resolve(ctx, tc)
		if err != nil {
			return loop.ToolResult{
				Content:   SanitizeForEventLog(err.Error()),
				IsError:   true,
				Untrusted: true,
				Source:    string(taint.SourceBrowser),
				Summary:   "Failed to resolve browser session for snapshot",
			}, err
		}

		opts := Options{
			AccountID:       tc.AccountID,
			BotID:           tc.BotID,
			RunID:           tc.RunID,
			MaxNodes:        args.MaxNodes,
			InteractiveOnly: args.InteractiveOnly,
			Policy:          target.Policy,
		}

		var snap Snapshot
		switch {
		case target.CDP != nil:
			snap, err = s.CaptureCDP(ctx, target.CDP, opts)
		case target.Backend != nil:
			snap, err = s.CaptureFromBackendSession(ctx, target.Backend, opts)
		default:
			err = fmt.Errorf("%w: no browser target available", ports.ErrBackendUnavailable)
		}
		if err != nil {
			return loop.ToolResult{
				Content:   SanitizeForEventLog(err.Error()),
				IsError:   true,
				Untrusted: true,
				Source:    string(taint.SourceBrowser),
				Summary:   "browser_snapshot failed",
			}, err
		}

		// Summary intentionally omits page values and text so event-log entries
		// never store untrusted DOM content or secrets.
		return loop.ToolResult{
			Content:   snap.Compact,
			Untrusted: true,
			Source:    string(taint.SourceBrowser),
			Summary:   fmt.Sprintf("Captured browser snapshot (%d nodes, backend=%s)", snap.NodeCount, snap.BackendKind),
			Metadata: map[string]string{
				"backend_kind": string(snap.BackendKind),
				"node_count":   strconv.Itoa(snap.NodeCount),
				"tainted":      "true",
			},
		}, nil
	}
}

func (s *Service) screenshotToolHandler(resolve ToolTargetResolver) loop.ToolHandler {
	return func(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		var args struct {
			FullPage bool `json:"full_page"`
		}
		if len(tc.Call.Arguments) > 0 {
			if err := json.Unmarshal(tc.Call.Arguments, &args); err != nil {
				return loop.ToolResult{
					Content:   fmt.Sprintf("invalid browser_screenshot arguments: %v", err),
					IsError:   true,
					Untrusted: true,
					Source:    string(taint.SourceBrowser),
					Summary:   "Invalid browser_screenshot arguments",
				}, nil
			}
		}

		target, err := resolve(ctx, tc)
		if err != nil {
			return loop.ToolResult{
				Content:   SanitizeForEventLog(err.Error()),
				IsError:   true,
				Untrusted: true,
				Source:    string(taint.SourceBrowser),
				Summary:   "Failed to resolve browser session for screenshot",
			}, err
		}

		callOpts := Options{
			AccountID: tc.AccountID,
			BotID:     tc.BotID,
			RunID:     tc.RunID,
			Policy:    target.Policy,
		}
		shotOpts := ports.BrowserScreenshotOpts{FullPage: args.FullPage}

		var shot ports.BrowserScreenshot
		switch {
		case target.CDP != nil:
			shot, err = s.CaptureScreenshotCDP(ctx, target.CDP, shotOpts, callOpts)
		case target.Backend != nil:
			shot, err = s.CaptureScreenshotBackend(ctx, target.Backend, shotOpts, callOpts)
		default:
			err = fmt.Errorf("%w: no browser target available", ports.ErrBackendUnavailable)
		}
		if err != nil {
			// Return policy refusals cleanly to the model with actionable guidance
			// pointing to browser_snapshot (IsError=true, nil transport error when
			// refused by policy so the loop feeds the refusal back to the model).
			var polErr *ScreenshotPolicyError
			if errors.As(err, &polErr) {
				return loop.ToolResult{
					Content:   polErr.Error(),
					IsError:   true,
					Untrusted: true,
					Source:    string(taint.SourceBrowser),
					Summary:   fmt.Sprintf("Refused browser_screenshot (%s)", polErr.Code),
					Metadata: map[string]string{
						"policy_code": polErr.Code,
					},
				}, nil
			}
			return loop.ToolResult{
				Content:   SanitizeForEventLog(err.Error()),
				IsError:   true,
				Untrusted: true,
				Source:    string(taint.SourceBrowser),
				Summary:   "browser_screenshot failed",
			}, err
		}

		mimeType := firstNonEmpty(shot.MIMEType, "image/png")
		return loop.ToolResult{
			Content:   fmt.Sprintf("data:%s;base64,%s", mimeType, base64.StdEncoding.EncodeToString(shot.Data)),
			Untrusted: true,
			Source:    string(taint.SourceBrowser),
			Summary:   fmt.Sprintf("Captured browser screenshot (%d bytes)", len(shot.Data)),
			Metadata: map[string]string{
				"mime_type": mimeType,
				"bytes":     strconv.Itoa(len(shot.Data)),
				"tainted":   "true",
			},
		}, nil
	}
}

func (s *Service) emitOutcome(
	ctx context.Context,
	accountID, botID, runID string,
	backendKind ports.BrowserBackendKind,
	outcome string,
	nodeCount, frameCount, sensitiveMasked int,
) {
	s.toolCalls.Add(ctx, 1,
		attribute.String("tool_class", "builtin"),
		attribute.String("outcome", outcome),
	)
	if s.logger != nil {
		s.logger.InfoContext(ctx, snapshotLogEvent,
			slog.String("account_id", accountID),
			slog.String("bot_id", botID),
			slog.String("run_id", runID),
			slog.String("outcome", outcome),
			slog.String("backend_kind", string(backendKind)),
			slog.Int("node_count", nodeCount),
			slog.Int("frame_count", frameCount),
			slog.Int("sensitive_masked", sensitiveMasked),
		)
	}
}

func normalizeBrowserKey(id string) string {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" {
		return "default"
	}
	return trimmed
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

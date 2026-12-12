package install

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/mcp/registry"
	"github.com/hugo-ai/hugo/internal/plugins/bundle"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/policy/cel"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/skills/loader"
	skillstore "github.com/hugo-ai/hugo/internal/skills/store"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/internal/store/routines"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// MCPServerChange describes an existing remote MCP server whose transport, URL,
// or declared header set changed between two plugin versions.
type MCPServerChange struct {
	Name           string   `json:"name"`
	OldType        string   `json:"old_type"`
	NewType        string   `json:"new_type"`
	OldURL         string   `json:"old_url"`
	NewURL         string   `json:"new_url"`
	AddedHeaders   []string `json:"added_headers,omitempty"`
	RemovedHeaders []string `json:"removed_headers,omitempty"`
}

// StdioServerChange describes an existing stdio MCP server whose command,
// arguments, or placement changed between two plugin versions.
type StdioServerChange struct {
	Name string                 `json:"name"`
	Old  bundle.StdioServerSpec `json:"old"`
	New  bundle.StdioServerSpec `json:"new"`
}

// SkillScriptChange describes a bundled executable skill script whose content
// SHA-256 or runtime changed between two plugin versions (CR-003 / D-041).
type SkillScriptChange struct {
	Skill      string               `json:"skill"`
	Script     string               `json:"script"`
	OldRuntime loader.ScriptRuntime `json:"old_runtime"`
	NewRuntime loader.ScriptRuntime `json:"new_runtime"`
	OldSHA256  string               `json:"old_sha256"`
	NewSHA256  string               `json:"new_sha256"`
}

// PermissionDiff captures every added, removed, or modified permission between
// the currently installed plugin version and a candidate update bundle.
type PermissionDiff struct {
	AddedSites          []string                 `json:"added_sites,omitempty"`
	RemovedSites        []string                 `json:"removed_sites,omitempty"`
	AddedActionKinds    []string                 `json:"added_action_kinds,omitempty"`
	RemovedActionKinds  []string                 `json:"removed_action_kinds,omitempty"`
	AddedMCPServers     []MCPServerSnapshot      `json:"added_mcp_servers,omitempty"`
	RemovedMCPServers   []MCPServerSnapshot      `json:"removed_mcp_servers,omitempty"`
	ChangedMCPServers   []MCPServerChange        `json:"changed_mcp_servers,omitempty"`
	AddedStdioServers   []bundle.StdioServerSpec `json:"added_stdio_servers,omitempty"`
	RemovedStdioServers []bundle.StdioServerSpec `json:"removed_stdio_servers,omitempty"`
	ChangedStdioServers []StdioServerChange      `json:"changed_stdio_servers,omitempty"`
	AddedSecrets        []bundle.SecretSpec      `json:"added_secrets,omitempty"`
	RemovedSecrets      []bundle.SecretSpec      `json:"removed_secrets,omitempty"`
	AddedSkillScripts   []bundle.SkillScriptSpec `json:"added_skill_scripts,omitempty"`
	RemovedSkillScripts []bundle.SkillScriptSpec `json:"removed_skill_scripts,omitempty"`
	ChangedSkillScripts []SkillScriptChange      `json:"changed_skill_scripts,omitempty"`
}

// RequiresConsent reports whether the candidate update expands permissions or
// adds/modifies any executable skill script digest or runtime (CR-003 / D-041).
func (d PermissionDiff) RequiresConsent() bool {
	if len(d.AddedSites) > 0 ||
		len(d.AddedActionKinds) > 0 ||
		len(d.AddedMCPServers) > 0 ||
		len(d.AddedStdioServers) > 0 ||
		len(d.ChangedStdioServers) > 0 ||
		len(d.AddedSecrets) > 0 ||
		len(d.AddedSkillScripts) > 0 ||
		len(d.ChangedSkillScripts) > 0 {
		return true
	}
	for _, ch := range d.ChangedMCPServers {
		if ch.OldType != ch.NewType || ch.OldURL != ch.NewURL || len(ch.AddedHeaders) > 0 {
			return true
		}
	}
	return false
}

// IsEmpty reports whether no permissions were added, removed, or modified.
func (d PermissionDiff) IsEmpty() bool {
	return len(d.AddedSites) == 0 && len(d.RemovedSites) == 0 &&
		len(d.AddedActionKinds) == 0 && len(d.RemovedActionKinds) == 0 &&
		len(d.AddedMCPServers) == 0 && len(d.RemovedMCPServers) == 0 && len(d.ChangedMCPServers) == 0 &&
		len(d.AddedStdioServers) == 0 && len(d.RemovedStdioServers) == 0 && len(d.ChangedStdioServers) == 0 &&
		len(d.AddedSecrets) == 0 && len(d.RemovedSecrets) == 0 &&
		len(d.AddedSkillScripts) == 0 && len(d.RemovedSkillScripts) == 0 && len(d.ChangedSkillScripts) == 0
}

// Summary returns a concise, secret-free human-readable description of the diff.
func (d PermissionDiff) Summary() string {
	if !d.RequiresConsent() {
		if d.IsEmpty() {
			return "No permission changes."
		}
		return "Permissions narrowed; no new permissions requested."
	}
	var parts []string
	if len(d.AddedSites) > 0 {
		parts = append(parts, fmt.Sprintf("+%d site(s)", len(d.AddedSites)))
	}
	if len(d.AddedActionKinds) > 0 {
		parts = append(parts, fmt.Sprintf("+%d action kind(s)", len(d.AddedActionKinds)))
	}
	if len(d.AddedMCPServers) > 0 || len(d.ChangedMCPServers) > 0 {
		parts = append(parts, fmt.Sprintf("+%d/%d changed MCP server(s)", len(d.AddedMCPServers), len(d.ChangedMCPServers)))
	}
	if len(d.AddedStdioServers) > 0 || len(d.ChangedStdioServers) > 0 {
		parts = append(parts, fmt.Sprintf("+%d/%d changed stdio server(s)", len(d.AddedStdioServers), len(d.ChangedStdioServers)))
	}
	if len(d.AddedSecrets) > 0 {
		parts = append(parts, fmt.Sprintf("+%d secret(s)", len(d.AddedSecrets)))
	}
	if len(d.AddedSkillScripts) > 0 || len(d.ChangedSkillScripts) > 0 {
		parts = append(parts, fmt.Sprintf("+%d/%d changed skill script(s)", len(d.AddedSkillScripts), len(d.ChangedSkillScripts)))
	}
	return "Permission changes requiring consent: " + strings.Join(parts, ", ")
}

// DiffPermissions computes a deterministic permission diff from oldPerm to newPerm.
func DiffPermissions(oldPerm, newPerm PermissionSnapshot) PermissionDiff {
	var diff PermissionDiff

	diff.AddedSites, diff.RemovedSites = diffStringSlices(oldPerm.Sites, newPerm.Sites)
	diff.AddedActionKinds, diff.RemovedActionKinds = diffStringSlices(oldPerm.ActionKinds, newPerm.ActionKinds)

	// Remote MCP servers.
	oldMCP := make(map[string]MCPServerSnapshot, len(oldPerm.MCPServers))
	for _, s := range oldPerm.MCPServers {
		oldMCP[s.Name] = s
	}
	newMCP := make(map[string]MCPServerSnapshot, len(newPerm.MCPServers))
	for _, s := range newPerm.MCPServers {
		newMCP[s.Name] = s
	}
	for name, ns := range newMCP {
		osrv, ok := oldMCP[name]
		if !ok {
			diff.AddedMCPServers = append(diff.AddedMCPServers, ns)
			continue
		}
		addedH, removedH := diffStringSlices(osrv.HeaderNames, ns.HeaderNames)
		if osrv.Type != ns.Type || osrv.URL != ns.URL || len(addedH) > 0 || len(removedH) > 0 {
			diff.ChangedMCPServers = append(diff.ChangedMCPServers, MCPServerChange{
				Name:           name,
				OldType:        osrv.Type,
				NewType:        ns.Type,
				OldURL:         osrv.URL,
				NewURL:         ns.URL,
				AddedHeaders:   addedH,
				RemovedHeaders: removedH,
			})
		}
	}
	for name, osrv := range oldMCP {
		if _, ok := newMCP[name]; !ok {
			diff.RemovedMCPServers = append(diff.RemovedMCPServers, osrv)
		}
	}
	slices.SortFunc(diff.AddedMCPServers, func(a, b MCPServerSnapshot) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(diff.RemovedMCPServers, func(a, b MCPServerSnapshot) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(diff.ChangedMCPServers, func(a, b MCPServerChange) int { return strings.Compare(a.Name, b.Name) })

	// Stdio MCP servers.
	oldStdio := make(map[string]bundle.StdioServerSpec, len(oldPerm.StdioServers))
	for _, s := range oldPerm.StdioServers {
		oldStdio[s.Name] = s
	}
	newStdio := make(map[string]bundle.StdioServerSpec, len(newPerm.StdioServers))
	for _, s := range newPerm.StdioServers {
		newStdio[s.Name] = s
	}
	for name, ns := range newStdio {
		osrv, ok := oldStdio[name]
		if !ok {
			diff.AddedStdioServers = append(diff.AddedStdioServers, ns)
			continue
		}
		if osrv.Command != ns.Command || osrv.RunsOn != ns.RunsOn || !slices.Equal(osrv.Args, ns.Args) {
			diff.ChangedStdioServers = append(diff.ChangedStdioServers, StdioServerChange{
				Name: name,
				Old:  osrv,
				New:  ns,
			})
		}
	}
	for name, osrv := range oldStdio {
		if _, ok := newStdio[name]; !ok {
			diff.RemovedStdioServers = append(diff.RemovedStdioServers, osrv)
		}
	}
	slices.SortFunc(diff.AddedStdioServers, func(a, b bundle.StdioServerSpec) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(diff.RemovedStdioServers, func(a, b bundle.StdioServerSpec) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(diff.ChangedStdioServers, func(a, b StdioServerChange) int { return strings.Compare(a.Name, b.Name) })

	// Secrets.
	oldSec := make(map[string]bundle.SecretSpec, len(oldPerm.Secrets))
	for _, s := range oldPerm.Secrets {
		oldSec[s.Name] = s
	}
	newSec := make(map[string]bundle.SecretSpec, len(newPerm.Secrets))
	for _, s := range newPerm.Secrets {
		newSec[s.Name] = s
	}
	for name, ns := range newSec {
		if _, ok := oldSec[name]; !ok {
			diff.AddedSecrets = append(diff.AddedSecrets, ns)
		}
	}
	for name, osrv := range oldSec {
		if _, ok := newSec[name]; !ok {
			diff.RemovedSecrets = append(diff.RemovedSecrets, osrv)
		}
	}
	slices.SortFunc(diff.AddedSecrets, func(a, b bundle.SecretSpec) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(diff.RemovedSecrets, func(a, b bundle.SecretSpec) int { return strings.Compare(a.Name, b.Name) })

	// SkillScripts (CR-003 / D-041): keyed by (skill, script); any added script or changed SHA-256 / runtime triggers re-consent.
	type scriptKey struct {
		skill  string
		script string
	}
	oldScripts := make(map[scriptKey]bundle.SkillScriptSpec, len(oldPerm.SkillScripts))
	for _, sc := range oldPerm.SkillScripts {
		oldScripts[scriptKey{skill: sc.Skill, script: sc.Script}] = sc
	}
	newScripts := make(map[scriptKey]bundle.SkillScriptSpec, len(newPerm.SkillScripts))
	for _, sc := range newPerm.SkillScripts {
		newScripts[scriptKey{skill: sc.Skill, script: sc.Script}] = sc
	}
	for k, ns := range newScripts {
		osc, ok := oldScripts[k]
		if !ok {
			diff.AddedSkillScripts = append(diff.AddedSkillScripts, ns)
			continue
		}
		if !strings.EqualFold(osc.SHA256, ns.SHA256) || osc.Runtime != ns.Runtime {
			diff.ChangedSkillScripts = append(diff.ChangedSkillScripts, SkillScriptChange{
				Skill:      k.skill,
				Script:     k.script,
				OldRuntime: osc.Runtime,
				NewRuntime: ns.Runtime,
				OldSHA256:  strings.ToLower(osc.SHA256),
				NewSHA256:  strings.ToLower(ns.SHA256),
			})
		}
	}
	for k, osc := range oldScripts {
		if _, ok := newScripts[k]; !ok {
			diff.RemovedSkillScripts = append(diff.RemovedSkillScripts, osc)
		}
	}
	slices.SortFunc(diff.AddedSkillScripts, compareSkillScripts)
	slices.SortFunc(diff.RemovedSkillScripts, compareSkillScripts)
	slices.SortFunc(diff.ChangedSkillScripts, func(a, b SkillScriptChange) int {
		if c := strings.Compare(a.Skill, b.Skill); c != 0 {
			return c
		}
		return strings.Compare(a.Script, b.Script)
	})

	return diff
}

// UpdateCard is shown to the person when a plugin update is previewed or
// requires fresh consent because permissions expanded or skill scripts changed.
type UpdateCard struct {
	PluginName      string         `json:"plugin_name"`
	FromVersion     string         `json:"from_version"`
	ToVersion       string         `json:"to_version"`
	FromDigest      string         `json:"from_digest"`
	ToDigest        string         `json:"to_digest"`
	Diff            PermissionDiff `json:"diff"`
	RequiresConsent bool           `json:"requires_consent"`
	WasRevoked      bool           `json:"was_revoked,omitempty"`
	InstallCard     *InstallCard   `json:"install_card"`
	Summary         string         `json:"summary"`
}

// UpdateRequest configures one transactional plugin update (or preview).
type UpdateRequest struct {
	Bundle                 *bundle.Bundle
	Signature              []byte
	PublicKey              ed25519.PublicKey
	PublisherKeys          []mcpskills.PublisherKey
	Publisher              string
	Verified               bool
	Consent                *Consent
	RequireExplicitConsent bool
	BotID                  string
	Scope                  string
	RemotePlacement        registry.Placement
	RunID                  string
	ConversationID         string
	Tainted                bool
	IdempotencyKey         string
	ValidateOpts           []bundle.ValidateOption
}

// UninstallRequest configures removing an installed plugin and all of its
// materialized components.
type UninstallRequest struct {
	Name           string
	Actor          string
	ActorSource    taint.Source
	RunID          string
	ConversationID string
	Tainted        bool
	IdempotencyKey string
}

// RevocationInfo describes a revoked plugin digest.
type RevocationInfo struct {
	Digest    string    `json:"digest"`
	Name      string    `json:"name,omitempty"`
	Version   string    `json:"version,omitempty"`
	Reason    string    `json:"reason,omitempty"`
	RevokedAt time.Time `json:"revoked_at,omitempty"`
}

// RevocationNotice is emitted when SyncRevocations disables an installed plugin
// whose digest was revoked so the person is clearly notified.
type RevocationNotice struct {
	AccountID              string    `json:"account_id"`
	PluginName             string    `json:"plugin_name"`
	Version                string    `json:"version"`
	Digest                 string    `json:"digest"`
	Reason                 string    `json:"reason"`
	RevokedAt              time.Time `json:"revoked_at"`
	DisabledServers        int       `json:"disabled_servers"`
	DisabledSkills         int       `json:"disabled_skills"`
	PausedRoutines         int       `json:"paused_routines"`
	RevokedScriptApprovals int       `json:"revoked_script_approvals"`
	Message                string    `json:"message"`
}

// SyncRevocationsRequest supplies optional revocation entries received on sync
// in addition to the Installer's configured RevocationChecker.
type SyncRevocationsRequest struct {
	Revocations    []RevocationInfo
	RevokedDigests []string
	Actor          string
	RunID          string
	ConversationID string
}

// SyncRevocationsResult reports how many installed plugins were checked and
// disabled during one revocation sync pass.
type SyncRevocationsResult struct {
	Checked  int                `json:"checked"`
	Disabled int                `json:"disabled"`
	Notices  []RevocationNotice `json:"notices,omitempty"`
}

// MemoryRevocationList is a concurrency-safe in-memory RevocationChecker useful
// for local sync caches, tests, and fakes.
type MemoryRevocationList struct {
	mu      sync.RWMutex
	clock   ports.Clock
	entries map[string]RevocationInfo // canonical "sha256:<hex>" -> info
}

var _ RevocationChecker = (*MemoryRevocationList)(nil)

// NewMemoryRevocationList constructs an empty MemoryRevocationList.
func NewMemoryRevocationList(clock ports.Clock) *MemoryRevocationList {
	if clock == nil {
		clock = ports.RealClock{}
	}
	return &MemoryRevocationList{
		clock:   clock,
		entries: make(map[string]RevocationInfo),
	}
}

// Revoke adds info to the revocation list keyed by its canonical digest.
func (m *MemoryRevocationList) Revoke(info RevocationInfo) error {
	norm, err := NormalizeDigest(info.Digest)
	if err != nil {
		return err
	}
	info.Digest = norm
	if info.RevokedAt.IsZero() {
		info.RevokedAt = m.clock.Now().UTC()
	} else {
		info.RevokedAt = info.RevokedAt.UTC()
	}
	m.mu.Lock()
	m.entries[norm] = info
	m.mu.Unlock()
	return nil
}

// RevokeDigest records a digest revocation with reason.
func (m *MemoryRevocationList) RevokeDigest(digest, reason string) error {
	return m.Revoke(RevocationInfo{
		Digest: digest,
		Reason: strings.TrimSpace(reason),
	})
}

// Unrevoke removes digest from the in-memory revocation list.
func (m *MemoryRevocationList) Unrevoke(digest string) {
	if norm, err := NormalizeDigest(digest); err == nil {
		m.mu.Lock()
		delete(m.entries, norm)
		m.mu.Unlock()
	}
}

// CheckRevoked returns the RevocationInfo if digest is revoked, or (nil, nil).
func (m *MemoryRevocationList) CheckRevoked(ctx context.Context, digest string) (*RevocationInfo, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	norm, err := NormalizeDigest(digest)
	if err != nil {
		return nil, err
	}
	m.mu.RLock()
	info, ok := m.entries[norm]
	m.mu.RUnlock()
	if !ok {
		return nil, nil
	}
	cp := info
	return &cp, nil
}

// List returns all recorded revocations sorted by digest.
func (m *MemoryRevocationList) List() []RevocationInfo {
	m.mu.RLock()
	out := make([]RevocationInfo, 0, len(m.entries))
	for _, info := range m.entries {
		out = append(out, info)
	}
	m.mu.RUnlock()
	slices.SortFunc(out, func(a, b RevocationInfo) int {
		return strings.Compare(a.Digest, b.Digest)
	})
	return out
}

// RegistryRevocationChecker checks `registry_versions` (DB-MCP-SKILLS) for
// revoked plugin digests.
type RegistryRevocationChecker struct {
	Versions ports.Repo[mcpskills.RegistryVersion]
}

var _ RevocationChecker = (*RegistryRevocationChecker)(nil)

// CheckRevoked queries registry_versions for any version with digest whose
// RevokedAt timestamp is non-nil.
func (c *RegistryRevocationChecker) CheckRevoked(ctx context.Context, digest string) (*RevocationInfo, error) {
	if c == nil || c.Versions == nil {
		return nil, nil
	}
	norm, err := NormalizeDigest(digest)
	if err != nil {
		return nil, err
	}
	bareHex := strings.TrimPrefix(norm, "sha256:")

	cursor := ""
	seen := make(map[string]struct{})
	for {
		page, err := c.Versions.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
		})
		if err != nil {
			return nil, err
		}
		for _, rv := range page.Items {
			if rv.RevokedAt == nil {
				continue
			}
			rvNorm, rerr := NormalizeDigest(rv.Digest)
			if (rerr == nil && rvNorm == norm) || strings.EqualFold(strings.TrimSpace(rv.Digest), bareHex) {
				return &RevocationInfo{
					Digest:    norm,
					Name:      rv.Name,
					Version:   rv.Version,
					Reason:    "revoked in plugin registry",
					RevokedAt: rv.RevokedAt.UTC(),
				}, nil
			}
		}
		if page.NextCursor == "" {
			break
		}
		if _, dup := seen[page.NextCursor]; dup {
			break
		}
		seen[page.NextCursor] = struct{}{}
		cursor = page.NextCursor
	}
	return nil, nil
}

// PreviewUpdate validates a candidate update bundle, verifies its Ed25519
// signature, checks revocation, computes the PermissionDiff against the
// installed version, and returns the UpdateCard without writing any state.
func (i *Installer) PreviewUpdate(ctx context.Context, req UpdateRequest) (*UpdateCard, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, err := ports.RequireAccount(ctx); err != nil {
		return nil, err
	}
	report, err := i.validateAndVerify(ctx, req.Bundle, req.Signature, req.PublicKey, req.PublisherKeys, req.ValidateOpts)
	if err != nil {
		return nil, err
	}
	digest := req.Bundle.CanonicalDigest()
	if err := i.checkNotRevoked(ctx, digest); err != nil {
		return nil, err
	}
	existingRow, prevState, err := i.Get(ctx, req.Bundle.Manifest.Name)
	if err != nil {
		return nil, err
	}

	newPerm := buildPermissionSnapshot(req.Bundle, report)
	diff := DiffPermissions(prevState.Permissions, newPerm)
	wasRevoked := prevState.Status == StatusRevoked
	needsConsent := diff.RequiresConsent() || wasRevoked || req.RequireExplicitConsent
	installCard := BuildInstallCard(req.Bundle, report, req.Publisher, req.Verified, true)

	return &UpdateCard{
		PluginName:      req.Bundle.Manifest.Name,
		FromVersion:     existingRow.Version,
		ToVersion:       req.Bundle.Manifest.Version,
		FromDigest:      existingRow.Digest,
		ToDigest:        digest,
		Diff:            diff,
		RequiresConsent: needsConsent,
		WasRevoked:      wasRevoked,
		InstallCard:     installCard,
		Summary: fmt.Sprintf(
			"Update %s %s -> %s: %s",
			req.Bundle.Manifest.Name,
			existingRow.Version,
			req.Bundle.Manifest.Version,
			diff.Summary(),
		),
	}, nil
}

// Update upgrades an installed plugin to a new signed, validated bundle:
//   - Refuses bad signatures (`bad_signature`) and revoked digests (`revoked_digest`), writing nothing.
//   - Computes PermissionDiff against the installed version (sites, actionKinds, MCP servers, stdioServers, secrets, and CR-003 skillScripts[] including changed SHA-256 or runtime).
//   - If permissions expand, any skill script is added or changes SHA-256/runtime, or the plugin was previously revoked, requires fresh human consent bound to the new bundle digest (returning ErrPermissionEscalation / ErrConsentRequired, writing nothing).
//   - If permissions are unchanged or narrowed and Consent is omitted, auto-applies while preserving existing still-matching approvals.
//   - Revokes stale skill_script_approvals when script digests change and records new approvals ONLY for explicitly consented skillScripts.
func (i *Installer) Update(ctx context.Context, req UpdateRequest) (*InstallResult, error) {
	ctx, span := i.tracer.Start(ctx, "plugins.install.update")
	defer span.End()

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	if err := i.checkTrustedCaller(ctx, req.RunID, req.Tainted, req.Consent); err != nil {
		i.logEvent(ctx, acct, req.BotID, req.RunID, ErrorCode(err), "update", req.Bundle)
		return nil, err
	}

	report, err := i.validateAndVerify(ctx, req.Bundle, req.Signature, req.PublicKey, req.PublisherKeys, req.ValidateOpts)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, outcomeForError(err))
		i.logEvent(ctx, acct, req.BotID, req.RunID, outcomeForError(err), "update", req.Bundle)
		return nil, err
	}
	digest := req.Bundle.CanonicalDigest()
	if err := i.checkNotRevoked(ctx, digest); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, CodeRevokedDigest)
		i.logEvent(ctx, acct, req.BotID, req.RunID, CodeRevokedDigest, "update", req.Bundle)
		return nil, err
	}

	lock := i.lockForPlugin(acct, req.Bundle.Manifest.Name)
	lock.Lock()
	defer lock.Unlock()

	existingRow, prevState, err := i.Get(ctx, req.Bundle.Manifest.Name)
	if err != nil {
		i.logEvent(ctx, acct, req.BotID, req.RunID, outcomeForError(err), "update", req.Bundle)
		return nil, err
	}

	newPerm := buildPermissionSnapshot(req.Bundle, report)
	diff := DiffPermissions(prevState.Permissions, newPerm)
	wasRevoked := prevState.Status == StatusRevoked
	needsConsent := diff.RequiresConsent() || wasRevoked || req.RequireExplicitConsent

	var consentedScripts []bundle.SkillScriptSpec
	var actor string
	if needsConsent {
		if req.Consent == nil || !req.Consent.Accepted {
			err := newCodedError(CodePermissionEscalation, diff.Summary(), ErrPermissionEscalation, ErrConsentRequired)
			span.RecordError(err)
			span.SetStatus(codes.Error, CodePermissionEscalation)
			i.logEvent(ctx, acct, req.BotID, req.RunID, CodePermissionEscalation, "update", req.Bundle)
			return nil, err
		}
		consentedScripts, err = validateConsent(req.Consent, digest, newPerm)
		if err != nil {
			escErr := newCodedError(CodePermissionEscalation, err.Error(), ErrPermissionEscalation, ErrConsentRequired)
			span.RecordError(escErr)
			span.SetStatus(codes.Error, CodePermissionEscalation)
			i.logEvent(ctx, acct, req.BotID, req.RunID, CodePermissionEscalation, "update", req.Bundle)
			return nil, escErr
		}
		actor = strings.TrimSpace(req.Consent.ConsentedBy)
	} else {
		if req.Consent != nil {
			consentedScripts, err = validateConsent(req.Consent, digest, newPerm)
			if err != nil {
				span.RecordError(err)
				span.SetStatus(codes.Error, outcomeForError(err))
				i.logEvent(ctx, acct, req.BotID, req.RunID, outcomeForError(err), "update", req.Bundle)
				return nil, err
			}
			actor = strings.TrimSpace(req.Consent.ConsentedBy)
		} else {
			actor = strings.TrimSpace(prevState.Consent.ConsentedBy)
			if actor == "" {
				actor = "person"
			}
			// Preserve previously consented scripts that remain completely unchanged in the new version.
			consentedScripts = intersectUnchangedScripts(prevState.Consent.ConsentedSkillScript, newPerm.SkillScripts)
		}
	}

	reqScope := req.Scope
	if strings.TrimSpace(reqScope) == "" {
		reqScope = prevState.Artifacts.Scope
	}
	reqBotID := strings.TrimSpace(req.BotID)
	if reqBotID == "" {
		reqBotID = prevState.Artifacts.BotID
	}
	scope, botID, err := i.resolveScopeAndBot(reqScope, reqBotID, len(report.Routines) > 0)
	if err != nil {
		return nil, err
	}
	remotePlacement, err := i.resolveRemotePlacement(req.RemotePlacement)
	if err != nil {
		return nil, err
	}
	if err := i.checkDependenciesForReport(report, len(consentedScripts) > 0); err != nil {
		return nil, err
	}

	idemHash := hashInstallPayload("update", req.Bundle.Manifest.Name, req.Bundle.Manifest.Version, digest, scope, botID, req.Consent)
	if cached, hit, conflict := i.checkIdempotency(acct, "update", req.IdempotencyKey, idemHash); conflict {
		return nil, fmt.Errorf("%w: idempotency key reused with different payload", ports.ErrConflict)
	} else if hit {
		cp := cloneInstallResult(cached.result)
		cp.Idempotent = true
		return cp, nil
	}

	// Audit row FIRST (fail-closed) before any filesystem or database mutation.
	if err := i.recordAudit(ctx, audit.Entry{
		AccountID: acct,
		Actor:     actor,
		BotID:     botID,
		RunID:     strings.TrimSpace(req.RunID),
		Tool:      "plugin_update",
		Kind:      ports.ActionKindChange,
		Target:    auditTarget(req.Bundle.Manifest.Name, req.Bundle.Manifest.Version, digest),
		Outcome:   "allow",
		Secrets:   i.knownSecrets,
	}); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, audit.ErrCodeAuditUnavailable)
		i.logEvent(ctx, acct, botID, req.RunID, audit.ErrCodeAuditUnavailable, "update", req.Bundle)
		return nil, err
	}

	now := i.clock.Now().UTC()

	// Stage/unpack new directory if PluginDir is set.
	var unpackDir, newSubdir, oldSubdirToRemove, backupDir string
	if i.pluginDir != "" {
		newSubdir = req.Bundle.Ref()
		if newSubdir != prevState.Artifacts.UnpackSubdir {
			unpackDir, err = unpackBundle(i.pluginDir, newSubdir, req.Bundle)
			if err != nil {
				span.RecordError(err)
				span.SetStatus(codes.Error, CodeUnpackFailed)
				i.logEvent(ctx, acct, botID, req.RunID, CodeUnpackFailed, "update", req.Bundle)
				return nil, err
			}
			oldSubdirToRemove = prevState.Artifacts.UnpackSubdir
		} else {
			// Same <name>@<version> directory: move old aside temporarily so rollback can restore it.
			target := filepath.Join(i.pluginDir, newSubdir)
			if _, statErr := os.Lstat(target); statErr == nil {
				backupDir = filepath.Join(i.pluginDir, ".backup-"+req.Bundle.Manifest.Name+"-"+mcpskills.NewULID())
				if rerr := os.Rename(target, backupDir); rerr != nil {
					return nil, newCodedError(CodeUnpackFailed, fmt.Sprintf("backup existing plugin directory: %v", rerr), rerr)
				}
			}
			unpackDir, err = unpackBundle(i.pluginDir, newSubdir, req.Bundle)
			if err != nil {
				if backupDir != "" {
					_ = os.Rename(backupDir, target)
				}
				span.RecordError(err)
				span.SetStatus(codes.Error, CodeUnpackFailed)
				i.logEvent(ctx, acct, botID, req.RunID, CodeUnpackFailed, "update", req.Bundle)
				return nil, err
			}
		}
	}

	nextArtifacts := InstalledArtifacts{
		Scope:             scope,
		BotID:             botID,
		UnpackSubdir:      newSubdir,
		MCPServerByName:   make(map[string]string),
		SkillByDir:        make(map[string]string),
		RoutineByPath:     make(map[string]string),
		RoutineTriggerIDs: make(map[string][]string),
	}

	var (
		updatedServers  []registry.ServerConfig
		updatedSkills   []mcpskills.Skill
		updatedRoutines []routines.Routine
		approvedScripts []ports.SkillScriptApproval
		installedRow    mcpskills.PluginInstalled
		storedState     StoredPluginState
	)

	txErr := i.runInTx(ctx, func(txCtx context.Context) error {
		// 1. Reconcile MCP servers.
		if i.mcpServers != nil {
			desired := buildMCPServerConfigs(acct, req.Bundle, report, scope, remotePlacement)
			desiredByName := make(map[string]registry.ServerConfig, len(desired))
			for _, sc := range desired {
				desiredByName[sc.Name] = sc
			}
			// Remove servers dropped in the new version.
			for oldName, oldID := range prevState.Artifacts.MCPServerByName {
				if _, keep := desiredByName[oldName]; !keep {
					if derr := i.mcpServers.Delete(txCtx, oldID); derr != nil && !errors.Is(derr, ports.ErrNotFound) {
						return fmt.Errorf("plugin update: delete removed mcp server %q: %w", oldName, derr)
					}
				}
			}
			// Create or update servers in deterministic order.
			for _, sc := range desired {
				if existingID, ok := prevState.Artifacts.MCPServerByName[sc.Name]; ok {
					prevCfg, gerr := i.mcpServers.Get(txCtx, existingID)
					if gerr == nil {
						sc.ID = existingID
						// Keep enabled only if previously enabled, not revoked, and connection details didn't change.
						if prevCfg.Enabled && !wasRevoked && !prevCfg.NeedsRestart(sc) {
							sc.Enabled = true
						} else {
							sc.Enabled = false
						}
						upd, uerr := i.mcpServers.Update(txCtx, sc, nil)
						if uerr != nil {
							return fmt.Errorf("plugin update: update mcp server %q: %w", sc.Name, uerr)
						}
						updatedServers = append(updatedServers, upd)
						nextArtifacts.MCPServerIDs = append(nextArtifacts.MCPServerIDs, upd.ID)
						nextArtifacts.MCPServerByName[upd.Name] = upd.ID
						continue
					}
				}
				// Newly added server MUST start disabled until tested.
				sc.Enabled = false
				created, cerr := i.mcpServers.Create(txCtx, sc)
				if cerr != nil {
					return fmt.Errorf("plugin update: create mcp server %q: %w", sc.Name, cerr)
				}
				updatedServers = append(updatedServers, created)
				nextArtifacts.MCPServerIDs = append(nextArtifacts.MCPServerIDs, created.ID)
				nextArtifacts.MCPServerByName[created.Name] = created.ID
			}
		}

		// 2. Reconcile skills via SKL-STORE.
		if i.skills != nil {
			bundleSkills := extractBundleSkills(req.Bundle, report)
			desiredDirs := make(map[string]struct{}, len(bundleSkills))
			for _, entry := range bundleSkills {
				desiredDirs[entry.Dir] = struct{}{}
			}
			// Remove dropped skills.
			for oldDir, oldSkillID := range prevState.Artifacts.SkillByDir {
				if _, keep := desiredDirs[oldDir]; !keep {
					if derr := i.skills.Delete(txCtx, skillstore.DeleteRequest{
						SkillID:        oldSkillID,
						Author:         actor,
						RunID:          req.RunID,
						ConversationID: req.ConversationID,
					}); derr != nil && !errors.Is(derr, ports.ErrNotFound) {
						return fmt.Errorf("plugin update: delete removed skill %q: %w", oldDir, derr)
					}
				}
			}
			var botPtr *string
			skillScope := loader.ScopeAccount
			if strings.HasPrefix(scope, registry.ScopeBotPrefix) && botID != "" {
				bID := botID
				botPtr = &bID
				skillScope = loader.ScopeBot
			}
			for _, entry := range bundleSkills {
				dir := entry.Dir
				inputs := entry.Files
				enabled := true
				if oldSkillID, existed := prevState.Artifacts.SkillByDir[dir]; existed {
					if _, gerr := i.skills.Get(txCtx, oldSkillID); gerr == nil {
						saved, uerr := i.skills.Update(txCtx, skillstore.UpdateRequest{
							SkillID:        oldSkillID,
							Source:         loader.SourcePlugin,
							Enabled:        &enabled,
							Files:          inputs,
							Author:         actor,
							RunID:          req.RunID,
							ConversationID: req.ConversationID,
						})
						if uerr != nil {
							return fmt.Errorf("plugin update: update skill %q: %w", dir, uerr)
						}
						updatedSkills = append(updatedSkills, saved.Skill)
						nextArtifacts.SkillIDs = append(nextArtifacts.SkillIDs, saved.Skill.ID)
						nextArtifacts.SkillByDir[dir] = saved.Skill.ID
						continue
					}
				}
				saved, cerr := i.skills.Create(txCtx, skillstore.CreateRequest{
					BotID:          botPtr,
					Source:         loader.SourcePlugin,
					Scope:          skillScope,
					Enabled:        &enabled,
					Files:          inputs,
					Author:         actor,
					RunID:          req.RunID,
					ConversationID: req.ConversationID,
				})
				if cerr != nil {
					return fmt.Errorf("plugin update: create skill %q: %w", dir, cerr)
				}
				updatedSkills = append(updatedSkills, saved.Skill)
				nextArtifacts.SkillIDs = append(nextArtifacts.SkillIDs, saved.Skill.ID)
				nextArtifacts.SkillByDir[dir] = saved.Skill.ID
			}
		}

		// 3. Reconcile digest-pinned skill_script_approvals (CR-003 / D-041):
		// revoke any active approvals whose script path/SHA-256 no longer matches,
		// and record new approvals ONLY for explicitly consented scripts.
		if i.scriptApprovals != nil {
			declaredBySkill := make(map[string]map[string]string)
			for _, sc := range report.SkillScripts {
				if skillID, ok := nextArtifacts.SkillByDir[sc.Skill]; ok {
					if declaredBySkill[skillID] == nil {
						declaredBySkill[skillID] = make(map[string]string)
					}
					declaredBySkill[skillID][sc.Script] = strings.ToLower(sc.SHA256)
				}
			}
			for _, skillID := range nextArtifacts.SkillIDs {
				existingApprs, lerr := i.scriptApprovals.ListBySkill(txCtx, skillID)
				if lerr != nil {
					return fmt.Errorf("plugin update: list script approvals for skill %q: %w", skillID, lerr)
				}
				curScripts := declaredBySkill[skillID]
				for _, ap := range existingApprs {
					if ap.RevokedAt != nil {
						continue
					}
					curSHA, exists := curScripts[ap.ScriptPath]
					if !exists || !strings.EqualFold(curSHA, ap.ScriptSHA256) {
						if rerr := i.scriptApprovals.Revoke(txCtx, ap.ID, now); rerr != nil && !errors.Is(rerr, ports.ErrNotFound) {
							return fmt.Errorf("plugin update: revoke stale script approval %q: %w", ap.ID, rerr)
						}
					}
				}
			}
			for _, sc := range consentedScripts {
				skillID, ok := nextArtifacts.SkillByDir[sc.Skill]
				if !ok || skillID == "" {
					return fmt.Errorf("%w: consented script references unknown skill %q", ports.ErrInvalidInput, sc.Skill)
				}
				if existingAppr, lerr := i.scriptApprovals.Lookup(txCtx, skillID, sc.Script, sc.SHA256); lerr == nil && existingAppr.RevokedAt == nil {
					approvedScripts = append(approvedScripts, existingAppr)
					continue
				}
				ap := ports.SkillScriptApproval{
					ID:           mcpskills.NewULID(),
					AccountID:    acct,
					SkillID:      skillID,
					ScriptPath:   sc.Script,
					ScriptSHA256: sc.SHA256,
					Runtime:      ports.SkillScriptRuntime(sc.Runtime),
					ApprovedBy:   actor,
					ApprovedAt:   now,
				}
				if rerr := i.scriptApprovals.Record(txCtx, ap); rerr != nil {
					return fmt.Errorf("plugin update: record script approval %q/%q: %w", sc.Skill, sc.Script, rerr)
				}
				approvedScripts = append(approvedScripts, ap)
			}
		}

		// 4. Reconcile routines & triggers (new or changed routines remain paused).
		if i.routines != nil {
			desiredPaths := make(map[string]struct{}, len(report.Routines))
			for _, rt := range report.Routines {
				desiredPaths[rt.Path] = struct{}{}
			}
			for oldPath, oldRoutID := range prevState.Artifacts.RoutineByPath {
				if _, keep := desiredPaths[oldPath]; !keep {
					if i.routineTriggers != nil {
						for _, tid := range prevState.Artifacts.RoutineTriggerIDs[oldRoutID] {
							_ = i.routineTriggers.Delete(txCtx, tid)
						}
					}
					if derr := i.routines.Delete(txCtx, oldRoutID); derr != nil && !errors.Is(derr, ports.ErrNotFound) {
						return fmt.Errorf("plugin update: delete removed routine %q: %w", oldPath, derr)
					}
				}
			}
			for _, rt := range report.Routines {
				var row routines.Routine
				if oldRoutID, ok := prevState.Artifacts.RoutineByPath[rt.Path]; ok {
					if prevRout, gerr := i.routines.Get(txCtx, oldRoutID); gerr == nil {
						triggersChanged := false
						if i.routineTriggers != nil {
							oldTrigs := make([]string, 0, len(prevState.Artifacts.RoutineTriggerIDs[oldRoutID]))
							for _, tid := range prevState.Artifacts.RoutineTriggerIDs[oldRoutID] {
								if trRow, terr := i.routineTriggers.Get(txCtx, tid); terr == nil {
									oldTrigs = append(oldTrigs, trRow.Kind+"|"+string(trRow.Spec))
								}
								_ = i.routineTriggers.Delete(txCtx, tid)
							}
							newTrigs := make([]string, 0, len(rt.Triggers))
							for _, tr := range rt.Triggers {
								if specJSON, jerr := marshalTriggerSpec(tr); jerr == nil {
									newTrigs = append(newTrigs, strings.TrimSpace(tr.Kind)+"|"+string(specJSON))
								}
							}
							slices.Sort(oldTrigs)
							slices.Sort(newTrigs)
							triggersChanged = !slices.Equal(oldTrigs, newTrigs)
						}
						enabled := prevRout.Enabled && !wasRevoked && prevRout.Instruction == rt.Instruction && !triggersChanged
						row = routines.Routine{
							ID:            prevRout.ID,
							AccountID:     acct,
							BotID:         botID,
							Name:          rt.Name,
							Instruction:   rt.Instruction,
							Model:         prevRout.Model,
							Enabled:       enabled,
							RememberItems: prevRout.RememberItems,
							Retry:         prevRout.Retry,
							Version:       prevRout.Version + 1,
						}
					}
				}
				if row.ID == "" {
					row = routines.Routine{
						ID:          routines.NewULID(),
						AccountID:   acct,
						BotID:       botID,
						Name:        rt.Name,
						Instruction: rt.Instruction,
						Enabled:     false, // Newly added routines always start paused.
						Retry:       "none",
						Version:     1,
					}
				}
				if perr := i.routines.Put(txCtx, row); perr != nil {
					return fmt.Errorf("plugin update: store routine %q: %w", rt.Name, perr)
				}
				updatedRoutines = append(updatedRoutines, row)
				nextArtifacts.RoutineIDs = append(nextArtifacts.RoutineIDs, row.ID)
				nextArtifacts.RoutineByPath[rt.Path] = row.ID

				if i.routineTriggers != nil {
					for _, tr := range rt.Triggers {
						specJSON, jerr := marshalTriggerSpec(tr)
						if jerr != nil {
							return fmt.Errorf("plugin update: encode trigger for %q: %w", rt.Name, jerr)
						}
						trigRow := routines.RoutineTrigger{
							ID:        routines.NewULID(),
							AccountID: acct,
							RoutineID: row.ID,
							Kind:      strings.TrimSpace(tr.Kind),
							Spec:      specJSON,
						}
						if terr := i.routineTriggers.Put(txCtx, trigRow); terr != nil {
							return fmt.Errorf("plugin update: create trigger for %q: %w", rt.Name, terr)
						}
						nextArtifacts.RoutineTriggerIDs[row.ID] = append(nextArtifacts.RoutineTriggerIDs[row.ID], trigRow.ID)
					}
				}
			}
		}

		// 5. Reconcile bundled CEL policies.
		if i.policies != nil {
			for _, oldPID := range prevState.Artifacts.PolicyRuleIDs {
				_ = i.policies.Delete(txCtx, oldPID)
			}
			for _, pf := range report.Policies {
				for _, ruleSpec := range pf.Rules {
					var reasonPtr *string
					if strings.TrimSpace(ruleSpec.Reason) != "" {
						r := strings.TrimSpace(ruleSpec.Reason)
						reasonPtr = &r
					}
					row := approvals.PolicyRule{
						ID:        mcpskills.NewULID(),
						AccountID: acct,
						Scope:     string(cel.ScopePlugin),
						RuleID:    req.Bundle.Manifest.Name + ":" + ruleSpec.ID,
						WhenCEL:   ruleSpec.When,
						Then:      string(ruleSpec.Then),
						Reason:    reasonPtr,
						Version:   1,
					}
					if perr := i.policies.Put(txCtx, row); perr != nil {
						return fmt.Errorf("plugin update: store policy rule %q: %w", ruleSpec.ID, perr)
					}
					nextArtifacts.PolicyRuleIDs = append(nextArtifacts.PolicyRuleIDs, row.ID)
				}
			}
		}

		// 6. Persist updated `plugins_installed` row.
		consentRec := prevState.Consent
		if req.Consent != nil {
			consentedAt := req.Consent.ConsentedAt.UTC()
			if consentedAt.IsZero() {
				consentedAt = now
			}
			consentRec = ConsentRecord{
				Digest:               digest,
				ConsentedBy:          actor,
				ConsentedAt:          consentedAt,
				Sites:                sortedUniqueStrings(req.Consent.Sites),
				ActionKinds:          sortedUniqueStrings(req.Consent.ActionKinds),
				MCPServers:           sortedUniqueStrings(req.Consent.MCPServers),
				StdioServers:         sortedUniqueStrings(req.Consent.StdioServers),
				Secrets:              sortedUniqueStrings(req.Consent.Secrets),
				ConsentedSkillScript: cloneSkillScripts(consentedScripts),
			}
		} else {
			consentRec.Digest = digest
			consentRec.ConsentedSkillScript = cloneSkillScripts(consentedScripts)
		}

		storedState = StoredPluginState{
			SchemaVersion: storedStateSchemaVersion,
			Status:        StatusActive,
			Consent:       consentRec,
			Permissions:   newPerm,
			Artifacts:     nextArtifacts,
		}
		consentRaw, merr := json.Marshal(storedState)
		if merr != nil {
			return fmt.Errorf("plugin update: marshal state: %w", merr)
		}

		pubPtr := existingRow.Publisher
		if p := strings.TrimSpace(req.Publisher); p != "" {
			pubPtr = &p
		}
		installedRow = mcpskills.PluginInstalled{
			Name:        req.Bundle.Manifest.Name,
			AccountID:   acct,
			Version:     req.Bundle.Manifest.Version,
			Digest:      digest,
			Publisher:   pubPtr,
			SignatureOK: true,
			Consent:     mcpskills.JSONRaw(consentRaw),
			InstalledAt: now,
		}
		if perr := i.plugins.Put(txCtx, installedRow); perr != nil {
			return fmt.Errorf("plugin update: persist plugin record: %w", perr)
		}

		return i.emitInstalledEvents(txCtx, installedRow, actor, "update", botID, req.ConversationID, req.RunID)
	})
	if txErr != nil {
		if unpackDir != "" {
			_ = os.RemoveAll(unpackDir)
		}
		if backupDir != "" && newSubdir != "" {
			_ = os.Rename(backupDir, filepath.Join(i.pluginDir, newSubdir))
		}
		span.RecordError(txErr)
		span.SetStatus(codes.Error, outcomeForError(txErr))
		i.logEvent(ctx, acct, botID, req.RunID, outcomeForError(txErr), "update", req.Bundle)
		return nil, txErr
	}

	if oldSubdirToRemove != "" {
		_ = removeUnpackedDir(i.pluginDir, oldSubdirToRemove)
	}
	if backupDir != "" {
		_ = os.RemoveAll(backupDir)
	}

	i.publishBusEvent(ctx, "plugin.installed", gen.PluginInstalledEvent{
		Name:        installedRow.Name,
		Version:     installedRow.Version,
		Digest:      installedRow.Digest,
		Publisher:   derefStr(installedRow.Publisher),
		SignatureOk: boolPtr(true),
	})

	card := BuildInstallCard(req.Bundle, report, derefStr(installedRow.Publisher), req.Verified, true)
	diffCopy := diff
	result := &InstallResult{
		Plugin:          installedRow,
		State:           storedState,
		Card:            card,
		Report:          report,
		UnpackDir:       unpackDir,
		MCPServers:      updatedServers,
		Skills:          updatedSkills,
		Routines:        updatedRoutines,
		ApprovedScripts: approvedScripts,
		Diff:            &diffCopy,
	}
	i.recordIdempotency(acct, "update", req.IdempotencyKey, idemEntry{
		payloadHash: idemHash,
		result:      cloneInstallResult(result),
	})
	span.SetAttributes(
		attribute.String("plugin.from_version", existingRow.Version),
		attribute.String("plugin.to_version", installedRow.Version),
	)
	i.logEvent(ctx, acct, botID, req.RunID, "ok", "update", req.Bundle)
	return result, nil
}

// Uninstall removes an installed plugin and all of its materialized MCP
// servers, skills, script approvals, routines, triggers, policies, unpacked
// files, and `plugins_installed` record within the caller's tenant.
func (i *Installer) Uninstall(ctx context.Context, req UninstallRequest) error {
	ctx, span := i.tracer.Start(ctx, "plugins.install.uninstall")
	defer span.End()

	if err := ctx.Err(); err != nil {
		return err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return ErrNotInstalled
	}
	if req.Tainted {
		return ErrUntrustedActor
	}
	if i.taint != nil && strings.TrimSpace(req.RunID) != "" {
		if runTainted, terr := i.taint.Tainted(ctx, req.RunID); terr != nil || runTainted {
			return ErrUntrustedActor
		}
	}
	if err := validateActorTrust(req.Actor, req.ActorSource); err != nil {
		return err
	}
	actor := strings.TrimSpace(req.Actor)
	if actor == "" {
		actor = "person"
	}

	idemHash := hashInstallPayload("uninstall", name, "", "", "", actor, nil)
	if cached, hit, conflict := i.checkIdempotency(acct, "uninstall", req.IdempotencyKey, idemHash); conflict {
		return fmt.Errorf("%w: idempotency key reused with different payload", ports.ErrConflict)
	} else if hit && cached.uninstalled {
		return nil
	}

	lock := i.lockForPlugin(acct, name)
	lock.Lock()
	defer lock.Unlock()

	if cached, hit, conflict := i.checkIdempotency(acct, "uninstall", req.IdempotencyKey, idemHash); conflict {
		return fmt.Errorf("%w: idempotency key reused with different payload", ports.ErrConflict)
	} else if hit && cached.uninstalled {
		return nil
	}

	existingRow, state, err := i.Get(ctx, name)
	if err != nil {
		return err
	}

	// Audit row FIRST (fail-closed) before deleting state.
	if err := i.recordAudit(ctx, audit.Entry{
		AccountID: acct,
		Actor:     actor,
		BotID:     state.Artifacts.BotID,
		RunID:     strings.TrimSpace(req.RunID),
		Tool:      "plugin_uninstall",
		Kind:      ports.ActionKindDelete,
		Target:    auditTarget(existingRow.Name, existingRow.Version, existingRow.Digest),
		Outcome:   "allow",
		Secrets:   i.knownSecrets,
	}); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, audit.ErrCodeAuditUnavailable)
		return err
	}

	now := i.clock.Now().UTC()
	txErr := i.runInTx(ctx, func(txCtx context.Context) error {
		if i.policies != nil {
			for _, pid := range state.Artifacts.PolicyRuleIDs {
				if derr := i.policies.Delete(txCtx, pid); derr != nil && !errors.Is(derr, ports.ErrNotFound) {
					return derr
				}
			}
		}
		if i.routines != nil {
			for _, rid := range state.Artifacts.RoutineIDs {
				if i.routineTriggers != nil {
					for _, tid := range state.Artifacts.RoutineTriggerIDs[rid] {
						if derr := i.routineTriggers.Delete(txCtx, tid); derr != nil && !errors.Is(derr, ports.ErrNotFound) {
							return derr
						}
					}
				}
				if derr := i.routines.Delete(txCtx, rid); derr != nil && !errors.Is(derr, ports.ErrNotFound) {
					return derr
				}
			}
		}
		if i.scriptApprovals != nil {
			for _, sid := range state.Artifacts.SkillIDs {
				apprs, lerr := i.scriptApprovals.ListBySkill(txCtx, sid)
				if lerr != nil && !errors.Is(lerr, ports.ErrNotFound) {
					return lerr
				}
				for _, ap := range apprs {
					if ap.RevokedAt == nil {
						if rerr := i.scriptApprovals.Revoke(txCtx, ap.ID, now); rerr != nil && !errors.Is(rerr, ports.ErrNotFound) {
							return rerr
						}
					}
				}
			}
		}
		if i.skills != nil {
			for _, sid := range state.Artifacts.SkillIDs {
				if derr := i.skills.Delete(txCtx, skillstore.DeleteRequest{
					SkillID:        sid,
					Author:         actor,
					RunID:          req.RunID,
					ConversationID: req.ConversationID,
				}); derr != nil && !errors.Is(derr, ports.ErrNotFound) {
					return derr
				}
			}
		}
		if i.mcpServers != nil {
			for _, srvID := range state.Artifacts.MCPServerIDs {
				if derr := i.mcpServers.Delete(txCtx, srvID); derr != nil && !errors.Is(derr, ports.ErrNotFound) {
					return derr
				}
			}
		}
		if derr := i.plugins.Delete(txCtx, existingRow.Name); derr != nil {
			return derr
		}
		if i.events != nil {
			if _, err := i.events.Append(txCtx, eventlog.AppendRequest{
				Event: gen.ConfigChangedEvent{
					ObjectType: "plugin",
					ID:         existingRow.Name,
					Version:    2,
					ChangedBy:  actor,
					Operation:  "delete",
				},
				BotID:          state.Artifacts.BotID,
				ConversationID: strings.TrimSpace(req.ConversationID),
				RunID:          strings.TrimSpace(req.RunID),
			}); err != nil {
				return fmt.Errorf("plugin uninstall: emit config.changed: %w", err)
			}
		}
		return nil
	})
	if txErr != nil {
		span.RecordError(txErr)
		span.SetStatus(codes.Error, outcomeForError(txErr))
		return txErr
	}

	if i.pluginDir != "" && state.Artifacts.UnpackSubdir != "" {
		_ = removeUnpackedDir(i.pluginDir, state.Artifacts.UnpackSubdir)
	}
	i.recordIdempotency(acct, "uninstall", req.IdempotencyKey, idemEntry{
		payloadHash: idemHash,
		uninstalled: true,
	})
	if i.logger != nil {
		i.logger.InfoContext(
			ctx,
			LogEvent,
			slog.String("account_id", acct),
			slog.String("bot_id", state.Artifacts.BotID),
			slog.String("run_id", strings.TrimSpace(req.RunID)),
			slog.String("outcome", "ok"),
			slog.String("op", "uninstall"),
			slog.String("plugin_name", existingRow.Name),
			slog.String("plugin_version", existingRow.Version),
			slog.String("digest", existingRow.Digest),
		)
	}
	return nil
}

// SyncRevocations checks every installed plugin for the caller's tenant against
// both the supplied sync revocation payload and the Installer's RevocationChecker.
// Any active plugin matching a revoked digest has its MCP servers disabled,
// skills disabled, routines paused, skill_script_approvals revoked, policies
// removed, status marked `revoked`, `plugin.revoked` event emitted, and user
// notice delivered. Calling SyncRevocations again is idempotent.
func (i *Installer) SyncRevocations(ctx context.Context, req SyncRevocationsRequest) (*SyncRevocationsResult, error) {
	ctx, span := i.tracer.Start(ctx, "plugins.install.sync_revocations")
	defer span.End()

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}

	extraRevoked := make(map[string]RevocationInfo)
	for _, info := range req.Revocations {
		if norm, nerr := NormalizeDigest(info.Digest); nerr == nil {
			info.Digest = norm
			extraRevoked[norm] = info
		}
	}
	for _, raw := range req.RevokedDigests {
		if norm, nerr := NormalizeDigest(raw); nerr == nil {
			if _, exists := extraRevoked[norm]; !exists {
				extraRevoked[norm] = RevocationInfo{
					Digest: norm,
					Reason: "revoked digest",
				}
			}
		}
	}

	var installed []mcpskills.PluginInstalled
	cursor := ""
	seen := make(map[string]struct{})
	for {
		page, lerr := i.plugins.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
		})
		if lerr != nil {
			return nil, lerr
		}
		for _, item := range page.Items {
			if item.AccountID != "" && item.AccountID != acct {
				continue
			}
			installed = append(installed, item)
		}
		if page.NextCursor == "" {
			break
		}
		if _, dup := seen[page.NextCursor]; dup {
			break
		}
		seen[page.NextCursor] = struct{}{}
		cursor = page.NextCursor
	}

	actor := strings.TrimSpace(req.Actor)
	if actor == "" {
		actor = "sync"
	}

	res := &SyncRevocationsResult{}
	for _, row := range installed {
		res.Checked++
		normDigest, nerr := NormalizeDigest(row.Digest)
		if nerr != nil {
			continue
		}

		var revInfo *RevocationInfo
		if info, ok := extraRevoked[normDigest]; ok {
			cp := info
			revInfo = &cp
		} else if i.revocations != nil {
			checked, cerr := i.revocations.CheckRevoked(ctx, normDigest)
			if cerr != nil {
				return res, fmt.Errorf("plugin sync revocations: check %q: %w", row.Name, cerr)
			}
			revInfo = checked
		}
		if revInfo == nil {
			continue
		}

		lock := i.lockForPlugin(acct, row.Name)
		lock.Lock()
		notice, disabled, derr := i.disableRevokedPluginLocked(ctx, acct, row.Name, *revInfo, actor, req.RunID, req.ConversationID)
		lock.Unlock()
		if derr != nil {
			span.RecordError(derr)
			span.SetStatus(codes.Error, outcomeForError(derr))
			return res, derr
		}
		if disabled && notice != nil {
			res.Disabled++
			res.Notices = append(res.Notices, *notice)
		}
	}

	span.SetAttributes(
		attribute.Int("plugin.checked", res.Checked),
		attribute.Int("plugin.disabled", res.Disabled),
	)
	return res, nil
}

// DisableRevokedPlugin disables one installed plugin immediately when its
// digest is revoked, returning the emitted RevocationNotice (or nil if it was
// already disabled as revoked).
func (i *Installer) DisableRevokedPlugin(ctx context.Context, name string, info RevocationInfo, actor string) (*RevocationNotice, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return nil, ErrNotInstalled
	}
	if strings.TrimSpace(actor) == "" {
		actor = "sync"
	}
	lock := i.lockForPlugin(acct, trimmed)
	lock.Lock()
	defer lock.Unlock()

	notice, _, err := i.disableRevokedPluginLocked(ctx, acct, trimmed, info, actor, "", "")
	return notice, err
}

func (i *Installer) disableRevokedPluginLocked(
	ctx context.Context,
	acct, name string,
	info RevocationInfo,
	actor, runID, conversationID string,
) (*RevocationNotice, bool, error) {
	row, state, err := i.Get(ctx, name)
	if err != nil {
		return nil, false, err
	}
	if state.Status == StatusRevoked {
		return nil, false, nil
	}

	reason := strings.TrimSpace(info.Reason)
	if reason == "" {
		reason = "plugin digest revoked"
	}
	now := i.clock.Now().UTC()
	revokedAt := info.RevokedAt.UTC()
	if revokedAt.IsZero() {
		revokedAt = now
	}

	// Audit row FIRST (fail-closed) before disabling components.
	if err := i.recordAudit(ctx, audit.Entry{
		AccountID: acct,
		Actor:     actor,
		BotID:     state.Artifacts.BotID,
		RunID:     strings.TrimSpace(runID),
		Tool:      "plugin_revoke_sync",
		Kind:      ports.ActionKindChange,
		Target:    auditTarget(row.Name, row.Version, row.Digest),
		Outcome:   "allow",
		Secrets:   i.knownSecrets,
	}); err != nil {
		return nil, false, err
	}

	var (
		disabledServers int
		disabledSkills  int
		pausedRoutines  int
		revokedScripts  int
	)

	txErr := i.runInTx(ctx, func(txCtx context.Context) error {
		// 1. Disable all plugin-owned MCP servers (closing live sessions).
		if i.mcpServers != nil {
			for _, srvID := range state.Artifacts.MCPServerIDs {
				if _, serr := i.mcpServers.SetEnabled(txCtx, srvID, false, nil); serr != nil {
					if errors.Is(serr, ports.ErrNotFound) {
						continue
					}
					return fmt.Errorf("plugin revoke: disable mcp server %q: %w", srvID, serr)
				}
				disabledServers++
			}
		}

		// 2. Revoke all active skill_script_approvals for plugin-owned skills.
		if i.scriptApprovals != nil {
			for _, sid := range state.Artifacts.SkillIDs {
				apprs, lerr := i.scriptApprovals.ListBySkill(txCtx, sid)
				if lerr != nil && !errors.Is(lerr, ports.ErrNotFound) {
					return fmt.Errorf("plugin revoke: list script approvals for skill %q: %w", sid, lerr)
				}
				for _, ap := range apprs {
					if ap.RevokedAt == nil {
						if rerr := i.scriptApprovals.Revoke(txCtx, ap.ID, revokedAt); rerr != nil && !errors.Is(rerr, ports.ErrNotFound) {
							return fmt.Errorf("plugin revoke: revoke script approval %q: %w", ap.ID, rerr)
						}
						revokedScripts++
					}
				}
			}
		}

		// 3. Disable all plugin-owned skills (removing them from live progressive-disclosure indices).
		if i.skills != nil {
			for _, sid := range state.Artifacts.SkillIDs {
				sk, gerr := i.skills.Get(txCtx, sid)
				if gerr != nil {
					if errors.Is(gerr, ports.ErrNotFound) {
						continue
					}
					return fmt.Errorf("plugin revoke: get skill %q: %w", sid, gerr)
				}
				if !sk.Enabled {
					continue
				}
				loaded, lerr := i.skills.LoadRevision(txCtx, sid, sk.Revision)
				if lerr != nil {
					return fmt.Errorf("plugin revoke: load skill revision %q: %w", sid, lerr)
				}
				disabled := false
				if _, uerr := i.skills.Update(txCtx, skillstore.UpdateRequest{
					SkillID:        sid,
					Source:         loader.Source(sk.Source),
					Enabled:        &disabled,
					Files:          loaded.Files,
					BaseRevision:   sk.Revision,
					Author:         actor,
					RunID:          runID,
					ConversationID: conversationID,
				}); uerr != nil {
					return fmt.Errorf("plugin revoke: disable skill %q: %w", sid, uerr)
				}
				disabledSkills++
			}
		}

		// 4. Pause all plugin-owned routines (`Enabled = false`).
		if i.routines != nil {
			for _, rid := range state.Artifacts.RoutineIDs {
				rt, gerr := i.routines.Get(txCtx, rid)
				if gerr != nil {
					if errors.Is(gerr, ports.ErrNotFound) {
						continue
					}
					return fmt.Errorf("plugin revoke: get routine %q: %w", rid, gerr)
				}
				if rt.Enabled {
					rt.Enabled = false
					rt.Version++
					if perr := i.routines.Put(txCtx, rt); perr != nil {
						return fmt.Errorf("plugin revoke: pause routine %q: %w", rid, perr)
					}
					pausedRoutines++
				}
			}
		}

		// 5. Remove plugin-owned CEL policy rules.
		if i.policies != nil {
			for _, pid := range state.Artifacts.PolicyRuleIDs {
				if derr := i.policies.Delete(txCtx, pid); derr != nil && !errors.Is(derr, ports.ErrNotFound) {
					return fmt.Errorf("plugin revoke: delete policy rule %q: %w", pid, derr)
				}
			}
		}

		// 6. Mark installed plugin record as revoked so sync is idempotent.
		state.Status = StatusRevoked
		ts := revokedAt
		state.RevokedAt = &ts
		state.RevokeReason = reason
		consentRaw, merr := json.Marshal(state)
		if merr != nil {
			return fmt.Errorf("plugin revoke: marshal state: %w", merr)
		}
		row.Consent = mcpskills.JSONRaw(consentRaw)
		if perr := i.plugins.Put(txCtx, row); perr != nil {
			return fmt.Errorf("plugin revoke: persist revoked status: %w", perr)
		}

		// 7. Emit `plugin.revoked` and `config.changed` sync events.
		if i.events != nil {
			if _, err := i.events.Append(txCtx, eventlog.AppendRequest{
				Event: gen.PluginRevokedEvent{
					Name:    row.Name,
					Version: row.Version,
					Digest:  row.Digest,
					Reason:  reason,
				},
				BotID:          state.Artifacts.BotID,
				ConversationID: strings.TrimSpace(conversationID),
				RunID:          strings.TrimSpace(runID),
			}); err != nil {
				return fmt.Errorf("plugin revoke: emit plugin.revoked: %w", err)
			}
			if _, err := i.events.Append(txCtx, eventlog.AppendRequest{
				Event: gen.ConfigChangedEvent{
					ObjectType: "plugin",
					ID:         row.Name,
					Version:    2,
					ChangedBy:  actor,
					Operation:  "revoke",
				},
				BotID:          state.Artifacts.BotID,
				ConversationID: strings.TrimSpace(conversationID),
				RunID:          strings.TrimSpace(runID),
			}); err != nil {
				return fmt.Errorf("plugin revoke: emit config.changed: %w", err)
			}
		}
		return nil
	})
	if txErr != nil {
		return nil, false, txErr
	}

	notice := RevocationNotice{
		AccountID:              acct,
		PluginName:             row.Name,
		Version:                row.Version,
		Digest:                 row.Digest,
		Reason:                 reason,
		RevokedAt:              revokedAt,
		DisabledServers:        disabledServers,
		DisabledSkills:         disabledSkills,
		PausedRoutines:         pausedRoutines,
		RevokedScriptApprovals: revokedScripts,
		Message: fmt.Sprintf(
			"Plugin %s@%s (%s) was revoked and disabled (%d server(s) disabled, %d skill(s) disabled, %d routine(s) paused, %d script approval(s) revoked): %s",
			row.Name, row.Version, row.Digest, disabledServers, disabledSkills, pausedRoutines, revokedScripts, reason,
		),
	}

	i.publishBusEvent(ctx, "plugin.revoked", gen.PluginRevokedEvent{
		Name:    row.Name,
		Version: row.Version,
		Digest:  row.Digest,
		Reason:  reason,
	})
	if i.onNotice != nil {
		i.onNotice(ctx, notice)
	}
	if i.logger != nil {
		i.logger.InfoContext(
			ctx,
			LogEvent,
			slog.String("account_id", acct),
			slog.String("bot_id", state.Artifacts.BotID),
			slog.String("run_id", strings.TrimSpace(runID)),
			slog.String("outcome", "revoked"),
			slog.String("op", "sync_revocations"),
			slog.String("plugin_name", row.Name),
			slog.String("plugin_version", row.Version),
			slog.String("digest", row.Digest),
		)
	}
	return &notice, true, nil
}

func diffStringSlices(oldVals, newVals []string) (added, removed []string) {
	oldSet := stringSet(oldVals)
	newSet := stringSet(newVals)
	for s := range newSet {
		if _, ok := oldSet[s]; !ok {
			added = append(added, s)
		}
	}
	for s := range oldSet {
		if _, ok := newSet[s]; !ok {
			removed = append(removed, s)
		}
	}
	slices.Sort(added)
	slices.Sort(removed)
	return added, removed
}

func intersectUnchangedScripts(prevConsented, newDeclared []bundle.SkillScriptSpec) []bundle.SkillScriptSpec {
	if len(prevConsented) == 0 || len(newDeclared) == 0 {
		return nil
	}
	type scriptKey struct {
		skill  string
		script string
	}
	prevMap := make(map[scriptKey]bundle.SkillScriptSpec, len(prevConsented))
	for _, sc := range prevConsented {
		prevMap[scriptKey{skill: sc.Skill, script: sc.Script}] = sc
	}
	var out []bundle.SkillScriptSpec
	for _, nc := range newDeclared {
		if pc, ok := prevMap[scriptKey{skill: nc.Skill, script: nc.Script}]; ok {
			if pc.Runtime == nc.Runtime && strings.EqualFold(pc.SHA256, nc.SHA256) {
				out = append(out, nc)
			}
		}
	}
	slices.SortFunc(out, compareSkillScripts)
	return out
}

package install

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/mcp/registry"
	"github.com/hugo-ai/hugo/internal/plugins/bundle"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/policy/cel"
	"github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/skills/loader"
	skillstore "github.com/hugo-ai/hugo/internal/skills/store"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/internal/store/routines"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const storedStateSchemaVersion = 1

// PluginStatus captures the lifecycle state of an installed plugin record.
type PluginStatus string

const (
	// StatusActive indicates the plugin is installed and not revoked.
	StatusActive PluginStatus = "active"
	// StatusRevoked indicates the plugin's digest was revoked and its servers,
	// skills, routines, and script approvals were disabled on sync.
	StatusRevoked PluginStatus = "revoked"
)

// MCPRegistrar is the subset of *registry.Manager used to manage plugin-owned
// MCP server registrations.
type MCPRegistrar interface {
	Create(ctx context.Context, cfg registry.ServerConfig) (registry.ServerConfig, error)
	Update(ctx context.Context, cfg registry.ServerConfig, baseVersion *int64) (registry.ServerConfig, error)
	SetEnabled(ctx context.Context, serverID string, enabled bool, baseVersion *int64) (registry.ServerConfig, error)
	Delete(ctx context.Context, serverID string) error
	Get(ctx context.Context, serverID string) (registry.ServerConfig, error)
	List(ctx context.Context) ([]registry.ServerConfig, error)
}

// SkillManager is the subset of *skillstore.Store used to persist, update,
// disable, and remove plugin-owned skills.
type SkillManager interface {
	Create(ctx context.Context, req skillstore.CreateRequest) (*skillstore.SavedSkill, error)
	Update(ctx context.Context, req skillstore.UpdateRequest) (*skillstore.SavedSkill, error)
	Delete(ctx context.Context, req skillstore.DeleteRequest) error
	Get(ctx context.Context, skillID string) (mcpskills.Skill, error)
	LoadRevision(ctx context.Context, skillID string, revision int) (*skillstore.SavedSkill, error)
}

// EventSink appends generated AsyncAPI events inside the active transaction
// (satisfied by *eventlog.Log and test doubles).
type EventSink interface {
	Append(ctx context.Context, req eventlog.AppendRequest) (gen.EventEnvelope, error)
}

// AuditRecorder writes fail-closed hash-chained audit rows before side effects
// (satisfied by *audit.Recorder and test doubles).
type AuditRecorder interface {
	Record(ctx context.Context, entry audit.Entry) (approvals.AuditEvent, error)
}

// RevocationChecker checks whether a canonical plugin digest has been revoked.
type RevocationChecker interface {
	CheckRevoked(ctx context.Context, digest string) (*RevocationInfo, error)
}

// Config configures an Installer.
type Config struct {
	// Plugins stores installed plugin records per account (required).
	Plugins ports.PluginInstallRepo[mcpskills.PluginInstalled]
	// MCPServers registers plugin MCP servers disabled until tested (satisfied by *registry.Manager).
	MCPServers MCPRegistrar
	// Skills persists plugin skill bundles via SKL-STORE (satisfied by *skillstore.Store).
	Skills SkillManager
	// ScriptApprovals persists digest-pinned skill script approvals (D-041 / CR-003).
	ScriptApprovals ports.SkillScriptApprovalRepo
	// Routines persists plugin routines added paused (Enabled=false).
	Routines ports.RoutineRepo[routines.Routine]
	// RoutineTriggers optionally persists trigger definitions for plugin routines.
	RoutineTriggers ports.Repo[routines.RoutineTrigger]
	// Policies optionally persists plugin CEL policy rules (`policies/*.cel.yaml`).
	Policies ports.PolicyRuleRepo[approvals.PolicyRule]
	// Revocations checks whether a plugin digest is revoked during install/update/sync.
	Revocations RevocationChecker
	// PluginDir is the root directory where plugin bundles are unpacked under
	// `<PluginDir>/<name>@<version>/` (e.g., `~/.hugo/plugins`). Optional when
	// installing in cloud/metadata-only contexts.
	PluginDir string
	// DefaultBotID is used as the target bot ID for routines when InstallRequest.BotID is empty.
	DefaultBotID string
	// DefaultRemotePlacement sets placement for remote MCP servers when unset (defaults to RunsOnHost).
	DefaultRemotePlacement registry.Placement
	// ValidateOpts provides default bundle.Validate options (e.g. custom DNS resolver).
	ValidateOpts []bundle.ValidateOption
	// Tx optionally wraps repository writes in one atomic database transaction.
	Tx ports.Tx
	// Events optionally appends plugin.installed, plugin.revoked, and config.changed events.
	Events EventSink
	// Bus optionally publishes plugin lifecycle notices (`plugin.installed`, `plugin.revoked`).
	Bus ports.Bus
	// OnNotice is invoked whenever a revoked plugin is disabled on sync so the person is informed.
	OnNotice func(ctx context.Context, notice RevocationNotice)
	// Audit writes a fail-closed audit row before every install, update, uninstall, or revocation disable.
	Audit AuditRecorder
	// TaintChecker checks sticky run taint so tainted runs are blocked from installing or updating plugins.
	TaintChecker engine.TaintChecker
	// Clock overrides wall time (defaults to ports.RealClock{}).
	Clock ports.Clock
	// Telemetry wires logger and tracer from initialized telemetry.Providers.
	Telemetry *telemetry.Providers
	// Logger overrides the structured logger for plg.plg_install events.
	Logger *slog.Logger
	// Tracer overrides the OpenTelemetry tracer.
	Tracer trace.Tracer
	// KnownSecrets registers additional secret values for audit scrubbing.
	KnownSecrets []string
}

// InstallCardMCPServer summarizes one MCP server shown on the install consent card.
type InstallCardMCPServer struct {
	Name             string `json:"name"`
	Transport        string `json:"transport"`
	URL              string `json:"url,omitempty"`
	Command          string `json:"command,omitempty"`
	RunsOn           string `json:"runs_on"`
	EnabledByDefault bool   `json:"enabled_by_default"`
}

// InstallCardSkill summarizes one bundled skill shown on the install consent card.
type InstallCardSkill struct {
	Dir         string `json:"dir"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Digest      string `json:"digest"`
	ScriptCount int    `json:"script_count,omitempty"`
}

// InstallCardRoutine summarizes one bundled routine shown on the install consent card.
type InstallCardRoutine struct {
	Path            string   `json:"path"`
	Name            string   `json:"name"`
	TriggerKinds    []string `json:"trigger_kinds"`
	PausedByDefault bool     `json:"paused_by_default"`
}

// InstallCard is the structured consent card presented to the person before
// any plugin component is unpacked or enabled (DESIGN §13, EXTENSIONS.md, CR-003).
type InstallCard struct {
	PluginName   string                   `json:"plugin_name"`
	Version      string                   `json:"version"`
	Description  string                   `json:"description"`
	Digest       string                   `json:"digest"`
	Publisher    string                   `json:"publisher,omitempty"`
	Verified     bool                     `json:"verified"`
	SignatureOK  bool                     `json:"signature_ok"`
	MCPServers   []InstallCardMCPServer   `json:"mcp_servers,omitempty"`
	StdioServers []bundle.StdioServerSpec `json:"stdio_servers,omitempty"`
	Skills       []InstallCardSkill       `json:"skills,omitempty"`
	SkillScripts []bundle.SkillScriptSpec `json:"skill_scripts,omitempty"`
	Routines     []InstallCardRoutine     `json:"routines,omitempty"`
	Sites        []string                 `json:"sites,omitempty"`
	ActionKinds  []string                 `json:"action_kinds,omitempty"`
	Secrets      []bundle.SecretSpec      `json:"secrets,omitempty"`
	BotTemplates []string                 `json:"bot_templates,omitempty"`
	Policies     []string                 `json:"policies,omitempty"`
	PageRules    []bundle.PageRule        `json:"page_rules,omitempty"`
	Skipped      []bundle.SkippedPart     `json:"skipped,omitempty"`
	Summary      string                   `json:"summary"`
}

// Consent represents explicit human approval granted on an InstallCard or UpdateCard.
// Core plugin permissions (Sites, ActionKinds, MCPServers, StdioServers, Secrets)
// MUST be covered for install to proceed. SkillScripts are opt-in (CR-003 / D-041):
// omitting a script installs the skill while keeping the script unapproved until
// explicit digest-pinned consent records a row in skill_script_approvals.
type Consent struct {
	Accepted     bool                     `json:"accepted"`
	Digest       string                   `json:"digest"`
	ConsentedBy  string                   `json:"consented_by"`
	ConsentedAt  time.Time                `json:"consented_at,omitempty"`
	ActorSource  taint.Source             `json:"actor_source,omitempty"`
	Sites        []string                 `json:"sites,omitempty"`
	ActionKinds  []string                 `json:"action_kinds,omitempty"`
	MCPServers   []string                 `json:"mcp_servers,omitempty"`
	StdioServers []string                 `json:"stdio_servers,omitempty"`
	Secrets      []string                 `json:"secrets,omitempty"`
	SkillScripts []bundle.SkillScriptSpec `json:"skill_scripts,omitempty"`
}

// ConsentFromCard builds a Consent covering all core permissions displayed on
// card. When approveSkillScripts is false, declared skillScripts are omitted so
// they remain unapproved until explicitly consented (CR-003 / D-041).
func ConsentFromCard(card *InstallCard, actor string, approveSkillScripts bool) *Consent {
	if card == nil {
		return nil
	}
	c := &Consent{
		Accepted:    true,
		Digest:      card.Digest,
		ConsentedBy: strings.TrimSpace(actor),
		Sites:       slices.Clone(card.Sites),
		ActionKinds: slices.Clone(card.ActionKinds),
	}
	for _, srv := range card.MCPServers {
		if srv.Transport != string(registry.TransportStdio) {
			c.MCPServers = append(c.MCPServers, srv.Name)
		}
	}
	for _, st := range card.StdioServers {
		c.StdioServers = append(c.StdioServers, st.Name)
	}
	for _, sec := range card.Secrets {
		c.Secrets = append(c.Secrets, sec.Name)
	}
	if approveSkillScripts && len(card.SkillScripts) > 0 {
		c.SkillScripts = slices.Clone(card.SkillScripts)
	}
	return c
}

// MCPServerSnapshot records non-secret declarative metadata for a remote MCP
// server so updates can compute an exact permission diff without storing secrets.
type MCPServerSnapshot struct {
	Name        string   `json:"name"`
	Type        string   `json:"type"`
	URL         string   `json:"url"`
	HeaderNames []string `json:"header_names,omitempty"`
}

// PermissionSnapshot captures the complete, secret-free permission footprint of
// one installed plugin version for permission-diff computation on update.
type PermissionSnapshot struct {
	Sites        []string                 `json:"sites,omitempty"`
	ActionKinds  []string                 `json:"action_kinds,omitempty"`
	MCPServers   []MCPServerSnapshot      `json:"mcp_servers,omitempty"`
	StdioServers []bundle.StdioServerSpec `json:"stdio_servers,omitempty"`
	Secrets      []bundle.SecretSpec      `json:"secrets,omitempty"`
	SkillScripts []bundle.SkillScriptSpec `json:"skill_scripts,omitempty"`
}

// InstalledArtifacts records exact tenant-scoped IDs of resources materialized
// by a plugin install so updates, uninstalls, and revocations act deterministically.
type InstalledArtifacts struct {
	Scope             string              `json:"scope"`
	BotID             string              `json:"bot_id,omitempty"`
	UnpackSubdir      string              `json:"unpack_subdir,omitempty"`
	MCPServerIDs      []string            `json:"mcp_server_ids,omitempty"`
	MCPServerByName   map[string]string   `json:"mcp_server_by_name,omitempty"`
	SkillIDs          []string            `json:"skill_ids,omitempty"`
	SkillByDir        map[string]string   `json:"skill_by_dir,omitempty"`
	RoutineIDs        []string            `json:"routine_ids,omitempty"`
	RoutineByPath     map[string]string   `json:"routine_by_path,omitempty"`
	RoutineTriggerIDs map[string][]string `json:"routine_trigger_ids,omitempty"`
	PolicyRuleIDs     []string            `json:"policy_rule_ids,omitempty"`
}

// ConsentRecord is the persisted non-secret summary of human consent stored
// inside `plugins_installed.consent`.
type ConsentRecord struct {
	Digest               string                   `json:"digest"`
	ConsentedBy          string                   `json:"consented_by"`
	ConsentedAt          time.Time                `json:"consented_at"`
	Sites                []string                 `json:"sites,omitempty"`
	ActionKinds          []string                 `json:"action_kinds,omitempty"`
	MCPServers           []string                 `json:"mcp_servers,omitempty"`
	StdioServers         []string                 `json:"stdio_servers,omitempty"`
	Secrets              []string                 `json:"secrets,omitempty"`
	ConsentedSkillScript []bundle.SkillScriptSpec `json:"consented_skill_scripts,omitempty"`
}

// StoredPluginState is serialized into `plugins_installed.consent` JSONB/TEXT.
type StoredPluginState struct {
	SchemaVersion int                `json:"schema_version"`
	Status        PluginStatus       `json:"status"`
	Consent       ConsentRecord      `json:"consent"`
	Permissions   PermissionSnapshot `json:"permissions"`
	Artifacts     InstalledArtifacts `json:"artifacts"`
	RevokedAt     *time.Time         `json:"revoked_at,omitempty"`
	RevokeReason  string             `json:"revoke_reason,omitempty"`
}

// InstallRequest configures one transactional plugin install (or preview).
type InstallRequest struct {
	Bundle          *bundle.Bundle
	Signature       []byte
	PublicKey       ed25519.PublicKey
	PublisherKeys   []mcpskills.PublisherKey
	Publisher       string
	Verified        bool
	Consent         *Consent
	BotID           string
	Scope           string
	RemotePlacement registry.Placement
	RunID           string
	ConversationID  string
	Tainted         bool
	IdempotencyKey  string
	ValidateOpts    []bundle.ValidateOption
}

// InstallResult returns the committed installed plugin record and materialized
// components produced by Install or Update.
type InstallResult struct {
	Plugin          mcpskills.PluginInstalled
	State           StoredPluginState
	Card            *InstallCard
	Report          *bundle.ValidationReport
	UnpackDir       string
	MCPServers      []registry.ServerConfig
	Skills          []mcpskills.Skill
	Routines        []routines.Routine
	ApprovedScripts []ports.SkillScriptApproval
	Diff            *PermissionDiff
	Idempotent      bool
}

type idemKey struct {
	accountID string
	op        string
	key       string
}

type idemEntry struct {
	payloadHash string
	result      *InstallResult
	uninstalled bool
}

// Installer orchestrates Ed25519 verification, revocation checks, consent card
// generation, transactional plugin installation, permission-diff updates,
// uninstall, and revocation sync.
type Installer struct {
	plugins         ports.PluginInstallRepo[mcpskills.PluginInstalled]
	mcpServers      MCPRegistrar
	skills          SkillManager
	scriptApprovals ports.SkillScriptApprovalRepo
	routines        ports.RoutineRepo[routines.Routine]
	routineTriggers ports.Repo[routines.RoutineTrigger]
	policies        ports.PolicyRuleRepo[approvals.PolicyRule]
	revocations     RevocationChecker
	pluginDir       string
	defaultBotID    string
	remotePlacement registry.Placement
	validateOpts    []bundle.ValidateOption
	tx              ports.Tx
	events          EventSink
	bus             ports.Bus
	onNotice        func(ctx context.Context, notice RevocationNotice)
	audit           AuditRecorder
	taint           engine.TaintChecker
	clock           ports.Clock
	logger          *slog.Logger
	tracer          trace.Tracer
	knownSecrets    []string

	mu          sync.Mutex
	pluginLocks map[string]*sync.Mutex
	idem        map[idemKey]idemEntry
}

// New constructs a validated Installer from cfg.
func New(cfg Config) (*Installer, error) {
	if cfg.Plugins == nil {
		return nil, fmt.Errorf("%w: plugins repository is required", ports.ErrInvalidInput)
	}
	clock := cfg.Clock
	if clock == nil {
		clock = ports.RealClock{}
	}
	remotePlacement := cfg.DefaultRemotePlacement
	if remotePlacement == "" {
		remotePlacement = registry.RunsOnHost
	}
	if !remotePlacement.Valid() {
		return nil, fmt.Errorf("%w: invalid default remote placement %q", ports.ErrInvalidInput, remotePlacement)
	}
	pluginDir := strings.TrimSpace(cfg.PluginDir)
	if pluginDir != "" {
		pluginDir = filepath.Clean(pluginDir)
	}

	logger := cfg.Logger
	tracer := cfg.Tracer
	if cfg.Telemetry != nil {
		if logger == nil && cfg.Telemetry.Logger != nil {
			logger = cfg.Telemetry.Logger
		}
		if tracer == nil && cfg.Telemetry.TracerProvider != nil {
			tracer = cfg.Telemetry.TracerProvider.Tracer(telemetry.InstrumentationName)
		}
	}
	if tracer == nil {
		tracer = tracenoop.NewTracerProvider().Tracer(telemetry.InstrumentationName)
	}

	return &Installer{
		plugins:         cfg.Plugins,
		mcpServers:      cfg.MCPServers,
		skills:          cfg.Skills,
		scriptApprovals: cfg.ScriptApprovals,
		routines:        cfg.Routines,
		routineTriggers: cfg.RoutineTriggers,
		policies:        cfg.Policies,
		revocations:     cfg.Revocations,
		pluginDir:       pluginDir,
		defaultBotID:    strings.TrimSpace(cfg.DefaultBotID),
		remotePlacement: remotePlacement,
		validateOpts:    slices.Clone(cfg.ValidateOpts),
		tx:              cfg.Tx,
		events:          cfg.Events,
		bus:             cfg.Bus,
		onNotice:        cfg.OnNotice,
		audit:           cfg.Audit,
		taint:           cfg.TaintChecker,
		clock:           clock,
		logger:          logger,
		tracer:          tracer,
		knownSecrets:    slices.Clone(cfg.KnownSecrets),
		pluginLocks:     make(map[string]*sync.Mutex),
		idem:            make(map[idemKey]idemEntry),
	}, nil
}

// BuildInstallCard constructs the consent card describing everything a validated
// plugin bundle asks to add, including MCP servers (disabled by default), skills,
// CR-003 skillScripts[] (skill, path, runtime, SHA-256), paused routines, sites,
// actionKinds, secrets, policies, page rules, and skipped parts.
func BuildInstallCard(
	b *bundle.Bundle,
	report *bundle.ValidationReport,
	publisher string,
	verified bool,
	signatureOK bool,
) *InstallCard {
	if b == nil || report == nil {
		return nil
	}
	card := &InstallCard{
		PluginName:  b.Manifest.Name,
		Version:     b.Manifest.Version,
		Description: b.Manifest.Description,
		Digest:      b.CanonicalDigest(),
		Publisher:   strings.TrimSpace(publisher),
		Verified:    verified,
		SignatureOK: signatureOK,
		PageRules:   slices.Clone(report.PageRules),
		Skipped:     slices.Clone(report.Skipped),
	}

	for _, srv := range report.MCPServers {
		card.MCPServers = append(card.MCPServers, InstallCardMCPServer{
			Name:             srv.Name,
			Transport:        srv.Type,
			URL:              srv.URL,
			RunsOn:           string(registry.RunsOnHost),
			EnabledByDefault: false,
		})
	}
	for _, st := range report.StdioServers {
		card.StdioServers = append(card.StdioServers, bundle.StdioServerSpec{
			Name:    st.Name,
			Command: st.Command,
			Args:    slices.Clone(st.Args),
			RunsOn:  st.RunsOn,
		})
		card.MCPServers = append(card.MCPServers, InstallCardMCPServer{
			Name:             st.Name,
			Transport:        string(registry.TransportStdio),
			Command:          st.Command,
			RunsOn:           st.RunsOn,
			EnabledByDefault: false,
		})
	}

	for _, entry := range extractBundleSkills(b, report) {
		sk := entry.Skill
		if sk == nil {
			continue
		}
		card.Skills = append(card.Skills, InstallCardSkill{
			Dir:         entry.Dir,
			Name:        sk.Name,
			Description: sk.Description,
			Digest:      sk.Digest,
			ScriptCount: len(sk.Scripts),
		})
	}
	card.SkillScripts = cloneSkillScripts(report.SkillScripts)

	for _, rt := range report.Routines {
		kinds := make([]string, 0, len(rt.Triggers))
		for _, tr := range rt.Triggers {
			kinds = append(kinds, tr.Kind)
		}
		card.Routines = append(card.Routines, InstallCardRoutine{
			Path:            rt.Path,
			Name:            rt.Name,
			TriggerKinds:    kinds,
			PausedByDefault: true,
		})
	}

	if b.Hugo != nil {
		card.Sites = sortedUniqueStrings(b.Hugo.Permissions.Sites)
		card.ActionKinds = sortedUniqueStrings(b.Hugo.Permissions.ActionKinds)
		card.Secrets = cloneSecrets(b.Hugo.Permissions.Secrets)
	}
	for _, bt := range report.BotTemplates {
		card.BotTemplates = append(card.BotTemplates, bt.Name)
	}
	for _, pf := range report.Policies {
		card.Policies = append(card.Policies, pf.Path)
	}

	card.Summary = fmt.Sprintf(
		"Install %s@%s (%d MCP server(s) disabled by default, %d skill(s), %d skill script(s), %d paused routine(s), %d secret(s))",
		card.PluginName,
		card.Version,
		len(card.MCPServers),
		len(card.Skills),
		len(card.SkillScripts),
		len(card.Routines),
		len(card.Secrets),
	)
	return card
}

// PreviewInstall validates the bundle, verifies its Ed25519 signature, checks
// revocation, and returns the InstallCard to show the person without writing
// any files or database state.
func (i *Installer) PreviewInstall(ctx context.Context, req InstallRequest) (*InstallCard, error) {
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
	if err := i.checkNotRevoked(ctx, req.Bundle.CanonicalDigest()); err != nil {
		return nil, err
	}
	return BuildInstallCard(req.Bundle, report, req.Publisher, req.Verified, true), nil
}

// Install performs a transactional plugin install:
//  1. Validate bundle and verify Ed25519 signature over canonical digest (refuses with bad_signature, writing nothing).
//  2. Check digest revocation (refuses with revoked_digest, writing nothing).
//  3. Reject tainted runs or untrusted actors (DOMAIN-FLOWS F2).
//  4. Verify explicit human consent covers digest and core permissions (refuses with consent_required, writing nothing).
//  5. Write fail-closed audit row BEFORE any disk or database mutation.
//  6. Unpack bundle safely into `<PluginDir>/<name>@<version>/` (when PluginDir is configured).
//  7. Add MCP servers disabled until tested, add skills (keeping unconsented skillScripts unapproved and recording skill_script_approvals only for consented exact SHA-256 scripts), add routines paused, persist optional policies and `plugins_installed`, and emit `plugin.installed` + `config.changed`.
//
// Any failure rolls back created artifacts and unpacked files so no partial state remains.
func (i *Installer) Install(ctx context.Context, req InstallRequest) (*InstallResult, error) {
	ctx, span := i.tracer.Start(ctx, "plugins.install.install")
	defer span.End()

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}

	if err := i.checkTrustedCaller(ctx, req.RunID, req.Tainted, req.Consent); err != nil {
		i.logEvent(ctx, acct, req.BotID, req.RunID, ErrorCode(err), "install", req.Bundle)
		return nil, err
	}

	report, err := i.validateAndVerify(ctx, req.Bundle, req.Signature, req.PublicKey, req.PublisherKeys, req.ValidateOpts)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, outcomeForError(err))
		i.logEvent(ctx, acct, req.BotID, req.RunID, outcomeForError(err), "install", req.Bundle)
		return nil, err
	}

	digest := req.Bundle.CanonicalDigest()
	if err := i.checkNotRevoked(ctx, digest); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, CodeRevokedDigest)
		i.logEvent(ctx, acct, req.BotID, req.RunID, CodeRevokedDigest, "install", req.Bundle)
		return nil, err
	}

	card := BuildInstallCard(req.Bundle, report, req.Publisher, req.Verified, true)
	permSnap := buildPermissionSnapshot(req.Bundle, report)
	consentedScripts, err := validateConsent(req.Consent, digest, permSnap)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, outcomeForError(err))
		i.logEvent(ctx, acct, req.BotID, req.RunID, outcomeForError(err), "install", req.Bundle)
		return nil, err
	}

	scope, botID, err := i.resolveScopeAndBot(req.Scope, req.BotID, len(report.Routines) > 0)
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

	idemHash := hashInstallPayload("install", req.Bundle.Manifest.Name, req.Bundle.Manifest.Version, digest, scope, botID, req.Consent)
	if cached, hit, conflict := i.checkIdempotency(acct, "install", req.IdempotencyKey, idemHash); conflict {
		return nil, fmt.Errorf("%w: idempotency key reused with different payload", ports.ErrConflict)
	} else if hit {
		cp := cloneInstallResult(cached.result)
		cp.Idempotent = true
		return cp, nil
	}

	lock := i.lockForPlugin(acct, req.Bundle.Manifest.Name)
	lock.Lock()
	defer lock.Unlock()

	if cached, hit, conflict := i.checkIdempotency(acct, "install", req.IdempotencyKey, idemHash); conflict {
		return nil, fmt.Errorf("%w: idempotency key reused with different payload", ports.ErrConflict)
	} else if hit {
		cp := cloneInstallResult(cached.result)
		cp.Idempotent = true
		return cp, nil
	}

	if _, getErr := i.plugins.Get(ctx, req.Bundle.Manifest.Name); getErr == nil {
		i.logEvent(ctx, acct, botID, req.RunID, CodeAlreadyInstalled, "install", req.Bundle)
		return nil, fmt.Errorf("%w: %s", ErrAlreadyInstalled, req.Bundle.Manifest.Name)
	} else if !errors.Is(getErr, ports.ErrNotFound) {
		return nil, getErr
	}

	// Audit row FIRST (fail-closed) before any filesystem or database mutation.
	actor := strings.TrimSpace(req.Consent.ConsentedBy)
	if err := i.recordAudit(ctx, audit.Entry{
		AccountID: acct,
		Actor:     actor,
		BotID:     botID,
		RunID:     strings.TrimSpace(req.RunID),
		Tool:      "plugin_install",
		Kind:      ports.ActionKindChange,
		Target:    auditTarget(req.Bundle.Manifest.Name, req.Bundle.Manifest.Version, digest),
		Outcome:   "allow",
		Secrets:   i.knownSecrets,
	}); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, audit.ErrCodeAuditUnavailable)
		i.logEvent(ctx, acct, botID, req.RunID, audit.ErrCodeAuditUnavailable, "install", req.Bundle)
		return nil, err
	}

	now := i.clock.Now().UTC()
	consentedAt := req.Consent.ConsentedAt.UTC()
	if consentedAt.IsZero() {
		consentedAt = now
	}

	var rollbackFns []func()
	runRollback := func() {
		for idx := len(rollbackFns) - 1; idx >= 0; idx-- {
			rollbackFns[idx]()
		}
	}

	// 1. Unpack bundle safely into `<PluginDir>/<name>@<version>/` (if configured).
	var unpackDir, unpackSubdir string
	if i.pluginDir != "" {
		unpackSubdir = req.Bundle.Ref()
		unpackDir, err = unpackBundle(i.pluginDir, unpackSubdir, req.Bundle)
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, CodeUnpackFailed)
			i.logEvent(ctx, acct, botID, req.RunID, CodeUnpackFailed, "install", req.Bundle)
			return nil, err
		}
		dirToRemove := unpackDir
		rollbackFns = append(rollbackFns, func() {
			_ = os.RemoveAll(dirToRemove)
		})
	}

	artifacts := InstalledArtifacts{
		Scope:             scope,
		BotID:             botID,
		UnpackSubdir:      unpackSubdir,
		MCPServerByName:   make(map[string]string),
		SkillByDir:        make(map[string]string),
		RoutineByPath:     make(map[string]string),
		RoutineTriggerIDs: make(map[string][]string),
	}

	var (
		createdServers   []registry.ServerConfig
		createdSkills    []mcpskills.Skill
		createdRoutines  []routines.Routine
		approvedScripts  []ports.SkillScriptApproval
		installedRow     mcpskills.PluginInstalled
		storedState      StoredPluginState
		createdServerIDs []string
		createdSkillIDs  []string
		createdApprIDs   []string
		createdRoutIDs   []string
		createdTrigIDs   []string
		createdPolicyIDs []string
	)

	txErr := i.runInTx(ctx, func(txCtx context.Context) error {
		// 2. Register remote and sandboxed stdio MCP servers — ALWAYS disabled until tested.
		if i.mcpServers != nil {
			serverConfigs := buildMCPServerConfigs(acct, req.Bundle, report, scope, remotePlacement)
			for _, sc := range serverConfigs {
				created, cerr := i.mcpServers.Create(txCtx, sc)
				if cerr != nil {
					return fmt.Errorf("plugin install: register mcp server %q: %w", sc.Name, cerr)
				}
				createdServers = append(createdServers, created)
				createdServerIDs = append(createdServerIDs, created.ID)
				artifacts.MCPServerIDs = append(artifacts.MCPServerIDs, created.ID)
				artifacts.MCPServerByName[created.Name] = created.ID
			}
		}

		// 3. Persist skills via SKL-STORE.
		if i.skills != nil && len(report.Skills) > 0 {
			bundleSkills := extractBundleSkills(req.Bundle, report)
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
				saved, serr := i.skills.Create(txCtx, skillstore.CreateRequest{
					BotID:          botPtr,
					Source:         loader.SourcePlugin,
					Scope:          skillScope,
					Enabled:        &enabled,
					Files:          inputs,
					Author:         actor,
					RunID:          req.RunID,
					ConversationID: req.ConversationID,
				})
				if serr != nil {
					return fmt.Errorf("plugin install: create skill %q: %w", dir, serr)
				}
				createdSkills = append(createdSkills, saved.Skill)
				createdSkillIDs = append(createdSkillIDs, saved.Skill.ID)
				artifacts.SkillIDs = append(artifacts.SkillIDs, saved.Skill.ID)
				artifacts.SkillByDir[dir] = saved.Skill.ID
			}
		}

		// 4. Record digest-pinned skill_script_approvals ONLY for scripts explicitly consented (CR-003 / D-041).
		if len(consentedScripts) > 0 {
			for _, sc := range consentedScripts {
				skillID, ok := artifacts.SkillByDir[sc.Skill]
				if !ok || skillID == "" {
					return fmt.Errorf("%w: consented script references unknown skill %q", ports.ErrInvalidInput, sc.Skill)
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
					return fmt.Errorf("plugin install: record skill script approval %q/%q: %w", sc.Skill, sc.Script, rerr)
				}
				approvedScripts = append(approvedScripts, ap)
				createdApprIDs = append(createdApprIDs, ap.ID)
			}
		}

		// 5. Add bundled routines PAUSED (`Enabled: false`) + triggers.
		if i.routines != nil && len(report.Routines) > 0 {
			for _, rt := range report.Routines {
				routineRow := routines.Routine{
					ID:          routines.NewULID(),
					AccountID:   acct,
					BotID:       botID,
					Name:        rt.Name,
					Instruction: rt.Instruction,
					Enabled:     false, // ALWAYS paused on install.
					Retry:       "none",
					Version:     1,
				}
				if rerr := i.routines.Put(txCtx, routineRow); rerr != nil {
					return fmt.Errorf("plugin install: create routine %q: %w", rt.Name, rerr)
				}
				createdRoutines = append(createdRoutines, routineRow)
				createdRoutIDs = append(createdRoutIDs, routineRow.ID)
				artifacts.RoutineIDs = append(artifacts.RoutineIDs, routineRow.ID)
				artifacts.RoutineByPath[rt.Path] = routineRow.ID

				if i.routineTriggers != nil {
					for _, tr := range rt.Triggers {
						specJSON, jerr := marshalTriggerSpec(tr)
						if jerr != nil {
							return fmt.Errorf("plugin install: encode routine trigger for %q: %w", rt.Name, jerr)
						}
						trigRow := routines.RoutineTrigger{
							ID:        routines.NewULID(),
							AccountID: acct,
							RoutineID: routineRow.ID,
							Kind:      strings.TrimSpace(tr.Kind),
							Spec:      specJSON,
						}
						if terr := i.routineTriggers.Put(txCtx, trigRow); terr != nil {
							return fmt.Errorf("plugin install: create trigger for %q: %w", rt.Name, terr)
						}
						createdTrigIDs = append(createdTrigIDs, trigRow.ID)
						artifacts.RoutineTriggerIDs[routineRow.ID] = append(artifacts.RoutineTriggerIDs[routineRow.ID], trigRow.ID)
					}
				}
			}
		}

		// 6. Persist bundled CEL policy rules if PolicyRuleRepo is configured.
		if i.policies != nil && len(report.Policies) > 0 {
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
						return fmt.Errorf("plugin install: store policy rule %q: %w", ruleSpec.ID, perr)
					}
					createdPolicyIDs = append(createdPolicyIDs, row.ID)
					artifacts.PolicyRuleIDs = append(artifacts.PolicyRuleIDs, row.ID)
				}
			}
		}

		// 7. Persist `plugins_installed` record with serialized consent, permissions, and artifact IDs.
		storedState = StoredPluginState{
			SchemaVersion: storedStateSchemaVersion,
			Status:        StatusActive,
			Consent: ConsentRecord{
				Digest:               digest,
				ConsentedBy:          actor,
				ConsentedAt:          consentedAt,
				Sites:                sortedUniqueStrings(req.Consent.Sites),
				ActionKinds:          sortedUniqueStrings(req.Consent.ActionKinds),
				MCPServers:           sortedUniqueStrings(req.Consent.MCPServers),
				StdioServers:         sortedUniqueStrings(req.Consent.StdioServers),
				Secrets:              sortedUniqueStrings(req.Consent.Secrets),
				ConsentedSkillScript: cloneSkillScripts(consentedScripts),
			},
			Permissions: permSnap,
			Artifacts:   artifacts,
		}
		consentRaw, merr := json.Marshal(storedState)
		if merr != nil {
			return fmt.Errorf("plugin install: marshal consent state: %w", merr)
		}

		var pubPtr *string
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
			return fmt.Errorf("plugin install: persist plugin record: %w", perr)
		}

		// 8. Emit AsyncAPI sync events (`plugin.installed` and `config.changed`).
		if err := i.emitInstalledEvents(txCtx, installedRow, actor, "create", botID, req.ConversationID, req.RunID); err != nil {
			return err
		}
		return nil
	})
	if txErr != nil {
		// Compensate non-transactional side effects (filesystem, in-memory MCP registry,
		// external skill/script/routine repos when Tx is absent or partial).
		if i.policies != nil {
			for _, pid := range createdPolicyIDs {
				_ = i.policies.Delete(ctx, pid)
			}
		}
		if i.routineTriggers != nil {
			for _, tid := range createdTrigIDs {
				_ = i.routineTriggers.Delete(ctx, tid)
			}
		}
		if i.routines != nil {
			for _, rid := range createdRoutIDs {
				_ = i.routines.Delete(ctx, rid)
			}
		}
		if i.scriptApprovals != nil {
			for _, aid := range createdApprIDs {
				_ = i.scriptApprovals.Revoke(ctx, aid, now)
			}
		}
		if i.skills != nil {
			for _, sid := range createdSkillIDs {
				_ = i.skills.Delete(ctx, skillstore.DeleteRequest{SkillID: sid, Author: actor})
			}
		}
		if i.mcpServers != nil {
			for _, srvID := range createdServerIDs {
				_ = i.mcpServers.Delete(ctx, srvID)
			}
		}
		_ = i.plugins.Delete(ctx, req.Bundle.Manifest.Name)
		runRollback()

		span.RecordError(txErr)
		span.SetStatus(codes.Error, outcomeForError(txErr))
		i.logEvent(ctx, acct, botID, req.RunID, outcomeForError(txErr), "install", req.Bundle)
		return nil, txErr
	}

	i.publishBusEvent(ctx, "plugin.installed", gen.PluginInstalledEvent{
		Name:        installedRow.Name,
		Version:     installedRow.Version,
		Digest:      installedRow.Digest,
		Publisher:   derefStr(installedRow.Publisher),
		SignatureOk: boolPtr(true),
	})

	result := &InstallResult{
		Plugin:          installedRow,
		State:           storedState,
		Card:            card,
		Report:          report,
		UnpackDir:       unpackDir,
		MCPServers:      createdServers,
		Skills:          createdSkills,
		Routines:        createdRoutines,
		ApprovedScripts: approvedScripts,
	}
	i.recordIdempotency(acct, "install", req.IdempotencyKey, idemEntry{
		payloadHash: idemHash,
		result:      cloneInstallResult(result),
	})
	span.SetAttributes(
		attribute.String("plugin.version", installedRow.Version),
		attribute.Int("plugin.mcp_servers", len(createdServers)),
		attribute.Int("plugin.skills", len(createdSkills)),
		attribute.Int("plugin.routines", len(createdRoutines)),
		attribute.Int("plugin.approved_scripts", len(approvedScripts)),
	)
	i.logEvent(ctx, acct, botID, req.RunID, "ok", "install", req.Bundle)
	return result, nil
}

// Get fetches an installed plugin record and its decoded StoredPluginState for
// the caller's tenant.
func (i *Installer) Get(ctx context.Context, name string) (mcpskills.PluginInstalled, StoredPluginState, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return mcpskills.PluginInstalled{}, StoredPluginState{}, err
	}
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return mcpskills.PluginInstalled{}, StoredPluginState{}, ErrNotInstalled
	}
	row, err := i.plugins.Get(ctx, trimmed)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return mcpskills.PluginInstalled{}, StoredPluginState{}, ErrNotInstalled
		}
		return mcpskills.PluginInstalled{}, StoredPluginState{}, err
	}
	if row.AccountID != "" && row.AccountID != acct {
		return mcpskills.PluginInstalled{}, StoredPluginState{}, ErrNotInstalled
	}
	state, err := decodeStoredState(row.Consent)
	if err != nil {
		return mcpskills.PluginInstalled{}, StoredPluginState{}, err
	}
	return row, state, nil
}

// List lists installed plugins for the caller's tenant.
func (i *Installer) List(ctx context.Context, opts ports.ListOpts) (ports.Page[mcpskills.PluginInstalled], error) {
	if _, err := ports.RequireAccount(ctx); err != nil {
		return ports.Page[mcpskills.PluginInstalled]{}, err
	}
	return i.plugins.List(ctx, opts)
}

// --- Internal Validation, Consent, Unpack, and Helper Logic ---

func (i *Installer) validateAndVerify(
	ctx context.Context,
	b *bundle.Bundle,
	sig []byte,
	pub ed25519.PublicKey,
	publisherKeys []mcpskills.PublisherKey,
	reqOpts []bundle.ValidateOption,
) (*bundle.ValidationReport, error) {
	if b == nil {
		return nil, newCodedError(CodeInvalidBundle, "bundle is required", ports.ErrInvalidInput)
	}
	if err := DigestMatchesBundle(b); err != nil {
		return nil, err
	}
	// Verify Ed25519 signature BEFORE running any install side effects.
	if err := verifyBundleSignature(b, sig, pub, publisherKeys); err != nil {
		return nil, err
	}

	opts := make([]bundle.ValidateOption, 0, len(i.validateOpts)+len(reqOpts))
	opts = append(opts, i.validateOpts...)
	opts = append(opts, reqOpts...)
	report, err := bundle.Validate(ctx, b, opts...)
	if err != nil {
		return nil, err
	}
	return report, nil
}

func verifyBundleSignature(
	b *bundle.Bundle,
	sig []byte,
	pub ed25519.PublicKey,
	publisherKeys []mcpskills.PublisherKey,
) error {
	if len(publisherKeys) > 0 {
		if _, err := VerifyWithPublisherKeys(b, sig, publisherKeys); err == nil {
			return nil
		}
		if len(pub) == ed25519.PublicKeySize {
			return Verify(b, sig, pub)
		}
		return ErrBadSignature
	}
	return Verify(b, sig, pub)
}

func (i *Installer) checkNotRevoked(ctx context.Context, digest string) error {
	if i.revocations == nil {
		return nil
	}
	norm, err := NormalizeDigest(digest)
	if err != nil {
		return err
	}
	info, err := i.revocations.CheckRevoked(ctx, norm)
	if err != nil {
		return fmt.Errorf("plugin install: check revocation: %w", err)
	}
	if info != nil {
		reason := strings.TrimSpace(info.Reason)
		if reason == "" {
			reason = "digest revoked"
		}
		return newCodedError(CodeRevokedDigest, reason, ErrRevokedDigest)
	}
	return nil
}

func (i *Installer) checkTrustedCaller(ctx context.Context, runID string, tainted bool, consent *Consent) error {
	if tainted {
		return ErrUntrustedActor
	}
	if i.taint != nil && strings.TrimSpace(runID) != "" {
		runTainted, err := i.taint.Tainted(ctx, runID)
		if err != nil || runTainted {
			return ErrUntrustedActor
		}
	}
	if consent != nil {
		if err := validateActorTrust(consent.ConsentedBy, consent.ActorSource); err != nil {
			return err
		}
	}
	return nil
}

func validateActorTrust(actor string, src taint.Source) error {
	if src.IsUntrusted() {
		return ErrUntrustedActor
	}
	low := strings.ToLower(strings.TrimSpace(actor))
	if low == "" {
		return nil
	}
	untrustedExact := map[string]struct{}{
		"bot": {}, "page": {}, "browser": {}, "email": {}, "mail": {},
		"file": {}, "mcp": {}, "routine": {}, "webhook": {}, "web": {},
		"sms": {}, "inter_agent": {}, "external": {}, "system": {},
	}
	if _, bad := untrustedExact[low]; bad {
		return ErrUntrustedActor
	}
	for _, pfx := range []string{
		"bot:", "page:", "browser:", "email:", "mail:",
		"file:", "mcp:", "routine:", "webhook:", "web:",
		"sms:", "inter_agent:", "external:", "agent:",
	} {
		if strings.HasPrefix(low, pfx) {
			return ErrUntrustedActor
		}
	}
	return nil
}

func validateConsent(consent *Consent, bundleDigest string, perm PermissionSnapshot) ([]bundle.SkillScriptSpec, error) {
	if consent == nil || !consent.Accepted {
		return nil, newCodedError(CodeConsentRequired, "consent card must be explicitly accepted", ErrConsentRequired)
	}
	if err := validateActorTrust(consent.ConsentedBy, consent.ActorSource); err != nil {
		return nil, err
	}
	if strings.TrimSpace(consent.ConsentedBy) == "" {
		return nil, newCodedError(CodeConsentRequired, "consented_by actor is required", ErrConsentRequired)
	}
	wantDigest, err := NormalizeDigest(bundleDigest)
	if err != nil {
		return nil, err
	}
	gotDigest, err := NormalizeDigest(consent.Digest)
	if err != nil || subtle.ConstantTimeCompare([]byte(wantDigest), []byte(gotDigest)) != 1 {
		return nil, newCodedError(CodeConsentRequired, "consent digest does not match bundle digest", ErrConsentRequired)
	}

	// Verify all required core permissions are explicitly covered.
	siteSet := stringSet(consent.Sites)
	for _, s := range perm.Sites {
		if _, ok := siteSet[s]; !ok {
			return nil, newCodedError(CodeConsentRequired, fmt.Sprintf("missing consent for site %q", s), ErrConsentRequired)
		}
	}
	kindSet := stringSet(consent.ActionKinds)
	for _, k := range perm.ActionKinds {
		if _, ok := kindSet[k]; !ok {
			return nil, newCodedError(CodeConsentRequired, fmt.Sprintf("missing consent for actionKind %q", k), ErrConsentRequired)
		}
	}
	mcpSet := stringSet(consent.MCPServers)
	for _, srv := range perm.MCPServers {
		if _, ok := mcpSet[srv.Name]; !ok {
			return nil, newCodedError(CodeConsentRequired, fmt.Sprintf("missing consent for MCP server %q", srv.Name), ErrConsentRequired)
		}
	}
	stdioSet := stringSet(consent.StdioServers)
	for _, st := range perm.StdioServers {
		if _, ok := stdioSet[st.Name]; !ok {
			return nil, newCodedError(CodeConsentRequired, fmt.Sprintf("missing consent for stdio server %q", st.Name), ErrConsentRequired)
		}
	}
	secretSet := stringSet(consent.Secrets)
	for _, sec := range perm.Secrets {
		if _, ok := secretSet[sec.Name]; !ok {
			return nil, newCodedError(CodeConsentRequired, fmt.Sprintf("missing consent for secret %q", sec.Name), ErrConsentRequired)
		}
	}

	// SkillScripts are opt-in at install (CR-003 / D-041): omitted scripts stay unapproved,
	// while any script explicitly listed in Consent.SkillScripts MUST match a declared script
	// with exact (Skill, Script, Runtime, SHA256).
	if len(consent.SkillScripts) == 0 {
		return nil, nil
	}
	type scriptID struct {
		skill  string
		script string
	}
	declared := make(map[scriptID]bundle.SkillScriptSpec, len(perm.SkillScripts))
	for _, sc := range perm.SkillScripts {
		declared[scriptID{skill: sc.Skill, script: sc.Script}] = sc
	}

	seen := make(map[scriptID]struct{}, len(consent.SkillScripts))
	approved := make([]bundle.SkillScriptSpec, 0, len(consent.SkillScripts))
	for _, cs := range consent.SkillScripts {
		scriptPath := normalizeConsentScriptPath(cs.Script)
		key := scriptID{skill: strings.TrimSpace(cs.Skill), script: scriptPath}
		want, ok := declared[key]
		if !ok {
			return nil, newCodedError(CodeConsentRequired, fmt.Sprintf("consented skill script %s/%s is not declared in bundle", cs.Skill, cs.Script), ErrConsentRequired)
		}
		if cs.Runtime != want.Runtime {
			return nil, newCodedError(CodeConsentRequired, fmt.Sprintf("consented runtime for %s/%s does not match bundle", cs.Skill, want.Script), ErrConsentRequired)
		}
		normSHA := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(cs.SHA256), "sha256:"))
		if subtle.ConstantTimeCompare([]byte(normSHA), []byte(strings.ToLower(want.SHA256))) != 1 {
			return nil, newCodedError(CodeConsentRequired, fmt.Sprintf("consented sha256 for %s/%s does not match bundle", cs.Skill, want.Script), ErrConsentRequired)
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		approved = append(approved, want)
	}
	slices.SortFunc(approved, compareSkillScripts)
	return approved, nil
}

func normalizeConsentScriptPath(raw string) string {
	s := strings.TrimSpace(raw)
	if s != "" && !strings.HasPrefix(s, "scripts/") && !strings.Contains(s, "/") {
		return "scripts/" + s
	}
	return s
}

func buildPermissionSnapshot(b *bundle.Bundle, report *bundle.ValidationReport) PermissionSnapshot {
	snap := PermissionSnapshot{
		SkillScripts: cloneSkillScripts(report.SkillScripts),
	}
	if b.Hugo != nil {
		snap.Sites = sortedUniqueStrings(b.Hugo.Permissions.Sites)
		snap.ActionKinds = sortedUniqueStrings(b.Hugo.Permissions.ActionKinds)
		snap.Secrets = cloneSecrets(b.Hugo.Permissions.Secrets)
	}
	for _, srv := range report.MCPServers {
		headerNames := make([]string, 0, len(srv.Headers))
		for k := range srv.Headers {
			headerNames = append(headerNames, k)
		}
		slices.Sort(headerNames)
		snap.MCPServers = append(snap.MCPServers, MCPServerSnapshot{
			Name:        srv.Name,
			Type:        srv.Type,
			URL:         srv.URL,
			HeaderNames: headerNames,
		})
	}
	slices.SortFunc(snap.MCPServers, func(a, b MCPServerSnapshot) int {
		return strings.Compare(a.Name, b.Name)
	})
	for _, st := range report.StdioServers {
		snap.StdioServers = append(snap.StdioServers, bundle.StdioServerSpec{
			Name:    st.Name,
			Command: st.Command,
			Args:    slices.Clone(st.Args),
			RunsOn:  st.RunsOn,
		})
	}
	slices.SortFunc(snap.StdioServers, func(a, b bundle.StdioServerSpec) int {
		return strings.Compare(a.Name, b.Name)
	})
	slices.SortFunc(snap.Secrets, func(a, b bundle.SecretSpec) int {
		return strings.Compare(a.Name, b.Name)
	})
	slices.SortFunc(snap.SkillScripts, compareSkillScripts)
	return snap
}

func (i *Installer) resolveScopeAndBot(reqScope, reqBotID string, hasRoutines bool) (string, string, error) {
	botID := strings.TrimSpace(reqBotID)
	if botID == "" {
		botID = i.defaultBotID
	}
	scope := strings.TrimSpace(reqScope)
	if scope == "" {
		scope = registry.ScopeAccount
	}
	if strings.HasPrefix(scope, registry.ScopeBotPrefix) {
		scopedBot := strings.TrimSpace(strings.TrimPrefix(scope, registry.ScopeBotPrefix))
		if scopedBot == "" {
			return "", "", fmt.Errorf("%w: bot scope requires bot_id", ports.ErrInvalidInput)
		}
		if botID != "" && botID != scopedBot {
			return "", "", fmt.Errorf("%w: scope bot_id %q does not match request bot_id %q", ports.ErrInvalidInput, scopedBot, botID)
		}
		botID = scopedBot
	} else if scope != registry.ScopeAccount {
		return "", "", fmt.Errorf("%w: invalid scope %q", ports.ErrInvalidInput, scope)
	}
	if hasRoutines && i.routines != nil && botID == "" {
		return "", "", fmt.Errorf("%w: bot_id is required when installing plugin routines", ports.ErrInvalidInput)
	}
	return scope, botID, nil
}

func (i *Installer) resolveRemotePlacement(reqPlacement registry.Placement) (registry.Placement, error) {
	p := reqPlacement
	if p == "" {
		p = i.remotePlacement
	}
	if !p.Valid() {
		return "", fmt.Errorf("%w: invalid remote MCP placement %q", ports.ErrInvalidInput, p)
	}
	return p, nil
}

func (i *Installer) checkDependenciesForReport(report *bundle.ValidationReport, hasConsentedScripts bool) error {
	if (len(report.MCPServers) > 0 || len(report.StdioServers) > 0) && i.mcpServers == nil {
		return fmt.Errorf("%w: MCP server registrar is required for plugin with MCP servers", ports.ErrInvalidInput)
	}
	if len(report.Skills) > 0 && i.skills == nil {
		return fmt.Errorf("%w: skill store is required for plugin with skills", ports.ErrInvalidInput)
	}
	if hasConsentedScripts && i.scriptApprovals == nil {
		return fmt.Errorf("%w: skill script approval repository is required when consenting to skillScripts", ports.ErrInvalidInput)
	}
	if len(report.Routines) > 0 && i.routines == nil {
		return fmt.Errorf("%w: routine repository is required for plugin with routines", ports.ErrInvalidInput)
	}
	return nil
}

func buildMCPServerConfigs(
	acct string,
	b *bundle.Bundle,
	report *bundle.ValidationReport,
	scope string,
	remotePlacement registry.Placement,
) []registry.ServerConfig {
	source := registry.SourcePluginPrefix + b.Ref()
	out := make([]registry.ServerConfig, 0, len(report.MCPServers)+len(report.StdioServers))
	for _, srv := range report.MCPServers {
		out = append(out, registry.ServerConfig{
			ID:        mcpskills.NewULID(),
			AccountID: acct,
			Name:      srv.Name,
			Transport: registry.Transport(srv.Type),
			URL:       srv.URL,
			Headers:   maps.Clone(srv.Headers),
			RunsOn:    remotePlacement,
			Scope:     scope,
			Source:    source,
			Enabled:   false, // ALWAYS added disabled until tested.
			Health:    registry.HealthDisconnected,
			Version:   1,
		})
	}
	for _, st := range report.StdioServers {
		out = append(out, registry.ServerConfig{
			ID:        mcpskills.NewULID(),
			AccountID: acct,
			Name:      st.Name,
			Transport: registry.TransportStdio,
			Command:   st.Command,
			Args:      slices.Clone(st.Args),
			RunsOn:    registry.Placement(st.RunsOn),
			Scope:     scope,
			Source:    source,
			Enabled:   false, // ALWAYS added disabled until tested.
			Health:    registry.HealthDisconnected,
			Version:   1,
		})
	}
	return out
}

type bundleSkillEntry struct {
	Dir   string
	Skill *loader.Skill
	Files []loader.InputFile
}

func extractBundleSkills(b *bundle.Bundle, report *bundle.ValidationReport) []bundleSkillEntry {
	if b == nil {
		if report == nil {
			return nil
		}
		out := make([]bundleSkillEntry, 0, len(report.Skills))
		for _, sk := range report.Skills {
			dir := strings.TrimPrefix(sk.Dir, "skills/")
			if dir == "" {
				dir = sk.Name
			}
			out = append(out, bundleSkillEntry{Dir: dir, Skill: sk})
		}
		return out
	}
	grouped := extractSkillInputs(b)
	dirs := make([]string, 0, len(grouped))
	for d := range grouped {
		dirs = append(dirs, d)
	}
	slices.Sort(dirs)

	out := make([]bundleSkillEntry, 0, len(dirs))
	for idx, dir := range dirs {
		var sk *loader.Skill
		if report != nil && idx < len(report.Skills) {
			sk = report.Skills[idx]
		}
		out = append(out, bundleSkillEntry{
			Dir:   dir,
			Skill: sk,
			Files: grouped[dir],
		})
	}
	return out
}

func extractSkillInputs(b *bundle.Bundle) map[string][]loader.InputFile {
	modes := make(map[string]uint32, len(b.Entries))
	for _, e := range b.Entries {
		modes[e.Path] = e.Mode
	}
	grouped := make(map[string][]loader.InputFile)
	paths := make([]string, 0, len(b.Files))
	for p := range b.Files {
		if strings.HasPrefix(p, "skills/") {
			paths = append(paths, p)
		}
	}
	slices.Sort(paths)
	for _, p := range paths {
		rest := strings.TrimPrefix(p, "skills/")
		slash := strings.IndexByte(rest, '/')
		if slash <= 0 {
			continue
		}
		dir := rest[:slash]
		inner := rest[slash+1:]
		mode := modes[p]
		if mode == 0 {
			mode = 0o644
		}
		grouped[dir] = append(grouped[dir], loader.InputFile{
			Path:    inner,
			Content: slices.Clone(b.Files[p]),
			Mode:    mode,
		})
	}
	return grouped
}

func marshalTriggerSpec(tr bundle.RoutineTrigger) (routines.JSONB, error) {
	spec := make(map[string]any)
	for k, v := range tr.Extra {
		spec[k] = v
	}
	if tr.Cron != "" {
		spec["cron"] = tr.Cron
	}
	if tr.Preset != "" {
		spec["preset"] = tr.Preset
	}
	if tr.TZ != "" {
		spec["tz"] = tr.TZ
	}
	if tr.Timezone != "" {
		spec["timezone"] = tr.Timezone
	}
	if tr.At != "" {
		spec["at"] = tr.At
	}
	if tr.RunAt != "" {
		spec["run_at"] = tr.RunAt
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		return nil, err
	}
	return routines.JSONB(raw), nil
}

// unpackBundle writes b atomically to `<pluginDir>/<subdir>` using a sibling
// staging directory confined via os.OpenRoot so symlinks and path traversal
// cannot escape pluginDir.
func unpackBundle(pluginDir, subdir string, b *bundle.Bundle) (string, error) {
	if err := validateUnpackSubdir(subdir); err != nil {
		return "", newCodedError(CodeUnpackFailed, err.Error(), ports.ErrInvalidInput)
	}
	if err := os.MkdirAll(pluginDir, 0o750); err != nil {
		return "", newCodedError(CodeUnpackFailed, fmt.Sprintf("create plugin directory: %v", err), err)
	}
	dirInfo, err := os.Lstat(pluginDir)
	if err != nil {
		return "", newCodedError(CodeUnpackFailed, fmt.Sprintf("stat plugin directory: %v", err), err)
	}
	if dirInfo.Mode()&os.ModeSymlink != 0 || !dirInfo.IsDir() {
		return "", newCodedError(CodeUnpackFailed, "plugin directory must be a non-symlink directory", ports.ErrInvalidInput)
	}

	finalDir := filepath.Join(pluginDir, subdir)
	if _, err := os.Lstat(finalDir); err == nil {
		return "", newCodedError(CodeUnpackFailed, fmt.Sprintf("target plugin directory %q already exists", subdir), ports.ErrConflict)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", newCodedError(CodeUnpackFailed, fmt.Sprintf("check target directory: %v", err), err)
	}

	stageDir, err := os.MkdirTemp(pluginDir, ".stage-"+b.Manifest.Name+"-*")
	if err != nil {
		return "", newCodedError(CodeUnpackFailed, fmt.Sprintf("create staging directory: %v", err), err)
	}
	cleanupStage := true
	defer func() {
		if cleanupStage {
			_ = os.RemoveAll(stageDir)
		}
	}()
	if err := os.Chmod(stageDir, 0o750); err != nil {
		return "", newCodedError(CodeUnpackFailed, fmt.Sprintf("chmod staging directory: %v", err), err)
	}

	root, err := os.OpenRoot(stageDir)
	if err != nil {
		return "", newCodedError(CodeUnpackFailed, fmt.Sprintf("open staging root: %v", err), err)
	}
	defer root.Close()

	modes := make(map[string]uint32, len(b.Entries))
	for _, e := range b.Entries {
		modes[e.Path] = e.Mode
	}
	paths := make([]string, 0, len(b.Files))
	for p := range b.Files {
		paths = append(paths, p)
	}
	slices.Sort(paths)

	for _, rel := range paths {
		clean, perr := bundle.ValidateBundlePath(rel)
		if perr != nil {
			return "", newCodedError(CodeUnpackFailed, perr.Error(), perr)
		}
		if err := mkdirAllInRoot(root, filepath.Dir(filepath.FromSlash(clean))); err != nil {
			return "", newCodedError(CodeUnpackFailed, fmt.Sprintf("mkdir for %q: %v", clean, err), err)
		}
		mode := os.FileMode(0o644)
		if modes[clean]&0o111 != 0 {
			mode = 0o755
		}
		f, ferr := root.OpenFile(clean, os.O_CREATE|os.O_WRONLY|os.O_EXCL, mode)
		if ferr != nil {
			return "", newCodedError(CodeUnpackFailed, fmt.Sprintf("create %q: %v", clean, ferr), ferr)
		}
		if _, werr := f.Write(b.Files[rel]); werr != nil {
			_ = f.Close()
			return "", newCodedError(CodeUnpackFailed, fmt.Sprintf("write %q: %v", clean, werr), werr)
		}
		if cerr := f.Close(); cerr != nil {
			return "", newCodedError(CodeUnpackFailed, fmt.Sprintf("close %q: %v", clean, cerr), cerr)
		}
	}
	if err := root.Close(); err != nil {
		return "", newCodedError(CodeUnpackFailed, fmt.Sprintf("close staging root: %v", err), err)
	}

	if err := os.Rename(stageDir, finalDir); err != nil {
		return "", newCodedError(CodeUnpackFailed, fmt.Sprintf("commit unpacked plugin directory: %v", err), err)
	}
	cleanupStage = false
	return finalDir, nil
}

func removeUnpackedDir(pluginDir, subdir string) error {
	if pluginDir == "" || subdir == "" {
		return nil
	}
	if err := validateUnpackSubdir(subdir); err != nil {
		return err
	}
	target := filepath.Join(pluginDir, subdir)
	info, err := os.Lstat(target)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: refusing to remove symlinked plugin directory", ports.ErrInvalidInput)
	}
	return os.RemoveAll(target)
}

func validateUnpackSubdir(subdir string) error {
	if subdir == "" || strings.ContainsAny(subdir, "/\\\x00") || subdir == "." || subdir == ".." {
		return fmt.Errorf("invalid unpack directory name %q", subdir)
	}
	name, ver, ok := strings.Cut(subdir, "@")
	if !ok {
		return fmt.Errorf("unpack directory %q must be <name>@<version>", subdir)
	}
	if err := bundle.ValidateName(name); err != nil {
		return err
	}
	return bundle.ValidateSemVer(ver)
}

func mkdirAllInRoot(root *os.Root, dir string) error {
	if dir == "" || dir == "." {
		return nil
	}
	parts := strings.Split(filepath.ToSlash(dir), "/")
	cur := ""
	for _, p := range parts {
		if p == "" || p == "." {
			continue
		}
		if cur == "" {
			cur = p
		} else {
			cur = cur + "/" + p
		}
		if err := root.Mkdir(cur, 0o750); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
	}
	return nil
}

func (i *Installer) emitInstalledEvents(
	ctx context.Context,
	row mcpskills.PluginInstalled,
	actor, op, botID, conversationID, runID string,
) error {
	if i.events == nil {
		return nil
	}
	sigOK := row.SignatureOK
	if _, err := i.events.Append(ctx, eventlog.AppendRequest{
		Event: gen.PluginInstalledEvent{
			Name:        row.Name,
			Version:     row.Version,
			Digest:      row.Digest,
			Publisher:   derefStr(row.Publisher),
			SignatureOk: &sigOK,
		},
		BotID:          strings.TrimSpace(botID),
		ConversationID: strings.TrimSpace(conversationID),
		RunID:          strings.TrimSpace(runID),
	}); err != nil {
		return fmt.Errorf("plugin install: emit plugin.installed: %w", err)
	}
	if _, err := i.events.Append(ctx, eventlog.AppendRequest{
		Event: gen.ConfigChangedEvent{
			ObjectType: "plugin",
			ID:         row.Name,
			Version:    1,
			ChangedBy:  actor,
			Operation:  op,
		},
		BotID:          strings.TrimSpace(botID),
		ConversationID: strings.TrimSpace(conversationID),
		RunID:          strings.TrimSpace(runID),
	}); err != nil {
		return fmt.Errorf("plugin install: emit config.changed: %w", err)
	}
	return nil
}

func (i *Installer) publishBusEvent(ctx context.Context, topic string, payload any) {
	if i.bus == nil {
		return
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	_ = i.bus.Publish(ctx, topic, raw)
}

func (i *Installer) runInTx(ctx context.Context, fn func(context.Context) error) error {
	if i.tx != nil {
		return i.tx.InTx(ctx, fn)
	}
	return fn(ctx)
}

func (i *Installer) recordAudit(ctx context.Context, entry audit.Entry) error {
	if i.audit == nil {
		return nil
	}
	_, err := i.audit.Record(ctx, entry)
	return err
}

func (i *Installer) lockForPlugin(accountID, name string) *sync.Mutex {
	key := accountID + ":" + name
	i.mu.Lock()
	defer i.mu.Unlock()
	m, ok := i.pluginLocks[key]
	if !ok {
		m = &sync.Mutex{}
		i.pluginLocks[key] = m
	}
	return m
}

func (i *Installer) checkIdempotency(acct, op, key, hash string) (idemEntry, bool, bool) {
	key = strings.TrimSpace(key)
	if key == "" {
		return idemEntry{}, false, false
	}
	i.mu.Lock()
	entry, ok := i.idem[idemKey{accountID: acct, op: op, key: key}]
	i.mu.Unlock()
	if !ok {
		return idemEntry{}, false, false
	}
	if entry.payloadHash != hash {
		return idemEntry{}, false, true
	}
	return entry, true, false
}

func (i *Installer) recordIdempotency(acct, op, key string, entry idemEntry) {
	key = strings.TrimSpace(key)
	if key == "" {
		return
	}
	i.mu.Lock()
	i.idem[idemKey{accountID: acct, op: op, key: key}] = entry
	i.mu.Unlock()
}

func (i *Installer) logEvent(ctx context.Context, accountID, botID, runID, outcome, op string, b *bundle.Bundle) {
	if i == nil || i.logger == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	name, ver, digest := "", "", ""
	if b != nil {
		name = b.Manifest.Name
		ver = b.Manifest.Version
		digest = b.CanonicalDigest()
	}
	i.logger.InfoContext(
		ctx,
		LogEvent,
		slog.String("account_id", strings.TrimSpace(accountID)),
		slog.String("bot_id", strings.TrimSpace(botID)),
		slog.String("run_id", strings.TrimSpace(runID)),
		slog.String("outcome", outcome),
		slog.String("op", op),
		slog.String("plugin_name", name),
		slog.String("plugin_version", ver),
		slog.String("digest", digest),
	)
}

func decodeStoredState(raw mcpskills.JSONRaw) (StoredPluginState, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("{}")) || bytes.Equal(trimmed, []byte("null")) {
		return StoredPluginState{
			SchemaVersion: storedStateSchemaVersion,
			Status:        StatusActive,
		}, nil
	}
	var st StoredPluginState
	if err := json.Unmarshal(trimmed, &st); err != nil {
		return StoredPluginState{}, fmt.Errorf("%w: decode stored plugin state: %v", ports.ErrInvalidInput, err)
	}
	if st.Status == "" {
		st.Status = StatusActive
	}
	if st.Artifacts.MCPServerByName == nil {
		st.Artifacts.MCPServerByName = make(map[string]string)
	}
	if st.Artifacts.SkillByDir == nil {
		st.Artifacts.SkillByDir = make(map[string]string)
	}
	if st.Artifacts.RoutineByPath == nil {
		st.Artifacts.RoutineByPath = make(map[string]string)
	}
	if st.Artifacts.RoutineTriggerIDs == nil {
		st.Artifacts.RoutineTriggerIDs = make(map[string][]string)
	}
	return st, nil
}

func outcomeForError(err error) string {
	if err == nil {
		return "ok"
	}
	if code := ErrorCode(err); code != "" {
		return code
	}
	if errors.Is(err, audit.ErrAuditUnavailable) {
		return audit.ErrCodeAuditUnavailable
	}
	if errors.Is(err, ports.ErrConflict) {
		return "conflict"
	}
	if errors.Is(err, ports.ErrNotFound) {
		return "not_found"
	}
	if errors.Is(err, ports.ErrInvalidInput) {
		return "invalid_input"
	}
	return "error"
}

func auditTarget(name, version, digest string) string {
	short := strings.TrimSpace(digest)
	if len(short) > 23 {
		short = short[:23]
	}
	return fmt.Sprintf("plugin:%s@%s(%s)", name, version, short)
}

func sortedUniqueStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	slices.Sort(out)
	return out
}

func stringSet(in []string) map[string]struct{} {
	out := make(map[string]struct{}, len(in))
	for _, s := range in {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			out[trimmed] = struct{}{}
		}
	}
	return out
}

func cloneSecrets(in []bundle.SecretSpec) []bundle.SecretSpec {
	if len(in) == 0 {
		return nil
	}
	out := make([]bundle.SecretSpec, len(in))
	copy(out, in)
	return out
}

func cloneSkillScripts(in []bundle.SkillScriptSpec) []bundle.SkillScriptSpec {
	if len(in) == 0 {
		return nil
	}
	out := make([]bundle.SkillScriptSpec, len(in))
	copy(out, in)
	slices.SortFunc(out, compareSkillScripts)
	return out
}

func compareSkillScripts(a, b bundle.SkillScriptSpec) int {
	if c := strings.Compare(a.Skill, b.Skill); c != 0 {
		return c
	}
	return strings.Compare(a.Script, b.Script)
}

func boolPtr(b bool) *bool { return &b }

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func hashInstallPayload(op, name, version, digest, scope, botID string, consent *Consent) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00%s\x00%s", op, name, version, digest, scope, botID)
	if consent != nil {
		fmt.Fprintf(h, "\x00%t\x00%s\x00%s", consent.Accepted, consent.Digest, consent.ConsentedBy)
		for _, sc := range cloneSkillScripts(consent.SkillScripts) {
			fmt.Fprintf(h, "\x00%s:%s:%s:%s", sc.Skill, sc.Script, sc.Runtime, sc.SHA256)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func cloneInstallResult(in *InstallResult) *InstallResult {
	if in == nil {
		return nil
	}
	cp := *in
	if in.Plugin.Publisher != nil {
		p := *in.Plugin.Publisher
		cp.Plugin.Publisher = &p
	}
	if len(in.Plugin.Consent) > 0 {
		cp.Plugin.Consent = slices.Clone(in.Plugin.Consent)
	}
	cp.MCPServers = slices.Clone(in.MCPServers)
	cp.Skills = slices.Clone(in.Skills)
	cp.Routines = slices.Clone(in.Routines)
	cp.ApprovedScripts = slices.Clone(in.ApprovedScripts)
	return &cp
}

// Package firstparty defines the canonical catalog, loader, validator, and
// batch-install helpers for HUGO's five first-party plugins (PLG-FIRSTPARTY):
//
//   - hugo-github: GitHub MCP server with issue triage skill
//   - hugo-slack: Slack MCP server with channel summary skill
//   - hugo-filesystem: pinned stdio filesystem MCP server (runsOn: host)
//   - hugo-postgres: pinned stdio Postgres MCP server with read-only default
//   - hugo-social-web: site skills (linkedin-post, linkedin-notifications,
//     facebook-page-post, x-post) with replay.yaml and pace limits
package firstparty

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"

	"github.com/hugo-ai/hugo/internal/mcp/registry"
	"github.com/hugo-ai/hugo/internal/plugins/bundle"
	"github.com/hugo-ai/hugo/internal/plugins/install"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured log event name for PLG-FIRSTPARTY.
	LogEvent = "plg.plg_firstparty"

	// Publisher is the canonical verified publisher identifier for first-party plugins.
	Publisher = "hugo"

	// Canonical first-party plugin folder and manifest names.
	PluginGitHub     = "hugo-github"
	PluginSlack      = "hugo-slack"
	PluginFilesystem = "hugo-filesystem"
	PluginPostgres   = "hugo-postgres"
	PluginSocialWeb  = "hugo-social-web"
)

// Descriptor documents the expected shape of one first-party plugin folder.
type Descriptor struct {
	Name                 string
	RelDir               string
	ExpectedSkills       []string
	ExpectedRemoteMCP    []string
	ExpectedStdioServers []string
	ExpectedRunsOn       string
	ReadOnlyDefault      bool
	ExpectedPolicies     []string
}

// ValidatedPlugin pairs a loaded first-party bundle with its validation report.
type ValidatedPlugin struct {
	Descriptor Descriptor
	Bundle     *bundle.Bundle
	Report     *bundle.ValidationReport
}

// InstallAllRequest configures batch installation of all five first-party plugins.
type InstallAllRequest struct {
	// SigningKey signs each canonical bundle digest with Ed25519.
	SigningKey ed25519.PrivateKey
	// PublicKey verifies each bundle signature during installation.
	PublicKey ed25519.PublicKey
	// Actor is the explicit human persona granting consent (e.g., "owner@acme.test").
	Actor string
	// BotID is the optional target bot ID (defaults to installer default when empty).
	BotID string
	// Scope is the installation scope ("account", "bot", or "bot:<id>"; defaults to "account").
	// When Scope is "bot", BotID must be non-empty and is normalized to "bot:<BotID>".
	Scope string
	// RunID is an optional trace/run identifier recorded in audit and logs.
	RunID string
	// ConversationID is an optional conversation identifier.
	ConversationID string
	// ValidateOpts are forwarded to bundle validation during preview and install.
	ValidateOpts []bundle.ValidateOption
}

// Option customizes ValidateAll and InstallAll logging and validation behavior.
type Option func(*options)

type options struct {
	logger       *slog.Logger
	validateOpts []bundle.ValidateOption
	accountID    string
	botID        string
	runID        string
}

// WithLogger sets the structured logger used to emit `plg.plg_firstparty` events.
func WithLogger(l *slog.Logger) Option {
	return func(o *options) {
		o.logger = l
	}
}

// WithValidateOptions appends bundle.Validate options (for example, an offline
// DNS resolver in unit tests).
func WithValidateOptions(vopts ...bundle.ValidateOption) Option {
	return func(o *options) {
		o.validateOpts = append(o.validateOpts, vopts...)
	}
}

// WithLogContext binds account_id, bot_id, and run_id for structured logs.
func WithLogContext(accountID, botID, runID string) Option {
	return func(o *options) {
		o.accountID = strings.TrimSpace(accountID)
		o.botID = strings.TrimSpace(botID)
		o.runID = strings.TrimSpace(runID)
	}
}

var canonicalCatalog = []Descriptor{
	{
		Name:              PluginGitHub,
		RelDir:            filepath.Join("plugins", PluginGitHub),
		ExpectedSkills:    []string{"triage-issues"},
		ExpectedRemoteMCP: []string{"github"},
		ExpectedPolicies:  []string{"policies/github-triage.cel.yaml"},
	},
	{
		Name:              PluginSlack,
		RelDir:            filepath.Join("plugins", PluginSlack),
		ExpectedSkills:    []string{"channel-summary"},
		ExpectedRemoteMCP: []string{"slack"},
		ExpectedPolicies:  []string{"policies/slack-send.cel.yaml"},
	},
	{
		Name:                 PluginFilesystem,
		RelDir:               filepath.Join("plugins", PluginFilesystem),
		ExpectedSkills:       []string{"workspace-files"},
		ExpectedStdioServers: []string{"filesystem"},
		ExpectedRunsOn:       "host",
	},
	{
		Name:                 PluginPostgres,
		RelDir:               filepath.Join("plugins", PluginPostgres),
		ExpectedSkills:       []string{"query-postgres"},
		ExpectedStdioServers: []string{"postgres"},
		ExpectedRunsOn:       "computer",
		ReadOnlyDefault:      true,
		ExpectedPolicies:     []string{"policies/postgres-readonly.cel.yaml"},
	},
	{
		Name:   PluginSocialWeb,
		RelDir: filepath.Join("plugins", PluginSocialWeb),
		ExpectedSkills: []string{
			"facebook-page-post",
			"linkedin-notifications",
			"linkedin-post",
			"x-post",
		},
		ExpectedPolicies: []string{"policies/social-publish.cel.yaml"},
	},
}

// Catalog returns a defensive copy of the five canonical first-party plugin descriptors.
func Catalog() []Descriptor {
	out := make([]Descriptor, len(canonicalCatalog))
	for i, d := range canonicalCatalog {
		out[i] = Descriptor{
			Name:                 d.Name,
			RelDir:               d.RelDir,
			ExpectedSkills:       slices.Clone(d.ExpectedSkills),
			ExpectedRemoteMCP:    slices.Clone(d.ExpectedRemoteMCP),
			ExpectedStdioServers: slices.Clone(d.ExpectedStdioServers),
			ExpectedRunsOn:       d.ExpectedRunsOn,
			ReadOnlyDefault:      d.ReadOnlyDefault,
			ExpectedPolicies:     slices.Clone(d.ExpectedPolicies),
		}
	}
	return out
}

// Names returns the five canonical first-party plugin names in catalog order.
func Names() []string {
	names := make([]string, len(canonicalCatalog))
	for i, d := range canonicalCatalog {
		names[i] = d.Name
	}
	return names
}

// Lookup returns the descriptor for name if it is a canonical first-party plugin.
func Lookup(name string) (Descriptor, bool) {
	for _, d := range canonicalCatalog {
		if d.Name == name {
			return Descriptor{
				Name:                 d.Name,
				RelDir:               d.RelDir,
				ExpectedSkills:       slices.Clone(d.ExpectedSkills),
				ExpectedRemoteMCP:    slices.Clone(d.ExpectedRemoteMCP),
				ExpectedStdioServers: slices.Clone(d.ExpectedStdioServers),
				ExpectedRunsOn:       d.ExpectedRunsOn,
				ReadOnlyDefault:      d.ReadOnlyDefault,
				ExpectedPolicies:     slices.Clone(d.ExpectedPolicies),
			}, true
		}
	}
	return Descriptor{}, false
}

// FindRepoRoot walks upward from startDir until it locates the repository root
// containing `go.mod` and the `plugins/` directory.
func FindRepoRoot(startDir string) (string, error) {
	if strings.TrimSpace(startDir) == "" {
		wd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		startDir = wd
	}
	dir, err := filepath.Abs(startDir)
	if err != nil {
		return "", err
	}
	for {
		if hasFile(filepath.Join(dir, "go.mod")) && hasDir(filepath.Join(dir, "plugins")) {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("%w: could not locate repository root containing plugins/ from %s", ports.ErrNotFound, startDir)
		}
		dir = parent
	}
}

// Load reads a single first-party plugin folder from `<repoRoot>/plugins/<name>`.
func Load(repoRoot, name string) (*bundle.Bundle, error) {
	desc, ok := Lookup(name)
	if !ok {
		return nil, fmt.Errorf("%w: unknown first-party plugin %q", ports.ErrNotFound, name)
	}
	dir := filepath.Join(repoRoot, desc.RelDir)
	b, err := bundle.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read first-party plugin %q: %w", name, err)
	}
	return b, nil
}

// LoadAll reads all five canonical first-party plugin bundles under repoRoot.
func LoadAll(repoRoot string) ([]*bundle.Bundle, error) {
	cat := Catalog()
	out := make([]*bundle.Bundle, 0, len(cat))
	for _, d := range cat {
		b, err := Load(repoRoot, d.Name)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, nil
}

// ValidateAll loads and validates every first-party plugin bundle under repoRoot,
// checking that all expected components exist and no unrecognized files are skipped.
func ValidateAll(ctx context.Context, repoRoot string, opts ...Option) ([]ValidatedPlugin, error) {
	cfg := applyOptions(opts)
	ctx, span := otel.Tracer(telemetry.InstrumentationName).Start(ctx, "firstparty.validate_all")
	defer span.End()

	cat := Catalog()
	results := make([]ValidatedPlugin, 0, len(cat))
	for _, desc := range cat {
		b, err := Load(repoRoot, desc.Name)
		if err != nil {
			emitLog(ctx, cfg, desc.Name, "load_failed", err)
			span.RecordError(err)
			span.SetStatus(codes.Error, "load_failed")
			return nil, err
		}
		report, err := bundle.Validate(ctx, b, cfg.validateOpts...)
		if err != nil {
			emitLog(ctx, cfg, desc.Name, "validate_failed", err)
			span.RecordError(err)
			span.SetStatus(codes.Error, "validate_failed")
			return nil, fmt.Errorf("validate first-party plugin %q: %w", desc.Name, err)
		}
		if err := verifyDescriptorInvariants(desc, b, report); err != nil {
			emitLog(ctx, cfg, desc.Name, "invariant_failed", err)
			span.RecordError(err)
			span.SetStatus(codes.Error, "invariant_failed")
			return nil, err
		}
		emitLog(ctx, cfg, desc.Name, "validated", nil)
		results = append(results, ValidatedPlugin{
			Descriptor: desc,
			Bundle:     b,
			Report:     report,
		})
	}
	span.SetAttributes(attribute.Int("plugin_count", len(results)))
	return results, nil
}

// InstallAll signs, previews, consents to, and installs all five first-party plugins
// into installer for the account bound on ctx.
func InstallAll(
	ctx context.Context,
	installer *install.Installer,
	repoRoot string,
	req InstallAllRequest,
	opts ...Option,
) ([]*install.InstallResult, error) {
	if installer == nil {
		return nil, fmt.Errorf("%w: installer is required", ports.ErrInvalidInput)
	}
	if len(req.SigningKey) != ed25519.PrivateKeySize || len(req.PublicKey) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("%w: valid Ed25519 signing and public keys are required", ports.ErrInvalidInput)
	}
	if strings.TrimSpace(req.Actor) == "" {
		return nil, fmt.Errorf("%w: explicit consenting actor is required", ports.ErrInvalidInput)
	}

	scope, effectiveBotID, err := normalizeInstallScope(req.Scope, req.BotID)
	if err != nil {
		return nil, err
	}

	cfg := applyOptions(opts)
	if cfg.accountID == "" {
		if acct, err := ports.RequireAccount(ctx); err == nil {
			cfg.accountID = acct
		}
	}
	if cfg.botID == "" {
		cfg.botID = effectiveBotID
	}
	if cfg.runID == "" {
		cfg.runID = strings.TrimSpace(req.RunID)
	}

	ctx, span := otel.Tracer(telemetry.InstrumentationName).Start(ctx, "firstparty.install_all")
	defer span.End()

	allValidateOpts := append(slices.Clone(cfg.validateOpts), req.ValidateOpts...)
	validated, err := ValidateAll(ctx, repoRoot,
		WithLogger(cfg.logger),
		WithValidateOptions(allValidateOpts...),
		WithLogContext(cfg.accountID, cfg.botID, cfg.runID),
	)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "validate_failed")
		return nil, err
	}

	results := make([]*install.InstallResult, 0, len(validated))
	for _, vp := range validated {
		sig, err := install.Sign(vp.Bundle, req.SigningKey)
		if err != nil {
			emitLog(ctx, cfg, vp.Descriptor.Name, "sign_failed", err)
			span.RecordError(err)
			span.SetStatus(codes.Error, "sign_failed")
			return nil, fmt.Errorf("sign %q: %w", vp.Descriptor.Name, err)
		}

		installReq := install.InstallRequest{
			Bundle:         vp.Bundle,
			Signature:      sig,
			PublicKey:      req.PublicKey,
			Publisher:      Publisher,
			Verified:       true,
			BotID:          effectiveBotID,
			Scope:          scope,
			RunID:          req.RunID,
			ConversationID: req.ConversationID,
			ValidateOpts:   allValidateOpts,
		}
		card, err := installer.PreviewInstall(ctx, installReq)
		if err != nil {
			emitLog(ctx, cfg, vp.Descriptor.Name, "preview_failed", err)
			span.RecordError(err)
			span.SetStatus(codes.Error, "preview_failed")
			return nil, fmt.Errorf("preview %q: %w", vp.Descriptor.Name, err)
		}
		installReq.Consent = install.ConsentFromCard(card, req.Actor, false)

		res, err := installer.Install(ctx, installReq)
		if err != nil {
			emitLog(ctx, cfg, vp.Descriptor.Name, "install_failed", err)
			span.RecordError(err)
			span.SetStatus(codes.Error, "install_failed")
			return nil, fmt.Errorf("install %q: %w", vp.Descriptor.Name, err)
		}
		emitLog(ctx, cfg, vp.Descriptor.Name, "installed", nil)
		results = append(results, res)
	}
	span.SetAttributes(attribute.Int("installed_count", len(results)))
	return results, nil
}

func verifyDescriptorInvariants(desc Descriptor, b *bundle.Bundle, report *bundle.ValidationReport) error {
	if b.Manifest.Name != desc.Name {
		return fmt.Errorf("%w: plugin folder %q manifest name mismatch", ports.ErrInvalidInput, desc.Name)
	}
	if len(report.Skipped) > 0 {
		return fmt.Errorf("%w: first-party plugin %q has unexpected skipped files: %v", ports.ErrInvalidInput, desc.Name, report.Skipped)
	}

	gotSkills := make([]string, 0, len(report.Skills))
	for _, sk := range report.Skills {
		gotSkills = append(gotSkills, sk.Name)
	}
	slices.Sort(gotSkills)
	wantSkills := slices.Clone(desc.ExpectedSkills)
	slices.Sort(wantSkills)
	if !slices.Equal(gotSkills, wantSkills) {
		return fmt.Errorf("%w: plugin %q skills=%v, want %v", ports.ErrInvalidInput, desc.Name, gotSkills, wantSkills)
	}

	gotRemote := make([]string, 0, len(report.MCPServers))
	for _, srv := range report.MCPServers {
		gotRemote = append(gotRemote, srv.Name)
	}
	slices.Sort(gotRemote)
	wantRemote := slices.Clone(desc.ExpectedRemoteMCP)
	slices.Sort(wantRemote)
	if !slices.Equal(gotRemote, wantRemote) {
		return fmt.Errorf("%w: plugin %q remote mcpServers=%v, want %v", ports.ErrInvalidInput, desc.Name, gotRemote, wantRemote)
	}

	gotStdio := make([]string, 0, len(report.StdioServers))
	for _, srv := range report.StdioServers {
		gotStdio = append(gotStdio, srv.Name)
		if desc.ExpectedRunsOn != "" && srv.RunsOn != desc.ExpectedRunsOn {
			return fmt.Errorf("%w: plugin %q stdio server %q runsOn=%q, want %q", ports.ErrInvalidInput, desc.Name, srv.Name, srv.RunsOn, desc.ExpectedRunsOn)
		}
	}
	slices.Sort(gotStdio)
	wantStdio := slices.Clone(desc.ExpectedStdioServers)
	slices.Sort(wantStdio)
	if !slices.Equal(gotStdio, wantStdio) {
		return fmt.Errorf("%w: plugin %q stdioServers=%v, want %v", ports.ErrInvalidInput, desc.Name, gotStdio, wantStdio)
	}

	if desc.ReadOnlyDefault {
		if b.Hugo == nil || !slices.Equal(b.Hugo.Permissions.ActionKinds, []string{string(ports.ActionKindRead)}) {
			return fmt.Errorf("%w: plugin %q must declare read-only actionKinds [\"read\"]", ports.ErrInvalidInput, desc.Name)
		}
	}

	if desc.Name == PluginSocialWeb {
		for _, sk := range report.Skills {
			if sk.Replay == nil {
				return fmt.Errorf("%w: social-web skill %q must include replay.yaml", ports.ErrInvalidInput, sk.Name)
			}
			if sk.Manifest == nil || sk.Manifest.Pace == nil || sk.Manifest.Pace.MinDelayMs <= 0 || sk.Manifest.Pace.MaxActionsPerMinute <= 0 {
				return fmt.Errorf("%w: social-web skill %q must declare positive pace limits", ports.ErrInvalidInput, sk.Name)
			}
		}
	}

	if len(desc.ExpectedPolicies) > 0 {
		if len(report.Policies) != len(desc.ExpectedPolicies) {
			return fmt.Errorf("%w: plugin %q policies=%d, want %d", ports.ErrInvalidInput, desc.Name, len(report.Policies), len(desc.ExpectedPolicies))
		}
	}
	return nil
}

func normalizeInstallScope(rawScope, rawBotID string) (string, string, error) {
	scope := strings.TrimSpace(rawScope)
	botID := strings.TrimSpace(rawBotID)
	switch {
	case scope == "":
		return registry.ScopeAccount, botID, nil
	case scope == "bot":
		if botID == "" {
			return "", "", fmt.Errorf("%w: scope \"bot\" requires non-empty BotID", ports.ErrInvalidInput)
		}
		return registry.ScopeBotPrefix + botID, botID, nil
	case strings.HasPrefix(scope, registry.ScopeBotPrefix):
		scopedBot := strings.TrimSpace(strings.TrimPrefix(scope, registry.ScopeBotPrefix))
		if scopedBot == "" {
			return "", "", fmt.Errorf("%w: scope %q requires non-empty bot id", ports.ErrInvalidInput, scope)
		}
		if botID != "" && botID != scopedBot {
			return "", "", fmt.Errorf("%w: scope bot_id %q does not match request BotID %q", ports.ErrInvalidInput, scopedBot, botID)
		}
		return registry.ScopeBotPrefix + scopedBot, scopedBot, nil
	default:
		return scope, botID, nil
	}
}

func applyOptions(opts []Option) options {
	var cfg options
	for _, o := range opts {
		if o != nil {
			o(&cfg)
		}
	}
	return cfg
}

func emitLog(ctx context.Context, cfg options, pluginName, outcome string, err error) {
	if cfg.logger == nil {
		return
	}
	attrs := []any{
		slog.String("account_id", cfg.accountID),
		slog.String("bot_id", cfg.botID),
		slog.String("run_id", cfg.runID),
		slog.String("plugin", pluginName),
		slog.String("outcome", outcome),
	}
	if err != nil {
		attrs = append(attrs, slog.String("error_kind", classifyError(err)))
		cfg.logger.WarnContext(ctx, LogEvent, attrs...)
		return
	}
	cfg.logger.InfoContext(ctx, LogEvent, attrs...)
}

func classifyError(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ports.ErrNotFound):
		return "not_found"
	case errors.Is(err, ports.ErrInvalidInput):
		return "invalid_input"
	case errors.Is(err, ports.ErrConflict):
		return "conflict"
	default:
		return "internal"
	}
}

func hasFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

func hasDir(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

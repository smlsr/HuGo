package plugins

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/plugins/bundle"
	"github.com/hugo-ai/hugo/internal/plugins/install"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// ApplierBackend executes plugin install, update, and uninstall commands on a
// bot (hugod). Implementations may back directly onto hugod's local
// plugins_installed repository (RepoApplierBackend) or bridge through
// internal/plugins/install.Installer.
type ApplierBackend interface {
	ApplyInstall(ctx context.Context, cmd InstallPluginCommand) (mcpskills.PluginInstalled, error)
	ApplyUpdate(ctx context.Context, cmd UpdatePluginCommand) (mcpskills.PluginInstalled, error)
	ApplyUninstall(ctx context.Context, cmd UninstallPluginCommand) error
}

// ApplierOption configures bot-side plugin command appliers.
type ApplierOption func(*applierSet)

// WithApplierLogger sets the structured slog.Logger for plugin command appliers.
func WithApplierLogger(logger *slog.Logger) ApplierOption {
	return func(s *applierSet) {
		if logger != nil {
			s.logger = logger
		}
	}
}

type pluginCommandAck struct {
	Name       string `json:"name"`
	Version    string `json:"version,omitempty"`
	Digest     string `json:"digest,omitempty"`
	Deleted    bool   `json:"deleted,omitempty"`
	Idempotent bool   `json:"idempotent,omitempty"`
}

type cmdIdemKey struct {
	accountID string
	cmdType   string
	key       string
}

type cmdIdemEntry struct {
	payloadHash string
	result      ports.CommandResult
}

type applierSet struct {
	backend ApplierBackend
	logger  *slog.Logger

	mu        sync.RWMutex
	idemCache map[cmdIdemKey]cmdIdemEntry
}

// RegisterAppliers registers the plugin.install, plugin.update, and
// plugin.uninstall command appliers on appliers (ports.Appliers) so hugod can
// apply cloud-queued plugin config mutations durably and idempotently.
func RegisterAppliers(appliers ports.Appliers, backend ApplierBackend, opts ...ApplierOption) error {
	if appliers == nil {
		return fmt.Errorf("%w: appliers registry must not be nil", ports.ErrInvalidInput)
	}
	if backend == nil {
		return fmt.Errorf("%w: applier backend must not be nil", ports.ErrInvalidInput)
	}
	set := &applierSet{
		backend:   backend,
		logger:    slog.New(slog.DiscardHandler),
		idemCache: make(map[cmdIdemKey]cmdIdemEntry),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(set)
		}
	}

	regs := []struct {
		cmdType string
		fn      ports.CommandApplier
	}{
		{CmdPluginInstall, set.applyInstall},
		{CmdPluginUpdate, set.applyUpdate},
		{CmdPluginUninstall, set.applyUninstall},
	}
	for _, r := range regs {
		if err := appliers.Register(r.cmdType, r.fn); err != nil {
			return fmt.Errorf("plugins api: register applier %q: %w", r.cmdType, err)
		}
	}
	return nil
}

func (s *applierSet) applyInstall(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	ctx, acct, reject, ok := prepareCommandContext(ctx, cmd)
	if !ok {
		s.logApplier(ctx, slog.LevelWarn, acct, CmdPluginInstall, "", reject.Reason)
		return reject, nil
	}

	var payload InstallPluginCommand
	if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
		s.logApplier(ctx, slog.LevelWarn, acct, CmdPluginInstall, "", "invalid_payload")
		return rejectCommandResult("invalid_payload", nil), nil
	}
	if res, hit, conflict := s.checkIdempotency(acct, CmdPluginInstall, payload.IdempotencyKey, cmd.Payload); conflict {
		s.logApplier(ctx, slog.LevelWarn, acct, CmdPluginInstall, payload.Name, "idempotency_conflict")
		return rejectCommandResult("idempotency_conflict", nil), nil
	} else if hit {
		return res, nil
	}

	if err := validateInstallCommand(payload); err != nil {
		s.logApplier(ctx, slog.LevelWarn, acct, CmdPluginInstall, payload.Name, "invalid_input")
		return classifyApplierError(err)
	}

	installed, err := s.backend.ApplyInstall(ctx, payload)
	if err != nil {
		res, retryErr := classifyApplierError(err)
		if retryErr != nil {
			s.logApplier(ctx, slog.LevelError, acct, CmdPluginInstall, payload.Name, "transient_error")
			return ports.CommandResult{}, retryErr
		}
		s.logApplier(ctx, slog.LevelWarn, acct, CmdPluginInstall, payload.Name, res.Reason)
		return res, nil
	}

	res := okCommandResult(pluginCommandAck{
		Name:    installed.Name,
		Version: installed.Version,
		Digest:  installed.Digest,
	})
	s.recordIdempotency(acct, CmdPluginInstall, payload.IdempotencyKey, cmd.Payload, res)
	s.logApplier(ctx, slog.LevelInfo, acct, CmdPluginInstall, installed.Name, "ok")
	return res, nil
}

func (s *applierSet) applyUpdate(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	ctx, acct, reject, ok := prepareCommandContext(ctx, cmd)
	if !ok {
		s.logApplier(ctx, slog.LevelWarn, acct, CmdPluginUpdate, "", reject.Reason)
		return reject, nil
	}

	var payload UpdatePluginCommand
	if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
		s.logApplier(ctx, slog.LevelWarn, acct, CmdPluginUpdate, "", "invalid_payload")
		return rejectCommandResult("invalid_payload", nil), nil
	}
	if res, hit, conflict := s.checkIdempotency(acct, CmdPluginUpdate, payload.IdempotencyKey, cmd.Payload); conflict {
		s.logApplier(ctx, slog.LevelWarn, acct, CmdPluginUpdate, payload.Name, "idempotency_conflict")
		return rejectCommandResult("idempotency_conflict", nil), nil
	} else if hit {
		return res, nil
	}

	if err := validateUpdateCommand(payload); err != nil {
		s.logApplier(ctx, slog.LevelWarn, acct, CmdPluginUpdate, payload.Name, "invalid_input")
		return classifyApplierError(err)
	}

	updated, err := s.backend.ApplyUpdate(ctx, payload)
	if err != nil {
		res, retryErr := classifyApplierError(err)
		if retryErr != nil {
			s.logApplier(ctx, slog.LevelError, acct, CmdPluginUpdate, payload.Name, "transient_error")
			return ports.CommandResult{}, retryErr
		}
		s.logApplier(ctx, slog.LevelWarn, acct, CmdPluginUpdate, payload.Name, res.Reason)
		return res, nil
	}

	res := okCommandResult(pluginCommandAck{
		Name:    updated.Name,
		Version: updated.Version,
		Digest:  updated.Digest,
	})
	s.recordIdempotency(acct, CmdPluginUpdate, payload.IdempotencyKey, cmd.Payload, res)
	s.logApplier(ctx, slog.LevelInfo, acct, CmdPluginUpdate, updated.Name, "ok")
	return res, nil
}

func (s *applierSet) applyUninstall(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	ctx, acct, reject, ok := prepareCommandContext(ctx, cmd)
	if !ok {
		s.logApplier(ctx, slog.LevelWarn, acct, CmdPluginUninstall, "", reject.Reason)
		return reject, nil
	}

	var payload UninstallPluginCommand
	if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
		s.logApplier(ctx, slog.LevelWarn, acct, CmdPluginUninstall, "", "invalid_payload")
		return rejectCommandResult("invalid_payload", nil), nil
	}
	if strings.TrimSpace(payload.Name) == "" {
		s.logApplier(ctx, slog.LevelWarn, acct, CmdPluginUninstall, "", "invalid_payload")
		return rejectCommandResult("invalid_payload", nil), nil
	}
	if res, hit, conflict := s.checkIdempotency(acct, CmdPluginUninstall, payload.IdempotencyKey, cmd.Payload); conflict {
		s.logApplier(ctx, slog.LevelWarn, acct, CmdPluginUninstall, payload.Name, "idempotency_conflict")
		return rejectCommandResult("idempotency_conflict", nil), nil
	} else if hit {
		return res, nil
	}

	if err := s.backend.ApplyUninstall(ctx, payload); err != nil {
		res, retryErr := classifyApplierError(err)
		if retryErr != nil {
			s.logApplier(ctx, slog.LevelError, acct, CmdPluginUninstall, payload.Name, "transient_error")
			return ports.CommandResult{}, retryErr
		}
		s.logApplier(ctx, slog.LevelWarn, acct, CmdPluginUninstall, payload.Name, res.Reason)
		return res, nil
	}

	res := okCommandResult(pluginCommandAck{
		Name:    payload.Name,
		Deleted: true,
	})
	s.recordIdempotency(acct, CmdPluginUninstall, payload.IdempotencyKey, cmd.Payload, res)
	s.logApplier(ctx, slog.LevelInfo, acct, CmdPluginUninstall, payload.Name, "ok")
	return res, nil
}

func validateInstallCommand(cmd InstallPluginCommand) error {
	if err := bundle.ValidateName(cmd.Name); err != nil {
		return fmt.Errorf("%w: %v", ports.ErrInvalidInput, err)
	}
	if err := bundle.ValidateSemVer(cmd.Version); err != nil {
		return fmt.Errorf("%w: %v", ports.ErrInvalidInput, err)
	}
	if !canonicalDigestRE.MatchString(cmd.Digest) {
		return fmt.Errorf("%w: invalid digest format", ports.ErrInvalidInput)
	}
	if !cmd.SignatureOK {
		return install.ErrBadSignature
	}
	var consentMap map[string]any
	if err := json.Unmarshal(cmd.Consent, &consentMap); err != nil || consentMap == nil {
		return install.ErrConsentRequired
	}
	granted, _ := consentMap["granted"].(bool)
	if !granted {
		return install.ErrConsentRequired
	}
	if cd, ok := consentMap["digest"].(string); ok && cd != "" && cd != cmd.Digest {
		return install.ErrConsentRequired
	}
	return nil
}

func validateUpdateCommand(cmd UpdatePluginCommand) error {
	if err := bundle.ValidateName(cmd.Name); err != nil {
		return fmt.Errorf("%w: %v", ports.ErrInvalidInput, err)
	}
	if err := bundle.ValidateSemVer(cmd.Version); err != nil {
		return fmt.Errorf("%w: %v", ports.ErrInvalidInput, err)
	}
	if !canonicalDigestRE.MatchString(cmd.Digest) {
		return fmt.Errorf("%w: invalid digest format", ports.ErrInvalidInput)
	}
	if !cmd.SignatureOK {
		return install.ErrBadSignature
	}
	return nil
}

func prepareCommandContext(ctx context.Context, cmd ports.Command) (context.Context, string, ports.CommandResult, bool) {
	cmdAcct := strings.TrimSpace(cmd.AccountID)
	ctxAcct, hasCtxAcct := ports.AccountFromContext(ctx)
	if cmdAcct == "" {
		cmdAcct = strings.TrimSpace(ctxAcct)
	}
	if cmdAcct == "" {
		return ctx, "", rejectCommandResult("missing_account", nil), false
	}
	if hasCtxAcct && strings.TrimSpace(ctxAcct) != "" && strings.TrimSpace(ctxAcct) != cmdAcct {
		return ctx, "", rejectCommandResult("account_mismatch", nil), false
	}
	return ports.WithAccount(ctx, cmdAcct), cmdAcct, ports.CommandResult{}, true
}

func classifyApplierError(err error) (ports.CommandResult, error) {
	if code := install.ErrorCode(err); code != "" {
		return rejectCommandResult(code, nil), nil
	}
	switch {
	case errors.Is(err, ports.ErrInvalidInput):
		return rejectCommandResult("invalid_input", nil), nil
	case errors.Is(err, ports.ErrNotFound):
		return rejectCommandResult("not_found", nil), nil
	case errors.Is(err, ports.ErrConflict):
		return rejectCommandResult("conflict", nil), nil
	case errors.Is(err, ports.ErrMissingAccount):
		return rejectCommandResult("missing_account", nil), nil
	default:
		// Transient I/O or store failures bubble up so the runner retries with backoff.
		return ports.CommandResult{}, err
	}
}

func (s *applierSet) checkIdempotency(acct, cmdType, key string, rawPayload []byte) (ports.CommandResult, bool, bool) {
	key = strings.TrimSpace(key)
	if key == "" {
		return ports.CommandResult{}, false, false
	}
	hash := hashCommandPayload(rawPayload)
	s.mu.RLock()
	entry, ok := s.idemCache[cmdIdemKey{accountID: acct, cmdType: cmdType, key: key}]
	s.mu.RUnlock()
	if !ok {
		return ports.CommandResult{}, false, false
	}
	if entry.payloadHash != hash {
		return ports.CommandResult{}, false, true
	}
	res := entry.result
	var ack pluginCommandAck
	if len(res.Data) > 0 && json.Unmarshal(res.Data, &ack) == nil {
		ack.Idempotent = true
		if b, err := json.Marshal(ack); err == nil {
			res.Data = b
		}
	}
	return res, true, false
}

func (s *applierSet) recordIdempotency(acct, cmdType, key string, rawPayload []byte, res ports.CommandResult) {
	key = strings.TrimSpace(key)
	if key == "" {
		return
	}
	s.mu.Lock()
	s.idemCache[cmdIdemKey{accountID: acct, cmdType: cmdType, key: key}] = cmdIdemEntry{
		payloadHash: hashCommandPayload(rawPayload),
		result:      res,
	}
	s.mu.Unlock()
}

func (s *applierSet) logApplier(ctx context.Context, level slog.Level, acct, cmdType, pluginName, outcome string) {
	if s == nil || s.logger == nil {
		return
	}
	attrs := []slog.Attr{
		slog.String("account_id", acct),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("command_type", cmdType),
		slog.String("outcome", outcome),
	}
	if pluginName != "" {
		attrs = append(attrs, slog.String("plugin_name", pluginName))
	}
	s.logger.LogAttrs(ctx, level, LogEvent, attrs...)
}

func hashCommandPayload(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func okCommandResult(data any) ports.CommandResult {
	var raw json.RawMessage
	if data != nil {
		if b, err := json.Marshal(data); err == nil {
			raw = b
		}
	}
	return ports.CommandResult{Rejected: false, Data: raw}
}

func rejectCommandResult(reason string, data any) ports.CommandResult {
	var raw json.RawMessage
	if data != nil {
		if b, err := json.Marshal(data); err == nil {
			raw = b
		}
	}
	return ports.CommandResult{Rejected: true, Reason: reason, Data: raw}
}

// --- Concrete bot-side ApplierBackend backed by ports.PluginInstallRepo ---

// RepoApplierBackend implements ApplierBackend over hugod's local
// ports.PluginInstallRepo[mcpskills.PluginInstalled] and optional
// RevocationChecker.
type RepoApplierBackend struct {
	repo        ports.PluginInstallRepo[mcpskills.PluginInstalled]
	revocations RevocationChecker
	clock       ports.Clock
}

// NewRepoApplierBackend constructs a RepoApplierBackend over repo.
func NewRepoApplierBackend(repo ports.PluginInstallRepo[mcpskills.PluginInstalled], revocations RevocationChecker, clk ports.Clock) (*RepoApplierBackend, error) {
	if repo == nil {
		return nil, fmt.Errorf("%w: plugins repository must not be nil", ports.ErrInvalidInput)
	}
	if clk == nil {
		clk = ports.RealClock{}
	}
	return &RepoApplierBackend{
		repo:        repo,
		revocations: revocations,
		clock:       clk,
	}, nil
}

// ApplyInstall persists an installed plugin into hugod's local store after
// verifying revocation and non-existence.
func (b *RepoApplierBackend) ApplyInstall(ctx context.Context, cmd InstallPluginCommand) (mcpskills.PluginInstalled, error) {
	acct, err := requireTenantAccount(ctx)
	if err != nil {
		return mcpskills.PluginInstalled{}, err
	}
	if b.revocations != nil {
		info, err := b.revocations.CheckRevoked(ctx, cmd.Digest)
		if err != nil {
			return mcpskills.PluginInstalled{}, err
		}
		if info != nil {
			return mcpskills.PluginInstalled{}, install.ErrRevokedDigest
		}
	}
	if _, err := b.repo.Get(ctx, cmd.Name); err == nil {
		return mcpskills.PluginInstalled{}, install.ErrAlreadyInstalled
	} else if !errors.Is(err, ports.ErrNotFound) {
		return mcpskills.PluginInstalled{}, err
	}

	var pub *string
	if strings.TrimSpace(cmd.Publisher) != "" {
		p := strings.TrimSpace(cmd.Publisher)
		pub = &p
	}
	row := mcpskills.PluginInstalled{
		Name:        cmd.Name,
		AccountID:   acct,
		Version:     cmd.Version,
		Digest:      cmd.Digest,
		Publisher:   pub,
		SignatureOK: cmd.SignatureOK,
		Consent:     mcpskills.JSONRaw(cmd.Consent),
		InstalledAt: b.clock.Now().UTC(),
	}
	if err := b.repo.Put(ctx, row); err != nil {
		return mcpskills.PluginInstalled{}, err
	}
	return row, nil
}

// ApplyUpdate updates an installed plugin in hugod's local store, enforcing
// revocation checks and permission/script-escalation consent rules.
func (b *RepoApplierBackend) ApplyUpdate(ctx context.Context, cmd UpdatePluginCommand) (mcpskills.PluginInstalled, error) {
	acct, err := requireTenantAccount(ctx)
	if err != nil {
		return mcpskills.PluginInstalled{}, err
	}
	if b.revocations != nil {
		info, err := b.revocations.CheckRevoked(ctx, cmd.Digest)
		if err != nil {
			return mcpskills.PluginInstalled{}, err
		}
		if info != nil {
			return mcpskills.PluginInstalled{}, install.ErrRevokedDigest
		}
	}
	existing, err := b.repo.Get(ctx, cmd.Name)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return mcpskills.PluginInstalled{}, install.ErrNotInstalled
		}
		return mcpskills.PluginInstalled{}, err
	}

	prevPerms := extractPermissionsFromConsent(json.RawMessage(existing.Consent))
	nextPerms := extractPermissionsFromConsent(cmd.Permissions)
	if len(cmd.Permissions) == 0 && len(cmd.Consent) > 0 {
		nextPerms = extractPermissionsFromConsent(cmd.Consent)
	}
	if permissionsExpanded(prevPerms, nextPerms) {
		var consentMap map[string]any
		if err := json.Unmarshal(cmd.Consent, &consentMap); err != nil || consentMap == nil {
			return mcpskills.PluginInstalled{}, install.ErrPermissionEscalation
		}
		granted, _ := consentMap["granted"].(bool)
		cd, _ := consentMap["digest"].(string)
		if !granted || cd != cmd.Digest {
			return mcpskills.PluginInstalled{}, install.ErrPermissionEscalation
		}
	}

	pub := existing.Publisher
	if strings.TrimSpace(cmd.Publisher) != "" {
		p := strings.TrimSpace(cmd.Publisher)
		pub = &p
	}
	consent := existing.Consent
	if len(cmd.Consent) > 0 {
		consent = mcpskills.JSONRaw(cmd.Consent)
	}
	row := mcpskills.PluginInstalled{
		Name:        existing.Name,
		AccountID:   acct,
		Version:     cmd.Version,
		Digest:      cmd.Digest,
		Publisher:   pub,
		SignatureOK: cmd.SignatureOK,
		Consent:     consent,
		InstalledAt: b.clock.Now().UTC(),
	}
	if err := b.repo.Put(ctx, row); err != nil {
		return mcpskills.PluginInstalled{}, err
	}
	return row, nil
}

// ApplyUninstall removes an installed plugin from hugod's local store.
func (b *RepoApplierBackend) ApplyUninstall(ctx context.Context, cmd UninstallPluginCommand) error {
	if _, err := requireTenantAccount(ctx); err != nil {
		return err
	}
	if _, err := b.repo.Get(ctx, cmd.Name); err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return install.ErrNotInstalled
		}
		return err
	}
	return b.repo.Delete(ctx, cmd.Name)
}

// --- Local hugod HTTP handlers for the same 5 plugin operations ---

// LocalConfig configures the local hugod plugins API server.
type LocalConfig struct {
	Repo        ports.PluginInstallRepo[mcpskills.PluginInstalled]
	Tx          ports.Tx
	Idempotency ports.Repo[httpx.IdempotencyRecord]
	Bus         ports.Bus
	Revocations RevocationChecker
	Policy      ports.Policy
	Clock       ports.Clock
	Logger      *slog.Logger
}

// NewLocalHandler constructs a *Handler wired for hugod's local HTTP API over
// the same 5 OpenAPI operations (listInstalledPlugins, installPlugin,
// getInstalledPlugin, updatePlugin, uninstallPlugin).
func NewLocalHandler(cfg LocalConfig) (*Handler, error) {
	return NewHandler(Config{
		Repo:        cfg.Repo,
		Tx:          cfg.Tx,
		Idempotency: cfg.Idempotency,
		Bus:         cfg.Bus,
		Revocations: cfg.Revocations,
		Policy:      cfg.Policy,
		Clock:       cfg.Clock,
		Logger:      cfg.Logger,
	})
}

// WrapLocalServer composes a local hugod plugins Handler onto base so hugod
// serves all 5 plugin operations identically to hugo-cloud.
func WrapLocalServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	return WrapServer(base, h)
}

// LocalOperationKeys returns the 5 OpenAPI operation keys implemented by the
// plugins API handler for both hugo-cloud and hugod.
func LocalOperationKeys() []gen.OperationKey {
	return []gen.OperationKey{
		{Method: http.MethodGet, Path: "/api/v1/plugins"},
		{Method: http.MethodPost, Path: "/api/v1/plugins/install"},
		{Method: http.MethodGet, Path: "/api/v1/plugins/{name}"},
		{Method: http.MethodPost, Path: "/api/v1/plugins/{name}/update"},
		{Method: http.MethodDelete, Path: "/api/v1/plugins/{name}"},
	}
}

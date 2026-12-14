// Package plugins implements the 5 OpenAPI operations for installed plugins
// (`listInstalledPlugins`, `installPlugin`, `getInstalledPlugin`,
// `updatePlugin`, `uninstallPlugin`) on hugo-cloud, together with bot-side
// command appliers and local hugod handlers (ticket API-PLUGINS).
package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/plugins/bundle"
	"github.com/hugo-ai/hugo/internal/plugins/install"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	permstore "github.com/hugo-ai/hugo/internal/store/teampermissions"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured log event name for API-PLUGINS.
	LogEvent = "api.api_plugins"

	// Remote command types enqueued by cloud plugin write operations and
	// handled by bot-side command appliers (DOMAIN-FLOWS.md F4).
	CmdPluginInstall   = "plugin.install"
	CmdPluginUpdate    = "plugin.update"
	CmdPluginUninstall = "plugin.uninstall"

	// HeaderDeviceID optionally specifies the target bot device ULID on plugin
	// mutation requests (notably DELETE /api/v1/plugins/{name}, which has no body).
	HeaderDeviceID = "X-Hugo-Device-Id"

	// HeaderCommandID carries the enqueued durable command ID when a mutation
	// queues a cloud-to-bot sync command.
	HeaderCommandID = "X-Hugo-Command-Id"

	maxPublisherLen = 128
	maxDeviceIDLen  = 26
	maxSourceURLLen = 2048
)

var canonicalDigestRE = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// RevocationChecker checks whether a canonical plugin bundle digest has been
// revoked in the registry or local revocation cache.
type RevocationChecker = install.RevocationChecker

// InstallPluginCommand is the JSON payload for CmdPluginInstall.
type InstallPluginCommand struct {
	IdempotencyKey string          `json:"idempotency_key,omitempty"`
	Name           string          `json:"name"`
	Version        string          `json:"version"`
	Digest         string          `json:"digest"`
	Publisher      string          `json:"publisher,omitempty"`
	SignatureOK    bool            `json:"signature_ok"`
	Consent        json.RawMessage `json:"consent"`
	SourceURL      string          `json:"source_url,omitempty"`
}

// UpdatePluginCommand is the JSON payload for CmdPluginUpdate.
type UpdatePluginCommand struct {
	IdempotencyKey string          `json:"idempotency_key,omitempty"`
	Name           string          `json:"name"`
	Version        string          `json:"version"`
	Digest         string          `json:"digest"`
	Publisher      string          `json:"publisher,omitempty"`
	SignatureOK    bool            `json:"signature_ok"`
	Consent        json.RawMessage `json:"consent"`
	Permissions    json.RawMessage `json:"permissions,omitempty"`
	SourceURL      string          `json:"source_url,omitempty"`
}

// UninstallPluginCommand is the JSON payload for CmdPluginUninstall.
type UninstallPluginCommand struct {
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	Name           string `json:"name"`
}

// Config configures a plugins API Handler using pkg/ports interfaces.
type Config struct {
	// Repo is the required tenant-scoped plugins_installed repository.
	Repo ports.PluginInstallRepo[mcpskills.PluginInstalled]

	// Tx optionally wraps cloud state writes and command enqueues in one transaction.
	Tx ports.Tx

	// Commands optionally enqueues durable cloud-to-bot commands when a target
	// device_id is supplied on install, update, or uninstall mutations.
	Commands ports.Commands

	// Forwarder optionally forwards device-targeted requests when configured.
	Forwarder ports.Forwarder

	// Idempotency optionally backs Idempotency-Key deduplication on mutations.
	Idempotency ports.Repo[httpx.IdempotencyRecord]

	// Bus optionally publishes canonical plugin.installed / config.changed events.
	Bus ports.Bus

	// Revocations optionally rejects installation or update of revoked digests.
	Revocations RevocationChecker

	// Policy optionally evaluates policy.Decide prior to mutating state.
	Policy ports.Policy

	// Clock controls timestamps. Defaults to ports.RealClock{}.
	Clock ports.Clock

	// Logger receives structured api.api_plugins telemetry logs.
	Logger *slog.Logger

	// TeamPermissions optionally resolves the CR-036 Team Permissions store for fail-closed checks.
	TeamPermissions func() *permstore.Store
}

// Handler implements the 5 OpenAPI plugin operations (`listInstalledPlugins`,
// `installPlugin`, `getInstalledPlugin`, `updatePlugin`, `uninstallPlugin`)
// using generated OpenAPI types (`api/gen`) and `pkg/ports` interfaces.
type Handler struct {
	repo            ports.PluginInstallRepo[mcpskills.PluginInstalled]
	tx              ports.Tx
	commands        ports.Commands
	forwarder       ports.Forwarder
	idempotency     *httpx.IdempotencyMiddleware
	bus             ports.Bus
	revocations     RevocationChecker
	policy          ports.Policy
	clock           ports.Clock
	logger          *slog.Logger
	teamPermissions func() *permstore.Store
}

// NewHandler constructs a plugins API Handler from cfg.
func NewHandler(cfg Config) (*Handler, error) {
	if cfg.Repo == nil {
		return nil, fmt.Errorf("%w: plugins repository must not be nil", ports.ErrInvalidInput)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	var idem *httpx.IdempotencyMiddleware
	if cfg.Idempotency != nil {
		idem = httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
			Repo:  cfg.Idempotency,
			Clock: clk,
		})
	}
	return &Handler{
		repo:            cfg.Repo,
		tx:              cfg.Tx,
		commands:        cfg.Commands,
		forwarder:       cfg.Forwarder,
		idempotency:     idem,
		bus:             cfg.Bus,
		revocations:     cfg.Revocations,
		policy:          cfg.Policy,
		clock:           clk,
		logger:          logger,
		teamPermissions: cfg.TeamPermissions,
	}, nil
}

// --- HTTP (gen.ServerInterface) handlers ---

// ListInstalledPlugins handles `GET /api/v1/plugins`.
func (h *Handler) ListInstalledPlugins(w http.ResponseWriter, r *http.Request, _ gen.ListInstalledPluginsParams) {
	ctx := r.Context()
	acct, err := requireTenantAccount(ctx)
	if err != nil {
		h.logEvent(ctx, slog.LevelWarn, "", "", "listInstalledPlugins", "", "", "missing_account")
		httpx.FromError(w, r, err)
		return
	}

	pageParams, err := httpx.ParsePageParams(r)
	if err != nil {
		h.logEvent(ctx, slog.LevelWarn, acct, "", "listInstalledPlugins", "", "", "invalid_page_params")
		httpx.FromError(w, r, err)
		return
	}

	page, err := h.repo.List(ctx, pageParams.ListOpts(nil))
	if err != nil {
		h.logEvent(ctx, slog.LevelError, acct, "", "listInstalledPlugins", "", "", "repo_error")
		httpx.FromError(w, r, err)
		return
	}

	items := make([]gen.PluginInstall, 0, len(page.Items))
	for _, row := range page.Items {
		items = append(items, toAPIPluginInstall(row))
	}

	resp := struct {
		Items      []gen.PluginInstall `json:"items"`
		NextCursor *string             `json:"next_cursor,omitempty"`
	}{
		Items: items,
	}
	if page.NextCursor != "" {
		nc := page.NextCursor
		resp.NextCursor = &nc
		httpx.WriteNextLink(w, r, nc)
	}

	buildinfo.WriteHealthHeader(w)
	h.logEvent(ctx, slog.LevelInfo, acct, "", "listInstalledPlugins", "", "", "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

// InstallPlugin handles `POST /api/v1/plugins/install`.
func (h *Handler) InstallPlugin(w http.ResponseWriter, r *http.Request, params gen.InstallPluginParams) {
	h.withIdempotency(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.handleInstallPlugin(w, r, params)
	})).ServeHTTP(w, r)
}

func (h *Handler) handleInstallPlugin(w http.ResponseWriter, r *http.Request, params gen.InstallPluginParams) {
	ctx := r.Context()
	acct, err := requireTenantAccount(ctx)
	if err != nil {
		h.logEvent(ctx, slog.LevelWarn, "", "", "installPlugin", "", "", "missing_account")
		httpx.FromError(w, r, err)
		return
	}

	bodyMap, err := decodeJSONObjectBody(r)
	if err != nil {
		h.logEvent(ctx, slog.LevelWarn, acct, "", "installPlugin", "", "", "invalid_body")
		httpx.FromError(w, r, err)
		return
	}

	req, err := parseInstallRequest(bodyMap, strings.TrimSpace(r.Header.Get(HeaderDeviceID)))
	if err != nil {
		h.logEvent(ctx, slog.LevelInfo, acct, "", "installPlugin", req.Name, req.DeviceID, "validation_failed")
		httpx.FromError(w, r, err)
		return
	}

	idemKey := extractIdempotencyKey(params.IdempotencyKey, r)
	saved, cmdID, err := h.executeInstall(ctx, acct, req, idemKey)
	if err != nil {
		h.logEvent(ctx, logLevelForErr(err), acct, "", "installPlugin", req.Name, req.DeviceID, outcomeForErr(err))
		httpx.FromError(w, r, err)
		return
	}

	buildinfo.WriteHealthHeader(w)
	if cmdID != "" {
		w.Header().Set(HeaderCommandID, cmdID)
	}
	h.logEvent(ctx, slog.LevelInfo, acct, "", "installPlugin", saved.Name, req.DeviceID, "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, toAPIPluginInstall(saved))
}

// GetInstalledPlugin handles `GET /api/v1/plugins/{name}`.
func (h *Handler) GetInstalledPlugin(w http.ResponseWriter, r *http.Request, name string) {
	ctx := r.Context()
	acct, err := requireTenantAccount(ctx)
	if err != nil {
		h.logEvent(ctx, slog.LevelWarn, "", "", "getInstalledPlugin", "", "", "missing_account")
		httpx.FromError(w, r, err)
		return
	}

	row, err := h.repo.Get(ctx, name)
	if err != nil {
		h.logEvent(ctx, logLevelForErr(err), acct, "", "getInstalledPlugin", name, "", outcomeForErr(err))
		httpx.FromError(w, r, err)
		return
	}

	buildinfo.WriteHealthHeader(w)
	h.logEvent(ctx, slog.LevelInfo, acct, "", "getInstalledPlugin", row.Name, "", "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, toAPIPluginInstall(row))
}

// UpdatePlugin handles `POST /api/v1/plugins/{name}/update`.
func (h *Handler) UpdatePlugin(w http.ResponseWriter, r *http.Request, name string, params gen.UpdatePluginParams) {
	h.withIdempotency(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.handleUpdatePlugin(w, r, name, params)
	})).ServeHTTP(w, r)
}

func (h *Handler) handleUpdatePlugin(w http.ResponseWriter, r *http.Request, name string, params gen.UpdatePluginParams) {
	ctx := r.Context()
	acct, err := requireTenantAccount(ctx)
	if err != nil {
		h.logEvent(ctx, slog.LevelWarn, "", "", "updatePlugin", "", "", "missing_account")
		httpx.FromError(w, r, err)
		return
	}

	bodyMap, err := decodeJSONObjectBody(r)
	if err != nil {
		h.logEvent(ctx, slog.LevelWarn, acct, "", "updatePlugin", name, "", "invalid_body")
		httpx.FromError(w, r, err)
		return
	}

	req, err := parseUpdateRequest(name, bodyMap, strings.TrimSpace(r.Header.Get(HeaderDeviceID)))
	if err != nil {
		h.logEvent(ctx, slog.LevelInfo, acct, "", "updatePlugin", name, req.DeviceID, "validation_failed")
		httpx.FromError(w, r, err)
		return
	}

	idemKey := extractIdempotencyKey(params.IdempotencyKey, r)
	saved, cmdID, err := h.executeUpdate(ctx, acct, req, idemKey)
	if err != nil {
		h.logEvent(ctx, logLevelForErr(err), acct, "", "updatePlugin", name, req.DeviceID, outcomeForErr(err))
		httpx.FromError(w, r, err)
		return
	}

	buildinfo.WriteHealthHeader(w)
	if cmdID != "" {
		w.Header().Set(HeaderCommandID, cmdID)
	}
	h.logEvent(ctx, slog.LevelInfo, acct, "", "updatePlugin", saved.Name, req.DeviceID, "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, toAPIPluginInstall(saved))
}

// UninstallPlugin handles `DELETE /api/v1/plugins/{name}`.
func (h *Handler) UninstallPlugin(w http.ResponseWriter, r *http.Request, name string, params gen.UninstallPluginParams) {
	h.withIdempotency(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.handleUninstallPlugin(w, r, name, params)
	})).ServeHTTP(w, r)
}

func (h *Handler) handleUninstallPlugin(w http.ResponseWriter, r *http.Request, name string, params gen.UninstallPluginParams) {
	ctx := r.Context()
	acct, err := requireTenantAccount(ctx)
	if err != nil {
		h.logEvent(ctx, slog.LevelWarn, "", "", "uninstallPlugin", "", "", "missing_account")
		httpx.FromError(w, r, err)
		return
	}

	deviceID := strings.TrimSpace(r.Header.Get(HeaderDeviceID))
	if deviceID != "" {
		if err := validateDeviceID("/"+HeaderDeviceID, deviceID); err != nil {
			h.logEvent(ctx, slog.LevelInfo, acct, "", "uninstallPlugin", name, "", "validation_failed")
			httpx.FromError(w, r, err)
			return
		}
	}

	idemKey := extractIdempotencyKey(params.IdempotencyKey, r)
	cmdID, err := h.executeUninstall(ctx, acct, name, deviceID, idemKey)
	if err != nil {
		h.logEvent(ctx, logLevelForErr(err), acct, "", "uninstallPlugin", name, deviceID, outcomeForErr(err))
		httpx.FromError(w, r, err)
		return
	}

	buildinfo.WriteHealthHeader(w)
	if cmdID != "" {
		w.Header().Set(HeaderCommandID, cmdID)
	}
	h.logEvent(ctx, slog.LevelInfo, acct, "", "uninstallPlugin", name, deviceID, "ok")
	w.WriteHeader(http.StatusNoContent)
}

// --- Strict-server (gen.StrictServerInterface) methods ---

// StrictListInstalledPlugins implements the generated strict-server signature
// for `listInstalledPlugins`.
func (h *Handler) StrictListInstalledPlugins(ctx context.Context, request gen.ListInstalledPluginsRequestObject) (gen.ListInstalledPluginsResponseObject, error) {
	acct, err := requireTenantAccount(ctx)
	if err != nil {
		return nil, err
	}
	opts := ports.ListOpts{Limit: ports.DefaultPageLimit}
	if request.Params.Cursor != nil && *request.Params.Cursor != "" {
		if err := httpx.ValidateCursor(*request.Params.Cursor); err != nil {
			return nil, err
		}
		opts.Cursor = *request.Params.Cursor
	}
	if request.Params.Limit != nil {
		if *request.Params.Limit < 1 {
			return nil, httpx.ErrInvalidLimit
		}
		opts.Limit = httpx.NormalizeLimit(*request.Params.Limit)
	}

	page, err := h.repo.List(ctx, opts)
	if err != nil {
		return nil, err
	}
	items := make([]gen.PluginInstall, 0, len(page.Items))
	for _, row := range page.Items {
		items = append(items, toAPIPluginInstall(row))
	}
	ver := buildinfo.FullVersion()
	var resp gen.ListInstalledPlugins200JSONResponse
	resp.Body.Items = items
	if page.NextCursor != "" {
		nc := page.NextCursor
		resp.Body.NextCursor = &nc
	}
	resp.Headers.XHugoVersion = &ver
	h.logEvent(ctx, slog.LevelInfo, acct, "", "listInstalledPlugins", "", "", "ok")
	return resp, nil
}

// StrictInstallPlugin implements the generated strict-server signature for `installPlugin`.
func (h *Handler) StrictInstallPlugin(ctx context.Context, request gen.InstallPluginRequestObject) (gen.InstallPluginResponseObject, error) {
	acct, err := requireTenantAccount(ctx)
	if err != nil {
		return nil, err
	}
	if request.Body == nil {
		return nil, &httpx.FieldError{Field: "", Message: "request body is required"}
	}
	req, err := parseInstallRequest(map[string]any(*request.Body), "")
	if err != nil {
		return nil, err
	}
	idemKey := ""
	if request.Params.IdempotencyKey != nil {
		idemKey = strings.TrimSpace(*request.Params.IdempotencyKey)
	}
	saved, _, err := h.executeInstall(ctx, acct, req, idemKey)
	if err != nil {
		return nil, err
	}
	ver := buildinfo.FullVersion()
	h.logEvent(ctx, slog.LevelInfo, acct, "", "installPlugin", saved.Name, req.DeviceID, "ok")
	return gen.InstallPlugin200JSONResponse{
		Body:    toAPIPluginInstall(saved),
		Headers: gen.InstallPlugin200ResponseHeaders{XHugoVersion: &ver},
	}, nil
}

// StrictGetInstalledPlugin implements the generated strict-server signature for `getInstalledPlugin`.
func (h *Handler) StrictGetInstalledPlugin(ctx context.Context, request gen.GetInstalledPluginRequestObject) (gen.GetInstalledPluginResponseObject, error) {
	acct, err := requireTenantAccount(ctx)
	if err != nil {
		return nil, err
	}
	row, err := h.repo.Get(ctx, request.Name)
	if err != nil {
		return nil, err
	}
	ver := buildinfo.FullVersion()
	h.logEvent(ctx, slog.LevelInfo, acct, "", "getInstalledPlugin", row.Name, "", "ok")
	return gen.GetInstalledPlugin200JSONResponse{
		Body:    toAPIPluginInstall(row),
		Headers: gen.GetInstalledPlugin200ResponseHeaders{XHugoVersion: &ver},
	}, nil
}

// StrictUpdatePlugin implements the generated strict-server signature for `updatePlugin`.
func (h *Handler) StrictUpdatePlugin(ctx context.Context, request gen.UpdatePluginRequestObject) (gen.UpdatePluginResponseObject, error) {
	acct, err := requireTenantAccount(ctx)
	if err != nil {
		return nil, err
	}
	if request.Body == nil {
		return nil, &httpx.FieldError{Field: "", Message: "request body is required"}
	}
	req, err := parseUpdateRequest(request.Name, map[string]any(*request.Body), "")
	if err != nil {
		return nil, err
	}
	idemKey := ""
	if request.Params.IdempotencyKey != nil {
		idemKey = strings.TrimSpace(*request.Params.IdempotencyKey)
	}
	saved, _, err := h.executeUpdate(ctx, acct, req, idemKey)
	if err != nil {
		return nil, err
	}
	ver := buildinfo.FullVersion()
	h.logEvent(ctx, slog.LevelInfo, acct, "", "updatePlugin", saved.Name, req.DeviceID, "ok")
	return gen.UpdatePlugin200JSONResponse{
		Body:    toAPIPluginInstall(saved),
		Headers: gen.UpdatePlugin200ResponseHeaders{XHugoVersion: &ver},
	}, nil
}

// StrictUninstallPlugin implements the generated strict-server signature for `uninstallPlugin`.
func (h *Handler) StrictUninstallPlugin(ctx context.Context, request gen.UninstallPluginRequestObject) (gen.UninstallPluginResponseObject, error) {
	acct, err := requireTenantAccount(ctx)
	if err != nil {
		return nil, err
	}
	idemKey := ""
	if request.Params.IdempotencyKey != nil {
		idemKey = strings.TrimSpace(*request.Params.IdempotencyKey)
	}
	if _, err := h.executeUninstall(ctx, acct, request.Name, "", idemKey); err != nil {
		return nil, err
	}
	h.logEvent(ctx, slog.LevelInfo, acct, "", "uninstallPlugin", request.Name, "", "ok")
	return gen.UninstallPlugin204Response{}, nil
}

// --- Core mutation execution (shared across cloud HTTP + strict handlers) ---

type parsedInstallRequest struct {
	Name        string
	Version     string
	Digest      string
	Publisher   string
	SignatureOK bool
	Consent     json.RawMessage
	DeviceID    string
	SourceURL   string
}

type parsedUpdateRequest struct {
	Name           string
	Version        string
	Digest         string
	Publisher      *string
	SignatureOK    bool
	HasConsent     bool
	Consent        json.RawMessage
	HasPermissions bool
	PermissionsRaw json.RawMessage
	Permissions    permissionSnapshot
	ConsentPerms   permissionSnapshot
	ConsentGranted bool
	ConsentDigest  string
	DeviceID       string
	SourceURL      string
}

type permissionSnapshot struct {
	Sites        []string
	ActionKinds  []string
	StdioServers []string
	Secrets      []string
	SkillScripts map[string]string // "<skill>/<script>" -> lowercase sha256
}

// checkTeamPluginAllowed enforces CR-036 Team Permissions for both HTTP and strict
// plugin install/update paths, including pinned_version verification on Team-approved plugins.
func (h *Handler) checkTeamPluginAllowed(ctx context.Context, acct, pluginName, requestedVersion string) error {
	if h == nil || h.teamPermissions == nil {
		return nil
	}
	st := h.teamPermissions()
	if st == nil {
		return nil
	}
	eff, pErr := st.EffectivePolicy(ctx, acct)
	if pErr != nil {
		return httpx.Problem{
			Type:   httpx.DefaultProblemType,
			Title:  http.StatusText(http.StatusInternalServerError),
			Status: http.StatusInternalServerError,
			Code:   httpx.CodeInternal,
			Detail: "failed to evaluate team permissions policy",
		}
	}
	if !eff.Enforced || eff.AllowPersonalPlugins {
		return nil
	}
	teamPlugins, tpErr := st.ListTeamSharedPlugins(ctx, acct, true)
	if tpErr != nil {
		return httpx.Problem{
			Type:   httpx.DefaultProblemType,
			Title:  http.StatusText(http.StatusInternalServerError),
			Status: http.StatusInternalServerError,
			Code:   httpx.CodeInternal,
			Detail: "failed to evaluate team shared plugins",
		}
	}
	targetName := strings.TrimSpace(pluginName)
	targetVer := strings.TrimPrefix(strings.TrimSpace(requestedVersion), "v")
	for _, tp := range teamPlugins {
		if !strings.EqualFold(tp.PluginName, targetName) {
			continue
		}
		pinned := strings.TrimPrefix(strings.TrimSpace(tp.PinnedVersion), "v")
		if pinned != "" && targetVer != pinned {
			return httpx.Problem{
				Type:   httpx.DefaultProblemType,
				Title:  http.StatusText(http.StatusForbidden),
				Status: http.StatusForbidden,
				Code:   permstore.CodePersonalPluginsDisabled,
				Detail: fmt.Sprintf("plugin %q must match Team pinned version %s", targetName, tp.PinnedVersion),
			}
		}
		return nil
	}
	return httpx.Problem{
		Type:   httpx.DefaultProblemType,
		Title:  http.StatusText(http.StatusForbidden),
		Status: http.StatusForbidden,
		Code:   permstore.CodePersonalPluginsDisabled,
		Detail: "personal plugins are disabled by Team Permissions",
	}
}

func (h *Handler) executeInstall(ctx context.Context, acct string, req parsedInstallRequest, idemKey string) (mcpskills.PluginInstalled, string, error) {
	if err := h.checkTeamPluginAllowed(ctx, acct, req.Name, req.Version); err != nil {
		return mcpskills.PluginInstalled{}, "", err
	}
	if err := h.checkPolicy(ctx, acct, "plugin.install", req.Name); err != nil {
		return mcpskills.PluginInstalled{}, "", err
	}

	if h.revocations != nil {
		info, err := h.revocations.CheckRevoked(ctx, req.Digest)
		if err != nil {
			return mcpskills.PluginInstalled{}, "", err
		}
		if info != nil {
			return mcpskills.PluginInstalled{}, "", httpx.Problem{
				Type:   httpx.DefaultProblemType,
				Title:  http.StatusText(http.StatusConflict),
				Status: http.StatusConflict,
				Code:   install.CodeRevokedDigest,
				Detail: "plugin digest has been revoked",
			}
		}
	}

	var saved mcpskills.PluginInstalled
	var cmdID string

	run := func(txCtx context.Context) error {
		if _, err := h.repo.Get(txCtx, req.Name); err == nil {
			return httpx.Problem{
				Type:   httpx.DefaultProblemType,
				Title:  http.StatusText(http.StatusConflict),
				Status: http.StatusConflict,
				Code:   install.CodeAlreadyInstalled,
				Detail: fmt.Sprintf("plugin %q is already installed", req.Name),
			}
		} else if !errors.Is(err, ports.ErrNotFound) {
			return err
		}

		var pub *string
		if req.Publisher != "" {
			p := req.Publisher
			pub = &p
		}

		row := mcpskills.PluginInstalled{
			Name:        req.Name,
			AccountID:   acct,
			Version:     req.Version,
			Digest:      req.Digest,
			Publisher:   pub,
			SignatureOK: req.SignatureOK,
			Consent:     mcpskills.JSONRaw(req.Consent),
			InstalledAt: h.clock.Now().UTC(),
		}
		if err := h.repo.Put(txCtx, row); err != nil {
			return err
		}
		saved = row

		if req.DeviceID != "" {
			if h.commands == nil {
				return ports.ErrBotOffline
			}
			payload, err := json.Marshal(InstallPluginCommand{
				IdempotencyKey: idemKey,
				Name:           row.Name,
				Version:        row.Version,
				Digest:         row.Digest,
				Publisher:      req.Publisher,
				SignatureOK:    row.SignatureOK,
				Consent:        req.Consent,
				SourceURL:      req.SourceURL,
			})
			if err != nil {
				return err
			}
			cmd, err := h.commands.Enqueue(txCtx, req.DeviceID, CmdPluginInstall, payload)
			if err != nil {
				return err
			}
			cmdID = fmt.Sprintf("%s:%d", cmd.DeviceID, cmd.CSeq)
		}
		return nil
	}

	if h.tx != nil {
		if err := h.tx.InTx(ctx, run); err != nil {
			return mcpskills.PluginInstalled{}, "", err
		}
	} else if err := run(ctx); err != nil {
		return mcpskills.PluginInstalled{}, "", err
	}

	h.publishPluginEvent(ctx, acct, "plugin.installed", saved)
	return saved, cmdID, nil
}

func (h *Handler) executeUpdate(ctx context.Context, acct string, req parsedUpdateRequest, idemKey string) (mcpskills.PluginInstalled, string, error) {
	if err := h.checkTeamPluginAllowed(ctx, acct, req.Name, req.Version); err != nil {
		return mcpskills.PluginInstalled{}, "", err
	}
	if err := h.checkPolicy(ctx, acct, "plugin.update", req.Name); err != nil {
		return mcpskills.PluginInstalled{}, "", err
	}

	if h.revocations != nil {
		info, err := h.revocations.CheckRevoked(ctx, req.Digest)
		if err != nil {
			return mcpskills.PluginInstalled{}, "", err
		}
		if info != nil {
			return mcpskills.PluginInstalled{}, "", httpx.Problem{
				Type:   httpx.DefaultProblemType,
				Title:  http.StatusText(http.StatusConflict),
				Status: http.StatusConflict,
				Code:   install.CodeRevokedDigest,
				Detail: "plugin digest has been revoked",
			}
		}
	}

	var saved mcpskills.PluginInstalled
	var cmdID string

	run := func(txCtx context.Context) error {
		existing, err := h.repo.Get(txCtx, req.Name)
		if err != nil {
			return err
		}

		// Detect permission or skill-script digest escalation against the
		// previously recorded consent (EXTENSIONS.md / PLG-INSTALL).
		prevPerms := extractPermissionsFromConsent(json.RawMessage(existing.Consent))
		nextPerms := req.Permissions
		if !req.HasPermissions && req.HasConsent {
			nextPerms = req.ConsentPerms
		}
		if req.HasPermissions || req.HasConsent {
			if permissionsExpanded(prevPerms, nextPerms) {
				if !req.HasConsent || !req.ConsentGranted {
					return &httpx.FieldError{
						Field:   "/consent",
						Message: "plugin update expands permissions or changes skill script digests and requires fresh human consent",
					}
				}
				if req.ConsentDigest != "" && req.ConsentDigest != req.Digest {
					return &httpx.FieldError{
						Field:   "/consent/digest",
						Message: "consent digest must match the updated plugin digest",
					}
				}
				if req.ConsentDigest == "" {
					return &httpx.FieldError{
						Field:   "/consent/digest",
						Message: "fresh consent must bind to the updated plugin digest when permissions expand",
					}
				}
			}
		}

		pub := existing.Publisher
		if req.Publisher != nil {
			if *req.Publisher == "" {
				pub = nil
			} else {
				p := *req.Publisher
				pub = &p
			}
		}
		consentRaw := existing.Consent
		if req.HasConsent {
			consentRaw = mcpskills.JSONRaw(req.Consent)
		}

		row := mcpskills.PluginInstalled{
			Name:        existing.Name,
			AccountID:   acct,
			Version:     req.Version,
			Digest:      req.Digest,
			Publisher:   pub,
			SignatureOK: req.SignatureOK,
			Consent:     consentRaw,
			InstalledAt: h.clock.Now().UTC(),
		}
		if err := h.repo.Put(txCtx, row); err != nil {
			return err
		}
		saved = row

		if req.DeviceID != "" {
			if h.commands == nil {
				return ports.ErrBotOffline
			}
			pubStr := ""
			if row.Publisher != nil {
				pubStr = *row.Publisher
			}
			payload, err := json.Marshal(UpdatePluginCommand{
				IdempotencyKey: idemKey,
				Name:           row.Name,
				Version:        row.Version,
				Digest:         row.Digest,
				Publisher:      pubStr,
				SignatureOK:    row.SignatureOK,
				Consent:        json.RawMessage(row.Consent),
				Permissions:    req.PermissionsRaw,
				SourceURL:      req.SourceURL,
			})
			if err != nil {
				return err
			}
			cmd, err := h.commands.Enqueue(txCtx, req.DeviceID, CmdPluginUpdate, payload)
			if err != nil {
				return err
			}
			cmdID = fmt.Sprintf("%s:%d", cmd.DeviceID, cmd.CSeq)
		}
		return nil
	}

	if h.tx != nil {
		if err := h.tx.InTx(ctx, run); err != nil {
			return mcpskills.PluginInstalled{}, "", err
		}
	} else if err := run(ctx); err != nil {
		return mcpskills.PluginInstalled{}, "", err
	}

	h.publishPluginEvent(ctx, acct, "config.changed", saved)
	return saved, cmdID, nil
}

func (h *Handler) executeUninstall(ctx context.Context, acct, name, deviceID, idemKey string) (string, error) {
	if err := h.checkPolicy(ctx, acct, "plugin.uninstall", name); err != nil {
		return "", err
	}

	var cmdID string
	run := func(txCtx context.Context) error {
		if _, err := h.repo.Get(txCtx, name); err != nil {
			return err
		}
		if err := h.repo.Delete(txCtx, name); err != nil {
			return err
		}
		if deviceID != "" {
			if h.commands == nil {
				return ports.ErrBotOffline
			}
			payload, err := json.Marshal(UninstallPluginCommand{
				IdempotencyKey: idemKey,
				Name:           name,
			})
			if err != nil {
				return err
			}
			cmd, err := h.commands.Enqueue(txCtx, deviceID, CmdPluginUninstall, payload)
			if err != nil {
				return err
			}
			cmdID = fmt.Sprintf("%s:%d", cmd.DeviceID, cmd.CSeq)
		}
		return nil
	}

	if h.tx != nil {
		if err := h.tx.InTx(ctx, run); err != nil {
			return "", err
		}
	} else if err := run(ctx); err != nil {
		return "", err
	}

	h.publishPluginEvent(ctx, acct, "config.changed", mcpskills.PluginInstalled{Name: name, AccountID: acct})
	return cmdID, nil
}

func (h *Handler) checkPolicy(ctx context.Context, acct, actionName, pluginName string) error {
	if h.policy == nil {
		return nil
	}
	decision, err := h.policy.Decide(ctx, ports.PolicyRequest{
		AccountID: acct,
		Origin:    "api",
		Kind:      ports.ActionKindChange,
		Target:    pluginName,
		Call:      ports.ToolCall{Name: actionName},
	})
	if err != nil {
		return err
	}
	if decision.Outcome == ports.PolicyOutcomeDeny {
		return httpx.Problem{
			Type:   httpx.DefaultProblemType,
			Title:  http.StatusText(http.StatusForbidden),
			Status: http.StatusForbidden,
			Code:   httpx.CodeForbidden,
			Detail: "action blocked by policy",
		}
	}
	return nil
}

func (h *Handler) publishPluginEvent(ctx context.Context, acct, eventType string, row mcpskills.PluginInstalled) {
	if h.bus == nil {
		return
	}
	payload, err := json.Marshal(map[string]any{
		"type":       eventType,
		"account_id": acct,
		"timestamp":  h.clock.Now().UTC().Format(time.RFC3339Nano),
		"data": map[string]any{
			"name":         row.Name,
			"version":      row.Version,
			"digest":       row.Digest,
			"signature_ok": row.SignatureOK,
		},
	})
	if err != nil {
		return
	}
	_ = h.bus.Publish(ctx, "plugins."+acct, payload)
}

func (h *Handler) withIdempotency(next http.Handler) http.Handler {
	if h.idempotency == nil {
		return next
	}
	return h.idempotency.Middleware(next)
}

func (h *Handler) logEvent(ctx context.Context, level slog.Level, acct, botID, op, pluginName, deviceID, outcome string) {
	if h == nil || h.logger == nil {
		return
	}
	attrs := []slog.Attr{
		slog.String("account_id", acct),
		slog.String("bot_id", botID),
		slog.String("run_id", ""),
		slog.String("operation", op),
		slog.String("outcome", outcome),
	}
	if pluginName != "" {
		attrs = append(attrs, slog.String("plugin_name", pluginName))
	}
	if deviceID != "" {
		attrs = append(attrs, slog.String("device_id", deviceID))
	}
	h.logger.LogAttrs(ctx, level, LogEvent, attrs...)
}

// --- Request parsing & strict 422 validation with JSON pointers ---

func decodeJSONObjectBody(r *http.Request) (map[string]any, error) {
	if r == nil || r.Body == nil {
		return nil, httpx.Problem{
			Type:   httpx.DefaultProblemType,
			Title:  http.StatusText(http.StatusBadRequest),
			Status: http.StatusBadRequest,
			Code:   httpx.CodeInvalidRequest,
			Detail: "request body is required",
		}
	}
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, httpx.Problem{
			Type:   httpx.DefaultProblemType,
			Title:  http.StatusText(http.StatusBadRequest),
			Status: http.StatusBadRequest,
			Code:   httpx.CodeInvalidRequest,
			Detail: "request body must be a JSON object",
		}
	}
	var out map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&out); err != nil {
		return nil, httpx.Problem{
			Type:   httpx.DefaultProblemType,
			Title:  http.StatusText(http.StatusBadRequest),
			Status: http.StatusBadRequest,
			Code:   httpx.CodeInvalidRequest,
			Detail: "malformed JSON request body",
		}
	}
	if out == nil {
		return nil, &httpx.FieldError{Field: "", Message: "request body must be a JSON object"}
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, httpx.Problem{
			Type:   httpx.DefaultProblemType,
			Title:  http.StatusText(http.StatusBadRequest),
			Status: http.StatusBadRequest,
			Code:   httpx.CodeInvalidRequest,
			Detail: "unexpected trailing JSON content",
		}
	}
	return out, nil
}

func parseInstallRequest(body map[string]any, headerDeviceID string) (parsedInstallRequest, error) {
	var out parsedInstallRequest
	if body == nil {
		return out, &httpx.FieldError{Field: "", Message: "request body must be a JSON object"}
	}

	name, err := requiredStringField(body, "name")
	if err != nil {
		return out, err
	}
	if err := bundle.ValidateName(name); err != nil {
		return out, &httpx.FieldError{Field: "/name", Message: err.Error()}
	}
	out.Name = name

	version, err := requiredStringField(body, "version")
	if err != nil {
		return out, err
	}
	if err := bundle.ValidateSemVer(version); err != nil {
		return out, &httpx.FieldError{Field: "/version", Message: err.Error()}
	}
	out.Version = version

	digest, err := requiredStringField(body, "digest")
	if err != nil {
		return out, err
	}
	if !canonicalDigestRE.MatchString(digest) {
		return out, &httpx.FieldError{Field: "/digest", Message: "digest must match canonical format sha256:<64-lowercase-hex>"}
	}
	out.Digest = digest

	pub, hasPub, err := optionalStringField(body, "publisher")
	if err != nil {
		return out, err
	}
	if hasPub {
		if len(pub) > maxPublisherLen {
			return out, &httpx.FieldError{Field: "/publisher", Message: fmt.Sprintf("publisher must be at most %d characters", maxPublisherLen)}
		}
		out.Publisher = pub
	}

	sigOK, err := requiredBoolField(body, "signature_ok")
	if err != nil {
		return out, err
	}
	if !sigOK {
		return out, &httpx.FieldError{Field: "/signature_ok", Message: "plugin signature must be verified (signature_ok must be true)"}
	}
	out.SignatureOK = true

	consentObj, ok := body["consent"]
	if !ok || consentObj == nil {
		return out, &httpx.FieldError{Field: "/consent", Message: "explicit human consent object is required"}
	}
	consentMap, ok := consentObj.(map[string]any)
	if !ok {
		return out, &httpx.FieldError{Field: "/consent", Message: "consent must be a JSON object"}
	}
	granted, hasGranted, err := optionalBoolField(consentMap, "granted", "/consent/granted")
	if err != nil {
		return out, err
	}
	if !hasGranted || !granted {
		return out, &httpx.FieldError{Field: "/consent/granted", Message: "explicit human consent must be granted (consent.granted must be true)"}
	}
	if rawDigest, exists := consentMap["digest"]; exists && rawDigest != nil {
		cd, ok := rawDigest.(string)
		if !ok || strings.TrimSpace(cd) == "" {
			return out, &httpx.FieldError{Field: "/consent/digest", Message: "consent.digest must be a non-empty string"}
		}
		if cd != digest {
			return out, &httpx.FieldError{Field: "/consent/digest", Message: "consent.digest must match plugin digest"}
		}
	}
	if err := validateConsentSkillScripts(consentMap, "/consent/skill_scripts"); err != nil {
		return out, err
	}
	consentRaw, err := json.Marshal(consentMap)
	if err != nil {
		return out, &httpx.FieldError{Field: "/consent", Message: "consent could not be encoded"}
	}
	out.Consent = consentRaw

	deviceID, hasDev, err := optionalStringField(body, "device_id")
	if err != nil {
		return out, err
	}
	if hasDev && deviceID != "" {
		if err := validateDeviceID("/device_id", deviceID); err != nil {
			return out, err
		}
		out.DeviceID = deviceID
	} else if headerDeviceID != "" {
		if err := validateDeviceID("/"+HeaderDeviceID, headerDeviceID); err != nil {
			return out, err
		}
		out.DeviceID = headerDeviceID
	}

	sourceURL, hasURL, err := optionalStringField(body, "source_url")
	if err != nil {
		return out, err
	}
	if hasURL && sourceURL != "" {
		if err := validateSourceURL("/source_url", sourceURL); err != nil {
			return out, err
		}
		out.SourceURL = sourceURL
	}

	return out, nil
}

func parseUpdateRequest(name string, body map[string]any, headerDeviceID string) (parsedUpdateRequest, error) {
	out := parsedUpdateRequest{Name: name}
	if body == nil {
		return out, &httpx.FieldError{Field: "", Message: "request body must be a JSON object"}
	}
	if rawName, exists := body["name"]; exists && rawName != nil {
		bodyName, ok := rawName.(string)
		if !ok {
			return out, &httpx.FieldError{Field: "/name", Message: "name must be a string"}
		}
		if bodyName != "" && bodyName != name {
			return out, &httpx.FieldError{Field: "/name", Message: "body name must match path plugin name"}
		}
	}

	version, err := requiredStringField(body, "version")
	if err != nil {
		return out, err
	}
	if err := bundle.ValidateSemVer(version); err != nil {
		return out, &httpx.FieldError{Field: "/version", Message: err.Error()}
	}
	out.Version = version

	digest, err := requiredStringField(body, "digest")
	if err != nil {
		return out, err
	}
	if !canonicalDigestRE.MatchString(digest) {
		return out, &httpx.FieldError{Field: "/digest", Message: "digest must match canonical format sha256:<64-lowercase-hex>"}
	}
	out.Digest = digest

	pub, hasPub, err := optionalStringField(body, "publisher")
	if err != nil {
		return out, err
	}
	if hasPub {
		if len(pub) > maxPublisherLen {
			return out, &httpx.FieldError{Field: "/publisher", Message: fmt.Sprintf("publisher must be at most %d characters", maxPublisherLen)}
		}
		out.Publisher = &pub
	}

	sigOK, err := requiredBoolField(body, "signature_ok")
	if err != nil {
		return out, err
	}
	if !sigOK {
		return out, &httpx.FieldError{Field: "/signature_ok", Message: "plugin signature must be verified (signature_ok must be true)"}
	}
	out.SignatureOK = true

	if rawPerms, exists := body["permissions"]; exists && rawPerms != nil {
		permsMap, ok := rawPerms.(map[string]any)
		if !ok {
			return out, &httpx.FieldError{Field: "/permissions", Message: "permissions must be a JSON object"}
		}
		if err := validateConsentSkillScripts(permsMap, "/permissions/skill_scripts"); err != nil {
			return out, err
		}
		raw, err := json.Marshal(permsMap)
		if err != nil {
			return out, &httpx.FieldError{Field: "/permissions", Message: "permissions could not be encoded"}
		}
		out.HasPermissions = true
		out.PermissionsRaw = raw
		out.Permissions = parsePermissionSnapshot(permsMap)
	}

	if rawConsent, exists := body["consent"]; exists && rawConsent != nil {
		consentMap, ok := rawConsent.(map[string]any)
		if !ok {
			return out, &httpx.FieldError{Field: "/consent", Message: "consent must be a JSON object"}
		}
		granted, hasGranted, err := optionalBoolField(consentMap, "granted", "/consent/granted")
		if err != nil {
			return out, err
		}
		if !hasGranted || !granted {
			return out, &httpx.FieldError{Field: "/consent/granted", Message: "explicit human consent must be granted (consent.granted must be true)"}
		}
		if rawDigest, dExists := consentMap["digest"]; dExists && rawDigest != nil {
			cd, ok := rawDigest.(string)
			if !ok || strings.TrimSpace(cd) == "" {
				return out, &httpx.FieldError{Field: "/consent/digest", Message: "consent.digest must be a non-empty string"}
			}
			if cd != digest {
				return out, &httpx.FieldError{Field: "/consent/digest", Message: "consent.digest must match plugin digest"}
			}
			out.ConsentDigest = cd
		}
		if err := validateConsentSkillScripts(consentMap, "/consent/skill_scripts"); err != nil {
			return out, err
		}
		consentRaw, err := json.Marshal(consentMap)
		if err != nil {
			return out, &httpx.FieldError{Field: "/consent", Message: "consent could not be encoded"}
		}
		out.HasConsent = true
		out.ConsentGranted = true
		out.Consent = consentRaw
		out.ConsentPerms = parsePermissionSnapshot(consentMap)
	}

	deviceID, hasDev, err := optionalStringField(body, "device_id")
	if err != nil {
		return out, err
	}
	if hasDev && deviceID != "" {
		if err := validateDeviceID("/device_id", deviceID); err != nil {
			return out, err
		}
		out.DeviceID = deviceID
	} else if headerDeviceID != "" {
		if err := validateDeviceID("/"+HeaderDeviceID, headerDeviceID); err != nil {
			return out, err
		}
		out.DeviceID = headerDeviceID
	}

	sourceURL, hasURL, err := optionalStringField(body, "source_url")
	if err != nil {
		return out, err
	}
	if hasURL && sourceURL != "" {
		if err := validateSourceURL("/source_url", sourceURL); err != nil {
			return out, err
		}
		out.SourceURL = sourceURL
	}

	return out, nil
}

func requiredStringField(m map[string]any, key string) (string, error) {
	raw, exists := m[key]
	if !exists || raw == nil {
		return "", &httpx.FieldError{Field: "/" + key, Message: key + " is required"}
	}
	s, ok := raw.(string)
	if !ok {
		return "", &httpx.FieldError{Field: "/" + key, Message: key + " must be a string"}
	}
	if strings.TrimSpace(s) == "" {
		return "", &httpx.FieldError{Field: "/" + key, Message: key + " must not be empty"}
	}
	return s, nil
}

func optionalStringField(m map[string]any, key string) (string, bool, error) {
	raw, exists := m[key]
	if !exists || raw == nil {
		return "", false, nil
	}
	s, ok := raw.(string)
	if !ok {
		return "", true, &httpx.FieldError{Field: "/" + key, Message: key + " must be a string"}
	}
	return s, true, nil
}

func requiredBoolField(m map[string]any, key string) (bool, error) {
	raw, exists := m[key]
	if !exists || raw == nil {
		return false, &httpx.FieldError{Field: "/" + key, Message: key + " is required"}
	}
	b, ok := raw.(bool)
	if !ok {
		return false, &httpx.FieldError{Field: "/" + key, Message: key + " must be a boolean"}
	}
	return b, nil
}

func optionalBoolField(m map[string]any, key, pointer string) (bool, bool, error) {
	raw, exists := m[key]
	if !exists || raw == nil {
		return false, false, nil
	}
	b, ok := raw.(bool)
	if !ok {
		return false, true, &httpx.FieldError{Field: pointer, Message: key + " must be a boolean"}
	}
	return b, true, nil
}

func validateDeviceID(pointer, deviceID string) error {
	if strings.TrimSpace(deviceID) != deviceID || len(deviceID) == 0 || len(deviceID) > maxDeviceIDLen {
		return &httpx.FieldError{Field: pointer, Message: fmt.Sprintf("device_id must be 1-%d non-whitespace characters", maxDeviceIDLen)}
	}
	return nil
}

func validateSourceURL(pointer, raw string) error {
	if len(raw) > maxSourceURLLen {
		return &httpx.FieldError{Field: pointer, Message: "source_url exceeds maximum length"}
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" {
		return &httpx.FieldError{Field: pointer, Message: "source_url must be a valid https URL"}
	}
	if u.User != nil {
		return &httpx.FieldError{Field: pointer, Message: "source_url must not contain embedded credentials"}
	}
	return nil
}

func validateConsentSkillScripts(m map[string]any, pointer string) error {
	raw, exists := m["skill_scripts"]
	if !exists || raw == nil {
		return nil
	}
	arr, ok := raw.([]any)
	if !ok {
		return &httpx.FieldError{Field: pointer, Message: "skill_scripts must be an array"}
	}
	for i, item := range arr {
		entry, ok := item.(map[string]any)
		if !ok {
			return &httpx.FieldError{Field: fmt.Sprintf("%s/%d", pointer, i), Message: "skill script entry must be an object"}
		}
		if sha, ok := entry["sha256"].(string); !ok || strings.TrimSpace(sha) == "" {
			return &httpx.FieldError{Field: fmt.Sprintf("%s/%d/sha256", pointer, i), Message: "skill script sha256 is required"}
		}
	}
	return nil
}

func extractPermissionsFromConsent(raw json.RawMessage) permissionSnapshot {
	if len(bytes.TrimSpace(raw)) == 0 {
		return permissionSnapshot{}
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return permissionSnapshot{}
	}
	return parsePermissionSnapshot(m)
}

func parsePermissionSnapshot(m map[string]any) permissionSnapshot {
	if m == nil {
		return permissionSnapshot{}
	}
	snap := permissionSnapshot{
		Sites:        extractStringSlice(m["sites"]),
		ActionKinds:  extractStringSlice(m["action_kinds"]),
		StdioServers: extractStringSlice(m["stdio_servers"]),
		Secrets:      extractStringSlice(m["secrets"]),
		SkillScripts: make(map[string]string),
	}
	if arr, ok := m["skill_scripts"].([]any); ok {
		for _, item := range arr {
			entry, ok := item.(map[string]any)
			if !ok {
				continue
			}
			skill, _ := entry["skill"].(string)
			script, _ := entry["script"].(string)
			sha, _ := entry["sha256"].(string)
			key := strings.TrimSpace(skill) + "/" + strings.TrimSpace(script)
			if key != "/" && strings.TrimSpace(sha) != "" {
				snap.SkillScripts[key] = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(sha), "sha256:"))
			}
		}
	}
	return snap
}

func extractStringSlice(raw any) []string {
	arr, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, v := range arr {
		if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, strings.TrimSpace(s))
		}
	}
	return out
}

// permissionsExpanded reports true if next introduces any site, action_kind,
// stdio_server, secret, or added/changed skill_script SHA-256 not present in prev.
func permissionsExpanded(prev, next permissionSnapshot) bool {
	if hasAddedString(prev.Sites, next.Sites) ||
		hasAddedString(prev.ActionKinds, next.ActionKinds) ||
		hasAddedString(prev.StdioServers, next.StdioServers) ||
		hasAddedString(prev.Secrets, next.Secrets) {
		return true
	}
	for k, sha := range next.SkillScripts {
		if prevSHA, ok := prev.SkillScripts[k]; !ok || prevSHA != sha {
			return true
		}
	}
	return false
}

func hasAddedString(prev, next []string) bool {
	for _, s := range next {
		if !slices.Contains(prev, s) {
			return true
		}
	}
	return false
}

func requireTenantAccount(ctx context.Context) (string, error) {
	acct, ok := ports.AccountFromContext(ctx)
	if !ok || strings.TrimSpace(acct) == "" {
		return "", ports.ErrMissingAccount
	}
	return strings.TrimSpace(acct), nil
}

func extractIdempotencyKey(param *string, r *http.Request) string {
	if param != nil && strings.TrimSpace(*param) != "" {
		return strings.TrimSpace(*param)
	}
	if r != nil {
		return strings.TrimSpace(r.Header.Get(httpx.HeaderIdempotencyKey))
	}
	return ""
}

func toAPIPluginInstall(row mcpskills.PluginInstalled) gen.PluginInstall {
	name := row.Name
	version := row.Version
	digest := row.Digest
	sigOK := row.SignatureOK
	installedAt := row.InstalledAt.UTC()

	var consent any
	if len(bytes.TrimSpace(row.Consent)) > 0 {
		_ = json.Unmarshal(row.Consent, &consent)
	}

	var pub *string
	if row.Publisher != nil && strings.TrimSpace(*row.Publisher) != "" {
		p := *row.Publisher
		pub = &p
	}

	return gen.PluginInstall{
		Name:        &name,
		Version:     &version,
		Digest:      &digest,
		Publisher:   pub,
		SignatureOk: &sigOK,
		Consent:     consent,
		InstalledAt: &installedAt,
	}
}

func logLevelForErr(err error) slog.Level {
	p := httpx.MapError(err)
	if p.Status >= 500 {
		return slog.LevelError
	}
	return slog.LevelInfo
}

func outcomeForErr(err error) string {
	if err == nil {
		return "ok"
	}
	return httpx.MapError(err).Code
}

// --- Composable gen.ServerInterface wrapper & hugo-cloud wire.go hook ---

type pluginsServer struct {
	gen.ServerInterface
	handler *Handler

	base gen.ServerInterface
	app  *app.App
	once sync.Once
}

// WrapServer composes h onto base so the 5 plugin operations are served by h
// while every other OpenAPI operation delegates to base (defaulting to
// gen.Unimplemented{}).
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	s := newPluginsServer(base, h, nil)
	s.resolve()
	return s
}

func newPluginsServer(base gen.ServerInterface, h *Handler, a *app.App) *pluginsServer {
	if prev, ok := base.(*pluginsServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	return &pluginsServer{handler: h, base: base, app: a}
}

func (s *pluginsServer) resolve() {
	s.once.Do(func() {
		switch {
		case s.base != nil:
			s.ServerInterface = s.base
		case s.app != nil && s.app.StrictServer != nil:
			s.ServerInterface = gen.NewStrictHandlerWithOptions(s.app.StrictServer, s.app.StrictMiddlewares, gen.StrictHTTPServerOptions{
				RequestErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
					httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
				},
				ResponseErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
					httpx.FromError(w, r, err)
				},
			})
		default:
			s.ServerInterface = gen.Unimplemented{}
		}
	})
}

func (s *pluginsServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *pluginsServer) ListInstalledPlugins(w http.ResponseWriter, r *http.Request, params gen.ListInstalledPluginsParams) {
	s.handler.ListInstalledPlugins(w, r, params)
}

func (s *pluginsServer) InstallPlugin(w http.ResponseWriter, r *http.Request, params gen.InstallPluginParams) {
	s.handler.InstallPlugin(w, r, params)
}

func (s *pluginsServer) GetInstalledPlugin(w http.ResponseWriter, r *http.Request, name string) {
	s.handler.GetInstalledPlugin(w, r, name)
}

func (s *pluginsServer) UpdatePlugin(w http.ResponseWriter, r *http.Request, name string, params gen.UpdatePluginParams) {
	s.handler.UpdatePlugin(w, r, name, params)
}

func (s *pluginsServer) UninstallPlugin(w http.ResponseWriter, r *http.Request, name string, params gen.UninstallPluginParams) {
	s.handler.UninstallPlugin(w, r, name, params)
}

// WireApp wires the 5 plugins API operations onto hugo-cloud's API App from
// `cmd/hugo-cloud/wire.go` whenever `plugins_installed` is registered on a.Repos.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
		return
	}

	rawRepo, ok := a.Repos.Lookup(mcpskills.RepoNamePluginsInstalled)
	if !ok {
		return
	}
	repo, ok := rawRepo.(ports.PluginInstallRepo[mcpskills.PluginInstalled])
	if !ok || repo == nil {
		return
	}

	var revocations RevocationChecker
	if rawVersions, ok := a.Repos.Lookup(mcpskills.RepoNameRegistryVersions); ok {
		if verRepo, ok := rawVersions.(*mcpskills.RegistryVersionRepo); ok && verRepo != nil {
			revocations = &install.RegistryRevocationChecker{Versions: verRepo}
		}
	}

	h, err := NewHandler(Config{
		Repo:        repo,
		Tx:          a.Tx,
		Commands:    a.Commands,
		Forwarder:   a.Forwarder,
		Idempotency: a.Repos.Idempotency,
		Bus:         a.Bus,
		Revocations: revocations,
		Policy:      a.Policy,
		Clock:       a.Clock,
		Logger:      a.Logger,
		TeamPermissions: func() *permstore.Store {
			if raw, ok := a.Repos.Lookup(permstore.RepoKeyStore); ok {
				if st, ok := raw.(*permstore.Store); ok {
					return st
				}
			}
			return nil
		},
	})
	if err != nil {
		if a.Logger != nil {
			a.Logger.LogAttrs(context.Background(), slog.LevelError, LogEvent,
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "wire_failed"),
			)
		}
		return
	}

	srv := newPluginsServer(a.Server, h, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
}

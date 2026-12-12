package bots

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	enforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/lease"
	"github.com/hugo-ai/hugo/internal/httpx"
	botsstore "github.com/hugo-ai/hugo/internal/store/bots"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

const (
	// CodeModelPolicyViolation is the RFC 7807 Problem code returned when a
	// bot's default_selection violates the account/role/bot model policy (CR-010).
	CodeModelPolicyViolation = "model_policy_violation"

	// HeaderForwardMode lets callers request live device forwarding over the
	// connected tunnel (`live`) instead of cloud-side command queueing.
	HeaderForwardMode = "X-Hugo-Forward"

	// defaultSelectionModelsKey stores the CR-010 ModelSelection inside
	// bots.models JSON until the dedicated bots.default_selection column lands,
	// while projecting it cleanly onto gen.Bot.DefaultSelection and omitting it
	// from the external gen.Bot.Models map.
	defaultSelectionModelsKey = "_default_selection"

	maxBodyBytes         int64 = 1 << 20 // 1 MiB
	maxNameLength              = 128
	maxAvatarLength            = 512
	maxInstructionsBytes       = 256 << 10 // 256 KiB
	maxComputerIDLength        = 64
	maxGrantRefLength          = 256
	maxGrantsPerBot            = 256

	defaultPlacement    = "host"
	defaultApprovalMode = "ask"
)

var (
	ulidPattern      = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{26}$`)
	grantKindPattern = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,63}$`)

	validPlacements = map[string]bool{
		"host":               true,
		"companion":          true,
		"host_with_failover": true,
		"local":              true,
		"cloud":              true,
		"hybrid":             true,
	}

	validApprovalModes = map[string]bool{
		"ask":       true,
		"auto":      true,
		"full":      true,
		"safe":      true,
		"normal":    true,
		"ask_all":   true,
		"full_auto": true,
	}

	secretFieldNames = map[string]bool{
		"secret":        true,
		"secrets":       true,
		"api_key":       true,
		"apikey":        true,
		"token":         true,
		"access_token":  true,
		"refresh_token": true,
		"password":      true,
		"private_key":   true,
		"credential":    true,
		"credentials":   true,
		"totp_seed":     true,
		"bearer":        true,
		"authorization": true,
		"client_secret": true,
	}
)

// Config supplies the port dependencies for the cloud bots HTTP handlers.
type Config struct {
	Bots   ports.BotRepo[botsstore.Bot]
	Grants ports.Repo[botsstore.BotGrant]
	Tx     ports.Tx

	Commands  ports.Commands
	Forwarder ports.Forwarder
	Devices   ports.DeviceRepo[devices.Device]
	Leases    ports.BotLeaseRepo[devices.BotLease]
	Bus       ports.Bus

	Enforcer         *enforcer.Enforcer
	EnforceInHandler bool
	Auditor          enforcer.AuditRecorder

	ModelPolicies modelselect.AccountModelPolicyRepo
	ModelProfiles modelselect.ModelProfileRepo

	Clock  ports.Clock
	Logger *slog.Logger
}

// Server implements the 11 bots operations of gen.ServerInterface and delegates
// all other operations to an optional embedded gen.ServerInterface.
type Server struct {
	gen.ServerInterface

	bots             ports.BotRepo[botsstore.Bot]
	grants           ports.Repo[botsstore.BotGrant]
	tx               ports.Tx
	commands         ports.Commands
	forwarder        ports.Forwarder
	devices          ports.DeviceRepo[devices.Device]
	leases           ports.BotLeaseRepo[devices.BotLease]
	bus              ports.Bus
	enforcer         *enforcer.Enforcer
	enforceInHandler bool
	auditor          enforcer.AuditRecorder
	modelPolicies    modelselect.AccountModelPolicyRepo
	modelProfiles    modelselect.ModelProfileRepo
	clock            ports.Clock
	logger           *slog.Logger
}

// NewServer validates cfg and constructs a bots API Server.
func NewServer(cfg Config) (*Server, error) {
	if cfg.Bots == nil {
		return nil, fmt.Errorf("%w: bots repository is required", ports.ErrInvalidInput)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Server{
		ServerInterface:  gen.Unimplemented{},
		bots:             cfg.Bots,
		grants:           cfg.Grants,
		tx:               cfg.Tx,
		commands:         cfg.Commands,
		forwarder:        cfg.Forwarder,
		devices:          cfg.Devices,
		leases:           cfg.Leases,
		bus:              cfg.Bus,
		enforcer:         cfg.Enforcer,
		enforceInHandler: cfg.EnforceInHandler,
		auditor:          cfg.Auditor,
		modelPolicies:    cfg.ModelPolicies,
		modelProfiles:    cfg.ModelProfiles,
		clock:            clk,
		logger:           logger,
	}, nil
}

// NewLocalServer constructs a bots Server suitable for local hugod reuse
// without cloud-only command queueing or Casbin middleware.
func NewLocalServer(cfg Config) (*Server, error) {
	cfg.EnforceInHandler = false
	return NewServer(cfg)
}

// WrapServer returns a gen.ServerInterface that routes the 11 bots operations
// to srv and delegates all other operations to base.
func WrapServer(base gen.ServerInterface, srv *Server) gen.ServerInterface {
	if srv == nil {
		if base == nil {
			return gen.Unimplemented{}
		}
		return base
	}
	if base == nil {
		base = gen.Unimplemented{}
	}
	wrapped := *srv
	wrapped.ServerInterface = base
	return &wrapped
}

// WireApp attaches the cloud bots API handlers and backing repositories to a
// hugo-cloud API App from cmd/hugo-cloud/wire.go. When neither core.store nor
// pre-registered bots repos are present (for example when hugo-cloud runs
// without DATABASE_URL), WireApp leaves a.Server unchanged.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
		return
	}

	var (
		botsRepo   ports.BotRepo[botsstore.Bot]
		grantsRepo ports.Repo[botsstore.BotGrant]
		txRunner   ports.Tx
		deviceRepo ports.DeviceRepo[devices.Device]
		leaseRepo  ports.BotLeaseRepo[devices.BotLease]
		cmdPort    = a.Commands
	)

	if raw, ok := a.Repos.Lookup("bots.bots"); ok {
		if r, ok := raw.(ports.BotRepo[botsstore.Bot]); ok {
			botsRepo = r
		}
	}
	if raw, ok := a.Repos.Lookup("bots.grants"); ok {
		if r, ok := raw.(ports.Repo[botsstore.BotGrant]); ok {
			grantsRepo = r
		}
	}
	if raw, ok := a.Repos.Lookup("bots.tx"); ok {
		if t, ok := raw.(ports.Tx); ok {
			txRunner = t
		}
	}
	if raw, ok := a.Repos.Lookup("devices.devices"); ok {
		if r, ok := raw.(ports.DeviceRepo[devices.Device]); ok {
			deviceRepo = r
		}
	}
	if raw, ok := a.Repos.Lookup("devices.leases"); ok {
		if r, ok := raw.(ports.BotLeaseRepo[devices.BotLease]); ok {
			leaseRepo = r
		}
	}

	if botsRepo == nil {
		rawCore, ok := a.Repos.Lookup("core.store")
		if !ok {
			return
		}
		coreStore, ok := rawCore.(*corestore.Store)
		if !ok || coreStore == nil || coreStore.DB() == nil {
			return
		}

		bDialect := botsstore.DialectPostgres
		dDialect := devices.DialectPostgres
		if coreStore.Dialect() == corestore.DialectSQLite {
			bDialect = botsstore.DialectSQLite
			dDialect = devices.DialectSQLite
		}

		bStore, err := botsstore.New(
			coreStore.DB(),
			bDialect,
			botsstore.WithClock(a.Clock),
			botsstore.WithLogger(a.Logger),
		)
		if err != nil {
			logWireError(a.Logger, "bots_store_init_failed", err)
			return
		}
		a.Repos.Register("bots.store", bStore)
		a.Repos.Register("bots.bots", bStore.Bots())
		a.Repos.Register("bots.grants", bStore.BotGrants())
		a.Repos.Register("bots.tx", bStore)
		botsRepo = bStore.Bots()
		grantsRepo = bStore.BotGrants()
		txRunner = bStore

		if deviceRepo == nil || leaseRepo == nil || cmdPort == nil {
			dStore, derr := devices.NewStore(
				coreStore.DB(),
				dDialect,
				devices.WithClock(a.Clock),
				devices.WithLogger(a.Logger),
			)
			if derr != nil {
				logWireError(a.Logger, "devices_store_init_failed", derr)
			} else {
				a.Repos.Register("devices.store", dStore)
				a.Repos.Register("devices.devices", dStore.Devices)
				a.Repos.Register("devices.commands", dStore.Commands)
				a.Repos.Register("devices.leases", dStore.BotLeases)
				if deviceRepo == nil {
					deviceRepo = dStore.Devices
				}
				if leaseRepo == nil {
					leaseRepo = dStore.BotLeases
				}
				if cmdPort == nil {
					cmdPort = lease.NewCommandAdapter(dStore.Commands)
					a.Commands = cmdPort
				}
			}
		}
	}

	var (
		enf           *enforcer.Enforcer
		auditor       enforcer.AuditRecorder
		forwarder     ports.Forwarder
		modelPolicies modelselect.AccountModelPolicyRepo
		modelProfiles modelselect.ModelProfileRepo
	)
	if raw, ok := a.Repos.Lookup("authz.enforcer"); ok {
		if e, ok := raw.(*enforcer.Enforcer); ok {
			enf = e
		}
	}
	if raw, ok := a.Repos.Lookup("authz.auditor"); ok {
		if aud, ok := raw.(enforcer.AuditRecorder); ok {
			auditor = aud
		}
	}
	if raw, ok := a.Repos.Lookup("tunnel.forwarder"); ok {
		if fwd, ok := raw.(ports.Forwarder); ok {
			forwarder = fwd
		}
	}
	if raw, ok := a.Repos.Lookup("modelselect.policies"); ok {
		if mp, ok := raw.(modelselect.AccountModelPolicyRepo); ok {
			modelPolicies = mp
		}
	}
	if raw, ok := a.Repos.Lookup("modelselect.profiles"); ok {
		if mp, ok := raw.(modelselect.ModelProfileRepo); ok {
			modelProfiles = mp
		}
	}

	srv, err := NewServer(Config{
		Bots:          botsRepo,
		Grants:        grantsRepo,
		Tx:            txRunner,
		Commands:      cmdPort,
		Forwarder:     forwarder,
		Devices:       deviceRepo,
		Leases:        leaseRepo,
		Bus:           a.Bus,
		Enforcer:      enf,
		Auditor:       auditor,
		ModelPolicies: modelPolicies,
		ModelProfiles: modelProfiles,
		Clock:         a.Clock,
		Logger:        a.Logger,
	})
	if err != nil {
		logWireError(a.Logger, "bots_server_init_failed", err)
		return
	}

	a.Server = WrapServer(a.Server, srv)

	if a.Repos.Idempotency != nil {
		if _, already := a.Repos.Lookup("httpx.idempotency_wired"); !already {
			a.Repos.Register("httpx.idempotency_wired", true)
			a.APIMiddlewares = append(a.APIMiddlewares, httpx.Idempotency(httpx.IdempotencyConfig{
				Repo:         a.Repos.Idempotency,
				Clock:        a.Clock,
				MaxBodyBytes: a.Config.MaxBodyBytes,
			}))
		}
	}
}

func logWireError(logger *slog.Logger, outcome string, err error) {
	if logger == nil {
		return
	}
	logger.Error("api.api_bots",
		slog.String("account_id", ""),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
		slog.String("error", err.Error()),
	)
}

// ListBots handles GET /api/v1/bots.
func (s *Server) ListBots(w http.ResponseWriter, r *http.Request, params gen.ListBotsParams) {
	ctx := r.Context()
	accountID, ok := s.requireAccountAndAuthz(w, r, "bot", "read")
	if !ok {
		return
	}

	pageParams, err := httpx.ParsePageParams(r)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	opts := ports.ListOpts{
		Limit:  pageParams.Limit,
		Cursor: pageParams.Cursor,
	}
	if params.Limit != nil && r.URL.Query().Get("limit") == "" {
		opts.Limit = *params.Limit
	}
	if params.Cursor != nil && r.URL.Query().Get("cursor") == "" {
		opts.Cursor = *params.Cursor
	}
	if filter := extractBotListFilter(r); len(filter) > 0 {
		opts.Filter = filter
	}

	page, err := s.bots.List(ctx, opts)
	if err != nil {
		s.writeStoreError(w, r, accountID, "", "list_bots", err)
		return
	}

	items := make([]gen.Bot, 0, len(page.Items))
	for _, b := range page.Items {
		items = append(items, s.toGenBot(b, nil, nil, nil))
	}

	httpx.WriteNextLink(w, r, page.NextCursor)
	var resp gen.ListBots200JSONResponse
	resp.Body.Items = items
	if page.NextCursor != "" {
		nc := page.NextCursor
		resp.Body.NextCursor = &nc
	}
	s.logOutcome(ctx, accountID, "", "list_bots_ok")
	s.writeJSON(w, http.StatusOK, resp.Body)
}

// CreateBot handles POST /api/v1/bots.
func (s *Server) CreateBot(w http.ResponseWriter, r *http.Request, _ gen.CreateBotParams) {
	ctx := r.Context()
	accountID, ok := s.requireAccountAndAuthz(w, r, "bot", "write")
	if !ok {
		return
	}

	raw, ok := s.decodeObjectBody(w, r)
	if !ok {
		return
	}

	bot, sel, hasSel, verr := parseCreateBotPayload(raw, "", accountID, s.clock)
	if verr != nil {
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, verr)
		return
	}

	if hasSel && sel != nil {
		if !s.enforceModelSelectionPolicy(w, r, accountID, bot.ID, *sel) {
			return
		}
		bot.Models = setDefaultSelectionInModels(bot.Models, sel)
	}

	if s.maybeForwardLive(w, r, accountID, bot) {
		return
	}

	if err := s.inTx(ctx, func(txCtx context.Context) error {
		return s.createBotRecord(txCtx, bot)
	}); err != nil {
		s.writeStoreError(w, r, accountID, bot.ID, "create_bot", err)
		return
	}

	var cmdCSeq *int64
	if cseq, ok := s.enqueueBotCommand(ctx, accountID, bot, CmdBotCreate, BotCreatePayload{
		Bot:              bot,
		DefaultSelection: sel,
	}); ok {
		cmdCSeq = &cseq
	}

	s.publishConfigChanged(ctx, accountID, bot.ID, bot.Version, 0, "create")
	s.logOutcome(ctx, accountID, bot.ID, "create_bot_ok")
	s.writeJSON(w, http.StatusOK, s.toGenBot(bot, nil, cmdCSeq, nil))
}

// ImportBot handles POST /api/v1/bots/import.
func (s *Server) ImportBot(w http.ResponseWriter, r *http.Request, _ gen.ImportBotParams) {
	ctx := r.Context()
	accountID, ok := s.requireAccountAndAuthz(w, r, "bot", "write")
	if !ok {
		return
	}

	raw, ok := s.decodeObjectBody(w, r)
	if !ok {
		return
	}

	botObj := raw
	pointerPrefix := ""
	if nested, hasNested := raw["bot"]; hasNested && !isJSONNull(nested) {
		parsedNested, err := decodeJSONObject(nested)
		if err != nil {
			httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
				Field:   "/bot",
				Message: "bot must be a JSON object",
			})
			return
		}
		botObj = parsedNested
		pointerPrefix = "/bot"
	}

	bot, sel, hasSel, verr := parseCreateBotPayload(botObj, pointerPrefix, accountID, s.clock)
	if verr != nil {
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, verr)
		return
	}
	// Strip any secret-bearing keys from imported model config.
	bot.Models = scrubModelsJSON(bot.Models)

	if hasSel && sel != nil {
		if !s.enforceModelSelectionPolicy(w, r, accountID, bot.ID, *sel) {
			return
		}
		bot.Models = setDefaultSelectionInModels(bot.Models, sel)
	}

	var grants []botsstore.BotGrant
	if _, hasGrants := raw["grants"]; hasGrants {
		parsedGrants, gerr := parseGrantsFromField(raw["grants"], "/grants", accountID, bot.ID, s.clock, true)
		if gerr != nil {
			httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, gerr)
			return
		}
		grants = parsedGrants
	} else if _, hasGrants := botObj["grants"]; hasGrants && pointerPrefix != "" {
		parsedGrants, gerr := parseGrantsFromField(botObj["grants"], pointerPrefix+"/grants", accountID, bot.ID, s.clock, true)
		if gerr != nil {
			httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, gerr)
			return
		}
		grants = parsedGrants
	}

	if s.maybeForwardLive(w, r, accountID, bot) {
		return
	}

	if err := s.inTx(ctx, func(txCtx context.Context) error {
		if err := s.createBotRecord(txCtx, bot); err != nil {
			return err
		}
		if len(grants) > 0 && s.grants != nil {
			return s.replaceBotGrants(txCtx, bot.ID, grants)
		}
		return nil
	}); err != nil {
		s.writeStoreError(w, r, accountID, bot.ID, "import_bot", err)
		return
	}

	var cmdCSeq *int64
	if cseq, ok := s.enqueueBotCommand(ctx, accountID, bot, CmdBotImport, BotImportPayload{
		Bot:              bot,
		Grants:           grants,
		DefaultSelection: sel,
	}); ok {
		cmdCSeq = &cseq
	}

	s.publishConfigChanged(ctx, accountID, bot.ID, bot.Version, 0, "import")
	s.logOutcome(ctx, accountID, bot.ID, "import_bot_ok")
	s.writeJSON(w, http.StatusOK, s.toGenBot(bot, grants, cmdCSeq, nil))
}

// GetBot handles GET /api/v1/bots/{botId}.
func (s *Server) GetBot(w http.ResponseWriter, r *http.Request, botId string) {
	ctx := r.Context()
	accountID, ok := s.requireAccountAndAuthz(w, r, "bot", "read")
	if !ok {
		return
	}

	bot, found := s.loadBotOrNotFound(w, r, accountID, botId, "bot", "read")
	if !found {
		return
	}

	s.logOutcome(ctx, accountID, bot.ID, "get_bot_ok")
	s.writeJSON(w, http.StatusOK, s.toGenBot(bot, nil, nil, nil))
}

// UpdateBot handles PATCH /api/v1/bots/{botId}.
func (s *Server) UpdateBot(w http.ResponseWriter, r *http.Request, botId string, _ gen.UpdateBotParams) {
	ctx := r.Context()
	accountID, ok := s.requireAccountAndAuthz(w, r, "bot", "write")
	if !ok {
		return
	}

	raw, ok := s.decodeObjectBody(w, r)
	if !ok {
		return
	}

	existing, found := s.loadBotOrNotFound(w, r, accountID, botId, "bot", "write")
	if !found {
		return
	}

	baseVersion, hasBase, verr := parseOptionalBaseVersion(raw)
	if verr != nil {
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, verr)
		return
	}
	if hasBase && existing.Version != baseVersion {
		s.writeVersionConflict(w, r, accountID, existing.ID, existing.Version, baseVersion)
		return
	}

	updated, sel, selUpdated, verr := applyUpdateBotPatch(existing, raw)
	if verr != nil {
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, verr)
		return
	}

	if selUpdated && sel != nil {
		if !s.enforceModelSelectionPolicy(w, r, accountID, existing.ID, *sel) {
			return
		}
	}

	if s.maybeForwardLive(w, r, accountID, updated) {
		return
	}

	expectedBase := existing.Version
	if hasBase {
		expectedBase = baseVersion
	}
	updated.Version = expectedBase + 1

	if err := s.inTx(ctx, func(txCtx context.Context) error {
		return s.updateBotRecord(txCtx, updated, expectedBase)
	}); err != nil {
		s.writeStoreError(w, r, accountID, existing.ID, "update_bot", err)
		return
	}

	var cmdCSeq *int64
	if cseq, ok := s.enqueueBotCommand(ctx, accountID, updated, CmdBotUpdate, BotUpdatePayload{
		Bot:              updated,
		BaseVersion:      expectedBase,
		DefaultSelection: extractDefaultSelection(updated.Models),
	}); ok {
		cmdCSeq = &cseq
	}

	s.publishConfigChanged(ctx, accountID, updated.ID, updated.Version, expectedBase, "update")
	s.logOutcome(ctx, accountID, updated.ID, "update_bot_ok")
	s.writeJSON(w, http.StatusOK, s.toGenBot(updated, nil, cmdCSeq, nil))
}

// DeleteBot handles DELETE /api/v1/bots/{botId}.
func (s *Server) DeleteBot(w http.ResponseWriter, r *http.Request, botId string, _ gen.DeleteBotParams) {
	ctx := r.Context()
	accountID, ok := s.requireAccountAndAuthz(w, r, "bot", "admin")
	if !ok {
		return
	}

	existing, found := s.loadBotOrNotFound(w, r, accountID, botId, "bot", "admin")
	if !found {
		return
	}

	if s.maybeForwardLive(w, r, accountID, existing) {
		return
	}

	if err := s.inTx(ctx, func(txCtx context.Context) error {
		return s.bots.Delete(txCtx, existing.ID)
	}); err != nil {
		s.writeStoreError(w, r, accountID, existing.ID, "delete_bot", err)
		return
	}

	s.enqueueBotCommand(ctx, accountID, existing, CmdBotDelete, BotDeletePayload{
		BotID:       existing.ID,
		BaseVersion: existing.Version,
	})
	s.publishConfigChanged(ctx, accountID, existing.ID, existing.Version+1, existing.Version, "delete")
	s.logOutcome(ctx, accountID, existing.ID, "delete_bot_ok")

	buildinfo.WriteHealthHeader(w)
	w.WriteHeader(http.StatusNoContent)
}

// PutBotInstructions handles PUT /api/v1/bots/{botId}/instructions.
func (s *Server) PutBotInstructions(w http.ResponseWriter, r *http.Request, botId string, _ gen.PutBotInstructionsParams) {
	ctx := r.Context()
	accountID, ok := s.requireAccountAndAuthz(w, r, "bot", "write")
	if !ok {
		return
	}

	raw, ok := s.decodeObjectBody(w, r)
	if !ok {
		return
	}

	existing, found := s.loadBotOrNotFound(w, r, accountID, botId, "bot", "write")
	if !found {
		return
	}

	baseVersion, hasBase, verr := parseOptionalBaseVersion(raw)
	if verr != nil {
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, verr)
		return
	}
	if hasBase && existing.Version != baseVersion {
		s.writeVersionConflict(w, r, accountID, existing.ID, existing.Version, baseVersion)
		return
	}

	instrKey := "instructions"
	instrRaw, exists := raw["instructions"]
	if !exists {
		if alt, ok := raw["content"]; ok {
			instrRaw = alt
			exists = true
			instrKey = "content"
		} else if alt, ok := raw["soul"]; ok {
			instrRaw = alt
			exists = true
			instrKey = "soul"
		}
	}
	if !exists || isJSONNull(instrRaw) {
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
			Field:   "/instructions",
			Message: "instructions is required",
		})
		return
	}
	var instructions string
	if err := json.Unmarshal(instrRaw, &instructions); err != nil {
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
			Field:   "/" + instrKey,
			Message: "instructions must be a string",
		})
		return
	}
	if len(instructions) > maxInstructionsBytes {
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
			Field:   "/" + instrKey,
			Message: fmt.Sprintf("instructions exceeds %d bytes", maxInstructionsBytes),
		})
		return
	}

	if s.maybeForwardLive(w, r, accountID, existing) {
		return
	}

	expectedBase := existing.Version
	if hasBase {
		expectedBase = baseVersion
	}
	updated := existing
	updated.Instructions = instructions
	updated.Version = expectedBase + 1

	if err := s.inTx(ctx, func(txCtx context.Context) error {
		return s.updateBotRecord(txCtx, updated, expectedBase)
	}); err != nil {
		s.writeStoreError(w, r, accountID, existing.ID, "put_bot_instructions", err)
		return
	}

	var cmdCSeq *int64
	if cseq, ok := s.enqueueBotCommand(ctx, accountID, updated, CmdBotInstructionsPut, BotInstructionsPayload{
		BotID:        updated.ID,
		Instructions: instructions,
		BaseVersion:  expectedBase,
		Version:      updated.Version,
	}); ok {
		cmdCSeq = &cseq
	}

	s.publishConfigChanged(ctx, accountID, updated.ID, updated.Version, expectedBase, "instructions.put")
	s.logOutcome(ctx, accountID, updated.ID, "put_bot_instructions_ok")
	s.writeJSON(w, http.StatusOK, s.toGenBot(updated, nil, cmdCSeq, nil))
}

// GetBotGrants handles GET /api/v1/bots/{botId}/grants.
func (s *Server) GetBotGrants(w http.ResponseWriter, r *http.Request, botId string) {
	ctx := r.Context()
	accountID, ok := s.requireAccountAndAuthz(w, r, "bot", "read")
	if !ok {
		return
	}

	bot, found := s.loadBotOrNotFound(w, r, accountID, botId, "bot", "read")
	if !found {
		return
	}

	grants, err := s.listBotGrants(ctx, bot.ID)
	if err != nil {
		s.writeStoreError(w, r, accountID, bot.ID, "get_bot_grants", err)
		return
	}

	s.logOutcome(ctx, accountID, bot.ID, "get_bot_grants_ok")
	s.writeJSON(w, http.StatusOK, s.toGenBot(bot, grants, nil, nil))
}

// PutBotGrants handles PUT /api/v1/bots/{botId}/grants.
func (s *Server) PutBotGrants(w http.ResponseWriter, r *http.Request, botId string, _ gen.PutBotGrantsParams) {
	ctx := r.Context()
	accountID, ok := s.requireAccountAndAuthz(w, r, "bot", "write")
	if !ok {
		return
	}

	raw, ok := s.decodeObjectBody(w, r)
	if !ok {
		return
	}

	existing, found := s.loadBotOrNotFound(w, r, accountID, botId, "bot", "write")
	if !found {
		return
	}

	baseVersion, hasBase, verr := parseOptionalBaseVersion(raw)
	if verr != nil {
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, verr)
		return
	}
	if hasBase && existing.Version != baseVersion {
		s.writeVersionConflict(w, r, accountID, existing.ID, existing.Version, baseVersion)
		return
	}

	grants, verr := parsePutBotGrantsBody(raw, accountID, existing.ID, s.clock)
	if verr != nil {
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, verr)
		return
	}

	if s.grants == nil {
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("grants repository is not configured"))
		return
	}

	if s.maybeForwardLive(w, r, accountID, existing) {
		return
	}

	expectedBase := existing.Version
	if hasBase {
		expectedBase = baseVersion
	}
	updated := existing
	updated.Version = expectedBase + 1

	if err := s.inTx(ctx, func(txCtx context.Context) error {
		if err := s.updateBotRecord(txCtx, updated, expectedBase); err != nil {
			return err
		}
		return s.replaceBotGrants(txCtx, existing.ID, grants)
	}); err != nil {
		s.writeStoreError(w, r, accountID, existing.ID, "put_bot_grants", err)
		return
	}

	var cmdCSeq *int64
	if cseq, ok := s.enqueueBotCommand(ctx, accountID, updated, CmdBotGrantsPut, BotGrantsPayload{
		BotID:       updated.ID,
		Grants:      grants,
		BaseVersion: expectedBase,
		Version:     updated.Version,
	}); ok {
		cmdCSeq = &cseq
	}

	s.publishConfigChanged(ctx, accountID, updated.ID, updated.Version, expectedBase, "grants.put")
	s.logOutcome(ctx, accountID, updated.ID, "put_bot_grants_ok")
	s.writeJSON(w, http.StatusOK, s.toGenBot(updated, grants, cmdCSeq, nil))
}

// SetBotPlacement handles PUT /api/v1/bots/{botId}/placement.
func (s *Server) SetBotPlacement(w http.ResponseWriter, r *http.Request, botId string, _ gen.SetBotPlacementParams) {
	ctx := r.Context()
	accountID, ok := s.requireAccountAndAuthz(w, r, "bot", "write")
	if !ok {
		return
	}

	raw, ok := s.decodeObjectBody(w, r)
	if !ok {
		return
	}

	existing, found := s.loadBotOrNotFound(w, r, accountID, botId, "bot", "write")
	if !found {
		return
	}

	baseVersion, hasBase, verr := parseOptionalBaseVersion(raw)
	if verr != nil {
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, verr)
		return
	}
	if hasBase && existing.Version != baseVersion {
		s.writeVersionConflict(w, r, accountID, existing.ID, existing.Version, baseVersion)
		return
	}

	placementRaw, exists := raw["placement"]
	if !exists || isJSONNull(placementRaw) {
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
			Field:   "/placement",
			Message: "placement is required",
		})
		return
	}
	var placement string
	if err := json.Unmarshal(placementRaw, &placement); err != nil {
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
			Field:   "/placement",
			Message: "placement must be a string",
		})
		return
	}
	placement = strings.TrimSpace(placement)
	if !validPlacements[placement] {
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
			Field:   "/placement",
			Message: "placement must be one of host, companion, host_with_failover, local, cloud, hybrid",
		})
		return
	}

	updated := existing
	updated.Placement = placement

	for _, key := range []string{"computer_id", "device_id"} {
		if cidRaw, ok := raw[key]; ok {
			if isJSONNull(cidRaw) {
				updated.ComputerID = nil
			} else {
				var cid string
				if err := json.Unmarshal(cidRaw, &cid); err != nil {
					httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
						Field:   "/" + key,
						Message: key + " must be a string or null",
					})
					return
				}
				cid = strings.TrimSpace(cid)
				if len(cid) > maxComputerIDLength {
					httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
						Field:   "/" + key,
						Message: fmt.Sprintf("%s exceeds %d characters", key, maxComputerIDLength),
					})
					return
				}
				if cid == "" {
					updated.ComputerID = nil
				} else {
					updated.ComputerID = &cid
				}
			}
		}
	}

	if s.maybeForwardLive(w, r, accountID, updated) {
		return
	}

	expectedBase := existing.Version
	if hasBase {
		expectedBase = baseVersion
	}
	updated.Version = expectedBase + 1

	if err := s.inTx(ctx, func(txCtx context.Context) error {
		return s.updateBotRecord(txCtx, updated, expectedBase)
	}); err != nil {
		s.writeStoreError(w, r, accountID, existing.ID, "set_bot_placement", err)
		return
	}

	var cmdCSeq *int64
	if cseq, ok := s.enqueueBotCommand(ctx, accountID, updated, CmdBotPlacementSet, BotPlacementPayload{
		BotID:       updated.ID,
		Placement:   updated.Placement,
		ComputerID:  updated.ComputerID,
		BaseVersion: expectedBase,
		Version:     updated.Version,
	}); ok {
		cmdCSeq = &cseq
	}

	s.publishConfigChanged(ctx, accountID, updated.ID, updated.Version, expectedBase, "placement.set")
	s.logOutcome(ctx, accountID, updated.ID, "set_bot_placement_ok")
	s.writeJSON(w, http.StatusOK, s.toGenBot(updated, nil, cmdCSeq, nil))
}

// ExportBot handles POST /api/v1/bots/{botId}/export.
func (s *Server) ExportBot(w http.ResponseWriter, r *http.Request, botId string, _ gen.ExportBotParams) {
	ctx := r.Context()
	accountID, ok := s.requireAccountAndAuthz(w, r, "bot", "read")
	if !ok {
		return
	}

	bot, found := s.loadBotOrNotFound(w, r, accountID, botId, "bot", "read")
	if !found {
		return
	}

	allGrants, err := s.listBotGrants(ctx, bot.ID)
	if err != nil {
		s.writeStoreError(w, r, accountID, bot.ID, "export_bot", err)
		return
	}

	// Exclude credential grants and strip any secret-like keys from models so
	// exported bundles are strictly secret-free.
	safeGrants := make([]botsstore.BotGrant, 0, len(allGrants))
	for _, g := range allGrants {
		if strings.EqualFold(strings.TrimSpace(g.Kind), "credential") || strings.EqualFold(strings.TrimSpace(g.Kind), "secret") {
			continue
		}
		safeGrants = append(safeGrants, g)
	}
	exportBot := bot
	exportBot.Models = scrubModelsJSON(bot.Models)

	now := s.clock.Now().UTC()
	s.logOutcome(ctx, accountID, bot.ID, "export_bot_ok")
	s.writeJSON(w, http.StatusOK, s.toGenBot(exportBot, safeGrants, nil, &now))
}

// ---- Authorization & tenant lookup helpers ----

func (s *Server) requireAccountAndAuthz(w http.ResponseWriter, r *http.Request, obj, act string) (string, bool) {
	ctx := r.Context()
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
		return "", false
	}

	if s.enforceInHandler && s.enforcer != nil {
		principal, hasPrincipal := enforcer.PrincipalFromContext(ctx)
		if !hasPrincipal || principal.Subject == "" {
			httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
			return "", false
		}
		dom := principal.Domain()
		if dom == "" {
			dom = accountID
		}
		allowed, err := s.enforcer.Enforce(ctx, principal.Subject, dom, obj, act)
		if err != nil {
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, err)
			return "", false
		}
		if !allowed {
			httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("permission denied"))
			return "", false
		}
	}

	return accountID, true
}

func (s *Server) loadBotOrNotFound(w http.ResponseWriter, r *http.Request, accountID, botID, obj, act string) (botsstore.Bot, bool) {
	ctx := r.Context()
	botID = strings.TrimSpace(botID)
	if botID == "" {
		s.writeBotNotFound(w, r, obj, act)
		return botsstore.Bot{}, false
	}

	bot, err := s.bots.Get(ctx, botID)
	if err == nil {
		if bot.AccountID != "" && bot.AccountID != accountID {
			s.writeBotNotFound(w, r, obj, act)
			return botsstore.Bot{}, false
		}
		if bot.DeletedAt != nil {
			s.writeBotNotFound(w, r, obj, act)
			return botsstore.Bot{}, false
		}
		return bot, true
	}

	if !errors.Is(err, ports.ErrNotFound) {
		s.writeStoreError(w, r, accountID, botID, "get_bot", err)
		return botsstore.Bot{}, false
	}

	// Fallback: resolve unique case-insensitive bot name inside caller's tenant
	// (e.g., `/api/v1/bots/atlas` resolves seeded bot "Atlas" in org acme).
	// Cross-tenant lookups never see another tenant's rows and always get 404.
	if resolved, ok, lerr := s.findUniqueBotByName(ctx, accountID, botID); lerr != nil {
		s.writeStoreError(w, r, accountID, botID, "get_bot", lerr)
		return botsstore.Bot{}, false
	} else if ok {
		return resolved, true
	}

	s.writeBotNotFound(w, r, obj, act)
	return botsstore.Bot{}, false
}

func (s *Server) findUniqueBotByName(ctx context.Context, accountID, name string) (botsstore.Bot, bool, error) {
	page, err := s.bots.List(ctx, ports.ListOpts{Limit: ports.MaxPageLimit})
	if err != nil {
		return botsstore.Bot{}, false, err
	}
	var match botsstore.Bot
	matches := 0
	for _, b := range page.Items {
		if b.AccountID != "" && b.AccountID != accountID {
			continue
		}
		if b.DeletedAt != nil {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(b.Name), name) {
			match = b
			matches++
		}
	}
	if matches == 1 {
		return match, true, nil
	}
	return botsstore.Bot{}, false, nil
}

func (s *Server) writeBotNotFound(w http.ResponseWriter, r *http.Request, obj, act string) {
	if principal, ok := enforcer.PrincipalFromContext(r.Context()); ok && s.enforcer != nil {
		enforcer.RejectCrossTenant(w, r, principal, obj, act, s.auditor, s.enforcer, s.logger)
		return
	}
	httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, errors.New("resource not found"))
}

// ---- CR-010 Model selection policy enforcement ----

func (s *Server) enforceModelSelectionPolicy(
	w http.ResponseWriter,
	r *http.Request,
	accountID string,
	botID string,
	sel modelselect.ModelSelection,
) bool {
	ctx := r.Context()

	if s.modelPolicies != nil {
		roleName := s.resolveCallerRole(ctx, accountID)
		eff, err := s.modelPolicies.ResolveEffectivePolicy(ctx, botID, roleName)
		if err != nil && !errors.Is(err, ports.ErrNotFound) {
			s.writeStoreError(w, r, accountID, botID, "resolve_model_policy", err)
			return false
		}
		if err == nil {
			if reason := checkSelectionAgainstPolicy(sel, eff); reason != "" {
				s.recordPolicyViolationAudit(ctx, accountID, "model_policy_violation")
				s.logOutcome(ctx, accountID, botID, "model_policy_violation")
				httpx.ErrorContext(w, ctx, http.StatusForbidden, CodeModelPolicyViolation, &httpx.FieldError{
					Field:   "/default_selection",
					Message: reason,
				})
				return false
			}
		}
	}

	if sel.Mode == modelselect.SelectionModeProfile && sel.ProfileID != "" && s.modelProfiles != nil {
		prof, err := s.modelProfiles.Get(ctx, sel.ProfileID)
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				s.writeBotNotFound(w, r, "model_profile", "read")
				return false
			}
			s.writeStoreError(w, r, accountID, botID, "get_model_profile", err)
			return false
		}
		if prof.DeletedAt != nil || (prof.AccountID != "" && prof.AccountID != accountID) {
			s.writeBotNotFound(w, r, "model_profile", "read")
			return false
		}
		if prof.Scope == modelselect.ProfileScopeBot && prof.BotID != "" && botID != "" && prof.BotID != botID {
			s.recordPolicyViolationAudit(ctx, accountID, "model_profile_scope_mismatch")
			s.logOutcome(ctx, accountID, botID, "model_policy_violation")
			httpx.ErrorContext(w, ctx, http.StatusForbidden, CodeModelPolicyViolation, &httpx.FieldError{
				Field:   "/default_selection/profile_id",
				Message: "model profile is scoped to a different bot",
			})
			return false
		}
	}

	return true
}

func (s *Server) resolveCallerRole(ctx context.Context, accountID string) string {
	if s.enforcer == nil {
		return ""
	}
	principal, ok := enforcer.PrincipalFromContext(ctx)
	if !ok || principal.Subject == "" {
		return ""
	}
	dom := principal.Domain()
	if dom == "" {
		dom = accountID
	}
	roles := s.enforcer.Synced().GetRolesForUserInDomain(principal.Subject, dom)
	if len(roles) == 0 {
		return ""
	}
	return roles[0]
}

func (s *Server) recordPolicyViolationAudit(ctx context.Context, accountID, reason string) {
	if s.auditor == nil {
		return
	}
	actor := ""
	if p, ok := enforcer.PrincipalFromContext(ctx); ok {
		actor = p.Subject
	}
	_ = s.auditor.RecordAuthzRefusal(ctx, enforcer.RefusalAuditEvent{
		At:        s.clock.Now().UTC(),
		AccountID: accountID,
		Actor:     actor,
		Obj:       "bot",
		Act:       "write",
		Target:    "default_selection",
		Outcome:   "deny",
		Reason:    reason,
		Status:    http.StatusForbidden,
	})
}

func checkSelectionAgainstPolicy(sel modelselect.ModelSelection, eff modelselect.EffectiveModelPolicy) string {
	switch eff.LockMode {
	case modelselect.LockModeCloudAutoOnly:
		if sel.Mode != modelselect.SelectionModeCloud {
			return "organization policy locks model selection to cloud auto mode"
		}
	case modelselect.LockModeProfileLocked:
		if sel.Mode != modelselect.SelectionModeProfile || (eff.LockedProfileID != "" && sel.ProfileID != eff.LockedProfileID) {
			return "organization policy locks model selection to the mandated profile"
		}
	}

	if !eff.AllowsMode(sel.Mode) {
		return fmt.Sprintf("selection mode %q is disallowed by organization model policy", sel.Mode)
	}

	if sel.Mode == modelselect.SelectionModeProfile && sel.ProfileText != "" && !eff.AllowCustomProfileText {
		return "custom inline profile_text is disallowed by organization model policy"
	}

	if sel.Mode == modelselect.SelectionModeManual {
		if strings.HasPrefix(sel.ModelRef, "local:") && !eff.AllowLocalBYOK {
			return "local BYOK models are disallowed by organization model policy"
		}
		if !eff.AllowsModelRef(sel.ModelRef) {
			return "selected model_ref is disallowed by organization model policy"
		}
	}

	if sel.ReasoningEffort != "" && sel.ReasoningEffort != modelselect.ReasoningEffortAuto &&
		eff.MaxReasoningEffort != "" && eff.MaxReasoningEffort != modelselect.ReasoningEffortAuto {
		if sel.ReasoningEffort.CeilingRank() > eff.MaxReasoningEffort.CeilingRank() {
			return fmt.Sprintf("reasoning_effort %q exceeds policy maximum %q", sel.ReasoningEffort, eff.MaxReasoningEffort)
		}
	}

	return ""
}

// ---- Persistence, command queueing, live forwarding & event publishing ----

func (s *Server) inTx(ctx context.Context, fn func(context.Context) error) error {
	if s.tx == nil {
		return fn(ctx)
	}
	return s.tx.InTx(ctx, fn)
}

func (s *Server) createBotRecord(ctx context.Context, bot botsstore.Bot) error {
	if vr, ok := s.bots.(ports.VersionedRepo[botsstore.Bot]); ok {
		return vr.PutIfVersion(ctx, bot, 0)
	}
	if _, err := s.bots.Get(ctx, bot.ID); err == nil {
		return ports.ErrConflict
	} else if !errors.Is(err, ports.ErrNotFound) {
		return err
	}
	return s.bots.Put(ctx, bot)
}

func (s *Server) updateBotRecord(ctx context.Context, bot botsstore.Bot, baseVersion int64) error {
	if vr, ok := s.bots.(ports.VersionedRepo[botsstore.Bot]); ok {
		return vr.PutIfVersion(ctx, bot, baseVersion)
	}
	return s.bots.Put(ctx, bot)
}

type botGrantLister interface {
	ListByBot(ctx context.Context, botID string) ([]botsstore.BotGrant, error)
}

type botGrantReplacer interface {
	ReplaceForBot(ctx context.Context, botID string, grants []botsstore.BotGrant) error
}

func (s *Server) listBotGrants(ctx context.Context, botID string) ([]botsstore.BotGrant, error) {
	if s.grants == nil {
		return []botsstore.BotGrant{}, nil
	}
	if lister, ok := s.grants.(botGrantLister); ok {
		items, err := lister.ListByBot(ctx, botID)
		if err != nil {
			return nil, err
		}
		if items == nil {
			return []botsstore.BotGrant{}, nil
		}
		return items, nil
	}
	page, err := s.grants.List(ctx, ports.ListOpts{
		Limit:  ports.MaxPageLimit,
		Filter: map[string]string{"bot_id": botID},
	})
	if err != nil {
		return nil, err
	}
	out := make([]botsstore.BotGrant, 0, len(page.Items))
	for _, g := range page.Items {
		if g.BotID == botID {
			out = append(out, g)
		}
	}
	return out, nil
}

func (s *Server) replaceBotGrants(ctx context.Context, botID string, grants []botsstore.BotGrant) error {
	if s.grants == nil {
		return nil
	}
	if replacer, ok := s.grants.(botGrantReplacer); ok {
		return replacer.ReplaceForBot(ctx, botID, grants)
	}
	existing, err := s.listBotGrants(ctx, botID)
	if err != nil {
		return err
	}
	for _, old := range existing {
		if err := s.grants.Delete(ctx, old.ID); err != nil && !errors.Is(err, ports.ErrNotFound) {
			return err
		}
	}
	for _, g := range grants {
		if err := s.grants.Put(ctx, g); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) resolveTargetDeviceID(ctx context.Context, bot botsstore.Bot) string {
	// 1. Active bot lease holder wins when leases are wired.
	if s.leases != nil {
		if leaseRow, err := s.leases.Get(ctx, bot.ID); err == nil && strings.TrimSpace(leaseRow.DeviceID) != "" {
			return strings.TrimSpace(leaseRow.DeviceID)
		}
	}
	// 2. Linked non-revoked device for this account (preferring bot's ComputerID if it matches a device).
	if s.devices != nil {
		if bot.ComputerID != nil && strings.TrimSpace(*bot.ComputerID) != "" {
			cid := strings.TrimSpace(*bot.ComputerID)
			if dev, err := s.devices.Get(ctx, cid); err == nil && dev.RevokedAt == nil {
				return dev.ID
			}
		}
		if page, err := s.devices.List(ctx, ports.ListOpts{Limit: 10}); err == nil {
			for _, dev := range page.Items {
				if dev.RevokedAt == nil && strings.TrimSpace(dev.ID) != "" {
					return dev.ID
				}
			}
		}
		return ""
	}
	// 3. Fallback to explicit computer_id when device repo is not wired (unit fakes).
	if bot.ComputerID != nil && strings.TrimSpace(*bot.ComputerID) != "" {
		return strings.TrimSpace(*bot.ComputerID)
	}
	return ""
}

func (s *Server) enqueueBotCommand(
	ctx context.Context,
	accountID string,
	bot botsstore.Bot,
	cmdType string,
	payload any,
) (int64, bool) {
	if s.commands == nil {
		return 0, false
	}
	deviceID := s.resolveTargetDeviceID(ctx, bot)
	if deviceID == "" {
		return 0, false
	}
	rawPayload, err := json.Marshal(payload)
	if err != nil {
		s.logger.Warn("api.api_bots",
			slog.String("account_id", accountID),
			slog.String("bot_id", bot.ID),
			slog.String("run_id", ""),
			slog.String("outcome", "command_marshal_failed"),
		)
		return 0, false
	}
	cmd, err := s.commands.Enqueue(ctx, deviceID, cmdType, rawPayload)
	if err != nil {
		s.logger.Warn("api.api_bots",
			slog.String("account_id", accountID),
			slog.String("bot_id", bot.ID),
			slog.String("run_id", ""),
			slog.String("outcome", "command_enqueue_failed"),
		)
		return 0, false
	}
	return cmd.CSeq, true
}

func (s *Server) maybeForwardLive(w http.ResponseWriter, r *http.Request, accountID string, bot botsstore.Bot) bool {
	if s.forwarder == nil {
		return false
	}
	wantLive := strings.EqualFold(strings.TrimSpace(r.Header.Get(HeaderForwardMode)), "live")
	if !wantLive && s.commands != nil {
		return false
	}
	deviceID := s.resolveTargetDeviceID(r.Context(), bot)
	if deviceID == "" {
		if wantLive {
			s.logOutcome(r.Context(), accountID, bot.ID, "bot_offline")
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeBotOffline, ports.ErrBotOffline)
			return true
		}
		return false
	}
	err := s.forwarder.Forward(w, r, deviceID)
	if err == nil {
		s.logOutcome(r.Context(), accountID, bot.ID, "forwarded_live")
		return true
	}
	if errors.Is(err, ports.ErrBotOffline) {
		s.logOutcome(r.Context(), accountID, bot.ID, "bot_offline")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeBotOffline, ports.ErrBotOffline)
		return true
	}
	httpx.FromError(w, r, err)
	return true
}

func (s *Server) publishConfigChanged(ctx context.Context, accountID, botID string, version, baseVersion int64, op string) {
	if s.bus == nil {
		return
	}
	changedBy := ""
	if p, ok := enforcer.PrincipalFromContext(ctx); ok {
		changedBy = p.UserID
		if changedBy == "" {
			changedBy = p.Subject
		}
	}
	ev := gen.ConfigChangedEvent{
		ObjectType:  "bot",
		ID:          botID,
		Version:     version,
		BaseVersion: baseVersion,
		ChangedBy:   changedBy,
		Operation:   op,
	}
	env := gen.EventEnvelope{
		Type:      string(gen.EventTypeConfigChanged),
		AccountID: accountID,
		DeviceID:  "cloud",
		At:        s.clock.Now().UTC(),
		BotID:     botID,
	}
	payload, err := gen.EncodeEventEnvelope(env, ev)
	if err != nil {
		return
	}
	topic := fmt.Sprintf("account.%s.config.changed", accountID)
	_ = s.bus.Publish(ctx, topic, payload)
}

// ---- Request decoding, validation & response projection ----

func (s *Server) decodeObjectBody(w http.ResponseWriter, r *http.Request) (map[string]json.RawMessage, bool) {
	ctx := r.Context()
	if r.Body == nil {
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("request body is required"))
		return nil, false
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
	if err != nil {
		if httpx.IsBodyTooLarge(err) {
			httpx.ErrorContext(w, ctx, http.StatusRequestEntityTooLarge, httpx.CodePayloadTooLarge, err)
			return nil, false
		}
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("unable to read request body"))
		return nil, false
	}
	if int64(len(body)) > maxBodyBytes {
		httpx.ErrorContext(w, ctx, http.StatusRequestEntityTooLarge, httpx.CodePayloadTooLarge, errors.New("request body exceeds maximum allowed size"))
		return nil, false
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("request body must be a JSON object"))
		return nil, false
	}
	var obj map[string]json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(&obj); err != nil || obj == nil {
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("request body must be a valid JSON object"))
		return nil, false
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("unexpected trailing tokens in request body"))
		return nil, false
	}
	return obj, true
}

func decodeJSONObject(raw json.RawMessage) (map[string]json.RawMessage, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return nil, errors.New("must be a JSON object")
	}
	return obj, nil
}

func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func parseCreateBotPayload(
	raw map[string]json.RawMessage,
	prefix string,
	accountID string,
	clk ports.Clock,
) (botsstore.Bot, *modelselect.ModelSelection, bool, *httpx.FieldError) {
	ptr := func(field string) string { return prefix + "/" + field }

	nameRaw, exists := raw["name"]
	if !exists || isJSONNull(nameRaw) {
		return botsstore.Bot{}, nil, false, &httpx.FieldError{Field: ptr("name"), Message: "name is required"}
	}
	var name string
	if err := json.Unmarshal(nameRaw, &name); err != nil {
		return botsstore.Bot{}, nil, false, &httpx.FieldError{Field: ptr("name"), Message: "name must be a string"}
	}
	name = strings.TrimSpace(name)
	if len(name) == 0 || len(name) > maxNameLength {
		return botsstore.Bot{}, nil, false, &httpx.FieldError{
			Field:   ptr("name"),
			Message: fmt.Sprintf("name must be between 1 and %d characters", maxNameLength),
		}
	}

	botID := botsstore.NewULID(clk)
	if idRaw, ok := raw["id"]; ok && !isJSONNull(idRaw) {
		var customID string
		if err := json.Unmarshal(idRaw, &customID); err != nil {
			return botsstore.Bot{}, nil, false, &httpx.FieldError{Field: ptr("id"), Message: "id must be a string"}
		}
		customID = strings.TrimSpace(customID)
		if !ulidPattern.MatchString(customID) {
			return botsstore.Bot{}, nil, false, &httpx.FieldError{
				Field:   ptr("id"),
				Message: "id must be a valid 26-character Crockford Base32 ULID",
			}
		}
		botID = customID
	}

	placement := defaultPlacement
	if pRaw, ok := raw["placement"]; ok && !isJSONNull(pRaw) {
		if err := json.Unmarshal(pRaw, &placement); err != nil {
			return botsstore.Bot{}, nil, false, &httpx.FieldError{Field: ptr("placement"), Message: "placement must be a string"}
		}
		placement = strings.TrimSpace(placement)
		if !validPlacements[placement] {
			return botsstore.Bot{}, nil, false, &httpx.FieldError{
				Field:   ptr("placement"),
				Message: "placement must be one of host, companion, host_with_failover, local, cloud, hybrid",
			}
		}
	}

	approvalMode := defaultApprovalMode
	if amRaw, ok := raw["approval_mode"]; ok && !isJSONNull(amRaw) {
		if err := json.Unmarshal(amRaw, &approvalMode); err != nil {
			return botsstore.Bot{}, nil, false, &httpx.FieldError{Field: ptr("approval_mode"), Message: "approval_mode must be a string"}
		}
		approvalMode = strings.TrimSpace(approvalMode)
		if !validApprovalModes[approvalMode] {
			return botsstore.Bot{}, nil, false, &httpx.FieldError{
				Field:   ptr("approval_mode"),
				Message: "approval_mode must be one of ask, auto, full, safe, normal, ask_all, full_auto",
			}
		}
	}

	var avatar *string
	if avRaw, ok := raw["avatar"]; ok && !isJSONNull(avRaw) {
		var av string
		if err := json.Unmarshal(avRaw, &av); err != nil {
			return botsstore.Bot{}, nil, false, &httpx.FieldError{Field: ptr("avatar"), Message: "avatar must be a string or null"}
		}
		if len(av) > maxAvatarLength {
			return botsstore.Bot{}, nil, false, &httpx.FieldError{Field: ptr("avatar"), Message: fmt.Sprintf("avatar exceeds %d characters", maxAvatarLength)}
		}
		if av != "" {
			avatar = &av
		}
	}

	var instructions string
	if insRaw, ok := raw["instructions"]; ok && !isJSONNull(insRaw) {
		if err := json.Unmarshal(insRaw, &instructions); err != nil {
			return botsstore.Bot{}, nil, false, &httpx.FieldError{Field: ptr("instructions"), Message: "instructions must be a string"}
		}
		if len(instructions) > maxInstructionsBytes {
			return botsstore.Bot{}, nil, false, &httpx.FieldError{Field: ptr("instructions"), Message: fmt.Sprintf("instructions exceeds %d bytes", maxInstructionsBytes)}
		}
	}

	var computerID *string
	if cidRaw, ok := raw["computer_id"]; ok && !isJSONNull(cidRaw) {
		var cid string
		if err := json.Unmarshal(cidRaw, &cid); err != nil {
			return botsstore.Bot{}, nil, false, &httpx.FieldError{Field: ptr("computer_id"), Message: "computer_id must be a string or null"}
		}
		cid = strings.TrimSpace(cid)
		if len(cid) > maxComputerIDLength {
			return botsstore.Bot{}, nil, false, &httpx.FieldError{Field: ptr("computer_id"), Message: fmt.Sprintf("computer_id exceeds %d characters", maxComputerIDLength)}
		}
		if cid != "" {
			computerID = &cid
		}
	}

	memoryOn := true
	if memRaw, ok := raw["memory_on"]; ok && !isJSONNull(memRaw) {
		if err := json.Unmarshal(memRaw, &memoryOn); err != nil {
			return botsstore.Bot{}, nil, false, &httpx.FieldError{Field: ptr("memory_on"), Message: "memory_on must be a boolean"}
		}
	}

	modelsJSON := botsstore.JSON("{}")
	if modRaw, ok := raw["models"]; ok && !isJSONNull(modRaw) {
		var modMap map[string]any
		if err := json.Unmarshal(modRaw, &modMap); err != nil || modMap == nil {
			return botsstore.Bot{}, nil, false, &httpx.FieldError{Field: ptr("models"), Message: "models must be a JSON object"}
		}
		delete(modMap, defaultSelectionModelsKey)
		encoded, err := json.Marshal(modMap)
		if err != nil {
			return botsstore.Bot{}, nil, false, &httpx.FieldError{Field: ptr("models"), Message: "models must be serializable JSON"}
		}
		modelsJSON = botsstore.JSON(encoded)
	}

	var (
		sel    *modelselect.ModelSelection
		hasSel bool
	)
	if selRaw, ok := raw["default_selection"]; ok {
		hasSel = true
		if !isJSONNull(selRaw) {
			parsedSel, serr := parseModelSelection(selRaw, ptr("default_selection"))
			if serr != nil {
				return botsstore.Bot{}, nil, false, serr
			}
			sel = &parsedSel
		}
	}

	bot := botsstore.Bot{
		ID:           botID,
		AccountID:    accountID,
		Name:         name,
		Avatar:       avatar,
		Instructions: instructions,
		Models:       modelsJSON,
		ComputerID:   computerID,
		Placement:    placement,
		ApprovalMode: approvalMode,
		MemoryOn:     memoryOn,
		Version:      1,
		CreatedAt:    clk.Now().UTC(),
	}
	return bot, sel, hasSel, nil
}

func applyUpdateBotPatch(
	existing botsstore.Bot,
	raw map[string]json.RawMessage,
) (botsstore.Bot, *modelselect.ModelSelection, bool, *httpx.FieldError) {
	updated := existing
	changed := false

	if nameRaw, ok := raw["name"]; ok {
		changed = true
		if isJSONNull(nameRaw) {
			return botsstore.Bot{}, nil, false, &httpx.FieldError{Field: "/name", Message: "name cannot be null"}
		}
		var name string
		if err := json.Unmarshal(nameRaw, &name); err != nil {
			return botsstore.Bot{}, nil, false, &httpx.FieldError{Field: "/name", Message: "name must be a string"}
		}
		name = strings.TrimSpace(name)
		if len(name) == 0 || len(name) > maxNameLength {
			return botsstore.Bot{}, nil, false, &httpx.FieldError{Field: "/name", Message: fmt.Sprintf("name must be between 1 and %d characters", maxNameLength)}
		}
		updated.Name = name
	}

	if avRaw, ok := raw["avatar"]; ok {
		changed = true
		if isJSONNull(avRaw) {
			updated.Avatar = nil
		} else {
			var av string
			if err := json.Unmarshal(avRaw, &av); err != nil {
				return botsstore.Bot{}, nil, false, &httpx.FieldError{Field: "/avatar", Message: "avatar must be a string or null"}
			}
			if len(av) > maxAvatarLength {
				return botsstore.Bot{}, nil, false, &httpx.FieldError{Field: "/avatar", Message: fmt.Sprintf("avatar exceeds %d characters", maxAvatarLength)}
			}
			if av == "" {
				updated.Avatar = nil
			} else {
				updated.Avatar = &av
			}
		}
	}

	if insRaw, ok := raw["instructions"]; ok {
		changed = true
		if isJSONNull(insRaw) {
			return botsstore.Bot{}, nil, false, &httpx.FieldError{Field: "/instructions", Message: "instructions must be a string"}
		}
		var ins string
		if err := json.Unmarshal(insRaw, &ins); err != nil {
			return botsstore.Bot{}, nil, false, &httpx.FieldError{Field: "/instructions", Message: "instructions must be a string"}
		}
		if len(ins) > maxInstructionsBytes {
			return botsstore.Bot{}, nil, false, &httpx.FieldError{Field: "/instructions", Message: fmt.Sprintf("instructions exceeds %d bytes", maxInstructionsBytes)}
		}
		updated.Instructions = ins
	}

	if cidRaw, ok := raw["computer_id"]; ok {
		changed = true
		if isJSONNull(cidRaw) {
			updated.ComputerID = nil
		} else {
			var cid string
			if err := json.Unmarshal(cidRaw, &cid); err != nil {
				return botsstore.Bot{}, nil, false, &httpx.FieldError{Field: "/computer_id", Message: "computer_id must be a string or null"}
			}
			cid = strings.TrimSpace(cid)
			if len(cid) > maxComputerIDLength {
				return botsstore.Bot{}, nil, false, &httpx.FieldError{Field: "/computer_id", Message: fmt.Sprintf("computer_id exceeds %d characters", maxComputerIDLength)}
			}
			if cid == "" {
				updated.ComputerID = nil
			} else {
				updated.ComputerID = &cid
			}
		}
	}

	if pRaw, ok := raw["placement"]; ok {
		changed = true
		if isJSONNull(pRaw) {
			return botsstore.Bot{}, nil, false, &httpx.FieldError{Field: "/placement", Message: "placement must be a string"}
		}
		var p string
		if err := json.Unmarshal(pRaw, &p); err != nil {
			return botsstore.Bot{}, nil, false, &httpx.FieldError{Field: "/placement", Message: "placement must be a string"}
		}
		p = strings.TrimSpace(p)
		if !validPlacements[p] {
			return botsstore.Bot{}, nil, false, &httpx.FieldError{Field: "/placement", Message: "placement must be one of host, companion, host_with_failover, local, cloud, hybrid"}
		}
		updated.Placement = p
	}

	if amRaw, ok := raw["approval_mode"]; ok {
		changed = true
		if isJSONNull(amRaw) {
			return botsstore.Bot{}, nil, false, &httpx.FieldError{Field: "/approval_mode", Message: "approval_mode must be a string"}
		}
		var am string
		if err := json.Unmarshal(amRaw, &am); err != nil {
			return botsstore.Bot{}, nil, false, &httpx.FieldError{Field: "/approval_mode", Message: "approval_mode must be a string"}
		}
		am = strings.TrimSpace(am)
		if !validApprovalModes[am] {
			return botsstore.Bot{}, nil, false, &httpx.FieldError{Field: "/approval_mode", Message: "approval_mode must be one of ask, auto, full, safe, normal, ask_all, full_auto"}
		}
		updated.ApprovalMode = am
	}

	if memRaw, ok := raw["memory_on"]; ok {
		changed = true
		if isJSONNull(memRaw) {
			return botsstore.Bot{}, nil, false, &httpx.FieldError{Field: "/memory_on", Message: "memory_on must be a boolean"}
		}
		var mem bool
		if err := json.Unmarshal(memRaw, &mem); err != nil {
			return botsstore.Bot{}, nil, false, &httpx.FieldError{Field: "/memory_on", Message: "memory_on must be a boolean"}
		}
		updated.MemoryOn = mem
	}

	existingSel := extractDefaultSelection(existing.Models)

	if modRaw, ok := raw["models"]; ok {
		changed = true
		if isJSONNull(modRaw) {
			updated.Models = botsstore.JSON("{}")
		} else {
			var modMap map[string]any
			if err := json.Unmarshal(modRaw, &modMap); err != nil || modMap == nil {
				return botsstore.Bot{}, nil, false, &httpx.FieldError{Field: "/models", Message: "models must be a JSON object"}
			}
			delete(modMap, defaultSelectionModelsKey)
			encoded, err := json.Marshal(modMap)
			if err != nil {
				return botsstore.Bot{}, nil, false, &httpx.FieldError{Field: "/models", Message: "models must be serializable JSON"}
			}
			updated.Models = botsstore.JSON(encoded)
		}
		// Preserve existing default_selection unless explicitly updated below.
		if existingSel != nil {
			updated.Models = setDefaultSelectionInModels(updated.Models, existingSel)
		}
	}

	var (
		newSel     *modelselect.ModelSelection
		selUpdated bool
	)
	if selRaw, ok := raw["default_selection"]; ok {
		changed = true
		selUpdated = true
		if isJSONNull(selRaw) {
			updated.Models = setDefaultSelectionInModels(updated.Models, nil)
		} else {
			parsedSel, serr := parseModelSelection(selRaw, "/default_selection")
			if serr != nil {
				return botsstore.Bot{}, nil, false, serr
			}
			newSel = &parsedSel
			updated.Models = setDefaultSelectionInModels(updated.Models, newSel)
		}
	}

	if !changed {
		return botsstore.Bot{}, nil, false, &httpx.FieldError{
			Field:   "/",
			Message: "at least one updatable field is required",
		}
	}

	return updated, newSel, selUpdated, nil
}

func parseModelSelection(raw json.RawMessage, pointer string) (modelselect.ModelSelection, *httpx.FieldError) {
	obj, err := decodeJSONObject(raw)
	if err != nil {
		return modelselect.ModelSelection{}, &httpx.FieldError{
			Field:   pointer,
			Message: "default_selection must be a JSON object",
		}
	}
	for k := range obj {
		switch k {
		case "mode", "model_ref", "profile_id", "profile_text", "reasoning_effort":
		default:
			return modelselect.ModelSelection{}, &httpx.FieldError{
				Field:   pointer + "/" + k,
				Message: fmt.Sprintf("unknown field %q in default_selection", k),
			}
		}
	}

	var sel modelselect.ModelSelection
	modeRaw, ok := obj["mode"]
	if !ok || isJSONNull(modeRaw) {
		return modelselect.ModelSelection{}, &httpx.FieldError{
			Field:   pointer + "/mode",
			Message: "mode is required and must be one of cloud, profile, manual",
		}
	}
	var modeStr string
	if err := json.Unmarshal(modeRaw, &modeStr); err != nil {
		return modelselect.ModelSelection{}, &httpx.FieldError{
			Field:   pointer + "/mode",
			Message: "mode must be a string",
		}
	}
	sel.Mode = modelselect.SelectionMode(strings.TrimSpace(modeStr))
	if sel.Mode != modelselect.SelectionModeCloud && sel.Mode != modelselect.SelectionModeProfile && sel.Mode != modelselect.SelectionModeManual {
		return modelselect.ModelSelection{}, &httpx.FieldError{
			Field:   pointer + "/mode",
			Message: "mode must be one of cloud, profile, manual",
		}
	}

	if mrRaw, ok := obj["model_ref"]; ok && !isJSONNull(mrRaw) {
		var mr string
		if err := json.Unmarshal(mrRaw, &mr); err != nil {
			return modelselect.ModelSelection{}, &httpx.FieldError{Field: pointer + "/model_ref", Message: "model_ref must be a string"}
		}
		sel.ModelRef = strings.TrimSpace(mr)
	}
	if pidRaw, ok := obj["profile_id"]; ok && !isJSONNull(pidRaw) {
		var pid string
		if err := json.Unmarshal(pidRaw, &pid); err != nil {
			return modelselect.ModelSelection{}, &httpx.FieldError{Field: pointer + "/profile_id", Message: "profile_id must be a string"}
		}
		sel.ProfileID = strings.TrimSpace(pid)
	}
	if ptRaw, ok := obj["profile_text"]; ok && !isJSONNull(ptRaw) {
		var pt string
		if err := json.Unmarshal(ptRaw, &pt); err != nil {
			return modelselect.ModelSelection{}, &httpx.FieldError{Field: pointer + "/profile_text", Message: "profile_text must be a string"}
		}
		sel.ProfileText = strings.TrimSpace(pt)
	}
	if reRaw, ok := obj["reasoning_effort"]; ok && !isJSONNull(reRaw) {
		var re string
		if err := json.Unmarshal(reRaw, &re); err != nil {
			return modelselect.ModelSelection{}, &httpx.FieldError{Field: pointer + "/reasoning_effort", Message: "reasoning_effort must be a string"}
		}
		sel.ReasoningEffort = modelselect.ReasoningEffort(strings.TrimSpace(re))
		if !sel.ReasoningEffort.Valid() {
			return modelselect.ModelSelection{}, &httpx.FieldError{
				Field:   pointer + "/reasoning_effort",
				Message: "reasoning_effort must be one of auto, none, low, medium, high, max",
			}
		}
	}

	if err := modelselect.ValidateModelSelection(sel); err != nil {
		fieldPtr := pointer
		switch sel.Mode {
		case modelselect.SelectionModeManual:
			if sel.ProfileID != "" {
				fieldPtr = pointer + "/profile_id"
			} else if sel.ProfileText != "" {
				fieldPtr = pointer + "/profile_text"
			} else {
				fieldPtr = pointer + "/model_ref"
			}
		case modelselect.SelectionModeProfile:
			if sel.ModelRef != "" {
				fieldPtr = pointer + "/model_ref"
			} else if sel.ProfileID == "" && sel.ProfileText == "" {
				fieldPtr = pointer + "/profile_id"
			} else if sel.ProfileText != "" && sel.ProfileID == "" {
				fieldPtr = pointer + "/profile_text"
			}
		case modelselect.SelectionModeCloud:
			if sel.ModelRef != "" {
				fieldPtr = pointer + "/model_ref"
			} else if sel.ProfileID != "" {
				fieldPtr = pointer + "/profile_id"
			} else if sel.ProfileText != "" {
				fieldPtr = pointer + "/profile_text"
			}
		}
		return modelselect.ModelSelection{}, &httpx.FieldError{
			Field:   fieldPtr,
			Message: err.Error(),
		}
	}

	return sel, nil
}

func parseOptionalBaseVersion(raw map[string]json.RawMessage) (int64, bool, *httpx.FieldError) {
	for _, key := range []string{"base_version", "version"} {
		vRaw, ok := raw[key]
		if !ok || isJSONNull(vRaw) {
			continue
		}
		var v int64
		if err := json.Unmarshal(vRaw, &v); err != nil || v < 1 {
			return 0, false, &httpx.FieldError{
				Field:   "/" + key,
				Message: key + " must be a positive integer",
			}
		}
		return v, true, nil
	}
	return 0, false, nil
}

func parsePutBotGrantsBody(
	raw map[string]json.RawMessage,
	accountID string,
	botID string,
	clk ports.Clock,
) ([]botsstore.BotGrant, *httpx.FieldError) {
	if grantsRaw, ok := raw["grants"]; ok {
		return parseGrantsFromField(grantsRaw, "/grants", accountID, botID, clk, false)
	}
	if itemsRaw, ok := raw["items"]; ok {
		return parseGrantsFromField(itemsRaw, "/items", accountID, botID, clk, false)
	}

	// Support DESIGN §17 grouped map shape: {mcp: [...], skills: [...], builtin: [...]}.
	groupedKeys := []string{"mcp", "skills", "skill", "builtin", "tools", "tool", "delegate", "sites", "site", "channels", "plugins", "routines"}
	var out []botsstore.BotGrant
	seen := make(map[string]bool)
	foundGroup := false
	for _, gk := range groupedKeys {
		arrRaw, ok := raw[gk]
		if !ok {
			continue
		}
		foundGroup = true
		var refs []string
		if err := json.Unmarshal(arrRaw, &refs); err != nil {
			return nil, &httpx.FieldError{
				Field:   "/" + gk,
				Message: gk + " must be an array of strings",
			}
		}
		for i, ref := range refs {
			ref = strings.TrimSpace(ref)
			if len(ref) == 0 || len(ref) > maxGrantRefLength {
				return nil, &httpx.FieldError{
					Field:   fmt.Sprintf("/%s/%d", gk, i),
					Message: fmt.Sprintf("grant ref must be between 1 and %d characters", maxGrantRefLength),
				}
			}
			dedupKey := gk + "\x00" + ref
			if seen[dedupKey] {
				continue
			}
			seen[dedupKey] = true
			out = append(out, botsstore.BotGrant{
				ID:        botsstore.NewULID(clk),
				AccountID: accountID,
				BotID:     botID,
				Kind:      gk,
				Ref:       ref,
			})
		}
	}
	if !foundGroup {
		return nil, &httpx.FieldError{
			Field:   "/grants",
			Message: "grants array is required",
		}
	}
	if len(out) > maxGrantsPerBot {
		return nil, &httpx.FieldError{
			Field:   "/grants",
			Message: fmt.Sprintf("at most %d grants are allowed per bot", maxGrantsPerBot),
		}
	}
	return out, nil
}

func parseGrantsFromField(
	raw json.RawMessage,
	pointer string,
	accountID string,
	botID string,
	clk ports.Clock,
	stripSecrets bool,
) ([]botsstore.BotGrant, *httpx.FieldError) {
	if isJSONNull(raw) {
		return nil, &httpx.FieldError{Field: pointer, Message: "grants must be an array"}
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, &httpx.FieldError{Field: pointer, Message: "grants must be an array"}
	}
	if len(entries) > maxGrantsPerBot {
		return nil, &httpx.FieldError{
			Field:   pointer,
			Message: fmt.Sprintf("at most %d grants are allowed per bot", maxGrantsPerBot),
		}
	}

	out := make([]botsstore.BotGrant, 0, len(entries))
	seen := make(map[string]bool, len(entries))
	for i, entryRaw := range entries {
		itemPtr := fmt.Sprintf("%s/%d", pointer, i)
		obj, err := decodeJSONObject(entryRaw)
		if err != nil {
			return nil, &httpx.FieldError{Field: itemPtr, Message: "grant item must be a JSON object"}
		}

		kindRaw, ok := obj["kind"]
		if !ok || isJSONNull(kindRaw) {
			return nil, &httpx.FieldError{Field: itemPtr + "/kind", Message: "kind is required"}
		}
		var kind string
		if err := json.Unmarshal(kindRaw, &kind); err != nil {
			return nil, &httpx.FieldError{Field: itemPtr + "/kind", Message: "kind must be a string"}
		}
		kind = strings.ToLower(strings.TrimSpace(kind))
		if !grantKindPattern.MatchString(kind) {
			return nil, &httpx.FieldError{Field: itemPtr + "/kind", Message: "kind must match ^[a-z][a-z0-9_.-]{0,63}$"}
		}

		refRaw, ok := obj["ref"]
		if !ok || isJSONNull(refRaw) {
			return nil, &httpx.FieldError{Field: itemPtr + "/ref", Message: "ref is required"}
		}
		var ref string
		if err := json.Unmarshal(refRaw, &ref); err != nil {
			return nil, &httpx.FieldError{Field: itemPtr + "/ref", Message: "ref must be a string"}
		}
		ref = strings.TrimSpace(ref)
		if len(ref) == 0 || len(ref) > maxGrantRefLength {
			return nil, &httpx.FieldError{Field: itemPtr + "/ref", Message: fmt.Sprintf("ref must be between 1 and %d characters", maxGrantRefLength)}
		}

		if stripSecrets && (kind == "credential" || kind == "secret") {
			continue
		}

		dedupKey := kind + "\x00" + ref
		if seen[dedupKey] {
			continue
		}
		seen[dedupKey] = true

		out = append(out, botsstore.BotGrant{
			ID:        botsstore.NewULID(clk),
			AccountID: accountID,
			BotID:     botID,
			Kind:      kind,
			Ref:       ref,
		})
	}
	return out, nil
}

func extractBotListFilter(r *http.Request) map[string]string {
	q := r.URL.Query()
	filter := make(map[string]string)
	for _, key := range []string{"name", "placement", "approval_mode", "computer_id", "memory_on"} {
		if val := strings.TrimSpace(q.Get(key)); val != "" {
			filter[key] = val
		}
	}
	return filter
}

func setDefaultSelectionInModels(modelsJSON botsstore.JSON, sel *modelselect.ModelSelection) botsstore.JSON {
	m := parseModelsMap(modelsJSON)
	if sel == nil {
		delete(m, defaultSelectionModelsKey)
	} else {
		m[defaultSelectionModelsKey] = sel
	}
	encoded, err := json.Marshal(m)
	if err != nil {
		return modelsJSON
	}
	return botsstore.JSON(encoded)
}

func extractDefaultSelection(modelsJSON botsstore.JSON) *modelselect.ModelSelection {
	m := parseModelsMap(modelsJSON)
	rawVal, ok := m[defaultSelectionModelsKey]
	if !ok || rawVal == nil {
		return nil
	}
	encoded, err := json.Marshal(rawVal)
	if err != nil {
		return nil
	}
	var sel modelselect.ModelSelection
	if err := json.Unmarshal(encoded, &sel); err != nil {
		return nil
	}
	if sel.Mode == "" {
		return nil
	}
	return &sel
}

func parseModelsMap(modelsJSON botsstore.JSON) map[string]any {
	if len(bytes.TrimSpace(modelsJSON)) == 0 {
		return map[string]any{}
	}
	var m map[string]any
	if err := json.Unmarshal(modelsJSON, &m); err != nil || m == nil {
		return map[string]any{}
	}
	return m
}

func scrubModelsJSON(modelsJSON botsstore.JSON) botsstore.JSON {
	m := parseModelsMap(modelsJSON)
	scrubbed := scrubMap(m)
	encoded, err := json.Marshal(scrubbed)
	if err != nil {
		return botsstore.JSON("{}")
	}
	return botsstore.JSON(encoded)
}

func scrubMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		if isSecretKey(k) {
			continue
		}
		switch typed := v.(type) {
		case map[string]any:
			out[k] = scrubMap(typed)
		case []any:
			cleaned := make([]any, 0, len(typed))
			for _, elem := range typed {
				if sub, ok := elem.(map[string]any); ok {
					cleaned = append(cleaned, scrubMap(sub))
				} else {
					cleaned = append(cleaned, elem)
				}
			}
			out[k] = cleaned
		default:
			out[k] = v
		}
	}
	return out
}

func isSecretKey(k string) bool {
	lower := strings.ToLower(strings.TrimSpace(k))
	if secretFieldNames[lower] {
		return true
	}
	return strings.Contains(lower, "secret") ||
		strings.Contains(lower, "password") ||
		strings.Contains(lower, "api_key") ||
		strings.Contains(lower, "private_key") ||
		strings.HasSuffix(lower, "_token")
}

func (s *Server) toGenBot(
	bot botsstore.Bot,
	grants []botsstore.BotGrant,
	cmdCSeq *int64,
	exportedAt *time.Time,
) gen.Bot {
	id := bot.ID
	name := bot.Name
	instructions := bot.Instructions
	placement := bot.Placement
	approvalMode := bot.ApprovalMode
	memoryOn := bot.MemoryOn
	version := bot.Version
	createdAt := bot.CreatedAt.UTC()

	modelsMap := parseModelsMap(bot.Models)
	sel := extractDefaultSelection(bot.Models)
	delete(modelsMap, defaultSelectionModelsKey)

	out := gen.Bot{
		Id:           &id,
		Name:         &name,
		Avatar:       bot.Avatar,
		Instructions: &instructions,
		Models:       modelsMap,
		ComputerId:   bot.ComputerID,
		Placement:    &placement,
		ApprovalMode: &approvalMode,
		MemoryOn:     &memoryOn,
		Version:      &version,
		CreatedAt:    &createdAt,
		DeletedAt:    bot.DeletedAt,
		CommandCseq:  cmdCSeq,
		ExportedAt:   exportedAt,
	}

	if sel != nil {
		genSel := toGenModelSelection(*sel)
		out.DefaultSelection = &genSel
	}

	if grants != nil {
		sorted := make([]botsstore.BotGrant, len(grants))
		copy(sorted, grants)
		sort.Slice(sorted, func(i, j int) bool {
			if sorted[i].Kind != sorted[j].Kind {
				return sorted[i].Kind < sorted[j].Kind
			}
			return sorted[i].Ref < sorted[j].Ref
		})
		genGrants := make([]gen.BotGrant, 0, len(sorted))
		for _, g := range sorted {
			gid := g.ID
			bid := g.BotID
			genGrants = append(genGrants, gen.BotGrant{
				Id:    &gid,
				BotId: &bid,
				Kind:  g.Kind,
				Ref:   g.Ref,
			})
		}
		out.Grants = &genGrants
	}

	return out
}

func toGenModelSelection(sel modelselect.ModelSelection) gen.ModelSelection {
	out := gen.ModelSelection{
		Mode: gen.ModelSelectionMode(sel.Mode),
	}
	if sel.ModelRef != "" {
		v := sel.ModelRef
		out.ModelRef = &v
	}
	if sel.ProfileID != "" {
		v := sel.ProfileID
		out.ProfileId = &v
	}
	if sel.ProfileText != "" {
		v := sel.ProfileText
		out.ProfileText = &v
	}
	if sel.ReasoningEffort != "" {
		v := gen.ModelSelectionReasoningEffort(sel.ReasoningEffort)
		out.ReasoningEffort = &v
	}
	return out
}

func (s *Server) writeVersionConflict(w http.ResponseWriter, r *http.Request, accountID, botID string, currentVersion, baseVersion int64) {
	s.logOutcome(r.Context(), accountID, botID, "version_conflict")
	httpx.ErrorContext(w, r.Context(), http.StatusConflict, httpx.CodeConflict,
		fmt.Errorf("bot version mismatch: current=%d base=%d", currentVersion, baseVersion))
}

func (s *Server) writeStoreError(w http.ResponseWriter, r *http.Request, accountID, botID, op string, err error) {
	outcome := op + "_error"
	switch {
	case errors.Is(err, ports.ErrNotFound):
		outcome = op + "_not_found"
	case errors.Is(err, ports.ErrConflict):
		outcome = op + "_conflict"
	case errors.Is(err, ports.ErrInvalidInput):
		outcome = op + "_invalid_input"
	}
	s.logOutcome(r.Context(), accountID, botID, outcome)
	httpx.FromError(w, r, err)
}

func (s *Server) writeJSON(w http.ResponseWriter, status int, payload any) {
	buildinfo.WriteHealthHeader(w)
	_ = httpx.WriteJSON(w, status, payload)
}

func (s *Server) logOutcome(ctx context.Context, accountID, botID, outcome string) {
	if s.logger == nil {
		return
	}
	s.logger.InfoContext(ctx, "api.api_bots",
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	)
}

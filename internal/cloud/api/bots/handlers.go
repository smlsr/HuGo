package bots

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
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/hugo-ai/hugo/api/gen"
	enforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/lease"
	"github.com/hugo-ai/hugo/internal/httpx"
	botsstore "github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/store/inferencetiers"
	jevstore "github.com/hugo-ai/hugo/internal/store/jevrouting"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

const (
	// CodeModelPolicyViolation is the RFC 7807 Problem code returned when a
	// bot's default_selection violates the account/role/bot model policy (CR-010).
	CodeModelPolicyViolation = "model_policy_violation"

	// CodeBotLimit is the RFC 7807 Problem code returned when creating or
	// importing a bot would exceed the account's MaxBots entitlement ceiling.
	CodeBotLimit = "bot_limit"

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
	errServiceUnavailable = errors.New("bots: service unavailable")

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

// DeviceResolver resolves the target device ID for a bot (for example from a
// lease manager or placement router). Returning an empty deviceID falls through
// to lease/computer/device lookup.
type DeviceResolver interface {
	ResolveDevice(ctx context.Context, bot botsstore.Bot) (string, error)
}

// EntitlementChecker checks whether an account may create another bot given its
// current active bot count. A non-positive limit indicates unlimited.
type EntitlementChecker interface {
	CheckMaxBots(ctx context.Context, accountID string, activeBotCount int) (limit int, exceeded bool, err error)
}

// Config supplies the port dependencies for the cloud bots HTTP handlers.
type Config struct {
	Bots   ports.BotRepo[botsstore.Bot]
	Grants ports.Repo[botsstore.BotGrant]
	Tx     ports.Tx

	Commands       ports.Commands
	Forwarder      ports.Forwarder
	Devices        ports.DeviceRepo[devices.Device]
	Leases         ports.BotLeaseRepo[devices.BotLease]
	Computers      ports.ComputerRepo[computers.Computer]
	DeviceResolver DeviceResolver
	Entitlements   EntitlementChecker
	Idempotency    ports.Repo[httpx.IdempotencyRecord]
	Bus            ports.Bus

	Enforcer         *enforcer.Enforcer
	AppEnforcer      app.Enforcer
	EnforceInHandler bool
	DisableAuthz     bool
	Auditor          enforcer.AuditRecorder

	ModelPolicies modelselect.AccountModelPolicyRepo
	ModelProfiles modelselect.ModelProfileRepo

	Clock  ports.Clock
	Logger *slog.Logger
}

type botIdemInflight struct {
	done   chan struct{}
	record *httpx.IdempotencyRecord
}

type sharedLockEntry struct {
	mu   sync.Mutex
	refs int
}

type botLimitError struct {
	limit   int
	current int
}

func (e *botLimitError) Error() string {
	return fmt.Sprintf("bot limit reached (%d/%d)", e.current, e.limit)
}

// Server implements the 11 bots operations of gen.ServerInterface and delegates
// all other operations to an optional embedded gen.ServerInterface.
type Server struct {
	gen.ServerInterface

	bots           ports.BotRepo[botsstore.Bot]
	grants         ports.Repo[botsstore.BotGrant]
	tx             ports.Tx
	commands       ports.Commands
	forwarder      ports.Forwarder
	devices        ports.DeviceRepo[devices.Device]
	leases         ports.BotLeaseRepo[devices.BotLease]
	computers      ports.ComputerRepo[computers.Computer]
	deviceResolver DeviceResolver
	entitlements   EntitlementChecker
	idempotency    ports.Repo[httpx.IdempotencyRecord]
	bus            ports.Bus
	enforcer       *enforcer.Enforcer
	appEnforcer    app.Enforcer
	disableAuthz   bool
	auditor        enforcer.AuditRecorder
	modelPolicies  modelselect.AccountModelPolicyRepo
	modelProfiles  modelselect.ModelProfileRepo
	clock          ports.Clock
	logger         *slog.Logger

	// Optional lazy references wired by WireApp so late-registered ports on
	// app.App (Forwarder, Commands, Enforcer, Bus, Repos) are never snapshotted
	// as nil during cmd/hugo-cloud/wire.go registration order.
	cloudApp            *app.App
	sqlDB               *gorm.DB
	sqlBotsBacked       bool
	botsDialect         botsstore.Dialect
	devicesDialect      devices.Dialect
	computersDialect    computers.Dialect
	defaultCommands     ports.Commands
	defaultComputers    ports.ComputerRepo[computers.Computer]
	defaultEntitlements EntitlementChecker

	lockMu       sync.Mutex
	botLocks     map[string]*sharedLockEntry
	accountLocks map[string]*sharedLockEntry

	idemMu       sync.Mutex
	idemInflight map[string]*botIdemInflight
}

// NewServer validates cfg and constructs a bots API Server.
// In cloud mode (default), Casbin authorization is always enforced fail-closed
// inside every handler unless DisableAuthz is set (via NewLocalServer).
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
	appEnf := cfg.AppEnforcer
	if appEnf == nil && cfg.Enforcer != nil {
		appEnf = cfg.Enforcer
	}
	return &Server{
		ServerInterface: gen.Unimplemented{},
		bots:            cfg.Bots,
		grants:          cfg.Grants,
		tx:              cfg.Tx,
		commands:        cfg.Commands,
		forwarder:       cfg.Forwarder,
		devices:         cfg.Devices,
		leases:          cfg.Leases,
		computers:       cfg.Computers,
		deviceResolver:  cfg.DeviceResolver,
		entitlements:    cfg.Entitlements,
		idempotency:     cfg.Idempotency,
		bus:             cfg.Bus,
		enforcer:        cfg.Enforcer,
		appEnforcer:     appEnf,
		disableAuthz:    cfg.DisableAuthz,
		auditor:         cfg.Auditor,
		modelPolicies:   cfg.ModelPolicies,
		modelProfiles:   cfg.ModelProfiles,
		clock:           clk,
		logger:          logger,
		botLocks:        make(map[string]*sharedLockEntry),
		accountLocks:    make(map[string]*sharedLockEntry),
		idemInflight:    make(map[string]*botIdemInflight),
	}, nil
}

// NewLocalServer constructs a bots Server suitable for local hugod reuse
// without cloud-only command queueing or Casbin middleware.
func NewLocalServer(cfg Config) (*Server, error) {
	cfg.DisableAuthz = true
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
	return &wrappedServer{
		ServerInterface: base,
		bots:            srv,
	}
}

type wrappedServer struct {
	gen.ServerInterface
	bots *Server
}

func (w *wrappedServer) ListBots(rw http.ResponseWriter, r *http.Request, p gen.ListBotsParams) {
	w.bots.ListBots(rw, r, p)
}
func (w *wrappedServer) CreateBot(rw http.ResponseWriter, r *http.Request, p gen.CreateBotParams) {
	w.bots.CreateBot(rw, r, p)
}
func (w *wrappedServer) ImportBot(rw http.ResponseWriter, r *http.Request, p gen.ImportBotParams) {
	w.bots.ImportBot(rw, r, p)
}
func (w *wrappedServer) GetBot(rw http.ResponseWriter, r *http.Request, id string) {
	w.bots.GetBot(rw, r, id)
}
func (w *wrappedServer) UpdateBot(rw http.ResponseWriter, r *http.Request, id string, p gen.UpdateBotParams) {
	w.bots.UpdateBot(rw, r, id, p)
}
func (w *wrappedServer) DeleteBot(rw http.ResponseWriter, r *http.Request, id string, p gen.DeleteBotParams) {
	w.bots.DeleteBot(rw, r, id, p)
}
func (w *wrappedServer) PutBotInstructions(rw http.ResponseWriter, r *http.Request, id string, p gen.PutBotInstructionsParams) {
	w.bots.PutBotInstructions(rw, r, id, p)
}
func (w *wrappedServer) GetBotGrants(rw http.ResponseWriter, r *http.Request, id string) {
	w.bots.GetBotGrants(rw, r, id)
}
func (w *wrappedServer) PutBotGrants(rw http.ResponseWriter, r *http.Request, id string, p gen.PutBotGrantsParams) {
	w.bots.PutBotGrants(rw, r, id, p)
}
func (w *wrappedServer) SetBotPlacement(rw http.ResponseWriter, r *http.Request, id string, p gen.SetBotPlacementParams) {
	w.bots.SetBotPlacement(rw, r, id, p)
}
func (w *wrappedServer) ExportBot(rw http.ResponseWriter, r *http.Request, id string, p gen.ExportBotParams) {
	w.bots.ExportBot(rw, r, id, p)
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
		botsRepo            ports.BotRepo[botsstore.Bot]
		grantsRepo          ports.Repo[botsstore.BotGrant]
		txRunner            ports.Tx
		deviceRepo          ports.DeviceRepo[devices.Device]
		leaseRepo           ports.BotLeaseRepo[devices.BotLease]
		defaultCommands     ports.Commands
		defaultComputers    ports.ComputerRepo[computers.Computer]
		defaultEntitlements EntitlementChecker
		sqlDB               *gorm.DB
		sqlBotsBacked       bool
		botsDialect         botsstore.Dialect
		devicesDialect      devices.Dialect
		computersDialect    computers.Dialect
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

	if rawCore, ok := a.Repos.Lookup("core.store"); ok {
		if coreStore, ok := rawCore.(*corestore.Store); ok && coreStore != nil && coreStore.DB() != nil {
			sqlDB = coreStore.DB()
			bDialect := botsstore.DialectPostgres
			dDialect := devices.DialectPostgres
			cDialect := computers.DialectPostgres
			if coreStore.Dialect() == corestore.DialectSQLite {
				bDialect = botsstore.DialectSQLite
				dDialect = devices.DialectSQLite
				cDialect = computers.DialectSQLite
			}
			botsDialect = bDialect
			devicesDialect = dDialect
			computersDialect = cDialect

			if botsRepo == nil {
				bStore, err := botsstore.New(
					sqlDB,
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
				sqlBotsBacked = true
			}

			if dStore, derr := devices.NewStore(
				sqlDB,
				dDialect,
				devices.WithClock(a.Clock),
				devices.WithLogger(a.Logger),
			); derr != nil {
				logWireError(a.Logger, "devices_store_init_failed", derr)
			} else {
				if _, exists := a.Repos.Lookup("devices.store"); !exists {
					a.Repos.Register("devices.store", dStore)
				}
				if _, exists := a.Repos.Lookup("devices.devices"); !exists {
					a.Repos.Register("devices.devices", dStore.Devices)
				}
				if _, exists := a.Repos.Lookup("devices.commands"); !exists {
					a.Repos.Register("devices.commands", dStore.Commands)
				}
				if _, exists := a.Repos.Lookup("devices.leases"); !exists {
					a.Repos.Register("devices.leases", dStore.BotLeases)
				}
				if deviceRepo == nil {
					deviceRepo = dStore.Devices
				}
				if leaseRepo == nil {
					leaseRepo = dStore.BotLeases
				}
				defaultCommands = lease.NewCommandAdapter(dStore.Commands)
				if a.Commands == nil {
					a.Commands = defaultCommands
				}
			}

			if cStore, cerr := computers.NewStore(
				sqlDB,
				cDialect,
				computers.WithLogger(a.Logger),
			); cerr == nil {
				defaultComputers = cStore.Computers()
				defaultEntitlements = &storeEntitlementChecker{
					db:      sqlDB,
					dialect: cDialect,
					logger:  a.Logger,
				}
			}
		}
	}

	if botsRepo == nil {
		return
	}

	srv, err := NewServer(Config{
		Bots:             botsRepo,
		Grants:           grantsRepo,
		Tx:               txRunner,
		Devices:          deviceRepo,
		Leases:           leaseRepo,
		EnforceInHandler: true,
		Clock:            a.Clock,
		Logger:           a.Logger,
	})
	if err != nil {
		logWireError(a.Logger, "bots_server_init_failed", err)
		return
	}

	// Bind live app reference so late registrations (Enforcer, Auditor,
	// Forwarder, Commands, Bus, ModelPolicies/Profiles, Idempotency,
	// DeviceResolver, Entitlements, Computers) resolve lazily at request time.
	srv.cloudApp = a
	srv.sqlDB = sqlDB
	srv.sqlBotsBacked = sqlBotsBacked
	srv.botsDialect = botsDialect
	srv.devicesDialect = devicesDialect
	srv.computersDialect = computersDialect
	srv.defaultCommands = defaultCommands
	srv.defaultComputers = defaultComputers
	srv.defaultEntitlements = defaultEntitlements

	a.Server = WrapServer(a.Server, srv)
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

// ---- Lazy dependency resolvers ----

func (s *Server) resolveEnforcer() (*enforcer.Enforcer, app.Enforcer) {
	if s.enforcer != nil {
		return s.enforcer, s.enforcer
	}
	if s.appEnforcer != nil {
		if concrete, ok := s.appEnforcer.(*enforcer.Enforcer); ok {
			return concrete, concrete
		}
		return nil, s.appEnforcer
	}
	if s.cloudApp != nil {
		if s.cloudApp.Repos != nil {
			if raw, ok := s.cloudApp.Repos.Lookup("authz.enforcer"); ok {
				if e, ok := raw.(*enforcer.Enforcer); ok && e != nil {
					return e, e
				}
				if ae, ok := raw.(app.Enforcer); ok && ae != nil {
					return nil, ae
				}
			}
		}
		if s.cloudApp.Enforcer != nil {
			if concrete, ok := s.cloudApp.Enforcer.(*enforcer.Enforcer); ok && concrete != nil {
				return concrete, concrete
			}
			return nil, s.cloudApp.Enforcer
		}
	}
	return nil, nil
}

func (s *Server) resolveAuditor() enforcer.AuditRecorder {
	if s.auditor != nil {
		return s.auditor
	}
	if s.cloudApp != nil && s.cloudApp.Repos != nil {
		if raw, ok := s.cloudApp.Repos.Lookup("authz.auditor"); ok {
			if aud, ok := raw.(enforcer.AuditRecorder); ok {
				return aud
			}
		}
	}
	return nil
}

func (s *Server) resolveCommands() ports.Commands {
	if s.commands != nil {
		return s.commands
	}
	if s.cloudApp != nil && s.cloudApp.Commands != nil {
		return s.cloudApp.Commands
	}
	return s.defaultCommands
}

func (s *Server) resolveForwarder() ports.Forwarder {
	if s.forwarder != nil {
		return s.forwarder
	}
	if s.cloudApp != nil {
		if s.cloudApp.Forwarder != nil {
			return s.cloudApp.Forwarder
		}
		if s.cloudApp.Repos != nil {
			if raw, ok := s.cloudApp.Repos.Lookup("tunnel.forwarder"); ok {
				if fwd, ok := raw.(ports.Forwarder); ok {
					return fwd
				}
			}
		}
	}
	return nil
}

func (s *Server) resolveBus() ports.Bus {
	if s.bus != nil {
		return s.bus
	}
	if s.cloudApp != nil {
		return s.cloudApp.Bus
	}
	return nil
}

func (s *Server) resolveDevices() ports.DeviceRepo[devices.Device] {
	if s.devices != nil {
		return s.devices
	}
	if s.cloudApp != nil && s.cloudApp.Repos != nil {
		if raw, ok := s.cloudApp.Repos.Lookup("devices.devices"); ok {
			if r, ok := raw.(ports.DeviceRepo[devices.Device]); ok {
				return r
			}
		}
	}
	return nil
}

func (s *Server) resolveLeases() ports.BotLeaseRepo[devices.BotLease] {
	if s.leases != nil {
		return s.leases
	}
	if s.cloudApp != nil && s.cloudApp.Repos != nil {
		if raw, ok := s.cloudApp.Repos.Lookup("devices.leases"); ok {
			if r, ok := raw.(ports.BotLeaseRepo[devices.BotLease]); ok {
				return r
			}
		}
	}
	return nil
}

func (s *Server) resolveComputers() ports.ComputerRepo[computers.Computer] {
	if s.computers != nil {
		return s.computers
	}
	if s.cloudApp != nil && s.cloudApp.Repos != nil {
		if raw, ok := s.cloudApp.Repos.Lookup("computers.computers"); ok {
			if r, ok := raw.(ports.ComputerRepo[computers.Computer]); ok {
				return r
			}
		}
	}
	return s.defaultComputers
}

func (s *Server) resolveDeviceResolver() DeviceResolver {
	if s.deviceResolver != nil {
		return s.deviceResolver
	}
	if s.cloudApp != nil && s.cloudApp.Repos != nil {
		if raw, ok := s.cloudApp.Repos.Lookup("bots.device_resolver"); ok {
			if dr, ok := raw.(DeviceResolver); ok {
				return dr
			}
		}
	}
	return nil
}

func (s *Server) resolveEntitlements() EntitlementChecker {
	if s.entitlements != nil {
		return s.entitlements
	}
	if s.cloudApp != nil && s.cloudApp.Repos != nil {
		if raw, ok := s.cloudApp.Repos.Lookup("entitlements.checker"); ok {
			if ec, ok := raw.(EntitlementChecker); ok {
				return ec
			}
		}
	}
	return s.defaultEntitlements
}

func (s *Server) resolveModelPolicies() modelselect.AccountModelPolicyRepo {
	if s.modelPolicies != nil {
		return s.modelPolicies
	}
	if s.cloudApp != nil && s.cloudApp.Repos != nil {
		if raw, ok := s.cloudApp.Repos.Lookup("modelselect.policies"); ok {
			if mp, ok := raw.(modelselect.AccountModelPolicyRepo); ok {
				return mp
			}
		}
	}
	return nil
}

func (s *Server) resolveModelProfiles() modelselect.ModelProfileRepo {
	if s.modelProfiles != nil {
		return s.modelProfiles
	}
	if s.cloudApp != nil && s.cloudApp.Repos != nil {
		if raw, ok := s.cloudApp.Repos.Lookup("modelselect.profiles"); ok {
			if mp, ok := raw.(modelselect.ModelProfileRepo); ok {
				return mp
			}
		}
	}
	return nil
}

func (s *Server) resolveInferenceTiers() *inferencetiers.Store {
	if s.cloudApp != nil && s.cloudApp.Repos != nil {
		if raw, ok := s.cloudApp.Repos.Lookup("inferencetiers.store"); ok {
			if st, ok := raw.(*inferencetiers.Store); ok {
				return st
			}
		}
	}
	return nil
}

func (s *Server) resolveJevRouting() *jevstore.Store {
	if s.cloudApp != nil && s.cloudApp.Repos != nil {
		if raw, ok := s.cloudApp.Repos.Lookup("jevrouting.store"); ok {
			if st, ok := raw.(*jevstore.Store); ok {
				return st
			}
		}
	}
	return nil
}

func (s *Server) resolveIdempotency() ports.Repo[httpx.IdempotencyRecord] {
	if s.idempotency != nil {
		return s.idempotency
	}
	if s.cloudApp != nil && s.cloudApp.Repos != nil {
		return s.cloudApp.Repos.Idempotency
	}
	return nil
}

// ---- Per-bot & per-account serialization locks ----

func (s *Server) acquireKeyedLock(m map[string]*sharedLockEntry, key string) func() {
	s.lockMu.Lock()
	entry, ok := m[key]
	if !ok {
		entry = &sharedLockEntry{}
		m[key] = entry
	}
	entry.refs++
	s.lockMu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		s.lockMu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(m, key)
		}
		s.lockMu.Unlock()
	}
}

func (s *Server) lockBot(accountID, botID string) func() {
	return s.acquireKeyedLock(s.botLocks, accountID+"\x00"+botID)
}

func (s *Server) lockAccountCreate(accountID string) func() {
	return s.acquireKeyedLock(s.accountLocks, accountID)
}

// ---- HTTP Handlers (11 operations) ----

// ListBots handles GET /api/v1/bots.
func (s *Server) ListBots(w http.ResponseWriter, r *http.Request, params gen.ListBotsParams) {
	ctx := r.Context()
	accountID, _, ok := s.requireAccountAndAuthz(w, r, "bot", "read")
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
	filter, ferr := extractBotListFilter(r, params)
	if ferr != nil {
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, ferr)
		return
	}
	if len(filter) > 0 {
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
	accountID, principal, ok := s.requireAccountAndAuthz(w, r, "bot", "write")
	if !ok {
		return
	}

	raw, rawBody, ok := s.decodeObjectBody(w, r)
	if !ok {
		return
	}

	bot, sel, _, verr := parseCreateBotPayload(raw, "", accountID, s.clock)
	if verr != nil {
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, verr)
		return
	}

	effectiveSel := modelselect.ModelSelection{Mode: modelselect.SelectionModeCloud}
	if sel != nil {
		effectiveSel = *sel
		bot.Models = setDefaultSelectionInModels(bot.Models, sel)
	}
	if !s.enforceModelSelectionPolicy(w, r, accountID, bot.ID, effectiveSel) {
		return
	}

	s.withIdempotency(w, r, accountID, principal.Subject, rawBody, func(rw http.ResponseWriter) {
		if s.maybeForwardLive(rw, r, accountID, principal, bot, rawBody) {
			return
		}

		unlock := s.lockAccountCreate(accountID)
		defer unlock()

		var cmdCSeq *int64
		if err := s.runWriteTx(ctx, func(txCtx context.Context, scope writeScope) error {
			if err := s.checkBotLimit(txCtx, accountID, scope); err != nil {
				return err
			}
			if err := s.createBotRecord(txCtx, scope.bots, bot); err != nil {
				return err
			}
			cseq, queued, err := s.enqueueBotCommandTx(txCtx, scope, accountID, bot, CmdBotCreate, BotCreatePayload{
				Bot:              bot,
				DefaultSelection: sel,
			})
			if err != nil {
				return err
			}
			if queued {
				cmdCSeq = &cseq
			}
			return nil
		}); err != nil {
			s.writeMutationError(rw, r, accountID, bot.ID, "create_bot", err)
			return
		}

		s.publishConfigChanged(ctx, accountID, bot.ID, bot.Version, 0, "create")
		s.logOutcome(ctx, accountID, bot.ID, "create_bot_ok")
		s.writeJSON(rw, http.StatusOK, s.toGenBot(bot, nil, cmdCSeq, nil))
	})
}

// ImportBot handles POST /api/v1/bots/import.
func (s *Server) ImportBot(w http.ResponseWriter, r *http.Request, _ gen.ImportBotParams) {
	ctx := r.Context()
	accountID, principal, ok := s.requireAccountAndAuthz(w, r, "bot", "write")
	if !ok {
		return
	}

	raw, rawBody, ok := s.decodeObjectBody(w, r)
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

	bot, sel, _, verr := parseCreateBotPayload(botObj, pointerPrefix, accountID, s.clock)
	if verr != nil {
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, verr)
		return
	}
	// Strip any secret-bearing keys from imported model config.
	bot.Models = scrubModelsJSON(bot.Models)

	effectiveSel := modelselect.ModelSelection{Mode: modelselect.SelectionModeCloud}
	if sel != nil {
		effectiveSel = *sel
		bot.Models = setDefaultSelectionInModels(bot.Models, sel)
	}
	if !s.enforceModelSelectionPolicy(w, r, accountID, bot.ID, effectiveSel) {
		return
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

	if len(grants) > 0 && s.grants == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("grants repository is not configured"))
		return
	}

	s.withIdempotency(w, r, accountID, principal.Subject, rawBody, func(rw http.ResponseWriter) {
		if s.maybeForwardLive(rw, r, accountID, principal, bot, rawBody) {
			return
		}

		unlock := s.lockAccountCreate(accountID)
		defer unlock()

		var cmdCSeq *int64
		if err := s.runWriteTx(ctx, func(txCtx context.Context, scope writeScope) error {
			if err := s.checkBotLimit(txCtx, accountID, scope); err != nil {
				return err
			}
			if err := s.createBotRecord(txCtx, scope.bots, bot); err != nil {
				return err
			}
			if len(grants) > 0 {
				if scope.grants == nil {
					return fmt.Errorf("%w: grants repository is not configured", errServiceUnavailable)
				}
				if err := replaceGrants(txCtx, scope.grants, bot.ID, grants, s.clock); err != nil {
					return err
				}
			}
			cseq, queued, err := s.enqueueBotCommandTx(txCtx, scope, accountID, bot, CmdBotImport, BotImportPayload{
				Bot:              bot,
				Grants:           grants,
				DefaultSelection: sel,
			})
			if err != nil {
				return err
			}
			if queued {
				cmdCSeq = &cseq
			}
			return nil
		}); err != nil {
			s.writeMutationError(rw, r, accountID, bot.ID, "import_bot", err)
			return
		}

		s.publishConfigChanged(ctx, accountID, bot.ID, bot.Version, 0, "import")
		s.logOutcome(ctx, accountID, bot.ID, "import_bot_ok")
		s.writeJSON(rw, http.StatusOK, s.toGenBot(bot, grants, cmdCSeq, nil))
	})
}

// GetBot handles GET /api/v1/bots/{botId}.
func (s *Server) GetBot(w http.ResponseWriter, r *http.Request, botId string) {
	ctx := r.Context()
	accountID, _, ok := s.requireAccountAndAuthz(w, r, "bot", "read")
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
	accountID, principal, ok := s.requireAccountAndAuthz(w, r, "bot", "write")
	if !ok {
		return
	}

	rawBody, ok := s.readOptionalBody(w, r)
	if !ok {
		return
	}

	s.withIdempotency(w, r, accountID, principal.Subject, rawBody, func(rw http.ResponseWriter) {
		// Resolve and verify tenant ownership FIRST inside the idempotency
		// callback so cached replays and cross-endpoint key-reuse checks work
		// even after renames/deletes, while fresh calls against cross-tenant or
		// missing botIds always return 404 not_found before 400/403/422 checks.
		initial, found := s.loadBotOrNotFound(rw, r, accountID, botId, "bot", "write")
		if !found {
			return
		}

		raw, ok := s.decodeObjectBytes(rw, ctx, rawBody)
		if !ok {
			return
		}

		// Evaluate CR-010 model policy whenever default_selection is provided
		// (including explicit null -> cloud default). 403 policy denials are
		// excluded from idempotency caching.
		if selRaw, hasSel := raw["default_selection"]; hasSel {
			effectiveSel := modelselect.ModelSelection{Mode: modelselect.SelectionModeCloud}
			if !isJSONNull(selRaw) {
				parsedSel, serr := parseModelSelection(selRaw, "/default_selection")
				if serr != nil {
					httpx.ErrorContext(rw, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, serr)
					return
				}
				effectiveSel = parsedSel
			}
			if !s.enforceModelSelectionPolicy(rw, r, accountID, initial.ID, effectiveSel) {
				return
			}
		}

		unlock := s.lockBot(accountID, initial.ID)
		defer unlock()

		existing, found := s.loadBotOrNotFound(rw, r, accountID, initial.ID, "bot", "write")
		if !found {
			return
		}

		baseVersion, hasBase, verr := parseOptionalBaseVersion(raw)
		if verr != nil {
			httpx.ErrorContext(rw, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, verr)
			return
		}
		if hasBase && existing.Version != baseVersion {
			s.writeVersionConflict(rw, r, accountID, existing.ID, existing.Version, baseVersion)
			return
		}

		updated, sel, selUpdated, verr := applyUpdateBotPatch(existing, raw)
		if verr != nil {
			httpx.ErrorContext(rw, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, verr)
			return
		}

		if selUpdated {
			effectiveSel := modelselect.ModelSelection{Mode: modelselect.SelectionModeCloud}
			if sel != nil {
				effectiveSel = *sel
			}
			if !s.enforceModelSelectionPolicy(rw, r, accountID, existing.ID, effectiveSel) {
				return
			}
		}

		if s.maybeForwardLive(rw, r, accountID, principal, updated, rawBody) {
			return
		}

		expectedBase := existing.Version
		if hasBase {
			expectedBase = baseVersion
		}
		updated.Version = expectedBase + 1

		var cmdCSeq *int64
		if err := s.runWriteTx(ctx, func(txCtx context.Context, scope writeScope) error {
			if err := s.updateBotRecord(txCtx, scope.bots, updated, expectedBase); err != nil {
				return err
			}
			cseq, queued, err := s.enqueueBotCommandTx(txCtx, scope, accountID, updated, CmdBotUpdate, BotUpdatePayload{
				Bot:              updated,
				BaseVersion:      expectedBase,
				DefaultSelection: extractDefaultSelection(updated.Models),
			})
			if err != nil {
				return err
			}
			if queued {
				cmdCSeq = &cseq
			}
			return nil
		}); err != nil {
			s.writeMutationError(rw, r, accountID, existing.ID, "update_bot", err)
			return
		}

		s.publishConfigChanged(ctx, accountID, updated.ID, updated.Version, expectedBase, "update")
		s.logOutcome(ctx, accountID, updated.ID, "update_bot_ok")
		s.writeJSON(rw, http.StatusOK, s.toGenBot(updated, nil, cmdCSeq, nil))
	})
}

// DeleteBot handles DELETE /api/v1/bots/{botId}.
func (s *Server) DeleteBot(w http.ResponseWriter, r *http.Request, botId string, _ gen.DeleteBotParams) {
	ctx := r.Context()
	accountID, principal, ok := s.requireAccountAndAuthz(w, r, "bot", "admin")
	if !ok {
		return
	}

	s.withIdempotency(w, r, accountID, principal.Subject, nil, func(rw http.ResponseWriter) {
		initial, found := s.loadBotOrNotFound(rw, r, accountID, botId, "bot", "admin")
		if !found {
			return
		}

		unlock := s.lockBot(accountID, initial.ID)
		defer unlock()

		existing, found := s.loadBotOrNotFound(rw, r, accountID, initial.ID, "bot", "admin")
		if !found {
			return
		}

		if s.maybeForwardLive(rw, r, accountID, principal, existing, nil) {
			return
		}

		if err := s.runWriteTx(ctx, func(txCtx context.Context, scope writeScope) error {
			if err := scope.bots.Delete(txCtx, existing.ID); err != nil {
				return err
			}
			_, _, err := s.enqueueBotCommandTx(txCtx, scope, accountID, existing, CmdBotDelete, BotDeletePayload{
				BotID:       existing.ID,
				BaseVersion: existing.Version,
			})
			return err
		}); err != nil {
			s.writeMutationError(rw, r, accountID, existing.ID, "delete_bot", err)
			return
		}

		s.publishConfigChanged(ctx, accountID, existing.ID, existing.Version+1, existing.Version, "delete")
		s.logOutcome(ctx, accountID, existing.ID, "delete_bot_ok")

		buildinfo.WriteHealthHeader(rw)
		rw.WriteHeader(http.StatusNoContent)
	})
}

// PutBotInstructions handles PUT /api/v1/bots/{botId}/instructions.
func (s *Server) PutBotInstructions(w http.ResponseWriter, r *http.Request, botId string, _ gen.PutBotInstructionsParams) {
	ctx := r.Context()
	accountID, principal, ok := s.requireAccountAndAuthz(w, r, "bot", "write")
	if !ok {
		return
	}

	raw, rawBody, ok := s.decodeObjectBody(w, r)
	if !ok {
		return
	}

	s.withIdempotency(w, r, accountID, principal.Subject, rawBody, func(rw http.ResponseWriter) {
		initial, found := s.loadBotOrNotFound(rw, r, accountID, botId, "bot", "write")
		if !found {
			return
		}

		unlock := s.lockBot(accountID, initial.ID)
		defer unlock()

		existing, found := s.loadBotOrNotFound(rw, r, accountID, initial.ID, "bot", "write")
		if !found {
			return
		}

		baseVersion, hasBase, verr := parseOptionalBaseVersion(raw)
		if verr != nil {
			httpx.ErrorContext(rw, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, verr)
			return
		}
		if hasBase && existing.Version != baseVersion {
			s.writeVersionConflict(rw, r, accountID, existing.ID, existing.Version, baseVersion)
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
			httpx.ErrorContext(rw, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
				Field:   "/instructions",
				Message: "instructions is required",
			})
			return
		}
		var instructions string
		if err := json.Unmarshal(instrRaw, &instructions); err != nil {
			httpx.ErrorContext(rw, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
				Field:   "/" + instrKey,
				Message: "instructions must be a string",
			})
			return
		}
		if len(instructions) > maxInstructionsBytes {
			httpx.ErrorContext(rw, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
				Field:   "/" + instrKey,
				Message: fmt.Sprintf("instructions exceeds %d bytes", maxInstructionsBytes),
			})
			return
		}

		if s.maybeForwardLive(rw, r, accountID, principal, existing, rawBody) {
			return
		}

		expectedBase := existing.Version
		if hasBase {
			expectedBase = baseVersion
		}
		updated := existing
		updated.Instructions = instructions
		updated.Version = expectedBase + 1

		var cmdCSeq *int64
		if err := s.runWriteTx(ctx, func(txCtx context.Context, scope writeScope) error {
			if err := s.updateBotRecord(txCtx, scope.bots, updated, expectedBase); err != nil {
				return err
			}
			cseq, queued, err := s.enqueueBotCommandTx(txCtx, scope, accountID, updated, CmdBotInstructionsPut, BotInstructionsPayload{
				BotID:        updated.ID,
				Instructions: instructions,
				BaseVersion:  expectedBase,
				Version:      updated.Version,
			})
			if err != nil {
				return err
			}
			if queued {
				cmdCSeq = &cseq
			}
			return nil
		}); err != nil {
			s.writeMutationError(rw, r, accountID, existing.ID, "put_bot_instructions", err)
			return
		}

		s.publishConfigChanged(ctx, accountID, updated.ID, updated.Version, expectedBase, "instructions.put")
		s.logOutcome(ctx, accountID, updated.ID, "put_bot_instructions_ok")
		s.writeJSON(rw, http.StatusOK, s.toGenBot(updated, nil, cmdCSeq, nil))
	})
}

// GetBotGrants handles GET /api/v1/bots/{botId}/grants.
func (s *Server) GetBotGrants(w http.ResponseWriter, r *http.Request, botId string) {
	ctx := r.Context()
	accountID, _, ok := s.requireAccountAndAuthz(w, r, "bot", "read")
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
	accountID, principal, ok := s.requireAccountAndAuthz(w, r, "bot", "write")
	if !ok {
		return
	}

	raw, rawBody, ok := s.decodeObjectBody(w, r)
	if !ok {
		return
	}

	if s.grants == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("grants repository is not configured"))
		return
	}

	s.withIdempotency(w, r, accountID, principal.Subject, rawBody, func(rw http.ResponseWriter) {
		initial, found := s.loadBotOrNotFound(rw, r, accountID, botId, "bot", "write")
		if !found {
			return
		}

		unlock := s.lockBot(accountID, initial.ID)
		defer unlock()

		existing, found := s.loadBotOrNotFound(rw, r, accountID, initial.ID, "bot", "write")
		if !found {
			return
		}

		baseVersion, hasBase, verr := parseOptionalBaseVersion(raw)
		if verr != nil {
			httpx.ErrorContext(rw, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, verr)
			return
		}
		if hasBase && existing.Version != baseVersion {
			s.writeVersionConflict(rw, r, accountID, existing.ID, existing.Version, baseVersion)
			return
		}

		grants, verr := parsePutBotGrantsBody(raw, accountID, existing.ID, s.clock)
		if verr != nil {
			httpx.ErrorContext(rw, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, verr)
			return
		}

		if s.maybeForwardLive(rw, r, accountID, principal, existing, rawBody) {
			return
		}

		expectedBase := existing.Version
		if hasBase {
			expectedBase = baseVersion
		}
		updated := existing
		updated.Version = expectedBase + 1

		var cmdCSeq *int64
		if err := s.runWriteTx(ctx, func(txCtx context.Context, scope writeScope) error {
			if err := s.updateBotRecord(txCtx, scope.bots, updated, expectedBase); err != nil {
				return err
			}
			if scope.grants == nil {
				return fmt.Errorf("%w: grants repository is not configured", errServiceUnavailable)
			}
			if err := replaceGrants(txCtx, scope.grants, existing.ID, grants, s.clock); err != nil {
				return err
			}
			cseq, queued, err := s.enqueueBotCommandTx(txCtx, scope, accountID, updated, CmdBotGrantsPut, BotGrantsPayload{
				BotID:       updated.ID,
				Grants:      grants,
				BaseVersion: expectedBase,
				Version:     updated.Version,
			})
			if err != nil {
				return err
			}
			if queued {
				cmdCSeq = &cseq
			}
			return nil
		}); err != nil {
			s.writeMutationError(rw, r, accountID, existing.ID, "put_bot_grants", err)
			return
		}

		s.publishConfigChanged(ctx, accountID, updated.ID, updated.Version, expectedBase, "grants.put")
		s.logOutcome(ctx, accountID, updated.ID, "put_bot_grants_ok")
		s.writeJSON(rw, http.StatusOK, s.toGenBot(updated, grants, cmdCSeq, nil))
	})
}

// SetBotPlacement handles PUT /api/v1/bots/{botId}/placement.
func (s *Server) SetBotPlacement(w http.ResponseWriter, r *http.Request, botId string, _ gen.SetBotPlacementParams) {
	ctx := r.Context()
	accountID, principal, ok := s.requireAccountAndAuthz(w, r, "bot", "write")
	if !ok {
		return
	}

	raw, rawBody, ok := s.decodeObjectBody(w, r)
	if !ok {
		return
	}

	s.withIdempotency(w, r, accountID, principal.Subject, rawBody, func(rw http.ResponseWriter) {
		initial, found := s.loadBotOrNotFound(rw, r, accountID, botId, "bot", "write")
		if !found {
			return
		}

		unlock := s.lockBot(accountID, initial.ID)
		defer unlock()

		existing, found := s.loadBotOrNotFound(rw, r, accountID, initial.ID, "bot", "write")
		if !found {
			return
		}

		baseVersion, hasBase, verr := parseOptionalBaseVersion(raw)
		if verr != nil {
			httpx.ErrorContext(rw, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, verr)
			return
		}
		if hasBase && existing.Version != baseVersion {
			s.writeVersionConflict(rw, r, accountID, existing.ID, existing.Version, baseVersion)
			return
		}

		placementRaw, exists := raw["placement"]
		if !exists || isJSONNull(placementRaw) {
			httpx.ErrorContext(rw, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
				Field:   "/placement",
				Message: "placement is required",
			})
			return
		}
		var placement string
		if err := json.Unmarshal(placementRaw, &placement); err != nil {
			httpx.ErrorContext(rw, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
				Field:   "/placement",
				Message: "placement must be a string",
			})
			return
		}
		placement = strings.TrimSpace(placement)
		if !validPlacements[placement] {
			httpx.ErrorContext(rw, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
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
						httpx.ErrorContext(rw, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
							Field:   "/" + key,
							Message: key + " must be a string or null",
						})
						return
					}
					cid = strings.TrimSpace(cid)
					if len(cid) > maxComputerIDLength {
						httpx.ErrorContext(rw, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, &httpx.FieldError{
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

		if s.maybeForwardLive(rw, r, accountID, principal, updated, rawBody) {
			return
		}

		expectedBase := existing.Version
		if hasBase {
			expectedBase = baseVersion
		}
		updated.Version = expectedBase + 1

		var cmdCSeq *int64
		if err := s.runWriteTx(ctx, func(txCtx context.Context, scope writeScope) error {
			if err := s.updateBotRecord(txCtx, scope.bots, updated, expectedBase); err != nil {
				return err
			}
			cseq, queued, err := s.enqueueBotCommandTx(txCtx, scope, accountID, updated, CmdBotPlacementSet, BotPlacementPayload{
				BotID:       updated.ID,
				Placement:   updated.Placement,
				ComputerID:  updated.ComputerID,
				BaseVersion: expectedBase,
				Version:     updated.Version,
			})
			if err != nil {
				return err
			}
			if queued {
				cmdCSeq = &cseq
			}
			return nil
		}); err != nil {
			s.writeMutationError(rw, r, accountID, existing.ID, "set_bot_placement", err)
			return
		}

		s.publishConfigChanged(ctx, accountID, updated.ID, updated.Version, expectedBase, "placement.set")
		s.logOutcome(ctx, accountID, updated.ID, "set_bot_placement_ok")
		s.writeJSON(rw, http.StatusOK, s.toGenBot(updated, nil, cmdCSeq, nil))
	})
}

// ExportBot handles POST /api/v1/bots/{botId}/export.
func (s *Server) ExportBot(w http.ResponseWriter, r *http.Request, botId string, _ gen.ExportBotParams) {
	ctx := r.Context()
	accountID, principal, ok := s.requireAccountAndAuthz(w, r, "bot", "read")
	if !ok {
		return
	}

	rawBody, ok := s.readOptionalBody(w, r)
	if !ok {
		return
	}

	s.withIdempotency(w, r, accountID, principal.Subject, rawBody, func(rw http.ResponseWriter) {
		bot, found := s.loadBotOrNotFound(rw, r, accountID, botId, "bot", "read")
		if !found {
			return
		}

		allGrants, err := s.listBotGrants(ctx, bot.ID)
		if err != nil {
			s.writeStoreError(rw, r, accountID, bot.ID, "export_bot", err)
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
		s.writeJSON(rw, http.StatusOK, s.toGenBot(exportBot, safeGrants, nil, &now))
	})
}

// ---- Authorization & tenant lookup helpers ----

func (s *Server) requireAccountAndAuthz(w http.ResponseWriter, r *http.Request, obj, act string) (string, enforcer.Principal, bool) {
	ctx := r.Context()
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
		return "", enforcer.Principal{}, false
	}

	if s.disableAuthz {
		principal, _ := enforcer.PrincipalFromContext(ctx)
		return accountID, principal, true
	}

	concreteEnf, anyEnf := s.resolveEnforcer()
	if anyEnf == nil {
		s.logOutcome(ctx, accountID, "", "authz_enforcer_unavailable")
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("authorization service unavailable"))
		return "", enforcer.Principal{}, false
	}

	principal, hasPrincipal := enforcer.PrincipalFromContext(ctx)
	if !hasPrincipal || strings.TrimSpace(principal.Subject) == "" || strings.TrimSpace(principal.AccountID) == "" {
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
		return "", enforcer.Principal{}, false
	}

	// Check cross-tenant mismatch FIRST and return canonical 404 + audit refusal.
	if principal.AccountID != accountID {
		enforcer.RejectCrossTenant(w, r, principal, obj, act, s.resolveAuditor(), concreteEnf, s.logger)
		return "", enforcer.Principal{}, false
	}

	dom := enforcer.DomainForAccount(accountID)
	allowed, err := anyEnf.Enforce(ctx, principal.Subject, dom, obj, act)
	if err != nil {
		s.logOutcome(ctx, accountID, "", "authz_enforce_error")
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("authorization check failed"))
		return "", enforcer.Principal{}, false
	}
	if !allowed {
		s.recordAuthzRefusal(ctx, principal, accountID, obj, act, "casbin_deny", http.StatusForbidden)
		s.logOutcome(ctx, accountID, "", "authz_forbidden")
		httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("permission denied"))
		return "", enforcer.Principal{}, false
	}

	return accountID, principal, true
}

func (s *Server) recordAuthzRefusal(ctx context.Context, principal enforcer.Principal, accountID, obj, act, reason string, status int) {
	aud := s.resolveAuditor()
	if aud == nil {
		return
	}
	_ = aud.RecordAuthzRefusal(ctx, enforcer.RefusalAuditEvent{
		At:        s.clock.Now().UTC(),
		AccountID: accountID,
		Actor:     principal.Subject,
		Obj:       obj,
		Act:       act,
		Target:    obj,
		Outcome:   "deny",
		Reason:    reason,
		Status:    status,
	})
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
		s.writeStoreError(w, r, accountID, "", "get_bot", err)
		return botsstore.Bot{}, false
	}

	// Fallback: resolve unique case-insensitive bot name inside caller's tenant
	// (e.g., `/api/v1/bots/atlas` resolves seeded bot "Atlas" in org acme).
	// Cross-tenant lookups never see another tenant's rows and always get 404.
	if resolved, ok, lerr := s.findUniqueBotByName(ctx, accountID, botID); lerr != nil {
		s.writeStoreError(w, r, accountID, "", "get_bot", lerr)
		return botsstore.Bot{}, false
	} else if ok {
		return resolved, true
	}

	s.writeBotNotFound(w, r, obj, act)
	return botsstore.Bot{}, false
}

func (s *Server) findUniqueBotByName(ctx context.Context, accountID, name string) (botsstore.Bot, bool, error) {
	var (
		match   botsstore.Bot
		matches int
		cursor  string
	)
	for pageNum := 0; pageNum < maxPaginationPages; pageNum++ {
		page, err := s.bots.List(ctx, ports.ListOpts{
			Limit:  ports.MaxPageLimit,
			Cursor: cursor,
		})
		if err != nil {
			return botsstore.Bot{}, false, err
		}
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
				if matches > 1 {
					return botsstore.Bot{}, false, nil
				}
			}
		}
		if page.NextCursor == "" || page.NextCursor == cursor {
			break
		}
		cursor = page.NextCursor
	}
	if matches == 1 {
		return match, true, nil
	}
	return botsstore.Bot{}, false, nil
}

func (s *Server) writeBotNotFound(w http.ResponseWriter, r *http.Request, obj, act string) {
	concreteEnf, _ := s.resolveEnforcer()
	if principal, ok := enforcer.PrincipalFromContext(r.Context()); ok && (concreteEnf != nil || s.resolveAuditor() != nil) {
		enforcer.RejectCrossTenant(w, r, principal, obj, act, s.resolveAuditor(), concreteEnf, s.logger)
		return
	}
	httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, errors.New("resource not found"))
}

// ---- Per-principal, post-authz Idempotency-Key handling ----

func (s *Server) withIdempotency(
	w http.ResponseWriter,
	r *http.Request,
	accountID string,
	principalID string,
	rawBody []byte,
	fn func(http.ResponseWriter),
) {
	repo := s.resolveIdempotency()
	if repo == nil {
		fn(w)
		return
	}
	rawKey := r.Header.Get(httpx.HeaderIdempotencyKey)
	if rawKey == "" {
		fn(w)
		return
	}
	idemKey, valid := validateBotIdempotencyKey(rawKey)
	if !valid {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, httpx.Problem{
			Status:  http.StatusBadRequest,
			Code:    httpx.CodeInvalidRequest,
			Detail:  "Idempotency-Key must be 1 to 128 printable ASCII characters",
			Pointer: "/header/Idempotency-Key",
		})
		return
	}

	scopedPrincipal := strings.TrimSpace(principalID)
	if scopedPrincipal == "" {
		scopedPrincipal = "anonymous"
	}
	reqPath := r.URL.Path
	if r.URL.RawQuery != "" {
		reqPath += "?" + r.URL.Query().Encode()
	}
	// Scope storage key by (accountID, principalID, key) — omitting method and
	// path so reusing the same Idempotency-Key across different bot endpoints or
	// HTTP verbs hits the existing record and returns 409 idempotency_key_reuse,
	// while preserving cross-principal isolation within the tenant.
	recordID := computeScopedIdempotencyID(accountID, scopedPrincipal, idemKey)
	reqHash := httpx.HashRequest(r.Method, reqPath, rawBody)

	ctx := r.Context()
	now := s.clock.Now().UTC()

	// Check existing persisted record first.
	if existing, err := repo.Get(ctx, recordID); err == nil {
		if existing.ExpiresAt.IsZero() || now.Before(existing.ExpiresAt) {
			s.replayOrConflictIdempotency(w, r, existing, r.Method, reqPath, reqHash)
			return
		}
		_ = repo.Delete(ctx, recordID)
	} else if !errors.Is(err, ports.ErrNotFound) {
		httpx.FromError(w, r, err)
		return
	}

	// Singleflight deduplication per (accountID, principalID, key).
	s.idemMu.Lock()
	if call, busy := s.idemInflight[recordID]; busy {
		s.idemMu.Unlock()
		select {
		case <-call.done:
			if call.record != nil {
				s.replayOrConflictIdempotency(w, r, *call.record, r.Method, reqPath, reqHash)
				return
			}
			if existing, err := repo.Get(ctx, recordID); err == nil && (existing.ExpiresAt.IsZero() || s.clock.Now().UTC().Before(existing.ExpiresAt)) {
				s.replayOrConflictIdempotency(w, r, existing, r.Method, reqPath, reqHash)
				return
			}
			// Original leader returned an uncacheable response (e.g. 401/403/408/429/5xx); execute fresh.
			fn(w)
			return
		case <-ctx.Done():
			httpx.ErrorContext(w, ctx, http.StatusRequestTimeout, httpx.CodeInvalidRequest, ctx.Err())
			return
		}
	}
	call := &botIdemInflight{done: make(chan struct{})}
	s.idemInflight[recordID] = call
	s.idemMu.Unlock()

	defer func() {
		s.idemMu.Lock()
		delete(s.idemInflight, recordID)
		s.idemMu.Unlock()
		close(call.done)
	}()

	// Re-check store under singleflight leadership in case a peer just finished.
	if existing, err := repo.Get(ctx, recordID); err == nil {
		if existing.ExpiresAt.IsZero() || s.clock.Now().UTC().Before(existing.ExpiresAt) {
			cp := httpx.CloneIdempotencyRecord(existing)
			call.record = &cp
			s.replayOrConflictIdempotency(w, r, existing, r.Method, reqPath, reqHash)
			return
		}
		_ = repo.Delete(ctx, recordID)
	} else if !errors.Is(err, ports.ErrNotFound) {
		httpx.FromError(w, r, err)
		return
	}

	rec := &responseRecorder{
		header: make(http.Header),
		status: http.StatusOK,
	}
	fn(rec)

	// Persist ONLY cacheable responses (never cache 401/403/408/429 or 5xx).
	if isCacheableBotIdempotencyStatus(rec.status) {
		createdAt := s.clock.Now().UTC()
		stored := httpx.IdempotencyRecord{
			ID:          recordID,
			AccountID:   accountID,
			Key:         idemKey,
			Method:      r.Method,
			Path:        reqPath,
			RequestHash: reqHash,
			StatusCode:  rec.status,
			Headers:     cloneCachedHeaders(rec.header),
			Body:        slices.Clone(rec.body.Bytes()),
			CreatedAt:   createdAt,
			ExpiresAt:   createdAt.Add(httpx.DefaultIdempotencyTTL),
		}
		persistCtx, cancel := context.WithTimeout(ports.WithAccount(context.Background(), accountID), httpx.DefaultIdempotencyPersistTimeout)
		if perr := repo.Put(persistCtx, stored); perr == nil {
			cp := httpx.CloneIdempotencyRecord(stored)
			call.record = &cp
		}
		cancel()
	}

	copyHeaders(w.Header(), rec.header)
	w.WriteHeader(rec.status)
	if rec.body.Len() > 0 {
		_, _ = w.Write(rec.body.Bytes())
	}
}

func isCacheableBotIdempotencyStatus(status int) bool {
	if status < http.StatusOK || status >= http.StatusInternalServerError {
		return false
	}
	switch status {
	case http.StatusUnauthorized,
		http.StatusForbidden,
		http.StatusRequestTimeout,
		http.StatusTooManyRequests:
		return false
	default:
		return true
	}
}

func validateBotIdempotencyKey(raw string) (string, bool) {
	key := strings.TrimSpace(raw)
	if key == "" || len(key) > httpx.MaxIdempotencyKeyLength {
		return "", false
	}
	for i := 0; i < len(key); i++ {
		if key[i] < 0x21 || key[i] > 0x7e {
			return "", false
		}
	}
	return key, true
}

func (s *Server) replayOrConflictIdempotency(
	w http.ResponseWriter,
	r *http.Request,
	rec httpx.IdempotencyRecord,
	method, reqPath, reqHash string,
) {
	if rec.RequestHash != reqHash || rec.Method != method || rec.Path != reqPath {
		httpx.ErrorContext(w, r.Context(), http.StatusConflict, httpx.CodeIdempotencyKeyReuse,
			errors.New("Idempotency-Key was already used with a different request payload"))
		return
	}
	for k, vals := range rec.Headers {
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	buildinfo.WriteHealthHeader(w)
	w.WriteHeader(rec.StatusCode)
	if len(rec.Body) > 0 {
		_, _ = w.Write(rec.Body)
	}
}

func computeScopedIdempotencyID(accountID, principalID, key string) string {
	h := sha256.New()
	h.Write([]byte(accountID))
	h.Write([]byte{0})
	h.Write([]byte(principalID))
	h.Write([]byte{0})
	h.Write([]byte(key))
	return "idem:" + hex.EncodeToString(h.Sum(nil))
}

type responseRecorder struct {
	header      http.Header
	status      int
	wroteHeader bool
	body        bytes.Buffer
}

func (r *responseRecorder) Header() http.Header { return r.header }

func (r *responseRecorder) WriteHeader(code int) {
	if r.wroteHeader {
		return
	}
	r.status = code
	r.wroteHeader = true
}

func (r *responseRecorder) Write(p []byte) (int, error) {
	if !r.wroteHeader {
		r.WriteHeader(http.StatusOK)
	}
	return r.body.Write(p)
}

func cloneCachedHeaders(src http.Header) map[string][]string {
	dst := make(map[string][]string, len(src))
	for k, vals := range src {
		if strings.EqualFold(k, "Set-Cookie") || strings.EqualFold(k, "Date") {
			continue
		}
		dst[k] = slices.Clone(vals)
	}
	return dst
}

func copyHeaders(dst, src http.Header) {
	for k, vals := range src {
		dst.Del(k)
		for _, v := range vals {
			dst.Add(k, v)
		}
	}
}

// ---- MaxBots entitlement checking ----

type storeEntitlementChecker struct {
	db      *gorm.DB
	dialect computers.Dialect
	logger  *slog.Logger
}

func sqlTableExists(db *gorm.DB, dialect computers.Dialect, table string) (bool, error) {
	if dialect == computers.DialectSQLite {
		var count int64
		if err := db.Raw(`SELECT COUNT(1) FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&count).Error; err != nil {
			return false, err
		}
		return count > 0, nil
	}
	var exists bool
	if err := db.Raw(`SELECT to_regclass(?) IS NOT NULL`, table).Scan(&exists).Error; err != nil {
		return false, err
	}
	return exists, nil
}

func (c *storeEntitlementChecker) CheckMaxBots(ctx context.Context, accountID string, activeBotCount int) (int, bool, error) {
	if c == nil || c.db == nil {
		return 0, false, nil
	}
	db := c.db.WithContext(ctx)

	// 1. Check per-account entitlement override (`key = "max_bots"`) first.
	hasOverrides, err := sqlTableExists(db, c.dialect, "account_entitlement_overrides")
	if err != nil {
		return 0, false, err
	}
	if hasOverrides {
		var ov computers.EntitlementOverride
		err := db.Where("account_id = ? AND key = ?", accountID, "max_bots").Take(&ov).Error
		if err == nil {
			limit, ok := parseMaxBotsOverride(ov.Value)
			if ok {
				if limit <= 0 {
					return 0, false, nil
				}
				return limit, activeBotCount >= limit, nil
			}
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, false, err
		}
	}

	// 2. Fall back to account's plan entitlements JSON (`{"max_bots": N}`).
	hasPlans, err := sqlTableExists(db, c.dialect, "plans")
	if err != nil {
		return 0, false, err
	}
	hasAccounts, err := sqlTableExists(db, c.dialect, "accounts")
	if err != nil {
		return 0, false, err
	}
	if hasPlans && hasAccounts {
		var acct struct {
			PlanID string `gorm:"column:plan_id"`
		}
		err := db.Table("accounts").Select("plan_id").Where("id = ?", accountID).Take(&acct).Error
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return 0, false, nil
			}
			return 0, false, err
		}
		planID := strings.TrimSpace(acct.PlanID)
		if planID == "" {
			return 0, false, nil
		}
		var plan computers.Plan
		err = db.Where("id = ?", planID).Take(&plan).Error
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return 0, false, nil
			}
			return 0, false, err
		}
		if limit, ok := parseMaxBotsFromPlan(plan.Entitlements); ok && limit > 0 {
			return limit, activeBotCount >= limit, nil
		}
	}

	return 0, false, nil
}

func parseMaxBotsOverride(raw computers.JSON) (int, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return 0, false
	}
	var direct int
	if err := json.Unmarshal(trimmed, &direct); err == nil {
		return direct, true
	}
	var obj map[string]any
	if err := json.Unmarshal(trimmed, &obj); err == nil {
		for _, k := range []string{"max_bots", "MaxBots", "value"} {
			if v, ok := obj[k]; ok {
				if n, ok := toInt(v); ok {
					return n, true
				}
			}
		}
	}
	return 0, false
}

func parseMaxBotsFromPlan(raw computers.JSON) (int, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return 0, false
	}
	var obj map[string]any
	if err := json.Unmarshal(trimmed, &obj); err != nil || obj == nil {
		return 0, false
	}
	for _, k := range []string{"max_bots", "MaxBots"} {
		if v, ok := obj[k]; ok {
			if n, ok := toInt(v); ok {
				return n, true
			}
		}
	}
	return 0, false
}

func toInt(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	case int64:
		return int(n), true
	case json.Number:
		i, err := n.Int64()
		return int(i), err == nil
	default:
		return 0, false
	}
}

func (s *Server) checkBotLimit(ctx context.Context, accountID string, scope writeScope) error {
	checker := scope.entitlements
	if checker == nil {
		return nil
	}
	activeCount, err := countActiveBots(ctx, accountID, scope.bots)
	if err != nil {
		return err
	}
	limit, exceeded, err := checker.CheckMaxBots(ctx, accountID, activeCount)
	if err != nil {
		return err
	}
	if exceeded {
		return &botLimitError{limit: limit, current: activeCount}
	}
	return nil
}

func countActiveBots(ctx context.Context, accountID string, repo ports.BotRepo[botsstore.Bot]) (int, error) {
	var (
		count  int
		cursor string
	)
	for pageNum := 0; pageNum < maxPaginationPages; pageNum++ {
		page, err := repo.List(ctx, ports.ListOpts{
			Limit:  ports.MaxPageLimit,
			Cursor: cursor,
		})
		if err != nil {
			return 0, err
		}
		for _, b := range page.Items {
			if b.DeletedAt != nil {
				continue
			}
			if b.AccountID != "" && b.AccountID != accountID {
				continue
			}
			count++
		}
		if page.NextCursor == "" || page.NextCursor == cursor {
			break
		}
		cursor = page.NextCursor
	}
	return count, nil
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

	policies := s.resolveModelPolicies()
	if policies != nil {
		roles := s.resolveCallerRoles(ctx, accountID)
		if len(roles) == 0 {
			roles = []string{""}
		}
		// ResolveEffectivePolicy computes a strictest-wins intersection for each
		// role; enforcing across every assigned role computes the exact combined
		// ceiling so no role-scoped restriction can be bypassed.
		for _, roleName := range roles {
			eff, err := policies.ResolveEffectivePolicy(ctx, botID, roleName)
			if err != nil {
				if errors.Is(err, ports.ErrNotFound) {
					continue
				}
				s.writeStoreError(w, r, accountID, botID, "resolve_model_policy", err)
				return false
			}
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

	if sel.Mode == modelselect.SelectionModeProfile && sel.ProfileID != "" {
		// CR-037: Allow selecting an eligible Platform, Team, or Personal JEV routing profile.
		jevHandled := false
		if jevSt := s.resolveJevRouting(); jevSt != nil {
			jProf, jErr := jevSt.GetProfileByID(ctx, accountID, sel.ProfileID)
			if jErr != nil && !errors.Is(jErr, ports.ErrNotFound) {
				s.logOutcome(ctx, accountID, botID, "jev_profile_lookup_error")
				httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to verify JEV routing profile"))
				return false
			}
			if jErr == nil {
				jevHandled = true
				acctInfo, aErr := jevSt.LookupAccount(ctx, accountID)
				if aErr != nil {
					s.logOutcome(ctx, accountID, botID, "jev_account_lookup_error")
					httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to verify account policy for JEV routing profile"))
					return false
				}
				isOrg := strings.EqualFold(acctInfo.Kind, "org")
				switch jProf.Scope {
				case jevstore.ScopePlatform:
					if !jProf.Enabled {
						s.recordPolicyViolationAudit(ctx, accountID, "jev_profile_disabled")
						httpx.ErrorContext(w, ctx, http.StatusForbidden, CodeModelPolicyViolation, &httpx.FieldError{
							Field:   "/default_selection/profile_id",
							Message: "JEV routing profile is disabled",
						})
						return false
					}
					if isOrg {
						pol, pErr := jevSt.GetTeamPolicy(ctx, accountID)
						if pErr != nil {
							s.logOutcome(ctx, accountID, botID, "jev_team_policy_lookup_error")
							httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to verify organization JEV routing policy"))
							return false
						}
						if !jevstore.IsPlatformProfileEnabledForTeam(pol, jProf.ID) {
							s.recordPolicyViolationAudit(ctx, accountID, "jev_profile_disabled_for_team")
							httpx.ErrorContext(w, ctx, http.StatusForbidden, CodeModelPolicyViolation, &httpx.FieldError{
								Field:   "/default_selection/profile_id",
								Message: "Platform JEV routing profile is disabled for this organization",
							})
							return false
						}
					}
				case jevstore.ScopeTeam:
					if jProf.AccountID != accountID {
						s.writeBotNotFound(w, r, "model_profile", "read")
						return false
					}
					if !jProf.Enabled {
						s.recordPolicyViolationAudit(ctx, accountID, "jev_profile_disabled")
						httpx.ErrorContext(w, ctx, http.StatusForbidden, CodeModelPolicyViolation, &httpx.FieldError{
							Field:   "/default_selection/profile_id",
							Message: "Team JEV routing profile is disabled",
						})
						return false
					}
				case jevstore.ScopeIndividual:
					principal, hasPrincipal := enforcer.PrincipalFromContext(ctx)
					if !hasPrincipal || strings.TrimSpace(principal.UserID) == "" || jProf.AccountID != accountID || jProf.OwnerUserID != principal.UserID {
						s.writeBotNotFound(w, r, "model_profile", "read")
						return false
					}
					if isOrg {
						pol, pErr := jevSt.GetTeamPolicy(ctx, accountID)
						if pErr != nil {
							s.logOutcome(ctx, accountID, botID, "jev_team_policy_lookup_error")
							httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to verify organization JEV routing policy"))
							return false
						}
						if !pol.AllowPersonalRoutingProfiles {
							s.recordPolicyViolationAudit(ctx, accountID, "personal_jev_profiles_disabled_by_team")
							httpx.ErrorContext(w, ctx, http.StatusForbidden, CodeModelPolicyViolation, &httpx.FieldError{
								Field:   "/default_selection/profile_id",
								Message: "Personal JEV routing profiles are disabled by your Team/Org Admin",
							})
							return false
						}
					}
					if !jProf.Enabled {
						s.recordPolicyViolationAudit(ctx, accountID, "jev_profile_disabled")
						httpx.ErrorContext(w, ctx, http.StatusForbidden, CodeModelPolicyViolation, &httpx.FieldError{
							Field:   "/default_selection/profile_id",
							Message: "Personal JEV routing profile is disabled",
						})
						return false
					}
				}
			}
		}
		if !jevHandled {
			profiles := s.resolveModelProfiles()
			if profiles == nil {
				s.logOutcome(ctx, accountID, botID, "model_profiles_unavailable")
				httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("model profiles repository is unavailable"))
				return false
			}
			prof, err := profiles.Get(ctx, sel.ProfileID)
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
			if prof.Scope == modelselect.ProfileScopeUser {
				principal, hasPrincipal := enforcer.PrincipalFromContext(ctx)
				if !hasPrincipal || strings.TrimSpace(principal.UserID) == "" || prof.OwnerUserID != principal.UserID {
					s.writeBotNotFound(w, r, "model_profile", "read")
					return false
				}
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
	}

	if sel.Mode == modelselect.SelectionModeManual && sel.ModelRef != "" {
		if tiers := s.resolveInferenceTiers(); tiers != nil {
			if inferencetiers.IsPersonalByokModelRef(sel.ModelRef) {
				if err := tiers.EvaluatePersonalByokAllowed(ctx, accountID); err != nil {
					if errors.Is(err, inferencetiers.ErrAccountBlocked) {
						s.recordPolicyViolationAudit(ctx, accountID, "account_blocked")
						s.logOutcome(ctx, accountID, botID, "account_blocked")
						httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeAccountBlocked, err)
						return false
					}
					if errors.Is(err, inferencetiers.ErrPersonalByokDisabledByOrg) {
						s.recordPolicyViolationAudit(ctx, accountID, "personal_byok_disabled_by_org")
						s.logOutcome(ctx, accountID, botID, "model_policy_violation")
						httpx.ErrorContext(w, ctx, http.StatusForbidden, CodeModelPolicyViolation, &httpx.FieldError{
							Field:   "/default_selection/model_ref",
							Message: "personal BYOK tokens are disabled by Organization policy",
						})
						return false
					}
					s.writeStoreError(w, r, accountID, botID, "evaluate_personal_byok_allowed", err)
					return false
				}
				principal, hasPrincipal := enforcer.PrincipalFromContext(ctx)
				if !hasPrincipal || strings.TrimSpace(principal.UserID) == "" {
					s.recordPolicyViolationAudit(ctx, accountID, "personal_byok_owner_required")
					s.logOutcome(ctx, accountID, botID, "model_policy_violation")
					httpx.ErrorContext(w, ctx, http.StatusForbidden, CodeModelPolicyViolation, &httpx.FieldError{
						Field:   "/default_selection/model_ref",
						Message: "personal BYOK model requires an authenticated user owner",
					})
					return false
				}
				m, err := tiers.GetUserByokModelByRef(ctx, accountID, principal.UserID, sel.ModelRef)
				if err != nil {
					if errors.Is(err, ports.ErrNotFound) {
						s.recordPolicyViolationAudit(ctx, accountID, "personal_byok_model_not_found")
						s.logOutcome(ctx, accountID, botID, "model_policy_violation")
						httpx.ErrorContext(w, ctx, http.StatusForbidden, CodeModelPolicyViolation, &httpx.FieldError{
							Field:   "/default_selection/model_ref",
							Message: "personal BYOK model is not configured for this user",
						})
						return false
					}
					s.writeStoreError(w, r, accountID, botID, "get_user_byok_model", err)
					return false
				}
				if !m.Enabled {
					s.recordPolicyViolationAudit(ctx, accountID, "personal_byok_model_disabled")
					s.logOutcome(ctx, accountID, botID, "model_policy_violation")
					httpx.ErrorContext(w, ctx, http.StatusForbidden, CodeModelPolicyViolation, &httpx.FieldError{
						Field:   "/default_selection/model_ref",
						Message: "personal BYOK model is disabled",
					})
					return false
				}
				key, err := tiers.GetUserByokKey(ctx, accountID, principal.UserID, m.KeyID)
				if err != nil {
					if errors.Is(err, ports.ErrNotFound) {
						s.recordPolicyViolationAudit(ctx, accountID, "personal_byok_key_missing")
						s.logOutcome(ctx, accountID, botID, "model_policy_violation")
						httpx.ErrorContext(w, ctx, http.StatusForbidden, CodeModelPolicyViolation, &httpx.FieldError{
							Field:   "/default_selection/model_ref",
							Message: "personal BYOK key is not available for this model",
						})
						return false
					}
					s.writeStoreError(w, r, accountID, botID, "get_user_byok_key", err)
					return false
				}
				if key.Status != inferencetiers.StatusActive {
					s.recordPolicyViolationAudit(ctx, accountID, "personal_byok_key_revoked")
					s.logOutcome(ctx, accountID, botID, "model_policy_violation")
					httpx.ErrorContext(w, ctx, http.StatusForbidden, CodeModelPolicyViolation, &httpx.FieldError{
						Field:   "/default_selection/model_ref",
						Message: "personal BYOK key backing this model has been revoked",
					})
					return false
				}
			} else if !strings.HasPrefix(strings.ToLower(sel.ModelRef), "local:") {
				if err := tiers.EvaluateOrgInferenceAccess(ctx, accountID, sel.ModelRef, nil); err != nil {
					switch {
					case errors.Is(err, inferencetiers.ErrAccountBlocked):
						s.recordPolicyViolationAudit(ctx, accountID, "account_blocked")
						s.logOutcome(ctx, accountID, botID, "account_blocked")
						httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeAccountBlocked, err)
					case errors.Is(err, inferencetiers.ErrPlanCloudInferenceDisabled):
						s.recordPolicyViolationAudit(ctx, accountID, "plan_cloud_inference_disabled")
						s.logOutcome(ctx, accountID, botID, "model_policy_violation")
						httpx.ErrorContext(w, ctx, http.StatusForbidden, CodeModelPolicyViolation, &httpx.FieldError{
							Field:   "/default_selection/model_ref",
							Message: "HuGo Cloud Inference is disabled on the account subscription plan",
						})
					case errors.Is(err, inferencetiers.ErrOrgCloudInferenceDisabled):
						s.recordPolicyViolationAudit(ctx, accountID, "org_cloud_inference_disabled")
						s.logOutcome(ctx, accountID, botID, "model_policy_violation")
						httpx.ErrorContext(w, ctx, http.StatusForbidden, CodeModelPolicyViolation, &httpx.FieldError{
							Field:   "/default_selection/model_ref",
							Message: "HuGo Cloud Inference is disabled by Organization policy",
						})
					case errors.Is(err, inferencetiers.ErrModelNotEnabledInBifrost):
						s.recordPolicyViolationAudit(ctx, accountID, "bifrost_model_disabled")
						s.logOutcome(ctx, accountID, botID, "model_policy_violation")
						httpx.ErrorContext(w, ctx, http.StatusForbidden, CodeModelPolicyViolation, &httpx.FieldError{
							Field:   "/default_selection/model_ref",
							Message: "model is not enabled on the Cloud Bifrost Router",
						})
					case errors.Is(err, inferencetiers.ErrModelNotEnabledInPlan):
						s.recordPolicyViolationAudit(ctx, accountID, "plan_model_not_enabled")
						s.logOutcome(ctx, accountID, botID, "model_policy_violation")
						httpx.ErrorContext(w, ctx, http.StatusForbidden, CodeModelPolicyViolation, &httpx.FieldError{
							Field:   "/default_selection/model_ref",
							Message: "model is not enabled on the account subscription plan",
						})
					case errors.Is(err, inferencetiers.ErrTeamTokenDisabled):
						s.recordPolicyViolationAudit(ctx, accountID, "org_team_token_disabled")
						s.logOutcome(ctx, accountID, botID, "model_policy_violation")
						httpx.ErrorContext(w, ctx, http.StatusForbidden, CodeModelPolicyViolation, &httpx.FieldError{
							Field:   "/default_selection/model_ref",
							Message: "Team/Org Token inference access is unavailable or disabled by the Team/Org Admin",
						})
					case errors.Is(err, inferencetiers.ErrTeamByokDisabled):
						s.recordPolicyViolationAudit(ctx, accountID, "org_team_byok_disabled")
						s.logOutcome(ctx, accountID, botID, "model_policy_violation")
						httpx.ErrorContext(w, ctx, http.StatusForbidden, CodeModelPolicyViolation, &httpx.FieldError{
							Field:   "/default_selection/model_ref",
							Message: "Team BYOK access is disabled by the Team/Org Admin",
						})
					case errors.Is(err, inferencetiers.ErrOrgRequired):
						s.recordPolicyViolationAudit(ctx, accountID, "org_account_required")
						s.logOutcome(ctx, accountID, botID, "model_policy_violation")
						httpx.ErrorContext(w, ctx, http.StatusForbidden, CodeModelPolicyViolation, &httpx.FieldError{
							Field:   "/default_selection/model_ref",
							Message: "Team/Org models are only available to organization accounts",
						})
					case errors.Is(err, inferencetiers.ErrModelNotEnabledByOrgAdmin):
						s.recordPolicyViolationAudit(ctx, accountID, "org_model_not_enabled")
						s.logOutcome(ctx, accountID, botID, "model_policy_violation")
						httpx.ErrorContext(w, ctx, http.StatusForbidden, CodeModelPolicyViolation, &httpx.FieldError{
							Field:   "/default_selection/model_ref",
							Message: "model is not enabled by the Team/Org Admin",
						})
					default:
						s.writeStoreError(w, r, accountID, botID, "evaluate_org_inference_access", err)
					}
					return false
				}
			}
		}
	}

	return true
}

func (s *Server) resolveCallerRoles(ctx context.Context, accountID string) []string {
	concreteEnf, _ := s.resolveEnforcer()
	if concreteEnf == nil {
		return nil
	}
	principal, ok := enforcer.PrincipalFromContext(ctx)
	if !ok || strings.TrimSpace(principal.Subject) == "" {
		return nil
	}
	dom := enforcer.DomainForAccount(accountID)
	rawRoles := concreteEnf.Synced().GetRolesForUserInDomain(principal.Subject, dom)
	if len(rawRoles) == 0 {
		return nil
	}
	out := make([]string, 0, len(rawRoles))
	seen := make(map[string]bool, len(rawRoles))
	for _, r := range rawRoles {
		stripped := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(r), "role:")))
		if stripped == "" || seen[stripped] {
			continue
		}
		seen[stripped] = true
		out = append(out, stripped)
	}
	return out
}

func (s *Server) recordPolicyViolationAudit(ctx context.Context, accountID, reason string) {
	aud := s.resolveAuditor()
	if aud == nil {
		return
	}
	actor := ""
	if p, ok := enforcer.PrincipalFromContext(ctx); ok {
		actor = p.Subject
	}
	_ = aud.RecordAuthzRefusal(ctx, enforcer.RefusalAuditEvent{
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

// ---- Transactional persistence, command queueing, live forwarding & event publishing ----

type writeScope struct {
	bots         ports.BotRepo[botsstore.Bot]
	grants       ports.Repo[botsstore.BotGrant]
	commands     ports.Commands
	devices      ports.DeviceRepo[devices.Device]
	leases       ports.BotLeaseRepo[devices.BotLease]
	computers    ports.ComputerRepo[computers.Computer]
	entitlements EntitlementChecker
}

// runWriteTx executes bot/grant persistence AND command enqueue in ONE atomic
// transaction. When backed by the shared SQL database from WireApp, it opens a
// single gorm transaction (binding all store reads/writes to tx so SQLite
// MaxOpenConns(1) never deadlocks) so bot rows, grants, and commands commit or
// roll back together.
func (s *Server) runWriteTx(ctx context.Context, fn func(context.Context, writeScope) error) error {
	cmdPort := s.resolveCommands()
	if s.sqlDB != nil && s.sqlBotsBacked {
		return s.sqlDB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			bStore, err := botsstore.New(
				tx,
				s.botsDialect,
				botsstore.WithClock(s.clock),
				botsstore.WithLogger(s.logger),
			)
			if err != nil {
				return err
			}
			dStore, err := devices.NewStore(
				tx,
				s.devicesDialect,
				devices.WithClock(s.clock),
				devices.WithLogger(s.logger),
			)
			if err != nil {
				return err
			}
			txComps := s.resolveComputers()
			if txComps == s.defaultComputers {
				if cStore, cerr := computers.NewStore(tx, s.computersDialect, computers.WithLogger(s.logger)); cerr == nil {
					txComps = cStore.Computers()
				}
			}
			txEnt := s.resolveEntitlements()
			if sc, ok := txEnt.(*storeEntitlementChecker); ok {
				txEnt = &storeEntitlementChecker{
					db:      tx,
					dialect: sc.dialect,
					logger:  sc.logger,
				}
			}
			txCmds := cmdPort
			if s.defaultCommands != nil && cmdPort == s.defaultCommands {
				txCmds = &txSQLCommands{tx: tx, dialect: s.devicesDialect, clock: s.clock}
			}
			scope := writeScope{
				bots:         bStore.Bots(),
				grants:       &txSQLGrants{tx: tx, inner: bStore.BotGrants()},
				commands:     txCmds,
				devices:      dStore.Devices,
				leases:       dStore.BotLeases,
				computers:    txComps,
				entitlements: txEnt,
			}
			return fn(ctx, scope)
		})
	}

	return s.inTx(ctx, func(txCtx context.Context) error {
		return fn(txCtx, writeScope{
			bots:         s.bots,
			grants:       s.grants,
			commands:     cmdPort,
			devices:      s.resolveDevices(),
			leases:       s.resolveLeases(),
			computers:    s.resolveComputers(),
			entitlements: s.resolveEntitlements(),
		})
	})
}

type txSQLGrants struct {
	tx    *gorm.DB
	inner *botsstore.BotGrantRepo
}

func (g *txSQLGrants) Get(ctx context.Context, id string) (botsstore.BotGrant, error) {
	return g.inner.Get(ctx, id)
}

func (g *txSQLGrants) List(ctx context.Context, opts ports.ListOpts) (ports.Page[botsstore.BotGrant], error) {
	return g.inner.List(ctx, opts)
}

func (g *txSQLGrants) Put(ctx context.Context, item botsstore.BotGrant) error {
	return g.inner.Put(ctx, item)
}

func (g *txSQLGrants) Delete(ctx context.Context, id string) error {
	return g.inner.Delete(ctx, id)
}

func (g *txSQLGrants) ListByBot(ctx context.Context, botID string) ([]botsstore.BotGrant, error) {
	return g.inner.ListByBot(ctx, botID)
}

func (g *txSQLGrants) ReplaceForBot(ctx context.Context, botID string, grants []botsstore.BotGrant) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if err := g.tx.WithContext(ctx).Where("account_id = ? AND bot_id = ?", acct, botID).Delete(&botsstore.BotGrant{}).Error; err != nil {
		return err
	}
	for _, item := range grants {
		item.AccountID = acct
		item.BotID = botID
		if err := g.inner.Put(ctx, item); err != nil {
			return err
		}
	}
	return nil
}

type txSQLCommands struct {
	tx      *gorm.DB
	dialect devices.Dialect
	clock   ports.Clock
}

func (c *txSQLCommands) Enqueue(ctx context.Context, deviceID, cmdType string, payload json.RawMessage) (ports.Command, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Command{}, err
	}
	if strings.TrimSpace(deviceID) == "" || strings.TrimSpace(cmdType) == "" {
		return ports.Command{}, fmt.Errorf("%w: device_id and command type are required", ports.ErrInvalidInput)
	}
	db := c.tx.WithContext(ctx)
	lockQ := db
	if c.dialect == devices.DialectPostgres {
		lockQ = lockQ.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var lockedID string
	if err := lockQ.Table("devices").
		Select("id").
		Where("id = ? AND account_id = ? AND revoked_at IS NULL", deviceID, acct).
		Take(&lockedID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ports.Command{}, ports.ErrNotFound
		}
		return ports.Command{}, err
	}

	var maxCSeq int64
	if err := db.Table("commands").
		Select("COALESCE(MAX(cseq), 0)").
		Where("device_id = ? AND account_id = ?", deviceID, acct).
		Scan(&maxCSeq).Error; err != nil {
		return ports.Command{}, err
	}

	now := c.clock.Now().UTC()
	row := devices.Command{
		DeviceID:  deviceID,
		CSeq:      maxCSeq + 1,
		AccountID: acct,
		Type:      cmdType,
		Payload:   devices.JSONB(payload),
		Status:    devices.CommandStatusPending,
		CreatedAt: now,
	}
	if err := db.Create(&row).Error; err != nil {
		return ports.Command{}, err
	}
	return ports.Command{
		DeviceID:  row.DeviceID,
		CSeq:      row.CSeq,
		AccountID: row.AccountID,
		Type:      row.Type,
		Payload:   json.RawMessage(row.Payload),
		Status:    ports.CommandStatus(row.Status),
		CreatedAt: row.CreatedAt,
	}, nil
}

func (s *Server) inTx(ctx context.Context, fn func(context.Context) error) error {
	if s.tx == nil {
		return fn(ctx)
	}
	return s.tx.InTx(ctx, fn)
}

func (s *Server) createBotRecord(ctx context.Context, repo ports.BotRepo[botsstore.Bot], bot botsstore.Bot) error {
	if vr, ok := repo.(ports.VersionedRepo[botsstore.Bot]); ok {
		return vr.PutIfVersion(ctx, bot, 0)
	}
	if _, err := repo.Get(ctx, bot.ID); err == nil {
		return ports.ErrConflict
	} else if !errors.Is(err, ports.ErrNotFound) {
		return err
	}
	return repo.Put(ctx, bot)
}

func (s *Server) updateBotRecord(ctx context.Context, repo ports.BotRepo[botsstore.Bot], bot botsstore.Bot, baseVersion int64) error {
	if vr, ok := repo.(ports.VersionedRepo[botsstore.Bot]); ok {
		return vr.PutIfVersion(ctx, bot, baseVersion)
	}
	cur, err := repo.Get(ctx, bot.ID)
	if err != nil {
		return err
	}
	if cur.Version != baseVersion {
		return ports.ErrConflict
	}
	return repo.Put(ctx, bot)
}

type botGrantLister interface {
	ListByBot(ctx context.Context, botID string) ([]botsstore.BotGrant, error)
}

type botGrantReplacer interface {
	ReplaceForBot(ctx context.Context, botID string, grants []botsstore.BotGrant) error
}

func (s *Server) listBotGrants(ctx context.Context, botID string) ([]botsstore.BotGrant, error) {
	if s.grants == nil {
		return nil, fmt.Errorf("%w: grants repository is not configured", errServiceUnavailable)
	}
	return listAllBotGrants(ctx, s.grants, botID)
}

func (s *Server) isDeviceActiveForAccount(ctx context.Context, devRepo ports.DeviceRepo[devices.Device], accountID, deviceID string) bool {
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return false
	}
	if devRepo == nil {
		return true
	}
	dev, err := devRepo.Get(ctx, deviceID)
	if err != nil {
		return false
	}
	if dev.AccountID != "" && dev.AccountID != accountID {
		return false
	}
	return dev.RevokedAt == nil
}

func (s *Server) resolveComputerDeviceID(
	ctx context.Context,
	devRepo ports.DeviceRepo[devices.Device],
	compRepo ports.ComputerRepo[computers.Computer],
	accountID string,
	computerID string,
) string {
	computerID = strings.TrimSpace(computerID)
	if computerID == "" {
		return ""
	}
	if compRepo != nil {
		comp, err := compRepo.Get(ctx, computerID)
		if err == nil {
			if comp.AccountID != "" && comp.AccountID != accountID {
				return ""
			}
			if comp.DeviceID == nil {
				return ""
			}
			did := strings.TrimSpace(*comp.DeviceID)
			if did != "" && s.isDeviceActiveForAccount(ctx, devRepo, accountID, did) {
				return did
			}
			return ""
		}
		if !errors.Is(err, ports.ErrNotFound) {
			return ""
		}
	}
	// Fallback when computer_id directly references a paired device ID.
	if devRepo != nil {
		if dev, err := devRepo.Get(ctx, computerID); err == nil {
			if (dev.AccountID == "" || dev.AccountID == accountID) && dev.RevokedAt == nil {
				return dev.ID
			}
		}
		return ""
	}
	return computerID
}

func (s *Server) resolveTargetDeviceID(ctx context.Context, accountID string, bot botsstore.Bot) string {
	return s.resolveTargetDeviceIDWith(ctx, accountID, bot, s.resolveDevices(), s.resolveLeases(), s.resolveComputers())
}

func (s *Server) resolveTargetDeviceIDWith(
	ctx context.Context,
	accountID string,
	bot botsstore.Bot,
	devRepo ports.DeviceRepo[devices.Device],
	leaseRepo ports.BotLeaseRepo[devices.BotLease],
	compRepo ports.ComputerRepo[computers.Computer],
) string {
	// 1. Explicit DeviceResolver takes precedence when configured.
	if dr := s.resolveDeviceResolver(); dr != nil {
		if did, err := dr.ResolveDevice(ctx, bot); err == nil {
			did = strings.TrimSpace(did)
			if did != "" && s.isDeviceActiveForAccount(ctx, devRepo, accountID, did) {
				return did
			}
		}
	}

	// 2. Active, non-expired, fenced bot lease owned by this account on a
	//    non-revoked device.
	if leaseRepo != nil {
		if leaseRow, err := leaseRepo.Get(ctx, bot.ID); err == nil {
			now := s.clock.Now().UTC()
			did := strings.TrimSpace(leaseRow.DeviceID)
			if did != "" &&
				(leaseRow.AccountID == "" || leaseRow.AccountID == accountID) &&
				leaseRow.Fence >= 1 &&
				leaseRow.ExpiresAt.After(now) &&
				s.isDeviceActiveForAccount(ctx, devRepo, accountID, did) {
				return did
			}
		}
	}

	// 3. Respect bot.Placement strictly.
	placement := strings.TrimSpace(bot.Placement)
	switch placement {
	case "cloud":
		// Cloud-placed bots never fall back to arbitrary host devices.
		return ""

	case "companion":
		// Companion-placed bots resolve strictly through bot.ComputerID -> computers.device_id.
		if bot.ComputerID != nil && strings.TrimSpace(*bot.ComputerID) != "" {
			return s.resolveComputerDeviceID(ctx, devRepo, compRepo, accountID, *bot.ComputerID)
		}
		return ""
	}

	// 4. Host / local / host_with_failover / hybrid: prefer bot.ComputerID first.
	if bot.ComputerID != nil && strings.TrimSpace(*bot.ComputerID) != "" {
		if did := s.resolveComputerDeviceID(ctx, devRepo, compRepo, accountID, *bot.ComputerID); did != "" {
			return did
		}
	}

	// 5. Paginate ALL non-revoked devices for this account and select one matching
	//    the placement policy. Prefer SQL-side `revoked=false` filtering, falling
	//    back to unfiltered pagination with in-memory RevokedAt checks if a fake
	//    or custom DeviceRepo does not implement the `revoked` filter key.
	if devRepo == nil {
		return ""
	}
	allowCompanionFallback := placement == "host_with_failover" || placement == "hybrid"
	if target, sawAny := scanDevicesForTarget(ctx, devRepo, accountID, allowCompanionFallback, map[string]string{"revoked": "false"}); target != "" {
		return target
	} else if !sawAny {
		target, _ = scanDevicesForTarget(ctx, devRepo, accountID, allowCompanionFallback, nil)
		return target
	}
	return ""
}

func scanDevicesForTarget(
	ctx context.Context,
	devRepo ports.DeviceRepo[devices.Device],
	accountID string,
	allowCompanionFallback bool,
	filter map[string]string,
) (target string, sawAny bool) {
	var (
		companionCandidate string
		cursor             string
	)
	for pageNum := 0; pageNum < maxPaginationPages; pageNum++ {
		page, err := devRepo.List(ctx, ports.ListOpts{
			Limit:  ports.MaxPageLimit,
			Cursor: cursor,
			Filter: filter,
		})
		if err != nil {
			return "", sawAny
		}
		if len(page.Items) > 0 {
			sawAny = true
		}
		for _, dev := range page.Items {
			if dev.RevokedAt != nil || strings.TrimSpace(dev.ID) == "" {
				continue
			}
			if dev.AccountID != "" && dev.AccountID != accountID {
				continue
			}
			if dev.Kind == devices.DeviceKindCompanion {
				if allowCompanionFallback && companionCandidate == "" {
					companionCandidate = dev.ID
				}
				continue
			}
			return dev.ID, true
		}
		if page.NextCursor == "" || page.NextCursor == cursor {
			break
		}
		cursor = page.NextCursor
	}
	if allowCompanionFallback {
		return companionCandidate, sawAny
	}
	return "", sawAny
}

func (s *Server) enqueueBotCommandTx(
	ctx context.Context,
	scope writeScope,
	accountID string,
	bot botsstore.Bot,
	cmdType string,
	payload any,
) (int64, bool, error) {
	if scope.commands == nil {
		return 0, false, nil
	}
	deviceID := s.resolveTargetDeviceIDWith(ctx, accountID, bot, scope.devices, scope.leases, scope.computers)
	if deviceID == "" {
		return 0, false, nil
	}
	rawPayload, err := json.Marshal(payload)
	if err != nil {
		s.logger.Warn("api.api_bots",
			slog.String("account_id", accountID),
			slog.String("bot_id", bot.ID),
			slog.String("run_id", ""),
			slog.String("outcome", "command_marshal_failed"),
		)
		return 0, false, fmt.Errorf("marshal %s payload: %w", cmdType, err)
	}
	cmd, err := scope.commands.Enqueue(ctx, deviceID, cmdType, rawPayload)
	if err != nil {
		s.logger.Warn("api.api_bots",
			slog.String("account_id", accountID),
			slog.String("bot_id", bot.ID),
			slog.String("run_id", ""),
			slog.String("outcome", "command_enqueue_failed"),
		)
		return 0, false, fmt.Errorf("enqueue %s: %w", cmdType, err)
	}
	return cmd.CSeq, true, nil
}

func (s *Server) maybeForwardLive(
	w http.ResponseWriter,
	r *http.Request,
	accountID string,
	principal enforcer.Principal,
	bot botsstore.Bot,
	rawBody []byte,
) bool {
	fwd := s.resolveForwarder()
	if fwd == nil {
		return false
	}
	wantLive := strings.EqualFold(strings.TrimSpace(r.Header.Get(HeaderForwardMode)), "live")
	if !wantLive && s.resolveCommands() != nil {
		return false
	}
	deviceID := s.resolveTargetDeviceID(r.Context(), accountID, bot)
	if deviceID == "" {
		if wantLive {
			s.logOutcome(r.Context(), accountID, bot.ID, "bot_offline")
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeBotOffline, ports.ErrBotOffline)
			return true
		}
		return false
	}

	// Restore the drained request body, scrub caller credentials, and bind
	// verified cloud identity headers before forwarding downstream.
	fwdReq := r.Clone(r.Context())
	fwdReq.Header = r.Header.Clone()
	fwdReq.Header.Del("Authorization")
	fwdReq.Header.Del("Cookie")
	fwdReq.Header.Del("Proxy-Authorization")
	fwdReq.Header.Set("X-Hugo-Account", accountID)
	actor := principal.UserID
	if actor == "" {
		actor = principal.Subject
	}
	if actor != "" {
		fwdReq.Header.Set("X-Hugo-Actor", actor)
	}
	if len(rawBody) > 0 {
		bodyCopy := slices.Clone(rawBody)
		fwdReq.Body = io.NopCloser(bytes.NewReader(bodyCopy))
		fwdReq.ContentLength = int64(len(bodyCopy))
		fwdReq.GetBody = func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(bodyCopy)), nil
		}
	} else {
		fwdReq.Body = http.NoBody
		fwdReq.ContentLength = 0
	}

	err := fwd.Forward(w, fwdReq, deviceID)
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
	bus := s.resolveBus()
	if bus == nil {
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
	_ = bus.Publish(ctx, topic, payload)
}

// ---- Request decoding, validation & response projection ----

func (s *Server) readOptionalBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	ctx := r.Context()
	if r.Body == nil {
		return nil, true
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
	if len(bytes.TrimSpace(body)) == 0 {
		return nil, true
	}
	return body, true
}

func (s *Server) decodeObjectBody(w http.ResponseWriter, r *http.Request) (map[string]json.RawMessage, []byte, bool) {
	ctx := r.Context()
	if r.Body == nil {
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("request body is required"))
		return nil, nil, false
	}
	body, ok := s.readOptionalBody(w, r)
	if !ok {
		return nil, nil, false
	}
	obj, ok := s.decodeObjectBytes(w, ctx, body)
	if !ok {
		return nil, nil, false
	}
	return obj, body, true
}

func (s *Server) decodeObjectBytes(w http.ResponseWriter, ctx context.Context, body []byte) (map[string]json.RawMessage, bool) {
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

func extractBotListFilter(r *http.Request, params gen.ListBotsParams) (map[string]string, error) {
	q := r.URL.Query()
	filter := make(map[string]string)

	placement := strings.TrimSpace(q.Get("placement"))
	if placement == "" && params.Placement != nil {
		placement = strings.TrimSpace(string(*params.Placement))
	}
	if placement != "" {
		if !validPlacements[placement] {
			return nil, fmt.Errorf("invalid placement filter %q", placement)
		}
		filter["placement"] = placement
	}

	approvalMode := strings.TrimSpace(q.Get("approval_mode"))
	if approvalMode == "" && params.ApprovalMode != nil {
		approvalMode = strings.TrimSpace(string(*params.ApprovalMode))
	}
	if approvalMode != "" {
		if !validApprovalModes[approvalMode] {
			return nil, fmt.Errorf("invalid approval_mode filter %q", approvalMode)
		}
		filter["approval_mode"] = approvalMode
	}

	name := strings.TrimSpace(q.Get("name"))
	if name == "" && params.Name != nil {
		name = strings.TrimSpace(*params.Name)
	}
	if name != "" {
		if len(name) > maxNameLength {
			return nil, fmt.Errorf("name filter exceeds %d characters", maxNameLength)
		}
		filter["name"] = name
	}

	computerID := strings.TrimSpace(q.Get("computer_id"))
	if computerID == "" && params.ComputerId != nil {
		computerID = strings.TrimSpace(*params.ComputerId)
	}
	if computerID != "" {
		if !ulidPattern.MatchString(computerID) {
			return nil, fmt.Errorf("computer_id filter must be a valid 26-character ULID")
		}
		filter["computer_id"] = computerID
	}

	memRaw := strings.TrimSpace(q.Get("memory_on"))
	if memRaw != "" {
		parsed, err := strconv.ParseBool(memRaw)
		if err != nil {
			return nil, fmt.Errorf("invalid memory_on filter %q", memRaw)
		}
		filter["memory_on"] = strconv.FormatBool(parsed)
	} else if params.MemoryOn != nil {
		filter["memory_on"] = strconv.FormatBool(*params.MemoryOn)
	}

	return filter, nil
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

func (s *Server) writeMutationError(w http.ResponseWriter, r *http.Request, accountID, botID, op string, err error) {
	var limitErr *botLimitError
	if errors.As(err, &limitErr) {
		s.logOutcome(r.Context(), accountID, botID, "bot_limit_exceeded")
		httpx.ErrorContext(w, r.Context(), http.StatusForbidden, CodeBotLimit, limitErr)
		return
	}
	s.writeStoreError(w, r, accountID, botID, op, err)
}

func (s *Server) writeStoreError(w http.ResponseWriter, r *http.Request, accountID, botID, op string, err error) {
	if errors.Is(err, errServiceUnavailable) {
		s.logOutcome(r.Context(), accountID, botID, op+"_unavailable")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, err)
		return
	}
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

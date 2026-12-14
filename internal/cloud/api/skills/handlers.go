// Package skills implements the HUGO Cloud and local API handlers for the
// skills domain (API-SKILLS + CR-003 multi-file skill bundles, digest-pinned
// script approvals, and per-bot skill attach/detach).
//
// All HTTP request and response types are generated from api/openapi/hugo.v1.yaml
// into api/gen. Authorization is enforced via Casbin (internal/authz/enforcer)
// with strict account-scoped tenant isolation (cross-tenant -> 404, same-tenant
// unauthorized -> 403).
package skills

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/http/httptest"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	skillfiles "github.com/hugo-ai/hugo/internal/skills/files"
	"github.com/hugo-ai/hugo/internal/skills/importer"
	"github.com/hugo-ai/hugo/internal/skills/loader"
	skillstore "github.com/hugo-ai/hugo/internal/skills/store"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/capabilities"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	permstore "github.com/hugo-ai/hugo/internal/store/teampermissions"
	"github.com/hugo-ai/hugo/pkg/ports"
	"gorm.io/gorm"
)

const (
	// LogEvent is the canonical structured log event name for API-SKILLS.
	LogEvent = "api.api_skills"

	// Remote command types enqueued on cloud config writes and applied on hugod.
	CmdSkillCreate        = skillstore.CmdSkillCreate
	CmdSkillUpdate        = skillstore.CmdSkillUpdate
	CmdSkillDelete        = skillstore.CmdSkillDelete
	CmdSkillRollback      = skillstore.CmdSkillRollback
	CmdSkillFilePut       = "skill.file.put"
	CmdSkillFileDelete    = "skill.file.delete"
	CmdSkillScriptApprove = "skill.script.approve"
	CmdSkillScriptRevoke  = "skill.script.revoke"
	CmdSkillBotAttach     = "skill.bot.attach"
	CmdSkillBotDetach     = "skill.bot.detach"

	ulidMaxLen = 26
)

// DeviceResolver resolves the target device ID for cloud-to-bot command
// enqueueing and live request forwarding (e.g. testSkill).
type DeviceResolver interface {
	ResolveDeviceID(ctx context.Context, accountID, botID string) (string, error)
}

// MultiDeviceResolver optionally resolves all active target device IDs for an
// account-scoped or bot-scoped sync command fan-out.
type MultiDeviceResolver interface {
	ResolveDeviceIDs(ctx context.Context, accountID, botID string) ([]string, error)
}

// DeviceVerifier optionally validates that an explicitly provided device_id
// belongs to accountID and has not been revoked.
type DeviceVerifier interface {
	VerifyDeviceID(ctx context.Context, accountID, deviceID string) bool
}

// DeviceResolverFunc adapts a function to DeviceResolver.
type DeviceResolverFunc func(ctx context.Context, accountID, botID string) (string, error)

// ResolveDeviceID implements DeviceResolver.
func (f DeviceResolverFunc) ResolveDeviceID(ctx context.Context, accountID, botID string) (string, error) {
	return f(ctx, accountID, botID)
}

type sqlDeviceResolver struct {
	db    *gorm.DB
	clock ports.Clock
}

// NewSQLDeviceResolver builds a tenant-scoped GORM/SQL DeviceResolver that
// resolves botID -> bots.computer_id -> computers.device_id (verified active in
// devices), falls back to active bot_leases, and lists active non-revoked
// account devices for account-scoped mutations.
func NewSQLDeviceResolver(db *gorm.DB, clock ports.Clock) DeviceResolver {
	if db == nil {
		return nil
	}
	if clock == nil {
		clock = ports.RealClock{}
	}
	return &sqlDeviceResolver{db: db, clock: clock}
}

func (r *sqlDeviceResolver) withTenantDB(ctx context.Context, accountID string, fn func(tx *gorm.DB) error) error {
	if r == nil || r.db == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if tx.Dialector != nil && tx.Dialector.Name() == "postgres" {
			if err := tx.Exec("SELECT set_config('app.account_id', ?, true)", accountID).Error; err != nil {
				return err
			}
		}
		return fn(tx)
	})
}

func (r *sqlDeviceResolver) ResolveDeviceID(ctx context.Context, accountID, botID string) (string, error) {
	acct := strings.TrimSpace(accountID)
	bot := strings.TrimSpace(botID)
	if acct == "" || r == nil || r.db == nil {
		return "", nil
	}

	if bot != "" {
		// Primary path: bots.computer_id -> computers.device_id -> active devices row.
		var devID string
		_ = r.withTenantDB(ctx, acct, func(tx *gorm.DB) error {
			var row struct {
				DeviceID string `gorm:"column:device_id"`
			}
			if err := tx.Raw(
				`SELECT d.id AS device_id
				   FROM bots b
				   INNER JOIN computers c
				           ON c.id = b.computer_id
				          AND c.account_id = b.account_id
				   INNER JOIN devices d
				           ON d.id = c.device_id
				          AND d.account_id = b.account_id
				  WHERE b.id = ?
				    AND b.account_id = ?
				    AND b.deleted_at IS NULL
				    AND c.device_id IS NOT NULL
				    AND d.revoked_at IS NULL
				  LIMIT 1`,
				bot, acct,
			).Scan(&row).Error; err == nil {
				devID = strings.TrimSpace(row.DeviceID)
			}
			return nil
		})
		if devID != "" {
			return devID, nil
		}

		// Fallback path (separate tenant transaction so any SQL error in either
		// query cannot poison a PostgreSQL transaction): active writer lease
		// for this bot on a non-revoked device.
		now := r.clock.Now().UTC()
		_ = r.withTenantDB(ctx, acct, func(tx *gorm.DB) error {
			var leaseRow struct {
				DeviceID string `gorm:"column:device_id"`
			}
			if err := tx.Raw(
				`SELECT d.id AS device_id
				   FROM bot_leases bl
				   INNER JOIN devices d
				           ON d.id = bl.device_id
				          AND d.account_id = bl.account_id
				  WHERE bl.bot_id = ?
				    AND bl.account_id = ?
				    AND bl.expires_at > ?
				    AND d.revoked_at IS NULL
				  LIMIT 1`,
				bot, acct, now,
			).Scan(&leaseRow).Error; err == nil {
				devID = strings.TrimSpace(leaseRow.DeviceID)
			}
			return nil
		})
		return devID, nil
	}

	// Account-scoped lookup: most recently seen active non-revoked device in account.
	var devID string
	err := r.withTenantDB(ctx, acct, func(tx *gorm.DB) error {
		var acctRow struct {
			DeviceID string `gorm:"column:device_id"`
		}
		if err := tx.Raw(
			`SELECT id AS device_id
			   FROM devices
			  WHERE account_id = ?
			    AND revoked_at IS NULL
			  ORDER BY CASE WHEN last_seen_at IS NULL THEN 1 ELSE 0 END ASC, last_seen_at DESC, id ASC
			  LIMIT 1`,
			acct,
		).Scan(&acctRow).Error; err == nil {
			devID = strings.TrimSpace(acctRow.DeviceID)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return devID, nil
}

func (r *sqlDeviceResolver) ResolveDeviceIDs(ctx context.Context, accountID, botID string) ([]string, error) {
	acct := strings.TrimSpace(accountID)
	bot := strings.TrimSpace(botID)
	if acct == "" || r == nil || r.db == nil {
		return nil, nil
	}

	if bot != "" {
		devID, err := r.ResolveDeviceID(ctx, acct, bot)
		if err != nil || devID == "" {
			return nil, err
		}
		return []string{devID}, nil
	}

	var out []string
	err := r.withTenantDB(ctx, acct, func(tx *gorm.DB) error {
		var rows []struct {
			DeviceID string `gorm:"column:device_id"`
		}
		qErr := tx.Raw(
			`SELECT id AS device_id
			   FROM devices
			  WHERE account_id = ?
			    AND revoked_at IS NULL
			  ORDER BY CASE WHEN last_seen_at IS NULL THEN 1 ELSE 0 END ASC, last_seen_at DESC, id ASC`,
			acct,
		).Scan(&rows).Error
		if qErr != nil {
			return nil
		}
		seen := make(map[string]struct{}, len(rows))
		for _, row := range rows {
			id := strings.TrimSpace(row.DeviceID)
			if id == "" {
				continue
			}
			if _, dup := seen[id]; dup {
				continue
			}
			seen[id] = struct{}{}
			out = append(out, id)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (r *sqlDeviceResolver) VerifyDeviceID(ctx context.Context, accountID, deviceID string) bool {
	acct := strings.TrimSpace(accountID)
	dev := strings.TrimSpace(deviceID)
	if acct == "" || dev == "" || r == nil || r.db == nil {
		return false
	}
	var matched bool
	_ = r.withTenantDB(ctx, acct, func(tx *gorm.DB) error {
		var row struct {
			DeviceID string `gorm:"column:device_id"`
		}
		if err := tx.Raw(
			`SELECT id AS device_id
			   FROM devices
			  WHERE id = ?
			    AND account_id = ?
			    AND revoked_at IS NULL
			  LIMIT 1`,
			dev, acct,
		).Scan(&row).Error; err == nil && strings.TrimSpace(row.DeviceID) != "" {
			matched = true
		}
		return nil
	})
	return matched
}

// Config configures the skills API Handler.
type Config struct {
	// Skills persists skill headers (`skills` table). Required.
	Skills ports.SkillRepo[mcpskills.Skill]

	// Revisions persists immutable revision rows (`skill_revisions`). Required.
	Revisions ports.Repo[mcpskills.SkillRevision]

	// Blobs stores content-addressed skill bundle files and manifests. Required.
	Blobs ports.Blobs

	// SkillFiles persists per-revision bundle file metadata (`skill_files`).
	SkillFiles ports.SkillFileRepo

	// ScriptApprovals persists digest-pinned script approvals (`skill_script_approvals`).
	ScriptApprovals ports.SkillScriptApprovalRepo

	// Grants persists per-bot skill grants (`bot_grants`) for attach/detach.
	Grants ports.Repo[bots.BotGrant]

	// Bots validates bot tenant ownership on attach/detach and bot-filtered reads.
	Bots ports.BotRepo[bots.Bot]

	// Commands enqueues asynchronous cloud-to-bot config sync commands.
	Commands ports.Commands

	// Forwarder forwards live operations (testSkill) to an online bot device.
	Forwarder ports.Forwarder

	// DeviceResolver resolves a target device ID when not explicitly passed.
	DeviceResolver DeviceResolver

	// GitHubClient overrides outbound GitHub API calls for importSkill (fakes in tests).
	GitHubClient importer.GitHubClient

	// Importer optionally supplies a pre-configured GitHubImporter.
	Importer *importer.GitHubImporter

	// Idempotency optionally persists Idempotency-Key responses for mutating endpoints.
	Idempotency ports.Repo[httpx.IdempotencyRecord]

	// Tx optionally wraps multi-table writes in a single transaction.
	Tx ports.Tx

	// Clock supplies UTC timestamps (defaults to ports.RealClock{}).
	Clock ports.Clock

	// Logger receives structured api.api_skills events.
	Logger *slog.Logger

	// NewID generates ULIDs for new records (defaults to mcpskills.NewULID).
	NewID func() string

	// LocalMode disables cloud command enqueueing and executes testSkill locally
	// (used on hugod's local HTTP API).
	LocalMode bool

	// TeamPermissions optionally resolves the CR-036 Team Permissions store for fail-closed checks.
	TeamPermissions func() *permstore.Store
}

// Handler implements all 17 OpenAPI skills operations (base 9 + CR-003 8).
type Handler struct {
	skills          ports.SkillRepo[mcpskills.Skill]
	revisions       ports.Repo[mcpskills.SkillRevision]
	blobs           ports.Blobs
	skillFiles      ports.SkillFileRepo
	scriptApprovals ports.SkillScriptApprovalRepo
	grants          ports.Repo[bots.BotGrant]
	bots            ports.BotRepo[bots.Bot]
	commands        ports.Commands
	forwarder       ports.Forwarder
	deviceResolver  DeviceResolver
	store           *skillstore.Store
	filesMgr        *skillfiles.Manager
	importer        *importer.GitHubImporter
	idempotency     *httpx.IdempotencyMiddleware
	clock           ports.Clock
	logger          *slog.Logger
	newID           func() string
	localMode       bool
	teamPermissions func() *permstore.Store
}

// New constructs a validated skills API Handler.
func New(cfg Config) (*Handler, error) {
	if cfg.Skills == nil {
		return nil, fmt.Errorf("%w: skills repository is required", ports.ErrInvalidInput)
	}
	if cfg.Revisions == nil {
		return nil, fmt.Errorf("%w: skill revisions repository is required", ports.ErrInvalidInput)
	}
	if cfg.Blobs == nil {
		return nil, fmt.Errorf("%w: blobs store is required", ports.ErrInvalidInput)
	}

	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	idGen := cfg.NewID
	if idGen == nil {
		idGen = mcpskills.NewULID
	}

	st, err := skillstore.New(skillstore.Config{
		Skills:          cfg.Skills,
		Revisions:       cfg.Revisions,
		Blobs:           cfg.Blobs,
		SkillFiles:      cfg.SkillFiles,
		ScriptApprovals: cfg.ScriptApprovals,
		Tx:              cfg.Tx,
		Clock:           clk,
		Logger:          logger,
	})
	if err != nil {
		return nil, fmt.Errorf("skills api: init skill store: %w", err)
	}

	// skillfiles.Manager writes skills and skill_files inside one inTx callback,
	// whereas skillstore.Store only writes skills + skill_revisions inside runInTx
	// and writes skill_files afterward. Never share an mcpskills.Store transaction
	// with skillfiles.Manager when skill_files belongs to a separate store.
	fmTx := cfg.Tx
	if _, isMCPStore := cfg.Tx.(*mcpskills.Store); isMCPStore {
		fmTx = nil
	}

	var fm *skillfiles.Manager
	if cfg.SkillFiles != nil {
		fm, err = skillfiles.NewManager(skillfiles.Config{
			Skills:          asVersionedSkillRepo(cfg.Skills),
			Revisions:       cfg.Revisions,
			SkillFiles:      cfg.SkillFiles,
			Blobs:           cfg.Blobs,
			Grants:          cfg.Grants,
			Bots:            cfg.Bots,
			ScriptApprovals: cfg.ScriptApprovals,
			Tx:              fmTx,
			Clock:           clk,
			Logger:          logger,
			NewID:           idGen,
		})
		if err != nil {
			return nil, fmt.Errorf("skills api: init skill files manager: %w", err)
		}
	}

	imp := cfg.Importer
	if imp == nil {
		imp, err = importer.NewGitHubImporter(importer.GitHubImporterConfig{
			Store:  st,
			Client: cfg.GitHubClient,
			Clock:  clk,
			Logger: logger,
		})
		if err != nil {
			return nil, fmt.Errorf("skills api: init github importer: %w", err)
		}
	}

	var idemMW *httpx.IdempotencyMiddleware
	if cfg.Idempotency != nil {
		idemMW = httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
			Repo:  cfg.Idempotency,
			Clock: clk,
		})
	}

	return &Handler{
		skills:          cfg.Skills,
		revisions:       cfg.Revisions,
		blobs:           cfg.Blobs,
		skillFiles:      cfg.SkillFiles,
		scriptApprovals: cfg.ScriptApprovals,
		grants:          cfg.Grants,
		bots:            cfg.Bots,
		commands:        cfg.Commands,
		forwarder:       cfg.Forwarder,
		deviceResolver:  cfg.DeviceResolver,
		store:           st,
		filesMgr:        fm,
		importer:        imp,
		idempotency:     idemMW,
		clock:           clk,
		logger:          logger,
		newID:           idGen,
		localMode:       cfg.LocalMode,
		teamPermissions: cfg.TeamPermissions,
	}, nil
}

// Store returns the underlying versioned skill store.
func (h *Handler) Store() *skillstore.Store { return h.store }

// FilesManager returns the underlying multi-file bundle manager, or nil.
func (h *Handler) FilesManager() *skillfiles.Manager { return h.filesMgr }

// skillsServer wraps a base gen.ServerInterface to serve all 17 skills
// operations while delegating every other OpenAPI operation to base.
type skillsServer struct {
	gen.ServerInterface
	handler *Handler
	base    gen.ServerInterface
	app     *app.App
	once    sync.Once
}

// WrapServer composes h onto base so all 17 skills operations are served by h
// while every other operation delegates to base (defaulting to gen.Unimplemented{}).
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	s := newSkillsServer(base, h, nil)
	s.resolve()
	return s
}

func newSkillsServer(base gen.ServerInterface, h *Handler, a *app.App) *skillsServer {
	if prev, ok := base.(*skillsServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	return &skillsServer{handler: h, base: base, app: a}
}

func (s *skillsServer) resolve() {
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

func (s *skillsServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *skillsServer) withIdempotency(w http.ResponseWriter, r *http.Request, fn func(http.ResponseWriter, *http.Request)) {
	if s.handler != nil && s.handler.idempotency != nil && r.Header.Get(httpx.HeaderIdempotencyKey) != "" {
		s.handler.idempotency.Middleware(http.HandlerFunc(fn)).ServeHTTP(w, r)
		return
	}
	fn(w, r)
}

func (s *skillsServer) ListSkills(w http.ResponseWriter, r *http.Request, params gen.ListSkillsParams) {
	s.handler.ListSkills(w, r, params)
}

func (s *skillsServer) CreateSkill(w http.ResponseWriter, r *http.Request, params gen.CreateSkillParams) {
	s.withIdempotency(w, r, func(w http.ResponseWriter, r *http.Request) {
		s.handler.CreateSkill(w, r, params)
	})
}

func (s *skillsServer) ImportSkill(w http.ResponseWriter, r *http.Request, params gen.ImportSkillParams) {
	s.withIdempotency(w, r, func(w http.ResponseWriter, r *http.Request) {
		s.handler.ImportSkill(w, r, params)
	})
}

func (s *skillsServer) GetSkill(w http.ResponseWriter, r *http.Request, skillId string) {
	s.handler.GetSkill(w, r, skillId)
}

func (s *skillsServer) PutSkill(w http.ResponseWriter, r *http.Request, skillId string, params gen.PutSkillParams) {
	s.withIdempotency(w, r, func(w http.ResponseWriter, r *http.Request) {
		s.handler.PutSkill(w, r, skillId, params)
	})
}

func (s *skillsServer) DeleteSkill(w http.ResponseWriter, r *http.Request, skillId string, params gen.DeleteSkillParams) {
	s.withIdempotency(w, r, func(w http.ResponseWriter, r *http.Request) {
		s.handler.DeleteSkill(w, r, skillId, params)
	})
}

func (s *skillsServer) ListSkillRevisions(w http.ResponseWriter, r *http.Request, skillId string, params gen.ListSkillRevisionsParams) {
	s.handler.ListSkillRevisions(w, r, skillId, params)
}

func (s *skillsServer) RollbackSkill(w http.ResponseWriter, r *http.Request, skillId string, params gen.RollbackSkillParams) {
	s.withIdempotency(w, r, func(w http.ResponseWriter, r *http.Request) {
		s.handler.RollbackSkill(w, r, skillId, params)
	})
}

func (s *skillsServer) TestSkill(w http.ResponseWriter, r *http.Request, skillId string, params gen.TestSkillParams) {
	s.withIdempotency(w, r, func(w http.ResponseWriter, r *http.Request) {
		s.handler.TestSkill(w, r, skillId, params)
	})
}

func (s *skillsServer) ListSkillFiles(w http.ResponseWriter, r *http.Request, skillId string, params gen.ListSkillFilesParams) {
	s.handler.ListSkillFiles(w, r, skillId, params)
}

func (s *skillsServer) GetSkillFile(w http.ResponseWriter, r *http.Request, skillId string, params gen.GetSkillFileParams) {
	s.handler.GetSkillFile(w, r, skillId, params)
}

func (s *skillsServer) PutSkillFile(w http.ResponseWriter, r *http.Request, skillId string, params gen.PutSkillFileParams) {
	s.withIdempotency(w, r, func(w http.ResponseWriter, r *http.Request) {
		s.handler.PutSkillFile(w, r, skillId, params)
	})
}

func (s *skillsServer) DeleteSkillFile(w http.ResponseWriter, r *http.Request, skillId string, params gen.DeleteSkillFileParams) {
	s.withIdempotency(w, r, func(w http.ResponseWriter, r *http.Request) {
		s.handler.DeleteSkillFile(w, r, skillId, params)
	})
}

func (s *skillsServer) ApproveSkillScript(w http.ResponseWriter, r *http.Request, skillId string, params gen.ApproveSkillScriptParams) {
	s.withIdempotency(w, r, func(w http.ResponseWriter, r *http.Request) {
		s.handler.ApproveSkillScript(w, r, skillId, params)
	})
}

func (s *skillsServer) RevokeSkillScriptApproval(w http.ResponseWriter, r *http.Request, skillId string, approvalId string, params gen.RevokeSkillScriptApprovalParams) {
	s.withIdempotency(w, r, func(w http.ResponseWriter, r *http.Request) {
		s.handler.RevokeSkillScriptApproval(w, r, skillId, approvalId, params)
	})
}

func (s *skillsServer) AttachBotSkill(w http.ResponseWriter, r *http.Request, botId string, skillId string, params gen.AttachBotSkillParams) {
	s.withIdempotency(w, r, func(w http.ResponseWriter, r *http.Request) {
		s.handler.AttachBotSkill(w, r, botId, skillId, params)
	})
}

func (s *skillsServer) DetachBotSkill(w http.ResponseWriter, r *http.Request, botId string, skillId string, params gen.DetachBotSkillParams) {
	s.withIdempotency(w, r, func(w http.ResponseWriter, r *http.Request) {
		s.handler.DetachBotSkill(w, r, botId, skillId, params)
	})
}

// WireCloud wires the skills API handlers onto hugo-cloud's API App from
// cmd/hugo-cloud/wire.go whenever the skills repositories are registered.
func WireCloud(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
		return
	}

	rawSkills, ok := a.Repos.Lookup("skills")
	if !ok {
		return
	}
	skillsRepo, ok := rawSkills.(ports.SkillRepo[mcpskills.Skill])
	if !ok || skillsRepo == nil {
		return
	}

	rawRevs, ok := a.Repos.Lookup("skill_revisions")
	if !ok {
		return
	}
	revsRepo, ok := rawRevs.(ports.Repo[mcpskills.SkillRevision])
	if !ok || revsRepo == nil {
		return
	}

	var skillFilesRepo ports.SkillFileRepo
	if raw, exists := a.Repos.Lookup(capabilities.RepoNameSkillFiles); exists {
		skillFilesRepo, _ = raw.(ports.SkillFileRepo)
	}

	var approvalsRepo ports.SkillScriptApprovalRepo
	if raw, exists := a.Repos.Lookup(capabilities.RepoNameSkillScriptApprovals); exists {
		approvalsRepo, _ = raw.(ports.SkillScriptApprovalRepo)
	}

	var botsRepo ports.BotRepo[bots.Bot]
	if raw, exists := a.Repos.Lookup("bots"); exists {
		botsRepo, _ = raw.(ports.BotRepo[bots.Bot])
	}
	var grantsRepo ports.Repo[bots.BotGrant]
	if raw, exists := a.Repos.Lookup("bot_grants"); exists {
		grantsRepo, _ = raw.(ports.Repo[bots.BotGrant])
	}

	// Reuse the shared core GORM connection for bots / bot_grants and
	// tenant-scoped SQL device resolution (bots -> computers -> devices).
	var coreDB *gorm.DB
	var coreDialect bots.Dialect
	if rawCore, exists := a.Repos.Lookup("core.store"); exists {
		if cs, ok := rawCore.(*corestore.Store); ok && cs != nil && cs.DB() != nil {
			coreDB = cs.DB()
			coreDialect = bots.DialectPostgres
			if cs.Dialect() == corestore.DialectSQLite {
				coreDialect = bots.DialectSQLite
			}
		}
	}
	if coreDB != nil && (botsRepo == nil || grantsRepo == nil) {
		if bs, err := bots.New(coreDB, coreDialect, bots.WithClock(a.Clock), bots.WithLogger(a.Logger)); err == nil {
			if botsRepo == nil {
				botsRepo = bs.Bots()
			}
			if grantsRepo == nil {
				grantsRepo = bs.BotGrants()
			}
		}
	}

	var deviceResolver DeviceResolver
	if coreDB != nil {
		deviceResolver = NewSQLDeviceResolver(coreDB, a.Clock)
	}

	blobsStore := a.Blobs
	if blobsStore == nil {
		blobsStore = newFallbackBlobs(a.Clock)
		a.Blobs = blobsStore
	}

	// Pass a.Tx when skillFilesRepo is absent, or when a.Tx is mcpskills.Store
	// (skillstore.Store only touches skills + skill_revisions inside runInTx, and
	// New keeps mcpskills.Store transactions off skillfiles.Manager).
	var sharedTx ports.Tx
	if skillFilesRepo == nil {
		sharedTx = a.Tx
	} else if _, isMCPStore := a.Tx.(*mcpskills.Store); isMCPStore {
		sharedTx = a.Tx
	}

	h, err := New(Config{
		Skills:          skillsRepo,
		Revisions:       revsRepo,
		Blobs:           blobsStore,
		SkillFiles:      skillFilesRepo,
		ScriptApprovals: approvalsRepo,
		Grants:          grantsRepo,
		Bots:            botsRepo,
		Commands:        a.Commands,
		Forwarder:       a.Forwarder,
		DeviceResolver:  deviceResolver,
		Idempotency:     a.Repos.Idempotency,
		Tx:              sharedTx,
		TeamPermissions: func() *permstore.Store {
			if raw, ok := a.Repos.Lookup(permstore.RepoKeyStore); ok {
				if st, ok := raw.(*permstore.Store); ok {
					return st
				}
			}
			return nil
		},
		Clock:  a.Clock,
		Logger: a.Logger,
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

	srv := newSkillsServer(a.Server, h, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
}

// --- Operation 1: GET /api/v1/skills (listSkills) ---

// ListSkills handles GET /api/v1/skills.
func (h *Handler) ListSkills(w http.ResponseWriter, r *http.Request, params gen.ListSkillsParams) {
	ctx, caller, ok := h.callerContext(w, r)
	if !ok {
		return
	}

	pageParams, err := httpx.ParsePageParams(r)
	if err != nil {
		h.logOp(ctx, caller.accountID, "", "validation_error")
		httpx.FromError(w, r, err)
		return
	}

	if params.BotId != nil && strings.TrimSpace(*params.BotId) != "" {
		botID := strings.TrimSpace(*params.BotId)
		if h.bots != nil {
			if _, bErr := h.bots.Get(ctx, botID); bErr != nil {
				h.logOp(ctx, caller.accountID, botID, outcomeFromErr(bErr))
				httpx.FromError(w, r, normalizeLookupError(bErr))
				return
			}
		}

		// When multi-file grants are configured, include both bot-owned and
		// attached account-scoped skills for ?bot_id=<botId>.
		if h.filesMgr != nil && h.grants != nil {
			attached, err := h.listSkillsForBot(ctx, botID, params)
			if err != nil {
				h.logOp(ctx, caller.accountID, botID, outcomeFromErr(err))
				httpx.FromError(w, r, normalizeLookupError(err))
				return
			}
			paged, nextCursor, err := paginateSkillsSlice(attached, pageParams.Cursor, pageParams.Limit)
			if err != nil {
				h.logOp(ctx, caller.accountID, botID, "validation_error")
				httpx.FromError(w, r, err)
				return
			}
			h.writeSkillList(w, r, paged, nextCursor)
			h.logOp(ctx, caller.accountID, botID, "ok")
			return
		}
	}

	filter := make(map[string]string)
	botID := ""
	if params.BotId != nil && strings.TrimSpace(*params.BotId) != "" {
		botID = strings.TrimSpace(*params.BotId)
		filter["bot_id"] = botID
	}
	if params.Source != nil && strings.TrimSpace(*params.Source) != "" {
		filter["source"] = strings.TrimSpace(*params.Source)
	}
	if params.Enabled != nil {
		filter["enabled"] = strconv.FormatBool(*params.Enabled)
	}
	if params.Name != nil && strings.TrimSpace(*params.Name) != "" {
		filter["name"] = strings.TrimSpace(*params.Name)
	}

	page, err := h.store.List(ctx, ports.ListOpts{
		Cursor: pageParams.Cursor,
		Limit:  pageParams.Limit,
		Filter: filter,
	})
	if err != nil {
		h.logOp(ctx, caller.accountID, botID, outcomeFromErr(err))
		httpx.FromError(w, r, err)
		return
	}

	h.writeSkillList(w, r, page.Items, page.NextCursor)
	h.logOp(ctx, caller.accountID, botID, "ok")
}

// --- Operation 2: POST /api/v1/skills (createSkill) ---

func (h *Handler) checkPersonalSkillsAllowed(w http.ResponseWriter, r *http.Request, accountID string) bool {
	return h.checkSkillPolicyAllowed(w, r, accountID, "")
}

// checkSkillPolicyAllowed enforces CR-036 `allow_personal_skills`. When teamSkillKey
// is non-empty (e.g. AttachBotSkill), attaching a skill whose key matches an enabled
// Team-shared skill stays allowed even when personal skills are disabled.
func (h *Handler) checkSkillPolicyAllowed(w http.ResponseWriter, r *http.Request, accountID, teamSkillKey string) bool {
	if h == nil || h.teamPermissions == nil {
		return true
	}
	st := h.teamPermissions()
	if st == nil {
		return true
	}
	eff, err := st.EffectivePolicy(r.Context(), accountID)
	if err != nil {
		h.logOp(r.Context(), accountID, "", "team_permissions_error")
		httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to evaluate team permissions policy"))
		return false
	}
	if !eff.Enforced || eff.AllowPersonalSkills {
		return true
	}
	key := strings.TrimSpace(teamSkillKey)
	if key != "" {
		teamSkills, tsErr := st.ListTeamSharedSkills(r.Context(), accountID, true)
		if tsErr != nil {
			h.logOp(r.Context(), accountID, "", "team_permissions_error")
			httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to evaluate team shared skills"))
			return false
		}
		for _, ts := range teamSkills {
			if strings.EqualFold(strings.TrimSpace(ts.SkillKey), key) {
				return true
			}
		}
	}
	h.logOp(r.Context(), accountID, "", permstore.CodePersonalSkillsDisabled)
	httpx.ErrorContext(w, r.Context(), http.StatusForbidden, permstore.CodePersonalSkillsDisabled, errors.New("personal skills are disabled by Team Permissions"))
	return false
}

// CreateSkill handles POST /api/v1/skills.
func (h *Handler) CreateSkill(w http.ResponseWriter, r *http.Request, params gen.CreateSkillParams) {
	ctx, caller, ok := h.callerContext(w, r)
	if !ok {
		return
	}
	if !h.checkPersonalSkillsAllowed(w, r, caller.accountID) {
		return
	}

	var req gen.SkillCreateRequest
	if err := decodeJSONBody(r, &req); err != nil {
		h.logOp(ctx, caller.accountID, "", "invalid_request")
		httpx.FromError(w, r, err)
		return
	}

	var botIDPtr *string
	botID := ""
	if req.BotId != nil && strings.TrimSpace(*req.BotId) != "" {
		botID = strings.TrimSpace(*req.BotId)
		if len(botID) > ulidMaxLen {
			h.writeValidation(w, r, caller.accountID, "", "/bot_id", "bot_id exceeds maximum ULID length")
			return
		}
		if h.bots != nil {
			if _, err := h.bots.Get(ctx, botID); err != nil {
				h.logOp(ctx, caller.accountID, botID, outcomeFromErr(err))
				httpx.FromError(w, r, normalizeLookupError(err))
				return
			}
		}
		botIDPtr = &botID
	}

	src, err := parseSkillSource(req.Source, loader.SourceAuthored)
	if err != nil {
		h.writeValidation(w, r, caller.accountID, botID, "/source", err.Error())
		return
	}

	scope, err := parseSkillScope(req.Scope, botID != "")
	if err != nil {
		h.writeValidation(w, r, caller.accountID, botID, "/scope", err.Error())
		return
	}

	files, fieldErr := buildBundleInputFiles(req.SkillMd, req.Manifest, req.ReplayYaml, req.Files, true)
	if fieldErr != nil {
		h.logOp(ctx, caller.accountID, botID, "validation_error")
		httpx.FromError(w, r, fieldErr)
		return
	}

	saved, err := h.store.Create(ctx, skillstore.CreateRequest{
		BotID:          botIDPtr,
		Source:         src,
		Scope:          scope,
		Enabled:        req.Enabled,
		Files:          files,
		Author:         caller.author(),
		ExpectedDigest: derefString(req.ExpectedDigest),
		IdempotencyKey: derefIdempotencyKey(params.IdempotencyKey),
	})
	if err != nil {
		mapped := mapSkillStoreError(err, "/skill_md")
		h.logOp(ctx, caller.accountID, botID, outcomeFromErr(mapped))
		httpx.FromError(w, r, mapped)
		return
	}

	h.enqueueCommand(ctx, caller.accountID, botID, derefString(req.DeviceId), CmdSkillCreate, map[string]any{
		"skill_id": saved.Skill.ID,
		"bot_id":   botID,
		"source":   saved.Skill.Source,
		"scope":    string(scope),
		"enabled":  saved.Skill.Enabled,
		"author":   caller.author(),
		"files":    encodeCommandFiles(saved.Files),
	})

	_ = httpx.WriteJSON(w, http.StatusOK, skillToGen(saved.Skill))
	h.logOp(ctx, caller.accountID, botID, "ok")
}

// --- Operation 3: POST /api/v1/skills/import (importSkill) ---

// ImportSkill handles POST /api/v1/skills/import.
func (h *Handler) ImportSkill(w http.ResponseWriter, r *http.Request, params gen.ImportSkillParams) {
	ctx, caller, ok := h.callerContext(w, r)
	if !ok {
		return
	}

	var req gen.SkillImportRequest
	if err := decodeJSONBody(r, &req); err != nil {
		h.logOp(ctx, caller.accountID, "", "invalid_request")
		httpx.FromError(w, r, err)
		return
	}

	rawURL := strings.TrimSpace(derefString(req.Url))
	if rawURL == "" {
		h.writeValidation(w, r, caller.accountID, "", "/url", "url is required")
		return
	}

	var botIDPtr *string
	botID := ""
	if req.BotId != nil && strings.TrimSpace(*req.BotId) != "" {
		botID = strings.TrimSpace(*req.BotId)
		if len(botID) > ulidMaxLen {
			h.writeValidation(w, r, caller.accountID, "", "/bot_id", "bot_id exceeds maximum ULID length")
			return
		}
		if h.bots != nil {
			if _, err := h.bots.Get(ctx, botID); err != nil {
				h.logOp(ctx, caller.accountID, botID, outcomeFromErr(err))
				httpx.FromError(w, r, normalizeLookupError(err))
				return
			}
		}
		botIDPtr = &botID
	}

	scope, err := parseSkillScope(req.Scope, botID != "")
	if err != nil {
		h.writeValidation(w, r, caller.accountID, botID, "/scope", err.Error())
		return
	}

	previewOnly := req.Preview != nil && *req.Preview
	if !previewOnly && !h.checkPersonalSkillsAllowed(w, r, caller.accountID) {
		return
	}
	if previewOnly {
		prev, err := h.importer.Preview(ctx, importer.PreviewRequest{
			URL:       rawURL,
			Ref:       strings.TrimSpace(derefString(req.Ref)),
			CommitSHA: strings.TrimSpace(derefString(req.CommitSha)),
			Subpath:   strings.TrimSpace(derefString(req.Subpath)),
		})
		if err != nil {
			mapped := mapImporterError(err)
			h.logOp(ctx, caller.accountID, botID, outcomeFromErr(mapped))
			httpx.FromError(w, r, mapped)
			return
		}
		resp := previewToImportResponse(prev, botID)
		_ = httpx.WriteJSON(w, http.StatusOK, resp)
		h.logOp(ctx, caller.accountID, botID, "ok")
		return
	}

	var selected []string
	if req.Selected != nil {
		selected = *req.Selected
	}

	added, err := h.importer.Add(ctx, importer.AddRequest{
		URL:            rawURL,
		Ref:            strings.TrimSpace(derefString(req.Ref)),
		CommitSHA:      strings.TrimSpace(derefString(req.CommitSha)),
		Subpath:        strings.TrimSpace(derefString(req.Subpath)),
		Selected:       selected,
		BotID:          botIDPtr,
		Scope:          scope,
		IdempotencyKey: derefIdempotencyKey(params.IdempotencyKey),
	})
	if err != nil {
		mapped := mapImporterError(err)
		h.logOp(ctx, caller.accountID, botID, outcomeFromErr(mapped))
		httpx.FromError(w, r, mapped)
		return
	}

	importedGen := make([]gen.Skill, 0, len(added.Skills))
	var primarySkill mcpskills.Skill
	hasUnapproved := false

	for i, item := range added.Skills {
		for _, sc := range item.Scripts {
			if !sc.Approved {
				hasUnapproved = true
			}
		}
		sk, gErr := h.store.Get(ctx, item.SkillID)
		if gErr == nil {
			if i == 0 {
				primarySkill = sk
			}
			importedGen = append(importedGen, skillToGen(sk))
			if savedRev, lErr := h.store.LoadRevision(ctx, sk.ID, sk.Revision); lErr == nil {
				h.enqueueCommand(ctx, caller.accountID, botID, derefString(req.DeviceId), CmdSkillCreate, map[string]any{
					"skill_id": sk.ID,
					"bot_id":   botID,
					"source":   sk.Source,
					"scope":    string(scope),
					"enabled":  sk.Enabled,
					"author":   caller.author(),
					"files":    encodeCommandFiles(savedRev.Files),
				})
			}
		}
	}

	skipped := make([]string, 0, len(added.Skipped))
	for _, s := range added.Skipped {
		skipped = append(skipped, s.FolderPath+": "+s.Reason)
	}

	resp := buildImportResponse(primarySkill, added.Owner, added.Repo, added.CommitSHA, primaryFolder(added.Skills), false, hasUnapproved, importedGen, skipped)
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
	h.logOp(ctx, caller.accountID, botID, "ok")
}

// --- Operation 4: GET /api/v1/skills/{skillId} (getSkill) ---

// GetSkill handles GET /api/v1/skills/{skillId}.
func (h *Handler) GetSkill(w http.ResponseWriter, r *http.Request, skillId string) {
	ctx, caller, ok := h.callerContext(w, r)
	if !ok {
		return
	}

	sk, err := h.getOwnedSkill(ctx, caller.accountID, skillId)
	if err != nil {
		h.logOp(ctx, caller.accountID, "", outcomeFromErr(err))
		httpx.FromError(w, r, err)
		return
	}

	_ = httpx.WriteJSON(w, http.StatusOK, skillToGen(sk))
	h.logOp(ctx, caller.accountID, derefString(sk.BotID), "ok")
}

// --- Operation 5: PUT /api/v1/skills/{skillId} (putSkill) ---

// PutSkill handles PUT /api/v1/skills/{skillId}.
func (h *Handler) PutSkill(w http.ResponseWriter, r *http.Request, skillId string, params gen.PutSkillParams) {
	ctx, caller, ok := h.callerContext(w, r)
	if !ok {
		return
	}

	existing, err := h.getOwnedSkill(ctx, caller.accountID, skillId)
	if err != nil {
		h.logOp(ctx, caller.accountID, "", outcomeFromErr(err))
		httpx.FromError(w, r, err)
		return
	}
	botID := derefString(existing.BotID)

	var req gen.SkillPutRequest
	if err := decodeJSONBody(r, &req); err != nil {
		h.logOp(ctx, caller.accountID, botID, "invalid_request")
		httpx.FromError(w, r, err)
		return
	}

	if req.BaseRevision != nil && *req.BaseRevision < 0 {
		h.writeValidation(w, r, caller.accountID, botID, "/base_revision", "base_revision must be non-negative")
		return
	}

	var src loader.Source
	if req.Source != nil && strings.TrimSpace(*req.Source) != "" {
		src, err = parseSkillSource(req.Source, loader.Source(existing.Source))
		if err != nil {
			h.writeValidation(w, r, caller.accountID, botID, "/source", err.Error())
			return
		}
	}

	hasContentUpdate := req.SkillMd != nil || req.Manifest != nil || req.ReplayYaml != nil || (req.Files != nil && len(*req.Files) > 0)
	// CR-036 fail-closed enforcement: disabling an existing skill (`enabled: false` only)
	// remains allowed, while content edits, source changes, or re-enabling require `allow_personal_skills`.
	disableOnly := !hasContentUpdate && src == "" && req.Enabled != nil && !*req.Enabled
	if !disableOnly && !h.checkPersonalSkillsAllowed(w, r, caller.accountID) {
		return
	}
	var files []loader.InputFile
	if hasContentUpdate {
		var fieldErr error
		files, fieldErr = buildBundleInputFiles(req.SkillMd, req.Manifest, req.ReplayYaml, req.Files, true)
		if fieldErr != nil {
			h.logOp(ctx, caller.accountID, botID, "validation_error")
			httpx.FromError(w, r, fieldErr)
			return
		}
	} else if req.Enabled != nil || src != "" {
		loadedFiles, lErr := h.loadBundleInputFiles(ctx, existing)
		if lErr != nil {
			h.logOp(ctx, caller.accountID, botID, outcomeFromErr(lErr))
			httpx.FromError(w, r, lErr)
			return
		}
		files = loadedFiles
	} else {
		h.writeValidation(w, r, caller.accountID, botID, "/skill_md", "at least one of skill_md, files, enabled, or source is required")
		return
	}

	baseRev := 0
	if req.BaseRevision != nil {
		baseRev = *req.BaseRevision
	}
	// Protect read-modify-write metadata-only updates (which replay the loaded
	// bundle snapshot) against silently clobbering concurrent file edits.
	if !hasContentUpdate && baseRev == 0 {
		baseRev = existing.Revision
	}

	saved, err := h.store.Update(ctx, skillstore.UpdateRequest{
		SkillID:        existing.ID,
		Source:         src,
		Enabled:        req.Enabled,
		Files:          files,
		BaseRevision:   baseRev,
		Author:         caller.author(),
		ExpectedDigest: derefString(req.ExpectedDigest),
		IdempotencyKey: derefIdempotencyKey(params.IdempotencyKey),
	})
	if err != nil {
		mapped := mapSkillStoreError(err, "/skill_md")
		h.logOp(ctx, caller.accountID, botID, outcomeFromErr(mapped))
		httpx.FromError(w, r, mapped)
		return
	}

	h.enqueueCommand(ctx, caller.accountID, botID, derefString(req.DeviceId), CmdSkillUpdate, map[string]any{
		"skill_id":      saved.Skill.ID,
		"source":        saved.Skill.Source,
		"enabled":       saved.Skill.Enabled,
		"base_revision": baseRev,
		"author":        caller.author(),
		"files":         encodeCommandFiles(saved.Files),
	})

	_ = httpx.WriteJSON(w, http.StatusOK, skillToGen(saved.Skill))
	h.logOp(ctx, caller.accountID, botID, "ok")
}

// --- Operation 6: DELETE /api/v1/skills/{skillId} (deleteSkill) ---

// DeleteSkill handles DELETE /api/v1/skills/{skillId}.
func (h *Handler) DeleteSkill(w http.ResponseWriter, r *http.Request, skillId string, params gen.DeleteSkillParams) {
	ctx, caller, ok := h.callerContext(w, r)
	if !ok {
		return
	}

	existing, err := h.getOwnedSkill(ctx, caller.accountID, skillId)
	if err != nil {
		h.logOp(ctx, caller.accountID, "", outcomeFromErr(err))
		httpx.FromError(w, r, err)
		return
	}
	botID := derefString(existing.BotID)

	if err := h.store.Delete(ctx, skillstore.DeleteRequest{
		SkillID:        existing.ID,
		Author:         caller.author(),
		IdempotencyKey: derefIdempotencyKey(params.IdempotencyKey),
	}); err != nil {
		h.logOp(ctx, caller.accountID, botID, outcomeFromErr(err))
		httpx.FromError(w, r, normalizeLookupError(err))
		return
	}

	h.enqueueCommand(ctx, caller.accountID, botID, "", CmdSkillDelete, map[string]any{
		"skill_id": existing.ID,
		"author":   caller.author(),
	})

	buildinfo.WriteHealthHeader(w)
	w.WriteHeader(http.StatusNoContent)
	h.logOp(ctx, caller.accountID, botID, "ok")
}

// --- Operation 7: GET /api/v1/skills/{skillId}/revisions (listSkillRevisions) ---

// ListSkillRevisions handles GET /api/v1/skills/{skillId}/revisions.
func (h *Handler) ListSkillRevisions(w http.ResponseWriter, r *http.Request, skillId string, _ gen.ListSkillRevisionsParams) {
	ctx, caller, ok := h.callerContext(w, r)
	if !ok {
		return
	}

	sk, err := h.getOwnedSkill(ctx, caller.accountID, skillId)
	if err != nil {
		h.logOp(ctx, caller.accountID, "", outcomeFromErr(err))
		httpx.FromError(w, r, err)
		return
	}
	botID := derefString(sk.BotID)

	pageParams, err := httpx.ParsePageParams(r)
	if err != nil {
		h.logOp(ctx, caller.accountID, botID, "validation_error")
		httpx.FromError(w, r, err)
		return
	}

	page, err := h.store.ListRevisions(ctx, sk.ID, ports.ListOpts{
		Cursor: pageParams.Cursor,
		Limit:  pageParams.Limit,
	})
	if err != nil {
		h.logOp(ctx, caller.accountID, botID, outcomeFromErr(err))
		httpx.FromError(w, r, err)
		return
	}

	var resp gen.ListSkillRevisions200JSONResponse
	resp.Body.Items = make([]gen.SkillRevision, 0, len(page.Items))
	for _, rev := range page.Items {
		resp.Body.Items = append(resp.Body.Items, skillRevisionToGen(sk, rev))
	}
	if page.NextCursor != "" {
		nc := page.NextCursor
		resp.Body.NextCursor = &nc
		httpx.WriteNextLink(w, r, nc)
	}

	_ = httpx.WriteJSON(w, http.StatusOK, resp.Body)
	h.logOp(ctx, caller.accountID, botID, "ok")
}

// --- Operation 8: POST /api/v1/skills/{skillId}/rollback (rollbackSkill) ---

// RollbackSkill handles POST /api/v1/skills/{skillId}/rollback.
func (h *Handler) RollbackSkill(w http.ResponseWriter, r *http.Request, skillId string, params gen.RollbackSkillParams) {
	ctx, caller, ok := h.callerContext(w, r)
	if !ok {
		return
	}
	if !h.checkPersonalSkillsAllowed(w, r, caller.accountID) {
		return
	}

	existing, err := h.getOwnedSkill(ctx, caller.accountID, skillId)
	if err != nil {
		h.logOp(ctx, caller.accountID, "", outcomeFromErr(err))
		httpx.FromError(w, r, err)
		return
	}
	botID := derefString(existing.BotID)

	var req gen.SkillRollbackRequest
	if err := decodeJSONBody(r, &req); err != nil {
		h.logOp(ctx, caller.accountID, botID, "invalid_request")
		httpx.FromError(w, r, err)
		return
	}

	if req.TargetRevision == nil || *req.TargetRevision <= 0 {
		h.writeValidation(w, r, caller.accountID, botID, "/target_revision", "target_revision must be a positive integer")
		return
	}
	if req.BaseRevision != nil && *req.BaseRevision < 0 {
		h.writeValidation(w, r, caller.accountID, botID, "/base_revision", "base_revision must be non-negative")
		return
	}

	baseRev := 0
	if req.BaseRevision != nil {
		baseRev = *req.BaseRevision
	}

	saved, err := h.store.Rollback(ctx, skillstore.RollbackRequest{
		SkillID:        existing.ID,
		TargetRevision: *req.TargetRevision,
		BaseRevision:   baseRev,
		Author:         caller.author(),
		IdempotencyKey: derefIdempotencyKey(params.IdempotencyKey),
	})
	if err != nil {
		mapped := mapSkillStoreError(err, "/target_revision")
		h.logOp(ctx, caller.accountID, botID, outcomeFromErr(mapped))
		httpx.FromError(w, r, mapped)
		return
	}

	h.enqueueCommand(ctx, caller.accountID, botID, derefString(req.DeviceId), CmdSkillRollback, map[string]any{
		"skill_id":        saved.Skill.ID,
		"target_revision": *req.TargetRevision,
		"base_revision":   baseRev,
		"author":          caller.author(),
	})

	_ = httpx.WriteJSON(w, http.StatusOK, skillToGen(saved.Skill))
	h.logOp(ctx, caller.accountID, botID, "ok")
}

// --- Operation 9: POST /api/v1/skills/{skillId}/test (testSkill) ---

// TestSkill handles POST /api/v1/skills/{skillId}/test.
func (h *Handler) TestSkill(w http.ResponseWriter, r *http.Request, skillId string, _ gen.TestSkillParams) {
	ctx, caller, ok := h.callerContext(w, r)
	if !ok {
		return
	}

	sk, err := h.getOwnedSkill(ctx, caller.accountID, skillId)
	if err != nil {
		h.logOp(ctx, caller.accountID, "", outcomeFromErr(err))
		httpx.FromError(w, r, err)
		return
	}
	botID := derefString(sk.BotID)

	rawBody, err := io.ReadAll(r.Body)
	if err != nil {
		h.logOp(ctx, caller.accountID, botID, "invalid_request")
		httpx.FromError(w, r, err)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(rawBody))

	var req gen.SkillTestRequest
	if len(bytes.TrimSpace(rawBody)) > 0 {
		if err := json.Unmarshal(rawBody, &req); err != nil {
			h.logOp(ctx, caller.accountID, botID, "invalid_request")
			httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, fmt.Errorf("malformed JSON body: %w", err))
			return
		}
	}

	if req.BotId != nil && strings.TrimSpace(*req.BotId) != "" {
		botID = strings.TrimSpace(*req.BotId)
		if h.bots != nil {
			if _, bErr := h.bots.Get(ctx, botID); bErr != nil {
				h.logOp(ctx, caller.accountID, botID, outcomeFromErr(bErr))
				httpx.FromError(w, r, normalizeLookupError(bErr))
				return
			}
		}
	}

	mode := strings.ToLower(strings.TrimSpace(derefString(req.Mode)))
	switch mode {
	case "", "validate", "live", "script":
	default:
		h.writeValidation(w, r, caller.accountID, botID, "/mode", "mode must be one of validate, live, or script")
		return
	}

	if req.ScriptPath != nil && strings.TrimSpace(*req.ScriptPath) != "" {
		if _, pErr := skillfiles.ValidatePath(strings.TrimSpace(*req.ScriptPath)); pErr != nil {
			h.writeValidation(w, r, caller.accountID, botID, "/script_path", pErr.Error())
			return
		}
	}

	// Cloud live test forwarding per docs/spec/DOMAIN-FLOWS.md F4:
	// when running on hugo-cloud and a live forwarder is wired (or mode == "live"),
	// forward live to the target bot device and return 503 bot_offline if offline.
	if !h.localMode && (mode == "live" || (mode != "validate" && h.forwarder != nil)) {
		deviceID := h.resolveTargetDevice(ctx, caller.accountID, botID, derefString(req.DeviceId))
		if h.forwarder == nil || deviceID == "" {
			h.logOp(ctx, caller.accountID, botID, "bot_offline")
			httpx.FromError(w, r, ports.ErrBotOffline)
			return
		}
		fwdReq := r.Clone(ctx)
		fwdReq.Body = io.NopCloser(bytes.NewReader(rawBody))
		rec := httptest.NewRecorder()
		if err := h.forwarder.Forward(rec, fwdReq, deviceID); err != nil {
			if errors.Is(err, ports.ErrBotOffline) {
				h.logOp(ctx, caller.accountID, botID, "bot_offline")
				httpx.FromError(w, r, ports.ErrBotOffline)
				return
			}
			h.logOp(ctx, caller.accountID, botID, outcomeFromErr(err))
			httpx.FromError(w, r, err)
			return
		}
		copyRecorderResponse(w, rec)
		h.logOp(ctx, caller.accountID, botID, "ok")
		return
	}

	resp := h.runSkillValidationTest(ctx, sk, mode, strings.TrimSpace(derefString(req.ScriptPath)))
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
	h.logOp(ctx, caller.accountID, botID, "ok")
}

// --- Operation 10: GET /api/v1/skills/{skillId}/files (listSkillFiles) ---

// ListSkillFiles handles GET /api/v1/skills/{skillId}/files.
func (h *Handler) ListSkillFiles(w http.ResponseWriter, r *http.Request, skillId string, params gen.ListSkillFilesParams) {
	ctx, caller, ok := h.callerContext(w, r)
	if !ok {
		return
	}

	sk, err := h.getOwnedSkill(ctx, caller.accountID, skillId)
	if err != nil {
		h.logOp(ctx, caller.accountID, "", outcomeFromErr(err))
		httpx.FromError(w, r, err)
		return
	}
	botID := derefString(sk.BotID)

	pageParams, err := httpx.ParsePageParams(r)
	if err != nil {
		h.logOp(ctx, caller.accountID, botID, "validation_error")
		httpx.FromError(w, r, err)
		return
	}

	rev := sk.Revision
	if params.Revision != nil {
		if *params.Revision <= 0 {
			h.writeValidation(w, r, caller.accountID, botID, "/revision", "revision must be a positive integer")
			return
		}
		rev = *params.Revision
	}

	filesList, err := h.listSkillBundleFiles(ctx, sk, rev)
	if err != nil {
		h.logOp(ctx, caller.accountID, botID, outcomeFromErr(err))
		httpx.FromError(w, r, normalizeLookupError(err))
		return
	}

	approvalMap := h.activeApprovalsByPathAndSHA(ctx, sk.ID)

	bundleDigest := sk.Digest
	if len(filesList) > 0 {
		bundleDigest = skillfiles.ComputeDigest(filesList)
	}

	paged, nextCursor, err := paginateFilesSlice(filesList, pageParams.Cursor, pageParams.Limit)
	if err != nil {
		h.logOp(ctx, caller.accountID, botID, "validation_error")
		httpx.FromError(w, r, err)
		return
	}

	var resp gen.ListSkillFiles200JSONResponse
	resp.Body.Revision = &rev
	if bundleDigest != "" {
		bd := bundleDigest
		resp.Body.BundleDigest = &bd
	}
	resp.Body.Items = make([]gen.SkillFile, 0, len(paged))
	for _, f := range paged {
		item := skillFileToGen(f, approvalMap)
		resp.Body.Items = append(resp.Body.Items, item)
	}
	if nextCursor != "" {
		nc := nextCursor
		resp.Body.NextCursor = &nc
		httpx.WriteNextLink(w, r, nc)
	}

	_ = httpx.WriteJSON(w, http.StatusOK, resp.Body)
	h.logOp(ctx, caller.accountID, botID, "ok")
}

// --- Operation 11: GET /api/v1/skills/{skillId}/files/content (getSkillFile) ---

// GetSkillFile handles GET /api/v1/skills/{skillId}/files/content.
func (h *Handler) GetSkillFile(w http.ResponseWriter, r *http.Request, skillId string, params gen.GetSkillFileParams) {
	ctx, caller, ok := h.callerContext(w, r)
	if !ok {
		return
	}

	sk, err := h.getOwnedSkill(ctx, caller.accountID, skillId)
	if err != nil {
		h.logOp(ctx, caller.accountID, "", outcomeFromErr(err))
		httpx.FromError(w, r, err)
		return
	}
	botID := derefString(sk.BotID)

	cleanPath, err := skillfiles.ValidatePath(params.Path)
	if err != nil {
		h.writeValidation(w, r, caller.accountID, botID, "/path", err.Error())
		return
	}

	rev := sk.Revision
	if params.Revision != nil {
		if *params.Revision <= 0 {
			h.writeValidation(w, r, caller.accountID, botID, "/revision", "revision must be a positive integer")
			return
		}
		rev = *params.Revision
	}

	fc, err := h.readSkillBundleFile(ctx, sk, rev, cleanPath)
	if err != nil {
		h.logOp(ctx, caller.accountID, botID, outcomeFromErr(err))
		httpx.FromError(w, r, normalizeLookupError(err))
		return
	}

	enc := gen.SkillFileContentEncodingUtf8
	content := ""
	forceBase64 := params.Encoding != nil && *params.Encoding == gen.GetSkillFileParamsEncodingBase64
	if forceBase64 || !utf8.Valid(fc.Content) {
		enc = gen.SkillFileContentEncodingBase64
		content = base64.StdEncoding.EncodeToString(fc.Content)
	} else {
		content = string(fc.Content)
	}

	out := skillFileContentToGen(fc.Meta, enc, content)
	_ = httpx.WriteJSON(w, http.StatusOK, out)
	h.logOp(ctx, caller.accountID, botID, "ok")
}

// --- Operation 12: PUT /api/v1/skills/{skillId}/files/content (putSkillFile) ---

// PutSkillFile handles PUT /api/v1/skills/{skillId}/files/content.
func (h *Handler) PutSkillFile(w http.ResponseWriter, r *http.Request, skillId string, params gen.PutSkillFileParams) {
	ctx, caller, ok := h.callerContext(w, r)
	if !ok {
		return
	}
	if !h.checkPersonalSkillsAllowed(w, r, caller.accountID) {
		return
	}

	sk, err := h.getOwnedSkill(ctx, caller.accountID, skillId)
	if err != nil {
		h.logOp(ctx, caller.accountID, "", outcomeFromErr(err))
		httpx.FromError(w, r, err)
		return
	}
	botID := derefString(sk.BotID)

	var req gen.SkillFilePutRequest
	if err := decodeJSONBody(r, &req); err != nil {
		h.logOp(ctx, caller.accountID, botID, "invalid_request")
		httpx.FromError(w, r, err)
		return
	}

	queryPath := strings.TrimSpace(derefString(params.Path))
	bodyPath := strings.TrimSpace(derefString(req.Path))
	if queryPath != "" && bodyPath != "" && queryPath != bodyPath {
		h.writeValidation(w, r, caller.accountID, botID, "/path", "query path and body path must match")
		return
	}
	rawPath := bodyPath
	if rawPath == "" {
		rawPath = queryPath
	}
	cleanPath, err := skillfiles.ValidatePath(rawPath)
	if err != nil {
		h.writeValidation(w, r, caller.accountID, botID, "/path", err.Error())
		return
	}

	if req.Content == nil {
		h.writeValidation(w, r, caller.accountID, botID, "/content", "content is required")
		return
	}

	encStr := "utf8"
	if req.Encoding != nil && strings.TrimSpace(string(*req.Encoding)) != "" {
		encStr = strings.ToLower(strings.TrimSpace(string(*req.Encoding)))
	}
	data, fieldErr := decodeFileContent(*req.Content, encStr, "/content", "/encoding")
	if fieldErr != nil {
		h.logOp(ctx, caller.accountID, botID, "validation_error")
		httpx.FromError(w, r, fieldErr)
		return
	}
	if int64(len(data)) > skillfiles.MaxBundleBytes {
		h.writeValidation(w, r, caller.accountID, botID, "/content", fmt.Sprintf("file exceeds maximum bundle size (%d bytes)", skillfiles.MaxBundleBytes))
		return
	}

	if req.BaseRevision != nil && *req.BaseRevision < 0 {
		h.writeValidation(w, r, caller.accountID, botID, "/base_revision", "base_revision must be non-negative")
		return
	}
	if req.BaseRevision != nil && *req.BaseRevision > 0 && sk.Revision != *req.BaseRevision {
		h.logOp(ctx, caller.accountID, botID, "conflict")
		httpx.FromError(w, r, fmt.Errorf("%w: skill %q revision mismatch (expected %d, current %d)", ports.ErrConflict, sk.ID, *req.BaseRevision, sk.Revision))
		return
	}

	execFlag := false
	if req.Executable != nil {
		execFlag = *req.Executable
	} else if strings.HasPrefix(cleanPath, "scripts/") {
		execFlag = true
	}

	updatedSkill, savedMeta, err := h.putBundleFile(ctx, sk, bundleFilePutArgs{
		Path:           cleanPath,
		Content:        data,
		ContentType:    strings.TrimSpace(derefString(req.ContentType)),
		Executable:     execFlag,
		BaseRevision:   derefInt(req.BaseRevision),
		Author:         caller.author(),
		IdempotencyKey: derefIdempotencyKey(params.IdempotencyKey),
	})
	if err != nil {
		mapped := mapBundleMutationError(err, "/content")
		h.logOp(ctx, caller.accountID, botID, outcomeFromErr(mapped))
		httpx.FromError(w, r, mapped)
		return
	}

	h.enqueueCommand(ctx, caller.accountID, botID, derefString(req.DeviceId), CmdSkillFilePut, FilePutCommandPayload{
		SkillID:     updatedSkill.ID,
		Path:        cleanPath,
		ContentB64:  base64.StdEncoding.EncodeToString(data),
		ContentType: savedMeta.ContentType,
		Executable:  savedMeta.Executable,
		Author:      caller.author(),
		Revision:    updatedSkill.Revision,
		Digest:      updatedSkill.Digest,
	})

	approvalMap := h.activeApprovalsByPathAndSHA(ctx, updatedSkill.ID)
	genSkill := skillToGen(updatedSkill)
	genFile := skillFileToGen(savedMeta, approvalMap)
	rev := updatedSkill.Revision
	digest := updatedSkill.Digest

	resp := gen.SkillFilePutResponse{
		Skill:        &genSkill,
		File:         &genFile,
		Revision:     &rev,
		BundleDigest: &digest,
	}
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
	h.logOp(ctx, caller.accountID, botID, "ok")
}

// --- Operation 13: DELETE /api/v1/skills/{skillId}/files/content (deleteSkillFile) ---

// DeleteSkillFile handles DELETE /api/v1/skills/{skillId}/files/content.
func (h *Handler) DeleteSkillFile(w http.ResponseWriter, r *http.Request, skillId string, params gen.DeleteSkillFileParams) {
	ctx, caller, ok := h.callerContext(w, r)
	if !ok {
		return
	}
	if !h.checkPersonalSkillsAllowed(w, r, caller.accountID) {
		return
	}

	sk, err := h.getOwnedSkill(ctx, caller.accountID, skillId)
	if err != nil {
		h.logOp(ctx, caller.accountID, "", outcomeFromErr(err))
		httpx.FromError(w, r, err)
		return
	}
	botID := derefString(sk.BotID)

	cleanPath, err := skillfiles.ValidatePath(params.Path)
	if err != nil {
		h.writeValidation(w, r, caller.accountID, botID, "/path", err.Error())
		return
	}
	if cleanPath == "SKILL.md" {
		h.writeValidation(w, r, caller.accountID, botID, "/path", "SKILL.md cannot be deleted from a skill bundle")
		return
	}

	if params.BaseRevision != nil && *params.BaseRevision < 0 {
		h.writeValidation(w, r, caller.accountID, botID, "/base_revision", "base_revision must be non-negative")
		return
	}
	if params.BaseRevision != nil && *params.BaseRevision > 0 && sk.Revision != *params.BaseRevision {
		h.logOp(ctx, caller.accountID, botID, "conflict")
		httpx.FromError(w, r, fmt.Errorf("%w: skill %q revision mismatch (expected %d, current %d)", ports.ErrConflict, sk.ID, *params.BaseRevision, sk.Revision))
		return
	}

	updatedSkill, err := h.deleteBundleFile(ctx, sk, cleanPath, derefInt(params.BaseRevision), caller.author(), derefIdempotencyKey(params.IdempotencyKey))
	if err != nil {
		mapped := mapBundleMutationError(err, "/path")
		h.logOp(ctx, caller.accountID, botID, outcomeFromErr(mapped))
		httpx.FromError(w, r, mapped)
		return
	}

	h.enqueueCommand(ctx, caller.accountID, botID, "", CmdSkillFileDelete, FileDeleteCommandPayload{
		SkillID:  updatedSkill.ID,
		Path:     cleanPath,
		Author:   caller.author(),
		Revision: updatedSkill.Revision,
		Digest:   updatedSkill.Digest,
	})

	genSkill := skillToGen(updatedSkill)
	rev := updatedSkill.Revision
	digest := updatedSkill.Digest
	delPath := cleanPath

	resp := gen.SkillFileDeleteResponse{
		Skill:        &genSkill,
		DeletedPath:  &delPath,
		Revision:     &rev,
		BundleDigest: &digest,
	}
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
	h.logOp(ctx, caller.accountID, botID, "ok")
}

// --- Operation 14: POST /api/v1/skills/{skillId}/scripts/approvals (approveSkillScript) ---

// ApproveSkillScript handles POST /api/v1/skills/{skillId}/scripts/approvals.
func (h *Handler) ApproveSkillScript(w http.ResponseWriter, r *http.Request, skillId string, _ gen.ApproveSkillScriptParams) {
	ctx, caller, ok := h.callerContext(w, r)
	if !ok {
		return
	}
	if !h.checkPersonalSkillsAllowed(w, r, caller.accountID) {
		return
	}

	if h.scriptApprovals == nil {
		h.logOp(ctx, caller.accountID, "", "unavailable")
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("script approvals store unavailable"))
		return
	}

	sk, err := h.getOwnedSkill(ctx, caller.accountID, skillId)
	if err != nil {
		h.logOp(ctx, caller.accountID, "", outcomeFromErr(err))
		httpx.FromError(w, r, err)
		return
	}
	botID := derefString(sk.BotID)

	var req gen.SkillScriptApprovalRequest
	if err := decodeJSONBody(r, &req); err != nil {
		h.logOp(ctx, caller.accountID, botID, "invalid_request")
		httpx.FromError(w, r, err)
		return
	}

	scriptPath, err := skillfiles.ValidatePath(strings.TrimSpace(req.ScriptPath))
	if err != nil || !strings.HasPrefix(scriptPath, "scripts/") {
		h.writeValidation(w, r, caller.accountID, botID, "/script_path", "script_path must be a valid relative path under scripts/")
		return
	}

	rt := ports.SkillScriptRuntime(strings.ToLower(strings.TrimSpace(req.Runtime)))
	if !rt.Valid() {
		h.writeValidation(w, r, caller.accountID, botID, "/runtime", "runtime must be one of python3 or bash")
		return
	}

	pinnedSHA := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(req.ScriptSha256), "sha256:"))
	if pinnedSHA == "" || !ports.IsValidSHA256(pinnedSHA) {
		h.writeValidation(w, r, caller.accountID, botID, "/script_sha256", "script_sha256 is required and must be a 64-character lowercase hex SHA-256 digest")
		return
	}

	rev := sk.Revision
	if req.Revision != nil {
		if *req.Revision <= 0 {
			h.writeValidation(w, r, caller.accountID, botID, "/revision", "revision must be a positive integer")
			return
		}
		rev = *req.Revision
	}

	fc, err := h.readSkillBundleFile(ctx, sk, rev, scriptPath)
	if err != nil {
		h.logOp(ctx, caller.accountID, botID, outcomeFromErr(err))
		httpx.FromError(w, r, normalizeLookupError(err))
		return
	}

	actualSHA := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(fc.Meta.SHA256), "sha256:"))
	if pinnedSHA != actualSHA {
		h.logOp(ctx, caller.accountID, botID, "conflict")
		httpx.FromError(w, r, fmt.Errorf("%w: script_sha256 %s does not match current script digest %s", ports.ErrConflict, pinnedSHA, actualSHA))
		return
	}

	now := h.clock.Now().UTC()
	approval := ports.SkillScriptApproval{
		ID:           h.newID(),
		AccountID:    caller.accountID,
		SkillID:      sk.ID,
		ScriptPath:   scriptPath,
		ScriptSHA256: actualSHA,
		Runtime:      rt,
		ApprovedBy:   caller.approverID(),
		ApprovedAt:   now,
	}
	if err := h.scriptApprovals.Record(ctx, approval); err != nil {
		h.logOp(ctx, caller.accountID, botID, outcomeFromErr(err))
		httpx.FromError(w, r, err)
		return
	}

	h.enqueueCommand(ctx, caller.accountID, botID, derefString(req.DeviceId), CmdSkillScriptApprove, ScriptApproveCommandPayload{
		ApprovalID:   approval.ID,
		SkillID:      approval.SkillID,
		ScriptPath:   approval.ScriptPath,
		ScriptSHA256: approval.ScriptSHA256,
		Runtime:      string(approval.Runtime),
		ApprovedBy:   approval.ApprovedBy,
		ApprovedAt:   approval.ApprovedAt,
	})

	_ = httpx.WriteJSON(w, http.StatusOK, scriptApprovalToGen(approval))
	h.logOp(ctx, caller.accountID, botID, "ok")
}

// --- Operation 15: DELETE /api/v1/skills/{skillId}/scripts/approvals/{approvalId} (revokeSkillScriptApproval) ---

// RevokeSkillScriptApproval handles DELETE /api/v1/skills/{skillId}/scripts/approvals/{approvalId}.
func (h *Handler) RevokeSkillScriptApproval(w http.ResponseWriter, r *http.Request, skillId string, approvalId string, _ gen.RevokeSkillScriptApprovalParams) {
	ctx, caller, ok := h.callerContext(w, r)
	if !ok {
		return
	}

	if h.scriptApprovals == nil {
		h.logOp(ctx, caller.accountID, "", "unavailable")
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("script approvals store unavailable"))
		return
	}

	sk, err := h.getOwnedSkill(ctx, caller.accountID, skillId)
	if err != nil {
		h.logOp(ctx, caller.accountID, "", outcomeFromErr(err))
		httpx.FromError(w, r, err)
		return
	}
	botID := derefString(sk.BotID)

	approvalsList, err := h.scriptApprovals.ListBySkill(ctx, sk.ID)
	if err != nil {
		h.logOp(ctx, caller.accountID, botID, outcomeFromErr(err))
		httpx.FromError(w, r, normalizeLookupError(err))
		return
	}

	found := false
	for _, ap := range approvalsList {
		if ap.ID == approvalId && ap.SkillID == sk.ID {
			found = true
			break
		}
	}
	if !found {
		h.logOp(ctx, caller.accountID, botID, "not_found")
		httpx.FromError(w, r, ports.ErrNotFound)
		return
	}

	now := h.clock.Now().UTC()
	if err := h.scriptApprovals.Revoke(ctx, approvalId, now); err != nil {
		h.logOp(ctx, caller.accountID, botID, outcomeFromErr(err))
		httpx.FromError(w, r, normalizeLookupError(err))
		return
	}

	h.enqueueCommand(ctx, caller.accountID, botID, "", CmdSkillScriptRevoke, ScriptRevokeCommandPayload{
		ApprovalID: approvalId,
		SkillID:    sk.ID,
		RevokedAt:  now,
		RevokedBy:  caller.author(),
	})

	buildinfo.WriteHealthHeader(w)
	w.WriteHeader(http.StatusNoContent)
	h.logOp(ctx, caller.accountID, botID, "ok")
}

// --- Operation 16: PUT /api/v1/bots/{botId}/skills/{skillId} (attachBotSkill) ---

// AttachBotSkill handles PUT /api/v1/bots/{botId}/skills/{skillId}.
func (h *Handler) AttachBotSkill(w http.ResponseWriter, r *http.Request, botId string, skillId string, _ gen.AttachBotSkillParams) {
	ctx, caller, ok := h.callerContext(w, r)
	if !ok {
		return
	}

	if h.filesMgr == nil || h.grants == nil {
		h.logOp(ctx, caller.accountID, botId, "unavailable")
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("bot skill grants store unavailable"))
		return
	}

	if h.bots != nil {
		if _, err := h.bots.Get(ctx, botId); err != nil {
			h.logOp(ctx, caller.accountID, botId, outcomeFromErr(err))
			httpx.FromError(w, r, normalizeLookupError(err))
			return
		}
	}
	sk, err := h.getOwnedSkill(ctx, caller.accountID, skillId)
	if err != nil {
		h.logOp(ctx, caller.accountID, botId, outcomeFromErr(err))
		httpx.FromError(w, r, err)
		return
	}
	if !h.checkSkillPolicyAllowed(w, r, caller.accountID, sk.Name) {
		return
	}

	grant, err := h.filesMgr.AttachBotSkill(ctx, botId, skillId)
	if err != nil {
		h.logOp(ctx, caller.accountID, botId, outcomeFromErr(err))
		httpx.FromError(w, r, normalizeLookupError(err))
		return
	}

	h.enqueueCommand(ctx, caller.accountID, botId, "", CmdSkillBotAttach, BotAttachCommandPayload{
		BotID:   botId,
		SkillID: skillId,
		GrantID: grant.ID,
		Author:  caller.author(),
	})

	attached := true
	bID := botId
	sID := skillId
	gID := grant.ID
	now := h.clock.Now().UTC()
	resp := gen.BotSkillAttachment{
		BotId:     &bID,
		SkillId:   &sID,
		Attached:  &attached,
		GrantId:   &gID,
		CreatedAt: &now,
	}

	_ = httpx.WriteJSON(w, http.StatusOK, resp)
	h.logOp(ctx, caller.accountID, botId, "ok")
}

// --- Operation 17: DELETE /api/v1/bots/{botId}/skills/{skillId} (detachBotSkill) ---

// DetachBotSkill handles DELETE /api/v1/bots/{botId}/skills/{skillId}.
func (h *Handler) DetachBotSkill(w http.ResponseWriter, r *http.Request, botId string, skillId string, _ gen.DetachBotSkillParams) {
	ctx, caller, ok := h.callerContext(w, r)
	if !ok {
		return
	}

	if h.filesMgr == nil || h.grants == nil {
		h.logOp(ctx, caller.accountID, botId, "unavailable")
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("bot skill grants store unavailable"))
		return
	}

	if h.bots != nil {
		if _, err := h.bots.Get(ctx, botId); err != nil {
			h.logOp(ctx, caller.accountID, botId, outcomeFromErr(err))
			httpx.FromError(w, r, normalizeLookupError(err))
			return
		}
	}
	if _, err := h.getOwnedSkill(ctx, caller.accountID, skillId); err != nil {
		h.logOp(ctx, caller.accountID, botId, outcomeFromErr(err))
		httpx.FromError(w, r, err)
		return
	}

	if err := h.filesMgr.DetachBotSkill(ctx, botId, skillId); err != nil {
		h.logOp(ctx, caller.accountID, botId, outcomeFromErr(err))
		httpx.FromError(w, r, normalizeLookupError(err))
		return
	}

	h.enqueueCommand(ctx, caller.accountID, botId, "", CmdSkillBotDetach, BotDetachCommandPayload{
		BotID:   botId,
		SkillID: skillId,
		Author:  caller.author(),
	})

	buildinfo.WriteHealthHeader(w)
	w.WriteHeader(http.StatusNoContent)
	h.logOp(ctx, caller.accountID, botId, "ok")
}

// --- Internal helpers ---

type callerIdentity struct {
	accountID string
	userID    string
	subject   string
}

func (c callerIdentity) author() string {
	if c.userID != "" {
		return c.userID
	}
	if c.subject != "" {
		return c.subject
	}
	return "system"
}

func (c callerIdentity) approverID() string {
	if c.userID != "" && len(c.userID) <= ulidMaxLen {
		return c.userID
	}
	if c.subject != "" && len(c.subject) <= ulidMaxLen {
		return c.subject
	}
	return "00000000000000000000000000"
}

func (h *Handler) callerContext(w http.ResponseWriter, r *http.Request) (context.Context, callerIdentity, bool) {
	ctx := r.Context()
	if p, ok := enforcer.PrincipalFromContext(ctx); ok && strings.TrimSpace(p.AccountID) != "" {
		ctx = ports.WithAccount(ctx, p.AccountID)
		return ctx, callerIdentity{
			accountID: p.AccountID,
			userID:    p.UserID,
			subject:   p.Subject,
		}, true
	}
	if acct, ok := ports.AccountFromContext(ctx); ok && strings.TrimSpace(acct) != "" {
		return ctx, callerIdentity{
			accountID: acct,
			subject:   "local",
		}, true
	}
	httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, enforcer.ErrUnauthenticated)
	return ctx, callerIdentity{}, false
}

func (h *Handler) getOwnedSkill(ctx context.Context, accountID, skillID string) (mcpskills.Skill, error) {
	id := strings.TrimSpace(skillID)
	if id == "" || len(id) > ulidMaxLen {
		return mcpskills.Skill{}, ports.ErrNotFound
	}
	sk, err := h.store.Get(ctx, id)
	if err != nil {
		return mcpskills.Skill{}, normalizeLookupError(err)
	}
	if sk.AccountID != "" && sk.AccountID != accountID {
		return mcpskills.Skill{}, ports.ErrNotFound
	}
	return sk, nil
}

func (h *Handler) listSkillsForBot(ctx context.Context, botID string, params gen.ListSkillsParams) ([]mcpskills.Skill, error) {
	byID := make(map[string]mcpskills.Skill)

	// Collect all bot-owned skills (both enabled and disabled).
	var cursor string
	for {
		page, err := h.store.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  200,
			Filter: map[string]string{"bot_id": botID},
		})
		if err != nil {
			return nil, err
		}
		for _, sk := range page.Items {
			byID[sk.ID] = sk
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}

	// Collect all account-scoped skills attached to botID via bot_grants.
	var gCursor string
	for {
		gPage, err := h.grants.List(ctx, ports.ListOpts{
			Cursor: gCursor,
			Limit:  200,
			Filter: map[string]string{"bot_id": botID},
		})
		if err != nil {
			return nil, err
		}
		for _, g := range gPage.Items {
			if g.BotID != botID || g.Kind != skillfiles.GrantKindSkill || g.Ref == "" {
				continue
			}
			if _, exists := byID[g.Ref]; exists {
				continue
			}
			sk, gErr := h.store.Get(ctx, g.Ref)
			if gErr == nil {
				byID[sk.ID] = sk
			}
		}
		if gPage.NextCursor == "" {
			break
		}
		gCursor = gPage.NextCursor
	}

	out := make([]mcpskills.Skill, 0, len(byID))
	for _, sk := range byID {
		if params.Source != nil && strings.TrimSpace(*params.Source) != "" && sk.Source != strings.TrimSpace(*params.Source) {
			continue
		}
		if params.Enabled != nil && sk.Enabled != *params.Enabled {
			continue
		}
		if params.Name != nil && strings.TrimSpace(*params.Name) != "" && sk.Name != strings.TrimSpace(*params.Name) {
			continue
		}
		out = append(out, sk)
	}
	slices.SortFunc(out, func(a, b mcpskills.Skill) int {
		return strings.Compare(a.ID, b.ID)
	})
	return out, nil
}

func (h *Handler) writeSkillList(w http.ResponseWriter, r *http.Request, items []mcpskills.Skill, nextCursor string) {
	var resp gen.ListSkills200JSONResponse
	resp.Body.Items = make([]gen.Skill, 0, len(items))
	for _, sk := range items {
		resp.Body.Items = append(resp.Body.Items, skillToGen(sk))
	}
	if nextCursor != "" {
		nc := nextCursor
		resp.Body.NextCursor = &nc
		httpx.WriteNextLink(w, r, nc)
	}
	_ = httpx.WriteJSON(w, http.StatusOK, resp.Body)
}

func (h *Handler) loadBundleInputFiles(ctx context.Context, sk mcpskills.Skill) ([]loader.InputFile, error) {
	// Prefer the immutable, atomically committed bundle manifest from
	// skill_revisions/blobs first. Store.Update persists blobs before updating
	// skills.revision and skill_revisions in one transaction, whereas skill_files
	// rows are written after that transaction; reading the manifest first prevents
	// concurrent read-modify-write callers from observing a partial skill_files set.
	saved, err := h.store.LoadRevision(ctx, sk.ID, sk.Revision)
	if err == nil && len(saved.Files) > 0 {
		return saved.Files, nil
	}
	if err != nil && !errors.Is(err, ports.ErrNotFound) {
		return nil, err
	}
	if errors.Is(err, ports.ErrNotFound) && h.isStoreManagedBundle(ctx, sk) {
		return nil, fmt.Errorf("%w: skill %q revision %d commit in progress", ports.ErrConflict, sk.ID, sk.Revision)
	}

	if h.filesMgr != nil {
		metas, lErr := h.filesMgr.ListFiles(ctx, sk.ID, sk.Revision)
		if lErr == nil && len(metas) > 0 {
			out := make([]loader.InputFile, 0, len(metas))
			for _, m := range metas {
				fc, gErr := h.filesMgr.GetFile(ctx, sk.ID, sk.Revision, m.Path)
				if gErr != nil {
					return nil, gErr
				}
				mode := uint32(0o644)
				if fc.Meta.Executable {
					mode = 0o755
				}
				out = append(out, loader.InputFile{
					Path:    fc.Meta.Path,
					Content: fc.Content,
					Mode:    mode,
				})
			}
			return out, nil
		}
		if lErr != nil {
			return nil, lErr
		}
	}

	if err != nil {
		return nil, err
	}
	return saved.Files, nil
}

func (h *Handler) isStoreManagedBundle(ctx context.Context, sk mcpskills.Skill) bool {
	if sk.Revision > 1 {
		if _, prevErr := h.store.GetRevision(ctx, sk.ID, sk.Revision-1); prevErr == nil {
			return true
		}
	}
	if h.blobs != nil && strings.HasPrefix(sk.ContentRef, "blob:") {
		sha := strings.TrimSpace(strings.TrimPrefix(sk.ContentRef, "blob:"))
		if ports.IsValidSHA256(sha) {
			rc, info, bErr := h.blobs.Get(ctx, sha)
			if rc != nil {
				_ = rc.Close()
			}
			if bErr == nil && info.ContentType == "application/vnd.hugo.skill-bundle+json" {
				return true
			}
		}
	}
	return false
}

func (h *Handler) listSkillBundleFiles(ctx context.Context, sk mcpskills.Skill, rev int) ([]ports.SkillFile, error) {
	var fileMetas []ports.SkillFile
	if h.filesMgr != nil {
		if metas, err := h.filesMgr.ListFiles(ctx, sk.ID, rev); err == nil {
			fileMetas = metas
		}
	}

	saved, err := h.store.LoadRevision(ctx, sk.ID, rev)
	if err != nil {
		if len(fileMetas) > 0 {
			return fileMetas, nil
		}
		if errors.Is(err, ports.ErrNotFound) && rev == sk.Revision {
			return []ports.SkillFile{}, nil
		}
		return nil, err
	}

	// Merge any explicit content_type/metadata stored in skill_files onto the
	// authoritative atomic revision manifest so concurrent readers never see a
	// half-written skill_files table.
	metaByPath := make(map[string]ports.SkillFile, len(fileMetas))
	for _, m := range fileMetas {
		metaByPath[m.Path] = m
	}

	out := make([]ports.SkillFile, 0, len(saved.Files))
	for _, f := range saved.Files {
		if m, ok := metaByPath[f.Path]; ok {
			out = append(out, m)
			continue
		}
		sum := sha256.Sum256(f.Content)
		shaHex := hex.EncodeToString(sum[:])
		out = append(out, ports.SkillFile{
			SkillID:     sk.ID,
			Revision:    rev,
			Path:        f.Path,
			AccountID:   sk.AccountID,
			BlobSHA:     shaHex,
			Size:        int64(len(f.Content)),
			ContentType: detectFileContentType(f.Path, ""),
			Executable:  f.Mode&0o111 != 0,
			SHA256:      shaHex,
			CreatedAt:   saved.Revision.CreatedAt,
		})
	}
	slices.SortFunc(out, func(a, b ports.SkillFile) int {
		return strings.Compare(a.Path, b.Path)
	})
	return out, nil
}

func (h *Handler) readSkillBundleFile(ctx context.Context, sk mcpskills.Skill, rev int, cleanPath string) (skillfiles.FileContent, error) {
	if h.filesMgr != nil {
		fc, err := h.filesMgr.GetFile(ctx, sk.ID, rev, cleanPath)
		if err == nil {
			return fc, nil
		}
		if !errors.Is(err, ports.ErrNotFound) {
			return skillfiles.FileContent{}, err
		}
	}

	saved, err := h.store.LoadRevision(ctx, sk.ID, rev)
	if err != nil {
		return skillfiles.FileContent{}, err
	}
	for _, f := range saved.Files {
		if f.Path == cleanPath {
			sum := sha256.Sum256(f.Content)
			return skillfiles.FileContent{
				Meta: ports.SkillFile{
					SkillID:     sk.ID,
					Revision:    rev,
					Path:        f.Path,
					AccountID:   sk.AccountID,
					Size:        int64(len(f.Content)),
					ContentType: detectFileContentType(f.Path, ""),
					Executable:  f.Mode&0o111 != 0,
					SHA256:      hex.EncodeToString(sum[:]),
					CreatedAt:   saved.Revision.CreatedAt,
				},
				Content: append([]byte(nil), f.Content...),
			}, nil
		}
	}
	return skillfiles.FileContent{}, ports.ErrNotFound
}

type bundleFilePutArgs struct {
	Path           string
	Content        []byte
	ContentType    string
	Executable     bool
	BaseRevision   int
	Author         string
	IdempotencyKey string
}

func (h *Handler) putBundleFile(ctx context.Context, sk mcpskills.Skill, args bundleFilePutArgs) (mcpskills.Skill, ports.SkillFile, error) {
	if args.BaseRevision > 0 && sk.Revision != args.BaseRevision {
		return mcpskills.Skill{}, ports.SkillFile{}, fmt.Errorf("%w: skill %q revision mismatch (expected %d, current %d)", ports.ErrConflict, sk.ID, args.BaseRevision, sk.Revision)
	}
	effectiveBaseRev := args.BaseRevision
	if effectiveBaseRev == 0 {
		effectiveBaseRev = sk.Revision
	}

	existing, err := h.loadBundleInputFiles(ctx, sk)
	if err != nil && !errors.Is(err, ports.ErrNotFound) {
		return mcpskills.Skill{}, ports.SkillFile{}, err
	}

	byPath := make(map[string]loader.InputFile, len(existing)+1)
	for _, f := range existing {
		byPath[f.Path] = f
	}

	mode := uint32(0o644)
	if args.Executable {
		mode = 0o755
	}
	byPath[args.Path] = loader.InputFile{
		Path:    args.Path,
		Content: append([]byte(nil), args.Content...),
		Mode:    mode,
	}

	// If SKILL.md is present, run full bundle validation & revisioning through
	// skillstore.Store.Update so bundleManifest, skill_files, skill_revisions,
	// rollback, and stale script approval revocation all stay atomically aligned.
	if _, hasSkillMD := byPath["SKILL.md"]; hasSkillMD {
		merged := make([]loader.InputFile, 0, len(byPath))
		var totalBytes int64
		for _, f := range byPath {
			totalBytes += int64(len(f.Content))
			merged = append(merged, f)
		}
		if len(merged) > skillfiles.MaxBundleFiles {
			return mcpskills.Skill{}, ports.SkillFile{}, skillfiles.ErrTooManyFiles
		}
		if totalBytes > skillfiles.MaxBundleBytes {
			return mcpskills.Skill{}, ports.SkillFile{}, skillfiles.ErrBundleTooLarge
		}
		slices.SortFunc(merged, func(a, b loader.InputFile) int {
			return strings.Compare(a.Path, b.Path)
		})

		saved, err := h.store.Update(ctx, skillstore.UpdateRequest{
			SkillID:        sk.ID,
			Files:          merged,
			BaseRevision:   effectiveBaseRev,
			Author:         args.Author,
			IdempotencyKey: args.IdempotencyKey,
		})
		if err != nil {
			return mcpskills.Skill{}, ports.SkillFile{}, err
		}

		// Preserve explicit content_type on the saved skill_files metadata if provided.
		sum := sha256.Sum256(args.Content)
		shaHex := hex.EncodeToString(sum[:])
		meta := ports.SkillFile{
			SkillID:     saved.Skill.ID,
			Revision:    saved.Skill.Revision,
			Path:        args.Path,
			AccountID:   saved.Skill.AccountID,
			BlobSHA:     shaHex,
			Size:        int64(len(args.Content)),
			ContentType: detectFileContentType(args.Path, args.ContentType),
			Executable:  args.Executable,
			SHA256:      shaHex,
			CreatedAt:   saved.Revision.CreatedAt,
		}
		if h.skillFiles != nil {
			if existingMeta, gErr := h.skillFiles.GetFile(ctx, saved.Skill.ID, saved.Skill.Revision, args.Path); gErr == nil {
				meta = existingMeta
				if args.ContentType != "" && meta.ContentType != args.ContentType {
					meta.ContentType = args.ContentType
					_ = h.skillFiles.PutFile(ctx, meta)
				}
			}
		}
		return saved.Skill, meta, nil
	}

	// Fallback for legacy skill rows that have no SKILL.md yet.
	if h.filesMgr == nil {
		return mcpskills.Skill{}, ports.SkillFile{}, &httpx.FieldError{Field: "/path", Message: "SKILL.md must exist before uploading additional bundle files"}
	}
	res, err := h.filesMgr.PutFile(ctx, sk.ID, skillfiles.PutFileInput{
		Path:           args.Path,
		Content:        args.Content,
		ContentType:    args.ContentType,
		Executable:     args.Executable,
		Author:         args.Author,
		IdempotencyKey: args.IdempotencyKey,
	})
	if err != nil {
		return mcpskills.Skill{}, ports.SkillFile{}, err
	}
	updated, err := h.store.Get(ctx, sk.ID)
	if err != nil {
		return mcpskills.Skill{}, ports.SkillFile{}, err
	}
	var savedMeta ports.SkillFile
	for _, f := range res.Files {
		if f.Path == args.Path {
			savedMeta = f
			break
		}
	}
	return updated, savedMeta, nil
}

func (h *Handler) deleteBundleFile(ctx context.Context, sk mcpskills.Skill, cleanPath string, baseRev int, author, idemKey string) (mcpskills.Skill, error) {
	if baseRev > 0 && sk.Revision != baseRev {
		return mcpskills.Skill{}, fmt.Errorf("%w: skill %q revision mismatch (expected %d, current %d)", ports.ErrConflict, sk.ID, baseRev, sk.Revision)
	}
	effectiveBaseRev := baseRev
	if effectiveBaseRev == 0 {
		effectiveBaseRev = sk.Revision
	}

	existing, err := h.loadBundleInputFiles(ctx, sk)
	if err != nil {
		return mcpskills.Skill{}, normalizeLookupError(err)
	}

	found := false
	remaining := make([]loader.InputFile, 0, len(existing))
	hasSkillMD := false
	for _, f := range existing {
		if f.Path == cleanPath {
			found = true
			continue
		}
		if f.Path == "SKILL.md" {
			hasSkillMD = true
		}
		remaining = append(remaining, f)
	}
	if !found {
		return mcpskills.Skill{}, ports.ErrNotFound
	}

	if hasSkillMD {
		saved, err := h.store.Update(ctx, skillstore.UpdateRequest{
			SkillID:        sk.ID,
			Files:          remaining,
			BaseRevision:   effectiveBaseRev,
			Author:         author,
			IdempotencyKey: idemKey,
		})
		if err != nil {
			return mcpskills.Skill{}, err
		}
		return saved.Skill, nil
	}

	if h.filesMgr == nil {
		return mcpskills.Skill{}, ports.ErrNotFound
	}
	if _, err := h.filesMgr.DeleteFile(ctx, sk.ID, cleanPath, skillfiles.DeleteFileInput{
		Author:         author,
		IdempotencyKey: idemKey,
	}); err != nil {
		return mcpskills.Skill{}, err
	}
	return h.store.Get(ctx, sk.ID)
}

func (h *Handler) runSkillValidationTest(ctx context.Context, sk mcpskills.Skill, mode, filterScript string) gen.SkillTestResponse {
	if mode == "" {
		mode = "validate"
	}

	resp := skillToTestResponse(sk)
	resp.Mode = &mode

	files, err := h.loadBundleInputFiles(ctx, sk)
	if err != nil {
		ok := false
		errs := []string{err.Error()}
		out := "failed to load skill bundle"
		resp.Ok = &ok
		resp.Valid = &ok
		resp.Errors = &errs
		resp.Output = &out
		return resp
	}

	src := loader.Source(sk.Source)
	if !src.Valid() {
		src = loader.SourceAuthored
	}
	scope := loader.ScopeAccount
	if sk.BotID != nil && *sk.BotID != "" {
		scope = loader.ScopeBot
	}

	loaded, err := loader.LoadFiles(sk.Name, files,
		loader.WithSource(src),
		loader.WithScope(scope),
		loader.WithRevision(sk.Revision),
	)
	if err != nil {
		ok := false
		errs := []string{err.Error()}
		out := "skill bundle validation failed"
		resp.Ok = &ok
		resp.Valid = &ok
		resp.Errors = &errs
		resp.Output = &out
		return resp
	}

	var totalBytes int64
	for _, f := range files {
		totalBytes += int64(len(f.Content))
	}
	fc := len(files)
	resp.FileCount = &fc
	resp.TotalBytes = &totalBytes

	approvalMap := h.activeApprovalsByPathAndSHA(ctx, sk.ID)
	scripts := make([]gen.SkillTestScriptStatus, 0, len(loaded.Scripts))
	warnings := make([]string, 0)
	errs := make([]string, 0)

	for _, sc := range loaded.Scripts {
		if filterScript != "" && sc.Path != filterScript {
			continue
		}
		key := approvalKey(sc.Path, sc.SHA256)
		ap, approved := approvalMap[key]
		st := gen.SkillTestScriptStatus{
			Path:     strPtr(sc.Path),
			Sha256:   strPtr(sc.SHA256),
			Approved: boolPtr(approved),
		}
		if approved {
			rt := string(ap.Runtime)
			st.Runtime = &rt
		} else {
			warnings = append(warnings, fmt.Sprintf("script %s requires digest-pinned approval before execution", sc.Path))
		}
		scripts = append(scripts, st)
	}
	if filterScript != "" && len(scripts) == 0 {
		errs = append(errs, fmt.Sprintf("script %s not found in skill bundle", filterScript))
	}

	valid := len(errs) == 0
	out := "skill bundle valid"
	if !valid {
		out = "skill bundle test failed"
	}
	resp.Ok = &valid
	resp.Valid = &valid
	resp.Output = &out
	resp.Errors = &errs
	resp.Warnings = &warnings
	resp.Scripts = &scripts
	return resp
}

func (h *Handler) activeApprovalsByPathAndSHA(ctx context.Context, skillID string) map[string]ports.SkillScriptApproval {
	out := make(map[string]ports.SkillScriptApproval)
	if h.scriptApprovals == nil {
		return out
	}
	list, err := h.scriptApprovals.ListBySkill(ctx, skillID)
	if err != nil {
		return out
	}
	for _, ap := range list {
		if ap.RevokedAt != nil {
			continue
		}
		k := approvalKey(ap.ScriptPath, ap.ScriptSHA256)
		if _, exists := out[k]; !exists {
			out[k] = ap
		}
	}
	return out
}

func approvalKey(scriptPath, sha string) string {
	return scriptPath + ":" + strings.ToLower(strings.TrimPrefix(strings.TrimSpace(sha), "sha256:"))
}

func (h *Handler) resolveTargetDevice(ctx context.Context, accountID, botID, explicitDeviceID string) string {
	if d := strings.TrimSpace(explicitDeviceID); d != "" {
		if verifier, ok := h.deviceResolver.(DeviceVerifier); ok {
			if !verifier.VerifyDeviceID(ctx, accountID, d) {
				return ""
			}
		}
		return d
	}
	if h.deviceResolver != nil {
		if d, err := h.deviceResolver.ResolveDeviceID(ctx, accountID, botID); err == nil && strings.TrimSpace(d) != "" {
			return strings.TrimSpace(d)
		}
	}
	return ""
}

func (h *Handler) resolveTargetDevices(ctx context.Context, accountID, botID, explicitDeviceID string) []string {
	if d := strings.TrimSpace(explicitDeviceID); d != "" {
		if verifier, ok := h.deviceResolver.(DeviceVerifier); ok {
			if !verifier.VerifyDeviceID(ctx, accountID, d) {
				return nil
			}
		}
		return []string{d}
	}
	if h.deviceResolver == nil {
		return nil
	}
	if multi, ok := h.deviceResolver.(MultiDeviceResolver); ok {
		devs, err := multi.ResolveDeviceIDs(ctx, accountID, botID)
		if err != nil {
			return nil
		}
		out := make([]string, 0, len(devs))
		seen := make(map[string]struct{}, len(devs))
		for _, d := range devs {
			trimmed := strings.TrimSpace(d)
			if trimmed == "" {
				continue
			}
			if _, dup := seen[trimmed]; dup {
				continue
			}
			seen[trimmed] = struct{}{}
			out = append(out, trimmed)
		}
		return out
	}
	if d, err := h.deviceResolver.ResolveDeviceID(ctx, accountID, botID); err == nil && strings.TrimSpace(d) != "" {
		return []string{strings.TrimSpace(d)}
	}
	return nil
}

func (h *Handler) enqueueCommand(ctx context.Context, accountID, botID, explicitDeviceID, cmdType string, payload any) {
	if h.localMode || h.commands == nil {
		return
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	deviceIDs := h.resolveTargetDevices(ctx, accountID, botID, explicitDeviceID)
	if len(deviceIDs) == 0 {
		h.logOp(ctx, accountID, botID, "no_target_device")
		return
	}
	for _, deviceID := range deviceIDs {
		if _, err := h.commands.Enqueue(ctx, deviceID, cmdType, raw); err != nil {
			h.logOp(ctx, accountID, botID, "enqueue_error")
		}
	}
}

func (h *Handler) writeValidation(w http.ResponseWriter, r *http.Request, accountID, botID, pointer, msg string) {
	h.logOp(r.Context(), accountID, botID, "validation_error")
	httpx.FromError(w, r, &httpx.FieldError{
		Field:   pointer,
		Message: msg,
	})
}

func (h *Handler) logOp(ctx context.Context, accountID, botID, outcome string) {
	if h.logger == nil {
		return
	}
	h.logger.LogAttrs(ctx, slog.LevelInfo, LogEvent,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	)
}

// --- Decoding, validation, mapping, and pagination helpers ---

func decodeJSONBody(r *http.Request, dst any) error {
	if r == nil || r.Body == nil {
		return fmt.Errorf("%w: request body is required", ports.ErrInvalidInput)
	}
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return &httpx.FieldError{Field: "/", Message: "request body must be a JSON object"}
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return &httpx.FieldError{Field: "/", Message: fmt.Sprintf("invalid JSON body: %v", err)}
	}
	return nil
}

func parseSkillSource(raw *string, fallback loader.Source) (loader.Source, error) {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return fallback, nil
	}
	src := loader.Source(strings.ToLower(strings.TrimSpace(*raw)))
	if !src.Valid() {
		return "", fmt.Errorf("invalid source %q (must be authored, taught, saved_by_bot, plugin, or builtin)", *raw)
	}
	return src, nil
}

func parseSkillScope(raw *string, hasBotID bool) (loader.Scope, error) {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		if hasBotID {
			return loader.ScopeBot, nil
		}
		return loader.ScopeAccount, nil
	}
	sc := loader.Scope(strings.ToLower(strings.TrimSpace(*raw)))
	switch sc {
	case loader.ScopeBot, loader.ScopeAccount:
		return sc, nil
	default:
		return "", fmt.Errorf("invalid scope %q (must be bot or account)", *raw)
	}
}

func buildBundleInputFiles(
	skillMD *string,
	manifest *map[string]any,
	replayYAML *string,
	filesPtr *[]gen.SkillFileInput,
	requireSkillMD bool,
) ([]loader.InputFile, error) {
	byPath := make(map[string]loader.InputFile)

	if filesPtr != nil {
		for i, item := range *filesPtr {
			ptrPrefix := fmt.Sprintf("/files/%d", i)
			rawPath := strings.TrimSpace(derefString(item.Path))
			cleanPath, err := skillfiles.ValidatePath(rawPath)
			if err != nil {
				return nil, &httpx.FieldError{Field: ptrPrefix + "/path", Message: err.Error()}
			}
			if _, dup := byPath[cleanPath]; dup {
				return nil, &httpx.FieldError{Field: ptrPrefix + "/path", Message: fmt.Sprintf("duplicate bundle path %q", cleanPath)}
			}
			if item.Content == nil {
				return nil, &httpx.FieldError{Field: ptrPrefix + "/content", Message: "content is required"}
			}
			enc := "utf8"
			if item.Encoding != nil && strings.TrimSpace(*item.Encoding) != "" {
				enc = strings.ToLower(strings.TrimSpace(*item.Encoding))
			}
			data, fieldErr := decodeFileContent(*item.Content, enc, ptrPrefix+"/content", ptrPrefix+"/encoding")
			if fieldErr != nil {
				return nil, fieldErr
			}
			mode := uint32(0o644)
			if item.Executable != nil {
				if *item.Executable {
					mode = 0o755
				}
			} else if strings.HasPrefix(cleanPath, "scripts/") {
				mode = 0o755
			}
			byPath[cleanPath] = loader.InputFile{
				Path:    cleanPath,
				Content: data,
				Mode:    mode,
			}
		}
	}

	if skillMD != nil {
		if strings.TrimSpace(*skillMD) == "" {
			return nil, &httpx.FieldError{Field: "/skill_md", Message: "skill_md must not be empty"}
		}
		byPath["SKILL.md"] = loader.InputFile{
			Path:    "SKILL.md",
			Content: []byte(*skillMD),
			Mode:    0o644,
		}
	}

	if manifest != nil {
		encoded, err := json.Marshal(*manifest)
		if err != nil {
			return nil, &httpx.FieldError{Field: "/manifest", Message: fmt.Sprintf("invalid manifest JSON: %v", err)}
		}
		byPath["manifest.json"] = loader.InputFile{
			Path:    "manifest.json",
			Content: encoded,
			Mode:    0o644,
		}
	}

	if replayYAML != nil {
		byPath["replay.yaml"] = loader.InputFile{
			Path:    "replay.yaml",
			Content: []byte(*replayYAML),
			Mode:    0o644,
		}
	}

	if requireSkillMD {
		if _, ok := byPath["SKILL.md"]; !ok {
			return nil, &httpx.FieldError{Field: "/skill_md", Message: "SKILL.md content is required via skill_md or files"}
		}
	}

	if len(byPath) > skillfiles.MaxBundleFiles {
		return nil, &httpx.FieldError{Field: "/files", Message: skillfiles.ErrTooManyFiles.Error()}
	}
	var totalBytes int64
	out := make([]loader.InputFile, 0, len(byPath))
	for _, f := range byPath {
		totalBytes += int64(len(f.Content))
		out = append(out, f)
	}
	if totalBytes > skillfiles.MaxBundleBytes {
		return nil, &httpx.FieldError{Field: "/files", Message: skillfiles.ErrBundleTooLarge.Error()}
	}
	slices.SortFunc(out, func(a, b loader.InputFile) int {
		return strings.Compare(a.Path, b.Path)
	})
	return out, nil
}

func decodeFileContent(raw, encoding, contentPtr, encodingPtr string) ([]byte, error) {
	switch encoding {
	case "", "utf8":
		return []byte(raw), nil
	case "base64":
		b, err := base64.StdEncoding.DecodeString(raw)
		if err != nil {
			return nil, &httpx.FieldError{Field: contentPtr, Message: "invalid base64 content"}
		}
		return b, nil
	default:
		return nil, &httpx.FieldError{Field: encodingPtr, Message: "encoding must be utf8 or base64"}
	}
}

func mapSkillStoreError(err error, defaultPtr string) error {
	if err == nil {
		return nil
	}
	var fe *httpx.FieldError
	if errors.As(err, &fe) {
		return err
	}
	switch {
	case errors.Is(err, ports.ErrNotFound):
		return ports.ErrNotFound
	case errors.Is(err, ports.ErrConflict):
		return err
	case errors.Is(err, loader.ErrInvalidManifest):
		return &httpx.FieldError{Field: "/manifest", Message: err.Error()}
	case errors.Is(err, loader.ErrInvalidReplay):
		return &httpx.FieldError{Field: "/replay_yaml", Message: err.Error()}
	case errors.Is(err, loader.ErrPathEscape), errors.Is(err, ports.ErrPathEscape):
		return &httpx.FieldError{Field: "/files", Message: err.Error()}
	case errors.Is(err, loader.ErrTooManyFiles), errors.Is(err, loader.ErrBundleTooLarge),
		errors.Is(err, skillfiles.ErrTooManyFiles), errors.Is(err, skillfiles.ErrBundleTooLarge):
		return &httpx.FieldError{Field: "/files", Message: err.Error()}
	case errors.Is(err, loader.ErrMissingFrontMatter), errors.Is(err, loader.ErrInvalidFrontMatter),
		errors.Is(err, loader.ErrNameTooLong), errors.Is(err, loader.ErrDescriptionTooLong),
		errors.Is(err, skillstore.ErrSecretInSkill), errors.Is(err, ports.ErrInvalidInput):
		return &httpx.FieldError{Field: defaultPtr, Message: err.Error()}
	default:
		return err
	}
}

func mapBundleMutationError(err error, defaultPtr string) error {
	if err == nil {
		return nil
	}
	var fe *httpx.FieldError
	if errors.As(err, &fe) {
		return err
	}
	switch {
	case errors.Is(err, ports.ErrNotFound):
		return ports.ErrNotFound
	case errors.Is(err, ports.ErrConflict):
		return err
	case errors.Is(err, skillfiles.ErrPathEscape), errors.Is(err, loader.ErrPathEscape), errors.Is(err, ports.ErrPathEscape):
		return &httpx.FieldError{Field: "/path", Message: err.Error()}
	case errors.Is(err, skillfiles.ErrTooManyFiles), errors.Is(err, loader.ErrTooManyFiles):
		return &httpx.FieldError{Field: "/path", Message: err.Error()}
	case errors.Is(err, skillfiles.ErrBundleTooLarge), errors.Is(err, loader.ErrBundleTooLarge):
		return &httpx.FieldError{Field: "/content", Message: err.Error()}
	case errors.Is(err, loader.ErrInvalidManifest), errors.Is(err, loader.ErrInvalidReplay),
		errors.Is(err, loader.ErrMissingFrontMatter), errors.Is(err, loader.ErrInvalidFrontMatter),
		errors.Is(err, loader.ErrNameTooLong), errors.Is(err, loader.ErrDescriptionTooLong),
		errors.Is(err, skillstore.ErrSecretInSkill), errors.Is(err, ports.ErrInvalidInput):
		return &httpx.FieldError{Field: defaultPtr, Message: err.Error()}
	default:
		return err
	}
}

func mapImporterError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, importer.ErrInvalidGitHubURL):
		return &httpx.FieldError{Field: "/url", Message: err.Error()}
	case errors.Is(err, importer.ErrUnpinnedCommit):
		return &httpx.FieldError{Field: "/commit_sha", Message: err.Error()}
	case errors.Is(err, importer.ErrCommitMismatch), errors.Is(err, importer.ErrDuplicateSkillName), errors.Is(err, ports.ErrConflict):
		return err
	case errors.Is(err, importer.ErrNoSkillsFound), errors.Is(err, ports.ErrNotFound):
		return ports.ErrNotFound
	case errors.Is(err, ports.ErrInvalidInput), errors.Is(err, importer.ErrSecretInSkill):
		return &httpx.FieldError{Field: "/url", Message: err.Error()}
	default:
		return err
	}
}

func normalizeLookupError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ports.ErrNotFound) || errors.Is(err, ports.ErrInvalidInput) {
		return ports.ErrNotFound
	}
	return err
}

func outcomeFromErr(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, ports.ErrNotFound):
		return "not_found"
	case errors.Is(err, ports.ErrConflict):
		return "conflict"
	case errors.Is(err, ports.ErrBotOffline):
		return "bot_offline"
	case errors.Is(err, ports.ErrInvalidInput):
		return "validation_error"
	default:
		return "error"
	}
}

func encodeCommandFiles(files []loader.InputFile) []map[string]any {
	out := make([]map[string]any, 0, len(files))
	for _, f := range files {
		out = append(out, map[string]any{
			"path":           f.Path,
			"content_base64": base64.StdEncoding.EncodeToString(f.Content),
			"mode":           f.Mode,
		})
	}
	return out
}

func copyRecorderResponse(w http.ResponseWriter, rec *httptest.ResponseRecorder) {
	for k, vals := range rec.Header() {
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	buildinfo.WriteHealthHeader(w)
	w.WriteHeader(rec.Code)
	_, _ = w.Write(rec.Body.Bytes())
}

func detectFileContentType(relPath, explicit string) string {
	if explicit != "" {
		return explicit
	}
	switch strings.ToLower(path.Ext(relPath)) {
	case ".md":
		return "text/markdown; charset=utf-8"
	case ".json":
		return "application/json"
	case ".yaml", ".yml":
		return "application/yaml"
	case ".py":
		return "text/x-python"
	case ".sh":
		return "text/x-shellscript"
	case ".js", ".mjs":
		return "application/javascript"
	case ".ts":
		return "text/typescript"
	}
	if ct := mime.TypeByExtension(path.Ext(relPath)); ct != "" {
		return ct
	}
	return "application/octet-stream"
}

func paginateSkillsSlice(items []mcpskills.Skill, cursor string, limit int) ([]mcpskills.Skill, string, error) {
	start := 0
	if cursor != "" {
		afterID, err := httpx.DecodeCursor(cursor)
		if err != nil {
			return nil, "", err
		}
		start = len(items)
		for i, sk := range items {
			if sk.ID > afterID {
				start = i
				break
			}
		}
	}
	if start >= len(items) {
		return []mcpskills.Skill{}, "", nil
	}
	end := start + limit
	var nextCursor string
	if end < len(items) {
		nextCursor = httpx.EncodeCursor(items[end-1].ID)
	} else {
		end = len(items)
	}
	return items[start:end], nextCursor, nil
}

func paginateFilesSlice(items []ports.SkillFile, cursor string, limit int) ([]ports.SkillFile, string, error) {
	start := 0
	if cursor != "" {
		afterPath, err := httpx.DecodeCursor(cursor)
		if err != nil {
			return nil, "", err
		}
		start = len(items)
		for i, f := range items {
			if f.Path > afterPath {
				start = i
				break
			}
		}
	}
	if start >= len(items) {
		return []ports.SkillFile{}, "", nil
	}
	end := start + limit
	var nextCursor string
	if end < len(items) {
		nextCursor = httpx.EncodeCursor(items[end-1].Path)
	} else {
		end = len(items)
	}
	return items[start:end], nextCursor, nil
}

// --- Generated OpenAPI projection helpers ---

func skillToGen(sk mcpskills.Skill) gen.Skill {
	out := gen.Skill{
		Id:          strPtr(sk.ID),
		Name:        strPtr(sk.Name),
		Description: strPtr(sk.Description),
		Source:      strPtr(sk.Source),
		Revision:    intPtr(sk.Revision),
		Digest:      strPtr(sk.Digest),
		ContentRef:  strPtr(sk.ContentRef),
		Enabled:     boolPtr(sk.Enabled),
	}
	if sk.BotID != nil && *sk.BotID != "" {
		b := *sk.BotID
		out.BotId = &b
	}
	return out
}

func skillRevisionToGen(sk mcpskills.Skill, rev mcpskills.SkillRevision) gen.SkillRevision {
	t := rev.CreatedAt.UTC()
	out := gen.SkillRevision{
		Id:          strPtr(sk.ID),
		SkillId:     strPtr(rev.SkillID),
		Name:        strPtr(sk.Name),
		Description: strPtr(sk.Description),
		Source:      strPtr(sk.Source),
		Revision:    intPtr(rev.Revision),
		Digest:      strPtr(rev.Digest),
		ContentRef:  strPtr(rev.ContentRef),
		Enabled:     boolPtr(sk.Enabled),
		Author:      strPtr(rev.Author),
		CreatedAt:   &t,
	}
	if sk.BotID != nil && *sk.BotID != "" {
		b := *sk.BotID
		out.BotId = &b
	}
	return out
}

func skillFileToGen(f ports.SkillFile, approvalMap map[string]ports.SkillScriptApproval) gen.SkillFile {
	t := f.CreatedAt.UTC()
	sz := f.Size
	out := gen.SkillFile{
		SkillId:     strPtr(f.SkillID),
		Revision:    intPtr(f.Revision),
		Path:        strPtr(f.Path),
		ContentType: strPtr(f.ContentType),
		SizeBytes:   &sz,
		Sha256:      strPtr(f.SHA256),
		Executable:  boolPtr(f.Executable),
		CreatedAt:   &t,
	}
	if strings.HasPrefix(f.Path, "scripts/") {
		ap, ok := approvalMap[approvalKey(f.Path, f.SHA256)]
		summary := &gen.SkillScriptApprovalSummary{
			Approved: boolPtr(ok),
		}
		if ok {
			at := ap.ApprovedAt.UTC()
			summary.ApprovalId = strPtr(ap.ID)
			summary.Runtime = strPtr(string(ap.Runtime))
			summary.ApprovedBy = strPtr(ap.ApprovedBy)
			summary.ApprovedAt = &at
		}
		out.Approval = summary
	}
	return out
}

func skillFileContentToGen(f ports.SkillFile, enc gen.SkillFileContentEncoding, content string) gen.SkillFileContent {
	t := f.CreatedAt.UTC()
	sz := f.Size
	return gen.SkillFileContent{
		SkillId:     strPtr(f.SkillID),
		Revision:    intPtr(f.Revision),
		Path:        strPtr(f.Path),
		ContentType: strPtr(f.ContentType),
		SizeBytes:   &sz,
		Sha256:      strPtr(f.SHA256),
		Executable:  boolPtr(f.Executable),
		Encoding:    &enc,
		Content:     &content,
		CreatedAt:   &t,
	}
}

func scriptApprovalToGen(ap ports.SkillScriptApproval) gen.SkillScriptApproval {
	at := ap.ApprovedAt.UTC()
	rt := gen.SkillScriptApprovalRuntime(ap.Runtime)
	out := gen.SkillScriptApproval{
		Id:           strPtr(ap.ID),
		SkillId:      strPtr(ap.SkillID),
		ScriptPath:   strPtr(ap.ScriptPath),
		ScriptSha256: strPtr(ap.ScriptSHA256),
		Runtime:      &rt,
		ApprovedBy:   strPtr(ap.ApprovedBy),
		ApprovedAt:   &at,
	}
	if ap.RevokedAt != nil {
		rv := ap.RevokedAt.UTC()
		out.RevokedAt = &rv
	}
	return out
}

func skillToTestResponse(sk mcpskills.Skill) gen.SkillTestResponse {
	out := gen.SkillTestResponse{
		Id:          strPtr(sk.ID),
		Name:        strPtr(sk.Name),
		Description: strPtr(sk.Description),
		Source:      strPtr(sk.Source),
		Revision:    intPtr(sk.Revision),
		Digest:      strPtr(sk.Digest),
		ContentRef:  strPtr(sk.ContentRef),
		Enabled:     boolPtr(sk.Enabled),
	}
	if sk.BotID != nil && *sk.BotID != "" {
		b := *sk.BotID
		out.BotId = &b
	}
	return out
}

func previewToImportResponse(prev *importer.PreviewResult, botID string) gen.SkillImportResponse {
	imported := make([]gen.Skill, 0, len(prev.Skills))
	hasUnapproved := false
	for _, s := range prev.Skills {
		for _, sc := range s.Scripts {
			if !sc.Approved {
				hasUnapproved = true
			}
		}
		sk := gen.Skill{
			Name:        strPtr(s.Name),
			Description: strPtr(s.Description),
			Digest:      strPtr(s.Digest),
			Source:      strPtr("github:" + prev.Target.Owner + "/" + prev.Target.Repo + "@" + prev.CommitSHA),
			Revision:    intPtr(0),
			Enabled:     boolPtr(true),
		}
		if botID != "" {
			sk.BotId = strPtr(botID)
		}
		imported = append(imported, sk)
	}
	skipped := make([]string, 0, len(prev.Skipped))
	for _, s := range prev.Skipped {
		skipped = append(skipped, s.FolderPath+": "+s.Reason)
	}

	var primary mcpskills.Skill
	folder := prev.Target.Subpath
	if len(prev.Skills) > 0 {
		primary = mcpskills.Skill{
			Name:        prev.Skills[0].Name,
			Description: prev.Skills[0].Description,
			Digest:      prev.Skills[0].Digest,
			Source:      "github:" + prev.Target.Owner + "/" + prev.Target.Repo + "@" + prev.CommitSHA,
			Enabled:     true,
		}
		if botID != "" {
			b := botID
			primary.BotID = &b
		}
		folder = prev.Skills[0].FolderPath
	}
	return buildImportResponse(primary, prev.Target.Owner, prev.Target.Repo, prev.CommitSHA, folder, true, hasUnapproved, imported, skipped)
}

func buildImportResponse(
	primary mcpskills.Skill,
	owner, repo, commitSHA, folderPath string,
	preview, scriptsUnapproved bool,
	imported []gen.Skill,
	skipped []string,
) gen.SkillImportResponse {
	out := gen.SkillImportResponse{
		Name:              strPtr(primary.Name),
		Description:       strPtr(primary.Description),
		Source:            strPtr(primary.Source),
		Revision:          intPtr(primary.Revision),
		Digest:            strPtr(primary.Digest),
		ContentRef:        strPtr(primary.ContentRef),
		Enabled:           boolPtr(primary.Enabled),
		Owner:             strPtr(owner),
		Repo:              strPtr(repo),
		CommitSha:         strPtr(commitSHA),
		FolderPath:        strPtr(folderPath),
		Preview:           boolPtr(preview),
		ScriptsUnapproved: boolPtr(scriptsUnapproved),
		Imported:          &imported,
		Skipped:           &skipped,
	}
	if primary.ID != "" {
		out.Id = strPtr(primary.ID)
	}
	if primary.BotID != nil && *primary.BotID != "" {
		b := *primary.BotID
		out.BotId = &b
	}
	return out
}

func primaryFolder(skills []importer.ImportedSkill) string {
	if len(skills) == 0 {
		return ""
	}
	return skills[0].FolderPath
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func derefInt(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

func derefIdempotencyKey(p *gen.IdempotencyKey) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(string(*p))
}

func strPtr(s string) *string { return &s }
func intPtr(i int) *int       { return &i }
func boolPtr(b bool) *bool    { return &b }

// --- Adapters for WireCloud resilience ---

type versionedSkillRepoAdapter struct {
	ports.SkillRepo[mcpskills.Skill]
}

func asVersionedSkillRepo(repo ports.SkillRepo[mcpskills.Skill]) ports.VersionedRepo[mcpskills.Skill] {
	if v, ok := repo.(ports.VersionedRepo[mcpskills.Skill]); ok {
		return v
	}
	return versionedSkillRepoAdapter{SkillRepo: repo}
}

func (a versionedSkillRepoAdapter) PutIfVersion(ctx context.Context, v mcpskills.Skill, expectedVersion int64) error {
	existing, err := a.Get(ctx, v.ID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) && expectedVersion == 0 {
			return a.Put(ctx, v)
		}
		return err
	}
	if int64(existing.Revision) != expectedVersion {
		return ports.ErrConflict
	}
	return a.Put(ctx, v)
}

// fallbackBlobs provides a tenant-scoped in-memory ports.Blobs implementation
// used by WireCloud only when a.Blobs has not yet been wired by an infra module.
type fallbackBlobs struct {
	mu    sync.RWMutex
	clock ports.Clock
	items map[string]fallbackBlobEntry
}

type fallbackBlobEntry struct {
	data []byte
	info ports.BlobInfo
}

func newFallbackBlobs(clk ports.Clock) ports.Blobs {
	if clk == nil {
		clk = ports.RealClock{}
	}
	return &fallbackBlobs{
		clock: clk,
		items: make(map[string]fallbackBlobEntry),
	}
}

func (b *fallbackBlobs) key(acct, sha string) string {
	return acct + ":" + strings.ToLower(strings.TrimSpace(sha))
}

func (b *fallbackBlobs) Put(ctx context.Context, body io.Reader, contentType string) (ports.BlobInfo, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.BlobInfo{}, err
	}
	data, err := io.ReadAll(body)
	if err != nil {
		return ports.BlobInfo{}, err
	}
	sum := sha256.Sum256(data)
	shaHex := hex.EncodeToString(sum[:])
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	info := ports.BlobInfo{
		SHA256:      shaHex,
		Size:        int64(len(data)),
		ContentType: contentType,
		CreatedAt:   b.clock.Now().UTC(),
	}
	b.mu.Lock()
	b.items[b.key(acct, shaHex)] = fallbackBlobEntry{data: data, info: info}
	b.mu.Unlock()
	return info, nil
}

func (b *fallbackBlobs) Get(ctx context.Context, sha string) (io.ReadCloser, ports.BlobInfo, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, ports.BlobInfo{}, err
	}
	b.mu.RLock()
	entry, ok := b.items[b.key(acct, sha)]
	b.mu.RUnlock()
	if !ok {
		return nil, ports.BlobInfo{}, ports.ErrNotFound
	}
	cp := append([]byte(nil), entry.data...)
	return io.NopCloser(bytes.NewReader(cp)), entry.info, nil
}

func (b *fallbackBlobs) SignedUploadURL(ctx context.Context, req ports.SignedUploadRequest) (ports.SignedURL, error) {
	if _, err := ports.RequireAccount(ctx); err != nil {
		return ports.SignedURL{}, err
	}
	return ports.SignedURL{
		URL:       "https://blobs.local.invalid/upload",
		Method:    http.MethodPut,
		ExpiresAt: b.clock.Now().UTC().Add(15 * time.Minute),
	}, nil
}

func (b *fallbackBlobs) Exists(ctx context.Context, sha string) (bool, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return false, err
	}
	b.mu.RLock()
	_, ok := b.items[b.key(acct, sha)]
	b.mu.RUnlock()
	return ok, nil
}

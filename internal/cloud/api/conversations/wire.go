package conversations

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/bots"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

// GORMDeviceResolver resolves a bot's target device ID by reading
// bot.ComputerID -> computers.device_id within the caller's tenant account.
type GORMDeviceResolver struct {
	db   *gorm.DB
	bots ports.BotRepo[bots.Bot]
}

// NewGORMDeviceResolver constructs a tenant-scoped DeviceResolver backed by
// GORM (computers table) and the bots repository.
func NewGORMDeviceResolver(db *gorm.DB, botRepo ports.BotRepo[bots.Bot]) *GORMDeviceResolver {
	return &GORMDeviceResolver{
		db:   db,
		bots: botRepo,
	}
}

// ResolveBotDevice returns the computer's device_id for botID in the caller's
// tenant account, or ("", false, nil) when the bot has no assigned computer or
// device_id.
func (r *GORMDeviceResolver) ResolveBotDevice(ctx context.Context, botID string) (string, bool, error) {
	if r == nil || r.db == nil || r.bots == nil {
		return "", false, nil
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return "", false, err
	}
	id := strings.TrimSpace(botID)
	if id == "" {
		return "", false, nil
	}
	bot, err := r.bots.Get(ctx, id)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return "", false, nil
		}
		return "", false, err
	}
	computerID := strings.TrimSpace(deref(bot.ComputerID))
	if computerID == "" {
		return "", false, nil
	}

	var row struct {
		DeviceID *string `gorm:"column:device_id"`
	}
	qErr := r.db.WithContext(ctx).
		Table("computers").
		Select("device_id").
		Where("id = ? AND account_id = ?", computerID, acct).
		Limit(1).
		Take(&row).Error
	if qErr != nil {
		if errors.Is(qErr, gorm.ErrRecordNotFound) {
			return "", false, nil
		}
		return "", false, qErr
	}
	devID := strings.TrimSpace(deref(row.DeviceID))
	if devID == "" {
		return "", false, nil
	}
	return devID, true, nil
}

// Server wraps a base gen.ServerInterface and serves the 5 conversation
// operations via Handler while delegating all other operations to base.
type Server struct {
	gen.ServerInterface
	handler *Handler
}

// WrapServer composes h over base (defaulting to gen.Unimplemented{} when nil).
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	if base == nil {
		base = gen.Unimplemented{}
	}
	if h == nil {
		return base
	}
	return &Server{
		ServerInterface: base,
		handler:         h,
	}
}

func (s *Server) ListConversations(w http.ResponseWriter, r *http.Request, botId string, params gen.ListConversationsParams) {
	s.handler.ListConversations(w, r, botId, params)
}

func (s *Server) CreateConversation(w http.ResponseWriter, r *http.Request, botId string, params gen.CreateConversationParams) {
	s.handler.CreateConversation(w, r, botId, params)
}

func (s *Server) GetConversation(w http.ResponseWriter, r *http.Request, conversationId string) {
	s.handler.GetConversation(w, r, conversationId)
}

func (s *Server) ListMessages(w http.ResponseWriter, r *http.Request, conversationId string, params gen.ListMessagesParams) {
	s.handler.ListMessages(w, r, conversationId, params)
}

func (s *Server) SendMessage(w http.ResponseWriter, r *http.Request, conversationId string, params gen.SendMessageParams) {
	s.handler.SendMessage(w, r, conversationId, params)
}

// WireApp registers the 5 cloud conversation API handlers on hugo-cloud's App
// container when PostgreSQL, the core store, and the Casbin enforcer are active.
// Fails closed if authz.enforcer is absent.
func WireApp(a *app.App) {
	if a == nil || !a.Config.Role.UsesPostgres() || a.Repos == nil {
		return
	}

	rawCore, ok := a.Repos.Lookup("core.store")
	if !ok {
		return
	}
	coreStore, ok := rawCore.(*corestore.Store)
	if !ok || coreStore == nil || coreStore.DB() == nil {
		return
	}

	var enf *authzenforcer.Enforcer
	if rawEnf, ok := a.Repos.Lookup("authz.enforcer"); ok {
		enf, _ = rawEnf.(*authzenforcer.Enforcer)
	}
	if enf == nil && a.Enforcer != nil {
		enf, _ = a.Enforcer.(*authzenforcer.Enforcer)
	}
	if enf == nil {
		if a.Logger != nil {
			a.Logger.LogAttrs(context.Background(), slog.LevelWarn, "api.api_conversations",
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "enforcer_missing"),
			)
		}
		return
	}

	var botsStore *bots.Store
	if rawBots, ok := a.Repos.Lookup("bots.store"); ok {
		botsStore, _ = rawBots.(*bots.Store)
	}
	if botsStore == nil {
		dialect := bots.DialectPostgres
		if coreStore.Dialect() == corestore.DialectSQLite {
			dialect = bots.DialectSQLite
		}
		var err error
		botsStore, err = bots.New(coreStore.DB(), dialect, bots.WithClock(a.Clock), bots.WithLogger(a.Logger))
		if err != nil {
			if a.Logger != nil {
				a.Logger.LogAttrs(context.Background(), slog.LevelWarn, "api.api_conversations",
					slog.String("account_id", ""),
					slog.String("bot_id", ""),
					slog.String("run_id", ""),
					slog.String("outcome", "wire_skipped"),
				)
			}
			return
		}
		a.Repos.Register("bots.store", botsStore)
	}

	var auditor authzenforcer.AuditRecorder
	if appStore, err := approvals.OpenGORM(coreStore.DB(), approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock)); err == nil {
		auditor = authzenforcer.NewAuditChainAdapter(appStore.AuditChain())
	}

	var devResolver DeviceResolver
	if rawDev, ok := a.Repos.Lookup("conversations.device_resolver"); ok {
		devResolver, _ = rawDev.(DeviceResolver)
	}
	if devResolver == nil && coreStore.DB() != nil {
		devResolver = NewGORMDeviceResolver(coreStore.DB(), botsStore.Bots())
		a.Repos.Register("conversations.device_resolver", devResolver)
	}

	cfg := Config{
		Bots:           botsStore.Bots(),
		Conversations:  botsStore.Conversations(),
		Messages:       botsStore.Messages(),
		Runs:           botsStore.Runs(),
		Tx:             botsStore,
		Clock:          a.Clock,
		Logger:         a.Logger,
		Enforcer:       enf,
		Auditor:        auditor,
		Forwarder:      a.Forwarder,
		Commands:       a.Commands,
		DeviceResolver: devResolver,
		Bus:            a.Bus,
	}

	if rawSel, ok := a.Repos.Lookup("modelselect.selector"); ok {
		cfg.Selector, _ = rawSel.(modelselect.ModelSelector)
	}
	if rawStage, ok := a.Repos.Lookup("modelselect.staged_prompts"); ok {
		cfg.StagedPrompts, _ = rawStage.(modelselect.StagedPromptStore)
	}
	if rawRec, ok := a.Repos.Lookup("modelselect.receipts"); ok {
		cfg.Receipts, _ = rawRec.(modelselect.SelectionReceiptRepo)
	}
	if rawExec, ok := a.Repos.Lookup("runs.cloud_executor"); ok {
		cfg.CloudExecutor, _ = rawExec.(CloudRunExecutor)
	}

	h, err := NewHandler(cfg)
	if err != nil {
		return
	}
	a.Repos.Register("api.conversations", h)
	a.Server = WrapServer(a.Server, h)
}

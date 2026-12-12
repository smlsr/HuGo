package conversations

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/bots"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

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
// container when PostgreSQL and the core store are active.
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

	var enf *authzenforcer.Enforcer
	if rawEnf, ok := a.Repos.Lookup("authz.enforcer"); ok {
		enf, _ = rawEnf.(*authzenforcer.Enforcer)
	}

	var auditor authzenforcer.AuditRecorder
	if appStore, err := approvals.OpenGORM(coreStore.DB(), approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock)); err == nil {
		auditor = authzenforcer.NewAuditChainAdapter(appStore.AuditChain())
	}

	cfg := Config{
		Bots:          botsStore.Bots(),
		Conversations: botsStore.Conversations(),
		Messages:      botsStore.Messages(),
		Runs:          botsStore.Runs(),
		Tx:            botsStore,
		Clock:         a.Clock,
		Logger:        a.Logger,
		Enforcer:      enf,
		Auditor:       auditor,
		Forwarder:     a.Forwarder,
		Commands:      a.Commands,
		Bus:           a.Bus,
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
	if rawDev, ok := a.Repos.Lookup("conversations.device_resolver"); ok {
		cfg.DeviceResolver, _ = rawDev.(DeviceResolver)
	}

	h, err := NewHandler(cfg)
	if err != nil {
		return
	}
	a.Repos.Register("api.conversations", h)
	a.Server = WrapServer(a.Server, h)
}

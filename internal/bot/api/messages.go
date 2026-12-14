package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/agent/pipeline/hydrate"
	"github.com/hugo-ai/hugo/internal/agent/prompts/interpolate"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// ListMessages implements GET /api/v1/conversations/{conversationId}/messages.
func (s *Server) ListMessages(w http.ResponseWriter, r *http.Request, conversationId string, params gen.ListMessagesParams) {
	ident, ok := s.authorizeRequest(w, r, "conversation", "read", "listMessages")
	if !ok {
		return
	}
	convID := strings.TrimSpace(conversationId)
	conv, err := s.repos.Conversations.Get(r.Context(), convID)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	opts, err := parseListOpts(params.Cursor, params.Limit)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	opts.Filter = map[string]string{"conversation_id": conv.ID}

	page, err := s.repos.Messages.List(r.Context(), opts)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	items := make([]gen.Conversation, 0, len(page.Items))
	for _, msg := range page.Items {
		items = append(items, messageRecordToGenItem(msg, conv.BotID))
	}
	httpx.WriteNextLink(w, r, page.NextCursor)

	var resp gen.ListMessages200JSONResponse
	resp.Body.Items = items
	if page.NextCursor != "" {
		next := page.NextCursor
		resp.Body.NextCursor = &next
	}
	s.logEvent(r.Context(), slog.LevelInfo, ident.AccountID, conv.BotID, "", "ok", "listMessages", http.StatusOK)
	_ = resp.VisitListMessagesResponse(w)
}

// SendMessage implements POST /api/v1/conversations/{conversationId}/messages.
// It persists the user message and queued run in SQLite, appends a
// message.created event, enqueues the run on the per-conversation run queue,
// and returns the conversation along with X-Hugo-Run-Id and X-Hugo-Message-Id.
func (s *Server) SendMessage(w http.ResponseWriter, r *http.Request, conversationId string, _ gen.SendMessageParams) {
	ident, ok := s.authorizeRequest(w, r, "conversation", "write", "sendMessage")
	if !ok {
		return
	}
	var body gen.SendMessageJSONRequestBody
	if !decodeJSONBody(w, r, &body, false) {
		return
	}

	blocks, fieldErrs := parseMessageBlocks(body)
	if len(fieldErrs) > 0 {
		writeValidationError(w, r, fieldErrs)
		return
	}

	origin := "user"
	if rawOrigin, exists := body["origin"]; exists && rawOrigin != nil {
		o, okStr := rawOrigin.(string)
		o = strings.TrimSpace(o)
		if !okStr {
			writeValidationError(w, r, []httpx.FieldError{{Field: "/origin", Message: "origin must be a string"}})
			return
		}
		if o != "" {
			origin = o
		}
	}

	parentRun := ""
	if rawParent, exists := body["parent_run"]; exists && rawParent != nil {
		p, okStr := rawParent.(string)
		if !okStr {
			writeValidationError(w, r, []httpx.FieldError{{Field: "/parent_run", Message: "parent_run must be a string"}})
			return
		}
		parentRun = strings.TrimSpace(p)
	}

	ctx := r.Context()
	convID := strings.TrimSpace(conversationId)
	conv, err := s.repos.Conversations.Get(ctx, convID)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	if strings.TrimSpace(conv.BotID) == "" {
		writeValidationError(w, r, []httpx.FieldError{{Field: "/conversation_id", Message: "conversation has no assigned bot"}})
		return
	}

	bot, err := s.repos.Bots.Get(ctx, conv.BotID)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	if s.queue == nil {
		s.logEvent(ctx, slog.LevelError, ident.AccountID, bot.ID, "", "queue_unavailable", "sendMessage", http.StatusServiceUnavailable)
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("run queue is not configured"))
		return
	}

	blocksBytes, err := json.Marshal(blocks)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	now := s.clock.Now().UTC()
	userMsgID := newULID(s.clock)
	runID := newULID(s.clock)

	var fence int64
	if s.events != nil {
		if f, fErr := s.events.CurrentFence(ctx, bot.ID); fErr == nil {
			fence = f
		}
	}

	userMsg := app.MessageRecord{
		ID:             userMsgID,
		AccountID:      ident.AccountID,
		ConversationID: conv.ID,
		Role:           "user",
		BlocksJSON:     string(blocksBytes),
		RunID:          runID,
		CreatedAt:      now,
	}
	runRec := app.RunRecord{
		ID:             runID,
		AccountID:      ident.AccountID,
		BotID:          bot.ID,
		ConversationID: conv.ID,
		Origin:         origin,
		ParentRun:      parentRun,
		Status:         string(loop.StatusQueued),
		Fence:          fence,
		StartedAt:      now,
	}

	var history []ports.Message
	err = s.inTx(ctx, func(txCtx context.Context) error {
		if err := s.repos.Messages.Put(txCtx, userMsg); err != nil {
			return err
		}
		if err := s.repos.Runs.Put(txCtx, runRec); err != nil {
			return err
		}
		var loadErr error
		history, loadErr = s.loadConversationHistory(txCtx, conv.ID)
		return loadErr
	})
	if err != nil {
		s.logEvent(ctx, slog.LevelError, ident.AccountID, bot.ID, runID, "persist_failed", "sendMessage", http.StatusInternalServerError)
		httpx.FromError(w, r, err)
		return
	}

	if s.events != nil {
		_, err = s.events.Append(ctx, eventlog.AppendRequest{
			Event: gen.MessageCreatedEvent{
				ID:             userMsgID,
				Role:           "user",
				Blocks:         blocks,
				ConversationID: conv.ID,
				CreatedAt:      now.Format(time.RFC3339Nano),
				RunID:          runID,
			},
			BotID:          bot.ID,
			ConversationID: conv.ID,
			RunID:          runID,
			At:             now,
		})
		if err != nil {
			s.markRunFailed(ctx, ident.AccountID, runID)
			s.logEvent(ctx, slog.LevelError, ident.AccountID, bot.ID, runID, "event_append_failed", "sendMessage", http.StatusInternalServerError)
			httpx.FromError(w, r, err)
			return
		}
	}

	fenceCopy := fence
	parsedModels := parseBotModels(bot.ModelsJSON, s.defaultModelRef)
	localIdentity := interpolate.Identity{
		BotID:         bot.ID,
		Name:          strings.TrimSpace(bot.Name),
		DisplayName:   interpolate.ResolveDisplayName("", bot.Name, ""),
		AccountID:     ident.AccountID,
		PlatformName:  interpolate.DefaultPlatformName,
		CompanionName: "Local Bot Server",
		CompanionKind: "host",
		RoutingMode:   interpolate.ParseRoutingFromModelsJSON(bot.ModelsJSON, parsedModels.Main.Effort, parsedModels.Main.Model),
		Model:         parsedModels.Main.Model,
		Scenario:      "chat",
	}.WithClock(now, "").Normalized()
	runReq := &loop.Run{
		ID:             runID,
		AccountID:      ident.AccountID,
		BotID:          bot.ID,
		ConversationID: conv.ID,
		ParentRunID:    parentRun,
		Origin:         origin,
		PolicyMode:     resolvePolicyMode(bot.ApprovalMode),
		Models:         parsedModels,
		Identity:       &localIdentity,
		Soul:           bot.Instructions,
		MemoryOn:       bot.MemoryOn,
		History:        history,
		MaxSteps:       s.maxSteps,
		Fence:          &fenceCopy,
	}

	if s.hydrator != nil {
		snap, err := s.hydrator.Hydrate(ctx, runReq, hydrate.Options{ConversationID: conv.ID})
		if err != nil {
			s.markRunFailed(ctx, ident.AccountID, runID)
			httpx.FromError(w, r, err)
			return
		}
		ApplyRuntimeContext(runReq, snap, s.clock)
	}

	handle, err := s.queue.Enqueue(ctx, runReq)
	if err != nil {
		s.markRunFailed(ctx, ident.AccountID, runID)
		s.logEvent(ctx, slog.LevelError, ident.AccountID, bot.ID, runID, "enqueue_failed", "sendMessage", http.StatusServiceUnavailable)
		if errors.Is(err, loop.ErrQueueClosed) {
			httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, err)
			return
		}
		httpx.FromError(w, r, err)
		return
	}
	s.trackHandle(runID, handle)

	w.Header().Set(HeaderRunID, runID)
	w.Header().Set(HeaderMessageID, userMsgID)
	s.logEvent(ctx, slog.LevelInfo, ident.AccountID, bot.ID, runID, "run_enqueued", "sendMessage", http.StatusOK)
	_ = (gen.SendMessage200JSONResponse{Body: conversationRecordToGen(conv)}).VisitSendMessageResponse(w)
}

// StreamRunEvents implements GET /api/v1/runs/{runId}/events.
// It serves an SSE stream of EventEnvelope frames from the local event log,
// supports exact-once mid-stream resume via Last-Event-ID (or cursor query
// parameter), flushes every event immediately, emits periodic keepalives, and
// closes cleanly once a terminal run event is delivered.
func (s *Server) StreamRunEvents(w http.ResponseWriter, r *http.Request, runId string, params gen.StreamRunEventsParams) {
	ident, ok := s.authorizeRequest(w, r, "run", "read", "streamRunEvents")
	if !ok {
		return
	}
	ctx := r.Context()
	if s.events == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("event log is not configured"))
		return
	}

	id := strings.TrimSpace(runId)
	runRec, err := s.repos.Runs.Get(ctx, id)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	sinceSeq, err := parseStreamResumeSeq(r.Header.Get(HeaderLastEventID), params.Cursor)
	if err != nil {
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		return
	}

	sub, err := s.events.Subscribe(ctx, eventlog.Filter{
		BotID:          runRec.BotID,
		ConversationID: runRec.ConversationID,
		SinceSeq:       sinceSeq,
	})
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	defer func() { _ = sub.Close() }()

	// Inspect persisted events after subscribing so we never hang when resuming
	// at or after an already-committed terminal event (or on an orphaned
	// terminal run row with no terminal event in the log).
	termSeq, foundTerm, err := s.findTerminalRunEventSeq(ctx, runRec)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	rc := http.NewResponseController(w)
	flush := func() {
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
			return
		}
		_ = rc.Flush()
	}

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flush()

	if foundTerm && termSeq <= sinceSeq {
		s.logEvent(ctx, slog.LevelInfo, ident.AccountID, runRec.BotID, runRec.ID, "stream_already_terminal", "streamRunEvents", http.StatusOK)
		return
	}

	if !foundTerm && s.isRunTerminalAndInactive(ctx, runRec.ID) {
		pending, listErr := s.listRunEventsAfter(ctx, runRec, sinceSeq)
		if listErr == nil {
			for _, env := range pending {
				if !writeSSEEnvelope(w, env) {
					return
				}
				flush()
				if isTerminalRunEvent(env.Type) {
					break
				}
			}
		}
		s.logEvent(ctx, slog.LevelInfo, ident.AccountID, runRec.BotID, runRec.ID, "stream_terminal_replay", "streamRunEvents", http.StatusOK)
		return
	}

	heartbeat := time.NewTicker(s.heartbeatInterval)
	defer heartbeat.Stop()

	for {
		select {
		case <-ctx.Done():
			s.logEvent(context.WithoutCancel(ctx), slog.LevelInfo, ident.AccountID, runRec.BotID, runRec.ID, "stream_client_closed", "streamRunEvents", http.StatusOK)
			return
		case env, open := <-sub.Events():
			if !open {
				outcome := "stream_closed"
				if sub.Err() != nil {
					outcome = "stream_subscription_error"
				}
				s.logEvent(context.WithoutCancel(ctx), slog.LevelInfo, ident.AccountID, runRec.BotID, runRec.ID, outcome, "streamRunEvents", http.StatusOK)
				return
			}
			if env.RunID != runRec.ID {
				continue
			}
			if !writeSSEEnvelope(w, env) {
				return
			}
			flush()
			if isTerminalRunEvent(env.Type) {
				s.logEvent(context.WithoutCancel(ctx), slog.LevelInfo, ident.AccountID, runRec.BotID, runRec.ID, "stream_completed", "streamRunEvents", http.StatusOK)
				return
			}
		case <-heartbeat.C:
			if _, wErr := fmt.Fprint(w, ": keepalive\n\n"); wErr != nil {
				return
			}
			flush()
		}
	}
}

func writeSSEEnvelope(w http.ResponseWriter, env gen.EventEnvelope) bool {
	payload, err := json.Marshal(env)
	if err != nil {
		return false
	}
	if _, err := fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", env.Seq, env.Type, payload); err != nil {
		return false
	}
	return true
}

func parseStreamResumeSeq(lastEventID string, cursor *gen.Cursor) (int64, error) {
	raw := strings.TrimSpace(lastEventID)
	if raw == "" && cursor != nil {
		raw = strings.TrimSpace(*cursor)
	}
	if raw == "" {
		return 0, nil
	}
	seq, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || seq < 0 {
		return 0, fmt.Errorf("%w: Last-Event-ID must be a non-negative integer", ports.ErrInvalidInput)
	}
	return seq, nil
}

func isTerminalRunEvent(eventType string) bool {
	switch eventType {
	case string(gen.EventTypeRunFinished),
		string(gen.EventTypeRunFailed),
		string(gen.EventTypeRunCancelled),
		string(gen.EventTypeRunInterrupted):
		return true
	default:
		return false
	}
}

func (s *Server) findTerminalRunEventSeq(ctx context.Context, runRec app.RunRecord) (int64, bool, error) {
	var after int64
	for {
		batch, err := s.events.ListAfter(ctx, eventlog.ListFilter{
			BotID:          runRec.BotID,
			ConversationID: runRec.ConversationID,
			SinceSeq:       after,
			Limit:          eventlog.DefaultBatchCount,
		})
		if err != nil {
			return 0, false, err
		}
		if len(batch) == 0 {
			return 0, false, nil
		}
		for _, env := range batch {
			if env.RunID == runRec.ID && isTerminalRunEvent(env.Type) {
				return env.Seq, true, nil
			}
			after = env.Seq
		}
		if len(batch) < eventlog.DefaultBatchCount {
			return 0, false, nil
		}
	}
}

func (s *Server) listRunEventsAfter(ctx context.Context, runRec app.RunRecord, sinceSeq int64) ([]gen.EventEnvelope, error) {
	var (
		out   []gen.EventEnvelope
		after = sinceSeq
	)
	for {
		batch, err := s.events.ListAfter(ctx, eventlog.ListFilter{
			BotID:          runRec.BotID,
			ConversationID: runRec.ConversationID,
			SinceSeq:       after,
			Limit:          eventlog.DefaultBatchCount,
		})
		if err != nil {
			return nil, err
		}
		if len(batch) == 0 {
			return out, nil
		}
		for _, env := range batch {
			if env.RunID == runRec.ID {
				out = append(out, env)
			}
			after = env.Seq
		}
		if len(batch) < eventlog.DefaultBatchCount {
			return out, nil
		}
	}
}

func (s *Server) isRunTerminalAndInactive(ctx context.Context, runID string) bool {
	if s.queue != nil {
		if st, ok := s.queue.Status(runID); ok && !st.IsTerminal() {
			return false
		}
	}
	rec, err := s.repos.Runs.Get(ctx, runID)
	if err != nil {
		return false
	}
	return loop.RunStatus(rec.Status).IsTerminal()
}

// runLifecycleEventSink mirrors run status transitions and assistant messages
// into SQLite BEFORE publishing lifecycle events to the event log fan-out hub,
// ensuring clients observing a terminal SSE frame immediately see finalized
// state on subsequent GetRun and ListMessages calls.
type runLifecycleEventSink struct {
	server *Server
	inner  loop.EventSink
}

func (l *runLifecycleEventSink) Append(ctx context.Context, req eventlog.AppendRequest) (gen.EventEnvelope, error) {
	accountID, _ := ports.AccountFromContext(ctx)
	if accountID != "" {
		l.mirrorEventBeforePublish(ctx, accountID, req)
	}
	return l.inner.Append(ctx, req)
}

func (l *runLifecycleEventSink) mirrorEventBeforePublish(ctx context.Context, accountID string, req eventlog.AppendRequest) {
	now := req.At
	if now.IsZero() {
		now = l.server.clock.Now().UTC()
	}
	switch ev := req.Event.(type) {
	case gen.RunStartedEvent:
		runID := firstNonEmpty(ev.RunID, req.RunID)
		if runID != "" {
			l.server.updateRunTransition(ctx, accountID, runID, loop.StatusRunning, nil, nil)
		}
	case *gen.RunStartedEvent:
		if ev != nil {
			runID := firstNonEmpty(ev.RunID, req.RunID)
			if runID != "" {
				l.server.updateRunTransition(ctx, accountID, runID, loop.StatusRunning, nil, nil)
			}
		}
	case gen.MessageCreatedEvent:
		l.persistEventMessage(ctx, accountID, req, ev, now)
	case *gen.MessageCreatedEvent:
		if ev != nil {
			l.persistEventMessage(ctx, accountID, req, *ev, now)
		}
	case gen.RunFinishedEvent:
		runID := firstNonEmpty(ev.RunID, req.RunID)
		if runID != "" {
			ended := parseEventTimeOr(ev.EndedAt, now)
			u := eventUsageToPorts(&ev.Usage)
			l.server.updateRunTransition(ctx, accountID, runID, loop.StatusDone, u, &ended)
		}
	case *gen.RunFinishedEvent:
		if ev != nil {
			runID := firstNonEmpty(ev.RunID, req.RunID)
			if runID != "" {
				ended := parseEventTimeOr(ev.EndedAt, now)
				u := eventUsageToPorts(&ev.Usage)
				l.server.updateRunTransition(ctx, accountID, runID, loop.StatusDone, u, &ended)
			}
		}
	case gen.RunFailedEvent:
		runID := firstNonEmpty(ev.RunID, req.RunID)
		if runID != "" {
			ended := parseEventTimeOr(ev.EndedAt, now)
			l.server.updateRunTransition(ctx, accountID, runID, loop.StatusFailed, eventUsageToPorts(ev.Usage), &ended)
		}
	case *gen.RunFailedEvent:
		if ev != nil {
			runID := firstNonEmpty(ev.RunID, req.RunID)
			if runID != "" {
				ended := parseEventTimeOr(ev.EndedAt, now)
				l.server.updateRunTransition(ctx, accountID, runID, loop.StatusFailed, eventUsageToPorts(ev.Usage), &ended)
			}
		}
	case gen.RunCancelledEvent:
		runID := firstNonEmpty(ev.RunID, req.RunID)
		if runID != "" {
			ended := parseEventTimeOr(ev.EndedAt, now)
			l.server.updateRunTransition(ctx, accountID, runID, loop.StatusCancelled, eventUsageToPorts(ev.Usage), &ended)
		}
	case *gen.RunCancelledEvent:
		if ev != nil {
			runID := firstNonEmpty(ev.RunID, req.RunID)
			if runID != "" {
				ended := parseEventTimeOr(ev.EndedAt, now)
				l.server.updateRunTransition(ctx, accountID, runID, loop.StatusCancelled, eventUsageToPorts(ev.Usage), &ended)
			}
		}
	case gen.RunInterruptedEvent:
		runID := firstNonEmpty(ev.RunID, req.RunID)
		if runID != "" {
			ended := parseEventTimeOr(ev.EndedAt, now)
			l.server.updateRunTransition(ctx, accountID, runID, loop.StatusInterrupted, eventUsageToPorts(ev.Usage), &ended)
		}
	case *gen.RunInterruptedEvent:
		if ev != nil {
			runID := firstNonEmpty(ev.RunID, req.RunID)
			if runID != "" {
				ended := parseEventTimeOr(ev.EndedAt, now)
				l.server.updateRunTransition(ctx, accountID, runID, loop.StatusInterrupted, eventUsageToPorts(ev.Usage), &ended)
			}
		}
	}
}

func (l *runLifecycleEventSink) persistEventMessage(ctx context.Context, accountID string, req eventlog.AppendRequest, ev gen.MessageCreatedEvent, fallback time.Time) {
	if !strings.EqualFold(ev.Role, "assistant") {
		return
	}
	convID := firstNonEmpty(ev.ConversationID, req.ConversationID)
	runID := firstNonEmpty(ev.RunID, req.RunID)
	msgID := strings.TrimSpace(ev.ID)
	if convID == "" || msgID == "" {
		return
	}
	blocksJSON, err := json.Marshal(ev.Blocks)
	if err != nil {
		return
	}
	persistCtx, cancel := context.WithTimeout(ports.WithAccount(context.WithoutCancel(ctx), accountID), defaultPersistTimeout)
	defer cancel()
	_ = l.server.repos.Messages.Put(persistCtx, app.MessageRecord{
		ID:             msgID,
		AccountID:      accountID,
		ConversationID: convID,
		Role:           "assistant",
		BlocksJSON:     string(blocksJSON),
		RunID:          runID,
		CreatedAt:      parseEventTimeOr(ev.CreatedAt, fallback),
	})
}

func eventUsageToPorts(u *gen.EventRunUsage) *ports.TokenUsage {
	if u == nil {
		return nil
	}
	tu := ports.TokenUsage{
		InputTokens:  int(u.InputTokens),
		OutputTokens: int(u.OutputTokens),
		TotalTokens:  int(u.InputTokens + u.OutputTokens),
	}
	if u.CacheReadTokens != nil {
		tu.CacheReadTokens = int(*u.CacheReadTokens)
	}
	if u.CacheWriteTokens != nil {
		tu.CacheWriteTokens = int(*u.CacheWriteTokens)
	}
	if tu.InputTokens == 0 && tu.OutputTokens == 0 && tu.TotalTokens == 0 {
		return nil
	}
	return &tu
}

func parseEventTimeOr(raw string, fallback time.Time) time.Time {
	if s := strings.TrimSpace(raw); s != "" {
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return t.UTC()
		}
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			return t.UTC()
		}
	}
	return fallback.UTC()
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// persistingExecutor wraps a loop.Executor to keep SQLite runs and assistant
// messages synchronized with every run lifecycle transition.
type persistingExecutor struct {
	server *Server
	inner  loop.Executor
}

func (e *persistingExecutor) Execute(ctx context.Context, run *loop.Run) (*loop.RunResult, error) {
	e.server.updateRunTransition(ctx, run.AccountID, run.ID, loop.StatusRunning, nil, nil)

	res, err := e.inner.Execute(ctx, run)

	finalStatus := deriveRunStatus(res, err)
	var usage *ports.TokenUsage
	if res != nil && (res.Usage.InputTokens != 0 || res.Usage.OutputTokens != 0 || res.Usage.TotalTokens != 0) {
		u := res.Usage
		usage = &u
	}
	var endedAt *time.Time
	if finalStatus.IsTerminal() {
		now := e.server.clock.Now().UTC()
		endedAt = &now
	}

	if res != nil && res.FinalMessage != nil && finalStatus == loop.StatusDone {
		e.server.persistAssistantMessageIfAbsent(ctx, run, res.FinalMessage)
	}
	e.server.updateRunTransition(ctx, run.AccountID, run.ID, finalStatus, usage, endedAt)
	e.server.untrackHandle(run.ID)

	return res, err
}

func (s *Server) updateRunTransition(ctx context.Context, accountID, runID string, status loop.RunStatus, usage *ports.TokenUsage, endedAt *time.Time) {
	persistCtx, cancel := context.WithTimeout(ports.WithAccount(context.WithoutCancel(ctx), accountID), defaultPersistTimeout)
	defer cancel()

	rec, err := s.repos.Runs.Get(persistCtx, runID)
	if err != nil {
		return
	}
	// Never roll back a run that has already reached a terminal state.
	if loop.RunStatus(rec.Status).IsTerminal() && !status.IsTerminal() {
		return
	}
	rec.Status = string(status)
	if usage != nil {
		if b, mErr := json.Marshal(usage); mErr == nil {
			rec.UsageJSON = string(b)
		}
	}
	if endedAt != nil && rec.EndedAt == nil {
		t := endedAt.UTC()
		rec.EndedAt = &t
	}
	_ = s.repos.Runs.Put(persistCtx, rec)
}

func (s *Server) persistAssistantMessageIfAbsent(ctx context.Context, run *loop.Run, finalMsg *ports.Message) {
	if finalMsg == nil {
		return
	}
	persistCtx, cancel := context.WithTimeout(ports.WithAccount(context.WithoutCancel(ctx), run.AccountID), defaultPersistTimeout)
	defer cancel()

	// Skip fallback insert if runLifecycleEventSink already persisted an
	// assistant message for this run.
	page, err := s.repos.Messages.List(persistCtx, ports.ListOpts{
		Limit:  httpx.MaxLimit,
		Filter: map[string]string{"conversation_id": run.ConversationID},
	})
	if err == nil {
		for _, m := range page.Items {
			if m.RunID == run.ID && strings.EqualFold(m.Role, "assistant") {
				return
			}
		}
	}

	blocks := make([]gen.EventMessageBlock, 0, len(finalMsg.Blocks))
	for _, b := range finalMsg.Blocks {
		kind := string(b.Kind)
		if kind == "" {
			kind = "text"
		}
		blocks = append(blocks, gen.EventMessageBlock{
			Kind:     kind,
			Text:     b.Text,
			MIMEType: b.MediaType,
			Ref:      b.URL,
		})
	}
	if len(blocks) == 0 {
		return
	}
	blocksJSON, err := json.Marshal(blocks)
	if err != nil {
		return
	}

	_ = s.repos.Messages.Put(persistCtx, app.MessageRecord{
		ID:             newULID(s.clock),
		AccountID:      run.AccountID,
		ConversationID: run.ConversationID,
		Role:           "assistant",
		BlocksJSON:     string(blocksJSON),
		RunID:          run.ID,
		CreatedAt:      s.clock.Now().UTC(),
	})
}

func (s *Server) markRunFailed(ctx context.Context, accountID, runID string) {
	now := s.clock.Now().UTC()
	s.updateRunTransition(ctx, accountID, runID, loop.StatusFailed, nil, &now)
}

func (s *Server) loadConversationHistory(ctx context.Context, conversationID string) ([]ports.Message, error) {
	var (
		history []ports.Message
		cursor  string
	)
	for {
		page, err := s.repos.Messages.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  httpx.MaxLimit,
			Filter: map[string]string{"conversation_id": conversationID},
		})
		if err != nil {
			return nil, err
		}
		for _, rec := range page.Items {
			history = append(history, messageRecordToPortsMessage(rec))
		}
		if page.NextCursor == "" {
			return history, nil
		}
		cursor = page.NextCursor
	}
}

func messageRecordToPortsMessage(rec app.MessageRecord) ports.Message {
	role := ports.RoleUser
	switch strings.ToLower(strings.TrimSpace(rec.Role)) {
	case "assistant":
		role = ports.RoleAssistant
	case "tool":
		role = ports.RoleTool
	case "system":
		role = ports.RoleSystem
	}

	var evBlocks []gen.EventMessageBlock
	_ = json.Unmarshal([]byte(rec.BlocksJSON), &evBlocks)

	blocks := make([]ports.ContentBlock, 0, len(evBlocks))
	for _, b := range evBlocks {
		kind := ports.BlockKind(strings.TrimSpace(b.Kind))
		if kind == "" {
			kind = ports.BlockKindText
		}
		blocks = append(blocks, ports.ContentBlock{
			Kind:      kind,
			Text:      b.Text,
			MediaType: b.MIMEType,
			URL:       b.Ref,
		})
	}
	return ports.Message{
		Role:   role,
		Blocks: blocks,
	}
}

func messageRecordToGenItem(rec app.MessageRecord, botID string) gen.Conversation {
	id := rec.ID
	role := rec.Role
	parentID := rec.ConversationID
	item := gen.Conversation{
		Id:       &id,
		Kind:     &role,
		ParentId: &parentID,
	}
	if botID != "" {
		b := botID
		item.BotId = &b
	}
	if preview := firstTextBlock(rec.BlocksJSON); preview != "" {
		item.Title = &preview
	}
	if !rec.CreatedAt.IsZero() {
		created := rec.CreatedAt.UTC()
		item.CreatedAt = &created
	}
	return item
}

func firstTextBlock(blocksJSON string) string {
	var blocks []gen.EventMessageBlock
	if err := json.Unmarshal([]byte(blocksJSON), &blocks); err != nil {
		return ""
	}
	for _, b := range blocks {
		if b.Text != "" {
			return b.Text
		}
	}
	return ""
}

func parseMessageBlocks(body map[string]any) ([]gen.EventMessageBlock, []httpx.FieldError) {
	if rawBlocks, exists := body["blocks"]; exists && rawBlocks != nil {
		arr, ok := rawBlocks.([]any)
		if !ok {
			return nil, []httpx.FieldError{{Field: "/blocks", Message: "blocks must be an array"}}
		}
		var (
			out       = make([]gen.EventMessageBlock, 0, len(arr))
			fieldErrs []httpx.FieldError
		)
		for i, elem := range arr {
			m, ok := elem.(map[string]any)
			if !ok {
				fieldErrs = append(fieldErrs, httpx.FieldError{Field: fmt.Sprintf("/blocks/%d", i), Message: "block must be an object"})
				continue
			}
			kind, _ := m["kind"].(string)
			text, _ := m["text"].(string)
			mime, _ := m["mime_type"].(string)
			ref, _ := m["ref"].(string)
			kind = strings.TrimSpace(kind)
			if kind == "" && text != "" {
				kind = "text"
			}
			if kind == "" {
				fieldErrs = append(fieldErrs, httpx.FieldError{Field: fmt.Sprintf("/blocks/%d/kind", i), Message: "block kind is required"})
				continue
			}
			out = append(out, gen.EventMessageBlock{
				Kind:     kind,
				Text:     text,
				MIMEType: strings.TrimSpace(mime),
				Ref:      strings.TrimSpace(ref),
			})
		}
		if len(fieldErrs) > 0 {
			return nil, fieldErrs
		}
		if len(out) > 0 {
			return out, nil
		}
	}

	for _, key := range []string{"content", "text"} {
		if raw, exists := body[key]; exists && raw != nil {
			text, ok := raw.(string)
			if !ok {
				return nil, []httpx.FieldError{{Field: "/" + key, Message: key + " must be a string"}}
			}
			if strings.TrimSpace(text) != "" {
				return []gen.EventMessageBlock{{Kind: "text", Text: text}}, nil
			}
		}
	}

	return nil, []httpx.FieldError{{Field: "/content", Message: "message content or non-empty blocks is required"}}
}

func parseBotModels(modelsJSON string, fallback registry.ModelRef) registry.ModelRoles {
	var roles registry.ModelRoles
	if strings.TrimSpace(modelsJSON) != "" {
		_ = json.Unmarshal([]byte(modelsJSON), &roles)
		if strings.TrimSpace(roles.Main.Engine) == "" || strings.TrimSpace(roles.Main.Model) == "" {
			var legacy struct {
				Default registry.ModelRef `json:"default"`
			}
			if err := json.Unmarshal([]byte(modelsJSON), &legacy); err == nil {
				if strings.TrimSpace(legacy.Default.Engine) != "" && strings.TrimSpace(legacy.Default.Model) != "" {
					roles.Main = legacy.Default
				}
			}
		}
	}
	if strings.TrimSpace(roles.Main.Engine) == "" || strings.TrimSpace(roles.Main.Model) == "" {
		roles.Main = fallback
	}
	return roles
}

func resolvePolicyMode(approvalMode string) ports.PolicyMode {
	switch strings.ToLower(strings.TrimSpace(approvalMode)) {
	case "safe", "ask", "ask_all":
		return ports.PolicyModeAsk
	case "full", "full_auto":
		return ports.PolicyModeFull
	default:
		return ports.PolicyModeAuto
	}
}

func deriveRunStatus(res *loop.RunResult, err error) loop.RunStatus {
	if res != nil && res.Status != "" {
		return res.Status
	}
	if errors.Is(err, loop.ErrRunCancelled) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return loop.StatusCancelled
	}
	if err != nil {
		return loop.StatusFailed
	}
	return loop.StatusDone
}

func (s *Server) trackHandle(runID string, h *loop.RunHandle) {
	if h == nil || runID == "" {
		return
	}
	s.handlesMu.Lock()
	s.handles[runID] = h
	s.handlesMu.Unlock()
}

func (s *Server) lookupHandle(runID string) *loop.RunHandle {
	s.handlesMu.Lock()
	defer s.handlesMu.Unlock()
	return s.handles[runID]
}

func (s *Server) untrackHandle(runID string) {
	s.handlesMu.Lock()
	delete(s.handles, runID)
	s.handlesMu.Unlock()
}

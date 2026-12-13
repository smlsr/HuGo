// Package offline implements cloud offline-request classification, durable
// command queueing (202 queued) on tunnel forward fallback, and late-delivery
// notifications (message.delivered bus event + push notification) when a
// reconnected bot drains queued commands (DOMAIN-FLOWS.md F4, ticket API-OFFLINE).
package offline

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
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/sync/commands"
	"github.com/hugo-ai/hugo/internal/tunnel/forward"
	"github.com/hugo-ai/hugo/internal/tunnel/hub"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured log event emitted by API-OFFLINE.
	LogEvent = "api.api_offline"

	// RepoNameQueue is the App.Repos registry key for *Queue.
	RepoNameQueue = "cloud.offline.queue"

	// RepoNameNotifier is the App.Repos registry key for *Notifier.
	RepoNameNotifier = "cloud.offline.notifier"

	// RepoNamePushSender is the optional App.Repos key for a ports.Push adapter.
	RepoNamePushSender = "push.sender"

	// Response headers stamped on 202 Accepted queued responses.
	HeaderQueued      = "X-Hugo-Queued"
	HeaderCommandCSeq = "X-Hugo-Command-CSeq"
	HeaderCommandID   = "X-Hugo-Command-Id"

	// Canonical command types enqueued when a bot is offline (DOMAIN-FLOWS F4).
	CommandSendMessage        = "message.send"
	CommandSendChannelMessage = "channel.message.send"
	CommandApprovalAnswer     = "approval.answer"
	CommandRunCancel          = "run.cancel"
	CommandConfigWrite        = "config.write"
	CommandPolicyPut          = "policy.put"
	CommandBotConfigWrite     = "bot.config.write"
	CommandChannelConfigWrite = "channel.config.write"
	CommandRoutineConfigWrite = "routine.config.write"
	CommandSkillConfigWrite   = "skill.config.write"
	CommandMCPConfigWrite     = "mcp.config.write"
	CommandPluginConfigWrite  = "plugin.config.write"
	CommandMemoryConfigWrite  = "memory.config.write"
	CommandCredentialWrite    = "credential.config.write"
	CommandPushTokenWrite     = "push.token.write"
	CommandAccountConfigWrite = "account.config.write"

	// DefaultMaxBodyBytes caps buffered request bodies queued as commands
	// (matching the 16 MiB tunnel and sync-stream budget in DESIGN §6).
	DefaultMaxBodyBytes int64 = hub.DefaultMaxBodyBytes

	// DefaultIdempotencyTTL controls how long queued 202 responses remain
	// replayable for matching Idempotency-Key retries.
	DefaultIdempotencyTTL = httpx.DefaultIdempotencyTTL

	maxInMemoryIdempotencyEntries = 4096
)

var (
	// ErrNotQueueable indicates an operation requires a live tunnel and cannot
	// be enqueued while the bot is offline (maps to 503 bot_offline).
	ErrNotQueueable = errors.New("offline: operation is not queueable")

	// ErrQueueUnavailable indicates no ports.Commands backend is available to
	// enqueue an offline command.
	ErrQueueUnavailable = errors.New("offline: command queue unavailable")
)

// OperationKind groups cloud API operations by F4 offline-handling class.
type OperationKind string

const (
	// KindSendMessage covers conversation and channel message sends.
	KindSendMessage OperationKind = "send_message"

	// KindAnswerApproval covers human answers to pending approval cards.
	KindAnswerApproval OperationKind = "answer_approval"

	// KindConfigWrite covers bot/routine/skill/MCP/plugin/memory/policy/account config writes.
	KindConfigWrite OperationKind = "config_write"

	// KindLive covers non-queueable live interactive operations (terminal, screen,
	// live streams, teach, MCP/skill/policy live test) that return 503 bot_offline.
	KindLive OperationKind = "live"
)

// Operation describes offline queueing semantics for one OpenAPI operation.
type Operation struct {
	ID            string
	Method        string
	PathPattern   string
	Kind          OperationKind
	OpClass       string
	CommandType   string
	Queueable     bool
	NotifyOnDrain bool
}

// QueuedCommandPayload is the JSON payload persisted in the per-device command
// log when a queueable HTTP operation falls back to offline queueing.
// Authorization headers, cookies, tokens, and secrets are never included.
type QueuedCommandPayload struct {
	OperationID    string          `json:"operation_id"`
	Kind           OperationKind   `json:"kind"`
	Method         string          `json:"method"`
	Path           string          `json:"path"`
	Query          string          `json:"query,omitempty"`
	BotID          string          `json:"bot_id,omitempty"`
	ConversationID string          `json:"conversation_id,omitempty"`
	ChannelID      string          `json:"channel_id,omitempty"`
	ApprovalID     string          `json:"approval_id,omitempty"`
	RunID          string          `json:"run_id,omitempty"`
	Actor          string          `json:"actor,omitempty"`
	UserID         string          `json:"user_id,omitempty"`
	IdempotencyKey string          `json:"idempotency_key,omitempty"`
	QueuedAt       time.Time       `json:"queued_at"`
	Body           json.RawMessage `json:"body,omitempty"`
}

// TargetLookup resolves the target (botID, deviceID) for an HTTP request.
// Returning a non-empty deviceID targets that device directly; otherwise a
// non-empty botID is resolved via forward.TargetResolver.
type TargetLookup func(ctx context.Context, r *http.Request, op Operation) (botID, deviceID string, err error)

type operationContextKey struct{}

// WithOperation attaches an Operation classification to ctx.
func WithOperation(ctx context.Context, op Operation) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, operationContextKey{}, op)
}

// OperationFromContext extracts an explicitly attached Operation from ctx.
func OperationFromContext(ctx context.Context) (Operation, bool) {
	if ctx == nil {
		return Operation{}, false
	}
	op, ok := ctx.Value(operationContextKey{}).(Operation)
	return op, ok
}

// MarkQueueable returns a Chi middleware that attaches op to the request
// context so downstream forwarding middleware applies op's offline policy.
func MarkQueueable(op Operation) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if next != nil {
				next.ServeHTTP(w, r.WithContext(WithOperation(r.Context(), op)))
			}
		})
	}
}

// MarkOperation returns a Chi middleware that attaches the registered Operation
// for operationID to the request context. Unrecognized operationIDs are marked
// fail-closed as non-queueable live operations.
func MarkOperation(operationID string) func(http.Handler) http.Handler {
	op, ok := LookupOperation(operationID)
	if !ok {
		op = Operation{
			ID:        strings.TrimSpace(operationID),
			Kind:      KindLive,
			OpClass:   forward.OpClassLive,
			Queueable: false,
		}
	}
	return MarkQueueable(op)
}

// operationRegistry defines the canonical F4 offline queueing table across
// send-message, answer-approval, config-write, and non-queueable live routes.
var operationRegistry = []Operation{
	// --- Queueable: Send message ---
	{
		ID:            "sendMessage",
		Method:        http.MethodPost,
		PathPattern:   "/api/v1/conversations/{conversationId}/messages",
		Kind:          KindSendMessage,
		OpClass:       forward.OpClassMessage,
		CommandType:   CommandSendMessage,
		Queueable:     true,
		NotifyOnDrain: true,
	},
	{
		ID:            "sendChannelMessage",
		Method:        http.MethodPost,
		PathPattern:   "/api/v1/channels/{channelId}/messages",
		Kind:          KindSendMessage,
		OpClass:       forward.OpClassMessage,
		CommandType:   CommandSendChannelMessage,
		Queueable:     true,
		NotifyOnDrain: true,
	},

	// --- Queueable: Answer approval ---
	{
		ID:          "answerApproval",
		Method:      http.MethodPost,
		PathPattern: "/api/v1/approvals/{approvalId}/answer",
		Kind:        KindAnswerApproval,
		OpClass:     forward.OpClassApproval,
		CommandType: CommandApprovalAnswer,
		Queueable:   true,
	},

	// --- Queueable: Run cancellation ---
	{
		ID:          "cancelRun",
		Method:      http.MethodPost,
		PathPattern: "/api/v1/runs/{runId}/cancel",
		Kind:        KindConfigWrite,
		OpClass:     forward.OpClassRPC,
		CommandType: CommandRunCancel,
		Queueable:   true,
	},

	// --- Queueable: Config writes (bots, channels, routines, skills, MCP, plugins, memory, policies, credentials, push, accounts) ---
	{ID: "createBot", Method: http.MethodPost, PathPattern: "/api/v1/bots", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandBotConfigWrite, Queueable: true},
	{ID: "importBot", Method: http.MethodPost, PathPattern: "/api/v1/bots/import", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandBotConfigWrite, Queueable: true},
	{ID: "updateBot", Method: http.MethodPatch, PathPattern: "/api/v1/bots/{botId}", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandBotConfigWrite, Queueable: true},
	{ID: "deleteBot", Method: http.MethodDelete, PathPattern: "/api/v1/bots/{botId}", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandBotConfigWrite, Queueable: true},
	{ID: "putBotInstructions", Method: http.MethodPut, PathPattern: "/api/v1/bots/{botId}/instructions", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandBotConfigWrite, Queueable: true},
	{ID: "putBotGrants", Method: http.MethodPut, PathPattern: "/api/v1/bots/{botId}/grants", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandBotConfigWrite, Queueable: true},
	{ID: "setBotPlacement", Method: http.MethodPut, PathPattern: "/api/v1/bots/{botId}/placement", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandBotConfigWrite, Queueable: true},

	{ID: "createChannel", Method: http.MethodPost, PathPattern: "/api/v1/channels", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandChannelConfigWrite, Queueable: true},
	{ID: "updateChannel", Method: http.MethodPatch, PathPattern: "/api/v1/channels/{channelId}", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandChannelConfigWrite, Queueable: true},
	{ID: "putChannelMembers", Method: http.MethodPut, PathPattern: "/api/v1/channels/{channelId}/members", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandChannelConfigWrite, Queueable: true},

	{ID: "createRoutine", Method: http.MethodPost, PathPattern: "/api/v1/bots/{botId}/routines", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandRoutineConfigWrite, Queueable: true},
	{ID: "updateRoutine", Method: http.MethodPatch, PathPattern: "/api/v1/routines/{routineId}", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandRoutineConfigWrite, Queueable: true},
	{ID: "deleteRoutine", Method: http.MethodDelete, PathPattern: "/api/v1/routines/{routineId}", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandRoutineConfigWrite, Queueable: true},
	{ID: "runRoutineNow", Method: http.MethodPost, PathPattern: "/api/v1/routines/{routineId}/run", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandRoutineConfigWrite, Queueable: true},

	{ID: "createSkill", Method: http.MethodPost, PathPattern: "/api/v1/skills", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandSkillConfigWrite, Queueable: true},
	{ID: "importSkill", Method: http.MethodPost, PathPattern: "/api/v1/skills/import", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandSkillConfigWrite, Queueable: true},
	{ID: "putSkill", Method: http.MethodPut, PathPattern: "/api/v1/skills/{skillId}", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandSkillConfigWrite, Queueable: true},
	{ID: "deleteSkill", Method: http.MethodDelete, PathPattern: "/api/v1/skills/{skillId}", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandSkillConfigWrite, Queueable: true},
	{ID: "rollbackSkill", Method: http.MethodPost, PathPattern: "/api/v1/skills/{skillId}/rollback", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandSkillConfigWrite, Queueable: true},
	{ID: "putSkillFile", Method: http.MethodPut, PathPattern: "/api/v1/skills/{skillId}/files/content", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandSkillConfigWrite, Queueable: true},
	{ID: "deleteSkillFile", Method: http.MethodDelete, PathPattern: "/api/v1/skills/{skillId}/files/content", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandSkillConfigWrite, Queueable: true},
	{ID: "attachBotSkill", Method: http.MethodPut, PathPattern: "/api/v1/bots/{botId}/skills/{skillId}", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandSkillConfigWrite, Queueable: true},
	{ID: "detachBotSkill", Method: http.MethodDelete, PathPattern: "/api/v1/bots/{botId}/skills/{skillId}", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandSkillConfigWrite, Queueable: true},
	{ID: "approveSkillScript", Method: http.MethodPost, PathPattern: "/api/v1/skills/{skillId}/scripts/approvals", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandSkillConfigWrite, Queueable: true},
	{ID: "revokeSkillScriptApproval", Method: http.MethodDelete, PathPattern: "/api/v1/skills/{skillId}/scripts/approvals/{approvalId}", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandSkillConfigWrite, Queueable: true},

	{ID: "createMcpServer", Method: http.MethodPost, PathPattern: "/api/v1/mcp/servers", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandMCPConfigWrite, Queueable: true},
	{ID: "updateMcpServer", Method: http.MethodPatch, PathPattern: "/api/v1/mcp/servers/{serverId}", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandMCPConfigWrite, Queueable: true},
	{ID: "deleteMcpServer", Method: http.MethodDelete, PathPattern: "/api/v1/mcp/servers/{serverId}", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandMCPConfigWrite, Queueable: true},
	{ID: "putMcpToolPolicy", Method: http.MethodPut, PathPattern: "/api/v1/mcp/servers/{serverId}/tools/{tool}/policy", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandMCPConfigWrite, Queueable: true},

	{ID: "installPlugin", Method: http.MethodPost, PathPattern: "/api/v1/plugins/install", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandPluginConfigWrite, Queueable: true},
	{ID: "updatePlugin", Method: http.MethodPost, PathPattern: "/api/v1/plugins/{name}/update", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandPluginConfigWrite, Queueable: true},
	{ID: "uninstallPlugin", Method: http.MethodDelete, PathPattern: "/api/v1/plugins/{name}", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandPluginConfigWrite, Queueable: true},

	{ID: "writeMemoryFile", Method: http.MethodPut, PathPattern: "/api/v1/bots/{botId}/memory/file", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandMemoryConfigWrite, Queueable: true},
	{ID: "undoMemoryChange", Method: http.MethodPost, PathPattern: "/api/v1/bots/{botId}/memory/undo", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandMemoryConfigWrite, Queueable: true},
	{ID: "putSharedMemory", Method: http.MethodPut, PathPattern: "/api/v1/memory/shared", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandMemoryConfigWrite, Queueable: true},

	{ID: "putPolicyRules", Method: http.MethodPut, PathPattern: "/api/v1/policies", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandPolicyPut, Queueable: true},

	{ID: "createCredential", Method: http.MethodPost, PathPattern: "/api/v1/credentials", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandCredentialWrite, Queueable: true},
	{ID: "updateCredential", Method: http.MethodPatch, PathPattern: "/api/v1/credentials/{credentialId}", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandCredentialWrite, Queueable: true},
	{ID: "deleteCredential", Method: http.MethodDelete, PathPattern: "/api/v1/credentials/{credentialId}", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandCredentialWrite, Queueable: true},
	{ID: "rotateCredential", Method: http.MethodPost, PathPattern: "/api/v1/credentials/{credentialId}/rotate", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandCredentialWrite, Queueable: true},
	{ID: "putCredentialGrants", Method: http.MethodPut, PathPattern: "/api/v1/credentials/{credentialId}/grants", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandCredentialWrite, Queueable: true},

	{ID: "registerPushToken", Method: http.MethodPost, PathPattern: "/api/v1/push/tokens", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandPushTokenWrite, Queueable: true},
	{ID: "deletePushToken", Method: http.MethodDelete, PathPattern: "/api/v1/push/tokens/{tokenId}", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandPushTokenWrite, Queueable: true},

	{ID: "updateAccount", Method: http.MethodPatch, PathPattern: "/api/v1/accounts/{accountId}", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandAccountConfigWrite, Queueable: true},
	{ID: "inviteMember", Method: http.MethodPost, PathPattern: "/api/v1/accounts/{accountId}/members", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandAccountConfigWrite, Queueable: true},
	{ID: "updateMemberRole", Method: http.MethodPatch, PathPattern: "/api/v1/accounts/{accountId}/members/{userId}", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandAccountConfigWrite, Queueable: true},
	{ID: "removeMember", Method: http.MethodDelete, PathPattern: "/api/v1/accounts/{accountId}/members/{userId}", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandAccountConfigWrite, Queueable: true},

	// --- Non-queueable live operations (503 bot_offline when offline) ---
	{ID: "openComputerTerminal", Method: http.MethodGet, PathPattern: "/api/v1/computers/{computerId}/terminal", Kind: KindLive, OpClass: forward.OpClassStream, Queueable: false},
	{ID: "openComputerScreen", Method: http.MethodGet, PathPattern: "/api/v1/computers/{computerId}/screen", Kind: KindLive, OpClass: forward.OpClassStream, Queueable: false},
	{ID: "restartComputerBrowser", Method: http.MethodPost, PathPattern: "/api/v1/computers/{computerId}/restart-browser", Kind: KindLive, OpClass: forward.OpClassLive, Queueable: false},
	{ID: "listComputerFiles", Method: http.MethodGet, PathPattern: "/api/v1/computers/{computerId}/files", Kind: KindLive, OpClass: forward.OpClassLive, Queueable: false},
	{ID: "readComputerFile", Method: http.MethodGet, PathPattern: "/api/v1/computers/{computerId}/files/content", Kind: KindLive, OpClass: forward.OpClassLive, Queueable: false},
	{ID: "writeComputerFile", Method: http.MethodPut, PathPattern: "/api/v1/computers/{computerId}/files/content", Kind: KindLive, OpClass: forward.OpClassLive, Queueable: false},
	{ID: "listComputerProcesses", Method: http.MethodGet, PathPattern: "/api/v1/computers/{computerId}/processes", Kind: KindLive, OpClass: forward.OpClassLive, Queueable: false},
	{ID: "killComputerProcess", Method: http.MethodPost, PathPattern: "/api/v1/computers/{computerId}/processes/{pid}/kill", Kind: KindLive, OpClass: forward.OpClassLive, Queueable: false},
	{ID: "streamRunEvents", Method: http.MethodGet, PathPattern: "/api/v1/runs/{runId}/events", Kind: KindLive, OpClass: forward.OpClassStream, Queueable: false},
	{ID: "startTeachSession", Method: http.MethodPost, PathPattern: "/api/v1/bots/{botId}/teach/sessions", Kind: KindLive, OpClass: forward.OpClassLive, Queueable: false},
	{ID: "stopTeachSession", Method: http.MethodPost, PathPattern: "/api/v1/teach/sessions/{sessionId}/stop", Kind: KindLive, OpClass: forward.OpClassLive, Queueable: false},
	{ID: "testMcpServer", Method: http.MethodPost, PathPattern: "/api/v1/mcp/servers/{serverId}/test", Kind: KindLive, OpClass: forward.OpClassLive, Queueable: false},
	{ID: "testSkill", Method: http.MethodPost, PathPattern: "/api/v1/skills/{skillId}/test", Kind: KindLive, OpClass: forward.OpClassLive, Queueable: false},
	{ID: "testPolicyRules", Method: http.MethodPost, PathPattern: "/api/v1/policies/test", Kind: KindLive, OpClass: forward.OpClassLive, Queueable: false},
	{ID: "takeOverSignIn", Method: http.MethodPost, PathPattern: "/api/v1/sign-in-requests/{requestId}/take-over", Kind: KindLive, OpClass: forward.OpClassLive, Queueable: false},
}

type compiledOperation struct {
	op       Operation
	segments []string
}

var (
	opsByID    map[string]Operation
	opsByRoute map[string][]compiledOperation
)

func init() {
	opsByID = make(map[string]Operation, len(operationRegistry))
	opsByRoute = make(map[string][]compiledOperation)
	for _, op := range operationRegistry {
		opsByID[op.ID] = op
		method := strings.ToUpper(strings.TrimSpace(op.Method))
		opsByRoute[method] = append(opsByRoute[method], compiledOperation{
			op:       op,
			segments: splitPathSegments(op.PathPattern),
		})
	}
}

// Operations returns a deterministic sorted copy of every registered Operation.
func Operations() []Operation {
	out := make([]Operation, len(operationRegistry))
	copy(out, operationRegistry)
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// LookupOperation returns the Operation policy for an OpenAPI operationId.
func LookupOperation(operationID string) (Operation, bool) {
	op, ok := opsByID[strings.TrimSpace(operationID)]
	return op, ok
}

// IsQueueable reports whether operationID is registered as queueable when the
// target bot is offline. Unregistered operations fail closed (false).
func IsQueueable(operationID string) bool {
	op, ok := LookupOperation(operationID)
	return ok && op.Queueable
}

// ClassifyRoute resolves the offline Operation policy for an HTTP method and
// path (either an OpenAPI template path or a concrete request path).
func ClassifyRoute(method, path string) (Operation, bool) {
	method = strings.ToUpper(strings.TrimSpace(method))
	candidates := opsByRoute[method]
	if len(candidates) == 0 {
		return Operation{}, false
	}
	// Exact template match first.
	cleaned := strings.TrimSpace(path)
	for _, c := range candidates {
		if c.op.PathPattern == cleaned {
			return c.op, true
		}
	}
	// Segment match: prefer static-segment matches over parameterized matches.
	reqSegs := splitPathSegments(cleaned)
	var (
		best      Operation
		bestScore = -1
	)
	for _, c := range candidates {
		score, ok := matchPathSegments(c.segments, reqSegs)
		if ok && score > bestScore {
			best = c.op
			bestScore = score
		}
	}
	if bestScore >= 0 {
		return best, true
	}
	return Operation{}, false
}

// ClassifyRequest determines the Operation for r, preferring an explicit
// WithOperation context mark, then the active Chi route pattern, then r.URL.Path.
func ClassifyRequest(r *http.Request) (Operation, bool) {
	if r == nil {
		return Operation{}, false
	}
	if op, ok := OperationFromContext(r.Context()); ok {
		return op, true
	}
	if rctx := chi.RouteContext(r.Context()); rctx != nil {
		if pattern := strings.TrimSpace(rctx.RoutePattern()); pattern != "" {
			if op, ok := ClassifyRoute(r.Method, pattern); ok {
				return op, true
			}
		}
	}
	if r.URL != nil {
		if op, ok := ClassifyRoute(r.Method, r.URL.Path); ok {
			return op, true
		}
	}
	return Operation{}, false
}

// IsQueueableRequest reports whether r is classified as a queueable operation.
func IsQueueableRequest(r *http.Request) bool {
	op, ok := ClassifyRequest(r)
	return ok && op.Queueable
}

func splitPathSegments(path string) []string {
	trimmed := strings.Trim(strings.TrimSpace(path), "/")
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "/")
}

func matchPathSegments(patternSegs, reqSegs []string) (int, bool) {
	if len(patternSegs) != len(reqSegs) {
		return 0, false
	}
	staticMatches := 0
	for i := range patternSegs {
		p := patternSegs[i]
		if strings.HasPrefix(p, "{") && strings.HasSuffix(p, "}") {
			if strings.TrimSpace(reqSegs[i]) == "" {
				return 0, false
			}
			continue
		}
		if p != reqSegs[i] {
			return 0, false
		}
		staticMatches++
	}
	return staticMatches, true
}

func extractPathParams(pattern, path string) map[string]string {
	pSegs := splitPathSegments(pattern)
	rSegs := splitPathSegments(path)
	if len(pSegs) != len(rSegs) {
		return nil
	}
	params := make(map[string]string)
	for i := range pSegs {
		p := pSegs[i]
		if strings.HasPrefix(p, "{") && strings.HasSuffix(p, "}") {
			name := strings.TrimSuffix(strings.TrimPrefix(p, "{"), "}")
			if name != "" {
				params[name] = rSegs[i]
			}
		}
	}
	return params
}

// QueueConfig configures the cloud offline-queueing controller.
type QueueConfig struct {
	// Forwarder forwards requests over active tunnel sessions and invokes our
	// QueueHook on offline queueable operations.
	Forwarder *forward.Forwarder

	// Commands enqueues durable per-device commands when a bot is offline.
	Commands ports.Commands

	// CommandsLookup optionally resolves ports.Commands dynamically at call time
	// (used by WireApp so wiring order cannot snapshot a nil a.Commands).
	CommandsLookup func() ports.Commands

	// TargetResolver resolves bot_id -> device_id when Forwarder is not
	// explicitly configured with one.
	TargetResolver *forward.TargetResolver

	// Conversations optionally resolves conversationId -> bot_id within the
	// caller's tenant.
	Conversations ports.ConversationRepo[bots.Conversation]

	// Computers optionally resolves computerId -> device_id within the caller's
	// tenant (for live operations such as openComputerTerminal).
	Computers ports.ComputerRepo[computers.Computer]

	// IdempotencyRepo stores tenant-scoped Idempotency-Key responses so client
	// retries on 202 queued mutations do not enqueue duplicate commands.
	IdempotencyRepo ports.Repo[httpx.IdempotencyRecord]

	// IdempotencyTTL overrides DefaultIdempotencyTTL.
	IdempotencyTTL time.Duration

	// MaxBodyBytes bounds queued request bodies (defaults to DefaultMaxBodyBytes).
	MaxBodyBytes int64

	// Notifier optionally records queued metadata for late-delivery correlation.
	Notifier *Notifier

	// TargetLookup optionally overrides (botID, deviceID) extraction for HTTP
	// requests handled via HandleHTTP / Middleware.
	TargetLookup TargetLookup

	// Clock supplies UTC timestamps (defaults to ports.RealClock{}).
	Clock ports.Clock

	// Logger emits structured api.api_offline logs (never secrets, tokens, or
	// message content).
	Logger *slog.Logger

	// TracerProvider optionally enables offline.queue.enqueue spans.
	TracerProvider trace.TracerProvider
}

// Queue marks queueable operations for tunnel forwarding, enqueues durable
// commands when a bot is offline, answers HTTP 202 with queued: true, and
// returns HTTP 503 bot_offline for non-queueable live operations.
type Queue struct {
	forwarder       *forward.Forwarder
	commands        ports.Commands
	commandsLookup  func() ports.Commands
	targetResolver  *forward.TargetResolver
	conversations   ports.ConversationRepo[bots.Conversation]
	computers       ports.ComputerRepo[computers.Computer]
	idempotencyRepo ports.Repo[httpx.IdempotencyRecord]
	idempotencyTTL  time.Duration
	maxBodyBytes    int64
	notifier        *Notifier
	targetLookup    TargetLookup
	clock           ports.Clock
	logger          *slog.Logger
	tracer          trace.Tracer

	idemMu       sync.Mutex
	idemCache    map[string]httpx.IdempotencyRecord
	idemInFlight map[string]chan struct{}
}

// NewQueue constructs a Queue from cfg.
func NewQueue(cfg QueueConfig) (*Queue, error) {
	if cfg.Commands == nil && cfg.CommandsLookup == nil {
		return nil, fmt.Errorf("%w: commands port is required", ports.ErrInvalidInput)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	tp := cfg.TracerProvider
	if tp == nil {
		tp = tracenoop.NewTracerProvider()
	}
	maxBody := cfg.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = DefaultMaxBodyBytes
	}
	idemTTL := cfg.IdempotencyTTL
	if idemTTL <= 0 {
		idemTTL = DefaultIdempotencyTTL
	}
	resolver := cfg.TargetResolver
	if resolver == nil && cfg.Forwarder != nil {
		resolver = cfg.Forwarder.TargetResolver()
	}

	return &Queue{
		forwarder:       cfg.Forwarder,
		commands:        cfg.Commands,
		commandsLookup:  cfg.CommandsLookup,
		targetResolver:  resolver,
		conversations:   cfg.Conversations,
		computers:       cfg.Computers,
		idempotencyRepo: cfg.IdempotencyRepo,
		idempotencyTTL:  idemTTL,
		maxBodyBytes:    maxBody,
		notifier:        cfg.Notifier,
		targetLookup:    cfg.TargetLookup,
		clock:           clk,
		logger:          logger,
		tracer:          tp.Tracer("hugo/internal/cloud/offline/queue"),
		idemCache:       make(map[string]httpx.IdempotencyRecord),
		idemInFlight:    make(map[string]chan struct{}),
	}, nil
}

func (q *Queue) activeCommands() ports.Commands {
	if q == nil {
		return nil
	}
	if q.commandsLookup != nil {
		if c := q.commandsLookup(); c != nil {
			return c
		}
	}
	return q.commands
}

// RouteOptions returns forward.RouteOptions configured for op: queueable
// operations enable Queueable + QueueHook (202 queued); live operations leave
// Queueable false so Forwarder answers 503 bot_offline.
func (q *Queue) RouteOptions(op Operation) forward.RouteOptions {
	opClass := op.OpClass
	if opClass == "" {
		opClass = forward.OpClassLive
	}
	if !op.Queueable {
		return forward.RouteOptions{
			OpClass:   opClass,
			Queueable: false,
		}
	}
	return forward.RouteOptions{
		OpClass:   opClass,
		Queueable: true,
		QueueHook: q.QueueHook(op),
	}
}

// RouteOptionsForOperation looks up operationID and returns forward.RouteOptions.
// Unknown operations fail closed as non-queueable (503 bot_offline).
func (q *Queue) RouteOptionsForOperation(operationID string) forward.RouteOptions {
	op, ok := LookupOperation(operationID)
	if !ok {
		return forward.RouteOptions{
			OpClass:   forward.OpClassLive,
			Queueable: false,
		}
	}
	return q.RouteOptions(op)
}

// QueueHook returns a forward.QueueHook for op that enqueues a durable command
// on ports.Commands and writes HTTP 202 Accepted with {"queued": true, ...}.
func (q *Queue) QueueHook(op Operation) forward.QueueHook {
	return func(w http.ResponseWriter, r *http.Request, info forward.OfflineContext) error {
		return q.enqueueOfflineRequest(w, r, op, info)
	}
}

// Middleware returns a Chi-compatible HTTP middleware that classifies each
// incoming request, marks queueable operations with QueueHook, and forwards
// through the configured Forwarder (yielding 202 queued for offline queueable
// operations and 503 bot_offline for offline live operations).
func (q *Queue) Middleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if q == nil || q.forwarder == nil {
				if next != nil {
					next.ServeHTTP(w, r)
					return
				}
				httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeBotOffline, ports.ErrBotOffline)
				return
			}
			q.HandleHTTP(w, r)
		})
	}
}

// Handler returns an http.Handler that classifies and forwards requests with
// offline queueing semantics.
func (q *Queue) Handler() http.Handler {
	return http.HandlerFunc(q.HandleHTTP)
}

// HandleHTTP classifies r, resolves its target bot or device within the
// authenticated tenant, and forwards it via Forwarder with op's RouteOptions.
func (q *Queue) HandleHTTP(w http.ResponseWriter, r *http.Request) {
	if q == nil || w == nil || r == nil {
		return
	}
	ctx := r.Context()
	if _, err := resolveTenantAccount(ctx, ""); err != nil {
		httpx.FromError(w, r, err)
		return
	}

	op, ok := ClassifyRequest(r)
	if !ok {
		op = Operation{
			Method:    r.Method,
			Kind:      KindLive,
			OpClass:   forward.OpClassLive,
			Queueable: false,
		}
	}

	routeOpts := q.RouteOptions(op)
	botID, deviceID, err := q.resolveTarget(ctx, r, op)
	if err != nil {
		if errors.Is(err, ports.ErrBotOffline) {
			if op.Queueable && deviceID != "" {
				if qErr := q.enqueueOfflineRequest(w, r, op, forward.OfflineContext{
					AccountID: tenantAccountFromCtx(ctx),
					BotID:     botID,
					DeviceID:  deviceID,
					OpClass:   op.OpClass,
				}); qErr != nil {
					httpx.FromError(w, r, qErr)
				}
				return
			}
			q.logEvent(ctx, slog.LevelInfo, tenantAccountFromCtx(ctx), botID, "", "bot_offline", op, deviceID, 0)
			httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeBotOffline, ports.ErrBotOffline)
			return
		}
		httpx.FromError(w, r, err)
		return
	}

	if q.forwarder == nil {
		if op.Queueable && deviceID != "" {
			if qErr := q.enqueueOfflineRequest(w, r, op, forward.OfflineContext{
				AccountID: tenantAccountFromCtx(ctx),
				BotID:     botID,
				DeviceID:  deviceID,
				OpClass:   op.OpClass,
			}); qErr != nil {
				httpx.FromError(w, r, qErr)
			}
			return
		}
		q.logEvent(ctx, slog.LevelInfo, tenantAccountFromCtx(ctx), botID, "", "bot_offline", op, deviceID, 0)
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeBotOffline, ports.ErrBotOffline)
		return
	}

	if botID != "" {
		meta := forward.ForwardMetaFromContext(ctx)
		meta.BotID = botID
		meta.OpClass = routeOpts.OpClass
		r = r.WithContext(forward.WithForwardMeta(ctx, meta))
	}

	if deviceID != "" {
		q.forwarder.ForwardHTTP(w, r, deviceID, routeOpts)
		return
	}
	if botID != "" {
		q.forwarder.ForwardForBot(w, r, botID, routeOpts)
		return
	}

	q.logEvent(ctx, slog.LevelInfo, tenantAccountFromCtx(ctx), botID, "", "bot_offline", op, "", 0)
	httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeBotOffline, ports.ErrBotOffline)
}

func (q *Queue) resolveTarget(ctx context.Context, r *http.Request, op Operation) (botID, deviceID string, err error) {
	if q.targetLookup != nil {
		botID, deviceID, err = q.targetLookup(ctx, r, op)
		if err != nil {
			return strings.TrimSpace(botID), strings.TrimSpace(deviceID), err
		}
		botID = strings.TrimSpace(botID)
		deviceID = strings.TrimSpace(deviceID)
		if botID != "" || deviceID != "" {
			return botID, deviceID, nil
		}
	}

	params := requestParams(r, op)
	if dev := firstNonEmpty(params["deviceId"], params["device_id"]); dev != "" {
		return firstNonEmpty(params["botId"], params["bot_id"]), dev, nil
	}
	if bot := firstNonEmpty(params["botId"], params["bot_id"]); bot != "" {
		return bot, "", nil
	}

	accountID, accErr := resolveTenantAccount(ctx, "")
	if accErr != nil {
		return "", "", accErr
	}
	acctCtx := ports.WithAccount(ctx, accountID)

	if convID := firstNonEmpty(params["conversationId"], params["conversation_id"]); convID != "" && q.conversations != nil {
		conv, getErr := q.conversations.Get(acctCtx, convID)
		if getErr != nil {
			return "", "", getErr
		}
		if conv.AccountID != "" && conv.AccountID != accountID {
			return "", "", ports.ErrNotFound
		}
		if conv.BotID != nil && strings.TrimSpace(*conv.BotID) != "" {
			return strings.TrimSpace(*conv.BotID), "", nil
		}
		return "", "", ports.ErrBotOffline
	}

	if compID := firstNonEmpty(params["computerId"], params["computer_id"]); compID != "" && q.computers != nil {
		comp, getErr := q.computers.Get(acctCtx, compID)
		if getErr != nil {
			return "", "", getErr
		}
		if comp.AccountID != "" && comp.AccountID != accountID {
			return "", "", ports.ErrNotFound
		}
		if comp.DeviceID == nil || strings.TrimSpace(*comp.DeviceID) == "" {
			return "", "", ports.ErrBotOffline
		}
		return "", strings.TrimSpace(*comp.DeviceID), nil
	}

	return "", "", ports.ErrBotOffline
}

func (q *Queue) enqueueOfflineRequest(
	w http.ResponseWriter,
	r *http.Request,
	op Operation,
	info forward.OfflineContext,
) error {
	if !op.Queueable {
		q.logEvent(r.Context(), slog.LevelInfo, info.AccountID, info.BotID, "", "bot_offline", op, info.DeviceID, 0)
		return ports.ErrBotOffline
	}

	ctx := r.Context()
	accountID, err := resolveTenantAccount(ctx, info.AccountID)
	if err != nil {
		return err
	}
	if info.AccountID != "" && strings.TrimSpace(info.AccountID) != accountID {
		return ports.ErrNotFound
	}
	acctCtx := ports.WithAccount(ctx, accountID)

	deviceID := strings.TrimSpace(info.DeviceID)
	botID := strings.TrimSpace(info.BotID)
	if deviceID == "" && botID != "" && q.targetResolver != nil {
		target, resErr := q.targetResolver.Resolve(acctCtx, botID)
		if resErr != nil && !errors.Is(resErr, ports.ErrBotOffline) {
			return resErr
		}
		deviceID = strings.TrimSpace(target.DeviceID)
	}
	if deviceID == "" {
		q.logEvent(acctCtx, slog.LevelInfo, accountID, botID, "", "bot_offline_no_device", op, "", 0)
		return ports.ErrBotOffline
	}

	cmds := q.activeCommands()
	if cmds == nil {
		q.logEvent(acctCtx, slog.LevelWarn, accountID, botID, "", "queue_unavailable", op, deviceID, 0)
		return ErrQueueUnavailable
	}

	// Validate Idempotency-Key header before reading or enqueuing.
	idemKey := strings.TrimSpace(r.Header.Get(httpx.HeaderIdempotencyKey))
	if idemKey != "" {
		if len(idemKey) > httpx.MaxIdempotencyKeyLength || hasControlChars(idemKey) {
			return &httpx.FieldError{
				Field:   "/header/" + httpx.HeaderIdempotencyKey,
				Message: "Idempotency-Key must be 1..128 printable characters",
			}
		}
	}

	bodyJSON, err := readValidatedJSONBody(r, q.maxBodyBytes)
	if err != nil {
		if errors.Is(err, hub.ErrBodyTooLarge) {
			return httpx.Problem{
				Status: http.StatusRequestEntityTooLarge,
				Code:   httpx.CodePayloadTooLarge,
				Detail: "request body exceeds maximum allowed size",
			}
		}
		return err
	}

	actor, userID := resolveActorAndUser(ctx)
	reqHash := computeRequestHash(r.Method, requestPath(r), requestQuery(r), bodyJSON)
	idemRecordID := ""
	if idemKey != "" {
		idemRecordID = makeIdempotencyRecordID(accountID, actor, r.Method, requestPath(r), idemKey)
		releaseInFlight, waitErr := q.acquireIdempotencySlot(acctCtx, idemRecordID)
		if waitErr != nil {
			return waitErr
		}
		defer releaseInFlight()

		if replayed, conflict, lookupErr := q.lookupIdempotency(acctCtx, idemRecordID, reqHash); lookupErr != nil {
			return lookupErr
		} else if conflict {
			return httpx.Problem{
				Status: http.StatusConflict,
				Code:   httpx.CodeIdempotencyKeyReuse,
				Detail: "Idempotency-Key was already used with a different request payload",
			}
		} else if replayed != nil {
			writeIdempotentReplay(w, *replayed)
			q.logEvent(acctCtx, slog.LevelInfo, accountID, botID, "", "idempotent_replay", op, deviceID, 0)
			return nil
		}
	}

	params := requestParams(r, op)
	convID := firstNonEmpty(params["conversationId"], params["conversation_id"])
	chanID := firstNonEmpty(params["channelId"], params["channel_id"])
	approvalID := firstNonEmpty(params["approvalId"], params["approval_id"])
	runID := firstNonEmpty(params["runId"], params["run_id"])
	if botID == "" {
		botID = firstNonEmpty(params["botId"], params["bot_id"])
	}

	cmdType := strings.TrimSpace(op.CommandType)
	if cmdType == "" {
		cmdType = CommandConfigWrite
	}

	now := q.clock.Now().UTC()
	payload := QueuedCommandPayload{
		OperationID:    op.ID,
		Kind:           op.Kind,
		Method:         r.Method,
		Path:           requestPath(r),
		Query:          requestQuery(r),
		BotID:          botID,
		ConversationID: convID,
		ChannelID:      chanID,
		ApprovalID:     approvalID,
		RunID:          runID,
		Actor:          actor,
		UserID:         userID,
		IdempotencyKey: idemKey,
		QueuedAt:       now,
		Body:           bodyJSON,
	}
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("offline: marshal command payload: %w", err)
	}

	spanCtx, span := q.tracer.Start(acctCtx, "offline.queue.enqueue",
		trace.WithAttributes(
			attribute.String("account_id", accountID),
			attribute.String("device_id", deviceID),
			attribute.String("operation_id", op.ID),
			attribute.String("command_type", cmdType),
		))
	if botID != "" {
		span.SetAttributes(attribute.String("bot_id", botID))
	}
	defer span.End()

	cmd, err := cmds.Enqueue(spanCtx, deviceID, cmdType, payloadBytes)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "enqueue_failed")
		q.logEvent(spanCtx, slog.LevelWarn, accountID, botID, runID, "enqueue_error", op, deviceID, 0)
		return err
	}

	if q.notifier != nil {
		q.notifier.TrackQueued(accountID, cmd.DeviceID, cmd.CSeq, payload)
	}

	cmdID := fmt.Sprintf("%s:%d", cmd.DeviceID, cmd.CSeq)
	respHeaders := map[string][]string{
		HeaderQueued:      {"true"},
		HeaderCommandCSeq: {strconv.FormatInt(cmd.CSeq, 10)},
		HeaderCommandID:   {cmdID},
	}

	enqueuedAt := cmd.CreatedAt.UTC()
	if enqueuedAt.IsZero() {
		enqueuedAt = now
	}
	respBody := map[string]any{
		"queued":       true,
		"status":       string(ports.CommandStatusPending),
		"operation":    op.ID,
		"command_type": cmd.Type,
		"command_cseq": cmd.CSeq,
		"command_id":   cmdID,
		"device_id":    cmd.DeviceID,
		"enqueued_at":  enqueuedAt.Format(time.RFC3339Nano),
	}
	if botID != "" {
		respBody["bot_id"] = botID
	}
	if convID != "" {
		respBody["conversation_id"] = convID
	}
	if chanID != "" {
		respBody["channel_id"] = chanID
	}
	if approvalID != "" {
		respBody["approval_id"] = approvalID
	}
	if runID != "" {
		respBody["run_id"] = runID
	}

	rawResp, err := json.Marshal(respBody)
	if err != nil {
		return fmt.Errorf("offline: marshal 202 response: %w", err)
	}

	if idemRecordID != "" {
		q.storeIdempotency(spanCtx, httpx.IdempotencyRecord{
			ID:          idemRecordID,
			AccountID:   accountID,
			Key:         idemKey,
			Method:      r.Method,
			Path:        requestPath(r),
			RequestHash: reqHash,
			StatusCode:  http.StatusAccepted,
			Headers:     respHeaders,
			Body:        append(rawResp, '\n'),
			CreatedAt:   now,
			ExpiresAt:   now.Add(q.idempotencyTTL),
		})
	}

	for k, vals := range respHeaders {
		for _, v := range vals {
			w.Header().Set(k, v)
		}
	}
	if err := httpx.WriteJSON(w, http.StatusAccepted, respBody); err != nil {
		return err
	}

	q.logEvent(spanCtx, slog.LevelInfo, accountID, botID, runID, "queued", op, cmd.DeviceID, cmd.CSeq)
	return nil
}

func (q *Queue) acquireIdempotencySlot(ctx context.Context, recordID string) (func(), error) {
	for {
		q.idemMu.Lock()
		waitCh, busy := q.idemInFlight[recordID]
		if !busy {
			ch := make(chan struct{})
			q.idemInFlight[recordID] = ch
			q.idemMu.Unlock()
			return func() {
				q.idemMu.Lock()
				delete(q.idemInFlight, recordID)
				close(ch)
				q.idemMu.Unlock()
			}, nil
		}
		q.idemMu.Unlock()

		select {
		case <-waitCh:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (q *Queue) lookupIdempotency(ctx context.Context, recordID, reqHash string) (*httpx.IdempotencyRecord, bool, error) {
	now := q.clock.Now().UTC()
	if q.idempotencyRepo != nil {
		rec, err := q.idempotencyRepo.Get(ctx, recordID)
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				return nil, false, nil
			}
			return nil, false, err
		}
		if !rec.ExpiresAt.IsZero() && !rec.ExpiresAt.After(now) {
			return nil, false, nil
		}
		if rec.RequestHash != reqHash {
			return nil, true, nil
		}
		cloned := httpx.CloneIdempotencyRecord(rec)
		return &cloned, false, nil
	}

	q.idemMu.Lock()
	defer q.idemMu.Unlock()
	rec, ok := q.idemCache[recordID]
	if !ok {
		return nil, false, nil
	}
	if !rec.ExpiresAt.IsZero() && !rec.ExpiresAt.After(now) {
		delete(q.idemCache, recordID)
		return nil, false, nil
	}
	if rec.RequestHash != reqHash {
		return nil, true, nil
	}
	cloned := httpx.CloneIdempotencyRecord(rec)
	return &cloned, false, nil
}

func (q *Queue) storeIdempotency(ctx context.Context, rec httpx.IdempotencyRecord) {
	if q.idempotencyRepo != nil {
		_ = q.idempotencyRepo.Put(ctx, httpx.CloneIdempotencyRecord(rec))
		return
	}
	q.idemMu.Lock()
	defer q.idemMu.Unlock()
	now := q.clock.Now().UTC()
	if len(q.idemCache) >= maxInMemoryIdempotencyEntries {
		for k, existing := range q.idemCache {
			if !existing.ExpiresAt.IsZero() && !existing.ExpiresAt.After(now) {
				delete(q.idemCache, k)
			}
		}
		if len(q.idemCache) >= maxInMemoryIdempotencyEntries {
			// Evict oldest entry by CreatedAt to stay bounded.
			var oldestKey string
			var oldestTime time.Time
			for k, existing := range q.idemCache {
				if oldestKey == "" || existing.CreatedAt.Before(oldestTime) {
					oldestKey = k
					oldestTime = existing.CreatedAt
				}
			}
			if oldestKey != "" {
				delete(q.idemCache, oldestKey)
			}
		}
	}
	q.idemCache[rec.ID] = httpx.CloneIdempotencyRecord(rec)
}

func writeIdempotentReplay(w http.ResponseWriter, rec httpx.IdempotencyRecord) {
	for k, vals := range rec.Headers {
		for _, v := range vals {
			w.Header().Set(k, v)
		}
	}
	// Preserve JSON content-type and version headers via httpx.WriteJSON semantics.
	var payload any
	if err := json.Unmarshal(bytes.TrimSpace(rec.Body), &payload); err == nil {
		_ = httpx.WriteJSON(w, rec.StatusCode, payload)
		return
	}
	w.Header().Set("Content-Type", httpx.ContentTypeJSON)
	w.WriteHeader(rec.StatusCode)
	_, _ = w.Write(rec.Body)
}

func readValidatedJSONBody(r *http.Request, maxBytes int64) (json.RawMessage, error) {
	if r == nil || r.Body == nil || r.Body == http.NoBody {
		return json.RawMessage(`{}`), nil
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBodyBytes
	}
	if r.ContentLength > maxBytes {
		return nil, hub.ErrBodyTooLarge
	}
	limited := io.LimitReader(r.Body, maxBytes+1)
	raw, err := io.ReadAll(limited)
	if err != nil {
		if httpx.IsBodyTooLarge(err) {
			return nil, hub.ErrBodyTooLarge
		}
		return nil, fmt.Errorf("%w: failed to read request body", ports.ErrInvalidInput)
	}
	if int64(len(raw)) > maxBytes {
		return nil, hub.ErrBodyTooLarge
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return json.RawMessage(`{}`), nil
	}
	if !json.Valid(trimmed) {
		return nil, &httpx.FieldError{
			Field:   "/body",
			Message: "request body must be valid JSON",
		}
	}
	return json.RawMessage(slices.Clone(trimmed)), nil
}

func computeRequestHash(method, path, query string, body []byte) string {
	h := sha256.New()
	h.Write([]byte(strings.ToUpper(strings.TrimSpace(method))))
	h.Write([]byte{'\n'})
	h.Write([]byte(path))
	h.Write([]byte{'\n'})
	h.Write([]byte(query))
	h.Write([]byte{'\n'})
	h.Write(body)
	return hex.EncodeToString(h.Sum(nil))
}

func makeIdempotencyRecordID(accountID, actor, method, path, key string) string {
	h := sha256.New()
	h.Write([]byte("offline:idem:v1\n"))
	h.Write([]byte(accountID))
	h.Write([]byte{'\n'})
	h.Write([]byte(actor))
	h.Write([]byte{'\n'})
	h.Write([]byte(strings.ToUpper(method)))
	h.Write([]byte{'\n'})
	h.Write([]byte(path))
	h.Write([]byte{'\n'})
	h.Write([]byte(key))
	return "idem_" + hex.EncodeToString(h.Sum(nil))[:32]
}

func hasControlChars(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func requestPath(r *http.Request) string {
	if r == nil || r.URL == nil {
		return ""
	}
	return r.URL.Path
}

func requestQuery(r *http.Request) string {
	if r == nil || r.URL == nil {
		return ""
	}
	return r.URL.RawQuery
}

func requestParams(r *http.Request, op Operation) map[string]string {
	params := make(map[string]string)
	if r != nil && r.URL != nil && op.PathPattern != "" {
		for k, v := range extractPathParams(op.PathPattern, r.URL.Path) {
			if strings.TrimSpace(v) != "" {
				params[k] = strings.TrimSpace(v)
			}
		}
	}
	if r != nil {
		if rctx := chi.RouteContext(r.Context()); rctx != nil {
			for i, key := range rctx.URLParams.Keys {
				if i < len(rctx.URLParams.Values) && strings.TrimSpace(rctx.URLParams.Values[i]) != "" {
					params[key] = strings.TrimSpace(rctx.URLParams.Values[i])
				}
			}
		}
	}
	return params
}

func resolveTenantAccount(ctx context.Context, fallback string) (string, error) {
	if acc, err := ports.RequireAccount(ctx); err == nil && strings.TrimSpace(acc) != "" {
		return strings.TrimSpace(acc), nil
	}
	if principal, ok := enforcer.PrincipalFromContext(ctx); ok && strings.TrimSpace(principal.AccountID) != "" {
		return strings.TrimSpace(principal.AccountID), nil
	}
	if strings.TrimSpace(fallback) != "" {
		return strings.TrimSpace(fallback), nil
	}
	return "", ports.ErrMissingAccount
}

func tenantAccountFromCtx(ctx context.Context) string {
	acc, _ := resolveTenantAccount(ctx, "")
	return acc
}

func resolveActorAndUser(ctx context.Context) (actor, userID string) {
	if principal, ok := enforcer.PrincipalFromContext(ctx); ok {
		actor = strings.TrimSpace(principal.Subject)
		userID = strings.TrimSpace(principal.UserID)
		if userID == "" && strings.HasPrefix(actor, "user:") {
			userID = strings.TrimPrefix(actor, "user:")
		}
		if actor == "" && userID != "" {
			actor = "user:" + userID
		}
		return actor, userID
	}
	if ident, ok := forward.IdentityFromContext(ctx); ok {
		actor = strings.TrimSpace(ident.Actor)
		if strings.HasPrefix(actor, "user:") {
			userID = strings.TrimPrefix(actor, "user:")
		}
		return actor, userID
	}
	return "", ""
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func (q *Queue) logEvent(
	ctx context.Context,
	level slog.Level,
	accountID, botID, runID, outcome string,
	op Operation,
	deviceID string,
	cseq int64,
) {
	if q == nil || q.logger == nil {
		return
	}
	attrs := []slog.Attr{
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
	}
	if op.ID != "" {
		attrs = append(attrs, slog.String("operation", op.ID))
	}
	if op.CommandType != "" {
		attrs = append(attrs, slog.String("command_type", op.CommandType))
	}
	if deviceID != "" {
		attrs = append(attrs, slog.String("device_id", deviceID))
	}
	if cseq > 0 {
		attrs = append(attrs, slog.Int64("cseq", cseq))
	}
	q.logger.LogAttrs(ctx, level, LogEvent, attrs...)
}

// QueueFromApp returns the *Queue registered on a cloud App, or nil if absent.
func QueueFromApp(a *app.App) *Queue {
	if a == nil || a.Repos == nil {
		return nil
	}
	raw, ok := a.Repos.Lookup(RepoNameQueue)
	if !ok {
		return nil
	}
	q, _ := raw.(*Queue)
	return q
}

// NotifierFromApp returns the *Notifier registered on a cloud App, or nil if absent.
func NotifierFromApp(a *app.App) *Notifier {
	if a == nil || a.Repos == nil {
		return nil
	}
	raw, ok := a.Repos.Lookup(RepoNameNotifier)
	if !ok {
		return nil
	}
	n, _ := raw.(*Notifier)
	return n
}

// WireApp registers the offline Queue and late-delivery Notifier onto
// hugo-cloud's composition root (API and Hub roles) with zero eager DB I/O.
// Registered append-only from cmd/hugo-cloud/wire.go.
func WireApp(a *app.App) {
	if a == nil {
		return
	}
	if a.Config.Role != app.RoleAPI && a.Config.Role != app.RoleHub {
		return
	}

	var (
		fwd            *forward.Forwarder
		resolver       *forward.TargetResolver
		pushSender     ports.Push
		pushTokens     ports.PushTokenRepo[corestore.PushToken]
		conversations  ports.ConversationRepo[bots.Conversation]
		computersRepo  ports.ComputerRepo[computers.Computer]
		cmdQueue       *commands.Queue
		idemRepo       ports.Repo[httpx.IdempotencyRecord]
		tracerProvider trace.TracerProvider
	)

	if a.Telemetry != nil {
		tracerProvider = a.Telemetry.TracerProvider
	}
	if a.Repos != nil {
		idemRepo = a.Repos.Idempotency
		if raw, ok := a.Repos.Lookup(forward.RepoNameForwarder); ok {
			fwd, _ = raw.(*forward.Forwarder)
		}
		if raw, ok := a.Repos.Lookup(forward.RepoNameTargetResolver); ok {
			resolver, _ = raw.(*forward.TargetResolver)
		}
		if raw, ok := a.Repos.Lookup(RepoNamePushSender); ok {
			pushSender, _ = raw.(ports.Push)
		}
		if raw, ok := a.Repos.Lookup("core.push_tokens"); ok {
			pushTokens, _ = raw.(ports.PushTokenRepo[corestore.PushToken])
		} else if raw, ok := a.Repos.Lookup("core.store"); ok {
			if st, ok := raw.(*corestore.Store); ok && st != nil {
				pushTokens = st.PushTokens()
			}
		}
		if raw, ok := a.Repos.Lookup("bots.conversations"); ok {
			conversations, _ = raw.(ports.ConversationRepo[bots.Conversation])
		} else if raw, ok := a.Repos.Lookup("bots.store"); ok {
			if st, ok := raw.(*bots.Store); ok && st != nil {
				conversations = st.Conversations()
			}
		}
		if raw, ok := a.Repos.Lookup("computers.computers"); ok {
			computersRepo, _ = raw.(ports.ComputerRepo[computers.Computer])
		} else if raw, ok := a.Repos.Lookup("computers.store"); ok {
			if st, ok := raw.(*computers.Store); ok && st != nil {
				computersRepo = st.Computers()
			}
		}
		cmdQueue = commands.QueueFromApp(a)
	}

	var cmdLookup CommandLookup
	if cmdQueue != nil {
		cmdLookup = cmdQueue.Get
	}

	notifier, err := NewNotifier(NotifierConfig{
		BusLookup:      func() ports.Bus { return a.Bus },
		Push:           pushSender,
		PushTokens:     pushTokens,
		CommandLookup:  cmdLookup,
		Clock:          a.Clock,
		Logger:         a.Logger,
		TracerProvider: tracerProvider,
	})
	if err != nil {
		if a.Logger != nil {
			a.Logger.Warn(LogEvent, slog.String("outcome", "wire_notifier_error"))
		}
		return
	}

	queue, err := NewQueue(QueueConfig{
		Forwarder:       fwd,
		CommandsLookup:  func() ports.Commands { return a.Commands },
		TargetResolver:  resolver,
		Conversations:   conversations,
		Computers:       computersRepo,
		IdempotencyRepo: idemRepo,
		Notifier:        notifier,
		Clock:           a.Clock,
		Logger:          a.Logger,
		TracerProvider:  tracerProvider,
	})
	if err != nil {
		if a.Logger != nil {
			a.Logger.Warn(LogEvent, slog.String("outcome", "wire_queue_error"))
		}
		return
	}

	if a.Repos != nil {
		a.Repos.Register(RepoNameNotifier, notifier)
		a.Repos.Register(RepoNameQueue, queue)
	}

	if a.Config.Role == app.RoleHub {
		a.AddRoleRunner(app.RoleHub, notifier.Run)
	}
}

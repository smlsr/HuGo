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
	"reflect"
	"runtime"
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

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/inference/stage"
	approvalsstore "github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/internal/store/routines"
	"github.com/hugo-ai/hugo/internal/sync/commands"
	"github.com/hugo-ai/hugo/internal/tunnel/forward"
	"github.com/hugo-ai/hugo/internal/tunnel/hub"
	"github.com/hugo-ai/hugo/internal/tunnel/routing"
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

	defaultIdempotencyPersistTimeout = 5 * time.Second
	maxInMemoryIdempotencyEntries    = 4096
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
	// CloudHandled marks operations owned by cloud-native API handlers on
	// hugo-cloud (approvals, runs, policies, skills, plugins, credentials,
	// push, accounts) that execute their own Casbin, F2, DB persistence, and
	// live-forward/command logic. Global Queue.Middleware passes these through
	// to next unless explicitly marked with WithOperation/MarkOperation.
	CloudHandled bool
}

// QueuedCommandPayload is the JSON payload persisted in the per-device command
// log when a queueable HTTP operation falls back to offline queueing.
// Authorization headers, cookies, tokens, and secrets are never included.
type QueuedCommandPayload struct {
	OperationID         string          `json:"operation_id"`
	Kind                OperationKind   `json:"kind"`
	Method              string          `json:"method"`
	Path                string          `json:"path"`
	Query               string          `json:"query,omitempty"`
	BotID               string          `json:"bot_id,omitempty"`
	ConversationID      string          `json:"conversation_id,omitempty"`
	ChannelID           string          `json:"channel_id,omitempty"`
	ApprovalID          string          `json:"approval_id,omitempty"`
	RunID               string          `json:"run_id,omitempty"`
	Actor               string          `json:"actor,omitempty"`
	UserID              string          `json:"user_id,omitempty"`
	IdempotencyKey      string          `json:"idempotency_key,omitempty"`
	IdempotencyRecordID string          `json:"idempotency_record_id,omitempty"`
	RequestHash         string          `json:"request_hash,omitempty"`
	QueuedAt            time.Time       `json:"queued_at"`
	Body                json.RawMessage `json:"body,omitempty"`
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
		ID:           "answerApproval",
		Method:       http.MethodPost,
		PathPattern:  "/api/v1/approvals/{approvalId}/answer",
		Kind:         KindAnswerApproval,
		OpClass:      forward.OpClassApproval,
		CommandType:  CommandApprovalAnswer,
		Queueable:    true,
		CloudHandled: true,
	},

	// --- Queueable: Run cancellation ---
	{
		ID:           "cancelRun",
		Method:       http.MethodPost,
		PathPattern:  "/api/v1/runs/{runId}/cancel",
		Kind:         KindConfigWrite,
		OpClass:      forward.OpClassRPC,
		CommandType:  CommandRunCancel,
		Queueable:    true,
		CloudHandled: true,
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

	{ID: "createSkill", Method: http.MethodPost, PathPattern: "/api/v1/skills", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandSkillConfigWrite, Queueable: true, CloudHandled: true},
	{ID: "importSkill", Method: http.MethodPost, PathPattern: "/api/v1/skills/import", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandSkillConfigWrite, Queueable: true, CloudHandled: true},
	{ID: "putSkill", Method: http.MethodPut, PathPattern: "/api/v1/skills/{skillId}", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandSkillConfigWrite, Queueable: true, CloudHandled: true},
	{ID: "deleteSkill", Method: http.MethodDelete, PathPattern: "/api/v1/skills/{skillId}", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandSkillConfigWrite, Queueable: true, CloudHandled: true},
	{ID: "rollbackSkill", Method: http.MethodPost, PathPattern: "/api/v1/skills/{skillId}/rollback", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandSkillConfigWrite, Queueable: true, CloudHandled: true},
	{ID: "putSkillFile", Method: http.MethodPut, PathPattern: "/api/v1/skills/{skillId}/files/content", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandSkillConfigWrite, Queueable: true, CloudHandled: true},
	{ID: "deleteSkillFile", Method: http.MethodDelete, PathPattern: "/api/v1/skills/{skillId}/files/content", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandSkillConfigWrite, Queueable: true, CloudHandled: true},
	{ID: "attachBotSkill", Method: http.MethodPut, PathPattern: "/api/v1/bots/{botId}/skills/{skillId}", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandSkillConfigWrite, Queueable: true, CloudHandled: true},
	{ID: "detachBotSkill", Method: http.MethodDelete, PathPattern: "/api/v1/bots/{botId}/skills/{skillId}", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandSkillConfigWrite, Queueable: true, CloudHandled: true},
	{ID: "approveSkillScript", Method: http.MethodPost, PathPattern: "/api/v1/skills/{skillId}/scripts/approvals", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandSkillConfigWrite, Queueable: true, CloudHandled: true},
	{ID: "revokeSkillScriptApproval", Method: http.MethodDelete, PathPattern: "/api/v1/skills/{skillId}/scripts/approvals/{approvalId}", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandSkillConfigWrite, Queueable: true, CloudHandled: true},

	{ID: "createMcpServer", Method: http.MethodPost, PathPattern: "/api/v1/mcp/servers", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandMCPConfigWrite, Queueable: true},
	{ID: "updateMcpServer", Method: http.MethodPatch, PathPattern: "/api/v1/mcp/servers/{serverId}", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandMCPConfigWrite, Queueable: true},
	{ID: "deleteMcpServer", Method: http.MethodDelete, PathPattern: "/api/v1/mcp/servers/{serverId}", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandMCPConfigWrite, Queueable: true},
	{ID: "putMcpToolPolicy", Method: http.MethodPut, PathPattern: "/api/v1/mcp/servers/{serverId}/tools/{tool}/policy", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandMCPConfigWrite, Queueable: true},

	{ID: "installPlugin", Method: http.MethodPost, PathPattern: "/api/v1/plugins/install", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandPluginConfigWrite, Queueable: true, CloudHandled: true},
	{ID: "updatePlugin", Method: http.MethodPost, PathPattern: "/api/v1/plugins/{name}/update", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandPluginConfigWrite, Queueable: true, CloudHandled: true},
	{ID: "uninstallPlugin", Method: http.MethodDelete, PathPattern: "/api/v1/plugins/{name}", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandPluginConfigWrite, Queueable: true, CloudHandled: true},

	{ID: "writeMemoryFile", Method: http.MethodPut, PathPattern: "/api/v1/bots/{botId}/memory/file", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandMemoryConfigWrite, Queueable: true},
	{ID: "undoMemoryChange", Method: http.MethodPost, PathPattern: "/api/v1/bots/{botId}/memory/undo", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandMemoryConfigWrite, Queueable: true},
	{ID: "putSharedMemory", Method: http.MethodPut, PathPattern: "/api/v1/memory/shared", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandMemoryConfigWrite, Queueable: true},

	{ID: "putPolicyRules", Method: http.MethodPut, PathPattern: "/api/v1/policies", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandPolicyPut, Queueable: true, CloudHandled: true},

	{ID: "createCredential", Method: http.MethodPost, PathPattern: "/api/v1/credentials", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandCredentialWrite, Queueable: true, CloudHandled: true},
	{ID: "updateCredential", Method: http.MethodPatch, PathPattern: "/api/v1/credentials/{credentialId}", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandCredentialWrite, Queueable: true, CloudHandled: true},
	{ID: "deleteCredential", Method: http.MethodDelete, PathPattern: "/api/v1/credentials/{credentialId}", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandCredentialWrite, Queueable: true, CloudHandled: true},
	{ID: "rotateCredential", Method: http.MethodPost, PathPattern: "/api/v1/credentials/{credentialId}/rotate", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandCredentialWrite, Queueable: true, CloudHandled: true},
	{ID: "putCredentialGrants", Method: http.MethodPut, PathPattern: "/api/v1/credentials/{credentialId}/grants", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandCredentialWrite, Queueable: true, CloudHandled: true},

	{ID: "registerPushToken", Method: http.MethodPost, PathPattern: "/api/v1/push/tokens", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandPushTokenWrite, Queueable: true, CloudHandled: true},
	{ID: "deletePushToken", Method: http.MethodDelete, PathPattern: "/api/v1/push/tokens/{tokenId}", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandPushTokenWrite, Queueable: true, CloudHandled: true},

	{ID: "updateAccount", Method: http.MethodPatch, PathPattern: "/api/v1/accounts/{accountId}", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandAccountConfigWrite, Queueable: true, CloudHandled: true},
	{ID: "inviteMember", Method: http.MethodPost, PathPattern: "/api/v1/accounts/{accountId}/members", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandAccountConfigWrite, Queueable: true, CloudHandled: true},
	{ID: "updateMemberRole", Method: http.MethodPatch, PathPattern: "/api/v1/accounts/{accountId}/members/{userId}", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandAccountConfigWrite, Queueable: true, CloudHandled: true},
	{ID: "removeMember", Method: http.MethodDelete, PathPattern: "/api/v1/accounts/{accountId}/members/{userId}", Kind: KindConfigWrite, OpClass: forward.OpClassConfig, CommandType: CommandAccountConfigWrite, Queueable: true, CloudHandled: true},

	// --- Non-queueable live operations (503 bot_offline when offline) ---
	{ID: "openComputerTerminal", Method: http.MethodGet, PathPattern: "/api/v1/computers/{computerId}/terminal", Kind: KindLive, OpClass: forward.OpClassStream, Queueable: false},
	{ID: "openComputerScreen", Method: http.MethodGet, PathPattern: "/api/v1/computers/{computerId}/screen", Kind: KindLive, OpClass: forward.OpClassStream, Queueable: false},
	{ID: "restartComputerBrowser", Method: http.MethodPost, PathPattern: "/api/v1/computers/{computerId}/restart-browser", Kind: KindLive, OpClass: forward.OpClassLive, Queueable: false},
	{ID: "listComputerFiles", Method: http.MethodGet, PathPattern: "/api/v1/computers/{computerId}/files", Kind: KindLive, OpClass: forward.OpClassLive, Queueable: false},
	{ID: "readComputerFile", Method: http.MethodGet, PathPattern: "/api/v1/computers/{computerId}/files/content", Kind: KindLive, OpClass: forward.OpClassLive, Queueable: false},
	{ID: "writeComputerFile", Method: http.MethodPut, PathPattern: "/api/v1/computers/{computerId}/files/content", Kind: KindLive, OpClass: forward.OpClassLive, Queueable: false},
	{ID: "listComputerProcesses", Method: http.MethodGet, PathPattern: "/api/v1/computers/{computerId}/processes", Kind: KindLive, OpClass: forward.OpClassLive, Queueable: false},
	{ID: "killComputerProcess", Method: http.MethodPost, PathPattern: "/api/v1/computers/{computerId}/processes/{pid}/kill", Kind: KindLive, OpClass: forward.OpClassLive, Queueable: false},
	{ID: "streamRunEvents", Method: http.MethodGet, PathPattern: "/api/v1/runs/{runId}/events", Kind: KindLive, OpClass: forward.OpClassStream, Queueable: false, CloudHandled: true},
	{ID: "startTeachSession", Method: http.MethodPost, PathPattern: "/api/v1/bots/{botId}/teach/sessions", Kind: KindLive, OpClass: forward.OpClassLive, Queueable: false},
	{ID: "stopTeachSession", Method: http.MethodPost, PathPattern: "/api/v1/teach/sessions/{sessionId}/stop", Kind: KindLive, OpClass: forward.OpClassLive, Queueable: false},
	{ID: "testMcpServer", Method: http.MethodPost, PathPattern: "/api/v1/mcp/servers/{serverId}/test", Kind: KindLive, OpClass: forward.OpClassLive, Queueable: false},
	{ID: "testSkill", Method: http.MethodPost, PathPattern: "/api/v1/skills/{skillId}/test", Kind: KindLive, OpClass: forward.OpClassLive, Queueable: false, CloudHandled: true},
	{ID: "testPolicyRules", Method: http.MethodPost, PathPattern: "/api/v1/policies/test", Kind: KindLive, OpClass: forward.OpClassLive, Queueable: false, CloudHandled: true},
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

	// ForwarderLookup optionally resolves *forward.Forwarder dynamically at call time.
	ForwarderLookup func() *forward.Forwarder

	// Commands enqueues durable per-device commands when a bot is offline.
	Commands ports.Commands

	// CommandsLookup optionally resolves ports.Commands dynamically at call time
	// (used by WireApp so wiring order cannot snapshot a nil a.Commands).
	CommandsLookup func() ports.Commands

	// TargetResolver resolves bot_id -> device_id when Forwarder is not
	// explicitly configured with one.
	TargetResolver *forward.TargetResolver

	// TargetResolverLookup optionally resolves *forward.TargetResolver dynamically.
	TargetResolverLookup func() *forward.TargetResolver

	// Conversations optionally resolves conversationId -> bot_id/channel_id within
	// the caller's tenant.
	Conversations       ports.ConversationRepo[bots.Conversation]
	ConversationsLookup func() ports.ConversationRepo[bots.Conversation]

	// Channels optionally resolves channelId -> lead_bot_id within the caller's tenant.
	Channels       ports.ChannelRepo[bots.Channel]
	ChannelsLookup func() ports.ChannelRepo[bots.Channel]

	// ChannelMembers optionally resolves channelId -> bot member fallback when
	// Channel.LeadBotID is unset.
	ChannelMembers       ports.Repo[bots.ChannelMember]
	ChannelMembersLookup func() ports.Repo[bots.ChannelMember]

	// Approvals optionally resolves approvalId -> detail bot_id/device_id or run_id.
	Approvals       ports.ApprovalRepo[approvalsstore.Approval]
	ApprovalsLookup func() ports.ApprovalRepo[approvalsstore.Approval]

	// Runs optionally resolves runId -> bot_id/conversation_id within the tenant.
	Runs       ports.RunRepo[bots.Run]
	RunsLookup func() ports.RunRepo[bots.Run]

	// Routines optionally resolves routineId -> bot_id within the tenant.
	Routines       ports.RoutineRepo[routines.Routine]
	RoutinesLookup func() ports.RoutineRepo[routines.Routine]

	// Bots optionally verifies botId ownership and existence strictly within
	// the caller's tenant.
	Bots       ports.BotRepo[bots.Bot]
	BotsLookup func() ports.BotRepo[bots.Bot]

	// Computers optionally resolves computerId -> device_id within the caller's
	// tenant (for live operations such as openComputerTerminal).
	Computers       ports.ComputerRepo[computers.Computer]
	ComputersLookup func() ports.ComputerRepo[computers.Computer]

	// SignInRequests optionally verifies requestId ownership and resolves its
	// target computer/bot within the caller's tenant (takeOverSignIn).
	SignInRequests       ports.SignInRequestRepo[computers.SignInRequest]
	SignInRequestsLookup func() ports.SignInRequestRepo[computers.SignInRequest]

	// MCPServers optionally verifies serverId ownership and resolves its target
	// bot/device within the caller's tenant (update/delete/policy/test MCP).
	MCPServers       ports.MCPServerRepo[mcpskills.MCPServer]
	MCPServersLookup func() ports.MCPServerRepo[mcpskills.MCPServer]

	// TeachRecordings optionally verifies sessionId ownership and resolves its
	// target bot within the caller's tenant (stopTeachSession).
	TeachRecordings       ports.TeachRecordingRepo[mcpskills.TeachRecording]
	TeachRecordingsLookup func() ports.TeachRecordingRepo[mcpskills.TeachRecording]

	// Skills optionally verifies skillId ownership and resolves its target bot
	// within the caller's tenant.
	Skills       ports.SkillRepo[mcpskills.Skill]
	SkillsLookup func() ports.SkillRepo[mcpskills.Skill]

	// Devices optionally validates explicit device_id tenant ownership and
	// resolves the sole active host device for path-unscoped config writes.
	Devices       ports.DeviceRepo[devices.Device]
	DevicesLookup func() ports.DeviceRepo[devices.Device]

	// PlannedOperations / PlannedOperationsLookup identify OpenAPI operations
	// still marked x-status: planned so Queue.Middleware passes them straight
	// through to gen.PlannedMiddleware (501 not_implemented + X-Ticket).
	PlannedOperations       map[gen.OperationKey]gen.PlannedOperation
	PlannedOperationsLookup func() map[gen.OperationKey]gen.PlannedOperation

	// CloudHandlerImplemented reports whether a concrete cloud handler on
	// App.Server / App.StrictServer owns op so Queue.Middleware passes through
	// instead of shadowing cloud-implemented routes.
	CloudHandlerImplemented func(op Operation) bool

	// IdempotencyRepo stores tenant-scoped Idempotency-Key responses so client
	// retries on 202 queued mutations do not enqueue duplicate commands.
	IdempotencyRepo       ports.Repo[httpx.IdempotencyRecord]
	IdempotencyRepoLookup func() ports.Repo[httpx.IdempotencyRecord]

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
	forwarder               *forward.Forwarder
	forwarderLookup         func() *forward.Forwarder
	commands                ports.Commands
	commandsLookup          func() ports.Commands
	targetResolver          *forward.TargetResolver
	targetResolverLookup    func() *forward.TargetResolver
	conversations           ports.ConversationRepo[bots.Conversation]
	conversationsLookup     func() ports.ConversationRepo[bots.Conversation]
	channels                ports.ChannelRepo[bots.Channel]
	channelsLookup          func() ports.ChannelRepo[bots.Channel]
	channelMembers          ports.Repo[bots.ChannelMember]
	channelMembersLookup    func() ports.Repo[bots.ChannelMember]
	approvals               ports.ApprovalRepo[approvalsstore.Approval]
	approvalsLookup         func() ports.ApprovalRepo[approvalsstore.Approval]
	runs                    ports.RunRepo[bots.Run]
	runsLookup              func() ports.RunRepo[bots.Run]
	routines                ports.RoutineRepo[routines.Routine]
	routinesLookup          func() ports.RoutineRepo[routines.Routine]
	bots                    ports.BotRepo[bots.Bot]
	botsLookup              func() ports.BotRepo[bots.Bot]
	computers               ports.ComputerRepo[computers.Computer]
	computersLookup         func() ports.ComputerRepo[computers.Computer]
	signInRequests          ports.SignInRequestRepo[computers.SignInRequest]
	signInRequestsLookup    func() ports.SignInRequestRepo[computers.SignInRequest]
	mcpServers              ports.MCPServerRepo[mcpskills.MCPServer]
	mcpServersLookup        func() ports.MCPServerRepo[mcpskills.MCPServer]
	teachRecordings         ports.TeachRecordingRepo[mcpskills.TeachRecording]
	teachRecordingsLookup   func() ports.TeachRecordingRepo[mcpskills.TeachRecording]
	skills                  ports.SkillRepo[mcpskills.Skill]
	skillsLookup            func() ports.SkillRepo[mcpskills.Skill]
	devices                 ports.DeviceRepo[devices.Device]
	devicesLookup           func() ports.DeviceRepo[devices.Device]
	plannedOps              map[gen.OperationKey]gen.PlannedOperation
	plannedOpsLookup        func() map[gen.OperationKey]gen.PlannedOperation
	cloudHandlerImplemented func(op Operation) bool
	idempotencyRepo         ports.Repo[httpx.IdempotencyRecord]
	idempotencyRepoLookup   func() ports.Repo[httpx.IdempotencyRecord]
	idempotencyTTL          time.Duration
	maxBodyBytes            int64
	notifier                *Notifier
	targetLookup            TargetLookup
	clock                   ports.Clock
	logger                  *slog.Logger
	tracer                  trace.Tracer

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
		forwarder:               cfg.Forwarder,
		forwarderLookup:         cfg.ForwarderLookup,
		commands:                cfg.Commands,
		commandsLookup:          cfg.CommandsLookup,
		targetResolver:          resolver,
		targetResolverLookup:    cfg.TargetResolverLookup,
		conversations:           cfg.Conversations,
		conversationsLookup:     cfg.ConversationsLookup,
		channels:                cfg.Channels,
		channelsLookup:          cfg.ChannelsLookup,
		channelMembers:          cfg.ChannelMembers,
		channelMembersLookup:    cfg.ChannelMembersLookup,
		approvals:               cfg.Approvals,
		approvalsLookup:         cfg.ApprovalsLookup,
		runs:                    cfg.Runs,
		runsLookup:              cfg.RunsLookup,
		routines:                cfg.Routines,
		routinesLookup:          cfg.RoutinesLookup,
		bots:                    cfg.Bots,
		botsLookup:              cfg.BotsLookup,
		computers:               cfg.Computers,
		computersLookup:         cfg.ComputersLookup,
		signInRequests:          cfg.SignInRequests,
		signInRequestsLookup:    cfg.SignInRequestsLookup,
		mcpServers:              cfg.MCPServers,
		mcpServersLookup:        cfg.MCPServersLookup,
		teachRecordings:         cfg.TeachRecordings,
		teachRecordingsLookup:   cfg.TeachRecordingsLookup,
		skills:                  cfg.Skills,
		skillsLookup:            cfg.SkillsLookup,
		devices:                 cfg.Devices,
		devicesLookup:           cfg.DevicesLookup,
		plannedOps:              cfg.PlannedOperations,
		plannedOpsLookup:        cfg.PlannedOperationsLookup,
		cloudHandlerImplemented: cfg.CloudHandlerImplemented,
		idempotencyRepo:         cfg.IdempotencyRepo,
		idempotencyRepoLookup:   cfg.IdempotencyRepoLookup,
		idempotencyTTL:          idemTTL,
		maxBodyBytes:            maxBody,
		notifier:                cfg.Notifier,
		targetLookup:            cfg.TargetLookup,
		clock:                   clk,
		logger:                  logger,
		tracer:                  tp.Tracer("hugo/internal/cloud/offline/queue"),
		idemCache:               make(map[string]httpx.IdempotencyRecord),
		idemInFlight:            make(map[string]chan struct{}),
	}, nil
}

func (q *Queue) activeForwarder() *forward.Forwarder {
	if q == nil {
		return nil
	}
	if q.forwarderLookup != nil {
		if f := q.forwarderLookup(); f != nil {
			return f
		}
	}
	return q.forwarder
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

func (q *Queue) activeTargetResolver() *forward.TargetResolver {
	if q == nil {
		return nil
	}
	if q.targetResolverLookup != nil {
		if r := q.targetResolverLookup(); r != nil {
			return r
		}
	}
	if q.targetResolver != nil {
		return q.targetResolver
	}
	if fwd := q.activeForwarder(); fwd != nil {
		return fwd.TargetResolver()
	}
	return nil
}

func (q *Queue) activeConversations() ports.ConversationRepo[bots.Conversation] {
	if q.conversationsLookup != nil {
		if r := q.conversationsLookup(); r != nil {
			return r
		}
	}
	return q.conversations
}

func (q *Queue) activeChannels() ports.ChannelRepo[bots.Channel] {
	if q.channelsLookup != nil {
		if r := q.channelsLookup(); r != nil {
			return r
		}
	}
	return q.channels
}

func (q *Queue) activeChannelMembers() ports.Repo[bots.ChannelMember] {
	if q.channelMembersLookup != nil {
		if r := q.channelMembersLookup(); r != nil {
			return r
		}
	}
	return q.channelMembers
}

func (q *Queue) activeApprovals() ports.ApprovalRepo[approvalsstore.Approval] {
	if q.approvalsLookup != nil {
		if r := q.approvalsLookup(); r != nil {
			return r
		}
	}
	return q.approvals
}

func (q *Queue) activeRuns() ports.RunRepo[bots.Run] {
	if q.runsLookup != nil {
		if r := q.runsLookup(); r != nil {
			return r
		}
	}
	return q.runs
}

func (q *Queue) activeRoutines() ports.RoutineRepo[routines.Routine] {
	if q.routinesLookup != nil {
		if r := q.routinesLookup(); r != nil {
			return r
		}
	}
	return q.routines
}

func (q *Queue) activeBots() ports.BotRepo[bots.Bot] {
	if q.botsLookup != nil {
		if r := q.botsLookup(); r != nil {
			return r
		}
	}
	return q.bots
}

func (q *Queue) activeComputers() ports.ComputerRepo[computers.Computer] {
	if q.computersLookup != nil {
		if r := q.computersLookup(); r != nil {
			return r
		}
	}
	return q.computers
}

func (q *Queue) activeSignInRequests() ports.SignInRequestRepo[computers.SignInRequest] {
	if q.signInRequestsLookup != nil {
		if r := q.signInRequestsLookup(); r != nil {
			return r
		}
	}
	return q.signInRequests
}

func (q *Queue) activeMCPServers() ports.MCPServerRepo[mcpskills.MCPServer] {
	if q.mcpServersLookup != nil {
		if r := q.mcpServersLookup(); r != nil {
			return r
		}
	}
	return q.mcpServers
}

func (q *Queue) activeTeachRecordings() ports.TeachRecordingRepo[mcpskills.TeachRecording] {
	if q.teachRecordingsLookup != nil {
		if r := q.teachRecordingsLookup(); r != nil {
			return r
		}
	}
	return q.teachRecordings
}

func (q *Queue) activeSkills() ports.SkillRepo[mcpskills.Skill] {
	if q.skillsLookup != nil {
		if r := q.skillsLookup(); r != nil {
			return r
		}
	}
	return q.skills
}

func (q *Queue) activeDevices() ports.DeviceRepo[devices.Device] {
	if q.devicesLookup != nil {
		if r := q.devicesLookup(); r != nil {
			return r
		}
	}
	return q.devices
}

func (q *Queue) activePlannedOperations() map[gen.OperationKey]gen.PlannedOperation {
	if q.plannedOpsLookup != nil {
		if ops := q.plannedOpsLookup(); ops != nil {
			return ops
		}
	}
	return q.plannedOps
}

func (q *Queue) isPlannedRequest(r *http.Request, op Operation, matched bool) bool {
	planned := q.activePlannedOperations()
	if len(planned) == 0 || r == nil {
		return false
	}
	method := strings.ToUpper(r.Method)
	if rctx := chi.RouteContext(r.Context()); rctx != nil {
		if pat := strings.TrimSpace(rctx.RoutePattern()); pat != "" {
			if _, ok := planned[gen.OperationKey{Method: method, Path: pat}]; ok {
				return true
			}
		}
		for i := len(rctx.RoutePatterns) - 1; i >= 0; i-- {
			pat := strings.TrimSpace(rctx.RoutePatterns[i])
			if pat == "" {
				continue
			}
			if _, ok := planned[gen.OperationKey{Method: method, Path: pat}]; ok {
				return true
			}
		}
	}
	if _, ok := planned[gen.OperationKey{Method: method, Path: r.URL.Path}]; ok {
		return true
	}
	if matched && strings.TrimSpace(op.PathPattern) != "" {
		if _, ok := planned[gen.OperationKey{Method: method, Path: op.PathPattern}]; ok {
			return true
		}
	}
	return false
}

func (q *Queue) isCloudHandlerImplemented(op Operation) bool {
	if q == nil || q.cloudHandlerImplemented == nil {
		return false
	}
	return q.cloudHandlerImplemented(op)
}

func (q *Queue) activeIdempotencyRepo() ports.Repo[httpx.IdempotencyRecord] {
	if q.idempotencyRepoLookup != nil {
		if r := q.idempotencyRepoLookup(); r != nil {
			return r
		}
	}
	return q.idempotencyRepo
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
// incoming request:
//   - Operations still marked x-status: planned pass straight through to next
//     so gen.PlannedMiddleware answers 501 not_implemented + X-Ticket.
//   - Unclassified / cloud-served routes (such as GET /api/v1/bots, /api/v1/me,
//     /api/v1/platform/status) pass straight through to next.
//   - Operations owned by cloud-native hugo-cloud handlers (CloudHandled: true
//     or concretely implemented on App.Server / App.StrictServer) pass through
//     to next unless explicitly marked with WithOperation/MarkOperation.
//   - Classified bot/computer operations forward live through Forwarder when the
//     bot is online, enqueue 202 queued when offline & queueable, or return 503
//     bot_offline when offline & non-queueable.
func (q *Queue) Middleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if q == nil {
				if next != nil {
					next.ServeHTTP(w, r)
				}
				return
			}
			// Explicit context mark (MarkOperation / MarkQueueable) always invokes
			// offline classification/forwarding handling.
			if op, explicit := OperationFromContext(r.Context()); explicit {
				q.handleClassified(w, r, op)
				return
			}
			op, ok := ClassifyRequest(r)
			// Always check x-status: planned FIRST so planned routes reach
			// gen.PlannedMiddleware and return 501 not_implemented + X-Ticket.
			if next != nil && q.isPlannedRequest(r, op, ok) {
				next.ServeHTTP(w, r)
				return
			}
			if !ok {
				if next != nil {
					next.ServeHTTP(w, r)
					return
				}
				q.handleClassified(w, r, Operation{
					Method:    r.Method,
					Kind:      KindLive,
					OpClass:   forward.OpClassLive,
					Queueable: false,
				})
				return
			}
			if next != nil && (op.CloudHandled || q.isCloudHandlerImplemented(op)) {
				next.ServeHTTP(w, r)
				return
			}
			q.handleClassified(w, r, op)
		})
	}
}

// Handler returns an http.Handler that classifies and forwards requests with
// offline queueing semantics. Unclassified operations fail closed (503 bot_offline).
func (q *Queue) Handler() http.Handler {
	return http.HandlerFunc(q.HandleHTTP)
}

// HandleHTTP classifies r, resolves its target bot or device within the
// authenticated tenant, and forwards it via Forwarder with op's RouteOptions.
func (q *Queue) HandleHTTP(w http.ResponseWriter, r *http.Request) {
	if q == nil || w == nil || r == nil {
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
	q.handleClassified(w, r, op)
}

func (q *Queue) handleClassified(w http.ResponseWriter, r *http.Request, op Operation) {
	if q == nil || w == nil || r == nil {
		return
	}
	ctx := r.Context()
	accountID, accErr := resolveTenantAccount(ctx, "")
	if accErr != nil {
		httpx.FromError(w, r, accErr)
		return
	}
	acctCtx := ports.WithAccount(ctx, accountID)

	routeOpts := q.RouteOptions(op)
	botID, deviceID, err := q.resolveTarget(acctCtx, r, op)
	if err != nil {
		if errors.Is(err, ports.ErrBotOffline) {
			if op.Queueable && deviceID != "" {
				if qErr := q.enqueueOfflineRequest(w, r, op, forward.OfflineContext{
					AccountID: accountID,
					BotID:     botID,
					DeviceID:  deviceID,
					OpClass:   op.OpClass,
				}); qErr != nil {
					httpx.FromError(w, r, qErr)
				}
				return
			}
			q.logEvent(acctCtx, slog.LevelInfo, accountID, botID, "", "bot_offline", op, deviceID, 0)
			httpx.ErrorContext(w, acctCtx, http.StatusServiceUnavailable, httpx.CodeBotOffline, ports.ErrBotOffline)
			return
		}
		httpx.FromError(w, r, err)
		return
	}

	fwd := q.activeForwarder()
	if fwd == nil {
		if deviceID == "" && botID != "" {
			if resolver := q.activeTargetResolver(); resolver != nil {
				target, resErr := resolver.Resolve(acctCtx, botID)
				if resErr != nil && !errors.Is(resErr, ports.ErrBotOffline) {
					httpx.FromError(w, r, resErr)
					return
				}
				deviceID = strings.TrimSpace(target.DeviceID)
			}
		}
		if op.Queueable && deviceID != "" {
			if qErr := q.enqueueOfflineRequest(w, r, op, forward.OfflineContext{
				AccountID: accountID,
				BotID:     botID,
				DeviceID:  deviceID,
				OpClass:   op.OpClass,
			}); qErr != nil {
				httpx.FromError(w, r, qErr)
			}
			return
		}
		q.logEvent(acctCtx, slog.LevelInfo, accountID, botID, "", "bot_offline", op, deviceID, 0)
		httpx.ErrorContext(w, acctCtx, http.StatusServiceUnavailable, httpx.CodeBotOffline, ports.ErrBotOffline)
		return
	}

	if botID != "" {
		meta := forward.ForwardMetaFromContext(ctx)
		meta.BotID = botID
		meta.OpClass = routeOpts.OpClass
		r = r.WithContext(forward.WithForwardMeta(ctx, meta))
	}

	if deviceID != "" {
		fwd.ForwardHTTP(w, r, deviceID, routeOpts)
		return
	}
	if botID != "" {
		if fwd.TargetResolver() == nil {
			if resolver := q.activeTargetResolver(); resolver != nil {
				target, resErr := resolver.Resolve(acctCtx, botID)
				if resErr != nil {
					if errors.Is(resErr, ports.ErrBotOffline) {
						if op.Queueable && strings.TrimSpace(target.DeviceID) != "" {
							if qErr := q.enqueueOfflineRequest(w, r, op, forward.OfflineContext{
								AccountID: accountID,
								BotID:     botID,
								DeviceID:  strings.TrimSpace(target.DeviceID),
								OpClass:   op.OpClass,
							}); qErr != nil {
								httpx.FromError(w, r, qErr)
							}
							return
						}
						q.logEvent(acctCtx, slog.LevelInfo, accountID, botID, "", "bot_offline", op, strings.TrimSpace(target.DeviceID), 0)
						httpx.ErrorContext(w, acctCtx, http.StatusServiceUnavailable, httpx.CodeBotOffline, ports.ErrBotOffline)
						return
					}
					httpx.FromError(w, r, resErr)
					return
				}
				if dev := strings.TrimSpace(target.DeviceID); dev != "" {
					fwd.ForwardHTTP(w, r, dev, routeOpts)
					return
				}
			}
		}
		fwd.ForwardForBot(w, r, botID, routeOpts)
		return
	}

	q.logEvent(acctCtx, slog.LevelInfo, accountID, botID, "", "bot_offline", op, "", 0)
	httpx.ErrorContext(w, acctCtx, http.StatusServiceUnavailable, httpx.CodeBotOffline, ports.ErrBotOffline)
}

func hasPathResourceParam(op Operation, params map[string]string) bool {
	if len(params) > 0 {
		return true
	}
	return strings.Contains(op.PathPattern, "{")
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

	accountID, accErr := resolveTenantAccount(ctx, "")
	if accErr != nil {
		return "", "", accErr
	}
	acctCtx := ports.WithAccount(ctx, accountID)

	params := requestParams(r, op)
	if dev := firstNonEmpty(params["deviceId"], params["device_id"]); dev != "" {
		if err := q.verifyTenantDevice(acctCtx, accountID, dev); err != nil {
			return "", "", err
		}
		bot := firstNonEmpty(params["botId"], params["bot_id"])
		if bot != "" {
			if err := q.verifyTenantBot(acctCtx, accountID, bot); err != nil {
				return "", "", err
			}
		}
		return bot, dev, nil
	}
	if bot := firstNonEmpty(params["botId"], params["bot_id"]); bot != "" {
		if err := q.verifyTenantBot(acctCtx, accountID, bot); err != nil {
			return "", "", err
		}
		if skillID := firstNonEmpty(params["skillId"], params["skill_id"]); skillID != "" {
			if _, err := q.verifyTenantSkill(acctCtx, accountID, skillID); err != nil {
				return "", "", err
			}
		}
		return bot, "", nil
	}

	if convID := firstNonEmpty(params["conversationId"], params["conversation_id"]); convID != "" {
		convs := q.activeConversations()
		if convs == nil {
			return "", "", ports.ErrNotFound
		}
		conv, getErr := convs.Get(acctCtx, convID)
		if getErr != nil {
			return "", "", getErr
		}
		if conv.AccountID != "" && conv.AccountID != accountID {
			return "", "", ports.ErrNotFound
		}
		if conv.BotID != nil && strings.TrimSpace(*conv.BotID) != "" {
			bID := strings.TrimSpace(*conv.BotID)
			if err := q.verifyTenantBot(acctCtx, accountID, bID); err != nil {
				return "", "", err
			}
			return bID, "", nil
		}
		if conv.ChannelID != nil && strings.TrimSpace(*conv.ChannelID) != "" {
			return q.resolveChannelTarget(acctCtx, accountID, strings.TrimSpace(*conv.ChannelID))
		}
		return "", "", &httpx.FieldError{Field: "/conversationId", Message: "conversation has no assigned bot or channel"}
	}

	if chanID := firstNonEmpty(params["channelId"], params["channel_id"]); chanID != "" {
		return q.resolveChannelTarget(acctCtx, accountID, chanID)
	}

	if approvalID := firstNonEmpty(params["approvalId"], params["approval_id"]); approvalID != "" {
		approvalsRepo := q.activeApprovals()
		if approvalsRepo == nil {
			return "", "", ports.ErrNotFound
		}
		appr, getErr := approvalsRepo.Get(acctCtx, approvalID)
		if getErr != nil {
			return "", "", getErr
		}
		if appr.AccountID != "" && appr.AccountID != accountID {
			return "", "", ports.ErrNotFound
		}
		detailBot, detailDev := extractApprovalDetailTarget(appr.Detail)
		if detailDev != "" {
			if err := q.verifyTenantDevice(acctCtx, accountID, detailDev); err != nil {
				return "", "", err
			}
			return detailBot, detailDev, nil
		}
		if detailBot != "" {
			if err := q.verifyTenantBot(acctCtx, accountID, detailBot); err != nil {
				return "", "", err
			}
			return detailBot, "", nil
		}
		if runID := strings.TrimSpace(appr.RunID); runID != "" {
			runBot, runDev, runErr := q.resolveRunTarget(acctCtx, accountID, runID)
			if runErr != nil {
				return "", "", runErr
			}
			if runBot != "" || runDev != "" {
				return runBot, runDev, nil
			}
		}
		return "", "", ports.ErrBotOffline
	}

	if runID := firstNonEmpty(params["runId"], params["run_id"]); runID != "" {
		runBot, runDev, runErr := q.resolveRunTarget(acctCtx, accountID, runID)
		if runErr != nil {
			return "", "", runErr
		}
		if runBot != "" || runDev != "" {
			return runBot, runDev, nil
		}
		return "", "", ports.ErrBotOffline
	}

	if routineID := firstNonEmpty(params["routineId"], params["routine_id"]); routineID != "" {
		routinesRepo := q.activeRoutines()
		if routinesRepo == nil {
			return "", "", ports.ErrNotFound
		}
		rtn, getErr := routinesRepo.Get(acctCtx, routineID)
		if getErr != nil {
			return "", "", getErr
		}
		if rtn.AccountID != "" && rtn.AccountID != accountID {
			return "", "", ports.ErrNotFound
		}
		if bID := strings.TrimSpace(rtn.BotID); bID != "" {
			if err := q.verifyTenantBot(acctCtx, accountID, bID); err != nil {
				return "", "", err
			}
			return bID, "", nil
		}
		return "", "", ports.ErrBotOffline
	}

	if compID := firstNonEmpty(params["computerId"], params["computer_id"]); compID != "" {
		comps := q.activeComputers()
		if comps == nil {
			return "", "", ports.ErrNotFound
		}
		comp, getErr := comps.Get(acctCtx, compID)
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

	if serverID := firstNonEmpty(params["serverId"], params["server_id"]); serverID != "" {
		return q.resolveMCPServerTarget(acctCtx, accountID, serverID)
	}

	if sessionID := firstNonEmpty(params["sessionId"], params["session_id"]); sessionID != "" {
		return q.resolveTeachSessionTarget(acctCtx, accountID, sessionID)
	}

	if requestID := firstNonEmpty(params["requestId"], params["request_id"]); requestID != "" {
		return q.resolveSignInRequestTarget(acctCtx, accountID, requestID)
	}

	if skillID := firstNonEmpty(params["skillId"], params["skill_id"]); skillID != "" {
		return q.resolveSkillTarget(acctCtx, accountID, skillID)
	}

	// Strict fail-closed guard: ANY path-scoped route whose resource parameter
	// was not resolved above MUST NEVER fall through to untrusted body hints or
	// the tenant's fallback device.
	if hasPathResourceParam(op, params) {
		return "", "", ports.ErrNotFound
	}

	// Path-unscoped collection writes (such as POST /api/v1/bots,
	// POST /api/v1/channels, POST /api/v1/mcp/servers, PUT /api/v1/memory/shared):
	// check body-scoped bot_id / device_id / lead_bot_id hints (strictly verified
	// against accountID, restoring r.Body intact), then fall back to the tenant's
	// sole active host device.
	bodyBot, bodyDev, bodyErr := q.peekBodyTargetHints(r)
	if bodyErr != nil {
		return "", "", bodyErr
	}
	if bodyDev != "" {
		if err := q.verifyTenantDevice(acctCtx, accountID, bodyDev); err != nil {
			return "", "", err
		}
		if bodyBot != "" {
			if err := q.verifyTenantBot(acctCtx, accountID, bodyBot); err != nil {
				return "", "", err
			}
		}
		return bodyBot, bodyDev, nil
	}
	if bodyBot != "" {
		if err := q.verifyTenantBot(acctCtx, accountID, bodyBot); err != nil {
			return "", "", err
		}
		return bodyBot, "", nil
	}

	if fallbackDev, ok, devErr := q.resolveAccountFallbackDevice(acctCtx, accountID); devErr != nil {
		return "", "", devErr
	} else if ok {
		return "", fallbackDev, nil
	}

	return "", "", ports.ErrBotOffline
}

func (q *Queue) verifyTenantDevice(ctx context.Context, accountID, deviceID string) error {
	devRepo := q.activeDevices()
	if devRepo == nil {
		return ports.ErrNotFound
	}
	dev, err := devRepo.Get(ctx, deviceID)
	if err != nil {
		return err
	}
	if dev.AccountID != "" && dev.AccountID != accountID {
		return ports.ErrNotFound
	}
	if dev.RevokedAt != nil {
		return ports.ErrBotOffline
	}
	return nil
}

func (q *Queue) verifyTenantBot(ctx context.Context, accountID, botID string) error {
	botsRepo := q.activeBots()
	if botsRepo == nil {
		// When TargetResolver is configured (it owns a tenant-scoped Bots repo),
		// TargetResolver.Resolve validates bot existence and tenant ownership
		// before forwarding or queueing. Fail closed if neither is available.
		if q.activeTargetResolver() != nil {
			return nil
		}
		return ports.ErrNotFound
	}
	bot, err := botsRepo.Get(ctx, botID)
	if err != nil {
		return err
	}
	if bot.AccountID != "" && bot.AccountID != accountID {
		return ports.ErrNotFound
	}
	if bot.DeletedAt != nil {
		return ports.ErrNotFound
	}
	return nil
}

func (q *Queue) verifyTenantSkill(ctx context.Context, accountID, skillID string) (mcpskills.Skill, error) {
	skillsRepo := q.activeSkills()
	if skillsRepo == nil {
		return mcpskills.Skill{}, ports.ErrNotFound
	}
	sk, err := skillsRepo.Get(ctx, skillID)
	if err != nil {
		return mcpskills.Skill{}, err
	}
	if sk.AccountID != "" && sk.AccountID != accountID {
		return mcpskills.Skill{}, ports.ErrNotFound
	}
	return sk, nil
}

func (q *Queue) resolveChannelTarget(ctx context.Context, accountID, channelID string) (string, string, error) {
	channelsRepo := q.activeChannels()
	if channelsRepo == nil {
		return "", "", ports.ErrNotFound
	}
	ch, err := channelsRepo.Get(ctx, channelID)
	if err != nil {
		return "", "", err
	}
	if ch.AccountID != "" && ch.AccountID != accountID {
		return "", "", ports.ErrNotFound
	}
	if ch.LeadBotID != nil && strings.TrimSpace(*ch.LeadBotID) != "" {
		bID := strings.TrimSpace(*ch.LeadBotID)
		if err := q.verifyTenantBot(ctx, accountID, bID); err != nil {
			return "", "", err
		}
		return bID, "", nil
	}

	if membersRepo := q.activeChannelMembers(); membersRepo != nil {
		var (
			botIDs []string
			cursor string
		)
		for {
			page, err := membersRepo.List(ctx, ports.ListOpts{
				Limit:  ports.MaxPageLimit,
				Cursor: cursor,
			})
			if err != nil {
				return "", "", err
			}
			for _, m := range page.Items {
				if m.AccountID != "" && m.AccountID != accountID {
					continue
				}
				if strings.TrimSpace(m.ChannelID) != channelID {
					continue
				}
				if strings.EqualFold(strings.TrimSpace(m.MemberKind), "bot") && strings.TrimSpace(m.MemberID) != "" {
					botIDs = append(botIDs, strings.TrimSpace(m.MemberID))
				}
			}
			if page.NextCursor == "" || len(page.Items) == 0 {
				break
			}
			cursor = page.NextCursor
		}
		if len(botIDs) > 0 {
			sort.Strings(botIDs)
			if err := q.verifyTenantBot(ctx, accountID, botIDs[0]); err != nil {
				return "", "", err
			}
			return botIDs[0], "", nil
		}
	}

	return "", "", &httpx.FieldError{Field: "/channelId", Message: "channel has no assigned bot"}
}

func (q *Queue) resolveRunTarget(ctx context.Context, accountID, runID string) (string, string, error) {
	runsRepo := q.activeRuns()
	if runsRepo == nil {
		return "", "", ports.ErrNotFound
	}
	run, err := runsRepo.Get(ctx, runID)
	if err != nil {
		return "", "", err
	}
	if run.AccountID != "" && run.AccountID != accountID {
		return "", "", ports.ErrNotFound
	}
	if bID := strings.TrimSpace(run.BotID); bID != "" {
		if err := q.verifyTenantBot(ctx, accountID, bID); err != nil {
			return "", "", err
		}
		return bID, "", nil
	}
	if convID := strings.TrimSpace(run.ConversationID); convID != "" {
		convs := q.activeConversations()
		if convs == nil {
			return "", "", ports.ErrNotFound
		}
		conv, cErr := convs.Get(ctx, convID)
		if cErr != nil {
			return "", "", cErr
		}
		if conv.AccountID != "" && conv.AccountID != accountID {
			return "", "", ports.ErrNotFound
		}
		if conv.BotID != nil && strings.TrimSpace(*conv.BotID) != "" {
			bID := strings.TrimSpace(*conv.BotID)
			if err := q.verifyTenantBot(ctx, accountID, bID); err != nil {
				return "", "", err
			}
			return bID, "", nil
		}
		if conv.ChannelID != nil && strings.TrimSpace(*conv.ChannelID) != "" {
			return q.resolveChannelTarget(ctx, accountID, strings.TrimSpace(*conv.ChannelID))
		}
	}
	return "", "", nil
}

func (q *Queue) resolveMCPServerTarget(ctx context.Context, accountID, serverID string) (string, string, error) {
	mcpRepo := q.activeMCPServers()
	if mcpRepo == nil {
		return "", "", ports.ErrNotFound
	}
	srv, err := mcpRepo.Get(ctx, serverID)
	if err != nil {
		return "", "", err
	}
	if srv.AccountID != "" && srv.AccountID != accountID {
		return "", "", ports.ErrNotFound
	}
	scope := strings.TrimSpace(srv.Scope)
	if strings.HasPrefix(scope, "bot:") {
		if bID := strings.TrimSpace(strings.TrimPrefix(scope, "bot:")); bID != "" {
			if err := q.verifyTenantBot(ctx, accountID, bID); err != nil {
				return "", "", err
			}
			return bID, "", nil
		}
	}
	runsOn := strings.TrimSpace(srv.RunsOn)
	if strings.HasPrefix(runsOn, "device:") {
		if devID := strings.TrimSpace(strings.TrimPrefix(runsOn, "device:")); devID != "" {
			if err := q.verifyTenantDevice(ctx, accountID, devID); err != nil {
				return "", "", err
			}
			return "", devID, nil
		}
	}
	// Owned account-scoped MCP server: target the tenant's sole active host
	// device (never consulting untrusted request body hints).
	if fallbackDev, ok, devErr := q.resolveAccountFallbackDevice(ctx, accountID); devErr != nil {
		return "", "", devErr
	} else if ok {
		return "", fallbackDev, nil
	}
	return "", "", ports.ErrBotOffline
}

func (q *Queue) resolveTeachSessionTarget(ctx context.Context, accountID, sessionID string) (string, string, error) {
	teachRepo := q.activeTeachRecordings()
	if teachRepo == nil {
		return "", "", ports.ErrNotFound
	}
	rec, err := teachRepo.Get(ctx, sessionID)
	if err != nil {
		return "", "", err
	}
	if rec.AccountID != "" && rec.AccountID != accountID {
		return "", "", ports.ErrNotFound
	}
	if bID := strings.TrimSpace(rec.BotID); bID != "" {
		if err := q.verifyTenantBot(ctx, accountID, bID); err != nil {
			return "", "", err
		}
		return bID, "", nil
	}
	return "", "", ports.ErrBotOffline
}

func (q *Queue) resolveSignInRequestTarget(ctx context.Context, accountID, requestID string) (string, string, error) {
	reqRepo := q.activeSignInRequests()
	if reqRepo == nil {
		return "", "", ports.ErrNotFound
	}
	sr, err := reqRepo.Get(ctx, requestID)
	if err != nil {
		return "", "", err
	}
	if sr.AccountID != "" && sr.AccountID != accountID {
		return "", "", ports.ErrNotFound
	}
	bID := strings.TrimSpace(sr.BotID)
	if compID := strings.TrimSpace(sr.ComputerID); compID != "" {
		if comps := q.activeComputers(); comps != nil {
			comp, cErr := comps.Get(ctx, compID)
			if cErr != nil {
				return "", "", cErr
			}
			if comp.AccountID != "" && comp.AccountID != accountID {
				return "", "", ports.ErrNotFound
			}
			if comp.DeviceID != nil && strings.TrimSpace(*comp.DeviceID) != "" {
				return bID, strings.TrimSpace(*comp.DeviceID), nil
			}
		}
	}
	if bID != "" {
		if err := q.verifyTenantBot(ctx, accountID, bID); err != nil {
			return "", "", err
		}
		return bID, "", nil
	}
	return "", "", ports.ErrBotOffline
}

func (q *Queue) resolveSkillTarget(ctx context.Context, accountID, skillID string) (string, string, error) {
	sk, err := q.verifyTenantSkill(ctx, accountID, skillID)
	if err != nil {
		return "", "", err
	}
	if sk.BotID != nil && strings.TrimSpace(*sk.BotID) != "" {
		bID := strings.TrimSpace(*sk.BotID)
		if err := q.verifyTenantBot(ctx, accountID, bID); err != nil {
			return "", "", err
		}
		return bID, "", nil
	}
	if fallbackDev, ok, devErr := q.resolveAccountFallbackDevice(ctx, accountID); devErr != nil {
		return "", "", devErr
	} else if ok {
		return "", fallbackDev, nil
	}
	return "", "", ports.ErrBotOffline
}

func (q *Queue) resolveAccountFallbackDevice(ctx context.Context, accountID string) (string, bool, error) {
	devRepo := q.activeDevices()
	if devRepo == nil {
		return "", false, nil
	}
	var (
		hostIDs []string
		allIDs  []string
		cursor  string
	)
	for {
		page, err := devRepo.List(ctx, ports.ListOpts{
			Limit:  ports.MaxPageLimit,
			Cursor: cursor,
		})
		if err != nil {
			return "", false, err
		}
		for _, dev := range page.Items {
			if dev.AccountID != "" && dev.AccountID != accountID {
				continue
			}
			if dev.RevokedAt != nil {
				continue
			}
			id := strings.TrimSpace(dev.ID)
			if id == "" {
				continue
			}
			allIDs = append(allIDs, id)
			if dev.Kind == devices.DeviceKindDesktop || dev.Kind == devices.DeviceKindServer {
				hostIDs = append(hostIDs, id)
			}
		}
		if page.NextCursor == "" || len(page.Items) == 0 {
			break
		}
		cursor = page.NextCursor
	}
	if len(hostIDs) == 1 {
		return hostIDs[0], true, nil
	}
	if len(hostIDs) == 0 && len(allIDs) == 1 {
		return allIDs[0], true, nil
	}
	return "", false, nil
}

func (q *Queue) peekBodyTargetHints(r *http.Request) (botID, deviceID string, err error) {
	if r == nil || r.Body == nil || r.Body == http.NoBody {
		return "", "", nil
	}
	maxBytes := q.maxBodyBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBodyBytes
	}
	if r.ContentLength > maxBytes {
		return "", "", httpx.Problem{
			Status: http.StatusRequestEntityTooLarge,
			Code:   httpx.CodePayloadTooLarge,
			Detail: "request body exceeds maximum allowed size",
		}
	}
	raw, readErr := io.ReadAll(io.LimitReader(r.Body, maxBytes+1))
	if readErr != nil {
		if httpx.IsBodyTooLarge(readErr) {
			return "", "", httpx.Problem{
				Status: http.StatusRequestEntityTooLarge,
				Code:   httpx.CodePayloadTooLarge,
				Detail: "request body exceeds maximum allowed size",
			}
		}
		return "", "", fmt.Errorf("%w: failed to read request body", ports.ErrInvalidInput)
	}
	if int64(len(raw)) > maxBytes {
		return "", "", httpx.Problem{
			Status: http.StatusRequestEntityTooLarge,
			Code:   httpx.CodePayloadTooLarge,
			Detail: "request body exceeds maximum allowed size",
		}
	}
	// Restore r.Body and r.GetBody intact for downstream Forwarder or enqueue.
	bodyCopy := slices.Clone(raw)
	r.Body = io.NopCloser(bytes.NewReader(bodyCopy))
	r.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(bodyCopy)), nil
	}
	r.ContentLength = int64(len(bodyCopy))

	trimmed := bytes.TrimSpace(bodyCopy)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return "", "", nil
	}
	var hints struct {
		DeviceID     string `json:"device_id"`
		DeviceIDCam  string `json:"deviceId"`
		BotID        string `json:"bot_id"`
		BotIDCam     string `json:"botId"`
		LeadBotID    string `json:"lead_bot_id"`
		LeadBotIDCam string `json:"leadBotId"`
	}
	if err := json.Unmarshal(trimmed, &hints); err != nil {
		// Leave invalid JSON validation to the downstream handler or enqueueOfflineRequest.
		return "", "", nil
	}
	return firstNonEmpty(hints.BotID, hints.BotIDCam, hints.LeadBotID, hints.LeadBotIDCam),
		firstNonEmpty(hints.DeviceID, hints.DeviceIDCam),
		nil
}

func extractApprovalDetailTarget(detail approvalsstore.JSONBytes) (botID, deviceID string) {
	if len(detail) == 0 {
		return "", ""
	}
	var obj struct {
		BotID       string `json:"bot_id"`
		BotIDCam    string `json:"botId"`
		DeviceID    string `json:"device_id"`
		DeviceIDCam string `json:"deviceId"`
	}
	if err := json.Unmarshal(detail, &obj); err != nil {
		return "", ""
	}
	return firstNonEmpty(obj.BotID, obj.BotIDCam), firstNonEmpty(obj.DeviceID, obj.DeviceIDCam)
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
	if deviceID == "" && botID != "" {
		if resolver := q.activeTargetResolver(); resolver != nil {
			target, resErr := resolver.Resolve(acctCtx, botID)
			if resErr != nil && !errors.Is(resErr, ports.ErrBotOffline) {
				return resErr
			}
			deviceID = strings.TrimSpace(target.DeviceID)
		}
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
		OperationID:         op.ID,
		Kind:                op.Kind,
		Method:              r.Method,
		Path:                requestPath(r),
		Query:               requestQuery(r),
		BotID:               botID,
		ConversationID:      convID,
		ChannelID:           chanID,
		ApprovalID:          approvalID,
		RunID:               runID,
		Actor:               actor,
		UserID:              userID,
		IdempotencyKey:      idemKey,
		IdempotencyRecordID: idemRecordID,
		RequestHash:         reqHash,
		QueuedAt:            now,
		Body:                bodyJSON,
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
		if idemKey != "" && errors.Is(err, ports.ErrConflict) {
			return httpx.Problem{
				Status: http.StatusConflict,
				Code:   httpx.CodeIdempotencyKeyReuse,
				Detail: "Idempotency-Key was already used with a different request payload",
			}
		}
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
		// Detach from request cancellation with a bounded timeout so a client
		// disconnecting right after cmds.Enqueue commits cannot abort saving
		// the idempotency record.
		persistCtx, persistCancel := context.WithTimeout(context.WithoutCancel(spanCtx), defaultIdempotencyPersistTimeout)
		storeErr := q.storeIdempotency(persistCtx, httpx.IdempotencyRecord{
			ID:          idemRecordID,
			AccountID:   accountID,
			Key:         idemKey,
			Method:      r.Method,
			Path:        requestPath(r),
			RequestHash: reqHash,
			StatusCode:  http.StatusAccepted,
			Headers:     respHeaders,
			Body:        append(rawResp, '\n'),
			CreatedAt:   enqueuedAt,
			ExpiresAt:   now.Add(q.idempotencyTTL),
		})
		persistCancel()
		if storeErr != nil {
			q.logEvent(spanCtx, slog.LevelWarn, accountID, botID, runID, "idempotency_store_error", op, cmd.DeviceID, cmd.CSeq)
		}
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
	if repo := q.activeIdempotencyRepo(); repo != nil {
		rec, err := repo.Get(ctx, recordID)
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

func (q *Queue) storeIdempotency(ctx context.Context, rec httpx.IdempotencyRecord) error {
	if repo := q.activeIdempotencyRepo(); repo != nil {
		return repo.Put(ctx, httpx.CloneIdempotencyRecord(rec))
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
	return nil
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

// lazyCloudStores resolves repository dependencies dynamically from App.Repos
// (and lazily derives GORM domain stores from core.store when needed) with zero
// eager DB I/O at WireApp time and full immunity to wire.go registration order.
type lazyCloudStores struct {
	a *app.App

	mu            sync.Mutex
	derivedCore   *corestore.Store
	botsStore     *bots.Store
	approvalsSt   *approvalsstore.Store
	computersSt   *computers.Store
	devicesSt     *devices.Store
	routinesSt    *routines.Store
	mcpSkillsSt   *mcpskills.Store
	resolver      *forward.TargetResolver
	hookedCmdQ    *commands.Queue
	redisClaimer  WorkClaimer
	redisReleaser WorkReleaser
	redisInitDone bool
}

func (l *lazyCloudStores) coreStore() *corestore.Store {
	if l.a == nil || l.a.Repos == nil {
		return nil
	}
	if raw, ok := l.a.Repos.Lookup("core.store"); ok {
		if st, ok := raw.(*corestore.Store); ok && st != nil {
			return st
		}
	}
	return nil
}

func (l *lazyCloudStores) ensureDerivedLocked(cs *corestore.Store) {
	if cs == nil || cs.DB() == nil {
		return
	}
	if l.derivedCore != cs {
		l.derivedCore = cs
		l.botsStore = nil
		l.approvalsSt = nil
		l.computersSt = nil
		l.devicesSt = nil
		l.routinesSt = nil
		l.mcpSkillsSt = nil
		l.resolver = nil
	}
}

func (l *lazyCloudStores) bots() *bots.Store {
	if l.a != nil && l.a.Repos != nil {
		if raw, ok := l.a.Repos.Lookup("bots.store"); ok {
			if st, ok := raw.(*bots.Store); ok && st != nil {
				return st
			}
		}
	}
	cs := l.coreStore()
	if cs == nil || cs.DB() == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureDerivedLocked(cs)
	if l.botsStore == nil {
		d := bots.DialectPostgres
		if cs.Dialect() == corestore.DialectSQLite {
			d = bots.DialectSQLite
		}
		if st, err := bots.New(cs.DB(), d, bots.WithClock(l.a.Clock), bots.WithLogger(l.a.Logger)); err == nil {
			l.botsStore = st
		}
	}
	return l.botsStore
}

func (l *lazyCloudStores) approvals() *approvalsstore.Store {
	if l.a != nil && l.a.Repos != nil {
		if raw, ok := l.a.Repos.Lookup("approvals.store"); ok {
			if st, ok := raw.(*approvalsstore.Store); ok && st != nil {
				return st
			}
		}
	}
	cs := l.coreStore()
	if cs == nil || cs.DB() == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureDerivedLocked(cs)
	if l.approvalsSt == nil {
		if st, err := approvalsstore.OpenGORM(cs.DB(), approvalsstore.WithClock(l.a.Clock), approvalsstore.WithLogger(l.a.Logger)); err == nil {
			l.approvalsSt = st
		}
	}
	return l.approvalsSt
}

func (l *lazyCloudStores) computers() *computers.Store {
	if l.a != nil && l.a.Repos != nil {
		if raw, ok := l.a.Repos.Lookup("computers.store"); ok {
			if st, ok := raw.(*computers.Store); ok && st != nil {
				return st
			}
		}
	}
	cs := l.coreStore()
	if cs == nil || cs.DB() == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureDerivedLocked(cs)
	if l.computersSt == nil {
		d := computers.DialectPostgres
		if cs.Dialect() == corestore.DialectSQLite {
			d = computers.DialectSQLite
		}
		if st, err := computers.NewStore(cs.DB(), d, computers.WithLogger(l.a.Logger)); err == nil {
			l.computersSt = st
		}
	}
	return l.computersSt
}

func (l *lazyCloudStores) devices() *devices.Store {
	if l.a != nil && l.a.Repos != nil {
		if raw, ok := l.a.Repos.Lookup("devices.store"); ok {
			if st, ok := raw.(*devices.Store); ok && st != nil {
				return st
			}
		}
	}
	cs := l.coreStore()
	if cs == nil || cs.DB() == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureDerivedLocked(cs)
	if l.devicesSt == nil {
		d := devices.DialectPostgres
		if cs.Dialect() == corestore.DialectSQLite {
			d = devices.DialectSQLite
		}
		if st, err := devices.NewStore(cs.DB(), d, devices.WithClock(l.a.Clock), devices.WithLogger(l.a.Logger)); err == nil {
			l.devicesSt = st
		}
	}
	return l.devicesSt
}

func (l *lazyCloudStores) routines() *routines.Store {
	if l.a != nil && l.a.Repos != nil {
		if raw, ok := l.a.Repos.Lookup("routines.store"); ok {
			if st, ok := raw.(*routines.Store); ok && st != nil {
				return st
			}
		}
	}
	cs := l.coreStore()
	if cs == nil || cs.DB() == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureDerivedLocked(cs)
	if l.routinesSt == nil {
		d := routines.DialectPostgres
		if cs.Dialect() == corestore.DialectSQLite {
			d = routines.DialectSQLite
		}
		if st, err := routines.NewFromGORM(d, cs.DB(), routines.WithLogger(l.a.Logger)); err == nil {
			l.routinesSt = st
		}
	}
	return l.routinesSt
}

func (l *lazyCloudStores) mcpSkills() *mcpskills.Store {
	if l.a != nil && l.a.Repos != nil {
		if raw, ok := l.a.Repos.Lookup("mcp_skills.store"); ok {
			if st, ok := raw.(*mcpskills.Store); ok && st != nil {
				return st
			}
		}
	}
	cs := l.coreStore()
	if cs == nil || cs.DB() == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureDerivedLocked(cs)
	if l.mcpSkillsSt == nil {
		d := mcpskills.DialectPostgres
		if cs.Dialect() == corestore.DialectSQLite {
			d = mcpskills.DialectSQLite
		}
		if st, err := mcpskills.NewFromGORM(d, cs.DB(), mcpskills.WithClock(l.a.Clock), mcpskills.WithLogger(l.a.Logger)); err == nil {
			l.mcpSkillsSt = st
		}
	}
	return l.mcpSkillsSt
}

func (l *lazyCloudStores) workClaimer() (WorkClaimer, WorkReleaser) {
	if l == nil || l.a == nil {
		return nil, nil
	}
	if l.a.Repos != nil {
		if raw, ok := l.a.Repos.Lookup(RepoNameWorkClaimer); ok {
			if wc, ok := raw.(WorkClaimer); ok && wc != nil {
				return wc, nil
			}
			if fn, ok := raw.(func(context.Context, string) (bool, error)); ok && fn != nil {
				return WorkClaimer(fn), nil
			}
		}
		if raw, ok := l.a.Repos.Lookup(RepoNameRedisBackend); ok {
			if backend, ok := raw.(stage.RedisBackend); ok && backend != nil {
				return NewRedisWorkClaimer(backend, defaultDedupTTL)
			}
		}
	}
	if redisURL := strings.TrimSpace(l.a.Config.RedisURL); redisURL != "" {
		l.mu.Lock()
		if !l.redisInitDone {
			l.redisInitDone = true
			if client, err := stage.NewRESPClient(stage.RESPClientConfig{
				URL:       redisURL,
				TLSCAFile: l.a.Config.RedisTLSCAFile,
				TLSCAPEM:  l.a.Config.RedisTLSCAPEM,
			}); err == nil {
				l.a.AddCloser(func(context.Context) error { return client.Close() })
				l.redisClaimer, l.redisReleaser = NewRedisWorkClaimer(client, defaultDedupTTL)
			}
		}
		claim, rel := l.redisClaimer, l.redisReleaser
		l.mu.Unlock()
		if claim != nil {
			return claim, rel
		}
	}
	if l.a.Repos != nil && l.a.Repos.Idempotency != nil {
		return NewIdempotencyWorkClaimer(l.a.Repos.Idempotency, l.a.Clock, defaultDedupTTL)
	}
	return nil, nil
}

func (l *lazyCloudStores) targetResolver() *forward.TargetResolver {
	if l == nil || l.a == nil {
		return nil
	}
	if l.a.Repos != nil {
		if raw, ok := l.a.Repos.Lookup(forward.RepoNameTargetResolver); ok {
			if r, ok := raw.(*forward.TargetResolver); ok && r != nil {
				return r
			}
		}
	}

	var (
		botRepo      ports.BotRepo[bots.Bot]
		leaseRepo    ports.BotLeaseRepo[devices.BotLease]
		deviceRepo   ports.DeviceRepo[devices.Device]
		computerRepo ports.ComputerRepo[computers.Computer]
		sessions     forward.SessionLookup
		routingReg   *routing.Registry
	)
	if l.a.Repos != nil {
		if raw, ok := l.a.Repos.Lookup("bots.bots"); ok {
			botRepo, _ = raw.(ports.BotRepo[bots.Bot])
		}
		if raw, ok := l.a.Repos.Lookup("devices.bot_leases"); ok {
			leaseRepo, _ = raw.(ports.BotLeaseRepo[devices.BotLease])
		}
		if raw, ok := l.a.Repos.Lookup("devices.devices"); ok {
			deviceRepo, _ = raw.(ports.DeviceRepo[devices.Device])
		}
		if raw, ok := l.a.Repos.Lookup("computers.computers"); ok {
			computerRepo, _ = raw.(ports.ComputerRepo[computers.Computer])
		}
		if raw, ok := l.a.Repos.Lookup(hub.RepoNameSessions); ok {
			sessions, _ = raw.(forward.SessionLookup)
		}
		if raw, ok := l.a.Repos.Lookup(routing.RepoNameRegistry); ok {
			routingReg, _ = raw.(*routing.Registry)
		}
	}
	if botRepo == nil {
		if bs := l.bots(); bs != nil {
			botRepo = bs.Bots()
		}
	}
	if leaseRepo == nil || deviceRepo == nil {
		if ds := l.devices(); ds != nil {
			if leaseRepo == nil {
				leaseRepo = ds.BotLeases
			}
			if deviceRepo == nil {
				deviceRepo = ds.Devices
			}
		}
	}
	if computerRepo == nil {
		if cs := l.computers(); cs != nil {
			computerRepo = cs.Computers()
		}
	}
	if botRepo == nil {
		return nil
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.resolver != nil {
		return l.resolver
	}
	var online forward.OnlineChecker
	if sessions != nil || routingReg != nil {
		online = forward.OnlineCheckerFunc(func(ctx context.Context, accountID, deviceID string) bool {
			if sessions != nil {
				if sess, err := sessions.GetForAccount(accountID, deviceID); err == nil && sess != nil && !sess.IsClosed() {
					return true
				}
			}
			if routingReg != nil {
				if _, err := routingReg.LookupForAccount(ctx, accountID, deviceID); err == nil {
					return true
				}
			}
			return false
		})
	}
	r, err := forward.NewTargetResolver(forward.TargetResolverConfig{
		Bots:      botRepo,
		Leases:    leaseRepo,
		Computers: computerRepo,
		Devices:   deviceRepo,
		Online:    online,
		Clock:     l.a.Clock,
	})
	if err != nil {
		return nil
	}
	l.resolver = r
	return r
}

func (l *lazyCloudStores) hookCommandQueue(notifier *Notifier) {
	if l == nil || l.a == nil || notifier == nil {
		return
	}
	cmdQ := commands.QueueFromApp(l.a)
	if cmdQ == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.hookedCmdQ == cmdQ {
		return
	}
	cmdQ.AddOnAck(notifier.OnAck)
	l.hookedCmdQ = cmdQ
}

// WireApp registers the offline Queue and late-delivery Notifier onto
// hugo-cloud's composition root (API and Hub roles) with zero eager DB I/O.
// On RoleAPI it attaches Queue.Middleware to a.APIMiddlewares (passing
// unclassified and cloud-handled routes straight through to next). On RoleAPI
// and RoleHub it hooks commands.Queue.AddOnAck -> Notifier.OnAck so terminal
// command acks immediately publish message.delivered and send late-delivery
// pushes, and runs Notifier.Run on RoleHub for cross-replica sync.command.result
// consumption. Registered append-only from cmd/hugo-cloud/wire.go.
func WireApp(a *app.App) {
	if a == nil {
		return
	}
	if a.Config.Role != app.RoleAPI && a.Config.Role != app.RoleHub {
		return
	}

	stores := &lazyCloudStores{a: a}

	var tracerProvider trace.TracerProvider
	if a.Telemetry != nil {
		tracerProvider = a.Telemetry.TracerProvider
	}

	cmdLookup := func(ctx context.Context, deviceID string, cseq int64) (ports.Command, error) {
		if q := commands.QueueFromApp(a); q != nil {
			return q.Get(ctx, deviceID, cseq)
		}
		if ds := stores.devices(); ds != nil && ds.Commands != nil {
			row, err := ds.Commands.GetByCSeq(ctx, deviceID, cseq)
			if err != nil {
				return ports.Command{}, err
			}
			return row.ToPortCommand(), nil
		}
		return ports.Command{}, ports.ErrNotFound
	}

	notifier, err := NewNotifier(NotifierConfig{
		BusLookup: func() ports.Bus { return a.Bus },
		PushLookup: func() ports.Push {
			if a.Repos != nil {
				if raw, ok := a.Repos.Lookup(RepoNamePushSender); ok {
					if p, ok := raw.(ports.Push); ok {
						return p
					}
				}
			}
			return nil
		},
		PushTokensLookup: func() ports.PushTokenRepo[corestore.PushToken] {
			if a.Repos != nil {
				if raw, ok := a.Repos.Lookup("core.push_tokens"); ok {
					if pt, ok := raw.(ports.PushTokenRepo[corestore.PushToken]); ok {
						return pt
					}
				}
			}
			if cs := stores.coreStore(); cs != nil {
				return cs.PushTokens()
			}
			return nil
		},
		ClaimWorkLookup: func() WorkClaimer {
			claim, _ := stores.workClaimer()
			return claim
		},
		ReleaseWorkLookup: func() WorkReleaser {
			_, rel := stores.workClaimer()
			return rel
		},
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

	// Hook commands.Queue terminal acks directly onto Notifier.OnAck so drained
	// commands immediately publish message.delivered + late-delivery pushes on
	// hugo-cloud without requiring an external bus relay.
	stores.hookCommandQueue(notifier)

	var (
		plannedOnce sync.Once
		plannedOps  map[gen.OperationKey]gen.PlannedOperation
	)
	plannedLookup := func() map[gen.OperationKey]gen.PlannedOperation {
		if a.PlannedSpec != nil {
			return gen.PlannedOperationsFromSpec(a.PlannedSpec)
		}
		plannedOnce.Do(func() {
			if ops, pErr := gen.PlannedOperations(); pErr == nil {
				plannedOps = ops
			}
		})
		return plannedOps
	}

	queue, err := NewQueue(QueueConfig{
		ForwarderLookup: func() *forward.Forwarder {
			if a.Repos != nil {
				if raw, ok := a.Repos.Lookup(forward.RepoNameForwarder); ok {
					if f, ok := raw.(*forward.Forwarder); ok && f != nil {
						return f
					}
				}
			}
			if f, ok := a.Forwarder.(*forward.Forwarder); ok && f != nil {
				return f
			}
			return nil
		},
		CommandsLookup:       func() ports.Commands { return a.Commands },
		TargetResolverLookup: stores.targetResolver,
		BotsLookup: func() ports.BotRepo[bots.Bot] {
			if a.Repos != nil {
				if raw, ok := a.Repos.Lookup("bots.bots"); ok {
					if r, ok := raw.(ports.BotRepo[bots.Bot]); ok {
						return r
					}
				}
			}
			if bs := stores.bots(); bs != nil {
				return bs.Bots()
			}
			return nil
		},
		ConversationsLookup: func() ports.ConversationRepo[bots.Conversation] {
			if a.Repos != nil {
				if raw, ok := a.Repos.Lookup("bots.conversations"); ok {
					if r, ok := raw.(ports.ConversationRepo[bots.Conversation]); ok {
						return r
					}
				}
			}
			if bs := stores.bots(); bs != nil {
				return bs.Conversations()
			}
			return nil
		},
		ChannelsLookup: func() ports.ChannelRepo[bots.Channel] {
			if a.Repos != nil {
				if raw, ok := a.Repos.Lookup("bots.channels"); ok {
					if r, ok := raw.(ports.ChannelRepo[bots.Channel]); ok {
						return r
					}
				}
			}
			if bs := stores.bots(); bs != nil {
				return bs.Channels()
			}
			return nil
		},
		ChannelMembersLookup: func() ports.Repo[bots.ChannelMember] {
			if a.Repos != nil {
				if raw, ok := a.Repos.Lookup("bots.channel_members"); ok {
					if r, ok := raw.(ports.Repo[bots.ChannelMember]); ok {
						return r
					}
				}
			}
			if bs := stores.bots(); bs != nil {
				return bs.ChannelMembers()
			}
			return nil
		},
		ApprovalsLookup: func() ports.ApprovalRepo[approvalsstore.Approval] {
			if a.Repos != nil {
				if raw, ok := a.Repos.Lookup("approvals.approvals"); ok {
					if r, ok := raw.(ports.ApprovalRepo[approvalsstore.Approval]); ok {
						return r
					}
				}
			}
			if as := stores.approvals(); as != nil {
				return as.Approvals()
			}
			return nil
		},
		RunsLookup: func() ports.RunRepo[bots.Run] {
			if a.Repos != nil {
				if raw, ok := a.Repos.Lookup("bots.runs"); ok {
					if r, ok := raw.(ports.RunRepo[bots.Run]); ok {
						return r
					}
				}
			}
			if bs := stores.bots(); bs != nil {
				return bs.Runs()
			}
			return nil
		},
		RoutinesLookup: func() ports.RoutineRepo[routines.Routine] {
			if a.Repos != nil {
				if raw, ok := a.Repos.Lookup("routines.routines"); ok {
					if r, ok := raw.(ports.RoutineRepo[routines.Routine]); ok {
						return r
					}
				}
			}
			if rs := stores.routines(); rs != nil {
				return rs.Routines()
			}
			return nil
		},
		ComputersLookup: func() ports.ComputerRepo[computers.Computer] {
			if a.Repos != nil {
				if raw, ok := a.Repos.Lookup("computers.computers"); ok {
					if r, ok := raw.(ports.ComputerRepo[computers.Computer]); ok {
						return r
					}
				}
			}
			if cs := stores.computers(); cs != nil {
				return cs.Computers()
			}
			return nil
		},
		SignInRequestsLookup: func() ports.SignInRequestRepo[computers.SignInRequest] {
			if a.Repos != nil {
				if raw, ok := a.Repos.Lookup("computers.sign_in_requests"); ok {
					if r, ok := raw.(ports.SignInRequestRepo[computers.SignInRequest]); ok {
						return r
					}
				}
			}
			if cs := stores.computers(); cs != nil {
				return cs.SignInRequests()
			}
			return nil
		},
		MCPServersLookup: func() ports.MCPServerRepo[mcpskills.MCPServer] {
			if a.Repos != nil {
				if raw, ok := a.Repos.Lookup(mcpskills.RepoNameMCPServers); ok {
					if r, ok := raw.(ports.MCPServerRepo[mcpskills.MCPServer]); ok {
						return r
					}
				}
			}
			if ms := stores.mcpSkills(); ms != nil {
				return ms.MCPServers()
			}
			return nil
		},
		TeachRecordingsLookup: func() ports.TeachRecordingRepo[mcpskills.TeachRecording] {
			if a.Repos != nil {
				if raw, ok := a.Repos.Lookup(mcpskills.RepoNameTeachRecordings); ok {
					if r, ok := raw.(ports.TeachRecordingRepo[mcpskills.TeachRecording]); ok {
						return r
					}
				}
			}
			if ms := stores.mcpSkills(); ms != nil {
				return ms.TeachRecordings()
			}
			return nil
		},
		SkillsLookup: func() ports.SkillRepo[mcpskills.Skill] {
			if a.Repos != nil {
				if raw, ok := a.Repos.Lookup(mcpskills.RepoNameSkills); ok {
					if r, ok := raw.(ports.SkillRepo[mcpskills.Skill]); ok {
						return r
					}
				}
			}
			if ms := stores.mcpSkills(); ms != nil {
				return ms.Skills()
			}
			return nil
		},
		DevicesLookup: func() ports.DeviceRepo[devices.Device] {
			if a.Repos != nil {
				if raw, ok := a.Repos.Lookup("devices.devices"); ok {
					if r, ok := raw.(ports.DeviceRepo[devices.Device]); ok {
						return r
					}
				}
			}
			if ds := stores.devices(); ds != nil {
				return ds.Devices
			}
			return nil
		},
		IdempotencyRepoLookup: func() ports.Repo[httpx.IdempotencyRecord] {
			if a.Repos != nil {
				return a.Repos.Idempotency
			}
			return nil
		},
		PlannedOperationsLookup: plannedLookup,
		CloudHandlerImplemented: func(op Operation) bool {
			return appServerImplementsOperation(a, op)
		},
		Notifier:       notifier,
		Clock:          a.Clock,
		Logger:         a.Logger,
		TracerProvider: tracerProvider,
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

	if a.Config.Role == app.RoleAPI {
		a.APIMiddlewares = append(a.APIMiddlewares, queue.Middleware())
	}

	if a.Config.Role == app.RoleHub {
		a.AddRoleRunner(app.RoleHub, func(ctx context.Context) error {
			// Re-verify OnAck hook on startup in case synccommands.WireCloud ran
			// after cloudoffline.WireApp in custom composition order.
			stores.hookCommandQueue(notifier)
			return notifier.Run(ctx)
		})
	}
}

var (
	genServerInterfaceType       = reflect.TypeOf((*gen.ServerInterface)(nil)).Elem()
	genStrictServerInterfaceType = reflect.TypeOf((*gen.StrictServerInterface)(nil)).Elem()
	genUnimplementedType         = reflect.TypeOf(gen.Unimplemented{})
	genPackagePath               = genUnimplementedType.PkgPath()
)

func operationMethodName(operationID string) string {
	id := strings.TrimSpace(operationID)
	if id == "" {
		return ""
	}
	return strings.ToUpper(id[:1]) + id[1:]
}

func appServerImplementsOperation(a *app.App, op Operation) bool {
	if a == nil {
		return false
	}
	methodName := operationMethodName(op.ID)
	if methodName == "" {
		return false
	}
	visited := make(map[uintptr]bool)
	if a.Server != nil && serverImplementsMethod(reflect.ValueOf(a.Server), methodName, visited) {
		return true
	}
	if a.StrictServer != nil && serverImplementsMethod(reflect.ValueOf(a.StrictServer), methodName, visited) {
		return true
	}
	return false
}

func typeDirectlyDeclaresMethod(t reflect.Type, methodName string) bool {
	if t == nil {
		return false
	}
	m, ok := t.MethodByName(methodName)
	if !ok {
		return false
	}
	fn := runtime.FuncForPC(m.Func.Pointer())
	if fn == nil {
		return false
	}
	file, _ := fn.FileLine(fn.Entry())
	if file == "<autogenerated>" {
		return false
	}
	if strings.Contains(fn.Name(), ".Unimplemented.") || strings.Contains(fn.Name(), "(*Unimplemented).") {
		return false
	}
	return true
}

func serverImplementsMethod(rv reflect.Value, methodName string, visited map[uintptr]bool) bool {
	for rv.IsValid() && rv.Kind() == reflect.Interface {
		if rv.IsNil() {
			return false
		}
		rv = rv.Elem()
	}
	if !rv.IsValid() {
		return false
	}

	rt := rv.Type()
	elemVal := rv
	elemType := rt
	if rt.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return false
		}
		ptr := rv.Pointer()
		if visited[ptr] {
			return false
		}
		visited[ptr] = true
		elemVal = rv.Elem()
		elemType = rt.Elem()
	}

	if elemType == genUnimplementedType {
		return false
	}

	// oapi-codegen's *gen.strictHandler implements every ServerInterface method
	// by delegating to its inner StrictServerInterface (ssi). Inspect only ssi
	// so partial strict adapters do not falsely claim unrelated routes.
	if elemType.Kind() == reflect.Struct && elemType.PkgPath() == genPackagePath && elemType.Name() == "strictHandler" {
		if ssi := elemVal.FieldByName("ssi"); ssi.IsValid() {
			return serverImplementsMethod(ssi, methodName, visited)
		}
		return false
	}

	if typeDirectlyDeclaresMethod(rt, methodName) {
		return true
	}
	if elemType != rt && typeDirectlyDeclaresMethod(elemType, methodName) {
		return true
	}

	if elemType.Kind() != reflect.Struct {
		return false
	}

	for i := 0; i < elemType.NumField(); i++ {
		sf := elemType.Field(i)
		ft := sf.Type
		follow := sf.Anonymous ||
			ft == genServerInterfaceType ||
			ft == genStrictServerInterfaceType
		if !follow {
			continue
		}
		if serverImplementsMethod(elemVal.Field(i), methodName, visited) {
			return true
		}
	}
	return false
}

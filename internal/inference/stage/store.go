package stage

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

const (
	// EnvStageTTLSeconds configures the default short-TTL lifetime in seconds
	// (default 120, clamped 30..300 per D-067).
	EnvStageTTLSeconds = "INFERENCE_STAGE_TTL_SECONDS"

	// EnvStageMaxBytes configures the maximum permitted staged prompt payload
	// length in bytes (default 1048576 = 1 MiB per D-067).
	EnvStageMaxBytes = "INFERENCE_STAGE_MAX_BYTES"

	stageValuePrefixVersion = "v1:"
	stageKeyPrefix          = "hugo:stage:sel:"
	consumedKeyPrefix       = "hugo:stage:sel:consumed:"

	consumeStatusExpired  int64 = 0
	consumeStatusOK       int64 = 1
	consumeStatusMismatch int64 = 2
	consumeStatusConsumed int64 = 3
)

// PutLuaScript atomically clears any stale consumed tombstone and stores the
// encrypted staged entry with its bounded TTL (using SET EX for whole-second
// TTLs and SET PX otherwise).
const PutLuaScript = `
redis.call('DEL', KEYS[2])
local ttl = tonumber(ARGV[2])
if ttl % 1000 == 0 then
  redis.call('SET', KEYS[1], ARGV[1], 'EX', math.floor(ttl / 1000))
else
  redis.call('SET', KEYS[1], ARGV[1], 'PX', ttl)
end
return 1
`

// ConsumeLuaScript atomically verifies the caller binding tag prefix before
// deleting the staged entry and writing a non-content consumed tombstone for
// the remaining TTL. Mismatched callers fail closed WITHOUT deleting KEYS[1]
// so the legitimate caller's single-use entry is never burned (D-067).
const ConsumeLuaScript = `
local val = redis.call('GET', KEYS[1])
if val then
  local prefix = ARGV[1]
  if string.sub(val, 1, #prefix) ~= prefix then
    return {2, ''}
  end
  local pttl = redis.call('PTTL', KEYS[1])
  redis.call('DEL', KEYS[1])
  if pttl == -1 then
    pttl = tonumber(ARGV[3]) or 0
  end
  if pttl and pttl > 0 then
    redis.call('SET', KEYS[2], ARGV[2], 'PX', pttl)
  end
  return {1, val}
end
local tomb = redis.call('GET', KEYS[2])
if tomb then
  if tomb ~= ARGV[2] then
    return {2, ''}
  end
  return {3, ''}
end
return {0, ''}
`

// EnvConfig holds parsed stage configuration from environment variables.
type EnvConfig struct {
	DefaultTTL time.Duration
	MaxBytes   int
}

// LoadEnvConfig parses INFERENCE_STAGE_TTL_SECONDS (default 120s, clamped
// 30..300s) and INFERENCE_STAGE_MAX_BYTES (default 1 MiB) from lookupEnv.
// Invalid non-integer or non-positive values fail closed naming only the key.
func LoadEnvConfig(lookupEnv func(string) (string, bool)) (EnvConfig, error) {
	cfg := EnvConfig{
		DefaultTTL: modelselect.DefaultStageTTL,
		MaxBytes:   modelselect.DefaultStageMaxBytes,
	}
	if lookupEnv == nil {
		return cfg, nil
	}

	if raw, ok := lookupEnv(EnvStageTTLSeconds); ok && strings.TrimSpace(raw) != "" {
		secs, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil || secs <= 0 {
			return EnvConfig{}, fmt.Errorf("%w: %s must be a positive integer", ports.ErrInvalidInput, EnvStageTTLSeconds)
		}
		cfg.DefaultTTL = modelselect.ClampStageTTL(time.Duration(secs) * time.Second)
	}

	if raw, ok := lookupEnv(EnvStageMaxBytes); ok && strings.TrimSpace(raw) != "" {
		maxBytes, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil || maxBytes <= 0 {
			return EnvConfig{}, fmt.Errorf("%w: %s must be a positive integer", ports.ErrInvalidInput, EnvStageMaxBytes)
		}
		cfg.MaxBytes = maxBytes
	}

	return cfg, nil
}

// StageKey returns the canonical Redis key for an active staged prompt entry
// per docs/spec/DOMAIN-FLOWS.md F22 and D-067.
func StageKey(accountID, selectionID string) string {
	return stageKeyPrefix + accountID + ":" + selectionID
}

// ConsumedKey returns the canonical Redis key for the non-content single-use
// consumed tombstone (storing only a 32-byte binding hash, zero prompt bytes).
func ConsumedKey(accountID, selectionID string) string {
	return consumedKeyPrefix + accountID + ":" + selectionID
}

// Config configures a Redis-backed KMS-encrypted StagedPromptStore.
type Config struct {
	Backend     RedisBackend
	Cipher      EnvelopeCipher
	Clock       ports.Clock
	DefaultTTL  time.Duration
	MaxBytes    int
	StageOps    telemetry.Int64Counter
	Logger      *slog.Logger
	ServiceName string
}

// Store implements pkg/ports/modelselect.StagedPromptStore over Redis using
// per-record KMS AEAD envelope encryption and atomic Lua compare-and-delete.
type Store struct {
	backend     RedisBackend
	cipher      EnvelopeCipher
	clock       ports.Clock
	defaultTTL  time.Duration
	maxBytes    int
	stageOps    telemetry.Int64Counter
	logger      *slog.Logger
	serviceName string
}

var _ modelselect.StagedPromptStore = (*Store)(nil)

// New constructs a validated Redis-backed StagedPromptStore.
func New(cfg Config) (*Store, error) {
	if cfg.Backend == nil {
		return nil, fmt.Errorf("%w: stage: redis backend must not be nil", ports.ErrInvalidInput)
	}
	if cfg.Cipher == nil {
		return nil, fmt.Errorf("%w: stage: envelope cipher must not be nil", ports.ErrInvalidInput)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	defaultTTL := modelselect.ClampStageTTL(cfg.DefaultTTL)
	maxBytes := cfg.MaxBytes
	if maxBytes <= 0 {
		maxBytes = modelselect.DefaultStageMaxBytes
	}
	log := cfg.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	svc := strings.TrimSpace(cfg.ServiceName)
	if svc == "" {
		svc = "hugo-cloud-api"
	}
	return &Store{
		backend:     cfg.Backend,
		cipher:      cfg.Cipher,
		clock:       clk,
		defaultTTL:  defaultTTL,
		maxBytes:    maxBytes,
		stageOps:    cfg.StageOps,
		logger:      log,
		serviceName: svc,
	}, nil
}

// DefaultTTL returns the effective default stage TTL (clamped 30..300s).
func (s *Store) DefaultTTL() time.Duration { return s.defaultTTL }

// MaxBytes returns the configured maximum staged prompt payload size in bytes.
func (s *Store) MaxBytes() int { return s.maxBytes }

// stagedRecord is the JSON structure encrypted inside the AEAD ciphertext
// envelope. None of its fields are ever written to Redis in plaintext.
type stagedRecord struct {
	SelectionID     string                      `json:"selection_id"`
	AccountID       string                      `json:"account_id"`
	BotID           string                      `json:"bot_id"`
	ConversationID  string                      `json:"conversation_id"`
	ActorUserID     string                      `json:"actor_user_id"`
	ModeRequested   modelselect.SelectionMode   `json:"mode_requested,omitempty"`
	ProfileID       string                      `json:"profile_id,omitempty"`
	ResolvedTarget  string                      `json:"resolved_target"`
	ReasoningEffort modelselect.ReasoningEffort `json:"reasoning_effort,omitempty"`
	PromptPayload   []byte                      `json:"prompt_payload,omitempty"`
	ContentType     string                      `json:"content_type,omitempty"`
	CreatedAt       time.Time                   `json:"created_at"`
	ExpiresAt       time.Time                   `json:"expires_at"`
}

func (r stagedRecord) toStagedPrompt() modelselect.StagedPrompt {
	var payload []byte
	if r.PromptPayload != nil {
		payload = slices.Clone(r.PromptPayload)
	}
	return modelselect.StagedPrompt{
		SelectionID:     r.SelectionID,
		AccountID:       r.AccountID,
		BotID:           r.BotID,
		ConversationID:  r.ConversationID,
		ActorUserID:     r.ActorUserID,
		ModeRequested:   r.ModeRequested,
		ProfileID:       r.ProfileID,
		ResolvedTarget:  r.ResolvedTarget,
		ReasoningEffort: r.ReasoningEffort,
		PromptPayload:   payload,
		ContentType:     r.ContentType,
		CreatedAt:       r.CreatedAt.UTC(),
		ExpiresAt:       r.ExpiresAt.UTC(),
	}
}

// Put envelope-encrypts entry with AAD (account_id, conversation_id, actor_id,
// selection_id) and writes it to Redis under hugo:stage:sel:<account_id>:<selection_id>
// with a clamped short TTL (30..300s).
func (s *Store) Put(ctx context.Context, entry modelselect.StagedPrompt, ttl time.Duration) (time.Time, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return time.Time{}, err
	}
	if entryAcct := strings.TrimSpace(entry.AccountID); entryAcct != "" && entryAcct != acct {
		return time.Time{}, fmt.Errorf("%w: entry account_id does not match context account", ports.ErrInvalidInput)
	}

	selID := strings.TrimSpace(entry.SelectionID)
	botID := strings.TrimSpace(entry.BotID)
	convID := strings.TrimSpace(entry.ConversationID)
	actorID := strings.TrimSpace(entry.ActorUserID)
	if selID == "" || botID == "" || convID == "" || actorID == "" {
		return time.Time{}, fmt.Errorf("%w: selection_id, bot_id, conversation_id, and actor_user_id are required", ports.ErrInvalidInput)
	}

	binding := StageBinding{
		AccountID:      acct,
		ConversationID: convID,
		ActorUserID:    actorID,
		SelectionID:    selID,
	}
	if err := binding.Validate(); err != nil {
		return time.Time{}, err
	}
	if _, err := modelselect.ParseModelRef(entry.ResolvedTarget); err != nil {
		return time.Time{}, err
	}
	if entry.ModeRequested != "" && !entry.ModeRequested.Valid() {
		return time.Time{}, fmt.Errorf("%w: invalid mode_requested %q", ports.ErrInvalidInput, entry.ModeRequested)
	}
	if entry.ReasoningEffort != "" && !entry.ReasoningEffort.Valid() {
		return time.Time{}, fmt.Errorf("%w: invalid reasoning_effort %q", ports.ErrInvalidInput, entry.ReasoningEffort)
	}
	if len(entry.PromptPayload) > s.maxBytes {
		return time.Time{}, modelselect.ErrStagePayloadTooLarge
	}

	effectiveTTL := s.defaultTTL
	if ttl > 0 {
		effectiveTTL = modelselect.ClampStageTTL(ttl)
	}

	now := s.clock.Now().UTC()
	expiresAt := now.Add(effectiveTTL)

	rec := stagedRecord{
		SelectionID:     selID,
		AccountID:       acct,
		BotID:           botID,
		ConversationID:  convID,
		ActorUserID:     actorID,
		ModeRequested:   entry.ModeRequested,
		ProfileID:       strings.TrimSpace(entry.ProfileID),
		ResolvedTarget:  entry.ResolvedTarget,
		ReasoningEffort: entry.ReasoningEffort,
		PromptPayload:   entry.PromptPayload,
		ContentType:     strings.TrimSpace(entry.ContentType),
		CreatedAt:       now,
		ExpiresAt:       expiresAt,
	}

	plainJSON, err := json.Marshal(rec)
	if err != nil {
		return time.Time{}, errors.New("stage: encode record failed")
	}
	defer zeroBytes(plainJSON)

	ciphertext, err := s.cipher.Seal(ctx, binding, plainJSON)
	if err != nil {
		s.logOp(ctx, slog.LevelWarn, "put", "encrypt_failed")
		return time.Time{}, err
	}

	encodedVal := stageValuePrefixVersion + binding.BindingTag() + ":" + base64.StdEncoding.EncodeToString(ciphertext)
	ttlMS := strconv.FormatInt(effectiveTTL.Milliseconds(), 10)

	keys := []string{StageKey(acct, selID), ConsumedKey(acct, selID)}
	if _, err := s.backend.Eval(ctx, PutLuaScript, keys, encodedVal, ttlMS); err != nil {
		s.logOp(ctx, slog.LevelWarn, "put", "redis_error")
		return time.Time{}, err
	}

	s.recordMetric(ctx, "put")
	s.logOp(ctx, slog.LevelInfo, "put", "ok")
	return expiresAt, nil
}

// Consume executes ConsumeLuaScript atomically to verify (account_id,
// conversation_id, actor_user_id, selection_id) before deleting the Redis key
// and decrypting the staged payload. Mismatched callers fail closed with
// ports.ErrNotFound without burning the legitimate caller's entry.
func (s *Store) Consume(ctx context.Context, req modelselect.StageConsumeRequest) (modelselect.StagedPrompt, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return modelselect.StagedPrompt{}, err
	}

	selID := strings.TrimSpace(req.SelectionID)
	convID := strings.TrimSpace(req.ConversationID)
	actorID := strings.TrimSpace(req.ActorUserID)
	binding := StageBinding{
		AccountID:      acct,
		ConversationID: convID,
		ActorUserID:    actorID,
		SelectionID:    selID,
	}
	if err := binding.Validate(); err != nil {
		return modelselect.StagedPrompt{}, err
	}

	tag := binding.BindingTag()
	prefix := stageValuePrefixVersion + tag + ":"
	fallbackTTLMS := strconv.FormatInt(s.defaultTTL.Milliseconds(), 10)
	keys := []string{StageKey(acct, selID), ConsumedKey(acct, selID)}

	reply, err := s.backend.Eval(ctx, ConsumeLuaScript, keys, prefix, tag, fallbackTTLMS)
	if err != nil {
		s.logOp(ctx, slog.LevelWarn, "consume", "redis_error")
		return modelselect.StagedPrompt{}, err
	}

	status, rawVal, err := parseConsumeReply(reply)
	if err != nil {
		s.logOp(ctx, slog.LevelWarn, "consume", "protocol_error")
		return modelselect.StagedPrompt{}, err
	}

	switch status {
	case consumeStatusExpired:
		s.recordMetric(ctx, "expired")
		s.logOp(ctx, slog.LevelInfo, "consume", "expired")
		return modelselect.StagedPrompt{}, modelselect.ErrStageExpired

	case consumeStatusMismatch:
		s.recordMetric(ctx, "miss")
		s.logOp(ctx, slog.LevelWarn, "consume", "mismatch")
		return modelselect.StagedPrompt{}, ports.ErrNotFound

	case consumeStatusConsumed:
		s.recordMetric(ctx, "miss")
		s.logOp(ctx, slog.LevelInfo, "consume", "already_consumed")
		return modelselect.StagedPrompt{}, modelselect.ErrStageConsumed

	case consumeStatusOK:
		if !strings.HasPrefix(rawVal, prefix) {
			s.recordMetric(ctx, "miss")
			s.logOp(ctx, slog.LevelWarn, "consume", "prefix_invalid")
			return modelselect.StagedPrompt{}, fmt.Errorf("stage: invalid envelope header: %w", ports.ErrNotFound)
		}
		ciphertext, decErr := base64.StdEncoding.DecodeString(rawVal[len(prefix):])
		if decErr != nil {
			s.recordMetric(ctx, "miss")
			s.logOp(ctx, slog.LevelWarn, "consume", "decode_failed")
			return modelselect.StagedPrompt{}, fmt.Errorf("stage: corrupted ciphertext: %w", ports.ErrNotFound)
		}

		plainJSON, openErr := s.cipher.Open(ctx, binding, ciphertext)
		if openErr != nil {
			s.recordMetric(ctx, "miss")
			s.logOp(ctx, slog.LevelWarn, "consume", "auth_failed")
			if errors.Is(openErr, ErrKMSUnavailable) {
				return modelselect.StagedPrompt{}, openErr
			}
			return modelselect.StagedPrompt{}, fmt.Errorf("stage: authentication failed: %w", ports.ErrNotFound)
		}
		defer zeroBytes(plainJSON)

		var rec stagedRecord
		if unmarshalErr := json.Unmarshal(plainJSON, &rec); unmarshalErr != nil {
			s.recordMetric(ctx, "miss")
			s.logOp(ctx, slog.LevelWarn, "consume", "unmarshal_failed")
			return modelselect.StagedPrompt{}, fmt.Errorf("stage: corrupted payload record: %w", ports.ErrNotFound)
		}

		if rec.AccountID != acct || rec.SelectionID != selID || rec.ConversationID != convID || rec.ActorUserID != actorID {
			s.recordMetric(ctx, "miss")
			s.logOp(ctx, slog.LevelWarn, "consume", "binding_mismatch")
			return modelselect.StagedPrompt{}, ports.ErrNotFound
		}

		if !rec.ExpiresAt.IsZero() && !s.clock.Now().UTC().Before(rec.ExpiresAt) {
			s.recordMetric(ctx, "expired")
			s.logOp(ctx, slog.LevelInfo, "consume", "expired")
			return modelselect.StagedPrompt{}, modelselect.ErrStageExpired
		}

		s.recordMetric(ctx, "consume")
		s.logOp(ctx, slog.LevelInfo, "consume", "ok")
		return rec.toStagedPrompt(), nil

	default:
		s.logOp(ctx, slog.LevelWarn, "consume", "unknown_status")
		return modelselect.StagedPrompt{}, errors.New("stage: unexpected redis consume status")
	}
}

// ExistsLuaScript performs a non-destructive read-only existence check on the
// active staged prompt key so callers (such as ModelSelector idempotency) can
// verify a staged entry has not been evicted or consumed.
const ExistsLuaScript = `
return redis.call('EXISTS', KEYS[1])
`

// Evict immediately deletes the staged entry and any consumed tombstone for
// selectionID within the caller's account. Evict is idempotent and increments
// hugo.inference.stage.ops{op="evict"}.
func (s *Store) Evict(ctx context.Context, selectionID string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	selID := strings.TrimSpace(selectionID)
	if selID == "" {
		return fmt.Errorf("%w: selection_id is required", ports.ErrInvalidInput)
	}
	if strings.ContainsAny(acct, " \t\r\n") || strings.ContainsAny(selID, " \t\r\n") {
		return fmt.Errorf("%w: account_id and selection_id must not contain whitespace or control characters", ports.ErrInvalidInput)
	}

	if _, err := s.backend.Del(ctx, StageKey(acct, selID), ConsumedKey(acct, selID)); err != nil {
		s.logOp(ctx, slog.LevelWarn, "evict", "redis_error")
		return err
	}

	s.recordMetric(ctx, "evict")
	s.logOp(ctx, slog.LevelInfo, "evict", "ok")
	return nil
}

// Exists reports whether an unexpired, unconsumed staged prompt entry currently
// exists in Redis for selectionID within the caller's account without
// consuming or decrypting it.
func (s *Store) Exists(ctx context.Context, selectionID string) (bool, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return false, err
	}
	selID := strings.TrimSpace(selectionID)
	if selID == "" {
		return false, fmt.Errorf("%w: selection_id is required", ports.ErrInvalidInput)
	}
	if strings.ContainsAny(acct, " \t\r\n") || strings.ContainsAny(selID, " \t\r\n") {
		return false, fmt.Errorf("%w: account_id and selection_id must not contain whitespace or control characters", ports.ErrInvalidInput)
	}

	reply, err := s.backend.Eval(ctx, ExistsLuaScript, []string{StageKey(acct, selID)})
	if err != nil {
		return false, err
	}
	n, ok := reply.(int64)
	if !ok {
		return false, errors.New("stage: unexpected exists script reply")
	}
	return n > 0, nil
}

func parseConsumeReply(reply any) (int64, string, error) {
	arr, ok := reply.([]any)
	if !ok || len(arr) < 2 {
		return 0, "", errors.New("stage: unexpected consume script reply")
	}
	code, ok := arr[0].(int64)
	if !ok {
		return 0, "", errors.New("stage: unexpected consume script status type")
	}
	var val string
	if arr[1] != nil {
		s, ok := arr[1].(string)
		if !ok {
			return 0, "", errors.New("stage: unexpected consume script payload type")
		}
		val = s
	}
	return code, val, nil
}

func (s *Store) recordMetric(ctx context.Context, op string) {
	// Zero entity IDs in metric attributes (docs/spec/OBSERVABILITY.md).
	s.stageOps.Add(ctx, 1, attribute.String("op", op))
}

func (s *Store) logOp(ctx context.Context, level slog.Level, op, outcome string) {
	if s.logger == nil {
		return
	}
	s.logger.LogAttrs(ctx, level, "infer.cap_mdl_stage",
		slog.String("service", s.serviceName),
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.ShortHash()),
		slog.String("op", op),
		slog.String("outcome", outcome),
	)
}

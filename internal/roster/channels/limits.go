// Package channels implements multi-bot channel conversations, routing
// (@mention, lead bot, and cheap-model auto routing), shared channel folders,
// and bot-to-bot turn limits with loop guard and @user escalation
// (docs/spec/DESIGN.md §17, docs/spec/DOMAIN-FLOWS.md F11).
package channels

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"unicode"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// Domain limits frozen in docs/spec/DESIGN.md §17 and docs/spec/DOMAIN-FLOWS.md F11.
const (
	// MinBots is the minimum number of bot members required in a channel.
	MinBots = 2

	// MaxBots is the maximum number of bot members allowed in a channel.
	MaxBots = 6

	// MaxRoundsPerPersonMessage caps bot-to-bot rounds triggered by a single person message.
	MaxRoundsPerPersonMessage = 3

	// MaxBotMessagesPerPersonMessage caps total bot messages triggered by a single person message.
	MaxBotMessagesPerPersonMessage = 10

	// DefaultLoopRepeatLimit is the number of occurrences of an equivalent normalized
	// bot message in a single exchange that triggers the loop guard.
	DefaultLoopRepeatLimit = 2

	// UserEscalationToken is the mention token bots write when they need a person to step in.
	UserEscalationToken = "@user"
)

// Sentinel errors returned by channel validation, routing, and limit enforcement.
var (
	// ErrBotCountOutOfRange is returned when a channel has fewer than MinBots or more than MaxBots bots.
	ErrBotCountOutOfRange = fmt.Errorf("%w: channel must have between %d and %d bots", ports.ErrInvalidInput, MinBots, MaxBots)

	// ErrInvalidRoutingMode is returned when a channel routing mode is not "lead" or "auto".
	ErrInvalidRoutingMode = fmt.Errorf("%w: invalid channel routing mode", ports.ErrInvalidInput)

	// ErrLeadBotRequired is returned when a channel using lead routing has no valid lead bot member.
	ErrLeadBotRequired = fmt.Errorf("%w: lead routing requires a lead_bot_id that is a bot member of the channel", ports.ErrInvalidInput)

	// ErrMemberNotFound is returned when a referenced bot or user is not a member of the channel.
	ErrMemberNotFound = fmt.Errorf("%w: channel member not found", ports.ErrNotFound)

	// ErrRoundLimitReached indicates the per-person-message bot round cap was reached.
	ErrRoundLimitReached = errors.New("channels: bot round limit reached")

	// ErrBotMessageLimitReached indicates the per-person-message bot message cap was reached.
	ErrBotMessageLimitReached = errors.New("channels: bot message limit reached")

	// ErrLoopDetected indicates the loop guard halted repetitive bot-to-bot replies.
	ErrLoopDetected = errors.New("channels: bot reply loop detected")

	// ErrEscalatedToUser indicates a bot wrote @user to escalate to a person.
	ErrEscalatedToUser = errors.New("channels: escalated to @user")
)

// StopReason explains why a channel exchange finished or halted after a person message.
type StopReason string

const (
	// StopReasonCompleted indicates the routed bot(s) finished with no further handoffs.
	StopReasonCompleted StopReason = "completed"

	// StopReasonRoundLimit indicates the exchange hit MaxRoundsPerPersonMessage.
	StopReasonRoundLimit StopReason = "round_limit"

	// StopReasonBotMessageLimit indicates the exchange hit MaxBotMessagesPerPersonMessage.
	StopReasonBotMessageLimit StopReason = "bot_message_limit"

	// StopReasonLoopDetected indicates the loop guard stopped repeated bot messages.
	StopReasonLoopDetected StopReason = "loop_detected"

	// StopReasonUserEscalation indicates a bot wrote @user to request human attention.
	StopReasonUserEscalation StopReason = "user_escalation"
)

// Limits configures channel membership and per-person-message bot exchange caps.
// Normalized values are strictly bounded by the spec safety caps (2..6 bots, <= 3 rounds, <= 10 bot messages).
type Limits struct {
	MinBots         int
	MaxBots         int
	MaxRounds       int
	MaxBotMessages  int
	LoopRepeatLimit int
}

// DefaultLimits returns the canonical HUGO channel limits from DESIGN.md §17.
func DefaultLimits() Limits {
	return Limits{
		MinBots:         MinBots,
		MaxBots:         MaxBots,
		MaxRounds:       MaxRoundsPerPersonMessage,
		MaxBotMessages:  MaxBotMessagesPerPersonMessage,
		LoopRepeatLimit: DefaultLoopRepeatLimit,
	}
}

// Normalize clamps unset or out-of-range values to safe bounds that never weaken
// the frozen specification caps (2..6 bots, at most 3 rounds, at most 10 bot messages).
func (l Limits) Normalize() Limits {
	out := l
	if out.MinBots < MinBots {
		out.MinBots = MinBots
	}
	if out.MaxBots <= 0 || out.MaxBots > MaxBots {
		out.MaxBots = MaxBots
	}
	if out.MinBots > out.MaxBots {
		out.MinBots = out.MaxBots
	}
	if out.MaxRounds <= 0 || out.MaxRounds > MaxRoundsPerPersonMessage {
		out.MaxRounds = MaxRoundsPerPersonMessage
	}
	if out.MaxBotMessages <= 0 || out.MaxBotMessages > MaxBotMessagesPerPersonMessage {
		out.MaxBotMessages = MaxBotMessagesPerPersonMessage
	}
	if out.LoopRepeatLimit < 2 {
		out.LoopRepeatLimit = DefaultLoopRepeatLimit
	}
	return out
}

// ValidateBotCount verifies that botCount falls within the configured [MinBots, MaxBots] bounds.
func (l Limits) ValidateBotCount(botCount int) error {
	norm := l.Normalize()
	if botCount < norm.MinBots || botCount > norm.MaxBots {
		return fmt.Errorf("%w: got %d (allowed %d..%d)", ErrBotCountOutOfRange, botCount, norm.MinBots, norm.MaxBots)
	}
	return nil
}

// LimitDecision reports whether a bot exchange may continue or must stop with a user-visible notice.
type LimitDecision struct {
	Allowed         bool
	Stop            bool
	Reason          StopReason
	Notice          string
	Err             error
	EscalatedToUser bool
	Round           int
	BotMessages     int
}

// ExchangeTracker enforces per-person-message bot turn limits (max 3 rounds,
// max 10 bot messages), loop guard repeat detection, and @user escalation.
// All methods are safe for concurrent use.
type ExchangeTracker struct {
	mu     sync.Mutex
	limits Limits

	round             int
	botMessages       int
	seenInRound       map[string]struct{}
	contentCounts     map[string]int
	botContentCounts  map[string]int
	emptyReplyCount   int
	stopped           bool
	stopReason        StopReason
	stopNotice        string
	lastEscalatedByID string
}

// NewExchangeTracker creates a fresh tracker for a single incoming person message.
func NewExchangeTracker(limits Limits) *ExchangeTracker {
	return &ExchangeTracker{
		limits:           limits.Normalize(),
		seenInRound:      make(map[string]struct{}),
		contentCounts:    make(map[string]int),
		botContentCounts: make(map[string]int),
	}
}

// Round returns the current 1-based round number (0 before any bot has spoken).
func (t *ExchangeTracker) Round() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.round
}

// BotMessages returns the number of bot messages sent so far in this exchange.
func (t *ExchangeTracker) BotMessages() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.botMessages
}

// CheckNextTurn evaluates whether botID is allowed to execute the next turn before
// dispatching a model run. It does not mutate counters until RecordBotMessage is called.
func (t *ExchangeTracker) CheckNextTurn(botID string) LimitDecision {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.stopped {
		return LimitDecision{
			Allowed:         false,
			Stop:            true,
			Reason:          t.stopReason,
			Notice:          t.stopNotice,
			Err:             stopReasonErr(t.stopReason),
			EscalatedToUser: t.stopReason == StopReasonUserEscalation,
			Round:           t.round,
			BotMessages:     t.botMessages,
		}
	}

	if t.botMessages >= t.limits.MaxBotMessages {
		notice := formatBotMessageLimitNotice(t.limits.MaxBotMessages)
		t.markStoppedLocked(StopReasonBotMessageLimit, notice)
		return LimitDecision{
			Allowed:     false,
			Stop:        true,
			Reason:      StopReasonBotMessageLimit,
			Notice:      notice,
			Err:         ErrBotMessageLimitReached,
			Round:       t.round,
			BotMessages: t.botMessages,
		}
	}

	nextRound := t.nextRoundForLocked(botID)
	if nextRound > t.limits.MaxRounds {
		notice := formatRoundLimitNotice(t.limits.MaxRounds)
		t.markStoppedLocked(StopReasonRoundLimit, notice)
		return LimitDecision{
			Allowed:     false,
			Stop:        true,
			Reason:      StopReasonRoundLimit,
			Notice:      notice,
			Err:         ErrRoundLimitReached,
			Round:       t.round,
			BotMessages: t.botMessages,
		}
	}

	return LimitDecision{
		Allowed:     true,
		Round:       nextRound,
		BotMessages: t.botMessages,
	}
}

// RecordBotMessage records a sent bot message and evaluates @user escalation,
// loop guard repeat detection, and the 10-bot-message hard cap.
func (t *ExchangeTracker) RecordBotMessage(botID, text string) LimitDecision {
	t.mu.Lock()
	defer t.mu.Unlock()

	botID = strings.TrimSpace(botID)
	nextRound := t.nextRoundForLocked(botID)
	if t.round == 0 || nextRound > t.round {
		t.round = nextRound
		clear(t.seenInRound)
	}
	if botID != "" {
		t.seenInRound[botID] = struct{}{}
	}
	t.botMessages++

	// 1. @user escalation always stops bot-to-bot continuation and notifies a person.
	if ContainsUserEscalation(text) {
		t.lastEscalatedByID = botID
		notice := "Escalated to @user: a bot requested human input. Bot replies are paused until you respond."
		t.markStoppedLocked(StopReasonUserEscalation, notice)
		return LimitDecision{
			Allowed:         false,
			Stop:            true,
			Reason:          StopReasonUserEscalation,
			Notice:          notice,
			Err:             ErrEscalatedToUser,
			EscalatedToUser: true,
			Round:           t.round,
			BotMessages:     t.botMessages,
		}
	}

	// 2. Loop guard detects repeated normalized replies (same bot or echo across bots)
	// and consecutive empty/mention-only pings.
	if t.detectLoopLocked(botID, text) {
		notice := "Bot exchange stopped by loop guard after detecting repeated replies. Reply to continue."
		t.markStoppedLocked(StopReasonLoopDetected, notice)
		return LimitDecision{
			Allowed:     false,
			Stop:        true,
			Reason:      StopReasonLoopDetected,
			Notice:      notice,
			Err:         ErrLoopDetected,
			Round:       t.round,
			BotMessages: t.botMessages,
		}
	}

	// 3. Hard cap on total bot messages per person message (default 10).
	if t.botMessages >= t.limits.MaxBotMessages {
		notice := formatBotMessageLimitNotice(t.limits.MaxBotMessages)
		t.markStoppedLocked(StopReasonBotMessageLimit, notice)
		return LimitDecision{
			Allowed:     false,
			Stop:        true,
			Reason:      StopReasonBotMessageLimit,
			Notice:      notice,
			Err:         ErrBotMessageLimitReached,
			Round:       t.round,
			BotMessages: t.botMessages,
		}
	}

	return LimitDecision{
		Allowed:     true,
		Round:       t.round,
		BotMessages: t.botMessages,
	}
}

func (t *ExchangeTracker) nextRoundForLocked(botID string) int {
	if t.round == 0 {
		return 1
	}
	if _, alreadySpoke := t.seenInRound[strings.TrimSpace(botID)]; alreadySpoke {
		return t.round + 1
	}
	return t.round
}

func (t *ExchangeTracker) detectLoopLocked(botID, text string) bool {
	norm := normalizeForLoopGuard(text)
	if norm == "" {
		t.emptyReplyCount++
		return t.emptyReplyCount >= t.limits.LoopRepeatLimit
	}
	t.emptyReplyCount = 0

	digest := hashString(norm)
	t.contentCounts[digest]++
	if t.contentCounts[digest] >= t.limits.LoopRepeatLimit {
		return true
	}

	botKey := botID + "\x00" + digest
	t.botContentCounts[botKey]++
	return t.botContentCounts[botKey] >= t.limits.LoopRepeatLimit
}

func (t *ExchangeTracker) markStoppedLocked(reason StopReason, notice string) {
	t.stopped = true
	t.stopReason = reason
	t.stopNotice = notice
}

// ContainsUserEscalation reports whether text contains a standalone @user escalation
// mention (case-insensitive) and ignores email addresses or longer handles like @username.
func ContainsUserEscalation(text string) bool {
	if text == "" {
		return false
	}
	runes := []rune(text)
	for i := 0; i < len(runes); i++ {
		if runes[i] != '@' {
			continue
		}
		if i > 0 && isEmailPrefixRune(runes[i-1]) {
			continue
		}
		if i+5 > len(runes) {
			continue
		}
		word := strings.ToLower(string(runes[i+1 : i+5]))
		if word != "user" {
			continue
		}
		if i+5 < len(runes) && isMentionTailRune(runes[i+5]) {
			continue
		}
		return true
	}
	return false
}

func isEmailPrefixRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '.' || r == '%' || r == '+' || r == '-'
}

func isMentionTailRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-'
}

// normalizeForLoopGuard strips @mentions, lowercases, drops punctuation, and collapses
// whitespace so trivially re-addressed or differently punctuated repeat replies are caught.
func normalizeForLoopGuard(text string) string {
	runes := []rune(text)
	var b strings.Builder
	b.Grow(len(text))

	inSpace := true
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if r == '@' && (i == 0 || !isEmailPrefixRune(runes[i-1])) {
			j := i + 1
			for j < len(runes) && isMentionTailRune(runes[j]) {
				j++
			}
			if j > i+1 {
				i = j - 1
				if !inSpace {
					b.WriteByte(' ')
					inSpace = true
				}
				continue
			}
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(unicode.ToLower(r))
			inSpace = false
		} else if !inSpace {
			b.WriteByte(' ')
			inSpace = true
		}
	}
	return strings.TrimSpace(b.String())
}

func hashString(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func formatBotMessageLimitNotice(maxMessages int) string {
	return fmt.Sprintf("Bot exchange stopped: reached the limit of %d bot messages per user message. Reply to continue.", maxMessages)
}

func formatRoundLimitNotice(maxRounds int) string {
	return fmt.Sprintf("Bot exchange stopped: reached the limit of %d bot rounds per user message. Reply to continue.", maxRounds)
}

func stopReasonErr(reason StopReason) error {
	switch reason {
	case StopReasonBotMessageLimit:
		return ErrBotMessageLimitReached
	case StopReasonRoundLimit:
		return ErrRoundLimitReached
	case StopReasonLoopDetected:
		return ErrLoopDetected
	case StopReasonUserEscalation:
		return ErrEscalatedToUser
	default:
		return nil
	}
}

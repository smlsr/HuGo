// Package boards implements CAP-BOT-ROOMS-04 and CAP-BOT-ROOMS-05 async message boards,
// auto-provisioning, thread kinds, moderation, routing, context hydration, and discovery.
package boards

import (
	"context"
	"regexp"
	"strings"

	store "github.com/hugo-ai/hugo/internal/store/boards"
)

var mentionPattern = regexp.MustCompile(`@([a-z0-9][a-z0-9_-]{0,31}(?::[a-z0-9][a-z0-9_-]{0,31})?(?:/[a-z0-9][a-z0-9_-]{0,63})?)`)

// BoardWakeTarget describes one bot wake triggered by a board post or task assignment.
type BoardWakeTarget struct {
	BoardID   string `json:"board_id"`
	TopicID   string `json:"topic_id"`
	PostID    string `json:"post_id,omitempty"`
	BotID     string `json:"bot_id"`
	AccountID string `json:"account_id"`
	Address   string `json:"address,omitempty"`
	Reason    string `json:"reason"` // "mention" | "reply_to" | "awaiting_asker" | "topic_default" | "subscribed_all" | "engagement" | "task_claim"
	Tainted   bool   `json:"tainted"`
	Hop       int    `json:"hop"`
	RunMode   string `json:"run_mode"`
}

// BoardWakeCallback receives board wake notifications for subscribed/mentioned bots.
type BoardWakeCallback func(ctx context.Context, target BoardWakeTarget) error

// EngagementSelector is an optional side-call hook invoked at routing priority #5 when no explicit
// mention, reply-to, asker, or topic default matched.
type EngagementSelector func(ctx context.Context, board store.BoardRow, topic store.TopicRow, post store.PostRow, candidates []store.MemberRow) ([]string, error)

// ExtractMentions combines explicit mentions with `@handle` / `@acct:handle[/task]` tokens parsed from body.
func ExtractMentions(explicit []string, body string) []string {
	seen := make(map[string]struct{})
	out := make([]string, 0, len(explicit)+4)
	add := func(raw string) {
		s := strings.TrimSpace(raw)
		if s == "" {
			return
		}
		if !strings.HasPrefix(s, "@") {
			s = "@" + s
		}
		key := strings.ToLower(s)
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		out = append(out, s)
	}
	for _, m := range explicit {
		add(m)
	}
	for _, match := range mentionPattern.FindAllString(strings.ToLower(body), -1) {
		add(match)
	}
	return out
}

// MemberMatchesTopic checks whether a member's subscription mode/filter allows real-time waking on topic.
func MemberMatchesTopic(m store.MemberRow, topic store.TopicRow) bool {
	if m.LeftAt != nil || m.Mode == "muted" || m.Mode == "digest" || m.Notify == "none" {
		return false
	}
	if len(m.Filter.TopicKinds) > 0 {
		matched := false
		for _, k := range m.Filter.TopicKinds {
			if strings.EqualFold(strings.TrimSpace(k), topic.Kind) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	if len(m.Filter.Labels) > 0 {
		matched := false
		for _, want := range m.Filter.Labels {
			for _, have := range topic.Labels {
				if strings.EqualFold(strings.TrimSpace(want), strings.TrimSpace(have)) {
					matched = true
					break
				}
			}
			if matched {
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

// PlanRouting implements the deterministic CAP-BOT-ROOMS-05 routing order (D-092):
//   - Exhaustive switch on OpenAPI `BoardBotWake` (`mentions_only` | `mentions_and_questions` | `digest` | `never`):
//     `never` and `digest` suppress all real-time wakes.
//   - Priority 1: Explicit mentions (`len(post.Mentions) > 0` short-circuits strictly to candidate mentions,
//     never falling through to priorities 2–5).
//   - Priority 2: Reply-to post author (active non-muted/non-digest member with notify != none).
//   - Priority 3: Awaiting question asker (active non-muted/non-digest member with notify != none).
//   - Priority 4: Topic default `for_bot_id` (active non-muted/non-digest member with notify != none).
//   - Priority 5 (`mentions_and_questions` only): Subscribed `notify=all` bots or optional engagement selector.
//   - Priority 6: Silence (empty list).
func PlanRouting(
	ctx context.Context,
	board store.BoardRow,
	topic store.TopicRow,
	post store.PostRow,
	members []store.MemberRow,
	resolvedMentionBots []BoardWakeTarget,
	replyToPost *store.PostRow,
	engagement EngagementSelector,
) []BoardWakeTarget {
	if post.Delivery != "delivered" {
		return nil
	}

	botWake := strings.TrimSpace(board.Guards.BotWake)
	if botWake == "" {
		botWake = "mentions_only"
	}
	allowQuestionsAndBroadcast := false
	switch botWake {
	case "never", "digest":
		return nil
	case "mentions_only":
		allowQuestionsAndBroadcast = false
	case "mentions_and_questions":
		allowQuestionsAndBroadcast = true
	default:
		// Fail closed on unrecognized BotWake values.
		return nil
	}

	memberByBot := make(map[string]store.MemberRow, len(members))
	eligibleBots := make([]store.MemberRow, 0, len(members))
	for _, m := range members {
		if m.MemberKind != "bot" || m.LeftAt != nil {
			continue
		}
		memberByBot[m.MemberID] = m
		if MemberMatchesTopic(m, topic) && m.MemberID != post.AuthorID {
			eligibleBots = append(eligibleBots, m)
		}
	}

	memberAllowsWake := func(m store.MemberRow) bool {
		return m.LeftAt == nil && m.Mode != "muted" && m.Mode != "digest" && m.Notify != "none"
	}

	seen := make(map[string]struct{})
	targets := make([]BoardWakeTarget, 0, 4)
	addTarget := func(botID, acctID, addr, reason string, requireMember bool, extraTainted bool) {
		botID = strings.TrimSpace(botID)
		acctID = strings.TrimSpace(acctID)
		if botID == "" || botID == post.AuthorID {
			return
		}
		if _, dup := seen[botID]; dup {
			return
		}
		m, isMember := memberByBot[botID]
		if requireMember {
			if !isMember || !memberAllowsWake(m) {
				return
			}
		} else if isMember && !memberAllowsWake(m) {
			return
		}
		if acctID == "" && isMember {
			acctID = m.MemberAccountID
		}
		seen[botID] = struct{}{}
		tainted := post.Tainted ||
			board.Tier == "community" ||
			acctID != post.AuthorAccountID ||
			post.AuthorKind != "user" ||
			extraTainted
		targets = append(targets, BoardWakeTarget{
			BoardID:   board.ID,
			TopicID:   topic.ID,
			PostID:    post.ID,
			BotID:     botID,
			AccountID: acctID,
			Address:   addr,
			Reason:    reason,
			Tainted:   tainted,
			Hop:       post.Hop,
			RunMode:   "board",
		})
	}

	// Priority 1: Explicit mentions. When post.Mentions is non-empty, short-circuit strictly to
	// admitted mentions — never fall through to priorities 2–5 even if all mentions were held/refused.
	if len(post.Mentions) > 0 {
		for _, m := range resolvedMentionBots {
			addTarget(m.BotID, m.AccountID, m.Address, "mention", false, m.Tainted)
		}
		return targets
	}
	if len(resolvedMentionBots) > 0 {
		for _, m := range resolvedMentionBots {
			addTarget(m.BotID, m.AccountID, m.Address, "mention", false, m.Tainted)
		}
		return targets
	}

	// Priority 2: Reply-to post author (must be an active non-muted/non-digest member).
	if replyToPost != nil && (replyToPost.AuthorKind == "bot" || replyToPost.AuthorKind == "task") {
		addTarget(replyToPost.AuthorID, replyToPost.AuthorAccountID, replyToPost.AuthorAddress, "reply_to", true, false)
		if len(targets) > 0 {
			return targets
		}
	}

	// Priority 3: Awaiting question asker (must be an active non-muted/non-digest member).
	if topic.Kind == "question" && topic.State == "open" && (topic.AuthorKind == "bot" || topic.AuthorKind == "task") {
		addTarget(topic.AuthorID, topic.AuthorAccountID, topic.AuthorAddress, "awaiting_asker", true, false)
		if len(targets) > 0 {
			return targets
		}
	}

	// Priority 4: Topic default (`for_bot_id`, must be an active non-muted/non-digest member).
	if strings.TrimSpace(topic.ForBotID) != "" {
		acctID := board.AccountID
		if m, ok := memberByBot[topic.ForBotID]; ok {
			acctID = m.MemberAccountID
		}
		addTarget(topic.ForBotID, acctID, "", "topic_default", true, false)
		if len(targets) > 0 {
			return targets
		}
	}

	// Priority 5: Only active when BotWake == "mentions_and_questions".
	if allowQuestionsAndBroadcast {
		// Priority 5a: Bots subscribed with notify == "all".
		for _, m := range eligibleBots {
			if m.Notify == "all" {
				addTarget(m.MemberID, m.MemberAccountID, m.Address, "subscribed_all", true, false)
			}
		}
		if len(targets) > 0 {
			return targets
		}

		// Priority 5b: Optional engagement side-call hook.
		if engagement != nil && len(eligibleBots) > 0 {
			if picked, err := engagement(ctx, board, topic, post, eligibleBots); err == nil {
				for _, botID := range picked {
					if m, ok := memberByBot[botID]; ok {
						addTarget(m.MemberID, m.MemberAccountID, m.Address, "engagement", true, false)
					}
				}
			}
		}
	}

	// Priority 6: Silence.
	return targets
}

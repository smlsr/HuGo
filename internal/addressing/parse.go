package addressing

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
)

var (
	// HandlePattern enforces lowercase DNS-like bot handles (`^[a-z][a-z0-9-]{1,31}$`).
	HandlePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{1,31}$`)

	// TaskSlugPattern enforces lowercase task slugs (`^[a-z][a-z0-9-]{1,47}$`, matching OpenAPI).
	TaskSlugPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{1,47}$`)

	// AccountSlugPattern enforces account slugs in cross-account addresses (`^[a-z][a-z0-9-]{1,39}$`, matching OpenAPI).
	AccountSlugPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{1,39}$`)

	// BoardSlugPattern enforces board slugs in `#board` / `#board/topic` addresses (`^[a-z][a-z0-9-]{1,47}$`, matching OpenAPI).
	BoardSlugPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{1,47}$`)
)

const (
	// MaxPeerCardLen caps peer_card length per OpenAPI and CR-018.
	MaxPeerCardLen = 280

	// MaxTaskNameLen caps human-readable task_name length (matching OpenAPI).
	MaxTaskNameLen = 80

	// DefaultDirectoryMaxChars is the default context budget for AddressResolver.Directory (D-084).
	DefaultDirectoryMaxChars = 8000
)

// ParsedKind classifies a parsed address.
type ParsedKind string

const (
	ParsedKindBot        ParsedKind = "bot"
	ParsedKindTask       ParsedKind = "task"
	ParsedKindBoard      ParsedKind = "board"
	ParsedKindBoardTopic ParsedKind = "board_topic"
)

// ParsedAddress is the normalized structural form of an address string.
type ParsedAddress struct {
	Raw         string
	Kind        ParsedKind
	AccountSlug string
	Handle      string
	TaskSlug    string
	BoardSlug   string
	TopicRef    string
}

// ValidateHandle validates a bot handle against HandlePattern.
func ValidateHandle(handle string) error {
	if !HandlePattern.MatchString(handle) {
		return fmt.Errorf("%w: handle must match ^[a-z][a-z0-9-]{1,31}$", ports.ErrInvalidInput)
	}
	return nil
}

// ValidateTaskSlug validates a task slug against TaskSlugPattern (`^[a-z][a-z0-9-]{1,47}$`).
func ValidateTaskSlug(slug string) error {
	if !TaskSlugPattern.MatchString(slug) {
		return fmt.Errorf("%w: task_slug must match ^[a-z][a-z0-9-]{1,47}$", ports.ErrInvalidInput)
	}
	return nil
}

// ValidateBoardSlug validates a board slug against BoardSlugPattern (`^[a-z][a-z0-9-]{1,47}$`).
func ValidateBoardSlug(slug string) error {
	if !BoardSlugPattern.MatchString(slug) {
		return fmt.Errorf("%w: board slug must match ^[a-z][a-z0-9-]{1,47}$", ports.ErrInvalidInput)
	}
	return nil
}

// ValidateTimezone validates an IANA timezone name (e.g. "America/New_York", "UTC").
func ValidateTimezone(tz string) error {
	tz = strings.TrimSpace(tz)
	if tz == "" {
		return nil
	}
	if strings.EqualFold(tz, "local") {
		return fmt.Errorf("%w: timezone must be an IANA timezone, not Local", ports.ErrInvalidInput)
	}
	if _, err := time.LoadLocation(tz); err != nil {
		return fmt.Errorf("%w: invalid IANA timezone %q", ports.ErrInvalidInput, tz)
	}
	return nil
}

// SlugifyTaskName turns a free-form task name into a valid TaskSlug matching `^[a-z][a-z0-9-]{1,47}$`.
func SlugifyTaskName(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	var b strings.Builder
	prevDash := false
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			prevDash = false
		default:
			if b.Len() > 0 && !prevDash {
				b.WriteByte('-')
				prevDash = true
			}
		}
		if b.Len() >= 48 {
			break
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "t-task"
	}
	if out[0] < 'a' || out[0] > 'z' || len(out) < 2 {
		out = "t-" + out
	}
	if len(out) > 48 {
		out = strings.TrimRight(out[:48], "-")
		if len(out) < 2 {
			return "t-task"
		}
	}
	return out
}

// CanonicalBotAddress formats `hugo:<account-slug>/bot/<handle>`.
func CanonicalBotAddress(accountSlug, handle string) string {
	return fmt.Sprintf("hugo:%s/bot/%s", strings.ToLower(strings.TrimSpace(accountSlug)), strings.ToLower(strings.TrimSpace(handle)))
}

// CanonicalTaskAddress formats `hugo:<account-slug>/bot/<handle>/task/<slug>`.
func CanonicalTaskAddress(accountSlug, handle, taskSlug string) string {
	return fmt.Sprintf("hugo:%s/bot/%s/task/%s",
		strings.ToLower(strings.TrimSpace(accountSlug)),
		strings.ToLower(strings.TrimSpace(handle)),
		strings.ToLower(strings.TrimSpace(taskSlug)),
	)
}

// FormatShortAddress renders `@handle`, `@handle/task`, `@acct:handle`, or `@acct:handle/task`.
func FormatShortAddress(accountSlug, handle, taskSlug string, crossAccount bool) string {
	base := "@" + strings.ToLower(strings.TrimSpace(handle))
	if crossAccount && strings.TrimSpace(accountSlug) != "" {
		base = "@" + strings.ToLower(strings.TrimSpace(accountSlug)) + ":" + strings.ToLower(strings.TrimSpace(handle))
	}
	if strings.TrimSpace(taskSlug) != "" {
		return base + "/" + strings.ToLower(strings.TrimSpace(taskSlug))
	}
	return base
}

// ParseAddress parses `@handle`, `@handle/task`, `@account:handle`, `@account:handle/task`,
// `#board`, `#board/topic`, or canonical `hugo:<account>/bot/<handle>[/task/<slug>]`.
func ParseAddress(raw string) (ParsedAddress, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ParsedAddress{}, fmt.Errorf("%w: address is required", ports.ErrInvalidInput)
	}

	// Canonical form: hugo:<account-slug>/bot/<handle>[/task/<task-slug>]
	if strings.HasPrefix(trimmed, "hugo:") {
		rest := strings.TrimPrefix(trimmed, "hugo:")
		parts := strings.Split(rest, "/")
		if len(parts) == 3 && parts[1] == "bot" {
			acct := strings.ToLower(parts[0])
			handle := strings.ToLower(parts[2])
			if !AccountSlugPattern.MatchString(acct) || !HandlePattern.MatchString(handle) {
				return ParsedAddress{}, fmt.Errorf("%w: invalid canonical bot address", ports.ErrInvalidInput)
			}
			return ParsedAddress{
				Raw:         trimmed,
				Kind:        ParsedKindBot,
				AccountSlug: acct,
				Handle:      handle,
			}, nil
		}
		if len(parts) == 5 && parts[1] == "bot" && parts[3] == "task" {
			acct := strings.ToLower(parts[0])
			handle := strings.ToLower(parts[2])
			taskSlug := strings.ToLower(parts[4])
			if !AccountSlugPattern.MatchString(acct) || !HandlePattern.MatchString(handle) || !TaskSlugPattern.MatchString(taskSlug) {
				return ParsedAddress{}, fmt.Errorf("%w: invalid canonical task address", ports.ErrInvalidInput)
			}
			return ParsedAddress{
				Raw:         trimmed,
				Kind:        ParsedKindTask,
				AccountSlug: acct,
				Handle:      handle,
				TaskSlug:    taskSlug,
			}, nil
		}
		return ParsedAddress{}, fmt.Errorf("%w: invalid canonical address", ports.ErrInvalidInput)
	}

	// Board form: #board or #board/topic
	if strings.HasPrefix(trimmed, "#") {
		rest := strings.TrimPrefix(trimmed, "#")
		parts := strings.SplitN(rest, "/", 2)
		boardSlug := strings.ToLower(strings.TrimSpace(parts[0]))
		if !BoardSlugPattern.MatchString(boardSlug) {
			return ParsedAddress{}, fmt.Errorf("%w: invalid board slug", ports.ErrInvalidInput)
		}
		if len(parts) == 1 || strings.TrimSpace(parts[1]) == "" {
			return ParsedAddress{
				Raw:       trimmed,
				Kind:      ParsedKindBoard,
				BoardSlug: boardSlug,
			}, nil
		}
		return ParsedAddress{
			Raw:       trimmed,
			Kind:      ParsedKindBoardTopic,
			BoardSlug: boardSlug,
			TopicRef:  strings.TrimSpace(parts[1]),
		}, nil
	}

	// Agent / task form: @[account:]handle[/task-slug]
	if !strings.HasPrefix(trimmed, "@") {
		return ParsedAddress{}, fmt.Errorf("%w: address must start with @, #, or hugo:", ports.ErrInvalidInput)
	}
	body := strings.TrimPrefix(trimmed, "@")
	if strings.ContainsAny(body, " \t\r\n") {
		return ParsedAddress{}, fmt.Errorf("%w: address must not contain whitespace", ports.ErrInvalidInput)
	}

	var acctSlug string
	if idx := strings.IndexByte(body, ':'); idx >= 0 {
		acctSlug = strings.ToLower(body[:idx])
		body = body[idx+1:]
		if !AccountSlugPattern.MatchString(acctSlug) {
			return ParsedAddress{}, fmt.Errorf("%w: invalid account slug in address", ports.ErrInvalidInput)
		}
	}

	parts := strings.Split(body, "/")
	if len(parts) > 2 {
		return ParsedAddress{}, fmt.Errorf("%w: address has too many path segments", ports.ErrInvalidInput)
	}
	handle := strings.ToLower(parts[0])
	if !HandlePattern.MatchString(handle) {
		return ParsedAddress{}, fmt.Errorf("%w: invalid bot handle in address", ports.ErrInvalidInput)
	}
	if len(parts) == 1 {
		return ParsedAddress{
			Raw:         trimmed,
			Kind:        ParsedKindBot,
			AccountSlug: acctSlug,
			Handle:      handle,
		}, nil
	}

	taskSlug := strings.ToLower(parts[1])
	if !TaskSlugPattern.MatchString(taskSlug) {
		return ParsedAddress{}, fmt.Errorf("%w: invalid task_slug in address", ports.ErrInvalidInput)
	}
	return ParsedAddress{
		Raw:         trimmed,
		Kind:        ParsedKindTask,
		AccountSlug: acctSlug,
		Handle:      handle,
		TaskSlug:    taskSlug,
	}, nil
}

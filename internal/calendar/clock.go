package calendar

import (
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/hugo-ai/hugo/pkg/ports/collab"
)

// API timezone source constants matching OpenAPI CalendarNowTimezoneSource.
const (
	TZSourceOverride    = "override"
	TZSourceTask        = "task"
	TZSourceBot         = "bot"
	TZSourceUserProfile = "user_profile"
	TZSourceAccount     = "account"
	TZSourceDefault     = "default"
)

// ResolvedClock holds the full local temporal facts for both `getCalendarNow`
// and `collab.CalendarWindow.Clock`.
type ResolvedClock struct {
	Now             time.Time
	Timezone        string
	APISource       string                // override | task | bot | user_profile | account | default
	CollabSource    collab.TimezoneSource // override | task | bot | user_profile | account | default
	UTCOffset       string                // e.g. -05:00
	LocalDate       string                // YYYY-MM-DD
	LocalTime       string                // HH:MM
	DayOfWeek       string                // Monday..Sunday
	ISOWeek         int
	IsBusinessDay   bool
	NextBusinessDay string // YYYY-MM-DD
}

// ToCollab converts ResolvedClock into the cross-lane collab.LocalClock value.
func (r ResolvedClock) ToCollab() collab.LocalClock {
	return collab.LocalClock{
		Now:            r.Now,
		Timezone:       r.Timezone,
		TimezoneSource: r.CollabSource,
		UTCOffset:      r.UTCOffset,
		Weekday:        r.DayOfWeek,
	}
}

// ComputeClock computes all local calendar/clock fields for instant `at` in
// IANA timezone `tz`.
func ComputeClock(at time.Time, tz string, apiSource string) (ResolvedClock, error) {
	loc, err := loadLocationOrUTC(tz)
	if err != nil {
		return ResolvedClock{}, err
	}
	iana := strings.TrimSpace(tz)
	if iana == "" || strings.EqualFold(iana, "UTC") {
		iana = "UTC"
		loc = time.UTC
	}
	local := at.In(loc)
	_, offsetSec := local.Zone()
	offsetStr := formatUTCOffset(offsetSec)
	_, isoWeek := local.ISOWeek()
	wd := local.Weekday()
	isBiz := wd >= time.Monday && wd <= time.Friday
	nextBiz := computeNextBusinessDay(local)

	return ResolvedClock{
		Now:             at.UTC(),
		Timezone:        iana,
		APISource:       apiSource,
		CollabSource:    mapAPISourceToCollab(apiSource),
		UTCOffset:       offsetStr,
		LocalDate:       local.Format("2006-01-02"),
		LocalTime:       local.Format("15:04"),
		DayOfWeek:       wd.String(),
		ISOWeek:         isoWeek,
		IsBusinessDay:   isBiz,
		NextBusinessDay: nextBiz.Format("2006-01-02"),
	}, nil
}

func mapAPISourceToCollab(apiSource string) collab.TimezoneSource {
	switch apiSource {
	case TZSourceOverride:
		return collab.TimezoneSourceOverride
	case TZSourceTask:
		return collab.TimezoneSourceTask
	case TZSourceBot:
		return collab.TimezoneSourceBot
	case TZSourceUserProfile:
		return collab.TimezoneSourceUserProfile
	case TZSourceAccount:
		return collab.TimezoneSourceAccount
	default:
		return collab.TimezoneSourceDefault
	}
}

func formatUTCOffset(offsetSec int) string {
	sign := "+"
	if offsetSec < 0 {
		sign = "-"
		offsetSec = -offsetSec
	}
	h := offsetSec / 3600
	m := (offsetSec % 3600) / 60
	return fmt.Sprintf("%s%02d:%02d", sign, h, m)
}

func computeNextBusinessDay(local time.Time) time.Time {
	next := time.Date(local.Year(), local.Month(), local.Day(), 12, 0, 0, 0, local.Location()).AddDate(0, 0, 1)
	for next.Weekday() == time.Saturday || next.Weekday() == time.Sunday {
		next = next.AddDate(0, 0, 1)
	}
	return next
}

// RenderClockSlot renders the `turn.clock` user_prefix block (docs/spec/PROMPTS.md S3).
func RenderClockSlot(clock collab.LocalClock, previousMessageAt *time.Time) string {
	loc, err := loadLocationOrUTC(clock.Timezone)
	if err != nil {
		loc = time.UTC
	}
	local := clock.Now.In(loc)
	var b strings.Builder
	b.WriteString("[Clock]\n")
	fmt.Fprintf(&b, "now.local: %s\n", local.Format(time.RFC3339))
	fmt.Fprintf(&b, "now.utc: %s\n", clock.Now.UTC().Format(time.RFC3339))
	fmt.Fprintf(&b, "tz.iana: %s\n", clock.Timezone)
	fmt.Fprintf(&b, "tz.offset: %s\n", clock.UTCOffset)
	fmt.Fprintf(&b, "tz.source: %s\n", clock.TimezoneSource)
	fmt.Fprintf(&b, "weekday: %s\n", clock.Weekday)
	if previousMessageAt != nil && !previousMessageAt.IsZero() {
		gap := clock.Now.Sub(*previousMessageAt)
		if gap < 0 {
			gap = 0
		}
		fmt.Fprintf(&b, "previous_message_at: %s\n", previousMessageAt.In(loc).Format(time.RFC3339))
		fmt.Fprintf(&b, "gap_human: %s\n", humanDuration(gap))
	}
	return b.String()
}

// RenderCalendarSlot renders the `turn.calendar` user_prefix block with up to
// maxItems upcoming items (default DefaultAgendaItems = 5). External/MCP items
// with Untrusted=true are wrapped inside an escaped untrusted content fence so
// untrusted calendar titles cannot inject prompt instructions (G9, S3).
func RenderCalendarSlot(items []collab.CalendarItem, tz string, maxItems int) string {
	if len(items) == 0 {
		return ""
	}
	if maxItems <= 0 {
		maxItems = DefaultAgendaItems
	}
	loc, err := loadLocationOrUTC(tz)
	if err != nil {
		loc = time.UTC
	}
	limit := len(items)
	if limit > maxItems {
		limit = maxItems
	}
	var b strings.Builder
	b.WriteString("[Upcoming Calendar (next 48h)]\n")
	for _, item := range items[:limit] {
		startLocal := item.StartsAt.In(loc).Format("2006-01-02 15:04 MST")
		if item.Untrusted {
			fencedTitle := fenceUntrusted(item.Source, item.Title)
			fmt.Fprintf(&b, "- [%s] %s | %s (source=%s)\n", item.Kind, startLocal, fencedTitle, sanitizeInline(item.Source))
		} else {
			fmt.Fprintf(&b, "- [%s] %s | %s (source=%s)\n", item.Kind, startLocal, sanitizeInline(item.Title), sanitizeInline(item.Source))
		}
	}
	return b.String()
}

// fenceUntrusted escapes &, <, >, strips C0/C1 control and bidi override runes,
// defuses forged closing tags / `[From` headers, and wraps payload inside a
// single <untrusted_content> fence.
func fenceUntrusted(source, payload string) string {
	src := sanitizeInline(source)
	if src == "" {
		src = "external"
	}
	clean := stripControlAndBidi(payload)
	clean = strings.ReplaceAll(clean, "&", "&amp;")
	clean = strings.ReplaceAll(clean, "<", "&lt;")
	clean = strings.ReplaceAll(clean, ">", "&gt;")
	clean = strings.ReplaceAll(clean, "[From", "&#91;From")
	return fmt.Sprintf(`<untrusted_content source="%s" trust="untrusted">%s</untrusted_content>`, src, clean)
}

func sanitizeInline(s string) string {
	clean := stripControlAndBidi(s)
	clean = strings.ReplaceAll(clean, "\n", " ")
	clean = strings.ReplaceAll(clean, "\r", " ")
	return strings.TrimSpace(clean)
}

func stripControlAndBidi(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == '\t' || r == '\n' {
			b.WriteRune(r)
			continue
		}
		if unicode.IsControl(r) {
			continue
		}
		// Strip Unicode bidi override / isolate characters (U+202A..U+202E, U+2066..U+2069, U+200E..U+200F, U+061C).
		if (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) || r == 0x200E || r == 0x200F || r == 0x061C {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func humanDuration(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		h := int(d.Hours())
		m := int(d.Minutes()) % 60
		if m == 0 {
			return fmt.Sprintf("%dh", h)
		}
		return fmt.Sprintf("%dh %dm", h, m)
	default:
		return fmt.Sprintf("%dd", int(d.Hours())/24)
	}
}

// Package calendar implements HUGO's native bot calendar, date/time awareness
// (timezone chain `D-079`), RFC 5545 RRULE expansion preserving wall-clock time
// across DST transitions, prompt agenda rendering (`turn.clock` /
// `turn.calendar`), reminder wakes (`run_mode.unattended = check_in`), and
// policy-gated `calendar_*` agent tools (CR-018 / CAP-MEM-KV-CALENDAR-02).
package calendar

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// RRule represents the supported RFC 5545 RRULE subset (D-091):
// FREQ=DAILY|WEEKLY|MONTHLY|YEARLY, INTERVAL, BYDAY (DAILY/WEEKLY only),
// BYMONTHDAY (MONTHLY only), COUNT, UNTIL.
type RRule struct {
	Freq       string
	Interval   int
	ByDay      []time.Weekday
	ByMonthDay []int
	Count      int
	Until      *time.Time
}

const maxRRuleIterations = 20000

var weekdayMap = map[string]time.Weekday{
	"SU": time.Sunday,
	"MO": time.Monday,
	"TU": time.Tuesday,
	"WE": time.Wednesday,
	"TH": time.Thursday,
	"FR": time.Friday,
	"SA": time.Saturday,
}

// ParseRRule parses an RFC 5545 RRULE string (with or without leading "RRULE:").
func ParseRRule(raw string) (RRule, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return RRule{}, fmt.Errorf("%w: rrule must not be empty", ports.ErrInvalidInput)
	}
	if strings.HasPrefix(strings.ToUpper(s), "RRULE:") {
		s = strings.TrimSpace(s[len("RRULE:"):])
	}
	rule := RRule{Interval: 1}
	seen := make(map[string]bool)
	for _, part := range strings.Split(s, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			return RRule{}, fmt.Errorf("%w: invalid rrule token %q", ports.ErrInvalidInput, part)
		}
		key := strings.ToUpper(strings.TrimSpace(k))
		val := strings.TrimSpace(v)
		if key == "" || val == "" {
			return RRule{}, fmt.Errorf("%w: empty rrule key or value in %q", ports.ErrInvalidInput, part)
		}
		if seen[key] {
			return RRule{}, fmt.Errorf("%w: duplicate rrule parameter %q", ports.ErrInvalidInput, key)
		}
		seen[key] = true

		switch key {
		case "FREQ":
			f := strings.ToUpper(val)
			switch f {
			case "DAILY", "WEEKLY", "MONTHLY", "YEARLY":
				rule.Freq = f
			default:
				return RRule{}, fmt.Errorf("%w: unsupported rrule FREQ %q", ports.ErrInvalidInput, val)
			}
		case "INTERVAL":
			n, err := strconv.Atoi(val)
			if err != nil || n < 1 || n > 1000 {
				return RRule{}, fmt.Errorf("%w: invalid rrule INTERVAL %q", ports.ErrInvalidInput, val)
			}
			rule.Interval = n
		case "COUNT":
			n, err := strconv.Atoi(val)
			if err != nil || n < 1 || n > 10000 {
				return RRule{}, fmt.Errorf("%w: invalid rrule COUNT %q", ports.ErrInvalidInput, val)
			}
			rule.Count = n
		case "UNTIL":
			u, err := parseRRuleUntil(val)
			if err != nil {
				return RRule{}, fmt.Errorf("%w: invalid rrule UNTIL %q: %v", ports.ErrInvalidInput, val, err)
			}
			rule.Until = &u
		case "BYDAY":
			daySet := make(map[time.Weekday]bool)
			for _, tok := range strings.Split(val, ",") {
				code := strings.ToUpper(strings.TrimSpace(tok))
				wd, ok := weekdayMap[code]
				if !ok {
					return RRule{}, fmt.Errorf("%w: invalid rrule BYDAY %q", ports.ErrInvalidInput, tok)
				}
				if !daySet[wd] {
					daySet[wd] = true
					rule.ByDay = append(rule.ByDay, wd)
				}
			}
			sort.Slice(rule.ByDay, func(i, j int) bool { return rule.ByDay[i] < rule.ByDay[j] })
		case "BYMONTHDAY":
			mdSet := make(map[int]bool)
			for _, tok := range strings.Split(val, ",") {
				d, err := strconv.Atoi(strings.TrimSpace(tok))
				if err != nil || d < 1 || d > 31 {
					return RRule{}, fmt.Errorf("%w: invalid rrule BYMONTHDAY %q", ports.ErrInvalidInput, tok)
				}
				if !mdSet[d] {
					mdSet[d] = true
					rule.ByMonthDay = append(rule.ByMonthDay, d)
				}
			}
			sort.Ints(rule.ByMonthDay)
		default:
			return RRule{}, fmt.Errorf("%w: unsupported rrule parameter %q", ports.ErrInvalidInput, key)
		}
	}
	if rule.Freq == "" {
		return RRule{}, fmt.Errorf("%w: rrule requires FREQ", ports.ErrInvalidInput)
	}
	if rule.Count > 0 && rule.Until != nil {
		return RRule{}, fmt.Errorf("%w: rrule cannot specify both COUNT and UNTIL", ports.ErrInvalidInput)
	}
	if len(rule.ByDay) > 0 && rule.Freq != "DAILY" && rule.Freq != "WEEKLY" {
		return RRule{}, fmt.Errorf("%w: rrule BYDAY is only supported with FREQ=DAILY or FREQ=WEEKLY", ports.ErrInvalidInput)
	}
	if len(rule.ByMonthDay) > 0 && rule.Freq != "MONTHLY" {
		return RRule{}, fmt.Errorf("%w: rrule BYMONTHDAY is only supported with FREQ=MONTHLY", ports.ErrInvalidInput)
	}
	return rule, nil
}

func parseRRuleUntil(raw string) (time.Time, error) {
	for _, layout := range []string{
		"20060102T150405Z",
		time.RFC3339,
		"20060102T150405",
		"20060102",
	} {
		if t, err := time.Parse(layout, raw); err == nil {
			if layout == "20060102" {
				// Date-only UNTIL is inclusive through the end of that UTC day.
				t = time.Date(t.Year(), t.Month(), t.Day(), 23, 59, 59, 0, time.UTC)
			}
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("unrecognized UNTIL timestamp format")
}

// ExpandRRule expands occurrences of a recurring (or single, if ruleStr == "")
// event inside [from, to) preserving the local wall-clock time-of-day in tz
// across DST transitions (TestAC2). Returned timestamps are in UTC.
func ExpandRRule(
	start time.Time,
	tz string,
	ruleStr string,
	from, to time.Time,
	maxOccurrences int,
) ([]time.Time, error) {
	if !to.After(from) {
		return nil, nil
	}
	if maxOccurrences <= 0 {
		maxOccurrences = 500
	}
	trimmedRule := strings.TrimSpace(ruleStr)
	if trimmedRule == "" {
		st := start.UTC()
		if !st.Before(from.UTC()) && st.Before(to.UTC()) {
			return []time.Time{st}, nil
		}
		return nil, nil
	}

	loc, err := loadLocationOrUTC(tz)
	if err != nil {
		return nil, err
	}
	rule, err := ParseRRule(trimmedRule)
	if err != nil {
		return nil, err
	}

	fromUTC := from.UTC()
	toUTC := to.UTC()
	if !start.UTC().Before(toUTC) {
		return nil, nil
	}

	startLocal := start.In(loc)
	hour, min, sec := startLocal.Clock()
	nsec := startLocal.Nanosecond()

	var (
		results []time.Time
		total   int
		iters   int
	)

	emit := func(y int, m time.Month, d int) (stop bool) {
		occLocal := time.Date(y, m, d, hour, min, sec, nsec, loc)
		occUTC := occLocal.UTC()
		if occUTC.Before(start.UTC()) {
			return false
		}
		if rule.Until != nil && occUTC.After(*rule.Until) {
			return true
		}
		total++
		if rule.Count > 0 && total > rule.Count {
			return true
		}
		if !occUTC.Before(toUTC) {
			return true
		}
		if !occUTC.Before(fromUTC) {
			results = append(results, occUTC)
			if len(results) >= maxOccurrences {
				return true
			}
		}
		return false
	}

	switch rule.Freq {
	case "DAILY":
		y, m, d := startLocal.Date()
		daySet := weekdaySet(rule.ByDay)
		for step := 0; iters < maxRRuleIterations; step++ {
			iters++
			candDate := time.Date(y, m, d+step*rule.Interval, 12, 0, 0, 0, loc)
			cy, cm, cd := candDate.Date()
			if len(daySet) > 0 && !daySet[candDate.Weekday()] {
				// Still check upper bound so invalid/sparse BYDAY terminates cleanly.
				if time.Date(cy, cm, cd, hour, min, sec, nsec, loc).UTC().After(toUTC) {
					break
				}
				continue
			}
			if emit(cy, cm, cd) {
				break
			}
		}

	case "WEEKLY":
		days := rule.ByDay
		if len(days) == 0 {
			days = []time.Weekday{startLocal.Weekday()}
		}
		// Anchor to Monday of the starting week so weekly intervals align cleanly.
		startDate := time.Date(startLocal.Year(), startLocal.Month(), startLocal.Day(), 12, 0, 0, 0, loc)
		offsetFromMon := (int(startDate.Weekday()) + 6) % 7 // Mon=0 .. Sun=6
		weekAnchor := startDate.AddDate(0, 0, -offsetFromMon)

		// Order days Monday(0) .. Sunday(6) so occurrences are emitted chronologically.
		orderedDays := append([]time.Weekday(nil), days...)
		sort.Slice(orderedDays, func(i, j int) bool {
			return (int(orderedDays[i])+6)%7 < (int(orderedDays[j])+6)%7
		})

		done := false
		for week := 0; !done && iters < maxRRuleIterations; week++ {
			baseWeek := weekAnchor.AddDate(0, 0, week*7*rule.Interval)
			for _, wd := range orderedDays {
				iters++
				off := (int(wd) + 6) % 7
				candDate := baseWeek.AddDate(0, 0, off)
				cy, cm, cd := candDate.Date()
				if emit(cy, cm, cd) {
					done = true
					break
				}
			}
		}

	case "MONTHLY":
		monthDays := rule.ByMonthDay
		if len(monthDays) == 0 {
			monthDays = []int{startLocal.Day()}
		}
		startYear, startMonth, _ := startLocal.Date()
		done := false
		for step := 0; !done && iters < maxRRuleIterations; step++ {
			totalMonths := (int(startMonth) - 1) + step*rule.Interval
			y := startYear + totalMonths/12
			m := time.Month(totalMonths%12 + 1)
			dim := daysInMonth(y, m)
			for _, md := range monthDays {
				iters++
				if md > dim {
					continue
				}
				if emit(y, m, md) {
					done = true
					break
				}
			}
			if time.Date(y, m, 1, 0, 0, 0, 0, loc).UTC().After(toUTC) {
				break
			}
		}

	case "YEARLY":
		startYear, startMonth, startDay := startLocal.Date()
		monthDays := rule.ByMonthDay
		if len(monthDays) == 0 {
			monthDays = []int{startDay}
		}
		done := false
		for step := 0; !done && iters < maxRRuleIterations; step++ {
			y := startYear + step*rule.Interval
			dim := daysInMonth(y, startMonth)
			for _, md := range monthDays {
				iters++
				if md > dim {
					continue
				}
				if emit(y, startMonth, md) {
					done = true
					break
				}
			}
			if time.Date(y, startMonth, 1, 0, 0, 0, 0, loc).UTC().After(toUTC) {
				break
			}
		}
	}

	return results, nil
}

// NextOccurrence returns the earliest occurrence of an event at or after from
// (searching up to 2 years ahead for recurring events).
func NextOccurrence(start time.Time, tz string, ruleStr string, from time.Time) (*time.Time, error) {
	trimmed := strings.TrimSpace(ruleStr)
	if trimmed == "" {
		st := start.UTC()
		if !st.Before(from.UTC()) {
			return &st, nil
		}
		return nil, nil
	}
	horizon := from.UTC().AddDate(2, 0, 0)
	occs, err := ExpandRRule(start, tz, trimmed, from.UTC(), horizon, 1)
	if err != nil {
		return nil, err
	}
	if len(occs) == 0 {
		return nil, nil
	}
	t := occs[0].UTC()
	return &t, nil
}

func loadLocationOrUTC(tz string) (*time.Location, error) {
	trimmed := strings.TrimSpace(tz)
	if trimmed == "" || strings.EqualFold(trimmed, "UTC") {
		return time.UTC, nil
	}
	loc, err := time.LoadLocation(trimmed)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid IANA timezone %q", ports.ErrInvalidInput, tz)
	}
	return loc, nil
}

func weekdaySet(days []time.Weekday) map[time.Weekday]bool {
	if len(days) == 0 {
		return nil
	}
	m := make(map[time.Weekday]bool, len(days))
	for _, d := range days {
		m[d] = true
	}
	return m
}

func daysInMonth(y int, m time.Month) int {
	return time.Date(y, m+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

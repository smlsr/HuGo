package calendar

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/pkg/ports"
)

func TestAuthorizeAndAudit_FailClosedNilGuards(t *testing.T) {
	ctx := context.Background()
	tc := ToolContext{AccountID: "01J0000000000000000000ACME", BotID: "01J0SEED0000000000000B0T01"}
	call := ports.ToolCall{ID: "c1", Name: ToolCalendarAdd}

	var nilTB *Toolbox
	if err := nilTB.authorizeAndAudit(ctx, tc, call, ports.ActionKindChange, "cal:1"); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("nil toolbox: want ErrPolicyDenied, got %v", err)
	}

	noPolicy := &Toolbox{}
	if err := noPolicy.authorizeAndAudit(ctx, tc, call, ports.ActionKindChange, "cal:1"); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("nil policy: want ErrPolicyDenied, got %v", err)
	}

	noAudit := &Toolbox{policy: ports.AllowAllPolicy{}}
	if err := noAudit.authorizeAndAudit(ctx, tc, call, ports.ActionKindChange, "cal:1"); !errors.Is(err, ErrAuditUnavailable) {
		t.Fatalf("nil audit: want ErrAuditUnavailable, got %v", err)
	}
}

type askOncePolicy struct{ calls int }

func (p *askOncePolicy) Decide(context.Context, ports.PolicyRequest) (ports.PolicyDecision, error) {
	p.calls++
	return ports.PolicyDecision{Outcome: ports.PolicyOutcomeAsk, Reason: "ask"}, nil
}

type noopAudit struct{}

func (noopAudit) Record(context.Context, audit.Entry) (approvals.AuditEvent, error) {
	return approvals.AuditEvent{}, nil
}

func TestCR024_ParseCalendarTimestampWallClock(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatalf("LoadLocation: %v", err)
	}

	cases := []struct {
		name string
		raw  string
		want time.Time
	}{
		{
			name: "rfc3339_preserved",
			raw:  "2026-12-15T14:30:00Z",
			want: time.Date(2026, 12, 15, 14, 30, 0, 0, time.UTC),
		},
		{
			name: "wall_clock_iso_seconds",
			raw:  "2026-12-15T09:30:00",
			want: time.Date(2026, 12, 15, 9, 30, 0, 0, ny).UTC(),
		},
		{
			name: "wall_clock_space_minutes",
			raw:  "2026-12-15 14:15",
			want: time.Date(2026, 12, 15, 14, 15, 0, 0, ny).UTC(),
		},
		{
			name: "date_only",
			raw:  "2026-12-15",
			want: time.Date(2026, 12, 15, 0, 0, 0, 0, ny).UTC(),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseCalendarTimestamp(tc.raw, "America/New_York")
			if err != nil {
				t.Fatalf("parseCalendarTimestamp(%q): %v", tc.raw, err)
			}
			if !got.Equal(tc.want) {
				t.Fatalf("got %s, want %s", got.Format(time.RFC3339), tc.want.Format(time.RFC3339))
			}
		})
	}
}

func TestCR024_PolicyApprovedSkipsSecondPrompt(t *testing.T) {
	ctx := context.Background()
	pol := &askOncePolicy{}
	tb := &Toolbox{policy: pol, audit: noopAudit{}}
	tc := ToolContext{
		AccountID:      "01J0000000000000000000ACME",
		BotID:          "01J0SEED0000000000000B0T01",
		PolicyApproved: true,
	}
	call := ports.ToolCall{ID: "c1", Name: ToolCalendarAdd}
	if err := tb.authorizeAndAudit(ctx, tc, call, ports.ActionKindChange, "cal:1"); err != nil {
		t.Fatalf("expected PolicyApproved to skip duplicate prompt, got %v", err)
	}
	if pol.calls != 0 {
		t.Fatalf("expected policy.Decide not to be re-invoked when PolicyApproved=true, got %d calls", pol.calls)
	}
}

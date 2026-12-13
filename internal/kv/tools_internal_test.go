package kv

import (
	"context"
	"errors"
	"testing"

	"github.com/hugo-ai/hugo/pkg/ports"
)

func TestAuthorizeAndAudit_FailClosedNilGuards(t *testing.T) {
	ctx := context.Background()
	tc := ToolContext{AccountID: "01J0000000000000000000ACME", BotID: "01J0SEED0000000000000B0T01"}
	call := ports.ToolCall{ID: "c1", Name: ToolKVSet}

	var nilTB *Toolbox
	if err := nilTB.authorizeAndAudit(ctx, tc, call, ports.ActionKindChange, "bot:k", false); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("nil toolbox: want ErrPolicyDenied, got %v", err)
	}

	noPolicy := &Toolbox{}
	if err := noPolicy.authorizeAndAudit(ctx, tc, call, ports.ActionKindChange, "bot:k", false); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("nil policy: want ErrPolicyDenied, got %v", err)
	}

	noAudit := &Toolbox{policy: ports.AllowAllPolicy{}}
	if err := noAudit.authorizeAndAudit(ctx, tc, call, ports.ActionKindChange, "bot:k", false); !errors.Is(err, ErrAuditUnavailable) {
		t.Fatalf("nil audit: want ErrAuditUnavailable, got %v", err)
	}
}

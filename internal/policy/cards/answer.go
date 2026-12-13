package cards

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/park"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/policy/cel"
	"github.com/hugo-ai/hugo/internal/policy/kinds"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/pkg/ports"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
)

// AnswerInput carries a person's response to an open approval card.
type AnswerInput struct {
	Kind           ports.ApprovalAnswerKind
	AnsweredBy     string
	Note           string
	AnsweredAt     time.Time
	Source         string
	Untrusted      bool
	Tainted        bool
	IdempotencyKey string
	Resume         *park.ResumeRequest
}

// AnswerResult captures the persisted approval, resulting grant or policy rule
// (when applicable), and any park.Result from resuming an asynchronously parked run.
type AnswerResult struct {
	Approval          approvals.Approval
	Answer            ports.ApprovalAnswer
	ConversationGrant *ConversationGrant
	PolicyRule        *approvals.PolicyRule
	ResumeResult      *park.Result
}

// ConversationGrant records an allow_conversation grant scoped strictly to a
// single tenant account, bot, conversation, tool, kind, and target.
type ConversationGrant struct {
	ApprovalID        string
	AccountID         string
	BotID             string
	ConversationID    string
	Tool              string
	Kind              ports.ActionKind
	Target            string
	Site              string
	Recipients        []string
	GrantedOnKindCard bool
	GrantedBy         string
	GrantedAt         time.Time
}

// Answer implements ports.Approvals.Answer.
func (s *Service) Answer(ctx context.Context, approvalID string, answer ports.ApprovalAnswer) error {
	kind := answer.Kind
	if kind == "" {
		if answer.Allowed {
			kind = ports.ApprovalAllowOnce
		} else {
			kind = ports.ApprovalDeny
		}
	}
	_, err := s.AnswerCard(ctx, approvalID, AnswerInput{
		Kind:       kind,
		AnsweredBy: answer.AnsweredBy,
		Note:       answer.Note,
		AnsweredAt: answer.AnsweredAt,
	})
	return err
}

// AnswerCard records a person's answer (`allow_once`, `allow_conversation`,
// `allow_always`, or `deny`) on an open approval card.
//
// Invariants enforced:
//   - Untrusted inputs (pages, emails, files, MCP results, bots, routines,
//     webhooks, or tainted runs) are rejected with ErrUntrustedAnswer and can
//     never answer an approval or create a grant (docs/spec/DOMAIN-FLOWS.md F2).
//   - Answering an already-answered card returns ErrAlreadyAnswered (`already_answered`)
//     and preserves the first answer untouched (AC-2).
//   - The audit row is written FIRST (fail-closed): if audit persistence fails,
//     no state changes, no grants are created, and the run does not resume.
//   - `allow_conversation` grants live strictly with the originating
//     (account, bot, conversation, tool, target) tuple and never reach another
//     conversation or another bot (AC-1).
//   - `allow_always` persists a validated CEL PolicyRule marked
//     `granted_on_kind_card = true` whenever the card was a kind card
//     (pay, send, publish, delete, share, credential_change, account_setting).
func (s *Service) AnswerCard(ctx context.Context, approvalID string, input AnswerInput) (AnswerResult, error) {
	ctx, span := s.tracer.Start(ctx, "policy.cards.answer")
	defer span.End()

	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "unauthenticated")
		return AnswerResult{}, err
	}

	approvalID = strings.TrimSpace(approvalID)
	if approvalID == "" {
		return AnswerResult{}, fmt.Errorf("%w: approval_id is required", ports.ErrInvalidInput)
	}

	if !isValidAnswerKind(input.Kind) {
		return AnswerResult{}, fmt.Errorf("%w: unsupported approval answer %q", ports.ErrInvalidInput, input.Kind)
	}

	if isUntrustedAnswer(input) {
		s.recordUntrustedAttempt(ctx, accountID, approvalID, input)
		span.SetStatus(codes.Error, CodeUntrustedAnswer)
		return AnswerResult{}, ErrUntrustedAnswer
	}

	lock := s.lockForCard(accountID, approvalID)
	lock.Lock()

	row, err := s.repo.Get(ctx, approvalID)
	if err != nil {
		lock.Unlock()
		if errors.Is(err, ports.ErrNotFound) || errors.Is(err, ports.ErrApprovalNotFound) {
			return AnswerResult{}, ErrNotFound
		}
		span.RecordError(err)
		span.SetStatus(codes.Error, "get_failed")
		return AnswerResult{}, err
	}
	if row.AccountID != accountID {
		lock.Unlock()
		return AnswerResult{}, ErrNotFound
	}

	if row.Status == approvals.ApprovalStatusAnswered {
		lock.Unlock()
		span.SetStatus(codes.Error, CodeAlreadyAnswered)
		return AnswerResult{}, ErrAlreadyAnswered
	}
	if row.Status == approvals.ApprovalStatusExpired {
		lock.Unlock()
		span.SetStatus(codes.Error, CodeApprovalExpired)
		return AnswerResult{}, ErrExpired
	}
	if row.Status != approvals.ApprovalStatusOpen {
		lock.Unlock()
		span.SetStatus(codes.Error, CodeAlreadyAnswered)
		return AnswerResult{}, ErrAlreadyAnswered
	}

	card := decodeCard(row)
	now := input.AnsweredAt.UTC()
	if now.IsZero() {
		now = s.clock.Now().UTC()
	}

	if card.ExpiresAt != nil && !now.Before(*card.ExpiresAt) {
		lock.Unlock()
		if _, expErr := s.expireCard(ctx, approvalID); expErr != nil && !errors.Is(expErr, ErrAlreadyAnswered) {
			return AnswerResult{}, expErr
		}
		span.SetStatus(codes.Error, CodeApprovalExpired)
		return AnswerResult{}, ErrExpired
	}

	actionKind := ports.ActionKind(row.Kind)
	kindCard := card.Detail.KindCard || actionKind.AlwaysAsks()
	answeredBy := normalizeAnsweredBy(input.AnsweredBy)
	note := scrubAndTruncate(input.Note, maxFieldRunes, s.knownSecrets)

	var newRule *approvals.PolicyRule
	if input.Kind == ports.ApprovalAllowAlways {
		if s.rules == nil {
			lock.Unlock()
			return AnswerResult{}, fmt.Errorf("%w: policy rule repository is required for allow_always", ports.ErrInvalidInput)
		}
		builtRule, ruleErr := buildAlwaysRule(accountID, row, card.Detail, kindCard, answeredBy, now)
		if ruleErr != nil {
			lock.Unlock()
			span.RecordError(ruleErr)
			span.SetStatus(codes.Error, "rule_build_failed")
			return AnswerResult{}, ruleErr
		}
		newRule = &builtRule
	}

	// Audit row is written FIRST (fail-closed) before any grant or resume.
	if s.audit != nil {
		auditRuleID := card.Detail.RuleID
		if newRule != nil {
			auditRuleID = newRule.RuleID
		}
		if _, err := s.audit.Record(ctx, audit.Entry{
			AccountID: accountID,
			Actor:     auditActorForHuman(answeredBy),
			BotID:     card.Detail.BotID,
			RunID:     row.RunID,
			Tool:      nonEmpty(card.Detail.Tool, "approval_answer"),
			Kind:      actionKind,
			Target:    card.Detail.Target,
			RuleID:    auditRuleID,
			Outcome:   "approval_" + string(input.Kind),
			Secrets:   s.knownSecrets,
		}); err != nil {
			lock.Unlock()
			span.RecordError(err)
			span.SetStatus(codes.Error, "audit_unavailable")
			return AnswerResult{}, err
		}
	}

	if note != "" {
		card.Detail.Note = note
		if detailBytes, mErr := json.Marshal(card.Detail); mErr == nil {
			row.Detail = approvals.JSONBytes(detailBytes)
		}
	}

	updatedRow, err := s.persistAnswer(ctx, row, string(input.Kind), answeredBy, now, newRule)
	if err != nil {
		lock.Unlock()
		if errors.Is(err, ports.ErrConflict) || errors.Is(err, ports.ErrApprovalAlreadyAnswered) {
			span.SetStatus(codes.Error, CodeAlreadyAnswered)
			return AnswerResult{}, ErrAlreadyAnswered
		}
		span.RecordError(err)
		span.SetStatus(codes.Error, "persist_failed")
		return AnswerResult{}, err
	}

	var convGrant *ConversationGrant
	if input.Kind == ports.ApprovalAllowConversation {
		g := ConversationGrant{
			ApprovalID:        updatedRow.ID,
			AccountID:         accountID,
			BotID:             card.Detail.BotID,
			ConversationID:    card.Detail.ConversationID,
			Tool:              card.Detail.Tool,
			Kind:              actionKind,
			Target:            card.Detail.Target,
			Site:              card.Detail.Site,
			Recipients:        slices.Clone(card.Detail.Recipients),
			GrantedOnKindCard: kindCard,
			GrantedBy:         answeredBy,
			GrantedAt:         now,
		}
		s.addConversationGrant(g)
		convGrant = &g
	}
	lock.Unlock()

	ans := ports.ApprovalAnswer{
		ApprovalID: updatedRow.ID,
		Allowed:    input.Kind.Allowed(),
		Kind:       input.Kind,
		AnsweredBy: answeredBy,
		AnsweredAt: now,
		Note:       note,
	}

	if s.events != nil {
		ev := gen.ApprovalAnsweredEvent{
			ID:         updatedRow.ID,
			Kind:       updatedRow.Kind,
			Summary:    updatedRow.Summary,
			Answer:     string(input.Kind),
			AnsweredAt: now.Format(time.RFC3339Nano),
			AnsweredBy: answeredBy,
			Note:       note,
		}
		if _, err := s.events.Append(ctx, eventlog.AppendRequest{
			Event:          ev,
			BotID:          card.Detail.BotID,
			ConversationID: card.Detail.ConversationID,
			RunID:          updatedRow.RunID,
		}); err != nil {
			span.RecordError(err)
			s.logEvent(ctx, accountID, card.Detail.BotID, updatedRow.RunID, "answered_event_failed")
		}
	}

	s.recordMetrics(ctx, updatedRow.Kind, string(input.Kind), waitSeconds(updatedRow.CreatedAt, now))
	span.SetAttributes(
		attribute.String("policy.kind", updatedRow.Kind),
		attribute.String("policy.answer", string(input.Kind)),
		attribute.Bool("policy.kind_card", kindCard),
	)
	s.logEvent(ctx, accountID, card.Detail.BotID, updatedRow.RunID, string(input.Kind))

	notified := s.notifyWaiters(updatedRow.ID, waiterOutcome{answer: ans})

	var resumeRes *park.Result
	if !notified && s.parker != nil {
		resumeReq := park.ResumeRequest{
			RunID:          updatedRow.RunID,
			WaitID:         updatedRow.ID,
			AccountID:      accountID,
			IdempotencyKey: input.IdempotencyKey,
			Approval:       &ans,
		}
		if input.Resume != nil {
			resumeReq.Secrets = input.Resume.Secrets
			resumeReq.Workspace = input.Resume.Workspace
			resumeReq.Compact = input.Resume.Compact
			if resumeReq.IdempotencyKey == "" {
				resumeReq.IdempotencyKey = input.Resume.IdempotencyKey
			}
		}
		res, rErr := s.parker.Resume(ctx, resumeReq)
		if rErr != nil && !errors.Is(rErr, ports.ErrNotFound) {
			return AnswerResult{
				Approval:          updatedRow,
				Answer:            ans,
				ConversationGrant: convGrant,
				PolicyRule:        newRule,
			}, rErr
		}
		resumeRes = res
	}

	return AnswerResult{
		Approval:          updatedRow,
		Answer:            ans,
		ConversationGrant: convGrant,
		PolicyRule:        newRule,
		ResumeResult:      resumeRes,
	}, nil
}

// RulesFor implements engine.RuleProvider, combining persisted PolicyRules from
// PolicyRuleRepo with active ConversationGrants matching req's exact
// (account_id, bot_id, conversation_id, tool, kind, target) tuple.
func (s *Service) RulesFor(ctx context.Context, req ports.PolicyRequest) (*cel.RuleSet, error) {
	accountID := strings.TrimSpace(req.AccountID)
	if accountID == "" {
		if ctxAcct, ok := ports.AccountFromContext(ctx); ok {
			accountID = ctxAcct
		}
	}
	if accountID == "" {
		return nil, ports.ErrMissingAccount
	}
	ctx = ports.WithAccount(ctx, accountID)

	reqKind := req.Kind
	if reqKind == "" {
		reqKind = kinds.Classify(kinds.FromToolCall(req.Call, nil), nil)
	}
	reqArgs := decodeArgsMap(req.Call.Arguments)
	reqTarget := canonicalTargetFromPolicyRequest(req)
	reqSite := normalizeSite(req.Site)
	if reqSite == "" {
		reqSite = normalizeSite(firstNonEmpty(
			argString(reqArgs, "site", "domain", "host"),
			hostFromURL(argString(reqArgs, "url", "page_url", "href", "endpoint")),
		))
	}
	reqRecipients := normalizeRecipients(req.Recipients)
	if len(reqRecipients) == 0 {
		reqRecipients = extractRecipients(reqArgs, nil)
	}

	var specs []cel.RuleSpec

	if s.rules != nil {
		cursor := ""
		seen := make(map[string]struct{})
		for {
			page, err := s.rules.List(ctx, ports.ListOpts{
				Cursor: cursor,
				Limit:  ports.MaxPageLimit,
			})
			if err != nil {
				return nil, err
			}
			for _, rec := range page.Items {
				if rec.AccountID != accountID {
					continue
				}
				if !ruleTargetMatches(rec, reqTarget) {
					continue
				}
				scope, sErr := cel.CanonicalizeScope(rec.Scope)
				if sErr != nil {
					continue
				}
				outcome, oErr := cel.ParseOutcome(rec.Then)
				if oErr != nil {
					continue
				}
				reason := ""
				if rec.Reason != nil {
					reason = *rec.Reason
				}
				specs = append(specs, cel.RuleSpec{
					ID:                rec.RuleID,
					RecordID:          rec.ID,
					Scope:             scope,
					RawScope:          rec.Scope,
					When:              rec.WhenCEL,
					Then:              outcome,
					RawThen:           rec.Then,
					Reason:            reason,
					GrantedOnKindCard: rec.GrantedOnKindCard,
					Version:           rec.Version,
					Source:            "policy_rules",
				})
			}
			if page.NextCursor == "" {
				break
			}
			if _, dup := seen[page.NextCursor]; dup {
				break
			}
			seen[page.NextCursor] = struct{}{}
			cursor = page.NextCursor
		}
	}

	if s.durableConvGrants && s.repo != nil && strings.TrimSpace(req.ConversationID) != "" {
		s.hydrateConversationGrantsFromRepo(ctx, accountID, req.BotID, req.ConversationID)
	}

	grants := s.matchingConversationGrants(accountID, req.BotID, req.ConversationID, req.Call.Name, reqKind, reqTarget, reqSite, reqRecipients)
	for _, g := range grants {
		// matchingConversationGrants already verified (account, bot, conversation,
		// tool, kind, target, site, recipients); keep the CEL expression scoped
		// to the canonical action fields populated by engine.Engine.
		expr := buildGrantCELExpression(g.BotID, g.Tool, g.Kind, "", nil)
		specs = append(specs, cel.RuleSpec{
			ID:                "conv_grant:" + g.ApprovalID,
			RecordID:          g.ApprovalID,
			Scope:             cel.ScopeConversation,
			RawScope:          string(cel.ScopeConversation),
			When:              expr,
			Then:              ports.PolicyOutcomeAllow,
			RawThen:           "allow",
			Reason:            "conversation grant from approval " + g.ApprovalID,
			GrantedOnKindCard: g.GrantedOnKindCard,
			Source:            "conversation_grant",
		})
	}

	if len(specs) == 0 {
		return nil, nil
	}
	return cel.CompileFailClosed(specs)
}

// ConversationGrants returns a snapshot of active conversation grants for the
// specified (accountID, botID, conversationID) tuple.
func (s *Service) ConversationGrants(accountID, botID, conversationID string) []ConversationGrant {
	key := conversationKey{
		accountID:      strings.TrimSpace(accountID),
		botID:          strings.TrimSpace(botID),
		conversationID: strings.TrimSpace(conversationID),
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.grants[key]
	if len(list) == 0 {
		return nil
	}
	out := make([]ConversationGrant, len(list))
	for i, g := range list {
		g.Recipients = slices.Clone(g.Recipients)
		out[i] = g
	}
	return out
}

// ClearConversation removes all in-memory conversation grants when a
// conversation is cleared or ends.
func (s *Service) ClearConversation(accountID, botID, conversationID string) {
	key := conversationKey{
		accountID:      strings.TrimSpace(accountID),
		botID:          strings.TrimSpace(botID),
		conversationID: strings.TrimSpace(conversationID),
	}
	s.mu.Lock()
	delete(s.grants, key)
	s.mu.Unlock()
}

type atomicAnswerWithDetailer interface {
	AnswerWithDetail(ctx context.Context, id, answer, answeredBy string, answeredAt time.Time, detail approvals.JSONBytes) (approvals.Approval, error)
}

func (s *Service) persistAnswer(
	ctx context.Context,
	row approvals.Approval,
	answer string,
	answeredBy string,
	answeredAt time.Time,
	newRule *approvals.PolicyRule,
) (approvals.Approval, error) {
	var updated approvals.Approval

	runWrite := func(txCtx context.Context) error {
		if awd, ok := s.repo.(atomicAnswerWithDetailer); ok {
			res, err := awd.AnswerWithDetail(txCtx, row.ID, answer, answeredBy, answeredAt, row.Detail)
			if err != nil {
				return err
			}
			updated = res
		} else if aa, ok := s.repo.(atomicAnswerer); ok {
			res, err := aa.Answer(txCtx, row.ID, answer, answeredBy, answeredAt)
			if err != nil {
				return err
			}
			// Preserve updated detail (e.g. note) when present.
			if len(row.Detail) > 0 && string(row.Detail) != string(res.Detail) {
				res.Detail = row.Detail
				if putErr := s.repo.Put(txCtx, res); putErr != nil {
					return putErr
				}
			}
			updated = res
		} else {
			current, err := s.repo.Get(txCtx, row.ID)
			if err != nil {
				return err
			}
			if current.Status != approvals.ApprovalStatusOpen {
				return ErrAlreadyAnswered
			}
			ansCopy := answer
			byCopy := answeredBy
			atCopy := answeredAt.UTC()
			current.Status = approvals.ApprovalStatusAnswered
			current.Answer = &ansCopy
			current.AnsweredBy = &byCopy
			current.AnsweredAt = &atCopy
			if len(row.Detail) > 0 {
				current.Detail = row.Detail
			}
			if err := s.repo.Put(txCtx, current); err != nil {
				return err
			}
			updated = current
		}

		if newRule != nil {
			if err := s.rules.Put(txCtx, *newRule); err != nil {
				return err
			}
		}
		return nil
	}

	if s.tx != nil {
		if err := s.tx.InTx(ctx, runWrite); err != nil {
			return approvals.Approval{}, err
		}
		return updated, nil
	}
	if err := runWrite(ctx); err != nil {
		return approvals.Approval{}, err
	}
	return updated, nil
}

// RecordConversationGrantFromApproval reconstructs and registers an in-memory
// ConversationGrant from a persisted answered allow_conversation approval row.
// Safe to call repeatedly; deduplicates by ApprovalID.
func (s *Service) RecordConversationGrantFromApproval(row approvals.Approval) *ConversationGrant {
	if s == nil || row.Status != approvals.ApprovalStatusAnswered || row.Answer == nil {
		return nil
	}
	if strings.TrimSpace(*row.Answer) != string(ports.ApprovalAllowConversation) {
		return nil
	}
	card := decodeCard(row)
	actionKind := ports.ActionKind(row.Kind)
	kindCard := card.Detail.KindCard || actionKind.AlwaysAsks()
	answeredBy := ""
	if row.AnsweredBy != nil {
		answeredBy = strings.TrimSpace(*row.AnsweredBy)
	}
	answeredAt := row.CreatedAt
	if row.AnsweredAt != nil {
		answeredAt = row.AnsweredAt.UTC()
	}
	g := ConversationGrant{
		ApprovalID:        row.ID,
		AccountID:         strings.TrimSpace(row.AccountID),
		BotID:             strings.TrimSpace(card.Detail.BotID),
		ConversationID:    strings.TrimSpace(card.Detail.ConversationID),
		Tool:              strings.TrimSpace(card.Detail.Tool),
		Kind:              actionKind,
		Target:            strings.TrimSpace(card.Detail.Target),
		Site:              strings.TrimSpace(card.Detail.Site),
		Recipients:        slices.Clone(card.Detail.Recipients),
		GrantedOnKindCard: kindCard,
		GrantedBy:         answeredBy,
		GrantedAt:         answeredAt,
	}
	s.addConversationGrant(g)
	return &g
}

func (s *Service) hydrateConversationGrantsFromRepo(ctx context.Context, accountID, botID, conversationID string) {
	cursor := ""
	seen := make(map[string]struct{})
	for {
		page, err := s.repo.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
			Filter: map[string]string{"status": approvals.ApprovalStatusAnswered},
		})
		if err != nil {
			return
		}
		for _, row := range page.Items {
			if row.AccountID != accountID || row.Answer == nil || strings.TrimSpace(*row.Answer) != string(ports.ApprovalAllowConversation) {
				continue
			}
			card := decodeCard(row)
			if strings.TrimSpace(card.Detail.BotID) != strings.TrimSpace(botID) ||
				strings.TrimSpace(card.Detail.ConversationID) != strings.TrimSpace(conversationID) {
				continue
			}
			s.RecordConversationGrantFromApproval(row)
		}
		if page.NextCursor == "" {
			break
		}
		if _, dup := seen[page.NextCursor]; dup {
			break
		}
		seen[page.NextCursor] = struct{}{}
		cursor = page.NextCursor
	}
}

func (s *Service) addConversationGrant(g ConversationGrant) {
	if g.AccountID == "" || g.BotID == "" || g.ConversationID == "" {
		return
	}
	key := conversationKey{
		accountID:      g.AccountID,
		botID:          g.BotID,
		conversationID: g.ConversationID,
	}
	s.mu.Lock()
	for _, existing := range s.grants[key] {
		if existing.ApprovalID != "" && existing.ApprovalID == g.ApprovalID {
			s.mu.Unlock()
			return
		}
	}
	s.grants[key] = append(s.grants[key], g)
	s.mu.Unlock()
}

func (s *Service) matchingConversationGrants(
	accountID, botID, conversationID, tool string,
	kind ports.ActionKind,
	target, site string,
	recipients []string,
) []ConversationGrant {
	if accountID == "" || botID == "" || conversationID == "" {
		return nil
	}
	key := conversationKey{
		accountID:      strings.TrimSpace(accountID),
		botID:          strings.TrimSpace(botID),
		conversationID: strings.TrimSpace(conversationID),
	}
	normTool := strings.TrimSpace(tool)

	s.mu.Lock()
	list := s.grants[key]
	if len(list) == 0 {
		s.mu.Unlock()
		return nil
	}
	matched := make([]ConversationGrant, 0, len(list))
	for _, g := range list {
		if !grantMatches(g, botID, conversationID, normTool, kind, target, site, recipients) {
			continue
		}
		cp := g
		cp.Recipients = slices.Clone(g.Recipients)
		matched = append(matched, cp)
	}
	s.mu.Unlock()
	return matched
}

func grantMatches(
	g ConversationGrant,
	botID, conversationID, tool string,
	kind ports.ActionKind,
	target, site string,
	recipients []string,
) bool {
	if g.BotID != strings.TrimSpace(botID) {
		return false
	}
	if g.ConversationID != strings.TrimSpace(conversationID) {
		return false
	}
	if g.Tool != "" && g.Tool != tool {
		return false
	}
	if g.Kind != "" && g.Kind != kind {
		return false
	}
	if g.Target != "" && g.Target != target {
		return false
	}
	if g.Site != "" && g.Site != site {
		return false
	}
	if len(g.Recipients) > 0 && !slices.Equal(g.Recipients, recipients) {
		return false
	}
	return true
}

func buildAlwaysRule(
	accountID string,
	row approvals.Approval,
	detail CardDetail,
	kindCard bool,
	answeredBy string,
	now time.Time,
) (approvals.PolicyRule, error) {
	actionKind := ports.ActionKind(row.Kind)
	whenCEL := buildGrantCELExpression(detail.BotID, detail.Tool, actionKind, detail.Site, detail.Recipients)

	env, err := cel.NewEnv()
	if err != nil {
		return approvals.PolicyRule{}, fmt.Errorf("cards: build cel env: %w", err)
	}
	if _, err := cel.CompileExpression(env, whenCEL); err != nil {
		return approvals.PolicyRule{}, fmt.Errorf("cards: invalid generated CEL expression: %w", err)
	}

	reasonText := fmt.Sprintf("allow_always from approval %s by %s", row.ID, answeredBy)
	if detail.Target != "" {
		reasonText += " [target=" + detail.Target + "]"
	}

	ruleID, err := approvals.NewULID(now)
	if err != nil {
		return approvals.PolicyRule{}, fmt.Errorf("cards: generate policy rule id: %w", err)
	}

	return approvals.PolicyRule{
		ID:                ruleID,
		AccountID:         accountID,
		Scope:             string(cel.ScopeUser),
		RuleID:            "approval:" + row.ID,
		WhenCEL:           whenCEL,
		Then:              "allow",
		Reason:            &reasonText,
		GrantedOnKindCard: kindCard,
		Version:           1,
	}, nil
}

func buildGrantCELExpression(botID, tool string, kind ports.ActionKind, site string, recipients []string) string {
	clauses := make([]string, 0, 5)
	if s := strings.TrimSpace(botID); s != "" {
		clauses = append(clauses, "action.bot == "+celStringLiteral(s))
	}
	if s := strings.TrimSpace(tool); s != "" {
		clauses = append(clauses, "action.tool == "+celStringLiteral(s))
	}
	if kind != "" {
		clauses = append(clauses, "action.kind == "+celStringLiteral(string(kind)))
	}
	if s := normalizeSite(site); s != "" {
		clauses = append(clauses, "action.site == "+celStringLiteral(s))
	}
	if len(recipients) > 0 {
		norm := normalizeRecipients(recipients)
		recClauses := make([]string, 0, len(norm)+1)
		for _, r := range norm {
			recClauses = append(recClauses, celStringLiteral(r)+" in action.recipients")
		}
		recClauses = append(recClauses, fmt.Sprintf("size(action.recipients) == %d", len(norm)))
		clauses = append(clauses, "(size(action.recipients) == 0 || ("+strings.Join(recClauses, " && ")+"))")
	}
	if len(clauses) == 0 {
		return "false"
	}
	return strings.Join(clauses, " && ")
}

func celStringLiteral(s string) string {
	return strconv.Quote(s)
}

// ruleTargetMatches enforces target scoping encoded on allow_always rules for
// tools whose target is not already covered by CEL's action.site/action.recipients.
func ruleTargetMatches(rec approvals.PolicyRule, reqTarget string) bool {
	if rec.Reason == nil || !strings.HasPrefix(rec.RuleID, "approval:") {
		return true
	}
	const marker = "[target="
	idx := strings.LastIndex(*rec.Reason, marker)
	if idx < 0 {
		return true
	}
	rest := (*rec.Reason)[idx+len(marker):]
	end := strings.IndexByte(rest, ']')
	if end < 0 {
		return true
	}
	expected := strings.TrimSpace(rest[:end])
	if expected == "" {
		return true
	}
	return expected == reqTarget
}

func (s *Service) recordUntrustedAttempt(ctx context.Context, accountID, approvalID string, input AnswerInput) {
	var botID, runID, tool, target string
	var kind ports.ActionKind
	if row, err := s.repo.Get(ctx, approvalID); err == nil && row.AccountID == accountID {
		detail := decodeDetail(row.Detail)
		botID = detail.BotID
		runID = row.RunID
		tool = detail.Tool
		target = detail.Target
		kind = ports.ActionKind(row.Kind)
	}
	if s.audit != nil {
		actor := nonEmpty(strings.TrimSpace(input.Source), strings.TrimSpace(input.AnsweredBy))
		if actor == "" {
			actor = "untrusted"
		}
		_, _ = s.audit.Record(ctx, audit.Entry{
			AccountID: accountID,
			Actor:     actor,
			BotID:     botID,
			RunID:     runID,
			Tool:      nonEmpty(tool, "approval_answer"),
			Kind:      kind,
			Target:    target,
			RuleID:    "taint_hard_block:approval_answer",
			Outcome:   "untrusted_answer_blocked",
			Secrets:   s.knownSecrets,
		})
	}
	s.logEvent(ctx, accountID, botID, runID, "untrusted_blocked")
}

func isValidAnswerKind(kind ports.ApprovalAnswerKind) bool {
	switch kind {
	case ports.ApprovalAllowOnce,
		ports.ApprovalAllowConversation,
		ports.ApprovalAllowAlways,
		ports.ApprovalDeny:
		return true
	default:
		return false
	}
}

func isUntrustedAnswer(input AnswerInput) bool {
	if input.Untrusted || input.Tainted {
		return true
	}
	src := strings.ToLower(strings.TrimSpace(input.Source))
	if src != "" {
		switch src {
		case "person", "user", "human", "ui", "local_ui", "web", "mobile", "cli":
		default:
			return true
		}
	}
	return isUntrustedActor(input.AnsweredBy)
}

func isUntrustedActor(raw string) bool {
	actor := strings.ToLower(strings.TrimSpace(raw))
	for _, prefix := range []string{
		"bot:", "mcp:", "page:", "email:", "mail:", "file:",
		"routine:", "webhook:", "agent:", "model:", "tool:",
		"untrusted:", "plugin:", "system:",
	} {
		if strings.HasPrefix(actor, prefix) {
			return true
		}
	}
	switch actor {
	case "bot", "mcp", "page", "email", "file", "routine", "webhook", "agent", "model", "tool", "untrusted", "plugin", "system":
		return true
	}
	return false
}

func normalizeAnsweredBy(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "person"
	}
	if len(raw) > 26 {
		return raw[:26]
	}
	return raw
}

func auditActorForHuman(answeredBy string) string {
	answeredBy = strings.TrimSpace(answeredBy)
	if answeredBy == "" || answeredBy == "person" {
		return "person"
	}
	if strings.HasPrefix(answeredBy, "user:") {
		return answeredBy
	}
	return "user:" + answeredBy
}

package accounts

import (
	"context"
	"log/slog"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// GetAccountSummary handles GET /api/v1/accounts/{accountId}/summary (`CR-030`).
// Returns the Team/Org or personal workspace metadata (`kind`, `membership_type`),
// resource counts (`member_count`, `bot_count`, `channel_count`, `connector_count`,
// `rule_count`), shared Org bots, and active Org policy/approval rules that Org
// members inherit. Cross-tenant or unauthorized individual access fails closed
// with `404 not_found` via `resolveTargetAccount`.
func (h *Handler) GetAccountSummary(ctx context.Context, request gen.GetAccountSummaryRequestObject) (gen.GetAccountSummaryResponseObject, error) {
	ctx, span := h.tracer.Start(ctx, "accounts.get_account_summary",
		trace.WithAttributes(attribute.String("hugo.operation", "getAccountSummary")))
	defer span.End()

	acct, err := h.resolveTargetAccount(ctx, request.AccountId)
	if err != nil {
		h.logOutcome(ctx, slog.LevelWarn, callerAccountID(ctx), "getAccountSummary", outcomeForError(err))
		return nil, err
	}

	kind := corestore.AccountKindPersonal
	if h.coreStore != nil {
		if k, kErr := h.coreStore.GetAccountKind(ctx, acct.ID); kErr == nil {
			kind = k
		}
	}
	membershipType := corestore.MembershipTypeForAccountKind(kind)

	memberCount := 0
	botCount := 0
	channelCount := 0
	connectorCount := 0
	ruleCount := 0
	sharedBots := make([]gen.AccountResourceBot, 0)
	policyRules := make([]gen.AccountPolicyRuleSummary, 0)

	if h.coreStore != nil && h.coreStore.DB() != nil {
		_ = h.coreStore.InTx(ports.WithAccount(ctx, acct.ID), func(txCtx context.Context) error {
			db := h.coreStore.TxDB(txCtx)

			var mc int64
			if err := db.Table("memberships").Where("account_id = ?", acct.ID).Count(&mc).Error; err == nil {
				memberCount = int(mc)
			}

			var botRows []struct {
				ID           string  `gorm:"column:id"`
				Name         string  `gorm:"column:name"`
				Description  *string `gorm:"column:description"`
				ApprovalMode *string `gorm:"column:approval_mode"`
			}
			if err := db.Table("bots").
				Select("id, name, description, approval_mode").
				Where("account_id = ?", acct.ID).
				Order("name ASC").
				Find(&botRows).Error; err == nil {
				botCount = len(botRows)
				for _, b := range botRows {
					item := gen.AccountResourceBot{
						Id:   strings.TrimSpace(b.ID),
						Name: strings.TrimSpace(b.Name),
					}
					if b.Description != nil && strings.TrimSpace(*b.Description) != "" {
						d := strings.TrimSpace(*b.Description)
						item.Description = &d
					}
					if b.ApprovalMode != nil && strings.TrimSpace(*b.ApprovalMode) != "" {
						m := strings.TrimSpace(*b.ApprovalMode)
						item.ApprovalMode = &m
					}
					sharedBots = append(sharedBots, item)
				}
			}

			var cc int64
			if err := db.Table("channels").Where("account_id = ?", acct.ID).Count(&cc).Error; err == nil {
				channelCount = int(cc)
			}

			var mcpCount int64
			if err := db.Table("mcp_servers").Where("account_id = ?", acct.ID).Count(&mcpCount).Error; err == nil {
				connectorCount = int(mcpCount)
			}

			var ruleRows []struct {
				ID      string  `gorm:"column:id"`
				Scope   string  `gorm:"column:scope"`
				RuleID  string  `gorm:"column:rule_id"`
				WhenCEL string  `gorm:"column:when_cel"`
				Then    string  `gorm:"column:then"`
				Reason  *string `gorm:"column:reason"`
			}
			if err := db.Table("policy_rules").
				Select(`id, scope, rule_id, when_cel, "then", reason`).
				Where("account_id = ?", acct.ID).
				Order("id ASC").
				Find(&ruleRows).Error; err == nil {
				ruleCount = len(ruleRows)
				for _, r := range ruleRows {
					item := gen.AccountPolicyRuleSummary{
						Id:      strings.TrimSpace(r.ID),
						Scope:   strings.TrimSpace(r.Scope),
						RuleId:  strings.TrimSpace(r.RuleID),
						WhenCel: strings.TrimSpace(r.WhenCEL),
						Then:    strings.TrimSpace(r.Then),
					}
					if r.Reason != nil && strings.TrimSpace(*r.Reason) != "" {
						rsn := strings.TrimSpace(*r.Reason)
						item.Reason = &rsn
					}
					policyRules = append(policyRules, item)
				}
			}
			return nil
		})
	}

	acctGen := accountToGenWithKind(acct, kind)
	acctGen.MemberCount = &memberCount
	acctGen.BotCount = &botCount
	acctGen.RuleCount = &ruleCount

	h.logOutcome(ctx, slog.LevelInfo, acct.ID, "getAccountSummary", "ok")
	ver := buildinfo.FullVersion()
	return gen.GetAccountSummary200JSONResponse{
		Body: gen.AccountSummary{
			Account:        acctGen,
			AccountKind:    gen.AccountSummaryAccountKind(kind),
			MembershipType: gen.AccountSummaryMembershipType(membershipType),
			MemberCount:    memberCount,
			BotCount:       botCount,
			ChannelCount:   channelCount,
			ConnectorCount: connectorCount,
			RuleCount:      ruleCount,
			SharedBots:     sharedBots,
			PolicyRules:    policyRules,
		},
		Headers: gen.GetAccountSummary200ResponseHeaders{
			XHugoVersion: &ver,
		},
	}, nil
}

func accountToGenWithKind(a corestore.Account, kind string) gen.Account {
	out := accountToGen(a)
	if norm, ok := corestore.NormalizeAccountKind(kind); ok {
		k := gen.AccountKind(norm)
		mt := gen.AccountMembershipType(corestore.MembershipTypeForAccountKind(norm))
		out.Kind = &k
		out.MembershipType = &mt
	}
	return out
}

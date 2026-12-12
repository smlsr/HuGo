package files

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/hugo-ai/hugo/internal/store/bots"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// AttachBotSkill idempotently attaches skillID to botID via a `bot_grants` row
// with `kind='skill'` and `ref=skillID`, leaving all unrelated grants (`mcp`,
// `builtin`, `delegate`, and other `skill` grants) untouched.
//
// Enforces tenant isolation on both the skill and (when Bots is configured) the
// bot, returning ports.ErrNotFound across tenants.
func (m *Manager) AttachBotSkill(ctx context.Context, botID, skillID string) (bots.BotGrant, error) {
	if err := checkCtx(ctx); err != nil {
		return bots.BotGrant{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return bots.BotGrant{}, err
	}
	if m.grants == nil {
		return bots.BotGrant{}, fmt.Errorf("%w: Grants repository is not configured", ports.ErrInvalidInput)
	}
	if err := validateID("bot_id", botID); err != nil {
		return bots.BotGrant{}, err
	}
	if err := validateID("skill_id", skillID); err != nil {
		return bots.BotGrant{}, err
	}

	if err := m.verifyBotOwned(ctx, botID); err != nil {
		m.logEvent(ctx, acct, botID, skillID, outcomeForErr(err), "attach_bot_skill")
		return bots.BotGrant{}, err
	}
	if _, err := m.skills.Get(ctx, skillID); err != nil {
		m.logEvent(ctx, acct, botID, skillID, outcomeForErr(err), "attach_bot_skill")
		return bots.BotGrant{}, err
	}

	var result bots.BotGrant
	err = m.inTx(ctx, func(txCtx context.Context) error {
		existing, err := m.listAllBotGrants(txCtx, botID)
		if err != nil {
			return err
		}
		for _, g := range existing {
			if g.BotID == botID && g.Kind == GrantKindSkill && g.Ref == skillID {
				result = g
				return nil
			}
		}

		grant := bots.BotGrant{
			ID:        m.newID(),
			AccountID: acct,
			BotID:     botID,
			Kind:      GrantKindSkill,
			Ref:       skillID,
		}
		if err := m.grants.Put(txCtx, grant); err != nil {
			return err
		}
		result = grant
		return nil
	})
	if err != nil {
		m.logEvent(ctx, acct, botID, skillID, outcomeForErr(err), "attach_bot_skill")
		return bots.BotGrant{}, err
	}
	m.logEvent(ctx, acct, botID, skillID, "ok", "attach_bot_skill")
	return result, nil
}

// DetachBotSkill idempotently removes the `bot_grants` row(s) with
// `kind='skill'` and `ref=skillID` for botID while leaving all unrelated grants
// (`mcp`, `builtin`, `delegate`, and other `skill` grants) intact.
//
// Calling DetachBotSkill when no matching grant exists is a safe idempotent no-op.
func (m *Manager) DetachBotSkill(ctx context.Context, botID, skillID string) error {
	if err := checkCtx(ctx); err != nil {
		return err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if m.grants == nil {
		return fmt.Errorf("%w: Grants repository is not configured", ports.ErrInvalidInput)
	}
	if err := validateID("bot_id", botID); err != nil {
		return err
	}
	if err := validateID("skill_id", skillID); err != nil {
		return err
	}
	if err := m.verifyBotOwned(ctx, botID); err != nil {
		m.logEvent(ctx, acct, botID, skillID, outcomeForErr(err), "detach_bot_skill")
		return err
	}

	err = m.inTx(ctx, func(txCtx context.Context) error {
		existing, err := m.listAllBotGrants(txCtx, botID)
		if err != nil {
			return err
		}
		for _, g := range existing {
			if g.BotID == botID && g.Kind == GrantKindSkill && g.Ref == skillID {
				if err := m.grants.Delete(txCtx, g.ID); err != nil && !errors.Is(err, ports.ErrNotFound) {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		m.logEvent(ctx, acct, botID, skillID, outcomeForErr(err), "detach_bot_skill")
		return err
	}
	m.logEvent(ctx, acct, botID, skillID, "ok", "detach_bot_skill")
	return nil
}

// ListAttachedSkills returns all enabled skills attached to botID within the
// caller's tenant — both bot-owned skills (`skills.bot_id == botID`) and
// account-scoped skills granted via `bot_grants` (`kind='skill'`, `ref=<skill_id>`),
// deduplicated by skill ID and sorted deterministically by `(Name, ID)`.
func (m *Manager) ListAttachedSkills(ctx context.Context, botID string) ([]mcpskills.Skill, error) {
	if err := checkCtx(ctx); err != nil {
		return nil, err
	}
	if _, err := ports.RequireAccount(ctx); err != nil {
		return nil, err
	}
	if err := validateID("bot_id", botID); err != nil {
		return nil, err
	}
	if err := m.verifyBotOwned(ctx, botID); err != nil {
		return nil, err
	}

	byID := make(map[string]mcpskills.Skill)

	// 1. Bot-owned skills (`skills.bot_id == botID`).
	owned, err := m.listAllSkills(ctx, map[string]string{"bot_id": botID})
	if err != nil {
		return nil, err
	}
	for _, sk := range owned {
		if sk.Enabled && sk.BotID != nil && *sk.BotID == botID {
			byID[sk.ID] = sk
		}
	}

	// 2. Account-scoped skills attached via `bot_grants` (`kind='skill'`).
	if m.grants != nil {
		grants, err := m.listAllBotGrants(ctx, botID)
		if err != nil {
			return nil, err
		}
		for _, g := range grants {
			if g.BotID != botID || g.Kind != GrantKindSkill {
				continue
			}
			ref := strings.TrimSpace(g.Ref)
			if ref == "" {
				continue
			}
			if _, already := byID[ref]; already {
				continue
			}
			sk, err := m.skills.Get(ctx, ref)
			if err != nil {
				if errors.Is(err, ports.ErrNotFound) {
					continue
				}
				return nil, err
			}
			if sk.Enabled {
				byID[sk.ID] = sk
			}
		}
	}

	out := make([]mcpskills.Skill, 0, len(byID))
	for _, sk := range byID {
		out = append(out, sk)
	}
	slices.SortFunc(out, func(a, b mcpskills.Skill) int {
		if c := strings.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out, nil
}

func (m *Manager) verifyBotOwned(ctx context.Context, botID string) error {
	if m.bots == nil {
		return nil
	}
	_, err := m.bots.Get(ctx, botID)
	return err
}

func (m *Manager) listAllBotGrants(ctx context.Context, botID string) ([]bots.BotGrant, error) {
	var all []bots.BotGrant
	cursor := ""
	for {
		page, err := m.grants.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
			Filter: map[string]string{"bot_id": botID},
		})
		if err != nil {
			return nil, err
		}
		for _, g := range page.Items {
			if g.BotID == botID {
				all = append(all, g)
			}
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	return all, nil
}

func (m *Manager) listAllSkills(ctx context.Context, filter map[string]string) ([]mcpskills.Skill, error) {
	var all []mcpskills.Skill
	cursor := ""
	for {
		page, err := m.skills.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
			Filter: filter,
		})
		if err != nil {
			return nil, err
		}
		all = append(all, page.Items...)
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	return all, nil
}

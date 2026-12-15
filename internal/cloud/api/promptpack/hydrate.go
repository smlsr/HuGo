package promptpack

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/prompts/interpolate"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/pkg/ports"
	"gorm.io/gorm"
)

const (
	// GenericPreviewBotID is the explicit sentinel accepted by
	// POST /api/v1/prompt-preview (in addition to an omitted/empty bot_id)
	// to render prompt packs with clean generic assistant defaults when no
	// workspace bot is selected or the workspace has 0 bots (CR-050).
	GenericPreviewBotID = "generic"

	genericBotDisplayName  = "Generic Assistant"
	genericBotHandle       = "generic"
	genericBotDescription  = "General-purpose HuGo workspace assistant."
	genericBotInstructions = "Assist workspace members clearly, accurately, and safely within workspace policy."
)

func isGenericBotID(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	return trimmed == "" || strings.EqualFold(trimmed, GenericPreviewBotID)
}

func resolvePreviewBotID(raw *string) (scopeBotID string, generic bool) {
	if raw == nil {
		return "", true
	}
	trimmed := strings.TrimSpace(*raw)
	if isGenericBotID(trimmed) {
		return "", true
	}
	return trimmed, false
}

type hydratedPreview struct {
	vars            map[string]any
	botTimezone     string
	accountTimezone string
}

// hydratePreviewContext loads tenant-scoped entity metadata for bot_id (and any
// optional channel_id / board_id / routine_id / task_slug) from db so
// POST /api/v1/prompt-preview populates real bot display names, roles, owners,
// tenancy mode, companion names, routing mode, and instructions instead of
// empty template variables (CR-039), or clean generic assistant defaults
// alongside real workspace account/caller metadata when bot_id is omitted or
// "generic" (CR-050).
//
// Missing optional tables or columns in minimal unit-test schemas degrade
// gracefully while preserving strict account_id isolation.
func (h *Handler) hydratePreviewContext(
	ctx context.Context,
	principal authzenforcer.Principal,
	req gen.PromptPreviewRequest,
	botID string,
	isGeneric bool,
) hydratedPreview {
	out := hydratedPreview{
		vars: map[string]any{
			"Platform": map[string]any{
				"Name": interpolate.DefaultPlatformName,
			},
		},
	}
	if isGeneric {
		out.vars["Bot"] = map[string]any{
			"ID":           "",
			"Name":         genericBotDisplayName,
			"DisplayName":  genericBotDisplayName,
			"Handle":       genericBotHandle,
			"Description":  genericBotDescription,
			"Instructions": genericBotInstructions,
		}
		out.vars["ApprovalMode"] = "normal"
		out.vars["RunMode"] = "interactive"
		if slug := strings.TrimSpace(principal.AccountSlug); slug != "" {
			out.vars["Account"] = map[string]any{
				"ID":   strings.TrimSpace(principal.AccountID),
				"Name": slug,
				"Slug": slug,
			}
		}
	}
	if h == nil || h.db == nil {
		return out
	}

	accountID := strings.TrimSpace(principal.AccountID)
	if ctxAcct, ok := ports.AccountFromContext(ctx); ok && strings.TrimSpace(ctxAcct) != "" {
		accountID = strings.TrimSpace(ctxAcct)
	}
	if accountID == "" {
		return out
	}

	_ = h.withTenantReadTx(ctx, accountID, func(tx *gorm.DB) error {
		// 1. Account metadata (name, slug, kind -> tenancy_mode).
		var acctName, acctSlug, acctKind sql.NullString
		if scanOptionalRow(tx,
			`SELECT name, slug, kind FROM accounts WHERE id = ? LIMIT 1`,
			[]any{accountID},
			&acctName, &acctSlug, &acctKind,
		) {
			tenancyMode := interpolate.TenancyModeFromAccountKind(acctKind.String)
			out.vars["Account"] = map[string]any{
				"ID":          accountID,
				"Name":        strings.TrimSpace(acctName.String),
				"Slug":        strings.TrimSpace(acctSlug.String),
				"TenancyMode": tenancyMode,
			}
		} else if principal.AccountSlug != "" && accountID == strings.TrimSpace(principal.AccountID) {
			out.vars["Account"] = map[string]any{
				"ID":   accountID,
				"Name": principal.AccountSlug,
				"Slug": principal.AccountSlug,
			}
		}

		// 2. Bot metadata (skipped in generic preview mode where no bot record is required).
		var (
			foundBotID    string
			botName       sql.NullString
			botInst       sql.NullString
			botModels     sql.NullString
			botComputerID sql.NullString
			botPlacement  sql.NullString
			botApproval   sql.NullString
		)
		if !isGeneric && scanOptionalRow(tx,
			`SELECT id, name, instructions, models, computer_id, placement, approval_mode
			 FROM bots
			 WHERE account_id = ? AND (id = ? OR LOWER(name) = LOWER(?)) AND deleted_at IS NULL
			 LIMIT 1`,
			[]any{accountID, botID, botID},
			&foundBotID, &botName, &botInst, &botModels, &botComputerID, &botPlacement, &botApproval,
		) && foundBotID != "" {
			// Optional columns added by migrations 0016, 0026, 0027 (savepoint-guarded so Postgres never enters 25P02).
			var handle, peerCard, ownerUserID, botTZ, defaultSel sql.NullString
			scanOptionalRow(tx, `SELECT handle FROM bots WHERE account_id = ? AND id = ? LIMIT 1`, []any{accountID, foundBotID}, &handle)
			scanOptionalRow(tx, `SELECT peer_card FROM bots WHERE account_id = ? AND id = ? LIMIT 1`, []any{accountID, foundBotID}, &peerCard)
			scanOptionalRow(tx, `SELECT owner_user_id FROM bots WHERE account_id = ? AND id = ? LIMIT 1`, []any{accountID, foundBotID}, &ownerUserID)
			scanOptionalRow(tx, `SELECT timezone FROM bots WHERE account_id = ? AND id = ? LIMIT 1`, []any{accountID, foundBotID}, &botTZ)
			scanOptionalRow(tx, `SELECT default_selection FROM bots WHERE account_id = ? AND id = ? LIMIT 1`, []any{accountID, foundBotID}, &defaultSel)

			normHandle := interpolate.NormalizeHandle(handle.String)
			displayName := interpolate.ResolveDisplayName("", botName.String, normHandle)
			if normHandle == "" {
				normHandle = interpolate.SlugifyHandle(displayName)
			}

			out.vars["Bot"] = map[string]any{
				"ID":           foundBotID,
				"Name":         displayName,
				"DisplayName":  displayName,
				"Handle":       normHandle,
				"Description":  strings.TrimSpace(peerCard.String),
				"Instructions": strings.TrimSpace(botInst.String),
			}
			if ap := strings.TrimSpace(botApproval.String); ap != "" {
				out.vars["ApprovalMode"] = ap
			}
			if tz := strings.TrimSpace(botTZ.String); tz != "" {
				out.botTimezone = tz
			}

			routingMode, modelID := parseRoutingAndModel(defaultSel.String, botModels.String)
			if routingMode != "" {
				out.vars["Routing"] = map[string]any{"Mode": routingMode}
			}
			if modelID != "" {
				out.vars["Model"] = map[string]any{"ID": modelID}
			}

			// 3. Owner user metadata (bot owner first, then authenticated caller).
			uid := strings.TrimSpace(ownerUserID.String)
			if uid == "" {
				uid = strings.TrimSpace(principal.UserID)
			}
			if uid != "" {
				var ownerDisplay, ownerEmail sql.NullString
				if scanOptionalRow(tx,
					`SELECT display_name, email FROM users WHERE id = ? LIMIT 1`,
					[]any{uid},
					&ownerDisplay, &ownerEmail,
				) {
					ownerName := strings.TrimSpace(ownerDisplay.String)
					if ownerName == "" {
						ownerName = strings.TrimSpace(ownerEmail.String)
					}
					out.vars["Owner"] = map[string]any{
						"Name":  ownerName,
						"Email": strings.TrimSpace(ownerEmail.String),
					}
					out.vars["User"] = map[string]any{
						"Name":  ownerName,
						"Email": strings.TrimSpace(ownerEmail.String),
					}
				}
			}

			// 4. Companion / Computer execution node metadata.
			compName, compKind := lookupExecutionNode(tx, accountID, strings.TrimSpace(botComputerID.String), strings.TrimSpace(botPlacement.String))
			if compName != "" || compKind != "" {
				out.vars["Companion"] = map[string]any{
					"Name": compName,
					"Kind": compKind,
				}
				out.vars["Computer"] = map[string]any{
					"Name": compName,
					"Kind": compKind,
				}
			}
		} else if uid := strings.TrimSpace(principal.UserID); uid != "" {
			var ownerDisplay, ownerEmail sql.NullString
			if scanOptionalRow(tx, `SELECT display_name, email FROM users WHERE id = ? LIMIT 1`, []any{uid}, &ownerDisplay, &ownerEmail) {
				ownerName := strings.TrimSpace(ownerDisplay.String)
				if ownerName == "" {
					ownerName = strings.TrimSpace(ownerEmail.String)
				}
				out.vars["Owner"] = map[string]any{
					"Name":  ownerName,
					"Email": strings.TrimSpace(ownerEmail.String),
				}
				if isGeneric {
					out.vars["User"] = map[string]any{
						"Name":  ownerName,
						"Email": strings.TrimSpace(ownerEmail.String),
					}
				}
			}
		}

		// 5. Optional channel / board context.
		if cid := derefStr(req.ChannelId); cid != "" {
			var chName, chInst sql.NullString
			if scanOptionalRow(tx,
				`SELECT name, instructions FROM channels WHERE account_id = ? AND id = ? LIMIT 1`,
				[]any{accountID, cid},
				&chName, &chInst,
			) && strings.TrimSpace(chName.String) != "" {
				out.vars["Channel"] = map[string]any{"Name": strings.TrimSpace(chName.String)}
				if strings.TrimSpace(chInst.String) != "" {
					out.vars["Instructions"] = strings.TrimSpace(chInst.String)
				}
			}
		}
		if bid := derefStr(req.BoardId); bid != "" {
			var bName, bTier sql.NullString
			if scanOptionalRow(tx,
				`SELECT name, tier FROM channels WHERE account_id = ? AND id = ? LIMIT 1`,
				[]any{accountID, bid},
				&bName, &bTier,
			) && strings.TrimSpace(bName.String) != "" {
				out.vars["Board"] = map[string]any{
					"Name": strings.TrimSpace(bName.String),
					"Tier": strings.TrimSpace(bTier.String),
				}
			}
		}

		// 6. Optional routine context.
		if rid := derefStr(req.RoutineId); rid != "" {
			var rName sql.NullString
			if scanOptionalRow(tx,
				`SELECT name FROM routines WHERE account_id = ? AND id = ? LIMIT 1`,
				[]any{accountID, rid},
				&rName,
			) && strings.TrimSpace(rName.String) != "" {
				out.vars["Routine"] = map[string]any{"Name": strings.TrimSpace(rName.String)}
			}
		}

		// 7. Optional task slug context.
		if ts := derefStr(req.TaskSlug); ts != "" {
			out.vars["Task"] = map[string]any{
				"Slug": ts,
				"Name": ts,
			}
		}

		return nil
	})

	return out
}

func (h *Handler) withTenantReadTx(ctx context.Context, accountID string, fn func(tx *gorm.DB) error) error {
	if h == nil || h.db == nil {
		return nil
	}
	return h.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if tx.Dialector != nil && tx.Dialector.Name() == "postgres" {
			if err := tx.Exec("SELECT set_config('app.account_id', ?, true)", accountID).Error; err != nil {
				return err
			}
		}
		return fn(tx)
	})
}

// scanOptionalRow executes an optional SQL probe inside a SAVEPOINT so a missing
// column or table on PostgreSQL never poisons the surrounding read transaction
// with SQLSTATE 25P02.
func scanOptionalRow(tx *gorm.DB, query string, args []any, dest ...any) bool {
	if tx == nil {
		return false
	}
	if err := tx.Exec("SAVEPOINT sp_promptpack_opt").Error; err != nil {
		return false
	}
	err := tx.Raw(query, args...).Row().Scan(dest...)
	if err != nil {
		_ = tx.Exec("ROLLBACK TO SAVEPOINT sp_promptpack_opt").Error
		_ = tx.Exec("RELEASE SAVEPOINT sp_promptpack_opt").Error
		return false
	}
	_ = tx.Exec("RELEASE SAVEPOINT sp_promptpack_opt").Error
	return true
}

func lookupExecutionNode(tx *gorm.DB, accountID, computerID, placement string) (string, string) {
	if computerID != "" {
		var cName, cProvider sql.NullString
		if scanOptionalRow(tx,
			`SELECT name, provider FROM computers WHERE account_id = ? AND id = ? LIMIT 1`,
			[]any{accountID, computerID},
			&cName, &cProvider,
		) && strings.TrimSpace(cName.String) != "" {
			return strings.TrimSpace(cName.String), strings.TrimSpace(cProvider.String)
		}
	}
	normPlacement := strings.ToLower(strings.TrimSpace(placement))
	switch normPlacement {
	case "cloud":
		return "HuGo Cloud", "cloud"
	case "local", "host":
		return "Local Bot Server", "host"
	}
	var devName, devKind sql.NullString
	if scanOptionalRow(tx,
		`SELECT name, kind FROM devices
		 WHERE account_id = ? AND revoked_at IS NULL AND kind = 'companion'
		 ORDER BY CASE WHEN last_seen_at IS NULL THEN 1 ELSE 0 END ASC, last_seen_at DESC
		 LIMIT 1`,
		[]any{accountID},
		&devName, &devKind,
	) && strings.TrimSpace(devName.String) != "" {
		return strings.TrimSpace(devName.String), strings.TrimSpace(devKind.String)
	}
	switch normPlacement {
	case "companion", "host_with_failover":
		return "Companion", "companion"
	default:
		return "", ""
	}
}

func parseRoutingAndModel(defaultSelectionJSON, modelsJSON string) (routingMode, modelID string) {
	type selShape struct {
		SelectionMode   string `json:"selection_mode"`
		Mode            string `json:"mode"`
		ReasoningEffort string `json:"reasoning_effort"`
		ModelRef        string `json:"model_ref"`
		Model           string `json:"model"`
	}
	var selMode, mode, effort, refModel string
	applySel := func(sel selShape) {
		if selMode == "" {
			selMode = sel.SelectionMode
		}
		if mode == "" {
			mode = sel.Mode
		}
		if effort == "" {
			effort = sel.ReasoningEffort
		}
		if refModel == "" {
			refModel = strings.TrimSpace(sel.ModelRef)
			if refModel == "" {
				refModel = strings.TrimSpace(sel.Model)
			}
		}
	}
	if raw := strings.TrimSpace(defaultSelectionJSON); raw != "" {
		var sel selShape
		if json.Unmarshal([]byte(raw), &sel) == nil {
			applySel(sel)
		}
	}
	if raw := strings.TrimSpace(modelsJSON); raw != "" {
		var models struct {
			DefaultSelection *selShape `json:"_default_selection"`
			Main             struct {
				Engine string `json:"engine"`
				Model  string `json:"model"`
				Effort string `json:"effort"`
			} `json:"main"`
		}
		if json.Unmarshal([]byte(raw), &models) == nil {
			if models.DefaultSelection != nil {
				applySel(*models.DefaultSelection)
			}
			if refModel == "" && strings.TrimSpace(models.Main.Model) != "" {
				if strings.TrimSpace(models.Main.Engine) != "" {
					refModel = strings.TrimSpace(models.Main.Engine) + "/" + strings.TrimSpace(models.Main.Model)
				} else {
					refModel = strings.TrimSpace(models.Main.Model)
				}
			}
			if effort == "" {
				effort = models.Main.Effort
			}
		}
	}
	routingMode = interpolate.RoutingModeFromSelection(selMode, mode, effort, refModel)
	return routingMode, refModel
}

// deepMergeVars merges overlay onto base recursively without mutating inputs,
// allowing explicit caller sample_vars to override hydrated DB fields.
func deepMergeVars(base, overlay map[string]any) map[string]any {
	out := make(map[string]any, len(base)+len(overlay))
	for k, v := range base {
		if m, ok := v.(map[string]any); ok {
			out[k] = deepMergeVars(m, nil)
		} else {
			out[k] = v
		}
	}
	for k, v := range overlay {
		if v == nil {
			continue
		}
		if om, ok := v.(map[string]any); ok {
			if bm, ok2 := out[k].(map[string]any); ok2 {
				out[k] = deepMergeVars(bm, om)
				continue
			}
			out[k] = deepMergeVars(nil, om)
			continue
		}
		out[k] = v
	}
	return out
}

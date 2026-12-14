package devices

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"
	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/httpx"
	storedevices "github.com/hugo-ai/hugo/internal/store/devices"
)

const (
	defaultDeviceDetailsDays = 14
	minDeviceDetailsDays     = 7
	maxDeviceDetailsDays     = 90
	maxDeviceTasksReturned   = 25
	maxDeviceHistoryReturned = 40
)

type deviceUserInfo struct {
	ID          string
	DisplayName string
	Email       string
}

// GetDeviceDetails handles `GET /api/v1/devices/{deviceId}/details` (`getDeviceDetails`, CR-035).
func (h *Handler) GetDeviceDetails(w http.ResponseWriter, r *http.Request, deviceId string, params gen.GetDeviceDetailsParams) {
	principal, concreteEnf, rule, ok := h.authorize(w, r, "getDeviceDetails")
	if !ok {
		return
	}

	dev, crossTenant, err := h.service.GetDevice(r.Context(), deviceId)
	if crossTenant {
		enforcer.RejectCrossTenant(w, r, principal, rule.Obj, rule.Act, h.auditor, concreteEnf, h.logger)
		return
	}
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	days := defaultDeviceDetailsDays
	if params.Days != nil {
		if *params.Days < minDeviceDetailsDays || *params.Days > maxDeviceDetailsDays {
			httpx.FromError(w, r, &httpx.FieldError{
				Field:   "/days",
				Message: fmt.Sprintf("days must be between %d and %d", minDeviceDetailsDays, maxDeviceDetailsDays),
			})
			return
		}
		days = *params.Days
	}

	now := h.service.clock.Now().UTC()
	details := h.buildDeviceDetails(r.Context(), principal.AccountID, dev, days, now)

	w.Header().Set("Cache-Control", "no-store")
	_ = httpx.WriteJSON(w, http.StatusOK, details)
}

func (h *Handler) enrichGenDevices(ctx context.Context, accountID string, items []gen.Device) {
	if h == nil || h.db == nil || len(items) == 0 {
		return
	}

	// Collect user IDs referenced by CreatedByUserId / RunByUserId.
	userIDSet := make(map[string]struct{}, len(items)*2)
	deviceIDs := make([]string, 0, len(items))
	for i := range items {
		if items[i].Id != nil && strings.TrimSpace(*items[i].Id) != "" {
			deviceIDs = append(deviceIDs, strings.TrimSpace(*items[i].Id))
		}
		if items[i].CreatedByUserId != nil && strings.TrimSpace(*items[i].CreatedByUserId) != "" {
			userIDSet[strings.TrimSpace(*items[i].CreatedByUserId)] = struct{}{}
		}
		if items[i].RunByUserId != nil && strings.TrimSpace(*items[i].RunByUserId) != "" {
			userIDSet[strings.TrimSpace(*items[i].RunByUserId)] = struct{}{}
		}
	}

	users := loadDeviceUsers(ctx, h.db, userIDSet)
	// Fallback: resolve the org owner whenever any device lacks a resolved
	// creator or runner user (legacy rows or deleted/missing user IDs).
	needsFallback := false
	for i := range items {
		cid := ""
		if items[i].CreatedByUserId != nil {
			cid = strings.TrimSpace(*items[i].CreatedByUserId)
		}
		rid := ""
		if items[i].RunByUserId != nil {
			rid = strings.TrimSpace(*items[i].RunByUserId)
		}
		if cid == "" || rid == "" {
			needsFallback = true
			break
		}
		if _, ok := users[cid]; !ok {
			needsFallback = true
			break
		}
		if _, ok := users[rid]; !ok {
			needsFallback = true
			break
		}
	}
	var fallbackOwner *deviceUserInfo
	if needsFallback {
		fallbackOwner = loadOrgOwnerFallback(ctx, h.db, accountID)
	}

	latestPipelineVer := loadLatestPipelineVersion(ctx, h.db)
	now := h.service.clock.Now().UTC()
	periodStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	periodEnd := periodStart.AddDate(0, 1, 0)

	for i := range items {
		applyUserAttribution(&items[i], users, fallbackOwner)
		if latestPipelineVer > 0 {
			v := latestPipelineVer
			items[i].LatestPipelinePromptVersion = &v
		}
		if items[i].Id == nil || strings.TrimSpace(*items[i].Id) == "" {
			continue
		}
		devID := strings.TrimSpace(*items[i].Id)
		botIDs, compIDs := loadDeviceAssociations(ctx, h.db, accountID, devID)
		costMicros, _ := loadDevicePeriodUsage(ctx, h.db, accountID, devID, botIDs, compIDs, periodStart, periodEnd)
		costCents := microsToCents(costMicros)
		items[i].CurrentPeriodCostCents = &costCents

		activeTasks := countDeviceActiveTasks(ctx, h.db, accountID, devID, botIDs)
		items[i].ActiveTaskCount = &activeTasks
	}
	_ = deviceIDs
}

func (h *Handler) buildDeviceDetails(
	ctx context.Context,
	accountID string,
	dev storedevices.Device,
	days int,
	now time.Time,
) gen.DeviceDetailsResponse {
	periodStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	periodEnd := periodStart.AddDate(0, 1, 0)

	genDev := DeviceToGen(dev)
	wrapped := []gen.Device{genDev}
	h.enrichGenDevices(ctx, accountID, wrapped)
	genDev = wrapped[0]

	resp := gen.DeviceDetailsResponse{
		Device:             genDev,
		CurrentPeriodStart: periodStart,
		CurrentPeriodEnd:   periodEnd,
		CurrentTasks:       []gen.DeviceTaskSummary{},
		DailySeries:        makeEmptyDeviceDailySeries(now, days),
		History:            []gen.DeviceHistoryEvent{},
	}
	if h == nil || h.db == nil {
		return resp
	}

	botIDs, compIDs := loadDeviceAssociations(ctx, h.db, accountID, dev.ID)
	costMicros, totalTokens := loadDevicePeriodUsage(ctx, h.db, accountID, dev.ID, botIDs, compIDs, periodStart, periodEnd)
	resp.CurrentCostMicros = costMicros
	resp.CurrentCostCents = microsToCents(costMicros)
	resp.CurrentTokens = totalTokens
	cCents := resp.CurrentCostCents
	resp.Device.CurrentPeriodCostCents = &cCents

	botNames := loadBotNames(ctx, h.db, accountID, botIDs)
	tasks, activeCount, totalCount := loadDeviceTasks(ctx, h.db, accountID, dev.ID, botIDs, botNames, &genDev)
	resp.CurrentTasks = tasks
	resp.ActiveTaskCount = activeCount
	resp.TotalTaskCount = totalCount
	ac := activeCount
	resp.Device.ActiveTaskCount = &ac

	resp.DailySeries = loadDeviceDailySeries(ctx, h.db, accountID, dev.ID, botIDs, compIDs, now, days)
	resp.History = loadDeviceHistory(ctx, h.db, accountID, dev, botIDs, botNames, &genDev)
	return resp
}

func applyUserAttribution(d *gen.Device, users map[string]deviceUserInfo, fallback *deviceUserInfo) {
	if d == nil {
		return
	}
	if d.CreatedByUserId != nil {
		if u, ok := users[strings.TrimSpace(*d.CreatedByUserId)]; ok {
			setCreator(d, u)
		}
	}
	if d.RunByUserId != nil {
		if u, ok := users[strings.TrimSpace(*d.RunByUserId)]; ok {
			setRunner(d, u)
		}
	}
	if d.CreatedByEmail == nil && d.RunByEmail != nil {
		d.CreatedByUserId = d.RunByUserId
		d.CreatedByDisplayName = d.RunByDisplayName
		d.CreatedByEmail = d.RunByEmail
	}
	if d.RunByEmail == nil && d.CreatedByEmail != nil {
		d.RunByUserId = d.CreatedByUserId
		d.RunByDisplayName = d.CreatedByDisplayName
		d.RunByEmail = d.CreatedByEmail
	}
	if d.CreatedByEmail == nil && fallback != nil {
		id := fallback.ID
		d.CreatedByUserId = &id
		d.RunByUserId = &id
		setCreator(d, *fallback)
		setRunner(d, *fallback)
	}
}

func setCreator(d *gen.Device, u deviceUserInfo) {
	if u.DisplayName != "" {
		n := u.DisplayName
		d.CreatedByDisplayName = &n
	}
	if u.Email != "" {
		e := openapi_types.Email(u.Email)
		d.CreatedByEmail = &e
	}
}

func setRunner(d *gen.Device, u deviceUserInfo) {
	if u.DisplayName != "" {
		n := u.DisplayName
		d.RunByDisplayName = &n
	}
	if u.Email != "" {
		e := openapi_types.Email(u.Email)
		d.RunByEmail = &e
	}
}

func loadDeviceUsers(ctx context.Context, db *gorm.DB, idSet map[string]struct{}) map[string]deviceUserInfo {
	out := make(map[string]deviceUserInfo, len(idSet))
	if db == nil || len(idSet) == 0 || !sqlTableExists(ctx, db, "users") {
		return out
	}
	ids := make([]string, 0, len(idSet))
	for id := range idSet {
		if id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return out
	}
	type userRow struct {
		ID          string  `gorm:"column:id"`
		Email       string  `gorm:"column:email"`
		DisplayName *string `gorm:"column:display_name"`
	}
	var rows []userRow
	if err := db.WithContext(ctx).Table("users").
		Select("id, email, display_name").
		Where("id IN ?", ids).
		Find(&rows).Error; err != nil {
		return out
	}
	for _, r := range rows {
		id := strings.TrimSpace(r.ID)
		name := ""
		if r.DisplayName != nil {
			name = strings.TrimSpace(*r.DisplayName)
		}
		if name == "" {
			name = strings.TrimSpace(r.Email)
		}
		out[id] = deviceUserInfo{
			ID:          id,
			DisplayName: name,
			Email:       strings.TrimSpace(r.Email),
		}
	}
	return out
}

func loadOrgOwnerFallback(ctx context.Context, db *gorm.DB, accountID string) *deviceUserInfo {
	if db == nil || accountID == "" || !sqlTableExists(ctx, db, "memberships") || !sqlTableExists(ctx, db, "users") {
		return nil
	}
	type ownerRow struct {
		ID          string  `gorm:"column:id"`
		Email       string  `gorm:"column:email"`
		DisplayName *string `gorm:"column:display_name"`
	}
	var row ownerRow
	q := db.WithContext(ctx).
		Table("memberships m").
		Select("u.id, u.email, u.display_name").
		Joins("JOIN users u ON u.id = m.user_id").
		Where("m.account_id = ?", accountID)
	if sqlTableExists(ctx, db, "grants") {
		q = q.Order("CASE LOWER(COALESCE((SELECT g.role FROM grants g WHERE g.account_id = m.account_id AND g.user_id = m.user_id AND g.scope_type IN ('acct', 'account') ORDER BY CASE LOWER(g.role) WHEN 'owner' THEN 0 WHEN 'admin' THEN 1 ELSE 2 END ASC LIMIT 1), 'member')) WHEN 'owner' THEN 0 WHEN 'admin' THEN 1 ELSE 2 END ASC, m.id ASC")
	} else {
		q = q.Order("m.id ASC")
	}
	err := q.Limit(1).Take(&row).Error
	if err != nil || strings.TrimSpace(row.ID) == "" {
		return nil
	}
	name := ""
	if row.DisplayName != nil {
		name = strings.TrimSpace(*row.DisplayName)
	}
	if name == "" {
		name = strings.TrimSpace(row.Email)
	}
	return &deviceUserInfo{
		ID:          strings.TrimSpace(row.ID),
		DisplayName: name,
		Email:       strings.TrimSpace(row.Email),
	}
}

func loadLatestPipelineVersion(ctx context.Context, db *gorm.DB) int64 {
	if db == nil || !sqlTableExists(ctx, db, "platform_pipeline_prompt_releases") {
		return 0
	}
	var maxVer int64
	if err := db.WithContext(ctx).
		Table("platform_pipeline_prompt_releases").
		Select("COALESCE(MAX(version), 0)").
		Scan(&maxVer).Error; err != nil {
		return 0
	}
	return maxVer
}

func loadDeviceAssociations(ctx context.Context, db *gorm.DB, accountID, deviceID string) (botIDs []string, computerIDs []string) {
	if db == nil || accountID == "" || deviceID == "" {
		return nil, nil
	}
	botSet := make(map[string]struct{})
	compSet := make(map[string]struct{})

	if sqlTableExists(ctx, db, "bot_leases") {
		var leased []string
		if err := db.WithContext(ctx).Table("bot_leases").
			Where("account_id = ? AND device_id = ?", accountID, deviceID).
			Pluck("bot_id", &leased).Error; err == nil {
			for _, id := range leased {
				if trimmed := strings.TrimSpace(id); trimmed != "" {
					botSet[trimmed] = struct{}{}
				}
			}
		}
	}

	if sqlTableExists(ctx, db, "computers") {
		var comps []string
		if err := db.WithContext(ctx).Table("computers").
			Where("account_id = ? AND device_id = ?", accountID, deviceID).
			Pluck("id", &comps).Error; err == nil {
			for _, id := range comps {
				if trimmed := strings.TrimSpace(id); trimmed != "" {
					compSet[trimmed] = struct{}{}
				}
			}
		}
		if len(compSet) > 0 && sqlTableExists(ctx, db, "bots") {
			compList := mapKeys(compSet)
			var compBots []string
			if err := db.WithContext(ctx).Table("bots").
				Where("account_id = ? AND computer_id IN ? AND deleted_at IS NULL", accountID, compList).
				Pluck("id", &compBots).Error; err == nil {
				for _, id := range compBots {
					if trimmed := strings.TrimSpace(id); trimmed != "" {
						botSet[trimmed] = struct{}{}
					}
				}
			}
		}
	}

	if len(botSet) == 0 && len(compSet) == 0 && sqlTableExists(ctx, db, "devices") && sqlTableExists(ctx, db, "bots") {
		var devKind string
		if err := db.WithContext(ctx).Table("devices").
			Select("kind").
			Where("account_id = ? AND id = ?", accountID, deviceID).
			Scan(&devKind).Error; err == nil {
			kind := strings.ToLower(strings.TrimSpace(devKind))
			if kind == "desktop" || kind == "server" {
				var localBots []string
				if err := db.WithContext(ctx).Table("bots").
					Where("account_id = ? AND placement = 'local' AND deleted_at IS NULL", accountID).
					Pluck("id", &localBots).Error; err == nil {
					for _, id := range localBots {
						if trimmed := strings.TrimSpace(id); trimmed != "" {
							botSet[trimmed] = struct{}{}
						}
					}
				}
			}
		}
	}

	return mapKeys(botSet), mapKeys(compSet)
}

func loadDevicePeriodUsage(
	ctx context.Context,
	db *gorm.DB,
	accountID, deviceID string,
	botIDs, compIDs []string,
	start, end time.Time,
) (costMicros int64, totalTokens int64) {
	if db == nil || !sqlTableExists(ctx, db, "usage_ledger") {
		return 0, 0
	}
	q := buildDeviceUsageQuery(db.WithContext(ctx), accountID, deviceID, botIDs, compIDs).
		Where("at >= ? AND at < ?", start.UTC(), end.UTC())
	if q == nil {
		return 0, 0
	}
	type aggRow struct {
		CostMicros  int64 `gorm:"column:cost_micros"`
		TotalTokens int64 `gorm:"column:total_tokens"`
	}
	var agg aggRow
	if err := q.Select("COALESCE(SUM(CASE WHEN billed_cost_micros > 0 THEN billed_cost_micros ELSE cost_micros END), 0) AS cost_micros, COALESCE(SUM(total_tokens), 0) AS total_tokens").
		Scan(&agg).Error; err != nil {
		return 0, 0
	}
	return agg.CostMicros, agg.TotalTokens
}

func buildDeviceUsageQuery(db *gorm.DB, accountID, deviceID string, botIDs, compIDs []string) *gorm.DB {
	var conds []string
	var args []any
	if len(botIDs) > 0 {
		conds = append(conds, "bot_id IN ?")
		args = append(args, botIDs)
	}
	if len(compIDs) > 0 {
		conds = append(conds, "computer_id IN ?")
		args = append(args, compIDs)
	}
	if deviceID != "" {
		// Match explicit device_id tags on usage_ledger rows using dialect-native JSON extraction
		// (PostgreSQL CAST(jsonb AS TEXT) inserts whitespace after ':', so LIKE misses on Postgres).
		if db != nil && db.Dialector != nil && db.Dialector.Name() == "postgres" {
			conds = append(conds, "(tags->>'device_id') = ?")
		} else {
			conds = append(conds, "json_extract(tags, '$.device_id') = ?")
		}
		args = append(args, deviceID)
	}
	if len(conds) == 0 {
		return nil
	}
	return db.Table("usage_ledger").
		Where("account_id = ?", accountID).
		Where("("+strings.Join(conds, " OR ")+")", args...)
}

func countDeviceActiveTasks(ctx context.Context, db *gorm.DB, accountID, deviceID string, botIDs []string) int {
	if db == nil {
		return 0
	}
	total := 0
	if len(botIDs) > 0 && sqlTableExists(ctx, db, "runs") {
		var c int64
		if err := db.WithContext(ctx).Table("runs").
			Where("account_id = ? AND bot_id IN ? AND status IN ?", accountID, botIDs, []string{"running", "queued", "waiting_approval"}).
			Count(&c).Error; err == nil {
			total += int(c)
		}
	}
	if sqlTableExists(ctx, db, "routine_runs") {
		var c int64
		if err := db.WithContext(ctx).Table("routine_runs").
			Where("account_id = ? AND device_id = ? AND status IN ?", accountID, deviceID, []string{"running", "queued"}).
			Count(&c).Error; err == nil {
			total += int(c)
		}
	}
	return total
}

func loadBotNames(ctx context.Context, db *gorm.DB, accountID string, botIDs []string) map[string]string {
	out := make(map[string]string, len(botIDs))
	if db == nil || len(botIDs) == 0 || !sqlTableExists(ctx, db, "bots") {
		return out
	}
	type row struct {
		ID   string `gorm:"column:id"`
		Name string `gorm:"column:name"`
	}
	var rows []row
	if err := db.WithContext(ctx).Table("bots").
		Select("id, name").
		Where("account_id = ? AND id IN ?", accountID, botIDs).
		Find(&rows).Error; err != nil {
		return out
	}
	for _, r := range rows {
		out[strings.TrimSpace(r.ID)] = strings.TrimSpace(r.Name)
	}
	return out
}

func loadDeviceTasks(
	ctx context.Context,
	db *gorm.DB,
	accountID, deviceID string,
	botIDs []string,
	botNames map[string]string,
	genDev *gen.Device,
) ([]gen.DeviceTaskSummary, int, int) {
	tasks := make([]gen.DeviceTaskSummary, 0)
	if db == nil {
		return tasks, 0, 0
	}

	// Build per-run usage map (cost_micros, tokens) from usage_ledger when available.
	runUsageCost := make(map[string]int64)
	runUsageTokens := make(map[string]int64)

	if len(botIDs) > 0 && sqlTableExists(ctx, db, "runs") {
		type runRow struct {
			ID        string     `gorm:"column:id"`
			BotID     string     `gorm:"column:bot_id"`
			Origin    string     `gorm:"column:origin"`
			Status    string     `gorm:"column:status"`
			StartedAt time.Time  `gorm:"column:started_at"`
			EndedAt   *time.Time `gorm:"column:ended_at"`
			Usage     *string    `gorm:"column:usage"`
			TaskSlug  *string    `gorm:"column:task_slug"`
		}
		var rows []runRow
		hasTaskSlug := db.Migrator().HasColumn("runs", "task_slug")
		selectCols := "id, bot_id, origin, status, started_at, ended_at, usage"
		if hasTaskSlug {
			selectCols += ", task_slug"
		}
		if err := db.WithContext(ctx).Table("runs").
			Select(selectCols).
			Where("account_id = ? AND bot_id IN ?", accountID, botIDs).
			Order("started_at DESC").
			Limit(maxDeviceTasksReturned).
			Find(&rows).Error; err == nil && len(rows) > 0 {

			runIDs := make([]string, 0, len(rows))
			for _, r := range rows {
				runIDs = append(runIDs, strings.TrimSpace(r.ID))
			}
			if sqlTableExists(ctx, db, "usage_ledger") && len(runIDs) > 0 {
				type ruRow struct {
					RunID      string `gorm:"column:run_id"`
					CostMicros int64  `gorm:"column:cost_micros"`
					Tokens     int64  `gorm:"column:tokens"`
				}
				var ruRows []ruRow
				if err := db.WithContext(ctx).Table("usage_ledger").
					Select("run_id, COALESCE(SUM(CASE WHEN billed_cost_micros > 0 THEN billed_cost_micros ELSE cost_micros END), 0) AS cost_micros, COALESCE(SUM(total_tokens), 0) AS tokens").
					Where("account_id = ? AND run_id IN ?", accountID, runIDs).
					Group("run_id").
					Find(&ruRows).Error; err == nil {
					for _, ru := range ruRows {
						runUsageCost[strings.TrimSpace(ru.RunID)] = ru.CostMicros
						runUsageTokens[strings.TrimSpace(ru.RunID)] = ru.Tokens
					}
				}
			}

			for _, r := range rows {
				rid := strings.TrimSpace(r.ID)
				bid := strings.TrimSpace(r.BotID)
				bName := botNames[bid]
				if bName == "" {
					bName = bid
				}
				taskName := ""
				if r.TaskSlug != nil && strings.TrimSpace(*r.TaskSlug) != "" {
					taskName = humanizeSlug(*r.TaskSlug)
				} else if r.Origin != "" {
					taskName = humanizeSlug(r.Origin) + " task"
				} else {
					taskName = "Agent task"
				}
				costMicros := runUsageCost[rid]
				tokens := runUsageTokens[rid]
				if tokens == 0 && r.Usage != nil && strings.TrimSpace(*r.Usage) != "" {
					var uMap map[string]any
					if json.Unmarshal([]byte(*r.Usage), &uMap) == nil {
						if t, ok := toInt64Any(uMap["total_tokens"]); ok {
							tokens = t
						}
						if c, ok := toInt64Any(uMap["cost_micros"]); ok && costMicros == 0 {
							costMicros = c
						}
					}
				}
				ts := gen.DeviceTaskSummary{
					Id:                   rid,
					TaskName:             taskName,
					BotId:                bid,
					BotName:              bName,
					Status:               mapRunStatus(r.Status),
					StartedAt:            r.StartedAt.UTC(),
					Tokens:               tokens,
					CostCents:            microsToCents(costMicros),
					CreatedByDisplayName: genDev.CreatedByDisplayName,
					CreatedByEmail:       genDev.CreatedByEmail,
				}
				if r.EndedAt != nil {
					t := r.EndedAt.UTC()
					ts.CompletedAt = &t
				}
				tasks = append(tasks, ts)
			}
		}
	}

	if sqlTableExists(ctx, db, "routine_runs") {
		type rrRow struct {
			ID        string     `gorm:"column:id"`
			RoutineID string     `gorm:"column:routine_id"`
			Status    string     `gorm:"column:status"`
			StartedAt time.Time  `gorm:"column:started_at"`
			EndedAt   *time.Time `gorm:"column:ended_at"`
		}
		var rrows []rrRow
		if err := db.WithContext(ctx).Table("routine_runs").
			Select("id, routine_id, status, started_at, ended_at").
			Where("account_id = ? AND device_id = ?", accountID, deviceID).
			Order("started_at DESC").
			Limit(10).
			Find(&rrows).Error; err == nil {
			for _, rr := range rrows {
				ts := gen.DeviceTaskSummary{
					Id:                   strings.TrimSpace(rr.ID),
					TaskName:             "Scheduled routine " + shortID(rr.RoutineID),
					BotId:                strings.TrimSpace(rr.RoutineID),
					BotName:              "Routine runner",
					Status:               mapRunStatus(rr.Status),
					StartedAt:            rr.StartedAt.UTC(),
					CreatedByDisplayName: genDev.RunByDisplayName,
					CreatedByEmail:       genDev.RunByEmail,
				}
				if rr.EndedAt != nil {
					t := rr.EndedAt.UTC()
					ts.CompletedAt = &t
				}
				tasks = append(tasks, ts)
			}
		}
	}

	// Sort active tasks first, then newest started_at descending.
	sort.SliceStable(tasks, func(i, j int) bool {
		ai := isActiveTaskStatus(tasks[i].Status)
		aj := isActiveTaskStatus(tasks[j].Status)
		if ai != aj {
			return ai
		}
		return tasks[i].StartedAt.After(tasks[j].StartedAt)
	})
	if len(tasks) > maxDeviceTasksReturned {
		tasks = tasks[:maxDeviceTasksReturned]
	}

	activeCount := 0
	for _, t := range tasks {
		if isActiveTaskStatus(t.Status) {
			activeCount++
		}
	}
	return tasks, activeCount, len(tasks)
}

func makeEmptyDeviceDailySeries(now time.Time, days int) []gen.DeviceDailyMetricPoint {
	today := time.Date(now.UTC().Year(), now.UTC().Month(), now.UTC().Day(), 0, 0, 0, 0, time.UTC)
	start := today.AddDate(0, 0, -(days - 1))
	series := make([]gen.DeviceDailyMetricPoint, days)
	for i := 0; i < days; i++ {
		series[i] = gen.DeviceDailyMetricPoint{
			Date: start.AddDate(0, 0, i).Format("2006-01-02"),
		}
	}
	return series
}

func loadDeviceDailySeries(
	ctx context.Context,
	db *gorm.DB,
	accountID, deviceID string,
	botIDs, compIDs []string,
	now time.Time,
	days int,
) []gen.DeviceDailyMetricPoint {
	series := makeEmptyDeviceDailySeries(now, days)
	if db == nil {
		return series
	}
	today := time.Date(now.UTC().Year(), now.UTC().Month(), now.UTC().Day(), 0, 0, 0, 0, time.UTC)
	windowStart := today.AddDate(0, 0, -(days - 1))
	windowEnd := today.AddDate(0, 0, 1)

	// If the trailing window ending today has zero usage rows (e.g., seeded
	// historical usage_ledger rows), anchor the visual series to the latest
	// available activity day for this server so charts reflect real history.
	if sqlTableExists(ctx, db, "usage_ledger") {
		if q := buildDeviceUsageQuery(db.WithContext(ctx), accountID, deviceID, botIDs, compIDs); q != nil {
			var cnt int64
			_ = q.Where("at >= ? AND at < ?", windowStart, windowEnd).Count(&cnt).Error
			if cnt == 0 {
				if qMax := buildDeviceUsageQuery(db.WithContext(ctx), accountID, deviceID, botIDs, compIDs); qMax != nil {
					var latestRows []struct {
						At time.Time `gorm:"column:at"`
					}
					_ = qMax.Select("at").Order("at DESC").Limit(1).Scan(&latestRows).Error
					if len(latestRows) > 0 && !latestRows[0].At.IsZero() {
						maxAt := latestRows[0].At
						anchorDay := time.Date(maxAt.UTC().Year(), maxAt.UTC().Month(), maxAt.UTC().Day(), 0, 0, 0, 0, time.UTC)
						series = makeEmptyDeviceDailySeries(anchorDay, days)
						windowStart = anchorDay.AddDate(0, 0, -(days - 1))
						windowEnd = anchorDay.AddDate(0, 0, 1)
					}
				}
			}
		}
	}

	idxByDate := make(map[string]int, days)
	costMicrosByDay := make([]int64, days)
	for i, pt := range series {
		idxByDate[pt.Date] = i
	}

	if sqlTableExists(ctx, db, "usage_ledger") {
		if q := buildDeviceUsageQuery(db.WithContext(ctx), accountID, deviceID, botIDs, compIDs); q != nil {
			type uRow struct {
				At               time.Time `gorm:"column:at"`
				BilledCostMicros int64     `gorm:"column:billed_cost_micros"`
				CostMicros       int64     `gorm:"column:cost_micros"`
				TotalTokens      int64     `gorm:"column:total_tokens"`
				Outcome          string    `gorm:"column:outcome"`
			}
			var rows []uRow
			if err := q.Select("at, billed_cost_micros, cost_micros, total_tokens, outcome").
				Where("at >= ? AND at < ?", windowStart, windowEnd).
				Find(&rows).Error; err == nil {
				for _, r := range rows {
					dayKey := r.At.UTC().Format("2006-01-02")
					idx, ok := idxByDate[dayKey]
					if !ok {
						continue
					}
					cm := r.BilledCostMicros
					if cm <= 0 {
						cm = r.CostMicros
					}
					costMicrosByDay[idx] += cm
					series[idx].Tokens += r.TotalTokens
					if strings.EqualFold(strings.TrimSpace(r.Outcome), "error") {
						series[idx].ErrorCount++
					}
				}
			}
		}
	}

	if len(botIDs) > 0 && sqlTableExists(ctx, db, "runs") {
		type rRow struct {
			StartedAt time.Time `gorm:"column:started_at"`
			Status    string    `gorm:"column:status"`
		}
		var rows []rRow
		if err := db.WithContext(ctx).Table("runs").
			Select("started_at, status").
			Where("account_id = ? AND bot_id IN ? AND started_at >= ? AND started_at < ?", accountID, botIDs, windowStart, windowEnd).
			Find(&rows).Error; err == nil {
			for _, r := range rows {
				dayKey := r.StartedAt.UTC().Format("2006-01-02")
				idx, ok := idxByDate[dayKey]
				if !ok {
					continue
				}
				series[idx].TaskCount++
				if strings.EqualFold(strings.TrimSpace(r.Status), "failed") {
					series[idx].ErrorCount++
				}
			}
		}
	}

	for i := range series {
		series[i].CostCents = microsToCents(costMicrosByDay[i])
	}
	return series
}

func loadDeviceHistory(
	ctx context.Context,
	db *gorm.DB,
	accountID string,
	dev storedevices.Device,
	botIDs []string,
	botNames map[string]string,
	genDev *gen.Device,
) []gen.DeviceHistoryEvent {
	events := make([]gen.DeviceHistoryEvent, 0, 16)

	// Device registration lifecycle event.
	events = append(events, gen.DeviceHistoryEvent{
		Id:         "lifecycle-created-" + dev.ID,
		At:         dev.CreatedAt.UTC(),
		Kind:       gen.Lifecycle,
		Title:      "Server linked to organization",
		Detail:     fmt.Sprintf("%s (%s) joined fleet", dev.Name, dev.Kind),
		Status:     "ok",
		ActorName:  genDev.CreatedByDisplayName,
		ActorEmail: genDev.CreatedByEmail,
	})

	if dev.LastSeenAt != nil {
		events = append(events, gen.DeviceHistoryEvent{
			Id:         "heartbeat-latest-" + dev.ID,
			At:         dev.LastSeenAt.UTC(),
			Kind:       gen.Heartbeat,
			Title:      "Latest heartbeat received",
			Detail:     fmt.Sprintf("Server version %s reported healthy", nonEmptyOr(derefString(dev.Version), "unknown")),
			Status:     "ok",
			ActorName:  genDev.RunByDisplayName,
			ActorEmail: genDev.RunByEmail,
		})
	}
	if dev.RevokedAt != nil {
		events = append(events, gen.DeviceHistoryEvent{
			Id:         "lifecycle-revoked-" + dev.ID,
			At:         dev.RevokedAt.UTC(),
			Kind:       gen.Lifecycle,
			Title:      "Device credential revoked",
			Detail:     "Access token invalidated by organization administrator",
			Status:     "revoked",
			ActorName:  genDev.RunByDisplayName,
			ActorEmail: genDev.RunByEmail,
		})
	}

	if db != nil && sqlTableExists(ctx, db, "device_events") {
		type deRow struct {
			Seq        int64     `gorm:"column:seq"`
			Type       string    `gorm:"column:type"`
			ReceivedAt time.Time `gorm:"column:received_at"`
		}
		var rows []deRow
		if err := db.WithContext(ctx).Table("device_events").
			Select("seq, type, received_at").
			Where("account_id = ? AND device_id = ?", accountID, dev.ID).
			Order("received_at DESC").
			Limit(20).
			Find(&rows).Error; err == nil {
			for _, r := range rows {
				kind := gen.Lifecycle
				if strings.Contains(strings.ToLower(r.Type), "heartbeat") || strings.Contains(strings.ToLower(r.Type), "online") {
					kind = gen.Heartbeat
				} else if strings.Contains(strings.ToLower(r.Type), "run.") {
					kind = gen.TaskRun
				}
				events = append(events, gen.DeviceHistoryEvent{
					Id:         fmt.Sprintf("event-%s-%d", dev.ID, r.Seq),
					At:         r.ReceivedAt.UTC(),
					Kind:       kind,
					Title:      humanizeSlug(strings.ReplaceAll(r.Type, ".", " ")),
					Detail:     fmt.Sprintf("Sequence #%d (%s)", r.Seq, r.Type),
					Status:     "ok",
					ActorName:  genDev.RunByDisplayName,
					ActorEmail: genDev.RunByEmail,
				})
			}
		}
	}

	if db != nil && len(botIDs) > 0 && sqlTableExists(ctx, db, "runs") {
		type rRow struct {
			ID        string    `gorm:"column:id"`
			BotID     string    `gorm:"column:bot_id"`
			Origin    string    `gorm:"column:origin"`
			Status    string    `gorm:"column:status"`
			StartedAt time.Time `gorm:"column:started_at"`
			TaskSlug  *string   `gorm:"column:task_slug"`
		}
		selectCols := "id, bot_id, origin, status, started_at"
		if db.Migrator().HasColumn("runs", "task_slug") {
			selectCols += ", task_slug"
		}
		var rows []rRow
		if err := db.WithContext(ctx).Table("runs").
			Select(selectCols).
			Where("account_id = ? AND bot_id IN ?", accountID, botIDs).
			Order("started_at DESC").
			Limit(20).
			Find(&rows).Error; err == nil {
			for _, r := range rows {
				title := "Task run"
				if r.TaskSlug != nil && strings.TrimSpace(*r.TaskSlug) != "" {
					title = humanizeSlug(*r.TaskSlug)
				} else if r.Origin != "" {
					title = humanizeSlug(r.Origin) + " run"
				}
				bName := botNames[strings.TrimSpace(r.BotID)]
				if bName == "" {
					bName = strings.TrimSpace(r.BotID)
				}
				events = append(events, gen.DeviceHistoryEvent{
					Id:         "run-" + strings.TrimSpace(r.ID),
					At:         r.StartedAt.UTC(),
					Kind:       gen.TaskRun,
					Title:      title,
					Detail:     fmt.Sprintf("Bot %s — status %s", bName, r.Status),
					Status:     strings.TrimSpace(r.Status),
					ActorName:  genDev.CreatedByDisplayName,
					ActorEmail: genDev.CreatedByEmail,
				})
			}
		}
	}

	sort.SliceStable(events, func(i, j int) bool {
		return events[i].At.After(events[j].At)
	})
	if len(events) > maxDeviceHistoryReturned {
		events = events[:maxDeviceHistoryReturned]
	}
	return events
}

func mapRunStatus(raw string) gen.DeviceTaskSummaryStatus {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "running", "in_progress":
		return gen.DeviceTaskSummaryStatusRunning
	case "queued", "pending":
		return gen.DeviceTaskSummaryStatusQueued
	case "waiting_approval", "approval_required":
		return gen.DeviceTaskSummaryStatusWaitingApproval
	case "failed", "error":
		return gen.DeviceTaskSummaryStatusFailed
	case "cancelled", "canceled":
		return gen.DeviceTaskSummaryStatusCancelled
	default:
		return gen.DeviceTaskSummaryStatusSucceeded
	}
}

func isActiveTaskStatus(s gen.DeviceTaskSummaryStatus) bool {
	return s == gen.DeviceTaskSummaryStatusRunning ||
		s == gen.DeviceTaskSummaryStatusQueued ||
		s == gen.DeviceTaskSummaryStatusWaitingApproval
}

func microsToCents(micros int64) int64 {
	if micros <= 0 {
		return 0
	}
	return (micros + 5000) / 10000
}

func mapKeys(m map[string]struct{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func humanizeSlug(s string) string {
	parts := strings.FieldsFunc(strings.TrimSpace(s), func(r rune) bool {
		return r == '-' || r == '_' || r == ' '
	})
	for i, p := range parts {
		if len(p) > 0 {
			parts[i] = strings.ToUpper(p[:1]) + p[1:]
		}
	}
	if len(parts) == 0 {
		return "Task"
	}
	return strings.Join(parts, " ")
}

func shortID(id string) string {
	trimmed := strings.TrimSpace(id)
	if len(trimmed) > 8 {
		return trimmed[len(trimmed)-8:]
	}
	return trimmed
}

func nonEmptyOr(val, fallback string) string {
	if strings.TrimSpace(val) != "" {
		return strings.TrimSpace(val)
	}
	return fallback
}

func toInt64Any(v any) (int64, bool) {
	switch n := v.(type) {
	case float64:
		return int64(n), true
	case int64:
		return n, true
	case int:
		return int64(n), true
	default:
		return 0, false
	}
}

func sqlTableExists(ctx context.Context, db *gorm.DB, table string) bool {
	if db == nil || strings.TrimSpace(table) == "" {
		return false
	}
	dialect := ""
	if db.Dialector != nil {
		dialect = strings.ToLower(strings.TrimSpace(db.Dialector.Name()))
	}
	var cnt int64
	if strings.Contains(dialect, "sqlite") {
		if err := db.WithContext(ctx).Raw("SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?", table).Scan(&cnt).Error; err == nil {
			return cnt > 0
		}
		return false
	}
	if strings.Contains(dialect, "postgres") {
		if err := db.WithContext(ctx).Raw("SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = current_schema() AND table_name = ?", table).Scan(&cnt).Error; err == nil {
			return cnt > 0
		}
		return false
	}
	return db.WithContext(ctx).Migrator().HasTable(table)
}

package prodcap

import (
	"context"
	"fmt"
	"strings"

	"gorm.io/gorm/clause"

	"github.com/hugo-ai/hugo/pkg/ports"
	portprodcap "github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

// --- 6. ResearchBundleRepo (tenant + bot, RLS: research_bundles) ---

// ResearchBundleRepo manages tenant-scoped deep-research bundles.
type ResearchBundleRepo struct {
	store *Store
}

var _ ports.Repo[ResearchBundle] = (*ResearchBundleRepo)(nil)

func (r *ResearchBundleRepo) Get(ctx context.Context, id string) (ResearchBundle, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return ResearchBundle{}, err
	}
	if err := validateChar26("id", id, true); err != nil {
		return ResearchBundle{}, ports.ErrNotFound
	}
	var row ResearchBundle
	if err := r.store.dbFor(ctx).Where("id = ? AND account_id = ?", id, acct).First(&row).Error; err != nil {
		return ResearchBundle{}, mapDBError(err)
	}
	return row, nil
}

func (r *ResearchBundleRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[ResearchBundle], error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return ports.Page[ResearchBundle]{}, err
	}
	limit := clampLimit(opts.Limit)
	afterID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[ResearchBundle]{}, err
	}
	q := r.store.dbFor(ctx).Model(&ResearchBundle{}).Where("account_id = ?", acct)
	if v := opts.Filter["bot_id"]; v != "" {
		q = q.Where("bot_id = ?", v)
	}
	if v := opts.Filter["status"]; v != "" {
		q = q.Where("status = ?", v)
	}
	if v := opts.Filter["title"]; v != "" {
		q = q.Where("title = ?", v)
	}
	if afterID != "" {
		q = q.Where("id > ?", afterID)
	}
	var rows []ResearchBundle
	if err := q.Order("id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[ResearchBundle]{}, mapDBError(err)
	}
	var next string
	if len(rows) > limit {
		next = encodeCursor(rows[limit-1].ID)
		rows = rows[:limit]
	}
	return ports.Page[ResearchBundle]{Items: rows, NextCursor: next}, nil
}

func (r *ResearchBundleRepo) Put(ctx context.Context, v ResearchBundle) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if v.ID == "" {
		v.ID = NewULID()
	}
	if err := validateChar26("id", v.ID, true); err != nil {
		return err
	}
	if err := validateChar26("bot_id", v.BotID, true); err != nil {
		return err
	}
	if err := validateChar26Ptr("conversation_id", v.ConversationID); err != nil {
		return err
	}
	if err := validateChar26Ptr("run_id", v.RunID); err != nil {
		return err
	}
	if strings.TrimSpace(v.Title) == "" || strings.TrimSpace(v.Query) == "" {
		return fmt.Errorf("%w: title and query are required", ports.ErrInvalidInput)
	}
	if !portprodcap.ResearchStatus(v.Status).Valid() {
		return fmt.Errorf("%w: invalid research status %q", ports.ErrInvalidInput, v.Status)
	}
	if !portprodcap.ArtifactFormat(v.ArtifactFormat).Valid() {
		return fmt.Errorf("%w: invalid artifact_format %q", ports.ErrInvalidInput, v.ArtifactFormat)
	}
	if !portprodcap.StorageTier(v.StorageTier).ValidDefault() {
		return fmt.Errorf("%w: invalid storage_tier %q", ports.ErrInvalidInput, v.StorageTier)
	}
	if v.SubQuestions, err = normalizeJSON(v.SubQuestions, "[]"); err != nil {
		return fmt.Errorf("%w: sub_questions: %v", ports.ErrInvalidInput, err)
	}
	if v.Contradictions, err = normalizeJSON(v.Contradictions, "[]"); err != nil {
		return fmt.Errorf("%w: contradictions: %v", ports.ErrInvalidInput, err)
	}
	now := r.store.now()
	v.AccountID = acct
	if v.CreatedAt.IsZero() {
		v.CreatedAt = now
	} else {
		v.CreatedAt = normalizeTime(v.CreatedAt)
	}
	if v.UpdatedAt.IsZero() {
		v.UpdatedAt = now
	} else {
		v.UpdatedAt = normalizeTime(v.UpdatedAt)
	}

	res := r.store.dbFor(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		DoUpdates: clause.Assignments(map[string]any{
			"bot_id":            v.BotID,
			"conversation_id":   v.ConversationID,
			"run_id":            v.RunID,
			"title":             v.Title,
			"query":             v.Query,
			"status":            v.Status,
			"sub_questions":     v.SubQuestions,
			"contradictions":    v.Contradictions,
			"artifact_blob_sha": v.ArtifactBlobSHA,
			"artifact_format":   v.ArtifactFormat,
			"storage_tier":      v.StorageTier,
			"updated_at":        v.UpdatedAt,
		}),
		Where: clause.Where{
			Exprs: []clause.Expression{
				clause.Expr{SQL: "research_bundles.account_id = ?", Vars: []any{acct}},
			},
		},
	}).Create(&v)
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: research_bundle owned by another tenant", ports.ErrConflict)
	}
	r.store.logEvent(ctx, acct, v.BotID, derefStr(v.RunID), "ok", "research_bundles", "put")
	return nil
}

func (r *ResearchBundleRepo) Delete(ctx context.Context, id string) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if err := validateChar26("id", id, true); err != nil {
		return ports.ErrNotFound
	}
	err = r.store.InTx(ctx, func(txCtx context.Context) error {
		tx := r.store.dbFor(txCtx)
		if err := tx.Where("account_id = ? AND bundle_id = ?", acct, id).Delete(&GathererNote{}).Error; err != nil {
			return mapDBError(err)
		}
		if err := tx.Where("account_id = ? AND bundle_id = ?", acct, id).Delete(&GathererSource{}).Error; err != nil {
			return mapDBError(err)
		}
		res := tx.Where("id = ? AND account_id = ?", id, acct).Delete(&ResearchBundle{})
		if res.Error != nil {
			return mapDBError(res.Error)
		}
		if res.RowsAffected == 0 {
			return ports.ErrNotFound
		}
		return nil
	})
	if err != nil {
		return err
	}
	r.store.logEvent(ctx, acct, "", "", "ok", "research_bundles", "delete")
	return nil
}

// --- 7. GathererSourceRepo (tenant + bot, RLS: gatherer_sources) ---

// GathererSourceRepo manages tenant-scoped untrusted research sources.
type GathererSourceRepo struct {
	store *Store
}

var _ ports.Repo[GathererSource] = (*GathererSourceRepo)(nil)

func (r *GathererSourceRepo) Get(ctx context.Context, id string) (GathererSource, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return GathererSource{}, err
	}
	if err := validateChar26("id", id, true); err != nil {
		return GathererSource{}, ports.ErrNotFound
	}
	var row GathererSource
	if err := r.store.dbFor(ctx).Where("id = ? AND account_id = ?", id, acct).First(&row).Error; err != nil {
		return GathererSource{}, mapDBError(err)
	}
	return row, nil
}

func (r *GathererSourceRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[GathererSource], error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return ports.Page[GathererSource]{}, err
	}
	limit := clampLimit(opts.Limit)
	afterID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[GathererSource]{}, err
	}
	q := r.store.dbFor(ctx).Model(&GathererSource{}).Where("account_id = ?", acct)
	if v := opts.Filter["bundle_id"]; v != "" {
		q = q.Where("bundle_id = ?", v)
	}
	if v := opts.Filter["source_kind"]; v != "" {
		q = q.Where("source_kind = ?", v)
	}
	if v := opts.Filter["uri"]; v != "" {
		q = q.Where("uri = ?", v)
	}
	if afterID != "" {
		q = q.Where("id > ?", afterID)
	}
	var rows []GathererSource
	if err := q.Order("id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[GathererSource]{}, mapDBError(err)
	}
	var next string
	if len(rows) > limit {
		next = encodeCursor(rows[limit-1].ID)
		rows = rows[:limit]
	}
	return ports.Page[GathererSource]{Items: rows, NextCursor: next}, nil
}

// ListByBundle returns all gatherer sources for bundleID within the caller's tenant.
func (r *GathererSourceRepo) ListByBundle(ctx context.Context, bundleID string) ([]GathererSource, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return nil, err
	}
	if err := validateChar26("bundle_id", bundleID, true); err != nil {
		return nil, err
	}
	var rows []GathererSource
	if err := r.store.dbFor(ctx).
		Where("account_id = ? AND bundle_id = ?", acct, bundleID).
		Order("fetched_at ASC, id ASC").
		Find(&rows).Error; err != nil {
		return nil, mapDBError(err)
	}
	return rows, nil
}

func (r *GathererSourceRepo) Put(ctx context.Context, v GathererSource) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if v.ID == "" {
		v.ID = NewULID()
	}
	if err := validateChar26("id", v.ID, true); err != nil {
		return err
	}
	if err := validateChar26("bundle_id", v.BundleID, true); err != nil {
		return err
	}
	if !portprodcap.SourceKind(v.SourceKind).Valid() {
		return fmt.Errorf("%w: invalid source_kind %q", ports.ErrInvalidInput, v.SourceKind)
	}
	if strings.TrimSpace(v.URI) == "" {
		return fmt.Errorf("%w: uri is required", ports.ErrInvalidInput)
	}
	v.AccountID = acct
	if v.FetchedAt.IsZero() {
		v.FetchedAt = r.store.now()
	} else {
		v.FetchedAt = normalizeTime(v.FetchedAt)
	}

	// Verify parent bundle belongs to caller's tenant.
	var bundleCount int64
	if err := r.store.dbFor(ctx).Table("research_bundles").
		Where("id = ? AND account_id = ?", v.BundleID, acct).
		Count(&bundleCount).Error; err != nil {
		return mapDBError(err)
	}
	if bundleCount == 0 {
		return ports.ErrNotFound
	}

	res := r.store.dbFor(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		DoUpdates: clause.Assignments(map[string]any{
			"bundle_id":         v.BundleID,
			"source_kind":       v.SourceKind,
			"uri":               v.URI,
			"title":             v.Title,
			"snapshot_blob_sha": v.SnapshotBlobSHA,
			"content_hash":      v.ContentHash,
			"tainted":           v.Tainted,
			"fetched_at":        v.FetchedAt,
		}),
		Where: clause.Where{
			Exprs: []clause.Expression{
				clause.Expr{SQL: "gatherer_sources.account_id = ?", Vars: []any{acct}},
			},
		},
	}).Create(&v)
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: gatherer_source owned by another tenant", ports.ErrConflict)
	}
	r.store.logEvent(ctx, acct, "", "", "ok", "gatherer_sources", "put")
	return nil
}

func (r *GathererSourceRepo) Delete(ctx context.Context, id string) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if err := validateChar26("id", id, true); err != nil {
		return ports.ErrNotFound
	}
	err = r.store.InTx(ctx, func(txCtx context.Context) error {
		tx := r.store.dbFor(txCtx)
		if err := tx.Model(&GathererNote{}).
			Where("account_id = ? AND source_id = ?", acct, id).
			Update("source_id", nil).Error; err != nil {
			return mapDBError(err)
		}
		res := tx.Where("id = ? AND account_id = ?", id, acct).Delete(&GathererSource{})
		if res.Error != nil {
			return mapDBError(res.Error)
		}
		if res.RowsAffected == 0 {
			return ports.ErrNotFound
		}
		return nil
	})
	if err != nil {
		return err
	}
	r.store.logEvent(ctx, acct, "", "", "ok", "gatherer_sources", "delete")
	return nil
}

// --- 8. GathererNoteRepo (tenant + bot, RLS: gatherer_notes) ---

// GathererNoteRepo manages tenant-scoped structured research notes.
type GathererNoteRepo struct {
	store *Store
}

var _ ports.Repo[GathererNote] = (*GathererNoteRepo)(nil)

func (r *GathererNoteRepo) Get(ctx context.Context, id string) (GathererNote, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return GathererNote{}, err
	}
	if err := validateChar26("id", id, true); err != nil {
		return GathererNote{}, ports.ErrNotFound
	}
	var row GathererNote
	if err := r.store.dbFor(ctx).Where("id = ? AND account_id = ?", id, acct).First(&row).Error; err != nil {
		return GathererNote{}, mapDBError(err)
	}
	return row, nil
}

func (r *GathererNoteRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[GathererNote], error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return ports.Page[GathererNote]{}, err
	}
	limit := clampLimit(opts.Limit)
	afterID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[GathererNote]{}, err
	}
	q := r.store.dbFor(ctx).Model(&GathererNote{}).Where("account_id = ?", acct)
	if v := opts.Filter["bundle_id"]; v != "" {
		q = q.Where("bundle_id = ?", v)
	}
	if v := opts.Filter["source_id"]; v != "" {
		q = q.Where("source_id = ?", v)
	}
	if v := opts.Filter["confidence"]; v != "" {
		q = q.Where("confidence = ?", v)
	}
	if v := opts.Filter["claim"]; v != "" {
		q = q.Where("claim = ?", v)
	}
	if afterID != "" {
		q = q.Where("id > ?", afterID)
	}
	var rows []GathererNote
	if err := q.Order("id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[GathererNote]{}, mapDBError(err)
	}
	var next string
	if len(rows) > limit {
		next = encodeCursor(rows[limit-1].ID)
		rows = rows[:limit]
	}
	return ports.Page[GathererNote]{Items: rows, NextCursor: next}, nil
}

// ListByBundle returns all notes for bundleID within the caller's tenant.
func (r *GathererNoteRepo) ListByBundle(ctx context.Context, bundleID string) ([]GathererNote, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return nil, err
	}
	if err := validateChar26("bundle_id", bundleID, true); err != nil {
		return nil, err
	}
	var rows []GathererNote
	if err := r.store.dbFor(ctx).
		Where("account_id = ? AND bundle_id = ?", acct, bundleID).
		Order("sub_question_idx ASC, id ASC").
		Find(&rows).Error; err != nil {
		return nil, mapDBError(err)
	}
	return rows, nil
}

func (r *GathererNoteRepo) Put(ctx context.Context, v GathererNote) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if v.ID == "" {
		v.ID = NewULID()
	}
	if err := validateChar26("id", v.ID, true); err != nil {
		return err
	}
	if err := validateChar26("bundle_id", v.BundleID, true); err != nil {
		return err
	}
	if err := validateChar26Ptr("source_id", v.SourceID); err != nil {
		return err
	}
	if v.SubQuestionIdx < 0 {
		return fmt.Errorf("%w: sub_question_idx must be >= 0", ports.ErrInvalidInput)
	}
	if strings.TrimSpace(v.Claim) == "" || strings.TrimSpace(v.Excerpt) == "" {
		return fmt.Errorf("%w: claim and excerpt are required", ports.ErrInvalidInput)
	}
	if !portprodcap.NoteConfidence(v.Confidence).Valid() {
		return fmt.Errorf("%w: invalid confidence %q", ports.ErrInvalidInput, v.Confidence)
	}
	v.AccountID = acct
	if v.CreatedAt.IsZero() {
		v.CreatedAt = r.store.now()
	} else {
		v.CreatedAt = normalizeTime(v.CreatedAt)
	}

	// Verify parent bundle belongs to caller's tenant.
	var bundleCount int64
	if err := r.store.dbFor(ctx).Table("research_bundles").
		Where("id = ? AND account_id = ?", v.BundleID, acct).
		Count(&bundleCount).Error; err != nil {
		return mapDBError(err)
	}
	if bundleCount == 0 {
		return ports.ErrNotFound
	}
	// If source_id is supplied, verify source belongs to caller's tenant and same bundle.
	if v.SourceID != nil {
		var srcCount int64
		if err := r.store.dbFor(ctx).Table("gatherer_sources").
			Where("id = ? AND account_id = ? AND bundle_id = ?", *v.SourceID, acct, v.BundleID).
			Count(&srcCount).Error; err != nil {
			return mapDBError(err)
		}
		if srcCount == 0 {
			return ports.ErrNotFound
		}
	}

	res := r.store.dbFor(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		DoUpdates: clause.Assignments(map[string]any{
			"bundle_id":        v.BundleID,
			"source_id":        v.SourceID,
			"sub_question_idx": v.SubQuestionIdx,
			"claim":            v.Claim,
			"excerpt":          v.Excerpt,
			"confidence":       v.Confidence,
		}),
		Where: clause.Where{
			Exprs: []clause.Expression{
				clause.Expr{SQL: "gatherer_notes.account_id = ?", Vars: []any{acct}},
			},
		},
	}).Create(&v)
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: gatherer_note owned by another tenant", ports.ErrConflict)
	}
	r.store.logEvent(ctx, acct, "", "", "ok", "gatherer_notes", "put")
	return nil
}

func (r *GathererNoteRepo) Delete(ctx context.Context, id string) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if err := validateChar26("id", id, true); err != nil {
		return ports.ErrNotFound
	}
	res := r.store.dbFor(ctx).Where("id = ? AND account_id = ?", id, acct).Delete(&GathererNote{})
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	r.store.logEvent(ctx, acct, "", "", "ok", "gatherer_notes", "delete")
	return nil
}

package fakes

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
)

var (
	_ ports.SkillFileRepo           = (*MemorySkillFileRepo)(nil)
	_ ports.SkillScriptApprovalRepo = (*MemorySkillScriptApprovalRepo)(nil)
	_ ports.SkillScriptRunner       = (*FakeSkillScriptRunner)(nil)
	_ ports.KnowledgeRepo           = (*MemoryKnowledgeRepo)(nil)
	_ ports.CredentialVault         = (*MemoryCredentialVault)(nil)
	_ ports.SecretScrubber          = (*MemorySecretScrubber)(nil)
)

// --- MemorySkillFileRepo ---

type skillFileKey struct {
	accountID string
	skillID   string
	revision  int
	path      string
}

// MemorySkillFileRepo is a thread-safe, tenant-isolated in-memory fake for
// ports.SkillFileRepo.
type MemorySkillFileRepo struct {
	mu    sync.RWMutex
	clock ports.Clock
	blobs ports.Blobs
	files map[skillFileKey]ports.SkillFile
}

// NewMemorySkillFileRepo constructs a MemorySkillFileRepo optionally backed by
// blobs for Materialize content reads.
func NewMemorySkillFileRepo(clock ports.Clock, blobs ports.Blobs) *MemorySkillFileRepo {
	if clock == nil {
		clock = ports.RealClock{}
	}
	return &MemorySkillFileRepo{
		clock: clock,
		blobs: blobs,
		files: make(map[skillFileKey]ports.SkillFile),
	}
}

func (r *MemorySkillFileRepo) ListFiles(ctx context.Context, skillID string, revision int) ([]ports.SkillFile, error) {
	if err := checkCtx(ctx); err != nil {
		return nil, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	if skillID == "" || revision <= 0 {
		return nil, ports.ErrInvalidInput
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []ports.SkillFile
	for k, f := range r.files {
		if k.accountID == acct && k.skillID == skillID && k.revision == revision {
			out = append(out, f)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

func (r *MemorySkillFileRepo) GetFile(ctx context.Context, skillID string, revision int, path string) (ports.SkillFile, error) {
	if err := checkCtx(ctx); err != nil {
		return ports.SkillFile{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.SkillFile{}, err
	}
	if skillID == "" || revision <= 0 {
		return ports.SkillFile{}, ports.ErrInvalidInput
	}
	if err := ports.ValidateSkillFilePath(path); err != nil {
		return ports.SkillFile{}, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	f, ok := r.files[skillFileKey{accountID: acct, skillID: skillID, revision: revision, path: path}]
	if !ok {
		return ports.SkillFile{}, ports.ErrNotFound
	}
	return f, nil
}

func (r *MemorySkillFileRepo) PutFile(ctx context.Context, file ports.SkillFile) error {
	if err := checkCtx(ctx); err != nil {
		return err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if file.SkillID == "" || file.Revision <= 0 || file.BlobSHA == "" || file.SHA256 == "" || file.Size < 0 {
		return ports.ErrInvalidInput
	}
	if err := ports.ValidateSkillFilePath(file.Path); err != nil {
		return err
	}
	if file.ContentType == "" {
		file.ContentType = "application/octet-stream"
	}
	if file.CreatedAt.IsZero() {
		file.CreatedAt = r.clock.Now().UTC()
	} else {
		file.CreatedAt = file.CreatedAt.UTC()
	}
	file.AccountID = acct

	r.mu.Lock()
	defer r.mu.Unlock()
	var count int
	var totalBytes int64
	k := skillFileKey{accountID: acct, skillID: file.SkillID, revision: file.Revision, path: file.Path}
	for ek, ef := range r.files {
		if ek.accountID == acct && ek.skillID == file.SkillID && ek.revision == file.Revision && ek.path != file.Path {
			count++
			totalBytes += ef.Size
		}
	}
	if count+1 > ports.MaxSkillBundleFiles || totalBytes+file.Size > ports.MaxSkillBundleBytes {
		return ports.ErrInvalidInput
	}
	r.files[k] = file
	return nil
}

func (r *MemorySkillFileRepo) DeleteFile(ctx context.Context, skillID string, revision int, path string) error {
	if err := checkCtx(ctx); err != nil {
		return err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if skillID == "" || revision <= 0 {
		return ports.ErrInvalidInput
	}
	if err := ports.ValidateSkillFilePath(path); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	k := skillFileKey{accountID: acct, skillID: skillID, revision: revision, path: path}
	if _, ok := r.files[k]; !ok {
		return ports.ErrNotFound
	}
	delete(r.files, k)
	return nil
}

func (r *MemorySkillFileRepo) Materialize(ctx context.Context, skillID string, revision int, destDir string) (string, error) {
	files, err := r.ListFiles(ctx, skillID, revision)
	if err != nil {
		return "", err
	}
	if len(files) == 0 {
		return "", ports.ErrNotFound
	}
	if destDir == "" {
		return "", ports.ErrInvalidInput
	}
	cleanDest, err := filepath.Abs(destDir)
	if err != nil {
		return "", ports.ErrInvalidInput
	}
	if err := os.MkdirAll(cleanDest, 0o750); err != nil {
		return "", err
	}
	for _, f := range files {
		if err := ports.ValidateSkillFilePath(f.Path); err != nil {
			return "", err
		}
		target := filepath.Join(cleanDest, filepath.FromSlash(f.Path))
		rel, err := filepath.Rel(cleanDest, target)
		if err != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
			return "", ports.ErrInvalidInput
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
			return "", err
		}
		var data []byte
		if r.blobs != nil {
			rc, _, err := r.blobs.Get(ctx, f.BlobSHA)
			if err != nil {
				return "", err
			}
			data, err = io.ReadAll(rc)
			_ = rc.Close()
			if err != nil {
				return "", err
			}
		}
		mode := os.FileMode(0o644)
		if f.Executable {
			mode = 0o755
		}
		if err := os.WriteFile(target, data, mode); err != nil {
			return "", err
		}
	}
	return ports.ComputeSkillBundleDigest(files), nil
}

// --- MemorySkillScriptApprovalRepo ---

// MemorySkillScriptApprovalRepo is a thread-safe, tenant-isolated fake for
// ports.SkillScriptApprovalRepo.
type MemorySkillScriptApprovalRepo struct {
	mu      sync.RWMutex
	clock   ports.Clock
	nextSeq int
	rows    map[repoKey]ports.SkillScriptApproval
}

// NewMemorySkillScriptApprovalRepo constructs an empty approval fake.
func NewMemorySkillScriptApprovalRepo(clock ports.Clock) *MemorySkillScriptApprovalRepo {
	if clock == nil {
		clock = ports.RealClock{}
	}
	return &MemorySkillScriptApprovalRepo{
		clock: clock,
		rows:  make(map[repoKey]ports.SkillScriptApproval),
	}
}

func (r *MemorySkillScriptApprovalRepo) Lookup(ctx context.Context, skillID, scriptPath, scriptSHA256 string) (ports.SkillScriptApproval, error) {
	if err := checkCtx(ctx); err != nil {
		return ports.SkillScriptApproval{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.SkillScriptApproval{}, err
	}
	if skillID == "" || scriptPath == "" || scriptSHA256 == "" {
		return ports.SkillScriptApproval{}, ports.ErrInvalidInput
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	var match *ports.SkillScriptApproval
	for k, row := range r.rows {
		if k.accountID != acct || row.RevokedAt != nil {
			continue
		}
		if row.SkillID == skillID && row.ScriptPath == scriptPath && row.ScriptSHA256 == scriptSHA256 {
			if match == nil || row.ApprovedAt.After(match.ApprovedAt) || (row.ApprovedAt.Equal(match.ApprovedAt) && row.ID > match.ID) {
				cp := cloneSkillApproval(row)
				match = &cp
			}
		}
	}
	if match == nil {
		return ports.SkillScriptApproval{}, ports.ErrNotFound
	}
	return *match, nil
}

func (r *MemorySkillScriptApprovalRepo) Record(ctx context.Context, approval ports.SkillScriptApproval) error {
	if err := checkCtx(ctx); err != nil {
		return err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if approval.SkillID == "" || approval.ScriptSHA256 == "" || approval.ApprovedBy == "" || !approval.Runtime.Valid() {
		return ports.ErrInvalidInput
	}
	if err := ports.ValidateSkillFilePath(approval.ScriptPath); err != nil {
		return err
	}
	if !strings.HasPrefix(approval.ScriptPath, "scripts/") {
		return ports.ErrInvalidInput
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if approval.ID == "" {
		r.nextSeq++
		approval.ID = fmt.Sprintf("01J0SKAP%018d", r.nextSeq)
	}
	if approval.ApprovedAt.IsZero() {
		approval.ApprovedAt = r.clock.Now().UTC()
	} else {
		approval.ApprovedAt = approval.ApprovedAt.UTC()
	}
	approval.AccountID = acct
	r.rows[repoKey{accountID: acct, id: approval.ID}] = cloneSkillApproval(approval)
	return nil
}

func (r *MemorySkillScriptApprovalRepo) Revoke(ctx context.Context, id string, revokedAt time.Time) error {
	if err := checkCtx(ctx); err != nil {
		return err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if id == "" {
		return ports.ErrNotFound
	}
	if revokedAt.IsZero() {
		revokedAt = r.clock.Now().UTC()
	} else {
		revokedAt = revokedAt.UTC()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	k := repoKey{accountID: acct, id: id}
	row, ok := r.rows[k]
	if !ok {
		return ports.ErrNotFound
	}
	ts := revokedAt
	row.RevokedAt = &ts
	r.rows[k] = row
	return nil
}

func (r *MemorySkillScriptApprovalRepo) ListBySkill(ctx context.Context, skillID string) ([]ports.SkillScriptApproval, error) {
	if err := checkCtx(ctx); err != nil {
		return nil, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	if skillID == "" {
		return nil, ports.ErrInvalidInput
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []ports.SkillScriptApproval
	for k, row := range r.rows {
		if k.accountID == acct && row.SkillID == skillID {
			out = append(out, cloneSkillApproval(row))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func cloneSkillApproval(a ports.SkillScriptApproval) ports.SkillScriptApproval {
	if a.RevokedAt != nil {
		t := *a.RevokedAt
		a.RevokedAt = &t
	}
	return a
}

// --- FakeSkillScriptRunner ---

// ScriptedScriptStep configures one deterministic outcome returned by
// FakeSkillScriptRunner.RunScript.
type ScriptedScriptStep struct {
	Result ports.SkillScriptResult
	Err    error
}

// FakeSkillScriptRunner is a deterministic recording double for
// ports.SkillScriptRunner.
type FakeSkillScriptRunner struct {
	mu       sync.Mutex
	steps    []ScriptedScriptStep
	fallback ScriptedScriptStep
	calls    []ports.SkillScriptRequest
}

// NewFakeSkillScriptRunner creates a FakeSkillScriptRunner with optional
// pre-queued steps.
func NewFakeSkillScriptRunner(steps ...ScriptedScriptStep) *FakeSkillScriptRunner {
	return &FakeSkillScriptRunner{
		steps: append([]ScriptedScriptStep(nil), steps...),
	}
}

// SetDefault sets the result/error returned when the scripted queue is empty.
func (f *FakeSkillScriptRunner) SetDefault(step ScriptedScriptStep) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fallback = step
}

func (f *FakeSkillScriptRunner) RunScript(ctx context.Context, req ports.SkillScriptRequest) (ports.SkillScriptResult, error) {
	if err := checkCtx(ctx); err != nil {
		return ports.SkillScriptResult{}, err
	}
	if !req.Runtime.Valid() || req.SkillID == "" {
		return ports.SkillScriptResult{}, ports.ErrInvalidInput
	}
	if err := ports.ValidateSkillFilePath(req.ScriptPath); err != nil {
		return ports.SkillScriptResult{}, err
	}
	if !strings.HasPrefix(req.ScriptPath, "scripts/") {
		return ports.SkillScriptResult{}, ports.ErrInvalidInput
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := req
	cp.Args = slices.Clone(req.Args)
	cp.Stdin = slices.Clone(req.Stdin)
	cp.SecretRefs = slices.Clone(req.SecretRefs)
	f.calls = append(f.calls, cp)
	if len(f.steps) > 0 {
		step := f.steps[0]
		f.steps = f.steps[1:]
		return step.Result, step.Err
	}
	return f.fallback.Result, f.fallback.Err
}

// Calls returns a snapshot of all requests passed to RunScript.
func (f *FakeSkillScriptRunner) Calls() []ports.SkillScriptRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]ports.SkillScriptRequest, len(f.calls))
	for i, c := range f.calls {
		c.Args = slices.Clone(c.Args)
		c.Stdin = slices.Clone(c.Stdin)
		c.SecretRefs = slices.Clone(c.SecretRefs)
		out[i] = c
	}
	return out
}

// --- MemoryKnowledgeRepo ---

type knowledgeNaturalKey struct {
	accountID string
	layer     ports.KnowledgeLayer
	scopeID   string
	key       string
}

type knowledgeSnapshot struct {
	entries   map[repoKey]ports.KnowledgeEntry
	byNatural map[knowledgeNaturalKey]string
	revisions map[repoKey][]ports.KnowledgeRevision
	nextSeq   int
}

// MemoryKnowledgeRepo is a thread-safe, tenant-isolated, tx-aware fake for
// ports.KnowledgeRepo.
type MemoryKnowledgeRepo struct {
	mu        sync.RWMutex
	tx        *MemoryTx
	clock     ports.Clock
	nextSeq   int
	entries   map[repoKey]ports.KnowledgeEntry
	byNatural map[knowledgeNaturalKey]string
	revisions map[repoKey][]ports.KnowledgeRevision
}

// NewMemoryKnowledgeRepo creates an in-memory KnowledgeRepo fake optionally
// participating in tx.
func NewMemoryKnowledgeRepo(clock ports.Clock, tx *MemoryTx) *MemoryKnowledgeRepo {
	if clock == nil {
		clock = ports.RealClock{}
	}
	r := &MemoryKnowledgeRepo{
		tx:        tx,
		clock:     clock,
		entries:   make(map[repoKey]ports.KnowledgeEntry),
		byNatural: make(map[knowledgeNaturalKey]string),
		revisions: make(map[repoKey][]ports.KnowledgeRevision),
	}
	if tx != nil {
		tx.register(r)
	}
	return r
}

func (r *MemoryKnowledgeRepo) snapshot() any {
	r.mu.RLock()
	defer r.mu.RUnlock()
	s := knowledgeSnapshot{
		entries:   make(map[repoKey]ports.KnowledgeEntry, len(r.entries)),
		byNatural: maps.Clone(r.byNatural),
		revisions: make(map[repoKey][]ports.KnowledgeRevision, len(r.revisions)),
		nextSeq:   r.nextSeq,
	}
	for k, v := range r.entries {
		s.entries[k] = cloneKnowledgeEntry(v)
	}
	for k, revs := range r.revisions {
		cp := make([]ports.KnowledgeRevision, len(revs))
		for i, rv := range revs {
			cp[i] = cloneKnowledgeRevision(rv)
		}
		s.revisions[k] = cp
	}
	return s
}

func (r *MemoryKnowledgeRepo) restore(raw any) {
	s := raw.(knowledgeSnapshot)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries = make(map[repoKey]ports.KnowledgeEntry, len(s.entries))
	for k, v := range s.entries {
		r.entries[k] = cloneKnowledgeEntry(v)
	}
	r.byNatural = maps.Clone(s.byNatural)
	r.revisions = make(map[repoKey][]ports.KnowledgeRevision, len(s.revisions))
	for k, revs := range s.revisions {
		cp := make([]ports.KnowledgeRevision, len(revs))
		for i, rv := range revs {
			cp[i] = cloneKnowledgeRevision(rv)
		}
		r.revisions[k] = cp
	}
	r.nextSeq = s.nextSeq
}

func (r *MemoryKnowledgeRepo) acquireTx(ctx context.Context) func() {
	if r.tx != nil && !r.tx.isActive(ctx) {
		r.tx.mu.Lock()
		return r.tx.mu.Unlock
	}
	return func() {}
}

func (r *MemoryKnowledgeRepo) nextIDLocked(prefix string) string {
	r.nextSeq++
	return fmt.Sprintf("01J0%s%018d", prefix, r.nextSeq)
}

func (r *MemoryKnowledgeRepo) ListByLayer(ctx context.Context, layer ports.KnowledgeLayer, scopeID string, opts ports.ListOpts) (ports.Page[ports.KnowledgeEntry], error) {
	if err := checkCtx(ctx); err != nil {
		return ports.Page[ports.KnowledgeEntry]{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Page[ports.KnowledgeEntry]{}, err
	}
	if layer != "" && !layer.Valid() {
		return ports.Page[ports.KnowledgeEntry]{}, ports.ErrInvalidInput
	}
	var afterID string
	if opts.Cursor != "" {
		dec, decErr := decodeCursor(opts.Cursor)
		if decErr != nil {
			return ports.Page[ports.KnowledgeEntry]{}, ports.ErrInvalidInput
		}
		afterID = dec
	}
	release := r.acquireTx(ctx)
	defer release()

	r.mu.RLock()
	var ids []string
	for k, e := range r.entries {
		if k.accountID != acct {
			continue
		}
		if layer != "" && e.Layer != layer {
			continue
		}
		if scopeID != "" && e.ScopeID != scopeID {
			continue
		}
		if status, ok := opts.Filter["status"]; ok && status != "" && string(e.Status) != status {
			continue
		}
		if q, ok := opts.Filter["q"]; ok && q != "" {
			lq := strings.ToLower(q)
			if !strings.Contains(strings.ToLower(e.Title), lq) &&
				!strings.Contains(strings.ToLower(e.Key), lq) &&
				!strings.Contains(strings.ToLower(e.Content), lq) {
				continue
			}
		}
		if afterID != "" && k.id <= afterID {
			continue
		}
		ids = append(ids, k.id)
	}
	sort.Strings(ids)
	limit := opts.NormalizeLimit()
	hasMore := len(ids) > limit
	if hasMore {
		ids = ids[:limit]
	}
	items := make([]ports.KnowledgeEntry, 0, len(ids))
	for _, id := range ids {
		items = append(items, cloneKnowledgeEntry(r.entries[repoKey{accountID: acct, id: id}]))
	}
	r.mu.RUnlock()

	var nextCursor string
	if hasMore && len(ids) > 0 {
		nextCursor = encodeCursor(ids[len(ids)-1])
	}
	return ports.Page[ports.KnowledgeEntry]{Items: items, NextCursor: nextCursor}, nil
}

func (r *MemoryKnowledgeRepo) Get(ctx context.Context, id string) (ports.KnowledgeEntry, error) {
	if err := checkCtx(ctx); err != nil {
		return ports.KnowledgeEntry{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.KnowledgeEntry{}, err
	}
	if id == "" {
		return ports.KnowledgeEntry{}, ports.ErrNotFound
	}
	release := r.acquireTx(ctx)
	defer release()

	r.mu.RLock()
	defer r.mu.RUnlock()
	e, ok := r.entries[repoKey{accountID: acct, id: id}]
	if !ok {
		return ports.KnowledgeEntry{}, ports.ErrNotFound
	}
	return cloneKnowledgeEntry(e), nil
}

func (r *MemoryKnowledgeRepo) GetByKey(ctx context.Context, layer ports.KnowledgeLayer, scopeID, key string) (ports.KnowledgeEntry, error) {
	if err := checkCtx(ctx); err != nil {
		return ports.KnowledgeEntry{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.KnowledgeEntry{}, err
	}
	if !layer.Valid() || scopeID == "" || key == "" {
		return ports.KnowledgeEntry{}, ports.ErrInvalidInput
	}
	release := r.acquireTx(ctx)
	defer release()

	r.mu.RLock()
	defer r.mu.RUnlock()
	id, ok := r.byNatural[knowledgeNaturalKey{accountID: acct, layer: layer, scopeID: scopeID, key: key}]
	if !ok {
		return ports.KnowledgeEntry{}, ports.ErrNotFound
	}
	return cloneKnowledgeEntry(r.entries[repoKey{accountID: acct, id: id}]), nil
}

func (r *MemoryKnowledgeRepo) PutIfRev(ctx context.Context, entry ports.KnowledgeEntry, baseRev int64, rev ports.KnowledgeRevision) (ports.KnowledgeEntry, error) {
	if err := checkCtx(ctx); err != nil {
		return ports.KnowledgeEntry{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.KnowledgeEntry{}, err
	}
	if baseRev < 0 || !entry.Layer.Valid() || entry.ScopeID == "" || entry.Key == "" || entry.Title == "" || entry.UpdatedBy == "" {
		return ports.KnowledgeEntry{}, ports.ErrInvalidInput
	}
	if entry.Status == "" {
		entry.Status = ports.KnowledgeStatusActive
	}
	if !entry.Status.Valid() {
		return ports.KnowledgeEntry{}, ports.ErrInvalidInput
	}

	release := r.acquireTx(ctx)
	defer release()

	r.mu.Lock()
	defer r.mu.Unlock()

	now := r.clock.Now().UTC()
	natKey := knowledgeNaturalKey{accountID: acct, layer: entry.Layer, scopeID: entry.ScopeID, key: entry.Key}

	if baseRev == 0 {
		if _, exists := r.byNatural[natKey]; exists {
			return ports.KnowledgeEntry{}, ports.ErrConflict
		}
		if entry.ID == "" {
			entry.ID = r.nextIDLocked("KNEN")
		}
		if _, exists := r.entries[repoKey{accountID: acct, id: entry.ID}]; exists {
			return ports.KnowledgeEntry{}, ports.ErrConflict
		}
		entry.AccountID = acct
		entry.Rev = 1
		if entry.CreatedAt.IsZero() {
			entry.CreatedAt = now
		} else {
			entry.CreatedAt = entry.CreatedAt.UTC()
		}
		entry.UpdatedAt = now
		r.entries[repoKey{accountID: acct, id: entry.ID}] = cloneKnowledgeEntry(entry)
		r.byNatural[natKey] = entry.ID
		r.appendRevisionLocked(acct, entry, nil, rev, now)
		return cloneKnowledgeEntry(entry), nil
	}

	if entry.ID == "" {
		id, ok := r.byNatural[natKey]
		if !ok {
			return ports.KnowledgeEntry{}, ports.ErrConflict
		}
		entry.ID = id
	}
	rk := repoKey{accountID: acct, id: entry.ID}
	existing, ok := r.entries[rk]
	if !ok {
		return ports.KnowledgeEntry{}, ports.ErrConflict
	}
	if existing.Rev != baseRev {
		return ports.KnowledgeEntry{}, ports.ErrConflict
	}
	oldNat := knowledgeNaturalKey{accountID: acct, layer: existing.Layer, scopeID: existing.ScopeID, key: existing.Key}
	if natKey != oldNat {
		if otherID, taken := r.byNatural[natKey]; taken && otherID != existing.ID {
			return ports.KnowledgeEntry{}, ports.ErrConflict
		}
		delete(r.byNatural, oldNat)
		r.byNatural[natKey] = existing.ID
	}
	beforeContent := existing.Content
	entry.AccountID = acct
	entry.Rev = baseRev + 1
	entry.CreatedAt = existing.CreatedAt
	entry.UpdatedAt = now
	r.entries[rk] = cloneKnowledgeEntry(entry)
	r.appendRevisionLocked(acct, entry, &beforeContent, rev, now)
	return cloneKnowledgeEntry(entry), nil
}

func (r *MemoryKnowledgeRepo) Propose(ctx context.Context, entry ports.KnowledgeEntry, rev ports.KnowledgeRevision) (ports.KnowledgeEntry, error) {
	entry.Status = ports.KnowledgeStatusProposed
	return r.PutIfRev(ctx, entry, entry.Rev, rev)
}

func (r *MemoryKnowledgeRepo) ApproveProposal(ctx context.Context, id string, approverID string, expectedRev int64) (ports.KnowledgeEntry, error) {
	return r.transitionProposal(ctx, id, approverID, expectedRev, ports.KnowledgeStatusActive, "approved proposal")
}

func (r *MemoryKnowledgeRepo) RejectProposal(ctx context.Context, id string, approverID string, expectedRev int64, reason string) (ports.KnowledgeEntry, error) {
	summary := "rejected proposal"
	if strings.TrimSpace(reason) != "" {
		summary = "rejected proposal: " + strings.TrimSpace(reason)
	}
	return r.transitionProposal(ctx, id, approverID, expectedRev, ports.KnowledgeStatusRejected, summary)
}

func (r *MemoryKnowledgeRepo) transitionProposal(ctx context.Context, id, approverID string, expectedRev int64, targetStatus ports.KnowledgeStatus, summary string) (ports.KnowledgeEntry, error) {
	if err := checkCtx(ctx); err != nil {
		return ports.KnowledgeEntry{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.KnowledgeEntry{}, err
	}
	if id == "" {
		return ports.KnowledgeEntry{}, ports.ErrNotFound
	}
	if approverID == "" || expectedRev <= 0 {
		return ports.KnowledgeEntry{}, ports.ErrInvalidInput
	}
	release := r.acquireTx(ctx)
	defer release()

	r.mu.Lock()
	defer r.mu.Unlock()
	rk := repoKey{accountID: acct, id: id}
	existing, ok := r.entries[rk]
	if !ok {
		return ports.KnowledgeEntry{}, ports.ErrNotFound
	}
	if existing.Status != ports.KnowledgeStatusProposed || existing.Rev != expectedRev {
		return ports.KnowledgeEntry{}, ports.ErrConflict
	}
	now := r.clock.Now().UTC()
	before := existing.Content
	approver := approverID
	existing.Status = targetStatus
	existing.ApprovedBy = &approver
	existing.UpdatedBy = approverID
	existing.Rev = expectedRev + 1
	existing.UpdatedAt = now
	r.entries[rk] = cloneKnowledgeEntry(existing)
	r.appendRevisionLocked(acct, existing, &before, ports.KnowledgeRevision{Summary: summary, Actor: approverID}, now)
	return cloneKnowledgeEntry(existing), nil
}

func (r *MemoryKnowledgeRepo) Promote(ctx context.Context, id string, targetLayer ports.KnowledgeLayer, targetScopeID string, actor string) (ports.KnowledgeEntry, error) {
	if err := checkCtx(ctx); err != nil {
		return ports.KnowledgeEntry{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.KnowledgeEntry{}, err
	}
	if id == "" {
		return ports.KnowledgeEntry{}, ports.ErrNotFound
	}
	if !targetLayer.Valid() || targetScopeID == "" || actor == "" {
		return ports.KnowledgeEntry{}, ports.ErrInvalidInput
	}
	release := r.acquireTx(ctx)
	defer release()

	r.mu.Lock()
	defer r.mu.Unlock()
	src, ok := r.entries[repoKey{accountID: acct, id: id}]
	if !ok {
		return ports.KnowledgeEntry{}, ports.ErrNotFound
	}
	now := r.clock.Now().UTC()
	natKey := knowledgeNaturalKey{accountID: acct, layer: targetLayer, scopeID: targetScopeID, key: src.Key}
	status := ports.KnowledgeStatusActive
	if targetLayer == ports.KnowledgeLayerGlobal {
		status = ports.KnowledgeStatusProposed
	}
	if existingID, exists := r.byNatural[natKey]; exists {
		rk := repoKey{accountID: acct, id: existingID}
		dst := r.entries[rk]
		before := dst.Content
		dst.Title = src.Title
		dst.Content = src.Content
		dst.Status = status
		dst.Rev++
		dst.UpdatedBy = actor
		dst.UpdatedAt = now
		r.entries[rk] = cloneKnowledgeEntry(dst)
		r.appendRevisionLocked(acct, dst, &before, ports.KnowledgeRevision{Summary: "promoted from " + string(src.Layer), Actor: actor}, now)
		return cloneKnowledgeEntry(dst), nil
	}
	dst := ports.KnowledgeEntry{
		ID:          r.nextIDLocked("KNEN"),
		AccountID:   acct,
		Layer:       targetLayer,
		ScopeID:     targetScopeID,
		Key:         src.Key,
		Title:       src.Title,
		Content:     src.Content,
		Status:      status,
		Rev:         1,
		SourceRunID: cloneStringPtr(src.SourceRunID),
		SourceBotID: cloneStringPtr(src.SourceBotID),
		UpdatedBy:   actor,
		UpdatedAt:   now,
		CreatedAt:   now,
	}
	r.entries[repoKey{accountID: acct, id: dst.ID}] = cloneKnowledgeEntry(dst)
	r.byNatural[natKey] = dst.ID
	r.appendRevisionLocked(acct, dst, nil, ports.KnowledgeRevision{Summary: "promoted from " + string(src.Layer), Actor: actor}, now)
	return cloneKnowledgeEntry(dst), nil
}

func (r *MemoryKnowledgeRepo) ListRevisions(ctx context.Context, entryID string, opts ports.ListOpts) (ports.Page[ports.KnowledgeRevision], error) {
	if err := checkCtx(ctx); err != nil {
		return ports.Page[ports.KnowledgeRevision]{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Page[ports.KnowledgeRevision]{}, err
	}
	if entryID == "" {
		return ports.Page[ports.KnowledgeRevision]{}, ports.ErrNotFound
	}
	var afterRev int64
	if opts.Cursor != "" {
		dec, decErr := decodeCursor(opts.Cursor)
		if decErr != nil {
			return ports.Page[ports.KnowledgeRevision]{}, ports.ErrInvalidInput
		}
		parsed, pErr := strconv.ParseInt(dec, 10, 64)
		if pErr != nil {
			return ports.Page[ports.KnowledgeRevision]{}, ports.ErrInvalidInput
		}
		afterRev = parsed
	}
	release := r.acquireTx(ctx)
	defer release()

	r.mu.RLock()
	defer r.mu.RUnlock()
	rk := repoKey{accountID: acct, id: entryID}
	if _, ok := r.entries[rk]; !ok {
		return ports.Page[ports.KnowledgeRevision]{}, ports.ErrNotFound
	}
	revs := r.revisions[rk]
	var filtered []ports.KnowledgeRevision
	for _, rv := range revs {
		if afterRev > 0 && rv.Rev <= afterRev {
			continue
		}
		filtered = append(filtered, cloneKnowledgeRevision(rv))
	}
	sort.Slice(filtered, func(i, j int) bool { return filtered[i].Rev < filtered[j].Rev })
	limit := opts.NormalizeLimit()
	hasMore := len(filtered) > limit
	if hasMore {
		filtered = filtered[:limit]
	}
	var nextCursor string
	if hasMore && len(filtered) > 0 {
		nextCursor = encodeCursor(strconv.FormatInt(filtered[len(filtered)-1].Rev, 10))
	}
	return ports.Page[ports.KnowledgeRevision]{Items: filtered, NextCursor: nextCursor}, nil
}

func (r *MemoryKnowledgeRepo) Undo(ctx context.Context, entryID string, targetRev int64, actor string) (ports.KnowledgeEntry, error) {
	if err := checkCtx(ctx); err != nil {
		return ports.KnowledgeEntry{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.KnowledgeEntry{}, err
	}
	if entryID == "" {
		return ports.KnowledgeEntry{}, ports.ErrNotFound
	}
	if targetRev <= 0 || actor == "" {
		return ports.KnowledgeEntry{}, ports.ErrInvalidInput
	}
	release := r.acquireTx(ctx)
	defer release()

	r.mu.Lock()
	defer r.mu.Unlock()
	rk := repoKey{accountID: acct, id: entryID}
	existing, ok := r.entries[rk]
	if !ok {
		return ports.KnowledgeEntry{}, ports.ErrNotFound
	}
	var found *ports.KnowledgeRevision
	for i := range r.revisions[rk] {
		if r.revisions[rk][i].Rev == targetRev {
			cp := cloneKnowledgeRevision(r.revisions[rk][i])
			found = &cp
			break
		}
	}
	if found == nil {
		return ports.KnowledgeEntry{}, ports.ErrNotFound
	}
	now := r.clock.Now().UTC()
	before := existing.Content
	existing.Content = found.After
	existing.Rev++
	existing.UpdatedBy = actor
	existing.UpdatedAt = now
	r.entries[rk] = cloneKnowledgeEntry(existing)
	r.appendRevisionLocked(acct, existing, &before, ports.KnowledgeRevision{
		Summary: fmt.Sprintf("undo to rev %d", targetRev),
		Actor:   actor,
	}, now)
	return cloneKnowledgeEntry(existing), nil
}

func (r *MemoryKnowledgeRepo) Delete(ctx context.Context, id string) error {
	if err := checkCtx(ctx); err != nil {
		return err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if id == "" {
		return ports.ErrNotFound
	}
	release := r.acquireTx(ctx)
	defer release()

	r.mu.Lock()
	defer r.mu.Unlock()
	rk := repoKey{accountID: acct, id: id}
	existing, ok := r.entries[rk]
	if !ok {
		return ports.ErrNotFound
	}
	delete(r.entries, rk)
	delete(r.revisions, rk)
	delete(r.byNatural, knowledgeNaturalKey{accountID: acct, layer: existing.Layer, scopeID: existing.ScopeID, key: existing.Key})
	return nil
}

func (r *MemoryKnowledgeRepo) appendRevisionLocked(acct string, entry ports.KnowledgeEntry, before *string, rev ports.KnowledgeRevision, now time.Time) {
	if rev.ID == "" {
		rev.ID = r.nextIDLocked("KNRV")
	}
	rev.AccountID = acct
	rev.EntryID = entry.ID
	rev.Layer = entry.Layer
	rev.ScopeID = entry.ScopeID
	rev.Key = entry.Key
	rev.Rev = entry.Rev
	rev.Before = cloneStringPtr(before)
	rev.After = entry.Content
	if rev.Summary == "" {
		rev.Summary = "update"
	}
	if rev.Actor == "" {
		rev.Actor = entry.UpdatedBy
	}
	if rev.CreatedAt.IsZero() {
		rev.CreatedAt = now
	} else {
		rev.CreatedAt = rev.CreatedAt.UTC()
	}
	rk := repoKey{accountID: acct, id: entry.ID}
	r.revisions[rk] = append(r.revisions[rk], cloneKnowledgeRevision(rev))
}

func cloneStringPtr(s *string) *string {
	if s == nil {
		return nil
	}
	v := *s
	return &v
}

func cloneKnowledgeEntry(e ports.KnowledgeEntry) ports.KnowledgeEntry {
	e.SourceRunID = cloneStringPtr(e.SourceRunID)
	e.SourceBotID = cloneStringPtr(e.SourceBotID)
	e.ApprovedBy = cloneStringPtr(e.ApprovedBy)
	return e
}

func cloneKnowledgeRevision(r ports.KnowledgeRevision) ports.KnowledgeRevision {
	r.Before = cloneStringPtr(r.Before)
	r.RunID = cloneStringPtr(r.RunID)
	return r
}

// --- MemoryCredentialVault ---

type storedCredential struct {
	meta       ports.CredentialMeta
	ciphertext []byte
	dekWrapped []byte
	payload    map[string]string
	grants     map[string]ports.CredentialGrant // botID -> grant
}

// MemoryCredentialVault is a thread-safe, tenant-isolated in-memory fake for
// ports.CredentialVault enforcing metadata-only reads, bot grants, and strict
// site_patterns origin matching on ResolveForAction.
type MemoryCredentialVault struct {
	mu      sync.RWMutex
	clock   ports.Clock
	nextSeq int
	creds   map[repoKey]*storedCredential
}

// NewMemoryCredentialVault creates an empty MemoryCredentialVault fake.
func NewMemoryCredentialVault(clock ports.Clock) *MemoryCredentialVault {
	if clock == nil {
		clock = ports.RealClock{}
	}
	return &MemoryCredentialVault{
		clock: clock,
		creds: make(map[repoKey]*storedCredential),
	}
}

func (v *MemoryCredentialVault) ListMeta(ctx context.Context, opts ports.ListOpts) (ports.Page[ports.CredentialMeta], error) {
	if err := checkCtx(ctx); err != nil {
		return ports.Page[ports.CredentialMeta]{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Page[ports.CredentialMeta]{}, err
	}
	var afterID string
	if opts.Cursor != "" {
		dec, decErr := decodeCursor(opts.Cursor)
		if decErr != nil {
			return ports.Page[ports.CredentialMeta]{}, ports.ErrInvalidInput
		}
		afterID = dec
	}

	v.mu.RLock()
	var ids []string
	for k, c := range v.creds {
		if k.accountID != acct {
			continue
		}
		if kind, ok := opts.Filter["kind"]; ok && kind != "" && string(c.meta.Kind) != kind {
			continue
		}
		if scope, ok := opts.Filter["scope"]; ok && scope != "" && string(c.meta.Scope) != scope {
			continue
		}
		if afterID != "" && k.id <= afterID {
			continue
		}
		ids = append(ids, k.id)
	}
	sort.Strings(ids)
	limit := opts.NormalizeLimit()
	hasMore := len(ids) > limit
	if hasMore {
		ids = ids[:limit]
	}
	items := make([]ports.CredentialMeta, 0, len(ids))
	for _, id := range ids {
		items = append(items, v.metaLocked(v.creds[repoKey{accountID: acct, id: id}]))
	}
	v.mu.RUnlock()

	var nextCursor string
	if hasMore && len(ids) > 0 {
		nextCursor = encodeCursor(ids[len(ids)-1])
	}
	return ports.Page[ports.CredentialMeta]{Items: items, NextCursor: nextCursor}, nil
}

func (v *MemoryCredentialVault) GetMeta(ctx context.Context, id string) (ports.CredentialMeta, error) {
	if err := checkCtx(ctx); err != nil {
		return ports.CredentialMeta{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.CredentialMeta{}, err
	}
	if id == "" {
		return ports.CredentialMeta{}, ports.ErrNotFound
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	c, ok := v.creds[repoKey{accountID: acct, id: id}]
	if !ok {
		return ports.CredentialMeta{}, ports.ErrNotFound
	}
	return v.metaLocked(c), nil
}

func (v *MemoryCredentialVault) Create(ctx context.Context, req ports.CredentialCreateRequest) (ports.CredentialMeta, error) {
	if err := checkCtx(ctx); err != nil {
		return ports.CredentialMeta{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.CredentialMeta{}, err
	}
	if !req.Scope.Valid() || !req.Kind.Valid() || strings.TrimSpace(req.Name) == "" || req.CreatedBy == "" {
		return ports.CredentialMeta{}, ports.ErrInvalidInput
	}
	if req.KeyVersion == "" {
		req.KeyVersion = "fake-v1"
	}

	v.mu.Lock()
	defer v.mu.Unlock()
	for k, existing := range v.creds {
		if k.accountID == acct && existing.meta.Name == req.Name && existing.meta.RevokedAt == nil {
			return ports.CredentialMeta{}, ports.ErrConflict
		}
	}
	id := req.ID
	if id == "" {
		v.nextSeq++
		id = fmt.Sprintf("01J0CRED%018d", v.nextSeq)
	}
	rk := repoKey{accountID: acct, id: id}
	if _, exists := v.creds[rk]; exists {
		return ports.CredentialMeta{}, ports.ErrConflict
	}
	now := req.CreatedAt
	if now.IsZero() {
		now = v.clock.Now().UTC()
	} else {
		now = now.UTC()
	}
	sc := &storedCredential{
		meta: ports.CredentialMeta{
			ID:           id,
			AccountID:    acct,
			Scope:        req.Scope,
			OwnerUserID:  cloneStringPtr(req.OwnerUserID),
			Name:         req.Name,
			Kind:         req.Kind,
			SitePatterns: slices.Clone(req.SitePatterns),
			UsernameHint: cloneStringPtr(req.UsernameHint),
			KeyVersion:   req.KeyVersion,
			AllowedTools: slices.Clone(req.AllowedTools),
			CreatedBy:    req.CreatedBy,
			Version:      1,
			CreatedAt:    now,
		},
		ciphertext: slices.Clone(req.Ciphertext),
		dekWrapped: slices.Clone(req.DEKWrapped),
		payload:    maps.Clone(req.Payload),
		grants:     make(map[string]ports.CredentialGrant),
	}
	v.creds[rk] = sc
	return v.metaLocked(sc), nil
}

func (v *MemoryCredentialVault) Rotate(ctx context.Context, req ports.CredentialRotateRequest) (ports.CredentialMeta, error) {
	if err := checkCtx(ctx); err != nil {
		return ports.CredentialMeta{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.CredentialMeta{}, err
	}
	if req.ID == "" {
		return ports.CredentialMeta{}, ports.ErrNotFound
	}
	if req.ExpectedVersion <= 0 {
		return ports.CredentialMeta{}, ports.ErrInvalidInput
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	sc, ok := v.creds[repoKey{accountID: acct, id: req.ID}]
	if !ok {
		return ports.CredentialMeta{}, ports.ErrNotFound
	}
	if sc.meta.RevokedAt != nil {
		return ports.CredentialMeta{}, ports.ErrCredentialRevoked
	}
	if sc.meta.Version != req.ExpectedVersion {
		return ports.CredentialMeta{}, ports.ErrConflict
	}
	now := req.RotatedAt
	if now.IsZero() {
		now = v.clock.Now().UTC()
	} else {
		now = now.UTC()
	}
	if req.SitePatterns != nil {
		sc.meta.SitePatterns = slices.Clone(req.SitePatterns)
	}
	if req.UsernameHint != nil {
		sc.meta.UsernameHint = cloneStringPtr(req.UsernameHint)
	}
	if req.AllowedTools != nil {
		sc.meta.AllowedTools = slices.Clone(req.AllowedTools)
	}
	if req.KeyVersion != "" {
		sc.meta.KeyVersion = req.KeyVersion
	}
	if req.Ciphertext != nil {
		sc.ciphertext = slices.Clone(req.Ciphertext)
	}
	if req.DEKWrapped != nil {
		sc.dekWrapped = slices.Clone(req.DEKWrapped)
	}
	if req.Payload != nil {
		sc.payload = maps.Clone(req.Payload)
	}
	sc.meta.Version++
	sc.meta.RotatedAt = &now
	return v.metaLocked(sc), nil
}

func (v *MemoryCredentialVault) Revoke(ctx context.Context, id string, revokedAt time.Time) error {
	if err := checkCtx(ctx); err != nil {
		return err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if id == "" {
		return ports.ErrNotFound
	}
	if revokedAt.IsZero() {
		revokedAt = v.clock.Now().UTC()
	} else {
		revokedAt = revokedAt.UTC()
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	sc, ok := v.creds[repoKey{accountID: acct, id: id}]
	if !ok {
		return ports.ErrNotFound
	}
	ts := revokedAt
	sc.meta.RevokedAt = &ts
	sc.meta.Version++
	return nil
}

func (v *MemoryCredentialVault) SetBotGrants(ctx context.Context, credentialID string, botIDs []string, grantedBy string) error {
	if err := checkCtx(ctx); err != nil {
		return err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if credentialID == "" {
		return ports.ErrNotFound
	}
	if grantedBy == "" {
		return ports.ErrInvalidInput
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	sc, ok := v.creds[repoKey{accountID: acct, id: credentialID}]
	if !ok {
		return ports.ErrNotFound
	}
	now := v.clock.Now().UTC()
	next := make(map[string]ports.CredentialGrant, len(botIDs))
	for _, botID := range botIDs {
		botID = strings.TrimSpace(botID)
		if botID == "" {
			return ports.ErrInvalidInput
		}
		v.nextSeq++
		next[botID] = ports.CredentialGrant{
			ID:           fmt.Sprintf("01J0CRGR%018d", v.nextSeq),
			AccountID:    acct,
			CredentialID: credentialID,
			BotID:        botID,
			GrantedBy:    grantedBy,
			CreatedAt:    now,
		}
	}
	sc.grants = next
	return nil
}

func (v *MemoryCredentialVault) ResolveForAction(ctx context.Context, req ports.ResolveCredentialRequest) (ports.ResolvedCredential, error) {
	if err := checkCtx(ctx); err != nil {
		return ports.ResolvedCredential{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.ResolvedCredential{}, err
	}
	if req.BotID == "" || (req.CredentialID == "" && req.CredentialName == "") {
		return ports.ResolvedCredential{}, ports.ErrInvalidInput
	}
	v.mu.Lock()
	defer v.mu.Unlock()

	var sc *storedCredential
	if req.CredentialID != "" {
		sc = v.creds[repoKey{accountID: acct, id: req.CredentialID}]
	} else {
		for k, c := range v.creds {
			if k.accountID == acct && c.meta.Name == req.CredentialName && c.meta.RevokedAt == nil {
				sc = c
				break
			}
		}
	}
	if sc == nil {
		return ports.ResolvedCredential{}, ports.ErrNotFound
	}
	if sc.meta.RevokedAt != nil {
		return ports.ResolvedCredential{}, ports.ErrCredentialRevoked
	}
	if _, granted := sc.grants[req.BotID]; !granted {
		return ports.ResolvedCredential{}, ports.ErrCredentialGrantDenied
	}
	if req.Tool != "" && len(sc.meta.AllowedTools) > 0 && !slices.Contains(sc.meta.AllowedTools, req.Tool) {
		return ports.ResolvedCredential{}, ports.ErrInvalidInput
	}
	if len(sc.meta.SitePatterns) > 0 {
		matched := false
		for _, pat := range sc.meta.SitePatterns {
			if ports.MatchOriginPattern(req.Origin, pat) {
				matched = true
				break
			}
		}
		if !matched {
			return ports.ResolvedCredential{}, ports.ErrOriginNotAllowed
		}
	}
	now := v.clock.Now().UTC()
	sc.meta.LastUsedAt = &now
	return ports.ResolvedCredential{
		Meta:    v.metaLocked(sc),
		Payload: maps.Clone(sc.payload),
	}, nil
}

func (v *MemoryCredentialVault) metaLocked(sc *storedCredential) ports.CredentialMeta {
	m := sc.meta
	m.OwnerUserID = cloneStringPtr(sc.meta.OwnerUserID)
	m.UsernameHint = cloneStringPtr(sc.meta.UsernameHint)
	m.SitePatterns = slices.Clone(sc.meta.SitePatterns)
	m.AllowedTools = slices.Clone(sc.meta.AllowedTools)
	if sc.meta.RotatedAt != nil {
		t := *sc.meta.RotatedAt
		m.RotatedAt = &t
	}
	if sc.meta.LastUsedAt != nil {
		t := *sc.meta.LastUsedAt
		m.LastUsedAt = &t
	}
	if sc.meta.RevokedAt != nil {
		t := *sc.meta.RevokedAt
		m.RevokedAt = &t
	}
	if len(sc.grants) > 0 {
		ids := make([]string, 0, len(sc.grants))
		for botID := range sc.grants {
			ids = append(ids, botID)
		}
		sort.Strings(ids)
		m.AllowedBotIDs = ids
	}
	return m
}

// --- MemorySecretScrubber ---

const scrubbedPlaceholder = "[REDACTED]"

// MemorySecretScrubber is a concurrency-safe ports.SecretScrubber fake that
// redacts raw, URL-encoded, and base64-encoded forms of every registered secret.
type MemorySecretScrubber struct {
	mu       sync.RWMutex
	variants []string
	seen     map[string]struct{}
}

// NewMemorySecretScrubber creates an empty MemorySecretScrubber.
func NewMemorySecretScrubber() *MemorySecretScrubber {
	return &MemorySecretScrubber{
		seen: make(map[string]struct{}),
	}
}

func (s *MemorySecretScrubber) Register(secret string) {
	if secret == "" {
		return
	}
	candidates := []string{
		secret,
		url.QueryEscape(secret),
		url.PathEscape(secret),
		base64.StdEncoding.EncodeToString([]byte(secret)),
		base64.RawStdEncoding.EncodeToString([]byte(secret)),
		base64.URLEncoding.EncodeToString([]byte(secret)),
		base64.RawURLEncoding.EncodeToString([]byte(secret)),
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	added := false
	for _, c := range candidates {
		if c == "" {
			continue
		}
		if _, exists := s.seen[c]; !exists {
			s.seen[c] = struct{}{}
			s.variants = append(s.variants, c)
			added = true
		}
	}
	if added {
		// Replace longest encodings first so partial matches never corrupt longer forms.
		sort.Slice(s.variants, func(i, j int) bool {
			if len(s.variants[i]) != len(s.variants[j]) {
				return len(s.variants[i]) > len(s.variants[j])
			}
			return s.variants[i] < s.variants[j]
		})
	}
}

func (s *MemorySecretScrubber) ScrubString(in string) string {
	if in == "" {
		return in
	}
	s.mu.RLock()
	variants := append([]string(nil), s.variants...)
	s.mu.RUnlock()
	out := in
	for _, v := range variants {
		out = strings.ReplaceAll(out, v, scrubbedPlaceholder)
	}
	return out
}

func (s *MemorySecretScrubber) ScrubBytes(in []byte) []byte {
	if len(in) == 0 {
		return slices.Clone(in)
	}
	s.mu.RLock()
	variants := append([]string(nil), s.variants...)
	s.mu.RUnlock()
	out := slices.Clone(in)
	repl := []byte(scrubbedPlaceholder)
	for _, v := range variants {
		out = bytes.ReplaceAll(out, []byte(v), repl)
	}
	return out
}

func checkCtx(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}

package token

import (
	"bytes"
	"container/list"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/hugo-ai/hugo/api/gen"
	authweb "github.com/hugo-ai/hugo/internal/auth/web"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/httpx"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// publicIdemAccountScope is the internal synthetic tenant bucket used to
	// store pre-session Login / ChooseAccount idempotency records inside
	// ports.Repo[httpx.IdempotencyRecord] (which requires a tenant context).
	// Entries are always guarded by the full SHA-256 request fingerprint
	// (including the caller's token/chooser ticket), so callers cannot collide
	// with or read another caller's cached response.
	publicIdemAccountScope = "00000000000000000000000000"

	publicIdemPersistTimeout = 5 * time.Second

	authIdemStatePrefix   = "auth:idem:"
	defaultMaxIdemEntries = 4096

	idemEnvelopeVersion byte = 1
	idemDEKBytes             = 32
)

type publicInflightCall struct {
	done   chan struct{}
	record *httpx.IdempotencyRecord
}

var uncachedPublicHeaders = map[string]bool{
	"Connection":          true,
	"Keep-Alive":          true,
	"Proxy-Authenticate":  true,
	"Proxy-Authorization": true,
	"Te":                  true,
	"Trailer":             true,
	"Transfer-Encoding":   true,
	"Upgrade":             true,
	"X-Request-Id":        true,
}

// SQLIdempotencyRepo stores bounded, TTL-pruned, AES-256-GCM envelope-encrypted
// IdempotencyRecord rows inside the shared `sso_states` table so fallback
// idempotency works across API replicas without growing Go heap memory
// unboundedly or persisting plaintext session tokens at rest.
type SQLIdempotencyRepo struct {
	db         *gorm.DB
	wrapper    vault.KeyWrapper
	clock      ports.Clock
	maxEntries int
	insertSeq  atomic.Uint64
}

type kmsUnavailableProblemError struct {
	err error
}

func (e *kmsUnavailableProblemError) Error() string { return e.err.Error() }
func (e *kmsUnavailableProblemError) Unwrap() error { return e.err }

func (e *kmsUnavailableProblemError) As(target any) bool {
	if p, ok := target.(*httpx.Problem); ok {
		*p = httpx.Problem{
			Status: http.StatusServiceUnavailable,
			Code:   httpx.CodeUpstreamUnavailable,
			Detail: "idempotency key storage temporarily unavailable",
		}
		return true
	}
	return false
}

func wrapIdemOpenError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if errors.Is(err, vault.ErrKMSUnavailable) {
		return &kmsUnavailableProblemError{err: err}
	}
	return err
}

// NewSQLIdempotencyRepo constructs a SQLIdempotencyRepo backed by `sso_states`
// with KMS envelope encryption (wrapper), TTL eviction, and a maximum row cap
// of maxEntries (defaulting to 4096).
func NewSQLIdempotencyRepo(db *gorm.DB, wrapper vault.KeyWrapper, clock ports.Clock, maxEntries int) (*SQLIdempotencyRepo, error) {
	if db == nil {
		return nil, fmt.Errorf("%w: db is required", ports.ErrInvalidInput)
	}
	if wrapper == nil {
		return nil, fmt.Errorf("%w: kms key wrapper is required", ports.ErrInvalidInput)
	}
	if clock == nil {
		clock = ports.RealClock{}
	}
	if maxEntries <= 0 {
		maxEntries = defaultMaxIdemEntries
	}
	return &SQLIdempotencyRepo{
		db:         db,
		wrapper:    wrapper,
		clock:      clock,
		maxEntries: maxEntries,
	}, nil
}

func (r *SQLIdempotencyRepo) rowKey(accountID, id string) string {
	return authIdemStatePrefix + accountID + ":" + id
}

func (r *SQLIdempotencyRepo) Get(ctx context.Context, id string) (httpx.IdempotencyRecord, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return httpx.IdempotencyRecord{}, err
	}
	if strings.TrimSpace(id) == "" {
		return httpx.IdempotencyRecord{}, ports.ErrInvalidInput
	}

	now := r.clock.Now().UTC().Truncate(time.Microsecond)
	key := r.rowKey(acct, id)
	var row corestore.SSOState
	if err := r.db.WithContext(ctx).Where("state = ?", key).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return httpx.IdempotencyRecord{}, ports.ErrNotFound
		}
		return httpx.IdempotencyRecord{}, err
	}
	if !row.ExpiresAt.UTC().After(now) {
		_ = r.db.WithContext(context.WithoutCancel(ctx)).Where("state = ?", key).Delete(&corestore.SSOState{}).Error
		return httpx.IdempotencyRecord{}, ports.ErrNotFound
	}

	rec, err := r.openRecord(ctx, key, row.Pending)
	if err != nil {
		return httpx.IdempotencyRecord{}, wrapIdemOpenError(err)
	}
	if rec.AccountID != acct {
		return httpx.IdempotencyRecord{}, errors.New("auth/token: idempotency record account mismatch")
	}
	if !rec.ExpiresAt.IsZero() && !rec.ExpiresAt.UTC().After(now) {
		_ = r.db.WithContext(context.WithoutCancel(ctx)).Where("state = ?", key).Delete(&corestore.SSOState{}).Error
		return httpx.IdempotencyRecord{}, ports.ErrNotFound
	}
	return httpx.CloneIdempotencyRecord(rec), nil
}

func (r *SQLIdempotencyRepo) Put(ctx context.Context, item httpx.IdempotencyRecord) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(item.ID) == "" {
		return ports.ErrInvalidInput
	}
	if item.AccountID != "" && item.AccountID != acct {
		return ports.ErrInvalidInput
	}
	item.AccountID = acct

	now := r.clock.Now().UTC().Truncate(time.Microsecond)
	createdAt := item.CreatedAt.UTC().Truncate(time.Microsecond)
	if createdAt.IsZero() {
		createdAt = now
	}
	item.CreatedAt = createdAt

	exp := item.ExpiresAt.UTC().Truncate(time.Microsecond)
	if exp.IsZero() {
		exp = now.Add(httpx.DefaultIdempotencyTTL)
	}
	item.ExpiresAt = exp
	if !exp.After(now) {
		return nil
	}

	key := r.rowKey(acct, item.ID)
	envelope, err := r.sealRecord(ctx, key, item, now)
	if err != nil {
		return err
	}

	row := corestore.SSOState{
		State:     key,
		Pending:   envelope,
		ExpiresAt: exp,
	}
	if err := r.db.WithContext(ctx).
		Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "state"}},
			DoUpdates: clause.AssignmentColumns([]string{"pending", "expires_at"}),
		}).
		Create(&row).Error; err != nil {
		return err
	}

	// Best-effort sweep of expired idempotency rows and oldest-inserted cap
	// enforcement, excluding the newly written key so short-TTL entries are
	// never self-evicted by longer-TTL rows already in the table.
	r.pruneBestEffort(ctx, now, key)
	return nil
}

func (r *SQLIdempotencyRepo) sealRecord(ctx context.Context, rowKey string, rec httpx.IdempotencyRecord, insertedAt time.Time) ([]byte, error) {
	plain, err := json.Marshal(rec)
	if err != nil {
		return nil, err
	}
	defer zeroIdemBytes(plain)

	dek := make([]byte, idemDEKBytes)
	if _, err := io.ReadFull(rand.Reader, dek); err != nil {
		return nil, err
	}
	defer zeroIdemBytes(dek)

	wrappedDEK, keyVersion, err := r.wrapper.WrapDEK(ctx, dek, buildIdemDEKAAD(rowKey))
	if err != nil {
		return nil, err
	}
	if len(keyVersion) == 0 || len(keyVersion) > 0xffff || len(wrappedDEK) == 0 || len(wrappedDEK) > 0xffff {
		return nil, errors.New("auth/token: invalid idempotency envelope metadata")
	}

	var createdNano uint64
	if ns := insertedAt.UTC().UnixNano(); ns > 0 {
		createdNano = uint64(ns)
	}
	seq := r.insertSeq.Add(1)

	block, err := aes.NewCipher(dek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	sealed := gcm.Seal(nil, nonce, plain, buildIdemPayloadAAD(rowKey, keyVersion, createdNano, seq))

	// Binary envelope layout (v1):
	// [1B version][8B insertedUnixNano BE][8B insertSeq BE][2B keyVersionLen][keyVersion][2B wrappedDEKLen][wrappedDEK][12B nonce][sealed]
	// The big-endian (insertedUnixNano, insertSeq) prefix ensures `ORDER BY
	// pending ASC, state ASC` evicts oldest-inserted rows first across both
	// PostgreSQL (bytea) and SQLite (BLOB) without altering `sso_states` schema.
	totalLen := 1 + 8 + 8 + 2 + len(keyVersion) + 2 + len(wrappedDEK) + len(nonce) + len(sealed)
	out := make([]byte, 0, totalLen)
	out = append(out, idemEnvelopeVersion)
	out = binary.BigEndian.AppendUint64(out, createdNano)
	out = binary.BigEndian.AppendUint64(out, seq)
	out = binary.BigEndian.AppendUint16(out, uint16(len(keyVersion)))
	out = append(out, keyVersion...)
	out = binary.BigEndian.AppendUint16(out, uint16(len(wrappedDEK)))
	out = append(out, wrappedDEK...)
	out = append(out, nonce...)
	out = append(out, sealed...)
	return out, nil
}

func (r *SQLIdempotencyRepo) openRecord(ctx context.Context, rowKey string, blob []byte) (httpx.IdempotencyRecord, error) {
	if len(blob) < 1+8+8+2+2 || blob[0] != idemEnvelopeVersion {
		return httpx.IdempotencyRecord{}, errors.New("auth/token: invalid idempotency envelope")
	}
	createdNano := binary.BigEndian.Uint64(blob[1:9])
	seq := binary.BigEndian.Uint64(blob[9:17])
	pos := 17
	kvLen := int(binary.BigEndian.Uint16(blob[pos : pos+2]))
	pos += 2
	if kvLen == 0 || pos+kvLen+2 > len(blob) {
		return httpx.IdempotencyRecord{}, errors.New("auth/token: invalid idempotency envelope")
	}
	keyVersion := string(blob[pos : pos+kvLen])
	pos += kvLen

	wdLen := int(binary.BigEndian.Uint16(blob[pos : pos+2]))
	pos += 2
	if wdLen == 0 || pos+wdLen > len(blob) {
		return httpx.IdempotencyRecord{}, errors.New("auth/token: invalid idempotency envelope")
	}
	wrappedDEK := blob[pos : pos+wdLen]
	pos += wdLen

	dek, err := r.wrapper.UnwrapDEK(ctx, keyVersion, wrappedDEK, buildIdemDEKAAD(rowKey))
	if err != nil {
		return httpx.IdempotencyRecord{}, err
	}
	defer zeroIdemBytes(dek)
	if len(dek) != idemDEKBytes {
		return httpx.IdempotencyRecord{}, errors.New("auth/token: invalid idempotency dek length")
	}

	block, err := aes.NewCipher(dek)
	if err != nil {
		return httpx.IdempotencyRecord{}, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return httpx.IdempotencyRecord{}, err
	}
	if len(blob)-pos < gcm.NonceSize()+gcm.Overhead() {
		return httpx.IdempotencyRecord{}, errors.New("auth/token: truncated idempotency envelope")
	}
	nonce := blob[pos : pos+gcm.NonceSize()]
	sealed := blob[pos+gcm.NonceSize():]

	plain, err := gcm.Open(nil, nonce, sealed, buildIdemPayloadAAD(rowKey, keyVersion, createdNano, seq))
	if err != nil {
		return httpx.IdempotencyRecord{}, err
	}
	defer zeroIdemBytes(plain)

	var rec httpx.IdempotencyRecord
	if err := json.Unmarshal(plain, &rec); err != nil {
		return httpx.IdempotencyRecord{}, err
	}
	return rec, nil
}

func buildIdemDEKAAD(rowKey string) []byte {
	return []byte("hugo:auth-idem:v1:dek:" + rowKey)
}

func buildIdemPayloadAAD(rowKey, keyVersion string, createdNano, seq uint64) []byte {
	return []byte("hugo:auth-idem:v1:payload:" + keyVersion + ":" + strconv.FormatUint(createdNano, 10) + ":" + strconv.FormatUint(seq, 10) + ":" + rowKey)
}

func zeroIdemBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

func (r *SQLIdempotencyRepo) pruneBestEffort(ctx context.Context, now time.Time, keepKey string) {
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()

	likePattern := authIdemStatePrefix + "%"
	_ = r.db.WithContext(pctx).
		Where("state LIKE ? AND expires_at <= ?", likePattern, now).
		Delete(&corestore.SSOState{}).Error

	if r.maxEntries <= 0 {
		return
	}
	var total int64
	if err := r.db.WithContext(pctx).
		Model(&corestore.SSOState{}).
		Where("state LIKE ?", likePattern).
		Count(&total).Error; err != nil || total <= int64(r.maxEntries) {
		return
	}
	excess := int(total) - r.maxEntries
	var victimStates []string
	q := r.db.WithContext(pctx).
		Model(&corestore.SSOState{}).
		Select("state").
		Where("state LIKE ?", likePattern)
	if keepKey != "" {
		q = q.Where("state <> ?", keepKey)
	}
	if err := q.
		Order("pending ASC, state ASC").
		Limit(excess).
		Pluck("state", &victimStates).Error; err == nil && len(victimStates) > 0 {
		_ = r.db.WithContext(pctx).Where("state IN ?", victimStates).Delete(&corestore.SSOState{}).Error
	}
}

func (r *SQLIdempotencyRepo) Delete(ctx context.Context, id string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(id) == "" {
		return ports.ErrInvalidInput
	}
	return r.db.WithContext(ctx).
		Where("state = ?", r.rowKey(acct, id)).
		Delete(&corestore.SSOState{}).Error
}

func (r *SQLIdempotencyRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[httpx.IdempotencyRecord], error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Page[httpx.IdempotencyRecord]{}, err
	}
	now := r.clock.Now().UTC().Truncate(time.Microsecond)
	prefix := authIdemStatePrefix + acct + ":"
	q := r.db.WithContext(ctx).
		Where("state LIKE ? AND expires_at > ?", prefix+"%", now).
		Order("state ASC")
	if opts.Cursor != "" {
		q = q.Where("state > ?", prefix+opts.Cursor)
	}
	limit := opts.Limit
	if limit > 0 {
		q = q.Limit(limit + 1)
	}
	var rows []corestore.SSOState
	if err := q.Find(&rows).Error; err != nil {
		return ports.Page[httpx.IdempotencyRecord]{}, err
	}
	var nextCursor string
	if limit > 0 && len(rows) > limit {
		rows = rows[:limit]
		nextCursor = strings.TrimPrefix(rows[len(rows)-1].State, prefix)
	}
	items := make([]httpx.IdempotencyRecord, 0, len(rows))
	for _, row := range rows {
		rec, decErr := r.openRecord(ctx, row.State, row.Pending)
		if decErr != nil {
			return ports.Page[httpx.IdempotencyRecord]{}, wrapIdemOpenError(decErr)
		}
		if rec.AccountID == acct && (rec.ExpiresAt.IsZero() || rec.ExpiresAt.UTC().After(now)) {
			items = append(items, httpx.CloneIdempotencyRecord(rec))
		}
	}
	return ports.Page[httpx.IdempotencyRecord]{Items: items, NextCursor: nextCursor}, nil
}

type boundedIdemEntry struct {
	mapKey string
	rec    httpx.IdempotencyRecord
}

// BoundedMemoryIdempotencyRepo is a thread-safe, TTL-sweeping, LRU-bounded
// ports.Repo[httpx.IdempotencyRecord] used when neither an explicit
// IdempotencyRepo nor a SQL DB is configured.
type BoundedMemoryIdempotencyRepo struct {
	mu         sync.Mutex
	clock      ports.Clock
	maxEntries int
	lru        *list.List
	byKey      map[string]*list.Element
}

// NewBoundedMemoryIdempotencyRepo constructs a BoundedMemoryIdempotencyRepo
// capped at maxEntries (defaulting to 4096) with TTL eviction on access/write.
func NewBoundedMemoryIdempotencyRepo(clock ports.Clock, maxEntries int) *BoundedMemoryIdempotencyRepo {
	if clock == nil {
		clock = ports.RealClock{}
	}
	if maxEntries <= 0 {
		maxEntries = defaultMaxIdemEntries
	}
	return &BoundedMemoryIdempotencyRepo{
		clock:      clock,
		maxEntries: maxEntries,
		lru:        list.New(),
		byKey:      make(map[string]*list.Element),
	}
}

func boundedIdemMapKey(acct, id string) string {
	return acct + "\x00" + id
}

func (m *BoundedMemoryIdempotencyRepo) pruneExpiredLocked(now time.Time) {
	for e := m.lru.Back(); e != nil; {
		prev := e.Prev()
		ent := e.Value.(*boundedIdemEntry)
		if !ent.rec.ExpiresAt.IsZero() && !ent.rec.ExpiresAt.After(now) {
			delete(m.byKey, ent.mapKey)
			m.lru.Remove(e)
		}
		e = prev
	}
}

// Len returns the number of unexpired entries currently stored.
func (m *BoundedMemoryIdempotencyRepo) Len() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneExpiredLocked(m.clock.Now().UTC())
	return len(m.byKey)
}

func (m *BoundedMemoryIdempotencyRepo) Get(ctx context.Context, id string) (httpx.IdempotencyRecord, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return httpx.IdempotencyRecord{}, err
	}
	if strings.TrimSpace(id) == "" {
		return httpx.IdempotencyRecord{}, ports.ErrInvalidInput
	}

	now := m.clock.Now().UTC()
	mk := boundedIdemMapKey(acct, id)

	m.mu.Lock()
	defer m.mu.Unlock()

	elem, ok := m.byKey[mk]
	if !ok {
		return httpx.IdempotencyRecord{}, ports.ErrNotFound
	}
	ent := elem.Value.(*boundedIdemEntry)
	if !ent.rec.ExpiresAt.IsZero() && !ent.rec.ExpiresAt.After(now) {
		delete(m.byKey, mk)
		m.lru.Remove(elem)
		return httpx.IdempotencyRecord{}, ports.ErrNotFound
	}
	m.lru.MoveToFront(elem)
	return httpx.CloneIdempotencyRecord(ent.rec), nil
}

func (m *BoundedMemoryIdempotencyRepo) Put(ctx context.Context, item httpx.IdempotencyRecord) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(item.ID) == "" {
		return ports.ErrInvalidInput
	}
	if item.AccountID != "" && item.AccountID != acct {
		return ports.ErrInvalidInput
	}
	item.AccountID = acct

	now := m.clock.Now().UTC()
	if item.ExpiresAt.IsZero() {
		item.ExpiresAt = now.Add(httpx.DefaultIdempotencyTTL)
	}
	if !item.ExpiresAt.After(now) {
		return nil
	}

	mk := boundedIdemMapKey(acct, item.ID)

	m.mu.Lock()
	defer m.mu.Unlock()

	m.pruneExpiredLocked(now)

	if elem, exists := m.byKey[mk]; exists {
		elem.Value.(*boundedIdemEntry).rec = httpx.CloneIdempotencyRecord(item)
		m.lru.MoveToFront(elem)
		return nil
	}

	for len(m.byKey) >= m.maxEntries {
		back := m.lru.Back()
		if back == nil {
			break
		}
		ent := back.Value.(*boundedIdemEntry)
		delete(m.byKey, ent.mapKey)
		m.lru.Remove(back)
	}

	elem := m.lru.PushFront(&boundedIdemEntry{
		mapKey: mk,
		rec:    httpx.CloneIdempotencyRecord(item),
	})
	m.byKey[mk] = elem
	return nil
}

func (m *BoundedMemoryIdempotencyRepo) Delete(ctx context.Context, id string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(id) == "" {
		return ports.ErrInvalidInput
	}
	mk := boundedIdemMapKey(acct, id)
	m.mu.Lock()
	defer m.mu.Unlock()
	if elem, ok := m.byKey[mk]; ok {
		delete(m.byKey, mk)
		m.lru.Remove(elem)
	}
	return nil
}

func (m *BoundedMemoryIdempotencyRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[httpx.IdempotencyRecord], error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Page[httpx.IdempotencyRecord]{}, err
	}
	now := m.clock.Now().UTC()
	m.mu.Lock()
	m.pruneExpiredLocked(now)
	var matched []httpx.IdempotencyRecord
	for _, elem := range m.byKey {
		ent := elem.Value.(*boundedIdemEntry)
		if ent.rec.AccountID != acct {
			continue
		}
		if opts.Cursor != "" && ent.rec.ID <= opts.Cursor {
			continue
		}
		matched = append(matched, httpx.CloneIdempotencyRecord(ent.rec))
	}
	m.mu.Unlock()

	sort.Slice(matched, func(i, j int) bool { return matched[i].ID < matched[j].ID })
	var nextCursor string
	if opts.Limit > 0 && len(matched) > opts.Limit {
		matched = matched[:opts.Limit]
		nextCursor = matched[len(matched)-1].ID
	}
	return ports.Page[httpx.IdempotencyRecord]{Items: matched, NextCursor: nextCursor}, nil
}

// resolveIdempotencyKey extracts and validates an optional Idempotency-Key from
// params or the HTTP header. It returns (cleanKey, present, ok). When present
// and invalid, it writes the 400 Problem response and returns ok=false.
func resolveIdempotencyKey(w http.ResponseWriter, r *http.Request, paramsKey *gen.IdempotencyKey) (string, bool, bool) {
	var (
		raw     string
		present bool
	)
	if paramsKey != nil {
		raw = string(*paramsKey)
		present = true
	} else if r != nil {
		vals := r.Header.Values(httpx.HeaderIdempotencyKey)
		if len(vals) > 0 {
			raw = vals[0]
			present = true
		}
	}
	if !present {
		return "", false, true
	}

	clean, valid := validateIdempotencyKeyString(raw)
	if !valid {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, httpx.Problem{
			Status:  http.StatusBadRequest,
			Code:    httpx.CodeInvalidRequest,
			Detail:  "Idempotency-Key must be 1 to 128 printable ASCII characters",
			Pointer: "/header/Idempotency-Key",
		})
		return "", true, false
	}
	return clean, true, true
}

func validateIdempotencyKeyString(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > httpx.MaxIdempotencyKeyLength {
		return "", false
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] < 0x21 || trimmed[i] > 0x7e {
			return "", false
		}
	}
	return trimmed, true
}

func canonicalAuthPath(u *url.URL) string {
	if u == nil {
		return "/"
	}
	p := u.EscapedPath()
	if p == "" {
		p = "/"
	}
	if u.RawQuery == "" {
		return p
	}
	return p + "?" + u.Query().Encode()
}

func buildScopedIdemKey(prefix, scopeA, scopeB, method, path, key string) string {
	sum := sha256.New()
	_, _ = sum.Write([]byte(prefix))
	_, _ = sum.Write([]byte{0})
	_, _ = sum.Write([]byte(scopeA))
	_, _ = sum.Write([]byte{0})
	_, _ = sum.Write([]byte(scopeB))
	_, _ = sum.Write([]byte{0})
	_, _ = sum.Write([]byte(strings.ToUpper(strings.TrimSpace(method))))
	_, _ = sum.Write([]byte{0})
	_, _ = sum.Write([]byte(path))
	_, _ = sum.Write([]byte{0})
	_, _ = sum.Write([]byte(key))
	return prefix + ":" + hex.EncodeToString(sum.Sum(nil))
}

func buildLogoutIdemKey(accountID, subject, sessionID, refreshCookieHash, method, path, key string) string {
	sum := sha256.New()
	for _, part := range []string{
		"tokidem",
		accountID,
		subject,
		sessionID,
		refreshCookieHash,
		strings.ToUpper(strings.TrimSpace(method)),
		path,
		key,
	} {
		_, _ = sum.Write([]byte(part))
		_, _ = sum.Write([]byte{0})
	}
	return "tokidem:" + hex.EncodeToString(sum.Sum(nil))
}

func computePublicRequestHash(method, path string, body []byte, extraFingerprint string) string {
	baseHash := httpx.HashRequest(method, path, body)
	if extraFingerprint == "" {
		return baseHash
	}
	sum := sha256.New()
	_, _ = sum.Write([]byte(baseHash))
	_, _ = sum.Write([]byte{0})
	_, _ = sum.Write([]byte(extraFingerprint))
	return hex.EncodeToString(sum.Sum(nil))
}

func readAndRestoreAuthBody(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	if r == nil || r.Body == nil {
		return nil, nil
	}
	if r.ContentLength > maxAuthBodySize {
		return nil, &http.MaxBytesError{Limit: maxAuthBodySize}
	}
	orig := r.Body
	limited := http.MaxBytesReader(w, orig, maxAuthBodySize)
	body, err := io.ReadAll(limited)
	_ = orig.Close()
	if err != nil {
		return nil, err
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.ContentLength = int64(len(body))
	return body, nil
}

// servePrincipalIdempotent executes fn through httpx.IdempotencyMiddleware
// scoped strictly to `(principal.AccountID, principal.Subject,
// principal.SessionID, sha256(hugo_refresh cookie), method, path, key)` so
// reusing an Idempotency-Key from a different session or refresh cookie of the
// same user revokes the active session instead of replaying a prior session's 200.
func (h *Handler) servePrincipalIdempotent(
	w http.ResponseWriter,
	r *http.Request,
	principal enforcer.Principal,
	paramsKey *gen.IdempotencyKey,
	fn http.HandlerFunc,
) {
	cleanKey, present, ok := resolveIdempotencyKey(w, r, paramsKey)
	if !ok {
		return
	}
	if !present || h == nil || h.logoutIdem == nil {
		fn(w, r)
		return
	}

	rawHeader := r.Header.Get(httpx.HeaderIdempotencyKey)
	if rawHeader == "" && paramsKey != nil {
		rawHeader = string(*paramsKey)
	}

	scopedCtx := r.Context()
	if _, err := ports.RequireAccount(scopedCtx); err != nil {
		scopedCtx = ports.WithAccount(scopedCtx, principal.AccountID)
	}

	refreshCookieHash := ""
	if c, err := r.Cookie(authweb.RefreshCookieName); err == nil {
		if val := strings.TrimSpace(c.Value); val != "" {
			refreshCookieHash = authweb.HashRefreshToken(val)
		}
	}

	scopedKey := buildLogoutIdemKey(
		principal.AccountID,
		principal.Subject,
		strings.TrimSpace(principal.SessionID),
		refreshCookieHash,
		r.Method,
		canonicalAuthPath(r.URL),
		cleanKey,
	)

	scopedReq := r.Clone(scopedCtx)
	scopedReq.Header = r.Header.Clone()
	scopedReq.Header.Set(httpx.HeaderIdempotencyKey, scopedKey)

	h.logoutIdem.Middleware(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		restored := req.Clone(req.Context())
		restored.Header = req.Header.Clone()
		if rawHeader != "" {
			restored.Header.Set(httpx.HeaderIdempotencyKey, rawHeader)
		}
		fn(rw, restored)
	})).ServeHTTP(w, scopedReq)
}

// servePublicIdempotent provides Idempotency-Key deduplication, cached 2xx
// response replay (with per-response TTL and optional staleness validation),
// singleflight coordination, and 409 request-fingerprint conflict detection
// for public auth endpoints (`login`, `chooseAccount`).
func (h *Handler) servePublicIdempotent(
	w http.ResponseWriter,
	r *http.Request,
	opName string,
	paramsKey *gen.IdempotencyKey,
	ttlFn func(status int, body []byte, now time.Time) time.Duration,
	extraFingerprintFn func(rawBody []byte) string,
	validateCached func(ctx context.Context, rec httpx.IdempotencyRecord, now time.Time) bool,
	fn http.HandlerFunc,
) {
	cleanKey, present, ok := resolveIdempotencyKey(w, r, paramsKey)
	if !ok {
		return
	}
	if !present || h == nil || h.idemRepo == nil {
		fn(w, r)
		return
	}

	rawBody, err := readAndRestoreAuthBody(w, r)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	extra := ""
	if extraFingerprintFn != nil {
		extra = extraFingerprintFn(rawBody)
	}

	reqPath := canonicalAuthPath(r.URL)
	reqHash := computePublicRequestHash(r.Method, reqPath, rawBody, extra)
	scopedKey := buildScopedIdemKey("pubidem", opName, "", r.Method, reqPath, cleanKey)

	for {
		h.pubIdemMu.Lock()
		if active, exists := h.pubInflight[scopedKey]; exists {
			h.pubIdemMu.Unlock()
			select {
			case <-active.done:
			case <-r.Context().Done():
				httpx.FromError(w, r, r.Context().Err())
				return
			}
			if active.record != nil {
				now := h.clock.Now().UTC()
				rec := *active.record
				if !isPublicIdemExpired(rec, now, 0) {
					if rec.RequestHash != reqHash || rec.Method != r.Method || rec.Path != reqPath {
						writePublicMatchedOrConflict(w, r, rec, r.Method, reqPath, reqHash)
						return
					}
					if validateCached == nil || validateCached(r.Context(), rec, now) {
						writePublicMatchedOrConflict(w, r, rec, r.Method, reqPath, reqHash)
						return
					}
				}
			}
			if ctxErr := r.Context().Err(); ctxErr != nil {
				httpx.FromError(w, r, ctxErr)
				return
			}
			continue
		}

		call := &publicInflightCall{done: make(chan struct{})}
		h.pubInflight[scopedKey] = call
		h.pubIdemMu.Unlock()

		h.executePublicIdempotentLeader(w, r, scopedKey, reqPath, reqHash, ttlFn, validateCached, call, fn)
		return
	}
}

func (h *Handler) executePublicIdempotentLeader(
	w http.ResponseWriter,
	r *http.Request,
	scopedKey, reqPath, reqHash string,
	ttlFn func(status int, body []byte, now time.Time) time.Duration,
	validateCached func(ctx context.Context, rec httpx.IdempotencyRecord, now time.Time) bool,
	call *publicInflightCall,
	fn http.HandlerFunc,
) {
	defer func() {
		h.pubIdemMu.Lock()
		delete(h.pubInflight, scopedKey)
		h.pubIdemMu.Unlock()
		close(call.done)
	}()

	ctx := r.Context()
	repoCtx := ports.WithAccount(ctx, publicIdemAccountScope)
	now := h.clock.Now().UTC()

	existing, err := h.idemRepo.Get(repoCtx, scopedKey)
	if err == nil {
		if existing.AccountID == publicIdemAccountScope {
			if isPublicIdemExpired(existing, now, 0) {
				delCtx, cancel := context.WithTimeout(
					ports.WithAccount(context.WithoutCancel(ctx), publicIdemAccountScope),
					publicIdemPersistTimeout,
				)
				_ = h.idemRepo.Delete(delCtx, scopedKey)
				cancel()
			} else {
				recCopy := httpx.CloneIdempotencyRecord(existing)
				if recCopy.RequestHash != reqHash || recCopy.Method != r.Method || recCopy.Path != reqPath {
					call.record = &recCopy
					writePublicMatchedOrConflict(w, r, recCopy, r.Method, reqPath, reqHash)
					return
				}
				if validateCached == nil || validateCached(ctx, recCopy, now) {
					call.record = &recCopy
					writePublicMatchedOrConflict(w, r, recCopy, r.Method, reqPath, reqHash)
					return
				}
				// Cached 202 ChooserChallenge is expired or already consumed;
				// invalidate it and mint a fresh response below.
				delCtx, cancel := context.WithTimeout(
					ports.WithAccount(context.WithoutCancel(ctx), publicIdemAccountScope),
					publicIdemPersistTimeout,
				)
				_ = h.idemRepo.Delete(delCtx, scopedKey)
				cancel()
			}
		}
	} else if !errors.Is(err, ports.ErrNotFound) {
		httpx.FromError(w, r, err)
		return
	}

	bw := newBufferedAuthResponseWriter(httpx.TraceIDFromContext(ctx))
	fn(bw, r)

	status := bw.statusCode()
	respHeaders := filterPublicCacheableHeaders(bw.header)
	respBody := slices.Clone(bw.body.Bytes())

	// Only cache successful 2xx auth outcomes (200 Session / 202 ChooserChallenge)
	// so failed credentials or transient errors never poison an Idempotency-Key.
	if status >= http.StatusOK && status < http.StatusMultipleChoices {
		completedAt := h.clock.Now().UTC()
		var ttl time.Duration
		if ttlFn != nil {
			ttl = ttlFn(status, respBody, completedAt)
		} else {
			ttl = httpx.DefaultIdempotencyTTL
		}
		if ttl > 0 {
			rec := httpx.IdempotencyRecord{
				ID:          scopedKey,
				AccountID:   publicIdemAccountScope,
				Key:         scopedKey,
				Method:      r.Method,
				Path:        reqPath,
				RequestHash: reqHash,
				StatusCode:  status,
				Headers:     respHeaders,
				Body:        respBody,
				CreatedAt:   completedAt,
				ExpiresAt:   completedAt.Add(ttl),
			}
			recCopy := httpx.CloneIdempotencyRecord(rec)
			call.record = &recCopy

			putCtx, cancel := context.WithTimeout(
				ports.WithAccount(context.WithoutCancel(ctx), publicIdemAccountScope),
				publicIdemPersistTimeout,
			)
			defer cancel()
			_ = h.idemRepo.Put(putCtx, httpx.CloneIdempotencyRecord(rec))
		}
	}

	writeBufferedAuthResponse(w, status, bw.header, respBody)
}

func isPublicIdemExpired(rec httpx.IdempotencyRecord, now time.Time, fallbackTTL time.Duration) bool {
	if !rec.ExpiresAt.IsZero() {
		return !now.Before(rec.ExpiresAt)
	}
	if !rec.CreatedAt.IsZero() && fallbackTTL > 0 {
		return !now.Before(rec.CreatedAt.Add(fallbackTTL))
	}
	return false
}

func writePublicMatchedOrConflict(
	w http.ResponseWriter,
	r *http.Request,
	rec httpx.IdempotencyRecord,
	method, reqPath, reqHash string,
) {
	if rec.RequestHash != reqHash || rec.Method != method || rec.Path != reqPath {
		httpx.ErrorContext(
			w,
			r.Context(),
			http.StatusConflict,
			httpx.CodeIdempotencyKeyReuse,
			httpx.Problem{
				Status: http.StatusConflict,
				Code:   httpx.CodeIdempotencyKeyReuse,
				Detail: "Idempotency-Key was previously used with a different request payload",
			},
		)
		return
	}
	dst := w.Header()
	for k, vals := range rec.Headers {
		dst[k] = slices.Clone(vals)
	}
	writeNoStoreHeaders(w)
	status := rec.StatusCode
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	if len(rec.Body) > 0 {
		_, _ = w.Write(rec.Body)
	}
}

func filterPublicCacheableHeaders(src http.Header) map[string][]string {
	out := make(map[string][]string, len(src))
	for k, vals := range src {
		ck := http.CanonicalHeaderKey(k)
		if uncachedPublicHeaders[ck] {
			continue
		}
		out[ck] = slices.Clone(vals)
	}
	return out
}

func writeBufferedAuthResponse(w http.ResponseWriter, status int, hdrs http.Header, body []byte) {
	dst := w.Header()
	for k, vals := range hdrs {
		dst[k] = slices.Clone(vals)
	}
	w.WriteHeader(status)
	if len(body) > 0 {
		_, _ = w.Write(body)
	}
}

type bufferedAuthResponseWriter struct {
	header      http.Header
	body        bytes.Buffer
	status      int
	wroteHeader bool
	traceID     string
}

func newBufferedAuthResponseWriter(traceID string) *bufferedAuthResponseWriter {
	return &bufferedAuthResponseWriter{
		header:  make(http.Header),
		traceID: traceID,
	}
}

func (b *bufferedAuthResponseWriter) TraceID() string {
	return b.traceID
}

func (b *bufferedAuthResponseWriter) Header() http.Header {
	return b.header
}

func (b *bufferedAuthResponseWriter) WriteHeader(code int) {
	if b.wroteHeader {
		return
	}
	b.wroteHeader = true
	b.status = code
}

func (b *bufferedAuthResponseWriter) Write(p []byte) (int, error) {
	if !b.wroteHeader {
		b.WriteHeader(http.StatusOK)
	}
	return b.body.Write(p)
}

func (b *bufferedAuthResponseWriter) statusCode() int {
	if !b.wroteHeader {
		return http.StatusOK
	}
	return b.status
}

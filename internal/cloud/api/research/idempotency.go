package research

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	defaultIdempotencyTTL        = 24 * time.Hour
	defaultMaxIdempotencyEntries = 4096
	maxIdempotencyKeyLen         = 128
	idempotencyPersistTimeout    = 5 * time.Second
)

// principalIdempotencyKey returns the deterministic principal-, method-, path-,
// and key-scoped SHA-256 digest used as the idempotency record ID within the
// caller's tenant bucket: sha256(subject|method|path|key).
func principalIdempotencyKey(subject, method, canonicalPath, rawKey string) string {
	sum := sha256.Sum256([]byte(
		strings.TrimSpace(subject) + "|" +
			strings.ToUpper(strings.TrimSpace(method)) + "|" +
			strings.TrimSpace(canonicalPath) + "|" +
			strings.TrimSpace(rawKey),
	))
	return hex.EncodeToString(sum[:])
}

func validateIdempotencyKey(raw string) (string, error) {
	key := strings.TrimSpace(raw)
	if key == "" {
		return "", nil
	}
	if len(key) > maxIdempotencyKeyLen {
		return "", fmt.Errorf("Idempotency-Key exceeds maximum length of %d characters", maxIdempotencyKeyLen)
	}
	for i := 0; i < len(key); i++ {
		if key[i] < 0x20 || key[i] == 0x7f {
			return "", errors.New("Idempotency-Key contains invalid control characters")
		}
	}
	return key, nil
}

func hashCanonicalPayload(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

type idempotencyLookupResult struct {
	hit      bool
	conflict bool
	record   httpx.IdempotencyRecord
}

func (h *Handler) lookupIdempotency(
	ctx context.Context,
	subject, method, canonicalPath, rawKey, payloadHash string,
) (idempotencyLookupResult, error) {
	if rawKey == "" || h.idempotency == nil {
		return idempotencyLookupResult{}, nil
	}
	scopedKey := principalIdempotencyKey(subject, method, canonicalPath, rawKey)
	rec, err := h.idempotency.Get(ctx, scopedKey)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return idempotencyLookupResult{}, nil
		}
		return idempotencyLookupResult{}, err
	}
	now := h.clock.Now().UTC()
	if !rec.ExpiresAt.IsZero() && !now.Before(rec.ExpiresAt) {
		_ = h.idempotency.Delete(ctx, scopedKey)
		return idempotencyLookupResult{}, nil
	}
	if rec.RequestHash != payloadHash {
		return idempotencyLookupResult{conflict: true}, nil
	}
	return idempotencyLookupResult{hit: true, record: rec}, nil
}

func (h *Handler) storeIdempotency(
	ctx context.Context,
	accountID, subject, method, canonicalPath, rawKey, payloadHash string,
	statusCode int,
	payload any,
) error {
	if rawKey == "" || h.idempotency == nil {
		return nil
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal idempotency response: %w", err)
	}
	now := h.clock.Now().UTC()
	ttl := h.idempotencyTTL
	if ttl <= 0 {
		ttl = defaultIdempotencyTTL
	}
	scopedKey := principalIdempotencyKey(subject, method, canonicalPath, rawKey)
	rec := httpx.IdempotencyRecord{
		ID:          scopedKey,
		AccountID:   accountID,
		Key:         scopedKey,
		Method:      strings.ToUpper(strings.TrimSpace(method)),
		Path:        strings.TrimSpace(canonicalPath),
		RequestHash: payloadHash,
		StatusCode:  statusCode,
		Headers: map[string][]string{
			"Content-Type": {httpx.ContentTypeJSON},
		},
		Body:      body,
		CreatedAt: now,
		ExpiresAt: now.Add(ttl),
	}
	putCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), idempotencyPersistTimeout)
	defer cancel()
	if err := h.idempotency.Put(putCtx, rec); err != nil {
		return fmt.Errorf("persist idempotency record: %w", err)
	}
	return nil
}

// memoryIdempotencyRepo is a bounded, tenant-scoped in-memory fallback
// implementing ports.Repo[httpx.IdempotencyRecord].
type memoryIdempotencyRepo struct {
	mu         sync.Mutex
	clock      ports.Clock
	maxEntries int
	total      int
	records    map[string]map[string]httpx.IdempotencyRecord
}

var _ ports.Repo[httpx.IdempotencyRecord] = (*memoryIdempotencyRepo)(nil)

func newMemoryIdempotencyRepo(clk ports.Clock, maxEntries int) *memoryIdempotencyRepo {
	if clk == nil {
		clk = ports.RealClock{}
	}
	if maxEntries <= 0 {
		maxEntries = defaultMaxIdempotencyEntries
	}
	return &memoryIdempotencyRepo{
		clock:      clk,
		maxEntries: maxEntries,
		records:    make(map[string]map[string]httpx.IdempotencyRecord),
	}
}

func (m *memoryIdempotencyRepo) isExpired(rec httpx.IdempotencyRecord, now time.Time) bool {
	return !rec.ExpiresAt.IsZero() && !now.Before(rec.ExpiresAt)
}

func (m *memoryIdempotencyRepo) pruneExpiredLocked(now time.Time) {
	for acct, bucket := range m.records {
		for id, rec := range bucket {
			if m.isExpired(rec, now) {
				delete(bucket, id)
				m.total--
			}
		}
		if len(bucket) == 0 {
			delete(m.records, acct)
		}
	}
}

func (m *memoryIdempotencyRepo) evictOldestLocked() {
	var (
		victimAcct string
		victimID   string
		victimRec  httpx.IdempotencyRecord
		found      bool
	)
	for acct, bucket := range m.records {
		for id, rec := range bucket {
			if !found ||
				rec.ExpiresAt.Before(victimRec.ExpiresAt) ||
				(rec.ExpiresAt.Equal(victimRec.ExpiresAt) && rec.CreatedAt.Before(victimRec.CreatedAt)) {
				victimAcct = acct
				victimID = id
				victimRec = rec
				found = true
			}
		}
	}
	if found {
		delete(m.records[victimAcct], victimID)
		m.total--
		if len(m.records[victimAcct]) == 0 {
			delete(m.records, victimAcct)
		}
	}
}

func (m *memoryIdempotencyRepo) Get(ctx context.Context, id string) (httpx.IdempotencyRecord, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return httpx.IdempotencyRecord{}, err
	}
	now := m.clock.Now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.records[acct][id]
	if !ok {
		return httpx.IdempotencyRecord{}, ports.ErrNotFound
	}
	if m.isExpired(rec, now) {
		delete(m.records[acct], id)
		m.total--
		if len(m.records[acct]) == 0 {
			delete(m.records, acct)
		}
		return httpx.IdempotencyRecord{}, ports.ErrNotFound
	}
	return httpx.CloneIdempotencyRecord(rec), nil
}

func (m *memoryIdempotencyRepo) List(ctx context.Context, _ ports.ListOpts) (ports.Page[httpx.IdempotencyRecord], error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Page[httpx.IdempotencyRecord]{}, err
	}
	now := m.clock.Now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneExpiredLocked(now)
	items := make([]httpx.IdempotencyRecord, 0, len(m.records[acct]))
	for _, rec := range m.records[acct] {
		items = append(items, httpx.CloneIdempotencyRecord(rec))
	}
	return ports.Page[httpx.IdempotencyRecord]{Items: items}, nil
}

func (m *memoryIdempotencyRepo) Put(ctx context.Context, v httpx.IdempotencyRecord) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	recID := strings.TrimSpace(httpx.IdempotencyRecordID(v))
	if recID == "" {
		return fmt.Errorf("%w: idempotency record id is required", ports.ErrInvalidInput)
	}
	now := m.clock.Now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneExpiredLocked(now)
	if m.records[acct] == nil {
		m.records[acct] = make(map[string]httpx.IdempotencyRecord)
	}
	if _, existed := m.records[acct][recID]; !existed {
		for m.total >= m.maxEntries {
			m.evictOldestLocked()
		}
		m.total++
	}
	cloned := httpx.CloneIdempotencyRecord(v)
	cloned.ID = recID
	if strings.TrimSpace(cloned.Key) == "" {
		cloned.Key = recID
	}
	cloned.AccountID = acct
	m.records[acct][recID] = cloned
	return nil
}

func (m *memoryIdempotencyRepo) Delete(ctx context.Context, id string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.records[acct][id]; ok {
		delete(m.records[acct], id)
		m.total--
		if len(m.records[acct]) == 0 {
			delete(m.records, acct)
		}
	}
	return nil
}

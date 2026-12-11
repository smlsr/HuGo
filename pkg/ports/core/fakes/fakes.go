// Package fakes provides deterministic, concurrency-safe in-memory fakes for
// every core port defined in CON-PORTS-CORE (Tx, Repo[T], VersionedRepo[T],
// FireClaimer[T], BalanceLedger, Secrets, Blobs, Bus, Clock, Commands,
// Appliers, and Forwarder).
package fakes

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// Compile-time checks verifying that every fake satisfies its port interface.
var (
	_ ports.Clock              = (*FakeClock)(nil)
	_ ports.Tx                 = (*MemoryTx)(nil)
	_ ports.Repo[any]          = (*MemoryRepo[any])(nil)
	_ ports.VersionedRepo[any] = (*MemoryRepo[any])(nil)
	_ ports.FireClaimer[any]   = (*MemoryFireClaimer[any])(nil)
	_ ports.BalanceLedger      = (*MemoryBalanceLedger)(nil)
	_ ports.BotRepo[any]       = (*MemoryRepo[any])(nil)
	_ ports.Secrets            = (*MemorySecrets)(nil)
	_ ports.Blobs              = (*MemoryBlobs)(nil)
	_ ports.Bus                = (*MemoryBus)(nil)
	_ ports.Commands           = (*MemoryCommands)(nil)
	_ ports.Appliers           = (*MemoryAppliers)(nil)
	_ ports.Forwarder          = (*FakeForwarder)(nil)
)

// defaultFakeStart is the default deterministic starting timestamp for FakeClock
// when callers pass the zero time.Time.
var defaultFakeStart = time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)

type clockWaiter struct {
	deadline time.Time
	ch       chan time.Time
}

// FakeClock is a controllable, thread-safe implementation of ports.Clock.
// Advancing or setting the clock fires any registered After timers whose
// deadlines have been reached, in chronological order.
type FakeClock struct {
	mu      sync.Mutex
	now     time.Time
	waiters []*clockWaiter
	notify  chan struct{}
}

// NewFakeClock creates a FakeClock initialized to start (in UTC). If start is
// zero, a deterministic non-zero UTC timestamp is used.
func NewFakeClock(start time.Time) *FakeClock {
	if start.IsZero() {
		start = defaultFakeStart
	}
	return &FakeClock{
		now:    start.UTC(),
		notify: make(chan struct{}),
	}
}

// Now returns the fake clock's current UTC time.
func (c *FakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// After returns a buffered channel that receives a timestamp once the fake
// clock reaches Now()+d. Non-positive durations fire immediately.
func (c *FakeClock) After(d time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	c.mu.Lock()
	defer c.mu.Unlock()
	if d <= 0 {
		ch <- c.now
		return ch
	}
	c.waiters = append(c.waiters, &clockWaiter{
		deadline: c.now.Add(d),
		ch:       ch,
	})
	close(c.notify)
	c.notify = make(chan struct{})
	return ch
}

// Advance moves the fake clock forward by d (ignoring non-positive durations),
// fires every timer with deadline <= new Now in chronological order, and
// returns the updated UTC time.
func (c *FakeClock) Advance(d time.Duration) time.Time {
	c.mu.Lock()
	if d > 0 {
		c.now = c.now.Add(d)
	}
	fired := c.collectDueLocked()
	now := c.now
	c.mu.Unlock()

	for _, w := range fired {
		w.ch <- w.deadline
	}
	return now
}

// Set jumps the fake clock to t (in UTC) and fires any timers whose deadlines
// are <= t in chronological order.
func (c *FakeClock) Set(t time.Time) {
	c.mu.Lock()
	c.now = t.UTC()
	fired := c.collectDueLocked()
	c.mu.Unlock()

	for _, w := range fired {
		w.ch <- w.deadline
	}
}

// WaiterCount returns the number of pending timers waiting on After.
func (c *FakeClock) WaiterCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.waiters)
}

// WaitForWaiters blocks until at least n timers are registered on the clock or
// ctx is cancelled.
func (c *FakeClock) WaitForWaiters(ctx context.Context, n int) error {
	for {
		c.mu.Lock()
		if len(c.waiters) >= n {
			c.mu.Unlock()
			return nil
		}
		ch := c.notify
		c.mu.Unlock()

		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (c *FakeClock) collectDueLocked() []*clockWaiter {
	var fired []*clockWaiter
	remaining := c.waiters[:0]
	for _, w := range c.waiters {
		if !w.deadline.After(c.now) {
			fired = append(fired, w)
		} else {
			remaining = append(remaining, w)
		}
	}
	c.waiters = remaining
	sort.SliceStable(fired, func(i, j int) bool {
		return fired[i].deadline.Before(fired[j].deadline)
	})
	return fired
}

// --- MemoryTx and MemoryRepo ---

type txParticipant interface {
	snapshot() any
	restore(any)
}

type txContextKey struct {
	tx *MemoryTx
}

// MemoryTx is an in-memory implementation of ports.Tx that coordinates atomic
// commit and rollback (including nested savepoints and panic recovery) across
// all attached MemoryRepo instances.
type MemoryTx struct {
	mu           sync.Mutex
	partMu       sync.Mutex
	participants []txParticipant
}

// NewMemoryTx creates a new in-memory transaction coordinator.
func NewMemoryTx() *MemoryTx {
	return &MemoryTx{}
}

func (t *MemoryTx) register(p txParticipant) {
	t.partMu.Lock()
	defer t.partMu.Unlock()
	t.participants = append(t.participants, p)
}

func (t *MemoryTx) isActive(ctx context.Context) bool {
	return ctx != nil && ctx.Value(txContextKey{tx: t}) != nil
}

// InTx executes fn atomically across all attached MemoryRepo instances.
// Returning a non-nil error or panicking rolls back every write performed
// inside fn. Nested calls on the same MemoryTx create a savepoint without
// deadlocking.
func (t *MemoryTx) InTx(ctx context.Context, fn func(ctx context.Context) error) (err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if fn == nil {
		return ports.ErrInvalidInput
	}

	nested := t.isActive(ctx)
	if !nested {
		t.mu.Lock()
		defer t.mu.Unlock()
	}

	t.partMu.Lock()
	parts := append([]txParticipant(nil), t.participants...)
	t.partMu.Unlock()

	snaps := make([]any, len(parts))
	for i, p := range parts {
		snaps[i] = p.snapshot()
	}

	txCtx := ctx
	if !nested {
		txCtx = context.WithValue(ctx, txContextKey{tx: t}, struct{}{})
	}

	completed := false
	defer func() {
		if !completed || err != nil {
			for i, p := range parts {
				p.restore(snaps[i])
			}
		}
	}()

	err = fn(txCtx)
	completed = true
	return err
}

type repoKey struct {
	accountID string
	id        string
}

// MemoryRepoOption configures a MemoryRepo instance.
type MemoryRepoOption[T any] func(*MemoryRepo[T])

// WithTx attaches a MemoryRepo to tx so reads and writes participate in tx.InTx
// transactions and roll back atomically on failure.
func WithTx[T any](tx *MemoryTx) MemoryRepoOption[T] {
	return func(r *MemoryRepo[T]) {
		r.tx = tx
	}
}

// WithGlobalScope configures a MemoryRepo for global (non-tenant) tables such
// as accounts, users, plans, and price_list that do not require an account ID
// in context.
func WithGlobalScope[T any]() MemoryRepoOption[T] {
	return func(r *MemoryRepo[T]) {
		r.global = true
	}
}

// WithFilterMatch supplies the predicate used by MemoryRepo.List to evaluate
// ListOpts.Filter entries.
func WithFilterMatch[T any](fn func(item T, key, value string) bool) MemoryRepoOption[T] {
	return func(r *MemoryRepo[T]) {
		r.filterMatch = fn
	}
}

// WithVersionCheck supplies a version extractor used by PutIfVersion (and
// monotonic version checks on Put) to detect optimistic concurrency conflicts.
func WithVersionCheck[T any](versionOf func(T) int64) MemoryRepoOption[T] {
	return func(r *MemoryRepo[T]) {
		r.versionOf = versionOf
	}
}

// WithClone supplies a deep-copy function invoked on writes and reads so
// caller mutations cannot alias internal map state.
func WithClone[T any](clone func(T) T) MemoryRepoOption[T] {
	return func(r *MemoryRepo[T]) {
		r.clone = clone
	}
}

// MemoryRepo is an in-memory, thread-safe implementation of ports.Repo[T] and
// ports.VersionedRepo[T] that enforces account isolation by scoping entries by
// (accountID, id) by default.
type MemoryRepo[T any] struct {
	mu          sync.RWMutex
	tx          *MemoryTx
	global      bool
	idOf        func(T) string
	filterMatch func(item T, key, value string) bool
	versionOf   func(T) int64
	clone       func(T) T
	entries     map[repoKey]T
}

// NewMemoryRepo constructs an in-memory repository fake. idOf must extract the
// unique string primary key of an item within its scope. By default the
// repository is tenant-scoped and requires an account ID in ctx via
// ports.WithAccount.
func NewMemoryRepo[T any](idOf func(T) string, opts ...MemoryRepoOption[T]) *MemoryRepo[T] {
	r := &MemoryRepo[T]{
		idOf:    idOf,
		entries: make(map[repoKey]T),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	if r.tx != nil {
		r.tx.register(r)
	}
	return r
}

func (r *MemoryRepo[T]) copyItem(item T) T {
	if r.clone != nil {
		return r.clone(item)
	}
	return item
}

func (r *MemoryRepo[T]) snapshot() any {
	r.mu.RLock()
	defer r.mu.RUnlock()
	snap := make(map[repoKey]T, len(r.entries))
	for k, v := range r.entries {
		snap[k] = r.copyItem(v)
	}
	return snap
}

func (r *MemoryRepo[T]) restore(raw any) {
	snap := raw.(map[repoKey]T)
	r.mu.Lock()
	defer r.mu.Unlock()
	restored := make(map[repoKey]T, len(snap))
	for k, v := range snap {
		restored[k] = r.copyItem(v)
	}
	r.entries = restored
}

func (r *MemoryRepo[T]) acquireTx(ctx context.Context) func() {
	if r.tx != nil && !r.tx.isActive(ctx) {
		r.tx.mu.Lock()
		return r.tx.mu.Unlock
	}
	return func() {}
}

func (r *MemoryRepo[T]) resolveAccount(ctx context.Context) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if r.global {
		return "", nil
	}
	return ports.RequireAccount(ctx)
}

// Get retrieves the item with id scoped to the caller's account. Cross-tenant
// or unknown IDs return ports.ErrNotFound.
func (r *MemoryRepo[T]) Get(ctx context.Context, id string) (T, error) {
	var zero T
	acct, err := r.resolveAccount(ctx)
	if err != nil {
		return zero, err
	}
	if id == "" {
		return zero, ports.ErrNotFound
	}

	release := r.acquireTx(ctx)
	defer release()

	r.mu.RLock()
	defer r.mu.RUnlock()

	item, ok := r.entries[repoKey{accountID: acct, id: id}]
	if !ok {
		return zero, ports.ErrNotFound
	}
	return r.copyItem(item), nil
}

// List returns a deterministic, cursor-paginated page of items visible to the
// caller's account, sorted lexicographically by item ID.
func (r *MemoryRepo[T]) List(ctx context.Context, opts ports.ListOpts) (ports.Page[T], error) {
	acct, err := r.resolveAccount(ctx)
	if err != nil {
		return ports.Page[T]{}, err
	}

	var afterID string
	if opts.Cursor != "" {
		decoded, decErr := decodeCursor(opts.Cursor)
		if decErr != nil {
			return ports.Page[T]{}, ports.ErrInvalidInput
		}
		afterID = decoded
	}

	release := r.acquireTx(ctx)
	defer release()

	r.mu.RLock()
	ids := make([]string, 0, len(r.entries))
	for key, item := range r.entries {
		if key.accountID != acct {
			continue
		}
		if afterID != "" && key.id <= afterID {
			continue
		}
		if len(opts.Filter) > 0 && !r.matchesFilter(item, opts.Filter) {
			continue
		}
		ids = append(ids, key.id)
	}
	sort.Strings(ids)

	limit := opts.NormalizeLimit()
	hasMore := len(ids) > limit
	if hasMore {
		ids = ids[:limit]
	}

	items := make([]T, 0, len(ids))
	for _, id := range ids {
		items = append(items, r.copyItem(r.entries[repoKey{accountID: acct, id: id}]))
	}
	r.mu.RUnlock()

	var nextCursor string
	if hasMore && len(ids) > 0 {
		nextCursor = encodeCursor(ids[len(ids)-1])
	}
	return ports.Page[T]{
		Items:      items,
		NextCursor: nextCursor,
	}, nil
}

func (r *MemoryRepo[T]) matchesFilter(item T, filter map[string]string) bool {
	if r.filterMatch == nil {
		return false
	}
	for k, v := range filter {
		if !r.filterMatch(item, k, v) {
			return false
		}
	}
	return true
}

// Put inserts or replaces item under the caller's account namespace
// (accountID, id), ensuring distinct accounts can store identical within-account
// keys without colliding or leaking existence across tenants.
func (r *MemoryRepo[T]) Put(ctx context.Context, item T) error {
	acct, err := r.resolveAccount(ctx)
	if err != nil {
		return err
	}
	if r.idOf == nil {
		return ports.ErrInvalidInput
	}
	id := r.idOf(item)
	if id == "" {
		return ports.ErrInvalidInput
	}

	release := r.acquireTx(ctx)
	defer release()

	r.mu.Lock()
	defer r.mu.Unlock()

	key := repoKey{accountID: acct, id: id}
	if existing, ok := r.entries[key]; ok {
		if r.versionOf != nil && r.versionOf(item) < r.versionOf(existing) {
			return ports.ErrConflict
		}
	}
	r.entries[key] = r.copyItem(item)
	return nil
}

// PutIfVersion performs an optimistic compare-and-swap write scoped to the
// caller's account and checked against baseVersion (0 for initial insert).
// Returns ports.ErrConflict when the stored version for (accountID, id) does
// not equal baseVersion.
func (r *MemoryRepo[T]) PutIfVersion(ctx context.Context, item T, baseVersion int64) error {
	acct, err := r.resolveAccount(ctx)
	if err != nil {
		return err
	}
	if r.idOf == nil || r.versionOf == nil {
		return ports.ErrInvalidInput
	}
	id := r.idOf(item)
	if id == "" {
		return ports.ErrInvalidInput
	}

	release := r.acquireTx(ctx)
	defer release()

	r.mu.Lock()
	defer r.mu.Unlock()

	key := repoKey{accountID: acct, id: id}
	existing, ok := r.entries[key]
	if !ok {
		if baseVersion != 0 {
			return ports.ErrConflict
		}
	} else if r.versionOf(existing) != baseVersion {
		return ports.ErrConflict
	}
	r.entries[key] = r.copyItem(item)
	return nil
}

// Delete removes the item with id from the caller's account. Cross-tenant or
// unknown IDs return ports.ErrNotFound without modifying any other tenant's row.
func (r *MemoryRepo[T]) Delete(ctx context.Context, id string) error {
	acct, err := r.resolveAccount(ctx)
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

	key := repoKey{accountID: acct, id: id}
	if _, ok := r.entries[key]; !ok {
		return ports.ErrNotFound
	}
	delete(r.entries, key)
	return nil
}

// Count returns the number of stored items owned by accountID (or total items
// when configured with WithGlobalScope). Intended for test assertions.
func (r *MemoryRepo[T]) Count(accountID string) int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.global {
		return len(r.entries)
	}
	n := 0
	for key := range r.entries {
		if key.accountID == accountID {
			n++
		}
	}
	return n
}

// --- MemoryFireClaimer ---

// MemoryFireClaimerOption configures a MemoryFireClaimer instance.
type MemoryFireClaimerOption[T any] func(*MemoryFireClaimer[T])

// WithFireTx attaches a MemoryFireClaimer to tx so claimed fires participate in
// tx.InTx transactions and roll back atomically on failure or panic.
func WithFireTx[T any](tx *MemoryTx) MemoryFireClaimerOption[T] {
	return func(c *MemoryFireClaimer[T]) {
		c.tx = tx
	}
}

// WithFireClone supplies a deep-copy function for stored routine run values.
func WithFireClone[T any](clone func(T) T) MemoryFireClaimerOption[T] {
	return func(c *MemoryFireClaimer[T]) {
		c.clone = clone
	}
}

// MemoryFireClaimer is an in-memory, tenant-scoped implementation of
// ports.FireClaimer[T] providing atomic single-winner fire deduplication.
type MemoryFireClaimer[T any] struct {
	mu       sync.RWMutex
	tx       *MemoryTx
	fireIDOf func(T) string
	clone    func(T) T
	claims   map[repoKey]T
}

// NewMemoryFireClaimer creates a new in-memory FireClaimer fake. fireIDOf must
// extract the non-empty routine fire ID from a run record.
func NewMemoryFireClaimer[T any](fireIDOf func(T) string, opts ...MemoryFireClaimerOption[T]) *MemoryFireClaimer[T] {
	c := &MemoryFireClaimer[T]{
		fireIDOf: fireIDOf,
		claims:   make(map[repoKey]T),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	if c.tx != nil {
		c.tx.register(c)
	}
	return c
}

func (c *MemoryFireClaimer[T]) copyItem(item T) T {
	if c.clone != nil {
		return c.clone(item)
	}
	return item
}

func (c *MemoryFireClaimer[T]) snapshot() any {
	c.mu.RLock()
	defer c.mu.RUnlock()
	snap := make(map[repoKey]T, len(c.claims))
	for k, v := range c.claims {
		snap[k] = c.copyItem(v)
	}
	return snap
}

func (c *MemoryFireClaimer[T]) restore(raw any) {
	snap := raw.(map[repoKey]T)
	c.mu.Lock()
	defer c.mu.Unlock()
	restored := make(map[repoKey]T, len(snap))
	for k, v := range snap {
		restored[k] = c.copyItem(v)
	}
	c.claims = restored
}

func (c *MemoryFireClaimer[T]) acquireTx(ctx context.Context) func() {
	if c.tx != nil && !c.tx.isActive(ctx) {
		c.tx.mu.Lock()
		return c.tx.mu.Unlock
	}
	return func() {}
}

// ClaimFire atomically claims run's fire ID for the caller's account. It
// returns (true, nil) for the single winning claim and (false, nil) for any
// duplicate claim of the same (accountID, fireID).
func (c *MemoryFireClaimer[T]) ClaimFire(ctx context.Context, run T) (bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return false, err
	}
	if c.fireIDOf == nil {
		return false, ports.ErrInvalidInput
	}
	fireID := c.fireIDOf(run)
	if fireID == "" {
		return false, ports.ErrInvalidInput
	}

	release := c.acquireTx(ctx)
	defer release()

	c.mu.Lock()
	defer c.mu.Unlock()

	key := repoKey{accountID: acct, id: fireID}
	if _, exists := c.claims[key]; exists {
		return false, nil
	}
	c.claims[key] = c.copyItem(run)
	return true, nil
}

// Get returns the winning claimed run for (accountID, fireID), if any.
func (c *MemoryFireClaimer[T]) Get(accountID, fireID string) (T, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	item, ok := c.claims[repoKey{accountID: accountID, id: fireID}]
	if !ok {
		var zero T
		return zero, false
	}
	return c.copyItem(item), true
}

// Count returns the number of claimed fire IDs owned by accountID.
func (c *MemoryFireClaimer[T]) Count(accountID string) int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	n := 0
	for k := range c.claims {
		if k.accountID == accountID {
			n++
		}
	}
	return n
}

// --- MemoryBalanceLedger ---

type accountBalance struct {
	balanceMicros  int64
	reservedMicros int64
}

// MemoryBalanceLedgerOption configures a MemoryBalanceLedger instance.
type MemoryBalanceLedgerOption func(*MemoryBalanceLedger)

// WithLedgerTx attaches a MemoryBalanceLedger to tx so reservations,
// settlements, releases, and credits participate atomically in tx.InTx.
func WithLedgerTx(tx *MemoryTx) MemoryBalanceLedgerOption {
	return func(l *MemoryBalanceLedger) {
		l.tx = tx
	}
}

// WithInitialBalances pre-seeds per-account credit balances in micro-units.
func WithInitialBalances(balances map[string]int64) MemoryBalanceLedgerOption {
	return func(l *MemoryBalanceLedger) {
		for acct, micros := range balances {
			if acct != "" {
				l.accounts[acct] = accountBalance{balanceMicros: micros}
			}
		}
	}
}

// MemoryBalanceLedger is an in-memory, thread-safe, tenant-scoped
// implementation of ports.BalanceLedger modeling credit_balances
// (balance_micros and reserved_micros).
type MemoryBalanceLedger struct {
	mu       sync.RWMutex
	tx       *MemoryTx
	accounts map[string]accountBalance
}

// NewMemoryBalanceLedger creates a new in-memory BalanceLedger fake.
func NewMemoryBalanceLedger(opts ...MemoryBalanceLedgerOption) *MemoryBalanceLedger {
	l := &MemoryBalanceLedger{
		accounts: make(map[string]accountBalance),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(l)
		}
	}
	if l.tx != nil {
		l.tx.register(l)
	}
	return l
}

func (l *MemoryBalanceLedger) snapshot() any {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return maps.Clone(l.accounts)
}

func (l *MemoryBalanceLedger) restore(raw any) {
	snap := raw.(map[string]accountBalance)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.accounts = maps.Clone(snap)
}

func (l *MemoryBalanceLedger) acquireTx(ctx context.Context) func() {
	if l.tx != nil && !l.tx.isActive(ctx) {
		l.tx.mu.Lock()
		return l.tx.mu.Unlock
	}
	return func() {}
}

// SetBalance sets accountID's balance to balanceMicros with zero reserved
// micros. Intended for deterministic test fixture setup.
func (l *MemoryBalanceLedger) SetBalance(accountID string, balanceMicros int64) {
	if accountID == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.accounts[accountID] = accountBalance{balanceMicros: balanceMicros}
}

// Credit adds amountMicros (> 0) to the caller's account balance.
func (l *MemoryBalanceLedger) Credit(ctx context.Context, amountMicros int64) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if amountMicros <= 0 {
		return ports.ErrInvalidInput
	}

	release := l.acquireTx(ctx)
	defer release()

	l.mu.Lock()
	defer l.mu.Unlock()
	bal := l.accounts[acct]
	bal.balanceMicros += amountMicros
	l.accounts[acct] = bal
	return nil
}

// Balance returns (balanceMicros, reservedMicros, availableMicros) for accountID.
func (l *MemoryBalanceLedger) Balance(accountID string) (balanceMicros, reservedMicros, availableMicros int64) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	bal := l.accounts[accountID]
	return bal.balanceMicros, bal.reservedMicros, bal.balanceMicros - bal.reservedMicros
}

// Reserve atomically holds amountMicros against the caller's available balance,
// returning ports.ErrInsufficientBalance when available < amountMicros.
func (l *MemoryBalanceLedger) Reserve(ctx context.Context, amountMicros int64) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if amountMicros <= 0 {
		return ports.ErrInvalidInput
	}

	release := l.acquireTx(ctx)
	defer release()

	l.mu.Lock()
	defer l.mu.Unlock()
	bal := l.accounts[acct]
	available := bal.balanceMicros - bal.reservedMicros
	if available < amountMicros {
		return ports.ErrInsufficientBalance
	}
	bal.reservedMicros += amountMicros
	l.accounts[acct] = bal
	return nil
}

// Settle releases reservedMicros from the account's active reservations and
// debits actualMicros from balance_micros.
func (l *MemoryBalanceLedger) Settle(ctx context.Context, reservedMicros, actualMicros int64) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if reservedMicros < 0 || actualMicros < 0 {
		return ports.ErrInvalidInput
	}

	release := l.acquireTx(ctx)
	defer release()

	l.mu.Lock()
	defer l.mu.Unlock()
	bal := l.accounts[acct]
	if bal.reservedMicros < reservedMicros {
		return ports.ErrConflict
	}
	bal.reservedMicros -= reservedMicros
	bal.balanceMicros -= actualMicros
	l.accounts[acct] = bal
	return nil
}

// Release frees amountMicros of a previously held reservation without debiting
// balance_micros (for example when an upstream call fails before producing usage).
func (l *MemoryBalanceLedger) Release(ctx context.Context, amountMicros int64) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if amountMicros <= 0 {
		return ports.ErrInvalidInput
	}

	release := l.acquireTx(ctx)
	defer release()

	l.mu.Lock()
	defer l.mu.Unlock()
	bal := l.accounts[acct]
	if bal.reservedMicros < amountMicros {
		return ports.ErrConflict
	}
	bal.reservedMicros -= amountMicros
	l.accounts[acct] = bal
	return nil
}

func encodeCursor(id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(id))
}

func decodeCursor(cursor string) (string, error) {
	b, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil || len(b) == 0 {
		return "", ports.ErrInvalidInput
	}
	return string(b), nil
}

// --- MemorySecrets ---

// MemorySecrets is an in-memory implementation of ports.Secrets supporting the
// keychain:, gsm:, and env: reference schemes. It never includes secret values
// in returned errors.
type MemorySecrets struct {
	mu     sync.RWMutex
	values map[string]string
}

// NewMemorySecrets constructs a MemorySecrets fake optionally pre-seeded with
// valid "<scheme>:<key>" entries. Invalid keys in initial maps are ignored only
// if empty; callers should pass valid refs.
func NewMemorySecrets(initial ...map[string]string) *MemorySecrets {
	s := &MemorySecrets{
		values: make(map[string]string),
	}
	for _, m := range initial {
		for k, v := range m {
			if parsed, err := ports.ParseSecretRef(k); err == nil {
				s.values[parsed.String()] = v
			}
		}
	}
	return s
}

// Get returns the secret value stored for ref. Returns ports.ErrInvalidSecretRef
// when ref is malformed and ports.ErrNotFound when unset.
func (s *MemorySecrets) Get(ctx context.Context, ref string) (string, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return "", err
		}
	}
	parsed, err := ports.ParseSecretRef(ref)
	if err != nil {
		return "", err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	val, ok := s.values[parsed.String()]
	if !ok {
		return "", ports.ErrNotFound
	}
	return val, nil
}

// Put stores value under ref after validating the secret reference scheme and key.
func (s *MemorySecrets) Put(ctx context.Context, ref string, value string) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	parsed, err := ports.ParseSecretRef(ref)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.values[parsed.String()] = value
	return nil
}

// Delete removes ref from the fake store. Intended for test setup and teardown.
func (s *MemorySecrets) Delete(ref string) {
	parsed, err := ports.ParseSecretRef(ref)
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.values, parsed.String())
}

// Keys returns the sorted list of stored secret reference keys (never values).
func (s *MemorySecrets) Keys() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	keys := make([]string, 0, len(s.values))
	for k := range s.values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// --- MemoryBlobs ---

type blobKey struct {
	accountID string
	sha256    string
}

type storedBlob struct {
	info ports.BlobInfo
	data []byte
}

// MemoryBlobsOption configures a MemoryBlobs instance.
type MemoryBlobsOption func(*MemoryBlobs)

// WithBlobBaseURL sets the base URL prefix used by MemoryBlobs.SignedUploadURL.
func WithBlobBaseURL(baseURL string) MemoryBlobsOption {
	return func(b *MemoryBlobs) {
		if baseURL != "" {
			b.baseURL = baseURL
		}
	}
}

// MemoryBlobs is an in-memory, tenant-isolated, content-addressed implementation
// of ports.Blobs keyed by (accountID, sha256).
type MemoryBlobs struct {
	mu      sync.RWMutex
	clock   ports.Clock
	baseURL string
	blobs   map[blobKey]storedBlob
}

// NewMemoryBlobs creates a new MemoryBlobs fake using clock for timestamps and
// signed URL expirations (defaulting to ports.RealClock when clock is nil).
func NewMemoryBlobs(clock ports.Clock, opts ...MemoryBlobsOption) *MemoryBlobs {
	if clock == nil {
		clock = ports.RealClock{}
	}
	b := &MemoryBlobs{
		clock:   clock,
		baseURL: "https://blobs.fake.local/upload",
		blobs:   make(map[blobKey]storedBlob),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(b)
		}
	}
	return b
}

// Put reads body, computes its lowercase hex SHA-256 digest, stores it under
// the context account, and returns its BlobInfo. Duplicate puts for the same
// account are deduplicated idempotently.
func (b *MemoryBlobs) Put(ctx context.Context, body io.Reader, contentType string) (ports.BlobInfo, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ports.BlobInfo{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.BlobInfo{}, err
	}
	if body == nil {
		return ports.BlobInfo{}, ports.ErrInvalidInput
	}

	raw, err := io.ReadAll(body)
	if err != nil {
		return ports.BlobInfo{}, err
	}
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])

	key := blobKey{accountID: acct, sha256: digest}

	b.mu.Lock()
	defer b.mu.Unlock()
	if existing, ok := b.blobs[key]; ok {
		return existing.info, nil
	}

	copied := slices.Clone(raw)
	info := ports.BlobInfo{
		SHA256:      digest,
		Size:        int64(len(copied)),
		ContentType: contentType,
		CreatedAt:   b.clock.Now().UTC(),
	}
	b.blobs[key] = storedBlob{info: info, data: copied}
	return info, nil
}

// PutVerified behaves like Put but returns ports.ErrDigestMismatch when the
// computed SHA-256 of body does not equal expectedSHA.
func (b *MemoryBlobs) PutVerified(ctx context.Context, expectedSHA string, body io.Reader, contentType string) (ports.BlobInfo, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ports.BlobInfo{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.BlobInfo{}, err
	}
	if !ports.IsValidSHA256(expectedSHA) || body == nil {
		return ports.BlobInfo{}, ports.ErrInvalidInput
	}

	raw, err := io.ReadAll(body)
	if err != nil {
		return ports.BlobInfo{}, err
	}
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
	if digest != expectedSHA {
		return ports.BlobInfo{}, ports.ErrDigestMismatch
	}

	key := blobKey{accountID: acct, sha256: digest}
	b.mu.Lock()
	defer b.mu.Unlock()
	if existing, ok := b.blobs[key]; ok {
		return existing.info, nil
	}
	copied := slices.Clone(raw)
	info := ports.BlobInfo{
		SHA256:      digest,
		Size:        int64(len(copied)),
		ContentType: contentType,
		CreatedAt:   b.clock.Now().UTC(),
	}
	b.blobs[key] = storedBlob{info: info, data: copied}
	return info, nil
}

// Get returns a reader and metadata for the account's blob matching sha.
// For unknown or other-account digests it returns (nil, BlobInfo{}, ports.ErrNotFound)
// and never returns a nil reader with a nil error.
func (b *MemoryBlobs) Get(ctx context.Context, sha string) (io.ReadCloser, ports.BlobInfo, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, ports.BlobInfo{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, ports.BlobInfo{}, err
	}

	b.mu.RLock()
	entry, ok := b.blobs[blobKey{accountID: acct, sha256: sha}]
	b.mu.RUnlock()
	if !ok {
		return nil, ports.BlobInfo{}, ports.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(entry.data)), entry.info, nil
}

// Exists reports whether the caller's account holds a blob with digest sha.
func (b *MemoryBlobs) Exists(ctx context.Context, sha string) (bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return false, err
	}

	b.mu.RLock()
	_, ok := b.blobs[blobKey{accountID: acct, sha256: sha}]
	b.mu.RUnlock()
	return ok, nil
}

// SignedUploadURL returns a pre-signed PUT URL for uploading req.SHA256, or
// SignedURL{Exists: true} with an empty URL if the account already stores it.
func (b *MemoryBlobs) SignedUploadURL(ctx context.Context, req ports.SignedUploadRequest) (ports.SignedURL, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ports.SignedURL{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.SignedURL{}, err
	}
	if !ports.IsValidSHA256(req.SHA256) || req.Size < 0 {
		return ports.SignedURL{}, ports.ErrInvalidInput
	}

	b.mu.RLock()
	_, exists := b.blobs[blobKey{accountID: acct, sha256: req.SHA256}]
	b.mu.RUnlock()
	if exists {
		return ports.SignedURL{Exists: true}, nil
	}

	ttl := req.TTL
	if ttl <= 0 {
		ttl = ports.DefaultSignedURLTTL
	}
	expiresAt := b.clock.Now().UTC().Add(ttl)

	objKey := ports.BlobObjectKey(acct, req.SHA256)
	sigInput := objKey + ":" + strconv.FormatInt(req.Size, 10) + ":" + strconv.FormatInt(expiresAt.Unix(), 10)
	sigSum := sha256.Sum256([]byte(sigInput))

	q := url.Values{}
	q.Set("exp", strconv.FormatInt(expiresAt.Unix(), 10))
	q.Set("size", strconv.FormatInt(req.Size, 10))
	q.Set("sig", hex.EncodeToString(sigSum[:16]))

	headers := map[string]string{
		"X-Hugo-Blob-SHA256": req.SHA256,
	}
	if req.ContentType != "" {
		headers["Content-Type"] = req.ContentType
	}

	return ports.SignedURL{
		Exists:    false,
		URL:       b.baseURL + "/" + objKey + "?" + q.Encode(),
		Method:    http.MethodPut,
		Headers:   headers,
		ExpiresAt: expiresAt,
	}, nil
}

// --- MemoryBus ---

const defaultBusBufferSize = 256

// MemoryBusOption configures a MemoryBus instance.
type MemoryBusOption func(*MemoryBus)

// WithBusBuffer sets the per-subscription channel buffer capacity.
func WithBusBuffer(size int) MemoryBusOption {
	return func(b *MemoryBus) {
		if size > 0 {
			b.bufSize = size
		}
	}
}

// MemoryBus is an in-process, thread-safe implementation of ports.Bus.
type MemoryBus struct {
	mu      sync.RWMutex
	clock   ports.Clock
	bufSize int
	subs    map[string][]*memorySubscription
	history map[string][]ports.BusMessage
}

// NewMemoryBus creates a new in-process MemoryBus fake.
func NewMemoryBus(clock ports.Clock, opts ...MemoryBusOption) *MemoryBus {
	if clock == nil {
		clock = ports.RealClock{}
	}
	b := &MemoryBus{
		clock:   clock,
		bufSize: defaultBusBufferSize,
		subs:    make(map[string][]*memorySubscription),
		history: make(map[string][]ports.BusMessage),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(b)
		}
	}
	return b
}

// Publish delivers a defensive copy of payload to every active subscriber on
// topic in publish order and records the message in history for assertions.
func (b *MemoryBus) Publish(ctx context.Context, topic string, payload []byte) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if topic == "" {
		return ports.ErrInvalidInput
	}

	now := b.clock.Now().UTC()
	stored := ports.BusMessage{
		Topic:       topic,
		Payload:     slices.Clone(payload),
		PublishedAt: now,
	}

	b.mu.Lock()
	b.history[topic] = append(b.history[topic], stored)
	targets := append([]*memorySubscription(nil), b.subs[topic]...)
	b.mu.Unlock()

	for _, sub := range targets {
		msg := ports.BusMessage{
			Topic:       topic,
			Payload:     slices.Clone(payload),
			PublishedAt: now,
		}
		if err := sub.deliver(ctx, msg); err != nil {
			return err
		}
	}
	return nil
}

// Subscribe creates an active subscription on topic. Cancelling ctx or calling
// Unsubscribe removes the subscription and closes its Messages channel.
func (b *MemoryBus) Subscribe(ctx context.Context, topic string) (ports.Subscription, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if topic == "" {
		return nil, ports.ErrInvalidInput
	}

	sub := &memorySubscription{
		bus:      b,
		topic:    topic,
		ch:       make(chan ports.BusMessage, b.bufSize),
		done:     make(chan struct{}),
		closedCh: make(chan struct{}),
	}

	b.mu.Lock()
	b.subs[topic] = append(b.subs[topic], sub)
	b.mu.Unlock()

	if ctx.Done() != nil {
		go func() {
			select {
			case <-ctx.Done():
				_ = sub.Unsubscribe()
			case <-sub.done:
			}
		}()
	}

	return sub, nil
}

// Published returns defensive copies of all messages published on topic.
func (b *MemoryBus) Published(topic string) []ports.BusMessage {
	b.mu.RLock()
	defer b.mu.RUnlock()
	src := b.history[topic]
	out := make([]ports.BusMessage, len(src))
	for i, m := range src {
		out[i] = ports.BusMessage{
			Topic:       m.Topic,
			Payload:     slices.Clone(m.Payload),
			Headers:     maps.Clone(m.Headers),
			PublishedAt: m.PublishedAt,
		}
	}
	return out
}

// SubscriberCount returns the number of currently active subscribers on topic.
func (b *MemoryBus) SubscriberCount(topic string) int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.subs[topic])
}

func (b *MemoryBus) removeSub(topic string, target *memorySubscription) {
	b.mu.Lock()
	defer b.mu.Unlock()
	list := b.subs[topic]
	for i, s := range list {
		if s == target {
			list[i] = list[len(list)-1]
			list[len(list)-1] = nil
			list = list[:len(list)-1]
			break
		}
	}
	if len(list) == 0 {
		delete(b.subs, topic)
	} else {
		b.subs[topic] = list
	}
}

type memorySubscription struct {
	bus      *MemoryBus
	topic    string
	ch       chan ports.BusMessage
	done     chan struct{}
	closedCh chan struct{}
	mu       sync.Mutex
	closed   bool
	wg       sync.WaitGroup
}

func (s *memorySubscription) Messages() <-chan ports.BusMessage {
	return s.ch
}

func (s *memorySubscription) deliver(ctx context.Context, msg ports.BusMessage) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.wg.Add(1)
	s.mu.Unlock()
	defer s.wg.Done()

	select {
	case s.ch <- msg:
		return nil
	case <-s.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *memorySubscription) Unsubscribe() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		<-s.closedCh
		return nil
	}
	s.closed = true
	close(s.done)
	s.mu.Unlock()

	s.bus.removeSub(s.topic, s)
	s.wg.Wait()
	close(s.ch)
	close(s.closedCh)
	return nil
}

// --- MemoryCommands, MemoryAppliers, FakeForwarder ---

type commandStreamKey struct {
	accountID string
	deviceID  string
}

// MemoryCommands is an in-memory, tenant-scoped implementation of ports.Commands
// assigning strictly monotonic per-(account, device) CSeq values starting at 1.
type MemoryCommands struct {
	mu      sync.RWMutex
	clock   ports.Clock
	streams map[commandStreamKey][]ports.Command
}

// NewMemoryCommands creates a new MemoryCommands fake.
func NewMemoryCommands(clock ports.Clock) *MemoryCommands {
	if clock == nil {
		clock = ports.RealClock{}
	}
	return &MemoryCommands{
		clock:   clock,
		streams: make(map[commandStreamKey][]ports.Command),
	}
}

// Enqueue appends a new command for deviceID under the context's account,
// assigning the next monotonic CSeq starting at 1.
func (c *MemoryCommands) Enqueue(ctx context.Context, deviceID string, cmdType string, payload json.RawMessage) (ports.Command, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ports.Command{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Command{}, err
	}
	if deviceID == "" || cmdType == "" {
		return ports.Command{}, ports.ErrInvalidInput
	}
	if len(payload) > 0 && !json.Valid(payload) {
		return ports.Command{}, ports.ErrInvalidInput
	}

	key := commandStreamKey{accountID: acct, deviceID: deviceID}

	c.mu.Lock()
	defer c.mu.Unlock()
	seq := int64(len(c.streams[key])) + 1
	cmd := ports.Command{
		DeviceID:  deviceID,
		CSeq:      seq,
		AccountID: acct,
		Type:      cmdType,
		Payload:   cloneRawJSON(payload),
		Status:    ports.CommandStatusPending,
		CreatedAt: c.clock.Now().UTC(),
	}
	c.streams[key] = append(c.streams[key], cmd)
	return cloneCommand(cmd), nil
}

// List returns defensive copies of all commands queued for (accountID, deviceID)
// ordered by CSeq.
func (c *MemoryCommands) List(accountID, deviceID string) []ports.Command {
	c.mu.RLock()
	defer c.mu.RUnlock()
	src := c.streams[commandStreamKey{accountID: accountID, deviceID: deviceID}]
	out := make([]ports.Command, len(src))
	for i, cmd := range src {
		out[i] = cloneCommand(cmd)
	}
	return out
}

// UpdateStatus transitions the status and optional result of a queued command.
// Both CommandStatusApplied and CommandStatusRejected are terminal states;
// attempting to transition a command already in either state returns
// ports.ErrConflict.
func (c *MemoryCommands) UpdateStatus(accountID, deviceID string, cseq int64, status ports.CommandStatus, result json.RawMessage) error {
	key := commandStreamKey{accountID: accountID, deviceID: deviceID}
	c.mu.Lock()
	defer c.mu.Unlock()
	list := c.streams[key]
	if cseq <= 0 || int(cseq) > len(list) {
		return ports.ErrNotFound
	}
	idx := int(cseq - 1)
	if list[idx].Status == ports.CommandStatusApplied || list[idx].Status == ports.CommandStatusRejected {
		return ports.ErrConflict
	}
	list[idx].Status = status
	if result != nil {
		list[idx].Result = cloneRawJSON(result)
	}
	return nil
}

// ClaimPending atomically transitions a CommandStatusPending command at cseq
// to CommandStatusDelivered and returns a defensive copy with ok=true. If the
// command is missing or not in CommandStatusPending, it returns (zero, false).
func (c *MemoryCommands) ClaimPending(accountID, deviceID string, cseq int64) (ports.Command, bool) {
	key := commandStreamKey{accountID: accountID, deviceID: deviceID}
	c.mu.Lock()
	defer c.mu.Unlock()
	list := c.streams[key]
	if cseq <= 0 || int(cseq) > len(list) {
		return ports.Command{}, false
	}
	idx := int(cseq - 1)
	if list[idx].Status != ports.CommandStatusPending {
		return ports.Command{}, false
	}
	list[idx].Status = ports.CommandStatusDelivered
	return cloneCommand(list[idx]), true
}

func cloneRawJSON(in json.RawMessage) json.RawMessage {
	if in == nil {
		return nil
	}
	return json.RawMessage(slices.Clone(in))
}

func cloneCommand(cmd ports.Command) ports.Command {
	cmd.Payload = cloneRawJSON(cmd.Payload)
	cmd.Result = cloneRawJSON(cmd.Result)
	return cmd
}

// MemoryAppliers is an in-memory implementation of ports.Appliers that stores
// bot-side command appliers and supports applying or draining queued commands
// in strict per-device CSeq order during tests.
type MemoryAppliers struct {
	mu          sync.RWMutex
	handlers    map[string]ports.CommandApplier
	drainMu     sync.Mutex
	deviceLocks map[commandStreamKey]*sync.Mutex
}

// NewMemoryAppliers creates an empty MemoryAppliers registry.
func NewMemoryAppliers() *MemoryAppliers {
	return &MemoryAppliers{
		handlers:    make(map[string]ports.CommandApplier),
		deviceLocks: make(map[commandStreamKey]*sync.Mutex),
	}
}

func (a *MemoryAppliers) deviceLock(key commandStreamKey) *sync.Mutex {
	a.drainMu.Lock()
	defer a.drainMu.Unlock()
	if a.deviceLocks == nil {
		a.deviceLocks = make(map[commandStreamKey]*sync.Mutex)
	}
	mu, ok := a.deviceLocks[key]
	if !ok {
		mu = &sync.Mutex{}
		a.deviceLocks[key] = mu
	}
	return mu
}

// Register binds applier to cmdType. Returns ports.ErrInvalidInput for empty
// cmdType or nil applier, and ports.ErrConflict if cmdType is already registered.
func (a *MemoryAppliers) Register(cmdType string, applier ports.CommandApplier) error {
	if cmdType == "" || applier == nil {
		return ports.ErrInvalidInput
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, exists := a.handlers[cmdType]; exists {
		return ports.ErrConflict
	}
	a.handlers[cmdType] = applier
	return nil
}

// Lookup returns the applier registered for cmdType, if any.
func (a *MemoryAppliers) Lookup(cmdType string) (ports.CommandApplier, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	fn, ok := a.handlers[cmdType]
	return fn, ok
}

// Apply invokes the registered applier for cmd.Type, returning
// ports.ErrUnknownCommand when none is registered.
func (a *MemoryAppliers) Apply(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ports.CommandResult{}, err
	}
	fn, ok := a.Lookup(cmd.Type)
	if !ok {
		return ports.CommandResult{}, ports.ErrUnknownCommand
	}
	return fn(ctx, cloneCommand(cmd))
}

// Drain delivers and applies all pending commands for deviceID in strict CSeq
// order, updating each command's status in cmds to applied or rejected.
// Concurrent Drain calls targeting the same (accountID, deviceID) are
// serialized and claim pending commands atomically so no CSeq is ever applied
// twice or reverted after reaching a terminal state. A transient error from an
// applier leaves that command pending and halts draining so strict CSeq
// ordering is preserved.
func (a *MemoryAppliers) Drain(ctx context.Context, cmds *MemoryCommands, deviceID string) ([]ports.Command, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	if cmds == nil || deviceID == "" {
		return nil, ports.ErrInvalidInput
	}

	devMu := a.deviceLock(commandStreamKey{accountID: acct, deviceID: deviceID})
	devMu.Lock()
	defer devMu.Unlock()

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	queued := cmds.List(acct, deviceID)
	var processed []ports.Command
	for _, cmd := range queued {
		if cmd.Status != ports.CommandStatusPending {
			continue
		}
		claimed, ok := cmds.ClaimPending(acct, deviceID, cmd.CSeq)
		if !ok {
			continue
		}
		res, applyErr := a.Apply(ctx, claimed)
		if applyErr != nil {
			_ = cmds.UpdateStatus(acct, deviceID, claimed.CSeq, ports.CommandStatusPending, nil)
			return processed, applyErr
		}
		if res.Rejected {
			rejPayload, _ := json.Marshal(struct {
				Rejected bool            `json:"rejected"`
				Reason   string          `json:"reason,omitempty"`
				Data     json.RawMessage `json:"data,omitempty"`
			}{
				Rejected: true,
				Reason:   res.Reason,
				Data:     res.Data,
			})
			if err := cmds.UpdateStatus(acct, deviceID, claimed.CSeq, ports.CommandStatusRejected, rejPayload); err != nil {
				return processed, err
			}
			claimed.Status = ports.CommandStatusRejected
			claimed.Result = rejPayload
		} else {
			if err := cmds.UpdateStatus(acct, deviceID, claimed.CSeq, ports.CommandStatusApplied, res.Data); err != nil {
				return processed, err
			}
			claimed.Status = ports.CommandStatusApplied
			claimed.Result = cloneRawJSON(res.Data)
		}
		processed = append(processed, claimed)
	}
	return processed, nil
}

// ForwardedCall captures metadata about an HTTP request proxied by FakeForwarder.
type ForwardedCall struct {
	DeviceID string
	Method   string
	Path     string
	Header   http.Header
}

// FakeForwarder is an in-memory implementation of ports.Forwarder that routes
// requests to registered per-device http.Handler doubles and returns
// ports.ErrBotOffline for unregistered devices without touching w.
type FakeForwarder struct {
	mu       sync.RWMutex
	devices  map[string]http.Handler
	recorded []ForwardedCall
}

// NewFakeForwarder creates an empty FakeForwarder.
func NewFakeForwarder() *FakeForwarder {
	return &FakeForwarder{
		devices: make(map[string]http.Handler),
	}
}

// RegisterDevice marks deviceID online and routes forwarded requests to handler.
func (f *FakeForwarder) RegisterDevice(deviceID string, handler http.Handler) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if handler == nil {
		delete(f.devices, deviceID)
		return
	}
	f.devices[deviceID] = handler
}

// UnregisterDevice marks deviceID offline so subsequent Forward calls return
// ports.ErrBotOffline.
func (f *FakeForwarder) UnregisterDevice(deviceID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.devices, deviceID)
}

// Forward dispatches r to the registered handler for deviceID, or returns
// ports.ErrBotOffline without writing to w when deviceID is not online.
func (f *FakeForwarder) Forward(w http.ResponseWriter, r *http.Request, deviceID string) error {
	if deviceID == "" || w == nil || r == nil {
		return ports.ErrInvalidInput
	}
	if err := r.Context().Err(); err != nil {
		return err
	}

	f.mu.Lock()
	handler, ok := f.devices[deviceID]
	if ok {
		f.recorded = append(f.recorded, ForwardedCall{
			DeviceID: deviceID,
			Method:   r.Method,
			Path:     r.URL.Path,
			Header:   r.Header.Clone(),
		})
	}
	f.mu.Unlock()

	if !ok {
		return ports.ErrBotOffline
	}
	handler.ServeHTTP(w, r)
	return nil
}

// Recorded returns a defensive snapshot of all requests forwarded so far.
func (f *FakeForwarder) Recorded() []ForwardedCall {
	f.mu.RLock()
	defer f.mu.RUnlock()
	out := make([]ForwardedCall, len(f.recorded))
	for i, c := range f.recorded {
		out[i] = ForwardedCall{
			DeviceID: c.DeviceID,
			Method:   c.Method,
			Path:     c.Path,
			Header:   c.Header.Clone(),
		}
	}
	return out
}

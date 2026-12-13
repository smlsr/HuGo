package stage

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
)

type fakeRedisItem struct {
	value     string
	expiresAt time.Time
}

// FakeRedis is a thread-safe, deterministic in-memory RedisBackend driven by
// an injectable ports.Clock. It faithfully executes the exact atomic semantics
// of PutLuaScript, ConsumeLuaScript, and Del without requiring an external
// Redis process, and exposes raw key/value inspection for security tests.
type FakeRedis struct {
	mu     sync.Mutex
	clock  ports.Clock
	closed bool
	items  map[string]fakeRedisItem
}

var _ RedisBackend = (*FakeRedis)(nil)

// NewFakeRedis constructs a FakeRedis backed by clock (defaulting to RealClock).
func NewFakeRedis(clock ports.Clock) *FakeRedis {
	if clock == nil {
		clock = ports.RealClock{}
	}
	return &FakeRedis{
		clock: clock,
		items: make(map[string]fakeRedisItem),
	}
}

// Ping reports nil unless the fake backend has been closed.
func (f *FakeRedis) Ping(ctx context.Context) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return errors.New("redis: client closed")
	}
	return nil
}

// Del deletes keys atomically and returns the number of unexpired keys removed.
func (f *FakeRedis) Del(ctx context.Context, keys ...string) (int64, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
	}
	now := f.clock.Now().UTC()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return 0, errors.New("redis: client closed")
	}
	var deleted int64
	for _, k := range keys {
		if it, ok := f.items[k]; ok {
			delete(f.items, k)
			if it.expiresAt.IsZero() || now.Before(it.expiresAt) {
				deleted++
			}
		}
	}
	return deleted, nil
}

// Eval atomically executes PutLuaScript or ConsumeLuaScript under f.mu.
func (f *FakeRedis) Eval(ctx context.Context, script string, keys []string, args ...string) (any, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	now := f.clock.Now().UTC()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return nil, errors.New("redis: client closed")
	}

	switch script {
	case PutLuaScript:
		if len(keys) < 2 || len(args) < 2 {
			return nil, errors.New("redis: invalid put script arguments")
		}
		ttlMS, err := strconv.ParseInt(args[1], 10, 64)
		if err != nil || ttlMS <= 0 {
			return nil, errors.New("redis: invalid ttl_ms")
		}
		delete(f.items, keys[1])
		f.items[keys[0]] = fakeRedisItem{
			value:     args[0],
			expiresAt: now.Add(time.Duration(ttlMS) * time.Millisecond),
		}
		return int64(1), nil

	case ConsumeLuaScript:
		if len(keys) < 2 || len(args) < 2 {
			return nil, errors.New("redis: invalid consume script arguments")
		}
		stageKey := keys[0]
		consumedKey := keys[1]
		prefix := args[0]
		tag := args[1]

		if it, ok := f.getLiveLocked(stageKey, now); ok {
			if !strings.HasPrefix(it.value, prefix) {
				// Fail closed WITHOUT deleting stageKey (do not burn entry!).
				return []any{int64(consumeStatusMismatch), ""}, nil
			}
			delete(f.items, stageKey)
			var tombExp time.Time
			if !it.expiresAt.IsZero() {
				tombExp = it.expiresAt
			} else if len(args) >= 3 {
				if fallbackMS, err := strconv.ParseInt(args[2], 10, 64); err == nil && fallbackMS > 0 {
					tombExp = now.Add(time.Duration(fallbackMS) * time.Millisecond)
				}
			}
			if !tombExp.IsZero() && now.Before(tombExp) {
				f.items[consumedKey] = fakeRedisItem{
					value:     tag,
					expiresAt: tombExp,
				}
			}
			return []any{int64(consumeStatusOK), it.value}, nil
		}

		if tomb, ok := f.getLiveLocked(consumedKey, now); ok {
			if tomb.value != tag {
				return []any{int64(consumeStatusMismatch), ""}, nil
			}
			return []any{int64(consumeStatusConsumed), ""}, nil
		}

		return []any{int64(consumeStatusExpired), ""}, nil

	case ExistsLuaScript:
		if len(keys) < 1 {
			return nil, errors.New("redis: invalid exists script arguments")
		}
		if _, ok := f.getLiveLocked(keys[0], now); ok {
			return int64(1), nil
		}
		return int64(0), nil

	default:
		return nil, errors.New("redis: unknown lua script in FakeRedis")
	}
}

// Close marks FakeRedis closed and clears stored entries.
func (f *FakeRedis) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	clear(f.items)
	return nil
}

// RawValue returns the live raw stored value at key for test assertions
// (for example verifying plaintext prompts never appear in Redis).
func (f *FakeRedis) RawValue(key string) (string, bool) {
	now := f.clock.Now().UTC()
	f.mu.Lock()
	defer f.mu.Unlock()
	it, ok := f.getLiveLocked(key, now)
	if !ok {
		return "", false
	}
	return it.value, true
}

// SetRaw overwrites a raw Redis key for tamper-resistance tests.
func (f *FakeRedis) SetRaw(key, value string, ttl time.Duration) {
	now := f.clock.Now().UTC()
	f.mu.Lock()
	defer f.mu.Unlock()
	var exp time.Time
	if ttl > 0 {
		exp = now.Add(ttl)
	}
	f.items[key] = fakeRedisItem{value: value, expiresAt: exp}
}

// Keys returns all live keys in sorted order for test assertions.
func (f *FakeRedis) Keys() []string {
	now := f.clock.Now().UTC()
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.items))
	for k, it := range f.items {
		if it.expiresAt.IsZero() || now.Before(it.expiresAt) {
			out = append(out, k)
		} else {
			delete(f.items, k)
		}
	}
	slices.Sort(out)
	return out
}

func (f *FakeRedis) getLiveLocked(key string, now time.Time) (fakeRedisItem, bool) {
	it, ok := f.items[key]
	if !ok {
		return fakeRedisItem{}, false
	}
	if !it.expiresAt.IsZero() && !now.Before(it.expiresAt) {
		delete(f.items, key)
		return fakeRedisItem{}, false
	}
	return it, true
}

package ports

import (
	"context"
	"time"
)

// BusMessage is a single event delivered to a Bus subscriber.
// Payloads MUST NEVER contain secrets, tokens, passwords, or raw credentials.
type BusMessage struct {
	// Topic is the channel or subject name on which the message was published.
	Topic string

	// Payload carries the opaque serialized message body.
	Payload []byte

	// Headers carries optional non-secret metadata such as trace context.
	Headers map[string]string

	// PublishedAt is the UTC timestamp recorded when the message was published.
	PublishedAt time.Time
}

// Subscription represents an active topic subscription on a Bus.
// Messages returns a receive-only channel closed when Unsubscribe is called or
// the subscription context is cancelled. Unsubscribe is idempotent.
type Subscription interface {
	Messages() <-chan BusMessage
	Unsubscribe() error
}

// Bus is the publish/subscribe messaging port used for cross-replica event
// fan-out and cache invalidation (for example Redis pub/sub or Postgres
// LISTEN/NOTIFY).
type Bus interface {
	Publish(ctx context.Context, topic string, payload []byte) error
	Subscribe(ctx context.Context, topic string) (Subscription, error)
}

// Clock abstracts wall time and timer channels so leases, schedulers, signed
// URL expirations, and backoff logic can be tested deterministically with a
// controllable fake clock.
type Clock interface {
	Now() time.Time
	After(d time.Duration) <-chan time.Time
}

// RealClock implements Clock backed by the Go standard library time package,
// normalized to UTC.
type RealClock struct{}

// Now returns the current time in UTC.
func (RealClock) Now() time.Time {
	return time.Now().UTC()
}

// After waits for duration d to elapse and then sends the current UTC time on
// the returned buffered channel.
func (RealClock) After(d time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	if d <= 0 {
		ch <- time.Now().UTC()
		return ch
	}
	time.AfterFunc(d, func() {
		ch <- time.Now().UTC()
	})
	return ch
}

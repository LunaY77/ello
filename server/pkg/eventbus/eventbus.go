// Package eventbus provides a typed in-process publish/subscribe bus (with
// gopool async dispatch, backpressure drop counters, and context-bound
// subscriptions) alongside SecretRedactor for full-pipeline credential scrubbing.
package eventbus

import (
	"context"
	"sync"
	"sync/atomic"

	"github.com/bytedance/gopkg/util/gopool"
)

// DefaultSubscriberBuffer is used when NewBus receives a non-positive bufSize.
const DefaultSubscriberBuffer = 64

// BusStats captures atomic delivery and backpressure metrics for a Bus.
type BusStats struct {
	ActiveSubscribers int
	Published         uint64
	Delivered         uint64
	Dropped           uint64
	AsyncPanics       uint64
}

// Bus distributes strongly typed events to active subscribers without blocking
// publishers on slow consumers.
type Bus[T any] struct {
	mu      sync.RWMutex
	nextID  uint64
	subs    map[uint64]chan T
	bufSize int
	closed  bool

	published   atomic.Uint64
	delivered   atomic.Uint64
	dropped     atomic.Uint64
	asyncPanics atomic.Uint64
}

// NewBus constructs a Bus with per-subscriber ring buffer capacity bufSize.
func NewBus[T any](bufSize int) *Bus[T] {
	if bufSize <= 0 {
		bufSize = DefaultSubscriberBuffer
	}
	return &Bus[T]{
		subs:    make(map[uint64]chan T),
		bufSize: bufSize,
	}
}

// Subscribe registers a new consumer and returns its event channel alongside an
// idempotent unsubscribe callback. Calling Subscribe on a closed bus returns a
// closed channel and a no-op unsubscribe function.
func (b *Bus[T]) Subscribe() (<-chan T, func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		closedCh := make(chan T)
		close(closedCh)
		return closedCh, func() {}
	}
	b.nextID++
	id := b.nextID
	ch := make(chan T, b.bufSize)
	b.subs[id] = ch

	var once sync.Once
	unsub := func() {
		once.Do(func() {
			b.mu.Lock()
			defer b.mu.Unlock()
			if c, ok := b.subs[id]; ok {
				delete(b.subs, id)
				close(c)
			}
		})
	}
	return ch, unsub
}

// SubscribeContext registers a consumer whose subscription is automatically
// released and channel closed as soon as ctx is canceled (zero extra goroutine
// via context.AfterFunc).
func (b *Bus[T]) SubscribeContext(ctx context.Context) <-chan T {
	if ctx.Err() != nil {
		closedCh := make(chan T)
		close(closedCh)
		return closedCh
	}
	ch, unsub := b.Subscribe()
	stop := context.AfterFunc(ctx, unsub)
	if ctx.Err() != nil && stop() {
		unsub()
	}
	return ch
}

// Publish broadcasts ev to all current subscribers, dropping frames for
// saturated buffers rather than stalling writers. Returns the number of
// subscribers that accepted ev.
func (b *Bus[T]) Publish(ev T) int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.closed {
		return 0
	}
	b.published.Add(1)
	delivered := 0
	var dropped uint64
	for _, ch := range b.subs {
		select {
		case ch <- ev:
			delivered++
		default:
			dropped++
		}
	}
	if delivered > 0 {
		b.delivered.Add(uint64(delivered))
	}
	if dropped > 0 {
		b.dropped.Add(dropped)
	}
	return delivered
}

// PublishAsync schedules Publish(ev) on ByteDance gopool via gopool.CtxGo with
// panic isolation so callers never block or crash on dispatch.
func (b *Bus[T]) PublishAsync(ctx context.Context, ev T) {
	if ctx.Err() != nil {
		return
	}
	gopool.CtxGo(ctx, func() {
		defer b.recoverAsyncPanic()
		if ctx.Err() != nil {
			return
		}
		b.Publish(ev)
	})
}

// DispatchAsync invokes handler(ctx, ev) asynchronously via gopool.CtxGo with
// panic recovery so a faulty subscriber handler can never crash the process.
func (b *Bus[T]) DispatchAsync(ctx context.Context, handler func(context.Context, T), ev T) {
	if handler == nil || ctx.Err() != nil {
		return
	}
	gopool.CtxGo(ctx, func() {
		defer b.recoverAsyncPanic()
		if ctx.Err() != nil {
			return
		}
		handler(ctx, ev)
	})
}

func (b *Bus[T]) recoverAsyncPanic() {
	if r := recover(); r != nil {
		b.asyncPanics.Add(1)
	}
}

// Stats returns a point-in-time snapshot of bus counters and active subscribers.
func (b *Bus[T]) Stats() BusStats {
	b.mu.RLock()
	active := len(b.subs)
	b.mu.RUnlock()
	return BusStats{
		ActiveSubscribers: active,
		Published:         b.published.Load(),
		Delivered:         b.delivered.Load(),
		Dropped:           b.dropped.Load(),
		AsyncPanics:       b.asyncPanics.Load(),
	}
}

// Close closes every active subscriber channel and marks the bus closed.
// Calling Close multiple times is idempotent.
func (b *Bus[T]) Close() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	for id, ch := range b.subs {
		delete(b.subs, id)
		close(ch)
	}
	b.mu.Unlock()
}

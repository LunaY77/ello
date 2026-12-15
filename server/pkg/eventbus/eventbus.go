// Package eventbus provides a typed in-process publish/subscribe bus and
// SecretRedactor to scrub credentials before broadcast or logging.
package eventbus

import (
	"regexp"
	"sync"
)

// Bus distributes strongly typed events to active subscribers without blocking
// publishers on slow consumers.
type Bus[T any] struct {
	mu      sync.RWMutex
	nextID  uint64
	subs    map[uint64]chan T
	bufSize int
}

// NewBus constructs a Bus with per-subscriber ring buffer capacity bufSize.
func NewBus[T any](bufSize int) *Bus[T] {
	if bufSize <= 0 {
		bufSize = 64
	}
	return &Bus[T]{
		subs:    make(map[uint64]chan T),
		bufSize: bufSize,
	}
}

// Subscribe registers a new consumer and returns its event channel alongside an
// idempotent unsubscribe callback.
func (b *Bus[T]) Subscribe() (<-chan T, func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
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

// Publish broadcasts ev to all current subscribers, dropping frames for
// saturated buffers rather than stalling writers.
func (b *Bus[T]) Publish(ev T) int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	delivered := 0
	for _, ch := range b.subs {
		select {
		case ch <- ev:
			delivered++
		default:
		}
	}
	return delivered
}

// SecretRedactor masks common API keys, bearer tokens, and private keys.
type SecretRedactor struct {
	patterns []*regexp.Regexp
}

// NewSecretRedactor builds a default SecretRedactor with high-confidence rules.
func NewSecretRedactor() *SecretRedactor {
	rawPatterns := []string{
		`(?i)(bearer\s+)[a-z0-9._\-]{16,}`,
		`\bsk-[a-zA-Z0-9_\-]{16,}\b`,
		`\bghp_[a-zA-Z0-9]{20,}\b`,
		`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----`,
	}
	compiled := make([]*regexp.Regexp, 0, len(rawPatterns))
	for _, p := range rawPatterns {
		compiled = append(compiled, regexp.MustCompile(p))
	}
	return &SecretRedactor{patterns: compiled}
}

// Redact replaces matched secret tokens in input with [REDACTED].
func (r *SecretRedactor) Redact(input string) string {
	out := input
	for _, re := range r.patterns {
		out = re.ReplaceAllString(out, "[REDACTED]")
	}
	return out
}

package auth

import (
	"container/list"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	// DefaultPairingExchangeMaxRequests is the per-IP request cap per sliding window.
	DefaultPairingExchangeMaxRequests = 5
	// DefaultPairingExchangeWindow is the sliding window duration for pairing exchange rate limiting.
	DefaultPairingExchangeWindow = 60 * time.Second
	// DefaultMaxTrackedClients bounds memory used by the per-IP rate-limiter LRU table.
	DefaultMaxTrackedClients = 4096
)

type rateLimitEntry struct {
	key        string
	timestamps []time.Time
}

// PairingExchangeRateLimiter enforces a concurrency-safe, bounded-LRU sliding
// window rate limit per real client IP to prevent pairing-code brute forcing.
type PairingExchangeRateLimiter struct {
	maxRequests int
	window      time.Duration
	maxClients  int
	nowFunc     func() time.Time

	mu      sync.Mutex
	order   *list.List
	buckets map[string]*list.Element
}

// NewPairingExchangeRateLimiter creates a rate limiter with sensible defaults
// when zero values are supplied.
func NewPairingExchangeRateLimiter(maxRequests int, window time.Duration, maxClients int, nowFunc func() time.Time) *PairingExchangeRateLimiter {
	if maxRequests <= 0 {
		maxRequests = DefaultPairingExchangeMaxRequests
	}
	if window <= 0 {
		window = DefaultPairingExchangeWindow
	}
	if maxClients <= 0 {
		maxClients = DefaultMaxTrackedClients
	}
	if nowFunc == nil {
		nowFunc = time.Now
	}
	return &PairingExchangeRateLimiter{
		maxRequests: maxRequests,
		window:      window,
		maxClients:  maxClients,
		nowFunc:     nowFunc,
		order:       list.New(),
		buckets:     make(map[string]*list.Element),
	}
}

// CheckAndRecord records a pairing exchange attempt for clientIP and returns
// errno.RateLimited (HTTP 429) with retry_after_ms when the window is exhausted.
func (l *PairingExchangeRateLimiter) CheckAndRecord(clientIP string) error {
	key := strings.TrimSpace(clientIP)
	if key == "" {
		key = "unknown"
	}
	now := l.nowFunc()
	cutoff := now.Add(-l.window)

	l.mu.Lock()
	defer l.mu.Unlock()

	elem, exists := l.buckets[key]
	var entry *rateLimitEntry
	if !exists {
		for len(l.buckets) >= l.maxClients {
			oldest := l.order.Front()
			if oldest == nil {
				break
			}
			oldEntry := oldest.Value.(*rateLimitEntry)
			delete(l.buckets, oldEntry.key)
			l.order.Remove(oldest)
		}
		entry = &rateLimitEntry{key: key}
		elem = l.order.PushBack(entry)
		l.buckets[key] = elem
	} else {
		l.order.MoveToBack(elem)
		entry = elem.Value.(*rateLimitEntry)
		entry.timestamps = pruneTimestamps(entry.timestamps, cutoff)
	}

	if len(entry.timestamps) >= l.maxRequests {
		retryAfter := l.window - now.Sub(entry.timestamps[0])
		if retryAfter < 0 {
			retryAfter = 0
		}
		retryMS := retryAfter.Milliseconds() + 1
		return errno.RateLimited.
			WithMessage("Too many pairing exchange attempts from this IP; retry later.").
			WithDetails(map[string]string{"retry_after_ms": strconv.FormatInt(retryMS, 10)})
	}
	entry.timestamps = append(entry.timestamps, now)
	return nil
}

// Clear resets all tracked client rate-limit buckets.
func (l *PairingExchangeRateLimiter) Clear() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.order.Init()
	clear(l.buckets)
}

func pruneTimestamps(ts []time.Time, cutoff time.Time) []time.Time {
	idx := 0
	for idx < len(ts) && !ts[idx].After(cutoff) {
		idx++
	}
	if idx == 0 {
		return ts
	}
	remaining := make([]time.Time, len(ts)-idx)
	copy(remaining, ts[idx:])
	return remaining
}

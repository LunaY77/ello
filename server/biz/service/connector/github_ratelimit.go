package connector

import (
	"container/list"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultLowRemainingThreshold = 50
	defaultSecondaryLimitBackoff = 60 * time.Second
	defaultETagMaxEntries        = 512
	defaultETagMaxTotalBytes     = 16 * 1024 * 1024
	defaultETagMaxEntryBytes     = 2 * 1024 * 1024
)

type rateBucketKey struct {
	host    string
	account string
}

type rateBucket struct {
	host       string
	account    string
	limit      int
	remaining  int
	used       int
	resetAt    *time.Time
	retryUntil *time.Time
}

// GitHubRateLimitTracker tracks primary and secondary GitHub REST rate limits
// isolated per (host, account).
type GitHubRateLimitTracker struct {
	lowThreshold int
	clock        func() time.Time

	mu      sync.Mutex
	buckets map[rateBucketKey]*rateBucket
}

// NewGitHubRateLimitTracker constructs a per-(host, account) rate-limit tracker.
func NewGitHubRateLimitTracker(lowThreshold int, clock func() time.Time) *GitHubRateLimitTracker {
	if lowThreshold < 1 {
		lowThreshold = defaultLowRemainingThreshold
	}
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &GitHubRateLimitTracker{
		lowThreshold: lowThreshold,
		clock:        clock,
		buckets:      make(map[rateBucketKey]*rateBucket),
	}
}

func (t *GitHubRateLimitTracker) bucketLocked(host, account string) *rateBucket {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" {
		h = "github.com"
	}
	a := strings.TrimSpace(account)
	if a == "" {
		a = "default"
	}
	key := rateBucketKey{host: h, account: a}
	b, ok := t.buckets[key]
	if !ok {
		b = &rateBucket{host: h, account: a, limit: 5000, remaining: 5000}
		t.buckets[key] = b
	}
	return b
}

// UpdateFromHeaders updates rate-limit watermarks and circuit-breaker windows
// from GitHub REST HTTP response headers.
func (t *GitHubRateLimitTracker) UpdateFromHeaders(host, account string, headers http.Header, statusCode int) RateLimitSnapshot {
	t.mu.Lock()
	defer t.mu.Unlock()

	b := t.bucketLocked(host, account)
	limit, hasLimit := parseIntHeader(headers, "X-RateLimit-Limit")
	remaining, hasRemaining := parseIntHeader(headers, "X-RateLimit-Remaining")
	used, hasUsed := parseIntHeader(headers, "X-RateLimit-Used")
	resetEpoch, hasReset := parseIntHeader(headers, "X-RateLimit-Reset")
	retryAfter, hasRetry := parseIntHeader(headers, "Retry-After")

	if hasLimit && limit >= 0 {
		b.limit = limit
	}
	if hasRemaining && remaining >= 0 {
		b.remaining = remaining
	}
	if hasUsed && used >= 0 {
		b.used = used
	} else if hasLimit && hasRemaining {
		b.used = max(0, limit-remaining)
	}
	if hasReset && resetEpoch > 0 {
		ts := time.Unix(int64(resetEpoch), 0).UTC()
		b.resetAt = &ts
	}

	now := t.clock()
	if statusCode == http.StatusForbidden || statusCode == http.StatusTooManyRequests {
		if hasRetry && retryAfter > 0 {
			until := now.Add(time.Duration(retryAfter) * time.Second)
			b.retryUntil = &until
		} else if b.remaining == 0 && b.resetAt != nil && b.resetAt.After(now) {
			until := *b.resetAt
			b.retryUntil = &until
		} else if statusCode == http.StatusTooManyRequests {
			until := now.Add(defaultSecondaryLimitBackoff)
			b.retryUntil = &until
		}
	} else if b.retryUntil != nil && !now.Before(*b.retryUntil) {
		b.retryUntil = nil
	}
	return t.snapshotLocked(b, now)
}

// UpdateFromRateLimitPayload updates watermarks from GET /rate_limit JSON.
func (t *GitHubRateLimitTracker) UpdateFromRateLimitPayload(host, account string, body []byte) RateLimitSnapshot {
	var parsed struct {
		Resources struct {
			Core *struct {
				Limit     int   `json:"limit"`
				Remaining int   `json:"remaining"`
				Used      int   `json:"used"`
				Reset     int64 `json:"reset"`
			} `json:"core"`
		} `json:"resources"`
		Rate *struct {
			Limit     int   `json:"limit"`
			Remaining int   `json:"remaining"`
			Used      int   `json:"used"`
			Reset     int64 `json:"reset"`
		} `json:"rate"`
	}
	_ = json.Unmarshal(body, &parsed)

	t.mu.Lock()
	defer t.mu.Unlock()
	b := t.bucketLocked(host, account)
	core := parsed.Resources.Core
	if core == nil {
		core = parsed.Rate
	}
	if core != nil {
		if core.Limit >= 0 {
			b.limit = core.Limit
		}
		if core.Remaining >= 0 {
			b.remaining = core.Remaining
		}
		if core.Used >= 0 {
			b.used = core.Used
		}
		if core.Reset > 0 {
			ts := time.Unix(core.Reset, 0).UTC()
			b.resetAt = &ts
		}
	}
	return t.snapshotLocked(b, t.clock())
}

// Snapshot returns an immutable rate-limit snapshot for (host, account).
func (t *GitHubRateLimitTracker) Snapshot(host, account string) RateLimitSnapshot {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.snapshotLocked(t.bucketLocked(host, account), t.clock())
}

// RetryAfter returns the active circuit-breaker backoff duration, or 0 if closed.
func (t *GitHubRateLimitTracker) RetryAfter(host, account string) time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	b := t.bucketLocked(host, account)
	if b.retryUntil == nil {
		return 0
	}
	delta := b.retryUntil.Sub(t.clock())
	if delta <= 0 {
		b.retryUntil = nil
		return 0
	}
	return delta
}

func (t *GitHubRateLimitTracker) snapshotLocked(b *rateBucket, now time.Time) RateLimitSnapshot {
	if b.retryUntil != nil && !now.Before(*b.retryUntil) {
		b.retryUntil = nil
	}
	var resetISO, retryISO *string
	if b.resetAt != nil {
		s := b.resetAt.UTC().Format(time.RFC3339)
		resetISO = &s
	}
	if b.retryUntil != nil {
		s := b.retryUntil.UTC().Format(time.RFC3339)
		retryISO = &s
	}
	return RateLimitSnapshot{
		Host:            b.host,
		Account:         b.account,
		Limit:           b.limit,
		Remaining:       b.remaining,
		Used:            b.used,
		ResetAt:         resetISO,
		RetryAfterUntil: retryISO,
		Degraded:        b.remaining < t.lowThreshold || b.retryUntil != nil,
	}
}

func parseIntHeader(h http.Header, key string) (int, bool) {
	raw := strings.TrimSpace(h.Get(key))
	if raw == "" {
		return 0, false
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return 0, false
	}
	return v, true
}

type etagCacheEntry struct {
	key      string
	etag     string
	rawBytes []byte
}

// BoundedETagCache stores conditional-GET response bodies under strict entry
// count, per-entry byte size, and total byte capacity bounds.
type BoundedETagCache struct {
	maxEntries    int
	maxTotalBytes int
	maxEntryBytes int

	mu         sync.Mutex
	totalBytes int
	order      *list.List
	entries    map[string]*list.Element
}

// NewBoundedETagCache constructs a BoundedETagCache with safe default caps.
func NewBoundedETagCache(maxEntries, maxTotalBytes, maxEntryBytes int) *BoundedETagCache {
	if maxEntries < 1 {
		maxEntries = defaultETagMaxEntries
	}
	if maxTotalBytes < 1024 {
		maxTotalBytes = defaultETagMaxTotalBytes
	}
	if maxEntryBytes < 256 {
		maxEntryBytes = defaultETagMaxEntryBytes
	}
	return &BoundedETagCache{
		maxEntries:    maxEntries,
		maxTotalBytes: maxTotalBytes,
		maxEntryBytes: maxEntryBytes,
		order:         list.New(),
		entries:       make(map[string]*list.Element),
	}
}

// Get retrieves a cached ETag entry and promotes it in LRU order.
func (c *BoundedETagCache) Get(key string) (etag string, body []byte, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, exists := c.entries[key]
	if !exists {
		return "", nil, false
	}
	c.order.MoveToFront(elem)
	entry := elem.Value.(*etagCacheEntry)
	copied := append([]byte(nil), entry.rawBytes...)
	return entry.etag, copied, true
}

// Put stores etag and rawBytes if within maxEntryBytes, evicting LRU entries as needed.
func (c *BoundedETagCache) Put(key, etag string, rawBytes []byte) bool {
	size := len(rawBytes)
	if size > c.maxEntryBytes {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if existing, ok := c.entries[key]; ok {
		old := existing.Value.(*etagCacheEntry)
		c.totalBytes -= len(old.rawBytes)
		c.order.Remove(existing)
		delete(c.entries, key)
	}
	for c.order.Len() > 0 && (c.order.Len() >= c.maxEntries || c.totalBytes+size > c.maxTotalBytes) {
		tail := c.order.Back()
		if tail == nil {
			break
		}
		evicted := tail.Value.(*etagCacheEntry)
		c.totalBytes -= len(evicted.rawBytes)
		c.order.Remove(tail)
		delete(c.entries, evicted.key)
	}
	entry := &etagCacheEntry{
		key:      key,
		etag:     etag,
		rawBytes: append([]byte(nil), rawBytes...),
	}
	c.entries[key] = c.order.PushFront(entry)
	c.totalBytes += size
	return true
}

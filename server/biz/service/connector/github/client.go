package github

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	lru "github.com/hashicorp/golang-lru/v2"

	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/netguard"
)

const (
	defaultGitHubHTTPTimeout     = 15 * time.Second
	maxGitHubResponseBytes       = 4 * 1024 * 1024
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

// RateLimitTracker tracks primary and secondary GitHub REST rate limits
// isolated per (host, account).
type RateLimitTracker struct {
	lowThreshold int
	clock        func() time.Time

	mu      sync.Mutex
	buckets map[rateBucketKey]*rateBucket
}

// NewGitHubRateLimitTracker constructs a per-(host, account) rate-limit tracker.
func NewGitHubRateLimitTracker(lowThreshold int, clock func() time.Time) *RateLimitTracker {
	if lowThreshold < 1 {
		lowThreshold = defaultLowRemainingThreshold
	}
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &RateLimitTracker{
		lowThreshold: lowThreshold,
		clock:        clock,
		buckets:      make(map[rateBucketKey]*rateBucket),
	}
}

func (t *RateLimitTracker) bucketLocked(host, account string) *rateBucket {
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
func (t *RateLimitTracker) UpdateFromHeaders(host, account string, headers http.Header, statusCode int) RateLimitSnapshot {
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
func (t *RateLimitTracker) UpdateFromRateLimitPayload(host, account string, body []byte) RateLimitSnapshot {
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
	if err := json.Unmarshal(body, &parsed); err != nil {
		slog.Warn("github rate_limit payload decode failed", "host", host, "account", account, "err", err)
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	b := t.bucketLocked(host, account)
	coreBucket := parsed.Resources.Core
	if coreBucket == nil {
		coreBucket = parsed.Rate
	}
	if coreBucket != nil {
		if coreBucket.Limit >= 0 {
			b.limit = coreBucket.Limit
		}
		if coreBucket.Remaining >= 0 {
			b.remaining = coreBucket.Remaining
		}
		if coreBucket.Used >= 0 {
			b.used = coreBucket.Used
		}
		if coreBucket.Reset > 0 {
			ts := time.Unix(coreBucket.Reset, 0).UTC()
			b.resetAt = &ts
		}
	}
	return t.snapshotLocked(b, t.clock())
}

// Snapshot returns an immutable rate-limit snapshot for (host, account).
func (t *RateLimitTracker) Snapshot(host, account string) RateLimitSnapshot {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.snapshotLocked(t.bucketLocked(host, account), t.clock())
}

// RetryAfter returns the active circuit-breaker backoff duration, or 0 if closed.
func (t *RateLimitTracker) RetryAfter(host, account string) time.Duration {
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

func (t *RateLimitTracker) snapshotLocked(b *rateBucket, now time.Time) RateLimitSnapshot {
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
	etag        string
	rawBytes    []byte
	hasNextPage bool
}

// BoundedETagCache stores conditional-GET response bodies under strict entry
// count, per-entry byte size, and total byte capacity bounds using golang-lru/v2.
//
// Concurrency invariant: c.mu serializes access to both c.cache and c.totalBytes,
// because onEvict updates c.totalBytes synchronously inside Remove/RemoveOldest/Add.
type BoundedETagCache struct {
	maxTotalBytes int
	maxEntryBytes int

	mu         sync.Mutex
	totalBytes int
	cache      *lru.Cache[string, etagCacheEntry]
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
	c := &BoundedETagCache{
		maxTotalBytes: maxTotalBytes,
		maxEntryBytes: maxEntryBytes,
	}
	cache, err := lru.NewWithEvict(maxEntries, func(_ string, val etagCacheEntry) {
		c.totalBytes -= len(val.rawBytes)
	})
	if err != nil {
		// maxEntries is clamped >= 1 above, so NewWithEvict cannot fail.
		panic(err)
	}
	c.cache = cache
	return c
}

// Get retrieves a cached ETag entry and promotes it in LRU order.
func (c *BoundedETagCache) Get(key string) (etag string, body []byte, ok bool) {
	etag, body, _, ok = c.getWithMeta(key)
	return etag, body, ok
}

func (c *BoundedETagCache) getWithMeta(key string) (etag string, body []byte, hasNextPage, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, exists := c.cache.Get(key)
	if !exists {
		return "", nil, false, false
	}
	return entry.etag, append([]byte(nil), entry.rawBytes...), entry.hasNextPage, true
}

// Put stores etag and rawBytes if within maxEntryBytes, evicting LRU entries as needed.
func (c *BoundedETagCache) Put(key, etag string, rawBytes []byte) bool {
	return c.putWithMeta(key, etag, rawBytes, false)
}

func (c *BoundedETagCache) putWithMeta(key, etag string, rawBytes []byte, hasNextPage bool) bool {
	size := len(rawBytes)
	if size > c.maxEntryBytes || size > c.maxTotalBytes {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	// Remove any existing value first so onEvict accurately subtracts its bytes
	// (golang-lru Add on an existing key overwrites without firing onEvict).
	c.cache.Remove(key)
	for c.cache.Len() > 0 && c.totalBytes+size > c.maxTotalBytes {
		c.cache.RemoveOldest()
	}
	c.cache.Add(key, etagCacheEntry{
		etag:        etag,
		rawBytes:    append([]byte(nil), rawBytes...),
		hasNextPage: hasNextPage,
	})
	c.totalBytes += size
	return true
}

// RevalidatedResponse holds the result of a conditional GitHub REST GET call.
type RevalidatedResponse struct {
	StatusCode  int
	Body        json.RawMessage
	ETag        *string
	NotModified bool
	HasNextPage bool
	Spend       int
	RateLimit   RateLimitSnapshot
}

// HTTPClient performs conditional ETag-cached GitHub REST API requests
// guarded by AssertGitHubHTTPOperationAllowedWithBody and RateLimitTracker.
type HTTPClient struct {
	httpClient *http.Client
	rateLimits *RateLimitTracker
	cache      *BoundedETagCache
	apiBaseFn  func(host string) (string, error)
}

// newNoRedirectHTTPClient builds an SSRF- and redirect-hardened GitHub API
// client. Production callers pass base == nil (or *http.Transport), both of
// which are strictly hardened via netguard.WrapRoundTripperWithPolicy with
// AllowLoopback disabled. PreserveCustomRoundTripper is retained solely so
// offline unit-test RoundTripper doubles can intercept synthetic GitHub URLs
// without live DNS lookups; never pass an untrusted custom RoundTripper here.
func newNoRedirectHTTPClient(base *http.Client, timeout time.Duration) *http.Client {
	return netguard.NewHTTPClient(netguard.HTTPClientOptions{
		Base:                       base,
		Policy:                     netguard.DialPolicy{AllowLoopback: base != nil, AllowPrivate: true},
		Timeout:                    timeout,
		PreserveCustomRoundTripper: true,
	})
}

// NewGitHubHTTPClient constructs a HTTPClient with optional custom transport.
// Redirects are always disabled to prevent SSRF and Authorization header leakage.
func NewGitHubHTTPClient(httpClient *http.Client, rateLimits *RateLimitTracker, cache *BoundedETagCache) *HTTPClient {
	safeClient := newNoRedirectHTTPClient(httpClient, defaultGitHubHTTPTimeout)
	if rateLimits == nil {
		rateLimits = NewGitHubRateLimitTracker(defaultLowRemainingThreshold, nil)
	}
	if cache == nil {
		cache = NewBoundedETagCache(defaultETagMaxEntries, defaultETagMaxTotalBytes, defaultETagMaxEntryBytes)
	}
	return &HTTPClient{
		httpClient: safeClient,
		rateLimits: rateLimits,
		cache:      cache,
		apiBaseFn:  BuildGitHubAPIBaseURL,
	}
}

// RateLimits exposes the rate-limit tracker.
func (c *HTTPClient) RateLimits() *RateLimitTracker { return c.rateLimits }

// Cache exposes the bounded ETag cache.
func (c *HTTPClient) Cache() *BoundedETagCache { return c.cache }

// GetJSON executes a conditional GET with If-None-Match; HTTP 304 replays cached
// JSON with NotModified=true and Spend=0.
func (c *HTTPClient) GetJSON(
	ctx context.Context,
	host, account, token, endpoint string,
	bypassCache bool,
) (RevalidatedResponse, error) {
	normEndpoint, err := prepareSafeEndpoint(http.MethodGet, endpoint, false, nil)
	if err != nil {
		return RevalidatedResponse{}, err
	}
	if retry := c.rateLimits.RetryAfter(host, account); retry > 0 {
		return RevalidatedResponse{}, rateLimitedErr(host, account, retry)
	}
	apiBase, err := c.apiBaseFn(host)
	if err != nil {
		return RevalidatedResponse{}, err
	}

	cacheKey := fmt.Sprintf("%s:%s:%s", strings.ToLower(strings.TrimSpace(host)), strings.TrimSpace(account), normEndpoint)
	var cachedETag string
	var cachedBody []byte
	var cachedHasNext bool
	var hasCached bool
	if !bypassCache {
		cachedETag, cachedBody, cachedHasNext, hasCached = c.cache.getWithMeta(cacheKey)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiBase+normEndpoint, http.NoBody)
	if err != nil {
		return RevalidatedResponse{}, err
	}
	applyGitHubHeaders(req, token, cachedETag)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return RevalidatedResponse{}, errno.ServiceUnavailable.WithMessage("GitHub API request failed.").WithCause(err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotModified && hasCached {
		etagCopy := cachedETag
		hasNext := cachedHasNext
		if link := strings.TrimSpace(resp.Header.Get("Link")); link != "" {
			hasNext = parseGitHubLinkHasNext(link)
		}
		return RevalidatedResponse{
			StatusCode:  http.StatusNotModified,
			Body:        json.RawMessage(cachedBody),
			ETag:        &etagCopy,
			NotModified: true,
			HasNextPage: hasNext,
			Spend:       0,
			RateLimit:   c.rateLimits.Snapshot(host, account),
		}, nil
	}

	snap := c.rateLimits.UpdateFromHeaders(host, account, resp.Header, resp.StatusCode)
	if resp.StatusCode == http.StatusUnauthorized {
		return RevalidatedResponse{}, errno.ConnectorAuthError.
			WithMessage(fmt.Sprintf("GitHub API rejected credentials on %s (HTTP 401).", host)).
			WithDetails(map[string]string{"host": host, "endpoint": normEndpoint})
	}
	if isRateLimitedResponse(resp.StatusCode, resp.Header, snap) {
		return RevalidatedResponse{}, rateLimitedErr(host, account, c.rateLimits.RetryAfter(host, account))
	}
	if resp.StatusCode == http.StatusNotFound {
		return RevalidatedResponse{}, errno.NotFound.
			WithMessage(fmt.Sprintf("GitHub resource %s was not found.", normEndpoint))
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return RevalidatedResponse{}, errno.ServiceUnavailable.
			WithMessage(fmt.Sprintf("GitHub API returned disallowed HTTP %d redirect for %s.", resp.StatusCode, normEndpoint))
	}
	if resp.StatusCode >= 400 {
		return RevalidatedResponse{}, errno.ServiceUnavailable.
			WithMessage(fmt.Sprintf("GitHub API returned HTTP %d for %s.", resp.StatusCode, normEndpoint))
	}

	rawBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxGitHubResponseBytes))
	if err != nil {
		return RevalidatedResponse{}, err
	}
	hasNext := parseGitHubLinkHasNext(resp.Header.Get("Link"))
	var etagPtr *string
	if etag := strings.TrimSpace(resp.Header.Get("ETag")); etag != "" {
		etagCopy := etag
		etagPtr = &etagCopy
		c.cache.putWithMeta(cacheKey, etag, rawBytes, hasNext)
	}
	return RevalidatedResponse{
		StatusCode:  resp.StatusCode,
		Body:        json.RawMessage(rawBytes),
		ETag:        etagPtr,
		NotModified: false,
		HasNextPage: hasNext,
		Spend:       1,
		RateLimit:   snap,
	}, nil
}

func parseGitHubLinkHasNext(header string) bool {
	if strings.TrimSpace(header) == "" {
		return false
	}
	for _, part := range strings.Split(header, ",") {
		lower := strings.ToLower(strings.TrimSpace(part))
		if strings.Contains(lower, `rel="next"`) || strings.Contains(lower, `rel='next'`) {
			return true
		}
	}
	return false
}

// FetchRateLimit calls the zero-cost GET /rate_limit endpoint and refreshes watermarks.
func (c *HTTPClient) FetchRateLimit(ctx context.Context, host, account, token string) (RateLimitSnapshot, error) {
	apiBase, err := c.apiBaseFn(host)
	if err != nil {
		return RateLimitSnapshot{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiBase+"/rate_limit", http.NoBody)
	if err != nil {
		return RateLimitSnapshot{}, err
	}
	applyGitHubHeaders(req, token, "")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return RateLimitSnapshot{}, errno.ServiceUnavailable.WithMessage("GitHub rate_limit request failed.").WithCause(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusUnauthorized {
		return RateLimitSnapshot{}, errno.ConnectorAuthError.WithMessage(fmt.Sprintf("GitHub API rejected credentials on %s (HTTP 401).", host))
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		_ = c.rateLimits.UpdateFromHeaders(host, account, resp.Header, resp.StatusCode)
		return RateLimitSnapshot{}, rateLimitedErr(host, account, c.rateLimits.RetryAfter(host, account))
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return RateLimitSnapshot{}, errno.ServiceUnavailable.
			WithMessage(fmt.Sprintf("GitHub rate_limit returned disallowed HTTP %d redirect.", resp.StatusCode))
	}
	if resp.StatusCode >= 400 {
		return RateLimitSnapshot{}, errno.ServiceUnavailable.WithMessage(fmt.Sprintf("GitHub rate_limit returned HTTP %d.", resp.StatusCode))
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxGitHubResponseBytes))
	if err != nil {
		return RateLimitSnapshot{}, err
	}
	return c.rateLimits.UpdateFromRateLimitPayload(host, account, raw), nil
}

// MutateJSON executes a guarded non-GET GitHub REST/GraphQL request after
// checking the per-(host, account) rate-limit circuit breaker and
// AssertGitHubHTTPOperationAllowedWithBody (including recursive detection of
// force=true payloads on git ref updates and GraphQL mutation blocking).
func (c *HTTPClient) MutateJSON(
	ctx context.Context,
	method, host, account, token, endpoint string,
	payload json.RawMessage,
) (json.RawMessage, error) {
	upper := strings.ToUpper(strings.TrimSpace(method))
	trimmedPayload := bytes.TrimSpace(payload)
	isForce, err := payloadHasForceTrue(trimmedPayload)
	if err != nil {
		return nil, errno.ValidationError.WithMessage("GitHub mutation payload must be valid JSON.").WithCause(err)
	}
	normEndpoint, err := prepareSafeEndpoint(upper, endpoint, isForce, trimmedPayload)
	if err != nil {
		return nil, err
	}
	if retry := c.rateLimits.RetryAfter(host, account); retry > 0 {
		return nil, rateLimitedErr(host, account, retry)
	}
	apiBase, err := c.apiBaseFn(host)
	if err != nil {
		return nil, err
	}
	var bodyReader io.Reader = http.NoBody
	if len(trimmedPayload) > 0 {
		bodyReader = bytes.NewReader(trimmedPayload)
	}
	req, err := http.NewRequestWithContext(ctx, upper, apiBase+normEndpoint, bodyReader)
	if err != nil {
		return nil, err
	}
	applyGitHubHeaders(req, token, "")
	if len(trimmedPayload) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, errno.ServiceUnavailable.WithMessage("GitHub API mutation failed.").WithCause(err)
	}
	defer func() { _ = resp.Body.Close() }()
	snap := c.rateLimits.UpdateFromHeaders(host, account, resp.Header, resp.StatusCode)
	if err := checkMutateStatus(host, account, resp, snap, c.rateLimits); err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxGitHubResponseBytes))
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return json.RawMessage("{}"), nil
	}
	return json.RawMessage(raw), nil
}

func checkMutateStatus(host, account string, resp *http.Response, snap RateLimitSnapshot, rl *RateLimitTracker) error {
	if resp.StatusCode == http.StatusUnauthorized {
		return errno.ConnectorAuthError.WithMessage(fmt.Sprintf("GitHub API rejected credentials on %s (HTTP 401).", host))
	}
	if isRateLimitedResponse(resp.StatusCode, resp.Header, snap) {
		return rateLimitedErr(host, account, rl.RetryAfter(host, account))
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return errno.ServiceUnavailable.WithMessage(fmt.Sprintf("GitHub API returned disallowed HTTP %d redirect.", resp.StatusCode))
	}
	if resp.StatusCode >= 400 {
		return errno.ServiceUnavailable.WithMessage(fmt.Sprintf("GitHub API returned HTTP %d.", resp.StatusCode))
	}
	return nil
}

func prepareSafeEndpoint(method, endpoint string, isForce bool, body []byte) (string, error) {
	if err := AssertGitHubHTTPOperationAllowedWithBody(method, endpoint, isForce, body); err != nil {
		return "", err
	}
	base, queryStr, hasQuery := strings.Cut(strings.TrimSpace(endpoint), "?")
	normPath, err := NormalizeGitHubHTTPPath(base)
	if err != nil {
		return "", err
	}
	if hasQuery && queryStr != "" {
		return normPath + "?" + queryStr, nil
	}
	return normPath, nil
}

func payloadHasForceTrue(raw []byte) (bool, error) {
	if len(raw) == 0 {
		return false, nil
	}
	if !json.Valid(raw) {
		return false, fmt.Errorf("invalid JSON payload")
	}
	return scanJSONForceTrue(raw, 0)
}

func scanJSONForceTrue(raw []byte, depth int) (bool, error) {
	if depth > 16 {
		return false, nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return false, nil
	}
	switch trimmed[0] {
	case '{':
		return scanJSONObjectForceTrue(trimmed, depth)
	case '[':
		return scanJSONArrayForceTrue(trimmed, depth)
	default:
		return false, nil
	}
}

func scanJSONObjectForceTrue(raw []byte, depth int) (bool, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return false, err
	}
	for k, v := range obj {
		if strings.EqualFold(strings.TrimSpace(k), "force") && isJSONTrue(v) {
			return true, nil
		}
		if nested, err := scanJSONForceTrue(v, depth+1); err != nil || nested {
			return nested, err
		}
	}
	return false, nil
}

func scanJSONArrayForceTrue(raw []byte, depth int) (bool, error) {
	var arr []json.RawMessage
	if err := json.Unmarshal(raw, &arr); err != nil {
		return false, err
	}
	for _, elem := range arr {
		if nested, err := scanJSONForceTrue(elem, depth+1); err != nil || nested {
			return nested, err
		}
	}
	return false, nil
}

func isJSONTrue(v json.RawMessage) bool {
	var b bool
	return json.Unmarshal(v, &b) == nil && b
}

func applyGitHubHeaders(req *http.Request, token, etag string) {
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "Ello-GitHub-Connector/1.0")
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
}

func isRateLimitedResponse(status int, headers http.Header, snap RateLimitSnapshot) bool {
	if status == http.StatusTooManyRequests {
		return true
	}
	if status == http.StatusForbidden {
		return snap.Remaining == 0 || strings.TrimSpace(headers.Get("Retry-After")) != ""
	}
	return false
}

func rateLimitedErr(host, account string, retry time.Duration) error {
	details := map[string]string{
		"provider": "github",
		"host":     host,
		"account":  account,
	}
	err := errno.UpstreamRateLimited.
		WithMessage(fmt.Sprintf("GitHub API rate limit exceeded on %s (%s).", host, account)).
		WithDetails(details).
		WithDiagnosis(errno.CategoryUpstream, errno.StageConnectorIO, "github_rate_limited")
	if retry > 0 {
		err = err.WithRetryAfterDuration(retry)
	}
	return err
}

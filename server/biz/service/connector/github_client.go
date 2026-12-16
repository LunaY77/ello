package connector

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	defaultGitHubHTTPTimeout = 15 * time.Second
	maxGitHubResponseBytes   = 4 * 1024 * 1024
)

// RevalidatedResponse holds the result of a conditional GitHub REST GET call.
type RevalidatedResponse struct {
	StatusCode  int
	Body        json.RawMessage
	ETag        *string
	NotModified bool
	Spend       int
	RateLimit   RateLimitSnapshot
}

// GitHubHTTPClient performs conditional ETag-cached GitHub REST API requests
// guarded by AssertGitHubHTTPOperationAllowed and GitHubRateLimitTracker.
type GitHubHTTPClient struct {
	httpClient *http.Client
	rateLimits *GitHubRateLimitTracker
	cache      *BoundedETagCache
	apiBaseFn  func(host string) (string, error)
}

func newNoRedirectHTTPClient(base *http.Client, timeout time.Duration) *http.Client {
	if base == nil {
		return &http.Client{
			Timeout: timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	cloned := *base
	if cloned.Timeout <= 0 {
		cloned.Timeout = timeout
	}
	cloned.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &cloned
}

// NewGitHubHTTPClient constructs a GitHubHTTPClient with optional custom transport.
// Redirects are always disabled to prevent SSRF and Authorization header leakage.
func NewGitHubHTTPClient(httpClient *http.Client, rateLimits *GitHubRateLimitTracker, cache *BoundedETagCache) *GitHubHTTPClient {
	safeClient := newNoRedirectHTTPClient(httpClient, defaultGitHubHTTPTimeout)
	if rateLimits == nil {
		rateLimits = NewGitHubRateLimitTracker(defaultLowRemainingThreshold, nil)
	}
	if cache == nil {
		cache = NewBoundedETagCache(defaultETagMaxEntries, defaultETagMaxTotalBytes, defaultETagMaxEntryBytes)
	}
	return &GitHubHTTPClient{
		httpClient: safeClient,
		rateLimits: rateLimits,
		cache:      cache,
		apiBaseFn:  BuildGitHubAPIBaseURL,
	}
}

// RateLimits exposes the rate-limit tracker.
func (c *GitHubHTTPClient) RateLimits() *GitHubRateLimitTracker { return c.rateLimits }

// Cache exposes the bounded ETag cache.
func (c *GitHubHTTPClient) Cache() *BoundedETagCache { return c.cache }

// GetJSON executes a conditional GET with If-None-Match; HTTP 304 replays cached
// JSON with NotModified=true and Spend=0.
func (c *GitHubHTTPClient) GetJSON(
	ctx context.Context,
	host, account, token, endpoint string,
	bypassCache bool,
) (RevalidatedResponse, error) {
	normEndpoint, err := prepareSafeEndpoint(http.MethodGet, endpoint)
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
	var hasCached bool
	if !bypassCache {
		cachedETag, cachedBody, hasCached = c.cache.Get(cacheKey)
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
		return RevalidatedResponse{
			StatusCode:  http.StatusNotModified,
			Body:        json.RawMessage(cachedBody),
			ETag:        &etagCopy,
			NotModified: true,
			Spend:       0,
			RateLimit:   c.rateLimits.Snapshot(host, account),
		}, nil
	}

	snap := c.rateLimits.UpdateFromHeaders(host, account, resp.Header, resp.StatusCode)
	if resp.StatusCode == http.StatusUnauthorized {
		return RevalidatedResponse{}, errno.GitHubAuthError.
			WithMessage(fmt.Sprintf("GitHub API rejected credentials on %s (HTTP 401).", host)).
			WithDetails(map[string]string{"host": host, "endpoint": normEndpoint})
	}
	if isRateLimitedResponse(resp.StatusCode, resp.Header, snap) {
		return RevalidatedResponse{}, rateLimitedErr(host, account, c.rateLimits.RetryAfter(host, account))
	}
	if resp.StatusCode == http.StatusNotFound {
		return RevalidatedResponse{}, errno.ResourceNotFound.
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
	var etagPtr *string
	if etag := strings.TrimSpace(resp.Header.Get("ETag")); etag != "" {
		etagCopy := etag
		etagPtr = &etagCopy
		c.cache.Put(cacheKey, etag, rawBytes)
	}
	return RevalidatedResponse{
		StatusCode:  resp.StatusCode,
		Body:        json.RawMessage(rawBytes),
		ETag:        etagPtr,
		NotModified: false,
		Spend:       1,
		RateLimit:   snap,
	}, nil
}

// FetchRateLimit calls the zero-cost GET /rate_limit endpoint and refreshes watermarks.
func (c *GitHubHTTPClient) FetchRateLimit(ctx context.Context, host, account, token string) (RateLimitSnapshot, error) {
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
		return RateLimitSnapshot{}, errno.GitHubAuthError.WithMessage(fmt.Sprintf("GitHub API rejected credentials on %s (HTTP 401).", host))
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

// MutateJSON executes a guarded non-GET GitHub REST request after checking the
// per-(host, account) rate-limit circuit breaker and AssertGitHubHTTPOperationAllowed
// (including recursive detection of force=true payloads on git ref updates).
func (c *GitHubHTTPClient) MutateJSON(
	ctx context.Context,
	method, host, account, token, endpoint string,
	payload json.RawMessage,
) (json.RawMessage, error) {
	upper := strings.ToUpper(strings.TrimSpace(method))
	trimmedPayload := bytes.TrimSpace(payload)
	isForce, err := payloadHasForceTrue(trimmedPayload)
	if err != nil {
		return nil, errno.GitHubValidationError.WithMessage("GitHub mutation payload must be valid JSON.").WithCause(err)
	}
	normEndpoint, err := prepareSafeEndpointWithForce(upper, endpoint, isForce)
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

func checkMutateStatus(host, account string, resp *http.Response, snap RateLimitSnapshot, rl *GitHubRateLimitTracker) error {
	if resp.StatusCode == http.StatusUnauthorized {
		return errno.GitHubAuthError.WithMessage(fmt.Sprintf("GitHub API rejected credentials on %s (HTTP 401).", host))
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

func prepareSafeEndpoint(method, endpoint string) (string, error) {
	return prepareSafeEndpointWithForce(method, endpoint, false)
}

func prepareSafeEndpointWithForce(method, endpoint string, isForce bool) (string, error) {
	if err := AssertGitHubHTTPOperationAllowed(method, endpoint, isForce); err != nil {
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
	details := map[string]string{"host": host, "account": account}
	if retry > 0 {
		secs := int64((retry + time.Second - 1) / time.Second)
		if secs < 1 {
			secs = 1
		}
		details["retry_after_seconds"] = strconv.FormatInt(secs, 10)
	}
	return errno.GitHubRateLimited.
		WithMessage(fmt.Sprintf("GitHub API rate limit exceeded on %s (%s).", host, account)).
		WithDetails(details)
}

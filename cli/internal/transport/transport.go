// Package transport provides a stdlib HTTP/UDS client with strict host safety
// and untrusted-input guards to prevent credential leakage and request smuggling.
package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// DefaultTimeout is applied when Config.Timeout is zero. Kept strictly under
// 10s so synchronous control-plane calls settle before host command runners
// push slow commands into background tasks.
const DefaultTimeout = 8 * time.Second

// Config configures a transport Client targeting either loopback/HTTPS HTTP
// or a local Unix Domain Socket (unix://...).
type Config struct {
	BaseURL      string
	Token        string
	Timeout      time.Duration
	Headers      map[string]string
	RequireLocal bool
}

// InputValidationError marks request-boundary validation failures (such as
// path traversal, control characters, or double-encoded path parameters) so
// CLI callers map them cleanly to semantic exit code 2.
type InputValidationError struct {
	Message string
}

// Error implements the error interface.
func (e *InputValidationError) Error() string {
	if e == nil {
		return "invalid request input"
	}
	return e.Message
}

// FieldError describes a single request field validation failure returned in
// an RFC 9457 ProblemDetail payload.
type FieldError struct {
	Path    string `json:"path"`
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

// APIError represents a structured control-plane error returned by ello-server
// in flat RFC 9457 ProblemDetail format.
type APIError struct {
	StatusCode        int            `json:"status_code"`
	Title             string         `json:"title,omitempty"`
	Code              string         `json:"code"`
	Message           string         `json:"message"`
	Instance          string         `json:"instance,omitempty"`
	Origin            string         `json:"origin,omitempty"`
	Retryable         bool           `json:"retryable"`
	RetryAfterSeconds *int           `json:"retry_after_seconds,omitempty"`
	Hint              string         `json:"hint,omitempty"`
	RequestID         string         `json:"request_id,omitempty"`
	TraceID           string         `json:"trace_id,omitempty"`
	Fields            []FieldError   `json:"fields,omitempty"`
	Endpoint          string         `json:"endpoint,omitempty"`
	Details           map[string]any `json:"details,omitempty"`
}

// Error implements the error interface.
func (e *APIError) Error() string {
	return fmt.Sprintf("api error %d (%s): %s", e.StatusCode, e.Code, e.Message)
}

// RequestError describes a network or transport-level failure when dialing
// or reading from an Ello control-plane or internal bridge endpoint.
type RequestError struct {
	Method   string
	Path     string
	Endpoint string
	Kind     string // "connection_refused", "timeout", or "transport"
	Err      error
}

// Error implements the error interface.
func (e *RequestError) Error() string {
	if e == nil {
		return "transport error"
	}
	return fmt.Sprintf("execute %s %s (%s): %v", e.Method, e.Path, e.Endpoint, e.Err)
}

// Unwrap exposes the underlying network error for errors.Is/errors.As.
func (e *RequestError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func classifyTransportError(err error) string {
	if err == nil {
		return "transport"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "timeout"
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return "connection_refused"
	}
	lower := strings.ToLower(err.Error())
	if strings.Contains(lower, "connection refused") || strings.Contains(lower, "actively refused") {
		return "connection_refused"
	}
	if strings.Contains(lower, "client.timeout") || strings.Contains(lower, "i/o timeout") {
		return "timeout"
	}
	return "transport"
}

type apiErrorEnvelope struct {
	// Flat RFC 9457 ProblemDetail fields.
	Type              string         `json:"type"`
	Title             string         `json:"title"`
	Status            int            `json:"status"`
	Detail            string         `json:"detail"`
	Instance          string         `json:"instance"`
	Code              string         `json:"code"`
	Origin            string         `json:"origin"`
	Retryable         bool           `json:"retryable"`
	RetryAfterSeconds *int           `json:"retry_after_seconds"`
	Hint              string         `json:"hint"`
	RequestID         string         `json:"request_id"`
	TraceID           string         `json:"trace_id"`
	Fields            []FieldError   `json:"fields"`
	Details           map[string]any `json:"details"`

	// Fallback wrapped envelope shapes.
	Error *struct {
		Code              string         `json:"code"`
		Message           string         `json:"message"`
		Retryable         bool           `json:"retryable"`
		RetryAfterSeconds *int           `json:"retry_after_seconds"`
		Details           map[string]any `json:"details"`
	} `json:"error"`
	OK        *bool  `json:"ok"`
	ErrorCode string `json:"error_code"`
	Message   string `json:"message"`
}

// Client sends authenticated JSON requests over loopback HTTP, HTTPS, or UDS.
type Client struct {
	baseURL    string
	endpoint   string
	token      string
	headers    map[string]string
	httpClient *http.Client
}

// Timeout returns the configured per-request HTTP timeout for this client.
func (c *Client) Timeout() time.Duration {
	if c == nil || c.httpClient == nil {
		return 0
	}
	return c.httpClient.Timeout
}

// NewClient validates cfg against URL smuggling and cleartext token leakage
// rules and returns a ready-to-use Client.
func NewClient(cfg Config) (*Client, error) {
	raw := strings.TrimSpace(cfg.BaseURL)
	if raw == "" {
		return nil, errors.New("base URL is required")
	}

	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}

	var headers map[string]string
	if len(cfg.Headers) > 0 {
		headers = make(map[string]string, len(cfg.Headers))
		for k, v := range cfg.Headers {
			if hasControlChar(k) || hasControlChar(v) {
				return nil, &InputValidationError{Message: fmt.Sprintf("header %q must not contain control characters", k)}
			}
			headers[k] = v
		}
	}

	if strings.HasPrefix(strings.ToLower(raw), "unix://") {
		sockPath, err := parseUnixSocketPath(raw)
		if err != nil {
			return nil, err
		}
		tr := &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", sockPath)
			},
		}
		return &Client{
			baseURL:  "http://unix",
			endpoint: raw,
			token:    cfg.Token,
			headers:  headers,
			httpClient: &http.Client{
				Transport:     tr,
				Timeout:       timeout,
				CheckRedirect: rejectRedirect,
			},
		}, nil
	}

	parsed, err := validateHTTPBaseURL(raw, cfg.Token != "", cfg.RequireLocal)
	if err != nil {
		return nil, err
	}

	cleanBase := strings.TrimRight(parsed.String(), "/")
	return &Client{
		baseURL:  cleanBase,
		endpoint: cleanBase,
		token:    cfg.Token,
		headers:  headers,
		httpClient: &http.Client{
			Timeout:       timeout,
			CheckRedirect: rejectRedirect,
		},
	}, nil
}

// WithTimeout returns a shallow clone of Client using the specified request
// timeout while sharing the underlying HTTP transport.
func (c *Client) WithTimeout(timeout time.Duration) *Client {
	if c == nil || timeout <= 0 {
		return c
	}
	cloneHTTP := *c.httpClient
	cloneHTTP.Timeout = timeout
	return &Client{
		baseURL:    c.baseURL,
		endpoint:   c.endpoint,
		token:      c.token,
		headers:    c.headers,
		httpClient: &cloneHTTP,
	}
}

// WithHeader returns a shallow clone of Client with an additional HTTP header
// attached (used for per-request headers such as Idempotency-Key).
func (c *Client) WithHeader(key, value string) *Client {
	if c == nil {
		return nil
	}
	k := strings.TrimSpace(key)
	v := strings.TrimSpace(value)
	if k == "" || v == "" {
		return c
	}
	hdrs := make(map[string]string, len(c.headers)+1)
	maps.Copy(hdrs, c.headers)
	hdrs[k] = v
	return &Client{
		baseURL:    c.baseURL,
		endpoint:   c.endpoint,
		token:      c.token,
		headers:    hdrs,
		httpClient: c.httpClient,
	}
}

// IsLocalEndpoint reports whether rawURL targets a local Unix Domain Socket
// or a loopback HTTP/HTTPS host (127.0.0.1, ::1, localhost).
func IsLocalEndpoint(rawURL string) bool {
	raw := strings.TrimSpace(rawURL)
	if raw == "" {
		return false
	}
	if strings.HasPrefix(strings.ToLower(raw), "unix://") {
		_, err := parseUnixSocketPath(raw)
		return err == nil
	}
	u, err := validateHTTPBaseURL(raw, false, false)
	if err != nil {
		return false
	}
	return isLoopbackHost(u.Hostname())
}

// ValidateBaseURL checks rawURL for scheme, smuggling, and credential safety
// rules without constructing a full Client.
func ValidateBaseURL(rawURL string, hasToken, requireLocal bool) error {
	raw := strings.TrimSpace(rawURL)
	if raw == "" {
		return errors.New("base URL is required")
	}
	if strings.HasPrefix(strings.ToLower(raw), "unix://") {
		_, err := parseUnixSocketPath(raw)
		return err
	}
	_, err := validateHTTPBaseURL(raw, hasToken, requireLocal)
	return err
}

func rejectRedirect(_ *http.Request, _ []*http.Request) error {
	return errors.New("HTTP redirects are disabled to prevent credential leakage")
}

func parseUnixSocketPath(raw string) (string, error) {
	if strings.ContainsRune(raw, '\x00') {
		return "", errors.New("unix socket path must not contain NUL bytes")
	}
	if hasControlChar(raw) {
		return "", errors.New("unix socket URL must not contain control characters")
	}
	if strings.ContainsAny(raw, "?#") {
		return "", errors.New("unix socket URL must not contain query or fragment")
	}
	sockPath := strings.TrimPrefix(raw, "unix://")
	if strings.HasPrefix(strings.ToLower(raw), "unix://") {
		sockPath = raw[len("unix://"):]
	}
	// Strip leading slash before Windows drive letters such as unix:///C:/path.sock.
	if len(sockPath) >= 3 && sockPath[0] == '/' && isASCIIAlpha(sockPath[1]) && sockPath[2] == ':' {
		sockPath = sockPath[1:]
	}
	if strings.TrimSpace(sockPath) == "" {
		return "", errors.New("unix socket path must not be empty")
	}
	if strings.Contains(sockPath, "..") {
		return "", errors.New("unix socket path must not contain traversal segments")
	}
	return sockPath, nil
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

func hasControlChar(s string) bool {
	for i := range len(s) {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func validateHTTPBaseURL(raw string, hasToken, requireLocal bool) (*url.URL, error) {
	if hasControlChar(raw) {
		return nil, errors.New("base URL must not contain control characters")
	}
	if strings.ContainsAny(raw, "?#") {
		return nil, errors.New("base URL must not contain query parameters or fragments")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid base URL: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("unsupported URL scheme %q (expected http, https, or unix)", u.Scheme)
	}
	if u.Host == "" {
		return nil, errors.New("base URL host must not be empty")
	}
	if u.User != nil {
		return nil, errors.New("base URL must not embed userinfo credentials")
	}
	if u.ForceQuery || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("base URL must not contain query parameters or fragments")
	}
	if strings.Contains(u.Path, "..") || strings.Contains(u.RawPath, "..") {
		return nil, errors.New("base URL path must not contain traversal segments")
	}
	if requireLocal {
		if scheme != "http" || !isLoopbackHost(u.Hostname()) {
			return nil, fmt.Errorf("refusing non-loopback local endpoint %q", raw)
		}
		return u, nil
	}
	if scheme == "http" && hasToken && !isLoopbackHost(u.Hostname()) {
		return nil, fmt.Errorf("refusing to send bearer token over cleartext http to non-loopback host %q", u.Hostname())
	}
	return u, nil
}

func validateRequestPath(reqPath string) error {
	if !strings.HasPrefix(reqPath, "/") {
		return &InputValidationError{Message: fmt.Sprintf("request path %q must start with '/'", reqPath)}
	}
	if strings.ContainsAny(reqPath, "?#\\") {
		return &InputValidationError{Message: "request path must not contain query, fragment, or backslash characters"}
	}
	if hasControlChar(reqPath) {
		return &InputValidationError{Message: "request path must not contain control characters"}
	}
	if reqPath == "/" {
		return nil
	}
	for _, seg := range strings.Split(reqPath[1:], "/") {
		if err := validatePathSegment(seg); err != nil {
			return err
		}
	}
	return nil
}

func validatePathSegment(seg string) error {
	if seg == "." || seg == ".." || strings.Contains(seg, "..") {
		return &InputValidationError{Message: "request path must not contain dot traversal segments"}
	}
	decoded, err := url.PathUnescape(seg)
	if err != nil {
		return &InputValidationError{Message: fmt.Sprintf("invalid percent-encoding in request path: %v", err)}
	}
	// Reject double-encoded segments (e.g. %252e%252e) as well as encoded
	// traversal, query, fragment, path separator, or control characters.
	if strings.ContainsRune(decoded, '%') {
		return &InputValidationError{Message: "request path must not contain double-encoded percent sequences"}
	}
	if decoded == "." || decoded == ".." || strings.Contains(decoded, "..") || strings.ContainsAny(decoded, "/\\?#") || hasControlChar(decoded) {
		return &InputValidationError{Message: "request path contains forbidden encoded traversal or separator characters"}
	}
	return nil
}

func validateQueryValues(query url.Values) error {
	for k, vals := range query {
		if hasControlChar(k) {
			return &InputValidationError{Message: fmt.Sprintf("query key %q must not contain control characters", k)}
		}
		for _, v := range vals {
			if hasControlChar(v) {
				return &InputValidationError{Message: fmt.Sprintf("query parameter %q must not contain control characters", k)}
			}
		}
	}
	return nil
}

func isLoopbackHost(host string) bool {
	h := strings.TrimSpace(strings.ToLower(host))
	if h == "localhost" {
		return true
	}
	ip, err := netip.ParseAddr(h)
	if err != nil {
		return false
	}
	return ip.IsLoopback()
}

// DoJSON sends an HTTP request with optional JSON body and decodes either the
// response payload into dst or returns a structured *APIError.
func (c *Client) DoJSON(ctx context.Context, method, reqPath string, query url.Values, body any, dst any) error {
	if err := validateRequestPath(reqPath); err != nil {
		return err
	}
	if err := validateQueryValues(query); err != nil {
		return err
	}
	fullURL := c.baseURL + reqPath
	if len(query) > 0 {
		fullURL += "?" + query.Encode()
	}

	var bodyReader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("marshal request body: %w", err)
		}
		bodyReader = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range c.headers {
		if strings.TrimSpace(k) != "" && v != "" {
			if hasControlChar(k) || hasControlChar(v) {
				return &InputValidationError{Message: fmt.Sprintf("header %q must not contain control characters", k)}
			}
			req.Header.Set(k, v)
		}
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return &RequestError{
			Method:   method,
			Path:     reqPath,
			Endpoint: c.endpoint,
			Kind:     classifyTransportError(err),
			Err:      err,
		}
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, 16*1024*1024))
	if err != nil {
		return fmt.Errorf("read response body: %w", err)
	}

	if resp.StatusCode >= 400 {
		apiErr := decodeAPIError(
			resp.StatusCode,
			rawResp,
			resp.Header.Get("Retry-After"),
			resp.Header.Get("X-Request-ID"),
			resp.Header.Get("X-Trace-ID"),
			reqPath,
		)
		apiErr.Endpoint = c.endpoint
		return apiErr
	}
	if dst == nil || len(bytes.TrimSpace(rawResp)) == 0 {
		return nil
	}
	if err := json.Unmarshal(rawResp, dst); err != nil {
		return fmt.Errorf("decode response JSON: %w", err)
	}
	return nil
}

func parseRetryAfterHeader(raw string) *int {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	if secs, err := strconv.Atoi(trimmed); err == nil && secs > 0 {
		return &secs
	}
	if t, err := http.ParseTime(trimmed); err == nil {
		delta := int(time.Until(t).Seconds())
		if delta > 0 {
			return &delta
		}
	}
	return nil
}

func decodeAPIError(status int, raw []byte, retryAfterHeader string, extraHeaders ...string) *APIError {
	retryAfter := parseRetryAfterHeader(retryAfterHeader)
	headerReqID := ""
	headerTraceID := ""
	fallbackInstance := ""
	if len(extraHeaders) > 0 {
		headerReqID = strings.TrimSpace(extraHeaders[0])
	}
	if len(extraHeaders) > 1 {
		headerTraceID = strings.TrimSpace(extraHeaders[1])
	}
	if len(extraHeaders) > 2 {
		fallbackInstance = strings.TrimSpace(extraHeaders[2])
	}

	var env apiErrorEnvelope
	if err := json.Unmarshal(raw, &env); err == nil {
		// Top-level flat RFC 9457 ProblemDetail payload.
		if env.Code != "" {
			if retryAfter == nil && env.RetryAfterSeconds != nil && *env.RetryAfterSeconds > 0 {
				v := *env.RetryAfterSeconds
				retryAfter = &v
			}
			msg := strings.TrimSpace(env.Detail)
			if msg == "" {
				msg = strings.TrimSpace(env.Message)
			}
			if msg == "" {
				msg = strings.TrimSpace(env.Title)
			}
			if msg == "" {
				msg = http.StatusText(status)
			}
			reqID := strings.TrimSpace(env.RequestID)
			if reqID == "" {
				reqID = headerReqID
			}
			traceID := strings.TrimSpace(env.TraceID)
			if traceID == "" {
				traceID = headerTraceID
			}
			instance := strings.TrimSpace(env.Instance)
			if instance == "" {
				instance = fallbackInstance
			}
			effectiveStatus := status
			if effectiveStatus == 0 && env.Status > 0 {
				effectiveStatus = env.Status
			}
			return &APIError{
				StatusCode:        effectiveStatus,
				Title:             strings.TrimSpace(env.Title),
				Code:              strings.TrimSpace(env.Code),
				Message:           msg,
				Instance:          instance,
				Origin:            strings.TrimSpace(env.Origin),
				Retryable:         env.Retryable,
				RetryAfterSeconds: retryAfter,
				Hint:              strings.TrimSpace(env.Hint),
				RequestID:         reqID,
				TraceID:           traceID,
				Fields:            env.Fields,
				Details:           env.Details,
			}
		}
		if env.Error != nil && env.Error.Code != "" {
			if retryAfter == nil && env.Error.RetryAfterSeconds != nil && *env.Error.RetryAfterSeconds > 0 {
				v := *env.Error.RetryAfterSeconds
				retryAfter = &v
			}
			return &APIError{
				StatusCode:        status,
				Code:              strings.TrimSpace(env.Error.Code),
				Message:           strings.TrimSpace(env.Error.Message),
				Instance:          fallbackInstance,
				Retryable:         env.Error.Retryable,
				RetryAfterSeconds: retryAfter,
				RequestID:         headerReqID,
				TraceID:           headerTraceID,
				Details:           env.Error.Details,
			}
		}
		if env.ErrorCode != "" {
			msg := strings.TrimSpace(env.Message)
			if msg == "" {
				msg = http.StatusText(status)
			}
			return &APIError{
				StatusCode:        status,
				Code:              strings.TrimSpace(env.ErrorCode),
				Message:           msg,
				Instance:          fallbackInstance,
				Retryable:         env.Retryable,
				RetryAfterSeconds: retryAfter,
				RequestID:         headerReqID,
				TraceID:           headerTraceID,
				Details:           env.Details,
			}
		}
	}
	msg := strings.TrimSpace(string(raw))
	if msg == "" {
		msg = http.StatusText(status)
	}
	code, origin, retryable := defaultContractForHTTPStatus(status)
	return &APIError{
		StatusCode:        status,
		Title:             http.StatusText(status),
		Code:              code,
		Message:           msg,
		Instance:          fallbackInstance,
		Origin:            origin,
		Retryable:         retryable,
		RetryAfterSeconds: retryAfter,
		RequestID:         headerReqID,
		TraceID:           headerTraceID,
	}
}

func defaultContractForHTTPStatus(status int) (code, origin string, retryable bool) {
	switch status {
	case http.StatusBadRequest:
		return "common.invalid_request", "client", false
	case http.StatusUnauthorized:
		return "auth.unauthenticated", "client", false
	case http.StatusForbidden:
		return "auth.forbidden", "client", false
	case http.StatusNotFound:
		return "common.not_found", "client", false
	case http.StatusMethodNotAllowed:
		return "common.method_not_allowed", "client", false
	case http.StatusConflict:
		return "common.conflict", "client", false
	case http.StatusRequestEntityTooLarge:
		return "common.payload_too_large", "client", false
	case http.StatusUnsupportedMediaType:
		return "common.unsupported_media", "client", false
	case http.StatusUnprocessableEntity:
		return "common.validation_error", "client", false
	case http.StatusTooManyRequests:
		return "common.rate_limited", "client", true
	case http.StatusInternalServerError:
		return "common.internal_error", "system", false
	case http.StatusServiceUnavailable:
		return "common.service_unavailable", "system", true
	case http.StatusGatewayTimeout:
		return "common.timeout", "system", true
	default:
		return "common.upstream_error", "upstream", true
	}
}

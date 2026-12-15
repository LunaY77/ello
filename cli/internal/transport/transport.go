// Package transport provides a stdlib HTTP/UDS client with strict host safety
// guards to prevent credential leakage.
package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

// DefaultTimeout is applied when Config.Timeout is zero.
const DefaultTimeout = 30 * time.Second

// Config configures a transport Client targeting either loopback/HTTPS HTTP
// or a local Unix Domain Socket (unix://...).
type Config struct {
	BaseURL string
	Token   string
	Timeout time.Duration
}

// APIError represents a structured control-plane error envelope returned by
// ello-server.
type APIError struct {
	StatusCode int               `json:"status_code"`
	Code       string            `json:"code"`
	Message    string            `json:"message"`
	Retryable  bool              `json:"retryable"`
	Details    map[string]string `json:"details,omitempty"`
}

// Error implements the error interface.
func (e *APIError) Error() string {
	return fmt.Sprintf("api error %d (%s): %s", e.StatusCode, e.Code, e.Message)
}

type apiErrorEnvelope struct {
	Error struct {
		Code      string            `json:"code"`
		Message   string            `json:"message"`
		Retryable bool              `json:"retryable"`
		Details   map[string]string `json:"details"`
	} `json:"error"`
}

// Client sends authenticated JSON requests over loopback HTTP, HTTPS, or UDS.
type Client struct {
	baseURL    string
	token      string
	httpClient *http.Client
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
			baseURL: "http://unix",
			token:   cfg.Token,
			httpClient: &http.Client{
				Transport:     tr,
				Timeout:       timeout,
				CheckRedirect: rejectRedirect,
			},
		}, nil
	}

	parsed, err := validateHTTPBaseURL(raw, cfg.Token != "")
	if err != nil {
		return nil, err
	}

	return &Client{
		baseURL: strings.TrimRight(parsed.String(), "/"),
		token:   cfg.Token,
		httpClient: &http.Client{
			Timeout:       timeout,
			CheckRedirect: rejectRedirect,
		},
	}, nil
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
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func validateHTTPBaseURL(raw string, hasToken bool) (*url.URL, error) {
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
	if scheme == "http" && hasToken && !isLoopbackHost(u.Hostname()) {
		return nil, fmt.Errorf("refusing to send bearer token over cleartext http to non-loopback host %q", u.Hostname())
	}
	return u, nil
}

func validateRequestPath(reqPath string) error {
	if !strings.HasPrefix(reqPath, "/") {
		return fmt.Errorf("request path %q must start with '/'", reqPath)
	}
	if strings.ContainsAny(reqPath, "?#\\") {
		return errors.New("request path must not contain query, fragment, or backslash characters")
	}
	if hasControlChar(reqPath) {
		return errors.New("request path must not contain control characters")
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
	if seg == "." || seg == ".." {
		return errors.New("request path must not contain dot traversal segments")
	}
	decoded, err := url.PathUnescape(seg)
	if err != nil {
		return fmt.Errorf("invalid percent-encoding in request path: %w", err)
	}
	if decoded == "." || decoded == ".." || strings.ContainsAny(decoded, "/\\?#") || hasControlChar(decoded) {
		return errors.New("request path contains forbidden encoded traversal or separator characters")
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
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("execute %s %s: %w", method, reqPath, err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, 16*1024*1024))
	if err != nil {
		return fmt.Errorf("read response body: %w", err)
	}

	if resp.StatusCode >= 400 {
		return decodeAPIError(resp.StatusCode, rawResp)
	}
	if dst == nil || len(bytes.TrimSpace(rawResp)) == 0 {
		return nil
	}
	if err := json.Unmarshal(rawResp, dst); err != nil {
		return fmt.Errorf("decode response JSON: %w", err)
	}
	return nil
}

func decodeAPIError(status int, raw []byte) *APIError {
	var env apiErrorEnvelope
	if err := json.Unmarshal(raw, &env); err == nil && env.Error.Code != "" {
		return &APIError{
			StatusCode: status,
			Code:       env.Error.Code,
			Message:    env.Error.Message,
			Retryable:  env.Error.Retryable,
			Details:    env.Error.Details,
		}
	}
	msg := strings.TrimSpace(string(raw))
	if msg == "" {
		msg = http.StatusText(status)
	}
	return &APIError{
		StatusCode: status,
		Code:       "HTTP_ERROR",
		Message:    msg,
	}
}

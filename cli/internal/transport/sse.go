package transport

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
)

// SSE streaming limits and watchdog defaults.
const (
	// DefaultSSEIdleTimeout detects stalled connections when the server fails to
	// deliver events or 15-second ": ping" keepalive comments within 45 seconds.
	DefaultSSEIdleTimeout = 45 * time.Second

	// DefaultSSEMaxLineBytes caps a single SSE line at 8 MiB to prevent unbounded
	// allocations while supporting large event payloads well beyond bufio.Scanner's 64 KiB cap.
	DefaultSSEMaxLineBytes = 8 * 1024 * 1024

	sseReadBufSize = 64 * 1024
)

// ErrSSEStop signals StreamSSE to stop reading cleanly and return nil.
var ErrSSEStop = errors.New("sse stream stopped")

// SSEEvent represents one complete dispatched WHATWG Server-Sent Event frame.
type SSEEvent struct {
	// ID is the raw id: field emitted on this frame (empty when omitted, e.g. resync_required).
	ID string
	// LastEventID is the current resume cursor, updated ONLY when a frame carries
	// a non-empty id: field without NUL bytes.
	LastEventID string
	// Event is the SSE event type (defaulting to "message" when omitted).
	Event string
	// Data holds the frame's data: lines joined by "\n".
	Data string
}

// SSEOptions configures StreamSSE connection, watchdog, and handshake behavior.
type SSEOptions struct {
	LastEventID  string
	IdleTimeout  time.Duration
	MaxLineBytes int
	OnConnected  func()
}

// StreamSSE opens an authenticated Server-Sent Events stream over the Client's
// underlying Transport (preserving UDS dialer and host safety checks) using a
// dedicated Timeout: 0 HTTP client, a bounded bufio.Reader line reader, and a
// read-idle watchdog refreshed by every event and comment frame.
func (c *Client) StreamSSE(
	ctx context.Context,
	reqPath string,
	query url.Values,
	opts SSEOptions,
	onEvent func(SSEEvent) error,
) error {
	if c == nil {
		return errors.New("transport client is nil")
	}
	if err := validateRequestPath(reqPath); err != nil {
		return err
	}
	if err := validateQueryValues(query); err != nil {
		return err
	}
	if hasControlChar(opts.LastEventID) {
		return &InputValidationError{Message: "Last-Event-ID must not contain control characters"}
	}

	fullURL := c.baseURL + reqPath
	if len(query) > 0 {
		fullURL += "?" + query.Encode()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fullURL, nil)
	if err != nil {
		return fmt.Errorf("build SSE request: %w", err)
	}
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Cache-Control", "no-cache")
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
	if trimmedID := strings.TrimSpace(opts.LastEventID); trimmedID != "" {
		req.Header.Set("Last-Event-ID", trimmedID)
	}

	// Dedicated streaming client with Timeout: 0 sharing the existing Transport
	// (including UDS DialContext and redirect rejection) so long-lived streams
	// are never aborted by the 30s unary JSON timeout.
	streamClient := &http.Client{
		Transport:     c.httpClient.Transport,
		Timeout:       0,
		CheckRedirect: rejectRedirect,
	}

	resp, err := streamClient.Do(req)
	if err != nil {
		return &RequestError{
			Method:   http.MethodGet,
			Path:     reqPath,
			Endpoint: c.endpoint,
			Kind:     classifyTransportError(err),
			Err:      err,
		}
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode >= 400 {
		rawResp, _ := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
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

	idleTimeout := opts.IdleTimeout
	if idleTimeout <= 0 {
		idleTimeout = DefaultSSEIdleTimeout
	}
	maxLineBytes := opts.MaxLineBytes
	if maxLineBytes <= 0 {
		maxLineBytes = DefaultSSEMaxLineBytes
	}

	return c.consumeSSEBody(ctx, reqPath, resp.Body, opts, idleTimeout, maxLineBytes, onEvent)
}

func (c *Client) consumeSSEBody(
	ctx context.Context,
	reqPath string,
	body io.ReadCloser,
	opts SSEOptions,
	idleTimeout time.Duration,
	maxLineBytes int,
	onEvent func(SSEEvent) error,
) error {
	activityCh := make(chan struct{}, 1)
	stopWatchdog := make(chan struct{})
	watchdogDone := make(chan struct{})
	var idleTimedOut atomic.Bool

	go func() {
		defer close(watchdogDone)
		timer := time.NewTimer(idleTimeout)
		defer timer.Stop()
		for {
			select {
			case <-stopWatchdog:
				return
			case <-ctx.Done():
				_ = body.Close()
				return
			case <-activityCh:
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(idleTimeout)
			case <-timer.C:
				idleTimedOut.Store(true)
				_ = body.Close()
				return
			}
		}
	}()
	defer func() {
		close(stopWatchdog)
		_ = body.Close()
		<-watchdogDone
	}()

	signalActivity := func() {
		select {
		case activityCh <- struct{}{}:
		default:
		}
	}

	br := bufio.NewReaderSize(body, sseReadBufSize)
	parser := &sseFrameParser{
		lastEventID: strings.TrimSpace(opts.LastEventID),
		onConnected: opts.OnConnected,
	}

	for {
		line, readErr := readBoundedSSELine(br, maxLineBytes)
		if readErr == nil || (errors.Is(readErr, io.EOF) && line != "") {
			signalActivity()
			if ev, dispatched := parser.feedLine(line); dispatched && onEvent != nil {
				if err := onEvent(ev); err != nil {
					if errors.Is(err, ErrSSEStop) {
						return nil
					}
					return err
				}
			}
		}
		if readErr != nil {
			if idleTimedOut.Load() {
				return &RequestError{
					Method:   http.MethodGet,
					Path:     reqPath,
					Endpoint: c.endpoint,
					Kind:     "timeout",
					Err:      fmt.Errorf("SSE stream idle for %s without events or ping comments", idleTimeout),
				}
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if errors.Is(readErr, io.EOF) {
				return io.EOF
			}
			return &RequestError{
				Method:   http.MethodGet,
				Path:     reqPath,
				Endpoint: c.endpoint,
				Kind:     classifyTransportError(readErr),
				Err:      readErr,
			}
		}
	}
}

type sseFrameParser struct {
	eventType      string
	dataLines      []string
	eventID        string
	hasID          bool
	lastEventID    string
	connectedFired bool
	onConnected    func()
}

func (p *sseFrameParser) feedLine(line string) (SSEEvent, bool) {
	// Empty line dispatches the buffered event per WHATWG Server-Sent Events spec.
	if line == "" {
		if len(p.dataLines) == 0 && p.eventType == "" && !p.hasID {
			return SSEEvent{}, false
		}
		evType := p.eventType
		if evType == "" {
			evType = "message"
		}
		frameID := ""
		if p.hasID && p.eventID != "" {
			frameID = p.eventID
			p.lastEventID = p.eventID
		}
		ev := SSEEvent{
			ID:          frameID,
			LastEventID: p.lastEventID,
			Event:       evType,
			Data:        strings.Join(p.dataLines, "\n"),
		}
		p.eventType = ""
		p.dataLines = p.dataLines[:0]
		p.eventID = ""
		p.hasID = false
		return ev, true
	}

	// Comment lines (e.g. ":connected", ": ping") refresh the idle watchdog and
	// trigger the optional onConnected handshake callback once.
	if strings.HasPrefix(line, ":") {
		comment := strings.TrimSpace(strings.TrimPrefix(line, ":"))
		if !p.connectedFired && strings.EqualFold(comment, "connected") {
			p.connectedFired = true
			if p.onConnected != nil {
				p.onConnected()
			}
		}
		return SSEEvent{}, false
	}

	field := line
	value := ""
	if idx := strings.IndexByte(line, ':'); idx >= 0 {
		field = line[:idx]
		value = line[idx+1:]
		value = strings.TrimPrefix(value, " ")
	}
	switch field {
	case "event":
		p.eventType = value
	case "data":
		p.dataLines = append(p.dataLines, value)
	case "id":
		// WHATWG SSE: ignore id fields containing NUL; preserve LastEventID when empty.
		if !strings.ContainsRune(value, '\x00') {
			p.eventID = value
			p.hasID = true
		}
	}
	return SSEEvent{}, false
}

// readBoundedSSELine reads one line terminated by "\n" or "\r\n" from br using
// bufio.Reader.ReadSlice without ever allocating more than maxBytes.
func readBoundedSSELine(br *bufio.Reader, maxBytes int) (string, error) {
	var buf []byte
	for {
		frag, err := br.ReadSlice('\n')
		if len(buf)+len(frag) > maxBytes {
			return "", fmt.Errorf("SSE line exceeded %d byte limit", maxBytes)
		}
		if len(frag) > 0 {
			buf = append(buf, frag...)
		}
		if err == nil {
			break
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) {
			if len(buf) == 0 {
				return "", io.EOF
			}
			return stripSSELineEnding(buf), io.EOF
		}
		return "", err
	}
	return stripSSELineEnding(buf), nil
}

func stripSSELineEnding(raw []byte) string {
	raw = bytes.TrimSuffix(raw, []byte{'\n'})
	raw = bytes.TrimSuffix(raw, []byte{'\r'})
	return string(raw)
}

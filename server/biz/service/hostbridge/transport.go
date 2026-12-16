package hostbridge

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/LunaY77/ello/server/pkg/constants"
)

// BridgeCloseError carries the WebSocket close code (or handshake HTTP auth
// failure mapped to 4401/4403) when a bridge transport disconnects.
type BridgeCloseError struct {
	Code   int
	Reason string
}

// Error implements error.
func (e *BridgeCloseError) Error() string {
	return fmt.Sprintf("bridge transport closed (code=%d, reason=%q)", e.Code, e.Reason)
}

// IsFatalAuth reports whether the close code indicates permanent credential
// revocation (4401) or role/authorization rejection (4403 / 403), requiring
// the node to halt exponential backoff immediately.
func (e *BridgeCloseError) IsFatalAuth() bool {
	return e.Code == constants.WSCloseDeviceRevoked ||
		e.Code == constants.WSCloseForbidden ||
		e.Code == http.StatusUnauthorized ||
		e.Code == http.StatusForbidden
}

// BridgeTransport abstracts the node-to-server bidirectional JSON text channel
// (currently direct WebSocket, with a clean seam for encrypted relay transports).
type BridgeTransport interface {
	TransportKind() TransportKind
	IsConnected() bool
	Connect(ctx context.Context) error
	SendText(ctx context.Context, data []byte) error
	ReceiveText(ctx context.Context) ([]byte, error)
	Close(code int, reason string) error
}

// BuildBridgeWSURL normalizes an http/https/ws/wss endpoint into the full
// /v1/hosts/bridge WebSocket URL without ever embedding auth tokens in query.
func BuildBridgeWSURL(endpoint, bridgePath string) (string, error) {
	cleaned := strings.TrimSpace(endpoint)
	if cleaned == "" {
		return "", errors.New("bridge endpoint must not be empty")
	}
	if bridgePath == "" {
		bridgePath = "/v1/hosts/bridge"
	}
	u, err := url.Parse(cleaned)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("invalid bridge endpoint URL %q", endpoint)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "ws":
		u.Scheme = "ws"
	case "https", "wss":
		u.Scheme = "wss"
	default:
		return "", fmt.Errorf("unsupported bridge endpoint scheme %q", u.Scheme)
	}
	trimmedPath := strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(trimmedPath, bridgePath) {
		u.Path = trimmedPath + bridgePath
	} else {
		u.Path = trimmedPath
	}
	u.Fragment = ""
	return u.String(), nil
}

// DirectWSTransport connects directly to /v1/hosts/bridge using gorilla/websocket
// and sends the device credential exclusively via Authorization: Bearer header.
type DirectWSTransport struct {
	wsURL        string
	deviceToken  string
	extraHeaders http.Header
	dialer       *websocket.Dialer

	mu      sync.Mutex
	writeMu sync.Mutex
	conn    *websocket.Conn
}

// NewDirectWSTransport constructs a DirectWSTransport for endpoint and deviceToken.
func NewDirectWSTransport(endpoint, deviceToken string, dialer *websocket.Dialer) (*DirectWSTransport, error) {
	token := strings.TrimSpace(deviceToken)
	if token == "" {
		return nil, errors.New("device_token must not be empty")
	}
	wsURL, err := BuildBridgeWSURL(endpoint, "/v1/hosts/bridge")
	if err != nil {
		return nil, err
	}
	d := dialer
	if d == nil {
		d = &websocket.Dialer{
			HandshakeTimeout: 15 * time.Second,
			ReadBufferSize:   64 * 1024,
			WriteBufferSize:  64 * 1024,
		}
	}
	return &DirectWSTransport{
		wsURL:       wsURL,
		deviceToken: token,
		dialer:      d,
	}, nil
}

// URL returns the normalized target WebSocket URL.
func (t *DirectWSTransport) URL() string {
	return t.wsURL
}

// TransportKind always returns TransportDirect.
func (t *DirectWSTransport) TransportKind() TransportKind {
	return TransportDirect
}

// IsConnected reports whether the underlying WebSocket connection is active.
func (t *DirectWSTransport) IsConnected() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.conn != nil
}

// Connect opens the WebSocket connection with Authorization: Bearer header.
func (t *DirectWSTransport) Connect(ctx context.Context) error {
	t.mu.Lock()
	if t.conn != nil {
		t.mu.Unlock()
		return nil
	}
	t.mu.Unlock()

	headers := make(http.Header, len(t.extraHeaders)+1)
	for k, vals := range t.extraHeaders {
		headers[k] = append([]string(nil), vals...)
	}
	headers.Set("Authorization", "Bearer "+t.deviceToken)

	conn, resp, err := t.dialer.DialContext(ctx, t.wsURL, headers)
	if err != nil {
		if resp != nil {
			_ = resp.Body.Close()
			if closeErr := mapHandshakeStatus(resp.StatusCode); closeErr != nil {
				return closeErr
			}
		}
		return err
	}
	conn.SetReadLimit(2 * 1024 * 1024)

	t.mu.Lock()
	t.conn = conn
	t.mu.Unlock()
	return nil
}

// SendText writes a single UTF-8 JSON text frame serialized by writeMu.
func (t *DirectWSTransport) SendText(ctx context.Context, data []byte) error {
	t.mu.Lock()
	conn := t.conn
	t.mu.Unlock()
	if conn == nil {
		return &BridgeCloseError{Code: websocket.CloseAbnormalClosure, Reason: "transport not connected"}
	}

	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetWriteDeadline(deadline)
	} else {
		_ = conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
	}
	if err := conn.WriteMessage(websocket.TextMessage, data); err != nil {
		t.clearConn(conn)
		return wrapWSCloseError(err)
	}
	return nil
}

// ReceiveText reads the next text frame, mapping WebSocket close errors into
// BridgeCloseError so fatal 4401/4403 close codes propagate cleanly.
func (t *DirectWSTransport) ReceiveText(_ context.Context) ([]byte, error) {
	t.mu.Lock()
	conn := t.conn
	t.mu.Unlock()
	if conn == nil {
		return nil, &BridgeCloseError{Code: websocket.CloseAbnormalClosure, Reason: "transport not connected"}
	}
	_, payload, err := conn.ReadMessage()
	if err != nil {
		t.clearConn(conn)
		return nil, wrapWSCloseError(err)
	}
	return payload, nil
}

// Close idempotently closes the WebSocket connection with close code and reason.
func (t *DirectWSTransport) Close(code int, reason string) error {
	t.mu.Lock()
	conn := t.conn
	t.conn = nil
	t.mu.Unlock()
	if conn == nil {
		return nil
	}
	t.writeMu.Lock()
	msg := websocket.FormatCloseMessage(code, reason)
	_ = conn.WriteControl(websocket.CloseMessage, msg, time.Now().Add(time.Second))
	t.writeMu.Unlock()
	return conn.Close()
}

func (t *DirectWSTransport) clearConn(conn *websocket.Conn) {
	t.mu.Lock()
	if t.conn == conn {
		t.conn = nil
	}
	t.mu.Unlock()
}

func mapHandshakeStatus(statusCode int) *BridgeCloseError {
	switch statusCode {
	case http.StatusUnauthorized:
		return &BridgeCloseError{Code: constants.WSCloseDeviceRevoked, Reason: "HTTP 401 Unauthorized"}
	case http.StatusForbidden:
		return &BridgeCloseError{Code: constants.WSCloseForbidden, Reason: "HTTP 403 Forbidden"}
	default:
		return nil
	}
}

func wrapWSCloseError(err error) error {
	var bridgeErr *BridgeCloseError
	if errors.As(err, &bridgeErr) {
		return bridgeErr
	}
	var closeErr *websocket.CloseError
	if errors.As(err, &closeErr) {
		return &BridgeCloseError{Code: closeErr.Code, Reason: closeErr.Text}
	}
	return &BridgeCloseError{Code: websocket.CloseAbnormalClosure, Reason: err.Error()}
}

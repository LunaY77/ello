package peer

import (
	"context"
	"encoding/json"
	"time"
)

// Tunnel protocol constants and multiplexed channel identifiers.
const (
	// TunnelChannelPeer carries control-plane peer federation RPCs (mail,
	// delegation, bot directory sync, and operator --target proxy calls).
	TunnelChannelPeer = "peer"
	// TunnelChannelExec reserves the multiplexed execution-plane channel on the
	// same WebSocket tunnel so remote harness and sandbox execution can share
	// the single zero-inbound connection over the same wire framing.
	TunnelChannelExec = "exec"

	// TunnelMaxFrameBytes caps control-plane WebSocket frames at 1 MiB.
	TunnelMaxFrameBytes int64 = 1 * 1024 * 1024
)

// TunnelFrameType enumerates wire frame types on GET /v1/peers/tunnel.
const (
	FrameTypeHello    = "hello"
	FrameTypeHelloAck = "hello_ack"
	FrameTypePing     = "ping"
	FrameTypePong     = "pong"
	FrameTypeReq      = "req"
	FrameTypeResp     = "resp"
)

// TunnelRPCError carries structured error semantics across the peer tunnel,
// distinguishing permanent 4xx/contract poison errors from transient errors.
type TunnelRPCError struct {
	Code      string `json:"code"`
	Status    int    `json:"status"`
	Message   string `json:"message"`
	Permanent bool   `json:"permanent,omitempty"`
}

func (e *TunnelRPCError) Error() string {
	if e == nil {
		return ""
	}
	return e.Code + ": " + e.Message
}

// TunnelFrame is the multiplexed wire envelope transmitted over a full-duplex
// Transport connection.
type TunnelFrame struct {
	Type      string          `json:"type"`
	Channel   string          `json:"channel,omitempty"`
	ID        string          `json:"id,omitempty"`
	Method    string          `json:"method,omitempty"`
	TrustRev  int64           `json:"trust_rev,omitempty"`
	Timestamp int64           `json:"ts,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"`
	Error     *TunnelRPCError `json:"error,omitempty"`
}

// TunnelHelloPayload is sent by the dialer immediately after WebSocket upgrade
// to complete mutual Ed25519 challenge authentication and trust_revision checks.
type TunnelHelloPayload struct {
	DialerServerID  string          `json:"dialer_server_id"`
	TargetServerID  string          `json:"target_server_id"`
	TrustRevision   int64           `json:"trust_revision"`
	TimestampUnixMS int64           `json:"timestamp_unix_ms"`
	DialerNonce     string          `json:"dialer_nonce"`
	Signature       string          `json:"signature"`
	Bots            json.RawMessage `json:"bots,omitempty"`
}

// TunnelHelloAckPayload is returned by the responder after verifying the
// dialer's Ed25519 hello signature and signing the mutual response challenge.
type TunnelHelloAckPayload struct {
	ResponderServerID string          `json:"responder_server_id"`
	DialerServerID    string          `json:"dialer_server_id"`
	TrustRevision     int64           `json:"trust_revision"`
	DialerNonce       string          `json:"dialer_nonce"`
	ResponderNonce    string          `json:"responder_nonce"`
	Signature         string          `json:"signature"`
	Bots              json.RawMessage `json:"bots,omitempty"`
}

// Transport abstracts full-duplex, multiplexed peer-to-peer connectivity
// between paired Ello servers. The default WSPeerTransport dials direct
// WebSocket connections over Tailscale, LAN, or loopback while accepting
// inbound dials from NATed zero-inbound-port peers; future encrypted relay
// transports can implement this exact interface.
type Transport interface {
	// Start initializes transport state for outbound connection loops.
	Start(ctx context.Context) error
	// Close drains active connections and halts reconnect loops.
	Close(ctx context.Context) error
	// EnsurePeerLoop starts or nudges an outbound reconnect loop for peerID
	// when the peer has a configured reachable endpoint.
	EnsurePeerLoop(peerID string)
	// EnsurePeerLoopAfter starts an outbound reconnect loop for peerID after
	// waiting initialDelay before the first dial attempt (or nudges an
	// existing loop immediately).
	EnsurePeerLoopAfter(peerID string, initialDelay time.Duration)
	// StopPeerLoop terminates any outbound reconnect loop and kicks active
	// connections for peerID with closeCode (e.g. 4401 on revocation).
	StopPeerLoop(peerID string, closeCode int, reason string) int
	// IsOnline reports whether peerID currently owns an authenticated,
	// non-expired full-duplex session (either outbound-dialed or inbound-accepted).
	IsOnline(peerID string) bool
	// SendRPC multiplexes a request frame on channel ("peer" or "exec") over
	// the active full-duplex session for peerID and awaits the correlated response.
	SendRPC(
		ctx context.Context,
		peerID string,
		channel string,
		method string,
		payload json.RawMessage,
		timeout time.Duration,
	) (json.RawMessage, error)
}

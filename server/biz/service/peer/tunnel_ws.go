package peer

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gorilla/websocket"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/logger"
	"github.com/LunaY77/ello/server/pkg/netguard"
	"github.com/LunaY77/ello/server/pkg/pairing"
)

const (
	peerHeaderServerID = "X-Ello-Peer-Server-ID"
	maxHelloSkew       = 5 * time.Minute
	maxSeenHelloNonces = 16384
)

type pendingTunnelCall struct {
	ch chan TunnelFrame
}

type tunnelSession struct {
	id            string
	peerID        string
	peerServerID  string
	trustRevision int64
	isOutbound    bool
	conn          *websocket.Conn

	writeMu      sync.Mutex
	pendingMu    sync.Mutex
	pending      map[string]*pendingTunnelCall
	lastRecvNano atomic.Int64
	closed       atomic.Bool
	closeCode    atomic.Int32
	doneCh       chan struct{}
	closeOnce    sync.Once
}

func newTunnelSession(id, peerID, peerServerID string, trustRev int64, isOutbound bool, conn *websocket.Conn, now time.Time) *tunnelSession {
	s := &tunnelSession{
		id:            id,
		peerID:        peerID,
		peerServerID:  peerServerID,
		trustRevision: trustRev,
		isOutbound:    isOutbound,
		conn:          conn,
		pending:       make(map[string]*pendingTunnelCall),
		doneCh:        make(chan struct{}),
	}
	s.touchRecv(now)
	return s
}

func (s *tunnelSession) touchRecv(now time.Time) {
	s.lastRecvNano.Store(now.UnixNano())
}

func (s *tunnelSession) lastRecvTime() time.Time {
	return time.Unix(0, s.lastRecvNano.Load()).UTC()
}

func (s *tunnelSession) writeFrame(frame TunnelFrame) error {
	if s.closed.Load() {
		return errors.New("peer tunnel closed")
	}
	raw, err := json.Marshal(frame)
	if err != nil {
		return err
	}
	if int64(len(raw)) > TunnelMaxFrameBytes {
		return errno.PayloadTooLarge.WithMessage("Peer tunnel frame exceeds 1 MiB limit.")
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_ = s.conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
	if err := s.conn.WriteMessage(websocket.TextMessage, raw); err != nil {
		s.closed.Store(true)
		return err
	}
	return nil
}

func (s *tunnelSession) closeWithCode(code int, reason string) {
	s.closeOnce.Do(func() {
		s.closeCode.Store(int32(code))
		s.closed.Store(true)

		s.pendingMu.Lock()
		waiters := s.pending
		s.pending = make(map[string]*pendingTunnelCall)
		s.pendingMu.Unlock()

		errCode := errno.HostUnavailable.Code
		errStatus := http.StatusServiceUnavailable
		errMsg := "Peer tunnel disconnected."
		if code == constants.WSCloseDeviceRevoked || code == constants.WSCloseForbidden {
			errCode = errno.AuthForbidden.Code
			errStatus = http.StatusForbidden
			errMsg = "Peer tunnel revoked or forbidden."
		}
		for _, w := range waiters {
			select {
			case w.ch <- TunnelFrame{Error: &TunnelRPCError{
				Code:    errCode,
				Status:  errStatus,
				Message: errMsg,
			}}:
			default:
			}
		}
		close(s.doneCh)

		s.writeMu.Lock()
		msg := websocket.FormatCloseMessage(code, reason)
		_ = s.conn.WriteControl(websocket.CloseMessage, msg, time.Now().Add(time.Second))
		s.writeMu.Unlock()
		_ = s.conn.Close()
	})
}

type peerDialWorker struct {
	cancel       context.CancelFunc
	nudge        chan struct{}
	done         chan struct{}
	initialDelay time.Duration
}

// WSPeerTransport implements Transport over full-duplex WebSocket tunnels
// (/v1/peers/tunnel) with mutual Ed25519 challenge handshakes, lexicographical
// server_id single-connection convergence, 15s heartbeats, 45s read timeouts,
// wall-clock sleep-jump detection, and 1s..15s jittered exponential backoff.
type WSPeerTransport struct {
	svc    *Service
	dialer *websocket.Dialer

	seq    atomic.Uint64
	rpcSeq atomic.Uint64

	mu         sync.Mutex
	baseCtx    context.Context
	baseCancel context.CancelFunc
	closed     bool
	sessions   map[string]*tunnelSession
	workers    map[string]*peerDialWorker
	wg         sync.WaitGroup

	nonceMu    sync.Mutex
	seenNonces map[string]time.Time
}

var _ Transport = (*WSPeerTransport)(nil)

// NewWSPeerTransport constructs a direct full-duplex WebSocket Transport.
func NewWSPeerTransport(svc *Service) *WSPeerTransport {
	return &WSPeerTransport{
		svc: svc,
		dialer: &websocket.Dialer{
			Proxy: nil,
			NetDialContext: netguard.NewSafeDialContext(nil, nil, netguard.DialPolicy{
				AllowLoopback: true,
				AllowPrivate:  true,
			}),
			HandshakeTimeout: 10 * time.Second,
			ReadBufferSize:   64 * 1024,
			WriteBufferSize:  64 * 1024,
		},
		baseCtx:    context.Background(),
		sessions:   make(map[string]*tunnelSession),
		workers:    make(map[string]*peerDialWorker),
		seenNonces: make(map[string]time.Time),
	}
}

// Start binds the transport lifecycle context.
func (t *WSPeerTransport) Start(ctx context.Context) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return errno.ServiceUnavailable.WithMessage("Peer WebSocket transport is closed.")
	}
	if t.baseCancel != nil {
		t.baseCancel()
	}
	t.baseCtx, t.baseCancel = context.WithCancel(ctx)
	return nil
}

// Close stops all outbound dial workers and closes every active tunnel session
// with 1001 Going Away.
func (t *WSPeerTransport) Close(ctx context.Context) error {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return nil
	}
	t.closed = true
	baseCancel := t.baseCancel
	workers := make([]*peerDialWorker, 0, len(t.workers))
	for _, w := range t.workers {
		workers = append(workers, w)
	}
	clear(t.workers)
	sessions := make([]*tunnelSession, 0, len(t.sessions))
	for _, sess := range t.sessions {
		sessions = append(sessions, sess)
	}
	clear(t.sessions)
	t.mu.Unlock()

	if baseCancel != nil {
		baseCancel()
	}
	for _, w := range workers {
		w.cancel()
	}
	for _, sess := range sessions {
		sess.closeWithCode(constants.WSCloseGoingAway, "Server shutting down")
	}

	done := make(chan struct{})
	go func() {
		t.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// EnsurePeerLoop starts or nudges an outbound dial worker for peerID.
func (t *WSPeerTransport) EnsurePeerLoop(peerID string) {
	t.EnsurePeerLoopAfter(peerID, 0)
}

// EnsurePeerLoopAfter starts an outbound dial worker for peerID that waits
// initialDelay before its first outbound dial attempt (used by ExchangeInvite
// so the initiating peer finishes committing its paired_servers row before the
// responder dials back). If a worker already exists, it nudges it immediately.
func (t *WSPeerTransport) EnsurePeerLoopAfter(peerID string, initialDelay time.Duration) {
	if strings.TrimSpace(peerID) == "" {
		return
	}
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	if existing, ok := t.workers[peerID]; ok {
		select {
		case existing.nudge <- struct{}{}:
		default:
		}
		t.mu.Unlock()
		return
	}
	wCtx, cancel := context.WithCancel(t.baseCtx)
	w := &peerDialWorker{
		cancel:       cancel,
		nudge:        make(chan struct{}, 1),
		done:         make(chan struct{}),
		initialDelay: initialDelay,
	}
	t.workers[peerID] = w
	t.wg.Add(1)
	t.mu.Unlock()

	go func() {
		defer t.wg.Done()
		defer close(w.done)
		defer func() {
			t.mu.Lock()
			if t.workers[peerID] == w {
				delete(t.workers, peerID)
			}
			t.mu.Unlock()
		}()
		t.runOutboundLoop(wCtx, peerID, w)
	}()
}

// StopPeerLoop terminates any outbound dial worker for peerID and disconnects
// any active session with closeCode.
func (t *WSPeerTransport) StopPeerLoop(peerID string, closeCode int, reason string) int {
	t.mu.Lock()
	w := t.workers[peerID]
	delete(t.workers, peerID)
	sess := t.sessions[peerID]
	delete(t.sessions, peerID)
	t.mu.Unlock()

	if w != nil {
		w.cancel()
	}
	if sess != nil {
		sess.closeWithCode(closeCode, reason)
		return 1
	}
	return 0
}

// IsOnline reports whether peerID owns an authenticated, non-expired session.
func (t *WSPeerTransport) IsOnline(peerID string) bool {
	t.mu.Lock()
	sess := t.sessions[peerID]
	t.mu.Unlock()
	if sess == nil || sess.closed.Load() {
		return false
	}
	now := t.svc.nowFunc()
	return now.Sub(sess.lastRecvTime()) <= t.svc.cfg.ReadTimeout
}

// SendRPC multiplexes a request frame over the single active full-duplex
// WebSocket session for peerID (regardless of whether the session was dialed
// outbound or accepted inbound from a NATed peer).
func (t *WSPeerTransport) SendRPC(
	ctx context.Context,
	peerID string,
	channel string,
	method string,
	payload json.RawMessage,
	timeout time.Duration,
) (json.RawMessage, error) {
	t.mu.Lock()
	sess := t.sessions[peerID]
	t.mu.Unlock()
	if sess == nil || sess.closed.Load() {
		return nil, errno.HostUnavailable.WithMessage("Paired server has no active tunnel.")
	}
	if channel == "" {
		channel = TunnelChannelPeer
	}
	if timeout <= 0 {
		timeout = t.svc.cfg.RPCTimeout
	}

	reqID := "prpc_" + strconv.FormatUint(t.rpcSeq.Add(1), 10)
	waiter := &pendingTunnelCall{ch: make(chan TunnelFrame, 1)}
	sess.pendingMu.Lock()
	if sess.closed.Load() {
		sess.pendingMu.Unlock()
		return nil, errno.HostUnavailable.WithMessage("Paired server tunnel closed.")
	}
	sess.pending[reqID] = waiter
	sess.pendingMu.Unlock()
	defer func() {
		sess.pendingMu.Lock()
		delete(sess.pending, reqID)
		sess.pendingMu.Unlock()
	}()

	if err := sess.writeFrame(TunnelFrame{
		Type:      FrameTypeReq,
		Channel:   channel,
		ID:        reqID,
		Method:    method,
		TrustRev:  sess.trustRevision,
		Timestamp: t.svc.nowFunc().UnixMilli(),
		Payload:   payload,
	}); err != nil {
		if appErr, ok := errno.AsError(err); ok {
			return nil, appErr
		}
		sess.closeWithCode(constants.WSCloseGoingAway, "write_error")
		return nil, errno.HostUnavailable.WithCause(err).WithMessage("Peer tunnel write failed.")
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case resp := <-waiter.ch:
		if resp.Error != nil {
			return nil, mapTunnelRPCError(resp.Error)
		}
		return resp.Payload, nil
	case <-sess.doneCh:
		select {
		case resp := <-waiter.ch:
			if resp.Error != nil {
				return nil, mapTunnelRPCError(resp.Error)
			}
			return resp.Payload, nil
		default:
		}
		cc := int(sess.closeCode.Load())
		if cc == constants.WSCloseDeviceRevoked || cc == constants.WSCloseForbidden {
			return nil, errno.AuthForbidden.WithMessage("Peer tunnel revoked or forbidden.")
		}
		return nil, errno.HostUnavailable.WithMessage("Peer tunnel disconnected during RPC.")
	case <-timer.C:
		return nil, errno.Timeout.WithMessage(fmt.Sprintf("Peer RPC %q timed out.", method))
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func mapTunnelRPCError(e *TunnelRPCError) error {
	if e == nil {
		return nil
	}
	switch e.Code {
	case errno.IdempotencyConflict.Code:
		return errno.IdempotencyConflict.WithMessage(e.Message)
	case errno.ValidationError.Code:
		return errno.ValidationError.WithMessage(e.Message)
	case errno.InvalidRequest.Code:
		return errno.InvalidRequest.WithMessage(e.Message)
	case errno.NotFound.Code:
		return errno.NotFound.WithMessage(e.Message)
	case errno.Conflict.Code:
		return errno.Conflict.WithMessage(e.Message)
	case errno.AuthForbidden.Code:
		return errno.AuthForbidden.WithMessage(e.Message)
	case errno.AuthHostTokenRequired.Code:
		return errno.AuthHostTokenRequired.WithMessage(e.Message)
	case errno.PolicyBlocked.Code:
		return errno.PolicyBlocked.WithMessage(e.Message)
	case errno.PayloadTooLarge.Code:
		return errno.PayloadTooLarge.WithMessage(e.Message)
	case errno.RateLimited.Code:
		return errno.RateLimited.WithMessage(e.Message)
	case errno.SessionStopUnknown.Code:
		return errno.SessionStopUnknown.WithMessage(e.Message)
	case errno.HostUnavailable.Code:
		return errno.HostUnavailable.WithMessage(e.Message)
	default:
		return errno.UpstreamError.WithMessage(e.Message)
	}
}

// ServeInboundWS authenticates an incoming WebSocket tunnel connection on
// GET /v1/peers/tunnel using both the peer's directional Bearer token hash and
// a mutual Ed25519 challenge-response + trust_revision check.
func (t *WSPeerTransport) ServeInboundWS(ctx context.Context, r *http.Request, conn *websocket.Conn) {
	conn.SetReadLimit(TunnelMaxFrameBytes)
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		writeCloseAndDrain(conn, constants.WSCloseGoingAway, "Server draining")
		return
	}
	t.wg.Add(1)
	t.mu.Unlock()
	defer t.wg.Done()

	rawServerID := strings.TrimSpace(r.Header.Get(peerHeaderServerID))
	bearer, hasBearer := extractBearerToken(r.Header.Get("Authorization"))
	if rawServerID == "" || !hasBearer {
		writeCloseAndDrain(conn, constants.WSCloseDeviceRevoked, "Missing peer credentials")
		return
	}

	ps := t.svc.db.ReaderQuery.PairedServer
	peerRow, err := ps.WithContext(ctx).Where(ps.ServerID.Eq(rawServerID)).First()
	if err != nil || peerRow == nil || peerRow.RevokedAt != nil {
		writeCloseAndDrain(conn, constants.WSCloseDeviceRevoked, "Peer unknown or revoked")
		return
	}
	if !VerifyPeerTokenHash(bearer, peerRow.InboundTokenHash) {
		writeCloseAndDrain(conn, constants.WSCloseDeviceRevoked, "Invalid peer token")
		return
	}

	identity, err := t.svc.ensureIdentity()
	if err != nil {
		writeCloseAndDrain(conn, constants.WSCloseGoingAway, "Identity unavailable")
		return
	}

	// Read dialer hello frame.
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	_, helloBytes, err := conn.ReadMessage()
	if err != nil {
		_ = conn.Close()
		return
	}
	var helloFrame TunnelFrame
	if err := json.Unmarshal(helloBytes, &helloFrame); err != nil || helloFrame.Type != FrameTypeHello {
		writeCloseAndDrain(conn, constants.WSCloseForbidden, "Expected peer hello frame")
		return
	}
	var hello TunnelHelloPayload
	if err := json.Unmarshal(helloFrame.Payload, &hello); err != nil {
		writeCloseAndDrain(conn, constants.WSCloseForbidden, "Malformed peer hello payload")
		return
	}

	now := t.svc.nowFunc()
	skew := now.Sub(time.UnixMilli(hello.TimestampUnixMS))
	if skew < -maxHelloSkew || skew > maxHelloSkew {
		writeCloseAndDrain(conn, constants.WSCloseDeviceRevoked, "Peer clock skew exceeded")
		return
	}
	if hello.DialerServerID != peerRow.ServerID || hello.TargetServerID != identity.ServerID ||
		!pairing.IsValidChallenge(hello.DialerNonce) {
		writeCloseAndDrain(conn, constants.WSCloseDeviceRevoked, "Peer identity mismatch")
		return
	}
	if hello.TrustRevision <= 0 || hello.TrustRevision != peerRow.TrustRevision {
		writeCloseAndDrain(conn, constants.WSCloseDeviceRevoked, "Stale or invalid trust_revision")
		return
	}
	if !pairing.VerifyPeerTunnelHello(
		peerRow.PublicKey,
		hello.DialerServerID,
		hello.TargetServerID,
		hello.TrustRevision,
		hello.TimestampUnixMS,
		hello.DialerNonce,
		hello.Signature,
	) {
		writeCloseAndDrain(conn, constants.WSCloseDeviceRevoked, "Invalid Ed25519 tunnel signature")
		return
	}
	if !t.recordHelloNonceIfFresh(peerRow.ServerID, hello.DialerNonce, now) {
		writeCloseAndDrain(conn, constants.WSCloseDeviceRevoked, "Replayed peer tunnel handshake nonce")
		return
	}

	respNonce, err := GenerateChallenge128()
	if err != nil {
		writeCloseAndDrain(conn, constants.WSCloseGoingAway, "Entropy error")
		return
	}
	ackSig := pairing.SignPeerTunnelAck(
		identity.PrivateKey,
		identity.ServerID,
		peerRow.ServerID,
		peerRow.TrustRevision,
		hello.DialerNonce,
		respNonce,
	)
	localBotsRaw, _ := json.Marshal(t.svc.collectLocalBotSummaries(ctx))
	ackPayload, _ := json.Marshal(TunnelHelloAckPayload{
		ResponderServerID: identity.ServerID,
		DialerServerID:    peerRow.ServerID,
		TrustRevision:     peerRow.TrustRevision,
		DialerNonce:       hello.DialerNonce,
		ResponderNonce:    respNonce,
		Signature:         ackSig,
		Bots:              localBotsRaw,
	})

	sessID := "ptun_in_" + strconv.FormatUint(t.seq.Add(1), 10)
	sess := newTunnelSession(sessID, peerRow.ID, peerRow.ServerID, peerRow.TrustRevision, false, conn, now)
	if err := sess.writeFrame(TunnelFrame{
		Type:      FrameTypeHelloAck,
		TrustRev:  peerRow.TrustRevision,
		Timestamp: now.UnixMilli(),
		Payload:   ackPayload,
	}); err != nil {
		_ = conn.Close()
		return
	}
	_ = conn.SetReadDeadline(time.Time{})

	t.recordPeerConnected(ctx, peerRow.ID, hello.Bots)
	if !t.attachSessionWithTieBreak(ctx, identity.ServerID, peerRow, sess) {
		return
	}
	sessionCtx, sessionCancel := context.WithCancel(context.WithoutCancel(ctx))
	defer sessionCancel()
	stopAfter := t.onShutdown(sessionCancel)
	defer stopAfter()
	t.serveSession(sessionCtx, peerRow.ID, sess)
}

func (t *WSPeerTransport) onShutdown(fn func()) func() bool {
	t.mu.Lock()
	base := t.baseCtx
	t.mu.Unlock()
	if base == nil {
		return func() bool { return false }
	}
	return context.AfterFunc(base, fn)
}

func (t *WSPeerTransport) runOutboundLoop(ctx context.Context, peerID string, w *peerDialWorker) {
	if w.initialDelay > 0 {
		timer := time.NewTimer(w.initialDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-w.nudge:
			timer.Stop()
		case <-timer.C:
		}
	}
	attempt := 0
	for {
		if ctx.Err() != nil {
			return
		}
		peerRow, err := t.loadActivePeer(ctx, peerID)
		if err != nil || peerRow == nil || peerRow.RevokedAt != nil {
			return
		}
		if peerRow.Endpoint == nil || strings.TrimSpace(*peerRow.Endpoint) == "" || peerRow.OutboundTokenCipher == "" {
			return
		}

		// If an active tunnel already exists (e.g. inbound from NAT peer or
		// preferred tie-break winner), wait for it to close before dialing.
		t.mu.Lock()
		active := t.sessions[peerID]
		t.mu.Unlock()
		if active != nil && !active.closed.Load() {
			attempt = 0
			select {
			case <-ctx.Done():
				return
			case <-active.doneCh:
				continue
			}
		}

		fatalAuth, connectedDur, dialErr := t.dialOnce(ctx, peerRow)
		if fatalAuth {
			logger.Warn(ctx, "peer outbound tunnel halted on fatal auth/revocation code", "peer_id", peerID)
			return
		}
		if connectedDur >= t.svc.cfg.HeartbeatInterval {
			attempt = 0
		} else if dialErr != nil {
			attempt++
		}

		backoff := t.computeJitteredBackoff(attempt)
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-w.nudge:
			timer.Stop()
		case <-timer.C:
		}
	}
}

func (t *WSPeerTransport) dialOnce(ctx context.Context, peerRow *model.PairedServer) (fatalAuth bool, connectedFor time.Duration, err error) {
	identity, err := t.svc.ensureIdentity()
	if err != nil {
		return false, 0, err
	}
	outboundToken, err := t.svc.cipher.Decrypt(peerRow.OutboundTokenCipher)
	if err != nil {
		return true, 0, err
	}
	t.svc.registerSecret(outboundToken)

	wsURL, err := buildPeerTunnelWSURL(*peerRow.Endpoint)
	if err != nil {
		return true, 0, err
	}
	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+outboundToken)
	headers.Set(peerHeaderServerID, identity.ServerID)

	dialCtx, cancelDial := context.WithTimeout(ctx, 10*time.Second)
	conn, resp, err := t.dialer.DialContext(dialCtx, wsURL, headers)
	cancelDial()
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		if resp != nil && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) {
			return true, 0, err
		}
		return false, 0, err
	}
	conn.SetReadLimit(TunnelMaxFrameBytes)

	now := t.svc.nowFunc()
	nonce, err := GenerateChallenge128()
	if err != nil {
		_ = conn.Close()
		return false, 0, err
	}
	tsMS := now.UnixMilli()
	sig := pairing.SignPeerTunnelHello(
		identity.PrivateKey,
		identity.ServerID,
		peerRow.ServerID,
		peerRow.TrustRevision,
		tsMS,
		nonce,
	)
	localBotsRaw, _ := json.Marshal(t.svc.collectLocalBotSummaries(ctx))
	helloRaw, _ := json.Marshal(TunnelHelloPayload{
		DialerServerID:  identity.ServerID,
		TargetServerID:  peerRow.ServerID,
		TrustRevision:   peerRow.TrustRevision,
		TimestampUnixMS: tsMS,
		DialerNonce:     nonce,
		Signature:       sig,
		Bots:            localBotsRaw,
	})

	sessID := "ptun_out_" + strconv.FormatUint(t.seq.Add(1), 10)
	sess := newTunnelSession(sessID, peerRow.ID, peerRow.ServerID, peerRow.TrustRevision, true, conn, now)
	if err := sess.writeFrame(TunnelFrame{
		Type:      FrameTypeHello,
		TrustRev:  peerRow.TrustRevision,
		Timestamp: tsMS,
		Payload:   helloRaw,
	}); err != nil {
		_ = conn.Close()
		return false, 0, err
	}

	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	_, ackBytes, readErr := conn.ReadMessage()
	if readErr != nil {
		_ = conn.Close()
		return isFatalWSCloseError(readErr), 0, readErr
	}
	var ackFrame TunnelFrame
	if err := json.Unmarshal(ackBytes, &ackFrame); err != nil || ackFrame.Type != FrameTypeHelloAck {
		sess.closeWithCode(constants.WSCloseDeviceRevoked, "Invalid hello_ack")
		return true, 0, errors.New("invalid peer hello_ack frame")
	}
	var ack TunnelHelloAckPayload
	if err := json.Unmarshal(ackFrame.Payload, &ack); err != nil {
		sess.closeWithCode(constants.WSCloseDeviceRevoked, "Malformed hello_ack")
		return true, 0, err
	}
	if ack.ResponderServerID != peerRow.ServerID || ack.DialerServerID != identity.ServerID ||
		ack.DialerNonce != nonce || !pairing.IsValidChallenge(ack.ResponderNonce) || ack.ResponderNonce == nonce {
		sess.closeWithCode(constants.WSCloseDeviceRevoked, "Peer hello_ack mismatch")
		return true, 0, errors.New("peer hello_ack identity mismatch")
	}
	if ack.TrustRevision <= 0 || ack.TrustRevision != peerRow.TrustRevision {
		sess.closeWithCode(constants.WSCloseDeviceRevoked, "Stale or invalid responder trust_revision")
		return true, 0, errors.New("peer hello_ack trust_revision mismatch")
	}
	if !pairing.VerifyPeerTunnelAck(
		peerRow.PublicKey,
		ack.ResponderServerID,
		ack.DialerServerID,
		ack.TrustRevision,
		ack.DialerNonce,
		ack.ResponderNonce,
		ack.Signature,
	) {
		sess.closeWithCode(constants.WSCloseDeviceRevoked, "Invalid responder Ed25519 signature")
		return true, 0, errors.New("peer responder Ed25519 signature verification failed")
	}
	sess.trustRevision = ack.TrustRevision
	_ = conn.SetReadDeadline(time.Time{})

	t.recordPeerConnected(ctx, peerRow.ID, ack.Bots)
	if !t.attachSessionWithTieBreak(ctx, identity.ServerID, peerRow, sess) {
		return false, t.svc.cfg.HeartbeatInterval, nil
	}

	startedAt := t.svc.nowFunc()
	fatalClose := t.serveSession(ctx, peerRow.ID, sess)
	return fatalClose, t.svc.nowFunc().Sub(startedAt), nil
}

// attachSessionWithTieBreak deterministically converges simultaneous dual-outbound
// dials onto a single connection: the peer with lexicographically smaller
// server_id prefers outbound, while the larger server_id prefers inbound.
func (t *WSPeerTransport) attachSessionWithTieBreak(ctx context.Context, localServerID string, peerRow *model.PairedServer, incoming *tunnelSession) bool {
	preferOutbound := localServerID < peerRow.ServerID
	now := t.svc.nowFunc()

	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		incoming.closeWithCode(constants.WSCloseGoingAway, "Transport closed")
		return false
	}
	existing := t.sessions[peerRow.ID]
	if existing != nil && !existing.closed.Load() && now.Sub(existing.lastRecvTime()) <= t.svc.cfg.ReadTimeout {
		if existing.isOutbound == preferOutbound && incoming.isOutbound != preferOutbound {
			t.mu.Unlock()
			incoming.closeWithCode(constants.WSCloseNormal, "duplicate_tunnel_superseded")
			return false
		}
	}
	t.sessions[peerRow.ID] = incoming
	t.mu.Unlock()

	if existing != nil && existing != incoming {
		existing.closeWithCode(constants.WSCloseNormal, "duplicate_tunnel_replaced")
	}
	t.svc.onPeerTunnelConnected(ctx, peerRow.ID)
	return true
}

func (t *WSPeerTransport) detachIfCurrent(peerID string, sess *tunnelSession) bool {
	t.mu.Lock()
	cur := t.sessions[peerID]
	if cur == sess {
		delete(t.sessions, peerID)
		t.mu.Unlock()
		return true
	}
	t.mu.Unlock()
	return false
}

// serveSession runs the full-duplex read pump and heartbeat / sleep-jump
// watchdog until the connection closes or ctx cancels. Returns true if the
// remote peer closed the connection with fatal auth code 4401 or 4403.
func (t *WSPeerTransport) serveSession(ctx context.Context, peerID string, sess *tunnelSession) bool {
	hbDone := make(chan struct{})
	go func() {
		defer close(hbDone)
		t.runHeartbeatAndSleepWatchdog(ctx, sess)
	}()

	var fatalAuth bool
	for {
		_, raw, err := sess.conn.ReadMessage()
		if err != nil {
			fatalAuth = isFatalWSCloseError(err)
			break
		}
		now := t.svc.nowFunc()
		sess.touchRecv(now)

		var frame TunnelFrame
		if err := json.Unmarshal(raw, &frame); err != nil {
			continue
		}
		switch frame.Type {
		case FrameTypePing:
			_ = sess.writeFrame(TunnelFrame{
				Type:      FrameTypePong,
				Timestamp: now.UnixMilli(),
			})
		case FrameTypePong:
			t.touchPeerLastSeen(ctx, peerID, now)
		case FrameTypeResp:
			sess.pendingMu.Lock()
			waiter, ok := sess.pending[frame.ID]
			sess.pendingMu.Unlock()
			if ok {
				select {
				case waiter.ch <- frame:
				default:
				}
			}
		case FrameTypeReq:
			t.mu.Lock()
			if t.closed {
				t.mu.Unlock()
				continue
			}
			t.wg.Add(1)
			t.mu.Unlock()

			reqFrame := frame
			gopool.CtxGo(ctx, func() {
				defer t.wg.Done()
				resp := t.svc.handleInboundTunnelRequest(ctx, peerID, sess.peerServerID, reqFrame)
				_ = sess.writeFrame(resp)
			})
		}
	}

	closeCode := constants.WSCloseNormal
	closeReason := "tunnel_closed"
	if fatalAuth {
		closeCode = constants.WSCloseDeviceRevoked
		closeReason = "peer_revoked"
	}
	sess.closeWithCode(closeCode, closeReason)
	<-hbDone
	if t.detachIfCurrent(peerID, sess) {
		t.svc.onPeerTunnelDisconnected(ctx, peerID)
	}
	return fatalAuth
}

// recordHelloNonceIfFresh records (serverID, nonce) in a bounded TTL replay
// cache covering 2*maxHelloSkew (10 minutes). Must be called ONLY after
// Ed25519 signature verification succeeds so unauthenticated traffic cannot
// exhaust or poison the replay cache.
func (t *WSPeerTransport) recordHelloNonceIfFresh(serverID, nonce string, now time.Time) bool {
	key := serverID + "|" + nonce
	ttl := 2 * maxHelloSkew

	t.nonceMu.Lock()
	defer t.nonceMu.Unlock()
	if t.seenNonces == nil {
		t.seenNonces = make(map[string]time.Time)
	}
	if exp, exists := t.seenNonces[key]; exists && exp.After(now) {
		return false
	}
	if len(t.seenNonces) >= maxSeenHelloNonces {
		for k, exp := range t.seenNonces {
			if !exp.After(now) {
				delete(t.seenNonces, k)
			}
		}
		// If still at capacity under high legitimate churn, evict the earliest
		// expiring entry so memory remains strictly bounded.
		if len(t.seenNonces) >= maxSeenHelloNonces {
			var oldestKey string
			var oldestExp time.Time
			for k, exp := range t.seenNonces {
				if oldestKey == "" || exp.Before(oldestExp) {
					oldestKey = k
					oldestExp = exp
				}
			}
			if oldestKey != "" {
				delete(t.seenNonces, oldestKey)
			}
		}
	}
	t.seenNonces[key] = now.Add(ttl)
	return true
}

// runHeartbeatAndSleepWatchdog ticks every HeartbeatInterval (15s), enforces
// ReadTimeout (45s), and compares wall-clock delta against expected tick
// duration so waking from laptop lid-sleep immediately resets half-open TCP.
func (t *WSPeerTransport) runHeartbeatAndSleepWatchdog(ctx context.Context, sess *tunnelSession) {
	hbInterval := t.svc.cfg.HeartbeatInterval
	readTimeout := t.svc.cfg.ReadTimeout
	jumpThreshold := t.svc.cfg.SleepJumpThreshold

	prevWall := t.svc.nowFunc()
	ticker := time.NewTicker(hbInterval)
	defer ticker.Stop()

	for {
		select {
		case <-sess.doneCh:
			return
		case <-ctx.Done():
			sess.closeWithCode(constants.WSCloseGoingAway, "context_cancelled")
			return
		case <-ticker.C:
			curWall := t.svc.nowFunc()
			wallDelta := curWall.Sub(prevWall)
			prevWall = curWall

			if wallDelta > hbInterval+jumpThreshold {
				logger.Info(ctx, "peer tunnel resetting after system sleep wall-clock jump",
					"peer_id", sess.peerID, "wall_delta_ms", wallDelta.Milliseconds())
				sess.closeWithCode(constants.WSCloseGoingAway, "sleep_jump_reconnect")
				return
			}
			if curWall.Sub(sess.lastRecvTime()) > readTimeout {
				sess.closeWithCode(constants.WSCloseGoingAway, "heartbeat_timeout")
				return
			}
			if err := sess.writeFrame(TunnelFrame{
				Type:      FrameTypePing,
				Timestamp: curWall.UnixMilli(),
			}); err != nil {
				sess.closeWithCode(constants.WSCloseGoingAway, "ping_write_failed")
				return
			}
		}
	}
}

func (t *WSPeerTransport) computeJitteredBackoff(attempt int) time.Duration {
	base := t.svc.cfg.ReconnectMinBackoff
	maxB := t.svc.cfg.ReconnectMaxBackoff
	if attempt <= 0 {
		return jitterDuration(base)
	}
	shift := min(attempt, 6)
	d := base * time.Duration(1<<shift)
	if d > maxB || d <= 0 {
		d = maxB
	}
	return jitterDuration(d)
}

func jitterDuration(d time.Duration) time.Duration {
	if d <= 0 {
		return 50 * time.Millisecond
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return d
	}
	// Apply [0.8, 1.2) multiplicative jitter.
	frac := float64(binary.LittleEndian.Uint64(b[:])%400) / 1000.0
	factor := 0.8 + frac
	return time.Duration(float64(d) * factor)
}

func (t *WSPeerTransport) loadActivePeer(ctx context.Context, peerID string) (*model.PairedServer, error) {
	ps := t.svc.db.ReaderQuery.PairedServer
	return ps.WithContext(ctx).Where(ps.ID.Eq(peerID)).First()
}

func (t *WSPeerTransport) recordPeerConnected(ctx context.Context, peerID string, rawBots json.RawMessage) {
	nowISO := dal.FormatISO(t.svc.nowFunc())
	ps := t.svc.db.WriterQuery.PairedServer
	if len(rawBots) > 0 && string(rawBots) != "null" {
		_, _ = ps.WithContext(ctx).
			Where(ps.ID.Eq(peerID)).
			UpdateSimple(
				ps.LastSeenAt.Value(nowISO),
				ps.DisconnectedAt.Null(),
				ps.CachedBotsJSON.Value(string(rawBots)),
				ps.CachedBotsAt.Value(nowISO),
				ps.UpdatedAt.Value(nowISO),
			)
		return
	}
	_, _ = ps.WithContext(ctx).
		Where(ps.ID.Eq(peerID)).
		UpdateSimple(
			ps.LastSeenAt.Value(nowISO),
			ps.DisconnectedAt.Null(),
			ps.UpdatedAt.Value(nowISO),
		)
}

func (t *WSPeerTransport) touchPeerLastSeen(ctx context.Context, peerID string, now time.Time) {
	nowISO := dal.FormatISO(now)
	ps := t.svc.db.WriterQuery.PairedServer
	_, _ = ps.WithContext(ctx).
		Where(ps.ID.Eq(peerID)).
		UpdateSimple(ps.LastSeenAt.Value(nowISO), ps.UpdatedAt.Value(nowISO))
}

func buildPeerTunnelWSURL(endpoint string) (string, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(endpoint), "/"))
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("invalid peer endpoint %q", endpoint)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "ws":
		u.Scheme = "ws"
	case "https", "wss":
		u.Scheme = "wss"
	default:
		return "", fmt.Errorf("unsupported peer endpoint scheme %q", u.Scheme)
	}
	u.Path = "/v1/peers/tunnel"
	u.RawQuery = ""
	u.Fragment = ""
	return u.String(), nil
}

func extractBearerToken(raw string) (string, bool) {
	parts := strings.SplitN(strings.TrimSpace(raw), " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return "", false
	}
	tok := strings.TrimSpace(parts[1])
	return tok, tok != ""
}

func isFatalWSCloseError(err error) bool {
	var closeErr *websocket.CloseError
	if errors.As(err, &closeErr) {
		return closeErr.Code == constants.WSCloseDeviceRevoked || closeErr.Code == constants.WSCloseForbidden
	}
	return false
}

func writeCloseAndDrain(conn *websocket.Conn, code int, reason string) {
	msg := websocket.FormatCloseMessage(code, reason)
	_ = conn.WriteControl(websocket.CloseMessage, msg, time.Now().Add(time.Second))
	conn.SetReadLimit(64 * 1024)
	_ = conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	for range 4 {
		if _, _, err := conn.ReadMessage(); err != nil {
			break
		}
	}
	_ = conn.Close()
}

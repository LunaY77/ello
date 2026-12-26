package realtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gorilla/websocket"

	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/pty"
)

const (
	ptyWSCloseDrainTimeout            = 40 * time.Millisecond
	ptyWSCloseDrainMaxFrames          = 8
	ptyWSCloseDrainReadLimit          = 64 * 1024
	defaultPTYWSProcessIdleGracePolls = 2
)

// ptyWSConn serializes every WebSocket data frame, JSON control reply, Ping,
// Pong, and Close control frame for one interactive PTY connection through
// writeMu so concurrent PTY output, heartbeat pings, revocation kicks, and
// graceful shutdown never race on gorilla/websocket's writer state.
type ptyWSConn struct {
	connID   string
	deviceID string
	conn     *websocket.Conn

	writeMu        sync.Mutex
	closeFrameSent bool
	closeOnce      sync.Once
	closed         atomic.Bool
	cancel         context.CancelFunc

	activityCh      chan struct{}
	activityPending atomic.Bool
}

// markActivity records terminal I/O activity (PTY output, inbound input, or
// signal delivery) and wakes an idle-backed-off process-state poller without
// blocking the hot I/O path.
func (c *ptyWSConn) markActivity() {
	c.activityPending.Store(true)
	if c.activityCh == nil {
		return
	}
	select {
	case c.activityCh <- struct{}{}:
	default:
	}
}

func (c *ptyWSConn) sendBinary(data []byte, timeout time.Duration) error {
	if c.closed.Load() {
		return websocket.ErrCloseSent
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.closed.Load() || c.closeFrameSent {
		return websocket.ErrCloseSent
	}
	_ = c.conn.SetWriteDeadline(time.Now().Add(timeout))
	return c.conn.WriteMessage(websocket.BinaryMessage, data)
}

func (c *ptyWSConn) sendJSON(v any, timeout time.Duration) error {
	if c.closed.Load() {
		return websocket.ErrCloseSent
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.closed.Load() || c.closeFrameSent {
		return websocket.ErrCloseSent
	}
	_ = c.conn.SetWriteDeadline(time.Now().Add(timeout))
	return c.conn.WriteJSON(v)
}

func (c *ptyWSConn) sendPing(timeout time.Duration) error {
	if c.closed.Load() {
		return websocket.ErrCloseSent
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.closed.Load() || c.closeFrameSent {
		return websocket.ErrCloseSent
	}
	return c.conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(timeout))
}

func (c *ptyWSConn) sendPong(appData string, timeout time.Duration) error {
	if c.closed.Load() {
		return nil
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.closed.Load() || c.closeFrameSent {
		return nil
	}
	err := c.conn.WriteControl(websocket.PongMessage, []byte(appData), time.Now().Add(timeout))
	if errors.Is(err, websocket.ErrCloseSent) {
		return nil
	}
	return err
}

func (c *ptyWSConn) handlePeerClose(code int) error {
	c.closed.Store(true)
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if !c.closeFrameSent {
		c.closeFrameSent = true
		msg := websocket.FormatCloseMessage(code, "")
		_ = c.conn.WriteControl(websocket.CloseMessage, msg, time.Now().Add(time.Second))
	}
	return nil
}

func (c *ptyWSConn) sendCloseFrame(code int, reason string) {
	c.closed.Store(true)
	c.writeMu.Lock()
	if !c.closeFrameSent {
		c.closeFrameSent = true
		msg := websocket.FormatCloseMessage(code, reason)
		_ = c.conn.WriteControl(websocket.CloseMessage, msg, time.Now().Add(time.Second))
		if cw, ok := c.conn.NetConn().(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		}
	}
	c.writeMu.Unlock()
}

// gracefulCloseAfterExit writes a WebSocket Close control frame and briefly
// drains inbound peer frames per RFC 6455 before closing the underlying socket
// so unread bytes never trigger a TCP RST that drops the exit frame on Windows.
// Must only be called when no other goroutine is reading from c.conn.
func (c *ptyWSConn) gracefulCloseAfterExit(code int, reason string) {
	c.sendCloseFrame(code, reason)
	c.drainPeerClose()
	c.closeWithCode(code, reason)
}

func (c *ptyWSConn) drainPeerClose() {
	c.conn.SetReadLimit(ptyWSCloseDrainReadLimit)
	_ = c.conn.SetReadDeadline(time.Now().Add(ptyWSCloseDrainTimeout))
	for range ptyWSCloseDrainMaxFrames {
		if _, _, err := c.conn.ReadMessage(); err != nil {
			return
		}
	}
}

func (c *ptyWSConn) closeWithCode(code int, reason string) {
	c.closeOnce.Do(func() {
		c.closed.Store(true)
		if c.cancel != nil {
			c.cancel()
		}
		c.writeMu.Lock()
		if !c.closeFrameSent {
			c.closeFrameSent = true
			msg := websocket.FormatCloseMessage(code, reason)
			_ = c.conn.WriteControl(websocket.CloseMessage, msg, time.Now().Add(time.Second))
		}
		_ = c.conn.Close()
		c.writeMu.Unlock()
	})
}

func (g *PTYWSGateway) streamTerminalSession(ctx context.Context, pc *ptyWSConn, sess PTYSessionHandle) {
	// Route peer-initiated WebSocket Ping and Close control replies through
	// ptyWSConn.writeMu so no control frame bypasses serialized frame locking.
	pc.conn.SetPingHandler(func(appData string) error {
		return pc.sendPong(appData, g.writeTimeout)
	})
	pc.conn.SetCloseHandler(func(code int, _ string) error {
		return pc.handlePeerClose(code)
	})

	detach := sess.AttachClient()
	if detach != nil {
		defer detach()
	}

	sub := sess.Subscribe()
	defer sub.Cancel()

	if err := g.sendReplayAndMeta(pc, sess, sub.Replay); err != nil {
		return
	}
	if exitCode, exited := g.drainImmediateExit(pc, sub); exited {
		_ = pc.sendJSON(ptyExitFrame{Type: "exit", Code: exitCode}, g.writeTimeout)
		pc.gracefulCloseAfterExit(constants.WSCloseNormal, "")
		return
	}

	initActive, initLabel := sess.ForegroundProcessState(ctx)
	if err := pc.sendJSON(buildProcessFrame(initActive, initLabel), g.writeTimeout); err != nil {
		return
	}

	g.runDuplexLoops(ctx, pc, sess, sub, initActive, initLabel)
}

// drainImmediateExit non-blockingly flushes any events already buffered on
// sub.Events right after Subscribe. It only returns exited=true once an
// authoritative Exited event (or closed channel) is observed, ensuring trailing
// ConPTY output still draining on sub.Events is never skipped.
func (g *PTYWSGateway) drainImmediateExit(pc *ptyWSConn, sub *pty.Subscription) (int, bool) {
	for {
		select {
		case ev, ok := <-sub.Events:
			if !ok {
				return 0, true
			}
			if ev.Exited {
				return ev.ExitCode, true
			}
			if len(ev.Output) > 0 {
				if err := pc.sendBinary(ev.Output, g.writeTimeout); err != nil {
					return 0, false
				}
			}
		default:
			return 0, false
		}
	}
}

func (g *PTYWSGateway) sendReplayAndMeta(pc *ptyWSConn, sess PTYSessionHandle, replay []byte) error {
	for offset := 0; offset < len(replay); offset += g.replayChunkBytes {
		end := min(offset+g.replayChunkBytes, len(replay))
		if err := pc.sendBinary(replay[offset:end], g.writeTimeout); err != nil {
			return err
		}
	}
	cols, rows := sess.Size()
	return pc.sendJSON(ptyReplayDoneFrame{
		Type:       "replay_done",
		TerminalID: sess.ID(),
		Cols:       cols,
		Rows:       rows,
		Status:     sess.Status(),
	}, g.writeTimeout)
}

func (g *PTYWSGateway) runDuplexLoops(
	parentCtx context.Context,
	pc *ptyWSConn,
	sess PTYSessionHandle,
	sub *pty.Subscription,
	initActive bool,
	initLabel string,
) {
	loopCtx, loopCancel := context.WithCancel(parentCtx)
	defer loopCancel()

	pc.conn.SetReadLimit(g.maxInboundBytes)
	_ = pc.conn.SetReadDeadline(time.Now().Add(g.pingInterval + g.pongTimeout))
	pc.conn.SetPongHandler(func(string) error {
		return pc.conn.SetReadDeadline(time.Now().Add(g.pingInterval + g.pongTimeout))
	})

	var (
		loopWG     sync.WaitGroup
		exitSent   atomic.Bool
		readClosed atomic.Bool
	)
	loopWG.Add(4)

	gopool.CtxGo(loopCtx, func() {
		defer loopWG.Done()
		defer loopCancel()
		if g.pumpPTYToWS(loopCtx, pc, sess, sub) {
			exitSent.Store(true)
			pc.sendCloseFrame(constants.WSCloseNormal, "")
		}
	})
	gopool.CtxGo(loopCtx, func() {
		defer loopWG.Done()
		defer loopCancel()
		if g.pumpWSToPTY(loopCtx, pc, sess) {
			readClosed.Store(true)
		}
	})
	gopool.CtxGo(loopCtx, func() {
		defer loopWG.Done()
		g.pumpHeartbeatPings(loopCtx, pc)
	})
	gopool.CtxGo(loopCtx, func() {
		defer loopWG.Done()
		g.pumpProcessState(loopCtx, pc, sess, initActive, initLabel)
	})

	<-loopCtx.Done()
	if exitSent.Load() {
		// Give the peer a brief bounded window to read the queued exit + Close
		// frames and complete the RFC 6455 close handshake before closing the TCP
		// socket, preventing Windows loopback RST from discarding the exit frame.
		_ = pc.conn.SetReadDeadline(time.Now().Add(ptyWSCloseDrainTimeout))
		loopWG.Wait()
		if !readClosed.Load() {
			pc.drainPeerClose()
		}
		pc.closeWithCode(constants.WSCloseNormal, "")
		return
	}
	// Unblock ReadMessage immediately if another loop terminated first.
	_ = pc.conn.SetReadDeadline(time.Now())
	pc.closeWithCode(constants.WSCloseNormal, "")
	loopWG.Wait()
}

func (g *PTYWSGateway) pumpPTYToWS(ctx context.Context, pc *ptyWSConn, sess PTYSessionHandle, sub *pty.Subscription) bool {
	for {
		select {
		case <-ctx.Done():
			return g.flushPendingExit(pc, sess, sub)
		case ev, ok := <-sub.Events:
			done, exited := g.handlePTYStreamEvent(pc, sess, ev, ok)
			if done {
				return exited
			}
		}
	}
}

func (g *PTYWSGateway) flushPendingExit(pc *ptyWSConn, sess PTYSessionHandle, sub *pty.Subscription) bool {
	if pc.closed.Load() {
		return false
	}
	for {
		select {
		case ev, ok := <-sub.Events:
			done, exited := g.handlePTYStreamEvent(pc, sess, ev, ok)
			if done {
				return exited
			}
		default:
			return false
		}
	}
}

func (g *PTYWSGateway) handlePTYStreamEvent(pc *ptyWSConn, sess PTYSessionHandle, ev pty.StreamEvent, ok bool) (done, exited bool) {
	if !ok {
		if code, hasExited := sess.ExitCode(); hasExited {
			_ = pc.sendJSON(ptyExitFrame{Type: "exit", Code: code}, g.writeTimeout)
			return true, true
		}
		return true, false
	}
	if ev.Exited {
		_ = pc.sendJSON(ptyExitFrame{Type: "exit", Code: ev.ExitCode}, g.writeTimeout)
		return true, true
	}
	if len(ev.Output) > 0 {
		pc.markActivity()
		if err := pc.sendBinary(ev.Output, g.writeTimeout); err != nil {
			return true, false
		}
	}
	return false, false
}

func (g *PTYWSGateway) pumpWSToPTY(ctx context.Context, pc *ptyWSConn, sess PTYSessionHandle) bool {
	for {
		if ctx.Err() != nil {
			return false
		}
		msgType, payload, err := pc.conn.ReadMessage()
		if err != nil {
			return true
		}
		_ = pc.conn.SetReadDeadline(time.Now().Add(g.pingInterval + g.pongTimeout))
		if msgType == websocket.BinaryMessage {
			pc.markActivity()
			_, _ = sess.Write(payload)
			continue
		}
		if msgType == websocket.TextMessage {
			g.handleInboundText(pc, sess, string(payload))
		}
	}
}

func (g *PTYWSGateway) handleInboundText(pc *ptyWSConn, sess PTYSessionHandle, rawText string) {
	if strings.HasPrefix(rawText, "{") {
		var frame ptyControlFrame
		if err := json.Unmarshal([]byte(rawText), &frame); err == nil && len(frame.Type) > 0 {
			g.handleJSONControlFrame(pc, sess, frame)
			return
		}
	}
	pc.markActivity()
	_, _ = sess.Write([]byte(rawText))
}

func (g *PTYWSGateway) handleJSONControlFrame(pc *ptyWSConn, sess PTYSessionHandle, frame ptyControlFrame) {
	msgType, _ := decodeJSONString(frame.Type)
	switch msgType {
	case "ping":
		_ = pc.sendJSON(ptyPongFrame{Type: "pong"}, g.writeTimeout)
	case "pong":
		return
	case "input":
		data, ok := decodeJSONString(frame.Data)
		if !ok {
			g.sendErrorFrame(pc, "INVALID_INPUT", "input frame requires string 'data'.")
			return
		}
		pc.markActivity()
		_, _ = sess.Write([]byte(data))
	case "resize":
		cols, okC := decodePositiveIntRaw(frame.Cols)
		rows, okR := decodePositiveIntRaw(frame.Rows)
		if !okC || !okR {
			g.sendErrorFrame(pc, "INVALID_RESIZE", "resize frame requires positive integer 'cols' and 'rows'.")
			return
		}
		if err := sess.Resize(cols, rows); err != nil {
			g.sendErrorFrame(pc, "INVALID_RESIZE", err.Error())
		}
	case "signal":
		sig, ok := decodeJSONString(frame.Signal)
		if !ok || strings.TrimSpace(sig) == "" {
			g.sendErrorFrame(pc, "INVALID_SIGNAL", "signal frame requires non-empty string 'signal'.")
			return
		}
		pc.markActivity()
		if err := sess.SendSignal(pty.SignalName(strings.ToUpper(strings.TrimSpace(sig)))); err != nil {
			g.sendErrorFrame(pc, "INVALID_SIGNAL", err.Error())
		}
	default:
		g.sendErrorFrame(pc, "INVALID_FRAME", fmt.Sprintf("Unsupported control message type: %q", msgType))
	}
}

func (g *PTYWSGateway) sendErrorFrame(pc *ptyWSConn, code, message string) {
	_ = pc.sendJSON(ptyErrorFrame{
		Type:    "error",
		Code:    code,
		Message: message,
	}, g.writeTimeout)
}

func (g *PTYWSGateway) pumpHeartbeatPings(ctx context.Context, pc *ptyWSConn) {
	ticker := time.NewTicker(g.pingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := pc.sendPing(g.writeTimeout); err != nil {
				pc.closeWithCode(constants.WSCloseGoingAway, "Ping failed")
				return
			}
		}
	}
}

// pumpProcessState polls foreground process metadata using adaptive exponential
// backoff: active terminals poll at processPollInterval (default 250ms), silent
// terminals smoothly step back to processPollMaxInterval (default 3s), and any
// PTY input, output, or signal immediately restores agile polling.
func (g *PTYWSGateway) pumpProcessState(
	ctx context.Context,
	pc *ptyWSConn,
	sess PTYSessionHandle,
	lastActive bool,
	lastLabel string,
) {
	base := g.processPollInterval
	maxInterval := g.processPollMaxInterval
	interval := base
	silentPolls := 0

	timer := time.NewTimer(interval)
	defer timer.Stop()

	for {
		// Select on activityCh only once backed off past base; while polling at
		// base cadence, activityPending records activity without waking this
		// goroutine on every chunk during high-throughput terminal output.
		var wakeCh <-chan struct{}
		if interval > base {
			wakeCh = pc.activityCh
		}

		select {
		case <-ctx.Done():
			return
		case <-wakeCh:
			pc.activityPending.Store(false)
			silentPolls = 0
			interval = base
			timer.Reset(interval)
		case <-timer.C:
			if sess.Status() != "running" {
				return
			}
			// Drain any buffered wake token strictly BEFORE swapping activityPending
			// to false so a concurrent markActivity cannot lose its wakeup signal if
			// this iteration transitions into backoff.
			select {
			case <-pc.activityCh:
			default:
			}
			hadActivity := pc.activityPending.Swap(false)

			active, label := sess.ForegroundProcessState(ctx)
			changed := active != lastActive || label != lastLabel
			if changed {
				lastActive, lastLabel = active, label
				if err := pc.sendJSON(buildProcessFrame(active, label), g.writeTimeout); err != nil {
					return
				}
			}

			if hadActivity || changed {
				silentPolls = 0
				interval = base
			} else {
				if interval < maxInterval {
					silentPolls++
				}
				interval = nextProcessPollInterval(base, maxInterval, silentPolls)
			}
			timer.Reset(interval)
		}
	}
}

func nextProcessPollInterval(base, maxInterval time.Duration, silentPolls int) time.Duration {
	if base <= 0 || maxInterval <= base || silentPolls <= defaultPTYWSProcessIdleGracePolls {
		return base
	}
	interval := base
	for range silentPolls - defaultPTYWSProcessIdleGracePolls {
		if interval >= maxInterval/2 {
			return maxInterval
		}
		interval *= 2
	}
	if interval > maxInterval {
		return maxInterval
	}
	return interval
}

func buildProcessFrame(active bool, label string) ptyProcessFrame {
	frame := ptyProcessFrame{
		Type:   "process",
		Active: active,
	}
	if active && label != "" {
		frame.Label = label
	}
	return frame
}

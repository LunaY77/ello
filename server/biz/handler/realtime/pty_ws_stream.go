package realtime

import (
	"context"
	"encoding/json"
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

type ptyWSConn struct {
	connID   string
	deviceID string
	conn     *websocket.Conn
	hubEntry *wsEntry

	writeMu   sync.Mutex
	closeOnce sync.Once
	closed    atomic.Bool
	cancel    context.CancelFunc
}

func (c *ptyWSConn) sendBinary(data []byte, timeout time.Duration) error {
	if c.closed.Load() {
		return websocket.ErrCloseSent
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.closed.Load() {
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
	if c.closed.Load() {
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
	if c.closed.Load() {
		return websocket.ErrCloseSent
	}
	return c.conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(timeout))
}

func (c *ptyWSConn) closeWithCode(code int, reason string) {
	c.closeOnce.Do(func() {
		c.closed.Store(true)
		if c.cancel != nil {
			c.cancel()
		}
		c.writeMu.Lock()
		msg := websocket.FormatCloseMessage(code, reason)
		_ = c.conn.WriteControl(websocket.CloseMessage, msg, time.Now().Add(time.Second))
		_ = c.conn.Close()
		c.writeMu.Unlock()
	})
}

func (g *PTYWSGateway) streamTerminalSession(ctx context.Context, pc *ptyWSConn, sess PTYSessionHandle) {
	detach := sess.AttachClient()
	if detach != nil {
		defer detach()
	}

	sub := sess.Subscribe()
	defer sub.Cancel()

	if err := g.sendReplayAndMeta(pc, sess, sub.Replay); err != nil {
		return
	}
	if code, exited := sess.ExitCode(); exited {
		_ = pc.sendJSON(ptyExitFrame{Type: "exit", Code: code}, g.writeTimeout)
		return
	}

	initActive, initLabel := sess.ForegroundProcessState(ctx)
	if err := pc.sendJSON(buildProcessFrame(initActive, initLabel), g.writeTimeout); err != nil {
		return
	}

	g.runDuplexLoops(ctx, pc, sess, sub, initActive, initLabel)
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

	var loopWG sync.WaitGroup
	loopWG.Add(4)

	gopool.CtxGo(loopCtx, func() {
		defer loopWG.Done()
		defer loopCancel()
		g.pumpPTYToWS(loopCtx, pc, sub)
	})
	gopool.CtxGo(loopCtx, func() {
		defer loopWG.Done()
		defer loopCancel()
		g.pumpWSToPTY(loopCtx, pc, sess)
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
	// Unblock ReadMessage immediately if another loop terminated first.
	_ = pc.conn.SetReadDeadline(time.Now())
	pc.closeWithCode(constants.WSCloseNormal, "")
	loopWG.Wait()
}

func (g *PTYWSGateway) pumpPTYToWS(ctx context.Context, pc *ptyWSConn, sub *pty.Subscription) {
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-sub.Events:
			if !ok {
				return
			}
			if ev.Exited {
				_ = pc.sendJSON(ptyExitFrame{Type: "exit", Code: ev.ExitCode}, g.writeTimeout)
				return
			}
			if len(ev.Output) > 0 {
				if err := pc.sendBinary(ev.Output, g.writeTimeout); err != nil {
					return
				}
			}
		}
	}
}

func (g *PTYWSGateway) pumpWSToPTY(ctx context.Context, pc *ptyWSConn, sess PTYSessionHandle) {
	for {
		if ctx.Err() != nil {
			return
		}
		msgType, payload, err := pc.conn.ReadMessage()
		if err != nil {
			return
		}
		_ = pc.conn.SetReadDeadline(time.Now().Add(g.pingInterval + g.pongTimeout))
		if msgType == websocket.BinaryMessage {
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

func (g *PTYWSGateway) pumpProcessState(
	ctx context.Context,
	pc *ptyWSConn,
	sess PTYSessionHandle,
	lastActive bool,
	lastLabel string,
) {
	ticker := time.NewTicker(g.processPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if sess.Status() != "running" {
				return
			}
			active, label := sess.ForegroundProcessState(ctx)
			if active == lastActive && label == lastLabel {
				continue
			}
			lastActive, lastLabel = active, label
			if err := pc.sendJSON(buildProcessFrame(active, label), g.writeTimeout); err != nil {
				return
			}
		}
	}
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

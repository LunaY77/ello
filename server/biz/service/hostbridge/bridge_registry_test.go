package hostbridge

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/LunaY77/ello/server/pkg/errno"
)

type fakePeerConn struct {
	id          string
	deviceID    string
	role        string
	boundHostID string

	closed atomic.Bool
	inCh   chan []byte
	outCh  chan []byte

	mu        sync.Mutex
	closeCode int
	closeMsg  string
}

func newFakePeerConn(id, deviceID, role, boundHostID string) *fakePeerConn {
	return &fakePeerConn{
		id:          id,
		deviceID:    deviceID,
		role:        role,
		boundHostID: boundHostID,
		inCh:        make(chan []byte, 32),
		outCh:       make(chan []byte, 32),
	}
}

func (f *fakePeerConn) ID() string          { return f.id }
func (f *fakePeerConn) DeviceID() string    { return f.deviceID }
func (f *fakePeerConn) Role() string        { return f.role }
func (f *fakePeerConn) BoundHostID() string { return f.boundHostID }
func (f *fakePeerConn) IsClosed() bool      { return f.closed.Load() }

func (f *fakePeerConn) SendJSON(_ context.Context, payload any) error {
	if f.closed.Load() {
		return io.ErrClosedPipe
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	select {
	case f.outCh <- raw:
		return nil
	default:
		return io.ErrShortWrite
	}
}

func (f *fakePeerConn) ReadFrame() ([]byte, error) {
	msg, ok := <-f.inCh
	if !ok {
		return nil, io.EOF
	}
	return msg, nil
}

func (f *fakePeerConn) Close(code int, reason string) error {
	if f.closed.CompareAndSwap(false, true) {
		f.mu.Lock()
		f.closeCode = code
		f.closeMsg = reason
		f.mu.Unlock()
		close(f.inCh)
	}
	return nil
}

func (f *fakePeerConn) pushFrame(t *testing.T, frame RPCFrame) {
	t.Helper()
	raw, err := json.Marshal(frame)
	if err != nil {
		t.Fatalf("marshal frame: %v", err)
	}
	f.inCh <- raw
}

func (f *fakePeerConn) readSentFrame(t *testing.T) RPCFrame {
	t.Helper()
	raw := <-f.outCh
	var frame RPCFrame
	if err := json.Unmarshal(raw, &frame); err != nil {
		t.Fatalf("unmarshal sent frame: %v", err)
	}
	return frame
}

type recordingPublisher struct {
	mu         sync.Mutex
	hostDeltas []struct{ op, hostID string }
	toolDeltas []ToolDeltaEvent
}

func (p *recordingPublisher) PublishHostDelta(op string, info HostInfo, _ HostEventPayload) {
	p.mu.Lock()
	p.hostDeltas = append(p.hostDeltas, struct{ op, hostID string }{op: op, hostID: info.HostID})
	p.mu.Unlock()
}

func (p *recordingPublisher) PublishToolDelta(ev ToolDeltaEvent) {
	p.mu.Lock()
	p.toolDeltas = append(p.toolDeltas, ev)
	p.mu.Unlock()
}

func TestRegistry_HostHijackAndBindingAndHostIDSwitch(t *testing.T) {
	t.Parallel()

	pub := &recordingPublisher{}
	reg := NewRegistry(DefaultConfig(), pub)

	// 1. local_admin registers host-main (device_id == "").
	localAdmin := newFakePeerConn("conn-local", "", "local_admin", "")
	info, _, err := reg.Register(RegisterParams{
		HostID:       "host-main",
		Capabilities: []Capability{CapabilityWebviewBrowser, CapabilityLinuxShell},
	}, localAdmin)
	if err != nil {
		t.Fatalf("local_admin register: %v", err)
	}
	if info.LeaseEpoch != 1 {
		t.Fatalf("expected lease_epoch 1, got %d", info.LeaseEpoch)
	}

	// 2. Remote execution_node MUST NOT hijack local_admin's online host_id.
	attacker := newFakePeerConn("conn-attacker", "dev_evil", "execution_node", "")
	if _, _, err := reg.Register(RegisterParams{
		HostID:       "host-main",
		Capabilities: []Capability{CapabilityLinuxShell},
	}, attacker); err == nil {
		t.Fatal("expected execution_node hijack of local_admin host_id to fail")
	}

	// 3. execution_node with bound host_id cannot register another host_id.
	boundNode := newFakePeerConn("conn-bound", "dev_node1", "execution_node", "host-node1")
	if _, _, err := reg.Register(RegisterParams{
		HostID:       "host-other",
		Capabilities: []Capability{CapabilityLinuxShell},
	}, boundNode); err == nil {
		t.Fatal("expected mismatched bound host_id registration to fail")
	}

	// Register with its own bound host_id succeeds.
	node1Info, _, err := reg.Register(RegisterParams{
		HostID:       "host-node1",
		Capabilities: []Capability{CapabilityLinuxShell},
	}, boundNode)
	if err != nil || node1Info.HostID != "host-node1" {
		t.Fatalf("expected bound host registration to succeed, got %v", err)
	}

	// 4. Different execution_node device MUST NOT hijack host-node1.
	otherNode := newFakePeerConn("conn-node2", "dev_node2", "execution_node", "")
	if _, _, err := reg.Register(RegisterParams{
		HostID:       "host-node1",
		Capabilities: []Capability{CapabilityLinuxShell},
	}, otherNode); err == nil {
		t.Fatal("expected cross-device hijack of host-node1 to fail")
	}

	// 5. Same connection switching host_id emits deleted event for prev_host_id.
	if _, _, err := reg.Register(RegisterParams{
		HostID:       "host-renamed",
		Capabilities: []Capability{CapabilityWebviewBrowser},
	}, localAdmin); err != nil {
		t.Fatalf("same-conn host_id switch: %v", err)
	}
	if _, exists := reg.Get("host-main", false); exists {
		t.Fatal("expected old host-main to be removed after host_id switch")
	}
	foundOldDelete := false
	pub.mu.Lock()
	for _, ev := range pub.hostDeltas {
		if ev.op == "deleted" && ev.hostID == "host-main" {
			foundOldDelete = true
		}
	}
	pub.mu.Unlock()
	if !foundOldDelete {
		t.Fatal("expected host_bridge.deleted broadcast for prev_host_id host-main")
	}
}

func TestBridge_PerRPCTimeoutAndCancelNeverEvictsHealthyHost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		bridge := NewBridge(Config{
			HeartbeatTimeout: 45 * time.Second,
			RPCTimeout:       5 * time.Second,
		})
		peer := newFakePeerConn("conn-healthy", "dev_1", "execution_node", "host-1")

		serveDone := make(chan error, 1)
		go func() {
			serveDone <- bridge.ServeConnection(context.Background(), peer, peer)
		}()

		// Register host-1.
		regParams, _ := json.Marshal(RegisterParams{
			HostID:       "host-1",
			Capabilities: []Capability{CapabilityLinuxShell},
		})
		peer.pushFrame(t, RPCFrame{
			JSONRPC: "2.0",
			ID:      json.RawMessage(`"reg-1"`),
			Method:  "host.register",
			Params:  regParams,
		})
		regResp := peer.readSentFrame(t)
		if regResp.Error != nil {
			t.Fatalf("unexpected register error: %v", regResp.Error)
		}

		// Issue RPC #1 with canceled context; peer does NOT respond to #1.
		cancelCtx, cancel := context.WithCancel(context.Background())
		rpc1ErrCh := make(chan error, 1)
		go func() {
			_, err := bridge.CallHost(cancelCtx, "host-1", "slow.method", nil, 10*time.Second)
			rpc1ErrCh <- err
		}()
		_ = peer.readSentFrame(t) // server sent slow.method
		cancel()
		if err := <-rpc1ErrCh; !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}

		// Issue RPC #2 with short timeout; peer does NOT respond to #2.
		rpc2ErrCh := make(chan error, 1)
		go func() {
			_, err := bridge.CallHost(context.Background(), "host-1", "slow.timeout", nil, 200*time.Millisecond)
			rpc2ErrCh <- err
		}()
		_ = peer.readSentFrame(t)
		<-time.After(250 * time.Millisecond)
		synctest.Wait()
		if err := <-rpc2ErrCh; !errors.Is(err, errno.DesktopHostUnavailable) {
			t.Fatalf("expected timeout DesktopHostUnavailable, got %v", err)
		}

		// Host MUST still be healthy, registered, and serve RPC #3 cleanly.
		if _, ok := bridge.Registry().Get("host-1", false); !ok {
			t.Fatal("healthy host-1 was erroneously evicted after per-RPC cancel/timeout")
		}
		rpc3ResCh := make(chan json.RawMessage, 1)
		go func() {
			res, err := bridge.CallHost(context.Background(), "host-1", "fast.ping", nil, 5*time.Second)
			if err != nil {
				t.Errorf("RPC #3 failed on healthy host: %v", err)
			}
			rpc3ResCh <- res
		}()
		req3 := peer.readSentFrame(t)
		peer.pushFrame(t, RPCFrame{
			JSONRPC: "2.0",
			ID:      req3.ID,
			Result:  json.RawMessage(`{"pong":true}`),
		})
		got3 := <-rpc3ResCh
		if string(got3) != `{"pong":true}` {
			t.Fatalf("unexpected RPC #3 result: %s", string(got3))
		}

		_ = peer.Close(1000, "done")
		if err := <-serveDone; err != nil {
			t.Fatalf("ServeConnection returned error: %v", err)
		}
	})
}

func TestBridge_LeaseEpochMonotonic_StaleEpochDroppedAndChunkRedacted(t *testing.T) {
	t.Parallel()

	pub := &recordingPublisher{}
	bridge := NewBridge(DefaultConfig(), WithEventPublisher(pub))

	peer1 := newFakePeerConn("conn-1", "dev_same", "execution_node", "host-e")
	done1 := make(chan error, 1)
	go func() { done1 <- bridge.ServeConnection(context.Background(), peer1, peer1) }()

	regRaw, _ := json.Marshal(RegisterParams{HostID: "host-e", Capabilities: []Capability{CapabilityLinuxShell}})
	peer1.pushFrame(t, RPCFrame{JSONRPC: "2.0", ID: json.RawMessage(`"r1"`), Method: "host.register", Params: regRaw})
	resp1 := peer1.readSentFrame(t)
	var regRes1 RegisterResult
	_ = json.Unmarshal(resp1.Result, &regRes1)
	if regRes1.LeaseEpoch != 1 {
		t.Fatalf("expected epoch 1, got %d", regRes1.LeaseEpoch)
	}

	// Reconnect on peer2 with same device_id -> lease_epoch increments to 2.
	peer2 := newFakePeerConn("conn-2", "dev_same", "execution_node", "host-e")
	done2 := make(chan error, 1)
	go func() { done2 <- bridge.ServeConnection(context.Background(), peer2, peer2) }()

	peer2.pushFrame(t, RPCFrame{JSONRPC: "2.0", ID: json.RawMessage(`"r2"`), Method: "host.register", Params: regRaw})
	resp2 := peer2.readSentFrame(t)
	var regRes2 RegisterResult
	_ = json.Unmarshal(resp2.Result, &regRes2)
	if regRes2.LeaseEpoch != 2 {
		t.Fatalf("expected epoch 2, got %d", regRes2.LeaseEpoch)
	}

	// Stale epoch 1 heartbeat & unregister on peer1 MUST be ignored without removing peer2.
	staleEpoch := int64(1)
	hbRaw, _ := json.Marshal(HeartbeatParams{HostID: "host-e", LeaseEpoch: &staleEpoch})
	peer1.pushFrame(t, RPCFrame{JSONRPC: "2.0", ID: json.RawMessage(`"hb1"`), Method: "host.heartbeat", Params: hbRaw})
	hbResp := peer1.readSentFrame(t)
	var hbRes HeartbeatResult
	_ = json.Unmarshal(hbResp.Result, &hbRes)
	if !hbRes.Ignored {
		t.Fatalf("expected stale heartbeat ignored, got %+v", hbRes)
	}

	unregRaw, _ := json.Marshal(UnregisterParams{HostID: "host-e", LeaseEpoch: &staleEpoch})
	peer1.pushFrame(t, RPCFrame{JSONRPC: "2.0", ID: json.RawMessage(`"u1"`), Method: "host.unregister", Params: unregRaw})
	unregResp := peer1.readSentFrame(t)
	var unregRes UnregisterResult
	_ = json.Unmarshal(unregResp.Result, &unregRes)
	if !unregRes.Ignored {
		t.Fatalf("expected stale unregister ignored, got %+v", unregRes)
	}
	if epoch, ok := bridge.Registry().CurrentLeaseEpoch("host-e"); !ok || epoch != 2 {
		t.Fatalf("expected host-e to remain alive at epoch 2, got ok=%v epoch=%d", ok, epoch)
	}

	// Start ExecOnHost on epoch 2; send stale epoch 1 chunk (dropped) and epoch 2 chunk containing secret (redacted).
	var gotChunks []ExecChunkParams
	execDone := make(chan *ExecOutcome, 1)
	execErrCh := make(chan error, 1)
	go func() {
		out, err := bridge.ExecOnHost(context.Background(), ExecRequest{
			HostID:     "host-e",
			Capability: CapabilityLinuxShell,
			Action:     "run",
			Args:       ExecArgs{Command: "echo hi"},
			CallID:     "call-redact",
			SessionID:  "sess_1",
			OnChunk: func(_ context.Context, chunk ExecChunkParams) {
				gotChunks = append(gotChunks, chunk)
			},
		})
		if err != nil {
			execErrCh <- err
			return
		}
		execDone <- out
	}()

	startFrame := peer2.readSentFrame(t)
	peer2.pushFrame(t, RPCFrame{
		JSONRPC: "2.0",
		ID:      startFrame.ID,
		Result:  json.RawMessage(`{"accepted":true,"deduplicated":false}`),
	})

	// Stale epoch 1 chunk on peer1 must be dropped.
	staleChunk, _ := json.Marshal(ExecChunkParams{
		CallID:     "call-redact",
		LeaseEpoch: 1,
		Seq:        1,
		Stream:     ExecStreamStdout,
		Data:       "stale-data",
	})
	peer1.pushFrame(t, RPCFrame{JSONRPC: "2.0", ID: json.RawMessage(`"sc1"`), Method: "host.exec.chunk", Params: staleChunk})
	_ = peer1.readSentFrame(t)

	// Valid epoch 2 chunk with API key must be redacted.
	validChunk, _ := json.Marshal(ExecChunkParams{
		CallID:     "call-redact",
		LeaseEpoch: 2,
		Seq:        1,
		Stream:     ExecStreamStdout,
		Data:       "token=sk-proj-1234567890abcdefghijklmnop done",
	})
	peer2.pushFrame(t, RPCFrame{JSONRPC: "2.0", ID: json.RawMessage(`"vc1"`), Method: "host.exec.chunk", Params: validChunk})
	_ = peer2.readSentFrame(t)

	zero := 0
	finishRaw, _ := json.Marshal(ExecFinishParams{
		CallID:     "call-redact",
		LeaseEpoch: 2,
		Status:     ExecStatusOK,
		ExitCode:   &zero,
		Result:     json.RawMessage(`{"authorization":"Bearer secret-token-value-123456"}`),
		DurationMs: 10,
	})
	peer2.pushFrame(t, RPCFrame{JSONRPC: "2.0", ID: json.RawMessage(`"vf1"`), Method: "host.exec.finish", Params: finishRaw})
	_ = peer2.readSentFrame(t)

	select {
	case err := <-execErrCh:
		t.Fatalf("ExecOnHost failed: %v", err)
	case outcome := <-execDone:
		if strings.Contains(outcome.Stdout, "sk-proj-") {
			t.Fatalf("secret leaked in ExecOutcome.Stdout: %q", outcome.Stdout)
		}
		if !strings.Contains(outcome.Stdout, "[REDACTED]") {
			t.Fatalf("expected [REDACTED] in ExecOutcome.Stdout, got %q", outcome.Stdout)
		}
		if strings.Contains(string(outcome.Result), "secret-token-value-123456") {
			t.Fatalf("secret leaked in ExecOutcome.Result: %s", string(outcome.Result))
		}
		if len(gotChunks) != 1 {
			t.Fatalf("expected 1 valid chunk, got %d", len(gotChunks))
		}
	}

	_ = peer1.Close(1000, "done")
	_ = peer2.Close(1000, "done")
	if err := <-done1; err != nil {
		t.Fatalf("ServeConnection peer1 returned error: %v", err)
	}
	if err := <-done2; err != nil {
		t.Fatalf("ServeConnection peer2 returned error: %v", err)
	}
}

func TestBridge_CallHostEvictsStaleAndFailsInFlightExecsAtomically(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	clockFn := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}

	bridge := NewBridge(Config{HeartbeatTimeout: 10 * time.Second}, WithClock(clockFn))
	peer := newFakePeerConn("conn-stale", "dev_s", "execution_node", "host-stale")
	serveDone := make(chan error, 1)
	go func() { serveDone <- bridge.ServeConnection(context.Background(), peer, peer) }()

	regRaw, _ := json.Marshal(RegisterParams{HostID: "host-stale", Capabilities: []Capability{CapabilityLinuxShell}})
	peer.pushFrame(t, RPCFrame{JSONRPC: "2.0", ID: json.RawMessage(`"r1"`), Method: "host.register", Params: regRaw})
	_ = peer.readSentFrame(t)

	// Start an in-flight exec on host-stale.
	execErrCh := make(chan error, 1)
	go func() {
		_, err := bridge.ExecOnHost(context.Background(), ExecRequest{
			HostID:     "host-stale",
			Capability: CapabilityLinuxShell,
			Action:     "run",
			Args:       ExecArgs{Command: "sleep 60"},
			CallID:     "call-inflight",
		})
		execErrCh <- err
	}()
	startReq := peer.readSentFrame(t)
	peer.pushFrame(t, RPCFrame{JSONRPC: "2.0", ID: startReq.ID, Result: json.RawMessage(`{"accepted":true}`)})

	// Advance clock past heartbeat timeout.
	mu.Lock()
	now = now.Add(20 * time.Second)
	mu.Unlock()

	// CallHost detects stale host -> atomically unregisters, fails in-flight exec, closes peer.
	_, callErr := bridge.CallHost(context.Background(), "host-stale", "browser.ping", nil, time.Second)
	if !errors.Is(callErr, errno.DesktopHostUnavailable) {
		t.Fatalf("expected DesktopHostUnavailable on stale host, got %v", callErr)
	}
	if _, exists := bridge.Registry().Get("host-stale", true); exists {
		t.Fatal("expected stale host to be unregistered atomically")
	}
	if !peer.IsClosed() {
		t.Fatal("expected stale peer connection to be closed atomically")
	}

	execErr := <-execErrCh
	var discErr *HostDisconnectedError
	if !errors.As(execErr, &discErr) {
		t.Fatalf("expected in-flight exec to fail with HostDisconnectedError, got %v", execErr)
	}
	if err := <-serveDone; err != nil {
		t.Fatalf("ServeConnection returned error: %v", err)
	}
}

func TestRouter_StrictOnHostAndHeadlessDegrade(t *testing.T) {
	t.Parallel()

	bridge := NewBridge(DefaultConfig())
	router := NewRouter(bridge)

	// Computer use offline -> honest 503 DESKTOP_HOST_UNAVAILABLE.
	if _, err := router.ResolveComputerRoute(""); !errors.Is(err, errno.DesktopHostUnavailable) {
		t.Fatalf("expected DesktopHostUnavailable for offline computer_use, got %v", err)
	}

	// Register node-a with linux_shell only.
	peerA := newFakePeerConn("conn-a", "dev_a", "execution_node", "node-a")
	if _, _, err := bridge.Registry().Register(RegisterParams{
		HostID:       "node-a",
		Capabilities: []Capability{CapabilityLinuxShell},
	}, peerA); err != nil {
		t.Fatalf("register node-a: %v", err)
	}

	// Explicit --on node-b MUST NOT fall back to node-a!
	if _, err := router.ResolveExecRoute(CapabilityLinuxShell, "node-b"); !errors.Is(err, errno.DesktopHostUnavailable) {
		t.Fatalf("expected strict --on node-b miss to return 503, got %v", err)
	}

	// Browser route degrades to headless when no webview_browser host is online.
	decision, res, err := router.DispatchBrowser(
		context.Background(),
		"browser.open",
		nil,
		func(_ context.Context, _ string, _ any) (json.RawMessage, error) {
			return json.RawMessage(`{"mode":"headless"}`), nil
		},
		"local",
		false,
		"",
		time.Second,
	)
	if err != nil || decision.Target != BrowserTargetHeadless || string(res) != `{"mode":"headless"}` {
		t.Fatalf("expected headless degrade, got decision=%+v res=%s err=%v", decision, string(res), err)
	}
}

func TestBridge_RejectsCaseVariantTopLevelRPCFrame(t *testing.T) {
	t.Parallel()

	bridge := NewBridge(DefaultConfig())
	peer := newFakePeerConn("conn-case", "dev_case", "execution_node", "host-case")
	bc := newBridgeConn(peer)

	bridge.handleInboundFrame(
		context.Background(),
		bc,
		[]byte(`{"JSONRPC":"2.0","ID":"1","METHOD":"host.register","PARAMS":{"host_id":"host-case","capabilities":["local_fs"]}}`),
	)
	if _, exists := bridge.Registry().Get("host-case", true); exists {
		t.Fatal("expected case-variant top-level RPCFrame to be dropped without registering host")
	}
}

type panicClosePeerConn struct {
	*fakePeerConn
	panicOnReason string
	panicked      atomic.Bool
}

func (p *panicClosePeerConn) Close(code int, reason string) error {
	if reason == p.panicOnReason && p.panicked.CompareAndSwap(false, true) {
		panic("injected watchdog close panic")
	}
	return p.fakePeerConn.Close(code, reason)
}

func TestBridge_HeartbeatWatchdogRecoversPanicAndJoinsCleanly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		bridge := NewBridge(Config{
			HeartbeatTimeout: 150 * time.Millisecond,
			RPCTimeout:       time.Second,
		})
		peer := &panicClosePeerConn{
			fakePeerConn:  newFakePeerConn("conn-panic", "dev_panic", "execution_node", "host-panic"),
			panicOnReason: "context_cancelled",
		}

		ctx, cancel := context.WithCancel(context.Background())
		serveDone := make(chan error, 1)
		go func() {
			serveDone <- bridge.ServeConnection(ctx, peer, peer)
		}()

		synctest.Wait()
		cancel()
		synctest.Wait()

		if !peer.panicked.Load() {
			t.Fatal("expected watchdog to trigger injected panic on PeerConn.Close")
		}
		_ = peer.fakePeerConn.Close(1000, "test_done")
		if err := <-serveDone; err != nil {
			t.Fatalf("expected ServeConnection to exit cleanly after watchdog panic recovery, got %v", err)
		}
	})
}

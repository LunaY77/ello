package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	hertzapp "github.com/cloudwego/hertz/pkg/app"
	"github.com/gorilla/websocket"

	"github.com/LunaY77/ello/server/biz/handler/realtime"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

const (
	localAdminWSDeviceKey      = "__local_admin__"
	maxServerDiscoveryFileSize = 4096
)

// wsShutdownTracker coordinates graceful shutdown of all WebSocket handlers
// without any polling ticker: setting closing rejects new upgrades, Hub.CloseAllWS
// atomically rejects in-flight registrations and closes every live socket once,
// and closeAll waits directly on wg/ctx.
type wsShutdownTracker struct {
	closing atomic.Bool
	wg      sync.WaitGroup
}

func newWSShutdownTracker() *wsShutdownTracker {
	return &wsShutdownTracker{}
}

func (t *wsShutdownTracker) isClosing() bool {
	return t != nil && t.closing.Load()
}

func (t *wsShutdownTracker) closeAll(ctx context.Context, hub *realtime.Hub) {
	if t == nil {
		return
	}
	t.closing.Store(true)
	if hub != nil {
		hub.CloseAllWS(websocket.CloseGoingAway, "Server shutting down")
	}
	done := make(chan struct{})
	go func() {
		t.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

func wrapTrackedWSHandler(
	hub *realtime.Hub,
	tracker *wsShutdownTracker,
	authFn realtime.WSAuthenticator,
) hertzapp.HandlerFunc {
	inner := hub.DeviceWSHandler(makeTrackedWSAuth(tracker, authFn))
	return func(ctx context.Context, c *hertzapp.RequestContext) {
		if tracker == nil {
			inner(ctx, c)
			return
		}
		tracker.wg.Add(1)
		defer tracker.wg.Done()
		inner(ctx, c)
	}
}

func makeTrackedWSAuth(
	tracker *wsShutdownTracker,
	authFn realtime.WSAuthenticator,
) realtime.WSAuthenticator {
	return func(r *http.Request) (string, int, string) {
		if tracker.isClosing() {
			return "", websocket.CloseGoingAway, "Server shutting down"
		}
		devID, closeCode, reason := authFn(r)
		if closeCode != 0 && closeCode != constants.WSCloseNormal {
			return devID, closeCode, reason
		}
		if devID == "" {
			devID = localAdminWSDeviceKey
		}
		if tracker.isClosing() {
			return "", websocket.CloseGoingAway, "Server shutting down"
		}
		return devID, constants.WSCloseNormal, ""
	}
}

// Shutdown drains write traffic, stops the control-plane Hertz server,
// closes all live WS/SSE streams, reclaims PTY/workbench leases, closes SQLite
// pools, and flushes OTel telemetry.
func (a *App) Shutdown(ctx context.Context) error {
	a.Drain.SetDraining(true)
	var err error
	if a.started.CompareAndSwap(true, false) {
		err = a.Hertz.Shutdown(ctx)
	} else {
		if a.Listener != nil {
			_ = a.Listener.Close()
		}
	}
	a.closeRealtime(ctx)
	a.cleanupResources(ctx)
	return err
}

func (a *App) closeRealtime(ctx context.Context) {
	a.Drain.SetDraining(true)
	if a.Hub != nil {
		a.Hub.CancelAllStreams()
	}
	if a.wsTracker != nil {
		a.wsTracker.closeAll(ctx, a.Hub)
	}
	if a.domains != nil {
		a.domains.closeRealtime(ctx)
	}
}

func (a *App) cleanupResources(ctx context.Context) {
	a.shutdownOnce.Do(func() {
		a.closeRealtime(ctx)
		a.cleanupServerDiscoveryFile()
		// Clear the post-commit DB callback before waiting on reclaimWG in
		// closeAll: SetOnCommittedChange acquires DBPair.writePublishMu,
		// establishing a happens-before fence so no in-flight or subsequent
		// commit can invoke reclaimWG.Add(1) concurrently with reclaimWG.Wait().
		if a.DB != nil {
			a.DB.SetOnCommittedChange(nil)
		}
		if a.domains != nil {
			a.domains.closeAll(ctx)
		}
		if a.DB != nil {
			_ = a.DB.Close()
		}
		if a.shutdownTracer != nil {
			_ = a.shutdownTracer(context.WithoutCancel(ctx))
		}
	})
}

func (a *App) cleanupServerDiscoveryFile() {
	discPath := a.serverDiscoveryPath()
	if discPath == "" {
		return
	}
	if err := safefs.ValidateSecretFilePath(discPath); err != nil {
		return
	}
	parent := filepath.Dir(discPath)
	if err := safefs.AssertSafeParentDirChain(parent); err != nil {
		return
	}
	fi, err := os.Lstat(discPath)
	if err != nil {
		return
	}
	if err := safefs.AssertSafeRegularFile(discPath, fi); err != nil {
		return
	}
	root, err := os.OpenRoot(parent)
	if err != nil {
		return
	}
	defer func() { _ = root.Close() }()

	baseName := filepath.Base(discPath)
	f, err := root.Open(baseName)
	if err != nil {
		return
	}
	raw, readErr := io.ReadAll(io.LimitReader(f, maxServerDiscoveryFileSize+1))
	_ = f.Close()
	if readErr != nil || int64(len(raw)) > maxServerDiscoveryFileSize {
		return
	}
	var info serverDiscoveryFile
	if err := json.Unmarshal(raw, &info); err != nil {
		return
	}
	if info.PID == os.Getpid() {
		_ = root.Remove(baseName)
	}
}

func (b *domainBundle) closeRealtime(ctx context.Context) {
	if b == nil {
		return
	}
	if b.sessionHandler != nil {
		b.sessionHandler.CancelAllStreams(ctx)
	}
	if b.sessionSvc != nil && b.sessionSvc.Bus() != nil {
		b.sessionSvc.Bus().Close()
	}
	if b.ptyWSGateway != nil {
		_ = b.ptyWSGateway.Shutdown(ctx)
	}
	if b.hostBridge != nil {
		_ = b.hostBridge.Close(ctx)
	}
	if b.peerSvc != nil {
		_ = b.peerSvc.Close(ctx)
	}
}

func (b *domainBundle) closeAll(ctx context.Context) {
	if b == nil {
		return
	}
	b.closeRealtime(ctx)
	if b.localGHPoller != nil {
		b.localGHPoller.Stop()
	}
	if b.inboundBridge != nil {
		b.inboundBridge.Close()
	}
	if b.automationEngine != nil {
		b.automationEngine.Close()
	}
	if b.swarmSvc != nil {
		b.swarmSvc.Close()
	}
	if b.mailboxSvc != nil {
		b.mailboxSvc.Close()
	}
	if b.sessionSvc != nil {
		if b.sessionSvc.Scheduler() != nil {
			b.sessionSvc.Scheduler().CloseContext(ctx)
		}
		b.sessionSvc.CloseContext(ctx)
	}
	if b.connectorMgr != nil {
		_ = b.connectorMgr.Close(ctx)
	}
	if b.headlessPool != nil {
		_ = b.headlessPool.Close(ctx)
	}
	if b.workbenchSvc != nil {
		_ = b.workbenchSvc.ReclaimAll(ctx, "server_shutdown")
	}
	if b.terminalSvc != nil {
		_ = b.terminalSvc.Close()
	}
	if b.harnessRegistry != nil {
		_ = b.harnessRegistry.Close()
	}
	if b.runTokens != nil {
		b.runTokens.Clear()
	}
	// Drain any in-flight asynchronous lifecycle lease reclaim tasks before
	// cleanupResources closes SQLite pools.
	b.reclaimWG.Wait()
}

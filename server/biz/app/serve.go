package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

const (
	outboxRetrySweepInterval     = 5 * time.Second
	outboxRetrySweepBatchLimit   = 32
	acceptanceLeaseSweepInterval = 30 * time.Second
	dbMaintenanceSweepInterval   = 15 * time.Minute
	changeEventRetentionWindow   = 7 * 24 * time.Hour
)

// serverDiscoveryFile is atomically published to $ELLO_DATA_DIR/run/server.json
// when ello-server begins accepting traffic and removed on clean shutdown when
// the recorded PID matches the exiting process.
type serverDiscoveryFile struct {
	URL       string `json:"url"`
	PID       int    `json:"pid"`
	StartedAt string `json:"started_at"`
}

// Serve runs the unified control-plane Hertz server until ctx is cancelled,
// then performs graceful shutdown.
func (a *App) Serve(ctx context.Context) error {
	a.started.Store(true)
	bgCtx, cancelBG := context.WithCancel(ctx)
	var bgWG sync.WaitGroup
	stopBackground := func() {
		cancelBG()
		if a.domains != nil {
			if a.domains.localGHPoller != nil {
				a.domains.localGHPoller.Stop()
			}
			if a.domains.inboundBridge != nil {
				a.domains.inboundBridge.Close()
			}
		}
		bgWG.Wait()
	}
	defer stopBackground()

	if a.domains != nil && a.domains.automationEngine != nil {
		if err := a.domains.automationEngine.Start(ctx); err != nil {
			stopBackground()
			_ = a.Shutdown(context.WithoutCancel(ctx))
			return err
		}
	}
	runErrCh := make(chan error, 1)
	go func() { runErrCh <- a.Hertz.Run() }()

	if err := a.waitUntilAccepting(ctx, runErrCh); err != nil {
		stopBackground()
		_ = a.Shutdown(context.WithoutCancel(ctx))
		return err
	}
	a.startBackgroundMaintenance(bgCtx, &bgWG)
	if err := a.emitReady(); err != nil {
		stopBackground()
		_ = a.Shutdown(context.WithoutCancel(ctx))
		return err
	}

	select {
	case <-ctx.Done():
		stopBackground()
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		return a.Shutdown(shutdownCtx)
	case err := <-runErrCh:
		stopBackground()
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = a.Shutdown(shutdownCtx)
		return err
	}
}

func (a *App) startBackgroundMaintenance(ctx context.Context, wg *sync.WaitGroup) {
	if a == nil {
		return
	}
	if a.domains != nil {
		if a.domains.peerSvc != nil {
			if err := a.domains.peerSvc.Start(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("peer federation service startup error", "err", err)
			}
		}
		if a.domains.connectorMgr != nil {
			a.domains.connectorMgr.StartEnabled(ctx)
		}
		if a.domains.connectorOutbox != nil {
			if recovered, err := a.domains.connectorOutbox.RecoverOrphanSending(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("connector outbox orphan sending recovery error", "err", err)
			} else if recovered > 0 {
				slog.Info("recovered orphaned sending outbox items on startup", "count", recovered)
			}
		}
		if a.domains.localGHPoller != nil {
			a.domains.localGHPoller.Start(ctx)
		}
	}

	hasOutbox := a.domains != nil && a.domains.connectorOutbox != nil
	hasWB := a.domains != nil && a.domains.workbenchSvc != nil
	if !hasOutbox && !hasWB && a.DB == nil {
		return
	}
	wg.Add(1)
	gopool.CtxGo(ctx, func() {
		defer wg.Done()
		retryTicker := time.NewTicker(outboxRetrySweepInterval)
		defer retryTicker.Stop()
		leaseTicker := time.NewTicker(acceptanceLeaseSweepInterval)
		defer leaseTicker.Stop()
		maintenanceTicker := time.NewTicker(dbMaintenanceSweepInterval)
		defer maintenanceTicker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-retryTicker.C:
				if hasOutbox && (a.Drain == nil || !a.Drain.IsDraining()) {
					if _, err := a.domains.connectorOutbox.ProcessDueRetries(ctx, outboxRetrySweepBatchLimit); err != nil && ctx.Err() == nil {
						slog.Warn("connector outbox retry sweep error", "err", err)
					}
				}
			case <-leaseTicker.C:
				if hasWB && a.domains.workbenchSvc.ActiveLeaseCount() > 0 {
					a.domains.workbenchSvc.ReconcileExitedLeases(ctx, "")
					a.domains.workbenchSvc.ReclaimExpired(ctx)
				}
			case <-maintenanceTicker.C:
				a.runDBMaintenanceSweep(ctx)
			}
		}
	})
}

func (a *App) runDBMaintenanceSweep(ctx context.Context) {
	if a == nil || a.DB == nil || (a.Drain != nil && a.Drain.IsDraining()) {
		return
	}
	if _, err := a.DB.Idempotency().PurgeExpired(ctx); err != nil && ctx.Err() == nil {
		slog.Warn("idempotency key purge sweep error", "err", err)
	}
	cutoffISO := dal.FormatISO(a.DB.Now().Add(-changeEventRetentionWindow))
	if _, err := a.DB.ChangeEvents().PruneBefore(ctx, cutoffISO); err != nil && ctx.Err() == nil {
		slog.Warn("change event prune sweep error", "err", err)
	}
}

func (a *App) waitUntilAccepting(ctx context.Context, runErrCh <-chan error) error {
	return waitListenerAccepting(ctx, "tcp", a.Addr, runErrCh)
}

func waitListenerAccepting(ctx context.Context, network, addr string, runErrCh <-chan error) error {
	dialTarget := dialAddrForListenerCheck(network, addr)
	deadline := time.Now().Add(defaultReadyWaitTime)
	backoff := 5 * time.Millisecond
	const maxBackoff = 50 * time.Millisecond

	for {
		select {
		case err := <-runErrCh:
			if err != nil {
				return fmt.Errorf("hertz exited before ready: %w", err)
			}
			return errors.New("hertz exited before becoming ready")
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		conn, err := net.DialTimeout(network, dialTarget, 100*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return nil
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			break
		}
		wait := min(backoff, remaining)
		timer := time.NewTimer(wait)
		select {
		case err := <-runErrCh:
			timer.Stop()
			if err != nil {
				return fmt.Errorf("hertz exited before ready: %w", err)
			}
			return errors.New("hertz exited before becoming ready")
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
		backoff = min(backoff*2, maxBackoff)
	}
	return fmt.Errorf("timed out waiting for ello-server listener %s (%s)", addr, network)
}

// dialAddrForListenerCheck maps wildcard TCP bind addresses (0.0.0.0 / ::) to
// loopback targets so readiness probing works reliably across macOS, Linux, and
// Windows (where dialing 0.0.0.0 fails with WSAADDRNOTAVAIL).
func dialAddrForListenerCheck(network, addr string) string {
	if network != "tcp" {
		return addr
	}
	host, port, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return addr
	}
	switch host {
	case "", "0.0.0.0":
		return net.JoinHostPort("127.0.0.1", port)
	case "::":
		return net.JoinHostPort("::1", port)
	default:
		return addr
	}
}

func (a *App) emitReady() error {
	if err := a.writeServerDiscoveryFile(); err != nil {
		return err
	}
	ev := ReadyEvent{
		Event:        "server_listening",
		Addr:         a.Addr,
		URL:          a.BaseURL,
		APITokenPath: a.TokenPath,
		DatabasePath: a.databasePath,
		Version:      a.version,
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return fmt.Errorf("marshal ready event: %w", err)
	}
	if a.readyFile != "" {
		if err := os.MkdirAll(filepath.Dir(a.readyFile), 0o755); err != nil {
			return fmt.Errorf("create ready-file parent dir: %w", err)
		}
		tmpPath := a.readyFile + ".tmp"
		if err := os.WriteFile(tmpPath, append(raw, '\n'), 0o600); err != nil {
			return fmt.Errorf("write ready-file: %w", err)
		}
		if err := os.Rename(tmpPath, a.readyFile); err != nil {
			_ = os.Remove(tmpPath)
			return fmt.Errorf("publish ready-file: %w", err)
		}
	}
	if a.readyWriter != nil {
		_, _ = fmt.Fprintf(a.readyWriter, "%s\n", string(raw))
	}
	return nil
}

func (a *App) serverDiscoveryPath() string {
	if a == nil {
		return ""
	}
	dataDir := ""
	if a.domains != nil && strings.TrimSpace(a.domains.dataDir) != "" {
		dataDir = strings.TrimSpace(a.domains.dataDir)
	} else if strings.TrimSpace(a.TokenPath) != "" {
		dataDir = filepath.Dir(strings.TrimSpace(a.TokenPath))
	}
	if dataDir == "" {
		return ""
	}
	return filepath.Join(dataDir, "run", "server.json")
}

func (a *App) writeServerDiscoveryFile() error {
	discPath := a.serverDiscoveryPath()
	publicURL := normalizeLoopbackPublicURL(a.BaseURL)
	if discPath == "" || publicURL == "" {
		return nil
	}
	payload := serverDiscoveryFile{
		URL:       publicURL,
		PID:       os.Getpid(),
		StartedAt: dal.FormatISO(time.Now()),
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal server discovery file: %w", err)
	}
	if err := safefs.ReplaceFileAtomic(discPath, append(raw, '\n'), 0o600, true); err != nil {
		return fmt.Errorf("publish server discovery file: %w", err)
	}
	return nil
}

// normalizeLoopbackPublicURL converts a bound listener URL (including wildcard
// hosts 0.0.0.0 or ::) into a dialable loopback URL suitable for local CLI and
// subprocess discovery. Non-loopback or invalid URLs return "".
func normalizeLoopbackPublicURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "unix://") {
		return trimmed
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return ""
	}
	host := u.Hostname()
	port := u.Port()
	switch {
	case host == "0.0.0.0":
		host = "127.0.0.1"
	case host == "::":
		host = "::1"
	case !isLoopbackBindHost(host):
		return ""
	}
	if port != "" {
		u.Host = net.JoinHostPort(host, port)
	} else {
		u.Host = host
	}
	u.Scheme = scheme
	u.RawQuery = ""
	u.Fragment = ""
	return strings.TrimRight(u.String(), "/")
}

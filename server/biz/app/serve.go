package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

// Serve runs both the public Hertz server and the isolated local-only Internal
// Agent Bridge Hertz server until ctx is cancelled, then performs graceful shutdown.
func (a *App) Serve(ctx context.Context) error {
	a.started.Store(true)
	if a.domains != nil && a.domains.workflowEngine != nil {
		if err := a.domains.workflowEngine.Start(ctx); err != nil {
			_ = a.Shutdown(context.WithoutCancel(ctx))
			return err
		}
	}
	runErrCh := make(chan error, 2)
	go func() { runErrCh <- a.Hertz.Run() }()
	if a.InternalHertz != nil {
		go func() { runErrCh <- a.InternalHertz.Run() }()
	}

	if err := a.waitUntilAccepting(ctx, runErrCh); err != nil {
		_ = a.Shutdown(context.WithoutCancel(ctx))
		return err
	}
	if err := a.emitReady(); err != nil {
		_ = a.Shutdown(context.WithoutCancel(ctx))
		return err
	}

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		return a.Shutdown(shutdownCtx)
	case err := <-runErrCh:
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = a.Shutdown(shutdownCtx)
		return err
	}
}

func (a *App) waitUntilAccepting(ctx context.Context, runErrCh <-chan error) error {
	if err := waitListenerAccepting(ctx, "tcp", a.Addr, runErrCh); err != nil {
		return err
	}
	if a.InternalListener != nil {
		netKind := "tcp"
		if a.domains != nil && a.domains.internalUnixPath != "" {
			netKind = "unix"
		}
		if err := waitListenerAccepting(ctx, netKind, a.InternalAddr, runErrCh); err != nil {
			return err
		}
	}
	return nil
}

func waitListenerAccepting(ctx context.Context, network, addr string, runErrCh <-chan error) error {
	deadline := time.Now().Add(defaultReadyWaitTime)
	for time.Now().Before(deadline) {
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
		conn, err := net.DialTimeout(network, addr, 100*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return nil
		}
		runtime.Gosched()
	}
	return fmt.Errorf("timed out waiting for ello-server listener %s (%s)", addr, network)
}

func (a *App) emitReady() error {
	ev := ReadyEvent{
		Event:        "server_listening",
		Addr:         a.Addr,
		URL:          a.BaseURL,
		InternalAddr: a.InternalAddr,
		InternalURL:  a.InternalURL,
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

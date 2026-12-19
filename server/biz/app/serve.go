package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// serverDiscoveryFile is atomically published to $ELLO_DATA_DIR/run/server.json
// when ello-server begins accepting traffic and removed on clean shutdown when
// the recorded PID matches the exiting process.
type serverDiscoveryFile struct {
	URL       string `json:"url"`
	PID       int    `json:"pid"`
	StartedAt string `json:"started_at"`
}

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
	if err := a.writeServerDiscoveryFile(); err != nil {
		return err
	}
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
	runDir := filepath.Dir(discPath)
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		return fmt.Errorf("create server discovery dir: %w", err)
	}
	payload := serverDiscoveryFile{
		URL:       publicURL,
		PID:       os.Getpid(),
		StartedAt: time.Now().UTC().Format(time.RFC3339Nano),
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal server discovery file: %w", err)
	}
	tmpPath := fmt.Sprintf("%s.tmp.%d", discPath, os.Getpid())
	if err := os.WriteFile(tmpPath, append(raw, '\n'), 0o600); err != nil {
		return fmt.Errorf("write server discovery temp file: %w", err)
	}
	if err := os.Rename(tmpPath, discPath); err != nil {
		_ = os.Remove(tmpPath)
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

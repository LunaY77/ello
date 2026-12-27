//go:build live_l1

package live_test

import (
	"bufio"
	"bytes"
	"context"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/tests/live"
)

// TestUATRegressionGuard exercises two real dual-binary end-to-end invariants:
//  1. Invoking `ello --help` and core top-level subcommands with canary tokens
//     injected into the subprocess environment never prints any credential
//     substring to stdout or stderr.
//  2. Connecting to GET /v1/events/stream with a valid Bearer token against an
//     idle, freshly bootstrapped ello-server flushes HTTP 200 OK headers (and
//     the initial `:connected` comment frame) in under 500ms without waiting
//     for any business event or heartbeat tick, and tears down cleanly with
//     zero lingering child processes.
func TestUATRegressionGuard(t *testing.T) {
	t.Run("cli_help_zero_credential_leak", func(t *testing.T) {
		bins := resolveBinaries(t)
		homeDir := t.TempDir()
		elloHome := filepath.Join(homeDir, "ello-home")

		const (
			canaryToken    = "ert_canary_secret_never_print_7731"
			canaryAPIToken = "ert_canary_api_secret_7731"
			canaryRunToken = "ert_canary_run_secret_7731"
		)

		childEnv := live.CleanChildEnv(
			"HOME="+homeDir,
			"USERPROFILE="+homeDir,
			"ELLO_HOME="+elloHome,
			"ELLO_DATA_DIR="+elloHome,
			"ELLO_TOKEN="+canaryToken,
			"ELLO_API_TOKEN="+canaryAPIToken,
			"ELLO_RUN_TOKEN="+canaryRunToken,
		)

		helpTargets := [][]string{
			{"--help"},
			{"bot", "--help"},
			{"session", "--help"},
			{"items", "--help"},
			{"doctor", "--help"},
			{"devices", "--help"},
			{"worktree", "--help"},
			{"terminal", "--help"},
			{"events", "--help"},
			{"api", "--help"},
			{"skills", "--help"},
		}

		for _, args := range helpTargets {
			runCtx, cancel := context.WithTimeout(t.Context(), cliExecTimeout)
			cmd := exec.CommandContext(runCtx, bins.CLI, args...)
			cmd.Dir = homeDir
			cmd.Env = childEnv
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			err := cmd.Run()
			cancel()

			outStr := stdout.String()
			errStr := stderr.String()
			if err != nil {
				t.Fatalf("ello %v failed: %v (stdout=%s stderr=%s)", args, err, outStr, errStr)
			}
			if strings.TrimSpace(outStr) == "" {
				t.Fatalf("ello %v produced empty help stdout", args)
			}
			combined := outStr + "\n" + errStr
			for _, secret := range []string{canaryToken, canaryAPIToken, canaryRunToken} {
				if strings.Contains(combined, secret) {
					t.Fatalf("ello %v leaked canary credential into help output", args)
				}
			}
		}
	})

	t.Run("idle_events_stream_sub500ms_first_header_200_ok", func(t *testing.T) {
		srv := startLiveServer(t, liveServerOpts{})
		pid := srv.PID

		reqCtx, cancelReq := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancelReq()

		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, srv.BaseURL+"/v1/events/stream", nil)
		if err != nil {
			t.Fatalf("build GET /v1/events/stream request: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+srv.APIToken)
		req.Header.Set("Accept", "text/event-stream")

		client := &http.Client{
			Transport: &http.Transport{
				Proxy:             nil,
				DisableKeepAlives: true,
			},
		}

		start := time.Now()
		resp, err := client.Do(req)
		headerLatency := time.Since(start)
		if err != nil {
			t.Fatalf("GET /v1/events/stream failed after %s: %v", headerLatency, err)
		}
		defer func() { _ = resp.Body.Close() }()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /v1/events/stream status = %d, want 200", resp.StatusCode)
		}
		if headerLatency >= 500*time.Millisecond {
			t.Fatalf("idle GET /v1/events/stream first-response latency = %s, want < 500ms", headerLatency)
		}
		if ct := resp.Header.Get("Content-Type"); !strings.Contains(strings.ToLower(ct), "text/event-stream") {
			t.Fatalf("GET /v1/events/stream Content-Type = %q, want text/event-stream", ct)
		}

		lineCh := make(chan string, 1)
		errCh := make(chan error, 1)
		go func() {
			line, rErr := bufio.NewReader(resp.Body).ReadString('\n')
			if rErr != nil {
				errCh <- rErr
				return
			}
			lineCh <- strings.TrimSpace(line)
		}()

		select {
		case firstLine := <-lineCh:
			if !strings.HasPrefix(firstLine, ":") {
				t.Fatalf("expected initial SSE comment frame on idle bus, got %q", firstLine)
			}
		case rErr := <-errCh:
			t.Fatalf("read initial SSE frame: %v", rErr)
		case <-time.After(500 * time.Millisecond):
			t.Fatal("timed out waiting <500ms for initial SSE comment frame")
		}

		cancelReq()
		_ = resp.Body.Close()
		srv.Stop(t)
		if isProcessAlive(pid) {
			t.Fatalf("ello-server pid=%d still alive after Stop", pid)
		}
		t.Logf("UAT_REGRESSION_GUARD_VERIFIED pid=%d idle_sse_header_latency=%s", pid, headerLatency)
	})
}

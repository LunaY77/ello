//go:build live_l1

package live_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func runCLIWithExitCode(t *testing.T, cliBin, workDir string, env map[string]string, args ...string) (stdout, stderr string, exitCode int) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), cliBin, args...)
	cmd.Dir = workDir
	cmd.Env = withEnvOverrides(minimalSystemEnv(os.Environ()), env)
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return outBuf.String(), errBuf.String(), exitErr.ExitCode()
		}
		t.Fatalf("exec %q %v failed unexpectedly: %v", cliBin, args, err)
	}
	return outBuf.String(), errBuf.String(), 0
}

// TestL1CLIAXCoreAndCommands verifies the AX-First CLI defenses and standalone
// control-plane command set against real compiled ello-server and ello binaries
// inside an isolated temporary ELLO_HOME bound to 127.0.0.1:0.
func TestL1CLIAXCoreAndCommands(t *testing.T) {
	ctx := t.Context()

	llmServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"id\":\"cmpl-ax-1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"local/live-ax-model\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"ax-live-ack\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer llmServer.Close()

	homeDir := t.TempDir()
	elloHome := filepath.Join(homeDir, "ello-home")
	if err := os.MkdirAll(elloHome, 0o700); err != nil {
		t.Fatalf("mkdir elloHome: %v", err)
	}
	modelsJSON := fmt.Sprintf(`{
  "default": "local/live-ax-model",
  "base_url": %q,
  "api_key": "sk-live-ax-test-key-123456",
  "models": [
    {"id": "local/live-ax-model", "name": "Live AX Model", "context": 128000, "output": 4096, "images": false, "efforts": []}
  ]
}`, llmServer.URL+"/v1")
	if err := os.WriteFile(filepath.Join(elloHome, "models.json"), []byte(modelsJSON), 0o600); err != nil {
		t.Fatalf("write models.json: %v", err)
	}

	srv := startLiveServer(t, liveServerOpts{
		HomeDir:  homeDir,
		ElloHome: elloHome,
	})
	hostEnv := isolatedEnvMap(srv.HomeDir, srv.ElloHome)

	// 1. `ello doctor --ping` returns exit code 0 and fixed JSON schema via auto-discovered run/server.json.
	docOut, docErr, code := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, hostEnv, "doctor", "--ping")
	if code != 0 {
		t.Fatalf("ello doctor --ping exit=%d want 0 (stdout=%s stderr=%s)", code, docOut, docErr)
	}
	var docResp struct {
		OK          bool   `json:"ok"`
		Mode        string `json:"mode"`
		BaseURL     string `json:"base_url"`
		Credentials struct {
			Source  string `json:"source"`
			Present bool   `json:"present"`
		} `json:"credentials"`
		Server struct {
			Checked   bool `json:"checked"`
			Reachable bool `json:"reachable"`
		} `json:"server"`
		Checks []struct {
			Name   string `json:"name"`
			OK     bool   `json:"ok"`
			Detail string `json:"detail"`
		} `json:"checks"`
	}
	if err := json.Unmarshal([]byte(docOut), &docResp); err != nil || !docResp.OK || docResp.Mode != "host" || !docResp.Server.Reachable || !docResp.Credentials.Present || docResp.BaseURL != srv.BaseURL {
		t.Fatalf("unexpected ello doctor --ping JSON: %+v err=%v raw=%s", docResp, err, docOut)
	}
	if _, gitErr := exec.LookPath("git"); gitErr == nil {
		gitOK := false
		for _, chk := range docResp.Checks {
			if chk.Name == "git" && chk.OK {
				gitOK = true
				break
			}
		}
		if !gitOK {
			t.Fatalf("expected git check ok=true when minimalSystemEnv preserves PATH, got: %s", docOut)
		}
	}

	// 2. `ello token` and `ello devices list` in Agent Run context MUST fail with exit code 3 + auth.host_token_required.
	agentEnv := isolatedEnvMap(srv.HomeDir, srv.ElloHome)
	agentEnv["ELLO_URL"] = srv.BaseURL
	agentEnv["ELLO_SESSION_ID"] = "sess_agent_guard"
	agentEnv["ELLO_BOT_ID"] = "bot_agent_guard"
	agentEnv["ELLO_RUN_TOKEN"] = "ert_dummy_guard_token"
	for _, cmdArgs := range [][]string{{"token"}, {"devices", "list"}, {"logs"}} {
		out, errOut, c := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, agentEnv, cmdArgs...)
		if c != 3 {
			t.Fatalf("Agent Run %v: exit=%d want 3 (stdout=%s stderr=%s)", cmdArgs, c, out, errOut)
		}
		if !strings.Contains(errOut, `"auth.host_token_required"`) {
			t.Fatalf("Agent Run %v: expected auth.host_token_required in RFC 9457 stderr, got: %s", cmdArgs, errOut)
		}
	}

	// 3. `ello swarm` does not exist (exit 2), `ello delegate status --swarm-id` fails (exit 2).
	if _, _, c := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, hostEnv, "swarm", "status"); c != 2 {
		t.Fatalf("ello swarm status exit=%d, want 2", c)
	}
	if _, _, c := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, hostEnv, "delegate", "status", "--swarm-id", "swm_1"); c != 2 {
		t.Fatalf("ello delegate status --swarm-id exit=%d, want 2", c)
	}

	// 4. Untrusted input (`..` and control chars) -> exit 2; `--dry-run` -> exit 0 without contacting server.
	if _, _, c := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, hostEnv, "items", "show", "../etc/passwd"); c != 2 {
		t.Fatalf("path traversal items show exit=%d, want 2", c)
	}
	if _, _, c := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, hostEnv, "items", "create", "--title", "bad\x07title"); c != 2 {
		t.Fatalf("control-char items create exit=%d, want 2", c)
	}
	dryEnv := isolatedEnvMap(srv.HomeDir, srv.ElloHome)
	dryEnv["ELLO_URL"] = "http://127.0.0.1:1" // unreachable port proves zero network I/O
	dryOut, dryErr, c := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, dryEnv, "items", "create", "--title", "Dry Test", "--dry-run")
	if c != 0 || !strings.Contains(dryOut, `"dry_run":true`) {
		t.Fatalf("--dry-run failed: exit=%d stdout=%s stderr=%s", c, dryOut, dryErr)
	}

	// 5. Empty `ello items list` preserves `"items":[]` and `"has_more":false`.
	listOut, listErr, c := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, hostEnv, "items", "list")
	if c != 0 || !strings.Contains(listOut, `"items":[]`) || !strings.Contains(listOut, `"has_more":false`) {
		t.Fatalf("empty ello items list = (exit=%d out=%s err=%s)", c, listOut, listErr)
	}

	// 6. Standalone host `ello bot create`, `ello session new`, `ello session send`, `ello session stop`,
	//    `ello worktree ps`, and `ello terminal run --wait-exit --command 'exit 7'` (exit 1 + command_ok:false, exit_code:7).
	botOut, botErr, c := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, hostEnv,
		"bot", "create", "--name", "AXStandaloneBot", "--role", "Standalone L1 Bot", "--engine", "native",
	)
	if c != 0 || !strings.Contains(botOut, `"AXStandaloneBot"`) {
		t.Fatalf("standalone ello bot create = (exit=%d out=%s err=%s)", c, botOut, botErr)
	}

	sessOut, sessErr, c := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, hostEnv,
		"session", "new", "--bot", "AXStandaloneBot", "--title", "Standalone AX Session",
	)
	if c != 0 {
		t.Fatalf("standalone ello session new = (exit=%d out=%s err=%s)", c, sessOut, sessErr)
	}
	var createdSess struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(sessOut), &createdSess); err != nil || createdSess.ID == "" {
		t.Fatalf("decode session new output: %v (%s)", err, sessOut)
	}

	sendOut, sendErr, c := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, hostEnv,
		"session", "send", createdSess.ID, "--body", "Ping standalone", "--behavior", "queue", "--idempotency-key", "l1-ax-send-1",
	)
	if c != 0 || !strings.Contains(sendOut, `"ok":true`) {
		t.Fatalf("standalone ello session send = (exit=%d out=%s err=%s)", c, sendOut, sendErr)
	}

	stopOut, stopErr, c := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, hostEnv,
		"session", "stop", createdSess.ID,
	)
	if c != 0 || !strings.Contains(stopOut, `"ok":true`) {
		t.Fatalf("standalone ello session stop = (exit=%d out=%s err=%s)", c, stopOut, stopErr)
	}

	psOut, psErr, c := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, hostEnv, "worktree", "ps")
	if c != 0 || !strings.Contains(psOut, `"items":`) {
		t.Fatalf("standalone ello worktree ps = (exit=%d out=%s err=%s)", c, psOut, psErr)
	}

	termOut, termErr, c := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, hostEnv,
		"terminal", "run", "--bot", "AXStandaloneBot", "--session", createdSess.ID,
		"--command", "exit 7", "--wait-exit", "--timeout", "15",
	)
	if c != 1 {
		t.Fatalf("terminal run --wait-exit 'exit 7': exit=%d want 1 (stdout=%s stderr=%s)", c, termOut, termErr)
	}
	var termRes struct {
		CommandOK *bool `json:"command_ok"`
		ExitCode  *int  `json:"exit_code"`
	}
	if err := json.Unmarshal([]byte(termOut), &termRes); err != nil || termRes.CommandOK == nil || *termRes.CommandOK || termRes.ExitCode == nil || *termRes.ExitCode != 7 {
		t.Fatalf("terminal run exit 7 JSON mismatch: %+v err=%v raw=%s", termRes, err, termOut)
	}

	_ = ctx
	pid := srv.PID
	srv.Stop(t)
	if isProcessAlive(pid) {
		t.Fatalf("ello-server pid=%d still alive after Stop", pid)
	}
	removeDeadline := time.Now().Add(5 * time.Second)
	for {
		err := os.RemoveAll(elloHome)
		if err == nil {
			break
		}
		if time.Now().After(removeDeadline) {
			t.Fatalf("remove isolated ELLO_HOME %s: %v", elloHome, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, err := os.Stat(elloHome); !os.IsNotExist(err) {
		t.Fatalf("isolated ELLO_HOME %s still exists after cleanup", elloHome)
	}
	t.Logf("L1_CLI_AX_CORE_VERIFIED PID_CLEANUP_VERIFIED pid=%d TMP_HOME_CLEANUP_VERIFIED path=%s base_url=%s\ndoctor=%s\nitems_list=%s\nworktree_ps=%s\nsession_new=%s\nsession_send=%s\nsession_stop=%s\nterminal_exit7=%s\ndry_run=%s",
		pid, elloHome, srv.BaseURL,
		strings.TrimSpace(docOut),
		strings.TrimSpace(listOut),
		strings.TrimSpace(psOut),
		strings.TrimSpace(sessOut),
		strings.TrimSpace(sendOut),
		strings.TrimSpace(stopOut),
		strings.TrimSpace(termOut),
		strings.TrimSpace(dryOut),
	)
}

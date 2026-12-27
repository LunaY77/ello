//go:build live_l1

package live_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestL1CLISkillsBundledAndCapabilityGate exercises `ello skills` end-to-end
// against real compiled ello-server and ello binaries in an isolated temporary
// ELLO_HOME bound to 127.0.0.1:0:
//  1. 100% offline: `ello skills list`, `ello skills get ello` (raw Markdown,
//     desktop-ui hidden), `--references`, `--reference mail-and-delegate`, `ello-help`,
//     and unknown reference (exit 4).
//  2. Live online probe: `/healthz`, `/v1/health`, and `/v1/auth/whoami` expose
//     `desktop_online`; simulating a `?client=gui` SSE subscriber toggles
//     `desktop_online=true` and reveals the `desktop-ui` (`ello open`) block.
//  3. Live Native Agent Run (`ert_` token): `ello skills get` automatically
//     strips `host-admin` sections and keeps `bot-session` sections with zero
//     secret leakage.
//  4. `ello skills install` & `update`: `--dry-run` zero writes, install writing
//     `.ello-managed-files.json`, safe skip on local edits, `--force` atomic
//     backup into `<ELLO_HOME>/skill-backups/<timestamp>/`, and symlink rejection.
//  5. Clean stop with PID_CLEANUP_VERIFIED and TMP_HOME_CLEANUP_VERIFIED.
func TestL1CLISkillsBundledAndCapabilityGate(t *testing.T) {
	ctx := t.Context()

	var (
		mu         sync.Mutex
		turnCount  int
		toolResult string
		bashCmd    string
		runBash    bool
		doneCh     = make(chan struct{})
		doneOnce   sync.Once
	)

	llmServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		shouldBash := runBash
		cmdToRun := bashCmd
		turn := 0
		if shouldBash {
			turnCount++
			turn = turnCount
			if turn >= 2 {
				var reqPayload struct {
					Messages []struct {
						Role    string `json:"role"`
						Content any    `json:"content"`
					} `json:"messages"`
				}
				if uErr := json.Unmarshal(body, &reqPayload); uErr == nil {
					for _, m := range reqPayload.Messages {
						if m.Role == "tool" {
							if s, ok := m.Content.(string); ok {
								toolResult += s
							} else if raw, mErr := json.Marshal(m.Content); mErr == nil {
								toolResult += string(raw)
							}
						}
					}
				}
			}
		}
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)

		if shouldBash && turn == 1 {
			toolArgsBytes, _ := json.Marshal(map[string]any{
				"command": cmdToRun,
				"timeout": 45,
			})
			chunk1, _ := json.Marshal(map[string]any{
				"id":      "chatcmpl-skills-agent-1",
				"object":  "chat.completion.chunk",
				"created": 1,
				"model":   "local/live-skills-model",
				"choices": []map[string]any{
					{
						"index": 0,
						"delta": map[string]any{
							"role": "assistant",
							"tool_calls": []map[string]any{
								{
									"index": 0,
									"id":    "call_skills_probe",
									"type":  "function",
									"function": map[string]any{
										"name":      "bash",
										"arguments": string(toolArgsBytes),
									},
								},
							},
						},
						"finish_reason": "tool_calls",
					},
				},
			})
			_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", chunk1)
			if flusher != nil {
				flusher.Flush()
			}
			return
		}

		chunk := `{"id":"chatcmpl-skills-ok","object":"chat.completion.chunk","created":2,"model":"local/live-skills-model","choices":[{"index":0,"delta":{"role":"assistant","content":"skills-live-ok"},"finish_reason":"stop"}]}`
		_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", chunk)
		if flusher != nil {
			flusher.Flush()
		}
		if shouldBash {
			doneOnce.Do(func() { close(doneCh) })
		}
	}))
	defer llmServer.Close()

	homeDir := t.TempDir()
	elloHome := filepath.Join(homeDir, "ello-home")
	if err := os.MkdirAll(elloHome, 0o700); err != nil {
		t.Fatalf("mkdir elloHome: %v", err)
	}
	modelsJSON := fmt.Sprintf(`{
  "default": "local/live-skills-model",
  "base_url": %q,
  "api_key": "sk-live-skills-test-key-123456",
  "models": [
    {"id": "local/live-skills-model", "name": "Live Skills Model", "context": 128000, "output": 4096, "images": false, "efforts": []}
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

	// 1. 100% offline skills commands (unreachable ELLO_URL, no server contact).
	offlineEnv := isolatedEnvMap(srv.HomeDir, filepath.Join(t.TempDir(), "offline-empty-home"))
	offlineEnv["ELLO_URL"] = "http://127.0.0.1:1"

	listOut, listErr, code := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, offlineEnv, "skills", "list")
	if code != 0 || listErr != "" || !strings.Contains(listOut, `"ello"`) || !strings.Contains(listOut, `"ello-help"`) {
		t.Fatalf("offline ello skills list = (exit=%d out=%s err=%s)", code, listOut, listErr)
	}

	offlineGuide, offlineGuideErr, code := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, offlineEnv, "skills", "get", "ello")
	if code != 0 || offlineGuideErr != "" {
		t.Fatalf("offline ello skills get ello = (exit=%d out=%s err=%s)", code, offlineGuide, offlineGuideErr)
	}
	if strings.HasPrefix(strings.TrimSpace(offlineGuide), "{") || !strings.Contains(offlineGuide, "# Ello CLI Live Guide") {
		t.Fatalf("expected raw Markdown guide offline, got:\n%s", offlineGuide)
	}
	if strings.Contains(offlineGuide, "ello open file") {
		t.Fatalf("expected desktop-ui block hidden offline:\n%s", offlineGuide)
	}

	refsOut, refsErr, code := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, offlineEnv, "skills", "get", "ello", "--references")
	if code != 0 || refsErr != "" || !strings.Contains(refsOut, "mail-and-delegate") || !strings.Contains(refsOut, "automations-and-events") {
		t.Fatalf("offline ello skills get ello --references = (exit=%d out=%s err=%s)", code, refsOut, refsErr)
	}

	mailRef, mailRefErr, code := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, offlineEnv, "skills", "get", "ello", "--reference", "mail-and-delegate")
	if code != 0 || mailRefErr != "" || !strings.Contains(mailRef, "ello mail send") {
		t.Fatalf("offline ello skills get --reference mail-and-delegate = (exit=%d out=%s err=%s)", code, mailRef, mailRefErr)
	}

	helpGuide, helpGuideErr, code := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, offlineEnv, "skills", "get", "ello-help")
	if code != 0 || helpGuideErr != "" || !strings.Contains(helpGuide, "ello doctor --ping") {
		t.Fatalf("offline ello skills get ello-help = (exit=%d out=%s err=%s)", code, helpGuide, helpGuideErr)
	}

	if _, nfErr, c := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, offlineEnv, "skills", "get", "ello", "--reference", "nonexistent_skills_ref"); c != 4 || !strings.Contains(nfErr, `"common.not_found"`) || !strings.Contains(nfErr, `"entity":"skill_reference"`) {
		t.Fatalf("unknown reference expected exit 4 common.not_found (skill_reference), got (exit=%d err=%s)", c, nfErr)
	}

	// 2. Online probe: verify desktop_online=false initially, then true when ?client=gui SSE connects.
	assertDesktopOnlineEndpoints(ctx, t, srv, false)
	onlineNoGUI, _, code := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, hostEnv, "skills", "get", "ello")
	if code != 0 || strings.Contains(onlineNoGUI, "ello open file") {
		t.Fatalf("expected desktop-ui hidden before GUI connects (exit=%d)", code)
	}

	guiCtx, cancelGUI := context.WithCancel(ctx)
	guiConnected := make(chan struct{})
	guiNavigated := make(chan string, 1)
	guiErrCh := make(chan error, 1)
	go func() {
		guiErrCh <- runSimulatedGUINavigator(guiCtx, srv.BaseURL, srv.APIToken, guiConnected, guiNavigated)
	}()

	select {
	case <-guiConnected:
	case gErr := <-guiErrCh:
		t.Fatalf("simulated GUI SSE failed before :connected: %v", gErr)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for simulated ?client=gui SSE :connected")
	}

	assertDesktopOnlineEndpoints(ctx, t, srv, true)

	onlineWithGUI, onlineWithGUIErr, code := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, hostEnv, "skills", "get", "ello")
	if code != 0 || onlineWithGUIErr != "" || !strings.Contains(onlineWithGUI, "ello open file") {
		cancelGUI()
		t.Fatalf("expected desktop-ui section visible with ?client=gui online (exit=%d err=%s)", code, onlineWithGUIErr)
	}

	cancelGUI()
	if gErr := <-guiErrCh; gErr != nil {
		t.Fatalf("simulated GUI SSE returned unexpected error on shutdown: %v", gErr)
	}

	// 3. Live Native Agent Run: verify host-admin stripped and bot-session preserved.
	_, botHomeSID := createLiveBot(t, srv, "skills-agent", "local/live-skills-model")
	mu.Lock()
	runBash = true
	bashCmd = buildSkillsLiveAgentCmd(srv.Bins.CLI)
	mu.Unlock()

	sendResp, sendBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/sessions/"+botHomeSID+"/messages", srv.APIToken, map[string]any{
		"parts": []map[string]any{{"type": "text", "text": "Run skills capability gate Agent Run probe"}},
	})
	if sendResp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /v1/sessions/%s/messages = %d (%s)", botHomeSID, sendResp.StatusCode, string(sendBody))
	}
	waitNativeRunWithAutoApprove(t, srv, doneCh, &mu, &turnCount, &toolResult)

	mu.Lock()
	agentOut := toolResult
	mu.Unlock()

	for _, want := range []string{
		"AGENT_SKILLS_BOT_SESSION_OK=1",
		"AGENT_SKILLS_HOST_ADMIN_HIDDEN=1",
		"AGENT_AUTOMATIONS_HOST_HIDDEN=1",
	} {
		if !strings.Contains(agentOut, want) {
			t.Fatalf("Agent Run skills probe missing %q:\n%s", want, agentOut)
		}
	}
	assertNoSecretLeak(t, "skills agent tool output", agentOut, srv.APIToken)

	// 4. `ello skills install` & `update` end-to-end: --dry-run, install, skip modified, --force backup, symlink guard.
	installTarget := filepath.Join(t.TempDir(), "managed-skills")
	dryOut, dryErr, code := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, hostEnv,
		"skills", "install", "--dir", installTarget, "--dry-run",
	)
	if code != 0 || dryErr != "" || !strings.Contains(dryOut, `"dry_run":true`) || !strings.Contains(dryOut, `"plan_digest"`) {
		t.Fatalf("skills install --dry-run = (exit=%d out=%s err=%s)", code, dryOut, dryErr)
	}
	if _, statErr := os.Stat(installTarget); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("skills install --dry-run created target dir: stat err=%v", statErr)
	}

	instOut, instErr, code := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, hostEnv,
		"skills", "install", "--dir", installTarget,
	)
	if code != 0 || instErr != "" || !strings.Contains(instOut, `"installed":2`) {
		t.Fatalf("skills install = (exit=%d out=%s err=%s)", code, instOut, instErr)
	}
	manifestPath := filepath.Join(installTarget, ".ello-managed-files.json")
	if _, err := os.Stat(manifestPath); err != nil {
		t.Fatalf("expected managed manifest at %s: %v", manifestPath, err)
	}

	// Mutate ello/SKILL.md locally -> update skips cleanly without clobbering.
	installedStub := filepath.Join(installTarget, "ello", "SKILL.md")
	localEdit := []byte("# Local Operator Edit\nPreserve me.\n")
	if err := os.WriteFile(installedStub, localEdit, 0o644); err != nil {
		t.Fatalf("edit installed stub: %v", err)
	}
	updSkipOut, updSkipErr, code := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, hostEnv,
		"skills", "update", "--dir", installTarget,
	)
	if code != 0 || updSkipErr != "" || !strings.Contains(updSkipOut, `"skip_conflict"`) {
		t.Fatalf("skills update on modified file = (exit=%d out=%s err=%s)", code, updSkipOut, updSkipErr)
	}
	gotAfterSkip, err := os.ReadFile(installedStub)
	if err != nil || !bytes.Equal(gotAfterSkip, localEdit) {
		t.Fatalf("skills update without --force clobbered local edit")
	}

	// Re-run with --force -> backs up under <ELLO_HOME>/skill-backups/<timestamp>/ and restores official stub.
	updForceOut, updForceErr, code := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, hostEnv,
		"skills", "update", "--dir", installTarget, "--force",
	)
	if code != 0 || updForceErr != "" {
		t.Fatalf("skills update --force = (exit=%d out=%s err=%s)", code, updForceOut, updForceErr)
	}
	var forcePayload struct {
		BackupDir string `json:"backup_dir"`
		Summary   struct {
			BackedUp int `json:"backed_up"`
			Updated  int `json:"updated"`
		} `json:"summary"`
	}
	if uErr := json.Unmarshal([]byte(updForceOut), &forcePayload); uErr != nil ||
		forcePayload.BackupDir == "" ||
		forcePayload.Summary.BackedUp != 1 ||
		forcePayload.Summary.Updated != 1 {
		t.Fatalf("unexpected skills update --force payload: %+v err=%v raw=%s", forcePayload, uErr, updForceOut)
	}
	if !strings.Contains(filepath.ToSlash(forcePayload.BackupDir), "skill-backups/") {
		t.Fatalf("expected backup under skill-backups/, got %q", forcePayload.BackupDir)
	}
	backedBytes, err := os.ReadFile(filepath.Join(forcePayload.BackupDir, "ello", "SKILL.md"))
	if err != nil || !bytes.Equal(backedBytes, localEdit) {
		t.Fatalf("backup did not preserve local edit at %s: err=%v", forcePayload.BackupDir, err)
	}

	// Symlink target rejection (skip gracefully only if OS denies creating symlinks).
	outsideDir := t.TempDir()
	symlinkDir := filepath.Join(t.TempDir(), "symlink-target")
	if symErr := os.Symlink(outsideDir, symlinkDir); symErr == nil {
		if _, symOutErr, symCode := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, hostEnv, "skills", "install", "--dir", symlinkDir); symCode != 2 {
			t.Fatalf("symlink --dir expected exit 2, got (exit=%d err=%s)", symCode, symOutErr)
		}
	}

	// 5. Clean stop, exact PID check, and Windows-safe bounded temp cleanup.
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

	t.Logf("L1_CLI_SKILLS_VERIFIED PID_CLEANUP_VERIFIED pid=%d TMP_HOME_CLEANUP_VERIFIED path=%s base_url=%s\nlist=%s\ninstall_force_backup=%s\nagent_probe:\n%s",
		pid, elloHome, srv.BaseURL,
		strings.TrimSpace(listOut),
		forcePayload.BackupDir,
		strings.TrimSpace(agentOut),
	)
}

func assertDesktopOnlineEndpoints(ctx context.Context, t *testing.T, srv *liveServer, want bool) {
	t.Helper()
	for _, ep := range []struct {
		path  string
		token string
	}{
		{"/healthz", ""},
		{"/v1/health", srv.APIToken},
		{"/v1/auth/whoami", srv.APIToken},
	} {
		resp, body := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+ep.path, ep.token, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s = %d (%s)", ep.path, resp.StatusCode, string(body))
		}
		var payload struct {
			DesktopOnline bool `json:"desktop_online"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode %s: %v (%s)", ep.path, err, string(body))
		}
		if payload.DesktopOnline != want {
			t.Fatalf("GET %s desktop_online = %v, want %v (body=%s)", ep.path, payload.DesktopOnline, want, string(body))
		}
	}
}

func buildSkillsLiveAgentCmd(cliBin string) string {
	if runtime.GOOS == "windows" {
		return fmt.Sprintf(`
$cli = %s
$outFile = Join-Path $env:ELLO_CHAT_SCRATCH_DIR 'skills-out.txt'
$errFile = Join-Path $env:ELLO_CHAT_SCRATCH_DIR 'skills-err.txt'
$utf8NoBOM = New-Object System.Text.UTF8Encoding $false

function Invoke-ElloRaw([string[]]$cliArgs) {
  if (Test-Path $outFile) { Remove-Item -Force $outFile }
  if (Test-Path $errFile) { Remove-Item -Force $errFile }
  $p = Start-Process -FilePath $cli -ArgumentList $cliArgs -NoNewWindow -Wait -PassThru -RedirectStandardOutput $outFile -RedirectStandardError $errFile
  $outText = ''
  if (Test-Path $outFile) { $outText = [System.IO.File]::ReadAllText($outFile, $utf8NoBOM) }
  return @{ Code = $p.ExitCode; Out = $outText }
}

$r1 = Invoke-ElloRaw @('skills', 'get', 'ello', '--reference', 'bots-and-sessions')
if ($r1.Code -eq 0 -and $r1.Out -like '*ello bot create --offer*') { [Console]::WriteLine('AGENT_SKILLS_BOT_SESSION_OK=1') }
if ($r1.Code -eq 0 -and $r1.Out -notlike '*Host Session Lifecycle*') { [Console]::WriteLine('AGENT_SKILLS_HOST_ADMIN_HIDDEN=1') }

$r2 = Invoke-ElloRaw @('skills', 'get', 'ello', '--reference', 'automations-and-events')
if ($r2.Code -eq 0 -and $r2.Out -notlike '*Host-Only Real-Time Events*') { [Console]::WriteLine('AGENT_AUTOMATIONS_HOST_HIDDEN=1') }
`, psSingleQuote(cliBin))
	}
	return fmt.Sprintf(`
CLI=%q
OUT1=$("$CLI" skills get ello --reference bots-and-sessions)
EC1=$?
if [ "$EC1" -eq 0 ]; then
  case "$OUT1" in *'ello bot create --offer'*) printf 'AGENT_SKILLS_BOT_SESSION_OK=1\n' ;; esac
  case "$OUT1" in *'Host Session Lifecycle'*) ;; *) printf 'AGENT_SKILLS_HOST_ADMIN_HIDDEN=1\n' ;; esac
fi

OUT2=$("$CLI" skills get ello --reference automations-and-events)
EC2=$?
if [ "$EC2" -eq 0 ]; then
  case "$OUT2" in *'Host-Only Real-Time Events'*) ;; *) printf 'AGENT_AUTOMATIONS_HOST_HIDDEN=1\n' ;; esac
fi
`, cliBin)
}

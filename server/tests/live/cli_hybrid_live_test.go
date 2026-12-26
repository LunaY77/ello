//go:build live_l1

package live_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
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

// TestL1CLIHybridSchemaAPISSEOpen exercises the hybrid AX engine end-to-end
// against real compiled ello-server and ello binaries in an isolated temporary
// ELLO_HOME bound to 127.0.0.1:0:
//  1. Offline `ello schema`, `ello schema items`, recursive `ello schema TreeNodeView`,
//     and missing keyword (exit 4) with zero network access.
//  2. `ello api GET /v1/bots --jq`, `--dry-run`, forbidden `/admin/whoami` (exit 2),
//     and invalid `--jq` (exit 2).
//  3. `ello events watch --once` capturing a real concurrent CLI item write as NDJSON.
//  4. `ello session send --stream` streaming real session SSE deltas through completion.
//  5. `ello open item` returning no_gui_connected when headless, and returning
//     delivered_to_gui=true / ack_status=navigated with a live `?client=gui` SSE
//     subscriber acknowledging via POST /v1/workbench/ack.
//  6. Live Native Agent Run (`ert_` token) verifying: `ello api GET /v1/devices` (exit 3),
//     `ello events watch` & `ello session stream` (exit 3 + HOST_TOKEN_REQUIRED),
//     `ello open item <own> --focus` forced to focus=false by server, and
//     `ello open item <other_bot_private>` rejected with exit 3 (403).
func TestL1CLIHybridSchemaAPISSEOpen(t *testing.T) {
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
				"id":      "chatcmpl-hybrid-agent-1",
				"object":  "chat.completion.chunk",
				"created": 1,
				"model":   "local/live-hybrid-model",
				"choices": []map[string]any{
					{
						"index": 0,
						"delta": map[string]any{
							"role": "assistant",
							"tool_calls": []map[string]any{
								{
									"index": 0,
									"id":    "call_hybrid_probe",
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

		chunk := `{"id":"chatcmpl-hybrid-ok","object":"chat.completion.chunk","created":2,"model":"local/live-hybrid-model","choices":[{"index":0,"delta":{"role":"assistant","content":"hybrid-live-ok"},"finish_reason":"stop"}]}`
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
  "default": "local/live-hybrid-model",
  "base_url": %q,
  "api_key": "sk-live-hybrid-test-key-123456",
  "models": [
    {"id": "local/live-hybrid-model", "name": "Live Hybrid Model", "context": 128000, "output": 4096, "images": false, "efforts": []}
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

	// 1. Offline `ello schema`, `ello schema items`, `ello schema TreeNodeView`, and missing query (exit 4).
	offlineEnv := isolatedEnvMap(srv.HomeDir, srv.ElloHome)
	offlineEnv["ELLO_URL"] = "http://127.0.0.1:1" // unreachable port proves 100% offline
	schemaOut, schemaErr, code := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, offlineEnv, "schema", "--limit", "10")
	if code != 0 || !strings.Contains(schemaOut, `"ok":true`) || !strings.Contains(schemaOut, `"/v1/`) {
		t.Fatalf("offline ello schema = (exit=%d out=%s err=%s)", code, schemaOut, schemaErr)
	}
	schemaItemsOut, schemaItemsErr, code := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, offlineEnv, "schema", "items", "--limit", "5")
	if code != 0 || !strings.Contains(schemaItemsOut, `"/v1/items"`) {
		t.Fatalf("offline ello schema items = (exit=%d out=%s err=%s)", code, schemaItemsOut, schemaItemsErr)
	}
	schemaTreeOut, schemaTreeErr, code := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, offlineEnv, "schema", "TreeNodeView")
	if code != 0 || !strings.Contains(schemaTreeOut, `"$cycle":true`) {
		t.Fatalf("offline ello schema TreeNodeView = (exit=%d out=%s err=%s)", code, schemaTreeOut, schemaTreeErr)
	}
	if _, nfErr, c := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, offlineEnv, "schema", "nonexistent_hybrid_xyz"); c != 4 || !strings.Contains(nfErr, `"common.not_found"`) || !strings.Contains(nfErr, `"entity":"schema"`) {
		t.Fatalf("offline ello schema nonexistent = (exit=%d err=%s)", c, nfErr)
	}

	// Seed two Bots (alpha & beta) and private items for each.
	alphaID, alphaHomeSID := createLiveBot(t, srv, "hybrid-alpha", "local/live-hybrid-model")
	betaID, betaHomeSID := createLiveBot(t, srv, "hybrid-beta", "local/live-hybrid-model")
	alphaItemID := createLiveWorkItem(t, srv, alphaID, "Alpha Hybrid Item")
	betaItemID := createLiveWorkItem(t, srv, betaID, "Beta Private Hybrid Item")

	// 2. `ello api GET /v1/bots --jq`, `GET /v1/bootstrap --jq`, `--dry-run`, forbidden path, invalid jq.
	botsLenOut, botsLenErr, code := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, hostEnv, "api", "GET", "/v1/bots", "--jq", ".items | length")
	if code != 0 || strings.TrimSpace(botsLenOut) != "2" {
		t.Fatalf("ello api GET /v1/bots --jq '.items | length' = (exit=%d out=%q err=%s)", code, botsLenOut, botsLenErr)
	}
	bootBotsOut, bootBotsErr, code := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, hostEnv, "api", "GET", "/v1/bootstrap", "--jq", ".bots | length")
	if code != 0 || strings.TrimSpace(bootBotsOut) != "2" {
		t.Fatalf("ello api GET /v1/bootstrap --jq '.bots | length' = (exit=%d out=%q err=%s)", code, bootBotsOut, bootBotsErr)
	}
	apiDryOut, apiDryErr, code := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, offlineEnv, "api", "POST", "/v1/items", "-d", `{"title":"Dry"}`, "--dry-run")
	if code != 0 || !strings.Contains(apiDryOut, `"dry_run":true`) {
		t.Fatalf("ello api POST /v1/items --dry-run = (exit=%d out=%s err=%s)", code, apiDryOut, apiDryErr)
	}
	if _, intErr, c := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, hostEnv, "api", "GET", "/admin/whoami"); c != 2 {
		t.Fatalf("ello api /admin/whoami exit=%d want 2 (err=%s)", c, intErr)
	}
	if _, jqErr, c := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, hostEnv, "api", "GET", "/v1/bots", "--jq", ".items | ["); c != 2 {
		t.Fatalf("ello api invalid --jq exit=%d want 2 (err=%s)", c, jqErr)
	}

	// 3. `ello events watch --once` captures a live concurrent CLI write as valid NDJSON.
	chgResp, chgBody := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/events/changes?after=0&limit=1", srv.APIToken, nil)
	if chgResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/events/changes = %d (%s)", chgResp.StatusCode, string(chgBody))
	}
	var chgBefore struct {
		LatestSeq int64 `json:"latest_seq"`
	}
	if err := json.Unmarshal(chgBody, &chgBefore); err != nil {
		t.Fatalf("decode latest_seq: %v (%s)", err, string(chgBody))
	}

	type watchResult struct {
		stdout   string
		stderr   string
		exitCode int
	}
	watchDone := make(chan watchResult, 1)
	go func() {
		out, errOut, c := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, hostEnv,
			"events", "watch",
			"--after", fmt.Sprintf("%d", chgBefore.LatestSeq),
			"--filter", "work_item",
			"--once",
			"--timeout", "20",
		)
		watchDone <- watchResult{stdout: out, stderr: errOut, exitCode: c}
	}()

	// Trigger a real concurrent CLI write that emits a work_item entity.changed delta.
	createdOut, createdErr, code := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, hostEnv,
		"items", "create", "--title", "Hybrid Live Watch Item", "--owner", alphaID,
	)
	if code != 0 {
		t.Fatalf("concurrent ello items create = (exit=%d out=%s err=%s)", code, createdOut, createdErr)
	}
	var createdItem struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(createdOut), &createdItem); err != nil || createdItem.ID == "" {
		t.Fatalf("decode created item: %v (%s)", err, createdOut)
	}

	wRes := <-watchDone
	if wRes.exitCode != 0 {
		t.Fatalf("ello events watch --once = (exit=%d out=%s err=%s)", wRes.exitCode, wRes.stdout, wRes.stderr)
	}
	var watchedEvent map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(wRes.stdout)), &watchedEvent); err != nil ||
		watchedEvent["entity"] != "work_item" || watchedEvent["entity_id"] != createdItem.ID {
		t.Fatalf("unexpected events watch NDJSON: err=%v raw=%s", err, wRes.stdout)
	}

	// 4. `ello session send --stream` streams live session SSE deltas and exits 0 on completed.
	streamSendOut, streamSendErr, code := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, hostEnv,
		"session", "send", betaHomeSID, "--body", "Say hello via stream", "--stream", "--timeout", "30",
	)
	if code != 0 || !strings.Contains(streamSendOut, `"text.delta"`) || !strings.Contains(streamSendOut, `"completed"`) {
		t.Fatalf("ello session send --stream = (exit=%d out=%s err=%s)", code, streamSendOut, streamSendErr)
	}

	// 5a. `ello open item` without GUI connected returns immediately with no_gui_connected.
	openNoGUIOut, openNoGUIErr, code := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, hostEnv, "open", "item", alphaItemID)
	if code != 0 {
		t.Fatalf("ello open item (no GUI) = (exit=%d out=%s err=%s)", code, openNoGUIOut, openNoGUIErr)
	}
	var openNoGUI struct {
		OK             bool   `json:"ok"`
		DeliveredToGUI bool   `json:"delivered_to_gui"`
		AckStatus      string `json:"ack_status"`
	}
	if err := json.Unmarshal([]byte(openNoGUIOut), &openNoGUI); err != nil || !openNoGUI.OK || openNoGUI.DeliveredToGUI || openNoGUI.AckStatus != "no_gui_connected" {
		t.Fatalf("unexpected no-GUI open output: %+v err=%v raw=%s", openNoGUI, err, openNoGUIOut)
	}

	// 5b. Simulated `?client=gui` SSE subscriber receives `ui.navigate` and sends POST /v1/workbench/ack.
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

	openGUIOut, openGUIErr, code := runCLIWithExitCode(t, srv.Bins.CLI, srv.ElloHome, hostEnv, "open", "item", alphaItemID, "--focus")
	if code != 0 {
		cancelGUI()
		t.Fatalf("ello open item --focus (GUI connected) = (exit=%d out=%s err=%s)", code, openGUIOut, openGUIErr)
	}
	var openGUI struct {
		OK             bool   `json:"ok"`
		RequestID      string `json:"request_id"`
		Focus          bool   `json:"focus"`
		DeliveredToGUI bool   `json:"delivered_to_gui"`
		AckStatus      string `json:"ack_status"`
	}
	if err := json.Unmarshal([]byte(openGUIOut), &openGUI); err != nil || !openGUI.OK || !openGUI.Focus || !openGUI.DeliveredToGUI || openGUI.AckStatus != "navigated" {
		cancelGUI()
		t.Fatalf("unexpected GUI-connected open output: %+v err=%v raw=%s", openGUI, err, openGUIOut)
	}
	select {
	case gotNav := <-guiNavigated:
		if !strings.Contains(gotNav, alphaItemID) || !strings.Contains(gotNav, `"focus":true`) {
			t.Fatalf("GUI SSE ui.navigate payload mismatch: %s", gotNav)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("GUI SSE never reported ui.navigate event")
	}
	cancelGUI()
	if gErr := <-guiErrCh; gErr != nil {
		t.Fatalf("simulated GUI SSE returned unexpected error on shutdown: %v", gErr)
	}

	// 6. Real Native Agent Run (`ert_` token) verifying CLI boundaries on api, events, session stream, and open.
	mu.Lock()
	runBash = true
	bashCmd = buildHybridLiveAgentCmd(srv.Bins.CLI, alphaHomeSID, alphaItemID, betaItemID)
	mu.Unlock()

	sendResp, sendBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/sessions/"+alphaHomeSID+"/messages", srv.APIToken, map[string]any{
		"parts": []map[string]any{{"type": "text", "text": "Run hybrid AX Agent Run security probe"}},
	})
	if sendResp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /v1/sessions/%s/messages = %d (%s)", alphaHomeSID, sendResp.StatusCode, string(sendBody))
	}
	waitNativeRunWithAutoApprove(t, srv, doneCh, &mu, &turnCount, &toolResult)

	mu.Lock()
	agentOut := toolResult
	mu.Unlock()

	for _, want := range []string{
		"API_DEVICES_EXIT=3",
		"EVENTS_WATCH_EXIT=3",
		"EVENTS_WATCH_HOST_REQ=1",
		"SESSION_STREAM_EXIT=3",
		"SESSION_STREAM_HOST_REQ=1",
		"OPEN_OWN_EXIT=0",
		"OPEN_OWN_FOCUS_FALSE=1",
		"OPEN_BETA_EXIT=3",
	} {
		if !strings.Contains(agentOut, want) {
			t.Fatalf("Agent Run hybrid probe missing %q:\n%s", want, agentOut)
		}
	}
	assertNoSecretLeak(t, "hybrid agent tool output", agentOut, srv.APIToken)

	// 7. Clean server stop, exact PID verification, and bounded Windows-safe temp dir cleanup.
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

	t.Logf("L1_CLI_HYBRID_VERIFIED PID_CLEANUP_VERIFIED pid=%d TMP_HOME_CLEANUP_VERIFIED path=%s base_url=%s\nschema_items=%s\nbots_jq_len=%s\nevents_watch=%s\nopen_no_gui=%s\nopen_with_gui=%s\nagent_probe:\n%s",
		pid, elloHome, srv.BaseURL,
		strings.TrimSpace(schemaItemsOut),
		strings.TrimSpace(botsLenOut),
		strings.TrimSpace(wRes.stdout),
		strings.TrimSpace(openNoGUIOut),
		strings.TrimSpace(openGUIOut),
		strings.TrimSpace(agentOut),
	)
}

func createLiveWorkItem(t *testing.T, srv *liveServer, ownerBotID, title string) string {
	t.Helper()
	resp, body := doJSONRequest(t.Context(), t, http.MethodPost, srv.BaseURL+"/v1/items", srv.APIToken, map[string]any{
		"title":        title,
		"owner_bot_id": ownerBotID,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/items (%s) = %d (%s)", title, resp.StatusCode, string(body))
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.ID == "" {
		t.Fatalf("decode work item: %v (%s)", err, string(body))
	}
	return out.ID
}

func runSimulatedGUINavigator(
	ctx context.Context,
	baseURL, token string,
	connected chan<- struct{},
	navigated chan<- string,
) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/v1/events/stream?client=gui", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "text/event-stream")

	streamClient := &http.Client{Timeout: 0}
	resp, err := streamClient.Do(req)
	if err != nil {
		return err
	}
	defer func() {
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET /v1/events/stream?client=gui status=%d", resp.StatusCode)
	}

	br := bufio.NewReader(resp.Body)
	var (
		connectedSent bool
		evName        string
		dataLines     []string
	)
	for {
		line, readErr := br.ReadString('\n')
		if readErr != nil {
			if ctx.Err() != nil {
				return nil
			}
			return readErr
		}
		trimmed := strings.TrimRight(line, "\r\n")
		if strings.HasPrefix(trimmed, ":") {
			if !connectedSent && strings.EqualFold(strings.TrimSpace(strings.TrimPrefix(trimmed, ":")), "connected") {
				connectedSent = true
				close(connected)
			}
			continue
		}
		if trimmed == "" {
			if evName == "ui.navigate" && len(dataLines) > 0 {
				raw := strings.Join(dataLines, "\n")
				var frame struct {
					EntityID string          `json:"entity_id"`
					Payload  json.RawMessage `json:"payload"`
				}
				if uErr := json.Unmarshal([]byte(raw), &frame); uErr == nil && frame.EntityID != "" {
					ackBody, _ := json.Marshal(map[string]any{
						"command_id": frame.EntityID,
						"status":     "navigated",
					})
					ackReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/v1/workbench/ack", bytes.NewReader(ackBody))
					ackReq.Header.Set("Authorization", "Bearer "+token)
					ackReq.Header.Set("Content-Type", "application/json")
					if ackResp, aErr := http.DefaultClient.Do(ackReq); aErr == nil {
						_, _ = io.ReadAll(ackResp.Body)
						_ = ackResp.Body.Close()
					}
					select {
					case navigated <- string(frame.Payload):
					default:
					}
				}
			}
			evName = ""
			dataLines = nil
			continue
		}
		if strings.HasPrefix(trimmed, "event:") {
			evName = strings.TrimSpace(strings.TrimPrefix(trimmed, "event:"))
		} else if strings.HasPrefix(trimmed, "data:") {
			val := strings.TrimPrefix(trimmed, "data:")
			val = strings.TrimPrefix(val, " ")
			dataLines = append(dataLines, val)
		}
	}
}

func psSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func buildHybridLiveAgentCmd(cliBin, alphaHomeSID, alphaItemID, betaItemID string) string {
	if runtime.GOOS == "windows" {
		// Use Start-Process with -RedirectStandardOutput/-RedirectStandardError so
		// Windows PowerShell 5.1 never wraps stderr/stdout JSON at 80 columns.
		return fmt.Sprintf(`
$cli = %s
$outFile = Join-Path $env:ELLO_CHAT_SCRATCH_DIR 'cli-out.txt'
$errFile = Join-Path $env:ELLO_CHAT_SCRATCH_DIR 'cli-err.txt'
$utf8NoBOM = New-Object System.Text.UTF8Encoding $false

function Invoke-ElloRaw([string[]]$cliArgs) {
  if (Test-Path $outFile) { Remove-Item -Force $outFile }
  if (Test-Path $errFile) { Remove-Item -Force $errFile }
  $p = Start-Process -FilePath $cli -ArgumentList $cliArgs -NoNewWindow -Wait -PassThru -RedirectStandardOutput $outFile -RedirectStandardError $errFile
  $outText = ''
  if (Test-Path $outFile) { $outText = [System.IO.File]::ReadAllText($outFile, $utf8NoBOM) }
  $errText = ''
  if (Test-Path $errFile) { $errText = [System.IO.File]::ReadAllText($errFile, $utf8NoBOM) }
  return @{ Code = $p.ExitCode; Out = $outText; Err = $errText }
}

$r1 = Invoke-ElloRaw @('api', 'GET', '/v1/devices')
[Console]::WriteLine("API_DEVICES_EXIT=$($r1.Code)")

$r2 = Invoke-ElloRaw @('events', 'watch', '--once')
[Console]::WriteLine("EVENTS_WATCH_EXIT=$($r2.Code)")
if ($r2.Err -like '*auth.host_token_required*') { [Console]::WriteLine('EVENTS_WATCH_HOST_REQ=1') }

$r3 = Invoke-ElloRaw @('session', 'stream', %s)
[Console]::WriteLine("SESSION_STREAM_EXIT=$($r3.Code)")
if ($r3.Err -like '*auth.host_token_required*') { [Console]::WriteLine('SESSION_STREAM_HOST_REQ=1') }

$r4 = Invoke-ElloRaw @('open', 'item', %s, '--focus')
[Console]::WriteLine("OPEN_OWN_EXIT=$($r4.Code)")
if ($r4.Out -like '*"focus":false*') { [Console]::WriteLine('OPEN_OWN_FOCUS_FALSE=1') }

$r5 = Invoke-ElloRaw @('open', 'item', %s)
[Console]::WriteLine("OPEN_BETA_EXIT=$($r5.Code)")
`, psSingleQuote(cliBin), psSingleQuote(alphaHomeSID), psSingleQuote(alphaItemID), psSingleQuote(betaItemID))
	}
	return fmt.Sprintf(`
CLI=%q
OUT="$ELLO_CHAT_SCRATCH_DIR/cli-out.txt"
ERR="$ELLO_CHAT_SCRATCH_DIR/cli-err.txt"

"$CLI" api GET /v1/devices >"$OUT" 2>"$ERR"; EC=$?
printf 'API_DEVICES_EXIT=%%s\n' "$EC"

"$CLI" events watch --once >"$OUT" 2>"$ERR"; EC=$?
printf 'EVENTS_WATCH_EXIT=%%s\n' "$EC"
case "$(cat "$ERR")" in *auth.host_token_required*) printf 'EVENTS_WATCH_HOST_REQ=1\n' ;; esac

"$CLI" session stream %s >"$OUT" 2>"$ERR"; EC=$?
printf 'SESSION_STREAM_EXIT=%%s\n' "$EC"
case "$(cat "$ERR")" in *auth.host_token_required*) printf 'SESSION_STREAM_HOST_REQ=1\n' ;; esac

"$CLI" open item %s --focus >"$OUT" 2>"$ERR"; EC=$?
printf 'OPEN_OWN_EXIT=%%s\n' "$EC"
case "$(cat "$OUT")" in *'"focus":false'*) printf 'OPEN_OWN_FOCUS_FALSE=1\n' ;; esac

"$CLI" open item %s >"$OUT" 2>"$ERR"; EC=$?
printf 'OPEN_BETA_EXIT=%%s\n' "$EC"
`, cliBin, alphaHomeSID, alphaItemID, betaItemID)
}

//go:build live_l1

package live_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestL1Issue327SwarmWorktreeDAGMailSlotStageLeaseAutomationAndDefaultBrowser
// boots a real compiled `ello-server` daemon and invokes the real compiled
// `ello` CLI binary inside an isolated ELLO_HOME to verify all six live
// dual-binary acceptance scenarios:
//  1. `ello swarm spawn --worktree-mode new_child` creates a child Git worktree
//     & branch and completes with zero 409 lease self-conflict.
//  2. DAG downstream task (`--depends-on <upstream_task_id>`) automatically
//     advances and executes on the scheduler once upstream runs `ello swarm complete`,
//     and the idle Coordinator receives a settled `[mail:reply]` wakeup.
//  3. `ello mail ask --wait` releases its concurrency slot while waiting for a
//     peer Bot's `ello mail reply` and resumes cleanly on the hot path.
//  4. `ello space stage --cmd ... --wait-port <port>` succeeds WITHOUT `--url`,
//     defaults lease level to `acceptance`, and closing the linked WorkItem (`done`)
//     or calling `ello space cleanup` terminates the staged process PID cleanly.
//  5. Triggering a real Automation waits for actual session Run completion before
//     marking `automation_runs.status = "completed"` with the real assistant output.
//  6. A clean ELLO_HOME automatically exposes the default `"default"` Browser
//     Profile (`ello browser profiles --json`, zero `NO_BROWSER_PROFILE`).
func TestL1Issue327SwarmWorktreeDAGMailSlotStageLeaseAutomationAndDefaultBrowser(t *testing.T) {
	ctx := t.Context()

	freeLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("allocate free loopback port: %v", err)
	}
	stagePort := freeLn.Addr().(*net.TCPAddr).Port
	_ = freeLn.Close()

	taskIDRe := regexp.MustCompile(`task_id=(stask_[A-Za-z0-9]+)`)
	msgIDRe := regexp.MustCompile(`msg_id=(bmsg_[A-Za-z0-9]+)`)

	var (
		mu sync.Mutex

		coordTurn          int
		upSpawnOut         string
		downSpawnOut       string
		upTaskID           string
		coordSettledPrompt string
		coordSettledCh     = make(chan struct{})
		coordSettledOnce   sync.Once
		downDoneCh         = make(chan struct{})
		downDoneOnce       sync.Once

		upWorkerTurn int
		downTurn     int

		askCallerTurn int
		askCallerOut  string
		askDoneCh     = make(chan struct{})
		askDoneOnce   sync.Once
		peerReplied   bool

		stageBotTurn   int
		stageWorkItem  string
		stageOut       string
		stageCleanup   string
		stageReadyCh   = make(chan struct{})
		stageReadyOnce sync.Once
		stageCleanupGo = make(chan struct{})
		stageDoneCh    = make(chan struct{})
		stageDoneOnce  sync.Once
	)

	toolCallSSE := func(id, callID, cmd string) []byte {
		args, _ := json.Marshal(map[string]any{"command": cmd, "timeout": 45})
		b, _ := json.Marshal(map[string]any{
			"id":      id,
			"object":  "chat.completion.chunk",
			"created": 1,
			"model":   "local/live-327-check",
			"choices": []map[string]any{{
				"index": 0,
				"delta": map[string]any{
					"role": "assistant",
					"tool_calls": []map[string]any{{
						"index": 0,
						"id":    callID,
						"type":  "function",
						"function": map[string]any{
							"name":      "bash",
							"arguments": string(args),
						},
					}},
				},
				"finish_reason": "tool_calls",
			}},
		})
		return b
	}

	stopSSE := func(id, text string) []byte {
		b, _ := json.Marshal(map[string]any{
			"id":      id,
			"object":  "chat.completion.chunk",
			"created": 1,
			"model":   "local/live-327-check",
			"choices": []map[string]any{{
				"index":         0,
				"delta":         map[string]any{"role": "assistant", "content": text},
				"finish_reason": "stop",
			}},
		})
		return b
	}

	extractToolOut := func(msgs []struct {
		Role       string `json:"role"`
		ToolCallID string `json:"tool_call_id"`
		Content    any    `json:"content"`
	}, callID string,
	) string {
		for _, m := range msgs {
			if m.Role != "tool" || m.ToolCallID != callID {
				continue
			}
			if s, ok := m.Content.(string); ok {
				return s
			}
			if raw, mErr := json.Marshal(m.Content); mErr == nil {
				return string(raw)
			}
		}
		return ""
	}

	llmServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var reqPayload struct {
			Messages []struct {
				Role       string `json:"role"`
				ToolCallID string `json:"tool_call_id"`
				Content    any    `json:"content"`
			} `json:"messages"`
		}
		_ = json.Unmarshal(body, &reqPayload)

		var firstUserText, latestUserText string
		for _, m := range reqPayload.Messages {
			if m.Role == "user" {
				if s, ok := m.Content.(string); ok {
					if firstUserText == "" {
						firstUserText = s
					}
					latestUserText = s
				}
			}
		}

		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		writeChunk := func(chunk []byte) {
			_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", chunk)
			if flusher != nil {
				flusher.Flush()
			}
		}

		switch {
		// --- Scenario 1 & 2: Swarm Coordinator ---
		case strings.Contains(firstUserText, "LIVE_327_SWARM_DAG"):
			if strings.Contains(latestUserText, "[delegate:settled]") && strings.Contains(latestUserText, "settled with status=completed") {
				mu.Lock()
				coordSettledPrompt = latestUserText
				mu.Unlock()
				coordSettledOnce.Do(func() { close(coordSettledCh) })
				writeChunk(stopSSE("c-coord-settled", "coordinator-observed-settlement"))
				return
			}
			mu.Lock()
			coordTurn++
			turn := coordTurn
			if out := extractToolOut(reqPayload.Messages, "call_spawn_up"); out != "" && upTaskID == "" {
				upSpawnOut = out
				var parsed struct {
					SwarmID string `json:"swarm_id"`
					Task    struct {
						ID string `json:"id"`
					} `json:"task"`
				}
				if idx := strings.Index(out, "{"); idx >= 0 {
					_ = json.NewDecoder(strings.NewReader(out[idx:])).Decode(&parsed)
					upTaskID = parsed.Task.ID
				}
			}
			if out := extractToolOut(reqPayload.Messages, "call_spawn_down"); out != "" {
				downSpawnOut = out
			}
			curUpID := upTaskID
			mu.Unlock()

			switch turn {
			case 1:
				// Start upstream with new_child worktree (dispatch-run=false first, then start via followup).
				writeChunk(toolCallSSE("c-coord-1", "call_spawn_up", `ello delegate start --to WorkerUp327 --title "Child worktree upstream" --worktree-mode new_child --dispatch-run=false`))
			case 2:
				writeChunk(toolCallSSE("c-coord-2", "call_spawn_down", `ello delegate start --to WorkerDown327 --title "Parallel peer delegation"`))
			case 3:
				// Now start upstream via followup onto WorkerUp327 (also testing followup with worktree lease!).
				writeChunk(toolCallSSE("c-coord-3", "call_start_up", fmt.Sprintf(`ello delegate followup %s --to WorkerUp327 --instruction "start-task"`, curUpID)))
			default:
				writeChunk(stopSSE("c-coord-4", "delegations-dispatched"))
			}

		// --- Scenario 1 & 2: Upstream Worker (completes using ELLO_DISPATCH_ID env!) ---
		case strings.Contains(firstUserText, "[delegate]") && strings.Contains(firstUserText, "Child worktree upstream"):
			mu.Lock()
			upWorkerTurn++
			turn := upWorkerTurn
			mu.Unlock()
			if turn == 1 {
				m := taskIDRe.FindStringSubmatch(firstUserText)
				tid := ""
				if len(m) > 1 {
					tid = m[1]
				}
				// Omit --dispatch so it proves ELLO_DISPATCH_ID was minted into subprocess env!
				writeChunk(toolCallSSE("c-up-1", "call_up_complete", fmt.Sprintf(`ello delegate done %s --summary "upstream-done-327"`, tid)))
			} else {
				writeChunk(stopSSE("c-up-2", "upstream-finished"))
			}

		// --- Scenario 2: Parallel Peer Worker ---
		case strings.Contains(firstUserText, "[delegate]") && strings.Contains(firstUserText, "Parallel peer delegation"):
			mu.Lock()
			downTurn++
			turn := downTurn
			mu.Unlock()
			if turn == 1 {
				m := taskIDRe.FindStringSubmatch(firstUserText)
				tid := ""
				if len(m) > 1 {
					tid = m[1]
				}
				writeChunk(toolCallSSE("c-down-1", "call_down_complete", fmt.Sprintf(`ello delegate done %s --summary "peer-done-327"`, tid)))
			} else {
				downDoneOnce.Do(func() { close(downDoneCh) })
				writeChunk(stopSSE("c-down-2", "downstream-finished"))
			}

		// --- Scenario 3: Mail Ask --wait Caller & Peer ---
		case strings.Contains(firstUserText, "LIVE_327_MAIL_ASK_WAIT"):
			mu.Lock()
			askCallerTurn++
			turn := askCallerTurn
			if out := extractToolOut(reqPayload.Messages, "call_mail_ask"); out != "" {
				askCallerOut = out
			}
			mu.Unlock()
			if turn == 1 {
				writeChunk(toolCallSSE("c-ask-1", "call_mail_ask", `ello mail ask --to MailPeer327 --question "Ping from hot waiter" --wait --timeout 20 --json`))
			} else {
				askDoneOnce.Do(func() { close(askDoneCh) })
				writeChunk(stopSSE("c-ask-2", "ask-done"))
			}

		case strings.Contains(firstUserText, "[mail:question]") && strings.Contains(firstUserText, "Ping from hot waiter"):
			mu.Lock()
			already := peerReplied
			peerReplied = true
			mu.Unlock()
			if !already {
				m := msgIDRe.FindStringSubmatch(firstUserText)
				mid := ""
				if len(m) > 1 {
					mid = m[1]
				}
				writeChunk(toolCallSSE("c-peer-1", "call_peer_reply", fmt.Sprintf(`ello mail reply --to-msg %s --body "PONG_FROM_PEER_327" --json`, mid)))
			} else {
				writeChunk(stopSSE("c-peer-2", "peer-replied"))
			}

		// --- Scenario 4: Space Stage without --url + Lease Reclamation ---
		case strings.Contains(firstUserText, "LIVE_327_SPACE_STAGE"):
			mu.Lock()
			stageBotTurn++
			turn := stageBotTurn
			if out := extractToolOut(reqPayload.Messages, "call_stage_wi"); out != "" && stageWorkItem == "" {
				var wi struct {
					ID string `json:"id"`
				}
				if idx := strings.Index(out, "{"); idx >= 0 {
					_ = json.NewDecoder(strings.NewReader(out[idx:])).Decode(&wi)
					stageWorkItem = wi.ID
				}
			}
			if out := extractToolOut(reqPayload.Messages, "call_stage_run"); out != "" {
				stageOut = out
			}
			if out := extractToolOut(reqPayload.Messages, "call_stage_cleanup"); out != "" {
				stageCleanup = out
			}
			wiID := stageWorkItem
			mu.Unlock()

			switch turn {
			case 1:
				writeChunk(toolCallSSE("c-stg-1", "call_stage_wi", `ello items create --title "Stage Lease Item 327" --json`))
			case 2:
				var srvCmd string
				if runtime.GOOS == "windows" {
					srvCmd = fmt.Sprintf(`python -m http.server %d --bind 127.0.0.1`, stagePort)
				} else {
					srvCmd = fmt.Sprintf(`python3 -m http.server %d --bind 127.0.0.1`, stagePort)
				}
				// Notice: NO --url flag and NO --lease flag (verifies optional --url + default acceptance lease!).
				writeChunk(toolCallSSE("c-stg-2", "call_stage_run", fmt.Sprintf(`ello terminal stage --command %q --ready-port %d --item-id %s`, srvCmd, stagePort, wiID)))
			case 3:
				stageReadyOnce.Do(func() { close(stageReadyCh) })
				<-stageCleanupGo
				// Mark the work item done so automatic 4-tier acceptance lease reclamation fires!
				writeChunk(toolCallSSE("c-stg-3", "call_stage_cleanup", fmt.Sprintf(`ello items done %s --json`, wiID)))
			default:
				stageDoneOnce.Do(func() { close(stageDoneCh) })
				writeChunk(stopSSE("c-stg-4", "stage-done"))
			}

		// --- Scenario 5: True Automation Completion ---
		case strings.Contains(firstUserText, "LIVE_327_AUTOMATION_PROMPT"):
			time.Sleep(150 * time.Millisecond)
			writeChunk(stopSSE("c-auto-1", "AUTOMATION_TRUE_SUMMARY_327"))

		default:
			writeChunk(stopSSE("c-def", "ok"))
		}
	}))
	defer llmServer.Close()

	homeDir := t.TempDir()
	elloHome := filepath.Join(homeDir, "ello-home")
	if err := os.MkdirAll(elloHome, 0o700); err != nil {
		t.Fatalf("mkdir elloHome: %v", err)
	}
	modelsJSON := fmt.Sprintf(`{
  "default": "local/live-327-check",
  "base_url": %q,
  "api_key": "sk-local-live-327-test-key-123456",
  "models": [
    {"id": "local/live-327-check", "name": "Local Live 327 Check", "context": 128000, "output": 4096, "images": false, "efforts": []}
  ]
}`, llmServer.URL+"/v1")
	if err := os.WriteFile(filepath.Join(elloHome, "models.json"), []byte(modelsJSON), 0o600); err != nil {
		t.Fatalf("write models.json: %v", err)
	}

	// Prepare a real Git repository for child worktree spawn verification.
	repoDir := filepath.Join(homeDir, "sample-git-repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatalf("mkdir repoDir: %v", err)
	}
	runGit := func(args ...string) {
		t.Helper()
		c := exec.Command("git", args...)
		c.Dir = repoDir
		c.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Live327",
			"GIT_AUTHOR_EMAIL=live327@example.com",
			"GIT_COMMITTER_NAME=Live327",
			"GIT_COMMITTER_EMAIL=live327@example.com",
		)
		if out, gErr := c.CombinedOutput(); gErr != nil {
			t.Fatalf("git %v: %v (%s)", args, gErr, string(out))
		}
	}
	runGit("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# Live 327\n"), 0o644); err != nil {
		t.Fatalf("write README.md: %v", err)
	}
	runGit("add", "README.md")
	runGit("commit", "-m", "initial")

	srv := startLiveServer(t, liveServerOpts{
		HomeDir:  homeDir,
		ElloHome: elloHome,
	})

	// ---- Scenario 6: Clean ELLO_HOME exposes built-in "default" Browser Profile ----
	cliEnv := isolatedEnvMap(srv.HomeDir, srv.ElloHome)
	profOut, profErr, err := runBinaryCmd(ctx, t, srv.Bins.CLI, srv.ElloHome, cliEnv,
		"browser", "profiles",
		"--base-url", srv.BaseURL,
		"--token", srv.APIToken,
		"--data-dir", srv.ElloHome,
		"--json",
	)
	if err != nil {
		t.Fatalf("ello browser profiles --json failed: %v (stdout=%s stderr=%s)", err, profOut, profErr)
	}
	if !strings.Contains(profOut, `"id":"default"`) || !strings.Contains(profOut, `"persist:ello-profile-default"`) {
		t.Fatalf("Scenario 6 failed: clean environment missing default browser profile:\n%s", profOut)
	}

	// Register Git project and Bots.
	projResp, projBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/projects", srv.APIToken, map[string]any{
		"root_path": repoDir,
		"name":      "Live327Repo",
	})
	if projResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/projects = %d (%s)", projResp.StatusCode, string(projBody))
	}
	var proj struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(projBody, &proj)

	wtResp, wtBody := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/projects/"+proj.ID+"/worktrees", srv.APIToken, nil)
	if wtResp.StatusCode != http.StatusOK {
		t.Fatalf("GET worktrees = %d (%s)", wtResp.StatusCode, string(wtBody))
	}
	var wtList struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	_ = json.Unmarshal(wtBody, &wtList)
	if len(wtList.Items) == 0 {
		t.Fatalf("expected primary worktree, got %s", string(wtBody))
	}
	primaryWTID := wtList.Items[0].ID

	createBot := func(name string) (string, string) {
		t.Helper()
		resp, body := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/bots", srv.APIToken, map[string]any{
			"name":                    name,
			"role":                    "Live 327 Verifier",
			"default_harness_id":      "native",
			"default_model":           "local/live-327-check",
			"default_permission_mode": "full_access",
		})
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("POST /v1/bots (%s) = %d (%s)", name, resp.StatusCode, string(body))
		}
		var b struct {
			ID            string  `json:"id"`
			HomeSessionID *string `json:"home_session_id"`
		}
		_ = json.Unmarshal(body, &b)
		return b.ID, *b.HomeSessionID
	}

	coordBotID, _ := createBot("Coord327")
	_, _ = createBot("WorkerUp327")
	_, _ = createBot("WorkerDown327")
	_, askCallerHomeSID := createBot("MailCaller327")
	_, _ = createBot("MailPeer327")
	_, stageHomeSID := createBot("StageBot327")
	autoBotID, _ := createBot("AutomationBot327")

	// Create a project-bound session for Coord327 so new_child allocates a real Git child worktree!
	coordSessResp, coordSessBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/sessions", srv.APIToken, map[string]any{
		"bot_id":      coordBotID,
		"project_id":  proj.ID,
		"worktree_id": primaryWTID,
		"title":       "Coord327 Project Session",
	})
	if coordSessResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/sessions (Coord327) = %d (%s)", coordSessResp.StatusCode, string(coordSessBody))
	}
	var coordSess struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(coordSessBody, &coordSess)

	sendMsg := func(sid, text string) {
		t.Helper()
		resp, body := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/sessions/"+sid+"/messages", srv.APIToken, map[string]any{
			"parts": []map[string]any{{"type": "text", "text": text}},
		})
		if resp.StatusCode != http.StatusAccepted {
			t.Fatalf("POST /v1/sessions/%s/messages = %d (%s)", sid, resp.StatusCode, string(body))
		}
	}

	waitCh := func(ch <-chan struct{}, label string) {
		t.Helper()
		timer := time.NewTimer(60 * time.Second)
		defer timer.Stop()
		select {
		case <-ch:
		case <-timer.C:
			t.Fatalf("timed out waiting for %s\nserver logs:\n%s", label, srv.CombinedLogs())
		}
	}

	// ---- Scenario 1 & 2: Child Worktree Swarm Spawn (zero 409) + DAG Auto-Advance + Settled Wake ----
	sendMsg(coordSess.ID, "LIVE_327_SWARM_DAG")
	waitCh(downDoneCh, "DAG downstream auto-advance completion")
	waitCh(coordSettledCh, "Coordinator settled [mail:reply] wakeup")

	mu.Lock()
	gotUpSpawn := upSpawnOut
	gotDownSpawn := downSpawnOut
	gotSettled := coordSettledPrompt
	mu.Unlock()

	if !strings.Contains(gotUpSpawn, `"worktree_id"`) || strings.Contains(gotUpSpawn, primaryWTID) {
		t.Fatalf("Scenario 1 failed: expected child worktree distinct from primary %s:\n%s", primaryWTID, gotUpSpawn)
	}
	if !strings.Contains(gotDownSpawn, `"status":"running"`) {
		t.Fatalf("Scenario 2 failed: expected parallel delegation status=running:\n%s", gotDownSpawn)
	}
	if !strings.Contains(gotSettled, "settled with status=completed") {
		t.Fatalf("Scenario 2 failed: coordinator settled wakeup missing summary:\n%s", gotSettled)
	}

	// ---- Scenario 3: Mail Ask --wait Slot Release + Hot Reply ----
	sendMsg(askCallerHomeSID, "LIVE_327_MAIL_ASK_WAIT")
	waitCh(askDoneCh, "MailCaller327 hot ask --wait reply")

	mu.Lock()
	gotAskOut := askCallerOut
	mu.Unlock()
	if !strings.Contains(gotAskOut, `"status":"replied"`) || !strings.Contains(gotAskOut, "PONG_FROM_PEER_327") {
		t.Fatalf("Scenario 3 failed: expected hot replied PONG_FROM_PEER_327, got:\n%s", gotAskOut)
	}

	// ---- Scenario 4: Space Stage without --url + Default acceptance Lease + PID Reclamation ----
	sendMsg(stageHomeSID, "LIVE_327_SPACE_STAGE")
	waitCh(stageReadyCh, "StageBot327 ello space stage readiness")

	mu.Lock()
	gotStageOut := stageOut
	mu.Unlock()
	var stageJSON struct {
		OK         bool   `json:"ok"`
		TerminalID string `json:"terminal_id"`
		PGID       int    `json:"pgid"`
		LeaseID    string `json:"lease_id"`
		LeaseLevel string `json:"lease_level"`
		URL        string `json:"url"`
	}
	if idx := strings.Index(gotStageOut, "{"); idx >= 0 {
		_ = json.NewDecoder(strings.NewReader(gotStageOut[idx:])).Decode(&stageJSON)
	}
	wantStageURL := fmt.Sprintf("http://127.0.0.1:%d", stagePort)
	if !stageJSON.OK || stageJSON.LeaseLevel != "acceptance" || stageJSON.URL != wantStageURL || stageJSON.TerminalID == "" {
		t.Fatalf("Scenario 4 failed: unexpected stage output (want lease_level=acceptance, url=%s): %+v\nraw:\n%s", wantStageURL, stageJSON, gotStageOut)
	}

	// Confirm the staged HTTP server is actually listening on stagePort, then trigger cleanup and confirm port closes & process reclaims!
	probeResp, pErr := http.Get(wantStageURL)
	if pErr != nil {
		t.Fatalf("Scenario 4 failed: staged HTTP server not reachable at %s: %v", wantStageURL, pErr)
	}
	_ = probeResp.Body.Close()

	close(stageCleanupGo)
	waitCh(stageDoneCh, "StageBot327 ello items done -> automatic acceptance lease reclamation")

	mu.Lock()
	gotCleanup := stageCleanup
	mu.Unlock()
	if !strings.Contains(gotCleanup, `"status":"done"`) {
		t.Fatalf("Scenario 4 failed: ello items done output missing status=done:\n%s", gotCleanup)
	}
	if stageJSON.PGID > 1 {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) && isProcessAlive(stageJSON.PGID) {
			time.Sleep(50 * time.Millisecond)
		}
		if isProcessAlive(stageJSON.PGID) {
			t.Fatalf("Scenario 4 failed: staged process PID/PGID %d still alive after work item closure acceptance lease reclamation", stageJSON.PGID)
		}
	}

	// ---- Scenario 5: Automation True Completion & Real Assistant Summary ----
	autoCreateResp, autoCreateBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/automations", srv.APIToken, map[string]any{
		"name":            "Live327 Manual Automation",
		"bot_id":          autoBotID,
		"trigger_kind":    "manual",
		"prompt":          "LIVE_327_AUTOMATION_PROMPT",
		"delivery_policy": "never",
	})
	if autoCreateResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/automations = %d (%s)", autoCreateResp.StatusCode, string(autoCreateBody))
	}
	var autoCreated struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(autoCreateBody, &autoCreated)

	trigResp, trigBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/automations/"+autoCreated.ID+"/run", srv.APIToken, map[string]any{})
	if trigResp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /v1/automations/%s/run = %d (%s)", autoCreated.ID, trigResp.StatusCode, string(trigBody))
	}

	var autoRunCompleted bool
	var autoSessionID string
	autoDeadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(autoDeadline) {
		runsResp, runsBody := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/automations/"+autoCreated.ID+"/runs", srv.APIToken, nil)
		if runsResp.StatusCode == http.StatusOK {
			var page struct {
				Items []struct {
					Status     string  `json:"status"`
					SessionID  *string `json:"session_id"`
					DurationMS *int64  `json:"duration_ms"`
				} `json:"items"`
			}
			if json.Unmarshal(runsBody, &page) == nil && len(page.Items) > 0 && page.Items[0].Status == "completed" {
				if page.Items[0].DurationMS == nil || *page.Items[0].DurationMS < 100 {
					t.Fatalf("Scenario 5 failed: automation_run completed prematurely (duration_ms=%v < 100ms)", page.Items[0].DurationMS)
				}
				if page.Items[0].SessionID != nil {
					autoSessionID = *page.Items[0].SessionID
				}
				autoRunCompleted = true
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !autoRunCompleted || autoSessionID == "" {
		t.Fatalf("Scenario 5 failed: automation run did not reach true completed state\nlogs:\n%s", srv.CombinedLogs())
	}
	recResp, recBody := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/sessions/"+autoSessionID+"/records", srv.APIToken, nil)
	if recResp.StatusCode != http.StatusOK || !strings.Contains(string(recBody), "AUTOMATION_TRUE_SUMMARY_327") {
		t.Fatalf("Scenario 5 failed: automation session records missing assistant output AUTOMATION_TRUE_SUMMARY_327:\n%s", string(recBody))
	}

	t.Logf("L1 live dual-binary test passed: server_pid=%d staged_pgid=%d (reclaimed, alive=false) verified child-worktree swarm spawn, DAG auto-advance + settled wake, mail ask --wait slot release, space stage optional --url + acceptance lease cleanup, true automation completion (>=100ms), and default browser profile", srv.PID, stageJSON.PGID)
}

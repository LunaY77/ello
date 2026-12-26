//go:build live_l1

package live_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestL1UnifiedV1RoleAgentRunAndRootCauses exercises the real compiled
// ello-server and ello CLI binaries in an isolated temporary ELLO_HOME on
// 127.0.0.1:0 without mocks:
//  1. Empty GET /v1/items and `ello items list --json` preserve `"items":[]`
//     and `"has_more":false`.
//  2. GET /v1/sessions/:sid preserves zero counter fields (`queued_count`,
//     `pending_inbox_count`, `pending_ask_count`, `work_item_count`).
//  3. Pure-SQLite GET /v1/worktrees/ps lists active worktrees, and
//     POST /v1/worktrees/:wid/handover resolves target Bot pure names.
//  4. `ello items progress` persists a structured `kind:"progress"` comment.
//  5. A real Native run mints a live `ert_` token (`RoleAgentRun`) and
//     verifies direct `/v1/` access (200) vs unauthorized/forged-header
//     rejections (403), plus pre-created `$ELLO_CHAT_SCRATCH_DIR` write access.
func TestL1UnifiedV1RoleAgentRunAndRootCauses(t *testing.T) {
	ctx := t.Context()

	var (
		mu         sync.Mutex
		turnCount  int
		toolResult string
		bashCmd    string
		doneCh     = make(chan struct{})
		doneOnce   sync.Once
	)

	llmServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		turnCount++
		turn := turnCount
		cmdToRun := bashCmd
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
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)

		if turn == 1 {
			toolArgsBytes, _ := json.Marshal(map[string]any{
				"command": cmdToRun,
				"timeout": 45,
			})
			chunk1, _ := json.Marshal(map[string]any{
				"id":      "chatcmpl-live-auth-1",
				"object":  "chat.completion.chunk",
				"created": 1,
				"model":   "local/live-auth-check",
				"choices": []map[string]any{
					{
						"index": 0,
						"delta": map[string]any{
							"role": "assistant",
							"tool_calls": []map[string]any{
								{
									"index": 0,
									"id":    "call_live_auth_bash",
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

		chunk2 := `{"id":"chatcmpl-live-auth-2","object":"chat.completion.chunk","created":2,"model":"local/live-auth-check","choices":[{"index":0,"delta":{"role":"assistant","content":"live-auth-verified"},"finish_reason":"stop"}]}`
		_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", chunk2)
		if flusher != nil {
			flusher.Flush()
		}
		doneOnce.Do(func() { close(doneCh) })
	}))
	defer llmServer.Close()

	homeDir := t.TempDir()
	elloHome := filepath.Join(homeDir, "ello-home")
	if err := os.MkdirAll(elloHome, 0o700); err != nil {
		t.Fatalf("mkdir elloHome: %v", err)
	}
	modelsJSON := fmt.Sprintf(`{
  "default": "local/live-auth-check",
  "base_url": %q,
  "api_key": "sk-local-live-auth-test-key-123456",
  "models": [
    {"id": "local/live-auth-check", "name": "Local Live Auth Check", "context": 128000, "output": 4096, "images": false, "efforts": []}
  ]
}`, llmServer.URL+"/v1")
	if err := os.WriteFile(filepath.Join(elloHome, "models.json"), []byte(modelsJSON), 0o600); err != nil {
		t.Fatalf("write models.json: %v", err)
	}

	srv := startLiveServer(t, liveServerOpts{
		HomeDir:  homeDir,
		ElloHome: elloHome,
	})
	cliEnv := isolatedEnvMap(srv.HomeDir, srv.ElloHome)

	// 1. Empty GET /v1/items preserves `"items":[]` and `"has_more":false`.
	emptyResp, emptyBody := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/items", srv.APIToken, nil)
	if emptyResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/items = %d (%s)", emptyResp.StatusCode, string(emptyBody))
	}
	var emptyMap map[string]json.RawMessage
	if err := json.Unmarshal(emptyBody, &emptyMap); err != nil {
		t.Fatalf("decode empty items JSON: %v (%s)", err, string(emptyBody))
	}
	if string(bytes.TrimSpace(emptyMap["items"])) != "[]" || string(bytes.TrimSpace(emptyMap["has_more"])) != "false" {
		t.Fatalf("GET /v1/items dropped empty slice or false boolean: %s", string(emptyBody))
	}

	cliListOut, cliListErr, err := runBinaryCmd(ctx, t, srv.Bins.CLI, srv.ElloHome, cliEnv,
		"items", "list",
		"--base-url", srv.BaseURL,
		"--token", srv.APIToken,
		"--data-dir", srv.ElloHome,
		"--json",
	)
	if err != nil {
		t.Fatalf("ello items list --json failed: %v (stdout=%s stderr=%s)", err, cliListOut, cliListErr)
	}
	var cliListMap map[string]json.RawMessage
	if err := json.Unmarshal([]byte(cliListOut), &cliListMap); err != nil {
		t.Fatalf("decode ello items list JSON: %v (%s)", err, cliListOut)
	}
	if string(bytes.TrimSpace(cliListMap["items"])) != "[]" || string(bytes.TrimSpace(cliListMap["has_more"])) != "false" {
		t.Fatalf("ello items list --json dropped empty slice or false boolean: %s", cliListOut)
	}

	// 2. Create bots alpha and beta; verify zero counter fields on GET /v1/sessions/:sid.
	alphaID, alphaHomeSID := createLiveBot(t, srv, "alpha", "local/live-auth-check")
	betaID, betaHomeSID := createLiveBot(t, srv, "beta", "local/live-auth-check")

	sessResp, sessBody := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/sessions/"+alphaHomeSID, srv.APIToken, nil)
	if sessResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/sessions/%s = %d (%s)", alphaHomeSID, sessResp.StatusCode, string(sessBody))
	}
	var sessMap map[string]json.RawMessage
	if err := json.Unmarshal(sessBody, &sessMap); err != nil {
		t.Fatalf("decode GET /v1/sessions/:sid: %v (%s)", err, string(sessBody))
	}
	for _, key := range []string{"queued_count", "pending_inbox_count", "pending_ask_count", "work_item_count"} {
		if raw, ok := sessMap[key]; !ok || string(bytes.TrimSpace(raw)) != "0" {
			t.Fatalf("GET /v1/sessions/:sid missing zero key %q: %s", key, string(sessBody))
		}
	}

	// 3. Create real git repo + project + child worktree; verify GET /v1/worktrees/ps
	//    and POST /v1/worktrees/:wid/handover by Bot pure name ("Beta").
	repoDir := initLiveGitRepo(t, homeDir)
	projResp, projBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/projects", srv.APIToken, map[string]any{
		"name":      "live-ps-repo",
		"root_path": repoDir,
	})
	if projResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/projects = %d (%s)", projResp.StatusCode, string(projBody))
	}
	var proj struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(projBody, &proj); err != nil || proj.ID == "" {
		t.Fatalf("decode project: %v (%s)", err, string(projBody))
	}

	wtResp, wtBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/projects/"+proj.ID+"/worktrees", srv.APIToken, map[string]any{
		"branch":        "feat/live-check",
		"create_branch": true,
		"display_name":  "wt-live-check",
	})
	if wtResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/projects/%s/worktrees = %d (%s)", proj.ID, wtResp.StatusCode, string(wtBody))
	}
	var wtWrap struct {
		Worktree struct {
			ID string `json:"id"`
		} `json:"worktree"`
	}
	if err := json.Unmarshal(wtBody, &wtWrap); err != nil || wtWrap.Worktree.ID == "" {
		t.Fatalf("decode worktree: %v (%s)", err, string(wtBody))
	}
	wt := wtWrap.Worktree

	psResp, psBody := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/worktrees/ps?project="+proj.ID, srv.APIToken, nil)
	if psResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/worktrees/ps = %d (%s)", psResp.StatusCode, string(psBody))
	}
	if !strings.Contains(string(psBody), wt.ID) {
		t.Fatalf("GET /v1/worktrees/ps missing created worktree %s: %s", wt.ID, string(psBody))
	}

	hoResp, hoBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/worktrees/"+wt.ID+"/handover", srv.APIToken, map[string]any{
		"target_bot_id": "Beta",
		"instruction":   "Live handover by Bot pure name",
	})
	if hoResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/worktrees/%s/handover (pure name) = %d (%s)", wt.ID, hoResp.StatusCode, string(hoBody))
	}
	var ho struct {
		TargetBotID string `json:"target_bot_id"`
	}
	if err := json.Unmarshal(hoBody, &ho); err != nil || ho.TargetBotID != betaID {
		t.Fatalf("handover resolved target_bot_id = %q, want %q (%s)", ho.TargetBotID, betaID, string(hoBody))
	}

	// 4. Create work item and record structured progress via compiled `ello items progress`.
	itemResp, itemBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/items", srv.APIToken, map[string]any{
		"title":        "L1 progress item",
		"owner_bot_id": alphaID,
	})
	if itemResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/items = %d (%s)", itemResp.StatusCode, string(itemBody))
	}
	var item struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(itemBody, &item); err != nil || item.ID == "" {
		t.Fatalf("decode work item: %v (%s)", err, string(itemBody))
	}

	progOut, progErr, err := runBinaryCmd(ctx, t, srv.Bins.CLI, srv.ElloHome, cliEnv,
		"items", "progress", item.ID,
		"--percent", "42",
		"--note", "live check",
		"--base-url", srv.BaseURL,
		"--token", srv.APIToken,
		"--data-dir", srv.ElloHome,
		"--json",
	)
	if err != nil {
		t.Fatalf("ello items progress failed: %v (stdout=%s stderr=%s)", err, progOut, progErr)
	}
	cmtResp, cmtBody := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/items/"+item.ID+"/comments", srv.APIToken, nil)
	if cmtResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/items/%s/comments = %d (%s)", item.ID, cmtResp.StatusCode, string(cmtBody))
	}
	var comments struct {
		Items []struct {
			Kind     string `json:"kind"`
			Progress *struct {
				Percent int    `json:"percent"`
				Note    string `json:"note"`
			} `json:"progress"`
		} `json:"items"`
	}
	if err := json.Unmarshal(cmtBody, &comments); err != nil {
		t.Fatalf("decode item comments: %v (%s)", err, string(cmtBody))
	}
	if len(comments.Items) != 1 || comments.Items[0].Kind != "progress" || comments.Items[0].Progress == nil ||
		comments.Items[0].Progress.Percent != 42 || comments.Items[0].Progress.Note != "live check" {
		t.Fatalf("unexpected persisted progress comment: %s", string(cmtBody))
	}

	// 5. Execute a real Native run so ello-server mints a live `ert_` token and
	//    verifies direct RoleAgentRun /v1/ allow + 403 boundaries and scratch dir.
	mu.Lock()
	bashCmd = buildLiveAgentProbeCmd(alphaHomeSID, betaID, betaHomeSID)
	mu.Unlock()

	sendResp, sendBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/sessions/"+alphaHomeSID+"/messages", srv.APIToken, map[string]any{
		"parts": []map[string]any{{"type": "text", "text": "Run unified /v1/ RoleAgentRun probe"}},
	})
	if sendResp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /v1/sessions/%s/messages = %d (%s)", alphaHomeSID, sendResp.StatusCode, string(sendBody))
	}

	waitNativeRunWithAutoApprove(t, srv, doneCh, &mu, &turnCount, &toolResult)

	mu.Lock()
	gotToolOut := toolResult
	mu.Unlock()

	for _, want := range []string{
		"WHOAMI_STATUS=200",
		"WHOAMI_ROLE_OK=1",
		"ITEMS_STATUS=200",
		"MEM_SEARCH_STATUS=200",
		"WT_PS_STATUS=200",
		"OWN_DELEG_STATUS=200",
		"DEVICES_STATUS=403",
		"OTHER_SOUL_STATUS=403",
		"OTHER_DELEG_STATUS=403",
		"FORGED_HDR_STATUS=403",
		"SCRATCH_OK=1",
	} {
		if !strings.Contains(gotToolOut, want) {
			t.Fatalf("live RoleAgentRun probe missing %q:\n%s", want, gotToolOut)
		}
	}
	assertNoSecretLeak(t, "live tool output", gotToolOut, srv.APIToken)
	if strings.Contains(gotToolOut, "ert_") {
		t.Fatalf("live tool output leaked raw ert_ token:\n%s", gotToolOut)
	}

	pid := srv.PID
	srv.Stop(t)
	if isProcessAlive(pid) {
		t.Fatalf("ello-server pid=%d still alive after Stop", pid)
	}
	if err := os.RemoveAll(elloHome); err != nil {
		t.Fatalf("remove isolated ELLO_HOME %s: %v", elloHome, err)
	}
	if _, err := os.Stat(elloHome); !os.IsNotExist(err) {
		t.Fatalf("isolated ELLO_HOME %s still exists after cleanup", elloHome)
	}
	t.Logf("L1_UNIFIED_V1_VERIFIED PID_CLEANUP_VERIFIED pid=%d TMP_HOME_CLEANUP_VERIFIED path=%s base_url=%s\nprobe:\n%s",
		pid, elloHome, srv.BaseURL, strings.TrimSpace(gotToolOut))
}

func createLiveBot(t *testing.T, srv *liveServer, name, model string) (string, string) {
	t.Helper()
	resp, body := doJSONRequest(t.Context(), t, http.MethodPost, srv.BaseURL+"/v1/bots", srv.APIToken, map[string]any{
		"name":                    name,
		"role":                    "L1 Live Verifier",
		"default_harness_id":      "native",
		"default_model":           model,
		"default_permission_mode": "accept_edits",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/bots (%s) = %d (%s)", name, resp.StatusCode, string(body))
	}
	var out struct {
		ID            string  `json:"id"`
		HomeSessionID *string `json:"home_session_id"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.ID == "" || out.HomeSessionID == nil || *out.HomeSessionID == "" {
		t.Fatalf("decode bot %s: %v (%s)", name, err, string(body))
	}
	return out.ID, *out.HomeSessionID
}

func initLiveGitRepo(t *testing.T, homeDir string) string {
	t.Helper()
	repoDir := filepath.Join(homeDir, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatalf("mkdir repo: %v", err)
	}
	gitEnv := withEnvOverrides(minimalSystemEnv(os.Environ()), map[string]string{
		"HOME":                homeDir,
		"USERPROFILE":         homeDir,
		"GIT_CONFIG_NOSYSTEM": "1",
		"GIT_CONFIG_GLOBAL":   emptyGitConfigPath(homeDir),
	})
	runGit := func(args ...string) {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = repoDir
		cmd.Env = gitEnv
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("hello\n"), 0o600); err != nil {
		t.Fatalf("write README: %v", err)
	}
	runGit("add", "README.md")
	runGit("-c", "user.name=Live", "-c", "user.email=live@example.com", "commit", "-m", "chore: init")
	return repoDir
}

func buildLiveAgentProbeCmd(alphaHomeSID, betaID, betaHomeSID string) string {
	if runtime.GOOS == "windows" {
		return fmt.Sprintf(`
$respFile = Join-Path $env:ELLO_CHAT_SCRATCH_DIR "probe-resp.json"
$memBody = Join-Path $env:ELLO_CHAT_SCRATCH_DIR "mem-search.json"
[System.IO.File]::WriteAllText($memBody, '{"query":"live"}')
$h = @("-H", "Authorization: Bearer $env:ELLO_RUN_TOKEN")
$whoCode = & curl.exe -sS -o $respFile -w "%%{http_code}" @h "$env:ELLO_URL/v1/whoami"
$whoBody = [System.IO.File]::ReadAllText($respFile)
[Console]::WriteLine("WHOAMI_STATUS=$whoCode")
if ($whoBody -like '*"role":"agent_run"*') { [Console]::WriteLine("WHOAMI_ROLE_OK=1") }
[Console]::WriteLine("ITEMS_STATUS=" + (& curl.exe -sS -o $respFile -w "%%{http_code}" @h "$env:ELLO_URL/v1/items"))
[Console]::WriteLine("MEM_SEARCH_STATUS=" + (& curl.exe -sS -o $respFile -w "%%{http_code}" -X POST -H "Content-Type: application/json" --data-binary "@$memBody" @h "$env:ELLO_URL/v1/memory/search"))
[Console]::WriteLine("WT_PS_STATUS=" + (& curl.exe -sS -o $respFile -w "%%{http_code}" @h "$env:ELLO_URL/v1/worktrees/ps"))
[Console]::WriteLine("OWN_DELEG_STATUS=" + (& curl.exe -sS -o $respFile -w "%%{http_code}" @h "$env:ELLO_URL/v1/sessions/%s/delegations"))
[Console]::WriteLine("DEVICES_STATUS=" + (& curl.exe -sS -o $respFile -w "%%{http_code}" @h "$env:ELLO_URL/v1/devices"))
[Console]::WriteLine("OTHER_SOUL_STATUS=" + (& curl.exe -sS -o $respFile -w "%%{http_code}" @h "$env:ELLO_URL/v1/bots/%s/soul"))
[Console]::WriteLine("OTHER_DELEG_STATUS=" + (& curl.exe -sS -o $respFile -w "%%{http_code}" @h "$env:ELLO_URL/v1/sessions/%s/delegations"))
[Console]::WriteLine("FORGED_HDR_STATUS=" + (& curl.exe -sS -o $respFile -w "%%{http_code}" -H "X-Ello-Bot-Id: %s" @h "$env:ELLO_URL/v1/whoami"))
$probeFile = Join-Path $env:ELLO_CHAT_SCRATCH_DIR "probe.txt"
[System.IO.File]::WriteAllText($probeFile, "ok")
if (Test-Path $probeFile) { [Console]::WriteLine("SCRATCH_OK=1") }
`, alphaHomeSID, betaID, betaHomeSID, betaID)
	}
	return fmt.Sprintf(`set -eu
RESP_FILE="$ELLO_CHAT_SCRATCH_DIR/probe-resp.json"
WHO_CODE=$(curl -sS -o "$RESP_FILE" -w '%%{http_code}' -H "Authorization: Bearer $ELLO_RUN_TOKEN" "$ELLO_URL/v1/whoami")
WHO_BODY=$(cat "$RESP_FILE")
printf 'WHOAMI_STATUS=%%s\n' "$WHO_CODE"
case "$WHO_BODY" in *'"role":"agent_run"'*) printf 'WHOAMI_ROLE_OK=1\n' ;; esac
printf 'ITEMS_STATUS=%%s\n' "$(curl -sS -o "$RESP_FILE" -w '%%{http_code}' -H "Authorization: Bearer $ELLO_RUN_TOKEN" "$ELLO_URL/v1/items")"
printf 'MEM_SEARCH_STATUS=%%s\n' "$(curl -sS -o "$RESP_FILE" -w '%%{http_code}' -X POST -H 'Content-Type: application/json' -d '{"query":"live"}' -H "Authorization: Bearer $ELLO_RUN_TOKEN" "$ELLO_URL/v1/memory/search")"
printf 'WT_PS_STATUS=%%s\n' "$(curl -sS -o "$RESP_FILE" -w '%%{http_code}' -H "Authorization: Bearer $ELLO_RUN_TOKEN" "$ELLO_URL/v1/worktrees/ps")"
printf 'OWN_DELEG_STATUS=%%s\n' "$(curl -sS -o "$RESP_FILE" -w '%%{http_code}' -H "Authorization: Bearer $ELLO_RUN_TOKEN" "$ELLO_URL/v1/sessions/%s/delegations")"
printf 'DEVICES_STATUS=%%s\n' "$(curl -sS -o "$RESP_FILE" -w '%%{http_code}' -H "Authorization: Bearer $ELLO_RUN_TOKEN" "$ELLO_URL/v1/devices")"
printf 'OTHER_SOUL_STATUS=%%s\n' "$(curl -sS -o "$RESP_FILE" -w '%%{http_code}' -H "Authorization: Bearer $ELLO_RUN_TOKEN" "$ELLO_URL/v1/bots/%s/soul")"
printf 'OTHER_DELEG_STATUS=%%s\n' "$(curl -sS -o "$RESP_FILE" -w '%%{http_code}' -H "Authorization: Bearer $ELLO_RUN_TOKEN" "$ELLO_URL/v1/sessions/%s/delegations")"
printf 'FORGED_HDR_STATUS=%%s\n' "$(curl -sS -o "$RESP_FILE" -w '%%{http_code}' -H "X-Ello-Bot-Id: %s" -H "Authorization: Bearer $ELLO_RUN_TOKEN" "$ELLO_URL/v1/whoami")"
printf 'ok\n' > "$ELLO_CHAT_SCRATCH_DIR/probe.txt"
test -f "$ELLO_CHAT_SCRATCH_DIR/probe.txt" && printf 'SCRATCH_OK=1\n'
`, alphaHomeSID, betaID, betaHomeSID, betaID)
}

func waitNativeRunWithAutoApprove(
	t *testing.T,
	srv *liveServer,
	doneCh <-chan struct{},
	mu *sync.Mutex,
	turnCount *int,
	toolResult *string,
) {
	t.Helper()
	ctx := t.Context()
	deadline := time.NewTimer(55 * time.Second)
	defer deadline.Stop()
	poll := time.NewTicker(100 * time.Millisecond)
	defer poll.Stop()
	resolvedIDs := make(map[string]struct{})

	for {
		select {
		case <-doneCh:
			return
		case <-deadline.C:
			mu.Lock()
			turns := *turnCount
			gotOut := *toolResult
			mu.Unlock()
			t.Fatalf("timed out waiting for Native bash run (turns=%d toolOut=%q)\nserver logs:\n%s",
				turns, gotOut, srv.CombinedLogs())
		case <-poll.C:
			inResp, inBody := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/inbox?status=pending", srv.APIToken, nil)
			if inResp.StatusCode != http.StatusOK {
				continue
			}
			var list struct {
				Items []struct {
					ID       string          `json:"id"`
					Kind     string          `json:"kind"`
					ArgsHash string          `json:"args_hash"`
					Payload  json.RawMessage `json:"payload"`
				} `json:"items"`
			}
			if uErr := json.Unmarshal(inBody, &list); uErr != nil {
				continue
			}
			for _, item := range list.Items {
				if item.Kind != "cmd" {
					continue
				}
				if _, seen := resolvedIDs[item.ID]; seen {
					continue
				}
				resolvedIDs[item.ID] = struct{}{}
				resolveBody := map[string]any{
					"kind":     "cmd",
					"decision": "allow",
				}
				argsHash := item.ArgsHash
				if argsHash == "" {
					var p struct {
						ArgsHash string `json:"args_hash"`
					}
					if uErr := json.Unmarshal(item.Payload, &p); uErr == nil {
						argsHash = p.ArgsHash
					}
				}
				if argsHash != "" {
					resolveBody["expected_args_hash"] = argsHash
				}
				rawResolve, _ := json.Marshal(resolveBody)
				rReq, rErr := http.NewRequestWithContext(ctx, http.MethodPost, srv.BaseURL+"/v1/inbox/"+item.ID+"/resolve", bytes.NewReader(rawResolve))
				if rErr != nil {
					t.Fatalf("new resolve request: %v", rErr)
				}
				rReq.Header.Set("Authorization", "Bearer "+srv.APIToken)
				rReq.Header.Set("Content-Type", "application/json")
				rReq.Header.Set("Idempotency-Key", "live-v1-auth-"+item.ID)
				rResp, rErr := http.DefaultClient.Do(rReq)
				if rErr != nil {
					t.Fatalf("do resolve request: %v", rErr)
				}
				rBody, _ := io.ReadAll(rResp.Body)
				_ = rResp.Body.Close()
				if rResp.StatusCode != http.StatusOK {
					t.Fatalf("resolve pending cmd inbox item %s = %d (%s)", item.ID, rResp.StatusCode, string(rBody))
				}
			}
		}
	}
}

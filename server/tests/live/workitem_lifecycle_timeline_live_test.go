//go:build live_l1

package live_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestL1WorkItemAutoLifecycleTimelineAllSixCategories boots a real compiled
// `ello-server` daemon and invokes the real compiled `ello` CLI binary inside
// an isolated ELLO_HOME (with ELLO_DISABLE_LIVE_HARNESS_PROBE=1 and exact PID
// teardown) to verify all 6 automatic work item lifecycle system events end to
// end with zero duplicates:
//  1. Regular status transitions (`planned -> in_progress`, `in_progress -> waiting` with note, `done`).
//  2. Owner reassignment (`负责人由 ... 变更为 ...`, pure names without "@").
//  3. Collaborator share / upgrade / unshare (idempotent re-share writes zero duplicate).
//  4. External link add & remove (idempotent re-link writes zero duplicate).
//  5. Swarm child task spawn (`--work-item`) and `swarm complete` settlement.
//  6. GitHub `watch-pr` arming (both explicit `--item` and session auto-resolve),
//     `unwatch` cancellation, and real HMAC-SHA256 webhook firing.
func TestL1WorkItemAutoLifecycleTimelineAllSixCategories(t *testing.T) {
	ctx := t.Context()

	taskIDRe := regexp.MustCompile(`task_id=(stask_[A-Za-z0-9]+)`)

	var (
		mu sync.Mutex

		itemID                string
		cancelWatchID         string
		phase1Completed       bool
		sawMidPhase1LiveSteer bool
		slowStepWaitOnce      sync.Once
		swarmTaskDoneCh       = make(chan struct{})
		swarmTaskOnce         sync.Once
		leadPhase1Ch          = make(chan struct{})
		leadPhase1Once        sync.Once
		leadWebhookCh         = make(chan struct{})
		leadWebhookOnce       sync.Once
		leadFinishCh          = make(chan struct{})
		leadFinishOnce        sync.Once
		workerTurn            int
	)

	toolCallSSE := func(id, callID, cmd string) []byte {
		args, _ := json.Marshal(map[string]any{"command": cmd, "timeout": 45})
		b, _ := json.Marshal(map[string]any{
			"id":      id,
			"object":  "chat.completion.chunk",
			"created": 1,
			"model":   "local/live-369-check",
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
			"model":   "local/live-369-check",
			"choices": []map[string]any{{
				"index":         0,
				"delta":         map[string]any{"role": "assistant", "content": text},
				"finish_reason": "stop",
			}},
		})
		return b
	}

	type reqMsg struct {
		Role       string `json:"role"`
		ToolCallID string `json:"tool_call_id"`
		Content    any    `json:"content"`
	}

	extractToolOut := func(msgs []reqMsg, callID string) string {
		for _, m := range msgs {
			if m.Role != "tool" || m.ToolCallID != callID {
				continue
			}
			if s, ok := m.Content.(string); ok {
				return s
			}
			if raw, err := json.Marshal(m.Content); err == nil {
				return string(raw)
			}
		}
		return ""
	}

	decodeFirstJSON := func(raw string, dst any) {
		if idx := strings.Index(raw, "{"); idx >= 0 {
			_ = json.NewDecoder(strings.NewReader(raw[idx:])).Decode(dst)
		}
	}

	llmServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var reqPayload struct {
			Messages []reqMsg `json:"messages"`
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

		isWebhook := strings.Contains(latestUserText, "LunaY77/ello#369") && strings.Contains(latestUserText, "Pull request")
		isPhase2 := strings.Contains(latestUserText, "LIVE_369_PHASE_DONE")
		isSettledMail := strings.Contains(latestUserText, "[delegate:settled]") && strings.Contains(latestUserText, "settled with status=completed")

		mu.Lock()
		isPhase1Done := phase1Completed
		mu.Unlock()

		switch {
		// Worker receives delegated Swarm task and completes it.
		case strings.Contains(firstUserText, "[delegate]") && strings.Contains(firstUserText, "执行六类动态联调"):
			mu.Lock()
			workerTurn++
			turn := workerTurn
			mu.Unlock()
			if turn == 1 {
				m := taskIDRe.FindStringSubmatch(firstUserText)
				tid := ""
				if len(m) > 1 {
					tid = m[1]
				}
				writeChunk(toolCallSSE("w-369-1", "call_369_complete", fmt.Sprintf(`ello swarm complete --task %s --summary "all-six-ok" --json`, tid)))
			} else {
				swarmTaskOnce.Do(func() { close(swarmTaskDoneCh) })
				writeChunk(stopSSE("w-369-2", "worker-done-369"))
			}

		// Lead receives webhook-triggered once_wait wakeup -> acknowledge.
		case isWebhook:
			leadWebhookOnce.Do(func() { close(leadWebhookCh) })
			writeChunk(stopSSE("l-369-watch-ack", "watch-triggered-ack"))

		// Lead phase 2: close work item via `ello items done`.
		case isPhase2:
			mu.Lock()
			curItem := itemID
			hasDoneOut := extractToolOut(reqPayload.Messages, "call_369_done") != ""
			mu.Unlock()
			if !hasDoneOut {
				writeChunk(toolCallSSE("l-369-done", "call_369_done", fmt.Sprintf(`ello items done %s --json`, curItem)))
			} else {
				leadFinishOnce.Do(func() { close(leadFinishCh) })
				writeChunk(stopSSE("l-369-done-ok", "done-369"))
			}

		// Lead phase 1: exercise create, status transitions, owner reassignment, share/unshare,
		// swarm spawn, and watch-pr/unwatch. Checked BEFORE settled-mail ack so mid-Phase-1
		// LiveSteer injection of `[mail:...] settled with status=completed` never aborts Phase 1;
		// steps advance idempotently based on observed tool outputs.
		case strings.Contains(firstUserText, "LIVE_369_PHASE_LIFECYCLE") && !isPhase1Done:
			mu.Lock()
			if isSettledMail {
				sawMidPhase1LiveSteer = true
			}
			if out := extractToolOut(reqPayload.Messages, "call_369_create"); out != "" && itemID == "" {
				var created struct {
					ID string `json:"id"`
				}
				decodeFirstJSON(out, &created)
				itemID = created.ID
			}
			if out := extractToolOut(reqPayload.Messages, "call_369_watch_cancel"); out != "" && cancelWatchID == "" {
				var wres struct {
					WaitID string `json:"wait_id"`
				}
				decodeFirstJSON(out, &wres)
				cancelWatchID = wres.WaitID
			}
			curItem := itemID
			curCancelWID := cancelWatchID
			mu.Unlock()

			switch {
			case extractToolOut(reqPayload.Messages, "call_369_create") == "":
				writeChunk(toolCallSSE("l-369-1", "call_369_create", `ello items create --title "工作项六类自动动态实机验证" --json`))
			case extractToolOut(reqPayload.Messages, "call_369_inprog") == "":
				writeChunk(toolCallSSE("l-369-2", "call_369_inprog", fmt.Sprintf(`ello items update %s --status in_progress --json`, curItem)))
			case extractToolOut(reqPayload.Messages, "call_369_waiting") == "":
				writeChunk(toolCallSSE("l-369-3", "call_369_waiting", fmt.Sprintf(`ello items update %s --status waiting --waiting-note "等待 CI 与独立审查" --json`, curItem)))
			case extractToolOut(reqPayload.Messages, "call_369_owner") == "":
				writeChunk(toolCallSSE("l-369-4", "call_369_owner", fmt.Sprintf(`ello items update %s --owner WorkerTimeline369 --json`, curItem)))
			case extractToolOut(reqPayload.Messages, "call_369_share1") == "":
				writeChunk(toolCallSSE("l-369-5", "call_369_share1", fmt.Sprintf(`ello items share %s --with ReviewerTimeline369 --access read --json`, curItem)))
			case extractToolOut(reqPayload.Messages, "call_369_share_dup") == "":
				// Idempotent re-share with same level must produce zero duplicate entry.
				writeChunk(toolCallSSE("l-369-6", "call_369_share_dup", fmt.Sprintf(`ello items share %s --with ReviewerTimeline369 --access read --json`, curItem)))
			case extractToolOut(reqPayload.Messages, "call_369_share_write") == "":
				writeChunk(toolCallSSE("l-369-7", "call_369_share_write", fmt.Sprintf(`ello items share %s --with ReviewerTimeline369 --access write --json`, curItem)))
			case extractToolOut(reqPayload.Messages, "call_369_unshare") == "":
				writeChunk(toolCallSSE("l-369-8", "call_369_unshare", fmt.Sprintf(`ello items unshare %s --with ReviewerTimeline369 --json`, curItem)))
			case extractToolOut(reqPayload.Messages, "call_369_spawn") == "":
				writeChunk(toolCallSSE("l-369-9", "call_369_spawn", fmt.Sprintf(`ello swarm spawn --to WorkerTimeline369 --title "执行六类动态联调" --work-item %s --json`, curItem)))
			case extractToolOut(reqPayload.Messages, "call_369_watch_cancel") == "":
				// Explicit --item watch-pr followed by unwatch.
				writeChunk(toolCallSSE("l-369-10", "call_369_watch_cancel", fmt.Sprintf(`ello github watch-pr LunaY77/ello#368 --item %s --json`, curItem)))
			case extractToolOut(reqPayload.Messages, "call_369_unwatch") == "":
				// Simulate a slow step after swarm spawn so WorkerTimeline369's
				// `swarm complete` deterministically injects `settled with status=completed`
				// via LiveSteer mid-Phase-1 across both fast and slow CI runners.
				slowStepWaitOnce.Do(func() {
					select {
					case <-swarmTaskDoneCh:
					case <-r.Context().Done():
					case <-time.After(15 * time.Second):
					}
				})
				writeChunk(toolCallSSE("l-369-11", "call_369_unwatch", fmt.Sprintf(`ello github unwatch %s --json`, curCancelWID)))
			case extractToolOut(reqPayload.Messages, "call_369_watch_fire") == "":
				// Omit --item so server auto-resolves the unique active work item bound to this session!
				writeChunk(toolCallSSE("l-369-12", "call_369_watch_fire", `ello github watch-pr LunaY77/ello#369 --json`))
			default:
				mu.Lock()
				phase1Completed = true
				mu.Unlock()
				leadPhase1Once.Do(func() { close(leadPhase1Ch) })
				writeChunk(stopSSE("l-369-13", "phase1-complete"))
			}

		// Lead receives settled swarm reply wakeup after Phase 1 -> quietly acknowledge.
		case isSettledMail:
			writeChunk(stopSSE("l-369-swarm-ack", "swarm-settled-ack"))

		default:
			writeChunk(stopSSE("l-369-def", "ok"))
		}
	}))
	defer func() {
		llmServer.CloseClientConnections()
		llmServer.Close()
	}()

	homeDir := t.TempDir()
	elloHome := filepath.Join(homeDir, "ello-home")
	if err := os.MkdirAll(elloHome, 0o700); err != nil {
		t.Fatalf("mkdir elloHome: %v", err)
	}
	modelsJSON := fmt.Sprintf(`{
  "default": "local/live-369-check",
  "base_url": %q,
  "api_key": "sk-local-live-369-test-key-123456",
  "models": [
    {"id": "local/live-369-check", "name": "Local Live 369 Check", "context": 128000, "output": 4096, "images": false, "efforts": []}
  ]
}`, llmServer.URL+"/v1")
	if err := os.WriteFile(filepath.Join(elloHome, "models.json"), []byte(modelsJSON), 0o600); err != nil {
		t.Fatalf("write models.json: %v", err)
	}

	srv := startLiveServer(t, liveServerOpts{
		HomeDir:  homeDir,
		ElloHome: elloHome,
	})

	createBot := func(name string) (string, string) {
		t.Helper()
		resp, body := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/bots", srv.APIToken, map[string]any{
			"name":                    name,
			"role":                    "Live 369 Verifier",
			"default_harness_id":      "native",
			"default_model":           "local/live-369-check",
			"default_permission_mode": "full_access",
		})
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("POST /v1/bots(%s) = %d (%s)", name, resp.StatusCode, string(body))
		}
		var out struct {
			ID            string  `json:"id"`
			HomeSessionID *string `json:"home_session_id"`
		}
		if err := json.Unmarshal(body, &out); err != nil || out.HomeSessionID == nil {
			t.Fatalf("decode bot %s: %v (%s)", name, err, string(body))
		}
		return out.ID, *out.HomeSessionID
	}

	// Register GitHub connector for signed webhook delivery.
	whSecret := "whsec_live_369_timeline_secret"
	connResp, connBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/connectors", srv.APIToken, map[string]any{
		"kind":       "github",
		"name":       "Live369GitHub",
		"enabled":    true,
		"app_secret": whSecret,
		"config":     map[string]any{"auth_mode": "gh_cli", "host": "github.com"},
	})
	if connResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/connectors = %d (%s)", connResp.StatusCode, string(connBody))
	}
	var ghConn struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(connBody, &ghConn); err != nil || ghConn.ID == "" {
		t.Fatalf("decode github connector: %v (%s)", err, string(connBody))
	}

	_, leadHomeSID := createBot("LeadTimeline369")
	_, _ = createBot("WorkerTimeline369")
	_, _ = createBot("ReviewerTimeline369")

	sendUserMsg := func(sid, text string) {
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
		select {
		case <-ch:
		case <-time.After(30 * time.Second):
			t.Fatalf("timed out waiting for %s\nserver logs:\n%s", label, srv.CombinedLogs())
		}
	}

	// Phase 1: run status transitions, owner reassignment, share/unshare, swarm spawn/complete, watch-pr/unwatch, and auto-resolved watch-pr.
	sendUserMsg(leadHomeSID, "LIVE_369_PHASE_LIFECYCLE")
	waitCh(leadPhase1Ch, "lead phase 1 lifecycle commands")
	waitCh(swarmTaskDoneCh, "worker swarm task completion")

	mu.Lock()
	createdItemID := itemID
	gotMidPhase1Steer := sawMidPhase1LiveSteer
	mu.Unlock()
	if createdItemID == "" {
		t.Fatalf("expected created work item ID from phase 1")
	}
	if !gotMidPhase1Steer {
		t.Fatalf("expected worker swarm settlement LiveSteer message to inject during lead phase 1")
	}

	// Category 4: add an external PR link (twice to confirm idempotent dedup) and a URL link, then remove URL link.
	for i := 0; i < 2; i++ {
		linkResp, linkBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/items/"+createdItemID+"/links", srv.APIToken, map[string]any{
			"link_kind":  "github_pr",
			"target_ref": "LunaY77/ello#367",
			"label":      "PR #367",
		})
		if linkResp.StatusCode != http.StatusCreated {
			t.Fatalf("POST link PR #%d = %d (%s)", i, linkResp.StatusCode, string(linkBody))
		}
	}
	urlResp, urlBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/items/"+createdItemID+"/links", srv.APIToken, map[string]any{
		"link_kind":  "url",
		"target_ref": "https://example.com/issue-369-spec",
		"label":      "设计规格",
	})
	if urlResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST link URL = %d (%s)", urlResp.StatusCode, string(urlBody))
	}
	var urlLink struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(urlBody, &urlLink)
	delResp, delBody := doJSONRequest(ctx, t, http.MethodDelete, srv.BaseURL+"/v1/items/"+createdItemID+"/links/"+urlLink.ID, srv.APIToken, nil)
	if delResp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE link URL = %d (%s)", delResp.StatusCode, string(delBody))
	}

	// Category 6c: deliver real HMAC-SHA256 signed GitHub pull_request merged webhook for LunaY77/ello#369.
	whBody := []byte(`{"action":"closed","repository":{"full_name":"LunaY77/ello","html_url":"https://github.com/LunaY77/ello"},"pull_request":{"number":369,"title":"Work item lifecycle timeline","html_url":"https://github.com/LunaY77/ello/pull/369","state":"closed","merged":true,"merged_at":"2026-12-21T01:00:00Z","head":{"sha":"abc369"},"base":{"ref":"dev"}},"sender":{"id":1,"login":"LunaY77"}}`)
	mac := hmac.New(sha256.New, []byte(whSecret))
	_, _ = mac.Write(whBody)
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	whReq, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.BaseURL+"/v1/connectors/"+ghConn.ID+"/webhooks/github", strings.NewReader(string(whBody)))
	if err != nil {
		t.Fatalf("build webhook req: %v", err)
	}
	whReq.Header.Set("Content-Type", "application/json")
	whReq.Header.Set("X-GitHub-Event", "pull_request")
	whReq.Header.Set("X-GitHub-Delivery", "live-369-pr-merged-369")
	whReq.Header.Set("X-Hub-Signature-256", sig)
	whResp, err := http.DefaultClient.Do(whReq)
	if err != nil {
		t.Fatalf("POST github webhook: %v", err)
	}
	whRespBody, _ := io.ReadAll(whResp.Body)
	_ = whResp.Body.Close()
	if whResp.StatusCode != http.StatusOK {
		t.Fatalf("POST github webhook = %d (%s)", whResp.StatusCode, string(whRespBody))
	}
	waitCh(leadWebhookCh, "once_wait webhook wakeup for PR #369")

	// Phase 2: mark the work item done via `ello items done`.
	sendUserMsg(leadHomeSID, "LIVE_369_PHASE_DONE")
	waitCh(leadFinishCh, "lead phase 2 items done")

	// Verify via compiled `ello items show <id> --json` binary output!
	cliEnv := isolatedEnvMap(srv.HomeDir, srv.ElloHome)
	showOut, showErr, err := runBinaryCmd(ctx, t, srv.Bins.CLI, srv.ElloHome, cliEnv,
		"items", "show", createdItemID,
		"--base-url", srv.BaseURL,
		"--token", srv.APIToken,
		"--data-dir", srv.ElloHome,
		"--json",
	)
	if err != nil {
		t.Fatalf("ello items show %s --json failed: %v (stdout=%s stderr=%s)", createdItemID, err, showOut, showErr)
	}

	var detail struct {
		ID       string `json:"id"`
		Status   string `json:"status"`
		Comments []struct {
			ID         string `json:"id"`
			AuthorKind string `json:"author_kind"`
			Kind       string `json:"kind"`
			Body       string `json:"body"`
		} `json:"comments"`
	}
	if err := json.Unmarshal([]byte(showOut), &detail); err != nil {
		t.Fatalf("decode ello items show JSON: %v\nraw:\n%s", err, showOut)
	}
	if detail.ID != createdItemID || detail.Status != "done" {
		t.Fatalf("unexpected item detail after done: id=%s status=%s", detail.ID, detail.Status)
	}

	counts := make(map[string]int)
	var systemBodies []string
	for _, c := range detail.Comments {
		if c.AuthorKind == "system" {
			if c.Kind != "status_change" {
				t.Fatalf("system comment %s kind = %q, want status_change", c.ID, c.Kind)
			}
			counts[c.Body]++
			systemBodies = append(systemBodies, c.Body)
		}
	}

	expectedExactOnce := []string{
		"状态由 已规划 变更为 进行中",
		"状态变更为 等待中：等待 CI 与独立审查",
		"负责人由 LeadTimeline369 变更为 WorkerTimeline369",
		"已共享给 ReviewerTimeline369（只读）",
		"已共享给 ReviewerTimeline369（可写）",
		"已取消对 ReviewerTimeline369 的共享",
		"已派发子任务给 WorkerTimeline369：执行六类动态联调",
		"子任务已完成（WorkerTimeline369）：执行六类动态联调",
		"开始监听 PR LunaY77/ello#368",
		"已取消监听 PR LunaY77/ello#368",
		"开始监听 PR LunaY77/ello#369",
		"已关联 PR：LunaY77/ello#367",
		"已关联 链接：设计规格",
		"已移除关联：设计规格",
		"PR 监听触发（LunaY77/ello#369）：PR 已合并",
		"状态变更为 已完成",
	}

	for _, want := range expectedExactOnce {
		if counts[want] != 1 {
			t.Fatalf("expected system comment %q exactly once, got count=%d\nall system comments:\n%s",
				want, counts[want], strings.Join(systemBodies, "\n"))
		}
	}
	if len(systemBodies) != len(expectedExactOnce) {
		t.Fatalf("expected strictly %d system comments with zero duplicates or noise, got %d:\n%s",
			len(expectedExactOnce), len(systemBodies), strings.Join(systemBodies, "\n"))
	}
}

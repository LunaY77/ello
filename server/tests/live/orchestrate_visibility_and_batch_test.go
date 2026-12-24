//go:build live_l1

package live_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestL1OrchestrateVisibilityAutoShareBatchAndOfferNotify boots a real compiled
// ello-server and exercises the real compiled ello CLI binary under an isolated
// ELLO_HOME to verify all five end-to-end scenarios:
//  1. `mail send --to <self>` reports `swarm_created: true`, `created_session: true`,
//     `resolved_to_session_id`, and `routing_note`.
//  2. `ResolveBotOffer` (`created`) persists `bot.create_offer.resolved` on the
//     proposer session journal without polluting `ello mail inbox` with a
//     self-sent `status` bot_message.
//  3. `swarm spawn --work-item` auto-grants read-only `work_item_shares` so the
//     assigned Bot succeeds on `ello items show` while `ello items update` is
//     rejected with `WORK_ITEM_SCOPE_FORBIDDEN`.
//  4. `swarm status` (JSON + text) exposes `waiting_for_user: true`,
//     `pending_approval_count`, `pending_approvals`, and `last_progress_at`, and
//     `mail ask --wait --timeout 2` reports `target_state: "waiting_for_user"`
//     with live pending approvals when the target session is blocked on approval.
//  5. Three concurrent `ello mail reply` calls in the same window coalesce into
//     a single `[mail:batch count=3]` wakeup delivered to the coordinator session.
func TestL1OrchestrateVisibilityAutoShareBatchAndOfferNotify(t *testing.T) {
	ctx := t.Context()

	var (
		mu sync.Mutex

		// Scenario 1 & 2 (SelfBot): self-send + offer create + inbox read after resolve.
		selfTurn        int
		selfSendOut     string
		selfOfferOut    string
		selfInboxOut    string
		selfOfferReady  = make(chan struct{})
		selfOfferOnce   sync.Once
		offerResolvedCh = make(chan struct{})
		selfDoneCh      = make(chan struct{})
		selfDoneOnce    sync.Once

		// Scenario 3 & 4 (CoordBot + ReviewWorker + BlockedWorker).
		coordTurn          int
		coordWorkItemID    string
		coordSwarmID       string
		reviewShowOut      string
		reviewWriteOut     string
		swarmStatusJSONOut string
		swarmStatusTextOut string
		mailAskOut         string
		blockedInboxReady  = make(chan struct{})
		reviewDoneCh       = make(chan struct{})
		reviewDoneOnce     sync.Once
		coordDoneCh        = make(chan struct{})
		coordDoneOnce      sync.Once
		blockedTriggered   bool
		blockedSessionID   string

		// Scenario 5 (BatchCoord + BatchWorker).
		batchCoordTurn       int
		batchCoordWakeCounts int
		batchCoordPrompts    []string
		batchCoordDoneCh     = make(chan struct{})
		batchCoordDoneOnce   sync.Once
		batchWorkerReplied   bool
	)

	msgIDPattern := regexp.MustCompile(`msg_id=(bmsg_[A-Za-z0-9]+)`)

	toolCallSSE := func(id, callID, cmd string) []byte {
		args, _ := json.Marshal(map[string]any{"command": cmd, "timeout": 45})
		b, _ := json.Marshal(map[string]any{
			"id":      id,
			"object":  "chat.completion.chunk",
			"created": 1,
			"model":   "local/live-312-check",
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
			"model":   "local/live-312-check",
			"choices": []map[string]any{{
				"index":         0,
				"delta":         map[string]any{"role": "assistant", "content": text},
				"finish_reason": "stop",
			}},
		})
		return b
	}

	extractToolOutput := func(msgs []struct {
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
			if raw, err := json.Marshal(m.Content); err == nil {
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
		// --- Scenario 1 & 2: SelfBot ---
		case strings.Contains(firstUserText, "SCENARIO_SELF_AND_OFFER"):
			mu.Lock()
			selfTurn++
			turn := selfTurn
			if out := extractToolOutput(reqPayload.Messages, "call_self_send"); out != "" {
				selfSendOut = out
			}
			if out := extractToolOutput(reqPayload.Messages, "call_self_offer"); out != "" {
				selfOfferOut = out
			}
			if out := extractToolOutput(reqPayload.Messages, "call_self_inbox"); out != "" {
				selfInboxOut = out
			}
			mu.Unlock()

			switch turn {
			case 1:
				writeChunk(toolCallSSE("c-self-1", "call_self_send", `ello mail send --to SelfBot312 --kind handoff --wake=false --body "self-ping-312" --json`))
			case 2:
				writeChunk(toolCallSSE("c-self-2", "call_self_offer", `ello bot create --offer --name "OfferHelper312" --role "Helper" --json`))
			case 3:
				selfOfferOnce.Do(func() { close(selfOfferReady) })
				// Finish turn 1 cleanly so test can verify 0 extra runs are created by ResolveBotOffer.
				writeChunk(stopSSE("c-self-3", "offer-created"))
			case 4:
				select {
				case <-offerResolvedCh:
				case <-r.Context().Done():
					return
				}
				writeChunk(toolCallSSE("c-self-4", "call_self_inbox", `ello mail inbox --json`))
			default:
				selfDoneOnce.Do(func() { close(selfDoneCh) })
				writeChunk(stopSSE("c-self-5", "self-done"))
			}

		// --- Scenario 3: ReviewWorker (auto-shared readonly work item) ---
		case strings.Contains(firstUserText, "[delegate]") && strings.Contains(firstUserText, "Read-only review"):
			mu.Lock()
			wiID := coordWorkItemID
			showOut := extractToolOutput(reqPayload.Messages, "call_rev_show")
			writeOut := extractToolOutput(reqPayload.Messages, "call_rev_write")
			if showOut != "" {
				reviewShowOut = showOut
			}
			if writeOut != "" {
				reviewWriteOut = writeOut
			}
			mu.Unlock()

			switch {
			case showOut == "":
				writeChunk(toolCallSSE("c-rev-1", "call_rev_show", fmt.Sprintf("ello items show %s --json", wiID)))
			case writeOut == "":
				var cmd string
				if runtime.GOOS == "windows" {
					cmd = fmt.Sprintf(`ello items update %s --priority p0 --json; exit 0`, wiID)
				} else {
					cmd = fmt.Sprintf(`ello items update %s --priority p0 --json || true`, wiID)
				}
				writeChunk(toolCallSSE("c-rev-2", "call_rev_write", cmd))
			default:
				reviewDoneOnce.Do(func() { close(reviewDoneCh) })
				writeChunk(stopSSE("c-rev-3", "review-checked"))
			}

		// --- Scenario 4: BlockedWorker (blocks on interactive L2 cmd approval) ---
		case strings.Contains(firstUserText, "[delegate]") && strings.Contains(firstUserText, "Blocked approval task"):
			mu.Lock()
			already := blockedTriggered
			blockedTriggered = true
			mu.Unlock()
			if !already {
				// L2 compound bash command under ask mode triggers a pending cmd Inbox approval.
				writeChunk(toolCallSSE("c-blk-1", "call_blk_cmd", `echo pending-check && curl https://example.com`))
			} else {
				writeChunk(stopSSE("c-blk-2", "blocked-unblocked"))
			}

		// --- Scenario 3 & 4: CoordBot ---
		case strings.Contains(firstUserText, "SCENARIO_SWARM_AND_ASK"):
			mu.Lock()
			coordTurn++
			turn := coordTurn
			if out := extractToolOutput(reqPayload.Messages, "call_coord_wi"); out != "" && coordWorkItemID == "" {
				var wi struct {
					ID string `json:"id"`
				}
				if idx := strings.Index(out, "{"); idx >= 0 {
					_ = json.NewDecoder(strings.NewReader(out[idx:])).Decode(&wi)
					coordWorkItemID = wi.ID
				}
			}
			if out := extractToolOutput(reqPayload.Messages, "call_coord_spawn_rev"); out != "" && coordSwarmID == "" {
				var sp struct {
					SwarmID string `json:"swarm_id"`
				}
				if idx := strings.Index(out, "{"); idx >= 0 {
					_ = json.NewDecoder(strings.NewReader(out[idx:])).Decode(&sp)
					coordSwarmID = sp.SwarmID
				}
			}
			if out := extractToolOutput(reqPayload.Messages, "call_coord_spawn_blk"); out != "" && blockedSessionID == "" {
				var sp struct {
					AssignedSessionID string `json:"assigned_session_id"`
					Task              *struct {
						AssignedSessionID string `json:"assigned_session_id"`
					} `json:"task"`
					Target *struct {
						SessionID string `json:"session_id"`
					} `json:"target"`
				}
				if idx := strings.Index(out, "{"); idx >= 0 {
					_ = json.NewDecoder(strings.NewReader(out[idx:])).Decode(&sp)
					blockedSessionID = sp.AssignedSessionID
					if blockedSessionID == "" && sp.Task != nil {
						blockedSessionID = sp.Task.AssignedSessionID
					}
					if blockedSessionID == "" && sp.Target != nil {
						blockedSessionID = sp.Target.SessionID
					}
				}
			}
			if out := extractToolOutput(reqPayload.Messages, "call_coord_status_json"); out != "" {
				swarmStatusJSONOut = out
			}
			if out := extractToolOutput(reqPayload.Messages, "call_coord_status_text"); out != "" {
				swarmStatusTextOut = out
			}
			if out := extractToolOutput(reqPayload.Messages, "call_coord_mail_ask"); out != "" {
				mailAskOut = out
			}
			wiID := coordWorkItemID
			swmID := coordSwarmID
			blkSID := blockedSessionID
			if blkSID == "" {
				blkSID = "BlockedWorker312"
			}
			mu.Unlock()

			switch turn {
			case 1:
				writeChunk(toolCallSSE("c-crd-1", "call_coord_wi", `ello items create --title "Shared Review Item 312" --json`))
			case 2:
				writeChunk(toolCallSSE("c-crd-2", "call_coord_spawn_rev", fmt.Sprintf(`ello swarm spawn --to ReviewWorker312 --title "Read-only review" --work-item %s --json`, wiID)))
			case 3:
				writeChunk(toolCallSSE("c-crd-3", "call_coord_spawn_blk", fmt.Sprintf(`ello swarm spawn --to BlockedWorker312 --title "Blocked approval task" --swarm-id %s --json`, swmID)))
			case 4:
				// Wait until BlockedWorker312 has created its pending cmd Inbox item.
				select {
				case <-blockedInboxReady:
				case <-r.Context().Done():
					return
				}
				writeChunk(toolCallSSE("c-crd-4", "call_coord_status_json", fmt.Sprintf(`ello swarm status --swarm-id %s --json`, swmID)))
			case 5:
				writeChunk(toolCallSSE("c-crd-5", "call_coord_status_text", fmt.Sprintf(`ello swarm status --swarm-id %s --text`, swmID)))
			case 6:
				writeChunk(toolCallSSE("c-crd-6", "call_coord_mail_ask", fmt.Sprintf(`ello mail ask --to %s --swarm-id %s --question "Are you blocked?" --wait --timeout 2 --json`, blkSID, swmID)))
			default:
				coordDoneOnce.Do(func() { close(coordDoneCh) })
				writeChunk(stopSSE("c-crd-7", "coord-done"))
			}

		// --- Scenario 5: BatchWorker (replies concurrently to 3 questions) ---
		case strings.Contains(firstUserText, "[mail:batch count=3]") && strings.Contains(firstUserText, "BatchQuestion"):
			mu.Lock()
			done := batchWorkerReplied
			batchWorkerReplied = true
			mu.Unlock()
			if !done {
				matches := msgIDPattern.FindAllStringSubmatch(firstUserText, -1)
				if len(matches) < 3 {
					writeChunk(stopSSE("c-bw-err", fmt.Sprintf("expected 3 msg_ids, got %d", len(matches))))
					return
				}
				var cmd string
				if runtime.GOOS == "windows" {
					cmd = fmt.Sprintf(
						`$bin = if ($env:ELLO_CLI_COMMAND) { $env:ELLO_CLI_COMMAND } else { (Get-Command ello -ErrorAction Stop).Source }; `+
							`$specs = @('mail reply --to-msg %s --body "batch-reply-1" --json','mail reply --to-msg %s --body "batch-reply-2" --json','mail reply --to-msg %s --body "batch-reply-3" --json'); `+
							`$procs = foreach ($a in $specs) { $psi = New-Object System.Diagnostics.ProcessStartInfo; $psi.FileName = $bin; $psi.Arguments = $a; $psi.UseShellExecute = $false; $psi.RedirectStandardOutput = $true; $psi.RedirectStandardError = $true; [System.Diagnostics.Process]::Start($psi) }; `+
							`$readers = foreach ($p in $procs) { [PSCustomObject]@{ Proc = $p; Out = $p.StandardOutput.ReadToEndAsync(); Err = $p.StandardError.ReadToEndAsync() } }; `+
							`foreach ($r in $readers) { $r.Proc.WaitForExit(); Write-Output $r.Out.GetAwaiter().GetResult(); $e = $r.Err.GetAwaiter().GetResult(); if ($e) { Write-Error $e } }`,
						matches[0][1], matches[1][1], matches[2][1],
					)
				} else {
					cmd = fmt.Sprintf(
						`ello mail reply --to-msg %s --body "batch-reply-1" --json & `+
							`ello mail reply --to-msg %s --body "batch-reply-2" --json & `+
							`ello mail reply --to-msg %s --body "batch-reply-3" --json & wait`,
						matches[0][1], matches[1][1], matches[2][1],
					)
				}
				writeChunk(toolCallSSE("c-bw-1", "call_bw_reply3", cmd))
			} else {
				writeChunk(stopSSE("c-bw-2", "batch-replied"))
			}

		// --- Scenario 5: BatchCoord (sends 3 questions, then receives 1 coalesced batch wake) ---
		case strings.Contains(firstUserText, "SCENARIO_BATCH_COALESCE"):
			if strings.Contains(latestUserText, "[mail:") {
				mu.Lock()
				batchCoordWakeCounts++
				batchCoordPrompts = append(batchCoordPrompts, latestUserText)
				mu.Unlock()
				batchCoordDoneOnce.Do(func() { close(batchCoordDoneCh) })
				writeChunk(stopSSE("c-bc-rx", "batch-received"))
				return
			}
			mu.Lock()
			batchCoordTurn++
			turn := batchCoordTurn
			mu.Unlock()
			switch turn {
			case 1:
				var cmd string
				if runtime.GOOS == "windows" {
					cmd = `ello mail send --to BatchWorker312 --kind question --body "BatchQuestion-1" --wake=false --json; ello mail send --to BatchWorker312 --kind question --body "BatchQuestion-2" --wake=false --json; ello mail send --to BatchWorker312 --kind question --body "BatchQuestion-3" --wake=true --json`
				} else {
					cmd = `ello mail send --to BatchWorker312 --kind question --body "BatchQuestion-1" --wake=false --json && ello mail send --to BatchWorker312 --kind question --body "BatchQuestion-2" --wake=false --json && ello mail send --to BatchWorker312 --kind question --body "BatchQuestion-3" --wake=true --json`
				}
				writeChunk(toolCallSSE("c-bc-1", "call_bc_send3", cmd))
			default:
				writeChunk(stopSSE("c-bc-2", "batch-questions-sent"))
			}

		default:
			writeChunk(stopSSE("c-default", "ok"))
		}
	}))
	defer llmServer.Close()

	homeDir := t.TempDir()
	elloHome := filepath.Join(homeDir, "ello-home")
	if err := os.MkdirAll(elloHome, 0o700); err != nil {
		t.Fatalf("mkdir elloHome: %v", err)
	}
	modelsJSON := fmt.Sprintf(`{
  "default": "local/live-312-check",
  "base_url": %q,
  "api_key": "sk-local-live-312-test-key-123456",
  "models": [
    {"id": "local/live-312-check", "name": "Local Live 312 Check", "context": 128000, "output": 4096, "images": false, "efforts": []}
  ]
}`, llmServer.URL+"/v1")
	if err := os.WriteFile(filepath.Join(elloHome, "models.json"), []byte(modelsJSON), 0o600); err != nil {
		t.Fatalf("write models.json: %v", err)
	}

	srv := startLiveServer(t, liveServerOpts{
		HomeDir:  homeDir,
		ElloHome: elloHome,
	})

	createBot := func(name, permMode string) (string, string) {
		t.Helper()
		resp, body := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/bots", srv.APIToken, map[string]any{
			"name":                    name,
			"role":                    "Live 312 Verifier",
			"default_harness_id":      "native",
			"default_model":           "local/live-312-check",
			"default_permission_mode": permMode,
		})
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("POST /v1/bots (%s) = %d (%s)", name, resp.StatusCode, string(body))
		}
		var created struct {
			ID            string  `json:"id"`
			HomeSessionID *string `json:"home_session_id"`
		}
		if err := json.Unmarshal(body, &created); err != nil || created.ID == "" || created.HomeSessionID == nil || *created.HomeSessionID == "" {
			t.Fatalf("decode bot (%s): %v (%s)", name, err, string(body))
		}
		return created.ID, *created.HomeSessionID
	}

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
		timer := time.NewTimer(60 * time.Second)
		defer timer.Stop()
		select {
		case <-ch:
		case <-timer.C:
			t.Fatalf("timed out waiting for %s\nserver logs:\n%s", label, srv.CombinedLogs())
		}
	}

	_, selfHomeSID := createBot("SelfBot312", "full_access")
	_, coordHomeSID := createBot("CoordBot312", "full_access")
	_, _ = createBot("ReviewWorker312", "full_access")
	blockedBotID, _ := createBot("BlockedWorker312", "ask")
	_, batchCoordHomeSID := createBot("BatchCoord312", "full_access")
	_, _ = createBot("BatchWorker312", "full_access")

	// ---- Execute Scenario 1 & 2: SelfBot self-send + offer resolve status notify ----
	sendUserMsg(selfHomeSID, "SCENARIO_SELF_AND_OFFER")
	waitCh(selfOfferReady, "SelfBot self-send and bot offer creation")

	mu.Lock()
	gotSelfSend := selfSendOut
	gotSelfOffer := selfOfferOut
	mu.Unlock()

	var selfSendJSON struct {
		OK                  bool   `json:"ok"`
		SwarmCreated        bool   `json:"swarm_created"`
		CreatedSession      bool   `json:"created_session"`
		ResolvedToSessionID string `json:"resolved_to_session_id"`
		RoutingNote         string `json:"routing_note"`
	}
	if idx := strings.Index(gotSelfSend, "{"); idx >= 0 {
		_ = json.NewDecoder(strings.NewReader(gotSelfSend[idx:])).Decode(&selfSendJSON)
	}
	if !selfSendJSON.OK || selfSendJSON.SwarmCreated || selfSendJSON.CreatedSession ||
		selfSendJSON.ResolvedToSessionID != selfHomeSID ||
		selfSendJSON.RoutingNote == "" {
		t.Fatalf("Scenario 1 failed: unexpected pure P2P self mail send output: %+v\nraw:\n%s", selfSendJSON, gotSelfSend)
	}

	var offerJSON struct {
		OfferID string `json:"offer_id"`
	}
	if idx := strings.Index(gotSelfOffer, "{"); idx >= 0 {
		_ = json.NewDecoder(strings.NewReader(gotSelfOffer[idx:])).Decode(&offerJSON)
	}
	if offerJSON.OfferID == "" {
		t.Fatalf("Scenario 2 failed: missing offer_id in output:\n%s", gotSelfOffer)
	}

	// Wait briefly for turn 1 of SelfBot to settle, then resolve the offer via public control plane.
	resResp, resBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/sessions/"+selfHomeSID+"/bot-offers/"+offerJSON.OfferID, srv.APIToken, map[string]any{
		"status":           "created",
		"created_bot_id":   "bot_offer_live_312",
		"created_bot_name": "OfferHelper312",
	})
	if resResp.StatusCode != http.StatusOK {
		t.Fatalf("POST bot-offers resolve = %d (%s)", resResp.StatusCode, string(resBody))
	}
	close(offerResolvedCh)

	// Confirm SelfBot's inbox has ZERO self-sent offer status pollution while
	// the session journal records the canonical `bot.create_offer.resolved` notice.
	sendUserMsg(selfHomeSID, "SCENARIO_SELF_AND_OFFER_CHECK_INBOX")
	waitCh(selfDoneCh, "SelfBot inbox check after offer resolve")

	mu.Lock()
	gotSelfInbox := selfInboxOut
	mu.Unlock()
	if strings.Contains(gotSelfInbox, offerJSON.OfferID) || strings.Contains(gotSelfInbox, `"kind": "status"`) || strings.Contains(gotSelfInbox, `"kind":"status"`) {
		t.Fatalf("Scenario 2 failed: proposer inbox unexpectedly polluted by bot offer status receipt:\n%s", gotSelfInbox)
	}
	selfRecResp, selfRecBody := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/sessions/"+selfHomeSID+"/records", srv.APIToken, nil)
	if selfRecResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/sessions/%s/records = %d (%s)", selfHomeSID, selfRecResp.StatusCode, string(selfRecBody))
	}
	for _, want := range []string{"bot.create_offer.resolved", offerJSON.OfferID, "bot_offer_live_312", "OfferHelper312"} {
		if !strings.Contains(string(selfRecBody), want) {
			t.Fatalf("Scenario 2 failed: proposer session records missing %q:\n%s", want, string(selfRecBody))
		}
	}

	// ---- Execute Scenario 3 & 4: swarm spawn --work-item + swarm status + mail ask timeout diagnostics ----
	sendUserMsg(coordHomeSID, "SCENARIO_SWARM_AND_ASK")

	// Poll /v1/inbox until BlockedWorker312 creates its pending cmd approval card.
	var pendingBlockedInboxID string
	inboxDeadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(inboxDeadline) {
		inResp, inBody := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/inbox?state=pending", srv.APIToken, nil)
		if inResp.StatusCode == http.StatusOK {
			var list struct {
				Items []struct {
					ID    string `json:"id"`
					Kind  string `json:"kind"`
					BotID string `json:"bot_id"`
				} `json:"items"`
			}
			if json.Unmarshal(inBody, &list) == nil {
				for _, it := range list.Items {
					if it.Kind == "cmd" && it.BotID == blockedBotID {
						pendingBlockedInboxID = it.ID
						break
					}
				}
			}
		}
		if pendingBlockedInboxID != "" {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if pendingBlockedInboxID == "" {
		t.Fatalf("Scenario 4 failed: BlockedWorker312 never created a pending cmd inbox item\nlogs:\n%s", srv.CombinedLogs())
	}
	close(blockedInboxReady)

	waitCh(reviewDoneCh, "ReviewWorker readonly work_item check")
	waitCh(coordDoneCh, "CoordBot swarm status and mail ask check")

	// Reject the pending cmd approval so BlockedWorker312 unblocks cleanly before teardown.
	_, _ = doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/inbox/"+pendingBlockedInboxID+"/resolve", srv.APIToken, map[string]any{
		"decision": map[string]any{"decision": "deny"},
	})

	mu.Lock()
	gotRevShow := reviewShowOut
	gotRevWrite := reviewWriteOut
	gotSwarmJSON := swarmStatusJSONOut
	gotSwarmText := swarmStatusTextOut
	gotMailAsk := mailAskOut
	mu.Unlock()

	if !strings.Contains(gotRevShow, "Shared Review Item 312") {
		t.Fatalf("Scenario 3 failed: ReviewWorker `ello items show` did not return shared item:\n%s", gotRevShow)
	}
	if !strings.Contains(gotRevWrite, "WORK_ITEM_SCOPE_FORBIDDEN") {
		t.Fatalf("Scenario 3 failed: ReviewWorker write was not rejected with WORK_ITEM_SCOPE_FORBIDDEN:\n%s", gotRevWrite)
	}

	var swarmStatusParsed struct {
		OK    bool `json:"ok"`
		Tasks []struct {
			Title                string `json:"title"`
			WaitingForUser       bool   `json:"waiting_for_user"`
			PendingApprovalCount int    `json:"pending_approval_count"`
			PendingApprovals     []struct {
				ID   string `json:"id"`
				Kind string `json:"kind"`
			} `json:"pending_approvals"`
			LastProgressAt string `json:"last_progress_at"`
		} `json:"tasks"`
	}
	if idx := strings.Index(gotSwarmJSON, "{"); idx >= 0 {
		_ = json.NewDecoder(strings.NewReader(gotSwarmJSON[idx:])).Decode(&swarmStatusParsed)
	}
	foundBlockedTask := false
	for _, tk := range swarmStatusParsed.Tasks {
		if tk.Title == "Blocked approval task" {
			foundBlockedTask = true
			if !tk.WaitingForUser || tk.PendingApprovalCount < 1 || len(tk.PendingApprovals) < 1 || tk.LastProgressAt == "" {
				t.Fatalf("Scenario 4 failed: swarm status missing waiting_for_user/approvals/last_progress_at: %+v\nraw:\n%s", tk, gotSwarmJSON)
			}
		}
	}
	if !foundBlockedTask {
		t.Fatalf("Scenario 4 failed: Blocked approval task not found in swarm status:\n%s", gotSwarmJSON)
	}
	if !strings.Contains(gotSwarmText, "WAITING_FOR_USER") || !strings.Contains(gotSwarmText, "LAST_PROGRESS_AT") {
		t.Fatalf("Scenario 4 failed: swarm status --text missing WAITING_FOR_USER / LAST_PROGRESS_AT:\n%s", gotSwarmText)
	}

	var mailAskParsed struct {
		OK                         bool   `json:"ok"`
		Status                     string `json:"status"`
		WakeMode                   string `json:"wake_mode"`
		TargetState                string `json:"target_state"`
		TargetPendingApprovalCount int    `json:"target_pending_approval_count"`
		TargetPendingApprovals     []struct {
			ID   string `json:"id"`
			Kind string `json:"kind"`
		} `json:"target_pending_approvals"`
		TargetLastActivityAt string `json:"target_last_activity_at"`
	}
	if idx := strings.Index(gotMailAsk, "{"); idx >= 0 {
		_ = json.NewDecoder(strings.NewReader(gotMailAsk[idx:])).Decode(&mailAskParsed)
	}
	if !mailAskParsed.OK || mailAskParsed.Status != "timeout" || mailAskParsed.WakeMode != "hot" ||
		mailAskParsed.TargetState != "waiting_for_user" || mailAskParsed.TargetPendingApprovalCount < 1 ||
		len(mailAskParsed.TargetPendingApprovals) < 1 || mailAskParsed.TargetLastActivityAt == "" {
		t.Fatalf("Scenario 4 failed: mail ask timeout diagnostics mismatch: %+v\nraw:\n%s", mailAskParsed, gotMailAsk)
	}

	// ---- Execute Scenario 5: 3 concurrent replies coalesce into 1 wake ----
	sendUserMsg(batchCoordHomeSID, "SCENARIO_BATCH_COALESCE")
	waitCh(batchCoordDoneCh, "BatchCoord coalesced 3-reply wakeup")

	// Allow a short settle window to confirm no stray 2nd/3rd wakeup fires.
	time.Sleep(300 * time.Millisecond)

	mu.Lock()
	wakeCnt := batchCoordWakeCounts
	prompts := append([]string(nil), batchCoordPrompts...)
	mu.Unlock()
	if wakeCnt != 1 || len(prompts) != 1 {
		t.Fatalf("Scenario 5 failed: expected exactly 1 coalesced wakeup for 3 concurrent replies, got %d: %v", wakeCnt, prompts)
	}
	if !strings.HasPrefix(prompts[0], "[mail:batch count=3]\n") ||
		!strings.Contains(prompts[0], "batch-reply-1") ||
		!strings.Contains(prompts[0], "batch-reply-2") ||
		!strings.Contains(prompts[0], "batch-reply-3") {
		t.Fatalf("Scenario 5 failed: coalesced wakeup missing [mail:batch count=3] or reply payloads:\n%s", prompts[0])
	}

	// Verify persisted records for BatchCoord contain the exact coalesced header.
	recResp, recBody := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/sessions/"+batchCoordHomeSID+"/records", srv.APIToken, nil)
	if recResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/sessions/%s/records = %d (%s)", batchCoordHomeSID, recResp.StatusCode, string(recBody))
	}
	if !strings.Contains(string(recBody), "[mail:batch count=3]") {
		t.Fatalf("Scenario 5 failed: persisted BatchCoord records missing [mail:batch count=3]:\n%s", string(recBody))
	}

	t.Logf("L1 live compiled ello-server pid=%d + ello CLI verified all 5 scenarios (self-send swarm_created, offer zero-inbox-pollution session notice, swarm --work-item readonly share, swarm status & mail ask waiting_for_user diagnostics, and 3-reply single coalesced batch wake)", srv.PID)
}

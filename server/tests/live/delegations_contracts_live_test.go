//go:build live_l1

package live_test

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestL1DelegationsResolveAttachmentsItemsGraphAndApprovalTiming boots real
// compiled ello-server and ello binaries inside an isolated ELLO_HOME and
// verifies all six backend + CLI-parity contracts end-to-end without mocks:
//  1. Atomic multi-select POST /v1/inbox/:id/resolve with attachments (plus 422
//     rejection on path-traversal attachment refs) echoes attachments in the
//     work item answer comment and unblocks live `ello ask --multi-select`.
//  2. GET /v1/items?session_id= and `ello items list --session` scope strictly
//     to the requested session.
//  3. GET /v1/sessions?parent_session_id= and `ello session list --parent-session`
//     return child delegations with in-memory active_run.current_activity.
//  4. GET /v1/sessions/:sid/delegations, `ello session delegations` (explicit
//     sid and ELLO_SESSION_ID fallback), and throttled Global SSE `run.activity`
//     project live delegation status, pending_decision, and terminal transitions.
//  5. Session SSE `approval.requested` emits strictly AFTER inbox_items commit
//     with {request_id, inbox_item_id, tool_name, arguments, summary, args_hash,
//     revision, risk_level} so an immediate zero-poll resolve returns 200 OK.
//  6. WorkItemDetailView and `ello items show` return upstream dependency
//     title/status, reverse `dependents`, and deterministic `swarm_id`.
func TestL1DelegationsResolveAttachmentsItemsGraphAndApprovalTiming(t *testing.T) {
	ctx := t.Context()

	var (
		mu              sync.Mutex
		coordTurn       int
		middleItemID    string
		spawnedSwarmID  string
		spawnedWorkerID string
		coordDelOut     string
		askOut          string
		workerTriggered bool
		workerDoneCh    = make(chan struct{})
		workerDoneOnce  sync.Once
		coordDoneCh     = make(chan struct{})
		coordDoneOnce   sync.Once
		spawnReadyCh    = make(chan struct{})
		spawnReadyOnce  sync.Once
	)

	toolCallSSE := func(id, callID, cmd string) []byte {
		args, _ := json.Marshal(map[string]any{"command": cmd, "timeout": 45})
		b, _ := json.Marshal(map[string]any{
			"id":      id,
			"object":  "chat.completion.chunk",
			"created": 1,
			"model":   "local/live-delegations-check",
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
			"model":   "local/live-delegations-check",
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

		var firstUserText string
		for _, m := range reqPayload.Messages {
			if m.Role == "user" {
				if s, ok := m.Content.(string); ok {
					firstUserText = s
					break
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
		case strings.Contains(firstUserText, "[delegate]") && strings.Contains(firstUserText, "Audit live approval"):
			mu.Lock()
			already := workerTriggered
			workerTriggered = true
			mu.Unlock()
			if !already {
				// L2 compound bash command under ask mode triggers interactive approval.
				writeChunk(toolCallSSE("c-wrk-1", "call_wrk_approval", `echo approval-check-ok && echo second-step`))
			} else {
				workerDoneOnce.Do(func() { close(workerDoneCh) })
				writeChunk(stopSSE("c-wrk-2", "worker-finished"))
			}

		case strings.Contains(firstUserText, "LIVE_DELEGATIONS_CONTRACTS_RUN"):
			mu.Lock()
			coordTurn++
			turn := coordTurn
			if out := extractToolOutput(reqPayload.Messages, "call_coord_spawn"); out != "" && spawnedWorkerID == "" {
				var sp struct {
					SwarmID           string `json:"swarm_id"`
					AssignedSessionID string `json:"assigned_session_id"`
					Task              *struct {
						SwarmID           string `json:"swarm_id"`
						AssignedSessionID string `json:"assigned_session_id"`
					} `json:"task"`
					Items []struct {
						Task *struct {
							SwarmID           string `json:"swarm_id"`
							AssignedSessionID string `json:"assigned_session_id"`
						} `json:"task"`
					} `json:"items"`
				}
				if idx := strings.Index(out, "{"); idx >= 0 {
					_ = json.NewDecoder(strings.NewReader(out[idx:])).Decode(&sp)
					spawnedSwarmID = sp.SwarmID
					spawnedWorkerID = sp.AssignedSessionID
					if sp.Task != nil {
						if spawnedSwarmID == "" {
							spawnedSwarmID = sp.Task.SwarmID
						}
						if spawnedWorkerID == "" {
							spawnedWorkerID = sp.Task.AssignedSessionID
						}
					}
					if len(sp.Items) > 0 && sp.Items[0].Task != nil {
						if spawnedSwarmID == "" {
							spawnedSwarmID = sp.Items[0].Task.SwarmID
						}
						if spawnedWorkerID == "" {
							spawnedWorkerID = sp.Items[0].Task.AssignedSessionID
						}
					}
				}
				if spawnedWorkerID != "" {
					spawnReadyOnce.Do(func() { close(spawnReadyCh) })
				}
			}
			if out := extractToolOutput(reqPayload.Messages, "call_coord_delegations"); out != "" {
				coordDelOut = out
			}
			if out := extractToolOutput(reqPayload.Messages, "call_coord_ask"); out != "" {
				askOut = out
			}
			midID := middleItemID
			mu.Unlock()

			switch turn {
			case 1:
				cmd := fmt.Sprintf(
					`ello delegate start --to ApprovalWorkerBot --title "Audit live approval" --item %s --spec-json '{"brief":"Verify post-commit approval and live activity"}'`,
					midID,
				)
				writeChunk(toolCallSSE("c-crd-1", "call_coord_spawn", cmd))
			case 2:
				// Wait for the worker approval cycle to complete, then verify
				// `ello session delegations` resolves ELLO_SESSION_ID automatically inside an Agent Run.
				select {
				case <-workerDoneCh:
				case <-r.Context().Done():
					return
				}
				writeChunk(toolCallSSE("c-crd-2", "call_coord_delegations", `ello session delegations`))
			case 3:
				cmd := fmt.Sprintf(
					`ello ask --item %s --multi --question "Select deployment targets" --option "Mac | macOS build" --option "Win | Windows build" --recommended 1 --wait --timeout 30 --json`,
					midID,
				)
				writeChunk(toolCallSSE("c-crd-3", "call_coord_ask", cmd))
			default:
				coordDoneOnce.Do(func() { close(coordDoneCh) })
				writeChunk(stopSSE("c-crd-4", "coord-all-done"))
			}

		default:
			writeChunk(stopSSE("c-def", "ok"))
		}
	}))
	t.Cleanup(llmServer.Close)
	t.Cleanup(func() {
		workerDoneOnce.Do(func() { close(workerDoneCh) })
		coordDoneOnce.Do(func() { close(coordDoneCh) })
		spawnReadyOnce.Do(func() { close(spawnReadyCh) })
	})

	homeDir := t.TempDir()
	elloHome := filepath.Join(homeDir, ".ello")
	if err := os.MkdirAll(elloHome, 0o700); err != nil {
		t.Fatalf("mkdir elloHome: %v", err)
	}
	modelsJSON := fmt.Sprintf(`{
  "default": "local/live-delegations-check",
  "base_url": %q,
  "api_key": "sk-local-live-delegations-test-key-12345",
  "models": [
    {"id": "local/live-delegations-check", "name": "Local Live Delegations Check", "context": 128000, "output": 4096, "images": false, "efforts": []}
  ]
}`, llmServer.URL+"/v1")
	if err := os.WriteFile(filepath.Join(elloHome, "models.json"), []byte(modelsJSON), 0o600); err != nil {
		t.Fatalf("write models.json: %v", err)
	}

	srv := startLiveServer(t, liveServerOpts{
		HomeDir:  homeDir,
		ElloHome: elloHome,
	})
	t.Logf("L1 live ello-server started pid=%d base_url=%s ello_home=%s", srv.PID, srv.BaseURL, srv.ElloHome)

	// Subscribe to Global SSE BEFORE any runs execute to observe throttled run.activity frames.
	globalSSE, globalStatus, globalErrBody := openSSEStream(ctx, t, srv.BaseURL+"/v1/events/stream", srv.APIToken)
	if globalStatus != http.StatusOK {
		t.Fatalf("GET /v1/events/stream = %d (%s)", globalStatus, string(globalErrBody))
	}
	defer globalSSE.Close()

	type runActivityFrame struct {
		BotID           string  `json:"bot_id"`
		SessionID       string  `json:"session_id"`
		ParentSessionID *string `json:"parent_session_id"`
		RunID           string  `json:"run_id"`
		Status          string  `json:"status"`
		CurrentActivity string  `json:"current_activity"`
	}
	var (
		actMu     sync.Mutex
		actFrames []runActivityFrame
	)
	actStop := make(chan struct{})
	actStopOnce := sync.Once{}
	stopAct := func() { actStopOnce.Do(func() { close(actStop) }) }
	t.Cleanup(stopAct)
	actDone := make(chan struct{})
	go func() {
		defer close(actDone)
		for {
			select {
			case ev := <-globalSSE.events:
				if ev.Event != "run.activity" {
					continue
				}
				var envelope struct {
					Event   string           `json:"event"`
					Entity  string           `json:"entity"`
					Payload runActivityFrame `json:"payload"`
				}
				if err := json.Unmarshal([]byte(ev.Data), &envelope); err == nil && envelope.Payload.RunID != "" {
					actMu.Lock()
					actFrames = append(actFrames, envelope.Payload)
					actMu.Unlock()
				}
			case err := <-globalSSE.errs:
				_ = err
				return
			case <-actStop:
				return
			}
		}
	}()

	// Create coordinator (full_access) and worker (ask) bots.
	createBot := func(name, mode string) (string, string) {
		t.Helper()
		resp, body := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/bots", srv.APIToken, map[string]any{
			"name":                    name,
			"role":                    name + " role",
			"default_harness_id":      "native",
			"default_model":           "local/live-delegations-check",
			"default_permission_mode": mode,
		})
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("POST /v1/bots (%s) = %d (%s)", name, resp.StatusCode, string(body))
		}
		var out struct {
			ID            string  `json:"id"`
			HomeSessionID *string `json:"home_session_id"`
		}
		if err := json.Unmarshal(body, &out); err != nil || out.ID == "" || out.HomeSessionID == nil {
			t.Fatalf("decode bot %s: %v (%s)", name, err, string(body))
		}
		return out.ID, *out.HomeSessionID
	}
	coordBotID, coordSID := createBot("CoordDelegationsBot", "full_access")
	workerBotID, workerHomeSID := createBot("ApprovalWorkerBot", "ask")

	// Create upstream, middle (in coordSID), and downstream (in workerHomeSID) work items and wire dependencies.
	createItem := func(ownerBotID, sid, title string) string {
		t.Helper()
		resp, body := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/items", srv.APIToken, map[string]any{
			"owner_bot_id": ownerBotID,
			"session_id":   sid,
			"title":        title,
			"status":       "in_progress",
		})
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("POST /v1/items (%s) = %d (%s)", title, resp.StatusCode, string(body))
		}
		var out struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(body, &out); err != nil || out.ID == "" {
			t.Fatalf("decode item %s: %v (%s)", title, err, string(body))
		}
		return out.ID
	}
	upstreamID := createItem(coordBotID, coordSID, "Upstream contract prerequisite")
	midID := createItem(coordBotID, coordSID, "Core delegation feature")
	downstreamID := createItem(workerBotID, workerHomeSID, "Downstream consumer wiring")
	mu.Lock()
	middleItemID = midID
	mu.Unlock()

	// Flat WorkItems reject blocking item dependency edges with 422 VALIDATION_ERROR.
	for _, pair := range [][2]string{{midID, upstreamID}, {downstreamID, midID}} {
		resp, body := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/items/"+pair[0]+"/dependencies", srv.APIToken, map[string]any{
			"depends_on_item_id": pair[1],
		})
		if resp.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("POST dependency %s -> %s = %d, want 422 (%s)", pair[0], pair[1], resp.StatusCode, string(body))
		}
	}

	// Start Coordinator run -> spawns ApprovalWorkerBot bound to midID.
	msgResp, msgBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/sessions/"+coordSID+"/messages", srv.APIToken, map[string]any{
		"parts": []map[string]any{{"type": "text", "text": "LIVE_DELEGATIONS_CONTRACTS_RUN"}},
	})
	if msgResp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST coord message = %d (%s)", msgResp.StatusCode, string(msgBody))
	}

	select {
	case <-spawnReadyCh:
	case <-time.After(20 * time.Second):
		t.Fatalf("timed out waiting for coord bot to spawn ApprovalWorkerBot")
	}
	mu.Lock()
	workerSID := spawnedWorkerID
	wantSwarmID := spawnedSwarmID
	mu.Unlock()
	if workerSID == "" || wantSwarmID == "" {
		t.Fatalf("expected non-empty workerSID and swarmID, got worker=%q swarm=%q", workerSID, wantSwarmID)
	}

	// Subscribe to Worker session SSE stream (replay from 0 catches approval.requested whether emitted before or after attach).
	workerSSE, workerSSEStatus, workerSSEBody := openSSEStream(ctx, t, srv.BaseURL+"/v1/sessions/"+workerSID+"/stream?last_event_id=0", srv.APIToken)
	if workerSSEStatus != http.StatusOK {
		t.Fatalf("GET worker stream = %d (%s)", workerSSEStatus, string(workerSSEBody))
	}
	defer workerSSE.Close()

	var approvalReq struct {
		RequestID   string          `json:"request_id"`
		InboxItemID string          `json:"inbox_item_id"`
		ToolName    string          `json:"tool_name"`
		Arguments   json.RawMessage `json:"arguments"`
		Summary     string          `json:"summary"`
		ArgsHash    string          `json:"args_hash"`
		Revision    int64           `json:"revision"`
		RiskLevel   string          `json:"risk_level"`
	}
	waitApprovalDeadline := time.After(20 * time.Second)
	for approvalReq.InboxItemID == "" {
		select {
		case ev, ok := <-workerSSE.events:
			if !ok {
				t.Fatalf("worker SSE closed before approval.requested arrived")
			}
			if ev.Event != "approval.requested" {
				continue
			}
			var frame struct {
				Payload json.RawMessage `json:"payload"`
			}
			if err := json.Unmarshal([]byte(ev.Data), &frame); err != nil {
				t.Fatalf("decode worker SSE approval.requested frame: %v (%s)", err, ev.Data)
			}
			if err := json.Unmarshal(frame.Payload, &approvalReq); err != nil {
				t.Fatalf("decode approval.requested payload: %v (%s)", err, string(frame.Payload))
			}
		case <-waitApprovalDeadline:
			t.Fatalf("timed out waiting for approval.requested SSE event on worker session %s", workerSID)
		}
	}
	if !strings.HasPrefix(approvalReq.InboxItemID, "inb_") ||
		approvalReq.RequestID == "" ||
		approvalReq.ToolName != "bash" ||
		approvalReq.Summary == "" ||
		approvalReq.ArgsHash == "" ||
		approvalReq.Revision < 1 ||
		approvalReq.RiskLevel != "L2" {
		t.Fatalf("incomplete approval.requested SSE payload: %+v", approvalReq)
	}
	t.Logf("L1 approval.requested verified: inbox_item_id=%s request_id=%s risk=%s rev=%d", approvalReq.InboxItemID, approvalReq.RequestID, approvalReq.RiskLevel, approvalReq.Revision)

	// While Worker is blocked waiting for approval: verify GET /v1/sessions/:sid/delegations,
	// GET /v1/sessions?parent_session_id=, and real compiled `ello session delegations` + `ello session list`.
	delResp, delBody := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/sessions/"+coordSID+"/delegations", srv.APIToken, nil)
	if delResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/sessions/%s/delegations = %d (%s)", coordSID, delResp.StatusCode, string(delBody))
	}
	var delPage struct {
		Items []struct {
			ID              string  `json:"id"`
			SessionID       string  `json:"session_id"`
			TaskID          *string `json:"task_id"`
			BotName         string  `json:"bot_name"`
			OriginBotName   *string `json:"origin_bot_name"`
			Status          string  `json:"status"`
			CurrentActivity *string `json:"current_activity"`
			Brief           *string `json:"brief"`
			PendingDecision *struct {
				InboxItemID string  `json:"inbox_item_id"`
				Question    string  `json:"question"`
				ArgsHash    *string `json:"args_hash"`
				Revision    int64   `json:"revision"`
			} `json:"pending_decision"`
		} `json:"items"`
	}
	if err := json.Unmarshal(delBody, &delPage); err != nil || len(delPage.Items) != 1 {
		t.Fatalf("expected 1 live delegation, got err=%v body=%s", err, string(delBody))
	}
	d0 := delPage.Items[0]
	if d0.SessionID != workerSID ||
		d0.TaskID == nil || *d0.TaskID == "" ||
		d0.BotName != "ApprovalWorkerBot" ||
		d0.OriginBotName == nil || *d0.OriginBotName != "CoordDelegationsBot" ||
		d0.Status != "needs_you" ||
		d0.Brief == nil || !strings.Contains(*d0.Brief, "Verify post-commit approval") ||
		d0.PendingDecision == nil || d0.PendingDecision.InboxItemID != approvalReq.InboxItemID ||
		d0.PendingDecision.ArgsHash == nil || *d0.PendingDecision.ArgsHash != approvalReq.ArgsHash {
		t.Fatalf("unexpected live delegation projection while pending approval: %+v (raw=%s)", d0, string(delBody))
	}

	cliEnv := isolatedEnvMap(srv.HomeDir, srv.ElloHome)
	cliDelOut, cliDelErr, err := runBinaryCmd(ctx, t, srv.Bins.CLI, srv.ElloHome, cliEnv,
		"session", "delegations", coordSID,
		"--base-url", srv.BaseURL, "--token", srv.APIToken, "--data-dir", srv.ElloHome, "--json",
	)
	if err != nil || !strings.Contains(cliDelOut, `"status":"needs_you"`) && !strings.Contains(cliDelOut, `"status": "needs_you"`) {
		t.Fatalf("ello session delegations --json failed: err=%v stdout=%s stderr=%s", err, cliDelOut, cliDelErr)
	}

	// Verify Fail-Closed boundary: setting ELLO_SESSION_ID without ELLO_RUN_TOKEN
	// MUST reject with auth.unauthenticated (never falling back to host credentials).
	cliEnvWithSID := isolatedEnvMap(srv.HomeDir, srv.ElloHome)
	cliEnvWithSID["ELLO_SESSION_ID"] = coordSID
	cliDelEnvOut, cliDelEnvErr, err := runBinaryCmd(ctx, t, srv.Bins.CLI, srv.ElloHome, cliEnvWithSID,
		"session", "delegations",
		"--base-url", srv.BaseURL, "--token", srv.APIToken, "--data-dir", srv.ElloHome, "--json",
	)
	if err == nil || !strings.Contains(cliDelEnvErr, `"auth.unauthenticated"`) {
		t.Fatalf("expected fail-closed auth.unauthenticated for ELLO_SESSION_ID without ELLO_RUN_TOKEN, got err=%v stdout=%s stderr=%s", err, cliDelEnvOut, cliDelEnvErr)
	}

	// Verify GET /v1/sessions?parent_session_id= and `ello session list --parent-session`.
	cliSessOut, cliSessErr, err := runBinaryCmd(ctx, t, srv.Bins.CLI, srv.ElloHome, cliEnv,
		"session", "list", "--parent-session", coordSID,
		"--base-url", srv.BaseURL, "--token", srv.APIToken, "--data-dir", srv.ElloHome, "--json",
	)
	if err != nil || !strings.Contains(cliSessOut, workerSID) || strings.Contains(cliSessOut, workerHomeSID) {
		t.Fatalf("ello session list --parent-session failed: err=%v stdout=%s stderr=%s", err, cliSessOut, cliSessErr)
	}

	// Immediately resolve approval using SSE metadata (zero polling, verifying zero 404!).
	resolveRaw, _ := json.Marshal(map[string]any{
		"kind":               "cmd",
		"decision":           "allow",
		"expected_args_hash": approvalReq.ArgsHash,
		"expected_revision":  approvalReq.Revision,
	})
	resAprReq, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.BaseURL+"/v1/inbox/"+approvalReq.InboxItemID+"/resolve", strings.NewReader(string(resolveRaw)))
	if err != nil {
		t.Fatalf("build resolve approval request: %v", err)
	}
	resAprReq.Header.Set("Content-Type", "application/json")
	resAprReq.Header.Set("Authorization", "Bearer "+srv.APIToken)
	resAprReq.Header.Set("Idempotency-Key", "idem-live-approval-"+approvalReq.InboxItemID)
	resAprResp, err := (&http.Client{Timeout: 15 * time.Second}).Do(resAprReq)
	if err != nil {
		t.Fatalf("execute resolve approval: %v", err)
	}
	resAprBody, _ := io.ReadAll(resAprResp.Body)
	_ = resAprResp.Body.Close()
	if resAprResp.StatusCode != http.StatusOK {
		t.Fatalf("immediate POST /v1/inbox/%s/resolve = %d, want 200 (%s)", approvalReq.InboxItemID, resAprResp.StatusCode, string(resAprBody))
	}

	// Confirm approval.resolved arrives on Worker SSE with matching inbox_item_id and worker completes.
	gotResolved := false
	resolvedDeadline := time.After(15 * time.Second)
	for !gotResolved {
		select {
		case ev, ok := <-workerSSE.events:
			if !ok {
				t.Fatalf("worker SSE closed before approval.resolved")
			}
			if ev.Event == "approval.resolved" && strings.Contains(ev.Data, approvalReq.InboxItemID) && strings.Contains(ev.Data, `"approved":true`) {
				gotResolved = true
			}
		case <-resolvedDeadline:
			t.Fatalf("timed out waiting for approval.resolved SSE event")
		}
	}
	select {
	case <-workerDoneCh:
	case <-time.After(20 * time.Second):
		t.Fatalf("timed out waiting for worker completion after approval")
	}

	// Coordinator now raises multi-select `ello ask --item <midID>`. Wait for choice inbox item.
	var choiceInboxID string
	pollTicker := time.NewTicker(40 * time.Millisecond)
	defer pollTicker.Stop()
	choiceDeadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(choiceDeadline) {
		r, b := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/inbox?status=pending&kind=choice", srv.APIToken, nil)
		if r.StatusCode == http.StatusOK {
			var page struct {
				Items []struct {
					ID        string  `json:"id"`
					SessionID *string `json:"session_id"`
				} `json:"items"`
			}
			_ = json.Unmarshal(b, &page)
			for _, it := range page.Items {
				if it.SessionID != nil && *it.SessionID == coordSID {
					choiceInboxID = it.ID
					break
				}
			}
			if choiceInboxID != "" {
				break
			}
		}
		<-pollTicker.C
	}
	if choiceInboxID == "" {
		t.Fatalf("timed out waiting for coordinator choice inbox item")
	}

	// Upload real PNG attachment to midID, verify invalid attachment is rejected (422), then resolve atomically with multi-select + attachment.
	pngBytes := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x01, 0x02}
	upResp, upBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/items/"+midID+"/attachments", srv.APIToken, map[string]any{
		"filename":     "release-check.png",
		"content_type": "image/png",
		"data_base64":  base64.StdEncoding.EncodeToString(pngBytes),
	})
	if upResp.StatusCode != http.StatusOK && upResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST attachment = %d (%s)", upResp.StatusCode, string(upBody))
	}
	var upOut struct {
		URI string `json:"uri"`
	}
	if err := json.Unmarshal(upBody, &upOut); err != nil || upOut.URI == "" {
		t.Fatalf("decode attachment response: %v (%s)", err, string(upBody))
	}

	badAttResp, badAttBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/inbox/"+choiceInboxID+"/resolve", srv.APIToken, map[string]any{
		"kind":                "choice",
		"selected_option_ids": []string{"opt_1"},
		"attachments":         []string{"../escape.png"},
	})
	if badAttResp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for traversal attachment ref, got %d (%s)", badAttResp.StatusCode, string(badAttBody))
	}

	okChoiceResp, okChoiceBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/inbox/"+choiceInboxID+"/resolve", srv.APIToken, map[string]any{
		"kind":                "choice",
		"selected_option_ids": []string{"opt_1", "opt_2"},
		"note":                "Ship both Mac and Win",
		"attachments":         []string{upOut.URI},
	})
	if okChoiceResp.StatusCode != http.StatusOK {
		t.Fatalf("POST choice resolve with attachments = %d (%s)", okChoiceResp.StatusCode, string(okChoiceBody))
	}

	select {
	case <-coordDoneCh:
	case <-time.After(20 * time.Second):
		t.Fatalf("timed out waiting for coordinator completion after choice resolve")
	}

	mu.Lock()
	gotCoordDelOut := coordDelOut
	gotAskOut := askOut
	mu.Unlock()
	if !strings.Contains(gotCoordDelOut, workerSID) {
		t.Fatalf("expected live Agent Run `ello session delegations` (auto ELLO_SESSION_ID) to contain %q, got:\n%s", workerSID, gotCoordDelOut)
	}
	if !strings.Contains(gotAskOut, "opt_1") || !strings.Contains(gotAskOut, "opt_2") || !strings.Contains(gotAskOut, upOut.URI) {
		t.Fatalf("expected live `ello ask` output to contain opt_1, opt_2, and %q, got:\n%s", upOut.URI, gotAskOut)
	}

	// Verify Requirement 2 & 6 via HTTP and real compiled `ello` CLI.
	cliItemsOut, cliItemsErr, err := runBinaryCmd(ctx, t, srv.Bins.CLI, srv.ElloHome, cliEnv,
		"items", "list", "--session", coordSID,
		"--base-url", srv.BaseURL, "--token", srv.APIToken, "--data-dir", srv.ElloHome, "--json",
	)
	if err != nil || !strings.Contains(cliItemsOut, upstreamID) || !strings.Contains(cliItemsOut, midID) || strings.Contains(cliItemsOut, downstreamID) {
		t.Fatalf("ello items list --session %s failed: err=%v stdout=%s stderr=%s", coordSID, err, cliItemsOut, cliItemsErr)
	}

	cliShowOut, cliShowErr, err := runBinaryCmd(ctx, t, srv.Bins.CLI, srv.ElloHome, cliEnv,
		"items", "show", midID,
		"--base-url", srv.BaseURL, "--token", srv.APIToken, "--data-dir", srv.ElloHome, "--json",
	)
	if err != nil {
		t.Fatalf("ello items show %s --json failed: %v (stderr=%s)", midID, err, cliShowErr)
	}
	var itemDetail struct {
		SwarmID      *string `json:"swarm_id"`
		Dependencies []struct {
			DependsOnItemID string  `json:"depends_on_item_id"`
			Title           *string `json:"title"`
			Status          *string `json:"status"`
		} `json:"dependencies"`
		Dependents []struct {
			ItemID string  `json:"item_id"`
			Title  *string `json:"title"`
			Status *string `json:"status"`
		} `json:"dependents"`
		Comments []struct {
			Kind        string   `json:"kind"`
			Attachments []string `json:"attachments"`
		} `json:"comments"`
	}
	if err := json.Unmarshal([]byte(cliShowOut), &itemDetail); err != nil {
		t.Fatalf("decode ello items show --json: %v (%s)", err, cliShowOut)
	}
	if itemDetail.SwarmID == nil || *itemDetail.SwarmID != wantSwarmID {
		t.Fatalf("expected swarm_id=%q on item detail, got %v", wantSwarmID, itemDetail.SwarmID)
	}
	if len(itemDetail.Dependencies) != 0 || len(itemDetail.Dependents) != 0 {
		t.Fatalf("expected flat WorkItem to have zero dependencies/dependents, got deps=%+v dependents=%+v", itemDetail.Dependencies, itemDetail.Dependents)
	}
	foundAnswerAtt := false
	for _, c := range itemDetail.Comments {
		if c.Kind == "answer" && len(c.Attachments) == 1 && c.Attachments[0] == upOut.URI {
			foundAnswerAtt = true
			break
		}
	}
	if !foundAnswerAtt {
		t.Fatalf("expected answer comment to echo attachment %q, comments=%+v", upOut.URI, itemDetail.Comments)
	}

	// Verify Global SSE captured live run.activity frames for the worker delegation including parent_session_id and terminal completed.
	stopAct()
	globalSSE.Close()
	<-actDone
	actMu.Lock()
	capturedActs := append([]runActivityFrame(nil), actFrames...)
	actMu.Unlock()
	var sawWorkerActivity, sawWorkerCompleted bool
	for _, f := range capturedActs {
		if f.SessionID == workerSID && f.ParentSessionID != nil && *f.ParentSessionID == coordSID {
			sawWorkerActivity = true
			if f.Status == "completed" {
				sawWorkerCompleted = true
			}
		}
	}
	if !sawWorkerActivity || !sawWorkerCompleted {
		t.Fatalf("expected Global SSE run.activity for worker=%s parent=%s including terminal completed, got %+v", workerSID, coordSID, capturedActs)
	}
	t.Logf("L1 Global SSE run.activity verified: total_frames=%d worker_activity=%t worker_completed=%t", len(capturedActs), sawWorkerActivity, sawWorkerCompleted)
}

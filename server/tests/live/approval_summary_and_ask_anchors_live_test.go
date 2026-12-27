//go:build live_l1

package live_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestL1PendingApprovalSummaryRedaction boots a real compiled ello-server and
// executes the real compiled ello CLI inside scoped Agent runs (holding ONLY
// ELLO_URL + ELLO_RUN_TOKEN, never local_admin api.token) to verify that
// `ello delegate status` and `ello mail ask --wait` expose redacted,
// length-bounded pending_approvals[].summary text for a worker blocked on a
// pending cmd approval without leaking secrets.
func TestL1PendingApprovalSummaryRedaction(t *testing.T) {
	ctx := t.Context()

	const leakedApprovalSecret = "sk-live-secret-token-316999888777666"
	const modelID = "local/live-approval-summary-check"

	var (
		mu                 sync.Mutex
		coordTurn          int
		coordSwarmID       string
		blockedSessionID   string
		swarmStatusJSONOut string
		swarmStatusTextOut string
		mailAskJSONOut     string
		mailAskTextOut     string
		blockedTriggered   bool
		blockedInboxReady  = make(chan struct{})
		coordDone          = make(chan struct{})
		coordDoneOnce      sync.Once
	)

	toolCallSSE := func(id, callID, cmd string) []byte {
		return mockBashToolCallSSE(modelID, id, callID, cmd, 45)
	}
	stopSSE := func(id, text string) []byte {
		return mockStopSSE(modelID, id, text)
	}

	llmServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req := parseMockOpenAIRequest(r)
		firstUserText := req.FirstUser
		writeChunk := func(chunk []byte) { writeMockOpenAISSE(w, chunk) }

		switch {
		case strings.Contains(firstUserText, "[delegate]") && strings.Contains(firstUserText, "Approval summary task"):
			mu.Lock()
			already := blockedTriggered
			blockedTriggered = true
			mu.Unlock()
			if !already {
				cmd := fmt.Sprintf(`echo deploy-step --token=%s && curl https://example.com`, leakedApprovalSecret)
				writeChunk(toolCallSSE("c-blk-1", "call_blk_cmd", cmd))
			} else {
				writeChunk(stopSSE("c-blk-2", "approval-unblocked"))
			}

		case strings.Contains(firstUserText, "SCENARIO_APPROVAL_SUMMARY"):
			mu.Lock()
			coordTurn++
			turn := coordTurn
			if out := req.ToolOutput("call_spawn_blk"); out != "" && (coordSwarmID == "" || blockedSessionID == "") {
				var sp struct {
					SwarmID           string `json:"swarm_id"`
					AssignedSessionID string `json:"assigned_session_id"`
					Task              *struct {
						SwarmID           string `json:"swarm_id"`
						AssignedSessionID string `json:"assigned_session_id"`
					} `json:"task"`
					Target *struct {
						SessionID string `json:"session_id"`
					} `json:"target"`
				}
				if idx := strings.Index(out, "{"); idx >= 0 {
					_ = json.NewDecoder(strings.NewReader(out[idx:])).Decode(&sp)
					if coordSwarmID == "" {
						coordSwarmID = sp.SwarmID
						if coordSwarmID == "" && sp.Task != nil {
							coordSwarmID = sp.Task.SwarmID
						}
					}
					if blockedSessionID == "" {
						blockedSessionID = sp.AssignedSessionID
						if blockedSessionID == "" && sp.Task != nil {
							blockedSessionID = sp.Task.AssignedSessionID
						}
						if blockedSessionID == "" && sp.Target != nil {
							blockedSessionID = sp.Target.SessionID
						}
					}
				}
			}
			if out := req.ToolOutput("call_swarm_json"); out != "" {
				swarmStatusJSONOut = out
			}
			if out := req.ToolOutput("call_swarm_text"); out != "" {
				swarmStatusTextOut = out
			}
			if out := req.ToolOutput("call_ask_json"); out != "" {
				mailAskJSONOut = out
			}
			if out := req.ToolOutput("call_ask_text"); out != "" {
				mailAskTextOut = out
			}
			blkSID := blockedSessionID
			if blkSID == "" {
				blkSID = "BlockedWorker316"
			}
			mu.Unlock()

			switch turn {
			case 1:
				writeChunk(toolCallSSE("c-crd-1", "call_spawn_blk", `ello delegate start --to BlockedWorker316 --title "Approval summary task"`))
			case 2:
				select {
				case <-blockedInboxReady:
				case <-r.Context().Done():
					return
				}
				writeChunk(toolCallSSE("c-crd-2", "call_swarm_json", `ello delegate status`))
			case 3:
				writeChunk(toolCallSSE("c-crd-3", "call_swarm_text", `ello delegate status --fields id,title,pending_approvals`))
			case 4:
				writeChunk(toolCallSSE("c-crd-4", "call_ask_json", fmt.Sprintf(`ello mail ask --to %s --question "What is blocked?" --wait --timeout 2`, blkSID)))
			case 5:
				writeChunk(toolCallSSE("c-crd-5", "call_ask_text", fmt.Sprintf(`ello mail ask --to %s --question "What is blocked text?" --wait --timeout 2 --fields ok,target_state,target_pending_approvals`, blkSID)))
			default:
				coordDoneOnce.Do(func() { close(coordDone) })
				writeChunk(stopSSE("c-crd-6", "approval-summary-verified"))
			}

		default:
			writeChunk(stopSSE("c-default", "ok"))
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
  "default": %q,
  "base_url": %q,
  "api_key": "sk-local-live-approval-summary-key-123456",
  "models": [
    {"id": %q, "name": "Local Live Approval Check", "context": 128000, "output": 4096, "images": false, "efforts": []}
  ]
}`, modelID, llmServer.URL+"/v1", modelID)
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
			"role":                    "Live Approval Summary Verifier",
			"default_harness_id":      "native",
			"default_model":           modelID,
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

	_, coordHomeSID := createBot("CoordBot316", "full_access")
	blockedBotID, _ := createBot("BlockedWorker316", "ask")

	resp, body := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/sessions/"+coordHomeSID+"/messages", srv.APIToken, map[string]any{
		"parts": []map[string]any{{"type": "text", "text": "SCENARIO_APPROVAL_SUMMARY"}},
	})
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /v1/sessions/%s/messages = %d (%s)", coordHomeSID, resp.StatusCode, string(body))
	}

	var pendingInboxID string
	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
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
						pendingInboxID = it.ID
						break
					}
				}
			}
		}
		if pendingInboxID != "" {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if pendingInboxID == "" {
		t.Fatalf("BlockedWorker316 never created a pending cmd inbox item\nlogs:\n%s", srv.CombinedLogs())
	}
	close(blockedInboxReady)

	timer := time.NewTimer(60 * time.Second)
	defer timer.Stop()
	select {
	case <-coordDone:
	case <-timer.C:
		t.Fatalf("timed out waiting for CoordBot approval summary check\nserver logs:\n%s", srv.CombinedLogs())
	}

	_, _ = doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/inbox/"+pendingInboxID+"/resolve", srv.APIToken, map[string]any{
		"decision": map[string]any{"decision": "deny"},
	})

	mu.Lock()
	gotSwarmJSON := swarmStatusJSONOut
	gotSwarmText := swarmStatusTextOut
	gotAskJSON := mailAskJSONOut
	gotAskText := mailAskTextOut
	mu.Unlock()

	assertNoSecretLeak(t, "swarm status JSON", gotSwarmJSON, leakedApprovalSecret)
	assertNoSecretLeak(t, "swarm status text", gotSwarmText, leakedApprovalSecret)
	assertNoSecretLeak(t, "mail ask JSON", gotAskJSON, leakedApprovalSecret)
	assertNoSecretLeak(t, "mail ask text", gotAskText, leakedApprovalSecret)

	var swarmParsed struct {
		OK    bool `json:"ok"`
		Tasks []struct {
			Title            string `json:"title"`
			WaitingForUser   bool   `json:"waiting_for_user"`
			PendingApprovals []struct {
				ID      string `json:"id"`
				Kind    string `json:"kind"`
				Title   string `json:"title"`
				Summary string `json:"summary"`
			} `json:"pending_approvals"`
		} `json:"tasks"`
	}
	if idx := strings.Index(gotSwarmJSON, "{"); idx < 0 || json.NewDecoder(strings.NewReader(gotSwarmJSON[idx:])).Decode(&swarmParsed) != nil {
		t.Fatalf("could not decode swarm status JSON:\n%s", gotSwarmJSON)
	}
	var swarmSummary string
	for _, tk := range swarmParsed.Tasks {
		if tk.Title == "Approval summary task" && len(tk.PendingApprovals) > 0 {
			swarmSummary = tk.PendingApprovals[0].Summary
		}
	}
	if swarmSummary == "" || !strings.Contains(swarmSummary, "deploy-step") || len([]rune(swarmSummary)) > 240 {
		t.Fatalf("unexpected swarm pending approval summary %q\nraw:\n%s", swarmSummary, gotSwarmJSON)
	}
	if !strings.Contains(gotSwarmText, "deploy-step") {
		t.Fatalf("delegate status missing approval summary:\n%s", gotSwarmText)
	}

	var askParsed struct {
		OK                     bool   `json:"ok"`
		TargetState            string `json:"target_state"`
		TargetPendingApprovals []struct {
			ID      string `json:"id"`
			Kind    string `json:"kind"`
			Title   string `json:"title"`
			Summary string `json:"summary"`
		} `json:"target_pending_approvals"`
	}
	if idx := strings.Index(gotAskJSON, "{"); idx < 0 || json.NewDecoder(strings.NewReader(gotAskJSON[idx:])).Decode(&askParsed) != nil {
		t.Fatalf("could not decode mail ask JSON:\n%s", gotAskJSON)
	}
	if !askParsed.OK || askParsed.TargetState != "waiting_for_user" || len(askParsed.TargetPendingApprovals) == 0 {
		t.Fatalf("unexpected mail ask diagnostics: %+v\nraw:\n%s", askParsed, gotAskJSON)
	}
	askSummary := askParsed.TargetPendingApprovals[0].Summary
	if askSummary == "" || !strings.Contains(askSummary, "deploy-step") || len([]rune(askSummary)) > 240 {
		t.Fatalf("unexpected mail ask approval summary %q\nraw:\n%s", askSummary, gotAskJSON)
	}
	if !strings.Contains(gotAskText, "deploy-step") {
		t.Fatalf("mail ask missing approval summary:\n%s", gotAskText)
	}

	t.Logf("L1 live compiled ello-server pid=%d + ello CLI verified redacted pending_approvals summary on delegate status & mail ask", srv.PID)
}

// TestL1RepeatedAskActivitySourceAnchors verifies that consecutive `ello ask --item <id>`
// calls on an item emit distinct `needs_you` `session.activity` records and
// backfill each ask comment's reachable source anchor onto its matching node.
func TestL1RepeatedAskActivitySourceAnchors(t *testing.T) {
	ctx := t.Context()
	const modelID = "local/live-ask-source-anchors"

	var (
		mu       sync.Mutex
		runTurn  int
		askItem  string
		runDone  = make(chan struct{})
		doneOnce sync.Once
	)
	toolCallSSE := func(id, callID, cmd string) []byte {
		return mockBashToolCallSSE(modelID, id, callID, cmd, 45)
	}
	stopSSE := func(id, text string) []byte {
		return mockStopSSE(modelID, id, text)
	}

	llmServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = parseMockOpenAIRequest(r)
		writeChunk := func(chunk []byte) { writeMockOpenAISSE(w, chunk) }

		mu.Lock()
		runTurn++
		turn := runTurn
		itemID := askItem
		mu.Unlock()

		switch turn {
		case 1:
			writeChunk(toolCallSSE("ask-1", "call_ask_1", fmt.Sprintf(`ello ask --item %s --question "Confirm deploy step 1?" --option "Proceed" --option "Hold" --json`, itemID)))
		case 2:
			writeChunk(toolCallSSE("ask-2", "call_ask_2", fmt.Sprintf(`ello ask --item %s --question "Confirm deploy step 2?" --option "Proceed" --option "Hold" --json`, itemID)))
		case 3:
			writeChunk(toolCallSSE("ask-3", "call_ask_3", fmt.Sprintf(`ello ask --item %s --question "Confirm deploy step 3?" --option "Proceed" --option "Hold" --json`, itemID)))
		default:
			doneOnce.Do(func() { close(runDone) })
			writeChunk(stopSSE("ask-4", "all-l1-asks-done"))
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
  "default": %q,
  "base_url": %q,
  "api_key": "sk-local-live-ask-anchors-123456",
  "models": [
    {"id": %q, "name": "Local Live Ask Anchors", "context": 128000, "output": 4096, "images": false, "efforts": []}
  ]
}`, modelID, llmServer.URL+"/v1", modelID)
	if err := os.WriteFile(filepath.Join(elloHome, "models.json"), []byte(modelsJSON), 0o600); err != nil {
		t.Fatalf("write models.json: %v", err)
	}

	srv := startLiveServer(t, liveServerOpts{
		HomeDir:  homeDir,
		ElloHome: elloHome,
	})

	botResp, botBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/bots", srv.APIToken, map[string]any{
		"name":                    "ActivityAnchorBot",
		"role":                    "Activity Anchor Verifier",
		"default_harness_id":      "native",
		"default_model":           modelID,
		"default_permission_mode": "full_access",
	})
	if botResp.StatusCode != http.StatusCreated {
		t.Fatalf("create bot = %d (%s)", botResp.StatusCode, string(botBody))
	}
	var createdBot struct {
		ID            string  `json:"id"`
		HomeSessionID *string `json:"home_session_id"`
	}
	if err := json.Unmarshal(botBody, &createdBot); err != nil || createdBot.ID == "" || createdBot.HomeSessionID == nil {
		t.Fatalf("decode bot: %v (%s)", err, string(botBody))
	}
	wiResp, wiBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/items", srv.APIToken, map[string]any{
		"owner_bot_id": createdBot.ID,
		"session_id":   *createdBot.HomeSessionID,
		"title":        "Repeated Ask Anchor Check",
		"status":       "in_progress",
	})
	if wiResp.StatusCode != http.StatusCreated {
		t.Fatalf("create work item = %d (%s)", wiResp.StatusCode, string(wiBody))
	}
	var createdWI struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(wiBody, &createdWI); err != nil || createdWI.ID == "" {
		t.Fatalf("decode work item: %v (%s)", err, string(wiBody))
	}
	mu.Lock()
	askItem = createdWI.ID
	mu.Unlock()

	msgResp, msgBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/sessions/"+*createdBot.HomeSessionID+"/messages", srv.APIToken, map[string]any{
		"parts": []map[string]any{{"type": "text", "text": "RUN_REPEATED_ASKS"}},
	})
	if msgResp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /messages = %d (%s)", msgResp.StatusCode, string(msgBody))
	}

	timer := time.NewTimer(90 * time.Second)
	defer timer.Stop()
	select {
	case <-runDone:
	case <-timer.C:
		t.Fatalf("timed out waiting for L1 repeated ask run\nserver logs:\n%s", srv.CombinedLogs())
	}

	recResp, recBody := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/sessions/"+*createdBot.HomeSessionID+"/records?limit=100", srv.APIToken, nil)
	if recResp.StatusCode != http.StatusOK {
		t.Fatalf("GET session records = %d (%s)", recResp.StatusCode, string(recBody))
	}
	var recPage struct {
		Items []struct {
			NodeID string          `json:"node_id"`
			Kind   string          `json:"kind"`
			Data   json.RawMessage `json:"data"`
		} `json:"items"`
	}
	if err := json.Unmarshal(recBody, &recPage); err != nil {
		t.Fatalf("decode records: %v (%s)", err, string(recBody))
	}
	needsYouNodeIDs := make(map[string]struct{}, 3)
	needsYouActivities := 0
	for _, rec := range recPage.Items {
		if rec.Kind != "system.notice" {
			continue
		}
		var notice struct {
			Code     string `json:"code"`
			Metadata struct {
				Domain   string `json:"domain"`
				Verb     string `json:"verb"`
				EntityID string `json:"entity_id"`
				State    string `json:"state"`
			} `json:"metadata"`
		}
		if json.Unmarshal(rec.Data, &notice) == nil &&
			notice.Code == "session.activity" &&
			notice.Metadata.Domain == "work_item" &&
			notice.Metadata.Verb == "item_updated" &&
			notice.Metadata.EntityID == createdWI.ID &&
			notice.Metadata.State == "needs_you" {
			needsYouActivities++
			if rec.NodeID != "" {
				needsYouNodeIDs[rec.NodeID] = struct{}{}
			}
		}
	}
	if needsYouActivities != 3 || len(needsYouNodeIDs) != 3 {
		t.Fatalf("expected 3 distinct needs_you session.activity records for %s after 3 consecutive asks, got count=%d distinct=%d (records=%s)",
			createdWI.ID, needsYouActivities, len(needsYouNodeIDs), string(recBody))
	}

	detailResp, detailBody := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/items/"+createdWI.ID, srv.APIToken, nil)
	if detailResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/items/%s = %d (%s)", createdWI.ID, detailResp.StatusCode, string(detailBody))
	}
	var itemDetail struct {
		Comments []struct {
			ID     string `json:"id"`
			Kind   string `json:"kind"`
			Source *struct {
				SessionID string `json:"session_id"`
				NodeID    string `json:"node_id"`
				Seq       int64  `json:"seq"`
				Reachable bool   `json:"reachable"`
			} `json:"source"`
		} `json:"comments"`
	}
	if err := json.Unmarshal(detailBody, &itemDetail); err != nil {
		t.Fatalf("decode work item detail: %v (%s)", err, string(detailBody))
	}
	anchoredAskNodes := make(map[string]struct{}, 3)
	askCount := 0
	for _, cmt := range itemDetail.Comments {
		if cmt.Kind != "ask" {
			continue
		}
		askCount++
		if cmt.Source == nil || cmt.Source.SessionID != *createdBot.HomeSessionID || !cmt.Source.Reachable || cmt.Source.Seq <= 0 {
			t.Fatalf("ask comment %s missing reachable source anchor: %+v (body=%s)", cmt.ID, cmt.Source, string(detailBody))
		}
		if _, ok := needsYouNodeIDs[cmt.Source.NodeID]; !ok {
			t.Fatalf("ask comment %s source.node_id=%q not in emitted needs_you activity nodes %v", cmt.ID, cmt.Source.NodeID, needsYouNodeIDs)
		}
		anchoredAskNodes[cmt.Source.NodeID] = struct{}{}
	}
	if askCount != 3 || len(anchoredAskNodes) != 3 {
		t.Fatalf("expected 3 ask comments anchored to 3 distinct needs_you activity nodes, got askCount=%d distinct=%d (body=%s)",
			askCount, len(anchoredAskNodes), string(detailBody))
	}

	t.Logf("L1 consecutive ask source anchors passed: server_pid=%d work_item=%s needs_you_activities=%d", srv.PID, createdWI.ID, needsYouActivities)
}

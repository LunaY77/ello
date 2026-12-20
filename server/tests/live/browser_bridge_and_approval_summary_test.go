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
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestL1BrowserBridgeAndApprovalSummary boots a real compiled ello-server and
// executes the real compiled ello CLI inside scoped Agent runs (holding ONLY
// ELLO_INTERNAL_URL + ELLO_RUN_TOKEN, never local_admin api.token) to verify:
//  1. When zero browser profiles exist, `ello browser open <url> --json` without
//     `--profile-id` returns actionable RESOURCE_NOT_FOUND (never MISSING_AUTH).
//  2. `ello browser profiles` (JSON + --scope-kind + --text) routes over the
//     read-only internal bridge POST /internal/v1/browser/profiles, returns only
//     the 5 safe metadata fields (id, name, scope_kind, owner_id, partition_key),
//     and hides profiles owned by other Bots.
//  3. `ello browser open <url> --json` without `--profile-id` succeeds over the
//     internal bridge with zero MISSING_AUTH and auto-resolves the Bot's own
//     scoped profile ahead of the global default profile.
//  4. `ello swarm status` (JSON + --text) and `ello mail ask --wait` (JSON +
//     --text) expose redacted, length-bounded pending_approvals[].summary text
//     for a worker blocked on a pending cmd approval without leaking secrets.
func TestL1BrowserBridgeAndApprovalSummary(t *testing.T) {
	ctx := t.Context()

	const leakedApprovalSecret = "sk-live-secret-token-316999888777666"

	var (
		mu sync.Mutex

		// Scenario A: BrowserBot (zero profiles -> profiles list -> auto-default open).
		browserTurn             int
		browserOpenNoProfileOut string
		browserProfilesJSONOut  string
		browserProfilesTextOut  string
		browserOpenAutoOut      string
		noProfileChecked        = make(chan struct{})
		noProfileOnce           sync.Once
		profilesSeeded          = make(chan struct{})
		browserDone             = make(chan struct{})
		browserDoneOnce         sync.Once

		// Scenario B: CoordBot + BlockedWorker (pending approval summary redaction).
		coordTurn          int
		coordSwarmID       string
		swarmStatusJSONOut string
		swarmStatusTextOut string
		mailAskJSONOut     string
		mailAskTextOut     string
		blockedTriggered   bool
		blockedInboxReady  = make(chan struct{})
		coordDone          = make(chan struct{})
		coordDoneOnce      sync.Once
	)

	// Local loopback target page for browser open validation (no external network).
	targetSite := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "<html><head><title>Preview</title></head><body>ok</body></html>")
	}))
	defer targetSite.Close()

	toolCallSSE := func(id, callID, cmd string) []byte {
		args, _ := json.Marshal(map[string]any{"command": cmd, "timeout": 45})
		b, _ := json.Marshal(map[string]any{
			"id":      id,
			"object":  "chat.completion.chunk",
			"created": 1,
			"model":   "local/live-browser-approval-check",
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
			"model":   "local/live-browser-approval-check",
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

	allowFailureCmd := func(cmd string) string {
		if runtime.GOOS == "windows" {
			return cmd + "; exit 0"
		}
		return cmd + " || true"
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
		case strings.Contains(firstUserText, "SCENARIO_BROWSER_BRIDGE"):
			mu.Lock()
			browserTurn++
			turn := browserTurn
			if out := extractToolOutput(reqPayload.Messages, "call_open_empty"); out != "" {
				browserOpenNoProfileOut = out
			}
			if out := extractToolOutput(reqPayload.Messages, "call_profiles_json"); out != "" {
				browserProfilesJSONOut = out
			}
			if out := extractToolOutput(reqPayload.Messages, "call_profiles_text"); out != "" {
				browserProfilesTextOut = out
			}
			if out := extractToolOutput(reqPayload.Messages, "call_open_auto"); out != "" {
				browserOpenAutoOut = out
			}
			mu.Unlock()

			switch turn {
			case 1:
				cmd := allowFailureCmd(fmt.Sprintf(`ello browser open %s/zero --json`, targetSite.URL))
				writeChunk(toolCallSSE("c-br-1", "call_open_empty", cmd))
			case 2:
				noProfileOnce.Do(func() { close(noProfileChecked) })
				<-profilesSeeded
				writeChunk(toolCallSSE("c-br-2", "call_profiles_json", `ello browser profiles --json`))
			case 3:
				writeChunk(toolCallSSE("c-br-3", "call_profiles_text", `ello browser profiles --scope-kind global --text`))
			case 4:
				writeChunk(toolCallSSE("c-br-4", "call_open_auto", fmt.Sprintf(`ello browser open %s/preview --json`, targetSite.URL)))
			default:
				browserDoneOnce.Do(func() { close(browserDone) })
				writeChunk(stopSSE("c-br-5", "browser-bridge-verified"))
			}

		case strings.Contains(firstUserText, "[swarm:task]") && strings.Contains(firstUserText, "Approval summary task"):
			mu.Lock()
			already := blockedTriggered
			blockedTriggered = true
			mu.Unlock()
			if !already {
				// L2 compound command under ask mode triggers a pending cmd approval
				// whose summary contains the command text and a secret to verify redaction.
				cmd := fmt.Sprintf(`echo deploy-step --token=%s && curl https://example.com`, leakedApprovalSecret)
				writeChunk(toolCallSSE("c-blk-1", "call_blk_cmd", cmd))
			} else {
				writeChunk(stopSSE("c-blk-2", "approval-unblocked"))
			}

		case strings.Contains(firstUserText, "SCENARIO_APPROVAL_SUMMARY"):
			mu.Lock()
			coordTurn++
			turn := coordTurn
			if out := extractToolOutput(reqPayload.Messages, "call_spawn_blk"); out != "" && coordSwarmID == "" {
				var sp struct {
					SwarmID string `json:"swarm_id"`
				}
				if idx := strings.Index(out, "{"); idx >= 0 {
					_ = json.NewDecoder(strings.NewReader(out[idx:])).Decode(&sp)
					coordSwarmID = sp.SwarmID
				}
			}
			if out := extractToolOutput(reqPayload.Messages, "call_swarm_json"); out != "" {
				swarmStatusJSONOut = out
			}
			if out := extractToolOutput(reqPayload.Messages, "call_swarm_text"); out != "" {
				swarmStatusTextOut = out
			}
			if out := extractToolOutput(reqPayload.Messages, "call_ask_json"); out != "" {
				mailAskJSONOut = out
			}
			if out := extractToolOutput(reqPayload.Messages, "call_ask_text"); out != "" {
				mailAskTextOut = out
			}
			swmID := coordSwarmID
			mu.Unlock()

			switch turn {
			case 1:
				writeChunk(toolCallSSE("c-crd-1", "call_spawn_blk", `ello swarm spawn --to BlockedWorker316 --title "Approval summary task" --json`))
			case 2:
				<-blockedInboxReady
				writeChunk(toolCallSSE("c-crd-2", "call_swarm_json", fmt.Sprintf(`ello swarm status --swarm-id %s --json`, swmID)))
			case 3:
				writeChunk(toolCallSSE("c-crd-3", "call_swarm_text", fmt.Sprintf(`ello swarm status --swarm-id %s --text`, swmID)))
			case 4:
				writeChunk(toolCallSSE("c-crd-4", "call_ask_json", fmt.Sprintf(`ello mail ask --to BlockedWorker316 --swarm-id %s --question "What is blocked?" --wait --timeout 2 --json`, swmID)))
			case 5:
				writeChunk(toolCallSSE("c-crd-5", "call_ask_text", fmt.Sprintf(`ello mail ask --to BlockedWorker316 --swarm-id %s --question "What is blocked text?" --wait --timeout 2 --text`, swmID)))
			default:
				coordDoneOnce.Do(func() { close(coordDone) })
				writeChunk(stopSSE("c-crd-6", "approval-summary-verified"))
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
  "default": "local/live-browser-approval-check",
  "base_url": %q,
  "api_key": "sk-local-live-browser-test-key-123456",
  "models": [
    {"id": "local/live-browser-approval-check", "name": "Local Live Browser Check", "context": 128000, "output": 4096, "images": false, "efforts": []}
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
			"role":                    "Live Browser & Approval Verifier",
			"default_harness_id":      "native",
			"default_model":           "local/live-browser-approval-check",
			"default_permission_mode": permMode,
			"tools_config": map[string]any{
				"terminal": true,
				"browser":  true,
			},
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

	browserBotID, browserHomeSID := createBot("BrowserBot316", "full_access")
	otherBotID, _ := createBot("OtherBot316", "full_access")
	_, coordHomeSID := createBot("CoordBot316", "full_access")
	blockedBotID, _ := createBot("BlockedWorker316", "ask")

	// ---- Scenario A: Clean boot default profile -> delete to 0 profiles -> seed profiles -> bridge profiles list + auto-default open ----
	listDefResp, listDefBody := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/browser/profiles", srv.APIToken, nil)
	if listDefResp.StatusCode != http.StatusOK || !strings.Contains(string(listDefBody), `"id":"default"`) && !strings.Contains(string(listDefBody), `"id": "default"`) {
		t.Fatalf("Scenario A0 failed: expected clean startup to auto-seed built-in default browser profile, got %d (%s)", listDefResp.StatusCode, string(listDefBody))
	}
	delDefResp, delDefBody := doJSONRequest(ctx, t, http.MethodDelete, srv.BaseURL+"/v1/browser/profiles/default", srv.APIToken, nil)
	if delDefResp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE /v1/browser/profiles/default = %d (%s), want 204", delDefResp.StatusCode, string(delDefBody))
	}

	sendUserMsg(browserHomeSID, "SCENARIO_BROWSER_BRIDGE")
	waitCh(noProfileChecked, "BrowserBot zero-profile open check")

	// Seed 3 profiles: global default, BrowserBot's own bot profile, and OtherBot's private profile.
	seedProfile := func(payload map[string]any) {
		t.Helper()
		resp, body := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/browser/profiles", srv.APIToken, payload)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("POST /v1/browser/profiles = %d (%s)", resp.StatusCode, string(body))
		}
	}
	seedProfile(map[string]any{
		"profile_id": "bprof_global_live",
		"name":       "default",
		"scope_kind": "global",
	})
	seedProfile(map[string]any{
		"profile_id": "bprof_bot_live",
		"name":       "BrowserBot Scoped",
		"scope_kind": "bot",
		"owner_id":   browserBotID,
	})
	seedProfile(map[string]any{
		"profile_id": "bprof_other_private",
		"name":       "OtherBot Private",
		"scope_kind": "bot",
		"owner_id":   otherBotID,
	})
	close(profilesSeeded)

	waitCh(browserDone, "BrowserBot internal profiles & auto-default open")

	mu.Lock()
	gotOpenZero := browserOpenNoProfileOut
	gotProfilesJSON := browserProfilesJSONOut
	gotProfilesText := browserProfilesTextOut
	gotOpenAuto := browserOpenAutoOut
	mu.Unlock()

	if strings.Contains(gotOpenZero, "MISSING_AUTH") || !strings.Contains(gotOpenZero, "RESOURCE_NOT_FOUND") {
		t.Fatalf("Scenario A1 failed: expected RESOURCE_NOT_FOUND (never MISSING_AUTH) with zero profiles, got:\n%s", gotOpenZero)
	}
	if strings.Contains(gotProfilesJSON, "MISSING_AUTH") || strings.Contains(gotProfilesJSON, "bprof_other_private") {
		t.Fatalf("Scenario A2 failed: profiles leaked MISSING_AUTH or another bot's profile:\n%s", gotProfilesJSON)
	}
	var parsedProfiles struct {
		OK     bool   `json:"ok"`
		Action string `json:"action"`
		Data   struct {
			Items []map[string]any `json:"items"`
		} `json:"data"`
	}
	if idx := strings.Index(gotProfilesJSON, "{"); idx < 0 || json.NewDecoder(strings.NewReader(gotProfilesJSON[idx:])).Decode(&parsedProfiles) != nil {
		t.Fatalf("Scenario A2 failed: could not decode profiles JSON:\n%s", gotProfilesJSON)
	}
	if !parsedProfiles.OK || parsedProfiles.Action != "profiles" || len(parsedProfiles.Data.Items) != 2 {
		t.Fatalf("Scenario A2 failed: expected 2 visible profiles, got %+v\nraw:\n%s", parsedProfiles, gotProfilesJSON)
	}
	allowedProfileKeys := map[string]struct{}{
		"id": {}, "name": {}, "scope_kind": {}, "owner_id": {}, "partition_key": {},
	}
	for _, item := range parsedProfiles.Data.Items {
		for k := range item {
			if _, ok := allowedProfileKeys[k]; !ok {
				t.Fatalf("Scenario A2 failed: forbidden field %q in internal browser profiles output: %+v", k, item)
			}
		}
	}
	if !strings.Contains(gotProfilesText, "bprof_global_live") || strings.Contains(gotProfilesText, "bprof_bot_live") || !strings.Contains(gotProfilesText, "SCOPE_KIND") {
		t.Fatalf("Scenario A2 failed: --scope-kind global --text output unexpected:\n%s", gotProfilesText)
	}

	if strings.Contains(gotOpenAuto, "MISSING_AUTH") {
		t.Fatalf("Scenario A3 failed: browser open without --profile-id hit MISSING_AUTH:\n%s", gotOpenAuto)
	}
	var parsedOpen struct {
		OK     bool   `json:"ok"`
		Action string `json:"action"`
		Data   struct {
			BrowserTabID string `json:"browser_tab_id"`
			ProfileID    string `json:"profile_id"`
		} `json:"data"`
	}
	if idx := strings.Index(gotOpenAuto, "{"); idx < 0 || json.NewDecoder(strings.NewReader(gotOpenAuto[idx:])).Decode(&parsedOpen) != nil {
		t.Fatalf("Scenario A3 failed: could not decode browser open JSON:\n%s", gotOpenAuto)
	}
	if !parsedOpen.OK || parsedOpen.Action != "open" || parsedOpen.Data.BrowserTabID == "" || parsedOpen.Data.ProfileID != "bprof_bot_live" {
		t.Fatalf("Scenario A3 failed: expected auto-resolved bot profile bprof_bot_live and valid tab id, got %+v\nraw:\n%s", parsedOpen, gotOpenAuto)
	}

	// ---- Scenario B: swarm status & mail ask expose redacted pending approval summary ----
	sendUserMsg(coordHomeSID, "SCENARIO_APPROVAL_SUMMARY")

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
		t.Fatalf("Scenario B failed: BlockedWorker316 never created a pending cmd inbox item\nlogs:\n%s", srv.CombinedLogs())
	}
	close(blockedInboxReady)

	waitCh(coordDone, "CoordBot swarm status & mail ask approval summary check")

	// Resolve pending approval cleanly before shutdown.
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
		t.Fatalf("Scenario B failed: could not decode swarm status JSON:\n%s", gotSwarmJSON)
	}
	var swarmSummary string
	for _, tk := range swarmParsed.Tasks {
		if tk.Title == "Approval summary task" && len(tk.PendingApprovals) > 0 {
			swarmSummary = tk.PendingApprovals[0].Summary
		}
	}
	if swarmSummary == "" || !strings.Contains(swarmSummary, "deploy-step") || len([]rune(swarmSummary)) > 240 {
		t.Fatalf("Scenario B failed: unexpected swarm pending approval summary %q\nraw:\n%s", swarmSummary, gotSwarmJSON)
	}
	if !strings.Contains(gotSwarmText, "deploy-step") {
		t.Fatalf("Scenario B failed: swarm status --text missing approval summary:\n%s", gotSwarmText)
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
		t.Fatalf("Scenario B failed: could not decode mail ask JSON:\n%s", gotAskJSON)
	}
	if !askParsed.OK || askParsed.TargetState != "waiting_for_user" || len(askParsed.TargetPendingApprovals) == 0 {
		t.Fatalf("Scenario B failed: unexpected mail ask diagnostics: %+v\nraw:\n%s", askParsed, gotAskJSON)
	}
	askSummary := askParsed.TargetPendingApprovals[0].Summary
	if askSummary == "" || !strings.Contains(askSummary, "deploy-step") || len([]rune(askSummary)) > 240 {
		t.Fatalf("Scenario B failed: unexpected mail ask approval summary %q\nraw:\n%s", askSummary, gotAskJSON)
	}
	if !strings.Contains(gotAskText, "deploy-step") {
		t.Fatalf("Scenario B failed: mail ask --text missing approval summary:\n%s", gotAskText)
	}

	t.Logf("L1 live compiled ello-server pid=%d + ello CLI verified internal browser profiles (safe 5-field scope-isolated), auto-default browser open (bprof_bot_live -> %s), and redacted approval summary on swarm status & mail ask", srv.PID, parsedOpen.Data.BrowserTabID)
}

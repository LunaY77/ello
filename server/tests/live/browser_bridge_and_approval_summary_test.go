//go:build live_l1

package live_test

import (
	"bytes"
	"context"
	"encoding/base64"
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

	"github.com/gorilla/websocket"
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

type liveMutableTargetPage struct {
	server *httptest.Server

	mu       sync.Mutex
	fields   map[string]string
	clicks   int
	lastURL  string
	navCount int
}

func newLiveMutableTargetPage(t *testing.T) *liveMutableTargetPage {
	t.Helper()
	p := &liveMutableTargetPage{
		fields: make(map[string]string),
	}
	p.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/apply":
			var req struct {
				Action   string `json:"action"`
				Selector string `json:"selector"`
				Value    string `json:"value"`
				URL      string `json:"url"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			p.mu.Lock()
			switch req.Action {
			case "fill", "type":
				p.fields[req.Selector] = req.Value
			case "click":
				p.clicks++
			case "goto":
				p.lastURL = req.URL
				p.navCount++
			}
			p.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			p.mu.Lock()
			val := p.fields["#note"]
			clicks := p.clicks
			p.mu.Unlock()
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = fmt.Fprintf(w, `<html><head><title>Live Form</title></head><body><input id="note" value=%q /><button id="submit" data-clicks="%d">Submit</button></body></html>`, val, clicks)
		}
	}))
	t.Cleanup(p.server.Close)
	return p
}

func (p *liveMutableTargetPage) fieldValue(selector string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.fields[selector]
}

func (p *liveMutableTargetPage) clickCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.clicks
}

// connectLiveDesktopBrowserHost opens a real HostBridge WebSocket session to
// the compiled ello-server advertising webview_browser and executes incoming
// browser.action JSON-RPC requests against targetPage.
func connectLiveDesktopBrowserHost(
	ctx context.Context,
	t *testing.T,
	srv *liveServer,
	hostID string,
	targetPage *liveMutableTargetPage,
) {
	t.Helper()
	wsURL := "ws" + strings.TrimPrefix(srv.BaseURL, "http") + "/v1/hosts/bridge"
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+srv.APIToken)
	conn, resp, err := websocket.DefaultDialer.DialContext(ctx, wsURL, hdr)
	if resp != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatalf("dial host bridge ws %s: %v", wsURL, err)
	}

	var writeMu sync.Mutex
	sendJSON := func(v any) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return conn.WriteJSON(v)
	}

	if err := sendJSON(map[string]any{
		"jsonrpc": "2.0",
		"id":      "reg-1",
		"method":  "host.register",
		"params": map[string]any{
			"host_id":      hostID,
			"capabilities": []string{"webview_browser"},
			"node_kind":    "desktop",
			"transport":    "direct",
			"platform":     runtime.GOOS,
			"os":           runtime.GOOS,
			"arch":         runtime.GOARCH,
		},
	}); err != nil {
		_ = conn.Close()
		t.Fatalf("send host.register: %v", err)
	}
	var regResp map[string]any
	if err := conn.ReadJSON(&regResp); err != nil {
		_ = conn.Close()
		t.Fatalf("read host.register ack: %v", err)
	}
	if _, hasErr := regResp["error"]; hasErr {
		_ = conn.Close()
		t.Fatalf("host.register failed: %+v", regResp)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		httpClient := &http.Client{Timeout: 10 * time.Second}
		for {
			_, raw, readErr := conn.ReadMessage()
			if readErr != nil {
				return
			}
			var rpcReq struct {
				ID     any             `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			if err := json.Unmarshal(raw, &rpcReq); err != nil || rpcReq.Method == "" {
				continue
			}
			if rpcReq.Method != "browser.action" {
				_ = sendJSON(map[string]any{
					"jsonrpc": "2.0",
					"id":      rpcReq.ID,
					"result":  map[string]any{"ok": true, "output": "ok"},
				})
				continue
			}
			var p struct {
				Action   string `json:"action"`
				Selector string `json:"selector"`
				Value    string `json:"value"`
				URL      string `json:"url"`
			}
			_ = json.Unmarshal(rpcReq.Params, &p)
			applyBody, _ := json.Marshal(p)
			httpReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, targetPage.server.URL+"/apply", bytes.NewReader(applyBody))
			httpReq.Header.Set("Content-Type", "application/json")
			if httpResp, err := httpClient.Do(httpReq); err == nil {
				_ = httpResp.Body.Close()
			}
			respURL := targetPage.server.URL + "/form"
			if p.Action == "goto" && p.URL != "" {
				respURL = p.URL
			}
			_ = sendJSON(map[string]any{
				"jsonrpc": "2.0",
				"id":      rpcReq.ID,
				"result": map[string]any{
					"ok":     true,
					"output": fmt.Sprintf("%s:%s=%s", p.Action, p.Selector, p.Value),
					"url":    respURL,
					"title":  "Live Form",
				},
			})
		}
	}()

	t.Cleanup(func() {
		_ = sendJSON(map[string]any{
			"jsonrpc": "2.0",
			"id":      "unreg-1",
			"method":  "host.unregister",
			"params":  map[string]any{"host_id": hostID},
		})
		_ = conn.Close()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	})
}

func resolveHighRiskInboxItem(
	ctx context.Context,
	t *testing.T,
	srv *liveServer,
	itemID, kind, decision, expectedArgsHash, idemKey string,
) (int, string, []byte) {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"kind":               kind,
		"decision":           decision,
		"expected_args_hash": expectedArgsHash,
	})
	if err != nil {
		t.Fatalf("marshal resolve payload: %v", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.BaseURL+"/v1/inbox/"+itemID+"/resolve", bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("build resolve req: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+srv.APIToken)
	req.Header.Set("Idempotency-Key", idemKey)
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("resolve inbox item %s: %v", itemID, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	var parsed struct {
		ResumedVia string `json:"resumed_via"`
	}
	_ = json.Unmarshal(raw, &parsed)
	return resp.StatusCode, parsed.ResumedVia, raw
}

// browserBatchCmd formats an `ello browser batch` shell command that passes
// rawJSON cleanly across POSIX shells, PowerShell 7.3+ (Standard/Windows native
// argument passing), and legacy Windows PowerShell 5.1 / 7.0-7.2 without
// embedding double quotes or backslashes inside PowerShell -Command text.
func browserBatchCmd(tabID, rawJSON string) string {
	if runtime.GOOS == "windows" {
		b64 := base64.StdEncoding.EncodeToString([]byte(rawJSON))
		return fmt.Sprintf(
			`$s = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('%s')); if ([string]$PSNativeCommandArgumentPassing -notin @('Standard','Windows')) { $s = $s.Replace([string][char]34, ([string][char]92 + [string][char]34)) }; ello browser batch --tab-id %s --steps-json $s --json`,
			b64, tabID,
		)
	}
	return fmt.Sprintf(`ello browser batch --tab-id %s --steps-json '%s' --json`, tabID, rawJSON)
}

// TestL1BrowserPermissionsAndInlineApproval launches real compiled ello-server
// and ello CLI binaries connected to a live HostBridge webview_browser peer
// and verifies end-to-end:
//  1. ask mode + concurrent POST /v1/inbox/:id/resolve (allow) wakes the exact
//     in-flight `ello browser action fill` call (resumed_via="inline"), returns
//     ok=true, and mutates the live target page.
//  2. ask mode + concurrent deny wakes immediately with PERMISSION_DENIED and
//     leaves the target page unchanged.
//  3. full_access mode executes `ello browser action fill/goto` and
//     `ello browser batch` directly with zero browser_write inbox cards.
//  4. smart_auto mode (Session override) auto-allows localhost writes while
//     requiring L2 approval for external origins.
//  5. Timeout -> out-of-band approve (resumed_via="none") -> retry consumes
//     approval exactly once (succeeds and writes target page), while a second
//     identical call prompts a brand-new approval card.
func TestL1BrowserPermissionsAndInlineApproval(t *testing.T) {
	type liveInboxItem struct {
		ID       string `json:"id"`
		Kind     string `json:"kind"`
		State    string `json:"state"`
		BotID    string `json:"bot_id"`
		Summary  string `json:"summary"`
		ArgsHash string `json:"args_hash"`
	}

	// approvePendingBrowserCmdCards runs in the background for ask/smart_auto
	// bots so the Native bash tool's L2 shell command gate for `ello browser ...`
	// is approved cleanly, letting `ello browser action` execute and reach the
	// internal bridge's own `browser_write` approval gate under test.
	startBrowserCmdApprover := func(ctx context.Context, t *testing.T, srv *liveServer, botID string) func() {
		t.Helper()
		stopCtx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			approved := make(map[string]struct{})
			seq := 0
			for {
				select {
				case <-stopCtx.Done():
					return
				default:
				}
				req, err := http.NewRequestWithContext(stopCtx, http.MethodGet, srv.BaseURL+"/v1/inbox?state=pending&kind=cmd&bot_id="+botID, nil)
				if err != nil {
					return
				}
				req.Header.Set("Authorization", "Bearer "+srv.APIToken)
				resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
				if err == nil {
					raw, _ := io.ReadAll(resp.Body)
					_ = resp.Body.Close()
					if resp.StatusCode == http.StatusOK {
						var list struct {
							Items []liveInboxItem `json:"items"`
						}
						if json.Unmarshal(raw, &list) == nil {
							for _, it := range list.Items {
								if _, ok := approved[it.ID]; ok {
									continue
								}
								if !strings.Contains(it.Summary, "ello browser ") {
									continue
								}
								approved[it.ID] = struct{}{}
								seq++
								payload, _ := json.Marshal(map[string]any{
									"kind":               "cmd",
									"decision":           "allow",
									"expected_args_hash": it.ArgsHash,
								})
								rReq, rErr := http.NewRequestWithContext(stopCtx, http.MethodPost, srv.BaseURL+"/v1/inbox/"+it.ID+"/resolve", bytes.NewReader(payload))
								if rErr == nil {
									rReq.Header.Set("Content-Type", "application/json")
									rReq.Header.Set("Authorization", "Bearer "+srv.APIToken)
									rReq.Header.Set("Idempotency-Key", fmt.Sprintf("idem-cmd-%s-%d", botID, seq))
									if rResp, dErr := (&http.Client{Timeout: 5 * time.Second}).Do(rReq); dErr == nil {
										_ = rResp.Body.Close()
									}
								}
							}
						}
					}
				}
				select {
				case <-stopCtx.Done():
					return
				case <-time.After(40 * time.Millisecond):
				}
			}
		}()
		return func() {
			cancel()
			<-done
		}
	}

	waitPendingBrowserWrite := func(ctx context.Context, t *testing.T, srv *liveServer, botID string, seen map[string]struct{}) liveInboxItem {
		t.Helper()
		deadline := time.Now().Add(45 * time.Second)
		for time.Now().Before(deadline) {
			resp, body := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/inbox?state=pending&kind=browser_write&bot_id="+botID, srv.APIToken, nil)
			if resp.StatusCode == http.StatusOK {
				var list struct {
					Items []liveInboxItem `json:"items"`
				}
				if json.Unmarshal(body, &list) == nil {
					for _, it := range list.Items {
						if _, ok := seen[it.ID]; !ok {
							return it
						}
					}
				}
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for pending browser_write card for bot %s\nserver logs:\n%s", botID, srv.CombinedLogs())
		return liveInboxItem{}
	}

	decodeBrowserEnvelope := func(t *testing.T, label, raw string) struct {
		OK     bool   `json:"ok"`
		Action string `json:"action"`
		Data   struct {
			OK                  bool    `json:"ok"`
			BrowserTabID        string  `json:"browser_tab_id"`
			ApprovalRequired    bool    `json:"approval_required"`
			ApprovalInboxItemID *string `json:"approval_inbox_item_id"`
			ErrorCode           *string `json:"error_code"`
			CompletedSteps      int     `json:"completed_steps"`
		} `json:"data"`
	} {
		t.Helper()
		var out struct {
			OK     bool   `json:"ok"`
			Action string `json:"action"`
			Data   struct {
				OK                  bool    `json:"ok"`
				BrowserTabID        string  `json:"browser_tab_id"`
				ApprovalRequired    bool    `json:"approval_required"`
				ApprovalInboxItemID *string `json:"approval_inbox_item_id"`
				ErrorCode           *string `json:"error_code"`
				CompletedSteps      int     `json:"completed_steps"`
			} `json:"data"`
		}
		idx := strings.Index(raw, "{")
		if idx < 0 || json.NewDecoder(strings.NewReader(raw[idx:])).Decode(&out) != nil {
			t.Fatalf("%s: failed to decode JSON envelope from:\n%s", label, raw)
		}
		return out
	}

	toolCallSSE := func(id, callID, cmd string) []byte {
		args, _ := json.Marshal(map[string]any{"command": cmd, "timeout": 60})
		b, _ := json.Marshal(map[string]any{
			"id": id, "object": "chat.completion.chunk", "created": 1, "model": "local/live-352-check",
			"choices": []map[string]any{{
				"index": 0,
				"delta": map[string]any{
					"role": "assistant",
					"tool_calls": []map[string]any{{
						"index": 0, "id": callID, "type": "function",
						"function": map[string]any{"name": "bash", "arguments": string(args)},
					}},
				},
				"finish_reason": "tool_calls",
			}},
		})
		return b
	}

	stopSSE := func(id, text string) []byte {
		b, _ := json.Marshal(map[string]any{
			"id": id, "object": "chat.completion.chunk", "created": 1, "model": "local/live-352-check",
			"choices": []map[string]any{{
				"index": 0, "delta": map[string]any{"role": "assistant", "content": text}, "finish_reason": "stop",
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

	t.Run("inline_approve_deny_full_access_and_smart_auto", func(t *testing.T) {
		ctx := t.Context()
		targetPage := newLiveMutableTargetPage(t)

		var (
			mu                sync.Mutex
			askTurn           int
			askTabID          string
			askApproveOut     string
			askDenyOut        string
			smartAutoReady    = make(chan struct{})
			smartLocalOut     string
			smartExternalOut  string
			askReadyForSwitch = make(chan struct{})
			askSwitchOnce     sync.Once
			askDone           = make(chan struct{})
			askDoneOnce       sync.Once

			fullTurn     int
			fullTabID    string
			fullFillOut  string
			fullBatchOut string
			fullGotoOut  string
			fullDone     = make(chan struct{})
			fullDoneOnce sync.Once
		)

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
			var firstUser string
			for _, m := range reqPayload.Messages {
				if m.Role == "user" {
					if s, ok := m.Content.(string); ok {
						firstUser = s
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
			case strings.Contains(firstUser, "SCENARIO_ASK_AND_SMART_AUTO"):
				mu.Lock()
				askTurn++
				turn := askTurn
				if out := extractToolOutput(reqPayload.Messages, "call_ask_open"); out != "" && askTabID == "" {
					var opened struct {
						Data struct {
							BrowserTabID string `json:"browser_tab_id"`
						} `json:"data"`
					}
					if idx := strings.Index(out, "{"); idx >= 0 {
						_ = json.NewDecoder(strings.NewReader(out[idx:])).Decode(&opened)
						askTabID = opened.Data.BrowserTabID
					}
				}
				if out := extractToolOutput(reqPayload.Messages, "call_ask_approve"); out != "" {
					askApproveOut = out
				}
				if out := extractToolOutput(reqPayload.Messages, "call_ask_deny"); out != "" {
					askDenyOut = out
				}
				if out := extractToolOutput(reqPayload.Messages, "call_smart_local"); out != "" {
					smartLocalOut = out
				}
				if out := extractToolOutput(reqPayload.Messages, "call_smart_ext"); out != "" {
					smartExternalOut = out
				}
				tid := askTabID
				mu.Unlock()

				switch turn {
				case 1:
					writeChunk(toolCallSSE("c-a1", "call_ask_open", fmt.Sprintf(`ello browser open %s/form --json`, targetPage.server.URL)))
				case 2:
					writeChunk(toolCallSSE("c-a2", "call_ask_approve", fmt.Sprintf(`ello browser action --tab-id %s --action fill --selector "#note" --value "inline-approved-ok" --json`, tid)))
				case 3:
					writeChunk(toolCallSSE("c-a3", "call_ask_deny", fmt.Sprintf(`ello browser action --tab-id %s --action fill --selector "#note" --value "must-not-write" --json`, tid)))
				case 4:
					askSwitchOnce.Do(func() { close(askReadyForSwitch) })
					select {
					case <-smartAutoReady:
					case <-r.Context().Done():
						return
					}
					writeChunk(toolCallSSE("c-a4", "call_smart_local", fmt.Sprintf(`ello browser action --tab-id %s --action fill --selector "#note" --value "smart-auto-localhost" --json`, tid)))
				case 5:
					writeChunk(toolCallSSE("c-a5", "call_smart_ext", fmt.Sprintf(`ello browser action --tab-id %s --action goto --url "https://example.com/l2-check" --json`, tid)))
				default:
					askDoneOnce.Do(func() { close(askDone) })
					writeChunk(stopSSE("c-a6", "ask-and-smart-auto-done"))
				}

			case strings.Contains(firstUser, "SCENARIO_FULL_ACCESS"):
				mu.Lock()
				fullTurn++
				turn := fullTurn
				if out := extractToolOutput(reqPayload.Messages, "call_fa_open"); out != "" && fullTabID == "" {
					var opened struct {
						Data struct {
							BrowserTabID string `json:"browser_tab_id"`
						} `json:"data"`
					}
					if idx := strings.Index(out, "{"); idx >= 0 {
						_ = json.NewDecoder(strings.NewReader(out[idx:])).Decode(&opened)
						fullTabID = opened.Data.BrowserTabID
					}
				}
				if out := extractToolOutput(reqPayload.Messages, "call_fa_fill"); out != "" {
					fullFillOut = out
				}
				if out := extractToolOutput(reqPayload.Messages, "call_fa_batch"); out != "" {
					fullBatchOut = out
				}
				if out := extractToolOutput(reqPayload.Messages, "call_fa_goto"); out != "" {
					fullGotoOut = out
				}
				tid := fullTabID
				mu.Unlock()

				switch turn {
				case 1:
					writeChunk(toolCallSSE("c-f1", "call_fa_open", fmt.Sprintf(`ello browser open %s/form --json`, targetPage.server.URL)))
				case 2:
					writeChunk(toolCallSSE("c-f2", "call_fa_fill", fmt.Sprintf(`ello browser action --tab-id %s --action fill --selector "#note" --value "full-access-direct" --json`, tid)))
				case 3:
					writeChunk(toolCallSSE("c-f3", "call_fa_batch", browserBatchCmd(tid, `[{"action":"click","selector":"#submit"}]`)))
				case 4:
					writeChunk(toolCallSSE("c-f4", "call_fa_goto", fmt.Sprintf(`ello browser action --tab-id %s --action goto --url "https://example.com/fullaccess" --json`, tid)))
				default:
					fullDoneOnce.Do(func() { close(fullDone) })
					writeChunk(stopSSE("c-f5", "full-access-done"))
				}

			default:
				writeChunk(stopSSE("c-def", "ok"))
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
  "default": "local/live-352-check",
  "base_url": %q,
  "api_key": "sk-local-live-352-key-123456",
  "models": [
    {"id": "local/live-352-check", "name": "Local Live 352 Check", "context": 128000, "output": 4096, "images": false, "efforts": []}
  ]
}`, llmServer.URL+"/v1")
		if err := os.WriteFile(filepath.Join(elloHome, "models.json"), []byte(modelsJSON), 0o600); err != nil {
			t.Fatalf("write models.json: %v", err)
		}

		srv := startLiveServer(t, liveServerOpts{HomeDir: homeDir, ElloHome: elloHome})
		connectLiveDesktopBrowserHost(ctx, t, srv, "desktop-live-352-main", targetPage)

		createBot := func(name, permMode string) (string, string) {
			t.Helper()
			resp, body := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/bots", srv.APIToken, map[string]any{
				"name": name, "role": "Browser Approval Verifier",
				"default_harness_id": "native", "default_model": "local/live-352-check",
				"default_permission_mode": permMode,
				"tools_config":            map[string]any{"terminal": true, "browser": true},
			})
			if resp.StatusCode != http.StatusCreated {
				t.Fatalf("POST /v1/bots (%s) = %d (%s)", name, resp.StatusCode, string(body))
			}
			var c struct {
				ID            string  `json:"id"`
				HomeSessionID *string `json:"home_session_id"`
			}
			if err := json.Unmarshal(body, &c); err != nil || c.HomeSessionID == nil {
				t.Fatalf("decode bot (%s): %v (%s)", name, err, string(body))
			}
			return c.ID, *c.HomeSessionID
		}

		askBotID, askSID := createBot("AskBrowserBot", "ask")
		fullBotID, fullSID := createBot("FullAccessBrowserBot", "full_access")
		stopCmdApprover := startBrowserCmdApprover(ctx, t, srv, askBotID)
		defer stopCmdApprover()

		// Start AskBot scenario.
		resp, body := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/sessions/"+askSID+"/messages", srv.APIToken, map[string]any{
			"parts": []map[string]any{{"type": "text", "text": "SCENARIO_ASK_AND_SMART_AUTO"}},
		})
		if resp.StatusCode != http.StatusAccepted {
			t.Fatalf("start AskBot = %d (%s)", resp.StatusCode, string(body))
		}

		seen := make(map[string]struct{})

		// 1) Approve card 1 inline -> verify targetPage was untouched while pending, then mutated by the SAME action call!
		card1 := waitPendingBrowserWrite(ctx, t, srv, askBotID, seen)
		seen[card1.ID] = struct{}{}
		if got := targetPage.fieldValue("#note"); got != "" {
			t.Fatalf("targetPage mutated before approval: got %q", got)
		}
		code, resumedVia, raw := resolveHighRiskInboxItem(ctx, t, srv, card1.ID, "browser_write", "allow", card1.ArgsHash, "idem-352-allow-1")
		if code != http.StatusOK || resumedVia != "inline" {
			t.Fatalf("resolve card1 allow: code=%d resumed_via=%q body=%s", code, resumedVia, string(raw))
		}

		// 2) Deny card 2 inline -> verify immediate wake with PERMISSION_DENIED and targetPage still has card1 value.
		card2 := waitPendingBrowserWrite(ctx, t, srv, askBotID, seen)
		seen[card2.ID] = struct{}{}
		if got := targetPage.fieldValue("#note"); got != "inline-approved-ok" {
			t.Fatalf("expected targetPage mutated to inline-approved-ok after card1 allow, got %q", got)
		}
		code, resumedVia, raw = resolveHighRiskInboxItem(ctx, t, srv, card2.ID, "browser_write", "deny", card2.ArgsHash, "idem-352-deny-2")
		if code != http.StatusOK || resumedVia != "inline" {
			t.Fatalf("resolve card2 deny: code=%d resumed_via=%q body=%s", code, resumedVia, string(raw))
		}

		// 3) Switch session permission_mode_override to smart_auto: localhost write auto-allows, external triggers L2.
		select {
		case <-askReadyForSwitch:
		case <-time.After(30 * time.Second):
			t.Fatalf("timed out waiting for AskBot to finish ask turns\nlogs:\n%s", srv.CombinedLogs())
		}
		sessResp, sessBody := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/sessions/"+askSID, srv.APIToken, nil)
		if sessResp.StatusCode != http.StatusOK {
			t.Fatalf("GET session %s = %d (%s)", askSID, sessResp.StatusCode, string(sessBody))
		}
		var sessMeta struct {
			Revision int64 `json:"revision"`
		}
		if err := json.Unmarshal(sessBody, &sessMeta); err != nil || sessMeta.Revision < 1 {
			t.Fatalf("decode session revision: %v (%s)", err, string(sessBody))
		}
		patchResp, patchBody := doJSONRequest(ctx, t, http.MethodPatch, srv.BaseURL+"/v1/sessions/"+askSID, srv.APIToken, map[string]any{
			"expected_revision":        sessMeta.Revision,
			"permission_mode_override": "smart_auto",
		})
		if patchResp.StatusCode != http.StatusOK {
			t.Fatalf("PATCH session smart_auto = %d (%s)", patchResp.StatusCode, string(patchBody))
		}
		close(smartAutoReady)

		// External goto under smart_auto MUST trigger card3 (localhost fill did NOT trigger a card).
		card3 := waitPendingBrowserWrite(ctx, t, srv, askBotID, seen)
		seen[card3.ID] = struct{}{}
		if got := targetPage.fieldValue("#note"); got != "smart-auto-localhost" {
			t.Fatalf("expected smart_auto localhost fill to succeed directly without approval, got %q", got)
		}
		code, resumedVia, raw = resolveHighRiskInboxItem(ctx, t, srv, card3.ID, "browser_write", "deny", card3.ArgsHash, "idem-352-ext-3")
		if code != http.StatusOK || resumedVia != "inline" {
			t.Fatalf("resolve smart_auto external card3: code=%d resumed_via=%q body=%s", code, resumedVia, string(raw))
		}

		select {
		case <-askDone:
		case <-time.After(30 * time.Second):
			t.Fatalf("timed out waiting for AskBot completion\nlogs:\n%s", srv.CombinedLogs())
		}

		mu.Lock()
		gotApproveOut := askApproveOut
		gotDenyOut := askDenyOut
		gotSmartLocal := smartLocalOut
		gotSmartExt := smartExternalOut
		mu.Unlock()

		envApprove := decodeBrowserEnvelope(t, "ask inline approve", gotApproveOut)
		if !envApprove.OK || !envApprove.Data.OK || envApprove.Data.ApprovalRequired {
			t.Fatalf("ask inline approve must succeed directly in same call: %+v\nraw:\n%s", envApprove, gotApproveOut)
		}
		envDeny := decodeBrowserEnvelope(t, "ask inline deny", gotDenyOut)
		if !envDeny.OK || envDeny.Data.OK || envDeny.Data.ApprovalRequired || envDeny.Data.ErrorCode == nil || *envDeny.Data.ErrorCode != "PERMISSION_DENIED" {
			t.Fatalf("ask inline deny must return PERMISSION_DENIED: %+v\nraw:\n%s", envDeny, gotDenyOut)
		}
		envSmartLocal := decodeBrowserEnvelope(t, "smart_auto localhost fill", gotSmartLocal)
		if !envSmartLocal.OK || !envSmartLocal.Data.OK {
			t.Fatalf("smart_auto localhost fill failed: %+v\nraw:\n%s", envSmartLocal, gotSmartLocal)
		}
		envSmartExt := decodeBrowserEnvelope(t, "smart_auto external goto deny", gotSmartExt)
		if !envSmartExt.OK || envSmartExt.Data.OK || envSmartExt.Data.ErrorCode == nil || *envSmartExt.Data.ErrorCode != "PERMISSION_DENIED" {
			t.Fatalf("smart_auto external goto deny unexpected: %+v\nraw:\n%s", envSmartExt, gotSmartExt)
		}

		// 4) FullAccessBot: fill + batch + external goto succeed with ZERO browser_write inbox cards!
		faResp, faBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/sessions/"+fullSID+"/messages", srv.APIToken, map[string]any{
			"parts": []map[string]any{{"type": "text", "text": "SCENARIO_FULL_ACCESS"}},
		})
		if faResp.StatusCode != http.StatusAccepted {
			t.Fatalf("start FullAccessBot = %d (%s)", faResp.StatusCode, string(faBody))
		}
		select {
		case <-fullDone:
		case <-time.After(45 * time.Second):
			t.Fatalf("timed out waiting for FullAccessBot\nlogs:\n%s", srv.CombinedLogs())
		}

		mu.Lock()
		gotFAFill := fullFillOut
		gotFABatch := fullBatchOut
		gotFAGoto := fullGotoOut
		mu.Unlock()

		if env := decodeBrowserEnvelope(t, "full_access fill", gotFAFill); !env.OK || !env.Data.OK {
			t.Fatalf("full_access fill failed: %+v\nraw:\n%s", env, gotFAFill)
		}
		if env := decodeBrowserEnvelope(t, "full_access batch", gotFABatch); !env.OK || !env.Data.OK || env.Data.CompletedSteps != 1 {
			t.Fatalf("full_access batch failed: %+v\nraw:\n%s", env, gotFABatch)
		}
		if env := decodeBrowserEnvelope(t, "full_access external goto", gotFAGoto); !env.OK || !env.Data.OK {
			t.Fatalf("full_access external goto failed: %+v\nraw:\n%s", env, gotFAGoto)
		}
		if got := targetPage.fieldValue("#note"); got != "full-access-direct" {
			t.Fatalf("expected targetPage field updated by full_access fill, got %q", got)
		}
		if clicks := targetPage.clickCount(); clicks < 1 {
			t.Fatalf("expected full_access batch click to mutate targetPage, clicks=%d", clicks)
		}
		inResp, inBody := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/inbox?bot_id="+fullBotID, srv.APIToken, nil)
		if inResp.StatusCode != http.StatusOK {
			t.Fatalf("list FullAccessBot inbox = %d (%s)", inResp.StatusCode, string(inBody))
		}
		var faInbox struct {
			Items []liveInboxItem `json:"items"`
		}
		if err := json.Unmarshal(inBody, &faInbox); err != nil || len(faInbox.Items) != 0 {
			t.Fatalf("full_access must create 0 inbox cards (cmd or browser_write), got %d (%s)", len(faInbox.Items), string(inBody))
		}

		t.Logf("L1 subtest 1 passed: server_pid=%d verified ask inline approve (page mutated in same call), ask inline deny (PERMISSION_DENIED), smart_auto (localhost allow / external L2), and full_access (action+batch+external goto with 0 inbox cards)", srv.PID)
	})

	t.Run("timeout_then_approve_single_use_retry", func(t *testing.T) {
		ctx := t.Context()
		targetPage := newLiveMutableTargetPage(t)

		var (
			mu                  sync.Mutex
			turnCount           int
			tabID               string
			timedOutOut         string
			retryConsumeOut     string
			replayPromptOut     string
			timeoutObserved     = make(chan struct{})
			timeoutObservedOnce sync.Once
			outOfBandApproved   = make(chan struct{})
			doneCh              = make(chan struct{})
			doneOnce            sync.Once
		)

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

			w.Header().Set("Content-Type", "text/event-stream")
			flusher, _ := w.(http.Flusher)
			writeChunk := func(chunk []byte) {
				_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", chunk)
				if flusher != nil {
					flusher.Flush()
				}
			}

			mu.Lock()
			turnCount++
			turn := turnCount
			if out := extractToolOutput(reqPayload.Messages, "call_to_open"); out != "" && tabID == "" {
				var opened struct {
					Data struct {
						BrowserTabID string `json:"browser_tab_id"`
					} `json:"data"`
				}
				if idx := strings.Index(out, "{"); idx >= 0 {
					_ = json.NewDecoder(strings.NewReader(out[idx:])).Decode(&opened)
					tabID = opened.Data.BrowserTabID
				}
			}
			if out := extractToolOutput(reqPayload.Messages, "call_to_first"); out != "" {
				timedOutOut = out
			}
			if out := extractToolOutput(reqPayload.Messages, "call_to_retry"); out != "" {
				retryConsumeOut = out
			}
			if out := extractToolOutput(reqPayload.Messages, "call_to_replay"); out != "" {
				replayPromptOut = out
			}
			tid := tabID
			mu.Unlock()

			fillCmd := fmt.Sprintf(`ello browser action --tab-id %s --action fill --selector "#note" --value "after-timeout-once" --json`, tid)
			switch turn {
			case 1:
				writeChunk(toolCallSSE("c-to-1", "call_to_open", fmt.Sprintf(`ello browser open %s/form --json`, targetPage.server.URL)))
			case 2:
				writeChunk(toolCallSSE("c-to-2", "call_to_first", fillCmd))
			case 3:
				timeoutObservedOnce.Do(func() { close(timeoutObserved) })
				select {
				case <-outOfBandApproved:
				case <-r.Context().Done():
					return
				}
				writeChunk(toolCallSSE("c-to-3", "call_to_retry", fillCmd))
			case 4:
				writeChunk(toolCallSSE("c-to-4", "call_to_replay", fillCmd))
			default:
				doneOnce.Do(func() { close(doneCh) })
				writeChunk(stopSSE("c-to-5", "timeout-retry-once-done"))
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
  "default": "local/live-352-check",
  "base_url": %q,
  "api_key": "sk-local-live-352-to-123456",
  "models": [
    {"id": "local/live-352-check", "name": "Local Live 352 Check", "context": 128000, "output": 4096, "images": false, "efforts": []}
  ]
}`, llmServer.URL+"/v1")
		if err := os.WriteFile(filepath.Join(elloHome, "models.json"), []byte(modelsJSON), 0o600); err != nil {
			t.Fatalf("write models.json: %v", err)
		}

		srv := startLiveServer(t, liveServerOpts{
			HomeDir:  homeDir,
			ElloHome: elloHome,
			ExtraEnv: map[string]string{"ELLO_BROWSER_APPROVAL_WAIT_TIMEOUT_MS": "1200"},
		})
		connectLiveDesktopBrowserHost(ctx, t, srv, "desktop-live-352-timeout", targetPage)

		botResp, botBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/bots", srv.APIToken, map[string]any{
			"name": "TimeoutRetryBot", "role": "Browser Timeout Verifier",
			"default_harness_id": "native", "default_model": "local/live-352-check",
			"default_permission_mode": "ask",
			"tools_config":            map[string]any{"terminal": true, "browser": true},
		})
		if botResp.StatusCode != http.StatusCreated {
			t.Fatalf("create TimeoutRetryBot = %d (%s)", botResp.StatusCode, string(botBody))
		}
		var created struct {
			ID            string  `json:"id"`
			HomeSessionID *string `json:"home_session_id"`
		}
		if err := json.Unmarshal(botBody, &created); err != nil || created.HomeSessionID == nil {
			t.Fatalf("decode bot: %v (%s)", err, string(botBody))
		}
		stopTimeoutCmdApprover := startBrowserCmdApprover(ctx, t, srv, created.ID)
		defer stopTimeoutCmdApprover()

		msgResp, msgBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/sessions/"+*created.HomeSessionID+"/messages", srv.APIToken, map[string]any{
			"parts": []map[string]any{{"type": "text", "text": "SCENARIO_TIMEOUT_RETRY"}},
		})
		if msgResp.StatusCode != http.StatusAccepted {
			t.Fatalf("send msg = %d (%s)", msgResp.StatusCode, string(msgBody))
		}

		// Wait until first action times out on server (1.2s) and returns APPROVAL_REQUIRED without approving yet.
		select {
		case <-timeoutObserved:
		case <-time.After(30 * time.Second):
			t.Fatalf("timed out waiting for first browser action waiter timeout\nlogs:\n%s", srv.CombinedLogs())
		}

		mu.Lock()
		gotTimedOut := timedOutOut
		mu.Unlock()
		envTO := decodeBrowserEnvelope(t, "timed out browser action", gotTimedOut)
		if !envTO.OK || envTO.Data.OK || !envTO.Data.ApprovalRequired || envTO.Data.ApprovalInboxItemID == nil ||
			envTO.Data.ErrorCode == nil || *envTO.Data.ErrorCode != "APPROVAL_REQUIRED" {
			t.Fatalf("expected structured APPROVAL_REQUIRED after waiter timeout: %+v\nraw:\n%s", envTO, gotTimedOut)
		}
		pendingID := *envTO.Data.ApprovalInboxItemID
		if got := targetPage.fieldValue("#note"); got != "" {
			t.Fatalf("targetPage must remain untouched after timeout, got %q", got)
		}

		// Fetch pending item hash and approve out-of-band (no active waiter -> resumed_via == "none").
		getResp, getBody := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/inbox/"+pendingID, srv.APIToken, nil)
		if getResp.StatusCode != http.StatusOK {
			t.Fatalf("GET /v1/inbox/%s = %d (%s)", pendingID, getResp.StatusCode, string(getBody))
		}
		var pendingItem liveInboxItem
		if err := json.Unmarshal(getBody, &pendingItem); err != nil {
			t.Fatalf("decode pending item: %v", err)
		}
		code, resumedVia, raw := resolveHighRiskInboxItem(ctx, t, srv, pendingID, "browser_write", "allow", pendingItem.ArgsHash, "idem-352-oob-allow")
		if code != http.StatusOK || resumedVia != "none" {
			t.Fatalf("out-of-band approve expected 200 resumed_via=none, got %d %q (%s)", code, resumedVia, string(raw))
		}
		close(outOfBandApproved)

		// Retry #1 consumes pendingID once and succeeds; replay #2 MUST prompt a brand-new card!
		seen := map[string]struct{}{pendingID: {}}
		newCard := waitPendingBrowserWrite(ctx, t, srv, created.ID, seen)
		if newCard.ID == pendingID {
			t.Fatalf("expected replay to create a brand-new card, got reused %s", newCard.ID)
		}
		if got := targetPage.fieldValue("#note"); got != "after-timeout-once" {
			t.Fatalf("expected retry #1 to consume approval once and write targetPage, got %q", got)
		}
		// Resolve the new card cleanly (inline or after timeout) so run finishes cleanly.
		code, _, raw = resolveHighRiskInboxItem(ctx, t, srv, newCard.ID, "browser_write", "deny", newCard.ArgsHash, "idem-352-replay-deny")
		if code != http.StatusOK {
			t.Fatalf("resolve replay card %s = %d (%s)", newCard.ID, code, string(raw))
		}

		select {
		case <-doneCh:
		case <-time.After(30 * time.Second):
			t.Fatalf("timed out waiting for timeout-retry subtest completion\nlogs:\n%s", srv.CombinedLogs())
		}

		mu.Lock()
		gotRetry := retryConsumeOut
		gotReplay := replayPromptOut
		mu.Unlock()
		if env := decodeBrowserEnvelope(t, "single-use retry consume", gotRetry); !env.OK || !env.Data.OK {
			t.Fatalf("expected single-use retry consume to succeed directly: %+v\nraw:\n%s", env, gotRetry)
		}
		if env := decodeBrowserEnvelope(t, "second identical call", gotReplay); !env.OK || env.Data.OK {
			t.Fatalf("expected second identical call after once-consume to be blocked again: %+v\nraw:\n%s", env, gotReplay)
		}

		t.Logf("L1 subtest 2 passed: server_pid=%d verified waiter timeout (APPROVAL_REQUIRED, card=%s) -> out-of-band approve (resumed_via=none) -> single-use retry consume (page mutated) -> second identical call prompted fresh card=%s", srv.PID, pendingID, newCard.ID)
	})
}

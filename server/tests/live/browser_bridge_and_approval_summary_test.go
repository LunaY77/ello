//go:build live_l1

package live_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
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

		case strings.Contains(firstUserText, "[delegate]") && strings.Contains(firstUserText, "Approval summary task"):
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
			if out := extractToolOutput(reqPayload.Messages, "call_spawn_blk"); out != "" && (coordSwarmID == "" || blockedSessionID == "") {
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
			blkSID := blockedSessionID
			if blkSID == "" {
				blkSID = "BlockedWorker316"
			}
			mu.Unlock()

			switch turn {
			case 1:
				writeChunk(toolCallSSE("c-crd-1", "call_spawn_blk", `ello swarm spawn --to BlockedWorker316 --title "Approval summary task" --json`))
			case 2:
				select {
				case <-blockedInboxReady:
				case <-r.Context().Done():
					return
				}
				writeChunk(toolCallSSE("c-crd-2", "call_swarm_json", fmt.Sprintf(`ello swarm status --swarm-id %s --json`, swmID)))
			case 3:
				writeChunk(toolCallSSE("c-crd-3", "call_swarm_text", fmt.Sprintf(`ello swarm status --swarm-id %s --text`, swmID)))
			case 4:
				writeChunk(toolCallSSE("c-crd-4", "call_ask_json", fmt.Sprintf(`ello mail ask --to %s --swarm-id %s --question "What is blocked?" --wait --timeout 2 --json`, blkSID, swmID)))
			case 5:
				writeChunk(toolCallSSE("c-crd-5", "call_ask_text", fmt.Sprintf(`ello mail ask --to %s --swarm-id %s --question "What is blocked text?" --wait --timeout 2 --text`, blkSID, swmID)))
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
		OK        bool   `json:"ok"`
		ErrorCode string `json:"error_code"`
		Message   string `json:"message"`
		Action    string `json:"action"`
		Data      struct {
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
			OK        bool   `json:"ok"`
			ErrorCode string `json:"error_code"`
			Message   string `json:"message"`
			Action    string `json:"action"`
			Data      struct {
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
		if envDeny.OK || envDeny.ErrorCode != "PERMISSION_DENIED" || envDeny.Data.OK || envDeny.Data.ApprovalRequired || envDeny.Data.ErrorCode == nil || *envDeny.Data.ErrorCode != "PERMISSION_DENIED" {
			t.Fatalf("ask inline deny must return top-level ok=false and PERMISSION_DENIED: %+v\nraw:\n%s", envDeny, gotDenyOut)
		}
		envSmartLocal := decodeBrowserEnvelope(t, "smart_auto localhost fill", gotSmartLocal)
		if !envSmartLocal.OK || !envSmartLocal.Data.OK {
			t.Fatalf("smart_auto localhost fill failed: %+v\nraw:\n%s", envSmartLocal, gotSmartLocal)
		}
		envSmartExt := decodeBrowserEnvelope(t, "smart_auto external goto deny", gotSmartExt)
		if envSmartExt.OK || envSmartExt.ErrorCode != "PERMISSION_DENIED" || envSmartExt.Data.OK || envSmartExt.Data.ErrorCode == nil || *envSmartExt.Data.ErrorCode != "PERMISSION_DENIED" {
			t.Fatalf("smart_auto external goto deny must return top-level ok=false and PERMISSION_DENIED: %+v\nraw:\n%s", envSmartExt, gotSmartExt)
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
		if envTO.OK || envTO.ErrorCode != "APPROVAL_REQUIRED" || envTO.Data.OK || !envTO.Data.ApprovalRequired || envTO.Data.ApprovalInboxItemID == nil ||
			envTO.Data.ErrorCode == nil || *envTO.Data.ErrorCode != "APPROVAL_REQUIRED" {
			t.Fatalf("expected top-level ok=false with structured APPROVAL_REQUIRED after waiter timeout: %+v\nraw:\n%s", envTO, gotTimedOut)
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
		if env := decodeBrowserEnvelope(t, "second identical call", gotReplay); env.OK || env.Data.OK {
			t.Fatalf("expected second identical call after once-consume to fail with top-level ok=false: %+v\nraw:\n%s", env, gotReplay)
		}

		t.Logf("L1 subtest 2 passed: server_pid=%d verified waiter timeout (APPROVAL_REQUIRED, card=%s) -> out-of-band approve (resumed_via=none) -> single-use retry consume (page mutated) -> second identical call prompted fresh card=%s", srv.PID, pendingID, newCard.ID)
	})
}

func findLocalHeadlessChromeForL1() string {
	for _, envKey := range []string{"ELLO_HEADLESS_BROWSER_BIN", "ELLO_CHROME_BIN"} {
		if envBin := strings.TrimSpace(os.Getenv(envKey)); envBin != "" {
			if fi, err := os.Stat(envBin); err == nil && !fi.IsDir() {
				return envBin
			}
		}
	}
	var candidates []string
	switch runtime.GOOS {
	case "darwin":
		candidates = []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
		}
	case "windows":
		candidates = append(candidates, "chrome.exe", "msedge.exe", "chromium.exe")
		for _, base := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), os.Getenv("LOCALAPPDATA")} {
			if strings.TrimSpace(base) == "" {
				continue
			}
			candidates = append(candidates,
				filepath.Join(base, "Google", "Chrome", "Application", "chrome.exe"),
				filepath.Join(base, "Microsoft", "Edge", "Application", "msedge.exe"),
			)
		}
		for _, envKey := range []string{"CHROMEWEBDRIVER", "EDGEWEBDRIVER"} {
			if dir := strings.TrimSpace(os.Getenv(envKey)); dir != "" {
				candidates = append(candidates,
					filepath.Join(dir, "chrome.exe"),
					filepath.Join(dir, "chromium.exe"),
					filepath.Join(dir, "msedge.exe"),
				)
			}
		}
		candidates = append(candidates,
			`C:\Program Files\Google\Chrome\Application\chrome.exe`,
			`C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`,
			`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
			`C:\Program Files\Microsoft\Edge\Application\msedge.exe`,
		)
	default:
		candidates = []string{"google-chrome", "chromium", "chromium-browser", "microsoft-edge"}
	}
	for _, c := range candidates {
		if strings.ContainsAny(c, `/\`) {
			if fi, err := os.Stat(c); err == nil && !fi.IsDir() {
				return c
			}
			continue
		}
		if found, err := exec.LookPath(c); err == nil && found != "" {
			return found
		}
	}
	return ""
}

func buildTinyTCPListenerBinary(t *testing.T, dir string) string {
	t.Helper()
	srcPath := filepath.Join(dir, "tcp_listen_helper.go")
	binName := "tcp_listen_helper"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	binPath := filepath.Join(dir, binName)
	const src = `package main

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
)

func main() {
	if len(os.Args) >= 2 && os.Args[1] == "-fetch-list" {
		req, err := http.NewRequest(http.MethodGet, os.Getenv("ELLO_INTERNAL_URL")+"/internal/v1/workbench/list", nil)
		if err != nil {
			os.Exit(2)
		}
		tok := os.Getenv("ELLO_RUN_TOKEN")
		if tok == "" {
			tok = os.Getenv("ELLO_INTERNAL_TOKEN")
		}
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		for _, kv := range [][2]string{
			{"X-Ello-Run-Id", os.Getenv("ELLO_RUN_ID")},
			{"X-Ello-Bot-Id", os.Getenv("ELLO_BOT_ID")},
			{"X-Ello-Session-Id", os.Getenv("ELLO_SESSION_ID")},
		} {
			if kv[1] != "" {
				req.Header.Set(kv[0], kv[1])
			}
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			fmt.Fprintf(os.Stderr, "fetch: %v\n", err)
			os.Exit(3)
		}
		defer resp.Body.Close()
		_, _ = io.Copy(os.Stdout, resp.Body)
		if resp.StatusCode != http.StatusOK {
			os.Exit(4)
		}
		return
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintf(os.Stderr, "listen: %v\n", err)
		os.Exit(2)
	}
	defer ln.Close()
	fmt.Printf("LIVE_LISTEN_PORT=%d\n", ln.Addr().(*net.TCPAddr).Port)
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		_ = c.Close()
	}
}
`
	if err := os.WriteFile(srcPath, []byte(src), 0o600); err != nil {
		t.Fatalf("write tcp helper source: %v", err)
	}
	cmd := exec.Command("go", "build", "-o", binPath, srcPath)
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build tcp listen helper failed: %v\n%s", err, string(out))
	}
	return binPath
}

// TestL1Issue355BrowserHandoffCLIAndWorkbenchLeases boots a real compiled
// ello-server + ello CLI in an isolated temporary ELLO_HOME (zero host writes,
// zero host browser popups, exact PID teardown) and verifies:
//  1. Real headless Chromium screenshot --out across random-noise canvas pages:
//     compact metadata, valid PNG on disk, zero payment_checkout false positives.
//  2. handoff-resume without active handoff returns 409 NO_ACTIVE_HANDOFF with
//     non-zero CLI exit code and preserves control_epoch unchanged.
//  3. eval JS exception returns non-zero CLI exit code, top-level ok=false,
//     real JS ReferenceError detail, and populated effects.console_errors.
//  4. Download navigation populates effects.downloads with initiated_by_bot_name
//     without polluting tab.url; genuine payment page triggers handoff with full
//     attribution and resumable control_epoch transition.
//  5. Real PTY one-shot command auto-reconciles its lease on exit (0 zombie
//     leases in space list) and real listening PTY server reports snake_case
//     SpaceCleanupReport with real released_ports.
func TestL1Issue355BrowserHandoffCLIAndWorkbenchLeases(t *testing.T) {
	ctx := t.Context()

	// Local loopback site with random-noise canvas, attachment download, and checkout page.
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/canvas-noise":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, `<!doctype html><html><head><title>Random Noise Canvas</title></head><body>
<canvas id="c" width="320" height="240"></canvas>
<button id="alert-btn" onclick="alert('hi-alert-355')">Alert</button>
<script>
  const ctx = document.getElementById('c').getContext('2d');
  const img = ctx.createImageData(320, 240);
  let seed = 1337;
  for (let i = 0; i < img.data.length; i += 4) {
    seed = (seed * 1103515245 + 12345) & 0x7fffffff;
    img.data[i] = (seed >> 16) & 255;
    img.data[i+1] = (seed >> 8) & 255;
    img.data[i+2] = seed & 255;
    img.data[i+3] = 255;
  }
  ctx.putImageData(img, 0, 0);
  console.error("live-console-err-355");
</script>
</body></html>`)
		case "/download/report.csv":
			w.Header().Set("Content-Type", "text/csv")
			w.Header().Set("Content-Disposition", `attachment; filename="report.csv"`)
			_, _ = io.WriteString(w, "col1,col2\n1,2\n")
		case "/checkout":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, `<!doctype html><html><head><title>Checkout Payment</title></head><body>
<h1>Order Checkout</h1>
<p>Enter your credit card number and card CVV security code to place order.</p>
</body></html>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer site.Close()

	chromeBin := findLocalHeadlessChromeForL1()
	hasChrome := chromeBin != ""
	helperDir := t.TempDir()
	listenerBin := buildTinyTCPListenerBinary(t, helperDir)
	shotDir := filepath.Join(helperDir, "shots")
	if err := os.MkdirAll(shotDir, 0o700); err != nil {
		t.Fatalf("mkdir shotDir: %v", err)
	}

	var (
		mu              sync.Mutex
		turn            int
		tabID           string
		gotoCanvasOut   string
		shotOuts        [3]string
		resumeIdleOut   string
		evalErrOut      string
		alertClickOut   string
		alertDismissOut string
		postAlertEval   string
		downloadOut     string
		checkoutOut     string
		blockedOut      string
		resumeOKOut     string
		oneShotRunOut   string
		listAfterOSOut  string
		tcpRunOut       string
		tcpLeaseID      string
		tcpPort         int
		listLiveOut     string
		cleanupOut      string
		doneCh          = make(chan struct{})
		doneOnce        sync.Once
	)

	toolCallSSE := func(id, callID, cmd string) []byte {
		args, _ := json.Marshal(map[string]any{"command": cmd, "timeout": 60})
		b, _ := json.Marshal(map[string]any{
			"id": id, "object": "chat.completion.chunk", "created": 1, "model": "local/live-355-check",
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
			"id": id, "object": "chat.completion.chunk", "created": 1, "model": "local/live-355-check",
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
	captureExitCmd := func(cmd string) string {
		if runtime.GOOS == "windows" {
			return fmt.Sprintf(`%s; Write-Output ("EXIT_CODE=" + $LASTEXITCODE)`, cmd)
		}
		return fmt.Sprintf(`%s; rc=$?; echo "EXIT_CODE=$rc"`, cmd)
	}
	psQuote := func(s string) string {
		return "'" + strings.ReplaceAll(s, "'", "''") + "'"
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

		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		writeChunk := func(chunk []byte) {
			_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", chunk)
			if flusher != nil {
				flusher.Flush()
			}
		}

		mu.Lock()
		turn++
		curTurn := turn
		if out := extractToolOutput(reqPayload.Messages, "c_open"); out != "" && tabID == "" {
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
		if out := extractToolOutput(reqPayload.Messages, "c_goto_canvas"); out != "" {
			gotoCanvasOut = out
		}
		for i := 0; i < 3; i++ {
			if out := extractToolOutput(reqPayload.Messages, fmt.Sprintf("c_shot_%d", i)); out != "" {
				shotOuts[i] = out
			}
		}
		if out := extractToolOutput(reqPayload.Messages, "c_resume_idle"); out != "" {
			resumeIdleOut = out
		}
		if out := extractToolOutput(reqPayload.Messages, "c_eval_err"); out != "" {
			evalErrOut = out
		}
		if out := extractToolOutput(reqPayload.Messages, "c_alert_click"); out != "" {
			alertClickOut = out
		}
		if out := extractToolOutput(reqPayload.Messages, "c_alert_dismiss"); out != "" {
			alertDismissOut = out
		}
		if out := extractToolOutput(reqPayload.Messages, "c_post_alert"); out != "" {
			postAlertEval = out
		}
		if out := extractToolOutput(reqPayload.Messages, "c_dl"); out != "" {
			downloadOut = out
		}
		if out := extractToolOutput(reqPayload.Messages, "c_checkout"); out != "" {
			checkoutOut = out
		}
		if out := extractToolOutput(reqPayload.Messages, "c_blocked"); out != "" {
			blockedOut = out
		}
		if out := extractToolOutput(reqPayload.Messages, "c_resume_ok"); out != "" {
			resumeOKOut = out
		}
		if out := extractToolOutput(reqPayload.Messages, "c_os_run"); out != "" {
			oneShotRunOut = out
		}
		if out := extractToolOutput(reqPayload.Messages, "c_os_list"); out != "" {
			listAfterOSOut = out
		}
		if out := extractToolOutput(reqPayload.Messages, "c_tcp_run"); out != "" && tcpLeaseID == "" {
			tcpRunOut = out
			var tr struct {
				LeaseID        string `json:"lease_id"`
				MatchedPattern string `json:"matched_pattern"`
			}
			if idx := strings.Index(out, "{"); idx >= 0 {
				_ = json.NewDecoder(strings.NewReader(out[idx:])).Decode(&tr)
				tcpLeaseID = tr.LeaseID
				if strings.HasPrefix(tr.MatchedPattern, "LIVE_LISTEN_PORT=") {
					if p, pErr := strconv.Atoi(strings.TrimPrefix(tr.MatchedPattern, "LIVE_LISTEN_PORT=")); pErr == nil {
						tcpPort = p
					}
				}
			}
		}
		if out := extractToolOutput(reqPayload.Messages, "c_tcp_list"); out != "" {
			listLiveOut = out
		}
		if out := extractToolOutput(reqPayload.Messages, "c_tcp_clean"); out != "" {
			cleanupOut = out
		}
		tid := tabID
		lid := tcpLeaseID
		mu.Unlock()

		// Step sequence: if Chrome is available run full browser + workbench checks;
		// otherwise run workbench checks cleanly.
		if !hasChrome {
			curTurn += 14
		}

		switch curTurn {
		case 1:
			writeChunk(toolCallSSE("i-1", "c_open", fmt.Sprintf(`ello browser open %s/canvas-noise --json`, site.URL)))
		case 2:
			writeChunk(toolCallSSE("i-2", "c_goto_canvas",
				fmt.Sprintf(`ello browser action --tab-id %s --action goto --url "%s/canvas-noise" --timeout-ms 30000 --json`, tid, site.URL)))
		case 3, 4, 5:
			idx := curTurn - 3
			outFile := filepath.Join(shotDir, fmt.Sprintf("shot-%d.png", idx))
			outArg := fmt.Sprintf("%q", outFile)
			if runtime.GOOS == "windows" {
				outArg = psQuote(outFile)
			}
			writeChunk(toolCallSSE(fmt.Sprintf("i-%d", curTurn), fmt.Sprintf("c_shot_%d", idx),
				fmt.Sprintf(`ello browser action --tab-id %s --action screenshot --out %s --json`, tid, outArg)))
		case 6:
			writeChunk(toolCallSSE("i-6", "c_resume_idle", captureExitCmd(
				fmt.Sprintf(`ello browser handoff-resume --tab-id %s --action completed --json`, tid))))
		case 7:
			writeChunk(toolCallSSE("i-7", "c_eval_err", captureExitCmd(
				fmt.Sprintf(`ello browser action --tab-id %s --action eval --value "console.error('eval-console-err-355'); nonExistentFn355()" --json`, tid))))
		case 8:
			writeChunk(toolCallSSE("i-8", "c_alert_click",
				fmt.Sprintf(`ello browser action --tab-id %s --action click --selector "#alert-btn" --timeout-ms 10000 --json`, tid)))
		case 9:
			writeChunk(toolCallSSE("i-9", "c_alert_dismiss",
				fmt.Sprintf(`ello browser action --tab-id %s --action dialog --value dismiss --timeout-ms 10000 --json`, tid)))
		case 10:
			writeChunk(toolCallSSE("i-10", "c_post_alert",
				fmt.Sprintf(`ello browser action --tab-id %s --action eval --value "1+1" --timeout-ms 10000 --json`, tid)))
		case 11:
			writeChunk(toolCallSSE("i-11", "c_dl",
				fmt.Sprintf(`ello browser action --tab-id %s --action goto --url "%s/download/report.csv" --json`, tid, site.URL)))
		case 12:
			writeChunk(toolCallSSE("i-12", "c_checkout", captureExitCmd(
				fmt.Sprintf(`ello browser action --tab-id %s --action goto --url "%s/checkout" --json`, tid, site.URL))))
		case 13:
			writeChunk(toolCallSSE("i-13", "c_blocked", captureExitCmd(
				fmt.Sprintf(`ello browser action --tab-id %s --action eval --value "1+1" --json`, tid))))
		case 14:
			writeChunk(toolCallSSE("i-14", "c_resume_ok",
				fmt.Sprintf(`ello browser handoff-resume --tab-id %s --action completed --json`, tid)))
		case 15:
			if runtime.GOOS == "windows" {
				writeChunk(toolCallSSE("i-15", "c_os_run",
					`ello space terminal run --name oneshot-l1 --cmd "Write-Output 'ONESHOT_L1_OK'" --wait-pattern ONESHOT_L1_OK --lease session --json`))
			} else {
				writeChunk(toolCallSSE("i-15", "c_os_run",
					fmt.Sprintf(`ello space terminal run --name oneshot-l1 --cmd %q --wait-pattern ONESHOT_L1_OK --lease session --json`, `printf 'ONESHOT_L1_OK\n'`)))
			}
		case 16:
			sleepThenList := `sleep 0.3 && ello space list --json && printf '\n---ALL---\n' && ello space list --all --json`
			if runtime.GOOS == "windows" {
				sleepThenList = `Start-Sleep -Milliseconds 400; ello space list --json; Write-Output '---ALL---'; ello space list --all --json`
			}
			writeChunk(toolCallSSE("i-16", "c_os_list", sleepThenList))
		case 17:
			if runtime.GOOS == "windows" {
				// Inner PTY runs PowerShell: invoke compiled helper via '&' call operator.
				inner := fmt.Sprintf(`& %s`, psQuote(listenerBin))
				writeChunk(toolCallSSE("i-17", "c_tcp_run",
					fmt.Sprintf(`ello space terminal run --name tcp-l1 --cmd "%s" --wait-pattern "LIVE_LISTEN_PORT=[0-9]+" --lease session --json`, inner)))
			} else {
				writeChunk(toolCallSSE("i-17", "c_tcp_run",
					fmt.Sprintf(`ello space terminal run --name tcp-l1 --cmd %q --wait-pattern "LIVE_LISTEN_PORT=[0-9]+" --lease session --json`, listenerBin)))
			}
		case 18:
			fetchCmd := fmt.Sprintf(`%q -fetch-list`, listenerBin)
			if runtime.GOOS == "windows" {
				fetchCmd = fmt.Sprintf(`& %s -fetch-list`, psQuote(listenerBin))
			}
			writeChunk(toolCallSSE("i-18", "c_tcp_list", fetchCmd))
		case 19:
			writeChunk(toolCallSSE("i-19", "c_tcp_clean", fmt.Sprintf(`ello space cleanup --lease-id %s --json`, lid)))
		default:
			doneOnce.Do(func() { close(doneCh) })
			writeChunk(stopSSE("i-done", "issue-355-l1-complete"))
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
  "default": "local/live-355-check",
  "base_url": %q,
  "api_key": "sk-local-live-355-key-123456",
  "models": [
    {"id": "local/live-355-check", "name": "Local Live 355 Check", "context": 128000, "output": 4096, "images": false, "efforts": []}
  ]
}`, llmServer.URL+"/v1")
	if err := os.WriteFile(filepath.Join(elloHome, "models.json"), []byte(modelsJSON), 0o600); err != nil {
		t.Fatalf("write models.json: %v", err)
	}

	srv := startLiveServer(t, liveServerOpts{
		HomeDir:  homeDir,
		ElloHome: elloHome,
		ExtraEnv: buildL1HeadlessBrowserExtraEnv(t, homeDir, chromeBin),
	})

	// Seed a global browser profile so headless browser open auto-resolves cleanly.
	profResp, profBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/browser/profiles", srv.APIToken, map[string]any{
		"name":       "HeadlessL1Profile",
		"scope_kind": "global",
	})
	if profResp.StatusCode != http.StatusCreated {
		t.Fatalf("create browser profile = %d (%s)", profResp.StatusCode, string(profBody))
	}

	botResp, botBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/bots", srv.APIToken, map[string]any{
		"name":                    "Issue355LiveBot",
		"role":                    "Issue 355 L1 Verifier",
		"default_harness_id":      "native",
		"default_model":           "local/live-355-check",
		"default_permission_mode": "full_access",
	})
	if botResp.StatusCode != http.StatusCreated {
		t.Fatalf("create Issue355LiveBot = %d (%s)", botResp.StatusCode, string(botBody))
	}
	var createdBot struct {
		ID            string  `json:"id"`
		HomeSessionID *string `json:"home_session_id"`
	}
	if err := json.Unmarshal(botBody, &createdBot); err != nil || createdBot.HomeSessionID == nil {
		t.Fatalf("decode bot: %v (%s)", err, string(botBody))
	}

	msgResp, msgBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/sessions/"+*createdBot.HomeSessionID+"/messages", srv.APIToken, map[string]any{
		"parts": []map[string]any{{"type": "text", "text": "RUN_ISSUE_355_L1"}},
	})
	if msgResp.StatusCode != http.StatusAccepted {
		t.Fatalf("start Issue 355 L1 run = %d (%s)", msgResp.StatusCode, string(msgBody))
	}

	select {
	case <-doneCh:
	case <-time.After(150 * time.Second):
		t.Fatalf("timed out waiting for Issue 355 L1 verification\nlogs:\n%s", srv.CombinedLogs())
	}

	mu.Lock()
	gotTabID := tabID
	gotGotoCanvas := gotoCanvasOut
	gotShots := shotOuts
	gotResumeIdle := resumeIdleOut
	gotEvalErr := evalErrOut
	gotAlertClick := alertClickOut
	gotAlertDismiss := alertDismissOut
	gotPostAlert := postAlertEval
	gotDownload := downloadOut
	gotCheckout := checkoutOut
	gotBlocked := blockedOut
	gotResumeOK := resumeOKOut
	gotOSRun := oneShotRunOut
	gotListAfterOS := listAfterOSOut
	gotTCPRun := tcpRunOut
	gotTCPPort := tcpPort
	gotListLive := listLiveOut
	gotCleanup := cleanupOut
	mu.Unlock()

	if hasChrome {
		// 0. Initial goto /canvas-noise captured console.error emitted by page load.
		if !strings.Contains(gotGotoCanvas, "live-console-err-355") {
			t.Fatalf("expected page-load console.error in goto /canvas-noise response:\n%s", gotGotoCanvas)
		}

		// 1. Three consecutive random-noise canvas screenshots: compact JSON, valid PNG, 0 base64, 0 false handoff.
		for i, rawShot := range gotShots {
			if strings.Contains(rawShot, "base64,") {
				t.Fatalf("screenshot[%d] leaked base64 to stdout: %s", i, rawShot)
			}
			idx := strings.Index(rawShot, "{")
			if idx < 0 {
				t.Fatalf("screenshot[%d] missing JSON output: %q", i, rawShot)
			}
			var meta struct {
				OK        bool   `json:"ok"`
				SavedPath string `json:"saved_path"`
				Bytes     int    `json:"bytes"`
			}
			if err := json.NewDecoder(strings.NewReader(rawShot[idx:])).Decode(&meta); err != nil || !meta.OK || meta.Bytes < 64 {
				t.Fatalf("screenshot[%d] unexpected compact metadata: %+v (err=%v raw=%q)", i, meta, err, rawShot)
			}
			pngBytes, err := os.ReadFile(meta.SavedPath)
			if err != nil || len(pngBytes) != meta.Bytes || !bytes.HasPrefix(pngBytes, []byte{0x89, 0x50, 0x4e, 0x47}) {
				t.Fatalf("screenshot[%d] invalid PNG file %q (len=%d err=%v)", i, meta.SavedPath, len(pngBytes), err)
			}
		}

		// 2. handoff-resume without active handoff returned 409 NO_ACTIVE_HANDOFF & non-zero exit code.
		if !strings.Contains(gotResumeIdle, "NO_ACTIVE_HANDOFF") || strings.Contains(gotResumeIdle, "EXIT_CODE=0") {
			t.Fatalf("handoff-resume while idle expected non-zero exit + NO_ACTIVE_HANDOFF, got:\n%s", gotResumeIdle)
		}

		// 3. eval JS exception returned non-zero exit code, top-level ok=false, real JS error detail, and console_errors.
		if strings.Contains(gotEvalErr, "EXIT_CODE=0") {
			t.Fatalf("failed eval action must exit non-zero, got:\n%s", gotEvalErr)
		}
		var evalEnv struct {
			OK        bool   `json:"ok"`
			ErrorCode string `json:"error_code"`
			Message   string `json:"message"`
			Data      struct {
				OK      bool `json:"ok"`
				Effects struct {
					ConsoleErrors []string `json:"console_errors"`
				} `json:"effects"`
			} `json:"data"`
		}
		if idx := strings.Index(gotEvalErr, "{"); idx < 0 || json.NewDecoder(strings.NewReader(gotEvalErr[idx:])).Decode(&evalEnv) != nil {
			t.Fatalf("decode failed eval JSON: %q", gotEvalErr)
		}
		if evalEnv.OK || evalEnv.Data.OK || !strings.Contains(evalEnv.Message, "nonExistentFn355") {
			t.Fatalf("expected real JS ReferenceError in top-level ok=false envelope, got %+v\nraw:\n%s", evalEnv, gotEvalErr)
		}
		if len(evalEnv.Data.Effects.ConsoleErrors) == 0 {
			t.Fatalf("expected non-empty effects.console_errors, got %+v", evalEnv)
		}

		// 3b. Clicking an alert() button must short-circuit with effects.dialogs without
		//     deadlocking, action=dialog dismiss must immediately unblock the page, and
		//     a follow-up eval must succeed cleanly.
		if !strings.Contains(gotAlertClick, "hi-alert-355") || (!strings.Contains(gotAlertClick, `"ok": true`) && !strings.Contains(gotAlertClick, `"ok":true`)) {
			t.Fatalf("alert() click must succeed immediately with effects.dialogs, got:\n%s", gotAlertClick)
		}
		if !strings.Contains(gotAlertDismiss, "Handled dialog: dismiss") || (!strings.Contains(gotAlertDismiss, `"ok": true`) && !strings.Contains(gotAlertDismiss, `"ok":true`)) {
			t.Fatalf("action=dialog dismiss must immediately unblock page, got:\n%s", gotAlertDismiss)
		}
		if !strings.Contains(gotPostAlert, `"output": "2"`) && !strings.Contains(gotPostAlert, `"output":"2"`) {
			t.Fatalf("post-dialog eval 1+1 failed to return 2:\n%s", gotPostAlert)
		}

		// 4. Download goto did NOT pollute tab.url and captured download attribution with initiated_by_bot_name.
		var dlEnv struct {
			OK   bool `json:"ok"`
			Data struct {
				OK      bool `json:"ok"`
				Effects struct {
					URL       string `json:"url"`
					Downloads []struct {
						Filename           string `json:"filename"`
						InitiatedByBotName string `json:"initiated_by_bot_name"`
					} `json:"downloads"`
				} `json:"effects"`
			} `json:"data"`
		}
		if idx := strings.Index(gotDownload, "{"); idx < 0 || json.NewDecoder(strings.NewReader(gotDownload[idx:])).Decode(&dlEnv) != nil {
			t.Fatalf("decode download goto JSON: %q", gotDownload)
		}
		if !dlEnv.OK || !dlEnv.Data.OK || len(dlEnv.Data.Effects.Downloads) == 0 ||
			dlEnv.Data.Effects.Downloads[0].Filename != "report.csv" ||
			dlEnv.Data.Effects.Downloads[0].InitiatedByBotName != "Issue355LiveBot" {
			t.Fatalf("expected structured download attribution (report.csv + Issue355LiveBot), got %+v\nraw:\n%s", dlEnv, gotDownload)
		}
		if strings.Contains(dlEnv.Data.Effects.URL, "/download/report.csv") {
			t.Fatalf("download navigation polluted tab URL: got %q", dlEnv.Data.Effects.URL)
		}
		// 5. Genuine /checkout triggered payment_checkout handoff with full attribution,
		//    follow-up action returned BROWSER_HANDOFF_ACTIVE, and handoff-resume succeeded.
		if !strings.Contains(gotCheckout, "payment_checkout") || !strings.Contains(gotCheckout, "命中支付确认规则") || !strings.Contains(gotCheckout, "Issue355LiveBot") {
			t.Fatalf("expected payment_checkout handoff with attribution, got:\n%s", gotCheckout)
		}
		if !strings.Contains(gotBlocked, "BROWSER_HANDOFF_ACTIVE") || !strings.Contains(gotBlocked, "命中支付确认规则") || strings.Contains(gotBlocked, "EXIT_CODE=0") {
			t.Fatalf("expected blocked action BROWSER_HANDOFF_ACTIVE with attribution and non-zero exit, got:\n%s", gotBlocked)
		}
		if !strings.Contains(gotResumeOK, `"ok": true`) && !strings.Contains(gotResumeOK, `"ok":true`) {
			t.Fatalf("expected handoff-resume after checkout to succeed, got:\n%s", gotResumeOK)
		}
		// Verify final tab control_epoch == 2 (0 -> 1 on checkout handoff -> 2 on resume; NOT incremented by rejected idle resume).
		tabResp, tabBody := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/browser/tabs/"+gotTabID, srv.APIToken, nil)
		if tabResp.StatusCode != http.StatusOK {
			t.Fatalf("GET tab %s = %d (%s)", gotTabID, tabResp.StatusCode, string(tabBody))
		}
		var finalTab struct {
			ControlEpoch  int64 `json:"control_epoch"`
			HandoffActive bool  `json:"handoff_active"`
		}
		if err := json.Unmarshal(tabBody, &finalTab); err != nil || finalTab.ControlEpoch != 2 || finalTab.HandoffActive {
			t.Fatalf("expected final control_epoch=2 handoff_active=false, got %+v (%s)", finalTab, string(tabBody))
		}
	}

	// 6. Workbench one-shot PTY auto-reconciled its lease (0 active leases; default
	//    space list hides the exited terminal with exited_hidden_count >= 1, while
	//    space list --all exposes the exited terminal metadata with exit_code=0).
	if !strings.Contains(gotOSRun, "oneshot-l1") {
		t.Fatalf("unexpected oneshot terminal run output:\n%s", gotOSRun)
	}
	type spaceListPayload struct {
		OK                bool  `json:"ok"`
		Leases            []any `json:"leases"`
		ExitedHiddenCount int   `json:"exited_hidden_count"`
		Terminals         []struct {
			TerminalID string `json:"terminal_id"`
			Name       string `json:"name"`
			Cmd        string `json:"cmd"`
			Alive      bool   `json:"alive"`
			ExitCode   *int   `json:"exit_code"`
			StartedAt  string `json:"started_at"`
		} `json:"terminals"`
	}
	osListParts := strings.SplitN(gotListAfterOS, "---ALL---", 2)
	if len(osListParts) != 2 {
		t.Fatalf("expected default and --all space list outputs separated by ---ALL---, got:\n%s", gotListAfterOS)
	}
	var listOSDefault spaceListPayload
	if idx := strings.Index(osListParts[0], "{"); idx < 0 || json.NewDecoder(strings.NewReader(osListParts[0][idx:])).Decode(&listOSDefault) != nil {
		t.Fatalf("decode default space list after oneshot: %q", osListParts[0])
	}
	if !listOSDefault.OK || len(listOSDefault.Leases) != 0 || len(listOSDefault.Terminals) != 0 || listOSDefault.ExitedHiddenCount < 1 {
		t.Fatalf("expected 0 zombie leases and hidden exited terminal in default space list, got %+v\nraw:\n%s", listOSDefault, osListParts[0])
	}
	var listOSAll spaceListPayload
	if idx := strings.Index(osListParts[1], "{"); idx < 0 || json.NewDecoder(strings.NewReader(osListParts[1][idx:])).Decode(&listOSAll) != nil {
		t.Fatalf("decode space list --all after oneshot: %q", osListParts[1])
	}
	if !listOSAll.OK || len(listOSAll.Leases) != 0 || len(listOSAll.Terminals) == 0 || listOSAll.Terminals[0].Alive || listOSAll.Terminals[0].ExitCode == nil || *listOSAll.Terminals[0].ExitCode != 0 {
		t.Fatalf("expected 0 zombie leases and exited terminal metadata in space list --all after oneshot, got %+v\nraw:\n%s", listOSAll, osListParts[1])
	}

	// 7. Real TCP listening PTY server -> space list alive + space cleanup snake_case report with real released_ports.
	if gotTCPPort <= 0 {
		t.Fatalf("failed to capture real TCP listening port from space terminal run:\n%s", gotTCPRun)
	}
	if !strings.Contains(gotListLive, `"alive": true`) && !strings.Contains(gotListLive, `"alive":true`) {
		t.Fatalf("expected live terminal in space list, got:\n%s", gotListLive)
	}
	var cleanResp struct {
		OK     bool `json:"ok"`
		Report struct {
			CleanedLeases       []string `json:"cleaned_leases"`
			TerminatedTerminals []string `json:"terminated_terminals"`
			ClosedTabs          int      `json:"closed_tabs"`
			ReleasedPorts       []int    `json:"released_ports"`
			Errors              []string `json:"errors"`
		} `json:"report"`
	}
	if idx := strings.Index(gotCleanup, "{"); idx < 0 || json.NewDecoder(strings.NewReader(gotCleanup[idx:])).Decode(&cleanResp) != nil {
		t.Fatalf("decode space cleanup JSON: %q", gotCleanup)
	}
	if !cleanResp.OK || len(cleanResp.Report.CleanedLeases) != 1 || len(cleanResp.Report.TerminatedTerminals) != 1 || !slices.Contains(cleanResp.Report.ReleasedPorts, gotTCPPort) {
		t.Fatalf("expected snake_case SpaceCleanupReport with real released port %d, got %+v\nraw:\n%s", gotTCPPort, cleanResp, gotCleanup)
	}
	if strings.Contains(gotCleanup, `"LeaseIDs"`) || strings.Contains(gotCleanup, `"ReleasedPorts"`) {
		t.Fatalf("SpaceCleanupReport leaked PascalCase keys:\n%s", gotCleanup)
	}
	// Verify the TCP port is truly closed after cleanup.
	if conn, dialErr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", gotTCPPort), 250*time.Millisecond); dialErr == nil {
		_ = conn.Close()
		t.Fatalf("TCP port %d remained open after space cleanup", gotTCPPort)
	}

	t.Logf("L1 Issue #355 passed: server_pid=%d has_chrome=%v tab_id=%s tcp_port=%d released_ports=%v", srv.PID, hasChrome, gotTabID, gotTCPPort, cleanResp.Report.ReleasedPorts)
}

// TestL1BrowserOpenInitialNavHostActionAndActivityDedup boots a real compiled
// ello-server + ello CLI in an isolated ELLO_HOME (zero host writes, exact PID
// cleanup) and verifies:
//  1. `ello browser open --url <canvas>` followed directly by
//     `ello browser action --action screenshot --out <png>` and `snapshot`
//     (WITHOUT calling `goto`) renders the real page in headless Chrome (never
//     staying on about:blank) and keeps the real URL/title in GET /v1/browser/tabs.
//  2. Public host API POST /v1/browser/tabs/:id/action (`goto` / `snapshot`)
//     and POST /v1/browser/tabs/:id/batch without bot_id succeed with 200 OK
//     (never returning 404 Bot "bot_system" was not found).
//  3. Consecutive same-status `ello ask --item <id>` calls on a work item
//     already in `needs_you` emit only a single `item_updated` (`needs_you`)
//     `session.activity` record in the session journal.
func TestL1BrowserOpenInitialNavHostActionAndActivityDedup(t *testing.T) {
	ctx := t.Context()

	chromeBin := findLocalHeadlessChromeForL1()
	hasChrome := chromeBin != ""

	canvasSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path == "/host-target" {
			_, _ = io.WriteString(w, `<!doctype html><html><head><title>Host API Target</title></head><body><button id="host-ok">Host Action Ready</button></body></html>`)
			return
		}
		_, _ = io.WriteString(w, `<!doctype html><html><head><title>Canvas Safe L1</title><style>html,body{margin:0;background:#c62828;}</style></head><body>
<canvas id="c" width="320" height="200" style="display:block;width:320px;height:200px;"></canvas>
<button id="canvas-btn">Canvas Rendered Button</button>
<script>
const ctx = document.getElementById('c').getContext('2d');
ctx.fillStyle = '#c62828';
ctx.fillRect(0, 0, 320, 200);
ctx.fillStyle = '#2e7d32';
ctx.fillRect(40, 40, 240, 120);
</script>
</body></html>`)
	}))
	defer canvasSrv.Close()

	var (
		mu           sync.Mutex
		runTurn      int
		askItem      string
		openedTabID  string
		shotFilePath = filepath.Join(t.TempDir(), "canvas-cli-direct.png")
		cliShotOut   string
		cliSnapOut   string
		runDone      = make(chan struct{})
		doneOnce     sync.Once
		canvasURL    = canvasSrv.URL + "/canvas-safe.html"
	)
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
	toolCallSSE := func(id, callID, cmd string) []byte {
		args, _ := json.Marshal(map[string]any{"command": cmd, "timeout": 45})
		b, _ := json.Marshal(map[string]any{
			"id":      id,
			"object":  "chat.completion.chunk",
			"created": 1,
			"model":   "local/live-browser-open-nav",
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
			"model":   "local/live-browser-open-nav",
			"choices": []map[string]any{{
				"index":         0,
				"delta":         map[string]any{"role": "assistant", "content": text},
				"finish_reason": "stop",
			}},
		})
		return b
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

		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		writeChunk := func(chunk []byte) {
			_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", chunk)
			if flusher != nil {
				flusher.Flush()
			}
		}

		mu.Lock()
		if out := extractToolOutput(reqPayload.Messages, "call_open_canvas"); out != "" && openedTabID == "" {
			var openEnv struct {
				Data struct {
					BrowserTabID string `json:"browser_tab_id"`
				} `json:"data"`
			}
			if idx := strings.Index(out, "{"); idx >= 0 && json.NewDecoder(strings.NewReader(out[idx:])).Decode(&openEnv) == nil {
				openedTabID = openEnv.Data.BrowserTabID
			}
		}
		if out := extractToolOutput(reqPayload.Messages, "call_direct_shot"); out != "" {
			cliShotOut = out
		}
		if out := extractToolOutput(reqPayload.Messages, "call_direct_snap"); out != "" {
			cliSnapOut = out
		}
		runTurn++
		turn := runTurn
		itemID := askItem
		tabID := openedTabID
		mu.Unlock()

		if hasChrome {
			switch turn {
			case 1:
				writeChunk(toolCallSSE("br-open", "call_open_canvas", fmt.Sprintf(`ello browser open --url %q --json`, canvasURL)))
				return
			case 2:
				// Directly screenshot WITHOUT calling goto first.
				writeChunk(toolCallSSE("br-shot", "call_direct_shot", fmt.Sprintf(`ello browser action --tab-id %s --action screenshot --out %q --json`, tabID, shotFilePath)))
				return
			case 3:
				writeChunk(toolCallSSE("br-snap", "call_direct_snap", fmt.Sprintf(`ello browser action --tab-id %s --action snapshot --json`, tabID)))
				return
			}
			turn -= 3
		}

		switch turn {
		case 1:
			writeChunk(toolCallSSE("ask-1", "call_ask_1", fmt.Sprintf(`ello ask --item %s --question "Confirm deploy step 1?" --option "Proceed" --option "Hold" --json`, itemID)))
		case 2:
			writeChunk(toolCallSSE("ask-2", "call_ask_2", fmt.Sprintf(`ello ask --item %s --question "Confirm deploy step 2?" --option "Proceed" --option "Hold" --json`, itemID)))
		case 3:
			writeChunk(toolCallSSE("ask-3", "call_ask_3", fmt.Sprintf(`ello ask --item %s --question "Confirm deploy step 3?" --option "Proceed" --option "Hold" --json`, itemID)))
		default:
			doneOnce.Do(func() { close(runDone) })
			writeChunk(stopSSE("ask-4", "all-l1-checks-done"))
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
  "default": "local/live-browser-open-nav",
  "base_url": %q,
  "api_key": "sk-local-live-browser-open-nav-123456",
  "models": [
    {"id": "local/live-browser-open-nav", "name": "Local Live Browser Open Nav", "context": 128000, "output": 4096, "images": false, "efforts": []}
  ]
}`, llmServer.URL+"/v1")
	if err := os.WriteFile(filepath.Join(elloHome, "models.json"), []byte(modelsJSON), 0o600); err != nil {
		t.Fatalf("write models.json: %v", err)
	}

	srv := startLiveServer(t, liveServerOpts{
		HomeDir:  homeDir,
		ElloHome: elloHome,
		ExtraEnv: buildL1HeadlessBrowserExtraEnv(t, homeDir, chromeBin),
	})

	// 1. Create bot + work item and run scoped Agent CLI flow (browser open --url -> direct screenshot & snapshot + 3x repeated ello ask).
	botResp, botBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/bots", srv.APIToken, map[string]any{
		"name":                    "ActivityDedupBot",
		"role":                    "Browser & Activity Verifier",
		"default_harness_id":      "native",
		"default_model":           "local/live-browser-open-nav",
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
		"title":        "Repeated Ask Dedup Check",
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
		"parts": []map[string]any{{"type": "text", "text": "RUN_BROWSER_OPEN_AND_REPEATED_ASKS"}},
	})
	if msgResp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /messages = %d (%s)", msgResp.StatusCode, string(msgBody))
	}

	timer := time.NewTimer(90 * time.Second)
	defer timer.Stop()
	select {
	case <-runDone:
	case <-timer.C:
		t.Fatalf("timed out waiting for L1 CLI run\nserver logs:\n%s", srv.CombinedLogs())
	}

	// 2. Verify real Chrome direct screenshot + snapshot after `ello browser open --url` (NO goto) + public host API POST /action & /batch.
	if hasChrome {
		mu.Lock()
		gotTabID := openedTabID
		gotShotOut := cliShotOut
		gotSnapOut := cliSnapOut
		mu.Unlock()

		if gotTabID == "" {
			t.Fatalf("expected non-empty browser_tab_id from ello browser open --url")
		}
		if !strings.Contains(gotShotOut, `"ok": true`) && !strings.Contains(gotShotOut, `"ok":true`) {
			t.Fatalf("ello browser action screenshot failed: %s", gotShotOut)
		}
		pngBytes, err := os.ReadFile(shotFilePath)
		if err != nil {
			t.Fatalf("read screenshot file %s: %v", shotFilePath, err)
		}
		img, err := png.Decode(bytes.NewReader(pngBytes))
		if err != nil {
			t.Fatalf("decode screenshot PNG: %v", err)
		}
		r, g, b, _ := img.At(120, 100).RGBA()
		if g>>8 <= 90 || r>>8 >= 90 || b>>8 >= 90 {
			t.Fatalf("direct screenshot stayed blank/about:blank at (120,100), got rgb=(%d,%d,%d)", r>>8, g>>8, b>>8)
		}
		if !strings.Contains(gotSnapOut, "Canvas Rendered Button") {
			t.Fatalf("direct snapshot after open --url missed rendered button: %s", gotSnapOut)
		}

		// GET /v1/browser/tabs must keep real canvas URL & title (never revert to about:blank).
		tabsResp, tabsBody := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/browser/tabs", srv.APIToken, nil)
		if tabsResp.StatusCode != http.StatusOK || !strings.Contains(string(tabsBody), canvasURL) || !strings.Contains(string(tabsBody), "Canvas Safe L1") {
			t.Fatalf("GET /v1/browser/tabs regressed after screenshot/snapshot: status=%d body=%s", tabsResp.StatusCode, string(tabsBody))
		}

		// Public host API POST /v1/browser/tabs (without bot_id) -> direct screenshot, goto, snapshot, and batch must all return 200 OK (never 404 bot_system).
		hostTabResp, hostTabBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/browser/tabs", srv.APIToken, map[string]any{
			"profile_id": "default",
			"url":        canvasURL,
		})
		if hostTabResp.StatusCode != http.StatusCreated {
			t.Fatalf("POST /v1/browser/tabs = %d (%s), want 201", hostTabResp.StatusCode, string(hostTabBody))
		}
		var hostTab struct {
			BrowserTabID string `json:"browser_tab_id"`
		}
		if err := json.Unmarshal(hostTabBody, &hostTab); err != nil || hostTab.BrowserTabID == "" {
			t.Fatalf("decode host tab: %v (%s)", err, string(hostTabBody))
		}
		hostTargetURL := canvasSrv.URL + "/host-target"
		gotoResp, gotoBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/browser/tabs/"+hostTab.BrowserTabID+"/action", srv.APIToken, map[string]any{
			"action": "goto",
			"url":    hostTargetURL,
		})
		if gotoResp.StatusCode != http.StatusOK || !strings.Contains(string(gotoBody), `"ok":true`) {
			t.Fatalf("public POST /v1/browser/tabs/:id/action (goto) = %d (%s), want 200 ok", gotoResp.StatusCode, string(gotoBody))
		}
		snapResp, snapBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/browser/tabs/"+hostTab.BrowserTabID+"/action", srv.APIToken, map[string]any{
			"action": "snapshot",
		})
		if snapResp.StatusCode != http.StatusOK || !strings.Contains(string(snapBody), "Host Action Ready") {
			t.Fatalf("public POST /v1/browser/tabs/:id/action (snapshot) = %d (%s), want 200 with Host Action Ready", snapResp.StatusCode, string(snapBody))
		}
		batchResp, batchBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/browser/tabs/"+hostTab.BrowserTabID+"/batch", srv.APIToken, map[string]any{
			"steps": []map[string]any{
				{"action": "snapshot"},
			},
		})
		if batchResp.StatusCode != http.StatusOK || !strings.Contains(string(batchBody), `"completed_steps":1`) {
			t.Fatalf("public POST /v1/browser/tabs/:id/batch = %d (%s), want 200 completed_steps=1", batchResp.StatusCode, string(batchBody))
		}
	}

	// 3. Repeated `ello ask --item <id>` emits 3 distinct needs_you session.activity records
	//    and backfills each ask comment's source anchor onto its matching activity node.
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

	t.Logf("L1 browser open initial nav + host public action/batch + consecutive ask source anchors passed: server_pid=%d has_chrome=%v work_item=%s needs_you_activities=%d", srv.PID, hasChrome, createdWI.ID, needsYouActivities)
}

// buildL1HeadlessBrowserExtraEnv builds the isolated server ExtraEnv shared by
// headless Chromium/Edge L1 tests across macOS, Linux, and Windows. On Windows
// it pre-creates isolated AppData/{Local,Roaming} directories inside homeDir
// and preserves browser-discovery and Winsock/Crashpad system env vars stripped
// by minimalSystemEnv without reading or writing the host user's profile.
func buildL1HeadlessBrowserExtraEnv(t *testing.T, homeDir, chromeBin string) map[string]string {
	t.Helper()
	extraEnv := map[string]string{"ELLO_DISABLE_LIVE_HARNESS_PROBE": "1"}
	for _, envKey := range []string{"ELLO_HEADLESS_BROWSER_BIN", "ELLO_CHROME_BIN"} {
		if v := strings.TrimSpace(os.Getenv(envKey)); v != "" {
			extraEnv[envKey] = v
		}
	}
	if chromeBin != "" && extraEnv["ELLO_HEADLESS_BROWSER_BIN"] == "" {
		extraEnv["ELLO_HEADLESS_BROWSER_BIN"] = chromeBin
	}
	if runtime.GOOS == "windows" {
		localAppData := filepath.Join(homeDir, "AppData", "Local")
		roamingAppData := filepath.Join(homeDir, "AppData", "Roaming")
		if err := os.MkdirAll(localAppData, 0o700); err != nil {
			t.Fatalf("mkdir isolated AppData/Local: %v", err)
		}
		if err := os.MkdirAll(roamingAppData, 0o700); err != nil {
			t.Fatalf("mkdir isolated AppData/Roaming: %v", err)
		}
		for _, envKey := range []string{
			"ProgramFiles",
			"ProgramFiles(x86)",
			"CommonProgramFiles",
			"ProgramData",
			"CHROMEWEBDRIVER",
			"EDGEWEBDRIVER",
			"SystemRoot",
			"WINDIR",
			"TEMP",
			"TMP",
			"HOMEDRIVE",
			"HOMEPATH",
		} {
			if v := strings.TrimSpace(os.Getenv(envKey)); v != "" {
				extraEnv[envKey] = v
			}
		}
		extraEnv["USERPROFILE"] = homeDir
		extraEnv["LOCALAPPDATA"] = localAppData
		extraEnv["APPDATA"] = roamingAppData
	}
	return extraEnv
}

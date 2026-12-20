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

// TestL1OfferUsageHandoffDiscoveryAndForceStop boots real compiled `ello-server`
// and `ello` CLI binaries under an isolated ELLO_HOME and verifies end-to-end:
//  1. CLI `run/server.json` auto-discovery (without --base-url/ELLO_URL) and
//     default `http://127.0.0.1:18421` fallback when no discovery file exists.
//  2. Atomic server-side Bot Offer approval (`action: "accept"`, no
//     `created_bot_id`) with `--connector` propagation, connector ACL grant,
//     and automatic idle session wake-up.
//  3. Real `GET /v1/usage` `by_model` aggregation from executed runs.
//  4. Browser handoff resume (`POST /v1/browser/tabs/:id/handoff/resume`) with
//     `expected_control_epoch` 409 conflict rejection, 200 resume, and automatic
//     idle session wake-up.
//  5. Force-stop Home Chat reset (`force_stop: true`) immediately cancelling a
//     live in-flight run via domains.go's wired SetRunCanceller.
func TestL1OfferUsageHandoffDiscoveryAndForceStop(t *testing.T) {
	ctx := t.Context()

	var (
		mu               sync.Mutex
		offerCmdOut      string
		offerStatusOut   string
		handoffWakeSeen  bool
		offerTurnDone    = make(chan struct{})
		offerTurnOnce    sync.Once
		offerWakeDone    = make(chan struct{})
		offerWakeOnce    sync.Once
		handoffWakeDone  = make(chan struct{})
		handoffWakeOnce  sync.Once
		blockStarted     = make(chan struct{})
		blockStartOnce   sync.Once
		blockCancelled   = make(chan struct{})
		blockCancelOnce  sync.Once
		connectorIDForOp string
	)

	toolCallSSE := func(id, callID, cmd string) []byte {
		argsRaw, _ := json.Marshal(map[string]any{"command": cmd, "timeout": 30})
		raw, _ := json.Marshal(map[string]any{
			"id":      id,
			"object":  "chat.completion.chunk",
			"created": 1,
			"model":   "local/live-offer-usage-model",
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
							"arguments": string(argsRaw),
						},
					}},
				},
				"finish_reason": "tool_calls",
			}},
		})
		return raw
	}
	stopWithUsageSSE := func(id, text string, promptTok, completionTok, cachedTok int) []byte {
		raw, _ := json.Marshal(map[string]any{
			"id":      id,
			"object":  "chat.completion.chunk",
			"created": 1,
			"model":   "local/live-offer-usage-model",
			"choices": []map[string]any{{
				"index":         0,
				"delta":         map[string]any{"role": "assistant", "content": text},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{
				"prompt_tokens":     promptTok,
				"completion_tokens": completionTok,
				"prompt_tokens_details": map[string]any{
					"cached_tokens": cachedTok,
				},
			},
		})
		return raw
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

		var (
			latestUserText string
			toolOut        = make(map[string]string)
		)
		for _, m := range reqPayload.Messages {
			var txt string
			switch v := m.Content.(type) {
			case string:
				txt = v
			default:
				if raw, mErr := json.Marshal(v); mErr == nil {
					txt = string(raw)
				}
			}
			if m.Role == "user" {
				latestUserText = txt
			}
			if m.Role == "tool" && m.ToolCallID != "" {
				toolOut[m.ToolCallID] = txt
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
		case strings.Contains(latestUserText, "HOLD_STREAM_FOR_FORCE_STOP"):
			chunk, _ := json.Marshal(map[string]any{
				"id":      "cmpl-block",
				"object":  "chat.completion.chunk",
				"created": 1,
				"model":   "local/live-offer-usage-model",
				"choices": []map[string]any{{
					"index": 0,
					"delta": map[string]any{"role": "assistant", "content": "holding..."},
				}},
			})
			_, _ = fmt.Fprintf(w, "data: %s\n\n", chunk)
			if flusher != nil {
				flusher.Flush()
			}
			blockStartOnce.Do(func() { close(blockStarted) })
			<-r.Context().Done()
			blockCancelOnce.Do(func() { close(blockCancelled) })
			return

		case strings.Contains(latestUserText, "Browser Handoff Resumed"):
			mu.Lock()
			handoffWakeSeen = true
			mu.Unlock()
			writeChunk(stopWithUsageSSE("cmpl-handoff-wake", "browser-resumed-ok", 400, 120, 100))
			handoffWakeOnce.Do(func() { close(handoffWakeDone) })
			return

		case strings.Contains(latestUserText, "Bot Offer Accepted"):
			if out, ok := toolOut["call_offer_status"]; ok && out != "" {
				mu.Lock()
				offerStatusOut = out
				mu.Unlock()
				writeChunk(stopWithUsageSSE("cmpl-offer-wake-done", "offer-wake-verified", 600, 180, 200))
				offerWakeOnce.Do(func() { close(offerWakeDone) })
				return
			}
			// Extract offer_id from system receipt and run `ello bot offer status <offer_id> --json`.
			var offerID string
			for _, tok := range strings.Fields(latestUserText) {
				if strings.HasPrefix(tok, "offer_") {
					offerID = strings.TrimRight(tok, ".,):;")
					break
				}
			}
			cmd := fmt.Sprintf("ello bot offer status %s --json", offerID)
			writeChunk(toolCallSSE("cmpl-offer-status", "call_offer_status", cmd))
			return

		case strings.Contains(latestUserText, "CREATE_CONNECTOR_BOT_OFFER"):
			if out, ok := toolOut["call_create_offer"]; ok && out != "" {
				mu.Lock()
				offerCmdOut = out
				mu.Unlock()
				writeChunk(stopWithUsageSSE("cmpl-offer-done", "offer-proposed", 1000, 250, 300))
				offerTurnOnce.Do(func() { close(offerTurnDone) })
				return
			}
			mu.Lock()
			cid := connectorIDForOp
			mu.Unlock()
			var cmd string
			if runtime.GOOS == "windows" {
				cmd = fmt.Sprintf(`ello bot create --offer --name "AtomicLiveHelper" --role "Live Connector Worker" --connector "%s" --json; if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }`, cid)
			} else {
				cmd = fmt.Sprintf(`ello bot create --offer --name 'AtomicLiveHelper' --role 'Live Connector Worker' --connector '%s' --json`, cid)
			}
			writeChunk(toolCallSSE("cmpl-offer-create", "call_create_offer", cmd))
			return

		default:
			writeChunk(stopWithUsageSSE("cmpl-default", "ok", 200, 50, 0))
		}
	}))
	defer llmServer.Close()

	homeDir := t.TempDir()
	elloHome := filepath.Join(homeDir, "ello-home")
	if err := os.MkdirAll(elloHome, 0o700); err != nil {
		t.Fatalf("mkdir elloHome: %v", err)
	}
	modelsJSON := fmt.Sprintf(`{
  "default": "local/live-offer-usage-model",
  "base_url": %q,
  "api_key": "sk-live-offer-usage-key-123456",
  "models": [
    {"id": "local/live-offer-usage-model", "name": "Live Offer Usage Model", "context": 128000, "output": 4096, "images": false, "efforts": []}
  ]
}`, llmServer.URL+"/v1")
	if err := os.WriteFile(filepath.Join(elloHome, "models.json"), []byte(modelsJSON), 0o600); err != nil {
		t.Fatalf("write models.json: %v", err)
	}

	srv := startLiveServer(t, liveServerOpts{
		HomeDir:  homeDir,
		ElloHome: elloHome,
	})

	// 1. CLI auto-discovery via ELLO_HOME/run/server.json (no --base-url / ELLO_URL)
	//    and default 18421 fallback when run/server.json is absent.
	discEnv := isolatedEnvMap(srv.HomeDir, srv.ElloHome)
	cfgOut, cfgErr, err := runBinaryCmd(ctx, t, srv.Bins.CLI, srv.ElloHome, discEnv, "config", "check", "--ping", "--json")
	if err != nil {
		t.Fatalf("ello config check --ping via server.json failed: %v (stdout=%s stderr=%s)", err, cfgOut, cfgErr)
	}
	var cfgResp struct {
		OK              bool   `json:"ok"`
		BaseURL         string `json:"base_url"`
		ServerReachable bool   `json:"server_reachable"`
	}
	if uErr := json.Unmarshal([]byte(cfgOut), &cfgResp); uErr != nil || !cfgResp.OK || !cfgResp.ServerReachable || cfgResp.BaseURL != srv.BaseURL {
		t.Fatalf("expected CLI discovery to find %q, got err=%v out=%s", srv.BaseURL, uErr, cfgOut)
	}

	emptyHome := t.TempDir()
	fallbackEnv := isolatedEnvMap(emptyHome, filepath.Join(emptyHome, "no-server"))
	fbOut, fbErr, err := runBinaryCmd(ctx, t, srv.Bins.CLI, emptyHome, fallbackEnv, "config", "check", "--json")
	if err != nil {
		t.Fatalf("ello config check fallback failed: %v (stdout=%s stderr=%s)", err, fbOut, fbErr)
	}
	if !strings.Contains(fbOut, `"base_url": "http://127.0.0.1:18421"`) {
		t.Fatalf("expected default fallback http://127.0.0.1:18421, got %s", fbOut)
	}

	// 2. Create a Feishu connector and proposer Bot, then trigger real `ello bot create --offer --connector`.
	connResp, connBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/connectors", srv.APIToken, map[string]any{
		"kind":           "feishu",
		"name":           "Live Offer Feishu",
		"enabled":        false,
		"transport_mode": "websocket",
		"app_id":         "cli_live_offer_1",
		"app_secret":     "sec_live_offer_1",
	})
	if connResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/connectors = %d (%s)", connResp.StatusCode, string(connBody))
	}
	var createdConn struct {
		ID string `json:"id"`
	}
	if uErr := json.Unmarshal(connBody, &createdConn); uErr != nil || createdConn.ID == "" {
		t.Fatalf("decode connector: %v (%s)", uErr, string(connBody))
	}
	mu.Lock()
	connectorIDForOp = createdConn.ID
	mu.Unlock()

	botResp, botBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/bots", srv.APIToken, map[string]any{
		"name":                    "LiveOfferLeader",
		"role":                    "Live Coordinator",
		"default_harness_id":      "native",
		"default_model":           "local/live-offer-usage-model",
		"default_permission_mode": "full_access",
		"tools_config":            map[string]any{"terminal": true},
	})
	if botResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/bots = %d (%s)", botResp.StatusCode, string(botBody))
	}
	var leaderBot struct {
		ID            string  `json:"id"`
		HomeSessionID *string `json:"home_session_id"`
	}
	if uErr := json.Unmarshal(botBody, &leaderBot); uErr != nil || leaderBot.ID == "" || leaderBot.HomeSessionID == nil {
		t.Fatalf("decode leader bot: %v (%s)", uErr, string(botBody))
	}
	homeSID := *leaderBot.HomeSessionID

	msgResp, msgBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/sessions/"+homeSID+"/messages", srv.APIToken, map[string]any{
		"parts": []map[string]any{{"type": "text", "text": "CREATE_CONNECTOR_BOT_OFFER"}},
	})
	if msgResp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST messages = %d (%s)", msgResp.StatusCode, string(msgBody))
	}

	waitSignal := func(ch <-chan struct{}, label string) {
		t.Helper()
		timer := time.NewTimer(30 * time.Second)
		defer timer.Stop()
		select {
		case <-ch:
		case <-timer.C:
			t.Fatalf("timed out waiting for %s\nserver logs:\n%s", label, srv.CombinedLogs())
		}
	}
	waitSignal(offerTurnDone, "bot offer turn completion")

	// Wait briefly until session reports idle (active_run == nil) so atomic accept wakes the idle session.
	waitIdle := func(sid string) {
		t.Helper()
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			sr, sb := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/sessions/"+sid, srv.APIToken, nil)
			if sr.StatusCode == http.StatusOK {
				var sv struct {
					ActiveRun *struct {
						ID string `json:"id"`
					} `json:"active_run"`
				}
				if json.Unmarshal(sb, &sv) == nil && sv.ActiveRun == nil {
					return
				}
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for session %s to become idle", sid)
	}
	waitIdle(homeSID)

	mu.Lock()
	rawOfferOut := offerCmdOut
	mu.Unlock()
	idx := strings.Index(rawOfferOut, "{")
	if idx < 0 {
		t.Fatalf("missing JSON in offer command output: %s", rawOfferOut)
	}
	var offerJSON struct {
		OfferID  string `json:"offer_id"`
		Proposal struct {
			ConnectorIDs []string `json:"connector_ids"`
		} `json:"proposal"`
	}
	if err := json.NewDecoder(strings.NewReader(rawOfferOut[idx:])).Decode(&offerJSON); err != nil || offerJSON.OfferID == "" {
		t.Fatalf("decode offer output: err=%v raw=%s", err, rawOfferOut)
	}
	if len(offerJSON.Proposal.ConnectorIDs) != 1 || offerJSON.Proposal.ConnectorIDs[0] != createdConn.ID {
		t.Fatalf("expected connector_ids=[%s] in offer output, got %+v", createdConn.ID, offerJSON.Proposal.ConnectorIDs)
	}

	// Atomically accept the offer without pre-creating the Bot.
	accResp, accBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/sessions/"+homeSID+"/bot-offers/"+offerJSON.OfferID, srv.APIToken, map[string]any{
		"action": "accept",
	})
	if accResp.StatusCode != http.StatusOK {
		t.Fatalf("POST bot-offers atomic accept = %d (%s)", accResp.StatusCode, string(accBody))
	}
	var accResult struct {
		Status       string  `json:"status"`
		CreatedBotID *string `json:"created_bot_id"`
		SessionWoken *bool   `json:"session_woken"`
		WakeRunID    *string `json:"wake_run_id"`
	}
	if uErr := json.Unmarshal(accBody, &accResult); uErr != nil ||
		accResult.Status != "accepted" || accResult.CreatedBotID == nil || *accResult.CreatedBotID == "" ||
		accResult.SessionWoken == nil || !*accResult.SessionWoken || accResult.WakeRunID == nil {
		t.Fatalf("unexpected atomic accept result: %+v (%s)", accResult, string(accBody))
	}

	// Confirm newly created Bot exists and holds connector_bot_acl.
	connGetResp, connGetBody := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/connectors/"+createdConn.ID, srv.APIToken, nil)
	if connGetResp.StatusCode != http.StatusOK || !strings.Contains(string(connGetBody), *accResult.CreatedBotID) {
		t.Fatalf("expected connector allowed_bot_ids to include %s, got %d (%s)", *accResult.CreatedBotID, connGetResp.StatusCode, string(connGetBody))
	}

	// Confirm originating session automatically woke and verified `ello bot offer status`.
	waitSignal(offerWakeDone, "idle session wake after atomic bot offer accept")
	waitIdle(homeSID)
	mu.Lock()
	gotOfferStatus := offerStatusOut
	mu.Unlock()
	if !strings.Contains(gotOfferStatus, `"accepted"`) || !strings.Contains(gotOfferStatus, *accResult.CreatedBotID) || !strings.Contains(gotOfferStatus, createdConn.ID) {
		t.Fatalf("unexpected ello bot offer status after atomic accept: %s", gotOfferStatus)
	}

	// 3. Verify GET /v1/usage returns real by_model aggregation for local/live-offer-usage-model.
	usageResp, usageBody := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/usage?window=24h", srv.APIToken, nil)
	if usageResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/usage = %d (%s)", usageResp.StatusCode, string(usageBody))
	}
	var usageReport struct {
		ByModel []struct {
			Model        string  `json:"model"`
			Harness      string  `json:"harness"`
			RunCount     int64   `json:"run_count"`
			InputTokens  int64   `json:"input_tokens"`
			OutputTokens int64   `json:"output_tokens"`
			CachedTokens int64   `json:"cached_tokens"`
			CostUSDEst   float64 `json:"cost_usd_est"`
		} `json:"by_model"`
	}
	if uErr := json.Unmarshal(usageBody, &usageReport); uErr != nil {
		t.Fatalf("decode /v1/usage: %v (%s)", uErr, string(usageBody))
	}
	var foundModel bool
	for _, m := range usageReport.ByModel {
		if m.Model == "local/live-offer-usage-model" && m.Harness == "native" {
			foundModel = true
			if m.RunCount < 2 || m.InputTokens < 1600 || m.OutputTokens < 430 || m.CachedTokens < 500 || m.CostUSDEst <= 0 {
				t.Fatalf("unexpected by_model stats: %+v", m)
			}
		}
	}
	if !foundModel {
		t.Fatalf("missing local/live-offer-usage-model in GET /v1/usage by_model: %s", string(usageBody))
	}

	// 4. Verify browser handoff takeover + resume expected_control_epoch (409 -> 200) + idle wake.
	tabResp, tabBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/browser/tabs", srv.APIToken, map[string]any{
		"profile_id": "default",
		"session_id": homeSID,
		"url":        "https://example.com/login",
		"title":      "Login Page",
		"opened_by":  "bot:" + leaderBot.ID,
	})
	if tabResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/browser/tabs = %d (%s)", tabResp.StatusCode, string(tabBody))
	}
	var tabView struct {
		BrowserTabID string `json:"browser_tab_id"`
		ControlEpoch int64  `json:"control_epoch"`
	}
	if uErr := json.Unmarshal(tabBody, &tabView); uErr != nil || tabView.BrowserTabID == "" {
		t.Fatalf("decode browser tab: %v (%s)", uErr, string(tabBody))
	}
	toResp, toBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/browser/tabs/"+tabView.BrowserTabID+"/handoff/takeover", srv.APIToken, map[string]any{
		"reason":                 "login",
		"expected_control_epoch": tabView.ControlEpoch,
	})
	if toResp.StatusCode != http.StatusOK {
		t.Fatalf("POST handoff/takeover = %d (%s)", toResp.StatusCode, string(toBody))
	}
	var toResult struct {
		Tab struct {
			ControlEpoch int64 `json:"control_epoch"`
		} `json:"tab"`
	}
	if uErr := json.Unmarshal(toBody, &toResult); uErr != nil {
		t.Fatalf("decode takeover: %v (%s)", uErr, string(toBody))
	}
	staleResp, staleBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/browser/tabs/"+tabView.BrowserTabID+"/handoff/resume", srv.APIToken, map[string]any{
		"action":                 "completed",
		"expected_control_epoch": toResult.Tab.ControlEpoch + 42,
	})
	if staleResp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 on stale handoff/resume epoch, got %d (%s)", staleResp.StatusCode, string(staleBody))
	}
	resResp, resBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/browser/tabs/"+tabView.BrowserTabID+"/handoff/resume", srv.APIToken, map[string]any{
		"action":                 "completed",
		"note":                   "live login complete",
		"expected_control_epoch": toResult.Tab.ControlEpoch,
	})
	if resResp.StatusCode != http.StatusOK {
		t.Fatalf("POST handoff/resume = %d (%s)", resResp.StatusCode, string(resBody))
	}
	var resResult struct {
		Tab struct {
			ControlOwner string `json:"control_owner"`
			ControlEpoch int64  `json:"control_epoch"`
		} `json:"tab"`
		SessionWoken *bool `json:"session_woken"`
	}
	if uErr := json.Unmarshal(resBody, &resResult); uErr != nil ||
		resResult.Tab.ControlOwner != "agent" || resResult.Tab.ControlEpoch != toResult.Tab.ControlEpoch+1 ||
		resResult.SessionWoken == nil || !*resResult.SessionWoken {
		t.Fatalf("unexpected live handoff/resume result: %+v (%s)", resResult, string(resBody))
	}
	waitSignal(handoffWakeDone, "idle session wake after browser handoff resume")
	waitIdle(homeSID)
	mu.Lock()
	gotHandoffWake := handoffWakeSeen
	mu.Unlock()
	if !gotHandoffWake {
		t.Fatal("expected handoff wake turn to run on idle session")
	}

	// 5. Force-stop Home Chat reset cancels live in-flight run immediately.
	holdResp, holdBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/sessions/"+homeSID+"/messages", srv.APIToken, map[string]any{
		"parts": []map[string]any{{"type": "text", "text": "HOLD_STREAM_FOR_FORCE_STOP"}},
	})
	if holdResp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST blocking message = %d (%s)", holdResp.StatusCode, string(holdBody))
	}
	waitSignal(blockStarted, "blocking run start")

	busyResp, busyBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/bots/"+leaderBot.ID+"/home-session/reset", srv.APIToken, map[string]any{
		"force_stop": false,
	})
	if busyResp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 on non-force reset with active run, got %d (%s)", busyResp.StatusCode, string(busyBody))
	}
	forceResp, forceBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/bots/"+leaderBot.ID+"/home-session/reset", srv.APIToken, map[string]any{
		"force_stop": true,
	})
	if forceResp.StatusCode != http.StatusOK {
		t.Fatalf("POST home-session/reset force_stop=true = %d (%s)", forceResp.StatusCode, string(forceBody))
	}
	waitSignal(blockCancelled, "force-stop run cancellation")

	t.Logf("live compiled ello-server pid=%d verified CLI 18421/server.json discovery, atomic Bot Offer (%s -> %s), by_model usage, handoff/resume 409+wake, and force-stop home reset",
		srv.PID, offerJSON.OfferID, *accResult.CreatedBotID)
}

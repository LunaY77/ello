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
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestL1FourDomainActivityOfferSilenceAndSpaceCLI boots real compiled
// ello-server and ello CLI binaries under an isolated ELLO_HOME and verifies:
//  1. Four-domain session.activity persistence in the originating session
//     journal across items (create/in_progress/done), mail ask, swarm spawn,
//     and github watch-pr (watch_armed, watch_cancelled, and webhook-triggered
//     once_waits watch_over).
//  2. Accepting and dismissing bot offers delivers the session notice and
//     [System Receipt: Bot Offer Accepted] wake-up with zero self-sent status
//     pollution in `ello mail inbox` and zero empty swarms.
//  3. `ello space terminal run --wait-exit`, `read`, `wait`, `kill`,
//     `stage --no-open`, `stage` + `browser open` (real `browser_tab_id` +
//     `reused` same-origin semantics), and automatic lease reconciliation on
//     `ello space list` after a short-lived background process exits.
func TestL1FourDomainActivityOfferSilenceAndSpaceCLI(t *testing.T) {
	ctx := t.Context()

	var (
		mu sync.Mutex

		// Scenario A (LeadAct): 4-domain session.activity
		actTurn         int
		actItemID       string
		actCancelWaitID string
		actFireWaitID   string
		actWatchReady   = make(chan struct{})
		actWatchOnce    sync.Once
		actDoneCh       = make(chan struct{})
		actDoneOnce     sync.Once
		actWebhookDone  = make(chan struct{})
		actWebhookOnce  sync.Once

		// Scenario B (OfferClean): bot offer accept + dismiss without inbox/swarm spam
		offerTurn             int
		offerCreateOut        string
		offerWakeText         string
		offerInboxOut         string
		offerWhoAmIOut        string
		offerReadyCh          = make(chan struct{})
		offerReadyOnce        sync.Once
		offerDoneCh           = make(chan struct{})
		offerDoneOnce         sync.Once
		offerDismissCreateOut string
		offerDismissInboxOut  string
		offerDismissWhoAmIOut string
		offerDismissReadyCh   = make(chan struct{})
		offerDismissReadyOnce sync.Once
		offerDismissDoneCh    = make(chan struct{})
		offerDismissDoneOnce  sync.Once

		// Scenario C (SpaceBot): space terminal read/wait/kill, run --wait-exit, stage --no-open, browser_tab_id + reused, exited lease reconcile
		spaceTurn        int
		spaceRunExitOut  string
		spaceReadOut     string
		spaceShortTid    string
		spaceShortWait   string
		spaceListAfterEx string
		spaceLongTid     string
		spaceLongLeaseID string
		spaceWaitOut     string
		spaceKillOut     string
		spaceStageNoOpen string
		spaceStageOpen   string
		spaceBrowserOpen string
		spaceDoneCh      = make(chan struct{})
		spaceDoneOnce    sync.Once
	)

	toolCallSSE := func(id, callID, cmd string) []byte {
		args, _ := json.Marshal(map[string]any{"command": cmd, "timeout": 45})
		b, _ := json.Marshal(map[string]any{
			"id":      id,
			"object":  "chat.completion.chunk",
			"created": 1,
			"model":   "local/live-362-check",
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
			"model":   "local/live-362-check",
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
			Messages []struct {
				Role       string `json:"role"`
				ToolCallID string `json:"tool_call_id"`
				Content    any    `json:"content"`
			} `json:"messages"`
		}
		_ = json.Unmarshal(body, &reqPayload)

		var firstUser, latestUser string
		for _, m := range reqPayload.Messages {
			if m.Role == "user" {
				if s, ok := m.Content.(string); ok {
					if firstUser == "" {
						firstUser = s
					}
					latestUser = s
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
		// --- Scenario A: LeadAct (4-domain session.activity) ---
		case strings.Contains(firstUser, "SCENARIO_ACTIVITY_362"):
			if strings.Contains(latestUser, "LunaY77/ello#363") && strings.Contains(latestUser, "wake-up") {
				writeChunk(stopSSE("c-act-wake", "watch-over-handled"))
				actWebhookOnce.Do(func() { close(actWebhookDone) })
				return
			}
			mu.Lock()
			actTurn++
			turn := actTurn
			if out := extractToolOut(reqPayload.Messages, "call_act_item_create"); out != "" && actItemID == "" {
				var item struct {
					ID string `json:"id"`
				}
				decodeFirstJSON(out, &item)
				actItemID = item.ID
			}
			if out := extractToolOut(reqPayload.Messages, "call_act_watch_cancel"); out != "" && actCancelWaitID == "" {
				var wv struct {
					WaitID string `json:"wait_id"`
				}
				decodeFirstJSON(out, &wv)
				actCancelWaitID = wv.WaitID
			}
			if out := extractToolOut(reqPayload.Messages, "call_act_watch_fire"); out != "" && actFireWaitID == "" {
				var wv struct {
					WaitID string `json:"wait_id"`
				}
				decodeFirstJSON(out, &wv)
				actFireWaitID = wv.WaitID
			}
			wiID := actItemID
			cancelWID := actCancelWaitID
			mu.Unlock()

			switch turn {
			case 1:
				writeChunk(toolCallSSE("c-act-1", "call_act_item_create", `ello items create --title "Ship 362 Activity" --status planned --json`))
			case 2:
				writeChunk(toolCallSSE("c-act-2", "call_act_item_prog", fmt.Sprintf(`ello items update %s --status in_progress --json`, wiID)))
			case 3:
				writeChunk(toolCallSSE("c-act-3", "call_act_item_done", fmt.Sprintf(`ello items done %s --json`, wiID)))
			case 4:
				writeChunk(toolCallSSE("c-act-4", "call_act_mail_ask", `ello mail ask --to WorkerAct362 --question "Ready for review?" --json`))
			case 5:
				writeChunk(toolCallSSE("c-act-5", "call_act_swarm_spawn", `ello swarm spawn --to WorkerAct362 --title "Check PR 362" --json`))
			case 6:
				writeChunk(toolCallSSE("c-act-6", "call_act_watch_cancel", `ello github watch-pr LunaY77/ello#362 --json`))
			case 7:
				writeChunk(toolCallSSE("c-act-7", "call_act_unwatch", fmt.Sprintf(`ello github unwatch %s --json`, cancelWID)))
			case 8:
				writeChunk(toolCallSSE("c-act-8", "call_act_watch_fire", `ello github watch-pr LunaY77/ello#363 --json`))
			default:
				writeChunk(stopSSE("c-act-done", "activity-steps-complete"))
				actWatchOnce.Do(func() { close(actWatchReady) })
				actDoneOnce.Do(func() { close(actDoneCh) })
			}

		// --- Scenario B: OfferCleanBot (bot offer accept + dismiss zero inbox pollution) ---
		case strings.Contains(firstUser, "SCENARIO_OFFER_CLEAN_362"):
			switch {
			case strings.Contains(latestUser, "SCENARIO_OFFER_DISMISS_CHECK_362"):
				inboxOut := extractToolOut(reqPayload.Messages, "call_offer_dismiss_inbox")
				whoamiOut := extractToolOut(reqPayload.Messages, "call_offer_dismiss_whoami")
				mu.Lock()
				if inboxOut != "" {
					offerDismissInboxOut = inboxOut
				}
				if whoamiOut != "" {
					offerDismissWhoAmIOut = whoamiOut
				}
				mu.Unlock()
				if inboxOut == "" {
					writeChunk(toolCallSSE("c-off-dismiss-inbox", "call_offer_dismiss_inbox", `ello mail inbox --json`))
					return
				}
				if whoamiOut == "" {
					writeChunk(toolCallSSE("c-off-dismiss-whoami", "call_offer_dismiss_whoami", `ello whoami --json`))
					return
				}
				writeChunk(stopSSE("c-off-dismiss-check-done", "offer-dismiss-checked"))
				offerDismissDoneOnce.Do(func() { close(offerDismissDoneCh) })
				return

			case strings.Contains(latestUser, "SCENARIO_OFFER_DISMISS_362"):
				createOut := extractToolOut(reqPayload.Messages, "call_offer_dismiss_create")
				mu.Lock()
				if createOut != "" {
					offerDismissCreateOut = createOut
				}
				mu.Unlock()
				if createOut == "" {
					writeChunk(toolCallSSE("c-off-dismiss-1", "call_offer_dismiss_create", `ello bot create --offer --name "OfferDismissHelper362" --role "Dismissed Helper" --json`))
					return
				}
				writeChunk(stopSSE("c-off-dismiss-2", "offer-dismiss-submitted"))
				offerDismissReadyOnce.Do(func() { close(offerDismissReadyCh) })
				return

			case strings.Contains(latestUser, "[System Receipt: Bot Offer Accepted]"):
				inboxOut := extractToolOut(reqPayload.Messages, "call_offer_inbox")
				whoamiOut := extractToolOut(reqPayload.Messages, "call_offer_whoami")
				mu.Lock()
				if offerWakeText == "" {
					offerWakeText = latestUser
				}
				if inboxOut != "" {
					offerInboxOut = inboxOut
				}
				if whoamiOut != "" {
					offerWhoAmIOut = whoamiOut
				}
				mu.Unlock()
				if inboxOut == "" {
					writeChunk(toolCallSSE("c-off-inbox", "call_offer_inbox", `ello mail inbox --json`))
					return
				}
				if whoamiOut == "" {
					writeChunk(toolCallSSE("c-off-whoami", "call_offer_whoami", `ello whoami --json`))
					return
				}
				writeChunk(stopSSE("c-off-wake-done", "offer-wake-checked"))
				offerDoneOnce.Do(func() { close(offerDoneCh) })
				return

			default:
				mu.Lock()
				offerTurn++
				turn := offerTurn
				if out := extractToolOut(reqPayload.Messages, "call_offer_create"); out != "" {
					offerCreateOut = out
				}
				mu.Unlock()
				if turn == 1 {
					writeChunk(toolCallSSE("c-off-1", "call_offer_create", `ello bot create --offer --name "OfferCleanHelper362" --role "Clean Helper" --json`))
				} else {
					writeChunk(stopSSE("c-off-2", "offer-submitted"))
					offerReadyOnce.Do(func() { close(offerReadyCh) })
				}
			}

		// --- Scenario C: SpaceBot (space terminal read/wait/kill, run --wait-exit, stage --no-open, browser_tab_id + reused, exited lease reconcile) ---
		case strings.Contains(firstUser, "SCENARIO_SPACE_362"):
			mu.Lock()
			spaceTurn++
			turn := spaceTurn
			if out := extractToolOut(reqPayload.Messages, "call_sp_run_exit"); out != "" {
				spaceRunExitOut = out
			}
			if out := extractToolOut(reqPayload.Messages, "call_sp_read"); out != "" {
				spaceReadOut = out
			}
			if out := extractToolOut(reqPayload.Messages, "call_sp_short"); out != "" && spaceShortTid == "" {
				var r struct {
					TerminalID string `json:"terminal_id"`
				}
				decodeFirstJSON(out, &r)
				spaceShortTid = r.TerminalID
			}
			if out := extractToolOut(reqPayload.Messages, "call_sp_short_wait"); out != "" {
				spaceShortWait = out
			}
			if out := extractToolOut(reqPayload.Messages, "call_sp_list_after_exit"); out != "" {
				spaceListAfterEx = out
			}
			if out := extractToolOut(reqPayload.Messages, "call_sp_long"); out != "" && spaceLongTid == "" {
				var r struct {
					TerminalID string `json:"terminal_id"`
					LeaseID    string `json:"lease_id"`
				}
				decodeFirstJSON(out, &r)
				spaceLongTid = r.TerminalID
				spaceLongLeaseID = r.LeaseID
			}
			if out := extractToolOut(reqPayload.Messages, "call_sp_wait"); out != "" {
				spaceWaitOut = out
			}
			if out := extractToolOut(reqPayload.Messages, "call_sp_kill"); out != "" {
				spaceKillOut = out
			}
			if out := extractToolOut(reqPayload.Messages, "call_sp_stage_noopen"); out != "" {
				spaceStageNoOpen = out
			}
			if out := extractToolOut(reqPayload.Messages, "call_sp_stage_open"); out != "" {
				spaceStageOpen = out
			}
			if out := extractToolOut(reqPayload.Messages, "call_sp_browser_open"); out != "" {
				spaceBrowserOpen = out
			}
			runExitRaw := spaceRunExitOut
			shortTid := spaceShortTid
			longTid := spaceLongTid
			mu.Unlock()

			oneShotCmd := `printf 'L1\nL2\nL3\n'`
			shortCmd := `echo SHORT_EXITED_362`
			longCmd := `echo READY_362 && sleep 60`
			stageCmd := `echo STAGE_READY_362 && sleep 60`
			if runtime.GOOS == "windows" {
				oneShotCmd = `Write-Output 'L1'; Write-Output 'L2'; Write-Output 'L3'`
				shortCmd = `Write-Output 'SHORT_EXITED_362'`
				longCmd = `Write-Output 'READY_362'; Start-Sleep -Seconds 60`
				stageCmd = `Write-Output 'STAGE_READY_362'; Start-Sleep -Seconds 60`
			}

			switch turn {
			case 1:
				writeChunk(toolCallSSE("c-sp-1", "call_sp_run_exit", fmt.Sprintf(`ello space terminal run --command %q --wait-exit --lines 10 --json`, oneShotCmd)))
			case 2:
				var r struct {
					TerminalID string `json:"terminal_id"`
				}
				decodeFirstJSON(runExitRaw, &r)
				writeChunk(toolCallSSE("c-sp-2", "call_sp_read", fmt.Sprintf(`ello space terminal read --terminal-id %s --lines 2 --json`, r.TerminalID)))
			case 3:
				writeChunk(toolCallSSE("c-sp-3", "call_sp_short", fmt.Sprintf(`ello space terminal run --command %q --lease session --json`, shortCmd)))
			case 4:
				writeChunk(toolCallSSE("c-sp-4", "call_sp_short_wait", fmt.Sprintf(`ello space terminal wait --terminal-id %s --wait-exit --timeout 10 --lines 10 --json`, shortTid)))
			case 5:
				writeChunk(toolCallSSE("c-sp-5", "call_sp_list_after_exit", `ello space list --json`))
			case 6:
				writeChunk(toolCallSSE("c-sp-6", "call_sp_long", fmt.Sprintf(`ello space terminal run --command %q --lease session --json`, longCmd)))
			case 7:
				writeChunk(toolCallSSE("c-sp-7", "call_sp_wait", fmt.Sprintf(`ello space terminal wait --terminal-id %s --wait-pattern 'READY_362' --timeout 10 --lines 10 --json`, longTid)))
			case 8:
				writeChunk(toolCallSSE("c-sp-8", "call_sp_kill", fmt.Sprintf(`ello space terminal kill --terminal-id %s --json`, longTid)))
			case 9:
				writeChunk(toolCallSSE("c-sp-9", "call_sp_stage_noopen", fmt.Sprintf(`ello space stage --command %q --url 'http://127.0.0.1:18362/app' --no-open --json`, stageCmd)))
			case 10:
				writeChunk(toolCallSSE("c-sp-10", "call_sp_stage_open", fmt.Sprintf(`ello space stage --command %q --url 'http://127.0.0.1:18363/home' --json`, stageCmd)))
			case 11:
				writeChunk(toolCallSSE("c-sp-11", "call_sp_browser_open", `ello space browser open 'http://127.0.0.1:18363/detail' --json`))
			case 12:
				writeChunk(toolCallSSE("c-sp-12", "call_sp_cleanup", `ello space cleanup --all-owned --json`))
			default:
				writeChunk(stopSSE("c-sp-done", "space-steps-complete"))
				spaceDoneOnce.Do(func() { close(spaceDoneCh) })
			}

		default:
			writeChunk(stopSSE("c-default", "ack"))
		}
	}))
	defer llmServer.Close()

	homeDir := t.TempDir()
	elloHome := filepath.Join(homeDir, "ello-home")
	if err := os.MkdirAll(elloHome, 0o700); err != nil {
		t.Fatalf("mkdir elloHome: %v", err)
	}
	modelsJSON := fmt.Sprintf(`{
  "default": "local/live-362-check",
  "base_url": %q,
  "api_key": "sk-local-live-362-test-key-123456",
  "models": [
    {"id": "local/live-362-check", "name": "Local Live 362 Check", "context": 128000, "output": 4096, "images": false, "efforts": []}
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
			"role":                    "Live 362 Verifier",
			"default_harness_id":      "native",
			"default_model":           "local/live-362-check",
			"default_permission_mode": "full_access",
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

	// waitIdle polls public session + records APIs until no run is active/queued
	// and at least minRunEnded terminal "run.ended" records have been persisted,
	// eliminating any race with post-stream finalization before waking a session.
	waitIdle := func(sid string, minRunEnded int) {
		t.Helper()
		deadline := time.Now().Add(30 * time.Second)
		ticker := time.NewTicker(50 * time.Millisecond)
		defer ticker.Stop()
		for {
			sr, sb := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/sessions/"+sid, srv.APIToken, nil)
			if sr.StatusCode == http.StatusOK {
				var sv struct {
					ActiveRun *struct {
						ID string `json:"id"`
					} `json:"active_run"`
					QueuedCount int `json:"queued_count"`
				}
				if json.Unmarshal(sb, &sv) == nil && sv.ActiveRun == nil && sv.QueuedCount == 0 {
					rr, rb := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/sessions/"+sid+"/records?limit=200", srv.APIToken, nil)
					if rr.StatusCode == http.StatusOK {
						var page struct {
							Items []struct {
								Kind string `json:"kind"`
							} `json:"items"`
						}
						if json.Unmarshal(rb, &page) == nil {
							ended := 0
							for _, it := range page.Items {
								if it.Kind == "run.ended" {
									ended++
								}
							}
							if ended >= minRunEnded {
								return
							}
						}
					}
				}
			}
			if !time.Now().Before(deadline) {
				t.Fatalf("timed out waiting for session %s to become idle (minRunEnded=%d)\nserver logs:\n%s",
					sid, minRunEnded, srv.CombinedLogs())
			}
			select {
			case <-ctx.Done():
				t.Fatalf("context cancelled while waiting for session %s to become idle: %v", sid, ctx.Err())
			case <-ticker.C:
			}
		}
	}

	// Create a GitHub connector with a webhook secret so we can fire once_waits via real HTTP webhook.
	whSecret := "whsec_live_362_watch_over_secret"
	connResp, connBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/connectors", srv.APIToken, map[string]any{
		"kind":       "github",
		"name":       "Live362GitHub",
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

	_, leadHomeSID := createBot("LeadAct362")
	_, _ = createBot("WorkerAct362")
	_, offerHomeSID := createBot("OfferClean362")
	_, spaceHomeSID := createBot("SpaceBot362")

	// ---- Scenario B FIRST (while zero swarms exist globally!) ----
	sendUserMsg(offerHomeSID, "SCENARIO_OFFER_CLEAN_362")
	waitCh(offerReadyCh, "OfferClean362 offer creation")
	waitIdle(offerHomeSID, 1)

	mu.Lock()
	rawOffer := offerCreateOut
	mu.Unlock()
	var offerResp struct {
		OfferID string `json:"offer_id"`
	}
	decodeFirstJSON(rawOffer, &offerResp)
	if offerResp.OfferID == "" {
		t.Fatalf("Scenario B failed: missing offer_id in output:\n%s", rawOffer)
	}

	// Atomically accept the offer so the idle session wakes via [System Receipt: Bot Offer Accepted].
	accResp, accBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/sessions/"+offerHomeSID+"/bot-offers/"+offerResp.OfferID, srv.APIToken, map[string]any{
		"status": "accepted",
	})
	if accResp.StatusCode != http.StatusOK {
		t.Fatalf("POST bot-offers accept = %d (%s)", accResp.StatusCode, string(accBody))
	}
	var accResult struct {
		Status       string  `json:"status"`
		CreatedBotID *string `json:"created_bot_id"`
		SessionWoken *bool   `json:"session_woken"`
		WakeRunID    *string `json:"wake_run_id"`
	}
	if err := json.Unmarshal(accBody, &accResult); err != nil {
		t.Fatalf("decode bot-offers accept response: %v (%s)", err, string(accBody))
	}
	if accResult.Status != "accepted" || accResult.CreatedBotID == nil || *accResult.CreatedBotID == "" {
		t.Fatalf("Scenario B failed: unexpected accept result: %+v (%s)", accResult, string(accBody))
	}
	if accResult.SessionWoken == nil || !*accResult.SessionWoken || accResult.WakeRunID == nil || *accResult.WakeRunID == "" {
		t.Fatalf("Scenario B failed: expected session_woken=true and wake_run_id set, got %+v (%s)", accResult, string(accBody))
	}
	waitCh(offerDoneCh, "OfferClean362 wake and inbox verification")
	waitIdle(offerHomeSID, 2)

	mu.Lock()
	gotOfferWake := offerWakeText
	gotOfferInbox := offerInboxOut
	gotOfferWhoAmI := offerWhoAmIOut
	mu.Unlock()
	if !strings.Contains(gotOfferWake, "[System Receipt: Bot Offer Accepted]") || !strings.Contains(gotOfferWake, offerResp.OfferID) {
		t.Fatalf("Scenario B failed: missing [System Receipt] wake prompt:\n%s", gotOfferWake)
	}
	assertCleanOfferInbox := func(stage, rawInbox, rawWhoAmI string, forbiddenOfferIDs ...string) {
		t.Helper()
		var inbox struct {
			OK    bool              `json:"ok"`
			Items []json.RawMessage `json:"items"`
		}
		decodeFirstJSON(rawInbox, &inbox)
		if !inbox.OK || len(inbox.Items) != 0 {
			t.Fatalf("Scenario B (%s) failed: expected empty ello mail inbox, got %+v\nraw:\n%s", stage, inbox, rawInbox)
		}
		if strings.Contains(rawInbox, `"status"`) {
			t.Fatalf("Scenario B (%s) failed: ello mail inbox polluted with status message:\n%s", stage, rawInbox)
		}
		for _, oid := range forbiddenOfferIDs {
			if oid != "" && strings.Contains(rawInbox, oid) {
				t.Fatalf("Scenario B (%s) failed: ello mail inbox mentions offer %s:\n%s", stage, oid, rawInbox)
			}
		}
		var whoAmI struct {
			SwarmID *string `json:"swarm_id"`
		}
		decodeFirstJSON(rawWhoAmI, &whoAmI)
		if whoAmI.SwarmID != nil && *whoAmI.SwarmID != "" {
			t.Fatalf("Scenario B (%s) failed: expected no swarm_id after bot offer resolution, got %q (%s)", stage, *whoAmI.SwarmID, rawWhoAmI)
		}
	}
	assertCleanOfferInbox("accept", gotOfferInbox, gotOfferWhoAmI, offerResp.OfferID)
	offerRecResp, offerRecBody := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/sessions/"+offerHomeSID+"/records?limit=200", srv.APIToken, nil)
	if offerRecResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/sessions/%s/records = %d (%s)", offerHomeSID, offerRecResp.StatusCode, string(offerRecBody))
	}
	if !strings.Contains(string(offerRecBody), "bot.create_offer.resolved") || !strings.Contains(string(offerRecBody), offerResp.OfferID) {
		t.Fatalf("Scenario B failed: missing bot.create_offer.resolved notice in session records:\n%s", string(offerRecBody))
	}

	// Scenario B2: dismissing a bot offer persists bot.create_offer.resolved with
	// status="dismissed" and likewise creates ZERO mail inbox pollution or swarms.
	sendUserMsg(offerHomeSID, "SCENARIO_OFFER_DISMISS_362")
	waitCh(offerDismissReadyCh, "OfferClean362 dismiss offer creation")
	waitIdle(offerHomeSID, 3)

	mu.Lock()
	rawDismissOffer := offerDismissCreateOut
	mu.Unlock()
	var dismissOfferResp struct {
		OfferID string `json:"offer_id"`
	}
	decodeFirstJSON(rawDismissOffer, &dismissOfferResp)
	if dismissOfferResp.OfferID == "" || dismissOfferResp.OfferID == offerResp.OfferID {
		t.Fatalf("Scenario B2 failed: missing distinct dismiss offer_id in output:\n%s", rawDismissOffer)
	}
	disResp, disBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/sessions/"+offerHomeSID+"/bot-offers/"+dismissOfferResp.OfferID, srv.APIToken, map[string]any{
		"status": "dismissed",
	})
	if disResp.StatusCode != http.StatusOK {
		t.Fatalf("POST bot-offers dismiss = %d (%s)", disResp.StatusCode, string(disBody))
	}
	var disResult struct {
		Status       string  `json:"status"`
		CreatedBotID *string `json:"created_bot_id"`
		SessionWoken *bool   `json:"session_woken"`
	}
	if err := json.Unmarshal(disBody, &disResult); err != nil {
		t.Fatalf("decode bot-offers dismiss response: %v (%s)", err, string(disBody))
	}
	if disResult.Status != "dismissed" || disResult.CreatedBotID != nil || (disResult.SessionWoken != nil && *disResult.SessionWoken) {
		t.Fatalf("Scenario B2 failed: unexpected dismiss result: %+v (%s)", disResult, string(disBody))
	}
	disRecResp, disRecBody := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/sessions/"+offerHomeSID+"/records?limit=200", srv.APIToken, nil)
	if disRecResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/sessions/%s/records after dismiss = %d (%s)", offerHomeSID, disRecResp.StatusCode, string(disRecBody))
	}
	disRecStr := string(disRecBody)
	if !strings.Contains(disRecStr, "bot.create_offer.resolved") || !strings.Contains(disRecStr, dismissOfferResp.OfferID) || !strings.Contains(disRecStr, `"dismissed"`) {
		t.Fatalf("Scenario B2 failed: missing dismissed bot.create_offer.resolved notice in session records:\n%s", disRecStr)
	}

	sendUserMsg(offerHomeSID, "SCENARIO_OFFER_DISMISS_CHECK_362")
	waitCh(offerDismissDoneCh, "OfferClean362 dismiss inbox verification")
	waitIdle(offerHomeSID, 4)

	mu.Lock()
	gotDismissInbox := offerDismissInboxOut
	gotDismissWhoAmI := offerDismissWhoAmIOut
	mu.Unlock()
	assertCleanOfferInbox("dismiss", gotDismissInbox, gotDismissWhoAmI, offerResp.OfferID, dismissOfferResp.OfferID)

	// ---- Scenario A: Four-domain session.activity + webhook watch_over ----
	sendUserMsg(leadHomeSID, "SCENARIO_ACTIVITY_362")
	waitCh(actDoneCh, "LeadAct362 4-domain commands")
	waitCh(actWatchReady, "LeadAct362 watch-pr registration")
	waitIdle(leadHomeSID, 1)

	// Fire a real HMAC-SHA256 signed pull_request merged webhook for LunaY77/ello#363 to trigger once_waits watch_over.
	whBody := []byte(`{"action":"closed","repository":{"full_name":"LunaY77/ello","html_url":"https://github.com/LunaY77/ello"},"pull_request":{"number":363,"title":"Live 362 Watch","html_url":"https://github.com/LunaY77/ello/pull/363","state":"closed","merged":true,"merged_at":"2026-12-21T00:00:00Z","head":{"sha":"abc363"},"base":{"ref":"dev"}},"sender":{"id":1,"login":"LunaY77"}}`)
	mac := hmac.New(sha256.New, []byte(whSecret))
	_, _ = mac.Write(whBody)
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	whReq, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.BaseURL+"/v1/connectors/"+ghConn.ID+"/webhooks/github", strings.NewReader(string(whBody)))
	if err != nil {
		t.Fatalf("build webhook req: %v", err)
	}
	whReq.Header.Set("Content-Type", "application/json")
	whReq.Header.Set("X-GitHub-Event", "pull_request")
	whReq.Header.Set("X-GitHub-Delivery", "live-362-pr-merged-363")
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
	waitCh(actWebhookDone, "LeadAct362 once_waits watch_over wake")
	waitIdle(leadHomeSID, 2)

	recResp, recBody := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/sessions/"+leadHomeSID+"/records?limit=200", srv.APIToken, nil)
	if recResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/sessions/%s/records = %d (%s)", leadHomeSID, recResp.StatusCode, string(recBody))
	}
	recStr := string(recBody)
	for _, want := range []string{
		`"code":"session.activity"`,
		`"domain":"work_item"`,
		`"verb":"item_updated"`,
		`"state":"planned"`,
		`"state":"in_progress"`,
		`"state":"done"`,
		`"domain":"mail"`,
		`"verb":"asked"`,
		`"domain":"swarm"`,
		`"verb":"spawned"`,
		`"domain":"watch"`,
		`"verb":"watch_armed"`,
		`"subject_label":"PR LunaY77/ello#362"`,
		`"verb":"watch_cancelled"`,
		`"verb":"watch_over"`,
		`"subject_label":"PR LunaY77/ello#363"`,
		`"summary":"github.pr_merged"`,
	} {
		if !strings.Contains(recStr, want) {
			t.Fatalf("Scenario A failed: LeadAct362 records missing %s:\n%s", want, recStr)
		}
	}

	// ---- Scenario C: space terminal read/wait/kill, run --wait-exit, stage --no-open, browser_tab_id + reused, exited lease reconcile ----
	sendUserMsg(spaceHomeSID, "SCENARIO_SPACE_362")
	waitCh(spaceDoneCh, "SpaceBot362 full workbench CLI workflow")
	waitIdle(spaceHomeSID, 1)

	mu.Lock()
	gotRunExit := spaceRunExitOut
	gotRead := spaceReadOut
	gotShortWait := spaceShortWait
	gotListAfterEx := spaceListAfterEx
	gotLongLeaseID := spaceLongLeaseID
	gotWait := spaceWaitOut
	gotKill := spaceKillOut
	gotStageNoOpen := spaceStageNoOpen
	gotStageOpen := spaceStageOpen
	gotBrowserOpen := spaceBrowserOpen
	mu.Unlock()

	var runExit struct {
		OK            bool   `json:"ok"`
		Exited        bool   `json:"exited"`
		ExitCode      *int   `json:"exit_code"`
		TailOutput    string `json:"tail_output"`
		LeaseReleased bool   `json:"lease_released"`
	}
	decodeFirstJSON(gotRunExit, &runExit)
	if !runExit.OK || !runExit.Exited || runExit.ExitCode == nil || *runExit.ExitCode != 0 || !strings.Contains(runExit.TailOutput, "L3") || !runExit.LeaseReleased {
		t.Fatalf("Scenario C1 (terminal run --wait-exit) failed: %+v\nraw:\n%s", runExit, gotRunExit)
	}

	var readRes struct {
		OK        bool   `json:"ok"`
		Alive     bool   `json:"alive"`
		ExitCode  *int   `json:"exit_code"`
		Output    string `json:"output"`
		Truncated bool   `json:"truncated"`
	}
	decodeFirstJSON(gotRead, &readRes)
	if !readRes.OK || readRes.Alive || readRes.ExitCode == nil || *readRes.ExitCode != 0 || !readRes.Truncated || !strings.Contains(readRes.Output, "L3") {
		t.Fatalf("Scenario C2 (terminal read) failed: %+v\nraw:\n%s", readRes, gotRead)
	}

	var shortWait struct {
		OK            bool `json:"ok"`
		Exited        bool `json:"exited"`
		LeaseReleased bool `json:"lease_released"`
	}
	decodeFirstJSON(gotShortWait, &shortWait)
	if !shortWait.OK || !shortWait.Exited || !shortWait.LeaseReleased {
		t.Fatalf("Scenario C3 (terminal wait --wait-exit) failed: %+v\nraw:\n%s", shortWait, gotShortWait)
	}

	var listAfterEx struct {
		OK     bool              `json:"ok"`
		Leases []json.RawMessage `json:"leases"`
	}
	decodeFirstJSON(gotListAfterEx, &listAfterEx)
	if !listAfterEx.OK || len(listAfterEx.Leases) != 0 {
		t.Fatalf("Scenario C3 (space list auto-reconcile exited leases) failed: expected 0 active leases, got %d\nraw:\n%s", len(listAfterEx.Leases), gotListAfterEx)
	}

	var waitRes struct {
		OK      bool   `json:"ok"`
		Matched bool   `json:"matched"`
		Alive   bool   `json:"alive"`
		Output  string `json:"output"`
	}
	decodeFirstJSON(gotWait, &waitRes)
	if !waitRes.OK || !waitRes.Matched || !waitRes.Alive || !strings.Contains(waitRes.Output, "READY_362") {
		t.Fatalf("Scenario C4 (terminal wait --wait-pattern) failed: %+v\nraw:\n%s", waitRes, gotWait)
	}

	var killRes struct {
		OK               bool     `json:"ok"`
		Killed           bool     `json:"killed"`
		ReleasedLeaseIDs []string `json:"released_lease_ids"`
	}
	decodeFirstJSON(gotKill, &killRes)
	if !killRes.OK || !killRes.Killed || len(killRes.ReleasedLeaseIDs) != 1 || killRes.ReleasedLeaseIDs[0] != gotLongLeaseID {
		t.Fatalf("Scenario C4 (terminal kill) failed: %+v (want lease %s)\nraw:\n%s", killRes, gotLongLeaseID, gotKill)
	}

	var stageNoOpenRes struct {
		OK           bool    `json:"ok"`
		NoOpen       bool    `json:"no_open"`
		BrowserTabID *string `json:"browser_tab_id"`
		Reused       bool    `json:"reused"`
	}
	decodeFirstJSON(gotStageNoOpen, &stageNoOpenRes)
	if !stageNoOpenRes.OK || !stageNoOpenRes.NoOpen || stageNoOpenRes.BrowserTabID != nil || stageNoOpenRes.Reused {
		t.Fatalf("Scenario C5 (stage --no-open) failed: %+v\nraw:\n%s", stageNoOpenRes, gotStageNoOpen)
	}

	var stageOpenRes struct {
		OK           bool    `json:"ok"`
		BrowserTabID *string `json:"browser_tab_id"`
		Reused       bool    `json:"reused"`
	}
	decodeFirstJSON(gotStageOpen, &stageOpenRes)
	if !stageOpenRes.OK || stageOpenRes.BrowserTabID == nil || !strings.HasPrefix(*stageOpenRes.BrowserTabID, "btab_") || stageOpenRes.Reused {
		t.Fatalf("Scenario C6 (stage managed browser tab) failed: %+v\nraw:\n%s", stageOpenRes, gotStageOpen)
	}

	var browserOpenRes struct {
		OK           bool    `json:"ok"`
		BrowserTabID *string `json:"browser_tab_id"`
		Reused       bool    `json:"reused"`
	}
	decodeFirstJSON(gotBrowserOpen, &browserOpenRes)
	if !browserOpenRes.OK || browserOpenRes.BrowserTabID == nil || *browserOpenRes.BrowserTabID != *stageOpenRes.BrowserTabID || !browserOpenRes.Reused {
		t.Fatalf("Scenario C6 (browser open same-origin reuse) failed: %+v (want %s)\nraw:\n%s", browserOpenRes, *stageOpenRes.BrowserTabID, gotBrowserOpen)
	}

	t.Logf("L1 live compiled ello-server pid=%d + ello CLI verified: 4-domain session.activity (work_item/mail/swarm/watch incl. watch_over), bot offer zero inbox/swarm spam + [System Receipt], and space terminal run --wait-exit / read / wait / kill / stage --no-open / stage+browser open browser_tab_id=%s reused=true / exited-lease auto-reconcile",
		srv.PID, *stageOpenRes.BrowserTabID)
	srv.Stop(t)
}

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

// TestL1FullAccessAndMailOriginHeader compiles real ello-server and ello
// binaries and verifies end-to-end against a live daemon:
//  1. A Bot configured in full_access mode executes both L2 (`ello mail send ... --wake`)
//     and previously host-blocked commands (`op item get secret`) with zero
//     interactive Inbox prompts and zero secondary host L3 blocks.
//  2. A Bot configured in controlled mode (`smart_auto`) still hard-blocks L3
//     vault commands (`op item get secret`) without creating an Inbox prompt,
//     and the cross-Bot `[mail:task]` wakeup carries `from_session_id=<senderHomeSessionID>`.
func TestL1FullAccessAndMailOriginHeader(t *testing.T) {
	ctx := t.Context()

	var l2MailCmd string
	if runtime.GOOS == "windows" {
		l2MailCmd = `ello mail send --to ReceiverOriginBot --kind task --body "ping-from-full-access" --wake --json; if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }; [Console]::WriteLine('MAIL_SEND_EXIT=0')`
	} else {
		l2MailCmd = `ello mail send --to ReceiverOriginBot --kind task --body "ping-from-full-access" --wake --json && printf 'MAIL_SEND_EXIT=0\n'`
	}

	l2ArgsBytes, err := json.Marshal(map[string]any{
		"command": l2MailCmd,
		"timeout": 45,
	})
	if err != nil {
		t.Fatalf("marshal l2 bash args: %v", err)
	}
	l3ArgsBytes, err := json.Marshal(map[string]any{
		"command": "op item get secret",
		"timeout": 15,
	})
	if err != nil {
		t.Fatalf("marshal l3 bash args: %v", err)
	}

	var (
		mu                  sync.Mutex
		senderTurns         int
		receiverTurns       int
		l2ToolOut           string
		fullAccessL3Out     string
		controlledL3Out     string
		receiverUserPrompts []string
		senderDoneCh        = make(chan struct{})
		senderDoneOnce      sync.Once
		receiverDoneCh      = make(chan struct{})
		receiverDoneOnce    sync.Once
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

		isReceiverTurn := false
		var latestUserText string
		for _, m := range reqPayload.Messages {
			if m.Role == "user" {
				if s, ok := m.Content.(string); ok {
					latestUserText = s
					if strings.Contains(s, "[mail:task]") {
						isReceiverTurn = true
					}
				}
			}
		}

		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)

		if isReceiverTurn {
			mu.Lock()
			receiverTurns++
			rxTurn := receiverTurns
			if rxTurn == 1 {
				receiverUserPrompts = append(receiverUserPrompts, latestUserText)
			}
			for _, m := range reqPayload.Messages {
				if m.Role == "tool" && m.ToolCallID == "call_rx_controlled_l3" {
					if s, ok := m.Content.(string); ok {
						controlledL3Out = s
					} else if raw, mErr := json.Marshal(m.Content); mErr == nil {
						controlledL3Out = string(raw)
					}
				}
			}
			mu.Unlock()

			var rxChunk []byte
			if rxTurn == 1 {
				rxChunk, _ = json.Marshal(map[string]any{
					"id":      "chatcmpl-live-298-rx-1",
					"object":  "chat.completion.chunk",
					"created": 1,
					"model":   "local/live-298-check",
					"choices": []map[string]any{{
						"index": 0,
						"delta": map[string]any{
							"role": "assistant",
							"tool_calls": []map[string]any{{
								"index": 0,
								"id":    "call_rx_controlled_l3",
								"type":  "function",
								"function": map[string]any{
									"name":      "bash",
									"arguments": string(l3ArgsBytes),
								},
							}},
						},
						"finish_reason": "tool_calls",
					}},
				})
			} else {
				rxChunk = []byte(`{"id":"chatcmpl-live-298-rx-2","object":"chat.completion.chunk","created":2,"model":"local/live-298-check","choices":[{"index":0,"delta":{"role":"assistant","content":"receiver-ack"},"finish_reason":"stop"}]}`)
				receiverDoneOnce.Do(func() { close(receiverDoneCh) })
			}
			_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", rxChunk)
			if flusher != nil {
				flusher.Flush()
			}
			return
		}

		mu.Lock()
		senderTurns++
		turn := senderTurns
		for _, m := range reqPayload.Messages {
			if m.Role != "tool" {
				continue
			}
			var contentStr string
			if s, ok := m.Content.(string); ok {
				contentStr = s
			} else if raw, mErr := json.Marshal(m.Content); mErr == nil {
				contentStr = string(raw)
			}
			switch m.ToolCallID {
			case "call_live_298_l2":
				l2ToolOut = contentStr
			case "call_live_298_l3":
				fullAccessL3Out = contentStr
			}
		}
		mu.Unlock()

		var chunkBytes []byte
		switch turn {
		case 1:
			chunkBytes, _ = json.Marshal(map[string]any{
				"id":      "chatcmpl-live-298-1",
				"object":  "chat.completion.chunk",
				"created": 1,
				"model":   "local/live-298-check",
				"choices": []map[string]any{
					{
						"index": 0,
						"delta": map[string]any{
							"role": "assistant",
							"tool_calls": []map[string]any{
								{
									"index": 0,
									"id":    "call_live_298_l2",
									"type":  "function",
									"function": map[string]any{
										"name":      "bash",
										"arguments": string(l2ArgsBytes),
									},
								},
							},
						},
						"finish_reason": "tool_calls",
					},
				},
			})
		case 2:
			chunkBytes, _ = json.Marshal(map[string]any{
				"id":      "chatcmpl-live-298-2",
				"object":  "chat.completion.chunk",
				"created": 2,
				"model":   "local/live-298-check",
				"choices": []map[string]any{
					{
						"index": 0,
						"delta": map[string]any{
							"role": "assistant",
							"tool_calls": []map[string]any{
								{
									"index": 0,
									"id":    "call_live_298_l3",
									"type":  "function",
									"function": map[string]any{
										"name":      "bash",
										"arguments": string(l3ArgsBytes),
									},
								},
							},
						},
						"finish_reason": "tool_calls",
					},
				},
			})
		default:
			chunkBytes = []byte(`{"id":"chatcmpl-live-298-3","object":"chat.completion.chunk","created":3,"model":"local/live-298-check","choices":[{"index":0,"delta":{"role":"assistant","content":"live-298-verified"},"finish_reason":"stop"}]}`)
			senderDoneOnce.Do(func() { close(senderDoneCh) })
		}
		_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", chunkBytes)
		if flusher != nil {
			flusher.Flush()
		}
	}))
	defer llmServer.Close()

	homeDir := t.TempDir()
	elloHome := filepath.Join(homeDir, "ello-home")
	if err := os.MkdirAll(elloHome, 0o700); err != nil {
		t.Fatalf("mkdir elloHome: %v", err)
	}
	modelsJSON := fmt.Sprintf(`{
  "default": "local/live-298-check",
  "base_url": %q,
  "api_key": "sk-local-live-298-test-key-123456",
  "models": [
    {"id": "local/live-298-check", "name": "Local Live 298 Check", "context": 128000, "output": 4096, "images": false, "efforts": []}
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
			"role":                    "Live 298 Verifier",
			"default_harness_id":      "native",
			"default_model":           "local/live-298-check",
			"default_permission_mode": permMode,
		})
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("POST /v1/bots (%s) = %d (%s)", name, resp.StatusCode, string(body))
		}
		var created struct {
			ID            string  `json:"id"`
			HomeSessionID *string `json:"home_session_id"`
		}
		if uErr := json.Unmarshal(body, &created); uErr != nil || created.ID == "" || created.HomeSessionID == nil || *created.HomeSessionID == "" {
			t.Fatalf("decode bot (%s): %v (%s)", name, uErr, string(body))
		}
		return created.ID, *created.HomeSessionID
	}

	senderBotID, senderHomeSID := createBot("SenderFullAccessBot", "full_access")
	_, _ = createBot("ReceiverOriginBot", "smart_auto")

	sendResp, sendBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/sessions/"+senderHomeSID+"/messages", srv.APIToken, map[string]any{
		"parts": []map[string]any{
			{"type": "text", "text": "Send cross-bot mail under full_access then test L3 guardrail"},
		},
	})
	if sendResp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /v1/sessions/:sid/messages = %d (%s)", sendResp.StatusCode, string(sendBody))
	}

	// Wait for BOTH sender completion and recipient wakeup without approving any Inbox items.
	waitDone := func(ch <-chan struct{}, label string) {
		t.Helper()
		timer := time.NewTimer(45 * time.Second)
		defer timer.Stop()
		select {
		case <-ch:
		case <-timer.C:
			mu.Lock()
			turns, l2Out, faOut, ctrlOut := senderTurns, l2ToolOut, fullAccessL3Out, controlledL3Out
			rxPrompts := append([]string(nil), receiverUserPrompts...)
			mu.Unlock()
			t.Fatalf("timed out waiting for %s (senderTurns=%d l2Out=%q fullAccessOut=%q controlledOut=%q rxPrompts=%q)\nserver logs:\n%s",
				label, turns, l2Out, faOut, ctrlOut, rxPrompts, srv.CombinedLogs())
		}
	}
	waitDone(senderDoneCh, "sender full_access run completion")
	waitDone(receiverDoneCh, "receiver smart_auto run completion")

	// 1. Assert ZERO interactive cmd Inbox approval items were ever created.
	inResp, inBody := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/inbox", srv.APIToken, nil)
	if inResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/inbox = %d (%s)", inResp.StatusCode, string(inBody))
	}
	var inboxList struct {
		Items []struct {
			ID    string `json:"id"`
			Kind  string `json:"kind"`
			Title string `json:"title"`
		} `json:"items"`
	}
	if err := json.Unmarshal(inBody, &inboxList); err != nil {
		t.Fatalf("decode /v1/inbox: %v (%s)", err, string(inBody))
	}
	for _, it := range inboxList.Items {
		if it.Kind == "cmd" {
			t.Fatalf("full_access mode unexpectedly created interactive cmd Inbox approval item: %+v", it)
		}
	}

	// 2. Assert full_access executed without host L3 denial while controlled mode (smart_auto) hard-blocked L3.
	mu.Lock()
	gotL2Out := l2ToolOut
	gotFullAccessL3Out := fullAccessL3Out
	gotControlledL3Out := controlledL3Out
	gotRxPrompts := append([]string(nil), receiverUserPrompts...)
	mu.Unlock()

	if !strings.Contains(gotL2Out, "MAIL_SEND_EXIT=0") {
		t.Fatalf("expected L2 mail send under full_access to succeed, got:\n%s", gotL2Out)
	}
	faLower := strings.ToLower(gotFullAccessL3Out)
	if strings.Contains(faLower, "hard-blocked l3") || strings.Contains(faLower, "approval policy") {
		t.Fatalf("expected full_access NOT to be host-blocked by L3 guardrail, got:\n%s", gotFullAccessL3Out)
	}
	ctrlLower := strings.ToLower(gotControlledL3Out)
	if !strings.Contains(ctrlLower, "denied") && !strings.Contains(ctrlLower, "blocked") && !strings.Contains(ctrlLower, "l3") && !strings.Contains(ctrlLower, "vault") {
		t.Fatalf("expected L3 vault command to be hard-blocked under controlled smart_auto mode, got:\n%s", gotControlledL3Out)
	}

	// 3. Parse the created delegation session ID from `ello mail send --json` output
	//    and verify exact `from_session_id=<senderHomeSID>` in BOTH the recipient prompt
	//    and the persisted `/v1/sessions/:delegationSID/records` transcript.
	wantFromToken := "from_session_id=" + senderHomeSID
	wantFromBot := "from=" + senderBotID
	if len(gotRxPrompts) == 0 || !strings.Contains(gotRxPrompts[0], "[mail:task]") ||
		!strings.Contains(gotRxPrompts[0], wantFromBot) ||
		!strings.Contains(gotRxPrompts[0], wantFromToken) {
		t.Fatalf("recipient wakeup prompt missing %q / %q:\n%v", wantFromBot, wantFromToken, gotRxPrompts)
	}

	var mailSendJSON struct {
		WokeSessionID string `json:"woke_session_id"`
		Message       struct {
			ID            string `json:"id"`
			SwarmID       string `json:"swarm_id"`
			FromSessionID string `json:"from_session_id"`
		} `json:"message"`
	}
	if startIdx := strings.Index(gotL2Out, "{"); startIdx >= 0 {
		dec := json.NewDecoder(strings.NewReader(gotL2Out[startIdx:]))
		_ = dec.Decode(&mailSendJSON)
	}
	if mailSendJSON.WokeSessionID == "" {
		t.Fatalf("failed to extract woke_session_id from `ello mail send --json` output:\n%s", gotL2Out)
	}
	if mailSendJSON.Message.FromSessionID != senderHomeSID {
		t.Fatalf("mail message from_session_id=%q, want %q", mailSendJSON.Message.FromSessionID, senderHomeSID)
	}

	recResp, recBody := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/sessions/"+mailSendJSON.WokeSessionID+"/records", srv.APIToken, nil)
	if recResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/sessions/%s/records = %d (%s)", mailSendJSON.WokeSessionID, recResp.StatusCode, string(recBody))
	}
	wantHeader := fmt.Sprintf("[mail:task] from=%s msg_id=%s from_session_id=%s",
		senderBotID, mailSendJSON.Message.ID, senderHomeSID)
	if mailSendJSON.Message.SwarmID != "" {
		wantHeader = fmt.Sprintf("[mail:task] from=%s msg_id=%s swarm_id=%s from_session_id=%s",
			senderBotID, mailSendJSON.Message.ID, mailSendJSON.Message.SwarmID, senderHomeSID)
	}
	if !strings.Contains(string(recBody), wantHeader) {
		t.Fatalf("persisted recipient session records missing exact header %q:\n%s", wantHeader, string(recBody))
	}

	t.Logf("live compiled ello-server pid=%d verified full_access L2 auto-allow (0 cmd inbox items), L3 hard-block, and exact mail delivery header %q",
		srv.PID, wantHeader)
}

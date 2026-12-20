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

// TestL1NeedsYouWorkItemAskAndCommentAnswer compiles real ello-server and ello
// binaries in an isolated ELLO_HOME and verifies the unified Needs you flow:
//  1. `ello ask --item <id>` transitions the existing work item to needs_you,
//     records a kind="ask" comment + active_ask, and blocks waiting for an answer.
//  2. Posting a `plain: true` comment on `/v1/items/:id/comments` records a plain
//     timeline comment WITHOUT waking or resolving the pending ask.
//  3. Answering via `/v1/items/:id/comments` (`reply_to_ask_id` + `selected_option_id`)
//     atomically folds the ask -> answered, restores the work item -> in_progress,
//     and unblocks the live `ello ask` process with the selected choice.
//  4. `ello ask` WITHOUT `--item` or `--option` auto-creates a bound work item
//     with empty options (`[]`) and unblocks when answered with pure free text.
func TestL1NeedsYouWorkItemAskAndCommentAnswer(t *testing.T) {
	ctx := t.Context()

	var (
		mu         sync.Mutex
		turns      int
		toolOut1   string
		toolOut2   string
		doneCh     = make(chan struct{})
		doneOnce   sync.Once
		itemIDSeed string
	)

	buildAskCmd1 := func(itemID string) string {
		if runtime.GOOS == "windows" {
			return fmt.Sprintf(`ello ask --item %s --question "Pick rollout region" --option "US-West | Primary" --option "EU-Central | Secondary" --recommended 1 --wait --timeout 30 --json`, itemID)
		}
		return fmt.Sprintf(`ello ask --item %s --question "Pick rollout region" --option "US-West | Primary" --option "EU-Central | Secondary" --recommended 1 --wait --timeout 30 --json`, itemID)
	}
	askCmd2 := `ello ask --question "Provide custom release tag" --wait --timeout 30 --json`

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

		mu.Lock()
		turns++
		turn := turns
		targetItem := itemIDSeed
		for _, m := range reqPayload.Messages {
			if m.Role != "tool" {
				continue
			}
			var s string
			if str, ok := m.Content.(string); ok {
				s = str
			} else if raw, err := json.Marshal(m.Content); err == nil {
				s = string(raw)
			}
			switch m.ToolCallID {
			case "call_live_324_ask1":
				toolOut1 = s
			case "call_live_324_ask2":
				toolOut2 = s
			}
		}
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)

		var chunkBytes []byte
		switch turn {
		case 1:
			argsBytes, _ := json.Marshal(map[string]any{
				"command": buildAskCmd1(targetItem),
				"timeout": 45,
			})
			chunkBytes, _ = json.Marshal(map[string]any{
				"id":      "chatcmpl-live-324-1",
				"object":  "chat.completion.chunk",
				"created": 1,
				"model":   "local/live-324-check",
				"choices": []map[string]any{{
					"index": 0,
					"delta": map[string]any{
						"role": "assistant",
						"tool_calls": []map[string]any{{
							"index": 0,
							"id":    "call_live_324_ask1",
							"type":  "function",
							"function": map[string]any{
								"name":      "bash",
								"arguments": string(argsBytes),
							},
						}},
					},
					"finish_reason": "tool_calls",
				}},
			})
		case 2:
			argsBytes, _ := json.Marshal(map[string]any{
				"command": askCmd2,
				"timeout": 45,
			})
			chunkBytes, _ = json.Marshal(map[string]any{
				"id":      "chatcmpl-live-324-2",
				"object":  "chat.completion.chunk",
				"created": 2,
				"model":   "local/live-324-check",
				"choices": []map[string]any{{
					"index": 0,
					"delta": map[string]any{
						"role": "assistant",
						"tool_calls": []map[string]any{{
							"index": 0,
							"id":    "call_live_324_ask2",
							"type":  "function",
							"function": map[string]any{
								"name":      "bash",
								"arguments": string(argsBytes),
							},
						}},
					},
					"finish_reason": "tool_calls",
				}},
			})
		default:
			chunkBytes = []byte(`{"id":"chatcmpl-live-324-3","object":"chat.completion.chunk","created":3,"model":"local/live-324-check","choices":[{"index":0,"delta":{"role":"assistant","content":"live-324-done"},"finish_reason":"stop"}]}`)
			doneOnce.Do(func() { close(doneCh) })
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
  "default": "local/live-324-check",
  "base_url": %q,
  "api_key": "sk-local-live-324-test-key-123456",
  "models": [
    {"id": "local/live-324-check", "name": "Local Live 324 Check", "context": 128000, "output": 4096, "images": false, "efforts": []}
  ]
}`, llmServer.URL+"/v1")
	if err := os.WriteFile(filepath.Join(elloHome, "models.json"), []byte(modelsJSON), 0o600); err != nil {
		t.Fatalf("write models.json: %v", err)
	}

	srv := startLiveServer(t, liveServerOpts{
		HomeDir:  homeDir,
		ElloHome: elloHome,
	})

	botResp, botBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/bots", srv.APIToken, map[string]any{
		"name":                    "NeedsYouLiveBot",
		"role":                    "Live 324 Verifier",
		"default_harness_id":      "native",
		"default_model":           "local/live-324-check",
		"default_permission_mode": "full_access",
		"tools_config":            map[string]any{"terminal": true},
	})
	if botResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/bots = %d (%s)", botResp.StatusCode, string(botBody))
	}
	var botCreated struct {
		ID            string  `json:"id"`
		HomeSessionID *string `json:"home_session_id"`
	}
	if err := json.Unmarshal(botBody, &botCreated); err != nil || botCreated.HomeSessionID == nil {
		t.Fatalf("decode bot: %v (%s)", err, string(botBody))
	}

	wiResp, wiBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/items", srv.APIToken, map[string]any{
		"owner_bot_id": botCreated.ID,
		"session_id":   *botCreated.HomeSessionID,
		"title":        "Rollout regional cluster",
	})
	if wiResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/items = %d (%s)", wiResp.StatusCode, string(wiBody))
	}
	var wiCreated struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(wiBody, &wiCreated)
	mu.Lock()
	itemIDSeed = wiCreated.ID
	mu.Unlock()

	msgResp, msgBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/sessions/"+*botCreated.HomeSessionID+"/messages", srv.APIToken, map[string]any{
		"parts": []map[string]any{{"type": "text", "text": "Run both live ask checks"}},
	})
	if msgResp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /v1/sessions/:sid/messages = %d (%s)", msgResp.StatusCode, string(msgBody))
	}

	// Wait for ask #1 on wiCreated.ID to reach status=needs_you.
	var ask1CommentID string
	pollTicker1 := time.NewTicker(40 * time.Millisecond)
	defer pollTicker1.Stop()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		r, b := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/items/"+wiCreated.ID, srv.APIToken, nil)
		if r.StatusCode == http.StatusOK {
			var detail struct {
				Status    string `json:"status"`
				ActiveAsk *struct {
					CommentID string `json:"comment_id"`
				} `json:"active_ask"`
			}
			_ = json.Unmarshal(b, &detail)
			if detail.Status == "needs_you" && detail.ActiveAsk != nil && detail.ActiveAsk.CommentID != "" {
				ask1CommentID = detail.ActiveAsk.CommentID
				break
			}
		}
		<-pollTicker1.C
	}
	if ask1CommentID == "" {
		t.Fatalf("timed out waiting for live ask #1 on %s", wiCreated.ID)
	}

	// Send plain=true comment and verify item stays needs_you.
	plainResp, plainBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/items/"+wiCreated.ID+"/comments", srv.APIToken, map[string]any{
		"body":  "Plain comment while thinking",
		"plain": true,
	})
	if plainResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST plain comment = %d (%s)", plainResp.StatusCode, string(plainBody))
	}
	checkResp, checkBody := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/items/"+wiCreated.ID, srv.APIToken, nil)
	if checkResp.StatusCode != http.StatusOK || !strings.Contains(string(checkBody), `"status":"needs_you"`) {
		t.Fatalf("expected status=needs_you after plain comment, got %d (%s)", checkResp.StatusCode, string(checkBody))
	}

	// Answer ask #1 via POST /v1/items/:id/comments -> wakes ello ask #1.
	ans1Resp, ans1Body := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/items/"+wiCreated.ID+"/comments", srv.APIToken, map[string]any{
		"reply_to_ask_id":    ask1CommentID,
		"selected_option_id": "opt_1",
	})
	if ans1Resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST answer #1 = %d (%s)", ans1Resp.StatusCode, string(ans1Body))
	}

	// Wait for ask #2 (without --item or --option) to auto-create a second needs_you work item.
	var (
		autoItemID    string
		ask2CommentID string
	)
	pollTicker2 := time.NewTicker(40 * time.Millisecond)
	defer pollTicker2.Stop()
	deadline2 := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline2) {
		r, b := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/items?owner_bot_id="+botCreated.ID+"&status=needs_you", srv.APIToken, nil)
		if r.StatusCode == http.StatusOK {
			var page struct {
				Items []struct {
					ID        string `json:"id"`
					ActiveAsk *struct {
						CommentID string            `json:"comment_id"`
						Options   []json.RawMessage `json:"options"`
					} `json:"active_ask"`
				} `json:"items"`
			}
			_ = json.Unmarshal(b, &page)
			for _, it := range page.Items {
				if it.ID != wiCreated.ID && it.ActiveAsk != nil {
					if len(it.ActiveAsk.Options) != 0 {
						t.Fatalf("expected open-ended auto-created ask options=[], got %d", len(it.ActiveAsk.Options))
					}
					autoItemID = it.ID
					ask2CommentID = it.ActiveAsk.CommentID
					break
				}
			}
			if autoItemID != "" {
				break
			}
		}
		<-pollTicker2.C
	}
	if autoItemID == "" || ask2CommentID == "" {
		t.Fatalf("timed out waiting for auto-created work item from open-ended ello ask")
	}

	// Answer open-ended ask #2 with pure free-form text.
	ans2Resp, ans2Body := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/items/"+autoItemID+"/comments", srv.APIToken, map[string]any{
		"reply_to_ask_id": ask2CommentID,
		"body":            "v2026.12.20-rc1",
	})
	if ans2Resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST answer #2 = %d (%s)", ans2Resp.StatusCode, string(ans2Body))
	}

	select {
	case <-doneCh:
	case <-time.After(20 * time.Second):
		t.Fatalf("timed out waiting for turn completion after answering both live asks")
	}

	mu.Lock()
	gotOut1, gotOut2 := toolOut1, toolOut2
	mu.Unlock()
	if !strings.Contains(gotOut1, "US-West") || !strings.Contains(gotOut1, wiCreated.ID) {
		t.Fatalf("expected toolOut1 to contain US-West and %s, got:\n%s", wiCreated.ID, gotOut1)
	}
	if !strings.Contains(gotOut2, "v2026.12.20-rc1") || !strings.Contains(gotOut2, autoItemID) {
		t.Fatalf("expected toolOut2 to contain v2026.12.20-rc1 and %s, got:\n%s", autoItemID, gotOut2)
	}
}

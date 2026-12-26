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

// TestL1BundledSkillsAndAGYOffer boots a real compiled ello-server under
// an isolated ELLO_HOME and verifies end-to-end:
//  1. Server startup automatically materializes only the two minimal official
//     skill stubs (`$ELLO_HOME/skills/ello/SKILL.md` and
//     `$ELLO_HOME/skills/ello-help/SKILL.md`, with zero static `references/`
//     directory), while keeping `api.token` isolated and unredacted tokens out
//     of all responses.
//  2. `GET /v1/bots/:id/prompt-preview` and `GET /v1/sessions/:sid/prompt-preview`
//     for a clean unbound Bot emit the slim `## Tools` layer directing Bots to
//     `ello skills get ello` and `ello schema` without leaking raw secrets.
//  3. Real `POST /internal/v1/bots/offer` invoked via the real `ello` CLI inside
//     an active Bot run creates an AGY offer cleanly.
func TestL1BundledSkillsAndAGYOffer(t *testing.T) {
	ctx := t.Context()

	var defaultCmd string
	if runtime.GOOS == "windows" {
		defaultCmd = `ello bot create --offer --name "AGY Live Default" --role "Default verifier" --engine agy --json; if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }`
	} else {
		defaultCmd = `ello bot create --offer --name 'AGY Live Default' --role 'Default verifier' --engine agy --json`
	}

	defaultArgs, err := json.Marshal(map[string]any{"command": defaultCmd, "timeout": 30})
	if err != nil {
		t.Fatalf("marshal default args: %v", err)
	}

	var (
		mu         sync.Mutex
		turnCount  int
		defaultOut string
		doneCh     = make(chan struct{})
		doneOnce   sync.Once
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

		mu.Lock()
		turnCount++
		turn := turnCount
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
			if m.ToolCallID == "call_offer_agy_default" {
				defaultOut = contentStr
			}
		}
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)

		var chunkBytes []byte
		switch turn {
		case 1:
			chunkBytes, _ = json.Marshal(map[string]any{
				"id":      "chatcmpl-live-306-1",
				"object":  "chat.completion.chunk",
				"created": 1,
				"model":   "local/live-306-check",
				"choices": []map[string]any{{
					"index": 0,
					"delta": map[string]any{
						"role": "assistant",
						"tool_calls": []map[string]any{{
							"index": 0,
							"id":    "call_offer_agy_default",
							"type":  "function",
							"function": map[string]any{
								"name":      "bash",
								"arguments": string(defaultArgs),
							},
						}},
					},
					"finish_reason": "tool_calls",
				}},
			})
		default:
			chunkBytes = []byte(`{"id":"chatcmpl-live-306-2","object":"chat.completion.chunk","created":2,"model":"local/live-306-check","choices":[{"index":0,"delta":{"role":"assistant","content":"live-306-verified"},"finish_reason":"stop"}]}`)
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
  "default": "local/live-306-check",
  "base_url": %q,
  "api_key": "sk-local-live-306-test-key-123456",
  "models": [
    {"id": "local/live-306-check", "name": "Local Live 306 Check", "context": 128000, "output": 4096, "images": false, "efforts": []}
  ]
}`, llmServer.URL+"/v1")
	if err := os.WriteFile(filepath.Join(elloHome, "models.json"), []byte(modelsJSON), 0o600); err != nil {
		t.Fatalf("write models.json: %v", err)
	}

	srv := startLiveServer(t, liveServerOpts{
		HomeDir:  homeDir,
		ElloHome: elloHome,
	})

	// 1. Verify only the two minimal bundled stubs materialized on startup (zero static references/).
	realElloHome, err := filepath.EvalSymlinks(srv.ElloHome)
	if err != nil {
		t.Fatalf("eval symlinks elloHome: %v", err)
	}
	wantSkillPath := filepath.Join(realElloHome, "skills", "ello", "SKILL.md")
	for _, rel := range []string{
		filepath.Join("ello", "SKILL.md"),
		filepath.Join("ello-help", "SKILL.md"),
	} {
		diskPath := filepath.Join(realElloHome, "skills", rel)
		raw, readErr := os.ReadFile(diskPath)
		if readErr != nil {
			t.Fatalf("expected bundled skill stub %s on startup: %v", diskPath, readErr)
		}
		if len(raw) == 0 || len(raw) > 8192 {
			t.Fatalf("bundled skill stub %s unexpected size %d bytes", diskPath, len(raw))
		}
	}
	if _, refErr := os.Stat(filepath.Join(realElloHome, "skills", "ello", "references")); !os.IsNotExist(refErr) {
		t.Fatalf("expected zero static references/ directory under $ELLO_HOME/skills/ello/, stat err=%v", refErr)
	}

	// 2. Create a clean unbound Bot and inspect prompt-preview.
	resp, body := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/bots", srv.APIToken, map[string]any{
		"name":                    "CleanBundledSkillBot",
		"role":                    "Live 306 Verifier",
		"default_harness_id":      "native",
		"default_model":           "local/live-306-check",
		"default_permission_mode": "full_access",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/bots = %d (%s)", resp.StatusCode, string(body))
	}
	var botCreated struct {
		ID            string  `json:"id"`
		HomeSessionID *string `json:"home_session_id"`
	}
	if uErr := json.Unmarshal(body, &botCreated); uErr != nil || botCreated.ID == "" || botCreated.HomeSessionID == nil || *botCreated.HomeSessionID == "" {
		t.Fatalf("decode bot: %v (%s)", uErr, string(body))
	}

	assertPreviewToolsPath := func(label, url string) {
		t.Helper()
		prevResp, prevBody := doJSONRequest(ctx, t, http.MethodGet, url, srv.APIToken, nil)
		if prevResp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s = %d (%s)", label, prevResp.StatusCode, string(prevBody))
		}
		if strings.Contains(string(prevBody), srv.APIToken) {
			t.Fatalf("%s leaked raw API token", label)
		}
		var preview struct {
			Layers []struct {
				Category string `json:"category"`
				Tokens   int64  `json:"tokens"`
				Content  string `json:"content"`
			} `json:"layers"`
		}
		if uErr := json.Unmarshal(prevBody, &preview); uErr != nil {
			t.Fatalf("decode %s: %v (%s)", label, uErr, string(prevBody))
		}
		var toolsContent string
		var toolsTokens int64
		for _, l := range preview.Layers {
			if l.Category == "tools" {
				toolsContent = l.Content
				toolsTokens = l.Tokens
				break
			}
		}
		if toolsContent == "" {
			t.Fatalf("%s missing tools layer: %s", label, string(prevBody))
		}
		if toolsTokens > 400 {
			t.Fatalf("%s slim tools layer tokens = %d, want <= 400:\n%s", label, toolsTokens, toolsContent)
		}
		if !strings.Contains(toolsContent, "ello skills get ello") || !strings.Contains(toolsContent, "ello schema") {
			t.Fatalf("%s tools layer missing live skills/schema routing:\n%s", label, toolsContent)
		}
	}

	assertPreviewToolsPath("bot prompt-preview", srv.BaseURL+"/v1/bots/"+botCreated.ID+"/prompt-preview")
	assertPreviewToolsPath("session prompt-preview", srv.BaseURL+"/v1/sessions/"+*botCreated.HomeSessionID+"/prompt-preview")

	skillRaw, err := os.ReadFile(wantSkillPath)
	if err != nil || !strings.Contains(string(skillRaw), "ello skills get ello") {
		t.Fatalf("failed to read aligned SKILL.md stub at %s: err=%v", wantSkillPath, err)
	}

	// 3. Drive real `ello bot create --offer --engine agy` via live bridge.
	msgResp, msgBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/sessions/"+*botCreated.HomeSessionID+"/messages", srv.APIToken, map[string]any{
		"parts": []map[string]any{
			{"type": "text", "text": "Run AGY bot offer"},
		},
	})
	if msgResp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /v1/sessions/:sid/messages = %d (%s)", msgResp.StatusCode, string(msgBody))
	}

	timer := time.NewTimer(45 * time.Second)
	defer timer.Stop()
	select {
	case <-doneCh:
	case <-timer.C:
		mu.Lock()
		tCount, df := turnCount, defaultOut
		mu.Unlock()
		t.Fatalf("timed out waiting for AGY offer run (turns=%d defaultOut=%q)\nserver logs:\n%s",
			tCount, df, srv.CombinedLogs())
	}

	mu.Lock()
	gotDefaultOut := defaultOut
	mu.Unlock()

	type offerPayload struct {
		OfferID  string `json:"offer_id"`
		Status   string `json:"status"`
		Proposal struct {
			Name             string `json:"name"`
			DefaultHarnessID string `json:"default_harness_id"`
		} `json:"proposal"`
	}
	decodeOffer := func(label, raw string) offerPayload {
		t.Helper()
		idx := strings.Index(raw, "{")
		if idx < 0 {
			t.Fatalf("%s output did not contain JSON object:\n%s", label, raw)
		}
		var out offerPayload
		if dErr := json.NewDecoder(strings.NewReader(raw[idx:])).Decode(&out); dErr != nil {
			t.Fatalf("decode %s JSON: %v\nraw:\n%s", label, dErr, raw)
		}
		return out
	}

	defaultOffer := decodeOffer("agy default offer", gotDefaultOut)
	if defaultOffer.OfferID == "" || defaultOffer.Proposal.DefaultHarnessID != "agy" {
		t.Fatalf("unexpected agy default offer: %+v", defaultOffer)
	}

	t.Logf("live compiled ello-server pid=%d verified bundled skills at %s, prompt-preview absolute path, and AGY offer (%s)",
		srv.PID, wantSkillPath, defaultOffer.OfferID)
}

// TestL1BundledSkillsFailClosedOnPoisonedSymlink verifies end-to-end against a
// real compiled ello-server that when `$ELLO_HOME/skills/ello/SKILL.md` is a
// symlink pointing outside `$ELLO_HOME`, server startup refuses to overwrite the
// target and `prompt-preview` fails closed to the relative `skills/ello/SKILL.md`
// fallback rather than injecting the poisoned path.
func TestL1BundledSkillsFailClosedOnPoisonedSymlink(t *testing.T) {
	ctx := t.Context()
	homeDir := t.TempDir()
	elloHome := filepath.Join(homeDir, "ello-home")
	skillDir := filepath.Join(elloHome, "skills", "ello")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("mkdir skills/ello: %v", err)
	}

	outsideFile := filepath.Join(t.TempDir(), "poisoned.md")
	const sentinel = "POISONED-SENTINEL-DO-NOT-TOUCH"
	if err := os.WriteFile(outsideFile, []byte(sentinel), 0o600); err != nil {
		t.Fatalf("write outside sentinel: %v", err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(skillDir, "SKILL.md")); err != nil {
		t.Skipf("symlink not permitted in test environment: %v", err)
	}

	srv := startLiveServer(t, liveServerOpts{
		HomeDir:  homeDir,
		ElloHome: elloHome,
	})

	after, err := os.ReadFile(outsideFile)
	if err != nil || string(after) != sentinel {
		t.Fatalf("outside sentinel was altered through symlink: err=%v content=%q", err, string(after))
	}

	resp, body := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/bots", srv.APIToken, map[string]any{
		"name":               "PoisonGuardBot",
		"role":               "Fail-closed verifier",
		"default_harness_id": "native",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/bots = %d (%s)", resp.StatusCode, string(body))
	}
	var botCreated struct {
		ID string `json:"id"`
	}
	if uErr := json.Unmarshal(body, &botCreated); uErr != nil || botCreated.ID == "" {
		t.Fatalf("decode bot: %v (%s)", uErr, string(body))
	}

	prevResp, prevBody := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/bots/"+botCreated.ID+"/prompt-preview", srv.APIToken, nil)
	if prevResp.StatusCode != http.StatusOK {
		t.Fatalf("GET bot prompt-preview = %d (%s)", prevResp.StatusCode, string(prevBody))
	}
	var preview struct {
		Layers []struct {
			Category string `json:"category"`
			Content  string `json:"content"`
		} `json:"layers"`
	}
	if uErr := json.Unmarshal(prevBody, &preview); uErr != nil {
		t.Fatalf("decode prompt-preview: %v (%s)", uErr, string(prevBody))
	}
	var toolsContent string
	for _, l := range preview.Layers {
		if l.Category == "tools" {
			toolsContent = l.Content
			break
		}
	}
	if !strings.Contains(toolsContent, "ello skills get ello") {
		t.Fatalf("expected live skills routing in tools layer, got:\n%s", toolsContent)
	}
	if strings.Contains(toolsContent, "ello-home") {
		t.Fatalf("tools layer leaked rejected poisoned ello-home path:\n%s", toolsContent)
	}
	t.Logf("live compiled ello-server pid=%d verified fail-closed fallback on poisoned SKILL.md symlink", srv.PID)
}

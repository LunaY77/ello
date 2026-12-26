//go:build live_l1

package live_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestL1ManagedWorktreeHTMLPreview compiles real ello-server and ello binaries
// and verifies end-to-end against a live daemon that:
//  1. A managed child worktree created under $ELLO_HOME/worktrees/<project_id>/<branch>
//     can preview its local preview.html via POST /internal/v1/workbench/browser/open
//     and emits a live `workbench.command` SSE event with a file:// URI.
//  2. Sensitive $ELLO_HOME paths (bots/<id>/evil.html), ELLO_CHAT_SCRATCH_DIR
//     (scratch.html), and symlink escapes inside the managed worktree remain
//     strictly rejected by the live server.
func TestL1ManagedWorktreeHTMLPreview(t *testing.T) {
	ctx := t.Context()

	var (
		mu              sync.Mutex
		turnNum         int
		openAllowedOut  string
		openBotEvilOut  string
		openScratchOut  string
		openEscapeOut   string
		cmdAllowed      string
		cmdBotEvil      string
		cmdScratch      string
		cmdEscape       string
		hasSymlinkCheck bool
		doneCh          = make(chan struct{})
		doneOnce        sync.Once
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
		turnNum++
		curTurn := turnNum
		for _, m := range reqPayload.Messages {
			if m.Role != "tool" {
				continue
			}
			var contentStr string
			if s, ok := m.Content.(string); ok {
				contentStr = s
			} else if raw, err := json.Marshal(m.Content); err == nil {
				contentStr = string(raw)
			}
			switch m.ToolCallID {
			case "call_wb_allowed":
				openAllowedOut = contentStr
			case "call_wb_bot_evil":
				openBotEvilOut = contentStr
			case "call_wb_scratch":
				openScratchOut = contentStr
			case "call_wb_escape":
				openEscapeOut = contentStr
			}
		}
		aCmd, bCmd, sCmd, eCmd, runSym := cmdAllowed, cmdBotEvil, cmdScratch, cmdEscape, hasSymlinkCheck
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)

		emitToolCall := func(id, command string) {
			argsBytes, _ := json.Marshal(map[string]any{"command": command, "timeout": 30})
			chunkBytes, _ := json.Marshal(map[string]any{
				"id":      "chatcmpl-live-315-" + id,
				"object":  "chat.completion.chunk",
				"created": curTurn,
				"model":   "local/live-315-check",
				"choices": []map[string]any{
					{
						"index": 0,
						"delta": map[string]any{
							"role": "assistant",
							"tool_calls": []map[string]any{
								{
									"index": 0,
									"id":    id,
									"type":  "function",
									"function": map[string]any{
										"name":      "bash",
										"arguments": string(argsBytes),
									},
								},
							},
						},
						"finish_reason": "tool_calls",
					},
				},
			})
			_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", chunkBytes)
			if flusher != nil {
				flusher.Flush()
			}
		}

		switch {
		case curTurn == 1:
			emitToolCall("call_wb_allowed", aCmd)
		case curTurn == 2:
			emitToolCall("call_wb_bot_evil", bCmd)
		case curTurn == 3:
			emitToolCall("call_wb_scratch", sCmd)
		case curTurn == 4 && runSym:
			emitToolCall("call_wb_escape", eCmd)
		default:
			chunk := `{"id":"chatcmpl-live-315-done","object":"chat.completion.chunk","created":9,"model":"local/live-315-check","choices":[{"index":0,"delta":{"role":"assistant","content":"live-315-verified"},"finish_reason":"stop"}]}`
			doneOnce.Do(func() { close(doneCh) })
			_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", chunk)
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	defer llmServer.Close()

	homeDir := t.TempDir()
	elloHome := filepath.Join(homeDir, "ello-home")
	repoDir := filepath.Join(homeDir, "demo-repo")
	if err := os.MkdirAll(elloHome, 0o700); err != nil {
		t.Fatalf("mkdir elloHome: %v", err)
	}
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatalf("mkdir repoDir: %v", err)
	}
	initGitRepo(t, repoDir, homeDir, elloHome)

	modelsJSON := fmt.Sprintf(`{
  "default": "local/live-315-check",
  "base_url": %q,
  "api_key": "sk-local-live-315-test-key-123456",
  "models": [
    {"id": "local/live-315-check", "name": "Local Live 315 Check", "context": 128000, "output": 4096, "images": false, "efforts": []}
  ]
}`, llmServer.URL+"/v1")
	if err := os.WriteFile(filepath.Join(elloHome, "models.json"), []byte(modelsJSON), 0o600); err != nil {
		t.Fatalf("write models.json: %v", err)
	}

	srv := startLiveServer(t, liveServerOpts{
		HomeDir:  homeDir,
		ElloHome: elloHome,
	})

	// 1. Register project and create managed child worktree under $ELLO_HOME/worktrees/<project_id>/.
	projResp, projBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/projects", srv.APIToken, map[string]any{
		"name":      "L1 Managed Preview Project",
		"root_path": repoDir,
	})
	if projResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/projects = %d (%s)", projResp.StatusCode, string(projBody))
	}
	var proj struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(projBody, &proj); err != nil || proj.ID == "" {
		t.Fatalf("decode project: %v (%s)", err, string(projBody))
	}

	wtResp, wtBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/projects/"+proj.ID+"/worktrees", srv.APIToken, map[string]any{
		"branch": "feat/html-preview-live",
	})
	if wtResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/projects/%s/worktrees = %d (%s)", proj.ID, wtResp.StatusCode, string(wtBody))
	}
	var wtWrap struct {
		Worktree struct {
			ID   string `json:"id"`
			Path string `json:"path"`
		} `json:"worktree"`
	}
	if err := json.Unmarshal(wtBody, &wtWrap); err != nil || wtWrap.Worktree.ID == "" || wtWrap.Worktree.Path == "" {
		t.Fatalf("decode worktree: %v (%s)", err, string(wtBody))
	}
	wt := wtWrap.Worktree

	realElloHome, err := filepath.EvalSymlinks(elloHome)
	if err != nil {
		realElloHome = elloHome
	}
	realWTPath, err := filepath.EvalSymlinks(wt.Path)
	if err != nil {
		realWTPath = wt.Path
	}
	wantManagedPrefix := filepath.Join(realElloHome, "worktrees", proj.ID) + string(filepath.Separator)
	if !strings.HasPrefix(realWTPath, wantManagedPrefix) {
		t.Fatalf("managed worktree path %q does not live under %q", realWTPath, wantManagedPrefix)
	}

	// 2. Create Bot and project-bound session attached to the managed worktree.
	botResp, botBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/bots", srv.APIToken, map[string]any{
		"name":                    "ManagedPreviewBot",
		"role":                    "L1 Managed Preview Verifier",
		"default_harness_id":      "native",
		"default_model":           "local/live-315-check",
		"default_permission_mode": "full_access",
	})
	if botResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/bots = %d (%s)", botResp.StatusCode, string(botBody))
	}
	var bot struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(botBody, &bot); err != nil || bot.ID == "" {
		t.Fatalf("decode bot: %v (%s)", err, string(botBody))
	}

	sessResp, sessBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/sessions", srv.APIToken, map[string]any{
		"bot_id":      bot.ID,
		"project_id":  proj.ID,
		"worktree_id": wt.ID,
		"title":       "Managed Worktree Preview Session",
	})
	if sessResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/sessions = %d (%s)", sessResp.StatusCode, string(sessBody))
	}
	var sess struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(sessBody, &sess); err != nil || sess.ID == "" {
		t.Fatalf("decode session: %v (%s)", err, string(sessBody))
	}

	// 3. Seed preview.html inside managed worktree + adversarial files outside it.
	previewPath := filepath.Join(wt.Path, "preview.html")
	if err := os.WriteFile(previewPath, []byte("<!doctype html><h1>Managed WT Preview</h1>"), 0o600); err != nil {
		t.Fatalf("write preview.html: %v", err)
	}
	botEvilDir := filepath.Join(elloHome, "bots", bot.ID)
	if err := os.MkdirAll(botEvilDir, 0o755); err != nil {
		t.Fatalf("mkdir botEvilDir: %v", err)
	}
	botEvilPath := filepath.Join(botEvilDir, "evil.html")
	if err := os.WriteFile(botEvilPath, []byte("<h1>bot evil</h1>"), 0o600); err != nil {
		t.Fatalf("write bot evil.html: %v", err)
	}
	scratchDir := sessionScratchDir(elloHome, sess.ID)
	if err := os.MkdirAll(scratchDir, 0o755); err != nil {
		t.Fatalf("mkdir scratchDir: %v", err)
	}
	scratchPath := filepath.Join(scratchDir, "scratch.html")
	if err := os.WriteFile(scratchPath, []byte("<h1>scratch</h1>"), 0o600); err != nil {
		t.Fatalf("write scratch.html: %v", err)
	}
	escapePath := filepath.Join(wt.Path, "escape.html")
	symOK := os.Symlink(botEvilPath, escapePath) == nil

	probeBin := buildWorkbenchBrowserProbe(t)
	buildCheckCmd := func(target, label string) string {
		if runtime.GOOS == "windows" {
			return fmt.Sprintf(`& %q %q; [Console]::WriteLine("%s_EXIT=$LASTEXITCODE")`, probeBin, target, label)
		}
		return fmt.Sprintf(`%q %q; printf '\n%s_EXIT=%%d\n' "$?"`, probeBin, target, label)
	}

	mu.Lock()
	cmdAllowed = buildCheckCmd("preview.html", "ALLOWED")
	cmdBotEvil = buildCheckCmd(botEvilPath, "BOT_EVIL")
	cmdScratch = buildCheckCmd(scratchPath, "SCRATCH")
	cmdEscape = buildCheckCmd("escape.html", "ESCAPE")
	hasSymlinkCheck = symOK
	mu.Unlock()

	// 4. Attach to live session SSE stream to verify workbench.command broadcast.
	ticket := issueStreamTicket(ctx, t, srv, "session")
	streamURL := fmt.Sprintf("%s/v1/sessions/%s/stream?ticket=%s", srv.BaseURL, sess.ID, ticket)
	stream, status, raw := openSSEStream(ctx, t, streamURL, "")
	if status != http.StatusOK {
		t.Fatalf("open session SSE = %d (%s)", status, string(raw))
	}
	defer stream.Close()

	// 5. Trigger a live run executing `ello space browser open`.
	sendResp, sendBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/sessions/"+sess.ID+"/messages", srv.APIToken, map[string]any{
		"parts": []map[string]any{
			{"type": "text", "text": "Open preview.html and verify security boundaries"},
		},
	})
	if sendResp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /v1/sessions/%s/messages = %d (%s)", sess.ID, sendResp.StatusCode, string(sendBody))
	}

	// Read SSE until we observe workbench.command for preview.html.
	sawWorkbenchCmd := false
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) && !sawWorkbenchCmd {
		ev, nextErr := stream.Next(5 * time.Second)
		if nextErr != nil {
			continue
		}
		if ev.Event == "workbench.command" &&
			strings.Contains(ev.Data, `"action":"open_tab"`) &&
			strings.Contains(ev.Data, `"tab_kind":"browser"`) &&
			strings.Contains(ev.Data, "preview.html") {
			sawWorkbenchCmd = true
		}
	}

	timer := time.NewTimer(45 * time.Second)
	defer timer.Stop()
	select {
	case <-doneCh:
	case <-timer.C:
		t.Fatalf("timed out waiting for L1 managed worktree preview run\nserver logs:\n%s", srv.CombinedLogs())
	}

	if !sawWorkbenchCmd {
		t.Fatalf("missing live workbench.command SSE event for preview.html\nserver logs:\n%s", srv.CombinedLogs())
	}

	mu.Lock()
	gotAllowed := openAllowedOut
	gotBotEvil := openBotEvilOut
	gotScratch := openScratchOut
	gotEscape := openEscapeOut
	mu.Unlock()

	if !strings.Contains(gotAllowed, "ALLOWED_EXIT=0") ||
		(!strings.Contains(gotAllowed, `"ok": true`) && !strings.Contains(gotAllowed, `"ok":true`)) ||
		!strings.Contains(gotAllowed, "preview.html") {
		t.Fatalf("managed worktree preview.html unexpectedly failed: %s", gotAllowed)
	}
	if strings.Contains(gotBotEvil, "BOT_EVIL_EXIT=0") {
		t.Fatalf("$ELLO_HOME/bots/.../evil.html was unexpectedly allowed: %s", gotBotEvil)
	}
	if strings.Contains(gotScratch, "SCRATCH_EXIT=0") {
		t.Fatalf("scratchDir/scratch.html was unexpectedly allowed: %s", gotScratch)
	}
	if symOK && strings.Contains(gotEscape, "ESCAPE_EXIT=0") {
		t.Fatalf("symlink escape.html was unexpectedly allowed: %s", gotEscape)
	}

	t.Logf("L1 verified: server PID=%d, managed worktree=%s, allowed output=%s", srv.PID, realWTPath, strings.TrimSpace(gotAllowed))
	srv.Stop(t)
}

func buildWorkbenchBrowserProbe(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	src := `package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
)

func main() {
	if len(os.Args) < 2 {
		os.Exit(2)
	}
	payload, _ := json.Marshal(map[string]any{"url": os.Args[1]})
	req, err := http.NewRequest(http.MethodPost, os.Getenv("ELLO_INTERNAL_URL")+"/internal/v1/workbench/browser/open", bytes.NewReader(payload))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+os.Getenv("ELLO_RUN_TOKEN"))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	fmt.Println(string(body))
	if resp.StatusCode >= 400 {
		os.Exit(1)
	}
}
`
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(src), 0o600); err != nil {
		t.Fatalf("write probe main.go: %v", err)
	}
	binName := "wb-browser-probe"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	outPath := filepath.Join(dir, binName)
	cmd := exec.Command("go", "build", "-o", outPath, filepath.Join(dir, "main.go"))
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build workbench browser probe: %v\n%s", err, string(out))
	}
	return outPath
}

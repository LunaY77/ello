//go:build live_l1

package live_test

import (
	"bytes"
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

// TestL1BundledElloCLIBareCommandInNativeBash compiles real ello-server and
// ello binaries into the same temporary directory (not on global PATH), starts
// ello-server under a minimal PATH where bare `ello` is absent, and executes a
// real Native session run whose Bash tool runs bare `ello version --json` and
// `ello items list --json` against the live Internal Agent Bridge while
// redacting ELLO_RUN_TOKEN.
func TestL1BundledElloCLIBareCommandInNativeBash(t *testing.T) {
	ctx := t.Context()

	var minPath string
	var bashCmd string
	if runtime.GOOS == "windows" {
		sysRoot := os.Getenv("SystemRoot")
		if sysRoot == "" {
			sysRoot = `C:\Windows`
		}
		minPath = strings.Join([]string{
			filepath.Join(sysRoot, "System32"),
			sysRoot,
			filepath.Join(sysRoot, "System32", "WindowsPowerShell", "v1.0"),
		}, string(os.PathListSeparator))
		// Use [Console]::WriteLine instead of Write-Output so Windows PowerShell 5.1
		// under an isolated empty LOCALAPPDATA skips cold ModuleAnalysisCache scans.
		bashCmd = `ello version --json; if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }; ello items list --json; if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }; [Console]::WriteLine('ITEMS_EXIT=0'); [Console]::WriteLine('CLI=' + $env:ELLO_CLI_COMMAND); [Console]::WriteLine('TOK=' + $env:ELLO_RUN_TOKEN)`
	} else {
		minPath = "/usr/bin:/bin"
		// Confirm bare `ello` does NOT exist on minimal PATH before booting ello-server.
		whichCmd := exec.CommandContext(ctx, "/bin/sh", "-c", "command -v ello")
		whichCmd.Env = []string{"PATH=" + minPath}
		if out, err := whichCmd.CombinedOutput(); err == nil {
			t.Fatalf("expected bare `ello` to be absent on minimal PATH=%s, but found: %s", minPath, strings.TrimSpace(string(out)))
		}
		bashCmd = `ello version --json && ello items list --json && printf 'ITEMS_EXIT=0\nCLI=%s\nTOK=%s\n' "$ELLO_CLI_COMMAND" "$ELLO_RUN_TOKEN"`
	}

	toolArgsBytes, err := json.Marshal(map[string]any{
		"command": bashCmd,
		"timeout": 45,
	})
	if err != nil {
		t.Fatalf("marshal bash args: %v", err)
	}
	toolArgsStr := string(toolArgsBytes)

	var (
		mu         sync.Mutex
		turnCount  int
		toolResult string
		doneCh     = make(chan struct{})
		doneOnce   sync.Once
	)

	llmServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		turnCount++
		turn := turnCount
		if turn >= 2 {
			var reqPayload struct {
				Messages []struct {
					Role    string `json:"role"`
					Content any    `json:"content"`
				} `json:"messages"`
			}
			if uErr := json.Unmarshal(body, &reqPayload); uErr == nil {
				for _, m := range reqPayload.Messages {
					if m.Role == "tool" {
						if s, ok := m.Content.(string); ok {
							toolResult += s
						} else if raw, mErr := json.Marshal(m.Content); mErr == nil {
							toolResult += string(raw)
						}
					}
				}
			}
		}
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)

		if turn == 1 {
			chunk1, _ := json.Marshal(map[string]any{
				"id":      "chatcmpl-live-294-1",
				"object":  "chat.completion.chunk",
				"created": 1,
				"model":   "local/live-cli-check",
				"choices": []map[string]any{
					{
						"index": 0,
						"delta": map[string]any{
							"role": "assistant",
							"tool_calls": []map[string]any{
								{
									"index": 0,
									"id":    "call_live_bash_1",
									"type":  "function",
									"function": map[string]any{
										"name":      "bash",
										"arguments": toolArgsStr,
									},
								},
							},
						},
						"finish_reason": "tool_calls",
					},
				},
			})
			_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", chunk1)
			if flusher != nil {
				flusher.Flush()
			}
			return
		}

		chunk2 := `{"id":"chatcmpl-live-294-2","object":"chat.completion.chunk","created":2,"model":"local/live-cli-check","choices":[{"index":0,"delta":{"role":"assistant","content":"live-cli-verified"},"finish_reason":"stop"}]}`
		_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", chunk2)
		if flusher != nil {
			flusher.Flush()
		}
		doneOnce.Do(func() { close(doneCh) })
	}))
	defer llmServer.Close()

	homeDir := t.TempDir()
	elloHome := filepath.Join(homeDir, "ello-home")
	if err := os.MkdirAll(elloHome, 0o700); err != nil {
		t.Fatalf("mkdir elloHome: %v", err)
	}
	modelsJSON := fmt.Sprintf(`{
  "default": "local/live-cli-check",
  "base_url": %q,
  "api_key": "sk-local-live-294-test-key-123456",
  "models": [
    {"id": "local/live-cli-check", "name": "Local Live CLI Check", "context": 128000, "output": 4096, "images": false, "efforts": []}
  ]
}`, llmServer.URL+"/v1")
	if err := os.WriteFile(filepath.Join(elloHome, "models.json"), []byte(modelsJSON), 0o600); err != nil {
		t.Fatalf("write models.json: %v", err)
	}

	srv := startLiveServer(t, liveServerOpts{
		HomeDir:  homeDir,
		ElloHome: elloHome,
		ExtraEnv: map[string]string{
			"PATH":             minPath,
			"ELLO_CLI_BIN":     "",
			"ELLO_CLI_COMMAND": "",
		},
	})

	resp, body := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/bots", srv.APIToken, map[string]any{
		"name":                    "LiveBundledCLIBot",
		"role":                    "CLI Path Verifier",
		"default_harness_id":      "native",
		"default_model":           "local/live-cli-check",
		"default_permission_mode": "accept_edits",
		"tools_config": map[string]any{
			"terminal": true,
		},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/bots = %d (%s)", resp.StatusCode, string(body))
	}
	var botCreated struct {
		ID            string  `json:"id"`
		HomeSessionID *string `json:"home_session_id"`
	}
	if err := json.Unmarshal(body, &botCreated); err != nil || botCreated.ID == "" || botCreated.HomeSessionID == nil || *botCreated.HomeSessionID == "" {
		t.Fatalf("decode bot: %v (%s)", err, string(body))
	}

	sendResp, sendBody := doJSONRequest(ctx, t, http.MethodPost, srv.BaseURL+"/v1/sessions/"+*botCreated.HomeSessionID+"/messages", srv.APIToken, map[string]any{
		"parts": []map[string]any{
			{"type": "text", "text": "Run bare ello CLI check"},
		},
	})
	if sendResp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /v1/sessions/:sid/messages = %d (%s)", sendResp.StatusCode, string(sendBody))
	}

	// Approve any pending interactive bash Inbox item while waiting for completion.
	deadline := time.NewTimer(55 * time.Second)
	defer deadline.Stop()
	poll := time.NewTicker(100 * time.Millisecond)
	defer poll.Stop()
	resolvedIDs := make(map[string]struct{})
	for {
		select {
		case <-doneCh:
			goto completed
		case <-deadline.C:
			mu.Lock()
			turns := turnCount
			gotOut := toolResult
			mu.Unlock()
			t.Fatalf("timed out waiting for Native bash run (turns=%d toolOut=%q)\nserver logs:\n%s",
				turns, gotOut, srv.CombinedLogs())
		case <-poll.C:
			inResp, inBody := doJSONRequest(ctx, t, http.MethodGet, srv.BaseURL+"/v1/inbox?status=pending", srv.APIToken, nil)
			if inResp.StatusCode != http.StatusOK {
				continue
			}
			var list struct {
				Items []struct {
					ID       string          `json:"id"`
					Kind     string          `json:"kind"`
					ArgsHash string          `json:"args_hash"`
					Payload  json.RawMessage `json:"payload"`
				} `json:"items"`
			}
			if uErr := json.Unmarshal(inBody, &list); uErr != nil {
				continue
			}
			for _, item := range list.Items {
				if item.Kind != "cmd" {
					continue
				}
				if _, seen := resolvedIDs[item.ID]; seen {
					continue
				}
				resolvedIDs[item.ID] = struct{}{}
				resolveBody := map[string]any{
					"kind":     "cmd",
					"decision": "allow",
				}
				argsHash := item.ArgsHash
				if argsHash == "" {
					var p struct {
						ArgsHash string `json:"args_hash"`
					}
					if uErr := json.Unmarshal(item.Payload, &p); uErr == nil {
						argsHash = p.ArgsHash
					}
				}
				if argsHash != "" {
					resolveBody["expected_args_hash"] = argsHash
				}
				rawResolve, _ := json.Marshal(resolveBody)
				rReq, rErr := http.NewRequestWithContext(ctx, http.MethodPost, srv.BaseURL+"/v1/inbox/"+item.ID+"/resolve", bytes.NewReader(rawResolve))
				if rErr != nil {
					t.Fatalf("new resolve request: %v", rErr)
				}
				rReq.Header.Set("Authorization", "Bearer "+srv.APIToken)
				rReq.Header.Set("Content-Type", "application/json")
				rReq.Header.Set("Idempotency-Key", "live-294-"+item.ID)
				rResp, rErr := http.DefaultClient.Do(rReq)
				if rErr != nil {
					t.Fatalf("do resolve request: %v", rErr)
				}
				rBody, _ := io.ReadAll(rResp.Body)
				_ = rResp.Body.Close()
				if rResp.StatusCode != http.StatusOK {
					t.Fatalf("resolve pending cmd inbox item %s = %d (%s)", item.ID, rResp.StatusCode, string(rBody))
				}
			}
		}
	}
completed:

	mu.Lock()
	gotToolOut := toolResult
	mu.Unlock()

	if strings.Contains(gotToolOut, "command not found") || strings.Contains(gotToolOut, "exit code: 127") {
		t.Fatalf("bare `ello` command failed inside Native bash tool:\n%s", gotToolOut)
	}
	for _, want := range []string{
		`"binary": "ello"`,
		"ITEMS_EXIT=0",
		"CLI=" + srv.Bins.CLI,
		"TOK=[REDACTED]",
	} {
		if !strings.Contains(gotToolOut, want) {
			t.Fatalf("Native bash tool output missing %q:\n%s", want, gotToolOut)
		}
	}
	if strings.Contains(gotToolOut, "ert_") {
		t.Fatalf("Native bash tool output leaked raw ELLO_RUN_TOKEN:\n%s", gotToolOut)
	}
	t.Logf("live compiled ello-server pid=%d verified bare `ello version --json` + `ello items list --json` (CLI=%s), tool output:\n%s",
		srv.PID, srv.Bins.CLI, gotToolOut)
}

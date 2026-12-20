package harness_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/LunaY77/ello/server/biz/service/harness/core"
)

const helperEnvKey = "ELLO_HARNESS_TEST_HELPER_MODE"

func helperCmdFactory(mode string, extraEnv ...string) core.CommandFactory {
	return func(ctx context.Context, _ string, args ...string) *exec.Cmd {
		cmdArgs := append([]string{"-test.run=^TestHelperProcess$", "--"}, args...)
		cmd := exec.CommandContext(ctx, os.Args[0], cmdArgs...)
		cmd.Env = append([]string{helperEnvKey + "=" + mode}, extraEnv...)
		return cmd
	}
}

// TestHelperProcess is invoked as a local child subprocess by unit tests to
// simulate Claude Code, Codex app-server, AGY ACP, and AGY OAuth CLI binaries
// with zero network access or external paid API calls.
func TestHelperProcess(t *testing.T) {
	mode := os.Getenv(helperEnvKey)
	if mode == "" {
		return
	}
	switch mode {
	case "version-mock":
		fmt.Println("mock-cli 2.3.4")
	case "version-broken":
		fmt.Fprintln(os.Stderr, "dyld: library not loaded")
		os.Exit(1)
	case "sleep-forever":
		select {}
	case "claude-ok":
		runClaudeMockOK()
	case "claude-grandchild":
		runClaudeMockGrandchild()
	case "codex-ok":
		runCodexMockOK()
	case "codex-phased":
		runCodexPhasedMock()
	case "codex-resume-auth-err":
		runCodexResumeErrorMock(401, "unauthorized: token expired")
	case "codex-resume-not-found":
		runCodexResumeErrorMock(404, "thread not found")
	case "codex-drop":
		runCodexMockDrop()
	case "codex-null-id":
		runCodexMockNullID()
	case "agy-acp":
		runAgyACPMock(false)
	case "agy-acp-tos":
		runAgyACPMock(true)
	case "agy-load-auth-err":
		runAgyLoadErrorMock(-32000, "unauthenticated: sign in required")
	case "agy-load-not-found":
		runAgyLoadErrorMock(-32004, "session not found")
	case "agy-acp-load-replay":
		runAgyACPLoadReplayMock()
	case "agy-acp-perm-options":
		runAgyACPPermOptionsMock()
	case "agy-acp-concurrent":
		runAgyACPConcurrentMock()
	case "agy-login-ok":
		runAgyLoginMock(false, false)
	case "agy-login-hang":
		runAgyLoginMock(true, false)
	case "agy-login-stderr":
		runAgyLoginMock(false, true)
	case "agy-usage-real":
		runAgyUsageRealMock()
	case "claude-multimodal":
		runClaudeMultimodalMock()
	case "codex-multimodal-rollback":
		runCodexMultimodalRollbackMock(false)
	case "codex-rollback-unsupported":
		runCodexMultimodalRollbackMock(true)
	case "agy-multimodal":
		runAgyMultimodalMock()
	default:
		os.Exit(2)
	}
	os.Exit(0)
}

func emitJSONLine(v any) {
	b, _ := core.MarshalCanonicalJSON(v)
	_, _ = fmt.Fprintln(os.Stdout, string(b))
}

func runClaudeMockOK() {
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 16*1024), 1024*1024)
	if !sc.Scan() {
		return
	}
	emitJSONLine(map[string]any{
		"type":       "stream_event",
		"session_id": "claude_sess_123",
		"event": map[string]any{
			"delta": map[string]any{"type": "thinking_delta", "thinking": "analyzing task"},
		},
	})
	emitJSONLine(map[string]any{
		"type":       "assistant",
		"session_id": "claude_sess_123",
		"message": map[string]any{
			"content": []any{
				map[string]any{"type": "tool_use", "id": "tu_1", "name": "bash", "input": map[string]any{"command": "echo hi"}},
			},
		},
	})
	// Ask host for interactive tool approval.
	emitJSONLine(map[string]any{
		"type":       "control_request",
		"request_id": "perm_1",
		"request": map[string]any{
			"subtype":   "can_use_tool",
			"tool_name": "bash",
			"input":     map[string]any{"command": "echo hi"},
		},
	})
	if !sc.Scan() {
		return
	}
	var ctrlResp map[string]any
	_ = json.Unmarshal(sc.Bytes(), &ctrlResp)
	approved := strings.Contains(sc.Text(), `"allow"`)

	// Wait for optional live steer frame if ELLO_EXPECT_STEER=1.
	steerNote := ""
	if os.Getenv("ELLO_EXPECT_STEER") == "1" {
		emitJSONLine(map[string]any{
			"type": "stream_event",
			"event": map[string]any{
				"delta": map[string]any{"type": "text_delta", "text": "READY_FOR_STEER "},
			},
		})
		if sc.Scan() {
			var steerFrame map[string]any
			if err := json.Unmarshal(sc.Bytes(), &steerFrame); err == nil {
				if msg, ok := steerFrame["message"].(map[string]any); ok {
					steerNote, _ = msg["content"].(string)
				}
			}
		}
	}

	// Emit tool_result with a fake OpenAI-shaped key to verify SecretRedactor scrubbing.
	emitJSONLine(map[string]any{
		"type":        "tool_result",
		"tool_use_id": "tu_1",
		"name":        "bash",
		"content":     fmt.Sprintf("approved=%v token=sk-proj-1234567890abcdefghijklmnop", approved),
		"is_error":    !approved,
	})
	emitJSONLine(map[string]any{
		"type": "stream_event",
		"event": map[string]any{
			"delta": map[string]any{"type": "text_delta", "text": "Done: " + steerNote},
		},
	})
	emitJSONLine(map[string]any{
		"type":              "result",
		"session_id":        "claude_sess_123",
		"is_error":          false,
		"result":            "Done: " + steerNote,
		"prompt_suggestion": "Run unit tests",
		"usage": map[string]any{
			"input_tokens":            120,
			"output_tokens":           45,
			"cache_read_input_tokens": 30,
		},
	})
}

func runClaudeMockGrandchild() {
	grand := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$")
	grand.Env = append(os.Environ(), helperEnvKey+"=sleep-forever")
	if err := grand.Start(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(3)
	}
	emitJSONLine(map[string]any{
		"type": "stream_event",
		"event": map[string]any{
			"delta": map[string]any{"type": "text_delta", "text": "GRANDCHILD_PID=" + strconv.Itoa(grand.Process.Pid)},
		},
	})
	// Block until terminated by TreeGuard.
	select {}
}

func runCodexMockOK() {
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 16*1024), 1024*1024)
	for sc.Scan() {
		var req map[string]any
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
			continue
		}
		method, _ := req["method"].(string)
		id, hasID := req["id"]
		switch method {
		case "initialize":
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"serverInfo": map[string]any{"name": "codex-mock"}}})
		case "thread/start":
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"threadId": "thr_999"}})
		case "thread/resume":
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"threadId": "thr_999"}})
		case "turn/start":
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"turnId": "turn_1"}})
			// Server-initiated approval RPC.
			emitJSONLine(map[string]any{
				"jsonrpc": "2.0",
				"id":      9001,
				"method":  "item/commandExecution/requestApproval",
				"params":  map[string]any{"itemId": "cmd_1", "command": "git status"},
			})
		case "turn/steer":
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"accepted": true}})
		case "turn/interrupt":
			if hasID {
				emitJSONLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"ok": true}})
			}
			return
		default:
			// Response to our server-initiated approval RPC (id=9001).
			if hasID && method == "" {
				emitJSONLine(map[string]any{
					"jsonrpc": "2.0",
					"method":  "item/reasoning/textDelta",
					"params":  map[string]any{"delta": "checking git"},
				})
				emitJSONLine(map[string]any{
					"jsonrpc": "2.0",
					"method":  "item/started",
					"params":  map[string]any{"item": map[string]any{"id": "cmd_1", "type": "commandExecution"}},
				})
				emitJSONLine(map[string]any{
					"jsonrpc": "2.0",
					"method":  "item/completed",
					"params":  map[string]any{"item": map[string]any{"id": "cmd_1", "type": "commandExecution", "status": "completed", "aggregatedOutput": "clean"}},
				})
				emitJSONLine(map[string]any{
					"jsonrpc": "2.0",
					"method":  "item/agentMessage/delta",
					"params":  map[string]any{"delta": "Codex reply ok"},
				})
				emitJSONLine(map[string]any{
					"jsonrpc": "2.0",
					"method":  "thread/tokenUsage/updated",
					"params": map[string]any{
						"tokenUsage": map[string]any{
							"modelContextWindow": 400000,
							"total":              map[string]any{"inputTokens": 200, "outputTokens": 80, "cachedInputTokens": 40},
						},
					},
				})
				emitJSONLine(map[string]any{
					"jsonrpc": "2.0",
					"method":  "turn/completed",
					"params":  map[string]any{"turn": map[string]any{"id": "turn_1", "status": "completed"}},
				})
			}
		}
	}
}

func runCodexMockDrop() {
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		var req map[string]any
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
			continue
		}
		method, _ := req["method"].(string)
		id := req["id"]
		switch method {
		case "initialize":
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"ok": true}})
		case "thread/start":
			// Abruptly exit without responding to verify pending Call() disconnect cleanup.
			os.Exit(1)
		}
	}
}

func runAgyACPMock(tripToS bool) {
	if !hasSubcommandArg("acp") {
		fmt.Fprintln(os.Stderr, "expected 'agy acp' subcommand")
		os.Exit(11)
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 16*1024), 1024*1024)
	sessSeq := 0
	for sc.Scan() {
		var req map[string]any
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
			continue
		}
		method, _ := req["method"].(string)
		id := req["id"]
		params, _ := req["params"].(map[string]any)
		switch method {
		case "initialize":
			emitJSONLine(map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"result":  map[string]any{"protocolVersion": 1, "agentInfo": map[string]any{"name": "agy-mock"}},
			})
		case "session/new":
			sessSeq++
			emitJSONLine(map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"result":  map[string]any{"sessionId": fmt.Sprintf("acp_sess_%d", sessSeq)},
			})
		case "session/load":
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"ok": true}})
		case "session/prompt":
			sid, _ := params["sessionId"].(string)
			if tripToS {
				emitJSONLine(map[string]any{
					"jsonrpc": "2.0",
					"id":      id,
					"error":   map[string]any{"code": 403, "message": "Account has been suspended due to Terms of Service violation https://support.google.com/accounts/contact/disabled2"},
				})
				continue
			}
			emitJSONLine(map[string]any{
				"jsonrpc": "2.0",
				"method":  "session/update",
				"params": map[string]any{
					"sessionId": sid,
					"update":    map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"text": "thinking"}},
				},
			})
			emitJSONLine(map[string]any{
				"jsonrpc": "2.0",
				"method":  "session/update",
				"params": map[string]any{
					"sessionId": sid,
					"update":    map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"text": "AGY ACP answer"}},
				},
			})
			emitJSONLine(map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"result": map[string]any{
					"stopReason": "end_turn",
					"usage":      map[string]any{"inputTokens": 90, "outputTokens": 30},
				},
			})
		case "session/close":
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"ok": true}})
		}
	}
}

func runAgyLoginMock(hang, emitOnStderr bool) {
	if !hasSubcommandArgs("acp", "--login") {
		fmt.Fprintln(os.Stderr, "expected 'agy acp --login' subcommand")
		os.Exit(12)
	}
	urlLine := "Open this URL to sign in: https://accounts.google.com/o/oauth2/v2/auth?client_id=test&redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback&response_type=code&state=test_csrf_state_123"
	if emitOnStderr {
		fmt.Fprintln(os.Stderr, urlLine)
	} else {
		fmt.Println(urlLine)
	}
	if hang {
		select {}
	}
	sc := bufio.NewScanner(os.Stdin)
	if !sc.Scan() {
		fmt.Fprintln(os.Stderr, "no code received")
		os.Exit(1)
	}
	code := strings.TrimSpace(sc.Text())
	if code == "" || code == "bad-code" {
		fmt.Fprintln(os.Stderr, "invalid authorization CODE="+code)
		os.Exit(1)
	}
	fmt.Println("Signed in successfully")
}

func runAgyUsageRealMock() {
	if !hasSubcommandArgs("-p", "/usage", "--output-format", "json", "--print-timeout", "20s") {
		fmt.Fprintf(os.Stderr, "unexpected agy usage args: %v\n", os.Args)
		os.Exit(13)
	}
	// Emit leading non-JSON noise line followed by real command.data.groups[].buckets[] envelope.
	fmt.Println("[info] loading Antigravity usage snapshot...")
	emitJSONLine(map[string]any{
		"status": "SUCCESS",
		"command": map[string]any{
			"name": "usage",
			"data": map[string]any{
				"groups": []any{
					map[string]any{
						"name": "Gemini Pro",
						"buckets": []any{
							map[string]any{
								"id":                 "gemini-pro-5h",
								"name":               "5h limit remaining",
								"window":             "5h",
								"remaining_fraction": 0.75,
								"reset_time":         "2026-12-16T05:00:00Z",
								"disabled":           false,
							},
							map[string]any{
								"id":                 "gemini-pro-disabled",
								"name":               "Disabled bucket",
								"window":             "weekly",
								"remaining_fraction": 0.0,
								"disabled":           true,
							},
						},
					},
					map[string]any{
						"name": "Claude via AGY",
						"buckets": []any{
							map[string]any{
								"id":                 "claude-weekly",
								"name":               "Weekly limit remaining",
								"window":             "weekly",
								"remaining_fraction": 0.4,
								"reset_time":         "2026-12-22T00:00:00Z",
							},
						},
					},
				},
			},
		},
	})
}

func runCodexMockNullID() {
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 16*1024), 1024*1024)
	for sc.Scan() {
		var req map[string]any
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
			continue
		}
		method, _ := req["method"].(string)
		id := req["id"]
		switch method {
		case "initialize":
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"ok": true}})
		case "thread/start":
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"threadId": "thr_null"}})
		case "turn/start":
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"turnId": "turn_null"}})
			// Notification with explicit `"id": null` must be treated as notification, not server request.
			emitJSONLine(map[string]any{
				"jsonrpc": "2.0",
				"id":      nil,
				"method":  "item/agentMessage/delta",
				"params":  map[string]any{"delta": "null-id-notification-ok"},
			})
			emitJSONLine(map[string]any{
				"jsonrpc": "2.0",
				"id":      nil,
				"method":  "turn/completed",
				"params":  map[string]any{"turn": map[string]any{"id": "turn_null", "status": "completed"}},
			})
		}
	}
}

// runAgyACPConcurrentMock simulates a persistent shared `agy acp` process
// handling concurrent sessions, per-session cancellation (`session/cancel`),
// and per-session `session/request_permission` round-trips.
func runAgyACPConcurrentMock() {
	if !hasSubcommandArg("acp") {
		fmt.Fprintln(os.Stderr, "expected 'agy acp' subcommand")
		os.Exit(11)
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 16*1024), 1024*1024)

	var (
		outMu       sync.Mutex
		sessSeq     int
		permSeq     int
		stateMu     sync.Mutex
		cancelChans = make(map[string]chan struct{})
		permWaiters = make(map[int]chan map[string]any)
		promptIDs   = make(map[string]any)
		readyPrompt = make(map[string]chan struct{})
	)
	writeOut := func(v any) {
		outMu.Lock()
		defer outMu.Unlock()
		emitJSONLine(v)
	}

	for sc.Scan() {
		var frame map[string]any
		if err := json.Unmarshal(sc.Bytes(), &frame); err != nil {
			continue
		}
		method, _ := frame["method"].(string)
		id, hasID := frame["id"]
		params, _ := frame["params"].(map[string]any)

		// Response to a server-initiated permission RPC.
		if method == "" && hasID {
			var pid int
			if f, ok := id.(float64); ok {
				pid = int(f)
			}
			stateMu.Lock()
			ch := permWaiters[pid]
			delete(permWaiters, pid)
			stateMu.Unlock()
			if ch != nil {
				ch <- frame
			}
			continue
		}

		switch method {
		case "initialize":
			writeOut(map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"result":  map[string]any{"protocolVersion": 1, "agentInfo": map[string]any{"name": "agy-concurrent-mock"}},
			})
		case "session/new":
			sessSeq++
			sid := fmt.Sprintf("acp_conc_%d", sessSeq)
			writeOut(map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"result":  map[string]any{"sessionId": sid},
			})
		case "session/load":
			writeOut(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"ok": true}})
		case "session/cancel":
			sid, _ := params["sessionId"].(string)
			stateMu.Lock()
			if ch, ok := cancelChans[sid]; ok {
				delete(cancelChans, sid)
				close(ch)
			}
			if pid, ok := promptIDs[sid]; ok {
				delete(promptIDs, sid)
				writeOut(map[string]any{
					"jsonrpc": "2.0",
					"id":      pid,
					"error":   map[string]any{"code": -32800, "message": "session cancelled"},
				})
			}
			stateMu.Unlock()
		case "session/prompt":
			sid, _ := params["sessionId"].(string)
			promptText := extractMockPromptText(params)
			if strings.Contains(promptText, "WAIT_CANCEL") {
				ch := make(chan struct{})
				stateMu.Lock()
				cancelChans[sid] = ch
				promptIDs[sid] = id
				stateMu.Unlock()
				writeOut(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": sid,
						"update":    map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"text": "WAITING:" + sid}},
					},
				})
				continue
			}
			if strings.Contains(promptText, "ASK_PERM:") {
				permSeq++
				rpcID := 5000 + permSeq
				respCh := make(chan map[string]any, 1)
				stateMu.Lock()
				permWaiters[rpcID] = respCh
				stateMu.Unlock()
				go func(sid string, promptID any, rpcID int, promptText string) {
					writeOut(map[string]any{
						"jsonrpc": "2.0",
						"id":      rpcID,
						"method":  "session/request_permission",
						"params": map[string]any{
							"sessionId": sid,
							"requestId": fmt.Sprintf("perm_%d", rpcID),
							"toolCall": map[string]any{
								"toolCallId": fmt.Sprintf("tc_%d", rpcID),
								"title":      "bash",
								"rawInput":   map[string]any{"command": "rm -rf /tmp/test"},
							},
						},
					})
					resp := <-respCh
					resBytes, _ := json.Marshal(resp["result"])
					writeOut(map[string]any{
						"jsonrpc": "2.0",
						"method":  "session/update",
						"params": map[string]any{
							"sessionId": sid,
							"update":    map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"text": promptText + "|RESULT=" + string(resBytes)}},
						},
					})
					writeOut(map[string]any{
						"jsonrpc": "2.0",
						"id":      promptID,
						"result":  map[string]any{"stopReason": "end_turn"},
					})
				}(sid, id, rpcID, promptText)
				continue
			}
			if strings.Contains(promptText, "RELEASE_AFTER_PING:") {
				waitCh := make(chan struct{})
				stateMu.Lock()
				readyPrompt[sid] = waitCh
				stateMu.Unlock()
				go func(sid string, promptID any) {
					writeOut(map[string]any{
						"jsonrpc": "2.0",
						"method":  "session/update",
						"params": map[string]any{
							"sessionId": sid,
							"update":    map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"text": "RUN2_STARTED"}},
						},
					})
					<-waitCh
					writeOut(map[string]any{
						"jsonrpc": "2.0",
						"method":  "session/update",
						"params": map[string]any{
							"sessionId": sid,
							"update":    map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"text": " RUN2_DONE"}},
						},
					})
					writeOut(map[string]any{
						"jsonrpc": "2.0",
						"id":      promptID,
						"result":  map[string]any{"stopReason": "end_turn"},
					})
				}(sid, id)
				continue
			}
			if strings.Contains(promptText, "RELEASE_ALL") {
				stateMu.Lock()
				for k, ch := range readyPrompt {
					close(ch)
					delete(readyPrompt, k)
				}
				stateMu.Unlock()
			}
			writeOut(map[string]any{
				"jsonrpc": "2.0",
				"method":  "session/update",
				"params": map[string]any{
					"sessionId": sid,
					"update":    map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"text": "OK:" + promptText}},
				},
			})
			writeOut(map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"result":  map[string]any{"stopReason": "end_turn"},
			})
		}
	}
}

func extractMockPromptText(params map[string]any) string {
	arr, ok := params["prompt"].([]any)
	if !ok || len(arr) == 0 {
		return ""
	}
	first, _ := arr[0].(map[string]any)
	text, _ := first["text"].(string)
	return text
}

func hasSubcommandArg(expected string) bool {
	return hasSubcommandArgs(expected)
}

func hasSubcommandArgs(expected ...string) bool {
	dashIdx := -1
	for i, a := range os.Args {
		if a == "--" {
			dashIdx = i
			break
		}
	}
	if dashIdx < 0 {
		return false
	}
	got := os.Args[dashIdx+1:]
	if len(got) < len(expected) {
		return false
	}
	for i, want := range expected {
		if got[i] != want {
			return false
		}
	}
	return true
}

func runCodexResumeErrorMock(errCode int, errMsg string) {
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 16*1024), 1024*1024)
	for sc.Scan() {
		var frame map[string]any
		if err := json.Unmarshal(sc.Bytes(), &frame); err != nil {
			continue
		}
		method, _ := frame["method"].(string)
		id := frame["id"]
		switch method {
		case "initialize":
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"serverInfo": map[string]any{"name": "codex-mock"}}})
		case "thread/resume":
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": errCode, "message": errMsg}})
		case "thread/start":
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"threadId": "thr_fresh_fallback"}})
		case "turn/start":
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"turnId": "turn_fresh"}})
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "method": "item/agentMessage/delta", "params": map[string]any{"delta": "fresh-thread-ok"}})
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "method": "turn/completed", "params": map[string]any{"turn": map[string]any{"status": "completed"}}})
		}
	}
}

func runAgyLoadErrorMock(errCode int, errMsg string) {
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 16*1024), 1024*1024)
	for sc.Scan() {
		var frame map[string]any
		if err := json.Unmarshal(sc.Bytes(), &frame); err != nil {
			continue
		}
		method, _ := frame["method"].(string)
		id := frame["id"]
		switch method {
		case "initialize":
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"protocolVersion": 1}})
		case "session/load":
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": errCode, "message": errMsg}})
		case "session/new":
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"sessionId": "acp_fresh_fallback"}})
		case "session/prompt":
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"text": "fresh-agy-ok"}})
		}
	}
}

func runCodexPhasedMock() {
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 16*1024), 1024*1024)
	for sc.Scan() {
		var frame map[string]any
		if err := json.Unmarshal(sc.Bytes(), &frame); err != nil {
			continue
		}
		method, _ := frame["method"].(string)
		id := frame["id"]
		switch method {
		case "initialize":
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"serverInfo": map[string]any{"name": "codex-phased-mock"}}})
		case "thread/start":
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"threadId": "thr_phased_1"}})
		case "turn/start":
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"turnId": "turn_phased_1"}})
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "method": "item/reasoning/summaryTextDelta", "params": map[string]any{"delta": "plan-0"}})
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "method": "item/agentMessage/delta", "params": map[string]any{"delta": "text-0"}})
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "method": "item/started", "params": map[string]any{"item": map[string]any{"type": "commandExecution", "id": "cmd_1"}}})
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "method": "item/completed", "params": map[string]any{"item": map[string]any{"type": "commandExecution", "id": "cmd_1", "status": "completed", "aggregatedOutput": "ok"}}})
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "method": "item/reasoning/summaryTextDelta", "params": map[string]any{"delta": "plan-1"}})
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "method": "item/agentMessage/delta", "params": map[string]any{"delta": "text-1"}})
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "method": "item/started", "params": map[string]any{"item": map[string]any{"type": "commandExecution", "id": "cmd_2"}}})
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "method": "item/completed", "params": map[string]any{"item": map[string]any{"type": "commandExecution", "id": "cmd_2", "status": "completed", "aggregatedOutput": "ok2"}}})
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "method": "item/agentMessage/delta", "params": map[string]any{"delta": "text-2"}})
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "method": "turn/completed", "params": map[string]any{"turn": map[string]any{"status": "completed"}}})
		}
	}
}

func runAgyACPLoadReplayMock() {
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 16*1024), 1024*1024)
	for sc.Scan() {
		var frame map[string]any
		if err := json.Unmarshal(sc.Bytes(), &frame); err != nil {
			continue
		}
		method, _ := frame["method"].(string)
		id := frame["id"]
		params, _ := frame["params"].(map[string]any)
		switch method {
		case "initialize":
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"protocolVersion": 1}})
		case "session/load":
			sid, _ := params["sessionId"].(string)
			// Simulate real `agy acp` replaying prior turn notifications during `session/load`.
			emitJSONLine(map[string]any{
				"jsonrpc": "2.0",
				"method":  "session/update",
				"params": map[string]any{
					"sessionId": sid,
					"update":    map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"text": "HISTORICAL_THOUGHT_TURN_1"}},
				},
			})
			emitJSONLine(map[string]any{
				"jsonrpc": "2.0",
				"method":  "session/update",
				"params": map[string]any{
					"sessionId": sid,
					"update":    map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"text": "HISTORICAL_TEXT_TURN_1"}},
				},
			})
			emitJSONLine(map[string]any{
				"jsonrpc": "2.0",
				"method":  "session/update",
				"params": map[string]any{
					"sessionId": sid,
					"update":    map[string]any{"sessionUpdate": "tool_call", "toolCallId": "old_tc_1", "title": "old_tool", "rawInput": map[string]any{}},
				},
			})
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"sessionId": sid}})
		case "session/prompt":
			sid, _ := params["sessionId"].(string)
			emitJSONLine(map[string]any{
				"jsonrpc": "2.0",
				"method":  "session/update",
				"params": map[string]any{
					"sessionId": sid,
					"update":    map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"text": "FRESH_TURN_2_REPLY"}},
				},
			})
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "end_turn"}})
		}
	}
}

func runAgyACPPermOptionsMock() {
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 16*1024), 1024*1024)
	var (
		outMu       sync.Mutex
		permWaiters = make(map[string]chan map[string]any)
		stateMu     sync.Mutex
		seq         int
	)
	writeOut := func(v any) {
		outMu.Lock()
		defer outMu.Unlock()
		emitJSONLine(v)
	}
	for sc.Scan() {
		var frame map[string]any
		if err := json.Unmarshal(sc.Bytes(), &frame); err != nil {
			continue
		}
		method, _ := frame["method"].(string)
		id, hasID := frame["id"]
		params, _ := frame["params"].(map[string]any)
		if method == "" && hasID {
			key := fmt.Sprintf("%v", id)
			stateMu.Lock()
			ch := permWaiters[key]
			delete(permWaiters, key)
			stateMu.Unlock()
			if ch != nil {
				ch <- frame
			}
			continue
		}
		switch method {
		case "initialize":
			writeOut(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"protocolVersion": 1}})
		case "session/new":
			seq++
			writeOut(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"sessionId": fmt.Sprintf("acp_opts_%d", seq)}})
		case "session/prompt":
			sid, _ := params["sessionId"].(string)
			seq++
			rpcID := fmt.Sprintf("perm_%d", seq)
			ch := make(chan map[string]any, 1)
			stateMu.Lock()
			permWaiters[rpcID] = ch
			stateMu.Unlock()
			go func(sid string, promptID any, rpcID string) {
				// Phase 0: initial thinking + text before tool call.
				writeOut(map[string]any{
					"jsonrpc": "2.0", "method": "session/update",
					"params": map[string]any{"sessionId": sid, "update": map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"text": "think-0"}}},
				})
				writeOut(map[string]any{
					"jsonrpc": "2.0", "method": "session/update",
					"params": map[string]any{"sessionId": sid, "update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"text": "pre-tool|"}}},
				})
				writeOut(map[string]any{
					"jsonrpc": "2.0", "method": "session/update",
					"params": map[string]any{"sessionId": sid, "update": map[string]any{"sessionUpdate": "tool_call", "toolCallId": "tc_1", "title": "echo ok", "rawInput": map[string]any{"CommandLine": "echo ok"}}},
				})
				writeOut(map[string]any{
					"jsonrpc": "2.0", "id": rpcID, "method": "session/request_permission",
					"params": map[string]any{
						"sessionId": sid,
						"toolCall":  map[string]any{"toolCallId": "tc_1", "name": "run_command", "title": "echo ok", "kind": "execute", "rawInput": map[string]any{"CommandLine": "echo ok"}},
						"options": []map[string]any{
							{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
							{"optionId": "deny", "name": "Deny", "kind": "reject_once"},
						},
					},
				})
				resp := <-ch
				resBytes, _ := json.Marshal(resp["result"])
				writeOut(map[string]any{
					"jsonrpc": "2.0", "method": "session/update",
					"params": map[string]any{"sessionId": sid, "update": map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "tc_1", "title": "echo ok", "status": "completed", "rawOutput": map[string]any{"output": "ok"}}},
				})
				// Phase 1: post-tool thinking + text.
				writeOut(map[string]any{
					"jsonrpc": "2.0", "method": "session/update",
					"params": map[string]any{"sessionId": sid, "update": map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"text": "think-1"}}},
				})
				writeOut(map[string]any{
					"jsonrpc": "2.0", "method": "session/update",
					"params": map[string]any{"sessionId": sid, "update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"text": "RES=" + string(resBytes)}}},
				})
				writeOut(map[string]any{"jsonrpc": "2.0", "id": promptID, "result": map[string]any{"stopReason": "end_turn"}})
			}(sid, id, rpcID)
		}
	}
}

func runClaudeMultimodalMock() {
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	if !sc.Scan() {
		os.Exit(1)
	}
	rawLine := sc.Text()
	hasImageBlock := strings.Contains(rawLine, `"type":"image"`) && strings.Contains(rawLine, `"media_type":"image/png"`)
	reply := fmt.Sprintf("CLAUDE_IMAGE_BLOCK=%v", hasImageBlock)
	emitJSONLine(map[string]any{
		"type":       "system",
		"subtype":    "init",
		"session_id": "claude_mm_sess_1",
	})
	emitJSONLine(map[string]any{
		"type":       "result",
		"subtype":    "success",
		"session_id": "claude_mm_sess_1",
		"result":     reply,
		"usage": map[string]any{
			"input_tokens":                1200,
			"output_tokens":               300,
			"cache_read_input_tokens":     400,
			"cache_creation_input_tokens": 100,
		},
	})
}

func runCodexMultimodalRollbackMock(rejectRollback bool) {
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	var methods []string
	var rollbackTurns int
	for sc.Scan() {
		var frame map[string]any
		if json.Unmarshal(sc.Bytes(), &frame) != nil {
			continue
		}
		method, _ := frame["method"].(string)
		id := frame["id"]
		if method != "" {
			methods = append(methods, method)
		}
		params, _ := frame["params"].(map[string]any)
		switch method {
		case "initialize":
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"userAgent": "codex-mock"}})
		case "thread/resume":
			tid, _ := params["threadId"].(string)
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"threadId": tid}})
		case "thread/rollback":
			if rejectRollback {
				emitJSONLine(map[string]any{
					"jsonrpc": "2.0",
					"id":      id,
					"error":   map[string]any{"code": -32601, "message": "Method thread/rollback not found"},
				})
				continue
			}
			if n, ok := params["numTurns"].(float64); ok {
				rollbackTurns = int(n)
			}
			tid, _ := params["threadId"].(string)
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"threadId": tid}})
		case "thread/start":
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"threadId": "codex_fresh_thread"}})
		case "turn/start":
			rawParams, _ := json.Marshal(params)
			hasLocalImage := strings.Contains(string(rawParams), `"type":"localImage"`)
			summary := fmt.Sprintf("METHODS=%s|ROLLBACK=%d|LOCAL_IMAGE=%v|PROMPT=%s",
				strings.Join(methods, ","), rollbackTurns, hasLocalImage, string(rawParams))
			emitJSONLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"turnId": "turn_mm_1"}})
			emitJSONLine(map[string]any{
				"jsonrpc": "2.0",
				"method":  "thread/tokenUsage/updated",
				"params": map[string]any{
					"inputTokens":       2000,
					"outputTokens":      500,
					"cachedInputTokens": 800,
				},
			})
			emitJSONLine(map[string]any{
				"jsonrpc": "2.0",
				"method":  "item/agentMessage/delta",
				"params":  map[string]any{"delta": summary},
			})
			emitJSONLine(map[string]any{
				"jsonrpc": "2.0",
				"method":  "turn/completed",
				"params":  map[string]any{"turn": map[string]any{"status": "completed"}},
			})
		}
	}
}

func runAgyMultimodalMock() {
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var frame map[string]any
		if json.Unmarshal(sc.Bytes(), &frame) != nil {
			continue
		}
		method, _ := frame["method"].(string)
		id := frame["id"]
		params, _ := frame["params"].(map[string]any)
		switch method {
		case "initialize":
			emitJSONLine(map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"result":  map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{}},
			})
		case "session/new":
			emitJSONLine(map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"result":  map[string]any{"sessionId": "agy_mm_sess_1"},
			})
		case "session/prompt":
			rawParams, _ := json.Marshal(params)
			hasImg := strings.Contains(string(rawParams), `"type":"image"`) && strings.Contains(string(rawParams), `"mimeType":"image/png"`)
			emitJSONLine(map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"result": map[string]any{
					"stopReason": "end_turn",
					"text":       fmt.Sprintf("AGY_IMAGE_BLOCK=%v", hasImg),
					"usage": map[string]any{
						"inputTokens":     1500,
						"outputTokens":    400,
						"cacheReadTokens": 500,
					},
				},
			})
		default:
			if id != nil {
				emitJSONLine(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{}})
			}
		}
	}
}

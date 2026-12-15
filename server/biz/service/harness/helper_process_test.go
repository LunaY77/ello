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
	"testing"

	"github.com/LunaY77/ello/server/biz/service/harness"
)

const helperEnvKey = "ELLO_HARNESS_TEST_HELPER_MODE"

func helperCmdFactory(mode string, extraEnv ...string) harness.CommandFactory {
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
	case "sleep-forever":
		select {}
	case "claude-ok":
		runClaudeMockOK()
	case "claude-grandchild":
		runClaudeMockGrandchild()
	case "codex-ok":
		runCodexMockOK()
	case "codex-drop":
		runCodexMockDrop()
	case "agy-acp":
		runAgyACPMock(false)
	case "agy-acp-tos":
		runAgyACPMock(true)
	case "agy-login-ok":
		runAgyLoginMock(false)
	case "agy-login-hang":
		runAgyLoginMock(true)
	default:
		os.Exit(2)
	}
	os.Exit(0)
}

func emitJSONLine(v any) {
	b, _ := harness.MarshalCanonicalJSON(v)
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

func runAgyLoginMock(hang bool) {
	fmt.Println("Open this URL to sign in: https://accounts.google.com/o/oauth2/v2/auth?client_id=test&redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback&response_type=code")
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
		fmt.Fprintln(os.Stderr, "invalid authorization code="+code)
		os.Exit(1)
	}
	fmt.Println("Signed in successfully")
}

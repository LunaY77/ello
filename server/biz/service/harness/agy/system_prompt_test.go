package agy

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/service/harness/core"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
)

func TestSupportsNativeSystemPromptAppend(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		raw  string
		want bool
	}{
		{
			name: "agy 1.6.1 native append true",
			raw:  `{"protocolVersion":1,"agentCapabilities":{"_meta":{"antigravity":{"systemPrompt":{"append":true}}}}}`,
			want: true,
		},
		{
			name: "native append false",
			raw:  `{"protocolVersion":1,"agentCapabilities":{"_meta":{"antigravity":{"systemPrompt":{"append":false}}}}}`,
			want: false,
		},
		{
			name: "missing agentCapabilities",
			raw:  `{"protocolVersion":1}`,
			want: false,
		},
		{
			name: "missing antigravity meta",
			raw:  `{"protocolVersion":1,"agentCapabilities":{"loadSession":true}}`,
			want: false,
		},
		{
			name: "malformed append string degrades safely",
			raw:  `{"protocolVersion":1,"agentCapabilities":{"_meta":{"antigravity":{"systemPrompt":{"append":"yes"}}}}}`,
			want: false,
		},
		{
			name: "malformed systemPrompt bool degrades safely",
			raw:  `{"protocolVersion":1,"agentCapabilities":{"_meta":{"antigravity":{"systemPrompt":true}}}}`,
			want: false,
		},
		{
			name: "malformed _meta array degrades safely",
			raw:  `{"protocolVersion":1,"agentCapabilities":{"_meta":[]}}`,
			want: false,
		},
		{
			name: "malformed agentCapabilities array degrades safely",
			raw:  `{"protocolVersion":1,"agentCapabilities":[]}`,
			want: false,
		},
		{
			name: "invalid json",
			raw:  `not-json`,
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if tc.name != "invalid json" {
				pv, err := ValidateInitializeResult(json.RawMessage(tc.raw))
				if err != nil || pv != 1 {
					t.Fatalf("ValidateInitializeResult failed on %s: pv=%d err=%v", tc.name, pv, err)
				}
			}
			if got := supportsNativeSystemPromptAppend(json.RawMessage(tc.raw)); got != tc.want {
				t.Fatalf("supportsNativeSystemPromptAppend = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestFormatAGYWirePrompt(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name           string
		req            core.RunRequest
		isNew          bool
		nativeInjected bool
		want           string
	}{
		{
			name: "fallback wraps new session first turn once",
			req: core.RunRequest{
				SystemPrompt: "You are Verify Bot.",
				Inputs:       []scheduler.RunInputItem{{Text: "Who are you?"}},
			},
			isNew:          true,
			nativeInjected: false,
			want:           "<ello_host_context>\nYou are Verify Bot.\n</ello_host_context>\n\nWho are you?",
		},
		{
			name: "native injected sends clean user prompt when FirstRunPrompt empty",
			req: core.RunRequest{
				SystemPrompt: "You are Verify Bot.",
				Inputs:       []scheduler.RunInputItem{{Text: "Who are you?"}},
			},
			isNew:          true,
			nativeInjected: true,
			want:           "Who are you?",
		},
		{
			name: "native injected attaches one-shot FirstRunPrompt on new session only",
			req: core.RunRequest{
				SystemPrompt:   "You are Verify Bot.",
				FirstRunPrompt: "## First Run\nGreet concisely.",
				Inputs:         []scheduler.RunInputItem{{Text: "Hi"}},
			},
			isNew:          true,
			nativeInjected: true,
			want:           "<ello_first_run>\n## First Run\nGreet concisely.\n</ello_first_run>\n\nHi",
		},
		{
			name: "fallback combines SystemPrompt and FirstRunPrompt on new session",
			req: core.RunRequest{
				SystemPrompt:   "You are Verify Bot.",
				FirstRunPrompt: "## First Run\nGreet concisely.",
				Inputs:         []scheduler.RunInputItem{{Text: "Hi"}},
			},
			isNew:          true,
			nativeInjected: false,
			want:           "<ello_host_context>\nYou are Verify Bot.\n\n## First Run\nGreet concisely.\n</ello_host_context>\n\nHi",
		},
		{
			name: "resumed session never re-wraps host context or FirstRunPrompt",
			req: core.RunRequest{
				SystemPrompt:   "You are Verify Bot.",
				FirstRunPrompt: "## First Run\nGreet concisely.",
				Inputs:         []scheduler.RunInputItem{{Text: "Follow-up turn"}},
			},
			isNew:          false,
			nativeInjected: false,
			want:           "Follow-up turn",
		},
		{
			name: "resumed session prepends ContextDeltaMarkdown without re-wrapping host context",
			req: core.RunRequest{
				SystemPrompt:         "You are Verify Bot.",
				FirstRunPrompt:       "## First Run\nGreet concisely.",
				ContextDeltaMarkdown: "[Ello memory update]\n<<<\nAdded:\n- durable note\n>>>",
				Inputs:               []scheduler.RunInputItem{{Text: "Follow-up turn"}},
			},
			isNew:          false,
			nativeInjected: true,
			want:           "[Ello memory update]\n<<<\nAdded:\n- durable note\n>>>\n\nFollow-up turn",
		},
		{
			name: "empty system prompt adds zero wrapper",
			req: core.RunRequest{
				SystemPrompt: "   \n\t  ",
				Inputs:       []scheduler.RunInputItem{{Text: "Hello"}},
			},
			isNew:          true,
			nativeInjected: false,
			want:           "Hello",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := formatAGYWirePrompt(tc.req, tc.isNew, tc.nativeInjected)
			if got != tc.want {
				t.Fatalf("formatAGYWirePrompt = %q, want %q", got, tc.want)
			}
		})
	}
}

type recordedACPCall struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

func parseFakeAGYArgs() (logFile string, nativeCap bool, ok bool) {
	for i, arg := range os.Args {
		if arg == "--" && i+3 < len(os.Args) && os.Args[i+1] == "ello-fake-agy-acp" {
			return os.Args[i+2], os.Args[i+3] == "1", true
		}
	}
	return "", false, false
}

// TestHelperProcessFakeAGYACP acts as a deterministic fake `agy acp` subprocess
// that records every incoming JSON-RPC call to a file so unit tests verify the
// exact wire protocol across both native and fallback system prompt modes.
func TestHelperProcessFakeAGYACP(t *testing.T) {
	logFile, nativeCap, ok := parseFakeAGYArgs()
	if !ok {
		return
	}

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(os.Stdout)

	appendLog := func(method string, params json.RawMessage) {
		if logFile == "" {
			return
		}
		f, err := os.OpenFile(logFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return
		}
		defer func() { _ = f.Close() }()
		line, _ := json.Marshal(recordedACPCall{Method: method, Params: params})
		_, _ = f.Write(append(line, '\n'))
	}

	for scanner.Scan() {
		var req struct {
			ID     any             `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			continue
		}
		appendLog(req.Method, req.Params)

		switch req.Method {
		case "initialize":
			result := map[string]any{"protocolVersion": 1}
			if nativeCap {
				result["agentCapabilities"] = map[string]any{
					"_meta": map[string]any{
						"antigravity": map[string]any{
							"systemPrompt": map[string]any{"append": true},
						},
					},
				}
			}
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
		case "session/new":
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"sessionId": "acp_sess_1"},
			})
		case "session/load":
			var p struct {
				SessionID string `json:"sessionId"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if p.SessionID == "acp_expired" {
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"error":   map[string]any{"code": -32004, "message": "session not found"},
				})
			} else {
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]any{"sessionId": "acp_sess_1"},
				})
			}
		case "session/prompt":
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"text": "ok"},
			})
		default:
			if req.ID != nil {
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"error":   map[string]any{"code": -32601, "message": "method not found"},
				})
			}
		}
	}
	os.Exit(0)
}

func makeFakeAGYAdapter(t *testing.T, logFile string, nativeCap bool) *Adapter {
	t.Helper()
	nativeFlag := "0"
	if nativeCap {
		nativeFlag = "1"
	}
	return NewAdapter(Options{
		Binary: "fake-agy",
		CmdFactory: func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
			return exec.CommandContext(ctx, os.Args[0], "-test.run=^TestHelperProcessFakeAGYACP$", "--", "ello-fake-agy-acp", logFile, nativeFlag)
		},
		DisableLiveProbe: true,
		RPCTimeout:       5 * time.Second,
		StopGrace:        2 * time.Second,
	})
}

func readRecordedACPCalls(t *testing.T, logFile string) []recordedACPCall {
	t.Helper()
	raw, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("read log file: %v", err)
	}
	var calls []recordedACPCall
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var c recordedACPCall
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			t.Fatalf("unmarshal call %q: %v", line, err)
		}
		calls = append(calls, c)
	}
	return calls
}

func extractPromptText(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var p acpPromptParams
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatalf("unmarshal prompt params: %v", err)
	}
	if len(p.Prompt) == 0 {
		return ""
	}
	return p.Prompt[0].Text
}

func TestAGYAdapterSystemPromptNativeAndFallbackModes(t *testing.T) {
	ctx := context.Background()

	t.Run("native_acp_system_prompt_append_turn1_and_no_duplicate_on_resume", func(t *testing.T) {
		tmp := t.TempDir()
		logFile := filepath.Join(tmp, "calls.jsonl")
		adapter := makeFakeAGYAdapter(t, logFile, true)
		defer func() { _ = adapter.Close() }()

		// Turn 1: fresh session -> native _meta.antigravity.systemPrompt.append gets ONLY persistent SystemPrompt;
		// FirstRunPrompt is delivered as a one-shot <ello_first_run> wire block and NEVER persisted into _meta.
		h1, err := adapter.Start(ctx, core.RunRequest{
			RunID:          "run_1",
			SessionID:      "sess_1",
			SystemPrompt:   "HOST-SYSTEM-PROMPT-V1",
			FirstRunPrompt: "## First Run\nOne-shot onboarding.",
			Inputs:         []scheduler.RunInputItem{{Text: "Hello turn 1"}},
			Boundary:       core.ExecutionBoundary{CWD: tmp},
		})
		if err != nil {
			t.Fatalf("Start turn 1: %v", err)
		}
		out1, err := h1.Wait(ctx)
		if err != nil || out1.Status != scheduler.RunStatusCompleted {
			t.Fatalf("Wait turn 1: outcome=%+v err=%v", out1, err)
		}
		if out1.HarnessRef == nil || *out1.HarnessRef != "acp_sess_1" {
			t.Fatalf("turn 1 HarnessRef = %v, want acp_sess_1", out1.HarnessRef)
		}

		// Turn 2: resumed session -> session/load has NO _meta, and wire prompt has NO <ello_first_run> / <ello_host_context>.
		h2, err := adapter.Start(ctx, core.RunRequest{
			RunID:        "run_2",
			SessionID:    "sess_1",
			HarnessRef:   out1.HarnessRef,
			SystemPrompt: "HOST-SYSTEM-PROMPT-TURN2",
			Inputs:       []scheduler.RunInputItem{{Text: "Hello turn 2"}},
			Boundary:     core.ExecutionBoundary{CWD: tmp},
		})
		if err != nil {
			t.Fatalf("Start turn 2: %v", err)
		}
		out2, err := h2.Wait(ctx)
		if err != nil || out2.Status != scheduler.RunStatusCompleted {
			t.Fatalf("Wait turn 2: outcome=%+v err=%v", out2, err)
		}

		calls := readRecordedACPCalls(t, logFile)
		var newParams, loadParams json.RawMessage
		var prompts []string
		for _, c := range calls {
			switch c.Method {
			case "session/new":
				newParams = c.Params
			case "session/load":
				loadParams = c.Params
			case "session/prompt":
				prompts = append(prompts, extractPromptText(t, c.Params))
			}
		}

		var parsedNew acpNewSessionParams
		if err := json.Unmarshal(newParams, &parsedNew); err != nil {
			t.Fatalf("unmarshal session/new: %v", err)
		}
		if parsedNew.Meta == nil || parsedNew.Meta.Antigravity == nil || parsedNew.Meta.Antigravity.SystemPrompt == nil ||
			parsedNew.Meta.Antigravity.SystemPrompt.Append != "HOST-SYSTEM-PROMPT-V1" {
			t.Fatalf("session/new missing native _meta.antigravity.systemPrompt.append: %s", string(newParams))
		}
		if strings.Contains(parsedNew.Meta.Antigravity.SystemPrompt.Append, "First Run") {
			t.Fatalf("session/new _meta must NOT persist First Run: %s", string(newParams))
		}
		if strings.Contains(string(loadParams), "systemPrompt") || strings.Contains(string(loadParams), "_meta") {
			t.Fatalf("session/load must not re-send _meta.antigravity.systemPrompt: %s", string(loadParams))
		}
		if len(prompts) != 2 {
			t.Fatalf("expected 2 session/prompt calls, got %d", len(prompts))
		}
		wantTurn1 := "<ello_first_run>\n## First Run\nOne-shot onboarding.\n</ello_first_run>\n\nHello turn 1"
		if prompts[0] != wantTurn1 || prompts[1] != "Hello turn 2" {
			t.Fatalf("unexpected native wire prompts: got %q", prompts)
		}
	})

	t.Run("fallback_peer_wraps_first_turn_once_and_skips_resume_and_empty", func(t *testing.T) {
		tmp := t.TempDir()
		logFile := filepath.Join(tmp, "calls.jsonl")
		adapter := makeFakeAGYAdapter(t, logFile, false)
		defer func() { _ = adapter.Close() }()

		// Turn 1 with non-empty SystemPrompt -> wrapped once in <ello_host_context>.
		h1, err := adapter.Start(ctx, core.RunRequest{
			RunID:        "run_fb_1",
			SessionID:    "sess_fb_1",
			SystemPrompt: "FALLBACK-HOST-PROMPT",
			Inputs:       []scheduler.RunInputItem{{Text: "Question 1"}},
			Boundary:     core.ExecutionBoundary{CWD: tmp},
		})
		if err != nil {
			t.Fatalf("Start fallback turn 1: %v", err)
		}
		out1, err := h1.Wait(ctx)
		if err != nil || out1.Status != scheduler.RunStatusCompleted {
			t.Fatalf("Wait fallback turn 1: outcome=%+v err=%v", out1, err)
		}

		// Turn 2 resumed -> MUST NOT repeat <ello_host_context>.
		h2, err := adapter.Start(ctx, core.RunRequest{
			RunID:        "run_fb_2",
			SessionID:    "sess_fb_1",
			HarnessRef:   out1.HarnessRef,
			SystemPrompt: "FALLBACK-HOST-PROMPT",
			Inputs:       []scheduler.RunInputItem{{Text: "Question 2"}},
			Boundary:     core.ExecutionBoundary{CWD: tmp},
		})
		if err != nil {
			t.Fatalf("Start fallback turn 2: %v", err)
		}
		if out2, err := h2.Wait(ctx); err != nil || out2.Status != scheduler.RunStatusCompleted {
			t.Fatalf("Wait fallback turn 2: outcome=%+v err=%v", out2, err)
		}

		// Fresh session with empty SystemPrompt -> zero <ello_host_context> wrapper.
		h3, err := adapter.Start(ctx, core.RunRequest{
			RunID:        "run_fb_3",
			SessionID:    "sess_fb_2",
			SystemPrompt: "",
			Inputs:       []scheduler.RunInputItem{{Text: "Question 3"}},
			Boundary:     core.ExecutionBoundary{CWD: tmp},
		})
		if err != nil {
			t.Fatalf("Start empty prompt turn: %v", err)
		}
		if out3, err := h3.Wait(ctx); err != nil || out3.Status != scheduler.RunStatusCompleted {
			t.Fatalf("Wait empty prompt turn: outcome=%+v err=%v", out3, err)
		}

		calls := readRecordedACPCalls(t, logFile)
		var prompts []string
		for _, c := range calls {
			if c.Method == "session/new" && strings.Contains(string(c.Params), "_meta") {
				t.Fatalf("fallback peer session/new must not send _meta: %s", string(c.Params))
			}
			if c.Method == "session/prompt" {
				prompts = append(prompts, extractPromptText(t, c.Params))
			}
		}
		if len(prompts) != 3 {
			t.Fatalf("expected 3 session/prompt calls, got %d", len(prompts))
		}
		wantFirst := fmt.Sprintf("<ello_host_context>\n%s\n</ello_host_context>\n\nQuestion 1", "FALLBACK-HOST-PROMPT")
		if prompts[0] != wantFirst {
			t.Fatalf("turn 1 prompt = %q, want %q", prompts[0], wantFirst)
		}
		if prompts[1] != "Question 2" {
			t.Fatalf("turn 2 resumed prompt must not duplicate host context, got %q", prompts[1])
		}
		if prompts[2] != "Question 3" {
			t.Fatalf("empty system prompt must add zero wrapper, got %q", prompts[2])
		}
	})

	t.Run("session_load_not_found_refreshes_frozen_system_prompt_on_recreation", func(t *testing.T) {
		tmp := t.TempDir()
		logFile := filepath.Join(tmp, "calls_rebuild.jsonl")
		adapter := makeFakeAGYAdapter(t, logFile, true)
		defer func() { _ = adapter.Close() }()

		expired := "acp_expired"
		refreshCalls := 0
		h, err := adapter.Start(ctx, core.RunRequest{
			RunID:                "run_rebuild_1",
			SessionID:            "sess_rebuild_1",
			HarnessRef:           &expired,
			SystemPrompt:         "STALE-AGY-FROZEN-PROMPT",
			ContextDeltaMarkdown: "[Ello soul update]\n<<<\nPre-rebuild delta\n>>>",
			RefreshSystemPrompt: func(context.Context) (string, string, error) {
				refreshCalls++
				return "FRESH-AGY-REBUILT-PROMPT", "[Ello recent active chats (last 48h)]\n<<<\n- AGY Peer Chat (3m ago): Checked ACP.\n>>>", nil
			},
			Inputs:   []scheduler.RunInputItem{{Text: "Resume after expiry"}},
			Boundary: core.ExecutionBoundary{CWD: tmp},
		})
		if err != nil {
			t.Fatalf("Start rebuild: %v", err)
		}
		out, err := h.Wait(ctx)
		if err != nil || out.Status != scheduler.RunStatusCompleted {
			t.Fatalf("Wait rebuild: out=%+v err=%v", out, err)
		}
		if refreshCalls != 1 {
			t.Fatalf("RefreshSystemPrompt calls = %d, want 1", refreshCalls)
		}

		calls := readRecordedACPCalls(t, logFile)
		var newParams json.RawMessage
		var promptText string
		for _, c := range calls {
			switch c.Method {
			case "session/new":
				newParams = c.Params
			case "session/prompt":
				promptText = extractPromptText(t, c.Params)
			}
		}
		var parsedNew acpNewSessionParams
		if err := json.Unmarshal(newParams, &parsedNew); err != nil {
			t.Fatalf("unmarshal session/new: %v", err)
		}
		if parsedNew.Meta == nil || parsedNew.Meta.Antigravity == nil || parsedNew.Meta.Antigravity.SystemPrompt == nil ||
			parsedNew.Meta.Antigravity.SystemPrompt.Append != "FRESH-AGY-REBUILT-PROMPT" {
			t.Fatalf("expected refreshed SystemPrompt in session/new _meta: %s", string(newParams))
		}
		if strings.Contains(promptText, "Pre-rebuild delta") {
			t.Fatalf("expected redundant pre-rebuild ContextDeltaMarkdown cleared, got %q", promptText)
		}
		if !strings.Contains(promptText, "AGY Peer Chat (3m ago): Checked ACP.") || !strings.Contains(promptText, "Resume after expiry") {
			t.Fatalf("expected recreated session prompt to preserve 48h active peer chat digest and user turn, got %q", promptText)
		}
	})
}

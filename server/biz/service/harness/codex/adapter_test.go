package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/service/harness/core"
	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
)

func TestFormatCodexTurnPromptFallbackAndDeltaHandoff(t *testing.T) {
	cases := []struct {
		name               string
		handoff            string
		fallback           string
		useFallback        bool
		wantContains       []string
		wantAbsent         []string
		wantOrderFirst     string
		wantOrderSecond    string
		wantMaxOccurrences map[string]int
	}{
		{
			name:            "fallback preserves pre-rewind history and appends distinct delta handoff",
			handoff:         "[Side-chat merged] Use MaxRetries=5",
			fallback:        "## Handoff Pack\nPre-rewind summary",
			useFallback:     true,
			wantContains:    []string{"Pre-rewind summary", "Use MaxRetries=5", "Continue task"},
			wantOrderFirst:  "Pre-rewind summary",
			wantOrderSecond: "Use MaxRetries=5",
		},
		{
			name:               "fallback deduplicates delta already contained inside fallback summary",
			handoff:            "[Side-chat merged] Use MaxRetries=5",
			fallback:           "## Handoff Pack\n[Side-chat merged] Use MaxRetries=5\nOlder turn",
			useFallback:        true,
			wantContains:       []string{"Older turn", "Use MaxRetries=5"},
			wantMaxOccurrences: map[string]int{"Use MaxRetries=5": 1},
		},
		{
			name:               "fallback deduplicates when delta already embeds full fallback",
			handoff:            "Prefix\n## Handoff Pack\nPre-rewind summary",
			fallback:           "## Handoff Pack\nPre-rewind summary",
			useFallback:        true,
			wantContains:       []string{"Prefix", "Pre-rewind summary"},
			wantMaxOccurrences: map[string]int{"Pre-rewind summary": 1},
		},
		{
			name:         "resumed thread without fallback keeps only incremental delta handoff",
			handoff:      "[Side-chat merged] Delta only",
			fallback:     "## Handoff Pack\nShould not be injected on successful rollback",
			useFallback:  false,
			wantContains: []string{"Delta only", "Continue task"},
			wantAbsent:   []string{"Should not be injected"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := formatCodexTurnPrompt(
				core.RunRequest{
					HandoffMarkdown:         tc.handoff,
					FallbackHandoffMarkdown: tc.fallback,
					Inputs:                  []scheduler.RunInputItem{{Text: "Continue task"}},
				},
				tc.useFallback,
				tc.useFallback,
				nil,
			)
			for _, sub := range tc.wantContains {
				if !strings.Contains(got, sub) {
					t.Fatalf("prompt missing %q:\n%s", sub, got)
				}
			}
			for _, sub := range tc.wantAbsent {
				if strings.Contains(got, sub) {
					t.Fatalf("prompt unexpectedly contains %q:\n%s", sub, got)
				}
			}
			if tc.wantOrderFirst != "" && tc.wantOrderSecond != "" {
				i1 := strings.Index(got, tc.wantOrderFirst)
				i2 := strings.Index(got, tc.wantOrderSecond)
				if i1 < 0 || i2 < 0 || i1 >= i2 {
					t.Fatalf("expected %q before %q in:\n%s", tc.wantOrderFirst, tc.wantOrderSecond, got)
				}
			}
			for sub, maxCount := range tc.wantMaxOccurrences {
				if c := strings.Count(got, sub); c > maxCount {
					t.Fatalf("expected at most %d occurrence(s) of %q, got %d:\n%s", maxCount, sub, c, got)
				}
			}
		})
	}
}

func TestEffectiveThreadPolicyTerminalDisabled(t *testing.T) {
	t.Parallel()
	modes := []permission.Mode{
		permission.ModeFullAccess,
		permission.ModeAcceptEdits,
		permission.ModeSmartAuto,
		permission.ModeAsk,
	}
	for _, m := range modes {
		approval, sandbox := effectiveThreadPolicy(m, core.ToolsPolicy{Terminal: false})
		if approval != "untrusted" || sandbox != "read-only" {
			t.Fatalf("effectiveThreadPolicy(%s, Terminal=false) = (%q, %q), want (\"untrusted\", \"read-only\")", m, approval, sandbox)
		}
	}
	approvalFull, sandboxFull := effectiveThreadPolicy(permission.ModeFullAccess, core.ToolsPolicy{Terminal: true})
	if approvalFull != "never" || sandboxFull != "danger-full-access" {
		t.Fatalf("effectiveThreadPolicy(ModeFullAccess, Terminal=true) = (%q, %q), want (\"never\", \"danger-full-access\")", approvalFull, sandboxFull)
	}
}

type recordedCodexEvent struct {
	eventType sse.EventType
	payload   any
}

type testCodexEventSink struct {
	mu     sync.Mutex
	events []recordedCodexEvent
}

func (s *testCodexEventSink) Emit(_ string, eventType sse.EventType, _ sse.HarnessID, _ *string, payload any) {
	s.mu.Lock()
	s.events = append(s.events, recordedCodexEvent{eventType: eventType, payload: payload})
	s.mu.Unlock()
}

func (s *testCodexEventSink) snapshot() []recordedCodexEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]recordedCodexEvent, len(s.events))
	copy(out, s.events)
	return out
}

func parseFakeCodexTerminalArgs() (logFile string, ok bool) {
	for i, arg := range os.Args {
		if arg == "--" && i+2 < len(os.Args) && os.Args[i+1] == "ello-fake-codex-terminal-policy" {
			return os.Args[i+2], true
		}
	}
	return "", false
}

// TestHelperProcessFakeCodexTerminalPolicy mocks `codex app-server` over stdio
// JSON-RPC, logging `thread/start` policy parameters and round-tripping both
// `item/commandExecution/requestApproval` and `execCommandApproval` requests.
func TestHelperProcessFakeCodexTerminalPolicy(t *testing.T) {
	logFile, ok := parseFakeCodexTerminalArgs()
	if !ok {
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(os.Stdout)

	appendLog := func(entry map[string]any) {
		f, err := os.OpenFile(logFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return
		}
		defer func() { _ = f.Close() }()
		line, _ := json.Marshal(entry)
		_, _ = f.Write(append(line, '\n'))
	}

	readResp := func(wantID int) json.RawMessage {
		for scanner.Scan() {
			var frame struct {
				ID     *int            `json:"id"`
				Result json.RawMessage `json:"result"`
			}
			if err := json.Unmarshal(scanner.Bytes(), &frame); err != nil {
				continue
			}
			if frame.ID != nil && *frame.ID == wantID {
				return frame.Result
			}
		}
		return nil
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
		switch req.Method {
		case "initialize":
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})
		case "thread/start":
			var p map[string]any
			_ = json.Unmarshal(req.Params, &p)
			appendLog(map[string]any{"method": "thread/start", "params": p})
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"thread": map[string]any{"id": "thr_term_test"}}})
		case "turn/start":
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"turn": map[string]any{"id": "turn_term_1"}}})

			// Issue both modern and legacy command approval RPCs from server -> client.
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      701,
				"method":  "item/commandExecution/requestApproval",
				"params":  map[string]any{"itemId": "cmd_1", "command": "echo forbidden"},
			})
			res1 := readResp(701)
			var dec1 codexApprovalDecisionResult
			_ = json.Unmarshal(res1, &dec1)

			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      702,
				"method":  "execCommandApproval",
				"params":  map[string]any{"callId": "cmd_2", "command": "uname -a"},
			})
			res2 := readResp(702)
			var dec2 codexApprovalDecisionResult
			_ = json.Unmarshal(res2, &dec2)

			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"method":  "item/agentMessage/delta",
				"params":  map[string]any{"delta": "cmd1=" + dec1.Decision + " cmd2=" + dec2.Decision},
			})
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"method":  "turn/completed",
				"params":  map[string]any{"turn": map[string]any{"id": "turn_term_1", "status": "completed"}},
			})
		}
	}
	os.Exit(0)
}

func TestCodexTerminalDisabledEnforcesReadOnlyAndDeclinesCommandApproval(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	tmp := t.TempDir()
	logFile := filepath.Join(tmp, "codex_calls.jsonl")
	enableLive := false
	adapter := NewAdapter(Options{
		Binary: "fake-codex",
		CmdFactory: func(cmdCtx context.Context, _ string, _ ...string) *exec.Cmd {
			return exec.CommandContext(
				cmdCtx,
				os.Args[0],
				"-test.run=^TestHelperProcessFakeCodexTerminalPolicy$",
				"--",
				"ello-fake-codex-terminal-policy",
				logFile,
			)
		},
		EnableLiveDiscovery: &enableLive,
		RPCTimeout:          5 * time.Second,
		StopGrace:           2 * time.Second,
	})

	// 1. Terminal=false under ModeFullAccess MUST force read-only/untrusted and decline both command RPCs.
	sink := &testCodexEventSink{}
	h1, err := adapter.Start(ctx, core.RunRequest{
		RunID:          "run_codex_no_term",
		SessionID:      "sess_codex_no_term",
		PermissionMode: permission.ModeFullAccess,
		ToolsPolicy:    core.ToolsPolicy{Terminal: false},
		Inputs:         []scheduler.RunInputItem{{Text: "Try running shell commands"}},
		Boundary:       core.ExecutionBoundary{CWD: tmp},
		Approval: &core.PermissionApprovalBridge{
			Engine: permission.NewEngine(nil, nil),
			Policy: permission.Policy{AllowFullAccess: true},
		},
		EventSink: sink,
	})
	if err != nil {
		t.Fatalf("Start(terminal=false): %v", err)
	}
	out1, err := h1.Wait(ctx)
	if err != nil || out1.Status != scheduler.RunStatusCompleted {
		t.Fatalf("Wait(terminal=false): out=%+v err=%v", out1, err)
	}
	if out1.AssistantText != "cmd1=decline cmd2=decline" {
		t.Fatalf("AssistantText = %q, want %q", out1.AssistantText, "cmd1=decline cmd2=decline")
	}

	var deniedCount int
	for _, ev := range sink.snapshot() {
		if ev.eventType == sse.EventApprovalResolved {
			if p, ok := ev.payload.(core.ApprovalResolvedEventPayload); ok && !p.Approved && strings.Contains(p.Reason, "tools_config.terminal=false") {
				deniedCount++
			}
		}
	}
	if deniedCount != 2 {
		t.Fatalf("expected 2 EventApprovalResolved denials with tools_config.terminal=false reason, got %d", deniedCount)
	}

	// 2. Terminal=true under ModeFullAccess preserves danger-full-access/never and accepts command approvals.
	h2, err := adapter.Start(ctx, core.RunRequest{
		RunID:          "run_codex_with_term",
		SessionID:      "sess_codex_with_term",
		PermissionMode: permission.ModeFullAccess,
		ToolsPolicy:    core.ToolsPolicy{Terminal: true},
		Inputs:         []scheduler.RunInputItem{{Text: "Run shell commands"}},
		Boundary:       core.ExecutionBoundary{CWD: tmp},
		Approval: &core.PermissionApprovalBridge{
			Engine: permission.NewEngine(nil, nil),
			Policy: permission.Policy{AllowFullAccess: true},
		},
	})
	if err != nil {
		t.Fatalf("Start(terminal=true): %v", err)
	}
	out2, err := h2.Wait(ctx)
	if err != nil || out2.Status != scheduler.RunStatusCompleted {
		t.Fatalf("Wait(terminal=true): out=%+v err=%v", out2, err)
	}
	if out2.AssistantText != "cmd1=accept cmd2=accept" {
		t.Fatalf("AssistantText(terminal=true) = %q, want %q", out2.AssistantText, "cmd1=accept cmd2=accept")
	}

	raw, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("read codex log: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 thread/start records, got %d: %s", len(lines), string(raw))
	}
	var start1, start2 struct {
		Params struct {
			ApprovalPolicy string `json:"approvalPolicy"`
			Sandbox        string `json:"sandbox"`
		} `json:"params"`
	}
	_ = json.Unmarshal([]byte(lines[0]), &start1)
	_ = json.Unmarshal([]byte(lines[1]), &start2)
	if start1.Params.Sandbox != "read-only" || start1.Params.ApprovalPolicy != "untrusted" {
		t.Fatalf("terminal=false thread/start got (%q, %q), want (read-only, untrusted)", start1.Params.Sandbox, start1.Params.ApprovalPolicy)
	}
	if start2.Params.Sandbox != "danger-full-access" || start2.Params.ApprovalPolicy != "never" {
		t.Fatalf("terminal=true thread/start got (%q, %q), want (danger-full-access, never)", start2.Params.Sandbox, start2.Params.ApprovalPolicy)
	}
}

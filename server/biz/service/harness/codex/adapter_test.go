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
	"github.com/LunaY77/ello/server/pkg/errno"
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

func TestApprovalPolicyModes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		mode     permission.Mode
		approval string
		sandbox  string
	}{
		{permission.ModeAsk, "untrusted", "workspace-write"},
		{permission.ModeAcceptEdits, "on-request", "workspace-write"},
		{permission.ModeSmartAuto, "on-failure", "workspace-write"},
		{permission.ModeFullAccess, "never", "danger-full-access"},
	}
	for _, tc := range cases {
		approval, sandbox := ApprovalPolicy(tc.mode)
		if approval != tc.approval || sandbox != tc.sandbox {
			t.Fatalf("ApprovalPolicy(%s) = (%q, %q), want (%q, %q)", tc.mode, approval, sandbox, tc.approval, tc.sandbox)
		}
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

			// Issue both item/commandExecution/requestApproval and execCommandApproval RPCs from server -> client.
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

func TestCodexFullAccessApprovalPolicyAndCommandApproval(t *testing.T) {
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

	sink := &testCodexEventSink{}
	h, err := adapter.Start(ctx, core.RunRequest{
		RunID:          "run_codex_with_term",
		SessionID:      "sess_codex_with_term",
		PermissionMode: permission.ModeFullAccess,
		Inputs:         []scheduler.RunInputItem{{Text: "Run shell commands"}},
		Boundary:       core.ExecutionBoundary{CWD: tmp},
		Approval: &core.PermissionApprovalBridge{
			Engine: permission.NewEngine(nil, nil),
			Policy: permission.Policy{AllowFullAccess: true},
		},
		EventSink: sink,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	out, err := h.Wait(ctx)
	if err != nil || out.Status != scheduler.RunStatusCompleted {
		t.Fatalf("Wait: out=%+v err=%v", out, err)
	}
	if out.AssistantText != "cmd1=accept cmd2=accept" {
		t.Fatalf("AssistantText = %q, want %q", out.AssistantText, "cmd1=accept cmd2=accept")
	}

	raw, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("read codex log: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 1 {
		t.Fatalf("expected 1 thread/start record, got %d: %s", len(lines), string(raw))
	}
	var start struct {
		Params struct {
			ApprovalPolicy string `json:"approvalPolicy"`
			Sandbox        string `json:"sandbox"`
		} `json:"params"`
	}
	_ = json.Unmarshal([]byte(lines[0]), &start)
	if start.Params.Sandbox != "danger-full-access" || start.Params.ApprovalPolicy != "never" {
		t.Fatalf("thread/start got (%q, %q), want (danger-full-access, never)", start.Params.Sandbox, start.Params.ApprovalPolicy)
	}
	_ = sink.snapshot()
}

func TestCodexClassifyError(t *testing.T) {
	cases := []struct {
		name       string
		text       string
		wantCode   string
		wantStatus int
		wantReason string
	}{
		{
			name:       "http_401_unauthorized",
			text:       "API returned 401 Unauthorized: invalid api key",
			wantCode:   errno.HarnessAuthRequired.Code,
			wantStatus: 502,
			wantReason: "codex_auth_required",
		},
		{
			name:       "not_logged_in",
			text:       "User is not logged in; run codex login",
			wantCode:   errno.HarnessAuthRequired.Code,
			wantStatus: 502,
			wantReason: "codex_auth_required",
		},
		{
			name:       "rate_limit_429",
			text:       "429 Too Many Requests: quota exceeded",
			wantCode:   errno.UpstreamRateLimited.Code,
			wantStatus: 429,
			wantReason: "codex_rate_limited",
		},
		{
			name:       "tos_policy_violation",
			text:       "Request rejected by usage policy / safety system",
			wantCode:   errno.HarnessPolicyViolation.Code,
			wantStatus: 403,
			wantReason: "codex_policy_violation",
		},
		{
			name:       "context_overflow",
			text:       "context_length_exceeded: prompt is too long for model",
			wantCode:   errno.HarnessContextOverflow.Code,
			wantStatus: 422,
			wantReason: "codex_context_overflow",
		},
		{
			name:       "generic_execution_failure",
			text:       "codex app-server crashed unexpectedly",
			wantCode:   errno.HarnessExecutionError.Code,
			wantStatus: 502,
			wantReason: "codex_turn_failed",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyError(tc.text)
			if got == nil {
				t.Fatal("ClassifyError returned nil")
			}
			if got.Code() != tc.wantCode || got.HTTPStatus() != tc.wantStatus {
				t.Fatalf("ClassifyError(%q) = (%s, %d), want (%s, %d)", tc.text, got.Code(), got.HTTPStatus(), tc.wantCode, tc.wantStatus)
			}
			diag := got.Diagnosis()
			if diag.Reason != tc.wantReason || diag.Provider != "codex" || diag.Stage != errno.StageHarnessExec {
				t.Fatalf("unexpected diagnosis: %+v", diag)
			}
		})
	}
}

func parseFakeCodexResumeRebuildArgs() (logFile string, ok bool) {
	for i, arg := range os.Args {
		if arg == "--" && i+2 < len(os.Args) && os.Args[i+1] == "ello-fake-codex-resume-rebuild" {
			return os.Args[i+2], true
		}
	}
	return "", false
}

func TestHelperProcessFakeCodexResumeRebuild(t *testing.T) {
	logFile, ok := parseFakeCodexResumeRebuildArgs()
	if !ok {
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(os.Stdout)

	appendLog := func(method string, params json.RawMessage) {
		f, err := os.OpenFile(logFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return
		}
		defer func() { _ = f.Close() }()
		line, _ := json.Marshal(map[string]any{"method": method, "params": params})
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
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})
		case "thread/resume":
			var p struct {
				ThreadID string `json:"threadId"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if p.ThreadID == "thr_expired" {
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"error":   map[string]any{"code": -32004, "message": "thread not found"},
				})
			} else {
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]any{"thread": map[string]any{"id": p.ThreadID}},
				})
			}
		case "thread/start":
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"thread": map[string]any{"id": "thr_recreated_2"}},
			})
		case "turn/start":
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"turn": map[string]any{"id": "turn_1"}},
			})
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"method":  "item/agentMessage/delta",
				"params":  map[string]any{"delta": "ok"},
			})
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"method":  "turn/completed",
				"params":  map[string]any{"turn": map[string]any{"id": "turn_1", "status": "completed"}},
			})
		}
	}
	os.Exit(0)
}

func TestCodexContextDeltaOnResumeAndPromptRefreshOnThreadRecreation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	tmp := t.TempDir()
	logFile := filepath.Join(tmp, "codex_rebuild.jsonl")
	enableLive := false
	adapter := NewAdapter(Options{
		Binary: "fake-codex",
		CmdFactory: func(cmdCtx context.Context, _ string, _ ...string) *exec.Cmd {
			return exec.CommandContext(
				cmdCtx,
				os.Args[0],
				"-test.run=^TestHelperProcessFakeCodexResumeRebuild$",
				"--",
				"ello-fake-codex-resume-rebuild",
				logFile,
			)
		},
		EnableLiveDiscovery: &enableLive,
		RPCTimeout:          5 * time.Second,
		StopGrace:           2 * time.Second,
	})

	// 1. Normal resumed thread: prepends ContextDeltaMarkdown to turn/start input.
	validRef := "thr_live_1"
	h1, err := adapter.Start(ctx, core.RunRequest{
		RunID:                "run_cdx_1",
		SessionID:            "sess_cdx_1",
		HarnessRef:           &validRef,
		SystemPrompt:         "FROZEN_CODEX_PROMPT_1",
		ContextDeltaMarkdown: "[Ello memory update]\n<<<\nAdded:\n- wal fact\n>>>",
		Inputs:               []scheduler.RunInputItem{{Text: "Continue work"}},
		Boundary:             core.ExecutionBoundary{CWD: tmp},
	})
	if err != nil {
		t.Fatalf("Start resumed turn: %v", err)
	}
	if out1, wErr := h1.Wait(ctx); wErr != nil || out1.Status != scheduler.RunStatusCompleted {
		t.Fatalf("Wait resumed turn: out=%+v err=%v", out1, wErr)
	}

	// 2. Expired thread fallback to thread/start: invokes RefreshSystemPrompt so the
	// recreated thread starts with the refreshed SystemPrompt and carries any
	// refreshed 48h active peer chat digest while clearing stale pre-rebuild deltas.
	expiredRef := "thr_expired"
	refreshedCalls := 0
	h2, err := adapter.Start(ctx, core.RunRequest{
		RunID:                "run_cdx_2",
		SessionID:            "sess_cdx_1",
		HarnessRef:           &expiredRef,
		SystemPrompt:         "STALE_FROZEN_CODEX_PROMPT",
		ContextDeltaMarkdown: "[Ello soul update]\n<<<\nRedundant delta before rebuild\n>>>",
		RefreshSystemPrompt: func(context.Context) (string, string, error) {
			refreshedCalls++
			return "FRESH_REBUILT_CODEX_SYSTEM_PROMPT", "[Ello recent active chats (last 48h)]\n<<<\n- Peer Thread (5m ago): Verified WAL.\n>>>", nil
		},
		Inputs:   []scheduler.RunInputItem{{Text: "After thread expiry"}},
		Boundary: core.ExecutionBoundary{CWD: tmp},
	})
	if err != nil {
		t.Fatalf("Start recreated turn: %v", err)
	}
	out2, err := h2.Wait(ctx)
	if err != nil || out2.Status != scheduler.RunStatusCompleted {
		t.Fatalf("Wait recreated turn: out=%+v err=%v", out2, err)
	}
	if refreshedCalls != 1 {
		t.Fatalf("RefreshSystemPrompt calls = %d, want 1", refreshedCalls)
	}
	if out2.HarnessRef == nil || *out2.HarnessRef != "thr_recreated_2" {
		t.Fatalf("recreated HarnessRef = %v, want thr_recreated_2", out2.HarnessRef)
	}

	raw, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("read codex log: %v", err)
	}
	if !strings.Contains(string(raw), "FRESH_REBUILT_CODEX_SYSTEM_PROMPT") ||
		strings.Contains(string(raw), "STALE_FROZEN_CODEX_PROMPT") {
		t.Fatalf("expected thread/start to use refreshed SystemPrompt:\n%s", string(raw))
	}
	if !strings.Contains(string(raw), "[Ello memory update]") {
		t.Fatalf("expected resumed turn/start to carry ContextDeltaMarkdown:\n%s", string(raw))
	}
	if strings.Contains(string(raw), "Redundant delta before rebuild") {
		t.Fatalf("expected redundant pre-rebuild ContextDeltaMarkdown to be cleared after RefreshSystemPrompt:\n%s", string(raw))
	}
	if !strings.Contains(string(raw), "Peer Thread (5m ago): Verified WAL.") {
		t.Fatalf("expected recreated turn/start to preserve 48h active peer chat digest:\n%s", string(raw))
	}
}

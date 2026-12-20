package agy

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
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

func TestSelectACPPermissionOutcome(t *testing.T) {
	t.Parallel()

	realAgyOptions := []acpPermissionOption{
		{OptionID: "allow", Name: "Allow", Kind: "allow_once"},
		{OptionID: "deny", Name: "Deny", Kind: "reject_once"},
	}
	uuidOptions := []acpPermissionOption{
		{OptionID: "opt-uuid-reject-1", Name: "Reject Once", Kind: "reject_once"},
		{OptionID: "opt-uuid-allow-once", Name: "Allow Once", Kind: "allow_once"},
		{OptionID: "opt-uuid-allow-always", Name: "Always Allow", Kind: "allow_always"},
	}
	hyphenOptions := []acpPermissionOption{
		{OptionID: "allow-once", Name: "Allow Once", Kind: "allow_once"},
		{OptionID: "allow-always", Name: "Allow Always", Kind: "allow_always"},
		{OptionID: "reject-once", Name: "Reject Once", Kind: "reject_once"},
	}
	snakeOptions := []acpPermissionOption{
		{OptionIDSnake: "allow_once", Name: "Allow Once", Kind: "allow_once"},
		{OptionIDSnake: "allow_always", Name: "Allow Always", Kind: "allow_always"},
	}

	cases := []struct {
		name     string
		decision core.ApprovalDecision
		options  []acpPermissionOption
		want     acpPermissionOutcome
	}{
		{
			name:     "real agy approve picks allow",
			decision: core.ApprovalDecision{Approved: true},
			options:  realAgyOptions,
			want:     acpPermissionOutcome{Outcome: "selected", OptionID: "allow"},
		},
		{
			name:     "real agy deny picks deny",
			decision: core.ApprovalDecision{Approved: false, Reason: "denied"},
			options:  realAgyOptions,
			want:     acpPermissionOutcome{Outcome: "selected", OptionID: "deny"},
		},
		{
			name:     "uuid approve once picks allow_once uuid",
			decision: core.ApprovalDecision{Approved: true, RememberScope: "once"},
			options:  uuidOptions,
			want:     acpPermissionOutcome{Outcome: "selected", OptionID: "opt-uuid-allow-once"},
		},
		{
			name:     "uuid approve session scope picks allow_always uuid",
			decision: core.ApprovalDecision{Approved: true, RememberScope: "session"},
			options:  uuidOptions,
			want:     acpPermissionOutcome{Outcome: "selected", OptionID: "opt-uuid-allow-always"},
		},
		{
			name:     "uuid approve project scope picks allow_always uuid",
			decision: core.ApprovalDecision{Approved: true, RememberScope: "project"},
			options:  uuidOptions,
			want:     acpPermissionOutcome{Outcome: "selected", OptionID: "opt-uuid-allow-always"},
		},
		{
			name:     "uuid deny picks reject_once uuid",
			decision: core.ApprovalDecision{Approved: false},
			options:  uuidOptions,
			want:     acpPermissionOutcome{Outcome: "selected", OptionID: "opt-uuid-reject-1"},
		},
		{
			name:     "hyphenated optionId approve once",
			decision: core.ApprovalDecision{Approved: true},
			options:  hyphenOptions,
			want:     acpPermissionOutcome{Outcome: "selected", OptionID: "allow-once"},
		},
		{
			name:     "snake_case option_id approve session",
			decision: core.ApprovalDecision{Approved: true, RememberScope: "session"},
			options:  snakeOptions,
			want:     acpPermissionOutcome{Outcome: "selected", OptionID: "allow_always"},
		},
		{
			name:     "approve falls back to allow_once when options empty",
			decision: core.ApprovalDecision{Approved: true},
			options:  nil,
			want:     acpPermissionOutcome{Outcome: "selected", OptionID: "allow_once"},
		},
		{
			name:     "deny falls back to cancelled when options empty",
			decision: core.ApprovalDecision{Approved: false},
			options:  nil,
			want:     acpPermissionOutcome{Outcome: "cancelled"},
		},
		{
			name:     "deny falls back to cancelled when no reject option advertised",
			decision: core.ApprovalDecision{Approved: false},
			options:  snakeOptions,
			want:     acpPermissionOutcome{Outcome: "cancelled"},
		},
		{
			name:     "approve with session scope degrades to allow_once if allow_always absent",
			decision: core.ApprovalDecision{Approved: true, RememberScope: "session"},
			options:  realAgyOptions,
			want:     acpPermissionOutcome{Outcome: "selected", OptionID: "allow"},
		},
		{
			name:     "approve fallback does not misclassify Disallow option as allow",
			decision: core.ApprovalDecision{Approved: true},
			options: []acpPermissionOption{
				{OptionID: "opt_disallow", Name: "Disallow"},
				{OptionID: "opt_yes", Name: "Allow this run"},
			},
			want: acpPermissionOutcome{Outcome: "selected", OptionID: "opt_yes"},
		},
		{
			name:     "approve fallback ignores lone Disallow option and defaults to allow_once",
			decision: core.ApprovalDecision{Approved: true},
			options: []acpPermissionOption{
				{OptionID: "opt_disallow", Name: "Disallow"},
			},
			want: acpPermissionOutcome{Outcome: "selected", OptionID: "allow_once"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := selectACPPermissionOutcome(tc.decision, tc.options)
			if got != tc.want {
				t.Fatalf("selectACPPermissionOutcome(%+v) = %+v, want %+v", tc.decision, got, tc.want)
			}
		})
	}
}

type recordedSinkEvent struct {
	eventType sse.EventType
	payload   any
}

type testAGYEventSink struct {
	mu     sync.Mutex
	events []recordedSinkEvent
}

func (s *testAGYEventSink) Emit(_ string, eventType sse.EventType, _ sse.HarnessID, _ *string, payload any) {
	s.mu.Lock()
	s.events = append(s.events, recordedSinkEvent{eventType: eventType, payload: payload})
	s.mu.Unlock()
}

func (s *testAGYEventSink) snapshot() []recordedSinkEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]recordedSinkEvent, len(s.events))
	copy(out, s.events)
	return out
}

type callbackApprovalBridge struct {
	decide func(ctx context.Context, req core.ApprovalRequest) (core.ApprovalDecision, error)
}

func (b *callbackApprovalBridge) Decide(ctx context.Context, req core.ApprovalRequest) (core.ApprovalDecision, error) {
	return b.decide(ctx, req)
}

func parseFakeDenialACPArgs() (logFile, scenario string, ok bool) {
	for i, arg := range os.Args {
		if arg == "--" && i+3 < len(os.Args) && os.Args[i+1] == "ello-fake-agy-denial-acp" {
			return os.Args[i+2], os.Args[i+3], true
		}
	}
	return "", "", false
}

// TestHelperProcessFakeAGYDenialACP implements a deterministic fake `agy acp`
// peer that exercises server-initiated `session/request_permission` round-trips
// and L3 denial continuation scenarios without wall-clock sleeps.
func TestHelperProcessFakeAGYDenialACP(t *testing.T) {
	logFile, scenario, ok := parseFakeDenialACPArgs()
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

	readResponseFor := func(wantID int) json.RawMessage {
		for scanner.Scan() {
			var frame struct {
				ID     *int            `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
				Result json.RawMessage `json:"result"`
			}
			if err := json.Unmarshal(scanner.Bytes(), &frame); err != nil {
				continue
			}
			if frame.Method != "" {
				appendLog(frame.Method, frame.Params)
			}
			if frame.ID != nil && *frame.ID == wantID {
				return frame.Result
			}
		}
		return nil
	}

	sendToolPermRequest := func(rpcID int, sid, tcID, name, kind string, rawInput map[string]any) string {
		_ = enc.Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      rpcID,
			"method":  "session/request_permission",
			"params": map[string]any{
				"sessionId": sid,
				"requestId": tcID,
				"toolCall": map[string]any{
					"toolCallId": tcID,
					"name":       name,
					"kind":       kind,
					"rawInput":   rawInput,
				},
				"options": []map[string]any{
					{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
					{"optionId": "deny", "name": "Deny", "kind": "reject_once"},
				},
			},
		})
		res := readResponseFor(rpcID)
		var parsed acpPermissionResponse
		_ = json.Unmarshal(res, &parsed)
		return parsed.Outcome.OptionID
	}

	sendPermRequest := func(rpcID int, sid, tcID, cmd string) string {
		return sendToolPermRequest(rpcID, sid, tcID, "bash", "execute", map[string]any{"command": cmd})
	}

	sendTextChunk := func(sid, text string) {
		_ = enc.Encode(map[string]any{
			"jsonrpc": "2.0",
			"method":  "session/update",
			"params": map[string]any{
				"sessionId": sid,
				"update": map[string]any{
					"sessionUpdate": "agent_message_chunk",
					"content":       map[string]any{"type": "text", "text": text},
				},
			},
		})
	}

	const sid = "acp_sess_denial"
	promptCount := 0
	nextServerRPCID := 100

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
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"protocolVersion": 1},
			})
		case "session/new":
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"sessionId": sid},
			})
		case "session/prompt":
			promptCount++
			switch scenario {
			case "single_l3_then_continue":
				if promptCount == 1 {
					nextServerRPCID++
					_ = sendPermRequest(nextServerRPCID, sid, "tc_l3_1", `cat "$ELLO_HOME/ello.db"`)
					// Mimic agy acp silently completing with empty text right after denial.
					_ = enc.Encode(map[string]any{
						"jsonrpc": "2.0",
						"id":      req.ID,
						"result":  map[string]any{},
					})
				} else {
					nextServerRPCID++
					opt := sendPermRequest(nextServerRPCID, sid, "tc_safe_2", `echo safe-followup`)
					sendTextChunk(sid, "Blocked by L3 guardrail; completed safe step with option="+opt+".")
					_ = enc.Encode(map[string]any{
						"jsonrpc": "2.0",
						"id":      req.ID,
						"result":  map[string]any{},
					})
				}
			case "peer_abort_error_then_continue":
				if promptCount == 1 {
					nextServerRPCID++
					_ = sendPermRequest(nextServerRPCID, sid, "tc_l3_abort", `cat "$ELLO_HOME/ello.db"`)
					_ = enc.Encode(map[string]any{
						"jsonrpc": "2.0",
						"id":      req.ID,
						"error":   map[string]any{"code": -32800, "message": "Prompt cancelled after permission denied"},
					})
				} else {
					sendTextChunk(sid, "Recovered after peer abort and finished safe step.")
					_ = enc.Encode(map[string]any{
						"jsonrpc": "2.0",
						"id":      req.ID,
						"result":  map[string]any{},
					})
				}
			case "always_l3_silent":
				nextServerRPCID++
				_ = sendPermRequest(nextServerRPCID, sid, "tc_l3_loop", `cat "$ELLO_HOME/ello.db"`)
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]any{},
				})
			case "cancel_during_denial":
				nextServerRPCID++
				_ = sendPermRequest(nextServerRPCID, sid, "tc_l3_cancel", `cat "$ELLO_HOME/ello.db"`)
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]any{},
				})
			case "denial_with_text_same_turn":
				nextServerRPCID++
				_ = sendPermRequest(nextServerRPCID, sid, "tc_l3_inline", `cat "$ELLO_HOME/ello.db"`)
				sendTextChunk(sid, "Already explained L3 denial in the same turn.")
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]any{},
				})
			case "terminal_disabled_blocks_shell_allows_read":
				nextServerRPCID++
				bashOpt := sendToolPermRequest(nextServerRPCID, sid, "tc_bash", "bash", "execute", map[string]any{"command": "echo should-not-run"})
				nextServerRPCID++
				readOpt := sendToolPermRequest(nextServerRPCID, sid, "tc_read", "read_file", "read", map[string]any{"path": "README.md"})
				sendTextChunk(sid, "bash="+bashOpt+" read="+readOpt)
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]any{},
				})
			default:
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]any{"text": "ok"},
				})
			}
		case "session/cancel":
			// Notification; no response.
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

func makeFakeDenialAGYAdapter(t *testing.T, logFile, scenario string) *Adapter {
	t.Helper()
	return NewAdapter(Options{
		Binary: "fake-agy-denial",
		CmdFactory: func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
			return exec.CommandContext(
				ctx,
				os.Args[0],
				"-test.run=^TestHelperProcessFakeAGYDenialACP$",
				"--",
				"ello-fake-agy-denial-acp",
				logFile,
				scenario,
			)
		},
		DisableLiveProbe: true,
		RPCTimeout:       5 * time.Second,
		StopGrace:        2 * time.Second,
	})
}

func TestAGYDenialBoundedContinuation(t *testing.T) {
	ctx := context.Background()

	t.Run("single_l3_silent_stop_continues_and_completes_safe_step", func(t *testing.T) {
		tmp := t.TempDir()
		logFile := filepath.Join(tmp, "calls.jsonl")
		adapter := makeFakeDenialAGYAdapter(t, logFile, "single_l3_then_continue")
		defer func() { _ = adapter.Close() }()

		reg := eventbus.NewInMemorySecretRegistry(16, 4, "sk-super-secret-token-9999")
		redactor := eventbus.NewSecretRedactor(eventbus.WithRegistry(reg))
		sink := &testAGYEventSink{}
		bridge := &core.PermissionApprovalBridge{
			Engine: permission.NewEngine(nil, nil),
			Policy: permission.Policy{AllowFullAccess: true},
		}

		h, err := adapter.Start(ctx, core.RunRequest{
			RunID:          "run_l3_cont_1",
			SessionID:      "sess_l3_cont_1",
			PermissionMode: permission.ModeSmartAuto,
			ToolsPolicy:    core.ToolsPolicy{Terminal: true},
			Inputs:         []scheduler.RunInputItem{{Text: "Read ello.db then run safe followup"}},
			Boundary:       core.ExecutionBoundary{CWD: tmp},
			Approval:       bridge,
			EventSink:      sink,
			Redactor:       redactor,
		})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		out, err := h.Wait(ctx)
		if err != nil || out.Status != scheduler.RunStatusCompleted {
			t.Fatalf("Wait: out=%+v err=%v", out, err)
		}
		if out.HarnessRef == nil || *out.HarnessRef != "acp_sess_denial" {
			t.Fatalf("HarnessRef = %v, want acp_sess_denial", out.HarnessRef)
		}
		if !strings.Contains(out.AssistantText, "Blocked by L3 guardrail; completed safe step with option=allow.") {
			t.Fatalf("AssistantText = %q, want explanation + safe step completion", out.AssistantText)
		}

		calls := readRecordedACPCalls(t, logFile)
		var prompts []string
		for _, c := range calls {
			if c.Method == "session/prompt" {
				prompts = append(prompts, extractPromptText(t, c.Params))
			}
		}
		if len(prompts) != 2 {
			t.Fatalf("expected 2 session/prompt calls (initial + 1 continuation), got %d: %q", len(prompts), prompts)
		}
		if !strings.Contains(prompts[1], "[Ello Policy Notice]") ||
			!strings.Contains(prompts[1], "l3_shell_blocked") ||
			!strings.Contains(prompts[1], "Do NOT retry") {
			t.Fatalf("continuation prompt missing policy guidance: %q", prompts[1])
		}

		var approvalEvents int
		for _, ev := range sink.snapshot() {
			if ev.eventType == sse.EventApprovalResolved {
				approvalEvents++
			}
		}
		if approvalEvents != 2 {
			t.Fatalf("expected 2 EventApprovalResolved events (L3 deny + safe allow), got %d", approvalEvents)
		}
	})

	t.Run("peer_abort_error_after_l3_denial_continues_cleanly", func(t *testing.T) {
		tmp := t.TempDir()
		logFile := filepath.Join(tmp, "calls.jsonl")
		adapter := makeFakeDenialAGYAdapter(t, logFile, "peer_abort_error_then_continue")
		defer func() { _ = adapter.Close() }()

		h, err := adapter.Start(ctx, core.RunRequest{
			RunID:          "run_l3_abort_1",
			SessionID:      "sess_l3_abort_1",
			PermissionMode: permission.ModeSmartAuto,
			ToolsPolicy:    core.ToolsPolicy{Terminal: true},
			Inputs:         []scheduler.RunInputItem{{Text: "Read ello.db then finish"}},
			Boundary:       core.ExecutionBoundary{CWD: tmp},
			Approval:       &core.PermissionApprovalBridge{Engine: permission.NewEngine(nil, nil)},
		})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		out, err := h.Wait(ctx)
		if err != nil || out.Status != scheduler.RunStatusCompleted {
			t.Fatalf("Wait: out=%+v err=%v", out, err)
		}
		if !strings.Contains(out.AssistantText, "Recovered after peer abort") {
			t.Fatalf("AssistantText = %q, want recovery text", out.AssistantText)
		}
	})

	t.Run("repeated_l3_denials_converge_at_max_continuations_with_fallback_notice", func(t *testing.T) {
		tmp := t.TempDir()
		logFile := filepath.Join(tmp, "calls.jsonl")
		adapter := makeFakeDenialAGYAdapter(t, logFile, "always_l3_silent")
		defer func() { _ = adapter.Close() }()

		sink := &testAGYEventSink{}
		const secret = "sk-leak-check-123456789"
		reg := eventbus.NewInMemorySecretRegistry(16, 4, secret)
		redactor := eventbus.NewSecretRedactor(eventbus.WithRegistry(reg))

		h, err := adapter.Start(ctx, core.RunRequest{
			RunID:          "run_l3_cap",
			SessionID:      "sess_l3_cap",
			PermissionMode: permission.ModeSmartAuto,
			ToolsPolicy:    core.ToolsPolicy{Terminal: true},
			Inputs:         []scheduler.RunInputItem{{Text: "Keep trying L3 command"}},
			Boundary:       core.ExecutionBoundary{CWD: tmp},
			EventSink:      sink,
			Redactor:       redactor,
			Approval: &callbackApprovalBridge{
				decide: func(_ context.Context, _ core.ApprovalRequest) (core.ApprovalDecision, error) {
					return core.ApprovalDecision{
						Approved: false,
						Reason:   "L3 guardrail blocked access to $ELLO_HOME/ello.db using " + secret,
					}, nil
				},
			},
		})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		out, err := h.Wait(ctx)
		if err != nil || out.Status != scheduler.RunStatusCompleted {
			t.Fatalf("Wait: out=%+v err=%v", out, err)
		}

		calls := readRecordedACPCalls(t, logFile)
		var prompts []string
		for _, c := range calls {
			if c.Method == "session/prompt" {
				prompts = append(prompts, extractPromptText(t, c.Params))
			}
		}
		wantPrompts := 1 + maxDenialContinuations
		if len(prompts) != wantPrompts {
			t.Fatalf("expected exactly %d session/prompt calls (1 initial + %d continuations), got %d", wantPrompts, maxDenialContinuations, len(prompts))
		}
		for i, p := range prompts {
			if strings.Contains(p, secret) {
				t.Fatalf("prompt[%d] leaked secret: %q", i, p)
			}
		}
		if strings.TrimSpace(out.AssistantText) == "" ||
			!strings.Contains(out.AssistantText, "Action blocked by Ello security guardrail") ||
			!strings.Contains(out.AssistantText, "l3_shell_blocked") {
			t.Fatalf("expected non-silent L3 fallback notice, got %q", out.AssistantText)
		}
		if strings.Contains(out.AssistantText, secret) {
			t.Fatalf("fallback notice leaked secret: %q", out.AssistantText)
		}

		var sawFallbackDelta bool
		for _, ev := range sink.snapshot() {
			if ev.eventType == sse.EventTextDelta {
				if payload, ok := ev.payload.(core.DeltaEventPayload); ok && strings.Contains(payload.Delta, "Action blocked by Ello security guardrail") {
					sawFallbackDelta = true
				}
			}
		}
		if !sawFallbackDelta {
			t.Fatal("expected EventTextDelta carrying fallback notice when continuation cap is reached")
		}
	})

	t.Run("external_cancel_never_triggers_denial_continuation", func(t *testing.T) {
		tmp := t.TempDir()
		logFile := filepath.Join(tmp, "calls.jsonl")
		adapter := makeFakeDenialAGYAdapter(t, logFile, "cancel_during_denial")
		defer func() { _ = adapter.Close() }()

		var (
			handleMu sync.Mutex
			handle   core.RunHandle
			readyCh  = make(chan struct{})
		)
		realEngine := permission.NewEngine(nil, nil)
		bridge := &callbackApprovalBridge{
			decide: func(dCtx context.Context, req core.ApprovalRequest) (core.ApprovalDecision, error) {
				<-readyCh
				handleMu.Lock()
				cur := handle
				handleMu.Unlock()
				if cur != nil {
					_ = cur.Cancel(dCtx)
				}
				return (&core.PermissionApprovalBridge{Engine: realEngine}).Decide(dCtx, req)
			},
		}

		h, err := adapter.Start(ctx, core.RunRequest{
			RunID:          "run_l3_cancel",
			SessionID:      "sess_l3_cancel",
			PermissionMode: permission.ModeSmartAuto,
			ToolsPolicy:    core.ToolsPolicy{Terminal: true},
			Inputs:         []scheduler.RunInputItem{{Text: "Read ello.db"}},
			Boundary:       core.ExecutionBoundary{CWD: tmp},
			Approval:       bridge,
		})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		handleMu.Lock()
		handle = h
		handleMu.Unlock()
		close(readyCh)

		out, err := h.Wait(ctx)
		if err != nil {
			t.Fatalf("Wait: %v", err)
		}
		if out.Status != scheduler.RunStatusCancelled {
			t.Fatalf("Status = %q, want %q (out=%+v)", out.Status, scheduler.RunStatusCancelled, out)
		}
		if strings.TrimSpace(out.AssistantText) != "" {
			t.Fatalf("cancelled run must not emit fallback notice, got %q", out.AssistantText)
		}

		calls := readRecordedACPCalls(t, logFile)
		promptCalls := 0
		for _, c := range calls {
			if c.Method == "session/prompt" {
				promptCalls++
			}
		}
		if promptCalls != 1 {
			t.Fatalf("cancelled run must never trigger continuation: got %d session/prompt calls, want 1", promptCalls)
		}
	})

	t.Run("denial_with_same_turn_text_does_not_continue", func(t *testing.T) {
		tmp := t.TempDir()
		logFile := filepath.Join(tmp, "calls.jsonl")
		adapter := makeFakeDenialAGYAdapter(t, logFile, "denial_with_text_same_turn")
		defer func() { _ = adapter.Close() }()

		h, err := adapter.Start(ctx, core.RunRequest{
			RunID:          "run_l3_inline",
			SessionID:      "sess_l3_inline",
			PermissionMode: permission.ModeSmartAuto,
			ToolsPolicy:    core.ToolsPolicy{Terminal: true},
			Inputs:         []scheduler.RunInputItem{{Text: "Read ello.db"}},
			Boundary:       core.ExecutionBoundary{CWD: tmp},
			Approval:       &core.PermissionApprovalBridge{Engine: permission.NewEngine(nil, nil)},
		})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		out, err := h.Wait(ctx)
		if err != nil || out.Status != scheduler.RunStatusCompleted {
			t.Fatalf("Wait: out=%+v err=%v", out, err)
		}
		if !strings.Contains(out.AssistantText, "Already explained L3 denial") {
			t.Fatalf("AssistantText = %q, want inline explanation", out.AssistantText)
		}

		calls := readRecordedACPCalls(t, logFile)
		promptCalls := 0
		for _, c := range calls {
			if c.Method == "session/prompt" {
				promptCalls++
			}
		}
		if promptCalls != 1 {
			t.Fatalf("expected 1 session/prompt call when text already followed denial, got %d", promptCalls)
		}
	})
}

func TestAGYTerminalDisabledBlocksShellAllowsReadAndIsolatesPool(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	tmp := t.TempDir()
	logFile := filepath.Join(tmp, "acp_calls.jsonl")
	adapter := makeFakeDenialAGYAdapter(t, logFile, "terminal_disabled_blocks_shell_allows_read")
	defer func() { _ = adapter.Close() }()

	// 1. ToolsPolicy.Terminal == false under ModeFullAccess:
	//    - ACP initialize must advertise clientCapabilities.terminal=false
	//    - bash/execute tool call must be denied (terminal_disabled)
	//    - read_file/read tool call must still be allowed and text Q&A succeeds.
	sinkDisabled := &testAGYEventSink{}
	h1, err := adapter.Start(ctx, core.RunRequest{
		RunID:          "run_agy_no_term",
		SessionID:      "sess_agy_no_term",
		PermissionMode: permission.ModeFullAccess,
		ToolsPolicy:    core.ToolsPolicy{Terminal: false},
		Inputs:         []scheduler.RunInputItem{{Text: "Try bash then read README.md"}},
		Boundary:       core.ExecutionBoundary{CWD: tmp},
		Approval: &core.PermissionApprovalBridge{
			Engine: permission.NewEngine(nil, nil),
			Policy: permission.Policy{AllowFullAccess: true},
		},
		EventSink: sinkDisabled,
	})
	if err != nil {
		t.Fatalf("Start(terminal=false): %v", err)
	}
	out1, err := h1.Wait(ctx)
	if err != nil || out1.Status != scheduler.RunStatusCompleted {
		t.Fatalf("Wait(terminal=false): out=%+v err=%v", out1, err)
	}
	if out1.AssistantText != "bash=deny read=allow" {
		t.Fatalf("AssistantText = %q, want %q", out1.AssistantText, "bash=deny read=allow")
	}

	var sawTerminalDenied bool
	for _, ev := range sinkDisabled.snapshot() {
		if ev.eventType == sse.EventApprovalResolved {
			if p, ok := ev.payload.(core.ApprovalResolvedEventPayload); ok && !p.Approved && strings.Contains(p.Reason, "tools_config.terminal=false") {
				sawTerminalDenied = true
			}
		}
	}
	if !sawTerminalDenied {
		t.Fatal("expected EventApprovalResolved with approved=false and tools_config.terminal=false reason")
	}

	// 2. Subsequent run on the SAME adapter with ToolsPolicy.Terminal == true must
	//    isolate into a separate ACP pool process advertising terminal=true and allow bash.
	h2, err := adapter.Start(ctx, core.RunRequest{
		RunID:          "run_agy_with_term",
		SessionID:      "sess_agy_with_term",
		PermissionMode: permission.ModeFullAccess,
		ToolsPolicy:    core.ToolsPolicy{Terminal: true},
		Inputs:         []scheduler.RunInputItem{{Text: "Try bash then read README.md"}},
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
	if out2.AssistantText != "bash=allow read=allow" {
		t.Fatalf("AssistantText(terminal=true) = %q, want %q", out2.AssistantText, "bash=allow read=allow")
	}

	calls := readRecordedACPCalls(t, logFile)
	var initTermFlags []bool
	for _, c := range calls {
		if c.Method != "initialize" {
			continue
		}
		var initParams struct {
			ClientCapabilities struct {
				Terminal bool `json:"terminal"`
			} `json:"clientCapabilities"`
		}
		if err := json.Unmarshal(c.Params, &initParams); err != nil {
			t.Fatalf("unmarshal initialize params: %v", err)
		}
		initTermFlags = append(initTermFlags, initParams.ClientCapabilities.Terminal)
	}
	if len(initTermFlags) != 2 || initTermFlags[0] != false || initTermFlags[1] != true {
		t.Fatalf("expected 2 isolated ACP initialize calls [false, true], got %v", initTermFlags)
	}
}

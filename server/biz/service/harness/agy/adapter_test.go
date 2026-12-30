package agy

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/harness/core"
	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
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
	mu       sync.Mutex
	events   []recordedSinkEvent
	notifyCh chan struct{}
}

func (s *testAGYEventSink) ensureNotifyLocked() chan struct{} {
	if s.notifyCh == nil {
		s.notifyCh = make(chan struct{}, 1)
	}
	return s.notifyCh
}

func (s *testAGYEventSink) Emit(_ string, eventType sse.EventType, _ sse.HarnessID, _ *string, payload any) {
	s.mu.Lock()
	s.events = append(s.events, recordedSinkEvent{eventType: eventType, payload: payload})
	ch := s.ensureNotifyLocked()
	s.mu.Unlock()
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (s *testAGYEventSink) snapshot() []recordedSinkEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]recordedSinkEvent, len(s.events))
	copy(out, s.events)
	return out
}

func (s *testAGYEventSink) waitForDelta(t *testing.T, substr string, timeout time.Duration) {
	t.Helper()
	s.mu.Lock()
	ch := s.ensureNotifyLocked()
	s.mu.Unlock()

	contains := func() bool {
		for _, ev := range s.snapshot() {
			switch p := ev.payload.(type) {
			case core.DeltaEventPayload:
				if strings.Contains(p.Delta, substr) {
					return true
				}
			case map[string]any:
				if txt, _ := p["delta"].(string); strings.Contains(txt, substr) {
					return true
				}
			}
		}
		return false
	}

	if contains() {
		return
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case <-ch:
			if contains() {
				return
			}
		case <-timer.C:
			t.Fatalf("timed out waiting for AGY delta containing %q", substr)
		}
	}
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
	curModel := "gemini-4-helium"
	curEffort := "medium"
	buildModelConfigOpts := func() []map[string]any {
		return []map[string]any{
			{
				"id":           "model",
				"category":     "model",
				"currentValue": curModel,
				"options": []map[string]any{
					{"value": "claude-sonnet-5-5", "name": "Claude Sonnet 5.5"},
					{"value": "gemini-4-helium", "name": "Gemini 4 Helium"},
				},
			},
			{
				"id":           "thought_level",
				"category":     "thought_level",
				"currentValue": curEffort,
				"options": []map[string]any{
					{"value": "low", "name": "Low"},
					{"value": "medium", "name": "Medium"},
					{"value": "high", "name": "High"},
					{"value": "xhigh", "name": "XHigh"},
				},
			},
		}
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
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"protocolVersion": 1},
			})
		case "session/new":
			if scenario == "model_config_and_effort" {
				curModel = "gemini-4-helium"
				curEffort = "medium"
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"sessionId":     sid,
						"configOptions": buildModelConfigOpts(),
					},
				})
				continue
			}
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"sessionId": sid},
			})
		case "session/set_config_option":
			var p struct {
				ConfigID string `json:"configId"`
				Value    string `json:"value"`
			}
			_ = json.Unmarshal(req.Params, &p)
			switch p.ConfigID {
			case "model":
				curModel = p.Value
			case "thought_level":
				curEffort = p.Value
			}
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"configOptions": buildModelConfigOpts()},
			})
		case "session/close":
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{},
			})
		case "session/prompt":
			promptCount++
			switch scenario {
			case "model_config_and_effort":
				sendTextChunk(sid, "model="+curModel+" effort="+curEffort)
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"usage": map[string]any{
							"inputTokens":  12,
							"outputTokens": 8,
						},
					},
				})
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
			if ev.eventType == sse.EventApprovalRequested || ev.eventType == sse.EventApprovalResolved {
				approvalEvents++
			}
		}
		if approvalEvents != 0 {
			t.Fatalf("expected 0 interactive approval SSE events for policy L3 block + auto-allow, got %d", approvalEvents)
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

func TestAGYInitializeAdvertisesTerminalAndAllowsShellInFullAccess(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	tmp := t.TempDir()
	logFile := filepath.Join(tmp, "acp_calls.jsonl")
	adapter := makeFakeDenialAGYAdapter(t, logFile, "terminal_disabled_blocks_shell_allows_read")
	defer func() { _ = adapter.Close() }()

	h, err := adapter.Start(ctx, core.RunRequest{
		RunID:          "run_agy_with_term",
		SessionID:      "sess_agy_with_term",
		PermissionMode: permission.ModeFullAccess,
		Inputs:         []scheduler.RunInputItem{{Text: "Try bash then read README.md"}},
		Boundary:       core.ExecutionBoundary{CWD: tmp},
		Approval: &core.PermissionApprovalBridge{
			Engine: permission.NewEngine(nil, nil),
			Policy: permission.Policy{AllowFullAccess: true},
		},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	out, err := h.Wait(ctx)
	if err != nil || out.Status != scheduler.RunStatusCompleted {
		t.Fatalf("Wait: out=%+v err=%v", out, err)
	}
	if out.AssistantText != "bash=allow read=allow" {
		t.Fatalf("AssistantText = %q, want %q", out.AssistantText, "bash=allow read=allow")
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
	if len(initTermFlags) != 1 || !initTermFlags[0] {
		t.Fatalf("expected 1 ACP initialize call with terminal=true, got %v", initTermFlags)
	}
}

func TestResolveModelChoiceAndSchemas(t *testing.T) {
	t.Parallel()

	schemas := []core.ModelCapabilitySchema{
		{ModelID: "claude-sonnet-5-5"},
		{ModelID: "gemini-4-helium"},
	}

	cases := []struct {
		name           string
		reqModel       string
		effort         string
		effortExplicit bool
		wantModel      string
		wantEffort     string
		wantFolded     bool
		wantErr        bool
	}{
		{
			name:       "direct exact match preserves inherited default effort",
			reqModel:   "claude-sonnet-5-5",
			effort:     "medium",
			wantModel:  "claude-sonnet-5-5",
			wantEffort: "medium",
		},
		{
			name:      "direct case insensitive match",
			reqModel:  "GEMINI-4-HELIUM",
			wantModel: "gemini-4-helium",
		},
		{
			name:       "fold -low suffix overrides inherited default medium",
			reqModel:   "gemini-4-helium-low",
			effort:     "medium",
			wantModel:  "gemini-4-helium",
			wantEffort: "low",
			wantFolded: true,
		},
		{
			name:       "fold -medium suffix",
			reqModel:   "claude-sonnet-5-5-medium",
			effort:     "low",
			wantModel:  "claude-sonnet-5-5",
			wantEffort: "medium",
			wantFolded: true,
		},
		{
			name:       "fold -high suffix overrides inherited default medium",
			reqModel:   "claude-sonnet-5-5-HIGH",
			effort:     "medium",
			wantModel:  "claude-sonnet-5-5",
			wantEffort: "high",
			wantFolded: true,
		},
		{
			name:       "fold -xhigh suffix overrides inherited default medium",
			reqModel:   "claude-sonnet-5-5-xhigh",
			effort:     "medium",
			wantModel:  "claude-sonnet-5-5",
			wantEffort: "xhigh",
			wantFolded: true,
		},
		{
			name:           "explicit effort overrides suffix effort",
			reqModel:       "claude-sonnet-5-5-low",
			effort:         "high",
			effortExplicit: true,
			wantModel:      "claude-sonnet-5-5",
			wantEffort:     "high",
			wantFolded:     true,
		},
		{
			name:           "explicit medium override wins over -high suffix",
			reqModel:       "claude-sonnet-5-5-high",
			effort:         "medium",
			effortExplicit: true,
			wantModel:      "claude-sonnet-5-5",
			wantEffort:     "medium",
			wantFolded:     true,
		},
		{
			name:     "unknown model returns 422 fail fast",
			reqModel: "claude-sonnet-999",
			wantErr:  true,
		},
		{
			name:     "unsupported suffix does not silently match",
			reqModel: "claude-sonnet-5-5-ultra",
			wantErr:  true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := ResolveModelInSchemas(tc.reqModel, tc.effort, tc.effortExplicit, schemas)
			if tc.wantErr {
				if !errors.Is(err, errno.ValidationError) {
					t.Fatalf("ResolveModelInSchemas(%q) err=%v, want errno.ValidationError", tc.reqModel, err)
				}
				appErr := errno.FromError(err)
				if appErr.HTTPStatus() != 422 || appErr.Code() != "common.validation_error" || appErr.Retryable() {
					t.Fatalf("unexpected error metadata: status=%d code=%q retryable=%v", appErr.HTTPStatus(), appErr.Code(), appErr.Retryable())
				}
				if !strings.Contains(appErr.Detail(), "claude-sonnet-5-5") || !strings.Contains(appErr.Detail(), "gemini-4-helium") {
					t.Fatalf("error detail missing available models: %q", appErr.Detail())
				}
				if !strings.Contains(appErr.Hint(), "claude-sonnet-5-5") || !strings.Contains(appErr.Details()["available_models"], "gemini-4-helium") {
					t.Fatalf("error hint/details missing available models: hint=%q details=%+v", appErr.Hint(), appErr.Details())
				}
				return
			}
			if err != nil {
				t.Fatalf("ResolveModelInSchemas(%q, %q, %v): unexpected err=%v", tc.reqModel, tc.effort, tc.effortExplicit, err)
			}
			if got.Model != tc.wantModel || got.Effort != tc.wantEffort || got.Folded != tc.wantFolded {
				t.Fatalf("ResolveModelInSchemas(%q, %q, %v) = %+v, want model=%q effort=%q folded=%v",
					tc.reqModel, tc.effort, tc.effortExplicit, got, tc.wantModel, tc.wantEffort, tc.wantFolded)
			}
		})
	}
}

func TestAGYModelSuffixFoldingAndUnknownModelFailFast(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	t.Run("fold_all_four_suffixes_and_echo_normalized_metadata", func(t *testing.T) {
		cases := []struct {
			reqModel       string
			reqEffort      string
			effortExplicit bool
			wantModel      string
			wantEffort     string
		}{
			{reqModel: "claude-sonnet-5-5-low", reqEffort: "medium", effortExplicit: false, wantModel: "claude-sonnet-5-5", wantEffort: "low"},
			{reqModel: "claude-sonnet-5-5-medium", reqEffort: "high", effortExplicit: false, wantModel: "claude-sonnet-5-5", wantEffort: "medium"},
			{reqModel: "claude-sonnet-5-5-high", reqEffort: "medium", effortExplicit: false, wantModel: "claude-sonnet-5-5", wantEffort: "high"},
			{reqModel: "gemini-4-helium-xhigh", reqEffort: "medium", effortExplicit: false, wantModel: "gemini-4-helium", wantEffort: "xhigh"},
			{reqModel: "claude-sonnet-5-5-low", reqEffort: "high", effortExplicit: true, wantModel: "claude-sonnet-5-5", wantEffort: "high"},
		}

		for _, tc := range cases {
			tmp := t.TempDir()
			logFile := filepath.Join(tmp, "calls.jsonl")
			adapter := makeFakeDenialAGYAdapter(t, logFile, "model_config_and_effort")
			sink := &testAGYEventSink{}

			h, err := adapter.Start(ctx, core.RunRequest{
				RunID:          "run_fold_" + tc.reqModel,
				SessionID:      "sess_fold_" + tc.reqModel,
				Model:          tc.reqModel,
				Effort:         tc.reqEffort,
				EffortExplicit: tc.effortExplicit,
				Inputs:         []scheduler.RunInputItem{{Text: "ping"}},
				Boundary:       core.ExecutionBoundary{CWD: tmp},
				EventSink:      sink,
			})
			if err != nil {
				_ = adapter.Close()
				t.Fatalf("Start(%q, %q): %v", tc.reqModel, tc.reqEffort, err)
			}
			out, err := h.Wait(ctx)
			_ = adapter.Close()
			if err != nil || out.Status != scheduler.RunStatusCompleted {
				t.Fatalf("Wait(%q): out=%+v err=%v", tc.reqModel, out, err)
			}
			wantText := "model=" + tc.wantModel + " effort=" + tc.wantEffort
			if out.AssistantText != wantText {
				t.Fatalf("(%q, %q) AssistantText = %q, want %q", tc.reqModel, tc.reqEffort, out.AssistantText, wantText)
			}
			if out.Usage == nil || out.Usage.Model != tc.wantModel {
				t.Fatalf("(%q, %q) Usage = %+v, want normalized model %q", tc.reqModel, tc.reqEffort, out.Usage, tc.wantModel)
			}
			agyH, ok := h.(*agyHandle)
			if !ok {
				t.Fatalf("expected *agyHandle, got %T", h)
			}
			if agyH.EffectiveModel() != tc.wantModel || agyH.EffectiveEffort() != tc.wantEffort {
				t.Fatalf("Effective=(%q, %q), want (%q, %q)", agyH.EffectiveModel(), agyH.EffectiveEffort(), tc.wantModel, tc.wantEffort)
			}

			var sawNotice bool
			for _, ev := range sink.snapshot() {
				if ev.eventType == sse.EventSystemNotice {
					if payload, ok := ev.payload.(core.SystemNoticeEventPayload); ok && payload.Code == "AGY_MODEL_NORMALIZED" {
						if strings.Contains(payload.Message, tc.wantModel) && strings.Contains(payload.Message, tc.wantEffort) {
							sawNotice = true
						}
					}
				}
			}
			if !sawNotice {
				t.Fatalf("(%q, %q): expected AGY_MODEL_NORMALIZED system notice echoing %q & %q", tc.reqModel, tc.reqEffort, tc.wantModel, tc.wantEffort)
			}
		}
	})

	t.Run("unknown_model_fails_fast_422_and_preserves_pool_health", func(t *testing.T) {
		tmp := t.TempDir()
		logFile := filepath.Join(tmp, "calls.jsonl")
		adapter := makeFakeDenialAGYAdapter(t, logFile, "model_config_and_effort")
		defer func() { _ = adapter.Close() }()

		sink := &testAGYEventSink{}
		hBad, err := adapter.Start(ctx, core.RunRequest{
			RunID:     "run_unknown_model",
			SessionID: "sess_unknown_model",
			Model:     "nonexistent-model-999",
			Inputs:    []scheduler.RunInputItem{{Text: "should not prompt"}},
			Boundary:  core.ExecutionBoundary{CWD: tmp},
			EventSink: sink,
		})
		if err != nil {
			t.Fatalf("Start(unknown): %v", err)
		}
		badPID := hBad.PID()
		outBad, err := hBad.Wait(ctx)
		if err != nil {
			t.Fatalf("Wait(unknown): %v", err)
		}
		if outBad.Status != scheduler.RunStatusFailed {
			t.Fatalf("Status = %q, want failed (out=%+v)", outBad.Status, outBad)
		}
		if outBad.ErrorCode == nil || *outBad.ErrorCode != "common.validation_error" {
			t.Fatalf("ErrorCode = %v, want common.validation_error", outBad.ErrorCode)
		}
		if outBad.ErrorMessage == nil || !strings.Contains(*outBad.ErrorMessage, "claude-sonnet-5-5") || !strings.Contains(*outBad.ErrorMessage, "gemini-4-helium") {
			t.Fatalf("ErrorMessage = %v, want available AGY models listed", outBad.ErrorMessage)
		}

		// Verify EventError carried HTTP 422, retryable=false, and available_models hint/details.
		var saw422Err bool
		for _, ev := range sink.snapshot() {
			if ev.eventType == sse.EventError {
				if payload, ok := ev.payload.(core.ErrorEventPayload); ok {
					if payload.Status == 422 && payload.Code == "common.validation_error" && !payload.Retryable &&
						strings.Contains(payload.Hint, "claude-sonnet-5-5") &&
						strings.Contains(payload.Details["available_models"], "gemini-4-helium") {
						saw422Err = true
					}
				}
			}
		}
		if !saw422Err {
			t.Fatalf("expected EventError with 422/common.validation_error/retryable=false/available_models, got %+v", sink.snapshot())
		}

		// Verify session/prompt was NEVER invoked and orphan ACP session was closed.
		calls := readRecordedACPCalls(t, logFile)
		var sawClose bool
		for _, c := range calls {
			if c.Method == "session/prompt" {
				t.Fatalf("unknown model must fail fast before session/prompt; calls=%+v", calls)
			}
			if c.Method == "session/close" {
				sawClose = true
			}
		}
		if !sawClose {
			t.Fatalf("expected session/close on orphan session after 422 model validation failure")
		}

		// Follow-up valid run must reuse the same healthy pooled ACP subprocess.
		hGood, err := adapter.Start(ctx, core.RunRequest{
			RunID:     "run_after_422",
			SessionID: "sess_after_422",
			Model:     "claude-sonnet-5-5-high",
			Inputs:    []scheduler.RunInputItem{{Text: "hello"}},
			Boundary:  core.ExecutionBoundary{CWD: tmp},
		})
		if err != nil {
			t.Fatalf("Start(valid after 422): %v", err)
		}
		if hGood.PID() != badPID {
			t.Fatalf("expected pooled ACP client to remain healthy after 422 validation error: pid=%d want=%d", hGood.PID(), badPID)
		}
		outGood, err := hGood.Wait(ctx)
		if err != nil || outGood.Status != scheduler.RunStatusCompleted || outGood.AssistantText != "model=claude-sonnet-5-5 effort=high" {
			t.Fatalf("follow-up valid run failed: out=%+v err=%v", outGood, err)
		}
	})

	t.Run("warm_probe_cache_rejects_unknown_model_synchronously_on_start", func(t *testing.T) {
		tmp := t.TempDir()
		logFile := filepath.Join(tmp, "calls.jsonl")
		adapter := makeFakeDenialAGYAdapter(t, logFile, "model_config_and_effort")
		defer func() { _ = adapter.Close() }()

		adapter.probeCache.set(adapter.currentTime(), agyDiscoverySnapshot{
			models: []core.ModelCapabilitySchema{
				{ModelID: "claude-sonnet-5-5"},
				{ModelID: "gemini-4-helium"},
			},
			authKnown: true,
			authed:    true,
		})

		_, err := adapter.Start(ctx, core.RunRequest{
			RunID:     "run_sync_422",
			SessionID: "sess_sync_422",
			Model:     "totally-unknown-model",
			Inputs:    []scheduler.RunInputItem{{Text: "hello"}},
			Boundary:  core.ExecutionBoundary{CWD: tmp},
		})
		if !errors.Is(err, errno.ValidationError) {
			t.Fatalf("Start with warm probe cache and unknown model: err=%v, want errno.ValidationError", err)
		}
		appErr := errno.FromError(err)
		if appErr.HTTPStatus() != 422 || appErr.Retryable() || !strings.Contains(appErr.Hint(), "claude-sonnet-5-5") {
			t.Fatalf("unexpected sync 422 error: status=%d retryable=%v hint=%q", appErr.HTTPStatus(), appErr.Retryable(), appErr.Hint())
		}
		if _, statErr := os.Stat(logFile); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("sync pre-validation must fail before spawning ACP subprocess")
		}
	})

	t.Run("scheduler_resolve_effective_config_end_to_end_preserves_suffix_over_bot_default_medium", func(t *testing.T) {
		strPtr := func(s string) *string { return &s }
		cases := []struct {
			name               string
			botDefaultEffort   string
			modelOverride      string
			effortOverride     *string
			warmCache          bool
			wantConfigEffort   string
			wantEffortExplicit bool
			wantACPModel       string
			wantACPEffort      string
			wantFoldedNotice   bool
		}{
			{
				name:               "cold_cache_bot_default_medium_yields_to_high_suffix",
				botDefaultEffort:   "medium",
				modelOverride:      "claude-sonnet-5-5-high",
				effortOverride:     nil,
				warmCache:          false,
				wantConfigEffort:   "medium",
				wantEffortExplicit: false,
				wantACPModel:       "claude-sonnet-5-5",
				wantACPEffort:      "high",
				wantFoldedNotice:   true,
			},
			{
				name:               "warm_cache_bot_default_medium_yields_to_low_suffix",
				botDefaultEffort:   "medium",
				modelOverride:      "gemini-4-helium-low",
				effortOverride:     nil,
				warmCache:          true,
				wantConfigEffort:   "medium",
				wantEffortExplicit: false,
				wantACPModel:       "gemini-4-helium",
				wantACPEffort:      "low",
				wantFoldedNotice:   true,
			},
			{
				name:               "explicit_session_effort_override_wins_over_high_suffix",
				botDefaultEffort:   "medium",
				modelOverride:      "claude-sonnet-5-5-high",
				effortOverride:     strPtr("low"),
				warmCache:          false,
				wantConfigEffort:   "low",
				wantEffortExplicit: true,
				wantACPModel:       "claude-sonnet-5-5",
				wantACPEffort:      "low",
				wantFoldedNotice:   true,
			},
			{
				name:               "warm_cache_explicit_medium_override_wins_over_high_suffix",
				botDefaultEffort:   "medium",
				modelOverride:      "claude-sonnet-5-5-high",
				effortOverride:     strPtr("medium"),
				warmCache:          true,
				wantConfigEffort:   "medium",
				wantEffortExplicit: true,
				wantACPModel:       "claude-sonnet-5-5",
				wantACPEffort:      "medium",
				wantFoldedNotice:   true,
			},
			{
				name:               "bare_model_without_suffix_keeps_inherited_bot_default_effort",
				botDefaultEffort:   "high",
				modelOverride:      "claude-sonnet-5-5",
				effortOverride:     nil,
				warmCache:          false,
				wantConfigEffort:   "high",
				wantEffortExplicit: false,
				wantACPModel:       "claude-sonnet-5-5",
				wantACPEffort:      "high",
				wantFoldedNotice:   false,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				botRow := &model.Bot{DefaultEffort: tc.botDefaultEffort}
				sessRow := &model.Session{
					ModelOverride:  strPtr(tc.modelOverride),
					EffortOverride: tc.effortOverride,
				}
				eff := scheduler.ResolveEffectiveConfig(sessRow, botRow)
				if eff.Effort != tc.wantConfigEffort || eff.EffortExplicit != tc.wantEffortExplicit {
					t.Fatalf("ResolveEffectiveConfig = (effort=%q explicit=%v), want (%q, %v)",
						eff.Effort, eff.EffortExplicit, tc.wantConfigEffort, tc.wantEffortExplicit)
				}

				tmp := t.TempDir()
				logFile := filepath.Join(tmp, "calls.jsonl")
				adapter := makeFakeDenialAGYAdapter(t, logFile, "model_config_and_effort")
				defer func() { _ = adapter.Close() }()
				if tc.warmCache {
					adapter.probeCache.set(adapter.currentTime(), agyDiscoverySnapshot{
						models: []core.ModelCapabilitySchema{
							{ModelID: "claude-sonnet-5-5"},
							{ModelID: "gemini-4-helium"},
						},
						authKnown: true,
						authed:    true,
					})
				}

				sink := &testAGYEventSink{}
				h, err := adapter.Start(ctx, core.RunRequest{
					RunID:          "run_sched_" + tc.name,
					SessionID:      "sess_sched_" + tc.name,
					Model:          *eff.Model,
					Effort:         eff.Effort,
					EffortExplicit: eff.EffortExplicit,
					Inputs:         []scheduler.RunInputItem{{Text: "ping"}},
					Boundary:       core.ExecutionBoundary{CWD: tmp},
					EventSink:      sink,
				})
				if err != nil {
					t.Fatalf("Start: %v", err)
				}
				out, err := h.Wait(ctx)
				if err != nil || out.Status != scheduler.RunStatusCompleted {
					t.Fatalf("Wait: out=%+v err=%v", out, err)
				}
				wantText := "model=" + tc.wantACPModel + " effort=" + tc.wantACPEffort
				if out.AssistantText != wantText {
					t.Fatalf("ACP observed %q, want %q", out.AssistantText, wantText)
				}
				agyH := h.(*agyHandle)
				if agyH.EffectiveModel() != tc.wantACPModel || agyH.EffectiveEffort() != tc.wantACPEffort {
					t.Fatalf("Effective=(%q, %q), want (%q, %q)", agyH.EffectiveModel(), agyH.EffectiveEffort(), tc.wantACPModel, tc.wantACPEffort)
				}

				var sawNotice bool
				for _, ev := range sink.snapshot() {
					if ev.eventType == sse.EventSystemNotice {
						if p, ok := ev.payload.(core.SystemNoticeEventPayload); ok && p.Code == "AGY_MODEL_NORMALIZED" {
							sawNotice = true
						}
					}
				}
				if sawNotice != tc.wantFoldedNotice {
					t.Fatalf("AGY_MODEL_NORMALIZED emitted=%v, want %v", sawNotice, tc.wantFoldedNotice)
				}
			})
		}
	})
}

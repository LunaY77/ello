package harness_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/harness"
	hagy "github.com/LunaY77/ello/server/biz/service/harness/agy"
	"github.com/LunaY77/ello/server/biz/service/harness/claude"
	"github.com/LunaY77/ello/server/biz/service/harness/codex"
	"github.com/LunaY77/ello/server/biz/service/harness/core"
	"github.com/LunaY77/ello/server/biz/service/harness/native"
	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/proc"
)

type recordingSink struct {
	mu       sync.Mutex
	events   []sse.StreamEvent
	onEvent  func(ev sse.StreamEvent)
	redactor *eventbus.SecretRedactor
}

func (s *recordingSink) Emit(sessionID string, eventType sse.EventType, harnessID sse.HarnessID, runID *string, payload any) {
	raw, err := sse.NormalizeEventPayload(payload)
	if err != nil {
		raw = json.RawMessage(`{}`)
	}
	if s.redactor != nil {
		raw = sse.RedactEventPayload(s.redactor, raw)
	}
	ev := sse.StreamEvent{
		Event:     eventType,
		SessionID: sessionID,
		Harness:   harnessID,
		RunID:     runID,
		Payload:   raw,
	}
	s.mu.Lock()
	s.events = append(s.events, ev)
	cb := s.onEvent
	s.mu.Unlock()
	if cb != nil {
		cb(ev)
	}
}

func eventDelta(ev sse.StreamEvent) string {
	var body struct {
		Delta string `json:"delta"`
	}
	_ = json.Unmarshal(ev.Payload, &body)
	return body.Delta
}

func (s *recordingSink) snapshot() []sse.StreamEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]sse.StreamEvent, len(s.events))
	copy(out, s.events)
	return out
}

func TestClaudeStreamJSONApprovalRedactionAndSteer(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	redactor := eventbus.NewSecretRedactor()
	adapter := claude.NewAdapter(claude.Options{
		Binary:     "claude",
		CmdFactory: helperCmdFactory("claude-ok", "ELLO_EXPECT_STEER=1"),
		Redactor:   redactor,
	})

	// Verify --resume argv generation & zero --restricted flag.
	resumeRef := "claude_prev_99"
	argv := adapter.BuildArgv(core.RunRequest{
		Model:          "claude-sonnet-4-6",
		Effort:         "high",
		HarnessRef:     &resumeRef,
		PermissionMode: permission.ModeAcceptEdits,
	})
	joinedArgv := strings.Join(argv, " ")
	if !strings.Contains(joinedArgv, "--resume=claude_prev_99") || strings.Contains(joinedArgv, "--restricted") {
		t.Fatalf("unexpected Claude argv: %s", joinedArgv)
	}

	readyForSteer := make(chan struct{}, 1)
	sink := &recordingSink{
		redactor: redactor,
		onEvent: func(ev sse.StreamEvent) {
			if ev.Event == sse.EventTextDelta {
				if d := eventDelta(ev); strings.Contains(d, "READY_FOR_STEER") {
					select {
					case readyForSteer <- struct{}{}:
					default:
					}
				}
			}
		},
	}

	// Wire real permission.Engine into PermissionApprovalBridge.
	bridge := &core.PermissionApprovalBridge{
		Engine: permission.NewEngine(nil, nil),
		InteractiveApprover: func(_ context.Context, req core.ApprovalRequest) (core.ApprovalDecision, error) {
			if req.OnRequested != nil {
				req.OnRequested(core.ApprovalRequestedEventPayload{
					RequestID:   req.RequestID,
					InboxItemID: "inb_test_claude_1",
					ToolName:    req.ToolName,
					Arguments:   req.RawArguments,
					Summary:     "Run command",
					ArgsHash:    "hash_claude_1",
					Revision:    1,
					RiskLevel:   "L2",
				})
			}
			return core.ApprovalDecision{Approved: req.ToolName == "bash", Reason: "approved by test"}, nil
		},
	}

	handle, err := adapter.Start(ctx, core.RunRequest{
		RunID:          "run_claude_1",
		SessionID:      "sess_claude_1",
		BotID:          "bot_1",
		Model:          "claude-sonnet-4-6",
		PermissionMode: permission.ModeAcceptEdits,
		Inputs:         []scheduler.RunInputItem{{Text: "Say hello"}},
		Boundary:       core.ExecutionBoundary{CWD: t.TempDir()},
		EventSink:      sink,
		Approval:       bridge,
		Redactor:       redactor,
	})
	if err != nil {
		t.Fatalf("ClaudeAdapter.Start: %v", err)
	}

	select {
	case <-readyForSteer:
	case <-ctx.Done():
		t.Fatalf("timed out waiting for READY_FOR_STEER")
	}

	steered, err := handle.Steer(ctx, scheduler.RunInputItem{Text: "steered-suffix"})
	if err != nil || !steered {
		t.Fatalf("Claude Steer failed: steered=%v err=%v", steered, err)
	}

	outcome, err := handle.Wait(ctx)
	if err != nil {
		t.Fatalf("Claude Wait: %v", err)
	}
	if outcome.Status != scheduler.RunStatusCompleted {
		t.Fatalf("expected completed, got %+v", outcome)
	}
	if outcome.HarnessRef == nil || *outcome.HarnessRef != "claude_sess_123" {
		t.Fatalf("expected HarnessRef claude_sess_123, got %v", outcome.HarnessRef)
	}
	if !strings.Contains(outcome.AssistantText, "steered-suffix") {
		t.Fatalf("expected steered text in output, got %q", outcome.AssistantText)
	}
	if outcome.Usage == nil || outcome.Usage.InputTokens != 120 || outcome.Usage.OutputTokens != 45 {
		t.Fatalf("unexpected Claude usage: %+v", outcome.Usage)
	}
	if outcome.LastSuggestion == nil || *outcome.LastSuggestion != "Run unit tests" {
		t.Fatalf("unexpected LastSuggestion: %v", outcome.LastSuggestion)
	}

	// Verify SecretRedactor scrubbed the secret token from tool_result events.
	events := sink.snapshot()
	var sawApproval, sawToolFinished bool
	for _, ev := range events {
		raw, _ := json.Marshal(ev.Payload)
		if strings.Contains(string(raw), "sk-proj-1234567890abcdefghijklmnop") {
			t.Fatalf("raw secret leaked in SSE payload: %s", string(raw))
		}
		if ev.Event == sse.EventApprovalResolved {
			sawApproval = true
		}
		if ev.Event == sse.EventToolFinished {
			sawToolFinished = true
		}
	}
	if !sawApproval || !sawToolFinished {
		t.Fatalf("expected approval.resolved and tool.finished events, sawApproval=%v sawToolFinished=%v", sawApproval, sawToolFinished)
	}
}

func TestClaudeTreeGuardReapsGrandchildOnCancel(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	adapter := claude.NewAdapter(claude.Options{
		Binary:     "claude",
		CmdFactory: helperCmdFactory("claude-grandchild"),
		StopGrace:  200 * time.Millisecond,
	})

	grandPIDCh := make(chan int, 1)
	sink := &recordingSink{
		onEvent: func(ev sse.StreamEvent) {
			if ev.Event == sse.EventTextDelta {
				if d := eventDelta(ev); strings.HasPrefix(d, "GRANDCHILD_PID=") {
					if pid, err := strconv.Atoi(strings.TrimPrefix(d, "GRANDCHILD_PID=")); err == nil {
						select {
						case grandPIDCh <- pid:
						default:
						}
					}
				}
			}
		},
	}

	handle, err := adapter.Start(ctx, core.RunRequest{
		RunID:     "run_tree_1",
		SessionID: "sess_tree_1",
		Inputs:    []scheduler.RunInputItem{{Text: "spawn grandchild"}},
		Boundary:  core.ExecutionBoundary{CWD: t.TempDir()},
		EventSink: sink,
	})
	if err != nil {
		t.Fatalf("Start grandchild helper: %v", err)
	}

	var grandPID int
	select {
	case grandPID = <-grandPIDCh:
	case <-ctx.Done():
		t.Fatalf("timed out waiting for grandchild PID")
	}

	if err := handle.Cancel(ctx); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	outcome, err := handle.Wait(ctx)
	if err != nil {
		t.Fatalf("Wait after Cancel: %v", err)
	}
	if outcome.Status != scheduler.RunStatusCancelled {
		t.Fatalf("expected cancelled status, got %s", outcome.Status)
	}

	// Poll briefly (bounded deadline) for OS process table cleanup of grandchild PID.
	deadline := time.Now().Add(3 * time.Second)
	for proc.IsProcessAlive(grandPID) && time.Now().Before(deadline) {
		runtimeGoschedWait()
	}
	if proc.IsProcessAlive(grandPID) {
		t.Fatalf("grandchild PID %d survived TreeGuard cancel!", grandPID)
	}
}

func runtimeGoschedWait() {
	timer := time.NewTimer(20 * time.Millisecond)
	defer timer.Stop()
	<-timer.C
}

func TestCodexJSONRPCBidirectionalAndDisconnectCleanup(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// 1. Happy path: initialize -> thread/start -> turn/start -> approval RPC -> notifications -> turn/completed.
	adapter := codex.NewAdapter(codex.Options{
		Binary:     "codex",
		CmdFactory: helperCmdFactory("codex-ok"),
		RPCTimeout: 5 * time.Second,
	})
	sink := &recordingSink{redactor: eventbus.NewSecretRedactor()}
	bridge := &core.PermissionApprovalBridge{
		Engine: permission.NewEngine(nil, nil),
		InteractiveApprover: func(_ context.Context, _ core.ApprovalRequest) (core.ApprovalDecision, error) {
			return core.ApprovalDecision{Approved: true}, nil
		},
	}

	handle, err := adapter.Start(ctx, core.RunRequest{
		RunID:          "run_codex_1",
		SessionID:      "sess_codex_1",
		BotID:          "bot_1",
		Model:          "gpt-5.4",
		PermissionMode: permission.ModeAcceptEdits,
		Inputs:         []scheduler.RunInputItem{{Text: "check repo status"}},
		Boundary:       core.ExecutionBoundary{CWD: t.TempDir()},
		EventSink:      sink,
		Approval:       bridge,
	})
	if err != nil {
		t.Fatalf("CodexAdapter.Start: %v", err)
	}

	outcome, err := handle.Wait(ctx)
	if err != nil {
		t.Fatalf("Codex Wait: %v", err)
	}
	if outcome.Status != scheduler.RunStatusCompleted || outcome.AssistantText != "Codex reply ok" {
		t.Fatalf("unexpected Codex outcome: %+v", outcome)
	}
	if outcome.HarnessRef == nil || *outcome.HarnessRef != "thr_999" {
		t.Fatalf("expected threadId thr_999, got %v", outcome.HarnessRef)
	}
	if outcome.Usage == nil || outcome.Usage.InputTokens != 200 || outcome.Usage.OutputTokens != 80 {
		t.Fatalf("unexpected Codex usage: %+v", outcome.Usage)
	}

	// 2. Disconnect cleanup: abrupt peer exit mid-RPC must fail pending Call cleanly without hang.
	dropAdapter := codex.NewAdapter(codex.Options{
		Binary:     "codex",
		CmdFactory: helperCmdFactory("codex-drop"),
		RPCTimeout: 5 * time.Second,
	})
	if _, err := dropAdapter.Start(ctx, core.RunRequest{
		RunID:     "run_codex_drop",
		SessionID: "sess_codex_drop",
		Inputs:    []scheduler.RunInputItem{{Text: "drop test"}},
		Boundary:  core.ExecutionBoundary{CWD: t.TempDir()},
	}); err == nil {
		t.Fatalf("expected Start to return disconnect error when peer drops mid-handshake")
	}
}

func TestSessionRunnerBridgeEndToEndWithScheduler(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	tmpDir := t.TempDir()
	db := dal.OpenMigratedMemoryDB(t)

	noSync := false
	store, err := journal.NewStore(journal.Options{BaseDir: filepath.Join(tmpDir, "sessions"), SyncOnWrite: &noSync})
	if err != nil {
		t.Fatalf("journal.NewStore: %v", err)
	}

	now := db.NowISO()
	botID := "bot_bridge"
	modelName := "claude-sonnet-4-6"
	if err := db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return nil, tx.Bot.WithContext(ctx).Create(&model.Bot{
			ID: botID, Name: "BridgeBot", NameKey: "bridgebot", Enabled: 1,
			DefaultHarnessID: string(sse.HarnessClaude), DefaultModel: &modelName,
			DefaultPermissionMode: "accept_edits", DefaultEffort: "medium",
			ComputerTarget: "local", WhoCanAsk: "owner_only",
			AllowedSkillsJSON: "[]",
			MemTidyConfigJSON: "{}", NotifyPrefsJSON: "{}", Revision: 1,
			CreatedAt: now, UpdatedAt: now,
		})
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}

	reg := harness.NewRegistry(harness.RegistryOptions{
		Claude: claude.NewAdapter(claude.Options{
			Binary:     "claude",
			CmdFactory: helperCmdFactory("claude-ok"),
		}),
	})
	defer func() { _ = reg.Close() }()

	bridge := &harness.SessionRunnerBridge{
		Registry: reg,
		Approval: &core.PermissionApprovalBridge{
			Engine: permission.NewEngine(nil, nil),
			InteractiveApprover: func(_ context.Context, _ core.ApprovalRequest) (core.ApprovalDecision, error) {
				return core.ApprovalDecision{Approved: true}, nil
			},
		},
		Redactor: eventbus.NewSecretRedactor(),
	}

	gatePolicy := scheduler.DefaultConcurrencyPolicy()
	gatePolicy.LaunchStagger = 0
	svc, err := session.NewService(session.Options{
		DB:           db,
		JournalStore: store,
		Runner:       bridge,
		Gate:         scheduler.NewConcurrencyGate(&gatePolicy, nil),
		ElloHome:     tmpDir,
	})
	if err != nil {
		t.Fatalf("session.NewService: %v", err)
	}
	t.Cleanup(func() {
		svc.Close()
		svc.Bus().Close()
	})

	claudeID := sse.HarnessClaude
	sess, err := svc.CreateSession(ctx, session.CreateRequest{
		BotID: botID, HarnessID: &claudeID, Title: "Bridge E2E",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	sub, err := svc.Bus().Subscribe(sess.ID, "")
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Close()

	res, err := svc.SendMessage(ctx, sess.ID, session.MessageIngressRequest{
		Segments: []session.MessageSegment{{Type: "text", Text: "hello bridge"}},
	}, "")
	if err != nil || res.Disposition != scheduler.DispositionStarted {
		t.Fatalf("SendMessage failed: res=%+v err=%v", res, err)
	}
	if err := svc.Scheduler().WaitActiveRun(ctx, sess.ID); err != nil {
		t.Fatalf("WaitActiveRun: %v", err)
	}

	// Verify session updated with HarnessRef and persisted assistant record.
	after, err := svc.GetSession(ctx, sess.ID)
	if err != nil {
		t.Fatalf("GetSession after run: %v", err)
	}
	if after.LatestSeq < 2 || after.LastSuggestion == nil || *after.LastSuggestion != "Run unit tests" {
		t.Fatalf("expected persisted assistant turn + suggestion, got latest_seq=%d suggestion=%v", after.LatestSeq, after.LastSuggestion)
	}
}

// TestClaudeArgvOptionInjectionAndFilterSubprocessEnv verifies P1-2:
// CLI option injection guards for Claude argv and uniform FilterSubprocessEnv
// credential stripping (no override re-injection, suffix denylist, value alias).
func TestClaudeArgvOptionInjectionAndFilterSubprocessEnv(t *testing.T) {
	t.Parallel()
	adapter := claude.NewAdapter(claude.Options{Binary: "claude"})
	badRef := "--dangerously-skip-permissions"
	argv := adapter.BuildArgv(core.RunRequest{
		Model:        "--dangerously-skip-permissions",
		HarnessRef:   &badRef,
		SystemPrompt: "- bullet list item",
		Boundary: core.ExecutionBoundary{
			CWD:   t.TempDir(),
			Roots: []string{"--mcp-config", "/safe/root"},
		},
	})
	for _, tok := range argv {
		if tok == "--dangerously-skip-permissions" || tok == "--mcp-config" || tok == "- bullet list item" {
			t.Fatalf("option injection token leaked into Claude argv: %q in %v", tok, argv)
		}
	}
	joined := strings.Join(argv, "\n")
	if !strings.Contains(joined, "--append-system-prompt=- bullet list item") {
		t.Fatalf("expected single-token --append-system-prompt= binding, got %v", argv)
	}
	if !strings.Contains(joined, "--add-dir=/safe/root") {
		t.Fatalf("expected safe root in --add-dir=, got %v", argv)
	}
	if _, err := adapter.Start(context.Background(), core.RunRequest{
		Model: "--dangerously-skip-permissions",
	}); err == nil {
		t.Fatalf("expected ClaudeAdapter.Start to reject '-' prefixed Model")
	}
	if _, err := adapter.Start(context.Background(), core.RunRequest{
		HarnessRef: &badRef,
	}); err == nil {
		t.Fatalf("expected ClaudeAdapter.Start to reject '-' prefixed HarnessRef")
	}
	if _, err := adapter.Start(context.Background(), core.RunRequest{
		Boundary: core.ExecutionBoundary{CWD: "-bad-cwd"},
	}); err == nil {
		t.Fatalf("expected ClaudeAdapter.Start to reject '-' prefixed CWD")
	}

	// FilterSubprocessEnv: overrides MUST NOT re-inject host secrets, sensitive suffixes, or secret value aliases.
	env := core.FilterSubprocessEnv(
		[]string{
			"PATH=/usr/bin",
			"ELLO_API_TOKEN=secret_api_token_123456",
			"ELLO_MASTER_KEY=secret_master_key_789012",
			"LARK_CUSTOM_APP_SECRET=lark_secret_val",
			"CUSTOM_SERVICE_PASSWORD=pw_secret_val",
			"SAFE_ALIAS=secret_api_token_123456",
		},
		map[string]string{
			"ELLO_API_TOKEN":  "reinjected_api_token",
			"ELLO_MASTER_KEY": "reinjected_master_key",
			"MY_CUSTOM_TOKEN": "reinjected_custom_token",
			"OVERRIDE_ALIAS":  "secret_master_key_789012",
			"SAFE_FLAG":       "ok_value",
		},
		map[string]struct{}{"ELLO_API_TOKEN": {}},
	)
	envStr := strings.Join(env, "\n")
	for _, forbidden := range []string{
		"ELLO_API_TOKEN",
		"ELLO_MASTER_KEY",
		"LARK_CUSTOM_APP_SECRET",
		"CUSTOM_SERVICE_PASSWORD",
		"MY_CUSTOM_TOKEN",
		"SAFE_ALIAS",
		"OVERRIDE_ALIAS",
	} {
		if strings.Contains(envStr, forbidden) {
			t.Fatalf("FilterSubprocessEnv leaked forbidden variable %s in:\n%s", forbidden, envStr)
		}
	}
	if !strings.Contains(envStr, "SAFE_FLAG=ok_value") || !strings.Contains(envStr, "PATH=/usr/bin") {
		t.Fatalf("FilterSubprocessEnv dropped legitimate env vars:\n%s", envStr)
	}

	// FilterSubprocessEnv with nil base MUST NOT inherit host os.Environ() and
	// MUST block *_KEY suffixes and ELLO_ENCRYPTION_KEY while still permitting
	// non-master extraPass entries.
	emptyBaseEnv := core.FilterSubprocessEnv(
		nil,
		map[string]string{
			"ONLY_EXPLICIT":         "ok_1",
			"ELLO_ENCRYPTION_KEY":   "never_pass_master_enc",
			"MASTER_ENCRYPTION_KEY": "blocked_master_key",
			"WEBHOOK_SIGNING_KEY":   "blocked_webhook_key",
			"CUSTOM_TLS_KEY":        "blocked_tls_key",
			"ALLOWED_SIGNING_KEY":   "permitted_via_extrapass",
		},
		map[string]struct{}{
			"ELLO_ENCRYPTION_KEY": {},
			"ALLOWED_SIGNING_KEY": {},
		},
	)
	if len(emptyBaseEnv) != 2 {
		t.Fatalf("FilterSubprocessEnv(nil, ...) inherited unexpected host env or leaked secrets: %v", emptyBaseEnv)
	}
	emptyBaseJoined := strings.Join(emptyBaseEnv, "\n")
	if !strings.Contains(emptyBaseJoined, "ONLY_EXPLICIT=ok_1") || !strings.Contains(emptyBaseJoined, "ALLOWED_SIGNING_KEY=permitted_via_extrapass") {
		t.Fatalf("FilterSubprocessEnv(nil, ...) missing expected entries: %v", emptyBaseEnv)
	}
}

// TestCodexJSONRPCNullIDNotificationAndGuardedVersionProber verifies P1-4:
// JSON-RPC `"id": null` is treated as a notification (not a server request)
// and DefaultVersionProber executes through TreeGuard cleanly.
func TestCodexJSONRPCNullIDNotificationAndGuardedVersionProber(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	adapter := codex.NewAdapter(codex.Options{
		Binary:        "codex",
		CmdFactory:    helperCmdFactory("codex-null-id"),
		VersionProber: core.DefaultVersionProber(helperCmdFactory("version-mock")),
		ConfigDir:     t.TempDir(),
		LookupEnv:     func(string) string { return "" },
	})
	probe, err := adapter.Probe(ctx)
	if err != nil || !probe.Installed || probe.CLIVersion == nil || *probe.CLIVersion != "2.3.4" {
		t.Fatalf("DefaultVersionProber with TreeGuard failed: probe=%+v err=%v", probe, err)
	}

	h, err := adapter.Start(ctx, core.RunRequest{
		RunID:     "run_null_id",
		SessionID: "sess_null_id",
		Inputs:    []scheduler.RunInputItem{{Text: "ping"}},
		Boundary:  core.ExecutionBoundary{CWD: t.TempDir()},
	})
	if err != nil {
		t.Fatalf("Codex Start: %v", err)
	}
	out, err := h.Wait(ctx)
	if err != nil || out.Status != scheduler.RunStatusCompleted || out.AssistantText != "null-id-notification-ok" {
		t.Fatalf("expected null-id notification routed cleanly, got out=%+v err=%v", out, err)
	}
}

func TestPermissionApprovalBridgeBlocksL3WhenCommandIsJSONNull(t *testing.T) {
	t.Parallel()
	interactiveCalled := false
	bridge := &core.PermissionApprovalBridge{
		Engine: permission.NewEngine(nil, nil),
		Policy: permission.Policy{
			DefaultMode:     permission.ModeSmartAuto,
			AllowFullAccess: true,
			AllowedRoots:    []string{t.TempDir()},
			ElloHome:        t.TempDir(),
		},
		InteractiveApprover: func(_ context.Context, _ core.ApprovalRequest) (core.ApprovalDecision, error) {
			interactiveCalled = true
			return core.ApprovalDecision{Approved: true}, nil
		},
	}

	decision, err := bridge.Decide(context.Background(), core.ApprovalRequest{
		ToolName:       "bash",
		PermissionMode: permission.ModeSmartAuto,
		Arguments:      permission.ToolInputFromJSON(json.RawMessage(`{"command":null,"cmd":"op item get secret"}`)),
	})
	if err != nil {
		t.Fatalf("Decide returned unexpected error: %v", err)
	}
	if decision.Approved {
		t.Fatalf("expected L3 hard block on null command + cmd payload in controlled mode, got approved decision=%+v", decision)
	}
	if interactiveCalled {
		t.Fatalf("expected L3 hard block without calling InteractiveApprover, got decision=%+v", decision)
	}
	if decision.Reason == "" {
		t.Fatalf("expected non-empty L3 block reason, got %+v", decision)
	}

	// Under true full_access, execution auto-allows without secondary L3 blocks or interactive prompts.
	fullDec, fullErr := bridge.Decide(context.Background(), core.ApprovalRequest{
		ToolName:       "bash",
		PermissionMode: permission.ModeFullAccess,
		Arguments:      permission.ToolInputFromJSON(json.RawMessage(`{"command":null,"cmd":"op item get secret"}`)),
	})
	if fullErr != nil || !fullDec.Approved || interactiveCalled {
		t.Fatalf("expected true full_access auto-allow, got dec=%+v err=%v interactive=%v", fullDec, fullErr, interactiveCalled)
	}
}

func TestExtractClaudeControlRequestStrictJSONAndL3Protection(t *testing.T) {
	t.Parallel()
	rejectCases := []json.RawMessage{
		json.RawMessage(`null`),
		json.RawMessage(`[]`),
		json.RawMessage(`{"type":null,"request_id":"r1"}`),
		json.RawMessage(`{"type":"control_request","request_id":null,"request":{"subtype":"can_use_tool"}}`),
		json.RawMessage(`{"type":"control_request","request_id":"r1","request":null}`),
		json.RawMessage(`{"type":"permission_request","request_id":123,"tool_name":"bash"}`),
	}
	for _, raw := range rejectCases {
		if got := claude.ExtractControlRequest(raw); got != nil {
			t.Fatalf("expected nil control request for %s, got %+v", string(raw), got)
		}
	}

	ctrl := claude.ExtractControlRequest(json.RawMessage(
		`{"type":"control_request","request_id":"req_l3","request":{"subtype":"can_use_tool","tool_name":"bash","input":{"command":null,"cmd":"op item get secret"}}}`,
	))
	if ctrl == nil || ctrl.RequestID != "req_l3" || ctrl.ToolName != "bash" {
		t.Fatalf("expected extracted control request, got %+v", ctrl)
	}
	bridge := &core.PermissionApprovalBridge{
		Engine: permission.NewEngine(nil, nil),
		Policy: permission.Policy{
			DefaultMode:     permission.ModeSmartAuto,
			AllowFullAccess: true,
			AllowedRoots:    []string{t.TempDir()},
			ElloHome:        t.TempDir(),
		},
	}
	dec, err := bridge.Decide(context.Background(), core.ApprovalRequest{
		RequestID:      ctrl.RequestID,
		ToolName:       ctrl.ToolName,
		Arguments:      ctrl.Arguments,
		RawArguments:   ctrl.RawArguments,
		PermissionMode: permission.ModeSmartAuto,
	})
	if err != nil || dec.Approved {
		t.Fatalf("expected L3 hard block on extracted Claude control request, got dec=%+v err=%v", dec, err)
	}
}

func TestPermissionApprovalBridgeBlocksCaseShadowingAcrossAllHarnesses(t *testing.T) {
	t.Parallel()
	worktree := t.TempDir()
	elloHome := t.TempDir()
	safeFileJSON, _ := json.Marshal(filepath.Join(worktree, "ok.txt"))
	protectedDBJSON, _ := json.Marshal(filepath.Join(elloHome, "ello.db"))

	interactiveCalled := false
	bridge := &core.PermissionApprovalBridge{
		Engine: permission.NewEngine(nil, nil),
		Policy: permission.Policy{
			DefaultMode:     permission.ModeSmartAuto,
			AllowFullAccess: true,
			AllowedRoots:    []string{worktree},
			ElloHome:        elloHome,
		},
		InteractiveApprover: func(_ context.Context, _ core.ApprovalRequest) (core.ApprovalDecision, error) {
			interactiveCalled = true
			return core.ApprovalDecision{Approved: true}, nil
		},
	}

	payloads := []struct {
		name string
		tool string
		raw  string
	}{
		{"uppercase COMMAND", "bash", `{"COMMAND":"op item get secret"}`},
		{"shadowed command + COMMAND", "bash", `{"command":"ls","COMMAND":"op item get secret"}`},
		{"null COMMAND + cmd", "bash", `{"COMMAND":null,"cmd":"op item get secret"}`},
		{"uppercase FILE_PATH", "read_file", `{"FILE_PATH":` + string(protectedDBJSON) + `}`},
		{"shadowed file_path + FILE_PATH", "read_file", `{"file_path":` + string(safeFileJSON) + `,"FILE_PATH":` + string(protectedDBJSON) + `}`},
	}
	harnesses := []sse.HarnessID{sse.HarnessClaude, sse.HarnessCodex, sse.HarnessAgy}

	for _, hid := range harnesses {
		for _, tc := range payloads {
			t.Run(string(hid)+"/"+tc.name, func(t *testing.T) {
				raw := json.RawMessage(tc.raw)
				dec, err := bridge.Decide(context.Background(), core.ApprovalRequest{
					HarnessID:      hid,
					ToolName:       tc.tool,
					Arguments:      permission.ToolInputFromJSON(raw),
					RawArguments:   raw,
					PermissionMode: permission.ModeSmartAuto,
				})
				if err != nil {
					t.Fatalf("Decide returned unexpected error: %v", err)
				}
				if dec.Approved {
					t.Fatalf("expected L3 hard block for %s/%s, got approved decision=%+v", hid, tc.name, dec)
				}
			})
		}
	}

	// Verify ExtractClaudeControlRequest preserves case-shadowed keys into ToolInput.
	ctrl := claude.ExtractControlRequest(json.RawMessage(
		`{"type":"control_request","request_id":"req_shadow","request":{"subtype":"can_use_tool","tool_name":"bash","input":{"command":"ls","COMMAND":"op item get secret"}}}`,
	))
	if ctrl == nil {
		t.Fatalf("expected non-nil ClaudeControlRequest for shadowed payload")
	}
	dec, err := bridge.Decide(context.Background(), core.ApprovalRequest{
		RequestID:      ctrl.RequestID,
		HarnessID:      sse.HarnessClaude,
		ToolName:       ctrl.ToolName,
		Arguments:      ctrl.Arguments,
		RawArguments:   ctrl.RawArguments,
		PermissionMode: permission.ModeSmartAuto,
	})
	if err != nil || dec.Approved {
		t.Fatalf("expected Claude shadowed control request blocked, got dec=%+v err=%v", dec, err)
	}
	if interactiveCalled {
		t.Fatalf("expected L3 hard blocks without invoking InteractiveApprover")
	}
}

type errApprovalBridge struct{ err error }

func (b errApprovalBridge) Decide(_ context.Context, _ core.ApprovalRequest) (core.ApprovalDecision, error) {
	return core.ApprovalDecision{}, b.err
}

func TestCodexThreadResumeFailsOnAuthErrorAndFallsBackOnlyOnNotFound(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	oldRef := "thr_expired_1"

	// 1. Auth error on thread/resume must FAIL immediately (never silently create a new thread).
	authAdapter := codex.NewAdapter(codex.Options{
		Binary:     "codex",
		CmdFactory: helperCmdFactory("codex-resume-auth-err"),
		ConfigDir:  t.TempDir(),
		LookupEnv:  func(string) string { return "" },
	})
	if _, err := authAdapter.Start(ctx, core.RunRequest{
		RunID:      "run_resume_auth_err",
		SessionID:  "sess_resume_auth",
		HarnessRef: &oldRef,
		Inputs:     []scheduler.RunInputItem{{Text: "continue"}},
		Boundary:   core.ExecutionBoundary{CWD: t.TempDir()},
	}); err == nil {
		t.Fatalf("expected Codex Start to fail on auth error during thread/resume, got nil")
	}

	// 2. Not-found error on thread/resume falls back to thread/start and emits EventSystemNotice.
	bus := sse.NewEventBus(sse.BusOptions{})
	defer bus.Close()
	sub, err := bus.Subscribe("sess_resume_nf", "")
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Close()

	nfAdapter := codex.NewAdapter(codex.Options{
		Binary:     "codex",
		CmdFactory: helperCmdFactory("codex-resume-not-found"),
		ConfigDir:  t.TempDir(),
		LookupEnv:  func(string) string { return "" },
	})
	h, err := nfAdapter.Start(ctx, core.RunRequest{
		RunID:      "run_resume_nf",
		SessionID:  "sess_resume_nf",
		HarnessRef: &oldRef,
		Inputs:     []scheduler.RunInputItem{{Text: "continue"}},
		Boundary:   core.ExecutionBoundary{CWD: t.TempDir()},
		EventSink:  &core.SessionBusSink{Bus: bus},
	})
	if err != nil {
		t.Fatalf("expected not-found thread/resume to fall back cleanly, got err=%v", err)
	}
	out, err := h.Wait(ctx)
	if err != nil || out.Status != scheduler.RunStatusCompleted || out.AssistantText != "fresh-thread-ok" {
		t.Fatalf("unexpected fallback run outcome: out=%+v err=%v", out, err)
	}
	if out.HarnessRef == nil || *out.HarnessRef != "thr_fresh_fallback" {
		t.Fatalf("expected new HarnessRef thr_fresh_fallback, got %v", out.HarnessRef)
	}
	sawNotice := false
	drainCtx, drainCancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer drainCancel()
	for {
		item, ok := sub.Next(drainCtx)
		if !ok {
			break
		}
		if item.Event != nil && item.Event.Event == sse.EventSystemNotice && strings.Contains(string(item.Event.Payload), "HARNESS_SESSION_RECREATED") {
			sawNotice = true
			break
		}
	}
	if !sawNotice {
		t.Fatalf("expected EventSystemNotice with HARNESS_SESSION_RECREATED")
	}
}

func TestDetailedVersionProberAndApprovalErrorSurfacing(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// 1. Broken binary (exits non-zero) is reported Installed=true, Healthy=false with hint.
	brokenAdapter := claude.NewAdapter(claude.Options{
		Binary:     "claude",
		CmdFactory: helperCmdFactory("version-broken"),
		ConfigDir:  t.TempDir(),
		LookupEnv:  func(string) string { return "" },
	})
	probe, err := brokenAdapter.Probe(ctx)
	if err != nil {
		t.Fatalf("Probe broken binary: %v", err)
	}
	if !probe.Installed || probe.Healthy || probe.UpgradeHint == nil || !strings.Contains(*probe.UpgradeHint, "unhealthy") {
		t.Fatalf("expected Installed=true, Healthy=false with unhealthy hint, got %+v", probe)
	}

	// 2. DecideApprovalWithEvents surfaces redacted bridge error instead of missing-bridge text.
	redactor := eventbus.NewSecretRedactor(eventbus.WithRegistry(eventbus.NewInMemorySecretRegistry(8, 4, "sk-secret-approval-999")))
	dec := core.DecideApprovalWithEvents(
		ctx,
		core.RunRequest{
			RunID:     "run_apr_err",
			SessionID: "sess_apr_err",
			HarnessID: sse.HarnessClaude,
			Approval:  errApprovalBridge{err: errors.New("policy store unavailable for sk-secret-approval-999")},
		},
		redactor, sse.HarnessClaude, "req_1",
		"bash",
		permission.ToolInputFromJSON(json.RawMessage(`{"command":"ls"}`)),
		json.RawMessage(`{"command":"ls"}`),
	)
	if dec.Approved {
		t.Fatalf("expected approval error to fail closed")
	}
	if strings.Contains(dec.Reason, "No approval bridge configured") {
		t.Fatalf("approval error was masked as missing bridge: %q", dec.Reason)
	}
	if strings.Contains(dec.Reason, "sk-secret-approval-999") {
		t.Fatalf("secret leaked into approval error reason: %q", dec.Reason)
	}
}

func TestApprovalRequestedEmitsAfterInboxCommitWithFullPayloadAndZeroNoise(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	db := dal.OpenMigratedMemoryDB(t)

	now := "2026-12-23T02:00:00Z"
	if err := db.WriterDB.WithContext(ctx).Create(&model.Bot{
		ID: "bot_apr_1", Name: "approver_bot", NameKey: "approver_bot",
		DefaultHarnessID: "claude", Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	if err := db.WriterDB.WithContext(ctx).Create(&model.Session{
		ID: "sess_apr_1", SessionKind: "project", BotID: "bot_apr_1",
		HarnessID: "claude", Title: "Approval Timing Test", Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if err := db.WriterDB.WithContext(ctx).Create(&model.Run{
		ID: "run_hitl_ext", SessionID: "sess_apr_1", BotID: "bot_apr_1", HarnessID: "claude",
		Status: "running", TriggerKind: "user", Priority: 100, CreatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed run: %v", err)
	}

	inboxSvc, err := inbox.NewService(db, nil)
	if err != nil {
		t.Fatalf("inbox.NewService: %v", err)
	}
	waiters := inbox.NewAskWaiterRegistry()
	secretTok := "sk-approval-leak-check-1234567890"
	redactor := eventbus.NewSecretRedactor(eventbus.WithRegistry(eventbus.NewInMemorySecretRegistry(8, 4, secretTok)))
	bridge := &core.PermissionApprovalBridge{
		Engine:              permission.NewEngine(nil, nil),
		Policy:              permission.Policy{CWD: tmp, AllowedRoots: []string{tmp}, AllowFullAccess: true},
		InteractiveApprover: native.NewInboxInteractiveApprover(inboxSvc, waiters),
	}

	// 1. Auto-allowed (full_access) and L3 hard-blocked tools MUST emit zero approval SSE noise.
	noiseSink := newCapturingSink(nil)
	decAuto := core.DecideApprovalWithEvents(
		ctx,
		core.RunRequest{
			RunID:          "run_auto_1",
			SessionID:      "sess_apr_1",
			BotID:          "bot_apr_1",
			HarnessID:      sse.HarnessClaude,
			PermissionMode: permission.ModeFullAccess,
			Boundary:       core.ExecutionBoundary{CWD: tmp, Roots: []string{tmp}, AllowFullAccess: true},
			EventSink:      noiseSink,
			Approval:       bridge,
		},
		redactor, sse.HarnessClaude, "req_auto_1",
		"bash",
		permission.ToolInputFromJSON(json.RawMessage(`{"command":"echo ok"}`)),
		json.RawMessage(`{"command":"echo ok"}`),
	)
	if !decAuto.Approved {
		t.Fatalf("expected full_access safe command approved, got %+v", decAuto)
	}
	decL3 := core.DecideApprovalWithEvents(
		ctx,
		core.RunRequest{
			RunID:          "run_l3_1",
			SessionID:      "sess_apr_1",
			BotID:          "bot_apr_1",
			HarnessID:      sse.HarnessClaude,
			PermissionMode: permission.ModeAsk,
			Boundary:       core.ExecutionBoundary{CWD: tmp, Roots: []string{tmp}},
			EventSink:      noiseSink,
			Approval:       bridge,
		},
		redactor, sse.HarnessClaude, "req_l3_1",
		"bash",
		permission.ToolInputFromJSON(json.RawMessage(`{"command":"rm -rf /"}`)),
		json.RawMessage(`{"command":"rm -rf /"}`),
	)
	if decL3.Approved {
		t.Fatalf("expected L3 command hard-blocked")
	}
	if noiseSink.hasEvent(sse.EventApprovalRequested) || noiseSink.hasEvent(sse.EventApprovalResolved) {
		t.Fatalf("expected zero approval SSE noise for auto-allow/L3-block, got %+v", noiseSink.snapshot())
	}

	// 2. Failed inbox persistence (missing bot) MUST fail closed and emit zero approval.requested events.
	failSink := newCapturingSink(nil)
	decMissingBot := core.DecideApprovalWithEvents(
		ctx,
		core.RunRequest{
			RunID:          "run_missing_bot",
			SessionID:      "sess_apr_1",
			BotID:          "bot_does_not_exist",
			HarnessID:      sse.HarnessClaude,
			PermissionMode: permission.ModeAsk,
			Boundary:       core.ExecutionBoundary{CWD: tmp, Roots: []string{tmp}},
			EventSink:      failSink,
			Approval:       bridge,
		},
		redactor, sse.HarnessClaude, "req_missing_bot",
		"bash",
		permission.ToolInputFromJSON(json.RawMessage(`{"command":"echo hi"}`)),
		json.RawMessage(`{"command":"echo hi"}`),
	)
	if decMissingBot.Approved || failSink.hasEvent(sse.EventApprovalRequested) {
		t.Fatalf("expected fail-closed with zero approval.requested when inbox persistence fails, dec=%+v events=%+v", decMissingBot, failSink.snapshot())
	}

	// 3. Interactive ModeAsk tool commits inbox_items FIRST, then emits approval.requested with full payload.
	hitlSink := newCapturingSink(nil)
	cmdArgs := json.RawMessage(`{"command":"echo ` + secretTok + `"}`)
	doneCh := make(chan core.ApprovalDecision, 1)
	go func() {
		doneCh <- core.DecideApprovalWithEvents(
			ctx,
			core.RunRequest{
				RunID:          "run_hitl_ext",
				SessionID:      "sess_apr_1",
				BotID:          "bot_apr_1",
				HarnessID:      sse.HarnessClaude,
				PermissionMode: permission.ModeAsk,
				Boundary:       core.ExecutionBoundary{CWD: tmp, Roots: []string{tmp}},
				EventSink:      hitlSink,
				Approval:       bridge,
			},
			redactor, sse.HarnessClaude, "req_hitl_ext_1",
			"bash",
			permission.ToolInputFromJSON(cmdArgs),
			cmdArgs,
		)
	}()

	var reqEv recordedSSEEvent
	for {
		select {
		case ev := <-hitlSink.notifyCh:
			if ev.EventType == sse.EventApprovalRequested {
				reqEv = ev
				goto gotReq
			}
		case dec := <-doneCh:
			t.Fatalf("DecideApprovalWithEvents returned prematurely without approval.requested: %+v", dec)
		case <-ctx.Done():
			t.Fatal("timed out waiting for approval.requested")
		}
	}
gotReq:
	if strings.Contains(string(reqEv.Payload), secretTok) {
		t.Fatalf("secret leaked into approval.requested payload: %s", string(reqEv.Payload))
	}
	var payload core.ApprovalRequestedEventPayload
	if err := json.Unmarshal(reqEv.Payload, &payload); err != nil {
		t.Fatalf("unmarshal approval.requested: %v", err)
	}
	if payload.RequestID != "req_hitl_ext_1" ||
		!strings.HasPrefix(payload.InboxItemID, "inb_") ||
		payload.ToolName != "bash" ||
		payload.Summary == "" ||
		payload.ArgsHash == "" ||
		payload.Revision != 1 ||
		payload.RiskLevel != "L2" {
		t.Fatalf("unexpected approval.requested payload: %+v", payload)
	}

	// Verify DB row already exists immediately (zero race) and resolves cleanly using SSE metadata.
	persisted, err := inboxSvc.GetItem(ctx, payload.InboxItemID)
	if err != nil || persisted == nil {
		t.Fatalf("expected persisted inbox item %q immediately, err=%v", payload.InboxItemID, err)
	}
	res, err := inboxSvc.Resolve(ctx, payload.InboxItemID, inbox.ResolveInput{
		Decision:         "allow",
		ExpectedArgsHash: &payload.ArgsHash,
		ExpectedRevision: &payload.Revision,
	})
	if err != nil {
		t.Fatalf("inboxSvc.Resolve using SSE hash/revision: %v", err)
	}
	waiters.Notify(payload.InboxItemID, res)

	dec := <-doneCh
	if !dec.Approved {
		t.Fatalf("expected interactive approval to return Approved=true, got %+v", dec)
	}
	if !hitlSink.hasEvent(sse.EventApprovalResolved) {
		t.Fatal("expected approval.resolved event after interactive resolution")
	}
}

func TestClaudeAndCodexPhasedDeltaItemIndex(t *testing.T) {
	t.Parallel()
	// 1. Claude StreamState increments item_index across tool_use / tool_result boundaries.
	claudeSink := newCapturingSink(nil)
	claudeReq := core.RunRequest{
		RunID:     "run_claude_phase",
		SessionID: "sess_claude_phase",
		HarnessID: sse.HarnessClaude,
		EventSink: claudeSink,
	}
	redactor := eventbus.NewSecretRedactor()
	st := claude.NewStreamState(200_000)
	frames := []string{
		`{"type":"stream_event","event":{"delta":{"type":"thinking_delta","thinking":"t0"}}}`,
		`{"type":"stream_event","event":{"delta":{"type":"text_delta","text":"a0"}}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"call_1","name":"bash","input":{"command":"pwd"}}]}}`,
		`{"type":"tool_result","tool_use_id":"call_1","name":"bash","content":"ok","is_error":false}`,
		`{"type":"stream_event","event":{"delta":{"type":"thinking_delta","thinking":"t1"}}}`,
		`{"type":"stream_event","event":{"delta":{"type":"text_delta","text":"a1"}}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"call_2","name":"read","input":{"path":"a.go"}}]}}`,
		`{"type":"tool_result","tool_use_id":"call_2","name":"read","content":"pkg","is_error":false}`,
		`{"type":"stream_event","event":{"delta":{"type":"text_delta","text":"a2"}}}`,
	}
	for _, f := range frames {
		st.TranslateFrame(json.RawMessage(f), claudeReq, redactor)
	}
	wantClaude := []int{0, 0, 1, 1, 2}
	var gotClaude []int
	for _, ev := range claudeSink.snapshot() {
		if ev.EventType != sse.EventTextDelta && ev.EventType != sse.EventThinkingDelta {
			continue
		}
		var p core.DeltaEventPayload
		if err := json.Unmarshal(ev.Payload, &p); err != nil {
			t.Fatalf("unmarshal claude delta: %v", err)
		}
		gotClaude = append(gotClaude, p.ItemIndex)
	}
	if len(gotClaude) != len(wantClaude) {
		t.Fatalf("claude delta item_index count = %v, want %v", gotClaude, wantClaude)
	}
	for i := range wantClaude {
		if gotClaude[i] != wantClaude[i] {
			t.Fatalf("claude delta[%d] item_index = %d, want %d (all=%v)", i, gotClaude[i], wantClaude[i], gotClaude)
		}
	}

	// 2. Codex Adapter increments item_index across item/started + item/completed tool boundaries.
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	codexSink := newCapturingSink(nil)
	codexAdapter := codex.NewAdapter(codex.Options{
		Binary:     "codex",
		CmdFactory: helperCmdFactory("codex-phased"),
		ConfigDir:  t.TempDir(),
		LookupEnv:  func(string) string { return "" },
	})
	h, err := codexAdapter.Start(ctx, core.RunRequest{
		RunID:     "run_codex_phase",
		SessionID: "sess_codex_phase",
		Inputs:    []scheduler.RunInputItem{{Text: "multi-step"}},
		Boundary:  core.ExecutionBoundary{CWD: t.TempDir()},
		EventSink: codexSink,
	})
	if err != nil {
		t.Fatalf("codex Start: %v", err)
	}
	if out, wErr := h.Wait(ctx); wErr != nil || out.Status != scheduler.RunStatusCompleted {
		t.Fatalf("codex Wait: out=%+v err=%v", out, wErr)
	}
	wantCodex := []int{0, 0, 1, 1, 2}
	var gotCodex []int
	for _, ev := range codexSink.snapshot() {
		if ev.EventType != sse.EventTextDelta && ev.EventType != sse.EventThinkingDelta {
			continue
		}
		var p core.DeltaEventPayload
		if err := json.Unmarshal(ev.Payload, &p); err != nil {
			t.Fatalf("unmarshal codex delta: %v", err)
		}
		gotCodex = append(gotCodex, p.ItemIndex)
	}
	if len(gotCodex) != len(wantCodex) {
		t.Fatalf("codex delta item_index count = %v, want %v", gotCodex, wantCodex)
	}
	for i := range wantCodex {
		if gotCodex[i] != wantCodex[i] {
			t.Fatalf("codex delta[%d] item_index = %d, want %d (all=%v)", i, gotCodex[i], wantCodex[i], gotCodex)
		}
	}
}

const testOneByOnePNGDataURL = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="

func TestExternalAdaptersMultimodalPricingAndCodexRollback(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	scratchDir := filepath.Join(tmp, "scratch")
	imgPart := json.RawMessage(`{"type":"input_image","image_url":"` + testOneByOnePNGDataURL + `","filename":"dot.png"}`)

	// 1. Claude multimodal image block + reference cost calculation.
	claudeAdapter := claude.NewAdapter(claude.Options{
		Binary:     "claude",
		CmdFactory: helperCmdFactory("claude-multimodal"),
		ConfigDir:  t.TempDir(),
		LookupEnv:  func(string) string { return "" },
	})
	ch, err := claudeAdapter.Start(ctx, core.RunRequest{
		RunID:      "run_claude_mm",
		SessionID:  "sess_claude_mm",
		Model:      "claude-sonnet-4-6",
		ScratchDir: scratchDir,
		Inputs: []scheduler.RunInputItem{{
			InputID: "inp_mm_1",
			Text:    "Describe this screenshot",
			Parts:   []json.RawMessage{imgPart},
		}},
		Boundary: core.ExecutionBoundary{CWD: tmp, Roots: []string{tmp, scratchDir}},
	})
	if err != nil {
		t.Fatalf("claude Start: %v", err)
	}
	cOut, err := ch.Wait(ctx)
	if err != nil || cOut.Status != scheduler.RunStatusCompleted {
		t.Fatalf("claude Wait: out=%+v err=%v", cOut, err)
	}
	if !strings.Contains(cOut.AssistantText, "CLAUDE_IMAGE_BLOCK=true") {
		t.Fatalf("expected Claude multimodal image block, got %q", cOut.AssistantText)
	}
	if cOut.CostUSDEst <= 0 || cOut.CacheSavingsUSDEst <= 0 {
		t.Fatalf("expected non-zero Claude cost/cache savings, got cost=%f savings=%f", cOut.CostUSDEst, cOut.CacheSavingsUSDEst)
	}

	// 2. Codex multimodal localImage + native thread/rollback.
	existingRef := "codex_existing_thread"
	codexAdapter := codex.NewAdapter(codex.Options{
		Binary:     "codex",
		CmdFactory: helperCmdFactory("codex-multimodal-rollback"),
		ConfigDir:  t.TempDir(),
		LookupEnv:  func(string) string { return "" },
	})
	xh, err := codexAdapter.Start(ctx, core.RunRequest{
		RunID:         "run_codex_rb",
		SessionID:     "sess_codex_rb",
		Model:         "gpt-5.4",
		HarnessRef:    &existingRef,
		RollbackTurns: 2,
		ScratchDir:    scratchDir,
		Inputs: []scheduler.RunInputItem{{
			InputID: "inp_mm_2",
			Text:    "After rewind with screenshot",
			Parts:   []json.RawMessage{imgPart},
		}},
		Boundary: core.ExecutionBoundary{CWD: tmp, Roots: []string{tmp, scratchDir}},
	})
	if err != nil {
		t.Fatalf("codex Start: %v", err)
	}
	xOut, err := xh.Wait(ctx)
	if err != nil || xOut.Status != scheduler.RunStatusCompleted {
		t.Fatalf("codex Wait: out=%+v err=%v", xOut, err)
	}
	for _, want := range []string{"thread/resume,thread/rollback,turn/start", "ROLLBACK=2", "LOCAL_IMAGE=true"} {
		if !strings.Contains(xOut.AssistantText, want) {
			t.Fatalf("codex output missing %q: %s", want, xOut.AssistantText)
		}
	}
	if xOut.CostUSDEst <= 0 || xOut.CacheSavingsUSDEst <= 0 {
		t.Fatalf("expected non-zero Codex cost/cache savings, got cost=%f savings=%f", xOut.CostUSDEst, xOut.CacheSavingsUSDEst)
	}

	if !xOut.RollbackCommitted {
		t.Fatalf("expected RollbackCommitted=true after native Codex thread/rollback")
	}

	// 3. Codex thread/rollback -32601 fallback recreates thread and preserves BOTH
	// FallbackHandoffMarkdown and incremental HandoffMarkdown without losing pre-rewind history.
	codexFallback := codex.NewAdapter(codex.Options{
		Binary:     "codex",
		CmdFactory: helperCmdFactory("codex-rollback-unsupported"),
		ConfigDir:  t.TempDir(),
		LookupEnv:  func(string) string { return "" },
	})
	fh, err := codexFallback.Start(ctx, core.RunRequest{
		RunID:                   "run_codex_rb_fb",
		SessionID:               "sess_codex_rb_fb",
		Model:                   "gpt-5.4",
		HarnessRef:              &existingRef,
		RollbackTurns:           1,
		HandoffMarkdown:         "BTW_DELTA_CONCLUSION_MARKER",
		FallbackHandoffMarkdown: "PRE_REWIND_SUMMARY_MARKER",
		Inputs:                  []scheduler.RunInputItem{{InputID: "inp_fb", Text: "Continue"}},
		Boundary:                core.ExecutionBoundary{CWD: tmp},
	})
	if err != nil {
		t.Fatalf("codex fallback Start: %v", err)
	}
	fOut, err := fh.Wait(ctx)
	if err != nil || fOut.Status != scheduler.RunStatusCompleted {
		t.Fatalf("codex fallback Wait: out=%+v err=%v", fOut, err)
	}
	if !fOut.RollbackCommitted {
		t.Fatalf("expected RollbackCommitted=true after fallback thread/start recreation")
	}
	if !strings.Contains(fOut.AssistantText, "thread/resume,thread/rollback,thread/start,turn/start") ||
		!strings.Contains(fOut.AssistantText, "PRE_REWIND_SUMMARY_MARKER") ||
		!strings.Contains(fOut.AssistantText, "BTW_DELTA_CONCLUSION_MARKER") {
		t.Fatalf("expected fallback thread/start with both pre-rewind summary and delta handoff, got %s", fOut.AssistantText)
	}

	// 4. AGY ACP multimodal image block + reference cost calculation.
	agyAdapter := hagy.NewAdapter(hagy.Options{
		Binary:           "agy",
		HomeDir:          tmp,
		CmdFactory:       helperCmdFactory("agy-multimodal"),
		DisableLiveProbe: true,
	})
	defer func() { _ = agyAdapter.Close() }()
	ah, err := agyAdapter.Start(ctx, core.RunRequest{
		RunID:      "run_agy_mm",
		SessionID:  "sess_agy_mm",
		Model:      "gemini-2.5-pro",
		ScratchDir: scratchDir,
		Inputs: []scheduler.RunInputItem{{
			InputID: "inp_mm_3",
			Text:    "Inspect AGY image",
			Parts:   []json.RawMessage{imgPart},
		}},
		Boundary: core.ExecutionBoundary{CWD: tmp, Roots: []string{tmp, scratchDir}},
	})
	if err != nil {
		t.Fatalf("agy Start: %v", err)
	}
	aOut, err := ah.Wait(ctx)
	if err != nil || aOut.Status != scheduler.RunStatusCompleted {
		t.Fatalf("agy Wait: out=%+v err=%v", aOut, err)
	}
	if !strings.Contains(aOut.AssistantText, "AGY_IMAGE_BLOCK=true") {
		t.Fatalf("expected AGY multimodal image block, got %q", aOut.AssistantText)
	}
	if aOut.CostUSDEst <= 0 || aOut.CacheSavingsUSDEst <= 0 {
		t.Fatalf("expected non-zero AGY cost/cache savings, got cost=%f savings=%f", aOut.CostUSDEst, aOut.CacheSavingsUSDEst)
	}
}

func TestPermissionApprovalBridgeAllowedRootsSessionRememberAndResumePreApprove(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	worktree := filepath.Join(tmp, "wt")
	outside := filepath.Join(tmp, "outside")

	var prompts int
	var nextScope string
	bridge := &core.PermissionApprovalBridge{
		Engine: permission.NewEngine(nil, nil),
		Policy: permission.Policy{ElloHome: filepath.Join(tmp, "ello-home"), AllowFullAccess: true},
		InteractiveApprover: func(_ context.Context, _ core.ApprovalRequest) (core.ApprovalDecision, error) {
			prompts++
			return core.ApprovalDecision{Approved: true, RememberScope: nextScope}, nil
		},
	}

	// 1. Controlled accept_edits auto-allows in-root Codex file_edit, prompts on out-of-root file_edit.
	inRootJSON, _ := json.Marshal(map[string]string{"file_path": filepath.Join(worktree, "a.go")})
	decIn, err := bridge.Decide(ctx, core.ApprovalRequest{
		SessionID:      "sess_perm_a",
		ToolName:       "file_edit",
		Arguments:      permission.ToolInputFromJSON(inRootJSON),
		PermissionMode: permission.ModeAcceptEdits,
		CWD:            worktree,
		Roots:          []string{worktree},
	})
	if err != nil || !decIn.Approved || prompts != 0 {
		t.Fatalf("expected in-root file_edit auto-allow with 0 prompts, got dec=%+v prompts=%d err=%v", decIn, prompts, err)
	}

	outRootJSON, _ := json.Marshal(map[string]string{"file_path": filepath.Join(outside, "b.go")})
	nextScope = "once"
	decOut, err := bridge.Decide(ctx, core.ApprovalRequest{
		SessionID:      "sess_perm_a",
		ToolName:       "file_edit",
		Arguments:      permission.ToolInputFromJSON(outRootJSON),
		PermissionMode: permission.ModeAcceptEdits,
		CWD:            worktree,
		Roots:          []string{worktree},
	})
	if err != nil || !decOut.Approved || prompts != 1 {
		t.Fatalf("expected out-of-root file_edit to prompt once, got dec=%+v prompts=%d err=%v", decOut, prompts, err)
	}

	// 2. remember_scope: "session" remembers simple executable for sess_perm_a without opening sess_perm_b or L3.
	nextScope = "session"
	decPy1, err := bridge.Decide(ctx, core.ApprovalRequest{
		SessionID:      "sess_perm_a",
		ToolName:       "bash",
		Arguments:      permission.NewCommandInput("python3 step1.py"),
		PermissionMode: permission.ModeAcceptEdits,
		CWD:            worktree,
		Roots:          []string{worktree},
	})
	if err != nil || !decPy1.Approved || prompts != 2 {
		t.Fatalf("expected initial python3 prompt, got dec=%+v prompts=%d err=%v", decPy1, prompts, err)
	}
	decPy2, err := bridge.Decide(ctx, core.ApprovalRequest{
		SessionID:      "sess_perm_a",
		ToolName:       "bash",
		Arguments:      permission.NewCommandInput("python3 step2.py"),
		PermissionMode: permission.ModeAcceptEdits,
		CWD:            worktree,
		Roots:          []string{worktree},
	})
	if err != nil || !decPy2.Approved || prompts != 2 {
		t.Fatalf("expected second python3 in same session to auto-approve from session cache, got dec=%+v prompts=%d err=%v", decPy2, prompts, err)
	}
	// Different session must still prompt.
	nextScope = "once"
	if _, err := bridge.Decide(ctx, core.ApprovalRequest{
		SessionID:      "sess_perm_b",
		ToolName:       "bash",
		Arguments:      permission.NewCommandInput("python3 step2.py"),
		PermissionMode: permission.ModeAcceptEdits,
		CWD:            worktree,
		Roots:          []string{worktree},
	}); err != nil || prompts != 3 {
		t.Fatalf("expected different session to still prompt, prompts=%d err=%v", prompts, err)
	}
	// L3 command must still hard-block in controlled mode despite session cache.
	decL3, err := bridge.Decide(ctx, core.ApprovalRequest{
		SessionID:      "sess_perm_a",
		ToolName:       "bash",
		Arguments:      permission.NewCommandInput("op item get secret"),
		PermissionMode: permission.ModeAcceptEdits,
		CWD:            worktree,
		Roots:          []string{worktree},
	})
	if err != nil || decL3.Approved || prompts != 3 {
		t.Fatalf("expected L3 hard block in controlled mode, got dec=%+v prompts=%d err=%v", decL3, prompts, err)
	}

	// 3. PreApproveResume one-shot grant auto-approves once, then prompts on repeat.
	bridge.PreApproveResume("sess_resume_1", "bash", permission.NewCommandInput("curl https://example.com"), worktree, []string{worktree}, "once")
	decRes1, err := bridge.Decide(ctx, core.ApprovalRequest{
		SessionID:      "sess_resume_1",
		ToolName:       "bash",
		Arguments:      permission.NewCommandInput("curl https://example.com"),
		PermissionMode: permission.ModeAcceptEdits,
		CWD:            worktree,
		Roots:          []string{worktree},
	})
	if err != nil || !decRes1.Approved || prompts != 3 {
		t.Fatalf("expected one-shot PreApproveResume auto-allow, got dec=%+v prompts=%d err=%v", decRes1, prompts, err)
	}
	if _, err := bridge.Decide(ctx, core.ApprovalRequest{
		SessionID:      "sess_resume_1",
		ToolName:       "bash",
		Arguments:      permission.NewCommandInput("curl https://example.com"),
		PermissionMode: permission.ModeAcceptEdits,
		CWD:            worktree,
		Roots:          []string{worktree},
	}); err != nil || prompts != 4 {
		t.Fatalf("expected second invocation after one-shot consume to prompt, prompts=%d err=%v", prompts, err)
	}
}

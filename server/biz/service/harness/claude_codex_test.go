package harness_test

import (
	"context"
	"encoding/json"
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
	"github.com/LunaY77/ello/server/biz/service/harness"
	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/proc"
)

type recordingSink struct {
	mu       sync.Mutex
	events   []session.StreamEvent
	onEvent  func(ev session.StreamEvent)
	redactor *eventbus.SecretRedactor
}

func (s *recordingSink) Emit(sessionID string, eventType session.SSEEventType, harnessID session.HarnessID, runID *string, payload map[string]any) {
	clean := payload
	if s.redactor != nil && payload != nil {
		if m, ok := s.redactor.RedactValue(payload, nil, nil).(map[string]any); ok {
			clean = m
		}
	}
	ev := session.StreamEvent{
		Event:     eventType,
		SessionID: sessionID,
		Harness:   harnessID,
		RunID:     runID,
		Payload:   clean,
	}
	s.mu.Lock()
	s.events = append(s.events, ev)
	cb := s.onEvent
	s.mu.Unlock()
	if cb != nil {
		cb(ev)
	}
}

func (s *recordingSink) snapshot() []session.StreamEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]session.StreamEvent, len(s.events))
	copy(out, s.events)
	return out
}

func TestClaudeStreamJSONApprovalRedactionAndSteer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	redactor := eventbus.NewSecretRedactor()
	adapter := harness.NewClaudeAdapter(harness.ClaudeOptions{
		Binary:     "claude",
		CmdFactory: helperCmdFactory("claude-ok", "ELLO_EXPECT_STEER=1"),
		Redactor:   redactor,
	})

	// Verify --resume argv generation & zero --restricted flag.
	resumeRef := "claude_prev_99"
	argv := adapter.BuildArgv(harness.RunRequest{
		Model:          "claude-sonnet-4-6",
		Effort:         "high",
		HarnessRef:     &resumeRef,
		PermissionMode: permission.ModeAcceptEdits,
	})
	joinedArgv := strings.Join(argv, " ")
	if !strings.Contains(joinedArgv, "--resume claude_prev_99") || strings.Contains(joinedArgv, "--restricted") {
		t.Fatalf("unexpected Claude argv: %s", joinedArgv)
	}

	readyForSteer := make(chan struct{}, 1)
	sink := &recordingSink{
		redactor: redactor,
		onEvent: func(ev session.StreamEvent) {
			if ev.Event == session.EventTextDelta {
				if d, _ := ev.Payload["delta"].(string); strings.Contains(d, "READY_FOR_STEER") {
					select {
					case readyForSteer <- struct{}{}:
					default:
					}
				}
			}
		},
	}

	// Wire real permission.Engine into PermissionApprovalBridge.
	bridge := &harness.PermissionApprovalBridge{
		Engine: permission.NewEngine(nil, nil),
		InteractiveApprover: func(_ context.Context, req harness.ApprovalRequest) (harness.ApprovalDecision, error) {
			return harness.ApprovalDecision{Approved: req.ToolName == "bash", Reason: "approved by test"}, nil
		},
	}

	handle, err := adapter.Start(ctx, harness.RunRequest{
		RunID:          "run_claude_1",
		SessionID:      "sess_claude_1",
		BotID:          "bot_1",
		Model:          "claude-sonnet-4-6",
		PermissionMode: permission.ModeAcceptEdits,
		Inputs:         []session.RunInputItem{{Text: "Say hello"}},
		Boundary:       harness.ExecutionBoundary{CWD: t.TempDir()},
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

	steered, err := handle.Steer(ctx, session.RunInputItem{Text: "steered-suffix"})
	if err != nil || !steered {
		t.Fatalf("Claude Steer failed: steered=%v err=%v", steered, err)
	}

	outcome, err := handle.Wait(ctx)
	if err != nil {
		t.Fatalf("Claude Wait: %v", err)
	}
	if outcome.Status != session.RunStatusCompleted {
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
		if ev.Event == session.EventApprovalResolved {
			sawApproval = true
		}
		if ev.Event == session.EventToolFinished {
			sawToolFinished = true
		}
	}
	if !sawApproval || !sawToolFinished {
		t.Fatalf("expected approval.resolved and tool.finished events, sawApproval=%v sawToolFinished=%v", sawApproval, sawToolFinished)
	}
}

func TestClaudeTreeGuardReapsGrandchildOnCancel(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	adapter := harness.NewClaudeAdapter(harness.ClaudeOptions{
		Binary:     "claude",
		CmdFactory: helperCmdFactory("claude-grandchild"),
		StopGrace:  200 * time.Millisecond,
	})

	grandPIDCh := make(chan int, 1)
	sink := &recordingSink{
		onEvent: func(ev session.StreamEvent) {
			if ev.Event == session.EventTextDelta {
				if d, _ := ev.Payload["delta"].(string); strings.HasPrefix(d, "GRANDCHILD_PID=") {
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

	handle, err := adapter.Start(ctx, harness.RunRequest{
		RunID:     "run_tree_1",
		SessionID: "sess_tree_1",
		Inputs:    []session.RunInputItem{{Text: "spawn grandchild"}},
		Boundary:  harness.ExecutionBoundary{CWD: t.TempDir()},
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
	if outcome.Status != session.RunStatusCancelled {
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
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// 1. Happy path: initialize -> thread/start -> turn/start -> approval RPC -> notifications -> turn/completed.
	adapter := harness.NewCodexAdapter(harness.CodexOptions{
		Binary:     "codex",
		CmdFactory: helperCmdFactory("codex-ok"),
		RPCTimeout: 5 * time.Second,
	})
	sink := &recordingSink{redactor: eventbus.NewSecretRedactor()}
	bridge := &harness.PermissionApprovalBridge{
		Engine: permission.NewEngine(nil, nil),
		InteractiveApprover: func(_ context.Context, _ harness.ApprovalRequest) (harness.ApprovalDecision, error) {
			return harness.ApprovalDecision{Approved: true}, nil
		},
	}

	handle, err := adapter.Start(ctx, harness.RunRequest{
		RunID:          "run_codex_1",
		SessionID:      "sess_codex_1",
		BotID:          "bot_1",
		Model:          "gpt-5.4",
		PermissionMode: permission.ModeAcceptEdits,
		Inputs:         []session.RunInputItem{{Text: "check repo status"}},
		Boundary:       harness.ExecutionBoundary{CWD: t.TempDir()},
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
	if outcome.Status != session.RunStatusCompleted || outcome.AssistantText != "Codex reply ok" {
		t.Fatalf("unexpected Codex outcome: %+v", outcome)
	}
	if outcome.HarnessRef == nil || *outcome.HarnessRef != "thr_999" {
		t.Fatalf("expected threadId thr_999, got %v", outcome.HarnessRef)
	}
	if outcome.Usage == nil || outcome.Usage.InputTokens != 200 || outcome.Usage.OutputTokens != 80 {
		t.Fatalf("unexpected Codex usage: %+v", outcome.Usage)
	}

	// 2. Disconnect cleanup: abrupt peer exit mid-RPC must fail pending Call cleanly without hang.
	dropAdapter := harness.NewCodexAdapter(harness.CodexOptions{
		Binary:     "codex",
		CmdFactory: helperCmdFactory("codex-drop"),
		RPCTimeout: 5 * time.Second,
	})
	if _, err := dropAdapter.Start(ctx, harness.RunRequest{
		RunID:     "run_codex_drop",
		SessionID: "sess_codex_drop",
		Inputs:    []session.RunInputItem{{Text: "drop test"}},
		Boundary:  harness.ExecutionBoundary{CWD: t.TempDir()},
	}); err == nil {
		t.Fatalf("expected Start to return disconnect error when peer drops mid-handshake")
	}
}

func TestSessionRunnerBridgeEndToEndWithScheduler(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	tmpDir := t.TempDir()
	db, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	store, err := journal.NewStore(journal.Options{BaseDir: filepath.Join(tmpDir, "sessions")})
	if err != nil {
		t.Fatalf("journal.NewStore: %v", err)
	}

	now := db.NowISO()
	botID := "bot_bridge"
	modelName := "claude-sonnet-4-6"
	if err := db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return nil, tx.Bot.WithContext(ctx).Create(&model.Bot{
			ID: botID, Name: "BridgeBot", NameKey: "bridgebot", Enabled: 1,
			DefaultHarnessID: string(session.HarnessClaude), DefaultModel: &modelName,
			DefaultPermissionMode: "accept_edits", DefaultEffort: "medium",
			ComputerTarget: "local", WhoCanAsk: "owner_only",
			ToolsConfigJSON: "{}", AllowedSkillsJSON: "[]", PatrolConfigJSON: "{}",
			MemTidyConfigJSON: "{}", NotifyPrefsJSON: "{}", Revision: 1,
			CreatedAt: now, UpdatedAt: now,
		})
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}

	reg := harness.NewRegistry(harness.RegistryOptions{
		Claude: harness.NewClaudeAdapter(harness.ClaudeOptions{
			Binary:     "claude",
			CmdFactory: helperCmdFactory("claude-ok"),
		}),
	})
	defer func() { _ = reg.Close() }()

	bridge := &harness.SessionRunnerBridge{
		Registry: reg,
		Approval: &harness.PermissionApprovalBridge{
			Engine: permission.NewEngine(nil, nil),
			InteractiveApprover: func(_ context.Context, _ harness.ApprovalRequest) (harness.ApprovalDecision, error) {
				return harness.ApprovalDecision{Approved: true}, nil
			},
		},
		Redactor: eventbus.NewSecretRedactor(),
	}

	svc, err := session.NewService(session.Options{
		DB:           db,
		JournalStore: store,
		Runner:       bridge,
		ElloHome:     tmpDir,
	})
	if err != nil {
		t.Fatalf("session.NewService: %v", err)
	}
	defer svc.Bus().Close()

	claudeID := session.HarnessClaude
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
	if err != nil || res.Disposition != session.DispositionStarted {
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

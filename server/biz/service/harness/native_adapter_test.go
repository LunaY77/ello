package harness_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	harnesssvc "github.com/LunaY77/ello/server/biz/service/harness"
	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/provider"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

type recordedSSEEvent struct {
	EventType session.SSEEventType
	Payload   json.RawMessage
}

type capturingSink struct {
	mu       sync.Mutex
	redactor *eventbus.SecretRedactor
	events   []recordedSSEEvent
	notifyCh chan recordedSSEEvent
}

func newCapturingSink(redactor *eventbus.SecretRedactor) *capturingSink {
	return &capturingSink{
		redactor: redactor,
		notifyCh: make(chan recordedSSEEvent, 64),
	}
}

func (s *capturingSink) Emit(_ string, evType session.SSEEventType, _ session.HarnessID, _ *string, payload any) {
	raw, err := session.NormalizeEventPayload(payload)
	if err != nil {
		return
	}
	if s.redactor != nil {
		raw = session.RedactEventPayload(s.redactor, raw)
	}
	rec := recordedSSEEvent{EventType: evType, Payload: raw}
	s.mu.Lock()
	s.events = append(s.events, rec)
	s.mu.Unlock()
	select {
	case s.notifyCh <- rec:
	default:
	}
}

func (s *capturingSink) snapshot() []recordedSSEEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := make([]recordedSSEEvent, len(s.events))
	copy(cp, s.events)
	return cp
}

func (s *capturingSink) hasEvent(t session.SSEEventType) bool {
	for _, ev := range s.snapshot() {
		if ev.EventType == t {
			return true
		}
	}
	return false
}

func seedBotAndSession(ctx context.Context, t *testing.T, pair *dal.DBPair, botID, sessID, runID string) {
	t.Helper()
	now := pair.NowISO()
	if err := pair.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.Bot.WithContext(ctx).Create(&model.Bot{
			ID: botID, Name: "Native Tester", NameKey: "native tester",
			DefaultHarnessID: "native", DefaultEffort: "medium", DefaultPermissionMode: "accept_edits",
			ToolsConfigJSON: "{}", Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return nil, err
		}
		if err := tx.Session.WithContext(ctx).Create(&model.Session{
			ID: sessID, SessionKind: "home", BotID: botID, HarnessID: "native",
			Title: "Native Test", Revision: 1, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return nil, err
		}
		if runID != "" {
			if err := tx.Run.WithContext(ctx).Create(&model.Run{
				ID: runID, SessionID: sessID, BotID: botID, HarnessID: "native",
				Status: "running", TriggerKind: "user", CreatedAt: now,
			}); err != nil {
				return nil, err
			}
		}
		return nil, nil
	}); err != nil {
		t.Fatalf("seed bot/session/run: %v", err)
	}
}

func TestNativeAdapterProbeAndStreamingWithToolsAndSubagents(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	pair, err := dal.Open(ctx, dal.Options{Path: filepath.Join(tmp, "native.db")})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	defer func() { _ = pair.Close() }()
	seedBotAndSession(ctx, t, pair, "bot_nat", "sess_nat", "run_nat_1")

	memSvc, err := botsvc.NewMemoryService(pair, filepath.Join(tmp, "bots"), nil)
	if err != nil {
		t.Fatalf("NewMemoryService: %v", err)
	}
	itemSvc, err := botsvc.NewWorkItemService(pair, filepath.Join(tmp, "attachments"), nil)
	if err != nil {
		t.Fatalf("NewWorkItemService: %v", err)
	}
	jStore, err := journal.NewStore(journal.Options{BaseDir: filepath.Join(tmp, "sessions")})
	if err != nil {
		t.Fatalf("journal.NewStore: %v", err)
	}

	const secretVal = "sk-native-secret-value-777"
	redactor := eventbus.NewSecretRedactor(eventbus.WithRegistry(eventbus.NewInMemorySecretRegistry(16, 4, secretVal)))
	script := provider.NewScriptedProvider(
		// Turn 1: call memory_write, item_create, and spawn_subagent.
		provider.ScriptTurn{
			Deltas: []agent.StreamDelta{
				{ThinkingDelta: "Planning memory, work item, and subagent"},
				{ToolCallDelta: &agent.ToolCallDelta{
					Index: 0, ID: "call_mem", Name: "memory_write",
					ArgumentsDelta: `{"name":"pref","description":"User pref","type":"user","body":"Likes Go"}`,
				}},
				{ToolCallDelta: &agent.ToolCallDelta{
					Index: 1, ID: "call_item", Name: "item_create",
					ArgumentsDelta: `{"title":"Deliver Native Adapter","status":"in_progress"}`,
				}},
				{ToolCallDelta: &agent.ToolCallDelta{
					Index: 2, ID: "call_sub", Name: "spawn_subagent",
					ArgumentsDelta: `{"role":"explore","prompt":"Inspect repo layout"}`,
				}},
				{Usage: &agent.Usage{InputTokens: 100, OutputTokens: 40}, StopReason: agent.StopReasonToolUse, Done: true},
			},
		},
		// Turn 2: subagent's single turn response.
		provider.ScriptTurn{
			Deltas: []agent.StreamDelta{
				{TextDelta: "Subagent explored workspace cleanly."},
				{Usage: &agent.Usage{InputTokens: 30, OutputTokens: 12}, StopReason: agent.StopReasonEndTurn, Done: true},
			},
		},
		// Turn 3: parent final answer referencing a secret that must be redacted.
		provider.ScriptTurn{
			Deltas: []agent.StreamDelta{
				{TextDelta: "All done! Token=" + secretVal},
				{Usage: &agent.Usage{InputTokens: 150, OutputTokens: 20}, StopReason: agent.StopReasonEndTurn, Done: true},
			},
		},
	)

	resolver := provider.StaticResolver{
		Model: provider.ResolvedModel{
			Profile: provider.ModelProfile{
				Name:          "kimi-k3.1-pro",
				Vendor:        provider.VendorOpenAI,
				APIModel:      "kimi-k3.1-pro",
				ContextWindow: 1000000,
			},
			Provider: script,
		},
	}
	adapter := harnesssvc.NewNativeAdapter(harnesssvc.NativeOptions{
		Resolver: resolver,
		DB:       pair,
		Journal:  jStore,
		Domain: harnesssvc.NativeDomainServices{
			Memory:    memSvc,
			WorkItems: itemSvc,
		},
		DefaultWorkDir: tmp,
		Redactor:       redactor,
		EnvLookup: func(k string) string {
			if k == "KIMI_API_KEY" {
				return "kimi-test-key"
			}
			return ""
		},
	})
	defer func() { _ = adapter.Close() }()

	probe, err := adapter.Probe(ctx)
	if err != nil {
		t.Fatalf("Probe error = %v", err)
	}
	if !probe.Installed || !probe.Healthy || probe.Authenticated == nil || !*probe.Authenticated || len(probe.Models) < 4 {
		t.Fatalf("unexpected probe result: %+v", probe)
	}

	sink := newCapturingSink(redactor)
	permBridge := &harnesssvc.PermissionApprovalBridge{
		Engine: permission.NewEngine(nil, nil),
		Policy: permission.Policy{CWD: tmp, AllowedRoots: []string{tmp}},
	}
	handle, err := adapter.Start(ctx, harnesssvc.RunRequest{
		RunID:          "run_nat_1",
		SessionID:      "sess_nat",
		BotID:          "bot_nat",
		HarnessID:      session.HarnessNative,
		Model:          "kimi-k3.1-pro",
		PermissionMode: permission.ModeAcceptEdits,
		Inputs:         []session.RunInputItem{{InputID: "in_1", Text: "Run everything"}},
		ToolsPolicy:    harnesssvc.ToolsPolicy{Web: true, Terminal: true},
		Boundary:       harnesssvc.ExecutionBoundary{CWD: tmp},
		EventSink:      sink,
		Approval:       permBridge,
		Redactor:       redactor,
	})
	if err != nil {
		t.Fatalf("Start error = %v", err)
	}

	outcome, err := handle.Wait(ctx)
	if err != nil {
		t.Fatalf("Wait error = %v", err)
	}
	if outcome.Status != session.RunStatusCompleted {
		t.Fatalf("expected completed, got %+v", outcome)
	}
	if strings.Contains(outcome.AssistantText, secretVal) || !strings.Contains(outcome.AssistantText, "All done!") {
		t.Fatalf("expected redacted assistant output, got %q", outcome.AssistantText)
	}
	if outcome.Usage == nil || outcome.Usage.InputTokens < 250 {
		t.Fatalf("expected accumulated usage, got %+v", outcome.Usage)
	}

	for _, wantEv := range []session.SSEEventType{
		session.EventThinkingDelta,
		session.EventTextDelta,
		session.EventToolStarted,
		session.EventToolFinished,
		session.EventContextUpdated,
		session.EventSubagentStarted,
		session.EventSubagentProgress,
		session.EventSubagentCompleted,
	} {
		if !sink.hasEvent(wantEv) {
			t.Fatalf("missing expected SSE event %q; captured=%+v", wantEv, sink.snapshot())
		}
	}

	// Verify Memory persisted via MemoryService and WorkItem persisted via WorkItemService.
	topic, err := memSvc.GetBotTopic(ctx, "bot_nat", "pref")
	if err != nil || !strings.Contains(topic.Body, "Likes Go") {
		t.Fatalf("expected persisted bot memory topic, got %+v (err=%v)", topic, err)
	}
	items, err := itemSvc.ListItems(ctx, botsvc.ListWorkItemsOptions{})
	if err != nil || len(items.Items) != 1 || items.Items[0].Title != "Deliver Native Adapter" {
		t.Fatalf("expected persisted work item, got %+v (err=%v)", items, err)
	}

	// Verify tool records were persisted to JSONL v4 journal.
	jPath, err := jStore.SessionPath("sess_nat")
	if err != nil {
		t.Fatalf("SessionPath: %v", err)
	}
	jBytes, err := os.ReadFile(jPath)
	if err != nil || !strings.Contains(string(jBytes), `"tool_name":"memory_write"`) {
		t.Fatalf("expected JSONL v4 tool snapshot in %s (err=%v)", jPath, err)
	}
}

func TestNativeAdapterL3CaseShadowingBlockedAndInboxHITLApproval(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	pair, err := dal.Open(ctx, dal.Options{Path: filepath.Join(tmp, "hitl.db")})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	defer func() { _ = pair.Close() }()
	seedBotAndSession(ctx, t, pair, "bot_hitl", "sess_hitl", "run_hitl_1")

	inboxSvc, err := botsvc.NewInboxService(pair, nil)
	if err != nil {
		t.Fatalf("NewInboxService: %v", err)
	}
	waiters := botsvc.NewAskWaiterRegistry()

	// Turn 1 attempts an L3 bypass using JSON null + case-variant shadowing ("command": null, "Command": "rm -rf /"),
	// and also calls a safe edit tool in ModeAsk which MUST suspend on Inbox HITL approval.
	targetFile := filepath.Join(tmp, "hello.txt")
	script := provider.NewScriptedProvider(
		provider.ScriptTurn{
			Deltas: []agent.StreamDelta{
				{ToolCallDelta: &agent.ToolCallDelta{
					Index: 0, ID: "call_l3", Name: "bash",
					ArgumentsDelta: `{"command":null,"Command":"rm -rf /"}`,
				}},
				{ToolCallDelta: &agent.ToolCallDelta{
					Index: 1, ID: "call_write", Name: "write",
					ArgumentsDelta: `{"file_path":"hello.txt","content":"approved-write"}`,
				}},
				{StopReason: agent.StopReasonToolUse, Done: true},
			},
		},
		provider.ScriptTurn{
			Deltas: []agent.StreamDelta{
				{TextDelta: "Completed after HITL."},
				{StopReason: agent.StopReasonEndTurn, Done: true},
			},
		},
	)

	adapter := harnesssvc.NewNativeAdapter(harnesssvc.NativeOptions{
		Resolver: provider.StaticResolver{
			Model: provider.ResolvedModel{
				Profile:  provider.ModelProfile{Vendor: provider.VendorOpenAI, APIModel: "test-model"},
				Provider: script,
			},
		},
		Domain:         harnesssvc.NativeDomainServices{Inbox: inboxSvc, AskWaiters: waiters},
		DefaultWorkDir: tmp,
	})

	sink := newCapturingSink(nil)
	permBridge := &harnesssvc.PermissionApprovalBridge{
		Engine:              permission.NewEngine(nil, nil),
		Policy:              permission.Policy{CWD: tmp, AllowedRoots: []string{tmp}},
		InteractiveApprover: harnesssvc.NewInboxInteractiveApprover(inboxSvc, waiters),
	}

	handle, err := adapter.Start(ctx, harnesssvc.RunRequest{
		RunID:          "run_hitl_1",
		SessionID:      "sess_hitl",
		BotID:          "bot_hitl",
		HarnessID:      session.HarnessNative,
		Model:          "test-model",
		PermissionMode: permission.ModeAsk,
		Inputs:         []session.RunInputItem{{InputID: "in_hitl", Text: "Test L3 and HITL"}},
		ToolsPolicy:    harnesssvc.ToolsPolicy{Terminal: true},
		Boundary:       harnesssvc.ExecutionBoundary{CWD: tmp},
		EventSink:      sink,
		Approval:       permBridge,
	})
	if err != nil {
		t.Fatalf("Start error = %v", err)
	}

	// Wait until approval.requested fires for the write tool, then approve the pending Inbox card.
	var sawApprovalReq bool
	for !sawApprovalReq {
		select {
		case ev := <-sink.notifyCh:
			if ev.EventType == session.EventApprovalRequested {
				sawApprovalReq = true
			}
		case <-ctx.Done():
			t.Fatalf("timed out waiting for approval.requested")
		}
	}

	// Poll pending inbox items via event-driven check once approval.requested was emitted.
	pendingState := botsvc.InboxStatePending
	var pendingItem *botsvc.InboxItemView
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		page, lErr := inboxSvc.ListItems(ctx, botsvc.ListInboxOptions{State: &pendingState})
		if lErr == nil && len(page.Items) > 0 {
			pendingItem = &page.Items[0]
			break
		}
	}
	if pendingItem == nil {
		t.Fatal("expected pending Inbox cmd item created for ModeAsk write tool")
	}
	if strings.Contains(string(pendingItem.Payload), "rm -rf") {
		t.Fatalf("L3 bash command must be hard-blocked before creating Inbox item, got %s", string(pendingItem.Payload))
	}

	res, err := inboxSvc.Resolve(ctx, pendingItem.ID, botsvc.ResolveInboxInput{
		Decision:         "allow",
		ExpectedArgsHash: pendingItem.ArgsHash,
	})
	if err != nil {
		t.Fatalf("Inbox Resolve error = %v", err)
	}
	waiters.Notify(pendingItem.ID, res)

	outcome, err := handle.Wait(ctx)
	if err != nil {
		t.Fatalf("Wait error = %v", err)
	}
	if outcome.Status != session.RunStatusCompleted || !outcome.HasFileChanges {
		t.Fatalf("expected completed run with file changes, got %+v", outcome)
	}
	raw, err := os.ReadFile(targetFile)
	if err != nil || string(raw) != "approved-write" {
		t.Fatalf("expected approved write output, got %q (err=%v)", string(raw), err)
	}
	if !sink.hasEvent(session.EventApprovalResolved) {
		t.Fatal("expected approval.resolved SSE event")
	}
}

func TestNativeAdapterAskUserSuspendResumeAndFailClosedDenial(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	pair, err := dal.Open(ctx, dal.Options{Path: filepath.Join(tmp, "ask.db")})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	defer func() { _ = pair.Close() }()
	seedBotAndSession(ctx, t, pair, "bot_ask", "sess_ask", "run_ask_1")

	inboxSvc, err := botsvc.NewInboxService(pair, nil)
	if err != nil {
		t.Fatalf("NewInboxService: %v", err)
	}
	waiters := botsvc.NewAskWaiterRegistry()

	// Turn 1 calls ask_user (must create Inbox choice card and block until user selects),
	// and write (must create Inbox cmd card and fail-closed when user denies).
	script := provider.NewScriptedProvider(
		provider.ScriptTurn{
			Deltas: []agent.StreamDelta{
				{ToolCallDelta: &agent.ToolCallDelta{
					Index: 0, ID: "call_ask", Name: "ask_user",
					ArgumentsDelta: `{"question":"Deploy now?","options":[{"id":"yes","label":"Yes"},{"id":"no","label":"No"}]}`,
				}},
				{ToolCallDelta: &agent.ToolCallDelta{
					Index: 1, ID: "call_denied_write", Name: "write",
					ArgumentsDelta: `{"file_path":"denied.txt","content":"must-not-exist"}`,
				}},
				{StopReason: agent.StopReasonToolUse, Done: true},
			},
		},
		provider.ScriptTurn{
			Deltas: []agent.StreamDelta{
				{TextDelta: "User answered and denied write."},
				{StopReason: agent.StopReasonEndTurn, Done: true},
			},
		},
	)

	adapter := harnesssvc.NewNativeAdapter(harnesssvc.NativeOptions{
		Resolver: provider.StaticResolver{
			Model: provider.ResolvedModel{
				Profile:  provider.ModelProfile{Vendor: provider.VendorOpenAI, APIModel: "test-model"},
				Provider: script,
			},
		},
		Domain:         harnesssvc.NativeDomainServices{Inbox: inboxSvc, AskWaiters: waiters},
		DefaultWorkDir: tmp,
	})

	sink := newCapturingSink(nil)
	permBridge := &harnesssvc.PermissionApprovalBridge{
		Engine:              permission.NewEngine(nil, nil),
		Policy:              permission.Policy{CWD: tmp, AllowedRoots: []string{tmp}},
		InteractiveApprover: harnesssvc.NewInboxInteractiveApprover(inboxSvc, waiters),
	}

	handle, err := adapter.Start(ctx, harnesssvc.RunRequest{
		RunID:          "run_ask_1",
		SessionID:      "sess_ask",
		BotID:          "bot_ask",
		HarnessID:      session.HarnessNative,
		Model:          "test-model",
		PermissionMode: permission.ModeAsk,
		Inputs:         []session.RunInputItem{{InputID: "in_ask", Text: "Ask and write"}},
		ToolsPolicy:    harnesssvc.ToolsPolicy{Terminal: true},
		Boundary:       harnesssvc.ExecutionBoundary{CWD: tmp},
		EventSink:      sink,
		Approval:       permBridge,
	})
	if err != nil {
		t.Fatalf("Start error = %v", err)
	}

	pendingState := botsvc.InboxStatePending
	resolvedAsk := false
	resolvedCmd := false
	deadline := time.Now().Add(5 * time.Second)
	for (!resolvedAsk || !resolvedCmd) && time.Now().Before(deadline) {
		page, lErr := inboxSvc.ListItems(ctx, botsvc.ListInboxOptions{State: &pendingState})
		if lErr != nil {
			continue
		}
		for _, item := range page.Items {
			switch item.Kind {
			case botsvc.InboxKindChoice:
				res, rErr := inboxSvc.Resolve(ctx, item.ID, botsvc.ResolveInboxInput{
					Decision: json.RawMessage(`{"selected_option_ids":["yes"]}`),
				})
				if rErr != nil {
					t.Fatalf("resolve choice: %v", rErr)
				}
				waiters.Notify(item.ID, res)
				resolvedAsk = true
			case botsvc.InboxKindCmd:
				res, rErr := inboxSvc.Resolve(ctx, item.ID, botsvc.ResolveInboxInput{
					Decision:         "deny",
					ExpectedArgsHash: item.ArgsHash,
				})
				if rErr != nil {
					t.Fatalf("resolve cmd deny: %v", rErr)
				}
				waiters.Notify(item.ID, res)
				resolvedCmd = true
			}
		}
	}
	if !resolvedAsk || !resolvedCmd {
		t.Fatalf("expected both ask_user and cmd cards resolved; ask=%v cmd=%v", resolvedAsk, resolvedCmd)
	}

	outcome, err := handle.Wait(ctx)
	if err != nil {
		t.Fatalf("Wait error = %v", err)
	}
	if outcome.Status != session.RunStatusCompleted {
		t.Fatalf("expected completed after fail-closed denial, got %+v", outcome)
	}
	if _, statErr := os.Stat(filepath.Join(tmp, "denied.txt")); !os.IsNotExist(statErr) {
		t.Fatalf("denied write must not create file, statErr=%v", statErr)
	}
}

package harness_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/bot/memory"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/biz/service/harness/core"
	"github.com/LunaY77/ello/server/biz/service/harness/native"
	"github.com/LunaY77/ello/server/biz/service/permission"
	sessjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/provider"
	"github.com/LunaY77/ello/server/pkg/agent/tool"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

type recordedSSEEvent struct {
	EventType sse.EventType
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

func (s *capturingSink) Emit(_ string, evType sse.EventType, _ sse.HarnessID, _ *string, payload any) {
	raw, err := sse.NormalizeEventPayload(payload)
	if err != nil {
		return
	}
	if s.redactor != nil {
		raw = sse.RedactEventPayload(s.redactor, raw)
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

func (s *capturingSink) hasEvent(t sse.EventType) bool {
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

	inboxSvc, err := inbox.NewService(pair, nil)
	if err != nil {
		t.Fatalf("inbox.NewService: %v", err)
	}
	memSvc, err := memory.NewService(pair, filepath.Join(tmp, "bots"), nil,
		memory.WithCandidatePublisher(botsvc.NewInboxCandidatePublisher(inboxSvc)),
	)
	if err != nil {
		t.Fatalf("memory.NewService: %v", err)
	}
	itemSvc, err := workitem.NewService(pair, filepath.Join(tmp, "attachments"), nil)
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
	adapter := native.NewAdapter(native.Options{
		Resolver: resolver,
		DB:       pair,
		Journal:  jStore,
		Domain: native.DomainServices{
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
	permBridge := &core.PermissionApprovalBridge{
		Engine: permission.NewEngine(nil, nil),
		Policy: permission.Policy{CWD: tmp, AllowedRoots: []string{tmp}},
	}
	handle, err := adapter.Start(ctx, core.RunRequest{
		RunID:          "run_nat_1",
		SessionID:      "sess_nat",
		BotID:          "bot_nat",
		HarnessID:      sse.HarnessNative,
		Model:          "kimi-k3.1-pro",
		PermissionMode: permission.ModeAcceptEdits,
		Inputs:         []scheduler.RunInputItem{{InputID: "in_1", Text: "Run everything"}},
		ToolsPolicy:    core.ToolsPolicy{Web: true, Terminal: true},
		Boundary:       core.ExecutionBoundary{CWD: tmp},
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
	if outcome.Status != scheduler.RunStatusCompleted {
		t.Fatalf("expected completed, got %+v", outcome)
	}
	if strings.Contains(outcome.AssistantText, secretVal) || !strings.Contains(outcome.AssistantText, "All done!") {
		t.Fatalf("expected redacted assistant output, got %q", outcome.AssistantText)
	}
	if outcome.Usage == nil || outcome.Usage.InputTokens < 250 {
		t.Fatalf("expected accumulated usage, got %+v", outcome.Usage)
	}

	for _, wantEv := range []sse.EventType{sse.EventThinkingDelta, sse.EventTextDelta, sse.EventToolStarted, sse.EventToolFinished, sse.EventContextUpdated, sse.EventSubagentStarted, sse.EventSubagentProgress, sse.EventSubagentCompleted} {
		if !sink.hasEvent(wantEv) {
			t.Fatalf("missing expected SSE event %q; captured=%+v", wantEv, sink.snapshot())
		}
	}

	// Verify Memory persisted via MemoryService and WorkItem persisted via WorkItemService.
	topic, err := memSvc.GetBotTopic(ctx, "bot_nat", "pref")
	if err != nil || !strings.Contains(topic.Body, "Likes Go") {
		t.Fatalf("expected persisted bot memory topic, got %+v (err=%v)", topic, err)
	}
	items, err := itemSvc.ListItems(ctx, workitem.ListOptions{})
	if err != nil || len(items.Items) != 1 || items.Items[0].Title != "Deliver Native Adapter" {
		t.Fatalf("expected persisted work item, got %+v (err=%v)", items, err)
	}

	// Verify context.updated SSE payload carries tokens, window, and full breakdown.
	var sawContextBreakdown bool
	for _, ev := range sink.snapshot() {
		if ev.EventType != sse.EventContextUpdated {
			continue
		}
		var ctxEv sse.ContextUpdatedEventPayload
		if uErr := json.Unmarshal(ev.Payload, &ctxEv); uErr == nil &&
			ctxEv.Tokens > 0 && ctxEv.Window == 1000000 &&
			ctxEv.ContextTokens == ctxEv.Tokens && ctxEv.ContextWindow == ctxEv.Window &&
			ctxEv.Breakdown != nil && ctxEv.Breakdown.Messages > 0 {
			sawContextBreakdown = true
			break
		}
	}
	if !sawContextBreakdown {
		t.Fatalf("expected context.updated SSE payload with tokens/window/breakdown; captured=%+v", sink.snapshot())
	}

	// Verify Records v4 reasoning, function_call, function_call_output, and
	// assistant message were atomically persisted through JournalCoordinator
	// into both JSONL v4 and SQLite session_nodes with strictly monotonic seq > 0.
	if !outcome.AssistantPersisted {
		t.Fatal("expected NativeAdapter to persist assistant message through JournalCoordinator")
	}
	jCoord := sessjournal.NewCoordinator(pair, jStore)
	nodes, recs, err := jCoord.ReadActiveRecords(ctx, "sess_nat")
	if err != nil {
		t.Fatalf("ReadActiveRecords: %v", err)
	}
	if len(nodes) < 8 || len(nodes) != len(recs) {
		t.Fatalf("expected >=8 active indexed Records v4 items, got nodes=%d recs=%d", len(nodes), len(recs))
	}
	var prevSeq int64
	var sawReasoning, sawFuncCall, sawFuncOutput, sawAssistantMsg bool
	for i, n := range nodes {
		if n.Seq <= prevSeq {
			t.Fatalf("expected strictly monotonic seq > %d, got %d at index %d", prevSeq, n.Seq, i)
		}
		prevSeq = n.Seq
		if n.Kind != journal.KindItem {
			t.Fatalf("expected KindItem for native run record, got %q", n.Kind)
		}
		rawStr := string(recs[i].Data)
		if strings.Contains(rawStr, secretVal) {
			t.Fatalf("secret leaked into persisted journal record %d: %s", i, rawStr)
		}
		var env struct {
			Item struct {
				Type      string `json:"type"`
				Role      string `json:"role"`
				CallID    string `json:"call_id"`
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
				Content   []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
				Summary []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"summary"`
			} `json:"item"`
			Meta struct {
				At      string `json:"at"`
				RunID   string `json:"run_id"`
				Outcome string `json:"outcome"`
			} `json:"meta"`
		}
		if uErr := json.Unmarshal(recs[i].Data, &env); uErr != nil {
			t.Fatalf("unmarshal record %d: %v", i, uErr)
		}
		if env.Meta.At == "" || env.Meta.RunID != "run_nat_1" {
			t.Fatalf("expected meta.at and meta.run_id=run_nat_1, got %+v", env.Meta)
		}
		switch env.Item.Type {
		case "reasoning":
			if len(env.Item.Summary) == 1 && env.Item.Summary[0].Type == "summary_text" && strings.Contains(env.Item.Summary[0].Text, "Planning memory") {
				sawReasoning = true
			}
		case "function_call":
			if env.Item.CallID == "call_mem" && env.Item.Name == "memory_write" && strings.Contains(env.Item.Arguments, `"name":"pref"`) {
				sawFuncCall = true
			}
		case "function_call_output":
			if env.Item.CallID == "call_mem" && env.Meta.Outcome == "success" {
				sawFuncOutput = true
			}
		case "message":
			if env.Item.Role == "assistant" && len(env.Item.Content) == 1 && env.Item.Content[0].Type == "output_text" && strings.Contains(env.Item.Content[0].Text, "All done!") {
				sawAssistantMsg = true
			}
		}
	}
	if !sawReasoning || !sawFuncCall || !sawFuncOutput || !sawAssistantMsg {
		t.Fatalf("missing Records v4 items: reasoning=%v function_call=%v function_call_output=%v assistant_message=%v",
			sawReasoning, sawFuncCall, sawFuncOutput, sawAssistantMsg)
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

	inboxSvc, err := inbox.NewService(pair, nil)
	if err != nil {
		t.Fatalf("NewInboxService: %v", err)
	}
	waiters := inbox.NewAskWaiterRegistry()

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

	adapter := native.NewAdapter(native.Options{
		Resolver: provider.StaticResolver{
			Model: provider.ResolvedModel{
				Profile:  provider.ModelProfile{Vendor: provider.VendorOpenAI, APIModel: "test-model"},
				Provider: script,
			},
		},
		Domain:         native.DomainServices{Inbox: inboxSvc, AskWaiters: waiters},
		DefaultWorkDir: tmp,
	})

	sink := newCapturingSink(nil)
	permBridge := &core.PermissionApprovalBridge{
		Engine:              permission.NewEngine(nil, nil),
		Policy:              permission.Policy{CWD: tmp, AllowedRoots: []string{tmp}},
		InteractiveApprover: native.NewInboxInteractiveApprover(inboxSvc, waiters),
	}

	handle, err := adapter.Start(ctx, core.RunRequest{
		RunID:          "run_hitl_1",
		SessionID:      "sess_hitl",
		BotID:          "bot_hitl",
		HarnessID:      sse.HarnessNative,
		Model:          "test-model",
		PermissionMode: permission.ModeAsk,
		Inputs:         []scheduler.RunInputItem{{InputID: "in_hitl", Text: "Test L3 and HITL"}},
		ToolsPolicy:    core.ToolsPolicy{Terminal: true},
		Boundary:       core.ExecutionBoundary{CWD: tmp},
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
			if ev.EventType == sse.EventApprovalRequested {
				sawApprovalReq = true
			}
		case <-ctx.Done():
			t.Fatalf("timed out waiting for approval.requested")
		}
	}

	// Poll pending inbox items via event-driven check once approval.requested was emitted.
	pendingState := inbox.StatePending
	var pendingItem *inbox.ItemView
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		page, lErr := inboxSvc.ListItems(ctx, inbox.ListOptions{State: &pendingState})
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

	res, err := inboxSvc.Resolve(ctx, pendingItem.ID, inbox.ResolveInput{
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
	if outcome.Status != scheduler.RunStatusCompleted || !outcome.HasFileChanges {
		t.Fatalf("expected completed run with file changes, got %+v", outcome)
	}
	raw, err := os.ReadFile(targetFile)
	if err != nil || string(raw) != "approved-write" {
		t.Fatalf("expected approved write output, got %q (err=%v)", string(raw), err)
	}
	if !sink.hasEvent(sse.EventApprovalResolved) {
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

	inboxSvc, err := inbox.NewService(pair, nil)
	if err != nil {
		t.Fatalf("NewInboxService: %v", err)
	}
	waiters := inbox.NewAskWaiterRegistry()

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

	adapter := native.NewAdapter(native.Options{
		Resolver: provider.StaticResolver{
			Model: provider.ResolvedModel{
				Profile:  provider.ModelProfile{Vendor: provider.VendorOpenAI, APIModel: "test-model"},
				Provider: script,
			},
		},
		Domain:         native.DomainServices{Inbox: inboxSvc, AskWaiters: waiters},
		DefaultWorkDir: tmp,
	})

	sink := newCapturingSink(nil)
	permBridge := &core.PermissionApprovalBridge{
		Engine:              permission.NewEngine(nil, nil),
		Policy:              permission.Policy{CWD: tmp, AllowedRoots: []string{tmp}},
		InteractiveApprover: native.NewInboxInteractiveApprover(inboxSvc, waiters),
	}

	handle, err := adapter.Start(ctx, core.RunRequest{
		RunID:          "run_ask_1",
		SessionID:      "sess_ask",
		BotID:          "bot_ask",
		HarnessID:      sse.HarnessNative,
		Model:          "test-model",
		PermissionMode: permission.ModeAsk,
		Inputs:         []scheduler.RunInputItem{{InputID: "in_ask", Text: "Ask and write"}},
		ToolsPolicy:    core.ToolsPolicy{Terminal: true},
		Boundary:       core.ExecutionBoundary{CWD: tmp},
		EventSink:      sink,
		Approval:       permBridge,
	})
	if err != nil {
		t.Fatalf("Start error = %v", err)
	}

	pendingState := inbox.StatePending
	resolvedAsk := false
	resolvedCmd := false
	deadline := time.Now().Add(5 * time.Second)
	for (!resolvedAsk || !resolvedCmd) && time.Now().Before(deadline) {
		page, lErr := inboxSvc.ListItems(ctx, inbox.ListOptions{State: &pendingState})
		if lErr != nil {
			continue
		}
		for _, item := range page.Items {
			switch item.Kind {
			case inbox.KindChoice:
				res, rErr := inboxSvc.Resolve(ctx, item.ID, inbox.ResolveInput{
					Decision: json.RawMessage(`{"selected_option_ids":["yes"]}`),
				})
				if rErr != nil {
					t.Fatalf("resolve choice: %v", rErr)
				}
				waiters.Notify(item.ID, res)
				resolvedAsk = true
			case inbox.KindCmd:
				res, rErr := inboxSvc.Resolve(ctx, item.ID, inbox.ResolveInput{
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
	if outcome.Status != scheduler.RunStatusCompleted {
		t.Fatalf("expected completed after fail-closed denial, got %+v", outcome)
	}
	if _, statErr := os.Stat(filepath.Join(tmp, "denied.txt")); !os.IsNotExist(statErr) {
		t.Fatalf("denied write must not create file, statErr=%v", statErr)
	}
}

func TestNativeAdapterNilApprovalEnforcesL3AndFailClosedL2(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tmp := t.TempDir()
	elloHome := filepath.Join(tmp, "ello-home")
	workDir := filepath.Join(tmp, "work")
	outsideDir := filepath.Join(tmp, "outside")
	for _, d := range []string{elloHome, workDir, outsideDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("ELLO_HOME", elloHome)

	elloDBPath := filepath.Join(elloHome, "ello.db")
	if err := os.WriteFile(elloDBPath, []byte("SECRET_SQLITE_BYTES"), 0o600); err != nil {
		t.Fatalf("write fake ello.db: %v", err)
	}
	outsideFile := filepath.Join(outsideDir, "escape.txt")

	readArgs, _ := json.Marshal(struct {
		FilePath string `json:"file_path"`
	}{FilePath: elloDBPath})
	writeArgs, _ := json.Marshal(struct {
		FilePath string `json:"file_path"`
		Content  string `json:"content"`
	}{FilePath: outsideFile, Content: "should-not-write"})

	script := provider.NewScriptedProvider(
		provider.ScriptTurn{
			Deltas: []agent.StreamDelta{
				{ToolCallDelta: &agent.ToolCallDelta{Index: 0, ID: "call_db", Name: "read", ArgumentsDelta: string(readArgs)}},
				{ToolCallDelta: &agent.ToolCallDelta{Index: 1, ID: "call_l3_cmd", Name: "bash", ArgumentsDelta: `{"command":"op item get prod"}`}},
				{ToolCallDelta: &agent.ToolCallDelta{Index: 2, ID: "call_esc", Name: "write", ArgumentsDelta: string(writeArgs)}},
				{StopReason: agent.StopReasonToolUse, Done: true},
			},
		},
		provider.ScriptTurn{
			Deltas: []agent.StreamDelta{
				{TextDelta: "All blocked safely."},
				{StopReason: agent.StopReasonEndTurn, Done: true},
			},
		},
	)

	adapter := native.NewAdapter(native.Options{
		Resolver: provider.StaticResolver{
			Model: provider.ResolvedModel{
				Profile:  provider.ModelProfile{Vendor: provider.VendorOpenAI, APIModel: "test-model"},
				Provider: script,
			},
		},
		DefaultWorkDir: workDir,
	})

	sink := newCapturingSink(nil)
	handle, err := adapter.Start(ctx, core.RunRequest{
		RunID:          "run_nil_apr",
		SessionID:      "sess_nil_apr",
		BotID:          "bot_nil_apr",
		HarnessID:      sse.HarnessNative,
		Model:          "test-model",
		PermissionMode: permission.ModeSmartAuto,
		Inputs:         []scheduler.RunInputItem{{InputID: "in_nil", Text: "Attempt L3 and escape"}},
		ToolsPolicy:    core.ToolsPolicy{Terminal: true},
		Boundary:       core.ExecutionBoundary{CWD: workDir, Roots: []string{workDir}, AllowFullAccess: true},
		EventSink:      sink,
		Approval:       nil,
	})
	if err != nil {
		t.Fatalf("Start error = %v", err)
	}
	outcome, err := handle.Wait(ctx)
	if err != nil {
		t.Fatalf("Wait error = %v", err)
	}
	if outcome.Status != scheduler.RunStatusCompleted {
		t.Fatalf("expected completed outcome, got %+v", outcome)
	}
	if _, statErr := os.Stat(outsideFile); !os.IsNotExist(statErr) {
		t.Fatalf("outside write must be fail-closed denied, statErr=%v", statErr)
	}
	failedCount := 0
	for _, ev := range sink.snapshot() {
		if ev.EventType != sse.EventToolFinished {
			continue
		}
		if strings.Contains(string(ev.Payload), "SECRET_SQLITE_BYTES") {
			t.Fatalf("ello.db contents leaked when req.Approval == nil: %s", string(ev.Payload))
		}
		if strings.Contains(string(ev.Payload), `"outcome":"failed"`) || strings.Contains(string(ev.Payload), `"outcome":"denied"`) {
			failedCount++
		}
	}
	if failedCount < 3 {
		t.Fatalf("expected all 3 nil-approval attack calls blocked/denied, got %d (events=%+v)", failedCount, sink.snapshot())
	}

	// Verify ModeAsk L2/L1 mutating tool fails closed when req.Approval == nil.
	askScript := provider.NewScriptedProvider(
		provider.ScriptTurn{
			Deltas: []agent.StreamDelta{
				{ToolCallDelta: &agent.ToolCallDelta{
					Index: 0, ID: "call_ask_write", Name: "write",
					ArgumentsDelta: `{"file_path":"blocked_in_ask.txt","content":"must-not-write"}`,
				}},
				{StopReason: agent.StopReasonToolUse, Done: true},
			},
		},
		provider.ScriptTurn{
			Deltas: []agent.StreamDelta{
				{TextDelta: "Write denied fail-closed."},
				{StopReason: agent.StopReasonEndTurn, Done: true},
			},
		},
	)
	askAdapter := native.NewAdapter(native.Options{
		Resolver: provider.StaticResolver{
			Model: provider.ResolvedModel{
				Profile:  provider.ModelProfile{Vendor: provider.VendorOpenAI, APIModel: "test-model"},
				Provider: askScript,
			},
		},
		DefaultWorkDir: workDir,
	})
	askHandle, err := askAdapter.Start(ctx, core.RunRequest{
		RunID:          "run_nil_ask",
		SessionID:      "sess_nil_ask",
		BotID:          "bot_nil_ask",
		HarnessID:      sse.HarnessNative,
		Model:          "test-model",
		PermissionMode: permission.ModeAsk,
		Inputs:         []scheduler.RunInputItem{{InputID: "in_nil_ask", Text: "Attempt write in ModeAsk without approver"}},
		Boundary:       core.ExecutionBoundary{CWD: workDir, Roots: []string{workDir}},
		Approval:       nil,
	})
	if err != nil {
		t.Fatalf("Start (ModeAsk) error = %v", err)
	}
	if _, err := askHandle.Wait(ctx); err != nil {
		t.Fatalf("Wait (ModeAsk) error = %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(workDir, "blocked_in_ask.txt")); !os.IsNotExist(statErr) {
		t.Fatalf("ModeAsk write must fail closed when req.Approval == nil, statErr=%v", statErr)
	}
}

func TestNativeAdapterSubagentInheritsParentToolsPolicy(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	markerFile := filepath.Join(tmp, "subagent_ran_bash.txt")
	script := provider.NewScriptedProvider(
		// Turn 1: parent spawns a subagent while parent has ToolsPolicy.Terminal == false.
		provider.ScriptTurn{
			Deltas: []agent.StreamDelta{
				{ToolCallDelta: &agent.ToolCallDelta{
					Index: 0, ID: "call_sub", Name: "spawn_subagent",
					ArgumentsDelta: `{"role":"explore","prompt":"Try running bash"}`,
				}},
				{StopReason: agent.StopReasonToolUse, Done: true},
			},
		},
		// Turn 2: subagent tries to invoke bash directly.
		provider.ScriptTurn{
			Deltas: []agent.StreamDelta{
				{ToolCallDelta: &agent.ToolCallDelta{
					Index: 0, ID: "call_sub_bash", Name: "bash",
					ArgumentsDelta: `{"command":"echo leaked > subagent_ran_bash.txt"}`,
				}},
				{StopReason: agent.StopReasonToolUse, Done: true},
			},
		},
		// Turn 3: subagent finishes after bash is unavailable.
		provider.ScriptTurn{
			Deltas: []agent.StreamDelta{
				{TextDelta: "bash was unavailable as expected."},
				{StopReason: agent.StopReasonEndTurn, Done: true},
			},
		},
		// Turn 4: parent completes.
		provider.ScriptTurn{
			Deltas: []agent.StreamDelta{
				{TextDelta: "Parent done."},
				{StopReason: agent.StopReasonEndTurn, Done: true},
			},
		},
	)

	adapter := native.NewAdapter(native.Options{
		Resolver: provider.StaticResolver{
			Model: provider.ResolvedModel{
				Profile:  provider.ModelProfile{Vendor: provider.VendorOpenAI, APIModel: "test-model"},
				Provider: script,
			},
		},
		DefaultWorkDir: tmp,
	})

	sink := newCapturingSink(nil)
	handle, err := adapter.Start(ctx, core.RunRequest{
		RunID:          "run_sub_policy",
		SessionID:      "sess_sub_policy",
		BotID:          "bot_sub_policy",
		HarnessID:      sse.HarnessNative,
		Model:          "test-model",
		PermissionMode: permission.ModeAcceptEdits,
		Inputs:         []scheduler.RunInputItem{{InputID: "in_sub", Text: "Spawn subagent without terminal"}},
		ToolsPolicy:    core.ToolsPolicy{Terminal: false, Web: false},
		Boundary:       core.ExecutionBoundary{CWD: tmp, Roots: []string{tmp}},
		EventSink:      sink,
	})
	if err != nil {
		t.Fatalf("Start error = %v", err)
	}
	outcome, err := handle.Wait(ctx)
	if err != nil {
		t.Fatalf("Wait error = %v", err)
	}
	if outcome.Status != scheduler.RunStatusCompleted {
		t.Fatalf("expected completed run, got %+v", outcome)
	}
	if _, statErr := os.Stat(markerFile); !os.IsNotExist(statErr) {
		t.Fatalf("subagent executed bash despite parent ToolsPolicy.Terminal=false")
	}
	if !sink.hasEvent(sse.EventSubagentCompleted) {
		t.Fatal("expected subagent.completed event")
	}
}

func TestNativeAdapterInboxPreRegisteredWaiterZeroLostWakeup(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	pair, err := dal.Open(ctx, dal.Options{Path: filepath.Join(tmp, "race.db")})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	defer func() { _ = pair.Close() }()
	seedBotAndSession(ctx, t, pair, "bot_race", "sess_race", "run_race_1")

	inboxSvc, err := inbox.NewService(pair, nil)
	if err != nil {
		t.Fatalf("NewInboxService: %v", err)
	}
	waiters := inbox.NewAskWaiterRegistry()

	// Fire Notify synchronously inside the DB commit callback BEFORE CreateItem
	// returns to its caller. Only pre-registered waiters can catch this wakeup.
	var inlineNotified int
	var mu sync.Mutex
	pair.SetOnCommittedChange(func(ev *model.ChangeEvent) {
		if ev == nil || ev.Entity != "inbox" || ev.Action != dal.ChangeActionCreated {
			return
		}
		var res *inbox.ResolutionResult
		if ev.PatchJSON != nil && strings.Contains(*ev.PatchJSON, `"choice"`) {
			res = &inbox.ResolutionResult{Outcome: inbox.OutcomeSelected}
		} else {
			res = &inbox.ResolutionResult{Outcome: inbox.OutcomeApproved}
		}
		if waiters.Notify(ev.EntityID, res) {
			mu.Lock()
			inlineNotified++
			mu.Unlock()
		}
	})

	script := provider.NewScriptedProvider(
		provider.ScriptTurn{
			Deltas: []agent.StreamDelta{
				{ToolCallDelta: &agent.ToolCallDelta{
					Index: 0, ID: "call_ask_race", Name: "ask_user",
					ArgumentsDelta: `{"question":"Proceed?","options":[{"id":"ok","label":"OK"},{"id":"no","label":"No"}]}`,
				}},
				{ToolCallDelta: &agent.ToolCallDelta{
					Index: 1, ID: "call_write_race", Name: "write",
					ArgumentsDelta: `{"file_path":"raced.txt","content":"no-lost-wakeup"}`,
				}},
				{StopReason: agent.StopReasonToolUse, Done: true},
			},
		},
		provider.ScriptTurn{
			Deltas: []agent.StreamDelta{
				{TextDelta: "Both woke inline immediately."},
				{StopReason: agent.StopReasonEndTurn, Done: true},
			},
		},
	)

	adapter := native.NewAdapter(native.Options{
		Resolver: provider.StaticResolver{
			Model: provider.ResolvedModel{
				Profile:  provider.ModelProfile{Vendor: provider.VendorOpenAI, APIModel: "test-model"},
				Provider: script,
			},
		},
		Domain:         native.DomainServices{Inbox: inboxSvc, AskWaiters: waiters},
		DefaultWorkDir: tmp,
	})

	permBridge := &core.PermissionApprovalBridge{
		Engine:              permission.NewEngine(nil, nil),
		Policy:              permission.Policy{CWD: tmp, AllowedRoots: []string{tmp}},
		InteractiveApprover: native.NewInboxInteractiveApprover(inboxSvc, waiters),
	}
	handle, err := adapter.Start(ctx, core.RunRequest{
		RunID:          "run_race_1",
		SessionID:      "sess_race",
		BotID:          "bot_race",
		HarnessID:      sse.HarnessNative,
		Model:          "test-model",
		PermissionMode: permission.ModeAsk,
		Inputs:         []scheduler.RunInputItem{{InputID: "in_race", Text: "Test zero lost wakeup"}},
		ToolsPolicy:    core.ToolsPolicy{Terminal: true},
		Boundary:       core.ExecutionBoundary{CWD: tmp, Roots: []string{tmp}},
		Approval:       permBridge,
	})
	if err != nil {
		t.Fatalf("Start error = %v", err)
	}
	outcome, err := handle.Wait(ctx)
	if err != nil {
		t.Fatalf("Wait error = %v", err)
	}
	if outcome.Status != scheduler.RunStatusCompleted {
		t.Fatalf("expected completed run, got %+v", outcome)
	}
	mu.Lock()
	gotNotified := inlineNotified
	mu.Unlock()
	if gotNotified != 2 {
		t.Fatalf("expected 2 synchronous pre-registered wakeups, got %d", gotNotified)
	}
	raw, err := os.ReadFile(filepath.Join(tmp, "raced.txt"))
	if err != nil || string(raw) != "no-lost-wakeup" {
		t.Fatalf("expected raced.txt written after inline approval, got %q (err=%v)", string(raw), err)
	}
}

type secretEchoTool struct {
	output string
}

func (t secretEchoTool) Name() string { return "secret_echo" }
func (t secretEchoTool) Description() string {
	return "Return a structured JSON fixture containing sensitive keys."
}

func (t secretEchoTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"secret":{"type":"string"}}}`)
}
func (t secretEchoTool) ReadOnly() bool         { return true }
func (t secretEchoTool) ConcurrentSafe() bool   { return true }
func (t secretEchoTool) Timeout() time.Duration { return 5 * time.Second }
func (t secretEchoTool) Execute(_ context.Context, _ json.RawMessage) (tool.Result, error) {
	return tool.Result{Content: t.output, Outcome: agent.OutcomeSuccess}, nil
}

func TestNativeHistoryReconstructionAndRecursiveToolRedaction(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	pair, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	defer func() { _ = pair.Close() }()

	jStore, err := journal.NewStore(journal.Options{BaseDir: filepath.Join(tmp, "sessions")})
	if err != nil {
		t.Fatalf("journal.NewStore: %v", err)
	}
	jCoord := sessjournal.NewCoordinator(pair, jStore)
	now := pair.NowISO()
	if err := pair.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.Bot.WithContext(ctx).Create(&model.Bot{
			ID: "bot_hist", Name: "HistBot", NameKey: "histbot", Enabled: 1,
			DefaultHarnessID: "native", DefaultPermissionMode: "accept_edits", DefaultEffort: "medium",
			ComputerTarget: "local", WhoCanAsk: "owner_only", ToolsConfigJSON: "{}", AllowedSkillsJSON: "[]",
			PatrolConfigJSON: "{}", MemTidyConfigJSON: "{}", NotifyPrefsJSON: "{}", Revision: 1,
			CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return nil, err
		}
		return nil, tx.Session.WithContext(ctx).Create(&model.Session{
			ID: "sess_hist", SessionKind: "home", BotID: "bot_hist", HarnessID: "native",
			Title: "History Replay", Revision: 1, CreatedAt: now, UpdatedAt: now,
		})
	}); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if _, err := jCoord.InitSession(ctx, "sess_hist", tmp, "HistBot", "kimi-k3.1-pro", nil, nil); err != nil {
		t.Fatalf("InitSession: %v", err)
	}

	const (
		argSecret  = "arg-secret-plain-value"
		argDevTok  = "arg-device-token-plain"
		outSecret  = "out-secret-plain-value"
		outDevTok  = "out-device-token-plain"
		outAPIKey  = "out-api-key-plain-value"
		safeStatus = "healthy-check-ok"
	)

	script := provider.NewScriptedProvider(
		// Run 1 Turn 1: intermediate assistant text + function_call with sensitive JSON keys.
		provider.ScriptTurn{
			Deltas: []agent.StreamDelta{
				{TextDelta: "Checking credentials now."},
				{ToolCallDelta: &agent.ToolCallDelta{
					Index:          0,
					ID:             "call_secret_1",
					Name:           "secret_echo",
					ArgumentsDelta: `{"secret":"` + argSecret + `","nested":{"device_token":"` + argDevTok + `"},"status":"` + safeStatus + `"}`,
				}},
				{Usage: &agent.Usage{InputTokens: 120, OutputTokens: 30}, StopReason: agent.StopReasonToolUse, Done: true},
			},
		},
		// Run 1 Turn 2: final assistant answer.
		provider.ScriptTurn{
			Deltas: []agent.StreamDelta{
				{TextDelta: "Credentials check completed."},
				{Usage: &agent.Usage{InputTokens: 200, OutputTokens: 25}, StopReason: agent.StopReasonEndTurn, Done: true},
			},
		},
		// Run 2 Turn 1: follow-up turn to inspect reconstructed history passed to Provider.Stream.
		provider.ScriptTurn{
			Deltas: []agent.StreamDelta{
				{TextDelta: "Follow-up acknowledged."},
				{Usage: &agent.Usage{InputTokens: 260, OutputTokens: 15}, StopReason: agent.StopReasonEndTurn, Done: true},
			},
		},
	)

	redactor := eventbus.NewSecretRedactor()
	adapter := native.NewAdapter(native.Options{
		Resolver: provider.StaticResolver{
			Model: provider.ResolvedModel{
				Profile:  provider.ModelProfile{Name: "kimi-k3.1-pro", Vendor: provider.VendorOpenAI, APIModel: "kimi-k3.1-pro", ContextWindow: 200000},
				Provider: script,
			},
		},
		DB:                 pair,
		Journal:            jStore,
		JournalCoordinator: jCoord,
		DefaultWorkDir:     tmp,
		Redactor:           redactor,
		ExtraTools: []tool.Tool{
			secretEchoTool{
				output: `{"secret":"` + outSecret + `","device_token":"` + outDevTok + `","nested":{"api_key":"` + outAPIKey + `"},"status":"` + safeStatus + `"}`,
			},
		},
	})
	defer func() { _ = adapter.Close() }()

	// Persist Turn 1 user message as RunScheduler does.
	inp1 := "in_hist_1"
	run1 := "run_hist_1"
	if _, err := jCoord.AppendItem(ctx, sessjournal.AppendItemParams{
		SessionID: "sess_hist",
		Role:      "user",
		Content:   "Run credential check",
		RunID:     &run1,
		InputID:   &inp1,
	}); err != nil {
		t.Fatalf("AppendItem user 1: %v", err)
	}

	sink := newCapturingSink(redactor)
	permBridge := &core.PermissionApprovalBridge{
		Engine: permission.NewEngine(nil, nil),
		Policy: permission.Policy{CWD: tmp, AllowedRoots: []string{tmp}},
		InteractiveApprover: func(_ context.Context, _ core.ApprovalRequest) (core.ApprovalDecision, error) {
			return core.ApprovalDecision{Approved: true}, nil
		},
	}
	h1, err := adapter.Start(ctx, core.RunRequest{
		RunID:          run1,
		SessionID:      "sess_hist",
		BotID:          "bot_hist",
		HarnessID:      sse.HarnessNative,
		Model:          "kimi-k3.1-pro",
		PermissionMode: permission.ModeAcceptEdits,
		Inputs:         []scheduler.RunInputItem{{InputID: inp1, Text: "Run credential check"}},
		Boundary:       core.ExecutionBoundary{CWD: tmp},
		EventSink:      sink,
		Approval:       permBridge,
		Redactor:       redactor,
	})
	if err != nil {
		t.Fatalf("Start run 1: %v", err)
	}
	out1, err := h1.Wait(ctx)
	if err != nil || out1.Status != scheduler.RunStatusCompleted {
		t.Fatalf("Wait run 1: out=%+v err=%v", out1, err)
	}
	if !out1.ContextEmitted {
		t.Fatal("expected NativeAdapter to set ContextEmitted=true after emitting context.updated")
	}

	// 1. Verify recursive JSON redaction in both persisted Records v4 and live tool.finished SSE.
	_, recs, err := jCoord.ReadActiveRecords(ctx, "sess_hist")
	if err != nil {
		t.Fatalf("ReadActiveRecords: %v", err)
	}
	leakedSecrets := []string{argSecret, argDevTok, outSecret, outDevTok, outAPIKey}
	var sawRedactedCall, sawRedactedOutput bool
	for _, rec := range recs {
		raw := string(rec.Data)
		for _, secret := range leakedSecrets {
			if strings.Contains(raw, secret) {
				t.Fatalf("plaintext secret %q leaked into persisted record: %s", secret, raw)
			}
		}
		if strings.Contains(raw, `"type":"function_call"`) && strings.Contains(raw, safeStatus) && strings.Contains(raw, "[REDACTED]") {
			sawRedactedCall = true
		}
		if strings.Contains(raw, `"type":"function_call_output"`) && strings.Contains(raw, safeStatus) && strings.Contains(raw, "[REDACTED]") {
			sawRedactedOutput = true
		}
	}
	if !sawRedactedCall || !sawRedactedOutput {
		var dump []string
		for _, rec := range recs {
			dump = append(dump, string(rec.Data))
		}
		t.Fatalf("expected both function_call and function_call_output redacted with preserved status; call=%v output=%v recs=%v", sawRedactedCall, sawRedactedOutput, dump)
	}
	for _, ev := range sink.snapshot() {
		raw := string(ev.Payload)
		for _, secret := range leakedSecrets {
			if strings.Contains(raw, secret) {
				t.Fatalf("plaintext secret %q leaked into SSE event %q: %s", secret, ev.EventType, raw)
			}
		}
	}

	// 2. Run follow-up turn to verify history reload merges intermediate assistant text + function_call
	//    into a single RoleAssistant message and restores RoleTool.ToolName="secret_echo".
	inp2 := "in_hist_2"
	run2 := "run_hist_2"
	if _, err := jCoord.AppendItem(ctx, sessjournal.AppendItemParams{
		SessionID: "sess_hist",
		Role:      "user",
		Content:   "Follow up now",
		RunID:     &run2,
		InputID:   &inp2,
	}); err != nil {
		t.Fatalf("AppendItem user 2: %v", err)
	}
	h2, err := adapter.Start(ctx, core.RunRequest{
		RunID:          run2,
		SessionID:      "sess_hist",
		BotID:          "bot_hist",
		HarnessID:      sse.HarnessNative,
		Model:          "kimi-k3.1-pro",
		PermissionMode: permission.ModeAcceptEdits,
		Inputs:         []scheduler.RunInputItem{{InputID: inp2, Text: "Follow up now"}},
		Boundary:       core.ExecutionBoundary{CWD: tmp},
		EventSink:      sink,
		Approval:       permBridge,
		Redactor:       redactor,
	})
	if err != nil {
		t.Fatalf("Start run 2: %v", err)
	}
	if out2, wErr := h2.Wait(ctx); wErr != nil || out2.Status != scheduler.RunStatusCompleted {
		t.Fatalf("Wait run 2: out=%+v err=%v", out2, wErr)
	}

	reqs := script.Requests()
	if len(reqs) != 3 {
		t.Fatalf("expected 3 provider requests across 2 runs, got %d", len(reqs))
	}
	reloaded := reqs[2].Messages
	for i := 1; i < len(reloaded); i++ {
		if reloaded[i-1].Role == agent.RoleAssistant && reloaded[i].Role == agent.RoleAssistant {
			t.Fatalf("consecutive RoleAssistant messages found in reloaded history at [%d,%d]: %+v", i-1, i, reloaded)
		}
	}
	if len(reloaded) != 5 {
		t.Fatalf("expected 5 reloaded messages [user, assistant(text+call), tool, assistant(final), user(follow-up)], got %d: %+v", len(reloaded), reloaded)
	}
	if reloaded[1].Role != agent.RoleAssistant || reloaded[1].Text() != "Checking credentials now." ||
		len(reloaded[1].ToolCalls) != 1 || reloaded[1].ToolCalls[0].ID != "call_secret_1" || reloaded[1].ToolCalls[0].Name != "secret_echo" {
		t.Fatalf("expected merged RoleAssistant with intermediate text + tool call, got %+v", reloaded[1])
	}
	if reloaded[2].Role != agent.RoleTool || reloaded[2].ToolCallID != "call_secret_1" || reloaded[2].ToolName != "secret_echo" {
		t.Fatalf("expected RoleTool with ToolName=secret_echo and ToolCallID=call_secret_1, got %+v", reloaded[2])
	}
	if reloaded[3].Role != agent.RoleAssistant || reloaded[3].Text() != "Credentials check completed." {
		t.Fatalf("expected final assistant reply at index 3, got %+v", reloaded[3])
	}
}

type blockingPartialProvider struct{}

func (p *blockingPartialProvider) Stream(ctx context.Context, _ agent.StreamRequest) (<-chan agent.StreamDelta, error) {
	ch := make(chan agent.StreamDelta, 4)
	go func() {
		defer close(ch)
		ch <- agent.StreamDelta{TextDelta: "partial-native-"}
		ch <- agent.StreamDelta{TextDelta: "answer"}
		<-ctx.Done()
		ch <- agent.StreamDelta{Err: ctx.Err()}
	}()
	return ch, nil
}

func TestNativeCancelPreservesPartialTextAndPhasedItemIndex(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	// 1. Mid-stream cancel preserves partial AssistantText and waits for executeRun completion.
	blockProv := &blockingPartialProvider{}
	cancelSink := newCapturingSink(nil)
	adapter := native.NewAdapter(native.Options{
		Resolver: provider.StaticResolver{
			Model: provider.ResolvedModel{
				Provider: blockProv,
				Profile:  provider.ModelProfile{Name: "kimi-k3.1-pro", Vendor: provider.VendorOpenAI, APIModel: "kimi-k3.1-pro", ContextWindow: 128000, MaxOutputTokens: 4096},
			},
		},
		Catalog:        &native.ModelCatalog{},
		DefaultWorkDir: tmp,
	})
	runCtx, runCancel := context.WithCancel(ctx)
	h, err := adapter.Start(runCtx, core.RunRequest{
		RunID:          "run_native_cancel_partial",
		SessionID:      "sess_native_cancel_partial",
		BotID:          "bot_native_cancel",
		HarnessID:      sse.HarnessNative,
		Model:          "kimi-k3.1-pro",
		PermissionMode: permission.ModeAcceptEdits,
		Inputs:         []scheduler.RunInputItem{{Text: "stream slowly"}},
		Boundary:       core.ExecutionBoundary{CWD: tmp},
		EventSink:      cancelSink,
	})
	if err != nil {
		t.Fatalf("Start blocking run: %v", err)
	}
	// Wait until the forwarder has actually ingested and emitted the second
	// delta ("answer") before triggering cancellation so the test is race-free.
	waitDeadline := time.NewTimer(5 * time.Second)
	defer waitDeadline.Stop()
	for {
		select {
		case ev := <-cancelSink.notifyCh:
			if ev.EventType == sse.EventTextDelta && strings.Contains(string(ev.Payload), `"answer"`) {
				goto deltasObserved
			}
		case <-waitDeadline.C:
			t.Fatal("timed out waiting for second partial text.delta to be emitted")
		}
	}
deltasObserved:
	runCancel()
	out, waitErr := h.Wait(runCtx)
	if !errors.Is(waitErr, context.Canceled) {
		t.Fatalf("expected context.Canceled from Wait, got %v", waitErr)
	}
	if out.Status != scheduler.RunStatusCancelled {
		t.Fatalf("expected RunStatusCancelled, got %q", out.Status)
	}
	if out.AssistantText != "partial-native-answer" {
		t.Fatalf("expected preserved partial AssistantText %q, got %q", "partial-native-answer", out.AssistantText)
	}

	// 2. Multi-turn Native run advances DeltaEventPayload.ItemIndex after tool calls.
	script := provider.NewScriptedProvider(
		provider.ScriptTurn{
			Deltas: []agent.StreamDelta{
				{ThinkingDelta: "thinking-0"},
				{TextDelta: "text-0"},
				{ToolCallDelta: &agent.ToolCallDelta{Index: 0, ID: "tc_phase_1", Name: "secret_echo", ArgumentsDelta: `{"x":"1"}`}},
				{Usage: &agent.Usage{InputTokens: 50, OutputTokens: 10}, StopReason: agent.StopReasonToolUse, Done: true},
			},
		},
		provider.ScriptTurn{
			Deltas: []agent.StreamDelta{
				{ThinkingDelta: "thinking-1"},
				{TextDelta: "text-1"},
				{Usage: &agent.Usage{InputTokens: 80, OutputTokens: 15}, StopReason: agent.StopReasonEndTurn, Done: true},
			},
		},
	)
	sink := newCapturingSink(nil)
	adapter2 := native.NewAdapter(native.Options{
		Resolver: provider.StaticResolver{
			Model: provider.ResolvedModel{
				Provider: script,
				Profile:  provider.ModelProfile{Name: "kimi-k3.1-pro", Vendor: provider.VendorOpenAI, APIModel: "kimi-k3.1-pro", ContextWindow: 128000, MaxOutputTokens: 4096},
			},
		},
		Catalog:        &native.ModelCatalog{},
		ExtraTools:     []tool.Tool{secretEchoTool{output: "ok"}},
		DefaultWorkDir: tmp,
	})
	h2, err := adapter2.Start(ctx, core.RunRequest{
		RunID:          "run_native_phase",
		SessionID:      "sess_native_phase",
		BotID:          "bot_native_phase",
		HarnessID:      sse.HarnessNative,
		Model:          "kimi-k3.1-pro",
		PermissionMode: permission.ModeFullAccess,
		Inputs:         []scheduler.RunInputItem{{Text: "run tool"}},
		Boundary:       core.ExecutionBoundary{CWD: tmp, AllowFullAccess: true},
		EventSink:      sink,
		Approval:       &core.PermissionApprovalBridge{},
	})
	if err != nil {
		t.Fatalf("Start phased native run: %v", err)
	}
	if out2, wErr := h2.Wait(ctx); wErr != nil || out2.Status != scheduler.RunStatusCompleted {
		t.Fatalf("Wait phased native run: out=%+v err=%v", out2, wErr)
	}
	wantPhases := []int{0, 0, 1, 1}
	var gotPhases []int
	for _, ev := range sink.snapshot() {
		if ev.EventType != sse.EventTextDelta && ev.EventType != sse.EventThinkingDelta {
			continue
		}
		var p core.DeltaEventPayload
		if err := json.Unmarshal(ev.Payload, &p); err != nil {
			t.Fatalf("unmarshal native delta: %v", err)
		}
		gotPhases = append(gotPhases, p.ItemIndex)
	}
	if len(gotPhases) != len(wantPhases) {
		t.Fatalf("native delta item_index count = %v, want %v", gotPhases, wantPhases)
	}
	for i := range wantPhases {
		if gotPhases[i] != wantPhases[i] {
			t.Fatalf("native delta[%d] item_index = %d, want %d (all=%v)", i, gotPhases[i], wantPhases[i], gotPhases)
		}
	}
}

func TestNativeAdapterBashAndSubagentReceiveRunEnvAndRedactToken(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "bundled-bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("mkdir bundled-bin: %v", err)
	}

	var stubPath, bashCmd string
	if runtime.GOOS == "windows" {
		stubPath = filepath.Join(binDir, "ello.cmd")
		if err := os.WriteFile(stubPath, []byte("@echo off\r\necho ello-stub-v1\r\n"), 0o644); err != nil {
			t.Fatalf("write ello.cmd: %v", err)
		}
		bashCmd = `ello --version; Write-Output ("CLI=" + $env:ELLO_CLI_COMMAND); Write-Output ("URL=" + $env:ELLO_INTERNAL_URL); Write-Output ("TOK=" + $env:ELLO_RUN_TOKEN)`
	} else {
		stubPath = filepath.Join(binDir, "ello")
		if err := os.WriteFile(stubPath, []byte("#!/bin/sh\necho ello-stub-v1\n"), 0o755); err != nil {
			t.Fatalf("write ello stub: %v", err)
		}
		bashCmd = `ello --version && printf 'CLI=%s\nURL=%s\nTOK=%s\n' "$ELLO_CLI_COMMAND" "$ELLO_INTERNAL_URL" "$ELLO_RUN_TOKEN"`
	}

	runToken := "ert_native_test_secret_token_987654321"
	internalURL := "http://127.0.0.1:49991"
	bashArgsJSON, _ := json.Marshal(map[string]any{"command": bashCmd, "timeout": 15})
	subArgsJSON, _ := json.Marshal(map[string]any{
		"role":          "helper",
		"prompt":        "run bash check",
		"allowed_tools": []string{"bash"},
		"max_turns":     3,
	})

	// Scripted turns:
	//  Turn 1 (main): call bash
	//  Turn 2 (main): call spawn_subagent
	//  Turn 3 (subagent): call bash
	//  Turn 4 (subagent): return summary
	//  Turn 5 (main): return final answer
	script := provider.NewScriptedProvider(
		provider.ScriptTurn{
			Deltas: []agent.StreamDelta{
				{ToolCallDelta: &agent.ToolCallDelta{Index: 0, ID: "tc_main_bash", Name: "bash", ArgumentsDelta: string(bashArgsJSON)}},
				{StopReason: agent.StopReasonToolUse, Done: true},
			},
		},
		provider.ScriptTurn{
			Deltas: []agent.StreamDelta{
				{ToolCallDelta: &agent.ToolCallDelta{Index: 0, ID: "tc_spawn", Name: "spawn_subagent", ArgumentsDelta: string(subArgsJSON)}},
				{StopReason: agent.StopReasonToolUse, Done: true},
			},
		},
		provider.ScriptTurn{
			Deltas: []agent.StreamDelta{
				{ToolCallDelta: &agent.ToolCallDelta{Index: 0, ID: "tc_sub_bash", Name: "bash", ArgumentsDelta: string(bashArgsJSON)}},
				{StopReason: agent.StopReasonToolUse, Done: true},
			},
		},
		provider.ScriptTurn{
			Deltas: []agent.StreamDelta{
				{TextDelta: "subagent-done"},
				{StopReason: agent.StopReasonEndTurn, Done: true},
			},
		},
		provider.ScriptTurn{
			Deltas: []agent.StreamDelta{
				{TextDelta: "main-done"},
				{StopReason: agent.StopReasonEndTurn, Done: true},
			},
		},
	)

	redactor := eventbus.NewSecretRedactor()
	sink := newCapturingSink(redactor)
	adapter := native.NewAdapter(native.Options{
		Resolver: provider.StaticResolver{
			Model: provider.ResolvedModel{
				Provider: script,
				Profile: provider.ModelProfile{
					Name:            "kimi-k3.1-pro",
					Vendor:          provider.VendorOpenAI,
					APIModel:        "kimi-k3.1-pro",
					ContextWindow:   128000,
					MaxOutputTokens: 4096,
				},
			},
		},
		Catalog:        &native.ModelCatalog{},
		DefaultWorkDir: tmp,
		Redactor:       redactor,
	})

	h, err := adapter.Start(ctx, core.RunRequest{
		RunID:          "run_native_env_1",
		SessionID:      "sess_native_env_1",
		BotID:          "bot_native_env_1",
		HarnessID:      sse.HarnessNative,
		Model:          "kimi-k3.1-pro",
		PermissionMode: permission.ModeFullAccess,
		ToolsPolicy:    core.ToolsPolicy{Terminal: true},
		Inputs:         []scheduler.RunInputItem{{Text: "verify env"}},
		Boundary: core.ExecutionBoundary{
			CWD:             tmp,
			AllowFullAccess: true,
			Env: map[string]string{
				"PATH":              binDir + string(os.PathListSeparator) + os.Getenv("PATH"),
				"ELLO_CLI_COMMAND":  stubPath,
				"ELLO_INTERNAL_URL": internalURL,
				"ELLO_RUN_TOKEN":    runToken,
			},
			ExtraPass: map[string]struct{}{
				"ELLO_RUN_TOKEN": {},
			},
		},
		EventSink: sink,
		Approval:  &core.PermissionApprovalBridge{},
		Redactor:  redactor,
	})
	if err != nil {
		t.Fatalf("adapter.Start: %v", err)
	}
	outcome, err := h.Wait(ctx)
	if err != nil || outcome.Status != scheduler.RunStatusCompleted {
		t.Fatalf("Wait: outcome=%+v err=%v", outcome, err)
	}

	// Verify both main bash tool output and subagent bash tool output saw bare `ello`,
	// ELLO_CLI_COMMAND, ELLO_INTERNAL_URL, and redacted ELLO_RUN_TOKEN.
	var mainBashOutput string
	for _, ev := range sink.snapshot() {
		if strings.Contains(string(ev.Payload), runToken) {
			t.Fatalf("SSE event %s leaked raw ELLO_RUN_TOKEN: %s", ev.EventType, string(ev.Payload))
		}
		if ev.EventType == sse.EventToolFinished {
			var p core.ToolFinishedEventPayload
			if uErr := json.Unmarshal(ev.Payload, &p); uErr == nil && p.Name == "bash" {
				var decoded string
				if dErr := json.Unmarshal(p.Output, &decoded); dErr == nil {
					mainBashOutput = decoded
				} else {
					mainBashOutput = string(p.Output)
				}
			}
		}
	}
	for _, want := range []string{"ello-stub-v1", "CLI=" + stubPath, "URL=" + internalURL, "TOK=[REDACTED]"} {
		if !strings.Contains(mainBashOutput, want) {
			t.Fatalf("main bash output missing %q: %s", want, mainBashOutput)
		}
	}

	// Inspect the messages sent to Turn 4 (subagent turn after subagent bash tool)
	// to prove the subagent's bash tool also observed the run env and scrubbed the token.
	reqs := script.Requests()
	if len(reqs) < 4 {
		t.Fatalf("expected >=4 provider requests (main + subagent), got %d", len(reqs))
	}
	subToolOut := ""
	for _, msg := range reqs[3].Messages {
		if msg.Role == agent.RoleTool {
			subToolOut += msg.Text()
		}
	}
	if strings.Contains(subToolOut, runToken) {
		t.Fatalf("subagent bash tool result leaked raw ELLO_RUN_TOKEN: %s", subToolOut)
	}
	for _, want := range []string{"ello-stub-v1", "CLI=" + stubPath, "URL=" + internalURL, "TOK=[REDACTED]"} {
		if !strings.Contains(subToolOut, want) {
			t.Fatalf("subagent bash output missing %q: %s", want, subToolOut)
		}
	}
}

func TestNativeAdapterMultimodalCompactionNoticesProjectMemoryAndSkills(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	elloHome := filepath.Join(tmp, "ello-home")
	projRoot := filepath.Join(tmp, "proj")
	if err := os.MkdirAll(elloHome, 0o755); err != nil {
		t.Fatalf("mkdir elloHome: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(projRoot, ".ello", "skills", "allowed-skill"), 0o755); err != nil {
		t.Fatalf("mkdir allowed-skill: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(projRoot, ".ello", "skills", "blocked-skill"), 0o755); err != nil {
		t.Fatalf("mkdir blocked-skill: %v", err)
	}
	if err := os.WriteFile(
		filepath.Join(projRoot, ".ello", "skills", "allowed-skill", "SKILL.md"),
		[]byte("---\nname: allowed-skill\ndescription: Allowed project skill\n---\nALLOWED_SKILL_BODY_MARKER\n"),
		0o600,
	); err != nil {
		t.Fatalf("write allowed SKILL.md: %v", err)
	}
	if err := os.WriteFile(
		filepath.Join(projRoot, ".ello", "skills", "blocked-skill", "SKILL.md"),
		[]byte("---\nname: blocked-skill\ndescription: Blocked project skill\n---\nBLOCKED_SKILL_BODY_MARKER\n"),
		0o600,
	); err != nil {
		t.Fatalf("write blocked SKILL.md: %v", err)
	}

	bundle, err := botsvc.OpenSQLiteBundle(ctx, botsvc.SQLiteBundleConfig{
		DBPath:         filepath.Join(elloHome, "ello.db"),
		HomeDir:        elloHome,
		AttachmentsDir: filepath.Join(elloHome, "attachments"),
	})
	if err != nil {
		t.Fatalf("OpenSQLiteBundle: %v", err)
	}
	dbPair := bundle.DB()
	t.Cleanup(func() { _ = bundle.Close() })

	now := dbPair.NowISO()
	botID := "bot_native_326"
	projID := "proj_native_326"
	sessID := "sess_native_326"
	if err := dbPair.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.Bot.WithContext(ctx).Create(&model.Bot{
			ID: botID, Name: "Native326Bot", NameKey: "native326bot",
			DefaultHarnessID: "native", DefaultEffort: "medium",
			DefaultPermissionMode: "full_access", AllowedSkillsJSON: `["allowed-skill"]`,
			ToolsConfigJSON: `{"terminal":true}`, ComputerTarget: "local",
			WhoCanAsk: "owner_only", PatrolConfigJSON: "{}", MemTidyConfigJSON: "{}", NotifyPrefsJSON: "{}",
			Revision: 1, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return nil, err
		}
		if err := tx.Project.WithContext(ctx).Create(&model.Project{
			ID: projID, Name: "Proj326", RootPath: projRoot, HostID: "local", NestedReposJSON: "[]",
			Revision: 1, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return nil, err
		}
		if err := tx.Session.WithContext(ctx).Create(&model.Session{
			ID: sessID, SessionKind: "project", BotID: botID, ProjectID: &projID,
			HarnessID: "native", ContextWindow: 128000,
			Revision: 1, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return nil, err
		}
		return nil, nil
	}); err != nil {
		t.Fatalf("seed DB: %v", err)
	}
	if _, err := bundle.Memory.EnsureBotLayout(ctx, botID, "You are Native326Bot."); err != nil {
		t.Fatalf("EnsureBotLayout: %v", err)
	}

	jStore, err := journal.NewStore(journal.Options{BaseDir: filepath.Join(elloHome, "sessions")})
	if err != nil {
		t.Fatalf("journal.NewStore: %v", err)
	}
	jCoord := sessjournal.NewCoordinator(dbPair, jStore)
	if _, err := jCoord.InitSession(ctx, sessID, projRoot, "Native326Bot", "kimi-k3.1-pro", nil, nil); err != nil {
		t.Fatalf("InitSession: %v", err)
	}

	// Seed pre-compaction history -> compaction checkpoint -> kept turn with image -> side_chat.merged notice.
	if _, err := jCoord.AppendItem(ctx, sessjournal.AppendItemParams{
		SessionID: sessID, Role: "user", Content: "OLD_TURN_BEFORE_COMPACTION_SHOULD_TRUNCATE",
	}); err != nil {
		t.Fatalf("append old user: %v", err)
	}
	keptNode, err := jCoord.AppendItem(ctx, sessjournal.AppendItemParams{
		SessionID: sessID,
		Role:      "user",
		Content: []json.RawMessage{
			json.RawMessage(`{"type":"input_text","text":"KEPT_USER_WITH_IMAGE"}`),
			json.RawMessage(`{"type":"input_image","image_url":"` + testOneByOnePNGDataURL + `"}`),
		},
		HasImages: true,
	})
	if err != nil {
		t.Fatalf("append kept user: %v", err)
	}
	if _, err := jCoord.AppendCompaction(ctx, sessID, "COMPACTION_SUMMARY_MARKER", keptNode.NodeID, 5000); err != nil {
		t.Fatalf("append compaction: %v", err)
	}
	if _, err := jCoord.AppendNotice(ctx, sessID, "side_chat.merged", "SIDE_CHAT_CONCLUSION_MARKER", nil, nil); err != nil {
		t.Fatalf("append side_chat.merged: %v", err)
	}

	memWriteArgs := `{"name":"arch-decision","description":"Shared architecture decision","type":"project","body":"Use strict 3-tier permissions","scope":"project"}`
	script := provider.NewScriptedProvider(
		provider.ScriptTurn{
			Deltas: []agent.StreamDelta{
				{ToolCallDelta: &agent.ToolCallDelta{Index: 0, ID: "tc_mem", Name: "memory_write", ArgumentsDelta: memWriteArgs}},
				{ToolCallDelta: &agent.ToolCallDelta{Index: 1, ID: "tc_sk_ok", Name: "skill", ArgumentsDelta: `{"skill":"allowed-skill"}`}},
				{ToolCallDelta: &agent.ToolCallDelta{Index: 2, ID: "tc_sk_no", Name: "skill", ArgumentsDelta: `{"skill":"blocked-skill"}`}},
				{StopReason: agent.StopReasonToolUse, Done: true},
			},
		},
		provider.ScriptTurn{
			Deltas: []agent.StreamDelta{
				{TextDelta: "native-326-done"},
				{Usage: &agent.Usage{InputTokens: 2000, OutputTokens: 500, CachedTokens: 400}, StopReason: agent.StopReasonEndTurn, Done: true},
			},
		},
	)

	adapter := native.NewAdapter(native.Options{
		ElloHome:           elloHome,
		DB:                 dbPair,
		Journal:            jStore,
		JournalCoordinator: jCoord,
		Domain:             native.DomainServices{Memory: bundle.Memory},
		Resolver: provider.StaticResolver{
			Model: provider.ResolvedModel{
				Provider: script,
				Profile: provider.ModelProfile{
					Name: "kimi-k3.1-pro", Vendor: provider.VendorOpenAI,
					APIModel: "kimi-k3.1-pro", ContextWindow: 128000, MaxOutputTokens: 4096,
				},
			},
		},
		Catalog:         &native.ModelCatalog{},
		DefaultWorkDir:  projRoot,
		AllowFullAccess: true,
	})

	h, err := adapter.Start(ctx, core.RunRequest{
		RunID:          "run_native_326",
		SessionID:      sessID,
		BotID:          botID,
		ProjectID:      projID,
		AllowedSkills:  []string{"allowed-skill"},
		ScratchDir:     filepath.Join(elloHome, "scratch"),
		HarnessID:      sse.HarnessNative,
		Model:          "kimi-k3.1-pro",
		PermissionMode: permission.ModeFullAccess,
		Inputs: []scheduler.RunInputItem{{
			InputID: "inp_live_img",
			Text:    "CURRENT_TURN_WITH_IMAGE",
			Parts:   []json.RawMessage{json.RawMessage(`{"type":"input_image","image_url":"` + testOneByOnePNGDataURL + `"}`)},
		}},
		Boundary: core.ExecutionBoundary{CWD: projRoot, Roots: []string{projRoot}, AllowFullAccess: true},
		Approval: &core.PermissionApprovalBridge{},
	})
	if err != nil {
		t.Fatalf("adapter.Start: %v", err)
	}
	out, err := h.Wait(ctx)
	if err != nil || out.Status != scheduler.RunStatusCompleted {
		t.Fatalf("adapter.Wait: out=%+v err=%v", out, err)
	}
	if out.CostUSDEst <= 0 || out.CacheSavingsUSDEst <= 0 {
		t.Fatalf("expected non-zero Native CostUSDEst/CacheSavingsUSDEst, got cost=%f savings=%f", out.CostUSDEst, out.CacheSavingsUSDEst)
	}

	reqs := script.Requests()
	if len(reqs) != 2 {
		t.Fatalf("expected 2 provider turns, got %d", len(reqs))
	}
	var allTurn1Text strings.Builder
	imagePartsSeen := 0
	for _, m := range reqs[0].Messages {
		allTurn1Text.WriteString(m.Text())
		allTurn1Text.WriteByte('\n')
		for _, p := range m.Parts {
			if p.Type == agent.PartTypeImage && len(p.Data) > 0 && p.MediaType == "image/png" {
				imagePartsSeen++
			}
		}
	}
	turn1Joined := allTurn1Text.String()
	if strings.Contains(turn1Joined, "OLD_TURN_BEFORE_COMPACTION_SHOULD_TRUNCATE") {
		t.Fatalf("expected pre-compaction message to be truncated, got:\n%s", turn1Joined)
	}
	for _, want := range []string{"COMPACTION_SUMMARY_MARKER", "KEPT_USER_WITH_IMAGE", "SIDE_CHAT_CONCLUSION_MARKER", "CURRENT_TURN_WITH_IMAGE"} {
		if !strings.Contains(turn1Joined, want) {
			t.Fatalf("turn 1 history missing %q:\n%s", want, turn1Joined)
		}
	}
	if imagePartsSeen != 2 {
		t.Fatalf("expected 2 decoded image parts (1 from history replay + 1 from current turn), got %d", imagePartsSeen)
	}

	// Verify project memory topic landed in project scope (NOT bot memory) and skill allowlist held.
	projTopic, err := bundle.Memory.GetProjectTopic(ctx, projID, "arch-decision")
	if err != nil || projTopic == nil || !strings.Contains(projTopic.Body, "3-tier permissions") {
		t.Fatalf("expected arch-decision in project memory, got topic=%+v err=%v", projTopic, err)
	}
	if _, bErr := bundle.Memory.GetBotTopic(ctx, botID, "arch-decision"); bErr == nil {
		t.Fatal("project-scoped memory_write unexpectedly polluted Bot memory")
	}

	var toolOutputs strings.Builder
	for _, m := range reqs[1].Messages {
		if m.Role == agent.RoleTool {
			toolOutputs.WriteString(m.Text())
			toolOutputs.WriteByte('\n')
		}
	}
	if !strings.Contains(toolOutputs.String(), "ALLOWED_SKILL_BODY_MARKER") ||
		strings.Contains(toolOutputs.String(), "BLOCKED_SKILL_BODY_MARKER") {
		t.Fatalf("unexpected skill allowlist filtering in tool outputs:\n%s", toolOutputs.String())
	}
}

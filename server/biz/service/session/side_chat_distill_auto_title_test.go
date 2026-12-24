package session_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/session"
	sessjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/biz/service/utilityllm"
)

type fakeUtilityCompleter struct {
	mu    sync.Mutex
	calls []utilityllm.Request
	fn    func(ctx context.Context, req utilityllm.Request) (utilityllm.Result, error)
}

func (f *fakeUtilityCompleter) CompleteText(ctx context.Context, req utilityllm.Request) (utilityllm.Result, error) {
	f.mu.Lock()
	f.calls = append(f.calls, req)
	fn := f.fn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return utilityllm.Result{}, utilityllm.ErrNoUtilityProvider
}

func (f *fakeUtilityCompleter) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeUtilityCompleter) lastCall() utilityllm.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[len(f.calls)-1]
}

func newSessionSvcWithUtility(
	t *testing.T,
	runner scheduler.RunnerPort,
	completer utilityllm.Completer,
) (*testFixture, *session.Service) {
	t.Helper()
	fx := newTestFixture(t, runner, nil)
	svc, err := session.NewService(session.Options{
		DB:            fx.db,
		JournalStore:  fx.store,
		Runner:        runner,
		GitCheckpoint: fx.git,
		ElloHome:      fx.tmpDir,
		UtilityLLM:    completer,
	})
	if err != nil {
		t.Fatalf("session.NewService: %v", err)
	}
	t.Cleanup(func() {
		svc.Close()
		svc.Bus().Close()
	})
	return fx, svc
}

func TestPreviewSideChatMergeDistillFallbackVerbatimAndBoundaryIsolation(t *testing.T) {
	ctx := context.Background()
	completer := &fakeUtilityCompleter{
		fn: func(_ context.Context, req utilityllm.Request) (utilityllm.Result, error) {
			return utilityllm.Result{
				Text:  "- **核心问题**：WAL 锁竞争排查\n- **关键结论**：分离读写连接池并开启 `_txlock=immediate`\n- **主线跟进**：补充慢事务告警",
				Model: "gemini-2.5-flash",
			}, nil
		},
	}
	fx, svc := newSessionSvcWithUtility(t, nil, completer)

	parent, err := svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA, ProjectID: &fx.projID, WorktreeID: &fx.wtID,
		HarnessID: harnessPtr(sse.HarnessNative), Title: "SQLite Storage",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession parent: %v", err)
	}
	appendTurn(t, fx, parent.ID, "user", "SECRET_PARENT_CONTEXT_MUST_NOT_LEAK", false)
	n2 := appendTurn(t, fx, parent.ID, "assistant", "Parent discussion about migrations.", false)

	btw, err := svc.ForkSession(ctx, parent.ID, session.ForkRequest{
		UpToNodeID: &n2.NodeID,
		Mode:       session.ForkModeBtw,
		Title:      strPtr("WAL 并发锁分析"),
	})
	if err != nil {
		t.Fatalf("ForkSession btw: %v", err)
	}

	// 1. Single short turn -> heuristic without calling utilityllm.
	appendTurn(t, fx, btw.Session.ID, "user", "WAL 读写会互锁吗？", false)
	appendTurn(t, fx, btw.Session.ID, "assistant", "读不阻塞写，写单连接串行。", false)

	shortPrev, err := svc.PreviewSideChatMerge(ctx, parent.ID, btw.Session.ID, session.PreviewSideChatMergeRequest{})
	if err != nil {
		t.Fatalf("PreviewSideChatMerge short: %v", err)
	}
	if shortPrev.DistilledBy != session.DistilledByHeuristic || shortPrev.TurnsAnalyzed != 2 {
		t.Fatalf("expected heuristic for single short turn, got %+v", shortPrev)
	}
	if completer.callCount() != 0 {
		t.Fatalf("expected 0 utilityllm calls for short single turn, got %d", completer.callCount())
	}
	if strings.Contains(shortPrev.DraftConclusion, "SECRET_PARENT_CONTEXT_MUST_NOT_LEAK") {
		t.Fatalf("parent history leaked into preview draft: %q", shortPrev.DraftConclusion)
	}

	// 2. Add multi-turn follow-ups -> utilityllm distills strictly post-boundary turns.
	appendTurn(t, fx, btw.Session.ID, "user", "那写入事务竞争怎么避免 SQLITE_BUSY？", false)
	appendTurn(t, fx, btw.Session.ID, "assistant", "写池设 MaxOpenConns=1 并加 _txlock=immediate。", false)
	appendTurn(t, fx, btw.Session.ID, "user", "主线需要加什么观测？", false)
	appendTurn(t, fx, btw.Session.ID, "assistant", "超过 100ms 的写事务打慢事务告警。", false)

	llmPrev, err := svc.PreviewSideChatMerge(ctx, parent.ID, btw.Session.ID, session.PreviewSideChatMergeRequest{
		Mode: sessjournal.SideChatMergeSummary,
	})
	if err != nil {
		t.Fatalf("PreviewSideChatMerge llm: %v", err)
	}
	if llmPrev.DistilledBy != session.DistilledByLLM || llmPrev.TurnsAnalyzed != 6 {
		t.Fatalf("expected llm distillation over 6 post-boundary turns, got %+v", llmPrev)
	}
	if llmPrev.Model == nil || *llmPrev.Model != "gemini-2.5-flash" {
		t.Fatalf("expected model gemini-2.5-flash, got %+v", llmPrev.Model)
	}
	if strings.Contains(completer.lastCall().UserPrompt, "SECRET_PARENT_CONTEXT_MUST_NOT_LEAK") {
		t.Fatalf("parent history leaked into utilityllm prompt: %q", completer.lastCall().UserPrompt)
	}

	// 3. Verbatim mode returns full post-boundary transcript without calling LLM again.
	callsBeforeVerbatim := completer.callCount()
	verbPrev, err := svc.PreviewSideChatMerge(ctx, parent.ID, btw.Session.ID, session.PreviewSideChatMergeRequest{
		Mode: sessjournal.SideChatMergeVerbatimTail,
	})
	if err != nil {
		t.Fatalf("PreviewSideChatMerge verbatim: %v", err)
	}
	if verbPrev.DistilledBy != session.DistilledByVerbatim || completer.callCount() != callsBeforeVerbatim {
		t.Fatalf("unexpected verbatim preview: %+v", verbPrev)
	}
	if !strings.Contains(verbPrev.DraftConclusion, "SQLITE_BUSY") || !strings.Contains(verbPrev.DraftConclusion, "100ms") {
		t.Fatalf("verbatim draft missing multi-turn content: %q", verbPrev.DraftConclusion)
	}

	// 4. ErrNoUtilityProvider degrades cleanly to multi-turn heuristic covering intermediate follow-ups.
	completer.mu.Lock()
	completer.fn = func(context.Context, utilityllm.Request) (utilityllm.Result, error) {
		return utilityllm.Result{}, utilityllm.ErrNoUtilityProvider
	}
	completer.mu.Unlock()

	fallbackPrev, err := svc.PreviewSideChatMerge(ctx, parent.ID, btw.Session.ID, session.PreviewSideChatMergeRequest{})
	if err != nil {
		t.Fatalf("PreviewSideChatMerge fallback: %v", err)
	}
	if fallbackPrev.DistilledBy != session.DistilledByHeuristic || fallbackPrev.Model != nil {
		t.Fatalf("expected heuristic fallback without model, got %+v", fallbackPrev)
	}
	if !strings.Contains(fallbackPrev.DraftConclusion, "WAL 读写会互锁吗") ||
		!strings.Contains(fallbackPrev.DraftConclusion, "SQLITE_BUSY") ||
		!strings.Contains(fallbackPrev.DraftConclusion, "100ms") {
		t.Fatalf("multi-turn heuristic must cover initial, middle, and final turns; got %q", fallbackPrev.DraftConclusion)
	}

	// 5. Preview must remain strictly side-effect-free (side-chat still active, parent has no merged notice).
	sideAfterPrev, err := svc.GetSession(ctx, btw.Session.ID)
	if err != nil {
		t.Fatalf("GetSession btw after preview: %v", err)
	}
	if sideAfterPrev.ArchivedAt != nil {
		t.Fatalf("preview must not archive side-chat")
	}

	// 6. Confirm MergeSideChat writes <side_chat_conclusion session_id="..."> XML into notice.Text
	//    and clean Markdown + Title into side_chat.merged metadata.
	editedConclusion := "- **结论**：采用读写分离连接池 + `_txlock=immediate`\n- **跟进**：新增 >100ms 写事务日志"
	merged, err := svc.MergeSideChat(ctx, parent.ID, btw.Session.ID, session.MergeSideChatRequest{
		Mode:       sessjournal.SideChatMergeSummary,
		Conclusion: &editedConclusion,
	})
	if err != nil {
		t.Fatalf("MergeSideChat: %v", err)
	}
	wantOpenTag := `<side_chat_conclusion session_id="` + btw.Session.ID + `">`
	if !strings.HasPrefix(merged.Summary, wantOpenTag) || !strings.HasSuffix(merged.Summary, "</side_chat_conclusion>") {
		t.Fatalf("expected XML-wrapped side_chat_conclusion, got %q", merged.Summary)
	}

	_, mainRecs, err := svc.Journal().ReadActiveRecords(ctx, parent.ID)
	if err != nil {
		t.Fatalf("ReadActiveRecords main: %v", err)
	}
	var foundMerged bool
	for _, rec := range mainRecs {
		if rec == nil || rec.Kind != journal.KindSystemNotice {
			continue
		}
		var notice struct {
			Code     string `json:"code"`
			Text     string `json:"text"`
			Metadata struct {
				SideChatSessionID string `json:"side_chat_session_id"`
				Title             string `json:"title"`
				Conclusion        string `json:"conclusion"`
				TurnsMerged       int    `json:"turns_merged"`
			} `json:"metadata"`
		}
		if json.Unmarshal(rec.Data, &notice) == nil && notice.Code == "side_chat.merged" {
			foundMerged = true
			if !strings.HasPrefix(notice.Text, wantOpenTag) {
				t.Fatalf("persisted notice.text missing XML wrapper: %q", notice.Text)
			}
			if notice.Metadata.Title != "WAL 并发锁分析" {
				t.Fatalf("persisted metadata.title = %q, want %q", notice.Metadata.Title, "WAL 并发锁分析")
			}
			if notice.Metadata.Conclusion != editedConclusion {
				t.Fatalf("persisted metadata.conclusion = %q, want clean markdown %q", notice.Metadata.Conclusion, editedConclusion)
			}
			if strings.Contains(notice.Metadata.Conclusion, "<side_chat_conclusion") {
				t.Fatalf("metadata.conclusion must not contain XML envelope: %q", notice.Metadata.Conclusion)
			}
		}
	}
	if !foundMerged {
		t.Fatal("expected side_chat.merged notice in parent journal")
	}
}

func TestAutoTitleNormalSessionSwarmPlaceholdersPromotedBtwAndManualRenameRace(t *testing.T) {
	ctx := context.Background()
	runner := newFakeRunnerPort(false)
	runner.autoReply = &scheduler.RunOutcome{
		Status:        scheduler.RunStatusCompleted,
		AssistantText: "建议在 WriteTx 中执行条件更新并在成功时发 Outbox 事件。",
	}

	var (
		outboxMu     sync.Mutex
		outboxEvents []*model.ChangeEvent
	)
	completer := &fakeUtilityCompleter{
		fn: func(_ context.Context, req utilityllm.Request) (utilityllm.Result, error) {
			return utilityllm.Result{Text: "「会话自动命名方案」。", Model: "gpt-4o-mini"}, nil
		},
	}

	fx, svc := newSessionSvcWithUtility(t, runner, completer)
	fx.db.SetOnCommittedChange(func(ev *model.ChangeEvent) {
		outboxMu.Lock()
		outboxEvents = append(outboxEvents, ev)
		outboxMu.Unlock()
	})

	// 1. Normal untitled project session gets auto-titled asynchronously on first completed turn
	//    and emits session.updated Outbox event with title patch + bumped revision.
	untitled, err := svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA, SessionKind: session.KindProject, HarnessID: harnessPtr(sse.HarnessNative),
	}, "")
	if err != nil {
		t.Fatalf("CreateSession untitled: %v", err)
	}
	if _, err := svc.SendMessage(ctx, untitled.ID, session.MessageIngressRequest{
		Segments: textSegments("请帮我设计会话后台自动命名机制"),
	}, ""); err != nil {
		t.Fatalf("SendMessage untitled: %v", err)
	}
	<-runner.startedCh
	if err := svc.Scheduler().WaitActiveRun(ctx, untitled.ID); err != nil {
		t.Fatalf("WaitActiveRun untitled: %v", err)
	}
	if err := svc.WaitAutoTitles(ctx); err != nil {
		t.Fatalf("WaitAutoTitles: %v", err)
	}

	gotUntitled, err := svc.GetSession(ctx, untitled.ID)
	if err != nil {
		t.Fatalf("GetSession untitled: %v", err)
	}
	if gotUntitled.Title != "会话自动命名方案" {
		t.Fatalf("expected cleaned auto title %q, got %q", "会话自动命名方案", gotUntitled.Title)
	}
	if gotUntitled.Revision != untitled.Revision+1 {
		t.Fatalf("expected revision bumped by 1, got %d -> %d", untitled.Revision, gotUntitled.Revision)
	}

	outboxMu.Lock()
	var sawTitleOutbox bool
	for _, ev := range outboxEvents {
		if ev != nil && ev.Entity == "session" && ev.Action == string(dal.ChangeActionUpdated) &&
			ev.EntityID == untitled.ID && ev.PatchJSON != nil && strings.Contains(*ev.PatchJSON, "会话自动命名方案") &&
			strings.Contains(ev.ScopeJSON, fx.botA) && strings.Contains(ev.ScopeJSON, untitled.ID) {
			sawTitleOutbox = true
			break
		}
	}
	outboxMu.Unlock()
	if !sawTitleOutbox {
		t.Fatal("expected session.updated Outbox event with auto-generated title")
	}

	// 2. Home session MUST NOT be auto-titled.
	homeSess, err := svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA, SessionKind: session.KindHome, HarnessID: harnessPtr(sse.HarnessNative),
	}, "")
	if err != nil {
		t.Fatalf("CreateSession home: %v", err)
	}
	if _, err := svc.SendMessage(ctx, homeSess.ID, session.MessageIngressRequest{
		Segments: textSegments("你好主会话"),
	}, ""); err != nil {
		t.Fatalf("SendMessage home: %v", err)
	}
	<-runner.startedCh
	if err := svc.Scheduler().WaitActiveRun(ctx, homeSess.ID); err != nil {
		t.Fatalf("WaitActiveRun home: %v", err)
	}
	if err := svc.WaitAutoTitles(ctx); err != nil {
		t.Fatalf("WaitAutoTitles home: %v", err)
	}
	gotHome, err := svc.GetSession(ctx, homeSess.ID)
	if err != nil {
		t.Fatalf("GetSession home: %v", err)
	}
	if gotHome.Title != "" {
		t.Fatalf("home session must never be auto-titled, got %q", gotHome.Title)
	}

	// 3. Unnamed Swarm delegation session ("Swarm Alpha") gets replaced, while named
	//    Swarm session ("Swarm Alpha: Fix CI") is strictly preserved.
	unnamedSwarm, err := svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA, SessionKind: session.KindDelegation, HarnessID: harnessPtr(sse.HarnessNative),
		Title: "Swarm Alpha",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession unnamed swarm: %v", err)
	}
	namedSwarm, err := svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA, SessionKind: session.KindDelegation, HarnessID: harnessPtr(sse.HarnessNative),
		Title: "Swarm Alpha: Fix CI",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession named swarm: %v", err)
	}
	appendTurn(t, fx, unnamedSwarm.ID, "user", "排查 Windows 路径规范化问题", false)
	appendTurn(t, fx, namedSwarm.ID, "user", "排查 Windows 路径规范化问题", false)

	completer.mu.Lock()
	completer.fn = func(context.Context, utilityllm.Request) (utilityllm.Result, error) {
		return utilityllm.Result{}, utilityllm.ErrNoUtilityProvider
	}
	completer.mu.Unlock()

	if title, updated, err := svc.TryAutoTitleSession(ctx, unnamedSwarm.ID, session.AutoTitleOptions{}); err != nil || !updated || title != "排查 Windows 路径规范化问题" {
		t.Fatalf("expected unnamed swarm auto-titled via heuristic, got title=%q updated=%v err=%v", title, updated, err)
	}
	if title, updated, err := svc.TryAutoTitleSession(ctx, namedSwarm.ID, session.AutoTitleOptions{}); err != nil || updated || title != "" {
		t.Fatalf("named swarm must NOT be overwritten, got title=%q updated=%v err=%v", title, updated, err)
	}

	// 4. Concurrent manual rename race: user renames while LLM call is in flight ->
	//    atomic conditional update sees RowsAffected == 0 and preserves user's manual title.
	raced, err := svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA, SessionKind: session.KindProject, HarnessID: harnessPtr(sse.HarnessNative),
	}, "")
	if err != nil {
		t.Fatalf("CreateSession raced: %v", err)
	}
	appendTurn(t, fx, raced.ID, "user", "分析重试策略", false)

	completer.mu.Lock()
	completer.fn = func(callCtx context.Context, _ utilityllm.Request) (utilityllm.Result, error) {
		manualTitle := "用户手工命名标题"
		if _, pErr := svc.PatchSession(callCtx, raced.ID, session.PatchRequest{
			ExpectedRevision: raced.Revision,
			Title:            session.OptionalField[string]{Set: true, Value: &manualTitle},
		}); pErr != nil {
			return utilityllm.Result{}, pErr
		}
		return utilityllm.Result{Text: "重试策略自动标题", Model: "gpt-4o-mini"}, nil
	}
	completer.mu.Unlock()

	if title, updated, err := svc.TryAutoTitleSession(ctx, raced.ID, session.AutoTitleOptions{}); err != nil || updated || title != "" {
		t.Fatalf("expected concurrent manual rename to win atomically, got title=%q updated=%v err=%v", title, updated, err)
	}
	gotRaced, err := svc.GetSession(ctx, raced.ID)
	if err != nil {
		t.Fatalf("GetSession raced: %v", err)
	}
	if gotRaced.Title != "用户手工命名标题" {
		t.Fatalf("manual title was overwritten: got %q", gotRaced.Title)
	}

	// 5. Promoted btw session without explicit Title auto-titles from post-boundary btw turns only.
	parent, err := svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA, HarnessID: harnessPtr(sse.HarnessNative), Title: "Main Thread",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession parent: %v", err)
	}
	nParent := appendTurn(t, fx, parent.ID, "user", "Parent message should not drive promoted btw title", false)
	btw, err := svc.ForkSession(ctx, parent.ID, session.ForkRequest{
		UpToNodeID: &nParent.NodeID,
		Mode:       session.ForkModeBtw,
	})
	if err != nil {
		t.Fatalf("ForkSession btw: %v", err)
	}
	appendTurn(t, fx, btw.Session.ID, "user", "/btw [mail:from=lead] Check `os.OpenRoot` behavior on https://example.com/docs", false)

	completer.mu.Lock()
	completer.fn = func(context.Context, utilityllm.Request) (utilityllm.Result, error) {
		return utilityllm.Result{}, utilityllm.ErrNoUtilityProvider
	}
	completer.mu.Unlock()

	if _, err := svc.PromoteSession(ctx, btw.Session.ID, session.PromoteSessionRequest{}); err != nil {
		t.Fatalf("PromoteSession: %v", err)
	}
	if err := svc.WaitAutoTitles(ctx); err != nil {
		t.Fatalf("WaitAutoTitles promoted btw: %v", err)
	}
	gotPromoted, err := svc.GetSession(ctx, btw.Session.ID)
	if err != nil {
		t.Fatalf("GetSession promoted btw: %v", err)
	}
	if gotPromoted.Title != "Check os.OpenRoot behavior on" {
		t.Fatalf("expected cleaned heuristic title from post-boundary btw turn, got %q", gotPromoted.Title)
	}
}

func TestHeuristicTitleStripsNoise(t *testing.T) {
	cases := []struct {
		name string
		user string
		want string
	}{
		{
			name: "strips btw prefix and trailing punctuation",
			user: "/btw 为什么这里需要加读写锁？第二句不要。",
			want: "为什么这里需要加读写锁",
		},
		{
			name: "strips mail envelope and fenced code",
			user: "[mail:batch count=2] ```go\nfmt.Println(1)\n```\n排查 SSE 断线重连问题！",
			want: "排查 SSE 断线重连问题",
		},
		{
			name: "strips markdown link and raw url",
			user: "Review [OpenAPI spec](https://example.com/spec) from https://docs.example.com/v1.",
			want: "Review OpenAPI spec from",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := session.BuildHeuristicSessionTitle(tc.user, "")
			if got != tc.want {
				t.Fatalf("BuildHeuristicSessionTitle(%q) = %q, want %q", tc.user, got, tc.want)
			}
		})
	}
}

func TestCleanGeneratedTitleSanitizesOutput(t *testing.T) {
	if got := session.CleanGeneratedTitle("Title: **\"Exponential Backoff Strategy.\"**\nExtra line"); got != "Exponential Backoff Strategy" {
		t.Fatalf("unexpected cleaned title: %q", got)
	}
	if got := session.CleanGeneratedTitle("标题：「旁问提炼带回」！\n说明"); got != "旁问提炼带回" {
		t.Fatalf("unexpected cleaned zh title: %q", got)
	}
}

func TestStripAndFormatSideChatConclusionXMLIdempotent(t *testing.T) {
	raw := "- Point A\n- Point B"
	wrapped := sessjournal.FormatSideChatConclusionXML("sess_side_1", raw)
	if !strings.HasPrefix(wrapped, `<side_chat_conclusion session_id="sess_side_1">`) {
		t.Fatalf("unexpected XML format: %q", wrapped)
	}
	// Wrapping already-wrapped content must never double-wrap.
	rewrapped := sessjournal.FormatSideChatConclusionXML("sess_side_1", wrapped)
	if rewrapped != wrapped {
		t.Fatalf("expected idempotent XML wrapping, got %q vs %q", rewrapped, wrapped)
	}
	if stripped := sessjournal.StripSideChatConclusionXML(wrapped); stripped != raw {
		t.Fatalf("StripSideChatConclusionXML = %q, want %q", stripped, raw)
	}
	// Tags sharing the same prefix without a valid XML tag boundary must NOT be stripped.
	malformedTag := "<side_chat_conclusion_extra>\nkeep me\n</side_chat_conclusion>"
	if got := sessjournal.StripSideChatConclusionXML(malformedTag); got != malformedTag {
		t.Fatalf("expected non-matching tag prefix preserved, got %q", got)
	}
	bareTag := "<side_chat_conclusion>\n- Clean item\n</side_chat_conclusion>"
	if got := sessjournal.StripSideChatConclusionXML(bareTag); got != "- Clean item" {
		t.Fatalf("expected bare <side_chat_conclusion> stripped, got %q", got)
	}
}

func TestAutoTitleScheduleConcurrentWithCloseIsRaceFree(t *testing.T) {
	ctx := context.Background()
	for range 8 {
		blockCh := make(chan struct{})
		completer := &fakeUtilityCompleter{
			fn: func(callCtx context.Context, _ utilityllm.Request) (utilityllm.Result, error) {
				select {
				case <-callCtx.Done():
					return utilityllm.Result{}, callCtx.Err()
				case <-blockCh:
					return utilityllm.Result{Text: "Concurrent title", Model: "gpt-4o-mini"}, nil
				}
			},
		}
		fx, svc := newSessionSvcWithUtility(t, nil, completer)
		parent, err := svc.CreateSession(ctx, session.CreateRequest{
			BotID: fx.botA, HarnessID: harnessPtr(sse.HarnessNative), Title: "Race Parent",
		}, "")
		if err != nil {
			t.Fatalf("CreateSession parent: %v", err)
		}

		const sideCount = 4
		sideIDs := make([]string, 0, sideCount)
		for range sideCount {
			btw, fErr := svc.ForkSession(ctx, parent.ID, session.ForkRequest{
				Mode: session.ForkModeBtw,
			})
			if fErr != nil {
				t.Fatalf("ForkSession btw: %v", fErr)
			}
			appendTurn(t, fx, btw.Session.ID, "user", "Concurrent close stress test", false)
			sideIDs = append(sideIDs, btw.Session.ID)
		}

		var wg sync.WaitGroup
		start := make(chan struct{})
		for _, sid := range sideIDs {
			wg.Add(1)
			go func(id string) {
				defer wg.Done()
				<-start
				_, _ = svc.PromoteSession(ctx, id, session.PromoteSessionRequest{})
			}(sid)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			svc.Close()
		}()
		close(start)
		wg.Wait()
		close(blockCh)
	}
}

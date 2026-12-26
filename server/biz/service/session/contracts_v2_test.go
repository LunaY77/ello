package session_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/session"
	sessjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func int64Ptr(v int64) *int64 { return &v }
func intPtr(v int) *int       { return &v }

func TestRecordsPaginationBeforeSeqAndAroundSeq(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t, nil, nil)

	sess, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA,
		Title: "Records Pagination",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// Append 12 active nodes (seq 1..12) and mark an off-branch node at seq 13 to verify active filtering.
	for i := 1; i <= 12; i++ {
		role := "user"
		if i%2 == 0 {
			role = "assistant"
		}
		appendTurn(t, fx, sess.ID, role, "msg", false)
	}
	offBranch := appendTurn(t, fx, sess.ID, "user", "discarded", false)
	if _, err := fx.db.WriterQuery.SessionNode.WithContext(ctx).
		Where(fx.db.WriterQuery.SessionNode.NodeID.Eq(offBranch.NodeID)).
		Update(fx.db.WriterQuery.SessionNode.IsOnActiveBranch, 0); err != nil {
		t.Fatalf("mark off-branch node: %v", err)
	}

	seqsOf := func(items []session.RecordItemResponse) []int64 {
		out := make([]int64, len(items))
		for i, it := range items {
			out[i] = it.Seq
		}
		return out
	}

	// 1. before_seq-only pagination must select the N records immediately preceding before_seq
	//    via DESC+LIMIT then reverse back into ascending order, with accurate has_more / has_more_before.
	pageBefore, err := fx.svc.ListRecords(ctx, sess.ID, session.RecordsRequest{
		BeforeSeq: int64Ptr(10),
		Limit:     3,
		Branch:    session.RecordBranchActive,
	})
	if err != nil {
		t.Fatalf("ListRecords(before_seq=10, limit=3): %v", err)
	}
	wantBefore := []int64{7, 8, 9}
	gotBefore := seqsOf(pageBefore.Items)
	if !equalInt64Slice(gotBefore, wantBefore) {
		t.Fatalf("before_seq=10 limit=3 seqs = %v, want %v", gotBefore, wantBefore)
	}
	if !pageBefore.HasMore || !pageBefore.HasMoreBefore {
		t.Fatalf("expected HasMore=true & HasMoreBefore=true, got %+v", pageBefore)
	}

	pageBeforeEdge, err := fx.svc.ListRecords(ctx, sess.ID, session.RecordsRequest{
		BeforeSeq: int64Ptr(4),
		Limit:     5,
		Branch:    session.RecordBranchActive,
	})
	if err != nil {
		t.Fatalf("ListRecords(before_seq=4, limit=5): %v", err)
	}
	if !equalInt64Slice(seqsOf(pageBeforeEdge.Items), []int64{1, 2, 3}) || pageBeforeEdge.HasMore || pageBeforeEdge.HasMoreBefore {
		t.Fatalf("unexpected edge before_seq result: seqs=%v hasMore=%t hasMoreBefore=%t",
			seqsOf(pageBeforeEdge.Items), pageBeforeEdge.HasMore, pageBeforeEdge.HasMoreBefore)
	}

	// 2. around_seq table-driven boundary tests.
	cases := []struct {
		name           string
		around         int64
		beforeLim      *int
		afterLim       *int
		wantSeqs       []int64
		wantMoreBefore bool
		wantMoreAfter  bool
	}{
		{
			name:           "middle_window",
			around:         6,
			beforeLim:      intPtr(2),
			afterLim:       intPtr(2),
			wantSeqs:       []int64{4, 5, 6, 7, 8},
			wantMoreBefore: true,
			wantMoreAfter:  true,
		},
		{
			name:           "start_edge",
			around:         1,
			beforeLim:      intPtr(2),
			afterLim:       intPtr(2),
			wantSeqs:       []int64{1, 2, 3},
			wantMoreBefore: false,
			wantMoreAfter:  true,
		},
		{
			name:           "end_edge_skips_off_branch",
			around:         12,
			beforeLim:      intPtr(2),
			afterLim:       intPtr(2),
			wantSeqs:       []int64{10, 11, 12},
			wantMoreBefore: true,
			wantMoreAfter:  false,
		},
		{
			name:           "zero_before_and_after_limits",
			around:         6,
			beforeLim:      intPtr(0),
			afterLim:       intPtr(0),
			wantSeqs:       []int64{6},
			wantMoreBefore: true,
			wantMoreAfter:  true,
		},
		{
			name:           "default_limits_25_return_full_active_history",
			around:         6,
			wantSeqs:       []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12},
			wantMoreBefore: false,
			wantMoreAfter:  false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, rErr := fx.svc.ListRecords(ctx, sess.ID, session.RecordsRequest{
				AroundSeq:   int64Ptr(tc.around),
				BeforeLimit: tc.beforeLim,
				AfterLimit:  tc.afterLim,
				Branch:      session.RecordBranchActive,
			})
			if rErr != nil {
				t.Fatalf("ListRecords around_seq=%d: %v", tc.around, rErr)
			}
			if got := seqsOf(resp.Items); !equalInt64Slice(got, tc.wantSeqs) {
				t.Fatalf("seqs = %v, want %v", got, tc.wantSeqs)
			}
			if resp.HasMoreBefore != tc.wantMoreBefore || resp.HasMoreAfter != tc.wantMoreAfter {
				t.Fatalf("has_more_before=%t has_more_after=%t, want %t/%t",
					resp.HasMoreBefore, resp.HasMoreAfter, tc.wantMoreBefore, tc.wantMoreAfter)
			}
		})
	}

	// 3. Invalid around_seq combinations must be rejected with 422 VALIDATION_ERROR.
	for _, bad := range []session.RecordsRequest{
		{AroundSeq: int64Ptr(6), AfterSeq: int64Ptr(1)},
		{AroundSeq: int64Ptr(6), BeforeSeq: int64Ptr(10)},
		{AroundSeq: int64Ptr(6), Cursor: session.EncodeSeqCursor(2)},
		{AroundSeq: int64Ptr(6), BeforeLimit: intPtr(-1)},
		{AroundSeq: int64Ptr(6), AfterLimit: intPtr(201)},
	} {
		if _, err := fx.svc.ListRecords(ctx, sess.ID, bad); !errors.Is(err, errno.ValidationError) {
			t.Fatalf("expected errno.ValidationError for %+v, got %v", bad, err)
		}
	}
}

func TestListSessionsLiveFilterMutuallyExclusiveAndTotal(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t, nil, nil)
	now := fx.db.NowISO()

	createSess := func(kind session.Kind, title string, originBotID *string, latestSeq, lastReadSeq, muted int64) string {
		t.Helper()
		sid := constants.MustNewPrefixedID(constants.PrefixSession)
		if err := fx.db.WriterQuery.Session.WithContext(ctx).Create(&model.Session{
			ID:          sid,
			SessionKind: string(kind),
			BotID:       fx.botA,
			HarnessID:   string(sse.HarnessClaude),
			OriginBotID: originBotID,
			Title:       title,
			LatestSeq:   latestSeq,
			LastReadSeq: lastReadSeq,
			Muted:       muted,
			Revision:    1,
			CreatedAt:   now,
			UpdatedAt:   now,
		}); err != nil {
			t.Fatalf("seed session %s: %v", title, err)
		}
		return sid
	}

	// Seed 8 non-archived sessions covering every branch of the Owner-locked `live` SQL predicate.
	sHome := createSess(session.KindHome, "Home", nil, 2, 2, 0)                  // non-live
	sRunning := createSess(session.KindProject, "Running", &fx.botB, 1, 1, 0)    // live (running run)
	sQueued := createSess(session.KindProject, "Queued", &fx.botB, 1, 1, 0)      // live (queued run)
	sInbox := createSess(session.KindProject, "PendingInbox", nil, 1, 1, 0)      // live (pending inbox)
	sWorkItem := createSess(session.KindProject, "NeedsYouWI", nil, 1, 1, 0)     // live (needs_you work_item)
	sUnread := createSess(session.KindProject, "UnmutedUnread", nil, 4, 1, 0)    // live (unmuted unread)
	sMutedUnread := createSess(session.KindProject, "MutedUnread", nil, 4, 1, 1) // non-live (muted unread!)
	sIdleRead := createSess(session.KindProject, "IdleRead", nil, 3, 3, 0)       // non-live

	for _, r := range []*model.Run{
		{ID: constants.MustNewPrefixedID(constants.PrefixRun), SessionID: sRunning, BotID: fx.botA, HarnessID: "claude", Status: "running", TriggerKind: "user", CreatedAt: now},
		{ID: constants.MustNewPrefixedID(constants.PrefixRun), SessionID: sQueued, BotID: fx.botA, HarnessID: "claude", Status: "queued", TriggerKind: "user", CreatedAt: now},
	} {
		if err := fx.db.WriterQuery.Run.WithContext(ctx).Create(r); err != nil {
			t.Fatalf("seed run: %v", err)
		}
	}
	if err := fx.db.WriterQuery.InboxItem.WithContext(ctx).Create(&model.InboxItem{
		ID: constants.MustNewPrefixedID(constants.PrefixInboxItem), Kind: "cmd", State: "pending",
		BotID: fx.botA, SessionID: &sInbox, Title: "Pending approval", PayloadJSON: `{}`, Revision: 1, CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed inbox: %v", err)
	}
	if err := fx.db.WriterQuery.WorkItem.WithContext(ctx).Create(&model.WorkItem{
		ID: constants.MustNewPrefixedID(constants.PrefixWorkItem), OwnerBotID: fx.botA, SessionID: &sWorkItem,
		Title: "Blocked on user", Status: "needs_you", Priority: "p1", Revision: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed work_item: %v", err)
	}

	allRes, err := fx.svc.ListSessions(ctx, session.ListRequest{BotID: fx.botA, Limit: 50})
	if err != nil {
		t.Fatalf("ListSessions all: %v", err)
	}
	if allRes.Total != 8 || len(allRes.Items) != 8 {
		t.Fatalf("expected all total=8 len=8, got total=%d len=%d", allRes.Total, len(allRes.Items))
	}

	// Verify live=true (with small limit=2 to confirm Total is pre-pagination count 5).
	livePaged, err := fx.svc.ListSessions(ctx, session.ListRequest{BotID: fx.botA, Live: boolPtr(true), Limit: 2})
	if err != nil {
		t.Fatalf("ListSessions live=true paged: %v", err)
	}
	if livePaged.Total != 5 || len(livePaged.Items) != 2 || !livePaged.HasMore {
		t.Fatalf("expected live=true total=5 len=2 hasMore=true, got total=%d len=%d hasMore=%t",
			livePaged.Total, len(livePaged.Items), livePaged.HasMore)
	}

	liveTrue, err := fx.svc.ListSessions(ctx, session.ListRequest{BotID: fx.botA, Live: boolPtr(true), Limit: 50})
	if err != nil {
		t.Fatalf("ListSessions live=true: %v", err)
	}
	liveFalse, err := fx.svc.ListSessions(ctx, session.ListRequest{BotID: fx.botA, Live: boolPtr(false), Limit: 50})
	if err != nil {
		t.Fatalf("ListSessions live=false: %v", err)
	}

	trueSet := make(map[string]bool, len(liveTrue.Items))
	for _, it := range liveTrue.Items {
		trueSet[it.ID] = true
	}
	falseSet := make(map[string]bool, len(liveFalse.Items))
	for _, it := range liveFalse.Items {
		falseSet[it.ID] = true
		if trueSet[it.ID] {
			t.Fatalf("session %s appeared in BOTH live=true and live=false", it.ID)
		}
	}

	wantLive := []string{sRunning, sQueued, sInbox, sWorkItem, sUnread}
	wantNonLive := []string{sHome, sMutedUnread, sIdleRead}
	if len(trueSet) != len(wantLive) || liveTrue.Total != int32(len(wantLive)) {
		t.Fatalf("live=true set mismatch: got %v (total=%d), want %v", trueSet, liveTrue.Total, wantLive)
	}
	for _, id := range wantLive {
		if !trueSet[id] {
			t.Fatalf("expected %s in live=true set", id)
		}
	}
	if len(falseSet) != len(wantNonLive) || liveFalse.Total != int32(len(wantNonLive)) {
		t.Fatalf("live=false set mismatch: got %v (total=%d), want %v", falseSet, liveFalse.Total, wantNonLive)
	}
	for _, id := range wantNonLive {
		if !falseSet[id] {
			t.Fatalf("expected %s in live=false set (including muted unread)", id)
		}
	}

	// Verify include_home=false excludes Home cleanly without affecting other non-live rows.
	noHome, err := fx.svc.ListSessions(ctx, session.ListRequest{
		BotID:       fx.botA,
		Live:        boolPtr(false),
		IncludeHome: boolPtr(false),
		Limit:       50,
	})
	if err != nil {
		t.Fatalf("ListSessions include_home=false: %v", err)
	}
	if noHome.Total != 2 || len(noHome.Items) != 2 {
		t.Fatalf("expected live=false & include_home=false total=2, got total=%d len=%d", noHome.Total, len(noHome.Items))
	}
	for _, it := range noHome.Items {
		if it.ID == sHome {
			t.Fatal("home session must not appear when include_home=false")
		}
	}

	// Verify origin_bot_id filter returns only sessions originating from botB.
	byOrigin, err := fx.svc.ListSessions(ctx, session.ListRequest{OriginBotID: fx.botB, Limit: 50})
	if err != nil {
		t.Fatalf("ListSessions origin_bot_id: %v", err)
	}
	if byOrigin.Total != 2 || len(byOrigin.Items) != 2 {
		t.Fatalf("expected origin_bot_id=botB total=2, got total=%d len=%d", byOrigin.Total, len(byOrigin.Items))
	}
	for _, it := range byOrigin.Items {
		if it.OriginBotID == nil || *it.OriginBotID != fx.botB || it.OriginBotName == nil || *it.OriginBotName != "Beta" {
			t.Fatalf("expected hydrated OriginBotID=%s OriginBotName=Beta, got %+v", fx.botB, it)
		}
	}
}

func TestLastMessagePreviewRedactionMarkdownRewindRestoreAndLazyBackfill(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t, nil, nil)

	sess, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA,
		Title: "Preview Lifecycle",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// 1. User message with Markdown + OpenAI secret + URL userinfo must strip Markdown and redact secrets.
	rawSecret := "sk-proj-ABCDEFGHIJKLMNOPQRSTUVWXYZ1234567890"
	userNode := appendTurn(t, fx, sess.ID, "user", "## **Deploy** [release](https://alice:topsecret@example.com/app) token `"+rawSecret+"`\nsecond line", false)
	s1, err := fx.svc.GetSession(ctx, sess.ID)
	if err != nil {
		t.Fatalf("GetSession after user turn: %v", err)
	}
	if s1.LastMessagePreview == "" {
		t.Fatal("expected non-empty last_message_preview after user turn")
	}
	if strings.Contains(s1.LastMessagePreview, rawSecret) || strings.Contains(s1.LastMessagePreview, "topsecret") {
		t.Fatalf("secret leaked into last_message_preview: %q", s1.LastMessagePreview)
	}
	if strings.Contains(s1.LastMessagePreview, "**") || strings.Contains(s1.LastMessagePreview, "##") || strings.Contains(s1.LastMessagePreview, "\n") {
		t.Fatalf("expected Markdown stripped & single-line preview, got %q", s1.LastMessagePreview)
	}
	if len([]rune(s1.LastMessagePreview)) > sessjournal.MaxMessagePreviewRunes {
		t.Fatalf("preview exceeded %d runes: %d", sessjournal.MaxMessagePreviewRunes, len([]rune(s1.LastMessagePreview)))
	}
	userPreview := s1.LastMessagePreview

	// 2. Reasoning & function_call items MUST NOT overwrite last_message_preview.
	if _, err := fx.svc.Journal().AppendReasoning(ctx, sessjournal.AppendReasoningParams{
		SessionID:   sess.ID,
		SummaryText: "internal chain of thought",
	}); err != nil {
		t.Fatalf("AppendReasoning: %v", err)
	}
	if _, err := fx.svc.Journal().AppendFunctionCall(ctx, sessjournal.AppendFunctionCallParams{
		SessionID: sess.ID,
		CallID:    "call_preview_1",
		Name:      "bash",
		Arguments: `{"command":"ls -la"}`,
	}); err != nil {
		t.Fatalf("AppendFunctionCall: %v", err)
	}
	sAfterTool, err := fx.svc.GetSession(ctx, sess.ID)
	if err != nil || sAfterTool.LastMessagePreview != userPreview {
		t.Fatalf("reasoning/tool items overwrote preview: got %q want %q err=%v", sAfterTool.LastMessagePreview, userPreview, err)
	}

	// 3. Visible assistant message updates last_message_preview.
	asstNode := appendTurn(t, fx, sess.ID, "assistant", "All **checks** passed cleanly.", false)
	s2, err := fx.svc.GetSession(ctx, sess.ID)
	if err != nil {
		t.Fatalf("GetSession after assistant turn: %v", err)
	}
	if s2.LastMessagePreview != "All checks passed cleanly." {
		t.Fatalf("assistant preview = %q, want %q", s2.LastMessagePreview, "All checks passed cleanly.")
	}

	// 4. Rewind before assistant turn recomputes preview back to user turn; Restore recomputes back to assistant turn.
	rw, err := fx.svc.RewindSession(ctx, sess.ID, session.RewindRequest{
		BeforeNodeID: asstNode.NodeID,
		RevertFiles:  false,
	})
	if err != nil {
		t.Fatalf("RewindSession: %v", err)
	}
	sRewound, err := fx.svc.GetSession(ctx, sess.ID)
	if err != nil || sRewound.LastMessagePreview != userPreview {
		t.Fatalf("expected preview after rewind = %q, got %q err=%v (userNode=%s)", userPreview, sRewound.LastMessagePreview, err, userNode.NodeID)
	}

	if _, err := fx.svc.RestoreSession(ctx, sess.ID, session.RestoreRequest{RewindID: rw.RewindID}); err != nil {
		t.Fatalf("RestoreSession: %v", err)
	}
	sRestored, err := fx.svc.GetSession(ctx, sess.ID)
	if err != nil || sRestored.LastMessagePreview != "All checks passed cleanly." {
		t.Fatalf("expected preview restored to assistant text, got %q err=%v", sRestored.LastMessagePreview, err)
	}

	// 5. Pre-existing empty-preview row with latest_seq > 0 is lazily backfilled on ListSessions
	//    WITHOUT bumping sessions.revision or updated_at.
	revBefore := sRestored.Revision
	updBefore := sRestored.UpdatedAt
	if _, err := fx.db.WriterQuery.Session.WithContext(ctx).
		Where(fx.db.WriterQuery.Session.ID.Eq(sess.ID)).
		Update(fx.db.WriterQuery.Session.LastMessagePreview, ""); err != nil {
		t.Fatalf("clear existing preview: %v", err)
	}
	listRes, err := fx.svc.ListSessions(ctx, session.ListRequest{BotID: fx.botA, Limit: 20})
	if err != nil {
		t.Fatalf("ListSessions lazy backfill: %v", err)
	}
	var found *session.Response
	for i := range listRes.Items {
		if listRes.Items[i].ID == sess.ID {
			found = &listRes.Items[i]
			break
		}
	}
	if found == nil || found.LastMessagePreview != "All checks passed cleanly." {
		t.Fatalf("expected lazily backfilled preview in ListSessions, got %+v", found)
	}
	dbRow, err := fx.db.ReaderQuery.Session.WithContext(ctx).Where(fx.db.ReaderQuery.Session.ID.Eq(sess.ID)).First()
	if err != nil {
		t.Fatalf("reload session after lazy backfill: %v", err)
	}
	if dbRow.LastMessagePreview != "All checks passed cleanly." {
		t.Fatalf("expected lazy backfill persisted to SQLite, got %q", dbRow.LastMessagePreview)
	}
	if dbRow.Revision != revBefore || dbRow.UpdatedAt != updBefore {
		t.Fatalf("lazy backfill must not bump revision/updated_at: rev %d->%d upd %s->%s",
			revBefore, dbRow.Revision, updBefore, dbRow.UpdatedAt)
	}
}

func TestOriginTrackingAndSideChatStatusAndPromoteGuard(t *testing.T) {
	ctx := context.Background()
	runner := newFakeRunnerPort(false)
	fx := newTestFixture(t, runner, nil)

	// 1. Create automation session with OriginAutomationID and verify OriginAutomationName hydration.
	now := fx.db.NowISO()
	autoID := constants.MustNewPrefixedID(constants.PrefixAutomation)
	if err := fx.db.WriterQuery.Automation.WithContext(ctx).Create(&model.Automation{
		ID: autoID, Name: "Release Guard", BotID: fx.botA, TriggerKind: "manual",
		Prompt: "verify", Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed automation: %v", err)
	}
	autoSess, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID:              fx.botA,
		SessionKind:        session.KindAutomation,
		OriginAutomationID: &autoID,
		Title:              "Automation: Release Guard",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession automation: %v", err)
	}
	if autoSess.SessionKind != session.KindAutomation ||
		autoSess.OriginAutomationID == nil || *autoSess.OriginAutomationID != autoID ||
		autoSess.OriginAutomationName == nil || *autoSess.OriginAutomationName != "Release Guard" {
		t.Fatalf("expected automation origin hydration, got %+v", autoSess)
	}

	// 2. Fork session across bots sets OriginBotID/OriginBotName to source Bot.
	parent, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA,
		Title: "Main Feature",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession parent: %v", err)
	}
	appendTurn(t, fx, parent.ID, "user", "Let's investigate", false)
	forkRes, err := fx.svc.ForkSession(ctx, parent.ID, session.ForkRequest{
		Mode:        session.ForkModeBranch,
		TargetBotID: &fx.botB,
	})
	if err != nil {
		t.Fatalf("ForkSession: %v", err)
	}
	if forkRes.Session.OriginBotID == nil || *forkRes.Session.OriginBotID != fx.botA ||
		forkRes.Session.OriginBotName == nil || *forkRes.Session.OriginBotName != "Alpha" {
		t.Fatalf("expected fork OriginBotID=%s OriginBotName=Alpha, got %+v", fx.botA, forkRes.Session)
	}

	// 3. In-place handover sets OriginBotID to previous owning Bot.
	handoverRes, err := fx.svc.HandoverSession(ctx, parent.ID, session.HandoverRequest{
		TargetBotID:   fx.botB,
		HarnessPolicy: session.HandoverKeepCurrent,
	})
	if err != nil {
		t.Fatalf("HandoverSession in-place: %v", err)
	}
	if handoverRes.Session.BotID != fx.botB ||
		handoverRes.Session.OriginBotID == nil || *handoverRes.Session.OriginBotID != fx.botA {
		t.Fatalf("expected in-place handover BotID=%s OriginBotID=%s, got %+v", fx.botB, fx.botA, handoverRes.Session)
	}

	// 4. Btw side-chats: active + has_active_run, PromoteSession rejects busy run (409 RUN_ACTIVE),
	//    promoted side-chat reports status="promoted", merged side-chat reports status="merged".
	btw1, err := fx.svc.ForkSession(ctx, parent.ID, session.ForkRequest{Mode: session.ForkModeBtw})
	if err != nil {
		t.Fatalf("ForkSession btw1: %v", err)
	}
	btw2, err := fx.svc.ForkSession(ctx, parent.ID, session.ForkRequest{Mode: session.ForkModeBtw})
	if err != nil {
		t.Fatalf("ForkSession btw2: %v", err)
	}

	// Start an active run in btw1.
	if _, err := fx.svc.SendMessage(ctx, btw1.Session.ID, session.MessageIngressRequest{
		Segments: textSegments("side question"),
	}, "btw1-run"); err != nil {
		t.Fatalf("SendMessage btw1: %v", err)
	}
	hBtw1 := <-runner.startedCh

	parentBusy, err := fx.svc.GetSession(ctx, parent.ID)
	if err != nil {
		t.Fatalf("GetSession parent while btw1 busy: %v", err)
	}
	sideMap := make(map[string]session.SideChatSummary, len(parentBusy.SideChats))
	for _, sc := range parentBusy.SideChats {
		sideMap[sc.ID] = sc
	}
	if sideMap[btw1.Session.ID].Status != "active" || !sideMap[btw1.Session.ID].HasActiveRun {
		t.Fatalf("expected btw1 status=active has_active_run=true, got %+v", sideMap[btw1.Session.ID])
	}
	if sideMap[btw2.Session.ID].Status != "active" || sideMap[btw2.Session.ID].HasActiveRun {
		t.Fatalf("expected btw2 status=active has_active_run=false, got %+v", sideMap[btw2.Session.ID])
	}

	// PromoteSession MUST reject busy btw1 with errno.ResourceBusy (409).
	if _, err := fx.svc.PromoteSession(ctx, btw1.Session.ID, session.PromoteSessionRequest{}); !errors.Is(err, errno.ResourceBusy) {
		t.Fatalf("expected errno.ResourceBusy when promoting busy btw1, got %v", err)
	}

	// Release btw1 run and wait for completion, then promote btw1 and merge btw2.
	hBtw1.releaseCh <- scheduler.RunOutcome{Status: scheduler.RunStatusCompleted, AssistantText: "side answer"}
	if err := fx.svc.Scheduler().WaitActiveRun(ctx, btw1.Session.ID); err != nil {
		t.Fatalf("WaitActiveRun btw1: %v", err)
	}

	if _, err := fx.svc.PromoteSession(ctx, btw1.Session.ID, session.PromoteSessionRequest{}); err != nil {
		t.Fatalf("PromoteSession btw1 after idle: %v", err)
	}
	appendTurn(t, fx, btw2.Session.ID, "user", "quick check", false)
	appendTurn(t, fx, btw2.Session.ID, "assistant", "checked", false)
	if _, err := fx.svc.MergeSideChat(ctx, parent.ID, btw2.Session.ID, session.MergeSideChatRequest{}); err != nil {
		t.Fatalf("MergeSideChat btw2: %v", err)
	}

	parentAfter, err := fx.svc.GetSession(ctx, parent.ID)
	if err != nil {
		t.Fatalf("GetSession parent after promote+merge: %v", err)
	}
	sideAfter := make(map[string]session.SideChatSummary, len(parentAfter.SideChats))
	for _, sc := range parentAfter.SideChats {
		sideAfter[sc.ID] = sc
	}
	if sideAfter[btw1.Session.ID].Status != "promoted" || sideAfter[btw1.Session.ID].HasActiveRun {
		t.Fatalf("expected btw1 status=promoted has_active_run=false, got %+v", sideAfter[btw1.Session.ID])
	}
	if sideAfter[btw2.Session.ID].Status != "merged" || sideAfter[btw2.Session.ID].HasActiveRun {
		t.Fatalf("expected btw2 status=merged has_active_run=false, got %+v", sideAfter[btw2.Session.ID])
	}
}

func TestSchedulerSteerNodeIDAndQueuedWorkItemWakeCallback(t *testing.T) {
	ctx := context.Background()
	runner := newFakeRunnerPort(true)
	fx := newTestFixture(t, runner, nil)

	type wakeNotice struct {
		commentID string
		sessionID string
		nodeID    string
		runID     string
	}
	var (
		mu      sync.Mutex
		notices []wakeNotice
		doneCh  = make(chan wakeNotice, 4)
	)
	fx.svc.Scheduler().SetOnWorkItemWakePersisted(func(_ context.Context, commentID, sessionID, nodeID string, runID *string) {
		rid := ""
		if runID != nil {
			rid = *runID
		}
		n := wakeNotice{commentID: commentID, sessionID: sessionID, nodeID: nodeID, runID: rid}
		mu.Lock()
		notices = append(notices, n)
		mu.Unlock()
		doneCh <- n
	})

	sess, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID:     fx.botA,
		HarnessID: harnessPtr(sse.HarnessClaude),
		Title:     "Steer and Queued Wake",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// Start active run #1.
	first, err := fx.svc.SendMessage(ctx, sess.ID, session.MessageIngressRequest{
		Segments: textSegments("initial run"),
	}, "run-1")
	if err != nil || first.NodeID == nil || *first.NodeID == "" {
		t.Fatalf("SendMessage #1: res=%+v err=%v", first, err)
	}
	h1 := <-runner.startedCh

	// 1. Live steer MUST populate RunSubmissionResult.NodeID immediately!
	steered, err := fx.svc.SendMessage(ctx, sess.ID, session.MessageIngressRequest{
		Segments:     textSegments("live steer input"),
		DeliveryMode: scheduler.DeliverySteer,
	}, "steer-1")
	if err != nil {
		t.Fatalf("SendMessage steer: %v", err)
	}
	if steered.Disposition != scheduler.DispositionSteered || steered.NodeID == nil || *steered.NodeID == "" {
		t.Fatalf("expected live steer to return persisted NodeID, got %+v", steered)
	}
	<-h1.steerCh

	// 2. Queued work item wake turns (`wiask:` and `wicmt:` prefixes) must trigger
	//    OnWorkItemWakePersisted once run #1 ends and the queue drains into run #2.
	for _, cid := range []string{"wiask:wicmt_ask_99", "wicmt:wicmt_note_100"} {
		partsRaw, _ := json.Marshal([]map[string]string{{"type": "input_text", "text": "wake " + cid}})
		var parts []json.RawMessage
		_ = json.Unmarshal(partsRaw, &parts)
		qRes, qErr := fx.svc.Scheduler().SubmitMessage(ctx, sess.ID, scheduler.RunInputItem{
			InputID:    cid,
			Text:       "wake " + cid,
			Parts:      parts,
			SourceKind: "work_item_comment",
		}, scheduler.DeliveryQueue, "user", nil)
		if qErr != nil || qRes.Disposition != scheduler.DispositionQueued {
			t.Fatalf("enqueue %s: res=%+v err=%v", cid, qRes, qErr)
		}
	}

	// Complete run #1 so the scheduler drains queued items into run #2.
	h1.releaseCh <- scheduler.RunOutcome{Status: scheduler.RunStatusCompleted, AssistantText: "done 1"}
	h2 := <-runner.startedCh

	gotByComment := make(map[string]wakeNotice, 2)
	for range 2 {
		select {
		case n := <-doneCh:
			gotByComment[n.commentID] = n
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for OnWorkItemWakePersisted callbacks; received %+v", gotByComment)
		}
	}
	for _, wantCmt := range []string{"wicmt_ask_99", "wicmt_note_100"} {
		n, ok := gotByComment[wantCmt]
		if !ok || n.sessionID != sess.ID || n.nodeID == "" || n.runID != h2.RunID() {
			t.Fatalf("unexpected async wake callback for %s: %+v (want runID=%s)", wantCmt, n, h2.RunID())
		}
	}
	h2.releaseCh <- scheduler.RunOutcome{Status: scheduler.RunStatusCompleted, AssistantText: "done 2"}
	if err := fx.svc.Scheduler().WaitActiveRun(ctx, sess.ID); err != nil {
		t.Fatalf("WaitActiveRun sess: %v", err)
	}
}

func TestLazyPreviewWindow32AndEmptyPreviewNegativeCache(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t, nil, nil)

	// 1. Tool-heavy session: visible assistant message followed by 15 reasoning/function_call items
	//    exceeds the old rn_all <= 8 window and MUST still be recovered by rn_all <= 32.
	toolHeavy, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA,
		Title: "Tool Heavy Session",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession toolHeavy: %v", err)
	}
	appendTurn(t, fx, toolHeavy.ID, "user", "Run deep scan", false)
	appendTurn(t, fx, toolHeavy.ID, "assistant", "Visible assistant summary before tools.", false)
	for i := range 15 {
		if _, err := fx.svc.Journal().AppendReasoning(ctx, sessjournal.AppendReasoningParams{
			SessionID:   toolHeavy.ID,
			SummaryText: "step reasoning",
		}); err != nil {
			t.Fatalf("AppendReasoning #%d: %v", i, err)
		}
	}
	if _, err := fx.db.WriterQuery.Session.WithContext(ctx).
		Where(fx.db.WriterQuery.Session.ID.Eq(toolHeavy.ID)).
		Update(fx.db.WriterQuery.Session.LastMessagePreview, ""); err != nil {
		t.Fatalf("clear toolHeavy preview: %v", err)
	}

	gotHeavy, err := fx.svc.GetSession(ctx, toolHeavy.ID)
	if err != nil {
		t.Fatalf("GetSession toolHeavy: %v", err)
	}
	if gotHeavy.LastMessagePreview != "Visible assistant summary before tools." {
		t.Fatalf("expected rn_all <= 32 lazy backfill to recover assistant preview, got %q", gotHeavy.LastMessagePreview)
	}

	// 2. Non-text-only session (latest_seq > 0 with only reasoning items):
	//    first GetSession scans and marks the negative cache at latest_seq;
	//    once a visible dialogue message advances latest_seq, cache is invalidated and preview populates.
	noText, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA,
		Title: "Non-Text Only Session",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession noText: %v", err)
	}
	if _, err := fx.svc.Journal().AppendReasoning(ctx, sessjournal.AppendReasoningParams{
		SessionID:   noText.ID,
		SummaryText: "silent thinking",
	}); err != nil {
		t.Fatalf("AppendReasoning noText: %v", err)
	}
	gotEmpty, err := fx.svc.GetSession(ctx, noText.ID)
	if err != nil {
		t.Fatalf("GetSession noText: %v", err)
	}
	if gotEmpty.LastMessagePreview != "" {
		t.Fatalf("expected empty preview for non-text session, got %q", gotEmpty.LastMessagePreview)
	}
	if !fx.svc.Journal().HasNoPreviewAtSeq(noText.ID, gotEmpty.LatestSeq) {
		t.Fatalf("expected negative cache marked for (%s, seq=%d)", noText.ID, gotEmpty.LatestSeq)
	}

	// Appending visible dialogue invalidates negative cache and updates preview cleanly.
	appendTurn(t, fx, noText.ID, "assistant", "Now visible.", false)
	if fx.svc.Journal().HasNoPreviewAtSeq(noText.ID, gotEmpty.LatestSeq) {
		t.Fatalf("expected negative cache invalidated after visible dialogue append")
	}
	gotVisible, err := fx.svc.GetSession(ctx, noText.ID)
	if err != nil || gotVisible.LastMessagePreview != "Now visible." {
		t.Fatalf("expected preview='Now visible.', got %+v err=%v", gotVisible, err)
	}
}

func equalInt64Slice(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

package workitem_test

import (
	"context"
	"strings"
	"testing"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
)

func collectSystemBodies(ctx context.Context, t *testing.T, fx *testFixture, itemID string) []string {
	t.Helper()
	page, err := fx.svc.ListComments(ctx, itemID, "", 100)
	if err != nil {
		t.Fatalf("ListComments(%s): %v", itemID, err)
	}
	var out []string
	for _, c := range page.Items {
		if c.AuthorKind == workitem.CommentAuthorSystem {
			if c.Kind != workitem.CommentKindStatusChange {
				t.Fatalf("system comment %s kind = %q, want %q", c.ID, c.Kind, workitem.CommentKindStatusChange)
			}
			if len(c.Attachments) != 0 {
				t.Fatalf("system comment %s attachments = %v, want empty", c.ID, c.Attachments)
			}
			out = append(out, c.Body)
		}
	}
	return out
}

func assertExactStringSlice(t *testing.T, label string, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s len = %d, want %d\ngot:  %#v\nwant: %#v", label, len(got), len(want), got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%s[%d] = %q, want %q\ngot:  %#v\nwant: %#v", label, i, got[i], want[i], got, want)
		}
	}
}

func TestWorkItemAutoLifecycleStatusOwnerShareAndLinkEvents(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t)

	scopeA := workitem.InternalCallerScope{RunID: "run_lc_1", SessionID: fx.sessA, BotID: fx.botA}
	originA := fx.botA
	item, err := fx.svc.InternalCreateItem(ctx, scopeA, workitem.CreateInput{
		OwnerBotID:  fx.botA,
		OriginBotID: &originA,
		SessionID:   &fx.sessA,
		Title:       "Auto lifecycle timeline test",
		Status:      workitem.StatusPlanned,
	})
	if err != nil {
		t.Fatalf("InternalCreateItem: %v", err)
	}

	// Title-only edit must produce zero system timeline comments.
	newTitle := "Auto lifecycle timeline test (renamed)"
	if _, err := fx.svc.InternalUpdateItem(ctx, scopeA, item.ID, workitem.UpdateInput{
		AutoRevision: true,
		Title:        &newTitle,
	}); err != nil {
		t.Fatalf("title-only update: %v", err)
	}
	assertExactStringSlice(t, "after title-only edit", collectSystemBodies(ctx, t, fx, item.ID), nil)

	// 1. Regular status transitions & waiting-note updates (dedup identical no-ops).
	stInProg := workitem.StatusInProgress
	if _, err := fx.svc.InternalUpdateItem(ctx, scopeA, item.ID, workitem.UpdateInput{
		AutoRevision: true,
		Status:       &stInProg,
	}); err != nil {
		t.Fatalf("planned -> in_progress: %v", err)
	}

	stWaiting := workitem.StatusWaiting
	note1 := "等待 PR #369 流水线完成"
	if _, err := fx.svc.InternalUpdateItem(ctx, scopeA, item.ID, workitem.UpdateInput{
		AutoRevision:   true,
		Status:         &stWaiting,
		SetWaitingNote: true,
		WaitingNote:    &note1,
	}); err != nil {
		t.Fatalf("in_progress -> waiting: %v", err)
	}
	// Identical waiting status + waiting_note must be a no-op (zero duplicate).
	if _, err := fx.svc.InternalUpdateItem(ctx, scopeA, item.ID, workitem.UpdateInput{
		AutoRevision:   true,
		Status:         &stWaiting,
		SetWaitingNote: true,
		WaitingNote:    &note1,
	}); err != nil {
		t.Fatalf("duplicate waiting update: %v", err)
	}
	// Updating waiting_note while remaining in waiting records the updated reason.
	note2 := "等待独立审查复核"
	if _, err := fx.svc.InternalUpdateItem(ctx, scopeA, item.ID, workitem.UpdateInput{
		AutoRevision:   true,
		SetWaitingNote: true,
		WaitingNote:    &note2,
	}); err != nil {
		t.Fatalf("waiting note update: %v", err)
	}

	// 2. Owner reassignment (pure Bot names, zero "@" prefix).
	if _, err := fx.svc.InternalUpdateItem(ctx, scopeA, item.ID, workitem.UpdateInput{
		AutoRevision: true,
		OwnerBotID:   &fx.botB,
	}); err != nil {
		t.Fatalf("owner change Alpha -> Beta: %v", err)
	}
	// Same owner no-op must not record a duplicate.
	if _, err := fx.svc.InternalUpdateItem(ctx, scopeA, item.ID, workitem.UpdateInput{
		AutoRevision: true,
		OwnerBotID:   &fx.botB,
	}); err != nil {
		t.Fatalf("same owner no-op: %v", err)
	}

	// 3. Collaborator share & unshare (idempotent no-ops produce zero duplicates).
	if _, err := fx.svc.InternalShareItem(ctx, scopeA, item.ID, fx.botC, workitem.ShareAccessRead); err != nil {
		t.Fatalf("share read: %v", err)
	}
	if _, err := fx.svc.InternalShareItem(ctx, scopeA, item.ID, fx.botC, workitem.ShareAccessRead); err != nil {
		t.Fatalf("idempotent re-share read: %v", err)
	}
	if _, err := fx.svc.InternalShareItem(ctx, scopeA, item.ID, fx.botC, workitem.ShareAccessWrite); err != nil {
		t.Fatalf("upgrade share to write: %v", err)
	}
	if _, err := fx.svc.InternalShareItem(ctx, scopeA, item.ID, fx.botC, workitem.ShareAccessWrite); err != nil {
		t.Fatalf("idempotent re-share write: %v", err)
	}
	if _, unshared, err := fx.svc.InternalUnshareItem(ctx, scopeA, item.ID, fx.botC); err != nil || !unshared {
		t.Fatalf("unshare Gamma: unshared=%v err=%v", unshared, err)
	}
	if _, unshared, err := fx.svc.InternalUnshareItem(ctx, scopeA, item.ID, fx.botC); err != nil || unshared {
		t.Fatalf("idempotent second unshare: unshared=%v err=%v", unshared, err)
	}

	// 4. External links add & remove (idempotent dedup, inbox_item excluded).
	prLink, err := fx.svc.AddLink(ctx, item.ID, workitem.CreateLinkInput{
		LinkKind:  workitem.LinkKindGitHubPR,
		TargetRef: "LunaY77/ello#367",
		Label:     "PR #367",
	})
	if err != nil {
		t.Fatalf("AddLink PR: %v", err)
	}
	// Idempotent duplicate AddLink returns same link ID and writes zero duplicate comment.
	prLinkDup, err := fx.svc.AddLink(ctx, item.ID, workitem.CreateLinkInput{
		LinkKind:  workitem.LinkKindGitHubPR,
		TargetRef: "lunay77/ello#367",
		Label:     "PR #367",
	})
	if err != nil || prLinkDup.ID != prLink.ID {
		t.Fatalf("idempotent duplicate AddLink PR: got %+v want %s err=%v", prLinkDup, prLink.ID, err)
	}
	urlLink, err := fx.svc.AddLink(ctx, item.ID, workitem.CreateLinkInput{
		LinkKind:  workitem.LinkKindURL,
		TargetRef: "https://example.com/design",
		Label:     "技术规格",
	})
	if err != nil {
		t.Fatalf("AddLink URL: %v", err)
	}
	if err := fx.svc.DeleteLink(ctx, item.ID, urlLink.ID); err != nil {
		t.Fatalf("DeleteLink URL: %v", err)
	}

	// Done -> Reopen (strictly 1 entry for reopen) -> Cancelled with cancel_reason.
	stDone := workitem.StatusDone
	doneView, err := fx.svc.UpdateItem(ctx, item.ID, workitem.UpdateInput{
		AutoRevision: true,
		Status:       &stDone,
	})
	if err != nil {
		t.Fatalf("waiting -> done: %v", err)
	}
	reopenedView, err := fx.svc.UpdateItem(ctx, item.ID, workitem.UpdateInput{
		ExpectedRevision: doneView.Revision,
		Status:           &stInProg,
		AllowReopen:      true,
	})
	if err != nil {
		t.Fatalf("done -> in_progress reopen: %v", err)
	}
	stCancelled := workitem.StatusCancelled
	cancelReason := "方案合并至其他工作项"
	if _, err := fx.svc.UpdateItem(ctx, item.ID, workitem.UpdateInput{
		ExpectedRevision: reopenedView.Revision,
		Status:           &stCancelled,
		CancelReason:     &cancelReason,
	}); err != nil {
		t.Fatalf("in_progress -> cancelled: %v", err)
	}

	want := []string{
		"状态由 已规划 变更为 进行中",
		"状态变更为 等待中：等待 PR #369 流水线完成",
		"状态变更为 等待中：等待独立审查复核",
		"负责人由 Alpha 变更为 Beta",
		"已共享给 Gamma（只读）",
		"已共享给 Gamma（可写）",
		"已取消对 Gamma 的共享",
		"已关联 PR：LunaY77/ello#367",
		"已关联 链接：技术规格",
		"已移除关联：技术规格",
		"状态变更为 已完成",
		"已重新开启为进行中",
		"状态变更为 已取消：方案合并至其他工作项",
	}
	assertExactStringSlice(t, "lifecycle system events", collectSystemBodies(ctx, t, fx, item.ID), want)
}

func TestWorkItemAskLifecycleDedupAndSystemEventOutbox(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t)

	scopeA := workitem.InternalCallerScope{RunID: "run_ask_dedup", SessionID: fx.sessA, BotID: fx.botA}
	originA := fx.botA
	item, err := fx.svc.InternalCreateItem(ctx, scopeA, workitem.CreateInput{
		OwnerBotID:  fx.botA,
		OriginBotID: &originA,
		SessionID:   &fx.sessA,
		Title:       "Ask dedup check",
		Status:      workitem.StatusInProgress,
	})
	if err != nil {
		t.Fatalf("InternalCreateItem: %v", err)
	}

	// 1. AskOnWorkItem creates kind="ask" + internal inbox_item link, with ZERO extra status_change or link event.
	ask1, err := fx.svc.AskOnWorkItem(ctx, scopeA, workitem.AskOnWorkItemInput{
		ItemID:   &item.ID,
		Question: "确认是否进入发布？",
		Options:  []workitem.AskOption{{ID: "opt_1", Label: "确认"}},
	}, nil)
	if err != nil {
		t.Fatalf("AskOnWorkItem #1: %v", err)
	}
	assertExactStringSlice(t, "after AskOnWorkItem", collectSystemBodies(ctx, t, fx, item.ID), nil)

	// 2. Answering ask1 produces strictly 1 Chinese system event.
	if _, err := fx.svc.AddComment(ctx, item.ID, workitem.CreateCommentInput{
		AuthorKind:       workitem.CommentAuthorUser,
		ReplyToAskID:     &ask1.Comment.ID,
		SelectedOptionID: strPtr("opt_1"),
	}); err != nil {
		t.Fatalf("answer ask1: %v", err)
	}
	assertExactStringSlice(t, "after answer", collectSystemBodies(ctx, t, fx, item.ID), []string{
		"已回答提问，恢复为进行中",
	})

	// 3. AskNeedsYou (public) + dismiss via ResolveChoiceInbox produces strictly 1 Chinese system event.
	cur, err := fx.svc.GetItem(ctx, item.ID)
	if err != nil {
		t.Fatalf("GetItem: %v", err)
	}
	ask2, err := fx.svc.AskNeedsYou(ctx, item.ID, workitem.AskNeedsYouInput{
		ExpectedRevision: cur.Revision,
		Question:         "是否补充回滚预案？",
		Options:          []inbox.ChoiceOption{{ID: "opt_1", Label: "需要"}},
	})
	if err != nil {
		t.Fatalf("AskNeedsYou: %v", err)
	}
	if _, err := fx.svc.ResolveChoiceInbox(ctx, fx.inbSvc, ask2.InboxItem.ID, inbox.ResolveInput{
		Decision: "dismiss",
	}, nil); err != nil {
		t.Fatalf("dismiss ask2: %v", err)
	}

	// 4. AskOnWorkItem + CancelAsk produces strictly 1 Chinese system event.
	ask3, err := fx.svc.AskOnWorkItem(ctx, scopeA, workitem.AskOnWorkItemInput{
		ItemID:   &item.ID,
		Question: "需要人工介入吗？",
	}, nil)
	if err != nil {
		t.Fatalf("AskOnWorkItem #3: %v", err)
	}
	if _, err := fx.svc.CancelAsk(ctx, scopeA, ask3.InboxItem.ID, nil, nil); err != nil {
		t.Fatalf("CancelAsk: %v", err)
	}

	// 5. Standalone RecordSystemEvent writes comment, bumps revision/updated_at, and emits work_item Outbox event.
	beforeDetail, err := fx.svc.GetItem(ctx, item.ID)
	if err != nil {
		t.Fatalf("GetItem before RecordSystemEvent: %v", err)
	}
	var outboxBefore int64
	if err := fx.db.ReaderDB.WithContext(ctx).Model(&model.ChangeEvent{}).
		Where("entity = ? AND entity_id = ?", "work_item", item.ID).
		Count(&outboxBefore).Error; err != nil {
		t.Fatalf("count outbox before: %v", err)
	}
	if err := fx.svc.RecordSystemEvent(ctx, item.ID, "开始监听 PR LunaY77/ello#369"); err != nil {
		t.Fatalf("RecordSystemEvent: %v", err)
	}
	afterDetail, err := fx.svc.GetItem(ctx, item.ID)
	if err != nil {
		t.Fatalf("GetItem after RecordSystemEvent: %v", err)
	}
	if afterDetail.Revision != beforeDetail.Revision+1 {
		t.Fatalf("expected revision %d -> %d, got %d", beforeDetail.Revision, beforeDetail.Revision+1, afterDetail.Revision)
	}
	var outboxAfter int64
	if err := fx.db.ReaderDB.WithContext(ctx).Model(&model.ChangeEvent{}).
		Where("entity = ? AND entity_id = ?", "work_item", item.ID).
		Count(&outboxAfter).Error; err != nil {
		t.Fatalf("count outbox after: %v", err)
	}
	if outboxAfter != outboxBefore+1 {
		t.Fatalf("expected 1 new work_item outbox event, got %d -> %d", outboxBefore, outboxAfter)
	}

	assertExactStringSlice(t, "ask + standalone events", collectSystemBodies(ctx, t, fx, item.ID), []string{
		"已回答提问，恢复为进行中",
		"已忽略提问，恢复为进行中",
		"提问已取消",
		"开始监听 PR LunaY77/ello#369",
	})
}

func TestWorkItemForceDoneWritesSingleSystemEvent(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t)

	item, err := fx.svc.CreateItem(ctx, workitem.CreateInput{
		OwnerBotID: fx.botA,
		Title:      "Force done single event",
		Status:     workitem.StatusInProgress,
	})
	if err != nil {
		t.Fatalf("CreateItem: %v", err)
	}
	stDone := workitem.StatusDone
	reason := "人工确认紧急放行"
	if _, err := fx.svc.UpdateItem(ctx, item.ID, workitem.UpdateInput{
		ExpectedRevision: item.Revision,
		Status:           &stDone,
		Force:            true,
		ForceReason:      &reason,
	}); err != nil {
		t.Fatalf("force done: %v", err)
	}
	got := collectSystemBodies(ctx, t, fx, item.ID)
	if len(got) != 1 || !strings.Contains(got[0], "已完成") || !strings.Contains(got[0], reason) {
		t.Fatalf("expected strictly 1 force-done system comment containing reason, got %#v", got)
	}
}

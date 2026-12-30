package workitem_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type captureWakePort struct {
	wakes []workitem.CommentWakeRequest
}

func (p *captureWakePort) WakeSession(_ context.Context, req workitem.CommentWakeRequest) (workitem.CommentWakeResult, error) {
	p.wakes = append(p.wakes, req)
	return workitem.CommentWakeResult{SessionID: req.SessionID}, nil
}

func TestParallelAsksCoexistByDefaultAndExplicitReplace(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t)
	scopeA := workitem.InternalCallerScope{RunID: "run_a", SessionID: fx.sessA, BotID: fx.botA}

	item, err := fx.svc.InternalCreateItem(ctx, scopeA, workitem.CreateInput{
		OwnerBotID: fx.botA,
		Title:      "Parallel Ask Deliverable",
		SessionID:  &fx.sessA,
	})
	if err != nil {
		t.Fatalf("InternalCreateItem: %v", err)
	}

	// 1. Two sequential asks on the same work item coexist as pending by default.
	ask1, err := fx.svc.AskOnWorkItem(ctx, scopeA, workitem.AskOnWorkItemInput{
		ItemID:   &item.ID,
		Question: "数据库迁移采用方案 A 还是方案 B？",
		Options:  []workitem.AskOption{{ID: "a", Label: "方案 A"}, {ID: "b", Label: "方案 B"}},
	}, nil)
	if err != nil {
		t.Fatalf("ask1: %v", err)
	}
	ask2, err := fx.svc.AskOnWorkItem(ctx, scopeA, workitem.AskOnWorkItemInput{
		ItemID:   &item.ID,
		Question: "是否同步开启只读副本校验？",
		Options:  []workitem.AskOption{{ID: "yes", Label: "开启"}, {ID: "no", Label: "跳过"}},
	}, nil)
	if err != nil {
		t.Fatalf("ask2: %v", err)
	}
	if ask2.ReplacedInboxItemID != nil {
		t.Fatalf("default ask must not supersede prior ask, got replaced=%q", *ask2.ReplacedInboxItemID)
	}

	inb1, err := fx.inbSvc.GetItem(ctx, ask1.InboxItem.ID)
	if err != nil {
		t.Fatalf("get ask1: %v", err)
	}
	inb2, err := fx.inbSvc.GetItem(ctx, ask2.InboxItem.ID)
	if err != nil {
		t.Fatalf("get ask2: %v", err)
	}
	if inb1.State != inbox.StatePending || inb2.State != inbox.StatePending {
		t.Fatalf("expected both asks pending, got ask1=%q ask2=%q", inb1.State, inb2.State)
	}

	// 2. Explicit ReplaceInboxItemID supersedes ONLY the named target ask.
	ask3, err := fx.svc.AskOnWorkItem(ctx, scopeA, workitem.AskOnWorkItemInput{
		ItemID:             &item.ID,
		Question:           "数据库迁移更新为方案 C？",
		Options:            []workitem.AskOption{{ID: "c", Label: "方案 C"}},
		ReplaceInboxItemID: &ask1.InboxItem.ID,
	}, nil)
	if err != nil {
		t.Fatalf("ask3 replace ask1: %v", err)
	}
	if ask3.ReplacedInboxItemID == nil || *ask3.ReplacedInboxItemID != ask1.InboxItem.ID {
		t.Fatalf("expected replaced_inbox_item_id=%q, got %v", ask1.InboxItem.ID, ask3.ReplacedInboxItemID)
	}
	inb1After, _ := fx.inbSvc.GetItem(ctx, ask1.InboxItem.ID)
	inb2After, _ := fx.inbSvc.GetItem(ctx, ask2.InboxItem.ID)
	inb3After, _ := fx.inbSvc.GetItem(ctx, ask3.InboxItem.ID)
	if inb1After.State != inbox.StateSuperseded {
		t.Fatalf("expected replaced ask1 superseded, got %q", inb1After.State)
	}
	if inb2After.State != inbox.StatePending || inb3After.State != inbox.StatePending {
		t.Fatalf("expected ask2 and ask3 pending, got ask2=%q ask3=%q", inb2After.State, inb3After.State)
	}

	// 3. Resolving ONE of two coexisting pending asks keeps the work item in needs_you;
	//    resolving the final pending ask transitions the work item back to in_progress.
	if _, err := fx.svc.ResolveChoiceInbox(ctx, fx.inbSvc, ask2.InboxItem.ID, inbox.ResolveInput{
		Decision: inbox.ChoiceResolutionDecision{SelectedOptionIDs: []string{"yes"}},
	}, nil); err != nil {
		t.Fatalf("resolve ask2: %v", err)
	}
	midItem, err := fx.svc.GetItem(ctx, item.ID)
	if err != nil {
		t.Fatalf("GetItem after resolving ask2: %v", err)
	}
	if midItem.Status != workitem.StatusNeedsYou {
		t.Fatalf("expected work item to stay needs_you while ask3 is still pending, got %q", midItem.Status)
	}
	if _, err := fx.svc.ResolveChoiceInbox(ctx, fx.inbSvc, ask3.InboxItem.ID, inbox.ResolveInput{
		Decision: inbox.ChoiceResolutionDecision{SelectedOptionIDs: []string{"c"}},
	}, nil); err != nil {
		t.Fatalf("resolve ask3: %v", err)
	}
	doneAskItem, err := fx.svc.GetItem(ctx, item.ID)
	if err != nil {
		t.Fatalf("GetItem after resolving final ask3: %v", err)
	}
	if doneAskItem.Status != workitem.StatusInProgress {
		t.Fatalf("expected work item in_progress after resolving all asks, got %q", doneAskItem.Status)
	}
}

func TestReplaceInboxItemIDCrossBotForbiddenAndOmittedItemID(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t)
	scopeA := workitem.InternalCallerScope{RunID: "run_a", SessionID: fx.sessA, BotID: fx.botA}
	scopeB := workitem.InternalCallerScope{RunID: "run_b", SessionID: fx.sessB, BotID: fx.botB}

	// Create shared work item with write access for botB.
	item, err := fx.svc.InternalCreateItem(ctx, scopeA, workitem.CreateInput{
		OwnerBotID: fx.botA,
		Title:      "Shared Ask Ownership Guard",
		SessionID:  &fx.sessA,
	})
	if err != nil {
		t.Fatalf("create shared item: %v", err)
	}
	if _, err := fx.svc.InternalShareItem(ctx, scopeA, item.ID, fx.botB, workitem.ShareAccessWrite); err != nil {
		t.Fatalf("share item with botB: %v", err)
	}

	// Bot A raises askA.
	askA, err := fx.svc.AskOnWorkItem(ctx, scopeA, workitem.AskOnWorkItemInput{
		ItemID:   &item.ID,
		Question: "Bot A 的待拍板问题",
		Options:  []workitem.AskOption{{ID: "ok", Label: "确认"}},
	}, nil)
	if err != nil {
		t.Fatalf("askA: %v", err)
	}

	// 1. Bot B MUST NOT supersede Bot A's inbox item (with item_id OR without item_id) -> 403 auth.forbidden.
	if _, err := fx.svc.AskOnWorkItem(ctx, scopeB, workitem.AskOnWorkItemInput{
		ItemID:             &item.ID,
		Question:           "Bot B 越权覆盖",
		Options:            []workitem.AskOption{{ID: "x", Label: "X"}},
		ReplaceInboxItemID: &askA.InboxItem.ID,
	}, nil); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("cross-bot replace with item_id err = %v, want 403 errno.AuthForbidden", err)
	}
	if _, err := fx.svc.AskOnWorkItem(ctx, scopeB, workitem.AskOnWorkItemInput{
		Question:           "Bot B 省略 item_id 越权覆盖",
		Options:            []workitem.AskOption{{ID: "x", Label: "X"}},
		ReplaceInboxItemID: &askA.InboxItem.ID,
	}, nil); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("cross-bot replace without item_id err = %v, want 403 errno.AuthForbidden", err)
	}
	askAAfterAttack, err := fx.inbSvc.GetItem(ctx, askA.InboxItem.ID)
	if err != nil || askAAfterAttack.State != inbox.StatePending {
		t.Fatalf("askA must remain pending after cross-bot attack, got %+v err=%v", askAAfterAttack, err)
	}

	// 2. Omitting item_id with a nonexistent replace_inbox_item_id returns 404 (never creates a duplicate work item).
	missingID := "inb_missing_target"
	itemsBefore, err := fx.db.ReaderQuery.WorkItem.WithContext(ctx).Count()
	if err != nil {
		t.Fatalf("count items before: %v", err)
	}
	if _, err := fx.svc.AskOnWorkItem(ctx, scopeA, workitem.AskOnWorkItemInput{
		Question:           "替换不存在的卡片",
		Options:            []workitem.AskOption{{ID: "ok", Label: "确认"}},
		ReplaceInboxItemID: &missingID,
	}, nil); !errors.Is(err, errno.NotFound) {
		t.Fatalf("replace nonexistent without item_id err = %v, want 404 errno.NotFound", err)
	}
	itemsAfterMissing, _ := fx.db.ReaderQuery.WorkItem.WithContext(ctx).Count()
	if itemsAfterMissing != itemsBefore {
		t.Fatalf("failed replace created orphan work item: before=%d after=%d", itemsBefore, itemsAfterMissing)
	}

	// 3. Omitting item_id with Bot A's own bound replace_inbox_item_id auto-resolves the existing work item
	//    and replaces askA cleanly without creating a duplicate work item.
	replaced, err := fx.svc.AskOnWorkItem(ctx, scopeA, workitem.AskOnWorkItemInput{
		Question:           "Bot A 更新自己的问题",
		Options:            []workitem.AskOption{{ID: "updated", Label: "更新版"}},
		ReplaceInboxItemID: &askA.InboxItem.ID,
	}, nil)
	if err != nil {
		t.Fatalf("own replace without item_id failed: %v", err)
	}
	if replaced.Item.ID != item.ID || replaced.ReplacedInboxItemID == nil || *replaced.ReplacedInboxItemID != askA.InboxItem.ID {
		t.Fatalf("unexpected auto-bound replace result: item=%q replaced=%v", replaced.Item.ID, replaced.ReplacedInboxItemID)
	}
	itemsAfterOwn, _ := fx.db.ReaderQuery.WorkItem.WithContext(ctx).Count()
	if itemsAfterOwn != itemsBefore {
		t.Fatalf("auto-bound replace created duplicate work item: before=%d after=%d", itemsBefore, itemsAfterOwn)
	}
}

func TestDepthTwoAskColdWakePriorityAndTerminalParentProtection(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t)
	wakePort := &captureWakePort{}
	fx.svc.SetCommentWakePort(wakePort)

	// Seed a depth=2 child session under botA whose parent is sessA.
	now := fx.db.NowISO()
	childSessID := constants.MustNewPrefixedID(constants.PrefixSession)
	if err := fx.db.WriterQuery.Session.WithContext(ctx).Create(&model.Session{
		ID:              childSessID,
		SessionKind:     "delegation",
		BotID:           fx.botA,
		ParentSessionID: &fx.sessA,
		HarnessID:       "native",
		Title:           "Depth-2 Child Session",
		Revision:        1,
		CreatedAt:       now,
		UpdatedAt:       now,
	}); err != nil {
		t.Fatalf("seed child session: %v", err)
	}

	// Create parent work item bound to sessA, then mark it terminal "done".
	scopeParent := workitem.InternalCallerScope{RunID: "run_parent", SessionID: fx.sessA, BotID: fx.botA}
	parentItem, err := fx.svc.InternalCreateItem(ctx, scopeParent, workitem.CreateInput{
		OwnerBotID: fx.botA,
		Title:      "一级交付任务",
		SessionID:  &fx.sessA,
	})
	if err != nil {
		t.Fatalf("create parent item: %v", err)
	}
	doneStatus := workitem.StatusDone
	updatedParent, err := fx.svc.UpdateItem(ctx, parentItem.ID, workitem.UpdateInput{
		ExpectedRevision: parentItem.Revision,
		Status:           &doneStatus,
	})
	if err != nil || updatedParent.Status != workitem.StatusDone {
		t.Fatalf("mark parent done: item=%+v err=%v", updatedParent, err)
	}

	// Depth-2 child session raises a choice ask linked to the already-done parent item.
	scopeChild := workitem.InternalCallerScope{RunID: "run_child", SessionID: childSessID, BotID: fx.botA}
	childAsk, err := fx.svc.AskOnWorkItem(ctx, scopeChild, workitem.AskOnWorkItemInput{
		ItemID:   &parentItem.ID,
		Question: "二级子任务发现端口冲突，是否改用 18080？",
		Options:  []workitem.AskOption{{ID: "use_18080", Label: "使用 18080"}},
	}, nil)
	if err != nil {
		t.Fatalf("child AskOnWorkItem: %v", err)
	}

	// 1. Terminal parent work item MUST remain "done" and report pending_child_asks_count = 1.
	parentDetail, err := fx.svc.GetItem(ctx, parentItem.ID)
	if err != nil {
		t.Fatalf("GetItem parent: %v", err)
	}
	if parentDetail.Status != workitem.StatusDone {
		t.Fatalf("terminal parent item status reverted to %q, want %q", parentDetail.Status, workitem.StatusDone)
	}
	if parentDetail.PendingChildAsksCount != 1 {
		t.Fatalf("parent detail pending_child_asks_count = %d, want 1", parentDetail.PendingChildAsksCount)
	}
	listed, err := fx.svc.ListItems(ctx, workitem.ListOptions{OwnerBotID: &fx.botA, Limit: 20})
	if err != nil {
		t.Fatalf("ListItems: %v", err)
	}
	foundListed := false
	for _, it := range listed.Items {
		if it.ID == parentItem.ID {
			foundListed = true
			if it.PendingChildAsksCount != 1 {
				t.Fatalf("listed parent pending_child_asks_count = %d, want 1", it.PendingChildAsksCount)
			}
		}
	}
	if !foundListed {
		t.Fatalf("parent item %q missing from ListItems", parentItem.ID)
	}

	// 2. Resolving the choice inbox card MUST cold-wake inbox_item.session_id (childSessID), NOT work_item.session_id (fx.sessA).
	note := "确认使用 18080"
	if _, err := fx.svc.ResolveChoiceInbox(ctx, fx.inbSvc, childAsk.InboxItem.ID, inbox.ResolveInput{
		Decision: inbox.ChoiceResolutionDecision{
			SelectedOptionIDs: []string{"use_18080"},
		},
		Note: &note,
	}, nil); err != nil {
		t.Fatalf("ResolveChoiceInbox: %v", err)
	}
	if len(wakePort.wakes) != 1 {
		t.Fatalf("expected 1 cold wake, got %d (%+v)", len(wakePort.wakes), wakePort.wakes)
	}
	if wakePort.wakes[0].SessionID != childSessID {
		t.Fatalf("cold wake target = %q, want child session %q (must prioritize inbox_item.session_id over work_item.session_id %q)",
			wakePort.wakes[0].SessionID, childSessID, fx.sessA)
	}

	// 3. After resolution, parent remains done and pending_child_asks_count drops back to 0.
	afterDetail, err := fx.svc.GetItem(ctx, parentItem.ID)
	if err != nil {
		t.Fatalf("GetItem after resolve: %v", err)
	}
	if afterDetail.Status != workitem.StatusDone || afterDetail.PendingChildAsksCount != 0 {
		t.Fatalf("after resolve parent status=%q pending_child_asks_count=%d, want done/0",
			afterDetail.Status, afterDetail.PendingChildAsksCount)
	}
}

func TestInboxChineseTitleFormattersAndSourceNodeSeq(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t)

	if got := inbox.FormatChoiceTitle(""); got != "等待你确认事项" {
		t.Fatalf("FormatChoiceTitle empty = %q", got)
	}
	if got := inbox.FormatCmdTitle("bash", "git status --porcelain"); !strings.HasPrefix(got, "请求执行命令：") {
		t.Fatalf("FormatCmdTitle = %q", got)
	}
	if got := inbox.FormatBotOfferTitle("DeployBot"); got != "提议新建 Bot：DeployBot" {
		t.Fatalf("FormatBotOfferTitle = %q", got)
	}
	if got := inbox.FormatSoulEditTitle("DeployBot"); got != "提议更新 DeployBot 人设（SOUL.md）" {
		t.Fatalf("FormatSoulEditTitle = %q", got)
	}
	if got := inbox.FormatMemoryCandidateTitle("release-checklist"); got != "提议晋升长期记忆：release-checklist" {
		t.Fatalf("FormatMemoryCandidateTitle = %q", got)
	}
	if got := inbox.FormatAutomationFailTitle("Nightly CI"); got != "自动化执行异常：Nightly CI" {
		t.Fatalf("FormatAutomationFailTitle = %q", got)
	}
	if got := inbox.FormatOnceWaitFailTitle("PR #42"); got != "等待任务执行异常：PR #42" {
		t.Fatalf("FormatOnceWaitFailTitle = %q", got)
	}

	// Verify InboxItemView hydrates source_node_seq from session_nodes.
	now := fx.db.NowISO()
	nodeID := "node_seq_7"
	if err := fx.db.WriterQuery.SessionNode.WithContext(ctx).Create(&model.SessionNode{
		NodeID:           nodeID,
		SessionID:        fx.sessA,
		Seq:              7,
		Kind:             "system_notice",
		IsOnActiveBranch: 1,
		CreatedAt:        now,
	}); err != nil {
		t.Fatalf("seed session_node: %v", err)
	}
	created, err := fx.inbSvc.CreateItem(ctx, inbox.CreateItemInput{
		Kind:      inbox.KindCmd,
		BotID:     fx.botA,
		SessionID: &fx.sessA,
		Title:     inbox.FormatCmdTitle("bash", "go test ./..."),
		Payload:   []byte(`{"tool":"bash","command_or_args":"go test ./..."}`),
	})
	if err != nil {
		t.Fatalf("CreateItem: %v", err)
	}
	if created.SourceNodeSeq == nil || *created.SourceNodeSeq != 7 {
		t.Fatalf("expected source_node_seq=7, got %v", created.SourceNodeSeq)
	}
	listed, err := fx.inbSvc.ListItems(ctx, inbox.ListOptions{BotID: &fx.botA, Limit: 10})
	if err != nil || len(listed.Items) != 1 || listed.Items[0].SourceNodeSeq == nil || *listed.Items[0].SourceNodeSeq != 7 {
		t.Fatalf("ListItems source_node_seq mismatch: %+v err=%v", listed, err)
	}

	// Verify step 1 never leaks a source_node_seq from another session or an inactive/rewound branch.
	otherNodeID := "node_other_sess_99"
	if err := fx.db.WriterQuery.SessionNode.WithContext(ctx).Create(&model.SessionNode{
		NodeID:           otherNodeID,
		SessionID:        fx.sessA,
		Seq:              99,
		Kind:             "system_notice",
		IsOnActiveBranch: 1,
		CreatedAt:        now,
	}); err != nil {
		t.Fatalf("seed other session node: %v", err)
	}
	if err := fx.db.WriterQuery.SessionNode.WithContext(ctx).Create(&model.SessionNode{
		NodeID:           "node_sessb_inactive_88",
		SessionID:        fx.sessB,
		Seq:              88,
		Kind:             "system_notice",
		IsOnActiveBranch: 0,
		CreatedAt:        now,
	}); err != nil {
		t.Fatalf("seed inactive sessB node: %v", err)
	}
	if err := fx.db.WriterQuery.SessionNode.WithContext(ctx).Create(&model.SessionNode{
		NodeID:           "node_sessb_active_4",
		SessionID:        fx.sessB,
		Seq:              4,
		Kind:             "system_notice",
		IsOnActiveBranch: 1,
		CreatedAt:        now,
	}); err != nil {
		t.Fatalf("seed active sessB node: %v", err)
	}

	scopeB := workitem.InternalCallerScope{RunID: "run_seq_b", SessionID: fx.sessB, BotID: fx.botB}
	wiB, err := fx.svc.InternalCreateItem(ctx, scopeB, workitem.CreateInput{
		OwnerBotID: fx.botB,
		Title:      "跨会话锚点隔离验证",
		SessionID:  &fx.sessB,
	})
	if err != nil {
		t.Fatalf("create wiB: %v", err)
	}
	askB, err := fx.svc.AskOnWorkItem(ctx, scopeB, workitem.AskOnWorkItemInput{
		ItemID:   &wiB.ID,
		Question: "校验仅采用本会话活跃分支序号",
		Options:  []workitem.AskOption{{ID: "ok", Label: "确认"}},
	}, nil)
	if err != nil {
		t.Fatalf("askB: %v", err)
	}
	// Point the ask comment's source_node_id at sessA's node (seq=99).
	if _, err := fx.db.WriterQuery.WorkItemComment.WithContext(ctx).
		Where(fx.db.WriterQuery.WorkItemComment.ID.Eq(askB.Comment.ID)).
		Update(fx.db.WriterQuery.WorkItemComment.SourceNodeID, otherNodeID); err != nil {
		t.Fatalf("update comment source_node_id to cross-session node: %v", err)
	}
	gotB, err := fx.inbSvc.GetItem(ctx, askB.InboxItem.ID)
	if err != nil {
		t.Fatalf("GetItem askB: %v", err)
	}
	if gotB.SourceNodeSeq == nil || *gotB.SourceNodeSeq != 4 {
		t.Fatalf("expected source_node_seq=4 from sessB active branch (not 99 from sessA or 88 from inactive branch), got %v", gotB.SourceNodeSeq)
	}
}

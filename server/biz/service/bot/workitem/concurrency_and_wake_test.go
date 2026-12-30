package workitem_test

import (
	"context"
	"strings"
	"testing"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/pkg/constants"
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
}

package workitem_test

import (
	"context"
	"testing"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/pkg/constants"
)

func TestWorkItemProgressCommentStructuredPersistenceAndValidation(t *testing.T) {
	ctx := context.Background()
	pair, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = pair.Close() })

	now := pair.NowISO()
	botID := constants.MustNewPrefixedID(constants.PrefixBot)
	if err := pair.WriterQuery.Bot.WithContext(ctx).Create(&model.Bot{
		ID: botID, Name: "dev", NameKey: "dev", Enabled: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}

	svc, err := workitem.NewService(pair, t.TempDir(), nil)
	if err != nil {
		t.Fatalf("workitem.NewService: %v", err)
	}
	item, err := svc.CreateItem(ctx, workitem.CreateInput{
		OwnerBotID: botID,
		Title:      "Ship structured progress",
		Status:     workitem.StatusInProgress,
		Priority:   workitem.PriorityP1,
	})
	if err != nil {
		t.Fatalf("CreateItem: %v", err)
	}

	zero := 0
	c0, err := svc.AddComment(ctx, item.ID, workitem.CreateCommentInput{
		AuthorKind: workitem.CommentAuthorUser,
		Kind:       workitem.CommentKindProgress,
		Progress:   &workitem.ProgressPayload{Percent: &zero, Note: "kickoff"},
	})
	if err != nil {
		t.Fatalf("AddComment 0%% progress: %v", err)
	}
	if c0.Kind != workitem.CommentKindProgress || c0.Progress == nil || c0.Progress.Percent == nil || *c0.Progress.Percent != 0 || c0.Progress.Note != "kickoff" {
		t.Fatalf("unexpected 0%% progress comment: %+v", c0)
	}

	mid := 65
	caller := workitem.InternalCallerScope{BotID: botID, SessionID: "sess_1", RunID: "run_1"}
	c1, err := svc.InternalAddCommentWithOptions(ctx, caller, item.ID, workitem.CreateCommentInput{
		Kind:     workitem.CommentKindProgress,
		Progress: &workitem.ProgressPayload{Percent: &mid, Note: "tests green"},
	})
	if err != nil {
		t.Fatalf("InternalAddCommentWithOptions 65%% progress: %v", err)
	}
	if c1.Kind != workitem.CommentKindProgress || c1.Progress == nil || *c1.Progress.Percent != 65 {
		t.Fatalf("unexpected 65%% progress comment: %+v", c1)
	}

	// Reload from DB and verify ListComments projects structured progress fields.
	list, err := svc.ListComments(ctx, item.ID, "", 20)
	if err != nil {
		t.Fatalf("ListComments: %v", err)
	}
	if len(list.Items) != 2 {
		t.Fatalf("expected 2 progress comments, got %d", len(list.Items))
	}
	if list.Items[0].Kind != workitem.CommentKindProgress || list.Items[0].Progress == nil || *list.Items[0].Progress.Percent != 0 {
		t.Fatalf("expected persisted 0%% progress in ListComments[0], got %+v", list.Items[0])
	}
	if list.Items[1].Kind != workitem.CommentKindProgress || list.Items[1].Progress == nil || *list.Items[1].Progress.Percent != 65 {
		t.Fatalf("expected persisted 65%% progress in ListComments[1], got %+v", list.Items[1])
	}

	// Out-of-range percent must fail validation.
	bad := 101
	if _, err := svc.AddComment(ctx, item.ID, workitem.CreateCommentInput{
		AuthorKind: workitem.CommentAuthorUser,
		Kind:       workitem.CommentKindProgress,
		Progress:   &workitem.ProgressPayload{Percent: &bad, Note: "overflow"},
	}); err == nil {
		t.Fatal("expected percent=101 to fail validation")
	}
}

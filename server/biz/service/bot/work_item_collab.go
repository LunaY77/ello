package bot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// AskNeedsYou atomically transitions a work item to "needs_you", creates a
// linked "choice" inbox card containing selectable Q&A options, binds a
// work_item_links(link_kind="inbox_item") record, and optionally adds a comment.
func (s *WorkItemService) AskNeedsYou(ctx context.Context, itemID string, in AskNeedsYouInput) (*AskNeedsYouResult, error) {
	payloadBytes, digest, inboxID, linkID, err := prepareNeedsYouArtifacts(in)
	if err != nil {
		return nil, err
	}
	now := s.db.NowISO()
	var (
		updatedItem *model.WorkItem
		createdInb  *model.InboxItem
		createdLink *model.WorkItemLink
	)
	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		item, inb, lnk, events, txErr := executeAskNeedsYouInTx(ctx, tx, itemID, in, inboxID, linkID, payloadBytes, digest, now)
		if txErr != nil {
			return nil, txErr
		}
		updatedItem, createdInb, createdLink = item, inb, lnk
		return events, nil
	})
	if err != nil {
		return nil, err
	}
	views, err := s.hydrateWorkItems(ctx, []*model.WorkItem{updatedItem})
	if err != nil {
		return nil, err
	}
	return &AskNeedsYouResult{
		Item:      views[0],
		InboxItem: inboxRowToView(createdInb),
		Link: WorkItemLinkView{
			ID:          createdLink.ID,
			ItemID:      createdLink.ItemID,
			LinkKind:    LinkKindInboxItem,
			TargetRef:   createdLink.TargetRef,
			InboxItemID: createdLink.InboxItemID,
			Label:       createdLink.Label,
			CreatedAt:   createdLink.CreatedAt,
		},
	}, nil
}

func prepareNeedsYouArtifacts(in AskNeedsYouInput) (payloadBytes []byte, digest, inboxID, linkID string, err error) {
	if in.ExpectedRevision < 1 {
		return nil, "", "", "", errno.ValidationError.WithMessage("expected_revision must be >= 1.")
	}
	rawPayload, err := marshalCanonicalJSON(choiceInboxPayload{
		Question:    in.Question,
		MultiSelect: in.MultiSelect,
		Options:     in.Options,
		AllowNote:   in.AllowNote,
	})
	if err != nil {
		return nil, "", "", "", err
	}
	normPayload, err := ValidateInboxPayload(InboxKindChoice, json.RawMessage(rawPayload))
	if err != nil {
		return nil, "", "", "", err
	}
	digest, err = ComputeArgsHash(InboxKindChoice, normPayload)
	if err != nil {
		return nil, "", "", "", err
	}
	inboxID, err = constants.NewPrefixedID(constants.PrefixInboxItem)
	if err != nil {
		return nil, "", "", "", err
	}
	linkID, err = constants.NewPrefixedID(constants.PrefixWorkItemLink)
	return []byte(normPayload), digest, inboxID, linkID, err
}

func executeAskNeedsYouInTx(
	ctx context.Context,
	tx *query.Query,
	itemID string,
	in AskNeedsYouInput,
	inboxID, linkID string,
	payloadBytes []byte,
	digest, now string,
) (*model.WorkItem, *model.InboxItem, *model.WorkItemLink, []dal.OutboxEvent, error) {
	row, err := tx.WorkItem.WithContext(ctx).Where(tx.WorkItem.ID.Eq(itemID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, nil, nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Work item %q was not found.", itemID))
		}
		return nil, nil, nil, nil, err
	}
	if row.Revision != in.ExpectedRevision {
		return nil, nil, nil, nil, errno.RevisionConflict.WithMessage(fmt.Sprintf("Work item %q revision mismatch.", itemID))
	}
	if err := assertLegalWorkItemTransition(row, WorkItemStatusNeedsYou, false); err != nil {
		return nil, nil, nil, nil, err
	}
	inbRow := &model.InboxItem{
		ID:          inboxID,
		Kind:        string(InboxKindChoice),
		State:       string(InboxStatePending),
		BotID:       row.OwnerBotID,
		SessionID:   row.SessionID,
		Title:       strings.TrimSpace(in.Question),
		Summary:     row.Title,
		PayloadJSON: string(payloadBytes),
		ArgsHash:    &digest,
		Revision:    1,
		CreatedAt:   now,
	}
	if err := tx.InboxItem.WithContext(ctx).Create(inbRow); err != nil {
		return nil, nil, nil, nil, err
	}
	linkRow := &model.WorkItemLink{
		ID:          linkID,
		ItemID:      itemID,
		LinkKind:    string(LinkKindInboxItem),
		TargetRef:   inboxID,
		InboxItemID: &inboxID,
		Label:       strings.TrimSpace(in.Question),
		CreatedAt:   now,
	}
	if err := tx.WorkItemLink.WithContext(ctx).Create(linkRow); err != nil {
		return nil, nil, nil, nil, err
	}
	if err := appendOptionalNeedsYouCommentInTx(ctx, tx, row, in, now); err != nil {
		return nil, nil, nil, nil, err
	}
	row.Status = string(WorkItemStatusNeedsYou)
	row.ClosedAt = nil
	row.Revision++
	row.UpdatedAt = now
	if _, err := tx.WorkItem.WithContext(ctx).
		Where(tx.WorkItem.ID.Eq(itemID)).
		UpdateSimple(
			tx.WorkItem.Status.Value(row.Status),
			tx.WorkItem.ClosedAt.Null(),
			tx.WorkItem.Revision.Value(row.Revision),
			tx.WorkItem.UpdatedAt.Value(now),
		); err != nil {
		return nil, nil, nil, nil, err
	}
	inbRev := int64(1)
	itemRev := row.Revision
	events := []dal.OutboxEvent{
		{
			Entity: "inbox", Action: dal.ChangeActionCreated, EntityID: inboxID,
			Scope: map[string]string{"bot_id": row.OwnerBotID}, Revision: &inbRev,
			Patch: inboxCreatedPatch{Kind: InboxKindChoice, State: InboxStatePending, Title: inbRow.Title},
		},
		{
			Entity: "work_item", Action: dal.ChangeActionStateChanged, EntityID: itemID,
			Scope: workItemScope(row), Revision: &itemRev,
			Patch: workItemNeedsYouPatch{Status: WorkItemStatusNeedsYou, InboxItemID: inboxID},
		},
	}
	return row, inbRow, linkRow, events, nil
}

func appendOptionalNeedsYouCommentInTx(ctx context.Context, tx *query.Query, row *model.WorkItem, in AskNeedsYouInput, now string) error {
	body := strings.TrimSpace(in.CommentBody)
	if body == "" {
		return nil
	}
	cid, err := constants.NewPrefixedID(constants.PrefixWorkItemComment)
	if err != nil {
		return err
	}
	authorBot := in.AuthorBotID
	if authorBot == nil {
		b := row.OwnerBotID
		authorBot = &b
	}
	return tx.WorkItemComment.WithContext(ctx).Create(&model.WorkItemComment{
		ID: cid, ItemID: row.ID, AuthorKind: string(CommentAuthorBot),
		AuthorBotID: authorBot, Body: body, AttachmentsJSON: "[]", CreatedAt: now,
	})
}

// ListComments returns keyset-paginated comments ordered by (created_at ASC, id ASC).
func (s *WorkItemService) ListComments(ctx context.Context, itemID, cursor string, limit int) (*WorkItemCommentListResponse, error) {
	clamped := clampPageLimit(limit, DefaultItemsPageLimit, MaxItemsPageLimit)
	curCreated, curID, hasCursor, err := DecodePairCursor(cursor)
	if err != nil {
		return nil, err
	}
	if _, err := s.db.ReaderQuery.WorkItem.WithContext(ctx).Where(s.db.ReaderQuery.WorkItem.ID.Eq(itemID)).First(); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Work item %q was not found.", itemID))
		}
		return nil, err
	}
	db := s.db.ReaderDB.WithContext(ctx).Model(&model.WorkItemComment{}).Where("item_id = ?", itemID)
	if hasCursor {
		db = db.Where("(created_at > ?) OR (created_at = ? AND id > ?)", curCreated, curCreated, curID)
	}
	var rows []*model.WorkItemComment
	if err := db.Order("created_at ASC, id ASC").Limit(clamped + 1).Find(&rows).Error; err != nil {
		return nil, err
	}
	hasMore := len(rows) > clamped
	if hasMore {
		rows = rows[:clamped]
	}
	items := make([]WorkItemCommentView, len(rows))
	for i, c := range rows {
		items[i] = WorkItemCommentView{
			ID:          c.ID,
			ItemID:      c.ItemID,
			AuthorKind:  WorkItemCommentAuthorKind(c.AuthorKind),
			AuthorBotID: c.AuthorBotID,
			Body:        c.Body,
			Attachments: parseJSONStringSlice(c.AttachmentsJSON),
			CreatedAt:   c.CreatedAt,
		}
	}
	var nextCursor *string
	if hasMore && len(rows) > 0 {
		last := rows[len(rows)-1]
		enc := EncodeCursor(last.CreatedAt, last.ID)
		nextCursor = &enc
	}
	return &WorkItemCommentListResponse{Items: items, NextCursor: nextCursor, HasMore: hasMore}, nil
}

// AddComment appends a comment and touches the parent work item's revision and updated_at.
func (s *WorkItemService) AddComment(ctx context.Context, itemID string, in CreateWorkItemCommentInput) (*WorkItemCommentView, error) {
	authorKind, attachments, err := validateCommentInput(in)
	if err != nil {
		return nil, err
	}
	cid, err := constants.NewPrefixedID(constants.PrefixWorkItemComment)
	if err != nil {
		return nil, err
	}
	now := s.db.NowISO()
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return insertCommentInTx(ctx, tx, itemID, cid, authorKind, in.AuthorBotID, in.Body, attachments, now)
	}); err != nil {
		return nil, err
	}
	return &WorkItemCommentView{
		ID: cid, ItemID: itemID, AuthorKind: authorKind,
		AuthorBotID: in.AuthorBotID, Body: in.Body, Attachments: attachments, CreatedAt: now,
	}, nil
}

func validateCommentInput(in CreateWorkItemCommentInput) (WorkItemCommentAuthorKind, []string, error) {
	authorKind := in.AuthorKind
	if authorKind == "" {
		authorKind = CommentAuthorUser
	}
	if _, ok := validCommentAuthorKinds[authorKind]; !ok {
		return "", nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid author_kind %q.", authorKind))
	}
	if authorKind == CommentAuthorBot && (in.AuthorBotID == nil || strings.TrimSpace(*in.AuthorBotID) == "") {
		return "", nil, errno.InvalidRequest.WithMessage("author_bot_id is required when author_kind is 'bot'.")
	}
	if strings.TrimSpace(in.Body) == "" || utf8.RuneCountInString(in.Body) > 16000 {
		return "", nil, errno.ValidationError.WithMessage("Comment body length must be between 1 and 16000 characters.")
	}
	attachments := in.Attachments
	if attachments == nil {
		attachments = []string{}
	}
	return authorKind, attachments, nil
}

func insertCommentInTx(
	ctx context.Context,
	tx *query.Query,
	itemID, cid string,
	authorKind WorkItemCommentAuthorKind,
	authorBotID *string,
	body string,
	attachments []string,
	now string,
) ([]dal.OutboxEvent, error) {
	item, err := loadWorkItemOr404InTx(ctx, tx, itemID)
	if err != nil {
		return nil, err
	}
	if err := checkBotExistsInTx(ctx, tx, "Bot", authorBotID); err != nil {
		return nil, err
	}
	if err := tx.WorkItemComment.WithContext(ctx).Create(&model.WorkItemComment{
		ID: cid, ItemID: itemID, AuthorKind: string(authorKind),
		AuthorBotID: authorBotID, Body: body,
		AttachmentsJSON: marshalJSONOrDefault(attachments, "[]"), CreatedAt: now,
	}); err != nil {
		return nil, err
	}
	return touchWorkItemInTx(ctx, tx, item, now)
}

// AddLink binds an external resource, session, or inbox card to itemID.
func (s *WorkItemService) AddLink(ctx context.Context, itemID string, in CreateWorkItemLinkInput) (*WorkItemLinkView, error) {
	if _, ok := validWorkItemLinkKinds[in.LinkKind]; !ok {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid link_kind %q.", in.LinkKind))
	}
	if strings.TrimSpace(in.TargetRef) == "" {
		return nil, errno.ValidationError.WithMessage("target_ref must not be empty.")
	}
	inboxID := in.InboxItemID
	if in.LinkKind == LinkKindInboxItem && inboxID == nil {
		ref := in.TargetRef
		inboxID = &ref
	}
	linkID, err := constants.NewPrefixedID(constants.PrefixWorkItemLink)
	if err != nil {
		return nil, err
	}
	now := s.db.NowISO()
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return insertLinkInTx(ctx, tx, itemID, linkID, in, inboxID, now)
	}); err != nil {
		return nil, err
	}
	return &WorkItemLinkView{
		ID: linkID, ItemID: itemID, LinkKind: in.LinkKind,
		TargetRef: in.TargetRef, InboxItemID: inboxID, Label: in.Label, CreatedAt: now,
	}, nil
}

func insertLinkInTx(
	ctx context.Context,
	tx *query.Query,
	itemID, linkID string,
	in CreateWorkItemLinkInput,
	inboxID *string,
	now string,
) ([]dal.OutboxEvent, error) {
	item, err := loadWorkItemOr404InTx(ctx, tx, itemID)
	if err != nil {
		return nil, err
	}
	if inboxID != nil {
		if _, err := tx.InboxItem.WithContext(ctx).Where(tx.InboxItem.ID.Eq(*inboxID)).First(); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Inbox item %q was not found.", *inboxID))
			}
			return nil, err
		}
	}
	if err := tx.WorkItemLink.WithContext(ctx).Create(&model.WorkItemLink{
		ID: linkID, ItemID: itemID, LinkKind: string(in.LinkKind),
		TargetRef: in.TargetRef, InboxItemID: inboxID, Label: in.Label, CreatedAt: now,
	}); err != nil {
		return nil, err
	}
	return touchWorkItemInTx(ctx, tx, item, now)
}

func loadWorkItemOr404InTx(ctx context.Context, tx *query.Query, itemID string) (*model.WorkItem, error) {
	item, err := tx.WorkItem.WithContext(ctx).Where(tx.WorkItem.ID.Eq(itemID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Work item %q was not found.", itemID))
		}
		return nil, err
	}
	return item, nil
}

// DeleteLink unbinds a resource link from itemID.
func (s *WorkItemService) DeleteLink(ctx context.Context, itemID, linkID string) error {
	now := s.db.NowISO()
	return s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		item, err := tx.WorkItem.WithContext(ctx).Where(tx.WorkItem.ID.Eq(itemID)).First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Work item %q was not found.", itemID))
			}
			return nil, err
		}
		link, err := tx.WorkItemLink.WithContext(ctx).Where(tx.WorkItemLink.ID.Eq(linkID)).First()
		if err != nil || link.ItemID != itemID {
			if err == nil || errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Work item link %q was not found.", linkID))
			}
			return nil, err
		}
		if _, err := tx.WorkItemLink.WithContext(ctx).Where(tx.WorkItemLink.ID.Eq(linkID)).Delete(); err != nil {
			return nil, err
		}
		return touchWorkItemInTx(ctx, tx, item, now)
	})
}

// AddDependency adds a directed dependency edge with bounded BFS cycle detection.
func (s *WorkItemService) AddDependency(ctx context.Context, itemID, dependsOnID string) (*WorkItemDependencyView, error) {
	now := s.db.NowISO()
	var edge *model.ItemDependency
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		item, err := tx.WorkItem.WithContext(ctx).Where(tx.WorkItem.ID.Eq(itemID)).First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Work item %q was not found.", itemID))
			}
			return nil, err
		}
		e, err := insertDependencyInTx(ctx, tx, itemID, dependsOnID, now)
		if err != nil {
			return nil, err
		}
		edge = e
		return touchWorkItemInTx(ctx, tx, item, now)
	}); err != nil {
		return nil, err
	}
	return &WorkItemDependencyView{
		ItemID:          edge.ItemID,
		DependsOnItemID: edge.DependsOnItemID,
		CreatedAt:       edge.CreatedAt,
	}, nil
}

// RemoveDependency removes a directed dependency edge from itemID.
func (s *WorkItemService) RemoveDependency(ctx context.Context, itemID, dependsOnID string) error {
	now := s.db.NowISO()
	return s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		item, err := tx.WorkItem.WithContext(ctx).Where(tx.WorkItem.ID.Eq(itemID)).First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Work item %q was not found.", itemID))
			}
			return nil, err
		}
		res, err := tx.ItemDependency.WithContext(ctx).
			Where(tx.ItemDependency.ItemID.Eq(itemID), tx.ItemDependency.DependsOnItemID.Eq(dependsOnID)).
			Delete()
		if err != nil {
			return nil, err
		}
		if res.RowsAffected == 0 {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Dependency %s->%s was not found.", itemID, dependsOnID))
		}
		return touchWorkItemInTx(ctx, tx, item, now)
	})
}

func touchWorkItemInTx(ctx context.Context, tx *query.Query, item *model.WorkItem, now string) ([]dal.OutboxEvent, error) {
	nextRev := item.Revision + 1
	if _, err := tx.WorkItem.WithContext(ctx).
		Where(tx.WorkItem.ID.Eq(item.ID)).
		UpdateSimple(
			tx.WorkItem.Revision.Value(nextRev),
			tx.WorkItem.UpdatedAt.Value(now),
		); err != nil {
		return nil, err
	}
	return []dal.OutboxEvent{{
		Entity:   "work_item",
		Action:   dal.ChangeActionUpdated,
		EntityID: item.ID,
		Scope:    workItemScope(item),
		Revision: &nextRev,
		Patch:    workItemTouchedPatch{UpdatedAt: now},
	}}, nil
}

func workItemScope(row *model.WorkItem) map[string]string {
	scope := map[string]string{"bot_id": row.OwnerBotID, "item_id": row.ID}
	if row.ProjectID != nil {
		scope["project_id"] = *row.ProjectID
	}
	if row.SessionID != nil {
		scope["session_id"] = *row.SessionID
	}
	return scope
}

package bot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"unicode/utf8"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// WorkItemService manages the full WorkItem state machine, comments, links,
// bounded DAG dependencies, needs_you interactive questions, done closing gates,
// and optional sandboxed attachment Range streaming.
type WorkItemService struct {
	db          *dal.DBPair
	attachments *AttachmentStore
	logger      *slog.Logger
}

// NewWorkItemService constructs a WorkItemService backed by db and optional
// attachmentsDir (anchored via Go 1.25 os.OpenRoot for Range streaming).
func NewWorkItemService(db *dal.DBPair, attachmentsDir string, logger *slog.Logger) (*WorkItemService, error) {
	if db == nil {
		return nil, errno.InternalError.WithMessage("database pair is required")
	}
	if logger == nil {
		logger = slog.Default()
	}
	var store *AttachmentStore
	if strings.TrimSpace(attachmentsDir) != "" {
		var err error
		store, err = NewAttachmentStore(attachmentsDir)
		if err != nil {
			return nil, err
		}
	}
	return &WorkItemService{db: db, attachments: store, logger: logger}, nil
}

// OpenAttachmentRange streams an attachment inside the configured os.OpenRoot
// directory with full HTTP Range: bytes=start-end (200/206/416) semantics.
func (s *WorkItemService) OpenAttachmentRange(ctx context.Context, relPath, rangeHeader string) (*AttachmentRangeResult, error) {
	if s.attachments == nil {
		return nil, errno.ServiceUnavailable.WithMessage("Attachment store is not configured.")
	}
	return s.attachments.OpenRange(ctx, relPath, rangeHeader)
}

// CreateItem creates a work item inside BEGIN IMMEDIATE, enforcing tree depth
// <= 3 and acyclic initial dependencies.
func (s *WorkItemService) CreateItem(ctx context.Context, in CreateWorkItemInput) (*WorkItemView, error) {
	title, status, priority, err := validateCreateWorkItem(in)
	if err != nil {
		return nil, err
	}
	itemID, err := constants.NewPrefixedID(constants.PrefixWorkItem)
	if err != nil {
		return nil, fmt.Errorf("generate work item id: %w", err)
	}
	now := s.db.NowISO()
	var closedAt *string
	if isTerminalWorkItemStatus(status) {
		closedAt = &now
	}

	var created *model.WorkItem
	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := ensureWorkItemForeignRefsInTx(ctx, tx, &in.OwnerBotID, in.OriginBotID, in.ProjectID, in.WorktreeID, in.SessionID, in.SwarmTaskID); err != nil {
			return nil, err
		}
		depth, err := resolveParentDepthInTx(ctx, tx, in.ParentItemID)
		if err != nil {
			return nil, err
		}
		row := &model.WorkItem{
			ID:           itemID,
			ParentItemID: in.ParentItemID,
			Depth:        depth,
			OwnerBotID:   in.OwnerBotID,
			OriginBotID:  in.OriginBotID,
			ProjectID:    in.ProjectID,
			WorktreeID:   in.WorktreeID,
			SessionID:    in.SessionID,
			SwarmTaskID:  in.SwarmTaskID,
			Title:        title,
			Description:  in.Description,
			DoneMeans:    in.DoneMeans,
			Status:       string(status),
			WaitingNote:  in.WaitingNote,
			Priority:     string(priority),
			Revision:     1,
			CreatedAt:    now,
			UpdatedAt:    now,
			ClosedAt:     closedAt,
		}
		if err := tx.WorkItem.WithContext(ctx).Create(row); err != nil {
			return nil, err
		}
		for _, depID := range dedupeIDs(in.DependsOnItemIDs) {
			if _, err := insertDependencyInTx(ctx, tx, itemID, depID, now); err != nil {
				return nil, err
			}
		}
		created = row
		rev := int64(1)
		return []dal.OutboxEvent{{
			Entity:   "work_item",
			Action:   dal.ChangeActionCreated,
			EntityID: row.ID,
			Scope:    workItemScope(row),
			Revision: &rev,
			Patch:    map[string]any{"status": row.Status, "title": row.Title},
		}}, nil
	})
	if err != nil {
		return nil, err
	}
	views, err := s.hydrateWorkItems(ctx, []*model.WorkItem{created})
	if err != nil {
		return nil, err
	}
	return &views[0], nil
}

// GetItem fetches a work item with hydrated children, dependencies, and links.
func (s *WorkItemService) GetItem(ctx context.Context, itemID string) (*WorkItemDetailView, error) {
	row, err := s.db.ReaderQuery.WorkItem.WithContext(ctx).Where(s.db.ReaderQuery.WorkItem.ID.Eq(itemID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Work item %q was not found.", itemID))
		}
		return nil, err
	}
	baseViews, err := s.hydrateWorkItems(ctx, []*model.WorkItem{row})
	if err != nil {
		return nil, err
	}
	childRows, err := s.db.ReaderQuery.WorkItem.WithContext(ctx).
		Where(s.db.ReaderQuery.WorkItem.ParentItemID.Eq(itemID)).
		Order(s.db.ReaderQuery.WorkItem.CreatedAt.Asc(), s.db.ReaderQuery.WorkItem.ID.Asc()).
		Find()
	if err != nil {
		return nil, err
	}
	childViews, err := s.hydrateWorkItems(ctx, childRows)
	if err != nil {
		return nil, err
	}
	depRows, err := s.db.ReaderQuery.ItemDependency.WithContext(ctx).
		Where(s.db.ReaderQuery.ItemDependency.ItemID.Eq(itemID)).
		Order(s.db.ReaderQuery.ItemDependency.CreatedAt.Asc(), s.db.ReaderQuery.ItemDependency.DependsOnItemID.Asc()).
		Find()
	if err != nil {
		return nil, err
	}
	deps := make([]WorkItemDependencyView, len(depRows))
	for i, d := range depRows {
		deps[i] = WorkItemDependencyView{ItemID: d.ItemID, DependsOnItemID: d.DependsOnItemID, CreatedAt: d.CreatedAt}
	}
	linkRows, err := s.db.ReaderQuery.WorkItemLink.WithContext(ctx).
		Where(s.db.ReaderQuery.WorkItemLink.ItemID.Eq(itemID)).
		Order(s.db.ReaderQuery.WorkItemLink.CreatedAt.Asc(), s.db.ReaderQuery.WorkItemLink.ID.Asc()).
		Find()
	if err != nil {
		return nil, err
	}
	links := make([]WorkItemLinkView, len(linkRows))
	for i, l := range linkRows {
		links[i] = WorkItemLinkView{
			ID:          l.ID,
			ItemID:      l.ItemID,
			LinkKind:    WorkItemLinkKind(l.LinkKind),
			TargetRef:   l.TargetRef,
			InboxItemID: l.InboxItemID,
			Label:       l.Label,
			CreatedAt:   l.CreatedAt,
		}
	}
	return &WorkItemDetailView{
		WorkItemView: baseViews[0],
		Children:     childViews,
		Dependencies: deps,
		Links:        links,
	}, nil
}

// ListItems returns filtered, keyset-paginated work items ordered by (updated_at DESC, id DESC).
func (s *WorkItemService) ListItems(ctx context.Context, opts ListWorkItemsOptions) (*WorkItemListResponse, error) {
	limit := clampPageLimit(opts.Limit, DefaultItemsPageLimit, MaxItemsPageLimit)
	curUpdated, curID, hasCursor, err := DecodePairCursor(opts.Cursor)
	if err != nil {
		return nil, err
	}
	db := s.db.ReaderDB.WithContext(ctx).Model(&model.WorkItem{})
	db = applyWorkItemListFilters(db, opts, curUpdated, curID, hasCursor)

	var rows []*model.WorkItem
	if err := db.Order("updated_at DESC, id DESC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list work items: %w", err)
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	views, err := s.hydrateWorkItems(ctx, rows)
	if err != nil {
		return nil, err
	}
	var nextCursor *string
	if hasMore && len(rows) > 0 {
		last := rows[len(rows)-1]
		enc := EncodeCursor(last.UpdatedAt, last.ID)
		nextCursor = &enc
	}
	return &WorkItemListResponse{Items: views, NextCursor: nextCursor, HasMore: hasMore}, nil
}

// UpdateItem applies optimistic-locked updates, state transition validation,
// done closing gates, and optional reparenting.
func (s *WorkItemService) UpdateItem(ctx context.Context, itemID string, in UpdateWorkItemInput) (*WorkItemView, error) {
	if err := validateUpdateWorkItem(in); err != nil {
		return nil, err
	}
	now := s.db.NowISO()
	var updatedRow *model.WorkItem
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		row, txErr := s.updateWorkItemInTx(ctx, tx, itemID, in, now)
		if txErr != nil {
			return nil, txErr
		}
		updatedRow = row
		rev := row.Revision
		return []dal.OutboxEvent{{
			Entity:   "work_item",
			Action:   dal.ChangeActionUpdated,
			EntityID: row.ID,
			Scope:    workItemScope(row),
			Revision: &rev,
			Patch:    map[string]any{"status": row.Status, "title": row.Title, "owner_bot_id": row.OwnerBotID},
		}}, nil
	})
	if err != nil {
		return nil, err
	}
	views, err := s.hydrateWorkItems(ctx, []*model.WorkItem{updatedRow})
	if err != nil {
		return nil, err
	}
	return &views[0], nil
}

func (s *WorkItemService) updateWorkItemInTx(
	ctx context.Context,
	tx *query.Query,
	itemID string,
	in UpdateWorkItemInput,
	now string,
) (*model.WorkItem, error) {
	row, err := tx.WorkItem.WithContext(ctx).Where(tx.WorkItem.ID.Eq(itemID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Work item %q was not found.", itemID))
		}
		return nil, err
	}
	if row.Revision != in.ExpectedRevision {
		return nil, errno.RevisionConflict.WithMessage(
			fmt.Sprintf("Work item %q revision mismatch: expected %d, current %d.", itemID, in.ExpectedRevision, row.Revision),
		)
	}
	effectiveTaskID := row.SwarmTaskID
	if in.SetSwarmTaskID {
		effectiveTaskID = in.SwarmTaskID
	}
	if in.Status != nil && string(*in.Status) != row.Status {
		if err := assertLegalWorkItemTransition(row, *in.Status, in.Force); err != nil {
			return nil, err
		}
		if *in.Status == WorkItemStatusDone {
			if err := enforceDoneClosingGatesInTx(ctx, tx, row, effectiveTaskID, in.Force, in.ForceReason, now); err != nil {
				return nil, err
			}
		}
	}
	if err := ensureWorkItemForeignRefsInTx(
		ctx, tx,
		in.OwnerBotID, nil,
		optPtr(in.SetProjectID, in.ProjectID),
		optPtr(in.SetWorktreeID, in.WorktreeID),
		optPtr(in.SetSessionID, in.SessionID),
		optPtr(in.SetSwarmTaskID, in.SwarmTaskID),
	); err != nil {
		return nil, err
	}
	if in.SetParentItemID && !equalStrPtr(in.ParentItemID, row.ParentItemID) {
		if err := reparentWorkItemInTx(ctx, tx, row, in.ParentItemID, now); err != nil {
			return nil, err
		}
	}
	applyWorkItemMutFields(row, in, now)
	row.Revision++
	row.UpdatedAt = now

	if _, err := tx.WorkItem.WithContext(ctx).Where(tx.WorkItem.ID.Eq(itemID)).Updates(map[string]any{
		"parent_item_id": row.ParentItemID,
		"depth":          row.Depth,
		"owner_bot_id":   row.OwnerBotID,
		"project_id":     row.ProjectID,
		"worktree_id":    row.WorktreeID,
		"session_id":     row.SessionID,
		"swarm_task_id":  row.SwarmTaskID,
		"title":          row.Title,
		"description":    row.Description,
		"done_means":     row.DoneMeans,
		"status":         row.Status,
		"waiting_note":   row.WaitingNote,
		"priority":       row.Priority,
		"closed_at":      row.ClosedAt,
		"revision":       row.Revision,
		"updated_at":     now,
	}); err != nil {
		return nil, err
	}
	return row, nil
}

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
	rawPayload := map[string]any{
		"question":     in.Question,
		"multi_select": in.MultiSelect,
		"options":      in.Options,
	}
	if in.AllowNote != nil {
		rawPayload["allow_note"] = *in.AllowNote
	}
	normPayload, err := ValidateInboxPayload(InboxKindChoice, rawPayload)
	if err != nil {
		return nil, "", "", "", err
	}
	digest, err = ComputeArgsHash(InboxKindChoice, normPayload)
	if err != nil {
		return nil, "", "", "", err
	}
	payloadBytes, err = json.Marshal(normPayload)
	if err != nil {
		return nil, "", "", "", err
	}
	inboxID, err = constants.NewPrefixedID(constants.PrefixInboxItem)
	if err != nil {
		return nil, "", "", "", err
	}
	linkID, err = constants.NewPrefixedID(constants.PrefixWorkItemLink)
	return payloadBytes, digest, inboxID, linkID, err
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
	if _, err := tx.WorkItem.WithContext(ctx).Where(tx.WorkItem.ID.Eq(itemID)).Updates(map[string]any{
		"status": row.Status, "closed_at": nil, "revision": row.Revision, "updated_at": now,
	}); err != nil {
		return nil, nil, nil, nil, err
	}
	inbRev := int64(1)
	itemRev := row.Revision
	events := []dal.OutboxEvent{
		{
			Entity: "inbox", Action: dal.ChangeActionCreated, EntityID: inboxID,
			Scope: map[string]any{"bot_id": row.OwnerBotID}, Revision: &inbRev,
			Patch: map[string]any{"kind": InboxKindChoice, "state": InboxStatePending, "title": inbRow.Title},
		},
		{
			Entity: "work_item", Action: dal.ChangeActionStateChanged, EntityID: itemID,
			Scope: workItemScope(row), Revision: &itemRev,
			Patch: map[string]any{"status": WorkItemStatusNeedsYou, "inbox_item_id": inboxID},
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

// DeleteItem deletes a work item; rejects with errno.Conflict (409) when open
// children or blocking dependents exist unless force=true.
func (s *WorkItemService) DeleteItem(ctx context.Context, itemID string, force bool) error {
	now := s.db.NowISO()
	return s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return deleteWorkItemInTx(ctx, tx, itemID, force, now)
	})
}

func deleteWorkItemInTx(ctx context.Context, tx *query.Query, itemID string, force bool, now string) ([]dal.OutboxEvent, error) {
	row, err := tx.WorkItem.WithContext(ctx).Where(tx.WorkItem.ID.Eq(itemID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Work item %q was not found.", itemID))
		}
		return nil, err
	}
	children, err := tx.WorkItem.WithContext(ctx).Where(tx.WorkItem.ParentItemID.Eq(itemID)).Find()
	if err != nil {
		return nil, err
	}
	if !force {
		if err := checkWorkItemDeletableInTx(ctx, tx, itemID, children); err != nil {
			return nil, err
		}
	}
	if err := detachChildrenToRootInTx(ctx, tx, children, now); err != nil {
		return nil, err
	}
	if _, err := tx.WorkItem.WithContext(ctx).Where(tx.WorkItem.ID.Eq(itemID)).Delete(); err != nil {
		return nil, err
	}
	rev := row.Revision
	return []dal.OutboxEvent{{
		Entity: "work_item", Action: dal.ChangeActionDeleted, EntityID: itemID,
		Scope: workItemScope(row), Revision: &rev,
	}}, nil
}

func checkWorkItemDeletableInTx(ctx context.Context, tx *query.Query, itemID string, children []*model.WorkItem) error {
	for _, c := range children {
		if !isTerminalWorkItemStatus(WorkItemStatus(c.Status)) {
			return errno.Conflict.WithMessage("Work item has open children or blocking dependents; pass force=true to delete.")
		}
	}
	depCnt, err := tx.ItemDependency.WithContext(ctx).Where(tx.ItemDependency.DependsOnItemID.Eq(itemID)).Count()
	if err != nil {
		return err
	}
	if depCnt > 0 {
		return errno.Conflict.WithMessage("Work item has open children or blocking dependents; pass force=true to delete.")
	}
	return nil
}

func detachChildrenToRootInTx(ctx context.Context, tx *query.Query, children []*model.WorkItem, now string) error {
	for _, child := range children {
		if err := reparentWorkItemInTx(ctx, tx, child, nil, now); err != nil {
			return err
		}
		if _, err := tx.WorkItem.WithContext(ctx).Where(tx.WorkItem.ID.Eq(child.ID)).Updates(map[string]any{
			"parent_item_id": nil, "depth": child.Depth, "revision": child.Revision + 1, "updated_at": now,
		}); err != nil {
			return err
		}
	}
	return nil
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

// ---- Validation, Hydration & Helpers ----

func validateCreateWorkItem(in CreateWorkItemInput) (string, WorkItemStatus, WorkItemPriority, error) {
	title := strings.TrimSpace(in.Title)
	if title == "" || utf8.RuneCountInString(title) > 240 {
		return "", "", "", errno.ValidationError.WithMessage("Work item title length must be between 1 and 240 characters.")
	}
	if strings.TrimSpace(in.OwnerBotID) == "" {
		return "", "", "", errno.ValidationError.WithMessage("owner_bot_id is required.")
	}
	status := in.Status
	if status == "" {
		status = WorkItemStatusPlanned
	}
	if _, ok := validWorkItemStatuses[status]; !ok {
		return "", "", "", errno.ValidationError.WithMessage(fmt.Sprintf("Invalid work item status %q.", status))
	}
	priority := in.Priority
	if priority == "" {
		priority = WorkItemPriorityP2
	}
	if _, ok := validWorkItemPriorities[priority]; !ok {
		return "", "", "", errno.ValidationError.WithMessage(fmt.Sprintf("Invalid work item priority %q.", priority))
	}
	return title, status, priority, nil
}

func validateUpdateWorkItem(in UpdateWorkItemInput) error {
	if in.ExpectedRevision < 1 {
		return errno.ValidationError.WithMessage("expected_revision must be >= 1.")
	}
	if in.Title != nil {
		t := strings.TrimSpace(*in.Title)
		if t == "" || utf8.RuneCountInString(t) > 240 {
			return errno.ValidationError.WithMessage("Work item title length must be between 1 and 240 characters.")
		}
	}
	if in.Status != nil {
		if _, ok := validWorkItemStatuses[*in.Status]; !ok {
			return errno.ValidationError.WithMessage(fmt.Sprintf("Invalid work item status %q.", *in.Status))
		}
	}
	if in.Priority != nil {
		if _, ok := validWorkItemPriorities[*in.Priority]; !ok {
			return errno.ValidationError.WithMessage(fmt.Sprintf("Invalid work item priority %q.", *in.Priority))
		}
	}
	return nil
}

func applyWorkItemMutFields(row *model.WorkItem, in UpdateWorkItemInput, now string) {
	if in.Title != nil {
		row.Title = strings.TrimSpace(*in.Title)
	}
	if in.Description != nil {
		row.Description = *in.Description
	}
	if in.DoneMeans != nil {
		row.DoneMeans = *in.DoneMeans
	}
	if in.Priority != nil {
		row.Priority = string(*in.Priority)
	}
	if in.OwnerBotID != nil {
		row.OwnerBotID = *in.OwnerBotID
	}
	if in.SetWaitingNote {
		row.WaitingNote = in.WaitingNote
	}
	if in.SetProjectID {
		row.ProjectID = in.ProjectID
	}
	if in.SetWorktreeID {
		row.WorktreeID = in.WorktreeID
	}
	if in.SetSessionID {
		row.SessionID = in.SessionID
	}
	if in.SetSwarmTaskID {
		row.SwarmTaskID = in.SwarmTaskID
	}
	if in.Status != nil {
		row.Status = string(*in.Status)
		if isTerminalWorkItemStatus(*in.Status) {
			row.ClosedAt = &now
		} else {
			row.ClosedAt = nil
		}
	}
}

func applyWorkItemListFilters(
	db *gorm.DB,
	opts ListWorkItemsOptions,
	curUpdated, curID string,
	hasCursor bool,
) *gorm.DB {
	if opts.Status != nil {
		db = db.Where("status = ?", string(*opts.Status))
	}
	if opts.OwnerBotID != nil {
		db = db.Where("owner_bot_id = ?", *opts.OwnerBotID)
	}
	if opts.OriginBotID != nil {
		db = db.Where("origin_bot_id = ?", *opts.OriginBotID)
	}
	if opts.ProjectID != nil {
		db = db.Where("project_id = ?", *opts.ProjectID)
	}
	if opts.ParentItemID != nil {
		db = db.Where("parent_item_id = ?", *opts.ParentItemID)
	} else if opts.RootOnly {
		db = db.Where("parent_item_id IS NULL")
	}
	if q := strings.TrimSpace(opts.Query); q != "" {
		needle := "%" + strings.ToLower(q) + "%"
		db = db.Where("LOWER(title) LIKE ? OR LOWER(description) LIKE ? OR LOWER(done_means) LIKE ?", needle, needle, needle)
	}
	if hasCursor {
		db = db.Where("(updated_at < ?) OR (updated_at = ? AND id < ?)", curUpdated, curUpdated, curID)
	}
	return db
}

func checkBotExistsInTx(ctx context.Context, tx *query.Query, label string, id *string) error {
	if id == nil {
		return nil
	}
	_, err := tx.Bot.WithContext(ctx).Where(tx.Bot.ID.Eq(*id)).First()
	return mapNotFoundRef(err, label, *id)
}

func mapNotFoundRef(err error, label, id string) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return errno.ResourceNotFound.WithMessage(fmt.Sprintf("%s %q was not found.", label, id))
	}
	return err
}

func ensureWorkItemForeignRefsInTx(
	ctx context.Context,
	tx *query.Query,
	ownerBotID, originBotID, projectID, worktreeID, sessionID, swarmTaskID *string,
) error {
	if err := checkBotExistsInTx(ctx, tx, "Bot", ownerBotID); err != nil {
		return err
	}
	if err := checkBotExistsInTx(ctx, tx, "Origin bot", originBotID); err != nil {
		return err
	}
	if projectID != nil {
		if _, err := tx.Project.WithContext(ctx).Where(tx.Project.ID.Eq(*projectID)).First(); err != nil {
			return mapNotFoundRef(err, "Project", *projectID)
		}
	}
	if worktreeID != nil {
		if _, err := tx.Worktree.WithContext(ctx).Where(tx.Worktree.ID.Eq(*worktreeID)).First(); err != nil {
			return mapNotFoundRef(err, "Worktree", *worktreeID)
		}
	}
	if sessionID != nil {
		if _, err := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(*sessionID)).First(); err != nil {
			return mapNotFoundRef(err, "Session", *sessionID)
		}
	}
	if swarmTaskID != nil {
		if _, err := tx.SwarmTask.WithContext(ctx).Where(tx.SwarmTask.ID.Eq(*swarmTaskID)).First(); err != nil {
			return mapNotFoundRef(err, "Swarm task", *swarmTaskID)
		}
	}
	return nil
}

func touchWorkItemInTx(ctx context.Context, tx *query.Query, item *model.WorkItem, now string) ([]dal.OutboxEvent, error) {
	nextRev := item.Revision + 1
	if _, err := tx.WorkItem.WithContext(ctx).Where(tx.WorkItem.ID.Eq(item.ID)).Updates(map[string]any{
		"revision":   nextRev,
		"updated_at": now,
	}); err != nil {
		return nil, err
	}
	return []dal.OutboxEvent{{
		Entity:   "work_item",
		Action:   dal.ChangeActionUpdated,
		EntityID: item.ID,
		Scope:    workItemScope(item),
		Revision: &nextRev,
		Patch:    map[string]any{"updated_at": now},
	}}, nil
}

func workItemScope(row *model.WorkItem) map[string]any {
	scope := map[string]any{"bot_id": row.OwnerBotID, "item_id": row.ID}
	if row.ProjectID != nil {
		scope["project_id"] = *row.ProjectID
	}
	if row.SessionID != nil {
		scope["session_id"] = *row.SessionID
	}
	return scope
}

func (s *WorkItemService) hydrateWorkItems(ctx context.Context, rows []*model.WorkItem) ([]WorkItemView, error) {
	if len(rows) == 0 {
		return []WorkItemView{}, nil
	}
	itemIDs, botIDSet, wtIDSet := collectWorkItemHydrationIDs(rows)
	botNames, wtBranches, err := s.loadBotNamesAndBranches(ctx, botIDSet, wtIDSet)
	if err != nil {
		return nil, err
	}
	pendingByItem, blockedByItem, progressByItem, err := s.loadItemProjections(ctx, itemIDs)
	if err != nil {
		return nil, err
	}
	out := make([]WorkItemView, len(rows))
	for i, r := range rows {
		out[i] = assembleWorkItemView(r, botNames, wtBranches, pendingByItem, blockedByItem, progressByItem)
	}
	return out, nil
}

func collectWorkItemHydrationIDs(rows []*model.WorkItem) (itemIDs []string, botIDSet, wtIDSet map[string]struct{}) {
	itemIDs = make([]string, len(rows))
	botIDSet = make(map[string]struct{}, len(rows)*2)
	wtIDSet = make(map[string]struct{})
	for i, r := range rows {
		itemIDs[i] = r.ID
		botIDSet[r.OwnerBotID] = struct{}{}
		if r.OriginBotID != nil {
			botIDSet[*r.OriginBotID] = struct{}{}
		}
		if r.WorktreeID != nil {
			wtIDSet[*r.WorktreeID] = struct{}{}
		}
	}
	return itemIDs, botIDSet, wtIDSet
}

func assembleWorkItemView(
	r *model.WorkItem,
	botNames, wtBranches map[string]string,
	pendingByItem, blockedByItem map[string][]string,
	progressByItem map[string]WorkItemProgressSummary,
) WorkItemView {
	ownerName := botNames[r.OwnerBotID]
	if ownerName == "" {
		ownerName = r.OwnerBotID
	}
	pendIDs := pendingByItem[r.ID]
	if pendIDs == nil {
		pendIDs = []string{}
	}
	blkIDs := blockedByItem[r.ID]
	if blkIDs == nil {
		blkIDs = []string{}
	}
	return WorkItemView{
		ID:                r.ID,
		ParentItemID:      r.ParentItemID,
		Depth:             r.Depth,
		OwnerBotID:        r.OwnerBotID,
		OwnerBotName:      ownerName,
		OriginBotID:       r.OriginBotID,
		OriginBotName:     lookupOptionalMapStr(r.OriginBotID, botNames),
		ProjectID:         r.ProjectID,
		WorktreeID:        r.WorktreeID,
		WorktreeBranch:    lookupOptionalMapStr(r.WorktreeID, wtBranches),
		SessionID:         r.SessionID,
		SwarmTaskID:       r.SwarmTaskID,
		Title:             r.Title,
		Description:       r.Description,
		DoneMeans:         r.DoneMeans,
		Status:            WorkItemStatus(r.Status),
		WaitingNote:       r.WaitingNote,
		Priority:          WorkItemPriority(r.Priority),
		PendingInboxCount: len(pendIDs),
		PendingInboxIDs:   pendIDs,
		BlockedByItemIDs:  blkIDs,
		Progress:          progressByItem[r.ID],
		Revision:          r.Revision,
		CreatedAt:         r.CreatedAt,
		UpdatedAt:         r.UpdatedAt,
		ClosedAt:          r.ClosedAt,
	}
}

func lookupOptionalMapStr(key *string, m map[string]string) *string {
	if key == nil {
		return nil
	}
	if v, ok := m[*key]; ok {
		return &v
	}
	return nil
}

func (s *WorkItemService) loadBotNamesAndBranches(
	ctx context.Context,
	botIDSet, wtIDSet map[string]struct{},
) (map[string]string, map[string]string, error) {
	botNames := make(map[string]string, len(botIDSet))
	if len(botIDSet) > 0 {
		ids := mapKeys(botIDSet)
		bots, err := s.db.ReaderQuery.Bot.WithContext(ctx).
			Select(s.db.ReaderQuery.Bot.ID, s.db.ReaderQuery.Bot.Name).
			Where(s.db.ReaderQuery.Bot.ID.In(ids...)).
			Find()
		if err != nil {
			return nil, nil, err
		}
		for _, b := range bots {
			botNames[b.ID] = b.Name
		}
	}
	wtBranches := make(map[string]string, len(wtIDSet))
	if len(wtIDSet) > 0 {
		ids := mapKeys(wtIDSet)
		wts, err := s.db.ReaderQuery.Worktree.WithContext(ctx).
			Select(s.db.ReaderQuery.Worktree.ID, s.db.ReaderQuery.Worktree.Branch).
			Where(s.db.ReaderQuery.Worktree.ID.In(ids...)).
			Find()
		if err != nil {
			return nil, nil, err
		}
		for _, w := range wts {
			wtBranches[w.ID] = w.Branch
		}
	}
	return botNames, wtBranches, nil
}

func (s *WorkItemService) loadItemProjections(
	ctx context.Context,
	itemIDs []string,
) (map[string][]string, map[string][]string, map[string]WorkItemProgressSummary, error) {
	pendingByItem := make(map[string][]string, len(itemIDs))
	type linkInboxPair struct {
		ItemID      string
		InboxItemID string
	}
	var pendPairs []linkInboxPair
	if err := s.db.ReaderDB.WithContext(ctx).
		Table("work_item_links AS l").
		Select("l.item_id, l.inbox_item_id").
		Joins("JOIN inbox_items AS i ON i.id = l.inbox_item_id").
		Where("l.item_id IN ? AND i.state = ?", itemIDs, "pending").
		Scan(&pendPairs).Error; err != nil {
		return nil, nil, nil, err
	}
	for _, p := range pendPairs {
		pendingByItem[p.ItemID] = append(pendingByItem[p.ItemID], p.InboxItemID)
	}

	blockedByItem := make(map[string][]string, len(itemIDs))
	type depPair struct {
		ItemID          string
		DependsOnItemID string
	}
	var depPairs []depPair
	if err := s.db.ReaderDB.WithContext(ctx).
		Table("item_dependencies AS d").
		Select("d.item_id, d.depends_on_item_id").
		Joins("JOIN work_items AS up ON up.id = d.depends_on_item_id").
		Where("d.item_id IN ? AND up.status <> ?", itemIDs, "done").
		Scan(&depPairs).Error; err != nil {
		return nil, nil, nil, err
	}
	for _, dp := range depPairs {
		blockedByItem[dp.ItemID] = append(blockedByItem[dp.ItemID], dp.DependsOnItemID)
	}

	progressByItem := make(map[string]WorkItemProgressSummary, len(itemIDs))
	children, err := s.db.ReaderQuery.WorkItem.WithContext(ctx).
		Select(s.db.ReaderQuery.WorkItem.ParentItemID, s.db.ReaderQuery.WorkItem.Status).
		Where(s.db.ReaderQuery.WorkItem.ParentItemID.In(itemIDs...)).
		Find()
	if err != nil {
		return nil, nil, nil, err
	}
	for _, c := range children {
		if c.ParentItemID == nil {
			continue
		}
		prog := progressByItem[*c.ParentItemID]
		prog.Total++
		switch WorkItemStatus(c.Status) {
		case WorkItemStatusDone:
			prog.Done++
		case WorkItemStatusInProgress:
			prog.InProgress++
		case WorkItemStatusNeedsYou:
			prog.NeedsYou++
		case WorkItemStatusWaiting:
			prog.Waiting++
		case WorkItemStatusCancelled:
			prog.Cancelled++
		}
		progressByItem[*c.ParentItemID] = prog
	}
	return pendingByItem, blockedByItem, progressByItem, nil
}

func mapKeys(m map[string]struct{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func optPtr(set bool, p *string) *string {
	if !set {
		return nil
	}
	return p
}

func equalStrPtr(a, b *string) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

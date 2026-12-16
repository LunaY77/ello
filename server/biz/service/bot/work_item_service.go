package bot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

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
			Patch:    workItemPatch{Status: row.Status, Title: row.Title},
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
			Patch:    workItemPatch{Status: row.Status, Title: row.Title, OwnerBotID: row.OwnerBotID},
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

	wi := tx.WorkItem
	if _, err := wi.WithContext(ctx).
		Where(wi.ID.Eq(itemID)).
		UpdateSimple(
			nullableStringAssign(wi.ParentItemID, row.ParentItemID),
			wi.Depth.Value(row.Depth),
			wi.OwnerBotID.Value(row.OwnerBotID),
			nullableStringAssign(wi.ProjectID, row.ProjectID),
			nullableStringAssign(wi.WorktreeID, row.WorktreeID),
			nullableStringAssign(wi.SessionID, row.SessionID),
			nullableStringAssign(wi.SwarmTaskID, row.SwarmTaskID),
			wi.Title.Value(row.Title),
			wi.Description.Value(row.Description),
			wi.DoneMeans.Value(row.DoneMeans),
			wi.Status.Value(row.Status),
			nullableStringAssign(wi.WaitingNote, row.WaitingNote),
			wi.Priority.Value(row.Priority),
			nullableStringAssign(wi.ClosedAt, row.ClosedAt),
			wi.Revision.Value(row.Revision),
			wi.UpdatedAt.Value(now),
		); err != nil {
		return nil, err
	}
	return row, nil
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
		if _, err := tx.WorkItem.WithContext(ctx).
			Where(tx.WorkItem.ID.Eq(child.ID)).
			UpdateSimple(
				tx.WorkItem.ParentItemID.Null(),
				tx.WorkItem.Depth.Value(child.Depth),
				tx.WorkItem.Revision.Value(child.Revision+1),
				tx.WorkItem.UpdatedAt.Value(now),
			); err != nil {
			return err
		}
	}
	return nil
}

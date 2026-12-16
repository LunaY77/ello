package bot

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/errno"
)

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

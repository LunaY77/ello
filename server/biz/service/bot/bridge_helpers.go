package bot

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// ============================================================================
// Internal Agent Bridge Memory Helpers (INTERNAL-018..020)
// ============================================================================

// InternalMemorySearchItem mirrors Python MemoryCoordinatorInternalPort.search rows.
type InternalMemorySearchItem struct {
	Topic       string `json:"topic"`
	Description string `json:"description"`
	Type        string `json:"type"`
	Revision    string `json:"revision"`
	URI         string `json:"uri"`
	Scope       string `json:"scope"`
}

// InternalMemorySearchResult is returned by POST /internal/v1/memory/search.
type InternalMemorySearchResult struct {
	OK    bool                       `json:"ok"`
	Scope string                     `json:"scope"`
	Items []InternalMemorySearchItem `json:"items"`
}

// InternalMemoryReadResult is returned by POST /internal/v1/memory/read.
type InternalMemoryReadResult struct {
	OK    bool           `json:"ok"`
	Scope string         `json:"scope"`
	Topic string         `json:"topic"`
	Data  map[string]any `json:"data"`
}

// InternalMemoryWriteResult is returned by POST /internal/v1/memory/write.
type InternalMemoryWriteResult struct {
	OK    bool           `json:"ok"`
	Scope string         `json:"scope"`
	Topic string         `json:"topic"`
	Data  map[string]any `json:"data"`
}

// ResolveInternalMemoryScope strictly enforces fail-closed scope resolution:
// "personal" is rejected (never downgraded), "project" requires an active
// projectID in the Run token scope, and "bot" (or empty) targets Bot memory.
func ResolveInternalMemoryScope(rawScope string, projectID *string) (scope string, resolvedProjectID string, err error) {
	s := strings.TrimSpace(rawScope)
	if s == "" {
		s = "bot"
	}
	switch s {
	case "bot":
		return "bot", "", nil
	case "project":
		if projectID == nil || strings.TrimSpace(*projectID) == "" {
			return "", "", errno.InvalidRequest.WithMessage("Memory scope 'project' requires an active project_id in the run context.")
		}
		return "project", strings.TrimSpace(*projectID), nil
	case "personal":
		return "", "", errno.InvalidRequest.WithMessage("Memory scope 'personal' is not supported; use 'bot' or 'project'.")
	default:
		return "", "", errno.InvalidRequest.WithMessage(fmt.Sprintf("Unsupported memory scope: %q", s))
	}
}

// InternalSearch searches topics visible to the calling Run in the requested scope.
func (s *MemoryService) InternalSearch(
	ctx context.Context,
	botID string,
	projectID *string,
	queryText string,
	limit int,
	rawScope string,
) (*InternalMemorySearchResult, error) {
	scope, pid, err := ResolveInternalMemoryScope(rawScope, projectID)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}
	var items []MemoryTopicItem
	if scope == "project" {
		listing, lErr := s.ListProjectMemory(ctx, pid, "", 200, true)
		if lErr != nil {
			return nil, lErr
		}
		items = listing.Items
	} else {
		listing, lErr := s.ListBotMemory(ctx, botID, "", 200, true)
		if lErr != nil {
			return nil, lErr
		}
		items = listing.Items
	}
	needle := strings.ToLower(strings.TrimSpace(queryText))
	matches := make([]InternalMemorySearchItem, 0, min(len(items), limit))
	for _, it := range items {
		haystack := strings.ToLower(it.Name + " " + it.Description + " " + string(it.Type))
		if needle == "" || strings.Contains(haystack, needle) {
			matches = append(matches, InternalMemorySearchItem{
				Topic:       it.Name,
				Description: it.Description,
				Type:        string(it.Type),
				Revision:    it.Revision,
				URI:         it.URI,
				Scope:       scope,
			})
			if len(matches) >= limit {
				break
			}
		}
	}
	return &InternalMemorySearchResult{OK: true, Scope: scope, Items: matches}, nil
}

// InternalRead reads a full topic visible to the calling Run in the requested scope.
func (s *MemoryService) InternalRead(
	ctx context.Context,
	botID string,
	projectID *string,
	topic, rawScope string,
) (*InternalMemoryReadResult, error) {
	scope, pid, err := ResolveInternalMemoryScope(rawScope, projectID)
	if err != nil {
		return nil, err
	}
	var detail *MemoryTopicDetail
	if scope == "project" {
		detail, err = s.GetProjectTopic(ctx, pid, topic)
	} else {
		detail, err = s.GetBotTopic(ctx, botID, topic)
	}
	if err != nil {
		return nil, err
	}
	return &InternalMemoryReadResult{
		OK:    true,
		Scope: scope,
		Topic: topic,
		Data: map[string]any{
			"topic":       detail.Name,
			"description": detail.Description,
			"type":        string(detail.Type),
			"body":        detail.Body,
			"revision":    detail.Revision,
			"maintenance": string(detail.Maintenance),
			"uri":         detail.URI,
			"scope":       scope,
		},
	}, nil
}

// InternalWrite writes or updates a topic visible to the calling Run in the requested scope.
func (s *MemoryService) InternalWrite(
	ctx context.Context,
	botID string,
	projectID *string,
	topic, content string,
	expectedRev *string,
	rawScope string,
) (*InternalMemoryWriteResult, error) {
	scope, pid, err := ResolveInternalMemoryScope(rawScope, projectID)
	if err != nil {
		return nil, err
	}
	desc := extractMemoryDescription(content, topic)
	var detail *MemoryTopicDetail
	if scope == "project" {
		detail, err = s.PutProjectTopic(ctx, pid, topic, PutTopicInput{
			Description:      desc,
			Type:             MemoryTypeProject,
			Body:             content,
			ExpectedRevision: expectedRev,
		})
	} else {
		detail, err = s.PutBotTopic(ctx, botID, topic, PutTopicInput{
			Description:      desc,
			Type:             MemoryTypeReference,
			Body:             content,
			ExpectedRevision: expectedRev,
		})
	}
	if err != nil {
		return nil, err
	}
	return &InternalMemoryWriteResult{
		OK:    true,
		Scope: scope,
		Topic: topic,
		Data: map[string]any{
			"topic":    detail.Name,
			"revision": detail.Revision,
			"uri":      detail.URI,
			"scope":    scope,
		},
	}, nil
}

func extractMemoryDescription(content, fallback string) string {
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			runes := []rune(trimmed)
			if len(runes) > 110 {
				return string(runes[:110])
			}
			return trimmed
		}
	}
	return fallback
}

// ============================================================================
// Internal Agent Bridge WorkItem Scope Enforcement (INTERNAL-008..013)
// ============================================================================

// InternalCallerScope carries the authenticated Run token scope for internal bridge calls.
type InternalCallerScope struct {
	RunID      string
	SessionID  string
	BotID      string
	ProjectID  *string
	SwarmID    *string
	DispatchID *string
}

// ResolveOwnerBotID resolves a Bot ID or case-insensitive Bot name to an active Bot ID.
func (s *WorkItemService) ResolveOwnerBotID(ctx context.Context, rawRef string) (string, error) {
	trimmed := strings.TrimSpace(rawRef)
	if trimmed == "" {
		return "", errno.ValidationError.WithMessage("owner bot reference must not be empty.")
	}
	row, err := s.db.ReaderQuery.Bot.WithContext(ctx).
		Where(s.db.ReaderQuery.Bot.ID.Eq(trimmed), s.db.ReaderQuery.Bot.ArchivedAt.IsNull()).
		First()
	if err == nil {
		return row.ID, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return "", err
	}
	nameKey, kErr := NormalizeBotNameKey(trimmed)
	if kErr != nil {
		return "", errno.ResourceNotFound.WithMessage(fmt.Sprintf("Active bot %q was not found.", trimmed))
	}
	byName, err := s.db.ReaderQuery.Bot.WithContext(ctx).
		Where(s.db.ReaderQuery.Bot.NameKey.Eq(nameKey), s.db.ReaderQuery.Bot.ArchivedAt.IsNull()).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", errno.ResourceNotFound.WithMessage(fmt.Sprintf("Active bot %q was not found.", trimmed))
		}
		return "", err
	}
	return byName.ID, nil
}

// InternalListItems lists work items visible inside caller's Bot or Swarm scope.
func (s *WorkItemService) InternalListItems(
	ctx context.Context,
	caller InternalCallerScope,
	opts ListWorkItemsOptions,
) (*WorkItemListResponse, error) {
	limit := clampPageLimit(opts.Limit, DefaultItemsPageLimit, MaxItemsPageLimit)
	curUpdated, curID, hasCursor, err := DecodePairCursor(opts.Cursor)
	if err != nil {
		return nil, err
	}
	callerSwarmID, err := s.resolveCallerSwarmID(ctx, caller)
	if err != nil {
		return nil, err
	}

	unscopedParent := false
	if opts.ParentItemID != nil && *opts.ParentItemID != "" {
		parentRow, pErr := s.db.ReaderQuery.WorkItem.WithContext(ctx).
			Where(s.db.ReaderQuery.WorkItem.ID.Eq(*opts.ParentItemID)).First()
		if pErr == nil {
			canView, _, sErr := s.hasInternalWriteScope(ctx, parentRow, caller, callerSwarmID)
			if sErr == nil && canView {
				unscopedParent = true
			}
		}
	}

	db := s.db.ReaderDB.WithContext(ctx).Model(&model.WorkItem{})
	db = applyWorkItemListFilters(db, opts, curUpdated, curID, hasCursor)
	if !unscopedParent {
		if callerSwarmID != "" {
			db = db.Where(
				"(owner_bot_id = ? OR origin_bot_id = ? OR swarm_task_id IN (SELECT id FROM swarm_tasks WHERE swarm_id = ?))",
				caller.BotID, caller.BotID, callerSwarmID,
			)
		} else {
			db = db.Where("(owner_bot_id = ? OR origin_bot_id = ?)", caller.BotID, caller.BotID)
		}
	}

	var rows []*model.WorkItem
	if err := db.Order("updated_at DESC, id DESC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("internal list work items: %w", err)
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

// InternalGetItem fetches a work item detail after asserting read scope (including child->parent readonly).
func (s *WorkItemService) InternalGetItem(ctx context.Context, caller InternalCallerScope, itemID string) (*WorkItemDetailView, error) {
	row, err := s.loadWorkItemReadRow(ctx, itemID)
	if err != nil {
		return nil, err
	}
	if err := s.assertInternalScope(ctx, row, caller, true); err != nil {
		return nil, err
	}
	return s.GetItem(ctx, itemID)
}

// InternalCreateItem validates referenced parent/dependencies/swarm_task scope before creating a work item.
func (s *WorkItemService) InternalCreateItem(ctx context.Context, caller InternalCallerScope, in CreateWorkItemInput) (*WorkItemView, error) {
	if in.SwarmTaskID != nil {
		if err := s.assertSwarmTaskInScope(ctx, *in.SwarmTaskID, caller); err != nil {
			return nil, err
		}
	}
	if in.ParentItemID != nil {
		parentRow, err := s.loadWorkItemReadRow(ctx, *in.ParentItemID)
		if err != nil {
			return nil, err
		}
		if err := s.assertInternalScope(ctx, parentRow, caller, false); err != nil {
			return nil, err
		}
	}
	for _, depID := range dedupeIDs(in.DependsOnItemIDs) {
		depRow, err := s.loadWorkItemReadRow(ctx, depID)
		if err != nil {
			return nil, err
		}
		if err := s.assertInternalScope(ctx, depRow, caller, false); err != nil {
			return nil, err
		}
	}
	return s.CreateItem(ctx, in)
}

// InternalUpdateItem enforces write scope, forbids unbinding swarm_task_id, and forbids force=true.
func (s *WorkItemService) InternalUpdateItem(
	ctx context.Context,
	caller InternalCallerScope,
	itemID string,
	in UpdateWorkItemInput,
) (*WorkItemView, error) {
	row, err := s.loadWorkItemReadRow(ctx, itemID)
	if err != nil {
		return nil, err
	}
	if err := s.assertInternalScope(ctx, row, caller, false); err != nil {
		return nil, err
	}
	if in.SetSwarmTaskID {
		if row.SwarmTaskID != nil && !equalStrPtr(in.SwarmTaskID, row.SwarmTaskID) {
			return nil, errno.WorkItemScopeForbidden.WithMessage(
				fmt.Sprintf("Bot %q cannot unbind or replace existing swarm_task_id %q on work item %q.", caller.BotID, *row.SwarmTaskID, itemID),
			)
		}
		if in.SwarmTaskID != nil {
			if err := s.assertSwarmTaskInScope(ctx, *in.SwarmTaskID, caller); err != nil {
				return nil, err
			}
		}
	}
	if in.SetParentItemID && in.ParentItemID != nil {
		parentRow, err := s.loadWorkItemReadRow(ctx, *in.ParentItemID)
		if err != nil {
			return nil, err
		}
		if err := s.assertInternalScope(ctx, parentRow, caller, false); err != nil {
			return nil, err
		}
	}
	in.Force = false
	in.ForceReason = nil
	return s.UpdateItem(ctx, itemID, in)
}

// InternalAddComment enforces write scope and binds author_kind="bot" + author_bot_id=caller.BotID.
func (s *WorkItemService) InternalAddComment(
	ctx context.Context,
	caller InternalCallerScope,
	itemID, body string,
	attachments []string,
) (*WorkItemCommentView, error) {
	row, err := s.loadWorkItemReadRow(ctx, itemID)
	if err != nil {
		return nil, err
	}
	if err := s.assertInternalScope(ctx, row, caller, false); err != nil {
		return nil, err
	}
	botID := caller.BotID
	return s.AddComment(ctx, itemID, CreateWorkItemCommentInput{
		AuthorKind:  CommentAuthorBot,
		AuthorBotID: &botID,
		Body:        body,
		Attachments: attachments,
	})
}

// InternalAddLink enforces write scope before binding a link to itemID.
func (s *WorkItemService) InternalAddLink(
	ctx context.Context,
	caller InternalCallerScope,
	itemID string,
	in CreateWorkItemLinkInput,
) (*WorkItemLinkView, error) {
	row, err := s.loadWorkItemReadRow(ctx, itemID)
	if err != nil {
		return nil, err
	}
	if err := s.assertInternalScope(ctx, row, caller, false); err != nil {
		return nil, err
	}
	return s.AddLink(ctx, itemID, in)
}

func (s *WorkItemService) loadWorkItemReadRow(ctx context.Context, itemID string) (*model.WorkItem, error) {
	row, err := s.db.ReaderQuery.WorkItem.WithContext(ctx).Where(s.db.ReaderQuery.WorkItem.ID.Eq(itemID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Work item %q was not found.", itemID))
		}
		return nil, err
	}
	return row, nil
}

func (s *WorkItemService) resolveCallerSwarmID(ctx context.Context, caller InternalCallerScope) (string, error) {
	if caller.SwarmID != nil && strings.TrimSpace(*caller.SwarmID) != "" {
		return strings.TrimSpace(*caller.SwarmID), nil
	}
	if caller.SessionID == "" {
		return "", nil
	}
	task, err := s.db.ReaderQuery.SwarmTask.WithContext(ctx).
		Where(s.db.ReaderQuery.SwarmTask.CoordinatorSessionID.Eq(caller.SessionID)).
		First()
	if err == nil {
		return task.SwarmID, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return "", err
	}
	task2, err := s.db.ReaderQuery.SwarmTask.WithContext(ctx).
		Where(s.db.ReaderQuery.SwarmTask.AssignedSessionID.Eq(caller.SessionID)).
		First()
	if err == nil {
		return task2.SwarmID, nil
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	return "", err
}

func (s *WorkItemService) assertSwarmTaskInScope(ctx context.Context, swarmTaskID string, caller InternalCallerScope) error {
	callerSwarm, err := s.resolveCallerSwarmID(ctx, caller)
	if err != nil {
		return err
	}
	task, err := s.db.ReaderQuery.SwarmTask.WithContext(ctx).Where(s.db.ReaderQuery.SwarmTask.ID.Eq(swarmTaskID)).First()
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if callerSwarm == "" || task == nil || task.SwarmID != callerSwarm {
		return errno.WorkItemScopeForbidden.WithMessage(fmt.Sprintf("Swarm task %q is outside caller swarm scope.", swarmTaskID))
	}
	return nil
}

func (s *WorkItemService) hasInternalWriteScope(
	ctx context.Context,
	row *model.WorkItem,
	caller InternalCallerScope,
	knownSwarmID string,
) (bool, string, error) {
	if isBotOwnerOrOrigin(row, caller.BotID) {
		return true, knownSwarmID, nil
	}
	if s.isParentOwnedByBot(ctx, row.ParentItemID, caller.BotID) {
		return true, knownSwarmID, nil
	}
	callerSwarm := knownSwarmID
	if callerSwarm == "" {
		var err error
		callerSwarm, err = s.resolveCallerSwarmID(ctx, caller)
		if err != nil {
			return false, "", err
		}
	}
	if s.isSwarmTaskVisibleToCaller(ctx, row.SwarmTaskID, caller.BotID, callerSwarm) {
		return true, callerSwarm, nil
	}
	return false, callerSwarm, nil
}

func isBotOwnerOrOrigin(row *model.WorkItem, botID string) bool {
	return row.OwnerBotID == botID || (row.OriginBotID != nil && *row.OriginBotID == botID)
}

func (s *WorkItemService) isParentOwnedByBot(ctx context.Context, parentID *string, botID string) bool {
	if parentID == nil {
		return false
	}
	parent, err := s.db.ReaderQuery.WorkItem.WithContext(ctx).Where(s.db.ReaderQuery.WorkItem.ID.Eq(*parentID)).First()
	return err == nil && isBotOwnerOrOrigin(parent, botID)
}

func (s *WorkItemService) isSwarmTaskVisibleToCaller(ctx context.Context, swarmTaskID *string, botID, callerSwarm string) bool {
	if swarmTaskID == nil {
		return false
	}
	task, err := s.db.ReaderQuery.SwarmTask.WithContext(ctx).Where(s.db.ReaderQuery.SwarmTask.ID.Eq(*swarmTaskID)).First()
	if err != nil {
		return false
	}
	if (task.AssignedBotID != nil && *task.AssignedBotID == botID) ||
		(task.OriginBotID != nil && *task.OriginBotID == botID) {
		return true
	}
	return callerSwarm != "" && task.SwarmID == callerSwarm
}

func (s *WorkItemService) assertInternalScope(
	ctx context.Context,
	row *model.WorkItem,
	caller InternalCallerScope,
	allowChildParentReadonly bool,
) error {
	allowed, _, err := s.hasInternalWriteScope(ctx, row, caller, "")
	if err != nil {
		return err
	}
	if allowed {
		return nil
	}
	if allowChildParentReadonly {
		cnt, cErr := s.db.ReaderQuery.WorkItem.WithContext(ctx).
			Where(
				s.db.ReaderQuery.WorkItem.ParentItemID.Eq(row.ID),
				s.db.ReaderQuery.WorkItem.OwnerBotID.Eq(caller.BotID),
			).
			Count()
		if cErr == nil && cnt > 0 {
			return nil
		}
	}
	return errno.WorkItemScopeForbidden.WithMessage(
		fmt.Sprintf("Bot %q is not authorized to access work item %q.", caller.BotID, row.ID),
	).WithDetails(map[string]string{"item_id": row.ID, "caller_bot_id": caller.BotID})
}

// ============================================================================
// Hot-Path Ask/Inbox Inline Resolution Waiter Registry
// ============================================================================

// AskWaiterRegistry coordinates inline waiters for POST /internal/v1/ask --wait
// with POST /v1/inbox/:item_id/resolve so resolutions wake waiting runs immediately.
type AskWaiterRegistry struct {
	mu      sync.Mutex
	waiters map[string]chan *InboxResolutionResult
}

// NewAskWaiterRegistry constructs an empty AskWaiterRegistry.
func NewAskWaiterRegistry() *AskWaiterRegistry {
	return &AskWaiterRegistry{waiters: make(map[string]chan *InboxResolutionResult)}
}

// Register creates a buffered notification channel for inboxItemID.
func (r *AskWaiterRegistry) Register(inboxItemID string) <-chan *InboxResolutionResult {
	ch := make(chan *InboxResolutionResult, 1)
	r.mu.Lock()
	r.waiters[inboxItemID] = ch
	r.mu.Unlock()
	return ch
}

// Discard removes any pending waiter channel for inboxItemID.
func (r *AskWaiterRegistry) Discard(inboxItemID string) {
	r.mu.Lock()
	delete(r.waiters, inboxItemID)
	r.mu.Unlock()
}

// Notify delivers res to a waiting caller if registered and returns true when
// an inline waiter was woken (resumed_via="inline").
func (r *AskWaiterRegistry) Notify(inboxItemID string, res *InboxResolutionResult) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	ch, ok := r.waiters[inboxItemID]
	if ok {
		delete(r.waiters, inboxItemID)
	}
	r.mu.Unlock()
	if !ok {
		return false
	}
	select {
	case ch <- res:
	default:
	}
	return true
}

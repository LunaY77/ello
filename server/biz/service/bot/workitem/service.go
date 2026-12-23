// Package workitem manages the WorkItem hierarchy (depth <= 3), bounded-BFS
// dependency DAG, optimistic-locked state machine, 5-gate done closing
// verification, comments, links, needs_you interactive Q&A flows, internal
// agent bridge scoping, and sandboxed Range-streaming attachments.
//
// Security and concurrency invariants:
//   - All writes run inside SQLite BEGIN IMMEDIATE transactions paired with
//     atomic change_events Outbox records and optimistic revision checks.
//   - Transitioning to "done" enforces all 5 closing gates (open children,
//     upstream dependencies, pending linked Inbox items, linked swarm task
//     completion, and verification policy/receipts). Malformed
//     verification_policy_json fails closed rather than bypassing gates.
//   - Internal agent bridge calls enforce strict Bot/Swarm visibility scopes,
//     forbid unbinding swarm_task_id, and always clear Force/ForceReason.
package workitem

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"gorm.io/gen/field"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	sessjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// Option configures optional dependencies on Service.
type Option func(*Service)

// WithBotNameNormalizer injects the canonical Bot name-key normalizer used by
// ResolveOwnerBotID without importing the parent bot package.
func WithBotNameNormalizer(fn func(string) (string, error)) Option {
	return func(s *Service) {
		if fn != nil {
			s.normalizeBotName = fn
		}
	}
}

// WithCommentWakePort injects the session wake-up port triggered after a human
// user commits a comment on a work item.
func WithCommentWakePort(port CommentWakePort) Option {
	return func(s *Service) {
		s.commentWake = port
	}
}

// WithActivityPublisher injects the session.activity publisher used to record
// work item creation and status transitions in the originating session timeline.
func WithActivityPublisher(pub sessjournal.ActivityPublisher) Option {
	return func(s *Service) {
		s.activity = pub
	}
}

// Service manages the full WorkItem state machine, comments, links, bounded DAG
// dependencies, needs_you interactive questions, done closing gates, internal
// agent bridge operations, and optional sandboxed attachment Range streaming.
type Service struct {
	db               *dal.DBPair
	attachments      *AttachmentStore
	logger           *slog.Logger
	normalizeBotName func(string) (string, error)
	commentWake      CommentWakePort
	waiters          *inbox.AskWaiterRegistry

	activityMu sync.RWMutex
	activity   sessjournal.ActivityPublisher
}

// SetActivityPublisher attaches or replaces the session.activity publisher used
// to record work item creation and status transitions in the session timeline.
func (s *Service) SetActivityPublisher(pub sessjournal.ActivityPublisher) {
	if s == nil {
		return
	}
	s.activityMu.Lock()
	s.activity = pub
	s.activityMu.Unlock()
}

func (s *Service) activityPublisher() sessjournal.ActivityPublisher {
	if s == nil {
		return nil
	}
	s.activityMu.RLock()
	pub := s.activity
	s.activityMu.RUnlock()
	return pub
}

func (s *Service) emitWorkItemActivity(
	ctx context.Context,
	sessionID string,
	runID *string,
	itemID, title string,
	status Status,
	summary string,
) *model.SessionNode {
	return s.emitWorkItemVerbActivity(ctx, sessionID, runID, itemID, title, status, sessjournal.ActivityVerbItemUpdated, summary)
}

func (s *Service) emitWorkItemCommentActivity(
	ctx context.Context,
	sessionID string,
	runID *string,
	itemID, title string,
	status Status,
	commentBody string,
) *model.SessionNode {
	summary := strings.TrimSpace(commentBody)
	if summary == "" {
		summary = "Added comment"
	}
	return s.emitWorkItemVerbActivity(ctx, sessionID, runID, itemID, title, status, sessjournal.ActivityVerbCommented, summary)
}

func (s *Service) emitWorkItemVerbActivity(
	ctx context.Context,
	sessionID string,
	runID *string,
	itemID, title string,
	status Status,
	verb sessjournal.ActivityVerb,
	summary string,
) *model.SessionNode {
	pub := s.activityPublisher()
	cleanSID := strings.TrimSpace(sessionID)
	cleanItemID := strings.TrimSpace(itemID)
	if pub == nil || cleanSID == "" || cleanItemID == "" {
		return nil
	}
	if strings.TrimSpace(summary) == "" {
		summary = workItemStatusSummary(status, nil)
	}
	node, err := pub.PublishActivity(ctx, cleanSID, sessjournal.SessionActivityEvent{
		ActivityID:   "work_item:" + cleanItemID,
		Domain:       sessjournal.ActivityDomainWorkItem,
		Verb:         verb,
		EntityID:     cleanItemID,
		State:        string(status),
		SubjectLabel: title,
		Summary:      summary,
		TargetKind:   sessjournal.ActivityTargetWorkItem,
		TargetID:     cleanItemID,
	}, runID)
	if err != nil {
		s.logger.WarnContext(ctx, "workitem: failed to publish session.activity notice",
			"session_id", cleanSID, "item_id", cleanItemID, "verb", verb, "state", status, "err", err)
		return nil
	}
	return node
}

func resolveActivitySessionID(callerSID string, itemSID *string) string {
	if s := strings.TrimSpace(callerSID); s != "" {
		return s
	}
	if itemSID != nil {
		return strings.TrimSpace(*itemSID)
	}
	return ""
}

func optionalNonEmptyPtr(raw string) *string {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return nil
	}
	return &cleaned
}

func workItemStatusSummary(status Status, waitingNote *string) string {
	switch status {
	case StatusPlanned:
		return "Planned"
	case StatusInProgress:
		return "In progress"
	case StatusWaiting:
		if waitingNote != nil && strings.TrimSpace(*waitingNote) != "" {
			return "Waiting: " + strings.TrimSpace(*waitingNote)
		}
		return "Waiting"
	case StatusNeedsYou:
		return "Needs you"
	case StatusDone:
		return "Done"
	case StatusCancelled:
		return "Cancelled"
	default:
		return string(status)
	}
}

func workItemCreateSummary(status Status, waitingNote *string) string {
	return "Created (" + workItemStatusSummary(status, waitingNote) + ")"
}

func workItemTransitionSummary(prev, next Status, waitingNote *string) string {
	if next == StatusWaiting && waitingNote != nil && strings.TrimSpace(*waitingNote) != "" {
		return "Waiting: " + strings.TrimSpace(*waitingNote)
	}
	if prev != "" && prev != next {
		return fmt.Sprintf("%s -> %s", workItemStatusSummary(prev, nil), workItemStatusSummary(next, nil))
	}
	return workItemStatusSummary(next, waitingNote)
}

// SetCommentWakePort attaches or replaces the CommentWakePort used to wake the
// owning Bot session when a human user posts a work item comment.
func (s *Service) SetCommentWakePort(port CommentWakePort) {
	if s != nil {
		s.commentWake = port
	}
}

// SetAskWaiters attaches the inline AskWaiterRegistry so work item cancellation
// and ask superseding can unblock waiting runs immediately.
func (s *Service) SetAskWaiters(w *inbox.AskWaiterRegistry) {
	if s != nil && w != nil {
		s.waiters = w
	}
}

// NewService constructs a Service backed by db and optional attachmentsDir
// (anchored via Go 1.25 os.OpenRoot for Range streaming).
func NewService(db *dal.DBPair, attachmentsDir string, logger *slog.Logger, opts ...Option) (*Service, error) {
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
	s := &Service{
		db:               db,
		attachments:      store,
		logger:           logger,
		normalizeBotName: defaultNormalizeBotNameKey,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s, nil
}

func defaultNormalizeBotNameKey(raw string) (string, error) {
	cleaned := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(raw), "@"))
	if cleaned == "" {
		return "", errno.InvalidBotName.WithMessage("Bot name must not be empty.")
	}
	return cases.Fold().String(cleaned), nil
}

// OpenAttachmentRange streams an attachment inside the configured os.OpenRoot
// directory with full HTTP Range: bytes=start-end (200/206/416) semantics.
func (s *Service) OpenAttachmentRange(ctx context.Context, relPath, rangeHeader string) (*AttachmentRangeResult, error) {
	if s.attachments == nil {
		return nil, errno.ServiceUnavailable.WithMessage("Attachment store is not configured.")
	}
	return s.attachments.OpenRange(ctx, relPath, rangeHeader)
}

// SaveAttachment validates target item existence and persists an uploaded file
// inside the os.OpenRoot attachment sandbox.
func (s *Service) SaveAttachment(
	ctx context.Context,
	itemID, rawFilename, contentType string,
	data []byte,
) (*AttachmentView, error) {
	if s.attachments == nil {
		return nil, errno.ServiceUnavailable.WithMessage("Attachment store is not configured.")
	}
	if _, err := s.loadReadRow(ctx, itemID); err != nil {
		return nil, err
	}
	return s.attachments.Save(ctx, itemID, rawFilename, contentType, data)
}

// ReadAttachmentBase64 loads an attachment inside the os.OpenRoot sandbox as
// standard base64 for authenticated client rendering.
func (s *Service) ReadAttachmentBase64(ctx context.Context, itemID, filename string) (*AttachmentView, error) {
	if s.attachments == nil {
		return nil, errno.ServiceUnavailable.WithMessage("Attachment store is not configured.")
	}
	if _, err := s.loadReadRow(ctx, itemID); err != nil {
		return nil, err
	}
	return s.attachments.ReadBase64(ctx, itemID, filename)
}

// MaxCommentBodyRunes caps work item comment bodies across both HTTP and CLI validation.
const MaxCommentBodyRunes = 16000

// CreateItem creates a work item inside BEGIN IMMEDIATE, enforcing tree depth
// <= 3 and acyclic initial dependencies. Non-"bot_"-prefixed OwnerBotID values
// are resolved by active Bot name so both public and internal callers can pass
// either a Bot ID or Bot name.
func (s *Service) CreateItem(ctx context.Context, in CreateInput) (*View, error) {
	return s.createItem(ctx, in, "", "")
}

func (s *Service) createItem(ctx context.Context, in CreateInput, callerSessionID, callerRunID string) (*View, error) {
	title, status, priority, err := validateCreateWorkItem(in)
	if err != nil {
		return nil, err
	}
	rawOwner := strings.TrimSpace(in.OwnerBotID)
	if !strings.HasPrefix(rawOwner, constants.PrefixBot) {
		resolvedOwner, rErr := s.ResolveOwnerBotID(ctx, rawOwner)
		if rErr != nil {
			return nil, rErr
		}
		in.OwnerBotID = resolvedOwner
	} else {
		in.OwnerBotID = rawOwner
	}
	itemID, err := constants.NewPrefixedID(constants.PrefixWorkItem)
	if err != nil {
		return nil, fmt.Errorf("generate work item id: %w", err)
	}
	now := s.db.NowISO()
	var closedAt *string
	if isTerminalStatus(status) {
		closedAt = &now
	}

	var created *model.WorkItem
	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := ensureForeignRefsInTx(ctx, tx, &in.OwnerBotID, in.OriginBotID, in.ProjectID, in.WorktreeID, in.SessionID, in.SwarmTaskID); err != nil {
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
	view := &views[0]
	if targetSID := resolveActivitySessionID(callerSessionID, view.SessionID); targetSID != "" {
		runIDPtr := optionalNonEmptyPtr(callerRunID)
		if node := s.emitWorkItemActivity(
			ctx,
			targetSID,
			runIDPtr,
			view.ID,
			view.Title,
			view.Status,
			workItemCreateSummary(view.Status, view.WaitingNote),
		); node != nil {
			if s.backfillWorkItemSource(ctx, view.ID, node.SessionID, node.NodeID) {
				view.Source = sourceViewFromNode(node, runIDPtr)
			}
		}
	}
	return view, nil
}

// GetItem fetches a work item with hydrated children, dependencies, reverse
// dependents, links, comments, and resolved Swarm ID.
func (s *Service) GetItem(ctx context.Context, itemID string) (*DetailView, error) {
	row, err := s.loadReadRow(ctx, itemID)
	if err != nil {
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
	dependentRows, err := s.db.ReaderQuery.ItemDependency.WithContext(ctx).
		Where(s.db.ReaderQuery.ItemDependency.DependsOnItemID.Eq(itemID)).
		Order(s.db.ReaderQuery.ItemDependency.CreatedAt.Asc(), s.db.ReaderQuery.ItemDependency.ItemID.Asc()).
		Find()
	if err != nil {
		return nil, err
	}
	deps, dependents, err := s.hydrateDependencyViews(ctx, depRows, dependentRows)
	if err != nil {
		return nil, err
	}
	linkRows, err := s.db.ReaderQuery.WorkItemLink.WithContext(ctx).
		Where(s.db.ReaderQuery.WorkItemLink.ItemID.Eq(itemID)).
		Order(s.db.ReaderQuery.WorkItemLink.CreatedAt.Asc(), s.db.ReaderQuery.WorkItemLink.ID.Asc()).
		Find()
	if err != nil {
		return nil, err
	}
	links := make([]LinkView, len(linkRows))
	for i, l := range linkRows {
		links[i] = LinkView{
			ID:          l.ID,
			ItemID:      l.ItemID,
			LinkKind:    LinkKind(l.LinkKind),
			TargetRef:   l.TargetRef,
			InboxItemID: l.InboxItemID,
			Label:       l.Label,
			CreatedAt:   l.CreatedAt,
		}
	}
	swarmIDVal, err := s.resolveWorkItemSwarmID(ctx, row, linkRows)
	if err != nil {
		return nil, err
	}
	var swarmID *string
	if swarmIDVal != "" {
		swarmID = &swarmIDVal
	}
	commentRows, err := s.db.ReaderQuery.WorkItemComment.WithContext(ctx).
		Where(s.db.ReaderQuery.WorkItemComment.ItemID.Eq(itemID)).
		Order(s.db.ReaderQuery.WorkItemComment.CreatedAt.Asc(), s.db.ReaderQuery.WorkItemComment.ID.Asc()).
		Limit(MaxItemsPageLimit).
		Find()
	if err != nil {
		return nil, err
	}
	comments, err := s.hydrateCommentViews(ctx, commentRows)
	if err != nil {
		return nil, err
	}
	return &DetailView{
		View:         baseViews[0],
		Children:     childViews,
		Dependencies: deps,
		Dependents:   dependents,
		Links:        links,
		Comments:     comments,
		SwarmID:      swarmID,
	}, nil
}

// hydrateDependencyViews batch-loads peer work item titles and statuses for
// both upstream dependencies (peer = depends_on_item_id) and downstream
// dependents (peer = item_id) in a single SQLite query.
func (s *Service) hydrateDependencyViews(
	ctx context.Context,
	depRows, dependentRows []*model.ItemDependency,
) ([]DependencyView, []DependencyView, error) {
	peerIDs := make(map[string]struct{}, len(depRows)+len(dependentRows))
	for _, d := range depRows {
		peerIDs[d.DependsOnItemID] = struct{}{}
	}
	for _, d := range dependentRows {
		peerIDs[d.ItemID] = struct{}{}
	}
	type peerMeta struct {
		title  string
		status Status
	}
	peers := make(map[string]peerMeta, len(peerIDs))
	if len(peerIDs) > 0 {
		wi := s.db.ReaderQuery.WorkItem
		rows, err := wi.WithContext(ctx).
			Select(wi.ID, wi.Title, wi.Status).
			Where(wi.ID.In(mapKeys(peerIDs)...)).
			Find()
		if err != nil {
			return nil, nil, err
		}
		for _, r := range rows {
			peers[r.ID] = peerMeta{title: r.Title, status: Status(r.Status)}
		}
	}
	deps := make([]DependencyView, len(depRows))
	for i, d := range depRows {
		dv := DependencyView{ItemID: d.ItemID, DependsOnItemID: d.DependsOnItemID, CreatedAt: d.CreatedAt}
		if p, ok := peers[d.DependsOnItemID]; ok {
			t := p.title
			st := p.status
			dv.Title = &t
			dv.Status = &st
		}
		deps[i] = dv
	}
	dependents := make([]DependencyView, len(dependentRows))
	for i, d := range dependentRows {
		dv := DependencyView{ItemID: d.ItemID, DependsOnItemID: d.DependsOnItemID, CreatedAt: d.CreatedAt}
		if p, ok := peers[d.ItemID]; ok {
			t := p.title
			st := p.status
			dv.Title = &t
			dv.Status = &st
		}
		dependents[i] = dv
	}
	return deps, dependents, nil
}

// resolveWorkItemSwarmID deterministically extracts the authoritative swarm_id
// for a work item from its bound swarm_task_id, reverse swarm_tasks.work_item_id,
// swarm_task/swarm_dispatch work_item_links, or worker assigned_session_id so
// clients never guess swarm_id with regex heuristics.
func (s *Service) resolveWorkItemSwarmID(
	ctx context.Context,
	row *model.WorkItem,
	links []*model.WorkItemLink,
) (string, error) {
	if row == nil {
		return "", nil
	}
	st := s.db.ReaderQuery.SwarmTask
	if row.SwarmTaskID != nil && strings.TrimSpace(*row.SwarmTaskID) != "" {
		task, err := st.WithContext(ctx).
			Select(st.SwarmID).
			Where(st.ID.Eq(strings.TrimSpace(*row.SwarmTaskID))).
			First()
		if err == nil && task != nil && strings.TrimSpace(task.SwarmID) != "" {
			return strings.TrimSpace(task.SwarmID), nil
		}
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return "", err
		}
	}
	if task, err := st.WithContext(ctx).
		Select(st.SwarmID).
		Where(st.WorkItemID.Eq(row.ID)).
		Order(st.UpdatedAt.Desc(), st.ID.Desc()).
		First(); err == nil && task != nil && strings.TrimSpace(task.SwarmID) != "" {
		return strings.TrimSpace(task.SwarmID), nil
	} else if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return "", err
	}

	var (
		linkedTaskIDs     []string
		linkedDispatchIDs []string
		directSwarmIDs    []string
	)
	for _, l := range links {
		ref := strings.TrimSpace(l.TargetRef)
		if ref == "" {
			continue
		}
		switch LinkKind(l.LinkKind) {
		case LinkKindSwarmTask:
			if strings.HasPrefix(ref, constants.PrefixSwarm) {
				directSwarmIDs = append(directSwarmIDs, ref)
			} else {
				linkedTaskIDs = append(linkedTaskIDs, ref)
			}
		case LinkKindSwarmDispatch:
			linkedDispatchIDs = append(linkedDispatchIDs, ref)
		}
	}
	if len(linkedTaskIDs) > 0 {
		task, err := st.WithContext(ctx).
			Select(st.SwarmID).
			Where(st.ID.In(linkedTaskIDs...)).
			Order(st.UpdatedAt.Desc(), st.ID.Desc()).
			First()
		if err == nil && task != nil && strings.TrimSpace(task.SwarmID) != "" {
			return strings.TrimSpace(task.SwarmID), nil
		}
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return "", err
		}
	}
	if len(linkedDispatchIDs) > 0 {
		var found struct {
			SwarmID string
		}
		err := s.db.ReaderDB.WithContext(ctx).
			Table("swarm_dispatches AS d").
			Select("t.swarm_id").
			Joins("JOIN swarm_tasks AS t ON t.id = d.task_id").
			Where("d.id IN ?", linkedDispatchIDs).
			Order("d.started_at DESC, d.id DESC").
			Limit(1).
			Take(&found).Error
		if err == nil && strings.TrimSpace(found.SwarmID) != "" {
			return strings.TrimSpace(found.SwarmID), nil
		}
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return "", err
		}
	}
	if len(directSwarmIDs) > 0 {
		task, err := st.WithContext(ctx).
			Select(st.SwarmID).
			Where(st.SwarmID.In(directSwarmIDs...)).
			Order(st.UpdatedAt.Desc(), st.ID.Desc()).
			First()
		if err == nil && task != nil && strings.TrimSpace(task.SwarmID) != "" {
			return strings.TrimSpace(task.SwarmID), nil
		}
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return "", err
		}
	}
	if row.SessionID != nil && strings.TrimSpace(*row.SessionID) != "" {
		task, err := st.WithContext(ctx).
			Select(st.SwarmID).
			Where(st.AssignedSessionID.Eq(strings.TrimSpace(*row.SessionID))).
			Order(st.UpdatedAt.Desc(), st.ID.Desc()).
			First()
		if err == nil && task != nil && strings.TrimSpace(task.SwarmID) != "" {
			return strings.TrimSpace(task.SwarmID), nil
		}
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return "", err
		}
	}
	return "", nil
}

// ListItems returns filtered, keyset-paginated work items ordered by (updated_at DESC, id DESC).
func (s *Service) ListItems(ctx context.Context, opts ListOptions) (*ListResponse, error) {
	limit := inbox.ClampPageLimit(opts.Limit, DefaultItemsPageLimit, MaxItemsPageLimit)
	curUpdated, curID, hasCursor, err := inbox.DecodePairCursor(opts.Cursor)
	if err != nil {
		return nil, err
	}
	db := s.db.ReaderDB.WithContext(ctx).Model(&model.WorkItem{})
	db = applyListFilters(db, opts, curUpdated, curID, hasCursor)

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
		enc := inbox.EncodeCursor(last.UpdatedAt, last.ID)
		nextCursor = &enc
	}
	return &ListResponse{Items: views, NextCursor: nextCursor, HasMore: hasMore}, nil
}

// UpdateItem applies optimistic-locked updates, state transition validation,
// done closing gates, and optional reparenting. When in.AutoRevision is true,
// the service loads the latest revision and retries concurrent CAS conflicts
// up to 5 times. No-op updates (zero effective field changes, including
// marking an already-done item as done) return the current view without
// incrementing revision.
func (s *Service) UpdateItem(ctx context.Context, itemID string, in UpdateInput) (*View, error) {
	return s.updateItem(ctx, itemID, in, "", "")
}

func (s *Service) updateItem(ctx context.Context, itemID string, in UpdateInput, callerSessionID, callerRunID string) (*View, error) {
	if err := validateUpdateWorkItem(in); err != nil {
		return nil, err
	}
	if in.OwnerBotID != nil {
		rawOwner := strings.TrimSpace(*in.OwnerBotID)
		if rawOwner != "" && !strings.HasPrefix(rawOwner, constants.PrefixBot) {
			resolvedOwner, rErr := s.ResolveOwnerBotID(ctx, rawOwner)
			if rErr != nil {
				return nil, rErr
			}
			in.OwnerBotID = &resolvedOwner
		} else if rawOwner != *in.OwnerBotID {
			in.OwnerBotID = &rawOwner
		}
	}
	maxAttempts := 1
	if in.AutoRevision {
		maxAttempts = 5
	}
	var (
		updatedRow      *model.WorkItem
		prevStatus      Status
		statusCommentID string
		didChange       bool
		cancelledIDs    []string
		lastErr         error
	)
	for attempt := 0; attempt < maxAttempts; attempt++ {
		now := s.db.NowISO()
		err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
			row, oldStatus, stCommentID, extraEvs, dismissedIDs, changed, txErr := s.updateWorkItemInTx(ctx, tx, itemID, in, now)
			if txErr != nil {
				return nil, txErr
			}
			updatedRow = row
			prevStatus = oldStatus
			statusCommentID = stCommentID
			didChange = changed
			cancelledIDs = dismissedIDs
			if !changed {
				return nil, nil
			}
			rev := row.Revision
			events := make([]dal.OutboxEvent, 0, len(extraEvs)+1)
			events = append(events, extraEvs...)
			events = append(events, dal.OutboxEvent{
				Entity:   "work_item",
				Action:   dal.ChangeActionUpdated,
				EntityID: row.ID,
				Scope:    workItemScope(row),
				Revision: &rev,
				Patch:    workItemPatch{Status: row.Status, Title: row.Title, OwnerBotID: row.OwnerBotID},
			})
			return events, nil
		})
		if err == nil {
			lastErr = nil
			break
		}
		lastErr = err
		if !in.AutoRevision || !errors.Is(err, errno.RevisionConflict) {
			return nil, err
		}
	}
	if lastErr != nil {
		return nil, lastErr
	}
	s.notifyDismissedWaiters(in.Waiters, cancelledIDs)
	views, err := s.hydrateWorkItems(ctx, []*model.WorkItem{updatedRow})
	if err != nil {
		return nil, err
	}
	view := &views[0]
	if didChange && view.Status != prevStatus {
		if targetSID := resolveActivitySessionID(callerSessionID, view.SessionID); targetSID != "" {
			runIDPtr := optionalNonEmptyPtr(callerRunID)
			if node := s.emitWorkItemActivity(
				ctx,
				targetSID,
				runIDPtr,
				view.ID,
				view.Title,
				view.Status,
				workItemTransitionSummary(prevStatus, view.Status, view.WaitingNote),
			); node != nil && statusCommentID != "" {
				s.backfillCommentSource(ctx, view.ID, statusCommentID, node.SessionID, node.NodeID, runIDPtr)
			}
		}
	}
	return view, nil
}

func (s *Service) updateWorkItemInTx(
	ctx context.Context,
	tx *query.Query,
	itemID string,
	in UpdateInput,
	now string,
) (*model.WorkItem, Status, string, []dal.OutboxEvent, []string, bool, error) {
	row, err := loadWorkItemOr404InTx(ctx, tx, itemID)
	if err != nil {
		return nil, "", "", nil, nil, false, err
	}
	if !in.AutoRevision && row.Revision != in.ExpectedRevision {
		return nil, "", "", nil, nil, false, errno.RevisionConflict.WithMessage(
			fmt.Sprintf("Work item %q revision mismatch: expected %d, current %d.", itemID, in.ExpectedRevision, row.Revision),
		)
	}
	prevStatus := Status(row.Status)
	prevOwnerBotID := row.OwnerBotID
	prevWaitingNote := trimmedOptionalStr(row.WaitingNote)
	// Short-circuit empty updates and idempotent duplicate transitions (such as
	// setting an already-done item to done) without bumping revision.
	if !hasEffectiveWorkItemChange(row, in) {
		return row, prevStatus, "", nil, nil, false, nil
	}
	effectiveTaskID := row.SwarmTaskID
	if in.SetSwarmTaskID {
		effectiveTaskID = in.SwarmTaskID
	}
	var (
		extraEvents     []dal.OutboxEvent
		dismissedIDs    []string
		statusCommentID string
	)
	statusChanged := in.Status != nil && string(*in.Status) != row.Status
	if statusChanged {
		if err := assertLegalTransition(row, *in.Status, in.Force, in.AllowReopen); err != nil {
			return nil, "", "", nil, nil, false, err
		}
		if *in.Status == StatusNeedsYou {
			if err := ensurePendingInboxForNeedsYouInTx(ctx, tx, row.ID); err != nil {
				return nil, "", "", nil, nil, false, err
			}
		}
		if *in.Status == StatusDone {
			forceCmtID, gErr := enforceDoneClosingGatesInTx(ctx, tx, s.logger, row, effectiveTaskID, in.Force, in.ForceReason, now)
			if gErr != nil {
				return nil, "", "", nil, nil, false, gErr
			}
			statusCommentID = forceCmtID
		}
		var voidReason string
		switch {
		case *in.Status == StatusCancelled:
			voidReason = "work_item_cancelled"
		case *in.Status == StatusDone && in.Force:
			voidReason = "work_item_force_done"
		case prevStatus == StatusNeedsYou && *in.Status != StatusNeedsYou:
			voidReason = fmt.Sprintf("work_item_status_changed_to_%s", *in.Status)
		}
		if voidReason != "" {
			evs, ids, vErr := supersedeOrVoidOpenAsksInTx(ctx, tx, row.ID, AskStateVoided, voidReason, now)
			if vErr != nil {
				return nil, "", "", nil, nil, false, vErr
			}
			extraEvents = append(extraEvents, evs...)
			dismissedIDs = ids
		}
	}
	if err := ensureForeignRefsInTx(
		ctx, tx,
		in.OwnerBotID, nil,
		optPtr(in.SetProjectID, in.ProjectID),
		optPtr(in.SetWorktreeID, in.WorktreeID),
		optPtr(in.SetSessionID, in.SessionID),
		optPtr(in.SetSwarmTaskID, in.SwarmTaskID),
	); err != nil {
		return nil, "", "", nil, nil, false, err
	}
	if in.SetParentItemID && !equalStrPtr(in.ParentItemID, row.ParentItemID) {
		if err := reparentWorkItemInTx(ctx, tx, row, in.ParentItemID, now); err != nil {
			return nil, "", "", nil, nil, false, err
		}
	}
	prevRevision := row.Revision
	applyMutFields(row, in, now)
	row.Revision++
	row.UpdatedAt = now

	wi := tx.WorkItem
	upd, err := wi.WithContext(ctx).
		Where(wi.ID.Eq(itemID), wi.Revision.Eq(prevRevision)).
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
		)
	if err != nil {
		return nil, "", "", nil, nil, false, err
	}
	if upd.RowsAffected == 0 {
		return nil, "", "", nil, nil, false, errno.RevisionConflict.WithMessage(
			fmt.Sprintf("Concurrent modification on work item %q.", itemID),
		)
	}

	// Auto-record system lifecycle events inside the same write transaction:
	//   - Status transitions emit strictly 1 record (force-done already recorded
	//     its gate-override status entry inside enforceDoneClosingGatesInTx).
	//   - Waiting-note updates while staying in waiting record the updated note.
	//   - Owner reassignments resolve pure Bot names (zero "@" prefix).
	forceDoneRecorded := statusChanged && Status(row.Status) == StatusDone && in.Force
	if statusChanged && !forceDoneRecorded {
		body := FormatStatusTransitionEvent(
			prevStatus,
			Status(row.Status),
			row.WaitingNote,
			in.CancelReason,
			in.ForceReason,
			in.Force,
		)
		cmtID, cErr := appendSystemEventWithIDInTx(ctx, tx, row.ID, body, now)
		if cErr != nil {
			return nil, "", "", nil, nil, false, cErr
		}
		statusCommentID = cmtID
	} else if !statusChanged && prevStatus == StatusWaiting && in.SetWaitingNote {
		newWaitingNote := trimmedOptionalStr(row.WaitingNote)
		if newWaitingNote != prevWaitingNote && newWaitingNote != "" {
			if cErr := AppendSystemEventInTx(ctx, tx, row.ID, FormatWaitingNoteUpdatedEvent(newWaitingNote), now); cErr != nil {
				return nil, "", "", nil, nil, false, cErr
			}
		}
	}
	if row.OwnerBotID != prevOwnerBotID {
		prevOwnerName := LookupPureBotNameInTx(ctx, tx, prevOwnerBotID)
		newOwnerName := LookupPureBotNameInTx(ctx, tx, row.OwnerBotID)
		if cErr := AppendSystemEventInTx(ctx, tx, row.ID, FormatOwnerChangedEvent(prevOwnerName, newOwnerName), now); cErr != nil {
			return nil, "", "", nil, nil, false, cErr
		}
	}
	return row, prevStatus, statusCommentID, extraEvents, dismissedIDs, true, nil
}

func hasEffectiveWorkItemChange(row *model.WorkItem, in UpdateInput) bool {
	if in.Title != nil && strings.TrimSpace(*in.Title) != row.Title {
		return true
	}
	if in.Description != nil && *in.Description != row.Description {
		return true
	}
	if in.DoneMeans != nil && *in.DoneMeans != row.DoneMeans {
		return true
	}
	if in.Status != nil && string(*in.Status) != row.Status {
		return true
	}
	if in.Priority != nil && string(*in.Priority) != row.Priority {
		return true
	}
	if in.OwnerBotID != nil && *in.OwnerBotID != row.OwnerBotID {
		return true
	}
	if in.SetWaitingNote && !equalStrPtr(in.WaitingNote, row.WaitingNote) {
		return true
	}
	if in.SetParentItemID && !equalStrPtr(in.ParentItemID, row.ParentItemID) {
		return true
	}
	if in.SetProjectID && !equalStrPtr(in.ProjectID, row.ProjectID) {
		return true
	}
	if in.SetWorktreeID && !equalStrPtr(in.WorktreeID, row.WorktreeID) {
		return true
	}
	if in.SetSessionID && !equalStrPtr(in.SessionID, row.SessionID) {
		return true
	}
	if in.SetSwarmTaskID && !equalStrPtr(in.SwarmTaskID, row.SwarmTaskID) {
		return true
	}
	return false
}

// DeleteItem deletes a work item; rejects with errno.Conflict (409) when open
// children or blocking dependents exist unless force=true.
func (s *Service) DeleteItem(ctx context.Context, itemID string, force bool) error {
	now := s.db.NowISO()
	return s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		row, err := loadWorkItemOr404InTx(ctx, tx, itemID)
		if err != nil {
			return nil, err
		}
		children, err := tx.WorkItem.WithContext(ctx).Where(tx.WorkItem.ParentItemID.Eq(itemID)).Find()
		if err != nil {
			return nil, err
		}
		if !force {
			for _, c := range children {
				if !isTerminalStatus(Status(c.Status)) {
					return nil, errno.Conflict.WithMessage("Work item has open children or blocking dependents; pass force=true to delete.")
				}
			}
			depCnt, err := tx.ItemDependency.WithContext(ctx).Where(tx.ItemDependency.DependsOnItemID.Eq(itemID)).Count()
			if err != nil {
				return nil, err
			}
			if depCnt > 0 {
				return nil, errno.Conflict.WithMessage("Work item has open children or blocking dependents; pass force=true to delete.")
			}
		}
		for _, child := range children {
			if err := reparentWorkItemInTx(ctx, tx, child, nil, now); err != nil {
				return nil, err
			}
			if _, err := tx.WorkItem.WithContext(ctx).
				Where(tx.WorkItem.ID.Eq(child.ID)).
				UpdateSimple(
					tx.WorkItem.ParentItemID.Null(),
					tx.WorkItem.Depth.Value(child.Depth),
					tx.WorkItem.Revision.Value(child.Revision+1),
					tx.WorkItem.UpdatedAt.Value(now),
				); err != nil {
				return nil, err
			}
		}
		if _, err := tx.WorkItem.WithContext(ctx).Where(tx.WorkItem.ID.Eq(itemID)).Delete(); err != nil {
			return nil, err
		}
		rev := row.Revision
		return []dal.OutboxEvent{{
			Entity: "work_item", Action: dal.ChangeActionDeleted, EntityID: itemID,
			Scope: workItemScope(row), Revision: &rev,
		}}, nil
	})
}

// AskNeedsYou atomically transitions a work item to "needs_you", creates a
// linked "choice" inbox card containing selectable Q&A options, binds a
// work_item_links(link_kind="inbox_item") record, and records a structured
// kind="ask" timeline comment (superseding any previous open ask).
func (s *Service) AskNeedsYou(ctx context.Context, itemID string, in AskNeedsYouInput) (*AskNeedsYouResult, error) {
	if in.ExpectedRevision < 1 {
		return nil, errno.ValidationError.WithMessage("expected_revision must be >= 1.")
	}
	inboxID, err := constants.NewPrefixedID(constants.PrefixInboxItem)
	if err != nil {
		return nil, err
	}
	commentID, err := constants.NewPrefixedID(constants.PrefixWorkItemComment)
	if err != nil {
		return nil, err
	}
	linkID, err := constants.NewPrefixedID(constants.PrefixWorkItemLink)
	if err != nil {
		return nil, err
	}
	rawPayload, err := inbox.MarshalCanonicalJSON(struct {
		ItemID      string               `json:"item_id"`
		WorkItemID  string               `json:"work_item_id"`
		CommentID   string               `json:"comment_id"`
		Question    string               `json:"question"`
		MultiSelect bool                 `json:"multi_select"`
		Options     []inbox.ChoiceOption `json:"options"`
		AllowNote   *bool                `json:"allow_note,omitempty"`
	}{
		ItemID:      itemID,
		WorkItemID:  itemID,
		CommentID:   commentID,
		Question:    in.Question,
		MultiSelect: in.MultiSelect,
		Options:     in.Options,
		AllowNote:   in.AllowNote,
	})
	if err != nil {
		return nil, err
	}
	normPayload, err := inbox.ValidatePayload(inbox.KindChoice, json.RawMessage(rawPayload))
	if err != nil {
		return nil, err
	}
	digest, err := inbox.ComputeArgsHash(inbox.KindChoice, normPayload)
	if err != nil {
		return nil, err
	}

	now := s.db.NowISO()
	var (
		updatedItem   *model.WorkItem
		createdInb    *model.InboxItem
		createdLink   *model.WorkItemLink
		supersededIDs []string
		prevStatus    Status
	)
	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		row, err := loadWorkItemOr404InTx(ctx, tx, itemID)
		if err != nil {
			return nil, err
		}
		if row.Revision != in.ExpectedRevision {
			return nil, errno.RevisionConflict.WithMessage(fmt.Sprintf("Work item %q revision mismatch.", itemID))
		}
		if err := assertLegalTransition(row, StatusNeedsYou, false, false); err != nil {
			return nil, err
		}
		prevStatus = Status(row.Status)
		supEvs, supIDs, sErr := supersedeOrVoidOpenAsksInTx(ctx, tx, itemID, AskStateSuperseded, "superseded_by_new_ask", now)
		if sErr != nil {
			return nil, sErr
		}
		supersededIDs = supIDs

		inbRow := &model.InboxItem{
			ID:          inboxID,
			Kind:        string(inbox.KindChoice),
			State:       string(inbox.StatePending),
			BotID:       row.OwnerBotID,
			SessionID:   row.SessionID,
			Title:       strings.TrimSpace(in.Question),
			Summary:     row.Title,
			PayloadJSON: string(normPayload),
			ArgsHash:    &digest,
			Revision:    1,
			CreatedAt:   now,
		}
		if err := tx.InboxItem.WithContext(ctx).Create(inbRow); err != nil {
			return nil, err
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
			return nil, err
		}

		askOpts := inboxOptionsToAskOptions(in.Options)
		var recPtr *string
		for _, opt := range askOpts {
			if opt.Recommended {
				lbl := opt.Label
				recPtr = &lbl
				break
			}
		}
		askBytes, aErr := inbox.EncodeJSONNoEscape(AskPayload{
			CommentID:   commentID,
			InboxItemID: inboxID,
			Question:    strings.TrimSpace(in.Question),
			Options:     askOpts,
			Recommended: recPtr,
			State:       AskStateOpen,
			MultiSelect: in.MultiSelect,
			CreatedAt:   now,
		})
		if aErr != nil {
			return nil, aErr
		}
		askStr := string(askBytes)
		authorBot := in.AuthorBotID
		if authorBot == nil {
			b := row.OwnerBotID
			authorBot = &b
		}
		if err := tx.WorkItemComment.WithContext(ctx).Create(&model.WorkItemComment{
			ID:              commentID,
			ItemID:          row.ID,
			AuthorKind:      string(CommentAuthorBot),
			AuthorBotID:     authorBot,
			Kind:            string(CommentKindAsk),
			Body:            strings.TrimSpace(in.CommentBody),
			AttachmentsJSON: "[]",
			AskJSON:         &askStr,
			CreatedAt:       now,
		}); err != nil {
			return nil, err
		}

		if prevStatus == StatusWaiting {
			row.WaitingNote = nil
		}
		row.Status = string(StatusNeedsYou)
		row.ClosedAt = nil
		row.Revision++
		row.UpdatedAt = now
		if _, err := tx.WorkItem.WithContext(ctx).
			Where(tx.WorkItem.ID.Eq(itemID)).
			UpdateSimple(
				tx.WorkItem.Status.Value(row.Status),
				nullableStringAssign(tx.WorkItem.WaitingNote, row.WaitingNote),
				tx.WorkItem.ClosedAt.Null(),
				tx.WorkItem.Revision.Value(row.Revision),
				tx.WorkItem.UpdatedAt.Value(now),
			); err != nil {
			return nil, err
		}
		updatedItem, createdInb, createdLink = row, inbRow, linkRow
		inbRev := int64(1)
		itemRev := row.Revision
		events := make([]dal.OutboxEvent, 0, len(supEvs)+2)
		events = append(events, supEvs...)
		events = append(events,
			dal.OutboxEvent{
				Entity: "inbox", Action: dal.ChangeActionCreated, EntityID: inboxID,
				Scope: map[string]string{"bot_id": row.OwnerBotID}, Revision: &inbRev,
				Patch: inbox.CreatedPatch{Kind: inbox.KindChoice, State: inbox.StatePending, Title: inbRow.Title},
			},
			dal.OutboxEvent{
				Entity: "work_item", Action: dal.ChangeActionStateChanged, EntityID: itemID,
				Scope: workItemScope(row), Revision: &itemRev,
				Patch: workItemNeedsYouPatch{Status: StatusNeedsYou, InboxItemID: inboxID},
			},
		)
		return events, nil
	})
	if err != nil {
		return nil, err
	}
	s.notifyDismissedWaiters(nil, supersededIDs)
	views, err := s.hydrateWorkItems(ctx, []*model.WorkItem{updatedItem})
	if err != nil {
		return nil, err
	}
	if targetSID := resolveActivitySessionID("", views[0].SessionID); targetSID != "" {
		if node := s.emitWorkItemActivity(
			ctx,
			targetSID,
			nil,
			views[0].ID,
			views[0].Title,
			StatusNeedsYou,
			strings.TrimSpace(in.Question),
		); node != nil {
			s.backfillCommentSource(ctx, views[0].ID, commentID, node.SessionID, node.NodeID, nil)
		}
	}
	return &AskNeedsYouResult{
		Item:      views[0],
		InboxItem: inbox.RowToView(createdInb),
		Link: LinkView{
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

// ListComments returns keyset-paginated comments ordered by (created_at ASC, id ASC).
func (s *Service) ListComments(ctx context.Context, itemID, cursor string, limit int) (*CommentListResponse, error) {
	clamped := inbox.ClampPageLimit(limit, DefaultItemsPageLimit, MaxItemsPageLimit)
	curCreated, curID, hasCursor, err := inbox.DecodePairCursor(cursor)
	if err != nil {
		return nil, err
	}
	if _, err := s.loadReadRow(ctx, itemID); err != nil {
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
	items, err := s.hydrateCommentViews(ctx, rows)
	if err != nil {
		return nil, err
	}
	var nextCursor *string
	if hasMore && len(rows) > 0 {
		last := rows[len(rows)-1]
		enc := inbox.EncodeCursor(last.CreatedAt, last.ID)
		nextCursor = &enc
	}
	return &CommentListResponse{Items: items, NextCursor: nextCursor, HasMore: hasMore}, nil
}

// AddComment appends a comment and touches the parent work item's revision and
// updated_at. When a human user (author_kind == CommentAuthorUser) posts a
// comment and a CommentWakePort is configured, it wakes the work item's bound
// session (or falls back to OwnerBotID's active Home session) after commit.
// Bot and system comments never self-wake, and wake-up failures are logged
// with WarnContext without rolling back the persisted comment.
func (s *Service) AddComment(ctx context.Context, itemID string, in CreateCommentInput) (*CommentView, error) {
	if in.ReplyToAskID != nil && strings.TrimSpace(*in.ReplyToAskID) != "" && !in.Plain {
		return s.answerAskFromComment(ctx, itemID, in)
	}
	authorKind := in.AuthorKind
	if authorKind == "" {
		authorKind = CommentAuthorUser
	}
	if _, ok := validCommentAuthorKinds[authorKind]; !ok {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid author_kind %q.", authorKind))
	}
	if authorKind == CommentAuthorBot && (in.AuthorBotID == nil || strings.TrimSpace(*in.AuthorBotID) == "") {
		return nil, errno.InvalidRequest.WithMessage("author_bot_id is required when author_kind is 'bot'.")
	}
	attachments := in.Attachments
	if attachments == nil {
		attachments = []string{}
	}
	bodyRunes := utf8.RuneCountInString(in.Body)
	if bodyRunes > MaxCommentBodyRunes {
		return nil, errno.ValidationError.WithMessage(
			fmt.Sprintf("Comment body exceeds maximum length of %d characters (got %d).", MaxCommentBodyRunes, bodyRunes),
		).WithDetails(map[string]string{
			"field":     "body",
			"max_runes": strconv.Itoa(MaxCommentBodyRunes),
			"got_runes": strconv.Itoa(bodyRunes),
		})
	}
	if strings.TrimSpace(in.Body) == "" && len(attachments) == 0 {
		return nil, errno.ValidationError.WithMessage(
			fmt.Sprintf("Comment body length must be between 1 and %d characters (or include attachments).", MaxCommentBodyRunes),
		)
	}
	attBytes, err := json.Marshal(attachments)
	if err != nil {
		return nil, fmt.Errorf("marshal comment attachments: %w", err)
	}
	cid, err := constants.NewPrefixedID(constants.PrefixWorkItemComment)
	if err != nil {
		return nil, err
	}
	now := s.db.NowISO()
	var itemSnapshot *model.WorkItem
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		item, err := loadWorkItemOr404InTx(ctx, tx, itemID)
		if err != nil {
			return nil, err
		}
		if err := checkBotExistsInTx(ctx, tx, "Bot", in.AuthorBotID); err != nil {
			return nil, err
		}
		if err := tx.WorkItemComment.WithContext(ctx).Create(&model.WorkItemComment{
			ID:              cid,
			ItemID:          itemID,
			AuthorKind:      string(authorKind),
			AuthorBotID:     in.AuthorBotID,
			Kind:            string(CommentKindComment),
			Body:            in.Body,
			AttachmentsJSON: string(attBytes),
			CreatedAt:       now,
		}); err != nil {
			return nil, err
		}
		cp := *item
		itemSnapshot = &cp
		return touchWorkItemUpdatedAtInTx(ctx, tx, item, now)
	}); err != nil {
		return nil, err
	}
	// Plain supplementary comments or comments posted while the item is suspended
	// in needs_you never prematurely wake the Bot; they are delivered together
	// with the user's formal decision and intentionally leave source nil.
	var commentSource *SourceView
	if authorKind == CommentAuthorUser && !in.Plain && s.commentWake != nil && itemSnapshot != nil && itemSnapshot.Status != string(StatusNeedsYou) {
		commentSource = s.wakeSessionForUserComment(ctx, itemSnapshot, cid, in.Body, attachments)
	}
	return &CommentView{
		ID:          cid,
		ItemID:      itemID,
		AuthorKind:  authorKind,
		AuthorBotID: in.AuthorBotID,
		Kind:        CommentKindComment,
		Body:        in.Body,
		Attachments: attachments,
		CreatedAt:   now,
		Source:      commentSource,
	}, nil
}

func (s *Service) wakeSessionForUserComment(
	ctx context.Context,
	item *model.WorkItem,
	commentID, body string,
	attachments []string,
) *SourceView {
	sess, ok := s.resolveCommentWakeSession(ctx, item, commentID)
	if !ok {
		return nil
	}
	botRow, err := s.db.ReaderQuery.Bot.WithContext(ctx).
		Where(s.db.ReaderQuery.Bot.ID.Eq(sess.BotID)).
		First()
	if err != nil {
		s.logger.WarnContext(ctx, "workitem: skipping comment wake because target bot could not be loaded",
			"item_id", item.ID, "comment_id", commentID, "session_id", sess.ID, "bot_id", sess.BotID, "error", err)
		return nil
	}
	if botRow.ArchivedAt != nil || botRow.Enabled == 0 || botRow.Paused != 0 {
		s.logger.WarnContext(ctx, "workitem: skipping comment wake because target bot is paused or inactive",
			"item_id", item.ID, "comment_id", commentID, "session_id", sess.ID, "bot_id", botRow.ID,
			"paused", botRow.Paused != 0, "enabled", botRow.Enabled != 0, "archived", botRow.ArchivedAt != nil)
		return nil
	}
	req := CommentWakeRequest{
		SessionID:   sess.ID,
		InputID:     "wicmt:" + commentID,
		Text:        formatUserCommentWakeText(item, commentID, body, attachments),
		SourceKind:  "work_item_comment",
		TriggerKind: "user",
	}
	wakeRes, err := s.commentWake.WakeSession(ctx, req)
	if err != nil {
		s.logger.WarnContext(ctx, "workitem: failed to wake session after user comment",
			"item_id", item.ID, "comment_id", commentID, "session_id", sess.ID, "bot_id", botRow.ID, "error", err)
		return nil
	}
	if wakeRes.NodeID != nil && strings.TrimSpace(*wakeRes.NodeID) != "" {
		nid := strings.TrimSpace(*wakeRes.NodeID)
		sid := sess.ID
		if strings.TrimSpace(wakeRes.SessionID) != "" {
			sid = strings.TrimSpace(wakeRes.SessionID)
		}
		if s.backfillCommentSource(ctx, item.ID, commentID, sid, nid, wakeRes.RunID) {
			return s.hydrateSingleSource(ctx, sid, nid, wakeRes.RunID)
		}
	}
	return nil
}

func (s *Service) resolveCommentWakeSession(ctx context.Context, item *model.WorkItem, commentID string) (*model.Session, bool) {
	sessQ := s.db.ReaderQuery.Session
	if item.SessionID != nil && strings.TrimSpace(*item.SessionID) != "" {
		targetID := strings.TrimSpace(*item.SessionID)
		sess, err := sessQ.WithContext(ctx).Where(sessQ.ID.Eq(targetID)).First()
		if err != nil {
			s.logger.WarnContext(ctx, "workitem: bound session not found for comment wake",
				"item_id", item.ID, "comment_id", commentID, "session_id", targetID, "error", err)
			return nil, false
		}
		if sess.ArchivedAt != nil {
			s.logger.WarnContext(ctx, "workitem: skipping comment wake because bound session is archived",
				"item_id", item.ID, "comment_id", commentID, "session_id", targetID)
			return nil, false
		}
		return sess, true
	}
	ownerBotID := strings.TrimSpace(item.OwnerBotID)
	if ownerBotID == "" {
		s.logger.WarnContext(ctx, "workitem: skipping comment wake because item has neither session_id nor owner_bot_id",
			"item_id", item.ID, "comment_id", commentID)
		return nil, false
	}
	homeSess, err := sessQ.WithContext(ctx).
		Where(
			sessQ.BotID.Eq(ownerBotID),
			sessQ.SessionKind.Eq("home"),
			sessQ.ArchivedAt.IsNull(),
		).
		First()
	if err != nil {
		s.logger.WarnContext(ctx, "workitem: owner bot has no active home session for comment wake",
			"item_id", item.ID, "comment_id", commentID, "owner_bot_id", ownerBotID, "error", err)
		return nil, false
	}
	return homeSess, true
}

func formatWorkItemShortCode(itemID string) string {
	trimmed := strings.TrimSpace(itemID)
	suffix := strings.TrimPrefix(trimmed, constants.PrefixWorkItem)
	if len(suffix) > 8 {
		suffix = suffix[len(suffix)-8:]
	}
	if suffix == "" {
		return trimmed
	}
	return "WI-" + strings.ToUpper(suffix)
}

// extractWakeAttachmentName normalizes an attachment reference (bare filename,
// /v1/items/<id>/attachments/<name> URI, or HTTP URL) into a single safe
// attachment filename suitable for display and `ello items attachment get`.
func extractWakeAttachmentName(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if idx := strings.IndexAny(trimmed, "?#"); idx >= 0 {
		trimmed = trimmed[:idx]
	}
	normalized := strings.ReplaceAll(trimmed, "\\", "/")
	if strings.HasPrefix(normalized, "../") || strings.Contains(normalized, "/../") || strings.HasSuffix(normalized, "/..") {
		return ""
	}
	normalized = strings.TrimRight(normalized, "/")
	if idx := strings.LastIndex(normalized, "/"); idx >= 0 {
		normalized = normalized[idx+1:]
	}
	if unescaped, err := url.PathUnescape(normalized); err == nil {
		normalized = unescaped
	}
	normalized = strings.TrimSpace(normalized)
	if normalized == "" || normalized == "." || normalized == ".." || strings.ContainsAny(normalized, "/\\\r\n") {
		return ""
	}
	return normalized
}

// normalizeWakeAttachmentNames extracts clean, deduplicated attachment
// filenames from raw comment attachment references while preserving order.
func normalizeWakeAttachmentNames(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, entry := range raw {
		name := extractWakeAttachmentName(entry)
		if name == "" {
			continue
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	return out
}

func formatWakeCLIArg(arg string) string {
	for i := 0; i < len(arg); i++ {
		c := arg[i]
		safe := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '.' || c == '-' || c == '_'
		if !safe {
			return "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
		}
	}
	return arg
}

func formatWakeOutArg(safeName string) string {
	outPath := "./" + safeName
	for i := 0; i < len(safeName); i++ {
		c := safeName[i]
		safe := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '.' || c == '-' || c == '_'
		if !safe {
			return "'" + strings.ReplaceAll(outPath, "'", `'\''`) + "'"
		}
	}
	return outPath
}

// writeWakeAttachmentsSection appends an explicit attachment list together with
// exact, copy-pasteable `ello items attachment get` download commands using a
// ready-to-use `--out ./<filename> --json` output path so the awakened Bot can
// immediately inspect images or files uploaded with a work item comment.
func writeWakeAttachmentsSection(b *strings.Builder, itemID string, attNames []string) {
	if len(attNames) == 0 {
		return
	}
	fmt.Fprintf(b, "Attachments: %s\n", strings.Join(attNames, ", "))
	if len(attNames) == 1 {
		fmt.Fprintf(b, "Download/inspect via: ello items attachment get %s %s --out %s --json",
			itemID, formatWakeCLIArg(attNames[0]), formatWakeOutArg(attNames[0]))
		return
	}
	b.WriteString("Download/inspect via:\n")
	for i, name := range attNames {
		if i > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(b, "- ello items attachment get %s %s --out %s --json",
			itemID, formatWakeCLIArg(name), formatWakeOutArg(name))
	}
}

func formatUserCommentWakeText(item *model.WorkItem, commentID, body string, attachments []string) string {
	shortCode := formatWorkItemShortCode(item.ID)
	attNames := normalizeWakeAttachmentNames(attachments)
	var b strings.Builder
	fmt.Fprintf(&b, "[work_item_comment] item=%s (%s) status=%s title=%q comment_id=%s\n",
		item.ID, shortCode, item.Status, item.Title, commentID)
	if strings.TrimSpace(body) != "" {
		fmt.Fprintf(&b, "User comment on work item %s (%q):\n%s", shortCode, item.Title, body)
	} else if len(attNames) > 0 {
		fmt.Fprintf(&b, "User posted an attachment-only comment on work item %s (%q).", shortCode, item.Title)
	} else {
		fmt.Fprintf(&b, "User comment on work item %s (%q):\n%s", shortCode, item.Title, body)
	}
	if len(attNames) > 0 {
		b.WriteByte('\n')
		writeWakeAttachmentsSection(&b, item.ID, attNames)
	}
	return b.String()
}

// AddLink idempotently binds an external resource, session, or inbox card to
// itemID and records a system timeline entry for non-inbox links when newly added.
func (s *Service) AddLink(ctx context.Context, itemID string, in CreateLinkInput) (*LinkView, error) {
	if _, ok := validLinkKinds[in.LinkKind]; !ok {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid link_kind %q.", in.LinkKind))
	}
	targetRef := strings.TrimSpace(in.TargetRef)
	if targetRef == "" {
		return nil, errno.ValidationError.WithMessage("target_ref must not be empty.")
	}
	label := strings.TrimSpace(in.Label)
	inboxID := in.InboxItemID
	if in.LinkKind == LinkKindInboxItem && inboxID == nil {
		ref := targetRef
		inboxID = &ref
	}
	linkID, err := constants.NewPrefixedID(constants.PrefixWorkItemLink)
	if err != nil {
		return nil, err
	}
	now := s.db.NowISO()
	var saved *model.WorkItemLink
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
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
		existingLinks, err := tx.WorkItemLink.WithContext(ctx).
			Where(tx.WorkItemLink.ItemID.Eq(itemID), tx.WorkItemLink.LinkKind.Eq(string(in.LinkKind))).
			Find()
		if err != nil {
			return nil, err
		}
		for _, cand := range existingLinks {
			if linkTargetMatches(in.LinkKind, cand.TargetRef, targetRef) {
				saved = cand
				return nil, nil
			}
		}
		created := &model.WorkItemLink{
			ID: linkID, ItemID: itemID, LinkKind: string(in.LinkKind),
			TargetRef: targetRef, InboxItemID: inboxID, Label: label, CreatedAt: now,
		}
		if err := tx.WorkItemLink.WithContext(ctx).Create(created); err != nil {
			return nil, err
		}
		saved = created
		if in.LinkKind != LinkKindInboxItem {
			if cErr := AppendSystemEventInTx(ctx, tx, itemID, FormatLinkAddedEvent(in.LinkKind, label, targetRef), now); cErr != nil {
				return nil, cErr
			}
		}
		return touchWorkItemInTx(ctx, tx, item, now)
	}); err != nil {
		return nil, err
	}
	return &LinkView{
		ID: saved.ID, ItemID: saved.ItemID, LinkKind: LinkKind(saved.LinkKind),
		TargetRef: saved.TargetRef, InboxItemID: saved.InboxItemID, Label: saved.Label, CreatedAt: saved.CreatedAt,
	}, nil
}

func linkTargetMatches(kind LinkKind, existingRef, candidateRef string) bool {
	a := strings.TrimSpace(existingRef)
	b := strings.TrimSpace(candidateRef)
	if kind == LinkKindGitHubPR || kind == LinkKindGitHubIssue {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// DeleteLink unbinds a resource link from itemID and records a system timeline
// entry when a non-inbox link is removed.
func (s *Service) DeleteLink(ctx context.Context, itemID, linkID string) error {
	now := s.db.NowISO()
	return s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		item, err := loadWorkItemOr404InTx(ctx, tx, itemID)
		if err != nil {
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
		if LinkKind(link.LinkKind) != LinkKindInboxItem {
			if cErr := AppendSystemEventInTx(
				ctx,
				tx,
				itemID,
				FormatLinkRemovedEvent(LinkKind(link.LinkKind), link.Label, link.TargetRef),
				now,
			); cErr != nil {
				return nil, cErr
			}
		}
		return touchWorkItemInTx(ctx, tx, item, now)
	})
}

// ShareWorkItem grants or updates explicit read/write visibility for
// targetBotRef on itemID. Idempotent re-shares with the same access level are
// no-ops and do not emit duplicate system timeline entries.
func (s *Service) ShareWorkItem(
	ctx context.Context,
	itemID, targetBotRef string,
	accessLevel ShareAccessLevel,
	grantedByBotID *string,
) (*ShareView, error) {
	if accessLevel == "" {
		accessLevel = ShareAccessRead
	}
	if accessLevel != ShareAccessRead && accessLevel != ShareAccessWrite {
		return nil, errno.ValidationError.WithMessage(
			fmt.Sprintf("Invalid share access_level %q (allowed: read, write).", accessLevel),
		)
	}
	targetBotID, err := s.ResolveOwnerBotID(ctx, targetBotRef)
	if err != nil {
		return nil, err
	}
	targetBotRow, err := s.db.ReaderQuery.Bot.WithContext(ctx).
		Select(s.db.ReaderQuery.Bot.ID, s.db.ReaderQuery.Bot.Name).
		Where(s.db.ReaderQuery.Bot.ID.Eq(targetBotID)).
		First()
	if err != nil {
		return nil, err
	}
	pureTargetName := cleanPureBotDisplayName(targetBotRow.Name)
	if pureTargetName == "" {
		pureTargetName = targetBotID
	}

	now := s.db.NowISO()
	var (
		effectiveGrantedBy = grantedByBotID
		effectiveCreatedAt = now
	)
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		item, lErr := loadWorkItemOr404InTx(ctx, tx, itemID)
		if lErr != nil {
			return nil, lErr
		}
		sh := tx.WorkItemShare
		existing, findErr := sh.WithContext(ctx).
			Where(sh.ItemID.Eq(itemID), sh.BotID.Eq(targetBotID)).
			First()
		switch {
		case findErr == nil && existing != nil:
			if existing.AccessLevel == string(accessLevel) {
				effectiveGrantedBy = existing.GrantedByBotID
				effectiveCreatedAt = existing.CreatedAt
				return nil, nil
			}
			if _, uErr := sh.WithContext(ctx).
				Where(sh.ItemID.Eq(itemID), sh.BotID.Eq(targetBotID)).
				UpdateSimple(
					sh.AccessLevel.Value(string(accessLevel)),
					nullableStringAssign(sh.GrantedByBotID, grantedByBotID),
					sh.CreatedAt.Value(now),
				); uErr != nil {
				return nil, uErr
			}
		case errors.Is(findErr, gorm.ErrRecordNotFound):
			if cErr := sh.WithContext(ctx).Create(&model.WorkItemShare{
				ItemID:         itemID,
				BotID:          targetBotID,
				AccessLevel:    string(accessLevel),
				GrantedByBotID: grantedByBotID,
				CreatedAt:      now,
			}); cErr != nil {
				return nil, cErr
			}
		default:
			return nil, findErr
		}
		if cErr := AppendSystemEventInTx(ctx, tx, itemID, FormatShareAddedEvent(pureTargetName, accessLevel), now); cErr != nil {
			return nil, cErr
		}
		return touchWorkItemInTx(ctx, tx, item, now)
	}); err != nil {
		return nil, err
	}
	return &ShareView{
		ItemID:         itemID,
		BotID:          targetBotID,
		BotName:        pureTargetName,
		AccessLevel:    accessLevel,
		GrantedByBotID: effectiveGrantedBy,
		CreatedAt:      effectiveCreatedAt,
	}, nil
}

// UnshareWorkItem revokes targetBotRef's share grant on itemID and records a
// system timeline entry when an existing share is actually removed.
func (s *Service) UnshareWorkItem(
	ctx context.Context,
	itemID, targetBotRef string,
) (resolvedBotID string, unshared bool, err error) {
	cleanTarget := strings.TrimSpace(targetBotRef)
	if cleanTarget == "" {
		return "", false, errno.ValidationError.WithMessage("bot_id must not be empty.")
	}
	targetID := cleanTarget
	if resolved, rErr := s.ResolveOwnerBotID(ctx, cleanTarget); rErr == nil {
		targetID = resolved
	} else {
		// Allow revoking a share referencing an archived Bot ID directly.
		var cnt int64
		if cErr := s.db.ReaderDB.WithContext(ctx).Model(&model.WorkItemShare{}).
			Where("item_id = ? AND bot_id = ?", itemID, cleanTarget).Count(&cnt).Error; cErr != nil {
			return "", false, cErr
		}
		if cnt == 0 {
			return "", false, rErr
		}
	}
	now := s.db.NowISO()
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		item, lErr := loadWorkItemOr404InTx(ctx, tx, itemID)
		if lErr != nil {
			return nil, lErr
		}
		sh := tx.WorkItemShare
		res, dErr := sh.WithContext(ctx).
			Where(sh.ItemID.Eq(itemID), sh.BotID.Eq(targetID)).
			Delete()
		if dErr != nil {
			return nil, dErr
		}
		if res.RowsAffected == 0 {
			return nil, nil
		}
		unshared = true
		pureName := LookupPureBotNameInTx(ctx, tx, targetID)
		if cErr := AppendSystemEventInTx(ctx, tx, itemID, FormatShareRemovedEvent(pureName), now); cErr != nil {
			return nil, cErr
		}
		return touchWorkItemInTx(ctx, tx, item, now)
	}); err != nil {
		return "", false, err
	}
	return targetID, unshared, nil
}

// AddDependency adds a directed dependency edge with bounded BFS cycle detection.
func (s *Service) AddDependency(ctx context.Context, itemID, dependsOnID string) (*DependencyView, error) {
	now := s.db.NowISO()
	var edge *model.ItemDependency
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		item, err := loadWorkItemOr404InTx(ctx, tx, itemID)
		if err != nil {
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
	dv := &DependencyView{
		ItemID:          edge.ItemID,
		DependsOnItemID: edge.DependsOnItemID,
		CreatedAt:       edge.CreatedAt,
	}
	if up, uErr := s.db.ReaderQuery.WorkItem.WithContext(ctx).
		Select(s.db.ReaderQuery.WorkItem.Title, s.db.ReaderQuery.WorkItem.Status).
		Where(s.db.ReaderQuery.WorkItem.ID.Eq(edge.DependsOnItemID)).
		First(); uErr == nil && up != nil {
		t := up.Title
		st := Status(up.Status)
		dv.Title = &t
		dv.Status = &st
	}
	return dv, nil
}

// RemoveDependency removes a directed dependency edge from itemID.
func (s *Service) RemoveDependency(ctx context.Context, itemID, dependsOnID string) error {
	now := s.db.NowISO()
	return s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		item, err := loadWorkItemOr404InTx(ctx, tx, itemID)
		if err != nil {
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

// ---- Hydration, Validation & Transaction Helpers ----

func (s *Service) hydrateWorkItems(ctx context.Context, rows []*model.WorkItem) ([]View, error) {
	if len(rows) == 0 {
		return []View{}, nil
	}
	itemIDs := make([]string, len(rows))
	botIDSet := make(map[string]struct{}, len(rows)*2)
	wtIDSet := make(map[string]struct{})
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

	botNames := make(map[string]string, len(botIDSet))
	if len(botIDSet) > 0 {
		bots, err := s.db.ReaderQuery.Bot.WithContext(ctx).
			Select(s.db.ReaderQuery.Bot.ID, s.db.ReaderQuery.Bot.Name).
			Where(s.db.ReaderQuery.Bot.ID.In(mapKeys(botIDSet)...)).
			Find()
		if err != nil {
			return nil, err
		}
		for _, b := range bots {
			botNames[b.ID] = b.Name
		}
	}
	wtBranches := make(map[string]string, len(wtIDSet))
	if len(wtIDSet) > 0 {
		wts, err := s.db.ReaderQuery.Worktree.WithContext(ctx).
			Select(s.db.ReaderQuery.Worktree.ID, s.db.ReaderQuery.Worktree.Branch).
			Where(s.db.ReaderQuery.Worktree.ID.In(mapKeys(wtIDSet)...)).
			Find()
		if err != nil {
			return nil, err
		}
		for _, w := range wts {
			wtBranches[w.ID] = w.Branch
		}
	}

	pendingByItem, earliestPendingAt, blockedByItem, progressByItem, activeAskByItem, err := s.loadItemProjections(ctx, itemIDs)
	if err != nil {
		return nil, err
	}

	sourceRefs := make([]sourceRef, 0, len(rows))
	for _, r := range rows {
		if r.SourceSessionID != nil && r.SourceNodeID != nil &&
			strings.TrimSpace(*r.SourceSessionID) != "" && strings.TrimSpace(*r.SourceNodeID) != "" {
			sourceRefs = append(sourceRefs, sourceRef{
				sessionID: *r.SourceSessionID,
				nodeID:    *r.SourceNodeID,
			})
		}
	}
	srcByKey, err := s.hydrateSources(ctx, sourceRefs)
	if err != nil {
		return nil, err
	}

	out := make([]View, len(rows))
	for i, r := range rows {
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
		var srcView *SourceView
		if r.SourceSessionID != nil && r.SourceNodeID != nil {
			srcView = srcByKey[sourceRefKey(strings.TrimSpace(*r.SourceSessionID), strings.TrimSpace(*r.SourceNodeID))]
		}
		activeAsk := activeAskByItem[r.ID]
		waitingSince := resolveWaitingSince(activeAsk, earliestPendingAt[r.ID])
		out[i] = View{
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
			Status:            Status(r.Status),
			WaitingNote:       r.WaitingNote,
			Priority:          Priority(r.Priority),
			PendingInboxCount: len(pendIDs),
			PendingInboxIDs:   pendIDs,
			BlockedByItemIDs:  blkIDs,
			Progress:          progressByItem[r.ID],
			Revision:          r.Revision,
			CreatedAt:         r.CreatedAt,
			UpdatedAt:         r.UpdatedAt,
			ClosedAt:          r.ClosedAt,
			ActiveAsk:         activeAsk,
			Source:            srcView,
			WaitingSince:      waitingSince,
		}
	}
	return out, nil
}

func resolveWaitingSince(activeAsk *AskPayload, earliestPendingInboxAt string) *string {
	var best string
	if activeAsk != nil && strings.TrimSpace(activeAsk.CreatedAt) != "" {
		best = strings.TrimSpace(activeAsk.CreatedAt)
	}
	if p := strings.TrimSpace(earliestPendingInboxAt); p != "" && (best == "" || p < best) {
		best = p
	}
	if best == "" {
		return nil
	}
	return &best
}

func (s *Service) loadItemProjections(
	ctx context.Context,
	itemIDs []string,
) (map[string][]string, map[string]string, map[string][]string, map[string]ProgressSummary, map[string]*AskPayload, error) {
	pendingByItem := make(map[string][]string, len(itemIDs))
	earliestPendingAt := make(map[string]string, len(itemIDs))
	var pendPairs []struct {
		ItemID      string
		InboxItemID string
		CreatedAt   string
	}
	if err := s.db.ReaderDB.WithContext(ctx).
		Table("work_item_links AS l").
		Select("l.item_id, l.inbox_item_id, i.created_at").
		Joins("JOIN inbox_items AS i ON i.id = l.inbox_item_id").
		Where("l.item_id IN ? AND i.state = ?", itemIDs, "pending").
		Order("i.created_at ASC, i.id ASC").
		Scan(&pendPairs).Error; err != nil {
		return nil, nil, nil, nil, nil, err
	}
	for _, p := range pendPairs {
		pendingByItem[p.ItemID] = append(pendingByItem[p.ItemID], p.InboxItemID)
		if p.CreatedAt != "" {
			if cur, exists := earliestPendingAt[p.ItemID]; !exists || p.CreatedAt < cur {
				earliestPendingAt[p.ItemID] = p.CreatedAt
			}
		}
	}

	blockedByItem := make(map[string][]string, len(itemIDs))
	var depPairs []struct {
		ItemID          string
		DependsOnItemID string
	}
	if err := s.db.ReaderDB.WithContext(ctx).
		Table("item_dependencies AS d").
		Select("d.item_id, d.depends_on_item_id").
		Joins("JOIN work_items AS up ON up.id = d.depends_on_item_id").
		Where("d.item_id IN ? AND up.status NOT IN ?", itemIDs, []string{"done", "cancelled"}).
		Order("d.created_at ASC, d.depends_on_item_id ASC").
		Scan(&depPairs).Error; err != nil {
		return nil, nil, nil, nil, nil, err
	}
	for _, dp := range depPairs {
		blockedByItem[dp.ItemID] = append(blockedByItem[dp.ItemID], dp.DependsOnItemID)
	}

	progressByItem := make(map[string]ProgressSummary, len(itemIDs))
	children, err := s.db.ReaderQuery.WorkItem.WithContext(ctx).
		Select(s.db.ReaderQuery.WorkItem.ParentItemID, s.db.ReaderQuery.WorkItem.Status).
		Where(s.db.ReaderQuery.WorkItem.ParentItemID.In(itemIDs...)).
		Find()
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	for _, c := range children {
		if c.ParentItemID == nil {
			continue
		}
		prog := progressByItem[*c.ParentItemID]
		prog.Total++
		switch Status(c.Status) {
		case StatusDone:
			prog.Done++
		case StatusInProgress:
			prog.InProgress++
		case StatusNeedsYou:
			prog.NeedsYou++
		case StatusWaiting:
			prog.Waiting++
		case StatusCancelled:
			prog.Cancelled++
		}
		progressByItem[*c.ParentItemID] = prog
	}

	activeAskByItem := make(map[string]*AskPayload, len(itemIDs))
	askRows, err := s.db.ReaderQuery.WorkItemComment.WithContext(ctx).
		Where(
			s.db.ReaderQuery.WorkItemComment.ItemID.In(itemIDs...),
			s.db.ReaderQuery.WorkItemComment.Kind.Eq(string(CommentKindAsk)),
		).
		Order(s.db.ReaderQuery.WorkItemComment.CreatedAt.Desc(), s.db.ReaderQuery.WorkItemComment.ID.Desc()).
		Find()
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	for _, cmt := range askRows {
		if _, alreadyFound := activeAskByItem[cmt.ItemID]; alreadyFound {
			continue
		}
		if ask := parseAskJSON(cmt.AskJSON, cmt.ID, cmt.CreatedAt); ask != nil && ask.State == AskStateOpen {
			activeAskByItem[cmt.ItemID] = ask
		}
	}
	return pendingByItem, earliestPendingAt, blockedByItem, progressByItem, activeAskByItem, nil
}

func validateCreateWorkItem(in CreateInput) (string, Status, Priority, error) {
	title := strings.TrimSpace(in.Title)
	if title == "" || utf8.RuneCountInString(title) > 240 {
		return "", "", "", errno.ValidationError.WithMessage("Work item title length must be between 1 and 240 characters.")
	}
	if strings.TrimSpace(in.OwnerBotID) == "" {
		return "", "", "", errno.ValidationError.WithMessage("owner_bot_id is required.")
	}
	status := in.Status
	if status == "" {
		status = StatusPlanned
	}
	if _, ok := validStatuses[status]; !ok {
		return "", "", "", errno.ValidationError.WithMessage(fmt.Sprintf("Invalid work item status %q.", status))
	}
	if status == StatusNeedsYou {
		return "", "", "", errno.ValidationError.WithMessage(
			"Cannot create a work item directly in 'needs_you' without a linked decision card; create it as 'planned' or 'in_progress' and use AskNeedsYou.",
		).WithDetails(map[string]string{
			"field":  "status",
			"status": string(StatusNeedsYou),
		})
	}
	priority := in.Priority
	if priority == "" {
		priority = PriorityP2
	}
	if _, ok := validPriorities[priority]; !ok {
		return "", "", "", errno.ValidationError.WithMessage(fmt.Sprintf("Invalid work item priority %q.", priority))
	}
	return title, status, priority, nil
}

func validateUpdateWorkItem(in UpdateInput) error {
	if !in.AutoRevision && in.ExpectedRevision < 1 {
		return errno.ValidationError.WithMessage("expected_revision must be >= 1.")
	}
	if in.Title != nil {
		t := strings.TrimSpace(*in.Title)
		if t == "" || utf8.RuneCountInString(t) > 240 {
			return errno.ValidationError.WithMessage("Work item title length must be between 1 and 240 characters.")
		}
	}
	if in.Status != nil {
		if _, ok := validStatuses[*in.Status]; !ok {
			return errno.ValidationError.WithMessage(fmt.Sprintf("Invalid work item status %q.", *in.Status))
		}
	}
	if in.Priority != nil {
		if _, ok := validPriorities[*in.Priority]; !ok {
			return errno.ValidationError.WithMessage(fmt.Sprintf("Invalid work item priority %q.", *in.Priority))
		}
	}
	return nil
}

func applyMutFields(row *model.WorkItem, in UpdateInput, now string) {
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
		prevStatus := Status(row.Status)
		row.Status = string(*in.Status)
		if prevStatus == StatusWaiting && *in.Status != StatusWaiting && !in.SetWaitingNote {
			row.WaitingNote = nil
		}
		if isTerminalStatus(*in.Status) {
			row.ClosedAt = &now
		} else {
			row.ClosedAt = nil
		}
	}
}

func applyListFilters(db *gorm.DB, opts ListOptions, curUpdated, curID string, hasCursor bool) *gorm.DB {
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
	if opts.SessionID != nil {
		if sid := strings.TrimSpace(*opts.SessionID); sid != "" {
			db = db.Where("(session_id = ? OR source_session_id = ?)", sid, sid)
		}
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

func ensureForeignRefsInTx(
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

// touchWorkItemUpdatedAtInTx refreshes updated_at and emits a change_events
// update without incrementing work_items.revision (used for append-only
// comments so concurrent optimistic-locked item edits do not spuriously conflict).
func touchWorkItemUpdatedAtInTx(ctx context.Context, tx *query.Query, item *model.WorkItem, now string) ([]dal.OutboxEvent, error) {
	if _, err := tx.WorkItem.WithContext(ctx).
		Where(tx.WorkItem.ID.Eq(item.ID)).
		UpdateSimple(tx.WorkItem.UpdatedAt.Value(now)); err != nil {
		return nil, err
	}
	curRev := item.Revision
	return []dal.OutboxEvent{{
		Entity:   "work_item",
		Action:   dal.ChangeActionUpdated,
		EntityID: item.ID,
		Scope:    workItemScope(item),
		Revision: &curRev,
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

func nullableStringAssign(col field.String, val *string) field.AssignExpr {
	if val == nil {
		return col.Null()
	}
	return col.Value(*val)
}

func parseStringSliceJSON(raw, commentID string) []string {
	var out []string
	if strings.TrimSpace(raw) == "" {
		return []string{}
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		slog.Warn("workitem: failed to decode comment attachments_json",
			"comment_id", commentID, "error", err)
		return []string{}
	}
	if out == nil {
		return []string{}
	}
	return out
}

func dedupeIDs(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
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

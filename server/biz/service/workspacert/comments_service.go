package workspacert

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"gorm.io/gen/field"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/netguard"
)

// CodeCommentService implements line-level code review comments CRUD and atomic
// batch-send with SQLite Outbox change_events.
type CodeCommentService struct {
	db            *dal.DBPair
	onChangeEvent ChangeEventHook
	globalBus     GlobalEventPublisher
}

// CodeCommentServiceConfig wires DAL and realtime notification hooks.
type CodeCommentServiceConfig struct {
	DB            *dal.DBPair
	OnChangeEvent ChangeEventHook
	GlobalBus     GlobalEventPublisher
}

// NewCodeCommentService constructs a CodeCommentService.
func NewCodeCommentService(cfg CodeCommentServiceConfig) *CodeCommentService {
	return &CodeCommentService{
		db:            cfg.DB,
		onChangeEvent: cfg.OnChangeEvent,
		globalBus:     cfg.GlobalBus,
	}
}

// BuildCodeCommentAnchor constructs the canonical ello:// project-file URI
// anchor for a line-level code comment and verifies it with netguard.ParseElloURI.
func BuildCodeCommentAnchor(projectID, filePath string, startLine, endLine int64) (AnnotationAnchor, error) {
	if strings.TrimSpace(projectID) == "" {
		return AnnotationAnchor{}, errno.InvalidCodeComment.WithMessage("project_id must not be empty.")
	}
	if startLine < 1 || endLine < startLine {
		return AnnotationAnchor{}, errno.InvalidCodeComment.WithMessage("end_line must be >= start_line >= 1.")
	}
	segs := strings.Split(filePath, "/")
	escaped := make([]string, 0, len(segs))
	for _, s := range segs {
		escaped = append(escaped, url.PathEscape(s))
	}
	frag := fmt.Sprintf("#L%d", startLine)
	if endLine > startLine {
		frag = fmt.Sprintf("#L%d-L%d", startLine, endLine)
	}
	uri := fmt.Sprintf("ello://projects/%s/files/%s%s", url.PathEscape(projectID), strings.Join(escaped, "/"), frag)
	if _, err := netguard.ParseElloURI(uri); err != nil {
		return AnnotationAnchor{}, errno.InvalidCodeComment.WithMessage("Invalid code comment anchor URI.").WithCause(err)
	}
	return AnnotationAnchor{
		Kind: "code_line",
		URI:  uri,
	}, nil
}

// ListComments returns cursor-paginated code comments matching filters.
func (s *CodeCommentService) ListComments(ctx context.Context, in ListCodeCommentsInput) (*CodeCommentListResponse, error) {
	limit := in.Limit
	if limit == 0 {
		limit = DefaultCommentsLimit
	}
	if limit < 1 || limit > MaxCommentsLimit {
		return nil, errno.InvalidCodeComment.WithMessage(
			fmt.Sprintf("limit must be between 1 and %d.", MaxCommentsLimit),
		)
	}
	var cursorCreatedAt, cursorID string
	if in.Cursor != "" {
		var err error
		cursorCreatedAt, cursorID, err = decodeCommentCursor(in.Cursor)
		if err != nil {
			return nil, err
		}
	}
	if in.Status != nil && !isValidCommentStatus(*in.Status) {
		return nil, errno.InvalidCodeComment.WithMessage("Invalid code comment status filter.")
	}

	db := s.db.ReaderDB.WithContext(ctx).Model(&model.CodeComment{})
	db = applyCommentFilters(db, in)
	if in.Cursor != "" {
		db = db.Where("(created_at > ?) OR (created_at = ? AND id > ?)", cursorCreatedAt, cursorCreatedAt, cursorID)
	}
	var rows []model.CodeComment
	if err := db.Order("created_at ASC, id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list code comments: %w", err)
	}

	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	items := make([]*CodeCommentView, 0, len(rows))
	for i := range rows {
		items = append(items, rowToCodeCommentView(&rows[i]))
	}
	var nextCursor *string
	if hasMore && len(rows) > 0 {
		last := rows[len(rows)-1]
		c := encodeCommentCursor(last.CreatedAt, last.ID)
		nextCursor = &c
	}
	return &CodeCommentListResponse{
		Items:      items,
		NextCursor: nextCursor,
		HasMore:    hasMore,
	}, nil
}

func applyCommentFilters(db *gorm.DB, in ListCodeCommentsInput) *gorm.DB {
	if in.SessionID != nil {
		db = db.Where("session_id = ?", *in.SessionID)
	}
	if in.WorktreeID != nil {
		db = db.Where("worktree_id = ?", *in.WorktreeID)
	}
	if in.ProjectID != nil {
		db = db.Where("project_id = ?", *in.ProjectID)
	}
	if in.FilePath != nil {
		db = db.Where("file_path = ?", *in.FilePath)
	}
	if in.Status != nil {
		db = db.Where("status = ?", *in.Status)
	}
	return db
}

// GetComment fetches one code comment by ID.
func (s *CodeCommentService) GetComment(ctx context.Context, commentID string) (*CodeCommentView, error) {
	cc := s.db.ReaderQuery.CodeComment
	row, err := cc.WithContext(ctx).Where(cc.ID.Eq(commentID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage("Code comment not found.").
				WithDetails(map[string]string{"entity": "code_comment", "entity_id": commentID})
		}
		return nil, fmt.Errorf("load code comment %q: %w", commentID, err)
	}
	return rowToCodeCommentView(row), nil
}

// CreateComment validates session, worktree, path sandbox, line range, and
// atomically persists the comment plus change_events Outbox row.
func (s *CodeCommentService) CreateComment(ctx context.Context, in CreateCodeCommentInput) (*CodeCommentView, error) {
	side, commitSHA, err := validateCreateCommentInput(in)
	if err != nil {
		return nil, err
	}
	if _, err := s.requireSessionRow(ctx, in.SessionID); err != nil {
		return nil, err
	}
	wt, err := s.requireWorktreeRow(ctx, in.WorktreeID)
	if err != nil {
		return nil, err
	}
	projectID := wt.ProjectID
	if in.ProjectID != nil && strings.TrimSpace(*in.ProjectID) != "" {
		projectID = strings.TrimSpace(*in.ProjectID)
	}
	if projectID != wt.ProjectID {
		return nil, errno.InvalidCodeComment.WithMessage("project_id does not match the specified worktree's project_id.")
	}
	if err := validateCommentFilePath(wt.Path, in.FilePath); err != nil {
		return nil, err
	}
	anchor, err := BuildCodeCommentAnchor(projectID, in.FilePath, in.StartLine, in.EndLine)
	if err != nil {
		return nil, err
	}

	cid, err := constants.NewPrefixedID(constants.PrefixCodeComment)
	if err != nil {
		return nil, errno.InternalError.WithCause(err)
	}
	now := s.db.NowISO()
	rev1 := int64(1)
	row := &model.CodeComment{
		ID:         cid,
		SessionID:  in.SessionID,
		ProjectID:  projectID,
		WorktreeID: in.WorktreeID,
		FilePath:   in.FilePath,
		CommitSHA:  commitSHA,
		StartLine:  in.StartLine,
		EndLine:    in.EndLine,
		Side:       side,
		Body:       in.Body,
		Status:     "open",
		Revision:   1,
		CreatedAt:  now,
		UpdatedAt:  now,
	}

	committed, txErr := s.db.WriteTxWithEvents(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if cErr := tx.CodeComment.WithContext(ctx).Create(row); cErr != nil {
			return nil, fmt.Errorf("insert code comment: %w", cErr)
		}
		anchorCopy := anchor
		return []dal.OutboxEvent{
			{
				Entity:   "code_comment",
				Action:   dal.ChangeActionCreated,
				EntityID: cid,
				Scope: map[string]string{
					"project_id":  projectID,
					"worktree_id": in.WorktreeID,
					"session_id":  in.SessionID,
				},
				Revision: &rev1,
				Patch: codeCommentPatch{
					FilePath: in.FilePath,
					Status:   "open",
					Anchor:   &anchorCopy,
				},
			},
		}, nil
	})
	if txErr != nil {
		return nil, txErr
	}
	view := rowToCodeCommentView(row)
	s.notifyOutbox(committed, view, "created", nil)
	return view, nil
}

// UpdateComment updates a code comment's body or status under optimistic
// revision CAS and emits a change_events Outbox row.
func (s *CodeCommentService) UpdateComment(
	ctx context.Context,
	commentID string,
	in UpdateCodeCommentInput,
) (*CodeCommentView, error) {
	if in.ExpectedRevision < 1 {
		return nil, errno.InvalidCodeComment.WithMessage("expected_revision must be >= 1.")
	}
	if in.Body == nil && in.Status == nil {
		return nil, errno.InvalidCodeComment.WithMessage("At least one of 'body' or 'status' must be provided.")
	}
	if in.Body != nil && strings.TrimSpace(*in.Body) == "" {
		return nil, errno.InvalidCodeComment.WithMessage("Comment body must not be blank.")
	}
	if in.Status != nil && !isValidCommentStatus(*in.Status) {
		return nil, errno.InvalidCodeComment.WithMessage("Invalid code comment status.")
	}

	nextRev := in.ExpectedRevision + 1
	nowISO := s.db.NowISO()

	var updated *model.CodeComment
	committed, txErr := s.db.WriteTxWithEvents(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		cc := tx.CodeComment
		assigns := []field.AssignExpr{
			cc.Revision.Value(nextRev),
			cc.UpdatedAt.Value(nowISO),
		}
		if in.Body != nil {
			assigns = append(assigns, cc.Body.Value(*in.Body))
		}
		if in.Status != nil {
			assigns = append(assigns, cc.Status.Value(*in.Status))
		}
		res, uErr := cc.WithContext(ctx).
			Where(cc.ID.Eq(commentID), cc.Revision.Eq(in.ExpectedRevision)).
			UpdateSimple(assigns...)
		if uErr != nil {
			return nil, fmt.Errorf("update code comment %q: %w", commentID, uErr)
		}
		if res.RowsAffected == 0 {
			return nil, checkCommentRevisionConflict(ctx, tx, commentID, in.ExpectedRevision)
		}
		row, fErr := cc.WithContext(ctx).Where(cc.ID.Eq(commentID)).First()
		if fErr != nil {
			return nil, fmt.Errorf("reload code comment %q: %w", commentID, fErr)
		}
		updated = row
		anchor, _ := BuildCodeCommentAnchor(row.ProjectID, row.FilePath, row.StartLine, row.EndLine)
		return []dal.OutboxEvent{
			{
				Entity:   "code_comment",
				Action:   dal.ChangeActionUpdated,
				EntityID: row.ID,
				Scope: map[string]string{
					"project_id":  row.ProjectID,
					"worktree_id": row.WorktreeID,
					"session_id":  row.SessionID,
				},
				Revision: &row.Revision,
				Patch: codeCommentPatch{
					FilePath: row.FilePath,
					Status:   row.Status,
					Anchor:   &anchor,
				},
			},
		}, nil
	})
	if txErr != nil {
		return nil, txErr
	}
	view := rowToCodeCommentView(updated)
	s.notifyOutbox(committed, view, "updated", nil)
	return view, nil
}

// DeleteComment atomically deletes a code comment and records a change_events
// Outbox row.
func (s *CodeCommentService) DeleteComment(ctx context.Context, commentID string) error {
	var deleted *model.CodeComment
	committed, txErr := s.db.WriteTxWithEvents(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		cc := tx.CodeComment
		row, fErr := cc.WithContext(ctx).Where(cc.ID.Eq(commentID)).First()
		if fErr != nil {
			if errors.Is(fErr, gorm.ErrRecordNotFound) {
				return nil, errno.ResourceNotFound.WithMessage("Code comment not found.").
					WithDetails(map[string]string{"entity": "code_comment", "entity_id": commentID})
			}
			return nil, fmt.Errorf("load code comment %q: %w", commentID, fErr)
		}
		deleted = row
		if _, dErr := cc.WithContext(ctx).Where(cc.ID.Eq(commentID)).Delete(); dErr != nil {
			return nil, fmt.Errorf("delete code comment %q: %w", commentID, dErr)
		}
		return []dal.OutboxEvent{
			{
				Entity:   "code_comment",
				Action:   dal.ChangeActionDeleted,
				EntityID: row.ID,
				Scope: map[string]string{
					"project_id":  row.ProjectID,
					"worktree_id": row.WorktreeID,
					"session_id":  row.SessionID,
				},
				Patch: codeCommentPatch{FilePath: row.FilePath},
			},
		}, nil
	})
	if txErr != nil {
		return txErr
	}
	view := rowToCodeCommentView(deleted)
	s.notifyOutbox(committed, view, "deleted", &codeCommentPatch{FilePath: view.FilePath})
	return nil
}

func (s *CodeCommentService) notifyOutbox(
	committed []*model.ChangeEvent,
	view *CodeCommentView,
	op string,
	customPayload *codeCommentPatch,
) {
	if s.onChangeEvent != nil {
		for _, ev := range committed {
			s.onChangeEvent(ev)
		}
	}
	s.publishGlobalComment(view, op, customPayload)
}

func (s *CodeCommentService) publishGlobalComment(view *CodeCommentView, op string, customPayload *codeCommentPatch) {
	if s.globalBus == nil || view == nil {
		return
	}
	var payload codeCommentPatch
	if customPayload != nil {
		payload = *customPayload
	} else {
		anchorCopy := view.Anchor
		payload = codeCommentPatch{
			FilePath: view.FilePath,
			Status:   view.Status,
			Anchor:   &anchorCopy,
		}
	}
	var rev *int64
	if op != "deleted" {
		r := view.Revision
		rev = &r
	}
	s.globalBus.PublishNamed(
		"entity.changed",
		"code_comment",
		view.ID,
		op,
		rev,
		payload,
		map[string]string{
			"project_id":  view.ProjectID,
			"worktree_id": view.WorktreeID,
			"session_id":  view.SessionID,
		},
		0,
	)
}

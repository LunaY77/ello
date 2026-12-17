package files

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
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

// Code comment pagination and batch limits.
const (
	DefaultCommentsLimit = 50
	MaxCommentsLimit     = 200
	MaxBatchSendIDs      = 200
)

// AnnotationRect holds optional normalized bounding coordinates for anchors.
type AnnotationRect struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

// AnnotationAnchor is the isomorphic anchor payload shared with page annotations.
type AnnotationAnchor struct {
	Kind     string          `json:"kind"`
	URI      string          `json:"uri"`
	Quote    *string         `json:"quote"`
	Selector *string         `json:"selector"`
	Rect     *AnnotationRect `json:"rect"`
}

// CodeCommentView is the public DTO for a persisted line-level code comment.
type CodeCommentView struct {
	ID         string           `json:"id"`
	SessionID  string           `json:"session_id"`
	ProjectID  string           `json:"project_id"`
	WorktreeID string           `json:"worktree_id"`
	FilePath   string           `json:"file_path"`
	CommitSHA  *string          `json:"commit_sha"`
	StartLine  int64            `json:"start_line"`
	EndLine    int64            `json:"end_line"`
	Side       string           `json:"side"`
	Body       string           `json:"body"`
	Status     string           `json:"status"`
	Revision   int64            `json:"revision"`
	Anchor     AnnotationAnchor `json:"anchor"`
	CreatedAt  string           `json:"created_at"`
	UpdatedAt  string           `json:"updated_at"`
}

// ListCodeCommentsInput specifies optional filters and pagination for listing comments.
type ListCodeCommentsInput struct {
	SessionID  *string
	WorktreeID *string
	ProjectID  *string
	FilePath   *string
	Status     *string
	Cursor     string
	Limit      int
}

// CodeCommentListResponse is the paginated response for GET /v1/code-comments.
type CodeCommentListResponse struct {
	Items      []*CodeCommentView `json:"items"`
	NextCursor *string            `json:"next_cursor"`
	HasMore    bool               `json:"has_more"`
}

// CreateCodeCommentInput specifies parameters to create a code comment.
type CreateCodeCommentInput struct {
	SessionID  string
	WorktreeID string
	ProjectID  *string
	FilePath   string
	CommitSHA  *string
	StartLine  int64
	EndLine    int64
	Side       string
	Body       string
}

// UpdateCodeCommentInput specifies optimistic-locked patch fields for a code comment.
type UpdateCodeCommentInput struct {
	ExpectedRevision int64
	Body             *string
	Status           *string
}

// BatchSendCodeCommentsInput requests an atomic open->sent status transition.
type BatchSendCodeCommentsInput struct {
	CommentIDs []string
	SessionID  *string
}

// BatchSendCodeCommentsResponse summarizes the atomic batch-send transition.
type BatchSendCodeCommentsResponse struct {
	SentIDs      []string           `json:"sent_ids"`
	SkippedIDs   []string           `json:"skipped_ids"`
	UpdatedCount int                `json:"updated_count"`
	Items        []*CodeCommentView `json:"items"`
}

type codeCommentPatch struct {
	FilePath  string            `json:"file_path,omitempty"`
	Status    string            `json:"status,omitempty"`
	BatchSent bool              `json:"batch_sent,omitempty"`
	Anchor    *AnnotationAnchor `json:"anchor,omitempty"`
}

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

// DeleteComment atomically deletes a code comment and records a change_events Outbox row.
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

// BatchSendComments atomically transitions open comments to sent inside a
// single BEGIN IMMEDIATE transaction with Outbox events.
func (s *CodeCommentService) BatchSendComments(
	ctx context.Context,
	in BatchSendCodeCommentsInput,
) (*BatchSendCodeCommentsResponse, error) {
	uniqueIDs, err := normalizeBatchCommentIDs(in.CommentIDs)
	if err != nil {
		return nil, err
	}

	now := s.db.NowISO()
	var (
		sentIDs    []string
		skippedIDs []string
		ordered    []*CodeCommentView
		sentViews  []*CodeCommentView
	)

	committed, txErr := s.db.WriteTxWithEvents(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		var events []dal.OutboxEvent
		var tErr error
		events, sentIDs, skippedIDs, ordered, sentViews, tErr = executeBatchSendTx(ctx, tx, uniqueIDs, in.SessionID, now)
		return events, tErr
	})
	if txErr != nil {
		return nil, txErr
	}
	s.emitBatchSendNotifications(committed, sentViews)
	return &BatchSendCodeCommentsResponse{
		SentIDs:      sentIDs,
		SkippedIDs:   skippedIDs,
		UpdatedCount: len(sentIDs),
		Items:        ordered,
	}, nil
}

func executeBatchSendTx(
	ctx context.Context,
	tx *query.Query,
	uniqueIDs []string,
	sessionID *string,
	now string,
) (events []dal.OutboxEvent, sentIDs, skippedIDs []string, ordered, sentViews []*CodeCommentView, err error) {
	cc := tx.CodeComment
	rows, fErr := cc.WithContext(ctx).Where(cc.ID.In(uniqueIDs...)).Find()
	if fErr != nil {
		return nil, nil, nil, nil, nil, fmt.Errorf("load comments for batch-send: %w", fErr)
	}
	byID := make(map[string]*model.CodeComment, len(rows))
	for _, r := range rows {
		byID[r.ID] = r
	}
	openIDs, skipped, vErr := partitionBatchCommentIDs(uniqueIDs, byID, sessionID)
	if vErr != nil {
		return nil, nil, nil, nil, nil, vErr
	}
	events, transitioned, uErr := transitionOpenCommentsTx(ctx, tx, openIDs, byID, now)
	if uErr != nil {
		return nil, nil, nil, nil, nil, uErr
	}
	ordered, sentViews = buildBatchSendViews(uniqueIDs, transitioned, byID)
	return events, transitioned, skipped, ordered, sentViews, nil
}

func buildBatchSendViews(
	uniqueIDs, sentIDs []string,
	byID map[string]*model.CodeComment,
) (ordered, sentViews []*CodeCommentView) {
	ordered = make([]*CodeCommentView, 0, len(uniqueIDs))
	sentSet := make(map[string]struct{}, len(sentIDs))
	for _, sid := range sentIDs {
		sentSet[sid] = struct{}{}
	}
	for _, cid := range uniqueIDs {
		v := rowToCodeCommentView(byID[cid])
		ordered = append(ordered, v)
		if _, ok := sentSet[cid]; ok {
			sentViews = append(sentViews, v)
		}
	}
	return ordered, sentViews
}

func (s *CodeCommentService) emitBatchSendNotifications(committed []*model.ChangeEvent, sentViews []*CodeCommentView) {
	if s.onChangeEvent != nil {
		for _, ev := range committed {
			s.onChangeEvent(ev)
		}
	}
	for _, v := range sentViews {
		anchorCopy := v.Anchor
		s.publishGlobalComment(v, "updated", &codeCommentPatch{
			FilePath:  v.FilePath,
			Status:    "sent",
			BatchSent: true,
			Anchor:    &anchorCopy,
		})
	}
}

func normalizeBatchCommentIDs(ids []string) ([]string, error) {
	if len(ids) == 0 || len(ids) > MaxBatchSendIDs {
		return nil, errno.InvalidCodeComment.WithMessage(
			fmt.Sprintf("comment_ids must contain between 1 and %d entries.", MaxBatchSendIDs),
		)
	}
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for _, raw := range ids {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return nil, errno.InvalidCodeComment.WithMessage("comment_ids must not contain empty identifiers.")
		}
		if _, dup := seen[trimmed]; !dup {
			seen[trimmed] = struct{}{}
			out = append(out, trimmed)
		}
	}
	return out, nil
}

func partitionBatchCommentIDs(
	uniqueIDs []string,
	byID map[string]*model.CodeComment,
	sessionID *string,
) (openIDs, skippedIDs []string, err error) {
	openIDs = make([]string, 0, len(uniqueIDs))
	skippedIDs = make([]string, 0)
	for _, cid := range uniqueIDs {
		row, ok := byID[cid]
		if !ok {
			return nil, nil, errno.ResourceNotFound.WithMessage("Code comment not found.").
				WithDetails(map[string]string{"entity": "code_comment", "entity_id": cid})
		}
		if sessionID != nil && row.SessionID != *sessionID {
			return nil, nil, errno.InvalidCodeComment.WithMessage(
				fmt.Sprintf("Code comment %q does not belong to session %q.", cid, *sessionID),
			)
		}
		if row.Status == "open" {
			openIDs = append(openIDs, cid)
		} else {
			skippedIDs = append(skippedIDs, cid)
		}
	}
	return openIDs, skippedIDs, nil
}

func transitionOpenCommentsTx(
	ctx context.Context,
	tx *query.Query,
	openIDs []string,
	byID map[string]*model.CodeComment,
	now string,
) ([]dal.OutboxEvent, []string, error) {
	if len(openIDs) == 0 {
		return nil, []string{}, nil
	}
	cc := tx.CodeComment
	events := make([]dal.OutboxEvent, 0, len(openIDs))
	sentIDs := make([]string, 0, len(openIDs))
	for _, cid := range openIDs {
		row := byID[cid]
		nextRev := row.Revision + 1
		if _, err := cc.WithContext(ctx).Where(cc.ID.Eq(cid), cc.Status.Eq("open")).UpdateSimple(
			cc.Status.Value("sent"),
			cc.Revision.Value(nextRev),
			cc.UpdatedAt.Value(now),
		); err != nil {
			return nil, nil, fmt.Errorf("mark comment %q sent: %w", cid, err)
		}
		row.Status = "sent"
		row.Revision = nextRev
		row.UpdatedAt = now
		revCopy := nextRev
		sentIDs = append(sentIDs, cid)
		events = append(events, dal.OutboxEvent{
			Entity:   "code_comment",
			Action:   dal.ChangeActionUpdated,
			EntityID: cid,
			Scope: map[string]string{
				"project_id":  row.ProjectID,
				"worktree_id": row.WorktreeID,
				"session_id":  row.SessionID,
			},
			Revision: &revCopy,
			Patch:    codeCommentPatch{Status: "sent", BatchSent: true},
		})
	}
	return events, sentIDs, nil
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

func validateCreateCommentInput(in CreateCodeCommentInput) (string, *string, error) {
	if strings.TrimSpace(in.SessionID) == "" || strings.TrimSpace(in.WorktreeID) == "" {
		return "", nil, errno.InvalidCodeComment.WithMessage("session_id and worktree_id are required.")
	}
	if strings.TrimSpace(in.FilePath) == "" {
		return "", nil, errno.InvalidCodeComment.WithMessage("file_path must not be empty.")
	}
	if strings.TrimSpace(in.Body) == "" {
		return "", nil, errno.InvalidCodeComment.WithMessage("Comment body must not be blank.")
	}
	if in.StartLine < 1 || in.EndLine < in.StartLine {
		return "", nil, errno.InvalidCodeComment.WithMessage(
			fmt.Sprintf("end_line (%d) must be >= start_line (%d) >= 1.", in.EndLine, in.StartLine),
		)
	}
	side := strings.TrimSpace(in.Side)
	if side == "" {
		side = "file"
	}
	if side != "file" && side != "old" && side != "new" {
		return "", nil, errno.InvalidCodeComment.WithMessage("side must be 'file', 'old', or 'new'.")
	}
	var commitSHA *string
	if in.CommitSHA != nil {
		trimmed := strings.TrimSpace(*in.CommitSHA)
		if trimmed == "" {
			return "", nil, errno.InvalidCodeComment.WithMessage("commit_sha must not be blank when provided.")
		}
		commitSHA = &trimmed
	}
	return side, commitSHA, nil
}

func validateCommentFilePath(worktreePath, filePath string) error {
	if _, err := ValidateWorkspaceRelSegments(filePath, false); err != nil {
		return err
	}
	if fi, err := os.Stat(worktreePath); err == nil && fi.IsDir() {
		if _, err := ResolveWorkspacePath(worktreePath, filePath, false); err != nil {
			return err
		}
	}
	return nil
}

func isValidCommentStatus(status string) bool {
	return status == "open" || status == "sent" || status == "resolved"
}

func (s *CodeCommentService) requireSessionRow(ctx context.Context, sessionID string) (*model.Session, error) {
	sess := s.db.ReaderQuery.Session
	row, err := sess.WithContext(ctx).Where(sess.ID.Eq(sessionID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage("Session not found.").
				WithDetails(map[string]string{"entity": "session", "entity_id": sessionID})
		}
		return nil, fmt.Errorf("load session %q: %w", sessionID, err)
	}
	return row, nil
}

func (s *CodeCommentService) requireWorktreeRow(ctx context.Context, worktreeID string) (*model.Worktree, error) {
	wt := s.db.ReaderQuery.Worktree
	row, err := wt.WithContext(ctx).Where(wt.ID.Eq(worktreeID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage("Worktree not found.").
				WithDetails(map[string]string{"entity": "worktree", "entity_id": worktreeID})
		}
		return nil, fmt.Errorf("load worktree %q: %w", worktreeID, err)
	}
	return row, nil
}

func checkCommentRevisionConflict(ctx context.Context, tx *query.Query, commentID string, expectedRev int64) error {
	cc := tx.CodeComment
	cur, err := cc.WithContext(ctx).Select(cc.Revision).Where(cc.ID.Eq(commentID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errno.ResourceNotFound.WithMessage("Code comment not found.").
				WithDetails(map[string]string{"entity": "code_comment", "entity_id": commentID})
		}
		return fmt.Errorf("check comment revision %q: %w", commentID, err)
	}
	return errno.RevisionConflict.WithDetails(map[string]string{
		"entity":            "code_comment",
		"entity_id":         commentID,
		"expected_revision": strconv.FormatInt(expectedRev, 10),
		"current_revision":  strconv.FormatInt(cur.Revision, 10),
	})
}

func rowToCodeCommentView(row *model.CodeComment) *CodeCommentView {
	anchor, _ := BuildCodeCommentAnchor(row.ProjectID, row.FilePath, row.StartLine, row.EndLine)
	return &CodeCommentView{
		ID:         row.ID,
		SessionID:  row.SessionID,
		ProjectID:  row.ProjectID,
		WorktreeID: row.WorktreeID,
		FilePath:   row.FilePath,
		CommitSHA:  row.CommitSHA,
		StartLine:  row.StartLine,
		EndLine:    row.EndLine,
		Side:       row.Side,
		Body:       row.Body,
		Status:     row.Status,
		Revision:   row.Revision,
		Anchor:     anchor,
		CreatedAt:  row.CreatedAt,
		UpdatedAt:  row.UpdatedAt,
	}
}

func encodeCommentCursor(createdAt, commentID string) string {
	return base64.URLEncoding.EncodeToString([]byte(createdAt + "|" + commentID))
}

func decodeCommentCursor(cursor string) (string, string, error) {
	decoded, err := base64.URLEncoding.DecodeString(cursor)
	if err != nil {
		return "", "", errno.InvalidCodeComment.WithMessage("Invalid pagination cursor.")
	}
	parts := strings.Split(string(decoded), "|")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", errno.InvalidCodeComment.WithMessage("Invalid pagination cursor.")
	}
	return parts[0], parts[1], nil
}

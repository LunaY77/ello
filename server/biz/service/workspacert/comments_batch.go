package workspacert

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/errno"
)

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

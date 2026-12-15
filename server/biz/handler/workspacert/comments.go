package workspacert

import (
	"context"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/consts"

	"github.com/LunaY77/ello/server/biz/mw"
	wsrt "github.com/LunaY77/ello/server/biz/service/workspacert"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// ListCodeComments handles GET /v1/code-comments (HTTP-046).
func (h *Handler) ListCodeComments(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.comments != nil, "CodeCommentService") {
		return
	}
	limit, err := parseIntQuery(c, "limit", wsrt.DefaultCommentsLimit, 1, wsrt.MaxCommentsLimit)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	resp, err := h.comments.ListComments(ctx, wsrt.ListCodeCommentsInput{
		SessionID:  optionalQueryString(c, "session_id"),
		WorktreeID: optionalQueryString(c, "worktree_id"),
		ProjectID:  optionalQueryString(c, "project_id"),
		FilePath:   optionalQueryString(c, "file_path"),
		Status:     optionalQueryString(c, "status"),
		Cursor:     string(c.QueryArgs().Peek("cursor")),
		Limit:      limit,
	})
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// CreateCodeComment handles POST /v1/code-comments (HTTP-047).
func (h *Handler) CreateCodeComment(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.comments != nil, "CodeCommentService") {
		return
	}
	var body struct {
		SessionID  string  `json:"session_id"`
		WorktreeID string  `json:"worktree_id"`
		ProjectID  *string `json:"project_id"`
		FilePath   string  `json:"file_path"`
		CommitSHA  *string `json:"commit_sha"`
		StartLine  int64   `json:"start_line"`
		EndLine    int64   `json:"end_line"`
		Side       string  `json:"side"`
		Body       string  `json:"body"`
	}
	raw, err := decodeStrictJSON(c.Request.Body(), &body)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	if !hasRawField(raw, "session_id") || !hasRawField(raw, "worktree_id") || !hasRawField(raw, "file_path") || !hasRawField(raw, "body") {
		mw.WriteError(c, errno.ValidationError.WithMessage("session_id, worktree_id, file_path, and body are required."))
		return
	}
	if strings.TrimSpace(body.Side) == "" {
		body.Side = "new"
	}
	resp, err := h.comments.CreateComment(ctx, wsrt.CreateCodeCommentInput{
		SessionID:  body.SessionID,
		WorktreeID: body.WorktreeID,
		ProjectID:  body.ProjectID,
		FilePath:   body.FilePath,
		CommitSHA:  body.CommitSHA,
		StartLine:  body.StartLine,
		EndLine:    body.EndLine,
		Side:       body.Side,
		Body:       body.Body,
	})
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusCreated, resp)
}

// GetCodeComment handles GET /v1/code-comments/:comment_id (HTTP-049).
func (h *Handler) GetCodeComment(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.comments != nil, "CodeCommentService") {
		return
	}
	resp, err := h.comments.GetComment(ctx, c.Param("comment_id"))
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// UpdateCodeComment handles PATCH /v1/code-comments/:comment_id (HTTP-050).
func (h *Handler) UpdateCodeComment(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.comments != nil, "CodeCommentService") {
		return
	}
	var body struct {
		ExpectedRevision int64   `json:"expected_revision"`
		Body             *string `json:"body"`
		Status           *string `json:"status"`
	}
	raw, err := decodeStrictJSON(c.Request.Body(), &body)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	if !hasRawField(raw, "expected_revision") || body.ExpectedRevision < 1 {
		mw.WriteError(c, errno.ValidationError.WithMessage("expected_revision >= 1 is required."))
		return
	}
	resp, err := h.comments.UpdateComment(ctx, c.Param("comment_id"), wsrt.UpdateCodeCommentInput{
		ExpectedRevision: body.ExpectedRevision,
		Body:             body.Body,
		Status:           body.Status,
	})
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// DeleteCodeComment handles DELETE /v1/code-comments/:comment_id (HTTP-048).
func (h *Handler) DeleteCodeComment(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.comments != nil, "CodeCommentService") {
		return
	}
	if err := h.comments.DeleteComment(ctx, c.Param("comment_id")); err != nil {
		mw.WriteError(c, err)
		return
	}
	c.Status(consts.StatusNoContent)
}

// BatchSendCodeComments handles POST /v1/code-comments/batch-send (HTTP-051).
func (h *Handler) BatchSendCodeComments(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.comments != nil, "CodeCommentService") {
		return
	}
	var body struct {
		CommentIDs []string `json:"comment_ids"`
		SessionID  *string  `json:"session_id"`
	}
	raw, err := decodeStrictJSON(c.Request.Body(), &body)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	if !hasRawField(raw, "comment_ids") {
		mw.WriteError(c, errno.ValidationError.WithMessage("comment_ids is required."))
		return
	}
	resp, err := h.comments.BatchSendComments(ctx, wsrt.BatchSendCodeCommentsInput{
		CommentIDs: body.CommentIDs,
		SessionID:  body.SessionID,
	})
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

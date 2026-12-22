package workspacert

import (
	"context"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	wsrtmodel "github.com/LunaY77/ello/server/biz/model/public/workspacert"
	"github.com/LunaY77/ello/server/biz/pack"
	wsfiles "github.com/LunaY77/ello/server/biz/service/workspacert/files"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// ListCodeComments handles GET /v1/code-comments.
func (h *Handler) ListCodeComments(ctx context.Context, c *app.RequestContext) {
	var req wsrtmodel.ListCodeCommentsRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	limit, err := boundedInt("limit", req.Limit, wsfiles.DefaultCommentsLimit, 1, wsfiles.MaxCommentsLimit)
	if err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.comments.ListComments(ctx, wsfiles.ListCodeCommentsInput{
		SessionID:  nonEmptyPtr(req.GetSessionId()),
		WorktreeID: nonEmptyPtr(req.GetWorktreeId()),
		ProjectID:  nonEmptyPtr(req.GetProjectId()),
		FilePath:   nonEmptyPtr(req.GetFilePath()),
		Status:     nonEmptyPtr(req.GetStatus()),
		Cursor:     req.GetCursor(),
		Limit:      limit,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// CreateCodeComment handles POST /v1/code-comments (HTTP 201 Created).
func (h *Handler) CreateCodeComment(ctx context.Context, c *app.RequestContext) {
	var req wsrtmodel.CreateCodeCommentRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if !fields.Has("session_id") || !fields.Has("worktree_id") || !fields.Has("file_path") || !fields.Has("body") {
		pack.Error(c, errno.ValidationError.WithMessage("session_id, worktree_id, file_path, and body are required."))
		return
	}
	side := req.GetSide()
	if strings.TrimSpace(side) == "" {
		side = "new"
	}
	resp, err := h.comments.CreateComment(ctx, wsfiles.CreateCodeCommentInput{
		SessionID:  req.GetSessionId(),
		WorktreeID: req.GetWorktreeId(),
		ProjectID:  req.ProjectId,
		FilePath:   req.GetFilePath(),
		CommitSHA:  req.CommitSha,
		StartLine:  req.GetStartLine(),
		EndLine:    req.GetEndLine(),
		Side:       side,
		Body:       req.GetBody(),
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.Created(c, resp)
}

// GetCodeComment handles GET /v1/code-comments/:comment_id.
func (h *Handler) GetCodeComment(ctx context.Context, c *app.RequestContext) {
	var req wsrtmodel.GetCodeCommentRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.comments.GetComment(ctx, req.GetCommentId())
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// UpdateCodeComment handles PATCH /v1/code-comments/:comment_id.
func (h *Handler) UpdateCodeComment(ctx context.Context, c *app.RequestContext) {
	var req wsrtmodel.UpdateCodeCommentRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if !fields.Has("expected_revision") || req.GetExpectedRevision() < 1 {
		pack.Error(c, errno.ValidationError.WithMessage("expected_revision >= 1 is required."))
		return
	}
	resp, err := h.comments.UpdateComment(ctx, req.GetCommentId(), wsfiles.UpdateCodeCommentInput{
		ExpectedRevision: req.GetExpectedRevision(),
		Body:             req.Body,
		Status:           req.Status,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// DeleteCodeComment handles DELETE /v1/code-comments/:comment_id (HTTP 204 No Content).
func (h *Handler) DeleteCodeComment(ctx context.Context, c *app.RequestContext) {
	var req wsrtmodel.DeleteCodeCommentRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if err := h.comments.DeleteComment(ctx, req.GetCommentId()); err != nil {
		pack.Error(c, err)
		return
	}
	pack.NoContent(c)
}

// BatchSendCodeComments handles POST /v1/code-comments/batch-send.
func (h *Handler) BatchSendCodeComments(ctx context.Context, c *app.RequestContext) {
	var req wsrtmodel.BatchSendCodeCommentsRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if !fields.Has("comment_ids") {
		pack.Error(c, errno.ValidationError.WithMessage("comment_ids is required."))
		return
	}
	resp, err := h.comments.BatchSendComments(ctx, wsfiles.BatchSendCodeCommentsInput{
		CommentIDs: req.GetCommentIds(),
		SessionID:  req.SessionId,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

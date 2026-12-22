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

// GetWorktreeTree handles GET /v1/worktrees/:worktree_id/tree.
func (h *Handler) GetWorktreeTree(ctx context.Context, c *app.RequestContext) {
	var req wsrtmodel.GetWorktreeTreeRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	depth, err := boundedInt("depth", req.Depth, wsfiles.DefaultTreeDepth, 1, wsfiles.MaxTreeDepth)
	if err != nil {
		pack.Error(c, err)
		return
	}
	maxEntries, err := boundedInt("max_entries", req.MaxEntries, wsfiles.DefaultMaxTreeEntries, 1, wsfiles.MaxTreeEntries)
	if err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.files.GetTree(ctx, req.GetWorktreeId(), wsfiles.GetTreeInput{
		Path:           req.GetPath(),
		Depth:          depth,
		IncludeIgnored: req.GetIncludeIgnored(),
		MaxEntries:     maxEntries,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// SearchWorktree handles GET /v1/worktrees/:worktree_id/search.
func (h *Handler) SearchWorktree(ctx context.Context, c *app.RequestContext) {
	var req wsrtmodel.SearchWorktreeRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	mode := wsfiles.SearchMode(strings.TrimSpace(req.GetMode()))
	if mode == "" {
		mode = wsfiles.SearchModeContents
	}
	if mode != wsfiles.SearchModeNames && mode != wsfiles.SearchModeContents {
		pack.Error(c, errno.InvalidSearchQuery.WithMessage("mode must be 'names' or 'contents'."))
		return
	}
	query := req.GetQ()
	if len(query) > wsfiles.MaxSearchQueryLength {
		pack.Error(c, errno.InvalidSearchQuery.WithMessage("Search query exceeds maximum length."))
		return
	}
	limit, err := boundedInt("limit", req.Limit, wsfiles.DefaultSearchLimit, 1, wsfiles.MaxSearchLimit)
	if err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.search.Search(ctx, req.GetWorktreeId(), wsfiles.SearchInput{
		Mode:          mode,
		Query:         query,
		CaseSensitive: req.GetCaseSensitive(),
		WholeWord:     req.GetWholeWord(),
		Limit:         limit,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// ReadWorktreeFile handles GET /v1/worktrees/:worktree_id/files/content.
func (h *Handler) ReadWorktreeFile(ctx context.Context, c *app.RequestContext) {
	var req wsrtmodel.ReadWorktreeFileRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if req.GetPath() == "" {
		pack.Error(c, errno.ValidationError.WithMessage("path query parameter is required."))
		return
	}
	resp, err := h.files.ReadFile(ctx, req.GetWorktreeId(), wsfiles.ReadFileInput{
		Path:           req.GetPath(),
		AllowTruncated: req.GetAllowTruncated(),
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// WriteWorktreeFile handles PUT /v1/worktrees/:worktree_id/files/content.
func (h *Handler) WriteWorktreeFile(ctx context.Context, c *app.RequestContext) {
	var req wsrtmodel.WriteWorktreeFileRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if !fields.Has("path") || !fields.Has("content") || fields.IsNull("content") || !fields.Has("expected_etag") {
		pack.Error(c, errno.ValidationError.WithMessage("path, content, and expected_etag are required."))
		return
	}
	resp, err := h.files.WriteFile(ctx, req.GetWorktreeId(), wsfiles.WriteFileInput{
		Path:         req.GetPath(),
		Content:      req.GetContent(),
		ExpectedETag: req.GetExpectedEtag(),
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// CreateWorktreeFile handles POST /v1/worktrees/:worktree_id/files (HTTP 201 Created).
func (h *Handler) CreateWorktreeFile(ctx context.Context, c *app.RequestContext) {
	var req wsrtmodel.CreateWorktreeFileRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if !fields.Has("path") {
		pack.Error(c, errno.ValidationError.WithMessage("path is required."))
		return
	}
	resp, err := h.files.CreateFile(ctx, req.GetWorktreeId(), wsfiles.CreateFileInput{
		Path:          req.GetPath(),
		Content:       req.GetContent(),
		CreateParents: boolOrDefault(req.CreateParents, true),
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.Created(c, resp)
}

// CreateWorktreeDir handles POST /v1/worktrees/:worktree_id/dirs (HTTP 201 Created).
func (h *Handler) CreateWorktreeDir(ctx context.Context, c *app.RequestContext) {
	var req wsrtmodel.CreateWorktreeDirRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if !fields.Has("path") {
		pack.Error(c, errno.ValidationError.WithMessage("path is required."))
		return
	}
	resp, err := h.files.CreateDir(ctx, req.GetWorktreeId(), wsfiles.CreateDirInput{
		Path:    req.GetPath(),
		Parents: boolOrDefault(req.Parents, true),
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.Created(c, resp)
}

// RenameWorktreePath handles POST /v1/worktrees/:worktree_id/files/rename.
func (h *Handler) RenameWorktreePath(ctx context.Context, c *app.RequestContext) {
	var req wsrtmodel.RenameWorktreePathRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if !fields.Has("src_path") || !fields.Has("dst_path") {
		pack.Error(c, errno.ValidationError.WithMessage("src_path and dst_path are required."))
		return
	}
	resp, err := h.files.RenamePath(ctx, req.GetWorktreeId(), wsfiles.RenamePathInput{
		SrcPath:   req.GetSrcPath(),
		DstPath:   req.GetDstPath(),
		Overwrite: req.GetOverwrite(),
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// DeleteWorktreePath handles DELETE /v1/worktrees/:worktree_id/files (HTTP 204 No Content).
func (h *Handler) DeleteWorktreePath(ctx context.Context, c *app.RequestContext) {
	var req wsrtmodel.DeleteWorktreePathRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if req.GetPath() == "" {
		pack.Error(c, errno.ValidationError.WithMessage("path query parameter is required."))
		return
	}
	if err := h.files.DeletePath(ctx, req.GetWorktreeId(), wsfiles.DeletePathInput{
		Path:         req.GetPath(),
		Recursive:    req.GetRecursive(),
		ExpectedETag: nonEmptyPtr(req.GetExpectedEtag()),
	}); err != nil {
		pack.Error(c, err)
		return
	}
	pack.NoContent(c)
}

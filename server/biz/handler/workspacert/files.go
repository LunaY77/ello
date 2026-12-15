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

// GetWorktreeTree handles GET /v1/worktrees/:worktree_id/tree (HTTP-199).
func (h *Handler) GetWorktreeTree(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.files != nil, "FileService") {
		return
	}
	depth, err := parseIntQuery(c, "depth", wsrt.DefaultTreeDepth, 1, wsrt.MaxTreeDepth)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	includeIgnored, err := parseBoolQuery(c, "include_ignored", false)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	maxEntries, err := parseIntQuery(c, "max_entries", wsrt.DefaultMaxTreeEntries, 1, wsrt.MaxTreeEntries)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	resp, err := h.files.GetTree(ctx, c.Param("worktree_id"), wsrt.GetTreeInput{
		Path:           string(c.QueryArgs().Peek("path")),
		Depth:          depth,
		IncludeIgnored: includeIgnored,
		MaxEntries:     maxEntries,
	})
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// SearchWorktree handles GET /v1/worktrees/:worktree_id/search (HTTP-198).
func (h *Handler) SearchWorktree(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.search != nil, "SearchService") {
		return
	}
	mode := wsrt.SearchMode(strings.TrimSpace(string(c.QueryArgs().Peek("mode"))))
	if mode == "" {
		mode = wsrt.SearchModeContents
	}
	if mode != wsrt.SearchModeNames && mode != wsrt.SearchModeContents {
		mw.WriteError(c, errno.InvalidSearchQuery.WithMessage("mode must be 'names' or 'contents'."))
		return
	}
	q := string(c.QueryArgs().Peek("q"))
	if len(q) > wsrt.MaxSearchQueryLength {
		mw.WriteError(c, errno.InvalidSearchQuery.WithMessage("Search query exceeds maximum length."))
		return
	}
	caseSensitive, err := parseBoolQuery(c, "case_sensitive", false)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	wholeWord, err := parseBoolQuery(c, "whole_word", false)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	limit, err := parseIntQuery(c, "limit", wsrt.DefaultSearchLimit, 1, wsrt.MaxSearchLimit)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	resp, err := h.search.Search(ctx, c.Param("worktree_id"), wsrt.SearchInput{
		Mode:          mode,
		Query:         q,
		CaseSensitive: caseSensitive,
		WholeWord:     wholeWord,
		Limit:         limit,
	})
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// ReadWorktreeFile handles GET /v1/worktrees/:worktree_id/files/content (HTTP-195).
func (h *Handler) ReadWorktreeFile(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.files != nil, "FileService") {
		return
	}
	relPath := string(c.QueryArgs().Peek("path"))
	if relPath == "" {
		mw.WriteError(c, errno.ValidationError.WithMessage("path query parameter is required."))
		return
	}
	allowTruncated, err := parseBoolQuery(c, "allow_truncated", false)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	resp, err := h.files.ReadFile(ctx, c.Param("worktree_id"), wsrt.ReadFileInput{
		Path:           relPath,
		AllowTruncated: allowTruncated,
	})
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// WriteWorktreeFile handles PUT /v1/worktrees/:worktree_id/files/content (HTTP-196).
func (h *Handler) WriteWorktreeFile(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.files != nil, "FileService") {
		return
	}
	var body struct {
		Path         string `json:"path"`
		Content      string `json:"content"`
		ExpectedETag string `json:"expected_etag"`
	}
	raw, err := decodeStrictJSON(c.Request.Body(), &body)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	if !hasRawField(raw, "path") || !hasRawField(raw, "content") || !hasRawField(raw, "expected_etag") {
		mw.WriteError(c, errno.ValidationError.WithMessage("path, content, and expected_etag are required."))
		return
	}
	resp, err := h.files.WriteFile(ctx, c.Param("worktree_id"), wsrt.WriteFileInput{
		Path:         body.Path,
		Content:      body.Content,
		ExpectedETag: body.ExpectedETag,
	})
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// CreateWorktreeFile handles POST /v1/worktrees/:worktree_id/files (HTTP-194).
func (h *Handler) CreateWorktreeFile(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.files != nil, "FileService") {
		return
	}
	var body struct {
		Path          string `json:"path"`
		Content       string `json:"content"`
		CreateParents *bool  `json:"create_parents"`
	}
	raw, err := decodeStrictJSON(c.Request.Body(), &body)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	if !hasRawField(raw, "path") {
		mw.WriteError(c, errno.ValidationError.WithMessage("path is required."))
		return
	}
	createParents := true
	if body.CreateParents != nil {
		createParents = *body.CreateParents
	}
	resp, err := h.files.CreateFile(ctx, c.Param("worktree_id"), wsrt.CreateFileInput{
		Path:          body.Path,
		Content:       body.Content,
		CreateParents: createParents,
	})
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusCreated, resp)
}

// CreateWorktreeDir handles POST /v1/worktrees/:worktree_id/dirs (HTTP-192).
func (h *Handler) CreateWorktreeDir(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.files != nil, "FileService") {
		return
	}
	var body struct {
		Path    string `json:"path"`
		Parents *bool  `json:"parents"`
	}
	raw, err := decodeStrictJSON(c.Request.Body(), &body)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	if !hasRawField(raw, "path") {
		mw.WriteError(c, errno.ValidationError.WithMessage("path is required."))
		return
	}
	parents := true
	if body.Parents != nil {
		parents = *body.Parents
	}
	resp, err := h.files.CreateDir(ctx, c.Param("worktree_id"), wsrt.CreateDirInput{
		Path:    body.Path,
		Parents: parents,
	})
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusCreated, resp)
}

// RenameWorktreePath handles POST /v1/worktrees/:worktree_id/files/rename (HTTP-197).
func (h *Handler) RenameWorktreePath(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.files != nil, "FileService") {
		return
	}
	var body struct {
		SrcPath   string `json:"src_path"`
		DstPath   string `json:"dst_path"`
		Overwrite bool   `json:"overwrite"`
	}
	raw, err := decodeStrictJSON(c.Request.Body(), &body)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	if !hasRawField(raw, "src_path") || !hasRawField(raw, "dst_path") {
		mw.WriteError(c, errno.ValidationError.WithMessage("src_path and dst_path are required."))
		return
	}
	resp, err := h.files.RenamePath(ctx, c.Param("worktree_id"), wsrt.RenamePathInput{
		SrcPath:   body.SrcPath,
		DstPath:   body.DstPath,
		Overwrite: body.Overwrite,
	})
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// DeleteWorktreePath handles DELETE /v1/worktrees/:worktree_id/files (HTTP-193).
func (h *Handler) DeleteWorktreePath(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.files != nil, "FileService") {
		return
	}
	relPath := string(c.QueryArgs().Peek("path"))
	if relPath == "" {
		mw.WriteError(c, errno.ValidationError.WithMessage("path query parameter is required."))
		return
	}
	recursive, err := parseBoolQuery(c, "recursive", false)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	if err := h.files.DeletePath(ctx, c.Param("worktree_id"), wsrt.DeletePathInput{
		Path:         relPath,
		Recursive:    recursive,
		ExpectedETag: optionalQueryString(c, "expected_etag"),
	}); err != nil {
		mw.WriteError(c, err)
		return
	}
	c.Status(consts.StatusNoContent)
}

package workspace

import (
	"context"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	wsmodel "github.com/LunaY77/ello/server/biz/model/public/workspace"
	"github.com/LunaY77/ello/server/biz/pack"
	wssvc "github.com/LunaY77/ello/server/biz/service/workspace"
	wsgit "github.com/LunaY77/ello/server/biz/service/workspace/git"
	"github.com/LunaY77/ello/server/biz/service/workspacert"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// GetWorktree handles GET /v1/worktrees/:wid.
func (h *Handler) GetWorktree(ctx context.Context, c *app.RequestContext) {
	var req wsmodel.GetWorktreeRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.svc.GetWorktree(ctx, req.GetWid())
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// PatchWorktree handles PATCH /v1/worktrees/:wid.
func (h *Handler) PatchWorktree(ctx context.Context, c *app.RequestContext) {
	var req wsmodel.WorktreePatchRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	input, err := buildWorktreePatchInput(&req, fields)
	if err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.svc.UpdateWorktree(ctx, req.GetWid(), input)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

func buildWorktreePatchInput(req *wsmodel.WorktreePatchRequest, fields pack.FieldSet) (wssvc.WorktreePatchInput, error) {
	if !fields.Has("expected_revision") || req.GetExpectedRevision() < 1 {
		return wssvc.WorktreePatchInput{}, errno.ValidationError.WithMessage("expected_revision must be >= 1.")
	}
	hasNotesMD := fields.Has("notes_md")
	hasNotes := fields.Has("notes")
	if hasNotesMD && hasNotes && !equalStrPtr(req.NotesMd, req.Notes) {
		return wssvc.WorktreePatchInput{}, errno.ValidationError.WithMessage(
			"Provide either 'notes_md' or 'notes', not conflicting values for both.",
		)
	}
	notesVal := req.NotesMd
	if !hasNotesMD && hasNotes {
		notesVal = req.Notes
	}

	var prURL *string
	if req.PrUrl != nil {
		normalized, err := normalizePRURL(*req.PrUrl)
		if err != nil {
			return wssvc.WorktreePatchInput{}, err
		}
		if normalized != "" {
			prURL = &normalized
		}
	}

	hasRefs := fields.Has("linked_refs")
	var validatedRefs []*wsmodel.LinkedRef
	if hasRefs && req.LinkedRefs != nil {
		var err error
		validatedRefs, err = wssvc.ValidateLinkedRefs(req.LinkedRefs)
		if err != nil {
			return wssvc.WorktreePatchInput{}, err
		}
	}

	return wssvc.WorktreePatchInput{
		ExpectedRevision:    req.GetExpectedRevision(),
		HasDisplayName:      fields.Has("display_name"),
		DisplayName:         req.DisplayName,
		HasEmoji:            fields.Has("emoji"),
		Emoji:               req.Emoji,
		HasKanbanStatus:     fields.Has("kanban_status") && req.KanbanStatus != nil,
		KanbanStatus:        req.KanbanStatus,
		HasNotesMD:          hasNotesMD || hasNotes,
		NotesMD:             notesVal,
		HasPRURL:            fields.Has("pr_url"),
		PRURL:               prURL,
		HasLinkedRefs:       hasRefs && req.LinkedRefs != nil,
		LinkedRefs:          validatedRefs,
		HasParentWorktreeID: fields.Has("parent_worktree_id"),
		ParentWorktreeID:    req.ParentWorktreeId,
	}, nil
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

func normalizePRURL(raw string) (string, error) {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return "", nil
	}
	return wsgit.ValidateHTTPURL(cleaned, "pr_url")
}

// DeleteWorktree handles DELETE /v1/worktrees/:wid (HTTP 204 No Content).
func (h *Handler) DeleteWorktree(ctx context.Context, c *app.RequestContext) {
	var req wsmodel.DeleteWorktreeRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if err := h.svc.DeleteWorktree(ctx, req.GetWid(), req.GetForce(), req.GetDeleteBranch()); err != nil {
		pack.Error(c, err)
		return
	}
	pack.NoContent(c)
}

// SleepWorktree handles POST /v1/worktrees/:wid/sleep.
func (h *Handler) SleepWorktree(ctx context.Context, c *app.RequestContext) {
	h.handleWorktreeSleepState(ctx, c, true)
}

// WakeWorktree handles POST /v1/worktrees/:wid/wake.
func (h *Handler) WakeWorktree(ctx context.Context, c *app.RequestContext) {
	h.handleWorktreeSleepState(ctx, c, false)
}

func (h *Handler) handleWorktreeSleepState(ctx context.Context, c *app.RequestContext, sleep bool) {
	var req wsmodel.WorktreeRevisionRequest
	if _, err := pack.BindOptional(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if req.ExpectedRevision != nil && *req.ExpectedRevision < 1 {
		pack.Error(c, errno.ValidationError.WithMessage("expected_revision must be >= 1."))
		return
	}
	var (
		resp *wsmodel.WorktreeInfo
		err  error
	)
	if sleep {
		resp, err = h.svc.SleepWorktree(ctx, req.GetWid(), req.ExpectedRevision)
	} else {
		resp, err = h.svc.WakeWorktree(ctx, req.GetWid(), req.ExpectedRevision)
	}
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// ListWorktreePs handles GET /v1/worktrees/ps.
// Performs a pure-SQLite join across worktrees, projects, active leases,
// active sessions, and in-memory listening ports without touching disk or git.
func (h *Handler) ListWorktreePs(ctx context.Context, c *app.RequestContext) {
	if h.internalWorktrees == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Worktree overview service is not configured."))
		return
	}
	var req wsmodel.ListWorktreePsRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	limit, err := boundedLimit("limit", req.Limit, 20, 1, maxListLimit)
	if err != nil {
		pack.Error(c, err)
		return
	}
	var wtScope *workspacert.InternalWorktreeScope
	if scope, isAgent := resolveAgentWorktreeScope(ctx, c); isAgent {
		if scope == nil {
			pack.Error(c, errno.Forbidden.WithMessage("Authenticated agent run scope is required."))
			return
		}
		wtScope = scope
	}
	resp, err := h.internalWorktrees.ListWorktreePs(ctx, workspacert.WorktreePsInput{
		Project: strings.TrimSpace(req.GetProject()),
		All:     req.GetAll(),
		Limit:   limit,
		Scope:   wtScope,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// HandoverWorktree handles POST /v1/worktrees/:wid/handover.
func (h *Handler) HandoverWorktree(ctx context.Context, c *app.RequestContext) {
	var req wsmodel.WorktreeHandoverRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if strings.TrimSpace(req.GetTargetBotId()) == "" {
		pack.Error(c, errno.ValidationError.WithMessage("target_bot_id must not be blank."))
		return
	}
	if req.ExpectedRevision != nil && *req.ExpectedRevision < 1 {
		pack.Error(c, errno.ValidationError.WithMessage("expected_revision must be >= 1."))
		return
	}
	policy := "keep_current"
	if req.HarnessPolicy != nil {
		policy = *req.HarnessPolicy
	}
	if wtScope, isAgent := resolveAgentWorktreeScope(ctx, c); isAgent {
		if wtScope == nil || h.internalWorktrees == nil {
			pack.Error(c, errno.Forbidden.WithMessage("Authenticated agent run worktree scope is unavailable."))
			return
		}
		resp, err := h.internalWorktrees.HandoverWorktree(ctx, *wtScope, workspacert.InternalHandoverWorktreeInput{
			WorktreeID:       req.GetWid(),
			TargetBotID:      req.GetTargetBotId(),
			Instruction:      req.Instruction,
			HarnessPolicy:    policy,
			ExpectedRevision: req.ExpectedRevision,
		})
		if err != nil {
			pack.Error(c, err)
			return
		}
		pack.OK(c, resp)
		return
	}
	resp, err := h.svc.HandoverWorktree(ctx, req.GetWid(), req.GetTargetBotId(), req.Instruction, policy, req.ExpectedRevision)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// ReleaseWorktree handles POST /v1/worktrees/:wid/release.
func (h *Handler) ReleaseWorktree(ctx context.Context, c *app.RequestContext) {
	if h.internalWorktrees == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Worktree lease service is not configured."))
		return
	}
	var req wsmodel.ReleaseWorktreeRequest
	if _, err := pack.BindOptional(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if wtScope, isAgent := resolveAgentWorktreeScope(ctx, c); isAgent {
		if wtScope == nil {
			pack.Error(c, errno.Forbidden.WithMessage("Authenticated agent run worktree scope is unavailable."))
			return
		}
		resp, err := h.internalWorktrees.ReleaseWorktree(ctx, *wtScope, workspacert.InternalReleaseWorktreeInput{
			WorktreeID:     req.GetWid(),
			DeleteWorktree: req.GetDeleteWorktree(),
			DeleteBranch:   req.GetDeleteBranch(),
		})
		if err != nil {
			pack.Error(c, err)
			return
		}
		pack.OK(c, resp)
		return
	}
	resp, err := h.internalWorktrees.ReleaseWorktreeAdmin(ctx, req.GetWid(), req.GetDeleteWorktree(), req.GetDeleteBranch())
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// ListWorktreePRs handles GET /v1/worktrees/:wid/prs.
func (h *Handler) ListWorktreePRs(ctx context.Context, c *app.RequestContext) {
	var req wsmodel.ListWorktreePRsRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.prs.ListPRs(ctx, req.GetWid(), nonEmptyPtr(req.GetRepoPath()), req.GetRefresh())
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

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
	pack.RunJSON(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *wsmodel.GetWorktreeRequest) (*wsmodel.WorktreeInfo, error) {
		return h.svc.GetWorktree(ctx, req.GetWid())
	})
}

// PatchWorktree handles PATCH /v1/worktrees/:wid.
func (h *Handler) PatchWorktree(ctx context.Context, c *app.RequestContext) {
	pack.RunJSONPatch(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *wsmodel.WorktreePatchRequest, fields pack.FieldSet) (*wsmodel.WorktreeInfo, error) {
		input, err := buildWorktreePatchInput(req, fields)
		if err != nil {
			return nil, err
		}
		return h.svc.UpdateWorktree(ctx, req.GetWid(), input)
	})
}

func buildWorktreePatchInput(req *wsmodel.WorktreePatchRequest, fields pack.FieldSet) (wssvc.WorktreePatchInput, error) {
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
	pack.RunVoid(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *wsmodel.DeleteWorktreeRequest) error {
		return h.svc.DeleteWorktree(ctx, req.GetWid(), req.GetForce(), req.GetDeleteBranch())
	})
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
	pack.RunOptional(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *wsmodel.WorktreeRevisionRequest, _ pack.FieldSet) (*wsmodel.WorktreeInfo, error) {
		if sleep {
			return h.svc.SleepWorktree(ctx, req.GetWid(), req.ExpectedRevision)
		}
		return h.svc.WakeWorktree(ctx, req.GetWid(), req.ExpectedRevision)
	})
}

// ListWorktreePs handles GET /v1/worktrees/ps.
// Performs a pure-SQLite join across worktrees, projects, active leases,
// active sessions, and in-memory listening ports without touching disk or git.
func (h *Handler) ListWorktreePs(ctx context.Context, c *app.RequestContext) {
	if h.internalWorktrees == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Worktree overview service is not configured."))
		return
	}
	pack.RunJSON(ctx, c, func(ctx context.Context, c *app.RequestContext, req *wsmodel.ListWorktreePsRequest) (*workspacert.WorktreePsResponse, error) {
		wtScope, _, err := callerAgentWorktreeScope(ctx, c, "Authenticated agent run scope is required.")
		if err != nil {
			return nil, err
		}
		return h.internalWorktrees.ListWorktreePs(ctx, workspacert.WorktreePsInput{
			Project: strings.TrimSpace(req.GetProject()),
			All:     req.GetAll(),
			Limit:   intOrDefault(req.Limit, 20),
			Scope:   wtScope,
		})
	})
}

// HandoverWorktree handles POST /v1/worktrees/:wid/handover.
func (h *Handler) HandoverWorktree(ctx context.Context, c *app.RequestContext) {
	pack.RunJSON(ctx, c, func(ctx context.Context, c *app.RequestContext, req *wsmodel.WorktreeHandoverRequest) (*wsmodel.WorktreeHandoverResult, error) {
		policy := "keep_current"
		if req.HarnessPolicy != nil {
			policy = *req.HarnessPolicy
		}
		wtScope, _, err := callerAgentWorktreeScope(ctx, c, "Authenticated agent run worktree scope is unavailable.")
		if err != nil {
			return nil, err
		}
		if wtScope != nil {
			if h.internalWorktrees == nil {
				return nil, errno.AuthForbidden.WithMessage("Authenticated agent run worktree scope is unavailable.")
			}
			return h.internalWorktrees.HandoverWorktree(ctx, *wtScope, workspacert.InternalHandoverWorktreeInput{
				WorktreeID:       req.GetWid(),
				TargetBotID:      req.GetTargetBotId(),
				Instruction:      req.Instruction,
				HarnessPolicy:    policy,
				ExpectedRevision: req.ExpectedRevision,
			})
		}
		return h.svc.HandoverWorktree(ctx, req.GetWid(), req.GetTargetBotId(), req.Instruction, policy, req.ExpectedRevision)
	})
}

// ReleaseWorktree handles POST /v1/worktrees/:wid/release.
func (h *Handler) ReleaseWorktree(ctx context.Context, c *app.RequestContext) {
	if h.internalWorktrees == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Worktree lease service is not configured."))
		return
	}
	pack.RunOptional(ctx, c, func(ctx context.Context, c *app.RequestContext, req *wsmodel.ReleaseWorktreeRequest, _ pack.FieldSet) (*workspacert.InternalReleaseWorktreeResponse, error) {
		wtScope, _, err := callerAgentWorktreeScope(ctx, c, "Authenticated agent run worktree scope is unavailable.")
		if err != nil {
			return nil, err
		}
		if wtScope != nil {
			return h.internalWorktrees.ReleaseWorktree(ctx, *wtScope, workspacert.InternalReleaseWorktreeInput{
				WorktreeID:     req.GetWid(),
				DeleteWorktree: req.GetDeleteWorktree(),
				DeleteBranch:   req.GetDeleteBranch(),
			})
		}
		return h.internalWorktrees.ReleaseWorktreeAdmin(ctx, req.GetWid(), req.GetDeleteWorktree(), req.GetDeleteBranch())
	})
}

// ListWorktreePRs handles GET /v1/worktrees/:wid/prs.
func (h *Handler) ListWorktreePRs(ctx context.Context, c *app.RequestContext) {
	pack.RunJSON(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *wsmodel.ListWorktreePRsRequest) (*wsmodel.PrListResult, error) {
		return h.prs.ListPRs(ctx, req.GetWid(), nonEmptyPtr(req.GetRepoPath()), req.GetRefresh())
	})
}

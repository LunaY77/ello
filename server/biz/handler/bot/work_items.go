package bot

import (
	"context"

	"github.com/cloudwego/hertz/pkg/app"

	botmodel "github.com/LunaY77/ello/server/biz/model/public/bot"
	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// ListWorkItems handles GET /v1/items.
func (h *Handler) ListWorkItems(ctx context.Context, c *app.RequestContext) {
	pack.RunJSON(ctx, c, func(ctx context.Context, c *app.RequestContext, req *botmodel.ListWorkItemsRequest) (*workitem.ListResponse, error) {
		var statusPtr *workitem.Status
		if rawStatus := nonEmptyPtr(req.GetStatus()); rawStatus != nil {
			st := workitem.Status(*rawStatus)
			statusPtr = &st
		}
		opts := workitem.ListOptions{
			Status:       statusPtr,
			OwnerBotID:   nonEmptyPtr(req.GetOwnerBotId()),
			OriginBotID:  nonEmptyPtr(req.GetOriginBotId()),
			ProjectID:    nonEmptyPtr(req.GetProjectId()),
			ParentItemID: nonEmptyPtr(req.GetParentItemId()),
			SessionID:    nonEmptyPtr(req.GetSessionId()),
			RootOnly:     req.GetRootOnly(),
			Query:        req.GetQ(),
			Cursor:       req.GetCursor(),
			Limit:        intOrDefault(req.Limit, workitem.DefaultItemsPageLimit),
		}
		scope, _, err := callerAgentScope(ctx, c)
		if err != nil {
			return nil, err
		}
		if scope != nil {
			return h.items.InternalListItems(ctx, *scope, opts)
		}
		return h.items.ListItems(ctx, opts)
	})
}

// CreateWorkItem handles POST /v1/items (HTTP 201 Created).
func (h *Handler) CreateWorkItem(ctx context.Context, c *app.RequestContext) {
	pack.RunCreated(ctx, c, func(ctx context.Context, c *app.RequestContext, req *botmodel.CreateWorkItemRequest) (*workitem.View, error) {
		in := workitem.CreateInput{
			OwnerBotID:       trimmed(req.GetOwnerBotId()),
			OriginBotID:      req.OriginBotId,
			ParentItemID:     req.ParentItemId,
			ProjectID:        req.ProjectId,
			WorktreeID:       req.WorktreeId,
			SessionID:        req.SessionId,
			SwarmTaskID:      req.SwarmTaskId,
			Title:            req.GetTitle(),
			Description:      req.GetDescription(),
			DoneMeans:        req.GetDoneMeans(),
			Status:           workitem.Status(req.GetStatus()),
			WaitingNote:      req.WaitingNote,
			Priority:         workitem.Priority(req.GetPriority()),
			DependsOnItemIDs: req.GetDependsOnItemIds(),
		}
		scope, _, err := callerAgentScope(ctx, c)
		if err != nil {
			return nil, err
		}
		if scope != nil {
			ownerID := scope.BotID
			if rawOwner := firstNonEmptyString(req.Owner, nonEmptyPtr(req.GetOwnerBotId())); rawOwner != nil {
				resolved, rErr := h.items.ResolveOwnerBotID(ctx, *rawOwner)
				if rErr != nil {
					return nil, rErr
				}
				ownerID = resolved
			}
			originID := scope.BotID
			in.OwnerBotID = ownerID
			in.OriginBotID = &originID
			if in.SessionID == nil && scope.SessionID != "" {
				s := scope.SessionID
				in.SessionID = &s
			}
			return h.items.InternalCreateItem(ctx, *scope, in)
		}
		if in.OwnerBotID == "" {
			in.OwnerBotID = trimmed(req.GetOwner())
		}
		return h.items.CreateItem(ctx, in)
	})
}

// GetWorkItem handles GET /v1/items/:item_id.
func (h *Handler) GetWorkItem(ctx context.Context, c *app.RequestContext) {
	pack.RunJSON(ctx, c, func(ctx context.Context, c *app.RequestContext, req *botmodel.GetWorkItemRequest) (*workitem.DetailView, error) {
		scope, _, err := callerAgentScope(ctx, c)
		if err != nil {
			return nil, err
		}
		if scope != nil {
			return h.items.InternalGetItem(ctx, *scope, req.GetItemId())
		}
		return h.items.GetItem(ctx, req.GetItemId())
	})
}

// UpdateWorkItem handles PATCH /v1/items/:item_id.
func (h *Handler) UpdateWorkItem(ctx context.Context, c *app.RequestContext) {
	pack.RunJSONPatch(ctx, c, func(ctx context.Context, c *app.RequestContext, req *botmodel.UpdateWorkItemRequest, fields pack.FieldSet) (*workitem.View, error) {
		in := h.buildWorkItemUpdateInput(req, fields)
		scope, _, err := callerAgentScope(ctx, c)
		if err != nil {
			return nil, err
		}
		if scope != nil {
			if err := h.applyAgentWorkItemUpdateBounds(ctx, req, fields, &in); err != nil {
				return nil, err
			}
			return h.items.InternalUpdateItem(ctx, *scope, req.GetItemId(), in)
		}
		in.OwnerBotID = req.OwnerBotId
		if in.OwnerBotID == nil {
			in.OwnerBotID = req.Owner
		}
		in.Force = boolOrDefault(req.Force, false)
		in.ForceReason = req.ForceReason
		in.AllowReopen = true
		return h.items.UpdateItem(ctx, req.GetItemId(), in)
	})
}

func (h *Handler) buildWorkItemUpdateInput(req *botmodel.UpdateWorkItemRequest, fields pack.FieldSet) workitem.UpdateInput {
	var statusPtr *workitem.Status
	if req.Status != nil {
		st := workitem.Status(*req.Status)
		statusPtr = &st
	}
	var prioPtr *workitem.Priority
	if req.Priority != nil {
		pr := workitem.Priority(*req.Priority)
		prioPtr = &pr
	}
	return workitem.UpdateInput{
		ExpectedRevision: req.GetExpectedRevision(),
		Title:            req.Title,
		Description:      req.Description,
		DoneMeans:        req.DoneMeans,
		Status:           statusPtr,
		SetWaitingNote:   fields.Has("waiting_note"),
		WaitingNote:      req.WaitingNote,
		Priority:         prioPtr,
		SetParentItemID:  fields.Has("parent_item_id"),
		ParentItemID:     req.ParentItemId,
		SetProjectID:     fields.Has("project_id"),
		ProjectID:        req.ProjectId,
		SetWorktreeID:    fields.Has("worktree_id"),
		WorktreeID:       req.WorktreeId,
		SetSessionID:     fields.Has("session_id"),
		SessionID:        req.SessionId,
		SetSwarmTaskID:   fields.Has("swarm_task_id"),
		SwarmTaskID:      req.SwarmTaskId,
		Waiters:          h.waiters,
	}
}

func (h *Handler) applyAgentWorkItemUpdateBounds(
	ctx context.Context,
	req *botmodel.UpdateWorkItemRequest,
	fields pack.FieldSet,
	in *workitem.UpdateInput,
) error {
	if boolOrDefault(req.Force, false) {
		return errno.AuthForbidden.WithMessage("force override is restricted to human operators.")
	}
	if fields.Has("title") && (fields.IsNull("title") || trimmed(req.GetTitle()) == "") {
		return errno.ValidationError.WithMessage("Work item title must not be empty.")
	}
	in.AutoRevision = !fields.Has("expected_revision")
	if !in.AutoRevision && in.ExpectedRevision < 1 {
		return errno.ValidationError.WithMessage("expected_revision must be >= 1 when provided.")
	}
	if rawOwner := firstNonEmptyString(req.Owner, req.OwnerBotId); rawOwner != nil {
		resolved, err := h.items.ResolveOwnerBotID(ctx, *rawOwner)
		if err != nil {
			return err
		}
		in.OwnerBotID = &resolved
	}
	return nil
}

// DeleteWorkItem handles DELETE /v1/items/:item_id (HTTP 204).
func (h *Handler) DeleteWorkItem(ctx context.Context, c *app.RequestContext) {
	pack.RunVoid(ctx, c, func(ctx context.Context, c *app.RequestContext, req *botmodel.DeleteWorkItemRequest) error {
		scope, _, err := callerAgentScope(ctx, c)
		if err != nil {
			return err
		}
		if scope != nil {
			return h.items.InternalDeleteItem(ctx, *scope, req.GetItemId())
		}
		return h.items.DeleteItem(ctx, req.GetItemId(), req.GetForce())
	})
}

// ListWorkItemComments handles GET /v1/items/:item_id/comments.
func (h *Handler) ListWorkItemComments(ctx context.Context, c *app.RequestContext) {
	pack.RunJSON(ctx, c, func(ctx context.Context, c *app.RequestContext, req *botmodel.ListWorkItemCommentsRequest) (*workitem.CommentListResponse, error) {
		if _, _, err := h.requireItemReadScope(ctx, c, req.GetItemId()); err != nil {
			return nil, err
		}
		return h.items.ListComments(ctx, req.GetItemId(), req.GetCursor(), intOrDefault(req.Limit, workitem.DefaultItemsPageLimit))
	})
}

// AddWorkItemComment handles POST /v1/items/:item_id/comments (HTTP 201 Created).
func (h *Handler) AddWorkItemComment(ctx context.Context, c *app.RequestContext) {
	pack.RunCreated(ctx, c, func(ctx context.Context, c *app.RequestContext, req *botmodel.AddWorkItemCommentRequest) (*workitem.CommentView, error) {
		var progress *workitem.ProgressPayload
		if req.Progress != nil {
			pct := int(req.Progress.GetPercent())
			progress = &workitem.ProgressPayload{Percent: &pct, Note: req.Progress.GetNote()}
		}
		in := workitem.CreateCommentInput{
			Kind:        workitem.CommentKind(trimmed(req.GetKind())),
			Body:        req.GetBody(),
			Attachments: req.GetAttachments(),
			Progress:    progress,
		}
		scope, _, err := callerAgentScope(ctx, c)
		if err != nil {
			return nil, err
		}
		if scope != nil {
			return h.items.InternalAddCommentWithOptions(ctx, *scope, req.GetItemId(), in)
		}
		in.AuthorKind = workitem.CommentAuthorKind(req.GetAuthorKind())
		in.AuthorBotID = req.AuthorBotId
		in.ReplyToAskID = req.ReplyToAskId
		in.SelectedOptionID = req.SelectedOptionId
		in.Plain = boolOrDefault(req.Plain, false)
		in.DecidedVia = "app"
		in.Waiters = h.waiters
		return h.items.AddComment(ctx, req.GetItemId(), in)
	})
}

func firstNonEmptyString(a, b *string) *string {
	if a != nil && trimmed(*a) != "" {
		return a
	}
	if b != nil && trimmed(*b) != "" {
		return b
	}
	return nil
}

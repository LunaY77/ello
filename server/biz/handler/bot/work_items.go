package bot

import (
	"context"
	"strings"
	"unicode/utf8"

	"github.com/cloudwego/hertz/pkg/app"

	botmodel "github.com/LunaY77/ello/server/biz/model/public/bot"
	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// ListWorkItems handles GET /v1/items.
func (h *Handler) ListWorkItems(ctx context.Context, c *app.RequestContext) {
	var req botmodel.ListWorkItemsRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	limit, err := boundedInt("limit", req.Limit, workitem.DefaultItemsPageLimit, 1, workitem.MaxItemsPageLimit)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if utf8.RuneCountInString(req.GetQ()) > 256 {
		pack.Error(c, errno.ValidationError.WithMessage("q must be <= 256 characters."))
		return
	}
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
		Limit:        limit,
	}
	if scope, isAgent := resolveAgentRunScope(ctx, c); isAgent {
		if scope == nil {
			pack.Error(c, errno.Forbidden.WithMessage("Authenticated agent run scope is required."))
			return
		}
		resp, lErr := h.items.InternalListItems(ctx, *scope, opts)
		if lErr != nil {
			pack.Error(c, lErr)
			return
		}
		pack.OK(c, resp)
		return
	}
	resp, err := h.items.ListItems(ctx, opts)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// CreateWorkItem handles POST /v1/items (HTTP 201 Created).
func (h *Handler) CreateWorkItem(ctx context.Context, c *app.RequestContext) {
	var req botmodel.CreateWorkItemRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if scope, isAgent := resolveAgentRunScope(ctx, c); isAgent {
		if scope == nil {
			pack.Error(c, errno.Forbidden.WithMessage("Authenticated agent run scope is required."))
			return
		}
		ownerID := scope.BotID
		if rawOwner := firstNonEmptyString(req.Owner, nonEmptyPtr(req.GetOwnerBotId())); rawOwner != nil {
			resolved, rErr := h.items.ResolveOwnerBotID(ctx, *rawOwner)
			if rErr != nil {
				pack.Error(c, rErr)
				return
			}
			ownerID = resolved
		}
		originID := scope.BotID
		sessionID := req.SessionId
		if sessionID == nil && scope.SessionID != "" {
			s := scope.SessionID
			sessionID = &s
		}
		resp, cErr := h.items.InternalCreateItem(ctx, *scope, workitem.CreateInput{
			OwnerBotID:       ownerID,
			OriginBotID:      &originID,
			ParentItemID:     req.ParentItemId,
			ProjectID:        req.ProjectId,
			WorktreeID:       req.WorktreeId,
			SessionID:        sessionID,
			SwarmTaskID:      req.SwarmTaskId,
			Title:            req.GetTitle(),
			Description:      req.GetDescription(),
			DoneMeans:        req.GetDoneMeans(),
			Status:           workitem.Status(req.GetStatus()),
			WaitingNote:      req.WaitingNote,
			Priority:         workitem.Priority(req.GetPriority()),
			DependsOnItemIDs: req.GetDependsOnItemIds(),
		})
		if cErr != nil {
			pack.Error(c, cErr)
			return
		}
		pack.Created(c, resp)
		return
	}

	ownerBotID := strings.TrimSpace(req.GetOwnerBotId())
	if ownerBotID == "" && req.Owner != nil {
		ownerBotID = strings.TrimSpace(*req.Owner)
	}
	resp, err := h.items.CreateItem(ctx, workitem.CreateInput{
		OwnerBotID:       ownerBotID,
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
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.Created(c, resp)
}

// GetWorkItem handles GET /v1/items/:item_id.
func (h *Handler) GetWorkItem(ctx context.Context, c *app.RequestContext) {
	var req botmodel.GetWorkItemRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if scope, isAgent := resolveAgentRunScope(ctx, c); isAgent {
		if scope == nil {
			pack.Error(c, errno.Forbidden.WithMessage("Authenticated agent run scope is required."))
			return
		}
		resp, gErr := h.items.InternalGetItem(ctx, *scope, req.GetItemId())
		if gErr != nil {
			pack.Error(c, gErr)
			return
		}
		pack.OK(c, resp)
		return
	}
	resp, err := h.items.GetItem(ctx, req.GetItemId())
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// UpdateWorkItem handles PATCH /v1/items/:item_id.
func (h *Handler) UpdateWorkItem(ctx context.Context, c *app.RequestContext) {
	var req botmodel.UpdateWorkItemRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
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
	if scope, isAgent := resolveAgentRunScope(ctx, c); isAgent {
		if scope == nil {
			pack.Error(c, errno.Forbidden.WithMessage("Authenticated agent run scope is required."))
			return
		}
		if boolOrDefault(req.Force, false) {
			pack.Error(c, errno.Forbidden.WithMessage("force override is restricted to human operators."))
			return
		}
		if fields.Has("title") && (fields.IsNull("title") || req.Title == nil || strings.TrimSpace(*req.Title) == "") {
			pack.Error(c, errno.ValidationError.WithMessage("Work item title must not be empty."))
			return
		}
		autoRevision := !fields.Has("expected_revision")
		expectedRev := req.GetExpectedRevision()
		if !autoRevision && expectedRev < 1 {
			pack.Error(c, errno.ValidationError.WithMessage("expected_revision must be >= 1 when provided."))
			return
		}
		var ownerBotID *string
		if rawOwner := firstNonEmptyString(req.Owner, req.OwnerBotId); rawOwner != nil {
			resolved, rErr := h.items.ResolveOwnerBotID(ctx, *rawOwner)
			if rErr != nil {
				pack.Error(c, rErr)
				return
			}
			ownerBotID = &resolved
		}
		resp, uErr := h.items.InternalUpdateItem(ctx, *scope, req.GetItemId(), workitem.UpdateInput{
			ExpectedRevision: expectedRev,
			AutoRevision:     autoRevision,
			Title:            req.Title,
			Description:      req.Description,
			DoneMeans:        req.DoneMeans,
			Status:           statusPtr,
			SetWaitingNote:   fields.Has("waiting_note"),
			WaitingNote:      req.WaitingNote,
			Priority:         prioPtr,
			OwnerBotID:       ownerBotID,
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
		})
		if uErr != nil {
			pack.Error(c, uErr)
			return
		}
		pack.OK(c, resp)
		return
	}

	ownerBotID := req.OwnerBotId
	if ownerBotID == nil && req.Owner != nil {
		ownerBotID = req.Owner
	}
	resp, err := h.items.UpdateItem(ctx, req.GetItemId(), workitem.UpdateInput{
		ExpectedRevision: req.GetExpectedRevision(),
		Title:            req.Title,
		Description:      req.Description,
		DoneMeans:        req.DoneMeans,
		Status:           statusPtr,
		SetWaitingNote:   fields.Has("waiting_note"),
		WaitingNote:      req.WaitingNote,
		Priority:         prioPtr,
		OwnerBotID:       ownerBotID,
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
		Force:            boolOrDefault(req.Force, false),
		ForceReason:      req.ForceReason,
		AllowReopen:      true,
		Waiters:          h.waiters,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// DeleteWorkItem handles DELETE /v1/items/:item_id (HTTP 204).
func (h *Handler) DeleteWorkItem(ctx context.Context, c *app.RequestContext) {
	var req botmodel.DeleteWorkItemRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if scope, isAgent := resolveAgentRunScope(ctx, c); isAgent {
		if scope == nil {
			pack.Error(c, errno.Forbidden.WithMessage("Authenticated agent run scope is required."))
			return
		}
		if err := h.items.InternalDeleteItem(ctx, *scope, req.GetItemId()); err != nil {
			pack.Error(c, err)
			return
		}
		pack.NoContent(c)
		return
	}
	if err := h.items.DeleteItem(ctx, req.GetItemId(), req.GetForce()); err != nil {
		pack.Error(c, err)
		return
	}
	pack.NoContent(c)
}

// ListWorkItemComments handles GET /v1/items/:item_id/comments.
func (h *Handler) ListWorkItemComments(ctx context.Context, c *app.RequestContext) {
	var req botmodel.ListWorkItemCommentsRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if scope, isAgent := resolveAgentRunScope(ctx, c); isAgent {
		if scope == nil {
			pack.Error(c, errno.Forbidden.WithMessage("Authenticated agent run scope is required."))
			return
		}
		if err := h.items.InternalCheckReadScope(ctx, *scope, req.GetItemId()); err != nil {
			pack.Error(c, err)
			return
		}
	}
	limit, err := boundedInt("limit", req.Limit, workitem.DefaultItemsPageLimit, 1, workitem.MaxItemsPageLimit)
	if err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.items.ListComments(ctx, req.GetItemId(), req.GetCursor(), limit)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// AddWorkItemComment handles POST /v1/items/:item_id/comments (HTTP 201 Created).
func (h *Handler) AddWorkItemComment(ctx context.Context, c *app.RequestContext) {
	var req botmodel.AddWorkItemCommentRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	kind := workitem.CommentKind(strings.TrimSpace(req.GetKind()))
	var progress *workitem.ProgressPayload
	if req.Progress != nil {
		pct := int(req.Progress.GetPercent())
		progress = &workitem.ProgressPayload{
			Percent: &pct,
			Note:    req.Progress.GetNote(),
		}
	}
	if scope, isAgent := resolveAgentRunScope(ctx, c); isAgent {
		if scope == nil {
			pack.Error(c, errno.Forbidden.WithMessage("Authenticated agent run scope is required."))
			return
		}
		resp, aErr := h.items.InternalAddCommentWithOptions(ctx, *scope, req.GetItemId(), workitem.CreateCommentInput{
			Kind:        kind,
			Body:        req.GetBody(),
			Attachments: req.GetAttachments(),
			Progress:    progress,
		})
		if aErr != nil {
			pack.Error(c, aErr)
			return
		}
		pack.Created(c, resp)
		return
	}
	resp, err := h.items.AddComment(ctx, req.GetItemId(), workitem.CreateCommentInput{
		AuthorKind:       workitem.CommentAuthorKind(req.GetAuthorKind()),
		AuthorBotID:      req.AuthorBotId,
		Kind:             kind,
		Body:             req.GetBody(),
		Attachments:      req.GetAttachments(),
		Progress:         progress,
		ReplyToAskID:     req.ReplyToAskId,
		SelectedOptionID: req.SelectedOptionId,
		Plain:            boolOrDefault(req.Plain, false),
		DecidedVia:       "app",
		Waiters:          h.waiters,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.Created(c, resp)
}

func firstNonEmptyString(a, b *string) *string {
	if a != nil && strings.TrimSpace(*a) != "" {
		return a
	}
	if b != nil && strings.TrimSpace(*b) != "" {
		return b
	}
	return nil
}

package bot

import (
	"context"
	"strings"
	"unicode/utf8"

	"github.com/cloudwego/hertz/pkg/app"

	botmodel "github.com/LunaY77/ello/server/biz/model/public/bot"
	"github.com/LunaY77/ello/server/biz/pack"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// ListWorkItems handles GET /v1/items.
func (h *Handler) ListWorkItems(ctx context.Context, c *app.RequestContext) {
	var req botmodel.ListWorkItemsRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	limit, err := boundedInt("limit", req.Limit, botsvc.DefaultItemsPageLimit, 1, botsvc.MaxItemsPageLimit)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if utf8.RuneCountInString(req.GetQ()) > 256 {
		pack.Error(c, errno.ValidationError.WithMessage("q must be <= 256 characters."))
		return
	}
	var statusPtr *botsvc.WorkItemStatus
	if rawStatus := nonEmptyPtr(req.GetStatus()); rawStatus != nil {
		st := botsvc.WorkItemStatus(*rawStatus)
		statusPtr = &st
	}
	resp, err := h.items.ListItems(ctx, botsvc.ListWorkItemsOptions{
		Status:       statusPtr,
		OwnerBotID:   nonEmptyPtr(req.GetOwnerBotId()),
		OriginBotID:  nonEmptyPtr(req.GetOriginBotId()),
		ProjectID:    nonEmptyPtr(req.GetProjectId()),
		ParentItemID: nonEmptyPtr(req.GetParentItemId()),
		RootOnly:     req.GetRootOnly(),
		Query:        req.GetQ(),
		Cursor:       req.GetCursor(),
		Limit:        limit,
	})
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
	resp, err := h.items.CreateItem(ctx, botsvc.CreateWorkItemInput{
		OwnerBotID:       req.GetOwnerBotId(),
		OriginBotID:      req.OriginBotId,
		ParentItemID:     req.ParentItemId,
		ProjectID:        req.ProjectId,
		WorktreeID:       req.WorktreeId,
		SessionID:        req.SessionId,
		SwarmTaskID:      req.SwarmTaskId,
		Title:            req.GetTitle(),
		Description:      req.GetDescription(),
		DoneMeans:        req.GetDoneMeans(),
		Status:           botsvc.WorkItemStatus(req.GetStatus()),
		WaitingNote:      req.WaitingNote,
		Priority:         botsvc.WorkItemPriority(req.GetPriority()),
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
	var statusPtr *botsvc.WorkItemStatus
	if req.Status != nil {
		st := botsvc.WorkItemStatus(*req.Status)
		statusPtr = &st
	}
	var prioPtr *botsvc.WorkItemPriority
	if req.Priority != nil {
		pr := botsvc.WorkItemPriority(*req.Priority)
		prioPtr = &pr
	}
	resp, err := h.items.UpdateItem(ctx, req.GetItemId(), botsvc.UpdateWorkItemInput{
		ExpectedRevision: req.GetExpectedRevision(),
		Title:            req.Title,
		Description:      req.Description,
		DoneMeans:        req.DoneMeans,
		Status:           statusPtr,
		SetWaitingNote:   fields.Has("waiting_note"),
		WaitingNote:      req.WaitingNote,
		Priority:         prioPtr,
		OwnerBotID:       req.OwnerBotId,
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
	limit, err := boundedInt("limit", req.Limit, botsvc.DefaultItemsPageLimit, 1, botsvc.MaxItemsPageLimit)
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
	resp, err := h.items.AddComment(ctx, req.GetItemId(), botsvc.CreateWorkItemCommentInput{
		AuthorKind:  botsvc.WorkItemCommentAuthorKind(req.GetAuthorKind()),
		AuthorBotID: req.AuthorBotId,
		Body:        req.GetBody(),
		Attachments: req.GetAttachments(),
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.Created(c, resp)
}

// AddWorkItemDependency handles POST /v1/items/:item_id/dependencies (HTTP 201 Created).
func (h *Handler) AddWorkItemDependency(ctx context.Context, c *app.RequestContext) {
	var req botmodel.AddWorkItemDependencyRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if strings.TrimSpace(req.GetDependsOnItemId()) == "" {
		pack.Error(c, errno.ValidationError.WithMessage("depends_on_item_id is required."))
		return
	}
	resp, err := h.items.AddDependency(ctx, req.GetItemId(), req.GetDependsOnItemId())
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.Created(c, resp)
}

// RemoveWorkItemDependency handles DELETE /v1/items/:item_id/dependencies/:depends_on_item_id (HTTP 204).
func (h *Handler) RemoveWorkItemDependency(ctx context.Context, c *app.RequestContext) {
	var req botmodel.RemoveWorkItemDependencyRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if err := h.items.RemoveDependency(ctx, req.GetItemId(), req.GetDependsOnItemId()); err != nil {
		pack.Error(c, err)
		return
	}
	pack.NoContent(c)
}

// AddWorkItemLink handles POST /v1/items/:item_id/links (HTTP 201 Created).
func (h *Handler) AddWorkItemLink(ctx context.Context, c *app.RequestContext) {
	var req botmodel.AddWorkItemLinkRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.items.AddLink(ctx, req.GetItemId(), botsvc.CreateWorkItemLinkInput{
		LinkKind:    botsvc.WorkItemLinkKind(req.GetLinkKind()),
		TargetRef:   req.GetTargetRef(),
		InboxItemID: req.InboxItemId,
		Label:       req.GetLabel(),
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.Created(c, resp)
}

// DeleteWorkItemLink handles DELETE /v1/items/:item_id/links/:link_id (HTTP 204).
func (h *Handler) DeleteWorkItemLink(ctx context.Context, c *app.RequestContext) {
	var req botmodel.DeleteWorkItemLinkRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if err := h.items.DeleteLink(ctx, req.GetItemId(), req.GetLinkId()); err != nil {
		pack.Error(c, err)
		return
	}
	pack.NoContent(c)
}

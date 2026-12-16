package agentbridge

import (
	"context"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/cloudwego/hertz/pkg/app"

	bridgemodel "github.com/LunaY77/ello/server/biz/model/agentbridge"
	"github.com/LunaY77/ello/server/biz/pack"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// InternalListWorkItems handles GET /internal/v1/items.
func (h *Handler) InternalListWorkItems(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	if h == nil || h.items == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "WORK_ITEMS_UNAVAILABLE", "WorkItemService is not configured on internal bridge.", true, nil)
		return
	}
	var req bridgemodel.InternalListWorkItemsRequest
	if err := pack.Bind(c, &req); err != nil {
		WriteDomainError(c, err)
		return
	}
	limit, err := boundedInt("limit", req.Limit, botsvc.DefaultItemsPageLimit, 1, botsvc.MaxItemsPageLimit)
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	if utf8.RuneCountInString(req.GetQ()) > 256 {
		WriteDomainError(c, errno.ValidationError.WithMessage("q must be <= 256 characters."))
		return
	}
	var statusPtr *botsvc.WorkItemStatus
	if s := nonEmptyPtr(req.GetStatus()); s != nil {
		st := botsvc.WorkItemStatus(*s)
		statusPtr = &st
	}
	resp, err := h.items.InternalListItems(ctx, *scope, botsvc.ListWorkItemsOptions{
		Status:       statusPtr,
		ParentItemID: nonEmptyPtr(req.GetParentItemId()),
		RootOnly:     req.GetRootOnly(),
		Query:        req.GetQ(),
		Cursor:       req.GetCursor(),
		Limit:        limit,
	})
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	pack.OK(c, resp)
}

// InternalCreateWorkItem handles POST /internal/v1/items (HTTP 201 Created).
func (h *Handler) InternalCreateWorkItem(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	if h == nil || h.items == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "WORK_ITEMS_UNAVAILABLE", "WorkItemService is not configured on internal bridge.", true, nil)
		return
	}
	var req bridgemodel.InternalCreateWorkItemRequest
	if err := pack.Bind(c, &req); err != nil {
		WriteDomainError(c, err)
		return
	}
	ownerID := scope.BotID
	if rawOwner := firstNonEmptyStrPtr(req.Owner, req.OwnerBotId); rawOwner != nil {
		resolved, err := h.items.ResolveOwnerBotID(ctx, *rawOwner)
		if err != nil {
			WriteDomainError(c, err)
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
	resp, err := h.items.InternalCreateItem(ctx, *scope, botsvc.CreateWorkItemInput{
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
		Status:           botsvc.WorkItemStatus(req.GetStatus()),
		WaitingNote:      req.WaitingNote,
		Priority:         botsvc.WorkItemPriority(req.GetPriority()),
		DependsOnItemIDs: req.GetDependsOnItemIds(),
	})
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	pack.Created(c, resp)
}

// InternalGetWorkItem handles GET /internal/v1/items/:item_id.
func (h *Handler) InternalGetWorkItem(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	if h == nil || h.items == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "WORK_ITEMS_UNAVAILABLE", "WorkItemService is not configured on internal bridge.", true, nil)
		return
	}
	var req bridgemodel.InternalGetWorkItemRequest
	if err := pack.Bind(c, &req); err != nil {
		WriteDomainError(c, err)
		return
	}
	resp, err := h.items.InternalGetItem(ctx, *scope, req.GetItemId())
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	pack.OK(c, resp)
}

// InternalUpdateWorkItem handles PATCH /internal/v1/items/:item_id.
func (h *Handler) InternalUpdateWorkItem(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	if h == nil || h.items == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "WORK_ITEMS_UNAVAILABLE", "WorkItemService is not configured on internal bridge.", true, nil)
		return
	}
	var req bridgemodel.InternalUpdateWorkItemRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	var ownerBotID *string
	if rawOwner := firstNonEmptyStrPtr(req.Owner, req.OwnerBotId); rawOwner != nil {
		resolved, rErr := h.items.ResolveOwnerBotID(ctx, *rawOwner)
		if rErr != nil {
			WriteDomainError(c, rErr)
			return
		}
		ownerBotID = &resolved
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
	resp, err := h.items.InternalUpdateItem(ctx, *scope, req.GetItemId(), botsvc.UpdateWorkItemInput{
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
	})
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	pack.OK(c, resp)
}

// InternalAddWorkItemComment handles POST /internal/v1/items/:item_id/comments (HTTP 201 Created).
func (h *Handler) InternalAddWorkItemComment(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	if h == nil || h.items == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "WORK_ITEMS_UNAVAILABLE", "WorkItemService is not configured on internal bridge.", true, nil)
		return
	}
	var req bridgemodel.InternalAddWorkItemCommentRequest
	if err := pack.Bind(c, &req); err != nil {
		WriteDomainError(c, err)
		return
	}
	resp, err := h.items.InternalAddComment(ctx, *scope, req.GetItemId(), req.GetBody(), req.GetAttachments())
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	pack.Created(c, resp)
}

// InternalAddWorkItemLink handles POST /internal/v1/items/:item_id/links (HTTP 201 Created).
func (h *Handler) InternalAddWorkItemLink(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	if h == nil || h.items == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "WORK_ITEMS_UNAVAILABLE", "WorkItemService is not configured on internal bridge.", true, nil)
		return
	}
	var req bridgemodel.InternalAddWorkItemLinkRequest
	if err := pack.Bind(c, &req); err != nil {
		WriteDomainError(c, err)
		return
	}
	resp, err := h.items.InternalAddLink(ctx, *scope, req.GetItemId(), botsvc.CreateWorkItemLinkInput{
		LinkKind:    botsvc.WorkItemLinkKind(req.GetLinkKind()),
		TargetRef:   req.GetTargetRef(),
		InboxItemID: req.InboxItemId,
		Label:       req.GetLabel(),
	})
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	pack.Created(c, resp)
}

func firstNonEmptyStrPtr(a, b *string) *string {
	if a != nil && strings.TrimSpace(*a) != "" {
		return a
	}
	if b != nil && strings.TrimSpace(*b) != "" {
		return b
	}
	return nil
}

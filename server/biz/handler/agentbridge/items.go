package agentbridge

import (
	"context"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/consts"

	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type internalCreateWorkItemBody struct {
	Owner            *string  `json:"owner"`
	OwnerBotID       *string  `json:"owner_bot_id"`
	ParentItemID     *string  `json:"parent_item_id"`
	ProjectID        *string  `json:"project_id"`
	WorktreeID       *string  `json:"worktree_id"`
	SessionID        *string  `json:"session_id"`
	SwarmTaskID      *string  `json:"swarm_task_id"`
	Title            string   `json:"title"`
	Description      string   `json:"description"`
	DoneMeans        string   `json:"done_means"`
	Status           string   `json:"status"`
	WaitingNote      *string  `json:"waiting_note"`
	Priority         string   `json:"priority"`
	DependsOnItemIDs []string `json:"depends_on_item_ids"`
}

type internalUpdateWorkItemBody struct {
	ExpectedRevision int64   `json:"expected_revision"`
	Title            *string `json:"title"`
	Description      *string `json:"description"`
	DoneMeans        *string `json:"done_means"`
	Status           *string `json:"status"`
	WaitingNote      *string `json:"waiting_note"`
	Priority         *string `json:"priority"`
	Owner            *string `json:"owner"`
	OwnerBotID       *string `json:"owner_bot_id"`
	ParentItemID     *string `json:"parent_item_id"`
	ProjectID        *string `json:"project_id"`
	WorktreeID       *string `json:"worktree_id"`
	SessionID        *string `json:"session_id"`
	SwarmTaskID      *string `json:"swarm_task_id"`
}

// InternalListWorkItems handles GET /internal/v1/items (INTERNAL-008).
func (h *Handler) InternalListWorkItems(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	if h == nil || h.items == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "WORK_ITEMS_UNAVAILABLE", "WorkItemService is not configured on internal bridge.", true, nil)
		return
	}
	rootOnly, err := parseBoolQuery(c, "root_only", false)
	if err != nil {
		writeDomainError(c, err)
		return
	}
	limit, err := parseIntQuery(c, "limit", botsvc.DefaultItemsPageLimit, 1, botsvc.MaxItemsPageLimit)
	if err != nil {
		writeDomainError(c, err)
		return
	}
	q := string(c.QueryArgs().Peek("q"))
	if utf8.RuneCountInString(q) > 256 {
		writeDomainError(c, errno.ValidationError.WithMessage("q must be <= 256 characters."))
		return
	}
	var statusPtr *botsvc.WorkItemStatus
	if s := optionalQueryString(c, "status"); s != nil {
		st := botsvc.WorkItemStatus(*s)
		statusPtr = &st
	}
	resp, err := h.items.InternalListItems(ctx, *scope, botsvc.ListWorkItemsOptions{
		Status:       statusPtr,
		ParentItemID: optionalQueryString(c, "parent_item_id"),
		RootOnly:     rootOnly,
		Query:        q,
		Cursor:       string(c.QueryArgs().Peek("cursor")),
		Limit:        limit,
	})
	if err != nil {
		writeDomainError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// InternalCreateWorkItem handles POST /internal/v1/items (INTERNAL-009, HTTP 201 Created).
func (h *Handler) InternalCreateWorkItem(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	if h == nil || h.items == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "WORK_ITEMS_UNAVAILABLE", "WorkItemService is not configured on internal bridge.", true, nil)
		return
	}
	var body internalCreateWorkItemBody
	if _, err := decodeStrictJSON(c.Request.Body(), &body); err != nil {
		writeDomainError(c, err)
		return
	}
	ownerID := scope.BotID
	rawOwner := firstNonEmptyStrPtr(body.Owner, body.OwnerBotID)
	if rawOwner != nil {
		resolved, err := h.items.ResolveOwnerBotID(ctx, *rawOwner)
		if err != nil {
			writeDomainError(c, err)
			return
		}
		ownerID = resolved
	}
	originID := scope.BotID
	sessionID := body.SessionID
	if sessionID == nil && scope.SessionID != "" {
		s := scope.SessionID
		sessionID = &s
	}
	resp, err := h.items.InternalCreateItem(ctx, *scope, botsvc.CreateWorkItemInput{
		OwnerBotID:       ownerID,
		OriginBotID:      &originID,
		ParentItemID:     body.ParentItemID,
		ProjectID:        body.ProjectID,
		WorktreeID:       body.WorktreeID,
		SessionID:        sessionID,
		SwarmTaskID:      body.SwarmTaskID,
		Title:            body.Title,
		Description:      body.Description,
		DoneMeans:        body.DoneMeans,
		Status:           botsvc.WorkItemStatus(body.Status),
		WaitingNote:      body.WaitingNote,
		Priority:         botsvc.WorkItemPriority(body.Priority),
		DependsOnItemIDs: body.DependsOnItemIDs,
	})
	if err != nil {
		writeDomainError(c, err)
		return
	}
	writeJSON(c, http.StatusCreated, resp)
}

// InternalGetWorkItem handles GET /internal/v1/items/:item_id (INTERNAL-010).
func (h *Handler) InternalGetWorkItem(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	if h == nil || h.items == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "WORK_ITEMS_UNAVAILABLE", "WorkItemService is not configured on internal bridge.", true, nil)
		return
	}
	resp, err := h.items.InternalGetItem(ctx, *scope, c.Param("item_id"))
	if err != nil {
		writeDomainError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// InternalUpdateWorkItem handles PATCH /internal/v1/items/:item_id (INTERNAL-011).
func (h *Handler) InternalUpdateWorkItem(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	if h == nil || h.items == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "WORK_ITEMS_UNAVAILABLE", "WorkItemService is not configured on internal bridge.", true, nil)
		return
	}
	var body internalUpdateWorkItemBody
	raw, err := decodeStrictJSON(c.Request.Body(), &body)
	if err != nil {
		writeDomainError(c, err)
		return
	}
	var ownerBotID *string
	if rawOwner := firstNonEmptyStrPtr(body.Owner, body.OwnerBotID); rawOwner != nil {
		resolved, rErr := h.items.ResolveOwnerBotID(ctx, *rawOwner)
		if rErr != nil {
			writeDomainError(c, rErr)
			return
		}
		ownerBotID = &resolved
	}
	var statusPtr *botsvc.WorkItemStatus
	if body.Status != nil {
		st := botsvc.WorkItemStatus(*body.Status)
		statusPtr = &st
	}
	var prioPtr *botsvc.WorkItemPriority
	if body.Priority != nil {
		pr := botsvc.WorkItemPriority(*body.Priority)
		prioPtr = &pr
	}
	resp, err := h.items.InternalUpdateItem(ctx, *scope, c.Param("item_id"), botsvc.UpdateWorkItemInput{
		ExpectedRevision: body.ExpectedRevision,
		Title:            body.Title,
		Description:      body.Description,
		DoneMeans:        body.DoneMeans,
		Status:           statusPtr,
		SetWaitingNote:   hasRawField(raw, "waiting_note"),
		WaitingNote:      body.WaitingNote,
		Priority:         prioPtr,
		OwnerBotID:       ownerBotID,
		SetParentItemID:  hasRawField(raw, "parent_item_id"),
		ParentItemID:     body.ParentItemID,
		SetProjectID:     hasRawField(raw, "project_id"),
		ProjectID:        body.ProjectID,
		SetWorktreeID:    hasRawField(raw, "worktree_id"),
		WorktreeID:       body.WorktreeID,
		SetSessionID:     hasRawField(raw, "session_id"),
		SessionID:        body.SessionID,
		SetSwarmTaskID:   hasRawField(raw, "swarm_task_id"),
		SwarmTaskID:      body.SwarmTaskID,
	})
	if err != nil {
		writeDomainError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// InternalAddWorkItemComment handles POST /internal/v1/items/:item_id/comments (INTERNAL-012, HTTP 201 Created).
func (h *Handler) InternalAddWorkItemComment(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	if h == nil || h.items == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "WORK_ITEMS_UNAVAILABLE", "WorkItemService is not configured on internal bridge.", true, nil)
		return
	}
	var body struct {
		Body        string   `json:"body"`
		Attachments []string `json:"attachments"`
	}
	if _, err := decodeStrictJSON(c.Request.Body(), &body); err != nil {
		writeDomainError(c, err)
		return
	}
	resp, err := h.items.InternalAddComment(ctx, *scope, c.Param("item_id"), body.Body, body.Attachments)
	if err != nil {
		writeDomainError(c, err)
		return
	}
	writeJSON(c, http.StatusCreated, resp)
}

// InternalAddWorkItemLink handles POST /internal/v1/items/:item_id/links (INTERNAL-013, HTTP 201 Created).
func (h *Handler) InternalAddWorkItemLink(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	if h == nil || h.items == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "WORK_ITEMS_UNAVAILABLE", "WorkItemService is not configured on internal bridge.", true, nil)
		return
	}
	var body struct {
		LinkKind    string  `json:"link_kind"`
		TargetRef   string  `json:"target_ref"`
		InboxItemID *string `json:"inbox_item_id"`
		Label       string  `json:"label"`
	}
	if _, err := decodeStrictJSON(c.Request.Body(), &body); err != nil {
		writeDomainError(c, err)
		return
	}
	resp, err := h.items.InternalAddLink(ctx, *scope, c.Param("item_id"), botsvc.CreateWorkItemLinkInput{
		LinkKind:    botsvc.WorkItemLinkKind(body.LinkKind),
		TargetRef:   body.TargetRef,
		InboxItemID: body.InboxItemID,
		Label:       body.Label,
	})
	if err != nil {
		writeDomainError(c, err)
		return
	}
	writeJSON(c, http.StatusCreated, resp)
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

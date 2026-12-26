package agentbridge

import (
	"context"
	"encoding/base64"
	"fmt"
	"mime"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/cloudwego/hertz/pkg/app"

	bridgemodel "github.com/LunaY77/ello/server/biz/model/agentbridge"
	"github.com/LunaY77/ello/server/biz/pack"
	botmemory "github.com/LunaY77/ello/server/biz/service/bot/memory"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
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
	limit, err := boundedInt("limit", req.Limit, workitem.DefaultItemsPageLimit, 1, workitem.MaxItemsPageLimit)
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	if utf8.RuneCountInString(req.GetQ()) > 256 {
		WriteDomainError(c, errno.ValidationError.WithMessage("q must be <= 256 characters."))
		return
	}
	var statusPtr *workitem.Status
	if s := nonEmptyPtr(req.GetStatus()); s != nil {
		st := workitem.Status(*s)
		statusPtr = &st
	}
	resp, err := h.items.InternalListItems(ctx, *scope, workitem.ListOptions{
		Status:       statusPtr,
		ParentItemID: nonEmptyPtr(req.GetParentItemId()),
		SessionID:    nonEmptyPtr(req.GetSessionId()),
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
	resp, err := h.items.InternalCreateItem(ctx, *scope, workitem.CreateInput{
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
	if fields.Has("title") && (fields.IsNull("title") || req.Title == nil || strings.TrimSpace(*req.Title) == "") {
		WriteDomainError(c, errno.ValidationError.WithMessage("Work item title must not be empty."))
		return
	}
	autoRevision := !fields.Has("expected_revision")
	var expectedRev int64
	if !autoRevision {
		if fields.IsNull("expected_revision") || req.ExpectedRevision == nil || *req.ExpectedRevision < 1 {
			WriteDomainError(c, errno.ValidationError.WithMessage("expected_revision must be >= 1 when provided."))
			return
		}
		expectedRev = *req.ExpectedRevision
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
	resp, err := h.items.InternalUpdateItem(ctx, *scope, req.GetItemId(), workitem.UpdateInput{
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
	var progress *workitem.ProgressPayload
	if req.Progress != nil {
		pct := int(req.Progress.GetPercent())
		progress = &workitem.ProgressPayload{
			Percent: &pct,
			Note:    req.Progress.GetNote(),
		}
	}
	resp, err := h.items.InternalAddCommentWithOptions(ctx, *scope, req.GetItemId(), workitem.CreateCommentInput{
		Kind:        workitem.CommentKind(strings.TrimSpace(req.GetKind())),
		Body:        req.GetBody(),
		Attachments: req.GetAttachments(),
		Progress:    progress,
	})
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
	resp, err := h.items.InternalAddLink(ctx, *scope, req.GetItemId(), workitem.CreateLinkInput{
		LinkKind:    workitem.LinkKind(req.GetLinkKind()),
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

// InternalShareWorkItem handles POST /internal/v1/items/:item_id/share.
func (h *Handler) InternalShareWorkItem(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	if h == nil || h.items == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "WORK_ITEMS_UNAVAILABLE", "WorkItemService is not configured on internal bridge.", true, nil)
		return
	}
	var req bridgemodel.InternalShareWorkItemRequest
	if err := pack.Bind(c, &req); err != nil {
		WriteDomainError(c, err)
		return
	}
	if strings.TrimSpace(req.GetWith()) == "" {
		WriteDomainError(c, errno.ValidationError.WithMessage("with (target bot ID or name) is required."))
		return
	}
	resp, err := h.items.InternalShareItem(
		ctx,
		*scope,
		req.GetItemId(),
		req.GetWith(),
		workitem.ShareAccessLevel(strings.TrimSpace(req.GetAccess())),
	)
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	pack.OK(c, resp)
}

// InternalUnshareWorkItem handles DELETE /internal/v1/items/:item_id/share/:bot_id.
func (h *Handler) InternalUnshareWorkItem(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	if h == nil || h.items == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "WORK_ITEMS_UNAVAILABLE", "WorkItemService is not configured on internal bridge.", true, nil)
		return
	}
	var req bridgemodel.InternalUnshareWorkItemRequest
	if err := pack.Bind(c, &req); err != nil {
		WriteDomainError(c, err)
		return
	}
	botID, unshared, err := h.items.InternalUnshareItem(ctx, *scope, req.GetItemId(), req.GetBotId())
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	pack.OK(c, &bridgemodel.InternalUnshareWorkItemResponse{
		Ok:       true,
		ItemId:   req.GetItemId(),
		BotId:    botID,
		Unshared: unshared,
	})
}

// InternalDeleteWorkItem handles DELETE /internal/v1/items/:item_id, strictly
// restricted to work items originated by the calling Bot.
func (h *Handler) InternalDeleteWorkItem(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	if h == nil || h.items == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "WORK_ITEMS_UNAVAILABLE", "WorkItemService is not configured on internal bridge.", true, nil)
		return
	}
	var req bridgemodel.InternalDeleteWorkItemRequest
	if err := pack.Bind(c, &req); err != nil {
		WriteDomainError(c, err)
		return
	}
	if err := h.items.InternalDeleteItem(ctx, *scope, req.GetItemId()); err != nil {
		WriteDomainError(c, err)
		return
	}
	pack.OK(c, &bridgemodel.InternalDeleteWorkItemResponse{
		Ok:      true,
		ItemId:  req.GetItemId(),
		Deleted: true,
	})
}

// InternalGetWorkItemAttachment handles GET /internal/v1/items/:item_id/attachments/:attachment_id.
// Supports both JSON base64 responses (?encoding=base64) for CLI downloads over
// loopback/UDS and raw RFC 9110 Range binary streaming after verifying caller
// read visibility and os.OpenRoot path segment safety.
func (h *Handler) InternalGetWorkItemAttachment(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	if h == nil || h.items == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "WORK_ITEMS_UNAVAILABLE", "WorkItemService is not configured on internal bridge.", true, nil)
		return
	}
	var req bridgemodel.InternalGetWorkItemAttachmentRequest
	if err := pack.Bind(c, &req); err != nil {
		WriteDomainError(c, err)
		return
	}
	itemID, err := botmemory.ValidateSafeSegment(req.GetItemId(), "item_id")
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	attID, err := botmemory.ValidateSafeSegment(req.GetAttachmentId(), "attachment_id")
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	if err := h.items.InternalCheckReadScope(ctx, *scope, itemID); err != nil {
		WriteDomainError(c, err)
		return
	}
	if strings.EqualFold(strings.TrimSpace(req.GetEncoding()), "base64") {
		view, bErr := h.items.ReadAttachmentBase64(ctx, itemID, attID)
		if bErr != nil {
			WriteDomainError(c, bErr)
			return
		}
		pack.OK(c, &bridgemodel.InternalWorkItemAttachmentResponse{
			Ok:           true,
			ItemId:       view.ItemID,
			AttachmentId: view.Filename,
			Filename:     view.Filename,
			Uri:          view.URI,
			ContentType:  view.ContentType,
			SizeBytes:    view.SizeBytes,
			DataBase64:   view.DataBase64,
		})
		return
	}
	res, err := h.items.OpenAttachmentRange(ctx, itemID+"/"+attID, req.GetRange())
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	writeInternalAttachmentStream(c, attID, res)
}

func toInternalArtifactView(v workitem.ArtifactView) *bridgemodel.InternalWorkItemArtifactView {
	return &bridgemodel.InternalWorkItemArtifactView{
		ItemId:      v.ItemID,
		RelPath:     v.Path,
		Filename:    v.Filename,
		Uri:         v.URI,
		ContentType: v.ContentType,
		SizeBytes:   v.SizeBytes,
		Sha256:      v.SHA256,
		CreatedAt:   v.UpdatedAt,
		Source:      v.Source,
	}
}

// InternalListWorkItemArtifacts handles GET /internal/v1/items/:item_id/artifacts.
func (h *Handler) InternalListWorkItemArtifacts(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	if h == nil || h.items == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "WORK_ITEMS_UNAVAILABLE", "WorkItemService is not configured on internal bridge.", true, nil)
		return
	}
	var req bridgemodel.InternalListWorkItemArtifactsRequest
	if err := pack.Bind(c, &req); err != nil {
		WriteDomainError(c, err)
		return
	}
	resp, err := h.items.InternalListArtifacts(ctx, *scope, req.GetItemId())
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	items := make([]*bridgemodel.InternalWorkItemArtifactView, 0, len(resp.Artifacts))
	for _, a := range resp.Artifacts {
		items = append(items, toInternalArtifactView(a))
	}
	pack.OK(c, &bridgemodel.InternalWorkItemArtifactListResponse{
		Ok:           true,
		ItemId:       resp.ItemID,
		ArtifactsDir: resp.ArtifactsDir,
		Items:        items,
	})
}

// InternalRegisterWorkItemArtifact handles POST /internal/v1/items/:item_id/artifacts.
func (h *Handler) InternalRegisterWorkItemArtifact(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	if h == nil || h.items == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "WORK_ITEMS_UNAVAILABLE", "WorkItemService is not configured on internal bridge.", true, nil)
		return
	}
	var req bridgemodel.InternalRegisterWorkItemArtifactRequest
	if err := pack.Bind(c, &req); err != nil {
		WriteDomainError(c, err)
		return
	}
	var data []byte
	if rawB64 := strings.TrimSpace(req.GetDataBase64()); rawB64 != "" {
		if idx := strings.Index(rawB64, ";base64,"); idx >= 0 && strings.HasPrefix(rawB64, "data:") {
			rawB64 = rawB64[idx+len(";base64,"):]
		}
		decoded, err := base64.StdEncoding.DecodeString(rawB64)
		if err != nil {
			WriteDomainError(c, errno.ValidationError.WithMessage("data_base64 is not valid base64."))
			return
		}
		data = decoded
	}
	view, err := h.items.InternalRegisterArtifact(ctx, *scope, req.GetItemId(), workitem.RegisterArtifactInput{
		Path:          req.GetRelPath(),
		ContentType:   req.GetContentType(),
		ProducerBotID: &scope.BotID,
		Data:          data,
	})
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	pack.Created(c, toInternalArtifactView(*view))
}

// InternalGetWorkItemArtifactMetadata handles GET /internal/v1/items/:item_id/artifacts/metadata.
func (h *Handler) InternalGetWorkItemArtifactMetadata(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	if h == nil || h.items == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "WORK_ITEMS_UNAVAILABLE", "WorkItemService is not configured on internal bridge.", true, nil)
		return
	}
	var req bridgemodel.InternalGetWorkItemArtifactMetadataRequest
	if err := pack.Bind(c, &req); err != nil {
		WriteDomainError(c, err)
		return
	}
	view, err := h.items.InternalGetArtifactMetadata(ctx, *scope, req.GetItemId(), req.GetPath())
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	pack.OK(c, toInternalArtifactView(*view))
}

func writeInternalAttachmentStream(c *app.RequestContext, filename string, res *workitem.AttachmentRangeResult) {
	ct := sanitizeInternalAttachmentContentType(filename, res.ContentType)
	c.Response.Header.Set("Accept-Ranges", res.AcceptRanges)
	c.Response.Header.Set("Content-Type", ct)
	c.Response.Header.Set("ETag", res.ETag)
	c.Response.Header.Set("X-Content-Type-Options", "nosniff")
	c.Response.Header.Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, sanitizeHeaderFilename(filename)))
	if res.ContentRange != "" {
		c.Response.Header.Set("Content-Range", res.ContentRange)
	}
	if res.StatusCode == http.StatusRequestedRangeNotSatisfiable {
		_ = res.Close()
		c.Response.Header.Set("Content-Length", "0")
		c.Status(http.StatusRequestedRangeNotSatisfiable)
		return
	}
	c.Response.Header.Set("Content-Length", strconv.FormatInt(res.ContentLength, 10))
	c.Status(res.StatusCode)
	if res.Body == nil || res.ContentLength <= 0 {
		_ = res.Close()
		return
	}
	c.SetBodyStream(res.Body, int(res.ContentLength))
}

func sanitizeInternalAttachmentContentType(filename, contentType string) string {
	ext := strings.ToLower(filepath.Ext(filename))
	switch ext {
	case ".svg", ".html", ".htm", ".xhtml", ".xml", ".js", ".mjs":
		return "application/octet-stream"
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil || mediaType == "" {
		return "application/octet-stream"
	}
	lower := strings.ToLower(mediaType)
	if strings.Contains(lower, "svg") || strings.Contains(lower, "html") ||
		strings.Contains(lower, "javascript") || strings.HasSuffix(lower, "/xml") ||
		strings.HasSuffix(lower, "+xml") {
		return "application/octet-stream"
	}
	return contentType
}

func sanitizeHeaderFilename(filename string) string {
	var b strings.Builder
	for _, r := range filename {
		if r < 0x20 || r == 0x7f || r == '"' || r == '\\' || r == '/' || r == ';' {
			continue
		}
		b.WriteRune(r)
	}
	if b.Len() == 0 {
		return "attachment"
	}
	return b.String()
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

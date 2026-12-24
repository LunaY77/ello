package bot

import (
	"context"
	"encoding/base64"
	"io"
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
	resp, err := h.items.ListItems(ctx, workitem.ListOptions{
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
	resp, err := h.items.CreateItem(ctx, workitem.CreateInput{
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
	resp, err := h.items.UpdateItem(ctx, req.GetItemId(), workitem.UpdateInput{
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
	resp, err := h.items.AddComment(ctx, req.GetItemId(), workitem.CreateCommentInput{
		AuthorKind:       workitem.CommentAuthorKind(req.GetAuthorKind()),
		AuthorBotID:      req.AuthorBotId,
		Body:             req.GetBody(),
		Attachments:      req.GetAttachments(),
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

// UploadWorkItemAttachment handles POST /v1/items/:item_id/attachments,
// accepting either standard multipart/form-data ("file") or JSON base64 payloads.
func (h *Handler) UploadWorkItemAttachment(ctx context.Context, c *app.RequestContext) {
	ct := strings.ToLower(strings.TrimSpace(string(c.Request.Header.ContentType())))
	if strings.HasPrefix(ct, "multipart/form-data") {
		itemID := strings.TrimSpace(c.Param("item_id"))
		fh, err := c.FormFile("file")
		if err != nil || fh == nil {
			pack.Error(c, errno.ValidationError.WithMessage("multipart form field 'file' is required."))
			return
		}
		f, err := fh.Open()
		if err != nil {
			pack.Error(c, errno.ValidationError.WithMessage("failed to open uploaded attachment."))
			return
		}
		defer func() { _ = f.Close() }()
		data, err := io.ReadAll(io.LimitReader(f, workitem.MaxAttachmentSizeBytes+1))
		if err != nil {
			pack.Error(c, errno.ValidationError.WithMessage("failed to read uploaded attachment."))
			return
		}
		partCT := fh.Header.Get("Content-Type")
		view, err := h.items.SaveAttachment(ctx, itemID, fh.Filename, partCT, data)
		if err != nil {
			pack.Error(c, err)
			return
		}
		pack.OK(c, view)
		return
	}

	var req botmodel.UploadWorkItemAttachmentRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	rawB64 := strings.TrimSpace(req.GetDataBase64())
	if rawB64 == "" {
		pack.Error(c, errno.ValidationError.WithMessage("data_base64 is required when uploading JSON attachment."))
		return
	}
	if idx := strings.Index(rawB64, ";base64,"); idx >= 0 && strings.HasPrefix(rawB64, "data:") {
		rawB64 = rawB64[idx+len(";base64,"):]
	}
	data, err := base64.StdEncoding.DecodeString(rawB64)
	if err != nil {
		pack.Error(c, errno.ValidationError.WithMessage("data_base64 is not valid base64."))
		return
	}
	view, err := h.items.SaveAttachment(ctx, req.GetItemId(), req.GetFilename(), req.GetContentType(), data)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, view)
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
	resp, err := h.items.AddLink(ctx, req.GetItemId(), workitem.CreateLinkInput{
		LinkKind:    workitem.LinkKind(req.GetLinkKind()),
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

func toPublicArtifactView(v workitem.ArtifactView) *botmodel.WorkItemArtifactView {
	return &botmodel.WorkItemArtifactView{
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

// ListWorkItemArtifacts handles GET /v1/items/:item_id/artifacts.
func (h *Handler) ListWorkItemArtifacts(ctx context.Context, c *app.RequestContext) {
	var req botmodel.ListWorkItemArtifactsRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.items.ListArtifacts(ctx, req.GetItemId())
	if err != nil {
		pack.Error(c, err)
		return
	}
	items := make([]*botmodel.WorkItemArtifactView, 0, len(resp.Artifacts))
	for _, a := range resp.Artifacts {
		items = append(items, toPublicArtifactView(a))
	}
	pack.OK(c, &botmodel.WorkItemArtifactListResponse{
		ItemId:       resp.ItemID,
		ArtifactsDir: resp.ArtifactsDir,
		Items:        items,
	})
}

// RegisterWorkItemArtifact handles POST /v1/items/:item_id/artifacts.
func (h *Handler) RegisterWorkItemArtifact(ctx context.Context, c *app.RequestContext) {
	var req botmodel.RegisterWorkItemArtifactRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	var data []byte
	if rawB64 := strings.TrimSpace(req.GetDataBase64()); rawB64 != "" {
		if idx := strings.Index(rawB64, ";base64,"); idx >= 0 && strings.HasPrefix(rawB64, "data:") {
			rawB64 = rawB64[idx+len(";base64,"):]
		}
		decoded, err := base64.StdEncoding.DecodeString(rawB64)
		if err != nil {
			pack.Error(c, errno.ValidationError.WithMessage("data_base64 is not valid base64."))
			return
		}
		data = decoded
	}
	view, err := h.items.RegisterArtifact(ctx, req.GetItemId(), workitem.RegisterArtifactInput{
		Path:        req.GetRelPath(),
		ContentType: req.GetContentType(),
		Data:        data,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.Created(c, toPublicArtifactView(*view))
}

// GetWorkItemArtifactMetadata handles GET /v1/items/:item_id/artifacts/metadata.
func (h *Handler) GetWorkItemArtifactMetadata(ctx context.Context, c *app.RequestContext) {
	var req botmodel.GetWorkItemArtifactMetadataRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	view, err := h.items.GetArtifactMetadata(ctx, req.GetItemId(), req.GetPath())
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, toPublicArtifactView(*view))
}

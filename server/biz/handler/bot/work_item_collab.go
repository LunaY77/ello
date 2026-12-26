package bot

import (
	"context"
	"encoding/base64"
	"io"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	botmodel "github.com/LunaY77/ello/server/biz/model/public/bot"
	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// ShareWorkItem handles POST /v1/items/:item_id/share.
func (h *Handler) ShareWorkItem(ctx context.Context, c *app.RequestContext) {
	var req botmodel.ShareWorkItemRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if strings.TrimSpace(req.GetWith()) == "" {
		pack.Error(c, errno.ValidationError.WithMessage("with (target bot ID or name) is required."))
		return
	}
	access := workitem.ShareAccessLevel(strings.TrimSpace(req.GetAccess()))
	if scope, isAgent := resolveAgentRunScope(ctx, c); isAgent {
		if scope == nil {
			pack.Error(c, errno.Forbidden.WithMessage("Authenticated agent run scope is required."))
			return
		}
		resp, err := h.items.InternalShareItem(ctx, *scope, req.GetItemId(), req.GetWith(), access)
		if err != nil {
			pack.Error(c, err)
			return
		}
		pack.OK(c, resp)
		return
	}
	resp, err := h.items.ShareWorkItem(ctx, req.GetItemId(), req.GetWith(), access, nil)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// UnshareWorkItem handles DELETE /v1/items/:item_id/share/:bot_id.
func (h *Handler) UnshareWorkItem(ctx context.Context, c *app.RequestContext) {
	var req botmodel.UnshareWorkItemRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	var (
		botID    string
		unshared bool
		err      error
	)
	if scope, isAgent := resolveAgentRunScope(ctx, c); isAgent {
		if scope == nil {
			pack.Error(c, errno.Forbidden.WithMessage("Authenticated agent run scope is required."))
			return
		}
		botID, unshared, err = h.items.InternalUnshareItem(ctx, *scope, req.GetItemId(), req.GetBotId())
	} else {
		botID, unshared, err = h.items.UnshareWorkItem(ctx, req.GetItemId(), req.GetBotId())
	}
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, &botmodel.UnshareWorkItemResponse{
		Ok:       true,
		ItemId:   req.GetItemId(),
		BotId:    botID,
		Unshared: unshared,
	})
}

// UploadWorkItemAttachment handles POST /v1/items/:item_id/attachments,
// accepting either standard multipart/form-data ("file") or JSON base64 payloads.
func (h *Handler) UploadWorkItemAttachment(ctx context.Context, c *app.RequestContext) {
	ct := strings.ToLower(strings.TrimSpace(string(c.Request.Header.ContentType())))
	if strings.HasPrefix(ct, "multipart/form-data") {
		itemID := strings.TrimSpace(c.Param("item_id"))
		if scope, isAgent := resolveAgentRunScope(ctx, c); isAgent {
			if scope == nil {
				pack.Error(c, errno.Forbidden.WithMessage("Authenticated agent run scope is required."))
				return
			}
			if err := h.items.InternalCheckWriteScope(ctx, *scope, itemID); err != nil {
				pack.Error(c, err)
				return
			}
		}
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
	if scope, isAgent := resolveAgentRunScope(ctx, c); isAgent {
		if scope == nil {
			pack.Error(c, errno.Forbidden.WithMessage("Authenticated agent run scope is required."))
			return
		}
		if err := h.items.InternalCheckWriteScope(ctx, *scope, req.GetItemId()); err != nil {
			pack.Error(c, err)
			return
		}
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
	if scope, isAgent := resolveAgentRunScope(ctx, c); isAgent {
		if scope == nil {
			pack.Error(c, errno.Forbidden.WithMessage("Authenticated agent run scope is required."))
			return
		}
		if err := h.items.InternalCheckWriteScope(ctx, *scope, req.GetItemId()); err != nil {
			pack.Error(c, err)
			return
		}
		if err := h.items.InternalCheckReadScope(ctx, *scope, req.GetDependsOnItemId()); err != nil {
			pack.Error(c, err)
			return
		}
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
	if scope, isAgent := resolveAgentRunScope(ctx, c); isAgent {
		if scope == nil {
			pack.Error(c, errno.Forbidden.WithMessage("Authenticated agent run scope is required."))
			return
		}
		if err := h.items.InternalCheckWriteScope(ctx, *scope, req.GetItemId()); err != nil {
			pack.Error(c, err)
			return
		}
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
	in := workitem.CreateLinkInput{
		LinkKind:    workitem.LinkKind(req.GetLinkKind()),
		TargetRef:   req.GetTargetRef(),
		InboxItemID: req.InboxItemId,
		Label:       req.GetLabel(),
	}
	if scope, isAgent := resolveAgentRunScope(ctx, c); isAgent {
		if scope == nil {
			pack.Error(c, errno.Forbidden.WithMessage("Authenticated agent run scope is required."))
			return
		}
		resp, err := h.items.InternalAddLink(ctx, *scope, req.GetItemId(), in)
		if err != nil {
			pack.Error(c, err)
			return
		}
		pack.Created(c, resp)
		return
	}
	resp, err := h.items.AddLink(ctx, req.GetItemId(), in)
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
	if scope, isAgent := resolveAgentRunScope(ctx, c); isAgent {
		if scope == nil {
			pack.Error(c, errno.Forbidden.WithMessage("Authenticated agent run scope is required."))
			return
		}
		if err := h.items.InternalCheckWriteScope(ctx, *scope, req.GetItemId()); err != nil {
			pack.Error(c, err)
			return
		}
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
	var (
		resp *workitem.ArtifactListResponse
		err  error
	)
	if scope, isAgent := resolveAgentRunScope(ctx, c); isAgent {
		if scope == nil {
			pack.Error(c, errno.Forbidden.WithMessage("Authenticated agent run scope is required."))
			return
		}
		resp, err = h.items.InternalListArtifacts(ctx, *scope, req.GetItemId())
	} else {
		resp, err = h.items.ListArtifacts(ctx, req.GetItemId())
	}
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
	in := workitem.RegisterArtifactInput{
		Path:        req.GetRelPath(),
		ContentType: req.GetContentType(),
		Data:        data,
	}
	var (
		view *workitem.ArtifactView
		err  error
	)
	if scope, isAgent := resolveAgentRunScope(ctx, c); isAgent {
		if scope == nil {
			pack.Error(c, errno.Forbidden.WithMessage("Authenticated agent run scope is required."))
			return
		}
		in.ProducerBotID = &scope.BotID
		view, err = h.items.InternalRegisterArtifact(ctx, *scope, req.GetItemId(), in)
	} else {
		view, err = h.items.RegisterArtifact(ctx, req.GetItemId(), in)
	}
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
	var (
		view *workitem.ArtifactView
		err  error
	)
	if scope, isAgent := resolveAgentRunScope(ctx, c); isAgent {
		if scope == nil {
			pack.Error(c, errno.Forbidden.WithMessage("Authenticated agent run scope is required."))
			return
		}
		view, err = h.items.InternalGetArtifactMetadata(ctx, *scope, req.GetItemId(), req.GetPath())
	} else {
		view, err = h.items.GetArtifactMetadata(ctx, req.GetItemId(), req.GetPath())
	}
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, toPublicArtifactView(*view))
}

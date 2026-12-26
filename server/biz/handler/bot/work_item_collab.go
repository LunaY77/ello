package bot

import (
	"context"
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
	pack.RunJSON(ctx, c, func(ctx context.Context, c *app.RequestContext, req *botmodel.ShareWorkItemRequest) (*workitem.ShareView, error) {
		access := workitem.ShareAccessLevel(trimmed(req.GetAccess()))
		scope, _, err := callerAgentScope(ctx, c)
		if err != nil {
			return nil, err
		}
		if scope != nil {
			return h.items.InternalShareItem(ctx, *scope, req.GetItemId(), req.GetWith(), access)
		}
		return h.items.ShareWorkItem(ctx, req.GetItemId(), req.GetWith(), access, nil)
	})
}

// UnshareWorkItem handles DELETE /v1/items/:item_id/share/:bot_id.
func (h *Handler) UnshareWorkItem(ctx context.Context, c *app.RequestContext) {
	pack.RunJSON(ctx, c, func(ctx context.Context, c *app.RequestContext, req *botmodel.UnshareWorkItemRequest) (*botmodel.UnshareWorkItemResponse, error) {
		scope, _, err := callerAgentScope(ctx, c)
		if err != nil {
			return nil, err
		}
		var (
			botID    string
			unshared bool
		)
		if scope != nil {
			botID, unshared, err = h.items.InternalUnshareItem(ctx, *scope, req.GetItemId(), req.GetBotId())
		} else {
			botID, unshared, err = h.items.UnshareWorkItem(ctx, req.GetItemId(), req.GetBotId())
		}
		if err != nil {
			return nil, err
		}
		return &botmodel.UnshareWorkItemResponse{
			Ok:       true,
			ItemId:   req.GetItemId(),
			BotId:    botID,
			Unshared: unshared,
		}, nil
	})
}

// UploadWorkItemAttachment handles POST /v1/items/:item_id/attachments,
// accepting either standard multipart/form-data ("file") or JSON base64 payloads.
func (h *Handler) UploadWorkItemAttachment(ctx context.Context, c *app.RequestContext) {
	ct := strings.ToLower(trimmed(string(c.Request.Header.ContentType())))
	if strings.HasPrefix(ct, "multipart/form-data") {
		pack.RunNoBody(ctx, c, func(ctx context.Context, c *app.RequestContext) (*workitem.AttachmentView, error) {
			return h.uploadMultipartAttachment(ctx, c)
		})
		return
	}
	pack.RunJSON(ctx, c, func(ctx context.Context, c *app.RequestContext, req *botmodel.UploadWorkItemAttachmentRequest) (*workitem.AttachmentView, error) {
		if _, _, err := h.requireItemWriteScope(ctx, c, req.GetItemId()); err != nil {
			return nil, err
		}
		if trimmed(req.GetDataBase64()) == "" {
			return nil, errno.ValidationError.WithMessage("data_base64 is required when uploading JSON attachment.")
		}
		data, err := decodeBase64Payload(req.GetDataBase64())
		if err != nil {
			return nil, err
		}
		return h.items.SaveAttachment(ctx, req.GetItemId(), req.GetFilename(), req.GetContentType(), data)
	})
}

func (h *Handler) uploadMultipartAttachment(ctx context.Context, c *app.RequestContext) (*workitem.AttachmentView, error) {
	itemID := trimmed(c.Param("item_id"))
	if _, _, err := h.requireItemWriteScope(ctx, c, itemID); err != nil {
		return nil, err
	}
	fh, err := c.FormFile("file")
	if err != nil || fh == nil {
		return nil, errno.ValidationError.WithMessage("multipart form field 'file' is required.")
	}
	f, err := fh.Open()
	if err != nil {
		return nil, errno.ValidationError.WithMessage("failed to open uploaded attachment.")
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, workitem.MaxAttachmentSizeBytes+1))
	if err != nil {
		return nil, errno.ValidationError.WithMessage("failed to read uploaded attachment.")
	}
	return h.items.SaveAttachment(ctx, itemID, fh.Filename, fh.Header.Get("Content-Type"), data)
}

// AddWorkItemDependency handles POST /v1/items/:item_id/dependencies (HTTP 201 Created).
func (h *Handler) AddWorkItemDependency(ctx context.Context, c *app.RequestContext) {
	pack.RunCreated(ctx, c, func(ctx context.Context, c *app.RequestContext, req *botmodel.AddWorkItemDependencyRequest) (*workitem.DependencyView, error) {
		scope, _, err := h.requireItemWriteScope(ctx, c, req.GetItemId())
		if err != nil {
			return nil, err
		}
		if scope != nil {
			if err := h.items.InternalCheckReadScope(ctx, *scope, req.GetDependsOnItemId()); err != nil {
				return nil, err
			}
		}
		return h.items.AddDependency(ctx, req.GetItemId(), req.GetDependsOnItemId())
	})
}

// RemoveWorkItemDependency handles DELETE /v1/items/:item_id/dependencies/:depends_on_item_id (HTTP 204).
func (h *Handler) RemoveWorkItemDependency(ctx context.Context, c *app.RequestContext) {
	pack.RunVoid(ctx, c, func(ctx context.Context, c *app.RequestContext, req *botmodel.RemoveWorkItemDependencyRequest) error {
		if _, _, err := h.requireItemWriteScope(ctx, c, req.GetItemId()); err != nil {
			return err
		}
		return h.items.RemoveDependency(ctx, req.GetItemId(), req.GetDependsOnItemId())
	})
}

// AddWorkItemLink handles POST /v1/items/:item_id/links (HTTP 201 Created).
func (h *Handler) AddWorkItemLink(ctx context.Context, c *app.RequestContext) {
	pack.RunCreated(ctx, c, func(ctx context.Context, c *app.RequestContext, req *botmodel.AddWorkItemLinkRequest) (*workitem.LinkView, error) {
		in := workitem.CreateLinkInput{
			LinkKind:    workitem.LinkKind(req.GetLinkKind()),
			TargetRef:   req.GetTargetRef(),
			InboxItemID: req.InboxItemId,
			Label:       req.GetLabel(),
		}
		scope, _, err := callerAgentScope(ctx, c)
		if err != nil {
			return nil, err
		}
		if scope != nil {
			return h.items.InternalAddLink(ctx, *scope, req.GetItemId(), in)
		}
		return h.items.AddLink(ctx, req.GetItemId(), in)
	})
}

// DeleteWorkItemLink handles DELETE /v1/items/:item_id/links/:link_id (HTTP 204).
func (h *Handler) DeleteWorkItemLink(ctx context.Context, c *app.RequestContext) {
	pack.RunVoid(ctx, c, func(ctx context.Context, c *app.RequestContext, req *botmodel.DeleteWorkItemLinkRequest) error {
		if _, _, err := h.requireItemWriteScope(ctx, c, req.GetItemId()); err != nil {
			return err
		}
		return h.items.DeleteLink(ctx, req.GetItemId(), req.GetLinkId())
	})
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
	pack.RunJSON(ctx, c, func(ctx context.Context, c *app.RequestContext, req *botmodel.ListWorkItemArtifactsRequest) (*botmodel.WorkItemArtifactListResponse, error) {
		scope, _, err := callerAgentScope(ctx, c)
		if err != nil {
			return nil, err
		}
		var resp *workitem.ArtifactListResponse
		if scope != nil {
			resp, err = h.items.InternalListArtifacts(ctx, *scope, req.GetItemId())
		} else {
			resp, err = h.items.ListArtifacts(ctx, req.GetItemId())
		}
		if err != nil {
			return nil, err
		}
		items := make([]*botmodel.WorkItemArtifactView, 0, len(resp.Artifacts))
		for _, a := range resp.Artifacts {
			items = append(items, toPublicArtifactView(a))
		}
		return &botmodel.WorkItemArtifactListResponse{
			ItemId:       resp.ItemID,
			ArtifactsDir: resp.ArtifactsDir,
			Items:        items,
		}, nil
	})
}

// RegisterWorkItemArtifact handles POST /v1/items/:item_id/artifacts.
func (h *Handler) RegisterWorkItemArtifact(ctx context.Context, c *app.RequestContext) {
	pack.RunCreated(ctx, c, func(ctx context.Context, c *app.RequestContext, req *botmodel.RegisterWorkItemArtifactRequest) (*botmodel.WorkItemArtifactView, error) {
		var data []byte
		if trimmed(req.GetDataBase64()) != "" {
			decoded, err := decodeBase64Payload(req.GetDataBase64())
			if err != nil {
				return nil, err
			}
			data = decoded
		}
		in := workitem.RegisterArtifactInput{
			Path:        req.GetRelPath(),
			ContentType: req.GetContentType(),
			Data:        data,
		}
		scope, _, err := callerAgentScope(ctx, c)
		if err != nil {
			return nil, err
		}
		var view *workitem.ArtifactView
		if scope != nil {
			in.ProducerBotID = &scope.BotID
			view, err = h.items.InternalRegisterArtifact(ctx, *scope, req.GetItemId(), in)
		} else {
			view, err = h.items.RegisterArtifact(ctx, req.GetItemId(), in)
		}
		if err != nil {
			return nil, err
		}
		return toPublicArtifactView(*view), nil
	})
}

// GetWorkItemArtifactMetadata handles GET /v1/items/:item_id/artifacts/metadata.
func (h *Handler) GetWorkItemArtifactMetadata(ctx context.Context, c *app.RequestContext) {
	pack.RunJSON(ctx, c, func(ctx context.Context, c *app.RequestContext, req *botmodel.GetWorkItemArtifactMetadataRequest) (*botmodel.WorkItemArtifactView, error) {
		scope, _, err := callerAgentScope(ctx, c)
		if err != nil {
			return nil, err
		}
		var view *workitem.ArtifactView
		if scope != nil {
			view, err = h.items.InternalGetArtifactMetadata(ctx, *scope, req.GetItemId(), req.GetPath())
		} else {
			view, err = h.items.GetArtifactMetadata(ctx, req.GetItemId(), req.GetPath())
		}
		if err != nil {
			return nil, err
		}
		return toPublicArtifactView(*view), nil
	})
}

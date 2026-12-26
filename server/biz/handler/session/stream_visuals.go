package session

import (
	"context"
	"net/http"
	"strings"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/consts"
	"github.com/cloudwego/hertz/pkg/protocol/sse"

	sessionmodel "github.com/LunaY77/ello/server/biz/model/public/session"
	"github.com/LunaY77/ello/server/biz/pack"
	sessionsse "github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const visualSandboxCSP = "default-src 'none'; sandbox"

// safeRasterVisualMIMEs enumerates the ONLY MIME types permitted to be served
// inline on GET /v1/sessions/:sid/visuals/image. Active content such as
// image/svg+xml or text/html is unconditionally forbidden to prevent same-origin XSS.
var safeRasterVisualMIMEs = map[string]struct{}{
	"image/png":    {},
	"image/jpeg":   {},
	"image/gif":    {},
	"image/webp":   {},
	"image/bmp":    {},
	"image/x-icon": {},
	"image/avif":   {},
}

// StreamSession handles GET /v1/sessions/:sid/stream.
// It validates session existence, subscribes to session.EventBus via native
// Hertz pkg/protocol/sse with bounded 512-frame Last-Event-ID replay,
// resync_required notices, 15s ": ping\n\n" heartbeats, and guaranteed zero-leak
// cleanup on disconnect or server shutdown.
func (h *Handler) StreamSession(ctx context.Context, c *app.RequestContext) {
	var req sessionmodel.StreamSessionRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	sid := req.GetSid()
	if _, err := h.svc.GetSession(ctx, sid); err != nil {
		pack.Error(c, err)
		return
	}
	if h.svc.Bus() == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Session event bus is not configured."))
		return
	}

	cursor := string(c.Request.Header.Peek("Last-Event-ID"))
	if cursor == "" {
		cursor = req.GetLastEventId()
	}

	c.Response.Header.Set("Content-Type", "text/event-stream; charset=utf-8")
	c.Response.Header.Set("Cache-Control", "no-cache")
	c.Response.Header.Set("X-Accel-Buffering", "no")
	c.Response.Header.Set("Connection", "keep-alive")
	c.SetStatusCode(http.StatusOK)

	streamCtx, cancel := context.WithCancel(ctx)
	streamID := h.registerStream(cancel)
	writer := sse.NewWriter(c)

	h.streamWG.Add(1)
	workerDone := make(chan struct{})
	gopool.CtxGo(streamCtx, func() {
		defer h.streamWG.Done()
		defer close(workerDone)
		defer cancel()
		defer h.unregisterStream(streamID)
		_ = h.svc.StreamSessionFrames(streamCtx, sid, cursor, func(frame sessionsse.WireFrame) error {
			if frame.Comment != "" {
				return writer.WriteComment(frame.Comment)
			}
			return writer.WriteEvent(frame.ID, frame.Event, frame.Data)
		})
	})
	<-workerDone
	c.SetConnectionClose()
}

// GetSessionVisual handles GET /v1/sessions/:sid/visuals/:filename.
func (h *Handler) GetSessionVisual(ctx context.Context, c *app.RequestContext) {
	var req sessionmodel.GetSessionVisualRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.svc.GetSessionVisual(ctx, req.GetSid(), req.GetFilename())
	if err != nil {
		pack.Error(c, err)
		return
	}
	c.Response.Header.Set("X-Content-Type-Options", "nosniff")
	c.Response.Header.Set("Cache-Control", "private, no-store")
	c.Response.Header.Set("Content-Security-Policy", visualSandboxCSP)
	pack.OK(c, resp)
}

// GetSessionVisualImage handles GET /v1/sessions/:sid/visuals/image.
// It enforces magic-byte raster MIME allowlisting (strictly forbidding
// image/svg+xml and HTML inline rendering) plus nosniff, no-store, and CSP sandbox.
func (h *Handler) GetSessionVisualImage(ctx context.Context, c *app.RequestContext) {
	var req sessionmodel.GetSessionVisualImageRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	rawPath := req.GetPath()
	if strings.TrimSpace(rawPath) == "" || len(rawPath) > 2048 {
		pack.Error(c, errno.InvalidRequest.WithMessage("path query parameter must be between 1 and 2048 characters."))
		return
	}
	img, err := h.svc.GetSessionVisualImage(ctx, req.GetSid(), rawPath)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if _, allowed := safeRasterVisualMIMEs[strings.ToLower(strings.TrimSpace(img.MediaType))]; !allowed {
		pack.Error(c, errno.UnsupportedMedia.WithMessage("Unsupported or unsafe visual image media type."))
		return
	}
	etag := img.Revision
	if len(etag) > 32 {
		etag = etag[:32]
	}
	c.Response.Header.Set("X-Content-Type-Options", "nosniff")
	c.Response.Header.Set("Cache-Control", "private, no-store")
	c.Response.Header.Set("Content-Security-Policy", visualSandboxCSP)
	c.Response.Header.Set("ETag", `"`+etag+`"`)
	c.Data(consts.StatusOK, img.MediaType, img.Content)
}

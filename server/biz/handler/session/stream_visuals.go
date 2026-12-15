package session

import (
	"context"
	"net/http"
	"strings"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/consts"
	"github.com/cloudwego/hertz/pkg/protocol/sse"

	"github.com/LunaY77/ello/server/biz/mw"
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

// StreamSession handles GET /v1/sessions/:sid/stream (HTTP-147, RT-SSE-S-001..021).
// It validates session existence, subscribes to session.EventBus via native
// Hertz pkg/protocol/sse with bounded 512-frame Last-Event-ID replay,
// resync_required notices, 15s ": ping\n\n" heartbeats, and guaranteed zero-leak
// cleanup on disconnect or server shutdown.
func (h *Handler) StreamSession(ctx context.Context, c *app.RequestContext) {
	svc, ok := h.requireService(c)
	if !ok {
		return
	}
	sid := c.Param("sid")
	if _, err := svc.GetSession(ctx, sid); err != nil {
		mw.WriteError(c, err)
		return
	}
	if svc.Bus() == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Session event bus is not configured."))
		return
	}

	cursor := string(c.Request.Header.Peek("Last-Event-ID"))
	if cursor == "" {
		cursor = string(c.QueryArgs().Peek("last_event_id"))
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
		_ = svc.StreamSession(streamCtx, sid, cursor, func(rawFrame string) error {
			return writeSessionSSEFrame(writer, rawFrame)
		})
	})
	<-workerDone
	c.SetConnectionClose()
}

func writeSessionSSEFrame(writer *sse.Writer, rawFrame string) error {
	if strings.HasPrefix(rawFrame, ":") {
		comment := strings.TrimSpace(strings.TrimPrefix(rawFrame, ":"))
		if comment == "" {
			comment = "ping"
		}
		return writer.WriteComment(comment)
	}
	var id, eventType string
	var dataLines []string
	for _, line := range strings.Split(strings.TrimRight(rawFrame, "\n"), "\n") {
		switch {
		case strings.HasPrefix(line, "id:"):
			id = strings.TrimSpace(strings.TrimPrefix(line, "id:"))
		case strings.HasPrefix(line, "event:"):
			eventType = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			dataLines = append(dataLines, strings.TrimPrefix(line, "data: "))
		}
	}
	return writer.WriteEvent(id, eventType, []byte(strings.Join(dataLines, "\n")))
}

// GetSessionVisual handles GET /v1/sessions/:sid/visuals/:filename (HTTP-148).
func (h *Handler) GetSessionVisual(ctx context.Context, c *app.RequestContext) {
	svc, ok := h.requireService(c)
	if !ok {
		return
	}
	resp, err := svc.GetSessionVisual(ctx, c.Param("sid"), c.Param("filename"))
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	c.Response.Header.Set("X-Content-Type-Options", "nosniff")
	c.Response.Header.Set("Cache-Control", "private, no-store")
	c.Response.Header.Set("Content-Security-Policy", visualSandboxCSP)
	writeJSON(c, consts.StatusOK, resp)
}

// GetSessionVisualImage handles GET /v1/sessions/:sid/visuals/image (HTTP-149).
// It enforces magic-byte raster MIME allowlisting (strictly forbidding
// image/svg+xml and HTML inline rendering) plus nosniff, no-store, and CSP sandbox.
func (h *Handler) GetSessionVisualImage(ctx context.Context, c *app.RequestContext) {
	svc, ok := h.requireService(c)
	if !ok {
		return
	}
	rawPath := string(c.QueryArgs().Peek("path"))
	if strings.TrimSpace(rawPath) == "" || len(rawPath) > 2048 {
		mw.WriteError(c, errno.VisualInvalidRequest.WithMessage("path query parameter must be between 1 and 2048 characters."))
		return
	}
	img, err := svc.GetSessionVisualImage(ctx, c.Param("sid"), rawPath)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	if _, allowed := safeRasterVisualMIMEs[strings.ToLower(strings.TrimSpace(img.MediaType))]; !allowed {
		mw.WriteError(c, errno.VisualUnsupportedMedia.WithMessage("Unsupported or unsafe visual image media type."))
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

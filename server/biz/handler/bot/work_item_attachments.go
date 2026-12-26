package bot

import (
	"context"
	"fmt"
	"mime"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	botmodel "github.com/LunaY77/ello/server/biz/model/public/bot"
	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/biz/service/bot/memory"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// GetWorkItemAttachment streams a work item attachment with RFC 9110 Range
// semantics (200 OK / 206 Partial Content / 416 Range Not Satisfiable) over
// the os.OpenRoot AttachmentStore without mutating binary frames.
// Active or script-bearing formats (.svg, .html, .xhtml, .xml, .js) are
// downgraded to application/octet-stream with Content-Disposition: attachment
// and X-Content-Type-Options: nosniff to prevent same-origin stored XSS.
func (h *Handler) GetWorkItemAttachment(ctx context.Context, c *app.RequestContext) {
	var req botmodel.GetWorkItemAttachmentRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	itemID, err := memory.ValidateSafeSegment(req.GetItemId(), "item_id")
	if err != nil {
		pack.Error(c, err)
		return
	}
	filename, err := memory.ValidateSafeSegment(req.GetFilename(), "filename")
	if err != nil {
		pack.Error(c, err)
		return
	}
	if scope, isAgent := resolveAgentRunScope(ctx, c); isAgent {
		if scope == nil {
			pack.Error(c, errno.Forbidden.WithMessage("Authenticated agent run scope is required."))
			return
		}
		if err := h.items.InternalCheckReadScope(ctx, *scope, itemID); err != nil {
			pack.Error(c, err)
			return
		}
	}
	if strings.EqualFold(strings.TrimSpace(req.GetEncoding()), "base64") {
		view, bErr := h.items.ReadAttachmentBase64(ctx, itemID, filename)
		if bErr != nil {
			pack.Error(c, bErr)
			return
		}
		pack.OK(c, view)
		return
	}
	if _, err := h.items.GetItem(ctx, itemID); err != nil {
		pack.Error(c, err)
		return
	}
	res, err := h.items.OpenAttachmentRange(ctx, itemID+"/"+filename, req.GetRange())
	if err != nil {
		pack.Error(c, err)
		return
	}
	writeAttachmentRangeResponse(c, filename, res)
}

// safeInlineAttachmentMIME is the explicit allowlist of non-executable static
// media types permitted to render inline in browser tabs. Active/scriptable
// types (such as SVG, HTML, XML, JavaScript) are strictly excluded.
var safeInlineAttachmentMIME = map[string]struct{}{
	"image/png":       {},
	"image/jpeg":      {},
	"image/gif":       {},
	"image/webp":      {},
	"image/avif":      {},
	"video/mp4":       {},
	"video/webm":      {},
	"video/quicktime": {},
	"audio/mpeg":      {},
	"audio/ogg":       {},
	"audio/wav":       {},
	"text/plain":      {},
	"application/pdf": {},
}

// activeUnsafeAttachmentMIME lists executable or script-bearing MIME types that
// must be downgraded to application/octet-stream with Content-Disposition: attachment
// to prevent same-origin stored XSS.
var activeUnsafeAttachmentMIME = map[string]struct{}{
	"image/svg+xml":            {},
	"text/html":                {},
	"application/xhtml+xml":    {},
	"text/javascript":          {},
	"application/javascript":   {},
	"application/x-javascript": {},
	"text/xml":                 {},
	"application/xml":          {},
	"application/rss+xml":      {},
	"application/atom+xml":     {},
}

var activeUnsafeAttachmentExts = map[string]struct{}{
	".svg":   {},
	".html":  {},
	".htm":   {},
	".xhtml": {},
	".xml":   {},
	".js":    {},
	".mjs":   {},
}

func normalizeAttachmentMediaType(contentType string) string {
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		base, _, _ := strings.Cut(contentType, ";")
		mediaType = strings.TrimSpace(base)
	}
	return strings.ToLower(mediaType)
}

func isActiveUnsafeMIME(mediaType string) bool {
	if _, ok := activeUnsafeAttachmentMIME[mediaType]; ok {
		return true
	}
	return strings.HasSuffix(mediaType, "+xml")
}

func isActiveUnsafeExt(filename string) bool {
	_, ok := activeUnsafeAttachmentExts[strings.ToLower(filepath.Ext(filename))]
	return ok
}

func safeAttachmentContentType(filename, contentType string) string {
	if isActiveUnsafeExt(filename) {
		return "application/octet-stream"
	}
	mediaType := normalizeAttachmentMediaType(contentType)
	if mediaType == "" || isActiveUnsafeMIME(mediaType) {
		return "application/octet-stream"
	}
	return contentType
}

func writeAttachmentRangeResponse(c *app.RequestContext, filename string, res *workitem.AttachmentRangeResult) {
	effectiveCT := safeAttachmentContentType(filename, res.ContentType)
	c.Response.Header.Set("Accept-Ranges", res.AcceptRanges)
	c.Response.Header.Set("Content-Type", effectiveCT)
	c.Response.Header.Set("ETag", res.ETag)
	c.Response.Header.Set("X-Content-Type-Options", "nosniff")
	c.Response.Header.Set("Content-Disposition", safeContentDisposition(filename, effectiveCT))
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
	// Hertz SetBodyStream streams res.Body directly and closes io.ReadCloser on completion.
	c.SetBodyStream(res.Body, int(res.ContentLength))
}

func safeContentDisposition(filename, contentType string) string {
	var clean strings.Builder
	for _, r := range filename {
		if r < 0x20 || r == 0x7f || r == '"' || r == '\\' || r == '/' || r == ';' {
			continue
		}
		clean.WriteRune(r)
	}
	safeName := clean.String()
	if safeName == "" {
		safeName = "attachment"
	}
	mediaType := normalizeAttachmentMediaType(contentType)
	disp := "attachment"
	if !isActiveUnsafeExt(filename) && !isActiveUnsafeMIME(mediaType) {
		if _, ok := safeInlineAttachmentMIME[mediaType]; ok {
			disp = "inline"
		}
	}
	return fmt.Sprintf(`%s; filename="%s"`, disp, safeName)
}

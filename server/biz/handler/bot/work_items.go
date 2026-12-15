package bot

import (
	"context"
	"fmt"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/consts"

	"github.com/LunaY77/ello/server/biz/mw"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type workItemCreateBody struct {
	OwnerBotID       string   `json:"owner_bot_id"`
	OriginBotID      *string  `json:"origin_bot_id"`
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

type workItemUpdateBody struct {
	ExpectedRevision int64   `json:"expected_revision"`
	Title            *string `json:"title"`
	Description      *string `json:"description"`
	DoneMeans        *string `json:"done_means"`
	Status           *string `json:"status"`
	WaitingNote      *string `json:"waiting_note"`
	Priority         *string `json:"priority"`
	OwnerBotID       *string `json:"owner_bot_id"`
	ParentItemID     *string `json:"parent_item_id"`
	ProjectID        *string `json:"project_id"`
	WorktreeID       *string `json:"worktree_id"`
	SessionID        *string `json:"session_id"`
	SwarmTaskID      *string `json:"swarm_task_id"`
}

// ListWorkItems handles GET /v1/items (HTTP-090).
func (h *Handler) ListWorkItems(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.items != nil, "Work item service") {
		return
	}
	rootOnly, err := parseBoolQuery(c, "root_only", false)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	limit, err := parseIntQuery(c, "limit", botsvc.DefaultItemsPageLimit, 1, botsvc.MaxItemsPageLimit)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	q := string(c.QueryArgs().Peek("q"))
	if utf8.RuneCountInString(q) > 256 {
		mw.WriteError(c, errno.ValidationError.WithMessage("q must be <= 256 characters."))
		return
	}
	var statusPtr *botsvc.WorkItemStatus
	if rawStatus := optionalQueryString(c, "status"); rawStatus != nil {
		st := botsvc.WorkItemStatus(*rawStatus)
		statusPtr = &st
	}
	resp, err := h.items.ListItems(ctx, botsvc.ListWorkItemsOptions{
		Status:       statusPtr,
		OwnerBotID:   optionalQueryString(c, "owner_bot_id"),
		OriginBotID:  optionalQueryString(c, "origin_bot_id"),
		ProjectID:    optionalQueryString(c, "project_id"),
		ParentItemID: optionalQueryString(c, "parent_item_id"),
		RootOnly:     rootOnly,
		Query:        q,
		Cursor:       string(c.QueryArgs().Peek("cursor")),
		Limit:        limit,
	})
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// CreateWorkItem handles POST /v1/items (HTTP-091, HTTP 201 Created).
func (h *Handler) CreateWorkItem(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.items != nil, "Work item service") {
		return
	}
	var body workItemCreateBody
	if _, err := decodeStrictJSON(c.Request.Body(), &body); err != nil {
		mw.WriteError(c, err)
		return
	}
	resp, err := h.items.CreateItem(ctx, botsvc.CreateWorkItemInput{
		OwnerBotID:       body.OwnerBotID,
		OriginBotID:      body.OriginBotID,
		ParentItemID:     body.ParentItemID,
		ProjectID:        body.ProjectID,
		WorktreeID:       body.WorktreeID,
		SessionID:        body.SessionID,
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
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, http.StatusCreated, resp)
}

// GetWorkItem handles GET /v1/items/:item_id (HTTP-093).
func (h *Handler) GetWorkItem(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.items != nil, "Work item service") {
		return
	}
	resp, err := h.items.GetItem(ctx, c.Param("item_id"))
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// UpdateWorkItem handles PATCH /v1/items/:item_id (HTTP-094).
func (h *Handler) UpdateWorkItem(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.items != nil, "Work item service") {
		return
	}
	var body workItemUpdateBody
	raw, err := decodeStrictJSON(c.Request.Body(), &body)
	if err != nil {
		mw.WriteError(c, err)
		return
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
	resp, err := h.items.UpdateItem(ctx, c.Param("item_id"), botsvc.UpdateWorkItemInput{
		ExpectedRevision: body.ExpectedRevision,
		Title:            body.Title,
		Description:      body.Description,
		DoneMeans:        body.DoneMeans,
		Status:           statusPtr,
		SetWaitingNote:   hasRawField(raw, "waiting_note"),
		WaitingNote:      body.WaitingNote,
		Priority:         prioPtr,
		OwnerBotID:       body.OwnerBotID,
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
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// DeleteWorkItem handles DELETE /v1/items/:item_id (HTTP-092, HTTP 204).
func (h *Handler) DeleteWorkItem(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.items != nil, "Work item service") {
		return
	}
	force, err := parseBoolQuery(c, "force", false)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	if err := h.items.DeleteItem(ctx, c.Param("item_id"), force); err != nil {
		mw.WriteError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// ListWorkItemComments handles GET /v1/items/:item_id/comments (HTTP-095).
func (h *Handler) ListWorkItemComments(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.items != nil, "Work item service") {
		return
	}
	limit, err := parseIntQuery(c, "limit", botsvc.DefaultItemsPageLimit, 1, botsvc.MaxItemsPageLimit)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	resp, err := h.items.ListComments(ctx, c.Param("item_id"), string(c.QueryArgs().Peek("cursor")), limit)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// AddWorkItemComment handles POST /v1/items/:item_id/comments (HTTP-096, HTTP 201 Created).
func (h *Handler) AddWorkItemComment(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.items != nil, "Work item service") {
		return
	}
	var body struct {
		AuthorKind  string   `json:"author_kind"`
		AuthorBotID *string  `json:"author_bot_id"`
		Body        string   `json:"body"`
		Attachments []string `json:"attachments"`
	}
	if _, err := decodeStrictJSON(c.Request.Body(), &body); err != nil {
		mw.WriteError(c, err)
		return
	}
	resp, err := h.items.AddComment(ctx, c.Param("item_id"), botsvc.CreateWorkItemCommentInput{
		AuthorKind:  botsvc.WorkItemCommentAuthorKind(body.AuthorKind),
		AuthorBotID: body.AuthorBotID,
		Body:        body.Body,
		Attachments: body.Attachments,
	})
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, http.StatusCreated, resp)
}

// AddWorkItemDependency handles POST /v1/items/:item_id/dependencies (HTTP-097, HTTP 201 Created).
func (h *Handler) AddWorkItemDependency(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.items != nil, "Work item service") {
		return
	}
	var body struct {
		DependsOnItemID string `json:"depends_on_item_id"`
	}
	if _, err := decodeStrictJSON(c.Request.Body(), &body); err != nil {
		mw.WriteError(c, err)
		return
	}
	if strings.TrimSpace(body.DependsOnItemID) == "" {
		mw.WriteError(c, errno.ValidationError.WithMessage("depends_on_item_id is required."))
		return
	}
	resp, err := h.items.AddDependency(ctx, c.Param("item_id"), body.DependsOnItemID)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, http.StatusCreated, resp)
}

// RemoveWorkItemDependency handles DELETE /v1/items/:item_id/dependencies/:depends_on_item_id (HTTP-098, HTTP 204).
func (h *Handler) RemoveWorkItemDependency(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.items != nil, "Work item service") {
		return
	}
	if err := h.items.RemoveDependency(ctx, c.Param("item_id"), c.Param("depends_on_item_id")); err != nil {
		mw.WriteError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// AddWorkItemLink handles POST /v1/items/:item_id/links (HTTP-099, HTTP 201 Created).
func (h *Handler) AddWorkItemLink(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.items != nil, "Work item service") {
		return
	}
	var body struct {
		LinkKind    string  `json:"link_kind"`
		TargetRef   string  `json:"target_ref"`
		InboxItemID *string `json:"inbox_item_id"`
		Label       string  `json:"label"`
	}
	if _, err := decodeStrictJSON(c.Request.Body(), &body); err != nil {
		mw.WriteError(c, err)
		return
	}
	resp, err := h.items.AddLink(ctx, c.Param("item_id"), botsvc.CreateWorkItemLinkInput{
		LinkKind:    botsvc.WorkItemLinkKind(body.LinkKind),
		TargetRef:   body.TargetRef,
		InboxItemID: body.InboxItemID,
		Label:       body.Label,
	})
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, http.StatusCreated, resp)
}

// DeleteWorkItemLink handles DELETE /v1/items/:item_id/links/:link_id (HTTP-100, HTTP 204).
func (h *Handler) DeleteWorkItemLink(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.items != nil, "Work item service") {
		return
	}
	if err := h.items.DeleteLink(ctx, c.Param("item_id"), c.Param("link_id")); err != nil {
		mw.WriteError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// GetWorkItemAttachment streams a work item attachment with RFC 9110 Range
// semantics (200 OK / 206 Partial Content / 416 Range Not Satisfiable) directly
// over M1-B2a's os.OpenRoot AttachmentStore without mutating binary frames.
func (h *Handler) GetWorkItemAttachment(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.items != nil, "Work item service") {
		return
	}
	itemID, err := botsvc.ValidateSafeSegment(c.Param("item_id"), "item_id")
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	filename, err := botsvc.ValidateSafeSegment(c.Param("filename"), "filename")
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	if _, err := h.items.GetItem(ctx, itemID); err != nil {
		mw.WriteError(c, err)
		return
	}
	res, err := h.items.OpenAttachmentRange(ctx, itemID+"/"+filename, string(c.Request.Header.Peek("Range")))
	if err != nil {
		mw.WriteError(c, err)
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

func safeAttachmentContentType(contentType string) string {
	mediaType := normalizeAttachmentMediaType(contentType)
	if mediaType == "" || isActiveUnsafeMIME(mediaType) {
		return "application/octet-stream"
	}
	return contentType
}

func writeAttachmentRangeResponse(c *app.RequestContext, filename string, res *botsvc.AttachmentRangeResult) {
	effectiveCT := safeAttachmentContentType(res.ContentType)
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
	// Hertz's SetBodyStream streams res.Body directly and closes io.ReadCloser
	// upon response completion.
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
	if !isActiveUnsafeMIME(mediaType) {
		if _, ok := safeInlineAttachmentMIME[mediaType]; ok {
			disp = "inline"
		}
	}
	return fmt.Sprintf(`%s; filename="%s"`, disp, safeName)
}

package agentbridge

import (
	"context"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/consts"

	"github.com/LunaY77/ello/server/pkg/errno"
)

// SearchMemory handles POST /internal/v1/memory/search (INTERNAL-019).
func (h *Handler) SearchMemory(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	if h == nil || h.memory == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "MEMORY_PORT_UNAVAILABLE", "Memory backend port is not configured.", false, nil)
		return
	}
	var body struct {
		Query string `json:"query"`
		Limit *int   `json:"limit"`
		Scope string `json:"scope"`
	}
	if _, err := decodeStrictJSON(c.Request.Body(), &body); err != nil {
		writeDomainError(c, err)
		return
	}
	if strings.TrimSpace(body.Query) == "" || utf8.RuneCountInString(body.Query) > 2000 {
		writeDomainError(c, errno.ValidationError.WithMessage("query length must be between 1 and 2000 characters."))
		return
	}
	limit := 10
	if body.Limit != nil {
		if *body.Limit < 1 || *body.Limit > 50 {
			writeDomainError(c, errno.ValidationError.WithMessage("limit must be between 1 and 50."))
			return
		}
		limit = *body.Limit
	}
	res, err := h.memory.InternalSearch(ctx, scope.BotID, scope.ProjectID, body.Query, limit, body.Scope)
	if err != nil {
		writeDomainError(c, err)
		return
	}
	for i := range res.Items {
		res.Items[i].Description = h.redactText(res.Items[i].Description)
	}
	writeJSON(c, consts.StatusOK, res)
}

// ReadMemory handles POST /internal/v1/memory/read (INTERNAL-018).
func (h *Handler) ReadMemory(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	if h == nil || h.memory == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "MEMORY_PORT_UNAVAILABLE", "Memory backend port is not configured.", false, nil)
		return
	}
	var body struct {
		Topic string `json:"topic"`
		Scope string `json:"scope"`
	}
	if _, err := decodeStrictJSON(c.Request.Body(), &body); err != nil {
		writeDomainError(c, err)
		return
	}
	if strings.TrimSpace(body.Topic) == "" || utf8.RuneCountInString(body.Topic) > 256 {
		writeDomainError(c, errno.ValidationError.WithMessage("topic length must be between 1 and 256 characters."))
		return
	}
	res, err := h.memory.InternalRead(ctx, scope.BotID, scope.ProjectID, body.Topic, body.Scope)
	if err != nil {
		writeDomainError(c, err)
		return
	}
	res.Data = h.redactStringMap(res.Data)
	writeJSON(c, consts.StatusOK, res)
}

// WriteMemory handles POST /internal/v1/memory/write (INTERNAL-020).
func (h *Handler) WriteMemory(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	if h == nil || h.memory == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "MEMORY_PORT_UNAVAILABLE", "Memory backend port is not configured.", false, nil)
		return
	}
	var body struct {
		Topic            string  `json:"topic"`
		Content          string  `json:"content"`
		ExpectedRevision *string `json:"expected_revision"`
		Scope            string  `json:"scope"`
	}
	raw, err := decodeStrictJSON(c.Request.Body(), &body)
	if err != nil {
		writeDomainError(c, err)
		return
	}
	if strings.TrimSpace(body.Topic) == "" || utf8.RuneCountInString(body.Topic) > 256 || !hasRawField(raw, "content") {
		writeDomainError(c, errno.ValidationError.WithMessage("topic (1..256 chars) and content are required."))
		return
	}
	if body.ExpectedRevision != nil && strings.TrimSpace(*body.ExpectedRevision) == "" {
		writeDomainError(c, errno.ValidationError.WithMessage("expected_revision must not be empty when provided."))
		return
	}
	res, err := h.memory.InternalWrite(ctx, scope.BotID, scope.ProjectID, body.Topic, body.Content, body.ExpectedRevision, body.Scope)
	if err != nil {
		writeDomainError(c, err)
		return
	}
	res.Data = h.redactStringMap(res.Data)
	writeJSON(c, consts.StatusOK, res)
}

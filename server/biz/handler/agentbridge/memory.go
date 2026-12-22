package agentbridge

import (
	"context"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/cloudwego/hertz/pkg/app"

	bridgemodel "github.com/LunaY77/ello/server/biz/model/agentbridge"
	"github.com/LunaY77/ello/server/biz/pack"
	botmemory "github.com/LunaY77/ello/server/biz/service/bot/memory"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// SearchMemory handles POST /internal/v1/memory/search.
func (h *Handler) SearchMemory(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	if h == nil || h.memory == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "MEMORY_PORT_UNAVAILABLE", "Memory backend port is not configured.", false, nil)
		return
	}
	var req bridgemodel.MemorySearchRequest
	if err := pack.Bind(c, &req); err != nil {
		WriteDomainError(c, err)
		return
	}
	query := req.GetQuery()
	if strings.TrimSpace(query) == "" || utf8.RuneCountInString(query) > 2000 {
		WriteDomainError(c, errno.ValidationError.WithMessage("query length must be between 1 and 2000 characters."))
		return
	}
	limit, err := boundedInt("limit", req.Limit, 10, 1, 50)
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	res, err := h.memory.InternalSearch(ctx, scope.BotID, scope.ProjectID, query, limit, req.GetScope())
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	for i := range res.Items {
		res.Items[i].Description = h.redactText(res.Items[i].Description)
	}
	for i := range res.Hits {
		res.Hits[i].Snippet = h.redactText(res.Hits[i].Snippet)
	}
	pack.OK(c, res)
}

// ReadMemory handles POST /internal/v1/memory/read.
func (h *Handler) ReadMemory(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	if h == nil || h.memory == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "MEMORY_PORT_UNAVAILABLE", "Memory backend port is not configured.", false, nil)
		return
	}
	var req bridgemodel.InternalMemoryReadRequest
	if err := pack.Bind(c, &req); err != nil {
		WriteDomainError(c, err)
		return
	}
	topic := req.GetTopic()
	if strings.TrimSpace(topic) == "" || utf8.RuneCountInString(topic) > 64 {
		WriteDomainError(c, errno.ValidationError.WithMessage(
			"topic must be 1-64 characters matching [a-z0-9_-] (no .md suffix). "+botmemory.TopicNameRuleHint,
		).WithDetails(map[string]string{
			"field":      "topic",
			"usage_hint": botmemory.TopicNameUsageHint,
		}))
		return
	}
	res, err := h.memory.InternalRead(ctx, scope.BotID, scope.ProjectID, topic, req.GetScope())
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	res.Redact(h.redactText)
	pack.OK(c, res)
}

// WriteMemory handles POST /internal/v1/memory/write.
func (h *Handler) WriteMemory(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	if h == nil || h.memory == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "MEMORY_PORT_UNAVAILABLE", "Memory backend port is not configured.", false, nil)
		return
	}
	var req bridgemodel.InternalMemoryWriteRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	topic := req.GetTopic()
	if strings.TrimSpace(topic) == "" || utf8.RuneCountInString(topic) > 64 || !fields.Has("content") || fields.IsNull("content") {
		WriteDomainError(c, errno.ValidationError.WithMessage(
			"topic (1-64 chars matching [a-z0-9_-], no .md suffix) and content are required. "+botmemory.TopicNameRuleHint,
		).WithDetails(map[string]string{
			"field":      "topic",
			"usage_hint": botmemory.TopicNameUsageHint,
		}))
		return
	}
	if req.ExpectedRevision != nil && strings.TrimSpace(*req.ExpectedRevision) == "" {
		WriteDomainError(c, errno.ValidationError.WithMessage("expected_revision must not be empty when provided."))
		return
	}
	res, err := h.memory.InternalWrite(ctx, scope.BotID, scope.ProjectID, topic, req.GetContent(), req.ExpectedRevision, req.GetScope())
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	res.Redact(h.redactText)
	pack.OK(c, res)
}

// ListMemory handles GET /internal/v1/memory, returning paginated memory topics
// visible to the calling Run in bot or project scope.
func (h *Handler) ListMemory(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	if h == nil || h.memory == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "MEMORY_PORT_UNAVAILABLE", "Memory backend port is not configured.", false, nil)
		return
	}
	var req bridgemodel.InternalMemoryListRequest
	if err := pack.Bind(c, &req); err != nil {
		WriteDomainError(c, err)
		return
	}
	limit, err := boundedInt("limit", req.Limit, 50, 1, 200)
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	res, err := h.memory.InternalList(ctx, scope.BotID, scope.ProjectID, req.GetScope(), req.GetCursor(), limit)
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	for i := range res.Items {
		res.Items[i].Description = h.redactText(res.Items[i].Description)
	}
	pack.OK(c, res)
}

// DeleteMemory handles POST /internal/v1/memory/delete, removing a memory topic
// in bot or project scope with optional expected_revision CAS.
func (h *Handler) DeleteMemory(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	if h == nil || h.memory == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "MEMORY_PORT_UNAVAILABLE", "Memory backend port is not configured.", false, nil)
		return
	}
	var req bridgemodel.InternalMemoryDeleteRequest
	if err := pack.Bind(c, &req); err != nil {
		WriteDomainError(c, err)
		return
	}
	topic := req.GetTopic()
	if strings.TrimSpace(topic) == "" || utf8.RuneCountInString(topic) > 64 {
		WriteDomainError(c, errno.ValidationError.WithMessage(
			"topic must be 1-64 characters matching [a-z0-9_-] (no .md suffix). "+botmemory.TopicNameRuleHint,
		).WithDetails(map[string]string{
			"field":      "topic",
			"usage_hint": botmemory.TopicNameUsageHint,
		}))
		return
	}
	if req.ExpectedRevision != nil && strings.TrimSpace(*req.ExpectedRevision) == "" {
		WriteDomainError(c, errno.ValidationError.WithMessage("expected_revision must not be empty when provided."))
		return
	}
	res, err := h.memory.InternalDelete(ctx, scope.BotID, scope.ProjectID, topic, req.ExpectedRevision, req.GetScope())
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	pack.OK(c, res)
}

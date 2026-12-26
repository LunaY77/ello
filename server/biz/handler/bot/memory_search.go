package bot

import (
	"context"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	botmodel "github.com/LunaY77/ello/server/biz/model/public/bot"
	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/biz/service/bot/memory"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// SearchPublicMemory handles POST /v1/memory/search.
// RoleAgentRun callers are strictly confined to their own Bot and authorized
// projects; local_admin and ui_client callers specify bot_id or project_id
// matching the requested scope.
func (h *Handler) SearchPublicMemory(ctx context.Context, c *app.RequestContext) {
	var req botmodel.PublicMemorySearchRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	limit, err := boundedInt("limit", req.Limit, 10, 1, 50)
	if err != nil {
		pack.Error(c, err)
		return
	}

	rawScope := strings.TrimSpace(req.GetScope())
	var (
		botID     string
		projectID *string
	)
	if scope, isAgent := resolveAgentRunScope(ctx, c); isAgent {
		if scope == nil {
			pack.Error(c, errno.Forbidden.WithMessage("Authenticated agent run scope is required."))
			return
		}
		if req.BotId != nil && strings.TrimSpace(*req.BotId) != "" && strings.TrimSpace(*req.BotId) != scope.BotID {
			pack.Error(c, errno.Forbidden.WithMessage("Agent run callers may not search another Bot's memory."))
			return
		}
		botID = scope.BotID
		projectID = scope.ProjectID
		if req.ProjectId != nil && strings.TrimSpace(*req.ProjectId) != "" {
			pid := strings.TrimSpace(*req.ProjectId)
			if err := h.checkAgentProjectVisible(ctx, scope, pid); err != nil {
				pack.Error(c, err)
				return
			}
			projectID = &pid
		}
	} else {
		if req.BotId != nil {
			botID = strings.TrimSpace(*req.BotId)
		}
		if req.ProjectId != nil && strings.TrimSpace(*req.ProjectId) != "" {
			pid := strings.TrimSpace(*req.ProjectId)
			projectID = &pid
		}
		if rawScope == "" {
			if projectID != nil && botID == "" {
				rawScope = "project"
			} else {
				rawScope = "bot"
			}
		}
		if rawScope == "bot" && botID == "" {
			pack.Error(c, errno.ValidationError.WithMessage("bot_id is required when searching bot memory scope."))
			return
		}
	}

	res, err := h.memory.InternalSearch(ctx, botID, projectID, req.GetQuery(), limit, rawScope)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, h.toPublicMemorySearchResponse(res))
}

func (h *Handler) toPublicMemorySearchResponse(res *memory.InternalSearchResult) *botmodel.PublicMemorySearchResponse {
	items := make([]*botmodel.PublicMemorySearchItem, 0, len(res.Items))
	for _, it := range res.Items {
		desc := it.Description
		if h.redactor != nil {
			desc = h.redactor.RedactText(desc)
		}
		items = append(items, &botmodel.PublicMemorySearchItem{
			Topic:       it.Topic,
			Description: desc,
			Type:        it.Type,
			Revision:    it.Revision,
			Uri:         it.URI,
			Scope:       it.Scope,
		})
	}
	hits := make([]*botmodel.PublicMemorySearchHit, 0, len(res.Hits))
	for _, hit := range res.Hits {
		snippet := hit.Snippet
		if h.redactor != nil {
			snippet = h.redactor.RedactText(snippet)
		}
		hits = append(hits, &botmodel.PublicMemorySearchHit{
			Path:    hit.Path,
			Snippet: snippet,
			Score:   hit.Score,
		})
	}
	return &botmodel.PublicMemorySearchResponse{
		Ok:    true,
		Scope: res.Scope,
		Items: items,
		Hits:  hits,
	}
}

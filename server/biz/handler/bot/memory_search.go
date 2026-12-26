package bot

import (
	"context"

	"github.com/cloudwego/hertz/pkg/app"

	botmodel "github.com/LunaY77/ello/server/biz/model/public/bot"
	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/biz/service/bot/memory"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
)

// SearchPublicMemory handles POST /v1/memory/search.
// RoleAgentRun callers are strictly confined to their own Bot and authorized
// projects; operator callers specify bot_id or project_id matching the scope.
func (h *Handler) SearchPublicMemory(ctx context.Context, c *app.RequestContext) {
	pack.RunJSON(ctx, c, func(ctx context.Context, c *app.RequestContext, req *botmodel.PublicMemorySearchRequest) (*botmodel.PublicMemorySearchResponse, error) {
		scope, _, err := callerAgentScope(ctx, c)
		if err != nil {
			return nil, err
		}
		res, err := h.memory.PublicSearch(ctx, h.buildPublicSearchInput(req, scope))
		if err != nil {
			return nil, err
		}
		return h.toPublicMemorySearchResponse(res), nil
	})
}

func (h *Handler) buildPublicSearchInput(
	req *botmodel.PublicMemorySearchRequest,
	scope *workitem.InternalCallerScope,
) memory.PublicSearchInput {
	in := memory.PublicSearchInput{
		Query:     req.GetQuery(),
		Limit:     intOrDefault(req.Limit, 10),
		Scope:     trimmed(req.GetScope()),
		BotID:     trimmed(req.GetBotId()),
		ProjectID: trimmed(req.GetProjectId()),
	}
	if scope != nil {
		in.IsAgentCaller = true
		in.CallerBotID = scope.BotID
		in.CallerProject = scope.ProjectID
		in.CheckProjectOK = func(ctx context.Context, pid string) error {
			return h.checkAgentProjectVisible(ctx, scope, pid)
		}
	}
	return in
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

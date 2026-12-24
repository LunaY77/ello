// Package bot implements thin Hertz HTTP handlers for the public Bot, Folder,
// Memory, WorkItem (+Range attachment streaming), and Inbox control-plane
// routes. Handlers bind IDL DTOs via biz/pack, delegate to biz/service/bot,
// and write canonical errors without ever importing biz/dal.
package bot

import (
	"context"
	"fmt"

	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/bot/memory"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// OfferResolver delegates kind="bot_offer" Inbox card resolution to the
// unified session Bot Offer single-WriteTx state machine.
type OfferResolver interface {
	ResolveBotOfferByID(ctx context.Context, offerID string, req sessionsvc.ResolveBotOfferRequest) (*sessionsvc.ResolveBotOfferResponse, error)
}

// Handler wires public Bot, Folder, Memory, WorkItem (+Range), and Inbox
// endpoints to their corresponding biz/service/bot domain services via
// explicit constructor injection.
type Handler struct {
	bots      *botsvc.Service
	folders   *botsvc.FolderService
	memory    *memory.Service
	items     *workitem.Service
	inbox     *inbox.Service
	waiters   *inbox.AskWaiterRegistry
	botOffers OfferResolver
}

// SetBotOfferResolver attaches an optional OfferResolver so
// POST /v1/inbox/:item_id/resolve handles kind="bot_offer" atomically.
func (h *Handler) SetBotOfferResolver(resolver OfferResolver) {
	if h != nil {
		h.botOffers = resolver
	}
}

// NewHandler constructs a thin public Bot control-plane Handler.
func NewHandler(
	bots *botsvc.Service,
	folders *botsvc.FolderService,
	memSvc *memory.Service,
	items *workitem.Service,
	inboxSvc *inbox.Service,
	waiters *inbox.AskWaiterRegistry,
) *Handler {
	return &Handler{
		bots:    bots,
		folders: folders,
		memory:  memSvc,
		items:   items,
		inbox:   inboxSvc,
		waiters: waiters,
	}
}

func boundedInt(name string, raw *int32, defaultVal, minVal, maxVal int) (int, error) {
	if raw == nil {
		return defaultVal, nil
	}
	v := int(*raw)
	if v < minVal || v > maxVal {
		return 0, errno.ValidationError.WithMessage(
			fmt.Sprintf("%s must be an integer between %d and %d.", name, minVal, maxVal),
		)
	}
	return v, nil
}

func nonEmptyPtr(val string) *string {
	if val == "" {
		return nil
	}
	return &val
}

func boolOrDefault(val *bool, defaultVal bool) bool {
	if val == nil {
		return defaultVal
	}
	return *val
}

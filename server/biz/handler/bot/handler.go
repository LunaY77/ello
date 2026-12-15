// Package bot implements thin Hertz HTTP handlers for the public Bot, Folder,
// Memory, WorkItem (+Range attachment streaming), and Inbox control-plane
// routes. Handlers bind IDL DTOs via biz/pack, delegate to biz/service/bot,
// and write canonical errors without ever importing biz/dal.
package bot

import (
	"fmt"

	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// Handler wires public Bot, Folder, Memory, WorkItem (+Range), and Inbox
// endpoints to their corresponding biz/service/bot domain services via
// explicit constructor injection.
type Handler struct {
	bots    *botsvc.Service
	folders *botsvc.FolderService
	memory  *botsvc.MemoryService
	items   *botsvc.WorkItemService
	inbox   *botsvc.InboxService
	waiters *botsvc.AskWaiterRegistry
}

// NewHandler constructs a thin public Bot control-plane Handler.
func NewHandler(
	bots *botsvc.Service,
	folders *botsvc.FolderService,
	memory *botsvc.MemoryService,
	items *botsvc.WorkItemService,
	inbox *botsvc.InboxService,
	waiters *botsvc.AskWaiterRegistry,
) *Handler {
	return &Handler{
		bots:    bots,
		folders: folders,
		memory:  memory,
		items:   items,
		inbox:   inbox,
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

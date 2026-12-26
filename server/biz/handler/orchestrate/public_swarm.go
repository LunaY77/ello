package orchestrate

import (
	"context"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	orchmodel "github.com/LunaY77/ello/server/biz/model/public/orchestrate"
	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/mailbox"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/swarm"
)

// ListSwarmTasks handles GET /v1/swarms/:swarm_id/tasks.
func (h *Handler) ListSwarmTasks(ctx context.Context, c *app.RequestContext) {
	if err := h.requireSwarm("Swarm service is not configured."); err != nil {
		pack.Error(c, err)
		return
	}
	pack.RunJSON(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *orchmodel.ListSwarmTasksRequest) (*swarm.TaskListResponse, error) {
		var statusPtr *swarm.TaskStatus
		if s := strings.TrimSpace(req.GetStatus()); s != "" {
			st := swarm.TaskStatus(s)
			statusPtr = &st
		}
		return h.swarm.ListTasks(ctx, swarm.ListSwarmTasksInput{
			SwarmID: req.GetSwarmId(),
			Status:  statusPtr,
			Cursor:  req.GetCursor(),
			Limit:   intOrDefault(req.Limit, 50),
		})
	})
}

// ListSwarmMessages handles GET /v1/swarms/:swarm_id/messages.
func (h *Handler) ListSwarmMessages(ctx context.Context, c *app.RequestContext) {
	if err := h.requireMailbox(); err != nil {
		pack.Error(c, err)
		return
	}
	pack.RunJSON(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *orchmodel.ListSwarmMessagesRequest) (*mailbox.SwarmMessageListResponse, error) {
		var kindPtr *mailbox.BotMessageKind
		if k := strings.TrimSpace(req.GetKind()); k != "" {
			val := mailbox.BotMessageKind(k)
			kindPtr = &val
		}
		var statusPtr *mailbox.BotMessageStatus
		if s := strings.TrimSpace(req.GetStatus()); s != "" {
			val := mailbox.BotMessageStatus(s)
			statusPtr = &val
		}
		return h.mailbox.ListMessages(ctx, mailbox.ListSwarmMessagesInput{
			SwarmID:  req.GetSwarmId(),
			ThreadID: req.ThreadId,
			Kind:     kindPtr,
			Status:   statusPtr,
			Cursor:   req.GetCursor(),
			Limit:    intOrDefault(req.Limit, 50),
		})
	})
}

func isValidPublicSwarmTaskStatus(st swarm.TaskStatus) bool {
	switch st {
	case swarm.SwarmTaskPending, swarm.SwarmTaskRunning, swarm.SwarmTaskBlocked,
		swarm.SwarmTaskCompleted, swarm.SwarmTaskFailed, swarm.SwarmTaskCancelled:
		return true
	default:
		return false
	}
}

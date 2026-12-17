package orchestrate

import (
	"context"
	"fmt"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	orchmodel "github.com/LunaY77/ello/server/biz/model/public/orchestrate"
	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/mailbox"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/swarm"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// ListSwarmTasks handles GET /v1/swarms/:swarm_id/tasks.
func (h *Handler) ListSwarmTasks(ctx context.Context, c *app.RequestContext) {
	if h.swarm == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Swarm service is not configured."))
		return
	}
	var req orchmodel.ListSwarmTasksRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	limit, err := validatePageLimit32(req.Limit, 50, 200)
	if err != nil {
		pack.Error(c, err)
		return
	}
	var statusPtr *swarm.TaskStatus
	if req.Status != nil && strings.TrimSpace(*req.Status) != "" {
		st := swarm.TaskStatus(strings.TrimSpace(*req.Status))
		if !isValidPublicSwarmTaskStatus(st) {
			pack.Error(c, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid swarm task status %q.", *req.Status)))
			return
		}
		statusPtr = &st
	}
	resp, err := h.swarm.ListTasks(ctx, swarm.ListSwarmTasksInput{
		SwarmID: req.GetSwarmId(),
		Status:  statusPtr,
		Cursor:  req.GetCursor(),
		Limit:   limit,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// ListSwarmMessages handles GET /v1/swarms/:swarm_id/messages.
func (h *Handler) ListSwarmMessages(ctx context.Context, c *app.RequestContext) {
	if h.mailbox == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Mailbox service is not configured."))
		return
	}
	var req orchmodel.ListSwarmMessagesRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	limit, err := validatePageLimit32(req.Limit, 50, 200)
	if err != nil {
		pack.Error(c, err)
		return
	}
	var kindPtr *mailbox.BotMessageKind
	if req.Kind != nil && strings.TrimSpace(*req.Kind) != "" {
		k := mailbox.BotMessageKind(strings.TrimSpace(*req.Kind))
		kindPtr = &k
	}
	var statusPtr *mailbox.BotMessageStatus
	if req.Status != nil && strings.TrimSpace(*req.Status) != "" {
		st := mailbox.BotMessageStatus(strings.TrimSpace(*req.Status))
		statusPtr = &st
	}
	resp, err := h.mailbox.ListMessages(ctx, mailbox.ListSwarmMessagesInput{
		SwarmID:  req.GetSwarmId(),
		ThreadID: req.ThreadId,
		Kind:     kindPtr,
		Status:   statusPtr,
		Cursor:   req.GetCursor(),
		Limit:    limit,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

func isValidPublicSwarmTaskStatus(st swarm.TaskStatus) bool {
	switch st {
	case swarm.SwarmTaskPending, swarm.SwarmTaskReady, swarm.SwarmTaskRunning,
		swarm.SwarmTaskAwaitingVerification, swarm.SwarmTaskBlocked,
		swarm.SwarmTaskCompleted, swarm.SwarmTaskFailed, swarm.SwarmTaskCancelled:
		return true
	default:
		return false
	}
}

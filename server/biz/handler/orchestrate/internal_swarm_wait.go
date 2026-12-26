package orchestrate

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	bridgemodel "github.com/LunaY77/ello/server/biz/model/orchestratebridge"
	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/swarm"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// InternalSwarmWait handles POST /internal/v1/swarm/wait.
func (h *Handler) InternalSwarmWait(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.swarm == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "SWARM_PORT_UNAVAILABLE", "Swarm service port is not configured.", false, nil)
		return
	}
	var req bridgemodel.InternalSwarmWaitRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "task_id", "until", "timeout_seconds"); err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	taskID := strings.TrimSpace(req.GetTaskId())
	if taskID == "" {
		h.writeInternalDomainError(ctx, c, errno.ValidationError.WithMessage("task_id is required."))
		return
	}
	untilRaw := ""
	if req.Until != nil {
		untilRaw = strings.TrimSpace(*req.Until)
	}
	until, err := swarm.ParseWaitUntilMode(untilRaw)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	var timeout time.Duration
	if req.TimeoutSeconds != nil {
		if *req.TimeoutSeconds <= 0 || *req.TimeoutSeconds > 3600 {
			h.writeInternalDomainError(ctx, c, errno.ValidationError.WithMessage("timeout_seconds must be > 0 and <= 3600."))
			return
		}
		timeout = time.Duration(*req.TimeoutSeconds * float64(time.Second))
	}
	scopedSwarm, err := resolveScopedSwarmID(scope, req.SwarmId)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	runID := scope.RunID
	res, err := h.swarm.Wait(ctx, swarm.WaitTaskInput{
		TaskID:          taskID,
		Until:           until,
		Timeout:         timeout,
		CallerSessionID: scope.SessionID,
		CallerBotID:     scope.BotID,
		CallerRunID:     &runID,
		ExpectedSwarmID: optionalStringPtr(scopedSwarm),
	})
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	pack.OK(c, InternalSwarmWaitResponse{
		OK:                      true,
		TaskID:                  res.TaskID,
		Status:                  res.Status,
		WaitStatus:              res.WaitStatus,
		Until:                   res.Until,
		MatchedUntil:            res.MatchedUntil,
		TimedOut:                res.TimedOut,
		Task:                    res.Task,
		InlineConsumedMessageID: res.InlineConsumedMessageID,
	})
}

// InternalDelegateWait handles POST /internal/v1/delegate/wait.
func (h *Handler) InternalDelegateWait(ctx context.Context, c *app.RequestContext) {
	h.InternalSwarmWait(ctx, c)
}

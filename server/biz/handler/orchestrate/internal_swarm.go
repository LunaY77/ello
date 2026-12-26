package orchestrate

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	bridgemodel "github.com/LunaY77/ello/server/biz/model/orchestratebridge"
	"github.com/LunaY77/ello/server/biz/pack"
	orchports "github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/swarm"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// InternalDelegateStart handles POST /internal/v1/delegate/start.
func (h *Handler) InternalDelegateStart(ctx context.Context, c *app.RequestContext) {
	h.InternalSwarmSpawn(ctx, c)
}

// InternalSwarmSpawn handles POST /internal/v1/swarm/spawn.
func (h *Handler) InternalSwarmSpawn(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.swarm == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "SWARM_PORT_UNAVAILABLE", "Delegation service port is not configured.", false, nil)
		return
	}
	var req bridgemodel.InternalSwarmSpawnRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError,
		"spec", "worktree_mode", "max_attempts", "items", "dispatch_run",
	); err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	if err := validateStrictSwarmSpawnItems(fields); err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}

	hasBatch := len(req.GetItems()) > 0
	hasSingle := req.To != nil || req.Title != nil
	if hasBatch && hasSingle {
		h.writeInternalDomainError(ctx, c, errno.ValidationError.WithMessage("Provide either single ('to'+'title') or batch 'items', not both."))
		return
	}
	if !hasBatch && (req.To == nil || req.Title == nil) {
		h.writeInternalDomainError(ctx, c, errno.ValidationError.WithMessage("Single delegation requires both 'to' and 'title', or provide non-empty 'items'."))
		return
	}
	scopedSwarm, err := resolveScopedSwarmID(scope, req.SwarmId)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	req.SwarmId = optionalStringPtr(scopedSwarm)

	waitTimeout, err := parseOptionalTimeoutSeconds(req.WaitTimeoutSeconds)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	dispatchRun := true
	if req.DispatchRun != nil {
		dispatchRun = *req.DispatchRun
	}
	tp, ts := extractTraceHeaders(c, req.Traceparent, req.Tracestate)
	if hasBatch {
		h.handleSwarmSpawnBatch(ctx, c, scope, &req, waitTimeout, tp, ts, dispatchRun)
		return
	}
	h.handleSwarmSpawnSingle(ctx, c, scope, &req, waitTimeout, tp, ts, dispatchRun)
}

func (h *Handler) handleSwarmSpawnBatch(
	ctx context.Context,
	c *app.RequestContext,
	scope *orchports.CallerScope,
	req *bridgemodel.InternalSwarmSpawnRequest,
	waitTimeout time.Duration,
	tp, ts *string,
	dispatchRun bool,
) {
	items := req.GetItems()
	specs := make([]swarm.SpawnSpec, len(items))
	for i, item := range items {
		if item == nil {
			h.writeInternalDomainError(ctx, c, errno.ValidationError.WithMessage(fmt.Sprintf("items[%d] must be a non-null JSON object.", i)))
			return
		}
		wtMode, err := parseWorktreeMode(item.GetWorktreeMode())
		if err != nil {
			h.writeInternalDomainError(ctx, c, err)
			return
		}
		specRaw, err := structToRawJSON(item.GetSpec())
		if err != nil {
			h.writeInternalDomainError(ctx, c, err)
			return
		}
		specs[i] = swarm.SpawnSpec{
			To:             item.GetTo(),
			Title:          item.GetTitle(),
			Spec:           specRaw,
			WorktreeID:     item.WorktreeId,
			WorktreeMode:   wtMode,
			WorkItemID:     item.WorkItemId,
			HarnessID:      item.HarnessId,
			Model:          item.Model,
			ThinkingEffort: item.ThinkingEffort,
			MaxAttempts:    item.GetMaxAttempts(),
		}
	}
	results, err := h.swarm.SpawnBatch(ctx, swarm.SpawnBatchInput{
		CoordinatorSessionID: scope.SessionID,
		CoordinatorBotID:     scope.BotID,
		SwarmID:              req.SwarmId,
		Items:                specs,
		WaitTimeout:          waitTimeout,
		WaitNote:             req.WaitNote,
		Traceparent:          tp,
		Tracestate:           ts,
		DispatchRun:          dispatchRun,
	})
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	resolvedSwarm := derefTrimmed(req.SwarmId)
	if len(results) > 0 {
		resolvedSwarm = results[0].Task.SwarmID
	}
	pack.OK(c, InternalSwarmSpawnResponse{OK: true, SwarmID: resolvedSwarm, Items: results})
}

func (h *Handler) handleSwarmSpawnSingle(
	ctx context.Context,
	c *app.RequestContext,
	scope *orchports.CallerScope,
	req *bridgemodel.InternalSwarmSpawnRequest,
	waitTimeout time.Duration,
	tp, ts *string,
	dispatchRun bool,
) {
	wtMode, err := parseWorktreeMode(req.GetWorktreeMode())
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	specRaw, err := structToRawJSON(req.GetSpec())
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	res, err := h.swarm.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: scope.SessionID,
		CoordinatorBotID:     scope.BotID,
		SwarmID:              req.SwarmId,
		Spec: swarm.SpawnSpec{
			To:             *req.To,
			Title:          *req.Title,
			Spec:           specRaw,
			WorktreeID:     req.WorktreeId,
			WorktreeMode:   wtMode,
			WorkItemID:     req.WorkItemId,
			HarnessID:      req.HarnessId,
			Model:          req.Model,
			ThinkingEffort: req.ThinkingEffort,
			MaxAttempts:    req.GetMaxAttempts(),
		},
		WaitTimeout: waitTimeout,
		WaitNote:    req.WaitNote,
		Traceparent: tp,
		Tracestate:  ts,
		DispatchRun: dispatchRun,
	})
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	taskCopy := res.Task
	dispCopy := res.Dispatch
	pack.OK(c, InternalSwarmSpawnResponse{
		OK:               true,
		SwarmID:          res.Task.SwarmID,
		Items:            []swarm.SpawnResult{*res},
		Task:             &taskCopy,
		Dispatch:         &dispCopy,
		SessionReuseMode: res.SessionReuseMode,
		EventWaitID:      res.EventWaitID,
	})
}

// InternalDelegateStatus handles POST /internal/v1/delegate/status.
func (h *Handler) InternalDelegateStatus(ctx context.Context, c *app.RequestContext) {
	h.InternalSwarmStatus(ctx, c)
}

// InternalSwarmStatus handles POST /internal/v1/swarm/status.
func (h *Handler) InternalSwarmStatus(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.swarm == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "SWARM_PORT_UNAVAILABLE", "Delegation service port is not configured.", false, nil)
		return
	}
	var req bridgemodel.InternalSwarmStatusRequest
	fields, err := bindStrictOptionalObject(c, &req)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "limit"); err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	limit, err := validatePageLimit32(req.Limit, 100, 200)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	var statusPtr *swarm.TaskStatus
	if req.Status != nil && strings.TrimSpace(*req.Status) != "" {
		st := swarm.TaskStatus(strings.TrimSpace(*req.Status))
		if !isValidPublicSwarmTaskStatus(st) {
			h.writeInternalDomainError(ctx, c, errno.ValidationError.WithMessage("Invalid task status."))
			return
		}
		statusPtr = &st
	}
	scopedSwarm, err := resolveScopedSwarmID(scope, req.SwarmId)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	snap, err := h.swarm.Status(ctx, swarm.StatusInput{
		SwarmID:         optionalStringPtr(scopedSwarm),
		TaskID:          req.TaskId,
		CallerSessionID: scope.SessionID,
		CallerBotID:     scope.BotID,
		ExpectedSwarmID: scope.SwarmID,
		Status:          statusPtr,
		Limit:           limit,
	})
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	pack.OK(c, InternalSwarmStatusResponse{
		OK:             true,
		SwarmID:        snap.SwarmID,
		Tasks:          snap.Tasks,
		Dispatches:     snap.Dispatches,
		CountsByStatus: snap.CountsByStatus,
	})
}

// InternalDelegateFollowup handles POST /internal/v1/delegate/followup.
func (h *Handler) InternalDelegateFollowup(ctx context.Context, c *app.RequestContext) {
	h.handleFollowupOrReassign(ctx, c, true)
}

// InternalSwarmReassign handles POST /internal/v1/swarm/reassign.
func (h *Handler) InternalSwarmReassign(ctx context.Context, c *app.RequestContext) {
	h.handleFollowupOrReassign(ctx, c, false)
}

func (h *Handler) handleFollowupOrReassign(ctx context.Context, c *app.RequestContext, isFollowup bool) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.swarm == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "SWARM_PORT_UNAVAILABLE", "Delegation service port is not configured.", false, nil)
		return
	}
	var req bridgemodel.InternalSwarmReassignRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "task_id", "dispatch_run", "fresh"); err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	if strings.TrimSpace(req.GetTaskId()) == "" {
		h.writeInternalDomainError(ctx, c, errno.ValidationError.WithMessage("task_id is required."))
		return
	}
	if !isFollowup && strings.TrimSpace(req.GetTo()) == "" {
		h.writeInternalDomainError(ctx, c, errno.ValidationError.WithMessage("task_id and to are required."))
		return
	}
	scopedSwarm, err := resolveScopedSwarmID(scope, req.SwarmId)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	waitTimeout, err := parseOptionalTimeoutSeconds(req.WaitTimeoutSeconds)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	dispatchRun := true
	if req.DispatchRun != nil {
		dispatchRun = *req.DispatchRun
	}
	instruction := req.Instruction
	if instruction == nil {
		instruction = req.Reason
	}
	tp, ts := extractTraceHeaders(c, req.Traceparent, req.Tracestate)

	var res *swarm.SpawnResult
	if isFollowup {
		res, err = h.swarm.Followup(ctx, swarm.FollowupTaskInput{
			TaskID:          req.GetTaskId(),
			To:              req.GetTo(),
			CallerSessionID: scope.SessionID,
			CallerBotID:     scope.BotID,
			ExpectedSwarmID: optionalStringPtr(scopedSwarm),
			Instruction:     instruction,
			Fresh:           req.GetFresh(),
			WorktreeID:      req.WorktreeId,
			HarnessID:       req.HarnessId,
			Model:           req.Model,
			ThinkingEffort:  req.ThinkingEffort,
			WaitTimeout:     waitTimeout,
			WaitNote:        req.WaitNote,
			Traceparent:     tp,
			Tracestate:      ts,
			DispatchRun:     dispatchRun,
		})
	} else {
		res, err = h.swarm.Reassign(ctx, swarm.ReassignTaskInput{
			TaskID:          req.GetTaskId(),
			To:              req.GetTo(),
			CallerSessionID: scope.SessionID,
			CallerBotID:     scope.BotID,
			ExpectedSwarmID: optionalStringPtr(scopedSwarm),
			WorktreeID:      req.WorktreeId,
			Reason:          instruction,
			Fresh:           req.GetFresh(),
			HarnessID:       req.HarnessId,
			Model:           req.Model,
			ThinkingEffort:  req.ThinkingEffort,
			WaitTimeout:     waitTimeout,
			WaitNote:        req.WaitNote,
			Traceparent:     tp,
			Tracestate:      ts,
			DispatchRun:     dispatchRun,
		})
	}
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	pack.OK(c, InternalSwarmReassignResponse{
		OK:                  true,
		Task:                res.Task,
		Dispatch:            res.Dispatch,
		WokeRunID:           res.WokeRunID,
		DeliveryDisposition: res.DeliveryDisposition,
		SessionReuseMode:    res.SessionReuseMode,
		EventWaitID:         res.EventWaitID,
	})
}

// InternalDelegateDone handles POST /internal/v1/delegate/done.
func (h *Handler) InternalDelegateDone(ctx context.Context, c *app.RequestContext) {
	h.InternalSwarmComplete(ctx, c)
}

// InternalSwarmComplete handles POST /internal/v1/swarm/complete.
func (h *Handler) InternalSwarmComplete(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.swarm == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "SWARM_PORT_UNAVAILABLE", "Delegation service port is not configured.", false, nil)
		return
	}
	var req bridgemodel.InternalSwarmCompleteRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "task_id", "status"); err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	dispatchID := strings.TrimSpace(req.GetDispatchId())
	if dispatchID == "" && scope.DispatchID != nil {
		dispatchID = strings.TrimSpace(*scope.DispatchID)
	}
	if strings.TrimSpace(req.GetTaskId()) == "" || dispatchID == "" {
		h.writeInternalDomainError(ctx, c, errno.ValidationError.WithMessage("task_id and dispatch_id are required."))
		return
	}
	status := swarm.SwarmTaskCompleted
	if strings.TrimSpace(req.GetStatus()) != "" {
		st := swarm.TaskStatus(strings.TrimSpace(req.GetStatus()))
		if !isWorkerReportableStatus(st) {
			h.writeInternalDomainError(ctx, c, errno.ValidationError.WithMessage("status must be one of running, blocked, completed, or failed."))
			return
		}
		status = st
	}
	scopedSwarm, err := resolveScopedSwarmID(scope, req.SwarmId)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	resultRaw, err := structToRawJSON(req.GetResult())
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	var artifacts []swarm.ArtifactHandle
	for _, a := range req.GetArtifacts() {
		if a == nil {
			continue
		}
		artifacts = append(artifacts, swarm.ArtifactHandle{
			Kind:  strings.TrimSpace(a.GetKind()),
			Ref:   strings.TrimSpace(a.GetRef()),
			Label: strings.TrimSpace(a.GetLabel()),
		})
	}
	res, err := h.swarm.Complete(ctx, swarm.CompleteTaskInput{
		TaskID:           req.GetTaskId(),
		DispatchID:       dispatchID,
		Status:           status,
		CallerSessionID:  scope.SessionID,
		CallerBotID:      scope.BotID,
		CallerDispatchID: scope.DispatchID,
		Result:           resultRaw,
		Summary:          req.Summary,
		Artifacts:        artifacts,
		ExpectedSwarmID:  optionalStringPtr(scopedSwarm),
	})
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	pack.OK(c, InternalSwarmCompleteResponse{
		OK:       true,
		Task:     res.Task,
		Dispatch: res.Dispatch,
	})
}

// InternalDelegateCancel handles POST /internal/v1/delegate/cancel.
func (h *Handler) InternalDelegateCancel(ctx context.Context, c *app.RequestContext) {
	h.InternalSwarmCancel(ctx, c)
}

// InternalSwarmCancel handles POST /internal/v1/swarm/cancel.
func (h *Handler) InternalSwarmCancel(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.swarm == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "SWARM_PORT_UNAVAILABLE", "Delegation service port is not configured.", false, nil)
		return
	}
	var req bridgemodel.InternalSwarmCancelRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "task_id"); err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	if strings.TrimSpace(req.GetTaskId()) == "" {
		h.writeInternalDomainError(ctx, c, errno.ValidationError.WithMessage("task_id is required."))
		return
	}
	scopedSwarm, err := resolveScopedSwarmID(scope, req.SwarmId)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	res, err := h.swarm.Cancel(ctx, swarm.CancelTaskInput{
		TaskID:           strings.TrimSpace(req.GetTaskId()),
		CallerSessionID:  scope.SessionID,
		CallerBotID:      scope.BotID,
		CallerDispatchID: scope.DispatchID,
		ExpectedSwarmID:  optionalStringPtr(scopedSwarm),
		Reason:           req.Reason,
	})
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	pack.OK(c, InternalSwarmCancelResponse{
		OK:           true,
		TaskID:       res.TaskID,
		DispatchID:   res.DispatchID,
		Status:       res.Status,
		RunCancelled: res.RunCancelled,
		Reason:       res.Reason,
		Task:         res.Task,
		Dispatch:     res.Dispatch,
	})
}

func parseWorktreeMode(raw string) (swarm.WorktreeMode, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	switch swarm.WorktreeMode(trimmed) {
	case swarm.WorktreeModeNone, swarm.WorktreeModeNewChild, swarm.WorktreeModeExistingSharedReadonly, swarm.WorktreeModeExistingExclusive:
		return swarm.WorktreeMode(trimmed), nil
	default:
		return "", errno.ValidationError.WithMessage("Invalid worktree_mode (allowed: none|new_child|existing_exclusive|existing_shared_readonly).")
	}
}

func parseOptionalTimeoutSeconds(raw *float64) (time.Duration, error) {
	if raw == nil {
		return 0, nil
	}
	if *raw <= 0 || *raw > 86400 {
		return 0, errno.ValidationError.WithMessage("wait_timeout_seconds must be > 0 and <= 86400.")
	}
	return time.Duration(*raw * float64(time.Second)), nil
}

func isWorkerReportableStatus(st swarm.TaskStatus) bool {
	switch st {
	case swarm.SwarmTaskRunning, swarm.SwarmTaskBlocked, swarm.SwarmTaskCompleted, swarm.SwarmTaskFailed:
		return true
	default:
		return false
	}
}

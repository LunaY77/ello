package orchestrate

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	bridgemodel "github.com/LunaY77/ello/server/biz/model/orchestratebridge"
	"github.com/LunaY77/ello/server/biz/pack"
	orchports "github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/swarm"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// InternalSwarmSpawn handles POST /internal/v1/swarm/spawn.
func (h *Handler) InternalSwarmSpawn(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.swarm == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "SWARM_PORT_UNAVAILABLE", "Swarm service port is not configured.", false, nil)
		return
	}
	var req bridgemodel.InternalSwarmSpawnRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError,
		"spec", "worktree_mode", "depends_on_task_ids", "max_attempts", "items", "dispatch_run",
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
		h.writeInternalDomainError(ctx, c, errno.ValidationError.WithMessage("Single spawn requires both 'to' and 'title', or provide non-empty 'items'."))
		return
	}
	scopedSwarm, err := resolveScopedSwarmID(scope, req.SwarmId)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	req.SwarmId = optionalStringPtr(scopedSwarm)

	dispatchRun := true
	if req.DispatchRun != nil {
		dispatchRun = *req.DispatchRun
	}
	tp, ts := extractTraceHeaders(c, req.Traceparent, req.Tracestate)
	if hasBatch {
		h.handleSwarmSpawnBatch(ctx, c, scope, &req, tp, ts, dispatchRun)
		return
	}
	h.handleSwarmSpawnSingle(ctx, c, scope, &req, tp, ts, dispatchRun)
}

func (h *Handler) handleSwarmSpawnBatch(
	ctx context.Context,
	c *app.RequestContext,
	scope *orchports.CallerScope,
	req *bridgemodel.InternalSwarmSpawnRequest,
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
		policyRaw, err := structToRawJSON(item.GetVerificationPolicy())
		if err != nil {
			h.writeInternalDomainError(ctx, c, err)
			return
		}
		specs[i] = swarm.SpawnSpec{
			To:                 item.GetTo(),
			Title:              item.GetTitle(),
			Spec:               specRaw,
			WorktreeID:         item.WorktreeId,
			WorktreeMode:       wtMode,
			WorkItemID:         item.WorkItemId,
			DependsOnTaskIDs:   item.GetDependsOnTaskIds(),
			VerificationPolicy: policyRaw,
			MaxAttempts:        item.GetMaxAttempts(),
		}
	}
	results, err := h.swarm.SpawnBatch(ctx, swarm.SpawnBatchInput{
		CoordinatorSessionID: scope.SessionID,
		CoordinatorBotID:     scope.BotID,
		SwarmID:              req.SwarmId,
		Items:                specs,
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
	policyRaw, err := structToRawJSON(req.GetVerificationPolicy())
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	res, err := h.swarm.Spawn(ctx, swarm.SpawnTaskInput{
		CoordinatorSessionID: scope.SessionID,
		CoordinatorBotID:     scope.BotID,
		SwarmID:              req.SwarmId,
		Spec: swarm.SpawnSpec{
			To:                 *req.To,
			Title:              *req.Title,
			Spec:               specRaw,
			WorktreeID:         req.WorktreeId,
			WorktreeMode:       wtMode,
			WorkItemID:         req.WorkItemId,
			DependsOnTaskIDs:   req.GetDependsOnTaskIds(),
			VerificationPolicy: policyRaw,
			MaxAttempts:        req.GetMaxAttempts(),
		},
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
		OK:       true,
		SwarmID:  res.Task.SwarmID,
		Items:    []swarm.SpawnResult{*res},
		Task:     &taskCopy,
		Dispatch: &dispCopy,
	})
}

// InternalSwarmStatus handles POST /internal/v1/swarm/status.
func (h *Handler) InternalSwarmStatus(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.swarm == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "SWARM_PORT_UNAVAILABLE", "Swarm service port is not configured.", false, nil)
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
			h.writeInternalDomainError(ctx, c, errno.ValidationError.WithMessage("Invalid swarm task status."))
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
		CallerSessionID: scope.SessionID,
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

// InternalSwarmReassign handles POST /internal/v1/swarm/reassign.
func (h *Handler) InternalSwarmReassign(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.swarm == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "SWARM_PORT_UNAVAILABLE", "Swarm service port is not configured.", false, nil)
		return
	}
	var req bridgemodel.InternalSwarmReassignRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "task_id", "to", "dispatch_run"); err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	if strings.TrimSpace(req.GetTaskId()) == "" || strings.TrimSpace(req.GetTo()) == "" {
		h.writeInternalDomainError(ctx, c, errno.ValidationError.WithMessage("task_id and to are required."))
		return
	}
	scopedSwarm, err := resolveScopedSwarmID(scope, req.SwarmId)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	dispatchRun := true
	if req.DispatchRun != nil {
		dispatchRun = *req.DispatchRun
	}
	tp, ts := extractTraceHeaders(c, req.Traceparent, req.Tracestate)
	res, err := h.swarm.Reassign(ctx, swarm.ReassignTaskInput{
		TaskID:          req.GetTaskId(),
		To:              req.GetTo(),
		CallerSessionID: scope.SessionID,
		CallerBotID:     scope.BotID,
		ExpectedSwarmID: optionalStringPtr(scopedSwarm),
		WorktreeID:      req.WorktreeId,
		Reason:          req.Reason,
		Traceparent:     tp,
		Tracestate:      ts,
		DispatchRun:     dispatchRun,
	})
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
	})
}

// InternalSwarmComplete handles POST /internal/v1/swarm/complete.
func (h *Handler) InternalSwarmComplete(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.swarm == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "SWARM_PORT_UNAVAILABLE", "Swarm service port is not configured.", false, nil)
		return
	}
	var req bridgemodel.InternalSwarmCompleteRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "task_id", "dispatch_id", "status"); err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	if strings.TrimSpace(req.GetTaskId()) == "" || strings.TrimSpace(req.GetDispatchId()) == "" {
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
	res, err := h.swarm.Complete(ctx, swarm.CompleteTaskInput{
		TaskID:           req.GetTaskId(),
		DispatchID:       req.GetDispatchId(),
		Status:           status,
		CallerSessionID:  scope.SessionID,
		CallerBotID:      scope.BotID,
		CallerDispatchID: scope.DispatchID,
		Result:           resultRaw,
		Summary:          req.Summary,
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

// InternalSwarmSubmit handles POST /internal/v1/swarm/submit.
func (h *Handler) InternalSwarmSubmit(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.swarm == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "SWARM_PORT_UNAVAILABLE", "Swarm service port is not configured.", false, nil)
		return
	}
	var req bridgemodel.InternalSwarmSubmitRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "task_id", "dispatch_id", "handoff_payload"); err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	if strings.TrimSpace(req.GetTaskId()) == "" || strings.TrimSpace(req.GetDispatchId()) == "" || !fields.Has("handoff_payload") {
		h.writeInternalDomainError(ctx, c, errno.ValidationError.WithMessage("task_id, dispatch_id, and handoff_payload are required."))
		return
	}
	scopedSwarm, err := resolveScopedSwarmID(scope, req.SwarmId)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	handoffRaw, err := structToRawJSON(req.GetHandoffPayload())
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	res, err := h.swarm.Submit(ctx, swarm.SubmitTaskInput{
		TaskID:           req.GetTaskId(),
		DispatchID:       req.GetDispatchId(),
		HandoffPayload:   handoffRaw,
		CallerSessionID:  scope.SessionID,
		CallerBotID:      scope.BotID,
		CallerDispatchID: scope.DispatchID,
		ExpectedSwarmID:  optionalStringPtr(scopedSwarm),
	})
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	pack.OK(c, InternalSwarmSubmitResponse{OK: true, Data: *res})
}

// InternalSwarmReview handles POST /internal/v1/swarm/review.
func (h *Handler) InternalSwarmReview(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.swarm == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "SWARM_PORT_UNAVAILABLE", "Swarm service port is not configured.", false, nil)
		return
	}
	var req bridgemodel.InternalSwarmReviewRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "task_id", "receipt_id", "verdict"); err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	if strings.TrimSpace(req.GetTaskId()) == "" || strings.TrimSpace(req.GetReceiptId()) == "" || strings.TrimSpace(req.GetVerdict()) == "" {
		h.writeInternalDomainError(ctx, c, errno.ValidationError.WithMessage("task_id, receipt_id, and verdict are required."))
		return
	}
	scopedSwarm, err := resolveScopedSwarmID(scope, nil)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	res, err := h.swarm.Review(ctx, swarm.ReviewTaskInput{
		TaskID:          req.GetTaskId(),
		ReceiptID:       req.GetReceiptId(),
		ReviewerBotID:   scope.BotID,
		Verdict:         swarm.VerificationVerdict(strings.TrimSpace(req.GetVerdict())),
		Notes:           req.Notes,
		CallerSessionID: scope.SessionID,
		ExpectedSwarmID: optionalStringPtr(scopedSwarm),
	})
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	pack.OK(c, InternalSwarmReviewResponse{OK: true, Data: *res})
}

// InternalSwarmCancel handles POST /internal/v1/swarm/cancel.
func (h *Handler) InternalSwarmCancel(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.swarm == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "SWARM_PORT_UNAVAILABLE", "Swarm service port is not configured.", false, nil)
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
		return swarm.WorktreeModeNewChild, nil
	}
	switch swarm.WorktreeMode(trimmed) {
	case swarm.WorktreeModeNewChild, swarm.WorktreeModeExistingSharedReadonly, swarm.WorktreeModeExistingExclusive:
		return swarm.WorktreeMode(trimmed), nil
	default:
		return "", errno.ValidationError.WithMessage("Invalid worktree_mode.")
	}
}

func isWorkerReportableStatus(st swarm.TaskStatus) bool {
	switch st {
	case swarm.SwarmTaskRunning, swarm.SwarmTaskBlocked, swarm.SwarmTaskCompleted, swarm.SwarmTaskFailed:
		return true
	default:
		return false
	}
}

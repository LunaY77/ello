package orchestrate

import (
	"context"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/LunaY77/ello/server/biz/pack"
	svc "github.com/LunaY77/ello/server/biz/service/orchestrate"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// SwarmSpawn handles POST /internal/v1/swarm/spawn.
func (h *Handler) SwarmSpawn(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.swarm == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "SWARM_PORT_UNAVAILABLE", "Swarm service port is not configured.", false, nil)
		return
	}
	var req InternalSwarmSpawnRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		writeInternalDomainError(c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError,
		"spec", "worktree_mode", "depends_on_task_ids", "max_attempts", "items", "dispatch_run",
	); err != nil {
		writeInternalDomainError(c, err)
		return
	}

	hasBatch := len(req.Items) > 0
	hasSingle := req.To != nil || req.Title != nil
	if hasBatch && hasSingle {
		writeInternalDomainError(c, errno.ValidationError.WithMessage("Provide either single ('to'+'title') or batch 'items', not both."))
		return
	}
	if !hasBatch && (req.To == nil || req.Title == nil) {
		writeInternalDomainError(c, errno.ValidationError.WithMessage("Single spawn requires both 'to' and 'title', or provide non-empty 'items'."))
		return
	}
	scopedSwarm, err := resolveScopedSwarmID(scope, req.SwarmID)
	if err != nil {
		writeInternalDomainError(c, err)
		return
	}
	req.SwarmID = optionalStringPtr(scopedSwarm)

	dispatchRun := true
	if req.DispatchRun != nil {
		dispatchRun = *req.DispatchRun
	}
	tp, ts := extractTraceHeaders(c, req.Traceparent, req.Tracestate)
	if hasBatch {
		h.handleSwarmSpawnBatch(ctx, c, scope, req, tp, ts, dispatchRun)
		return
	}
	h.handleSwarmSpawnSingle(ctx, c, scope, req, tp, ts, dispatchRun)
}

func (h *Handler) handleSwarmSpawnBatch(
	ctx context.Context,
	c *app.RequestContext,
	scope *svc.CallerScope,
	req InternalSwarmSpawnRequest,
	tp, ts *string,
	dispatchRun bool,
) {
	specs := make([]svc.SwarmSpawnSpec, len(req.Items))
	for i, item := range req.Items {
		wtMode, err := parseWorktreeMode(item.WorktreeMode)
		if err != nil {
			writeInternalDomainError(c, err)
			return
		}
		specs[i] = svc.SwarmSpawnSpec{
			To:                 item.To,
			Title:              item.Title,
			Spec:               item.Spec,
			WorktreeID:         item.WorktreeID,
			WorktreeMode:       wtMode,
			WorkItemID:         item.WorkItemID,
			DependsOnTaskIDs:   item.DependsOnTaskIDs,
			VerificationPolicy: item.VerificationPolicy,
			MaxAttempts:        item.MaxAttempts,
		}
	}
	results, err := h.swarm.SpawnBatch(ctx, svc.SpawnBatchInput{
		CoordinatorSessionID: scope.SessionID,
		CoordinatorBotID:     scope.BotID,
		SwarmID:              req.SwarmID,
		Items:                specs,
		Traceparent:          tp,
		Tracestate:           ts,
		DispatchRun:          dispatchRun,
	})
	if err != nil {
		writeInternalDomainError(c, err)
		return
	}
	resolvedSwarm := derefTrimmed(req.SwarmID)
	if len(results) > 0 {
		resolvedSwarm = results[0].Task.SwarmID
	}
	pack.OK(c, InternalSwarmSpawnResponse{OK: true, SwarmID: resolvedSwarm, Items: results})
}

func (h *Handler) handleSwarmSpawnSingle(
	ctx context.Context,
	c *app.RequestContext,
	scope *svc.CallerScope,
	req InternalSwarmSpawnRequest,
	tp, ts *string,
	dispatchRun bool,
) {
	wtMode, err := parseWorktreeMode(req.WorktreeMode)
	if err != nil {
		writeInternalDomainError(c, err)
		return
	}
	res, err := h.swarm.Spawn(ctx, svc.SpawnTaskInput{
		CoordinatorSessionID: scope.SessionID,
		CoordinatorBotID:     scope.BotID,
		SwarmID:              req.SwarmID,
		Spec: svc.SwarmSpawnSpec{
			To:                 *req.To,
			Title:              *req.Title,
			Spec:               req.Spec,
			WorktreeID:         req.WorktreeID,
			WorktreeMode:       wtMode,
			WorkItemID:         req.WorkItemID,
			DependsOnTaskIDs:   req.DependsOnTaskIDs,
			VerificationPolicy: req.VerificationPolicy,
			MaxAttempts:        req.MaxAttempts,
		},
		Traceparent: tp,
		Tracestate:  ts,
		DispatchRun: dispatchRun,
	})
	if err != nil {
		writeInternalDomainError(c, err)
		return
	}
	taskCopy := res.Task
	dispCopy := res.Dispatch
	pack.OK(c, InternalSwarmSpawnResponse{
		OK:       true,
		SwarmID:  res.Task.SwarmID,
		Items:    []svc.SwarmSpawnResult{*res},
		Task:     &taskCopy,
		Dispatch: &dispCopy,
	})
}

// SwarmStatus handles POST /internal/v1/swarm/status.
func (h *Handler) SwarmStatus(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.swarm == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "SWARM_PORT_UNAVAILABLE", "Swarm service port is not configured.", false, nil)
		return
	}
	var req InternalSwarmStatusRequest
	fields, err := bindStrictOptionalObject(c, &req)
	if err != nil {
		writeInternalDomainError(c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "limit"); err != nil {
		writeInternalDomainError(c, err)
		return
	}
	limit, err := validatePageLimit(req.Limit, 100, 200)
	if err != nil {
		writeInternalDomainError(c, err)
		return
	}
	var statusPtr *svc.SwarmTaskStatus
	if req.Status != nil && strings.TrimSpace(*req.Status) != "" {
		st := svc.SwarmTaskStatus(strings.TrimSpace(*req.Status))
		if !isValidPublicSwarmTaskStatus(st) {
			writeInternalDomainError(c, errno.ValidationError.WithMessage("Invalid swarm task status."))
			return
		}
		statusPtr = &st
	}
	scopedSwarm, err := resolveScopedSwarmID(scope, req.SwarmID)
	if err != nil {
		writeInternalDomainError(c, err)
		return
	}
	snap, err := h.swarm.Status(ctx, svc.SwarmStatusInput{
		SwarmID:         optionalStringPtr(scopedSwarm),
		CallerSessionID: scope.SessionID,
		Status:          statusPtr,
		Limit:           limit,
	})
	if err != nil {
		writeInternalDomainError(c, err)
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

// SwarmReassign handles POST /internal/v1/swarm/reassign.
func (h *Handler) SwarmReassign(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.swarm == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "SWARM_PORT_UNAVAILABLE", "Swarm service port is not configured.", false, nil)
		return
	}
	var req InternalSwarmReassignRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		writeInternalDomainError(c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "task_id", "to", "dispatch_run"); err != nil {
		writeInternalDomainError(c, err)
		return
	}
	if strings.TrimSpace(req.TaskID) == "" || strings.TrimSpace(req.To) == "" {
		writeInternalDomainError(c, errno.ValidationError.WithMessage("task_id and to are required."))
		return
	}
	scopedSwarm, err := resolveScopedSwarmID(scope, req.SwarmID)
	if err != nil {
		writeInternalDomainError(c, err)
		return
	}
	dispatchRun := true
	if req.DispatchRun != nil {
		dispatchRun = *req.DispatchRun
	}
	tp, ts := extractTraceHeaders(c, req.Traceparent, req.Tracestate)
	res, err := h.swarm.Reassign(ctx, svc.ReassignTaskInput{
		TaskID:          req.TaskID,
		To:              req.To,
		CallerSessionID: scope.SessionID,
		CallerBotID:     scope.BotID,
		ExpectedSwarmID: optionalStringPtr(scopedSwarm),
		WorktreeID:      req.WorktreeID,
		Reason:          req.Reason,
		Traceparent:     tp,
		Tracestate:      ts,
		DispatchRun:     dispatchRun,
	})
	if err != nil {
		writeInternalDomainError(c, err)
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

// SwarmComplete handles POST /internal/v1/swarm/complete.
func (h *Handler) SwarmComplete(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.swarm == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "SWARM_PORT_UNAVAILABLE", "Swarm service port is not configured.", false, nil)
		return
	}
	var req InternalSwarmCompleteRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		writeInternalDomainError(c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "task_id", "dispatch_id", "status"); err != nil {
		writeInternalDomainError(c, err)
		return
	}
	if strings.TrimSpace(req.TaskID) == "" || strings.TrimSpace(req.DispatchID) == "" {
		writeInternalDomainError(c, errno.ValidationError.WithMessage("task_id and dispatch_id are required."))
		return
	}
	status := svc.SwarmTaskCompleted
	if strings.TrimSpace(req.Status) != "" {
		st := svc.SwarmTaskStatus(strings.TrimSpace(req.Status))
		if !isWorkerReportableStatus(st) {
			writeInternalDomainError(c, errno.ValidationError.WithMessage("status must be one of running, blocked, completed, or failed."))
			return
		}
		status = st
	}
	scopedSwarm, err := resolveScopedSwarmID(scope, req.SwarmID)
	if err != nil {
		writeInternalDomainError(c, err)
		return
	}
	res, err := h.swarm.Complete(ctx, svc.CompleteTaskInput{
		TaskID:           req.TaskID,
		DispatchID:       req.DispatchID,
		Status:           status,
		CallerSessionID:  scope.SessionID,
		CallerBotID:      scope.BotID,
		CallerDispatchID: scope.DispatchID,
		Result:           req.Result,
		Summary:          req.Summary,
		ExpectedSwarmID:  optionalStringPtr(scopedSwarm),
	})
	if err != nil {
		writeInternalDomainError(c, err)
		return
	}
	pack.OK(c, InternalSwarmCompleteResponse{
		OK:       true,
		Task:     res.Task,
		Dispatch: res.Dispatch,
	})
}

// SwarmSubmit handles POST /internal/v1/swarm/submit.
func (h *Handler) SwarmSubmit(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.swarm == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "SWARM_PORT_UNAVAILABLE", "Swarm service port is not configured.", false, nil)
		return
	}
	var req InternalSwarmSubmitRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		writeInternalDomainError(c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "task_id", "dispatch_id", "handoff_payload"); err != nil {
		writeInternalDomainError(c, err)
		return
	}
	if strings.TrimSpace(req.TaskID) == "" || strings.TrimSpace(req.DispatchID) == "" || !fields.Has("handoff_payload") {
		writeInternalDomainError(c, errno.ValidationError.WithMessage("task_id, dispatch_id, and handoff_payload are required."))
		return
	}
	scopedSwarm, err := resolveScopedSwarmID(scope, req.SwarmID)
	if err != nil {
		writeInternalDomainError(c, err)
		return
	}
	res, err := h.swarm.Submit(ctx, svc.SubmitTaskInput{
		TaskID:           req.TaskID,
		DispatchID:       req.DispatchID,
		HandoffPayload:   req.HandoffPayload,
		CallerSessionID:  scope.SessionID,
		CallerBotID:      scope.BotID,
		CallerDispatchID: scope.DispatchID,
		ExpectedSwarmID:  optionalStringPtr(scopedSwarm),
	})
	if err != nil {
		writeInternalDomainError(c, err)
		return
	}
	pack.OK(c, InternalSwarmSubmitResponse{OK: true, Data: *res})
}

// SwarmReview handles POST /internal/v1/swarm/review.
func (h *Handler) SwarmReview(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.swarm == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "SWARM_PORT_UNAVAILABLE", "Swarm service port is not configured.", false, nil)
		return
	}
	var req InternalSwarmReviewRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		writeInternalDomainError(c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "task_id", "receipt_id", "verdict"); err != nil {
		writeInternalDomainError(c, err)
		return
	}
	if strings.TrimSpace(req.TaskID) == "" || strings.TrimSpace(req.ReceiptID) == "" || strings.TrimSpace(req.Verdict) == "" {
		writeInternalDomainError(c, errno.ValidationError.WithMessage("task_id, receipt_id, and verdict are required."))
		return
	}
	scopedSwarm, err := resolveScopedSwarmID(scope, nil)
	if err != nil {
		writeInternalDomainError(c, err)
		return
	}
	res, err := h.swarm.Review(ctx, svc.ReviewTaskInput{
		TaskID:          req.TaskID,
		ReceiptID:       req.ReceiptID,
		ReviewerBotID:   scope.BotID,
		Verdict:         svc.VerificationVerdict(strings.TrimSpace(req.Verdict)),
		Notes:           req.Notes,
		CallerSessionID: scope.SessionID,
		ExpectedSwarmID: optionalStringPtr(scopedSwarm),
	})
	if err != nil {
		writeInternalDomainError(c, err)
		return
	}
	pack.OK(c, InternalSwarmReviewResponse{OK: true, Data: *res})
}

func parseWorktreeMode(raw string) (svc.SwarmWorktreeMode, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return svc.WorktreeModeNewChild, nil
	}
	switch svc.SwarmWorktreeMode(trimmed) {
	case svc.WorktreeModeNewChild, svc.WorktreeModeExistingSharedReadonly, svc.WorktreeModeExistingExclusive:
		return svc.SwarmWorktreeMode(trimmed), nil
	default:
		return "", errno.ValidationError.WithMessage("Invalid worktree_mode.")
	}
}

func isWorkerReportableStatus(st svc.SwarmTaskStatus) bool {
	switch st {
	case svc.SwarmTaskRunning, svc.SwarmTaskBlocked, svc.SwarmTaskCompleted, svc.SwarmTaskFailed:
		return true
	default:
		return false
	}
}

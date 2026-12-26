package orchestrate

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	orchmodel "github.com/LunaY77/ello/server/biz/model/public/orchestrate"
	"github.com/LunaY77/ello/server/biz/pack"
	orchports "github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/swarm"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// StartDelegation handles POST /v1/delegate/start.
func (h *Handler) StartDelegation(ctx context.Context, c *app.RequestContext) {
	if h.swarm == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Delegation service is not configured."))
		return
	}
	var req orchmodel.StartDelegationRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError,
		"spec", "worktree_mode", "max_attempts", "items", "dispatch_run",
	); err != nil {
		pack.Error(c, err)
		return
	}
	if err := validateStrictSwarmSpawnItems(fields); err != nil {
		pack.Error(c, err)
		return
	}
	hasBatch := len(req.GetItems()) > 0
	hasSingle := req.To != nil || req.Title != nil
	if hasBatch && hasSingle {
		pack.Error(c, errno.ValidationError.WithMessage("Provide either single ('to'+'title') or batch 'items', not both."))
		return
	}
	if !hasBatch && (req.To == nil || req.Title == nil) {
		pack.Error(c, errno.ValidationError.WithMessage("Single delegation requires both 'to' and 'title', or provide non-empty 'items'."))
		return
	}
	scope, _, err := resolvePublicCollabCaller(ctx, c, req.FromBotId, req.FromSessionId, true, true)
	if err != nil {
		pack.Error(c, err)
		return
	}
	scopedSwarm, err := resolveScopedSwarmID(scope, req.SwarmId)
	if err != nil {
		pack.Error(c, err)
		return
	}
	req.SwarmId = optionalStringPtr(scopedSwarm)

	waitTimeout, err := parseOptionalTimeoutSeconds(req.WaitTimeoutSeconds)
	if err != nil {
		pack.Error(c, err)
		return
	}
	dispatchRun := true
	if req.DispatchRun != nil {
		dispatchRun = *req.DispatchRun
	}
	tp, ts := extractTraceHeaders(c, req.Traceparent, req.Tracestate)
	if hasBatch {
		h.handlePublicDelegateBatch(ctx, c, scope, &req, waitTimeout, tp, ts, dispatchRun)
		return
	}
	h.handlePublicDelegateSingle(ctx, c, scope, &req, waitTimeout, tp, ts, dispatchRun)
}

func (h *Handler) handlePublicDelegateBatch(
	ctx context.Context,
	c *app.RequestContext,
	scope *orchports.CallerScope,
	req *orchmodel.StartDelegationRequest,
	waitTimeout time.Duration,
	tp, ts *string,
	dispatchRun bool,
) {
	items := req.GetItems()
	specs := make([]swarm.SpawnSpec, len(items))
	for i, item := range items {
		if item == nil {
			pack.Error(c, errno.ValidationError.WithMessage(fmt.Sprintf("items[%d] must be a non-null JSON object.", i)))
			return
		}
		wtMode, err := parseWorktreeMode(item.GetWorktreeMode())
		if err != nil {
			pack.Error(c, err)
			return
		}
		specRaw, err := structToRawJSON(item.GetSpec())
		if err != nil {
			pack.Error(c, err)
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
		pack.Error(c, err)
		return
	}
	resolvedSwarm := derefTrimmed(req.SwarmId)
	if len(results) > 0 {
		resolvedSwarm = results[0].Task.SwarmID
	}
	pack.OK(c, InternalSwarmSpawnResponse{OK: true, SwarmID: resolvedSwarm, Items: results})
}

func (h *Handler) handlePublicDelegateSingle(
	ctx context.Context,
	c *app.RequestContext,
	scope *orchports.CallerScope,
	req *orchmodel.StartDelegationRequest,
	waitTimeout time.Duration,
	tp, ts *string,
	dispatchRun bool,
) {
	wtMode, err := parseWorktreeMode(req.GetWorktreeMode())
	if err != nil {
		pack.Error(c, err)
		return
	}
	specRaw, err := structToRawJSON(req.GetSpec())
	if err != nil {
		pack.Error(c, err)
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
		pack.Error(c, err)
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

// FollowupDelegation handles POST /v1/delegate/followup.
func (h *Handler) FollowupDelegation(ctx context.Context, c *app.RequestContext) {
	if h.swarm == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Delegation service is not configured."))
		return
	}
	var req orchmodel.FollowupDelegationRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "task_id", "dispatch_run", "fresh"); err != nil {
		pack.Error(c, err)
		return
	}
	if strings.TrimSpace(req.GetTaskId()) == "" {
		pack.Error(c, errno.ValidationError.WithMessage("task_id is required."))
		return
	}
	scope, _, err := resolvePublicCollabCaller(ctx, c, req.FromBotId, req.FromSessionId, true, true)
	if err != nil {
		pack.Error(c, err)
		return
	}
	scopedSwarm, err := resolveScopedSwarmID(scope, req.SwarmId)
	if err != nil {
		pack.Error(c, err)
		return
	}
	waitTimeout, err := parseOptionalTimeoutSeconds(req.WaitTimeoutSeconds)
	if err != nil {
		pack.Error(c, err)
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
	res, err := h.swarm.Followup(ctx, swarm.FollowupTaskInput{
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
	if err != nil {
		pack.Error(c, err)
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

// GetDelegationStatus handles POST /v1/delegate/status.
func (h *Handler) GetDelegationStatus(ctx context.Context, c *app.RequestContext) {
	if h.swarm == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Delegation service is not configured."))
		return
	}
	var req orchmodel.DelegationStatusRequest
	fields, err := bindStrictOptionalObject(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "limit"); err != nil {
		pack.Error(c, err)
		return
	}
	limit, err := validatePageLimit32(req.Limit, 100, 200)
	if err != nil {
		pack.Error(c, err)
		return
	}
	var statusPtr *swarm.TaskStatus
	if req.Status != nil && strings.TrimSpace(*req.Status) != "" {
		st := swarm.TaskStatus(strings.TrimSpace(*req.Status))
		if !isValidPublicSwarmTaskStatus(st) {
			pack.Error(c, errno.ValidationError.WithMessage("Invalid task status."))
			return
		}
		statusPtr = &st
	}
	scope, _, err := resolvePublicCollabCaller(ctx, c, nil, req.CallerSessionId, false, false)
	if err != nil {
		pack.Error(c, err)
		return
	}
	scopedSwarm, err := resolveScopedSwarmID(scope, req.SwarmId)
	if err != nil {
		pack.Error(c, err)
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
		pack.Error(c, err)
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

// WaitDelegation handles POST /v1/delegate/wait.
func (h *Handler) WaitDelegation(ctx context.Context, c *app.RequestContext) {
	if h.swarm == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Delegation service is not configured."))
		return
	}
	var req orchmodel.WaitDelegationRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "task_id", "until", "timeout_seconds"); err != nil {
		pack.Error(c, err)
		return
	}
	taskID := strings.TrimSpace(req.GetTaskId())
	if taskID == "" {
		pack.Error(c, errno.ValidationError.WithMessage("task_id is required."))
		return
	}
	untilRaw := ""
	if req.Until != nil {
		untilRaw = strings.TrimSpace(*req.Until)
	}
	until, err := swarm.ParseWaitUntilMode(untilRaw)
	if err != nil {
		pack.Error(c, err)
		return
	}
	var timeout time.Duration
	if req.TimeoutSeconds != nil {
		if *req.TimeoutSeconds <= 0 || *req.TimeoutSeconds > 3600 {
			pack.Error(c, errno.ValidationError.WithMessage("timeout_seconds must be > 0 and <= 3600."))
			return
		}
		timeout = time.Duration(*req.TimeoutSeconds * float64(time.Second))
	}
	scope, isAgent, err := resolvePublicCollabCaller(ctx, c, req.FromBotId, req.FromSessionId, true, true)
	if err != nil {
		pack.Error(c, err)
		return
	}
	scopedSwarm, err := resolveScopedSwarmID(scope, req.SwarmId)
	if err != nil {
		pack.Error(c, err)
		return
	}
	var callerRunPtr *string
	if isAgent && strings.TrimSpace(scope.RunID) != "" {
		r := scope.RunID
		callerRunPtr = &r
	}
	res, err := h.swarm.Wait(ctx, swarm.WaitTaskInput{
		TaskID:          taskID,
		Until:           until,
		Timeout:         timeout,
		CallerSessionID: scope.SessionID,
		CallerBotID:     scope.BotID,
		CallerRunID:     callerRunPtr,
		ExpectedSwarmID: optionalStringPtr(scopedSwarm),
	})
	if err != nil {
		pack.Error(c, err)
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

// CompleteDelegation handles POST /v1/delegate/done.
func (h *Handler) CompleteDelegation(ctx context.Context, c *app.RequestContext) {
	if h.swarm == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Delegation service is not configured."))
		return
	}
	var req orchmodel.CompleteDelegationRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "task_id", "status"); err != nil {
		pack.Error(c, err)
		return
	}
	scope, _, err := resolvePublicCollabCaller(ctx, c, req.FromBotId, req.FromSessionId, true, true)
	if err != nil {
		pack.Error(c, err)
		return
	}
	dispatchID := strings.TrimSpace(req.GetDispatchId())
	if dispatchID == "" && scope.DispatchID != nil {
		dispatchID = strings.TrimSpace(*scope.DispatchID)
	}
	if strings.TrimSpace(req.GetTaskId()) == "" || dispatchID == "" {
		pack.Error(c, errno.ValidationError.WithMessage("task_id and dispatch_id are required."))
		return
	}
	status := swarm.SwarmTaskCompleted
	if strings.TrimSpace(req.GetStatus()) != "" {
		st := swarm.TaskStatus(strings.TrimSpace(req.GetStatus()))
		if !isWorkerReportableStatus(st) {
			pack.Error(c, errno.ValidationError.WithMessage("status must be one of running, blocked, completed, or failed."))
			return
		}
		status = st
	}
	scopedSwarm, err := resolveScopedSwarmID(scope, req.SwarmId)
	if err != nil {
		pack.Error(c, err)
		return
	}
	resultRaw, err := structToRawJSON(req.GetResult())
	if err != nil {
		pack.Error(c, err)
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
		pack.Error(c, err)
		return
	}
	pack.OK(c, InternalSwarmCompleteResponse{OK: true, Task: res.Task, Dispatch: res.Dispatch})
}

// CancelDelegation handles POST /v1/delegate/cancel.
func (h *Handler) CancelDelegation(ctx context.Context, c *app.RequestContext) {
	if h.swarm == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Delegation service is not configured."))
		return
	}
	var req orchmodel.CancelDelegationRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "task_id"); err != nil {
		pack.Error(c, err)
		return
	}
	if strings.TrimSpace(req.GetTaskId()) == "" {
		pack.Error(c, errno.ValidationError.WithMessage("task_id is required."))
		return
	}
	scope, _, err := resolvePublicCollabCaller(ctx, c, req.FromBotId, req.FromSessionId, true, true)
	if err != nil {
		pack.Error(c, err)
		return
	}
	scopedSwarm, err := resolveScopedSwarmID(scope, req.SwarmId)
	if err != nil {
		pack.Error(c, err)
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
		pack.Error(c, err)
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

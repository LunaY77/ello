package orchestrate

import (
	"bytes"
	"context"
	"encoding/json"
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
	if err := h.requireSwarm("Delegation service is not configured."); err != nil {
		pack.Error(c, err)
		return
	}
	pack.RunJSONPatch(ctx, c, func(ctx context.Context, c *app.RequestContext, req *orchmodel.StartDelegationRequest, fields pack.FieldSet) (InternalSwarmSpawnResponse, error) {
		if err := rejectNullFields(fields, errno.ValidationError,
			"spec", "worktree_mode", "max_attempts", "items", "dispatch_run",
		); err != nil {
			return InternalSwarmSpawnResponse{}, err
		}
		if err := validateStrictSwarmSpawnItems(fields); err != nil {
			return InternalSwarmSpawnResponse{}, err
		}
		hasBatch := len(req.GetItems()) > 0
		hasSingle := req.To != nil || req.Title != nil
		if hasBatch && hasSingle {
			return InternalSwarmSpawnResponse{}, errno.ValidationError.WithMessage("Provide either single ('to'+'title') or batch 'items', not both.")
		}
		if !hasBatch && (req.To == nil || req.Title == nil) {
			return InternalSwarmSpawnResponse{}, errno.ValidationError.WithMessage("Single delegation requires both 'to' and 'title', or provide non-empty 'items'.")
		}
		scope, scopedSwarm, _, err := resolvePublicCollabRequest(ctx, c, req.FromBotId, req.FromSessionId, req.SwarmId, true, true)
		if err != nil {
			return InternalSwarmSpawnResponse{}, err
		}
		req.SwarmId = scopedSwarm
		waitTimeout := timeoutFromSeconds(req.WaitTimeoutSeconds)
		dispatchRun := boolOrDefault(req.DispatchRun, true)
		tp, ts := extractTraceHeaders(c, req.Traceparent, req.Tracestate)
		if hasBatch {
			return h.execPublicDelegateBatch(ctx, scope, req, waitTimeout, tp, ts, dispatchRun)
		}
		return h.execPublicDelegateSingle(ctx, scope, req, waitTimeout, tp, ts, dispatchRun)
	})
}

func (h *Handler) execPublicDelegateBatch(
	ctx context.Context,
	scope *orchports.CallerScope,
	req *orchmodel.StartDelegationRequest,
	waitTimeout time.Duration,
	tp, ts *string,
	dispatchRun bool,
) (InternalSwarmSpawnResponse, error) {
	items := req.GetItems()
	specs := make([]swarm.SpawnSpec, len(items))
	for i, item := range items {
		if item == nil {
			return InternalSwarmSpawnResponse{}, errno.ValidationError.WithMessage(fmt.Sprintf("items[%d] must be a non-null JSON object.", i))
		}
		wtMode, err := parseWorktreeMode(item.GetWorktreeMode())
		if err != nil {
			return InternalSwarmSpawnResponse{}, err
		}
		specRaw, err := structToRawJSON(item.GetSpec())
		if err != nil {
			return InternalSwarmSpawnResponse{}, err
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
		return InternalSwarmSpawnResponse{}, err
	}
	resolvedSwarm := derefTrimmed(req.SwarmId)
	if len(results) > 0 {
		resolvedSwarm = results[0].Task.SwarmID
	}
	return InternalSwarmSpawnResponse{OK: true, SwarmID: resolvedSwarm, Items: results}, nil
}

func (h *Handler) execPublicDelegateSingle(
	ctx context.Context,
	scope *orchports.CallerScope,
	req *orchmodel.StartDelegationRequest,
	waitTimeout time.Duration,
	tp, ts *string,
	dispatchRun bool,
) (InternalSwarmSpawnResponse, error) {
	wtMode, err := parseWorktreeMode(req.GetWorktreeMode())
	if err != nil {
		return InternalSwarmSpawnResponse{}, err
	}
	specRaw, err := structToRawJSON(req.GetSpec())
	if err != nil {
		return InternalSwarmSpawnResponse{}, err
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
		return InternalSwarmSpawnResponse{}, err
	}
	taskCopy := res.Task
	dispCopy := res.Dispatch
	return InternalSwarmSpawnResponse{
		OK:               true,
		SwarmID:          res.Task.SwarmID,
		Items:            []swarm.SpawnResult{*res},
		Task:             &taskCopy,
		Dispatch:         &dispCopy,
		SessionReuseMode: res.SessionReuseMode,
		EventWaitID:      res.EventWaitID,
	}, nil
}

// FollowupDelegation handles POST /v1/delegate/followup.
func (h *Handler) FollowupDelegation(ctx context.Context, c *app.RequestContext) {
	if err := h.requireSwarm("Delegation service is not configured."); err != nil {
		pack.Error(c, err)
		return
	}
	pack.RunJSONPatch(ctx, c, func(ctx context.Context, c *app.RequestContext, req *orchmodel.FollowupDelegationRequest, fields pack.FieldSet) (InternalSwarmReassignResponse, error) {
		if err := rejectNullFields(fields, errno.ValidationError, "dispatch_run", "fresh"); err != nil {
			return InternalSwarmReassignResponse{}, err
		}
		scope, scopedSwarm, _, err := resolvePublicCollabRequest(ctx, c, req.FromBotId, req.FromSessionId, req.SwarmId, true, true)
		if err != nil {
			return InternalSwarmReassignResponse{}, err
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
			ExpectedSwarmID: scopedSwarm,
			Instruction:     instruction,
			Fresh:           req.GetFresh(),
			WorktreeID:      req.WorktreeId,
			HarnessID:       req.HarnessId,
			Model:           req.Model,
			ThinkingEffort:  req.ThinkingEffort,
			WaitTimeout:     timeoutFromSeconds(req.WaitTimeoutSeconds),
			WaitNote:        req.WaitNote,
			Traceparent:     tp,
			Tracestate:      ts,
			DispatchRun:     boolOrDefault(req.DispatchRun, true),
		})
		if err != nil {
			return InternalSwarmReassignResponse{}, err
		}
		return InternalSwarmReassignResponse{
			OK:                  true,
			Task:                res.Task,
			Dispatch:            res.Dispatch,
			WokeRunID:           res.WokeRunID,
			DeliveryDisposition: res.DeliveryDisposition,
			SessionReuseMode:    res.SessionReuseMode,
			EventWaitID:         res.EventWaitID,
		}, nil
	})
}

// GetDelegationStatus handles POST /v1/delegate/status.
func (h *Handler) GetDelegationStatus(ctx context.Context, c *app.RequestContext) {
	if err := h.requireSwarm("Delegation service is not configured."); err != nil {
		pack.Error(c, err)
		return
	}
	pack.RunOptional(ctx, c, func(ctx context.Context, c *app.RequestContext, req *orchmodel.DelegationStatusRequest, fields pack.FieldSet) (InternalSwarmStatusResponse, error) {
		if err := rejectLiteralNullBody(c); err != nil {
			return InternalSwarmStatusResponse{}, err
		}
		if err := rejectNullFields(fields, errno.ValidationError, "limit"); err != nil {
			return InternalSwarmStatusResponse{}, err
		}
		var statusPtr *swarm.TaskStatus
		if s := strings.TrimSpace(req.GetStatus()); s != "" {
			st := swarm.TaskStatus(s)
			statusPtr = &st
		}
		scope, scopedSwarm, _, err := resolvePublicCollabRequest(ctx, c, nil, req.CallerSessionId, req.SwarmId, false, false)
		if err != nil {
			return InternalSwarmStatusResponse{}, err
		}
		snap, err := h.swarm.Status(ctx, swarm.StatusInput{
			SwarmID:         scopedSwarm,
			TaskID:          req.TaskId,
			CallerSessionID: scope.SessionID,
			CallerBotID:     scope.BotID,
			ExpectedSwarmID: scope.SwarmID,
			Status:          statusPtr,
			Limit:           intOrDefault(req.Limit, 100),
		})
		if err != nil {
			return InternalSwarmStatusResponse{}, err
		}
		return InternalSwarmStatusResponse{
			OK:             true,
			SwarmID:        snap.SwarmID,
			Tasks:          snap.Tasks,
			Dispatches:     snap.Dispatches,
			CountsByStatus: snap.CountsByStatus,
		}, nil
	})
}

// WaitDelegation handles POST /v1/delegate/wait.
func (h *Handler) WaitDelegation(ctx context.Context, c *app.RequestContext) {
	if err := h.requireSwarm("Delegation service is not configured."); err != nil {
		pack.Error(c, err)
		return
	}
	pack.RunJSONPatch(ctx, c, func(ctx context.Context, c *app.RequestContext, req *orchmodel.WaitDelegationRequest, fields pack.FieldSet) (InternalSwarmWaitResponse, error) {
		if err := rejectNullFields(fields, errno.ValidationError, "until", "timeout_seconds"); err != nil {
			return InternalSwarmWaitResponse{}, err
		}
		until, err := swarm.ParseWaitUntilMode(strings.TrimSpace(req.GetUntil()))
		if err != nil {
			return InternalSwarmWaitResponse{}, err
		}
		scope, scopedSwarm, callerRunPtr, err := resolvePublicCollabRequest(ctx, c, req.FromBotId, req.FromSessionId, req.SwarmId, true, true)
		if err != nil {
			return InternalSwarmWaitResponse{}, err
		}
		res, err := h.swarm.Wait(ctx, swarm.WaitTaskInput{
			TaskID:          strings.TrimSpace(req.GetTaskId()),
			Until:           until,
			Timeout:         timeoutFromSeconds(req.TimeoutSeconds),
			CallerSessionID: scope.SessionID,
			CallerBotID:     scope.BotID,
			CallerRunID:     callerRunPtr,
			ExpectedSwarmID: scopedSwarm,
		})
		if err != nil {
			return InternalSwarmWaitResponse{}, err
		}
		return InternalSwarmWaitResponse{
			OK:                      true,
			TaskID:                  res.TaskID,
			Status:                  res.Status,
			WaitStatus:              res.WaitStatus,
			Until:                   res.Until,
			MatchedUntil:            res.MatchedUntil,
			TimedOut:                res.TimedOut,
			Task:                    res.Task,
			InlineConsumedMessageID: res.InlineConsumedMessageID,
		}, nil
	})
}

// CompleteDelegation handles POST /v1/delegate/done.
func (h *Handler) CompleteDelegation(ctx context.Context, c *app.RequestContext) {
	if err := h.requireSwarm("Delegation service is not configured."); err != nil {
		pack.Error(c, err)
		return
	}
	pack.RunJSONPatch(ctx, c, func(ctx context.Context, c *app.RequestContext, req *orchmodel.CompleteDelegationRequest, fields pack.FieldSet) (InternalSwarmCompleteResponse, error) {
		if err := rejectNullFields(fields, errno.ValidationError, "task_id", "status"); err != nil {
			return InternalSwarmCompleteResponse{}, err
		}
		scope, scopedSwarm, _, err := resolvePublicCollabRequest(ctx, c, req.FromBotId, req.FromSessionId, req.SwarmId, true, true)
		if err != nil {
			return InternalSwarmCompleteResponse{}, err
		}
		dispatchID := strings.TrimSpace(req.GetDispatchId())
		if dispatchID == "" {
			dispatchID = derefTrimmed(scope.DispatchID)
		}
		if strings.TrimSpace(req.GetTaskId()) == "" || dispatchID == "" {
			return InternalSwarmCompleteResponse{}, errno.ValidationError.WithMessage("task_id and dispatch_id are required.")
		}
		status := swarm.SwarmTaskCompleted
		if s := strings.TrimSpace(req.GetStatus()); s != "" {
			status = swarm.TaskStatus(s)
		}
		resultRaw, err := structToRawJSON(req.GetResult())
		if err != nil {
			return InternalSwarmCompleteResponse{}, err
		}
		artifacts := make([]swarm.ArtifactHandle, 0, len(req.GetArtifacts()))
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
			ExpectedSwarmID:  scopedSwarm,
		})
		if err != nil {
			return InternalSwarmCompleteResponse{}, err
		}
		return InternalSwarmCompleteResponse{OK: true, Task: res.Task, Dispatch: res.Dispatch}, nil
	})
}

// CancelDelegation handles POST /v1/delegate/cancel.
func (h *Handler) CancelDelegation(ctx context.Context, c *app.RequestContext) {
	if err := h.requireSwarm("Delegation service is not configured."); err != nil {
		pack.Error(c, err)
		return
	}
	pack.RunJSON(ctx, c, func(ctx context.Context, c *app.RequestContext, req *orchmodel.CancelDelegationRequest) (InternalSwarmCancelResponse, error) {
		scope, scopedSwarm, _, err := resolvePublicCollabRequest(ctx, c, req.FromBotId, req.FromSessionId, req.SwarmId, true, true)
		if err != nil {
			return InternalSwarmCancelResponse{}, err
		}
		res, err := h.swarm.Cancel(ctx, swarm.CancelTaskInput{
			TaskID:           strings.TrimSpace(req.GetTaskId()),
			CallerSessionID:  scope.SessionID,
			CallerBotID:      scope.BotID,
			CallerDispatchID: scope.DispatchID,
			ExpectedSwarmID:  scopedSwarm,
			Reason:           req.Reason,
		})
		if err != nil {
			return InternalSwarmCancelResponse{}, err
		}
		return InternalSwarmCancelResponse{
			OK:           true,
			TaskID:       res.TaskID,
			DispatchID:   res.DispatchID,
			Status:       res.Status,
			RunCancelled: res.RunCancelled,
			Reason:       res.Reason,
			Task:         res.Task,
			Dispatch:     res.Dispatch,
		}, nil
	})
}

var (
	allowedSwarmSpawnItemKeys = map[string]struct{}{
		"to":              {},
		"title":           {},
		"spec":            {},
		"worktree_id":     {},
		"worktree_mode":   {},
		"work_item_id":    {},
		"max_attempts":    {},
		"harness_id":      {},
		"model":           {},
		"thinking_effort": {},
	}

	nonNullSwarmSpawnItemKeys = map[string]struct{}{
		"to":            {},
		"title":         {},
		"spec":          {},
		"worktree_mode": {},
		"max_attempts":  {},
	}
)

// validateStrictSwarmSpawnItems validates every element of the nested items
// array in POST /v1/delegate/start: rejects null or non-object elements,
// unknown or case-variant JSON keys, and explicit JSON null on non-nullable
// item fields while allowing nullable fields (worktree_id, work_item_id).
func validateStrictSwarmSpawnItems(fields pack.FieldSet) error {
	rawItemsField, ok := fields["items"]
	if !ok {
		return nil
	}
	trimmed := bytes.TrimSpace(rawItemsField)
	if bytes.Equal(trimmed, []byte("null")) {
		return errno.ValidationError.WithMessage(`Field "items" cannot be null.`).
			WithDetails(map[string]string{"field": "items"})
	}
	var rawItems []json.RawMessage
	if err := json.Unmarshal(trimmed, &rawItems); err != nil {
		return errno.ValidationError.WithMessage(`Field "items" must be a JSON array.`).
			WithDetails(map[string]string{"field": "items"})
	}
	for i, rawItem := range rawItems {
		if err := validateSingleSwarmSpawnItem(i, rawItem); err != nil {
			return err
		}
	}
	return nil
}

func validateSingleSwarmSpawnItem(idx int, rawItem json.RawMessage) error {
	trimmed := bytes.TrimSpace(rawItem)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return errno.ValidationError.WithMessage(fmt.Sprintf("items[%d] must be a non-null JSON object.", idx)).
			WithDetails(map[string]string{"field": fmt.Sprintf("items[%d]", idx)})
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil || obj == nil {
		return errno.ValidationError.WithMessage(fmt.Sprintf("items[%d] must be a JSON object.", idx)).
			WithDetails(map[string]string{"field": fmt.Sprintf("items[%d]", idx)})
	}
	for k, v := range obj {
		if _, allowed := allowedSwarmSpawnItemKeys[k]; !allowed {
			return errno.ValidationError.WithMessage(fmt.Sprintf("json: unknown field %q in items[%d]", k, idx)).
				WithDetails(map[string]string{"field": fmt.Sprintf("items[%d].%s", idx, k)})
		}
		if _, nonNull := nonNullSwarmSpawnItemKeys[k]; nonNull && bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			return errno.ValidationError.WithMessage(fmt.Sprintf("Field %q in items[%d] cannot be null.", k, idx)).
				WithDetails(map[string]string{"field": fmt.Sprintf("items[%d].%s", idx, k)})
		}
	}
	return nil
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

package orchestrate

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// Complete applies a fenced worker progress or terminal status update to a
// Swarm task, rejecting stale dispatch_id tokens with 409 STALE_DISPATCH and
// enforcing reverse close gates against unfinished child dispatches.
func (s *SwarmService) Complete(ctx context.Context, in CompleteTaskInput) (*CompleteTaskResult, error) {
	status := in.Status
	if status == "" {
		status = SwarmTaskCompleted
	}
	if err := s.verifyDispatchReportScope(ctx, in.TaskID, in.DispatchID, in.CallerSessionID, in.CallerBotID, in.CallerDispatchID, in.ExpectedSwarmID); err != nil {
		return nil, err
	}
	if status == SwarmTaskCancelled {
		return nil, errno.SwarmScopeForbidden.WithMessage(
			fmt.Sprintf("Worker %q cannot self-cancel assigned task %q.", in.CallerBotID, in.TaskID),
		)
	}
	mergedResultStr, hasResult, err := mergeResultAndSummary(in.Result, in.Summary)
	if err != nil {
		return nil, err
	}
	var mergedResult *string
	if hasResult {
		mergedResult = &mergedResultStr
	}
	if status == SwarmTaskCompleted {
		if err := s.guardDirectCompletion(ctx, in.TaskID); err != nil {
			return nil, err
		}
	}

	outcome, err := s.fencedUpdateTask(ctx, fencedUpdateParams{
		taskID:     in.TaskID,
		dispatchID: in.DispatchID,
		newStatus:  status,
		resultJSON: mergedResult,
	})
	if err != nil {
		return nil, err
	}
	if !outcome.applied || outcome.dispatch == nil {
		if outcome.dispatch != nil {
			s.publishDispatchEvent(outcome.dispatch, outcome.task.SwarmID, dal.ChangeActionUpdated)
		}
		return nil, staleDispatchErr(in.TaskID, in.DispatchID, outcome.activeDispatchID)
	}

	taskView, err := s.hydrateAndPublishTask(ctx, outcome.task, dal.ChangeActionUpdated)
	if err != nil {
		return nil, err
	}
	s.publishDispatchEvent(outcome.dispatch, outcome.task.SwarmID, dal.ChangeActionUpdated)

	if status == SwarmTaskCompleted || status == SwarmTaskFailed {
		s.releaseExternalLeases(ctx, outcome.dispatch.ID)
		_, _ = s.EvaluateDAGConvergence(ctx, outcome.task.SwarmID)
		_ = s.notifyCoordinatorSettled(ctx, outcome.task, outcome.dispatch.ID, in.CallerSessionID, in.CallerBotID, status, mergedResult)
	}
	return &CompleteTaskResult{
		Task:     taskView,
		Dispatch: rowToSwarmDispatchView(outcome.dispatch),
	}, nil
}

func (s *SwarmService) guardDirectCompletion(ctx context.Context, taskID string) error {
	taskRow, err := s.getTaskRow(ctx, taskID)
	if err != nil {
		return err
	}
	if taskRow.VerificationPolicyJSON != nil && strings.TrimSpace(*taskRow.VerificationPolicyJSON) != "" {
		return errno.SwarmInvalidState.WithMessage(
			fmt.Sprintf("Task %q has a verification_policy configured and cannot bypass verification via direct completion; use submit instead.", taskID),
		)
	}
	return s.enforceReverseCloseGate(ctx, taskRow)
}

// Submit validates a 4 KB structured HandoffPayload, transitions the task into
// awaiting_verification under fencing, executes the deterministic verifier
// gate, and applies rework/circuit-breaking or verified completion.
func (s *SwarmService) Submit(ctx context.Context, in SubmitTaskInput) (*SwarmVerificationOutcome, error) {
	if err := s.verifyDispatchReportScope(ctx, in.TaskID, in.DispatchID, in.CallerSessionID, in.CallerBotID, in.CallerDispatchID, in.ExpectedSwarmID); err != nil {
		return nil, err
	}
	handoff, handoffJSON, err := ValidateHandoffPayload(in.HandoffPayload)
	if err != nil {
		return nil, err
	}
	if handoff.TaskID != in.TaskID || handoff.DispatchID != in.DispatchID {
		return nil, errno.SwarmInvalidState.WithMessage("HandoffPayload task_id and dispatch_id must match the submitted task and dispatch.")
	}
	currentTask, err := s.getTaskRow(ctx, in.TaskID)
	if err != nil {
		return nil, err
	}
	if err := s.enforceReverseCloseGate(ctx, currentTask); err != nil {
		return nil, err
	}

	awaiting, err := s.fencedUpdateTask(ctx, fencedUpdateParams{
		taskID:             in.TaskID,
		dispatchID:         in.DispatchID,
		newStatus:          SwarmTaskAwaitingVerification,
		handoffPayloadJSON: &handoffJSON,
	})
	if err != nil {
		return nil, err
	}
	if !awaiting.applied || awaiting.dispatch == nil {
		if awaiting.dispatch != nil {
			s.publishDispatchEvent(awaiting.dispatch, awaiting.task.SwarmID, dal.ChangeActionUpdated)
		}
		return nil, staleDispatchErr(in.TaskID, in.DispatchID, awaiting.activeDispatchID)
	}

	taskRow := awaiting.task
	taskView, err := s.hydrateAndPublishTask(ctx, taskRow, dal.ChangeActionUpdated)
	if err != nil {
		return nil, err
	}

	policy := loadStoredVerificationPolicy(taskRow)
	if policy == nil {
		return s.finalizeVerifiedCompletion(ctx, taskRow.ID, in.DispatchID, handoff, nil, in.CallerSessionID, in.CallerBotID)
	}
	return s.evaluateSubmitPolicy(ctx, taskRow, taskView, awaiting.dispatch, handoff, *policy, in)
}

func (s *SwarmService) evaluateSubmitPolicy(
	ctx context.Context,
	taskRow *model.SwarmTask,
	taskView SwarmTaskView,
	dispatchRow *model.SwarmDispatch,
	handoff HandoffPayload,
	policy VerificationPolicy,
	in SubmitTaskInput,
) (*SwarmVerificationOutcome, error) {
	wtPath := s.resolveWorktreePath(ctx, taskRow.WorktreeID)
	fallbackSHA := "no-worktree"
	if handoff.HeadSHA != nil && strings.TrimSpace(*handoff.HeadSHA) != "" {
		fallbackSHA = strings.TrimSpace(*handoff.HeadSHA)
	}
	receiptRow, passed, err := s.verifier.RunDeterministicGate(ctx, DeterministicGateInput{
		TaskID:          taskRow.ID,
		DispatchID:      in.DispatchID,
		WorktreePath:    wtPath,
		Policy:          policy,
		FallbackHeadSHA: fallbackSHA,
	})
	if err != nil {
		return nil, err
	}
	rv := rowToVerificationReceiptView(receiptRow)
	if !passed {
		summary := receiptRow.StdoutTail
		if strings.TrimSpace(summary) == "" {
			summary = fmt.Sprintf("Verification exited with code %d.", receiptRow.ExitCode)
		}
		return s.handleVerificationRejection(ctx, taskRow, in.DispatchID, rv, summary, in.CallerSessionID, in.CallerBotID)
	}
	if policy.RequireIndependentReview {
		return &SwarmVerificationOutcome{
			Task:            taskView,
			Dispatch:        rowToSwarmDispatchView(dispatchRow),
			Receipt:         &rv,
			Verdict:         "awaiting_independent_review",
			PromotedTaskIDs: []string{},
		}, nil
	}
	return s.finalizeVerifiedCompletion(ctx, taskRow.ID, in.DispatchID, handoff, &rv, in.CallerSessionID, in.CallerBotID)
}

// Review records an independent reviewer's verdict on an awaiting_verification
// task, enforcing swarm scope, non-self-review, active-dispatch fencing (409
// STALE_DISPATCH), and verifier circuit-breaking.
func (s *SwarmService) Review(ctx context.Context, in ReviewTaskInput) (*SwarmVerificationOutcome, error) {
	if in.Verdict != VerdictApproved && in.Verdict != VerdictChangesRequested {
		return nil, errno.ValidationError.WithMessage("verdict must be 'approved' or 'changes_requested'.")
	}
	taskRow, err := s.getTaskRow(ctx, in.TaskID)
	if err != nil {
		return nil, err
	}
	if err := s.verifyReviewScope(ctx, taskRow, in.CallerSessionID, in.ExpectedSwarmID); err != nil {
		return nil, err
	}
	if taskRow.Status != string(SwarmTaskAwaitingVerification) || taskRow.ActiveDispatchID == nil {
		return nil, errno.SwarmInvalidState.WithMessage(
			fmt.Sprintf("Task %q is in status %q, expected %q.", taskRow.ID, taskRow.Status, SwarmTaskAwaitingVerification),
		)
	}

	policy := loadStoredVerificationPolicy(taskRow)
	var expectedReviewer *string
	if policy != nil {
		expectedReviewer = policy.ReviewerBotID
	}
	updatedReceipt, err := s.verifier.RecordIndependentReview(ctx, RecordReviewInput{
		ReceiptID:             in.ReceiptID,
		ReviewerBotID:         in.ReviewerBotID,
		WorkerBotID:           taskRow.AssignedBotID,
		Verdict:               in.Verdict,
		Notes:                 in.Notes,
		ExpectedTaskID:        taskRow.ID,
		ExpectedDispatchID:    *taskRow.ActiveDispatchID,
		ExpectedReviewerBotID: expectedReviewer,
	})
	if err != nil {
		return nil, err
	}
	rv := rowToVerificationReceiptView(updatedReceipt)

	workerSID := taskRow.CoordinatorSessionID
	if taskRow.AssignedSessionID != nil {
		workerSID = *taskRow.AssignedSessionID
	}
	workerBot := in.ReviewerBotID
	if taskRow.AssignedBotID != nil {
		workerBot = *taskRow.AssignedBotID
	}

	if in.Verdict == VerdictChangesRequested {
		summary := "Independent reviewer requested changes."
		if in.Notes != nil && strings.TrimSpace(*in.Notes) != "" {
			summary = strings.TrimSpace(*in.Notes)
		}
		return s.handleVerificationRejection(ctx, taskRow, *taskRow.ActiveDispatchID, rv, summary, workerSID, workerBot)
	}

	handoff := HandoffPayload{
		SchemaVersion:   "1.0",
		TaskID:          taskRow.ID,
		DispatchID:      *taskRow.ActiveDispatchID,
		Summary:         "Approved by independent reviewer.",
		ChangedFiles:    []HandoffChangedFile{},
		UnresolvedRisks: []string{},
	}
	if taskRow.HandoffPayloadJSON != nil && strings.TrimSpace(*taskRow.HandoffPayloadJSON) != "" {
		if parsed, _, pErr := ValidateHandoffPayload(json.RawMessage(*taskRow.HandoffPayloadJSON)); pErr == nil {
			handoff = parsed
		}
	}
	return s.finalizeVerifiedCompletion(ctx, taskRow.ID, *taskRow.ActiveDispatchID, handoff, &rv, workerSID, workerBot)
}

func (s *SwarmService) finalizeVerifiedCompletion(
	ctx context.Context,
	taskID, dispatchID string,
	handoff HandoffPayload,
	receiptView *VerificationReceiptView,
	workerSID, workerBotID string,
) (*SwarmVerificationOutcome, error) {
	var latestReceiptID *string
	if receiptView != nil {
		idCopy := receiptView.ID
		shaCopy := receiptView.HeadSHA
		handoff.VerificationReceiptID = &idCopy
		handoff.HeadSHA = &shaCopy
		latestReceiptID = &idCopy
	}
	resBytes, err := marshalJSONNoEscape(handoff)
	if err != nil {
		return nil, err
	}
	resStr := string(resBytes)
	outcome, err := s.fencedUpdateTask(ctx, fencedUpdateParams{
		taskID:          taskID,
		dispatchID:      dispatchID,
		newStatus:       SwarmTaskCompleted,
		resultJSON:      &resStr,
		latestReceiptID: latestReceiptID,
	})
	if err != nil {
		return nil, err
	}
	if !outcome.applied || outcome.dispatch == nil {
		return nil, staleDispatchErr(taskID, dispatchID, outcome.activeDispatchID)
	}
	s.releaseExternalLeases(ctx, dispatchID)
	taskView, err := s.hydrateAndPublishTask(ctx, outcome.task, dal.ChangeActionUpdated)
	if err != nil {
		return nil, err
	}
	s.publishDispatchEvent(outcome.dispatch, outcome.task.SwarmID, dal.ChangeActionUpdated)
	_, _ = s.EvaluateDAGConvergence(ctx, outcome.task.SwarmID)
	_ = s.notifyCoordinatorSettled(ctx, outcome.task, dispatchID, workerSID, workerBotID, SwarmTaskCompleted, &resStr)
	return &SwarmVerificationOutcome{
		Task:            taskView,
		Dispatch:        rowToSwarmDispatchView(outcome.dispatch),
		Receipt:         receiptView,
		Verdict:         "verified_completed",
		PromotedTaskIDs: outcome.promotedTaskIDs,
	}, nil
}

func (s *SwarmService) handleVerificationRejection(
	ctx context.Context,
	taskRow *model.SwarmTask,
	dispatchID string,
	receiptView VerificationReceiptView,
	failureSummary, callerSID, callerBotID string,
) (*SwarmVerificationOutcome, error) {
	nextFailures := taskRow.FailureCount + 1
	maxAttempts := max(int64(1), taskRow.MaxAttempts)
	circuitBroken := nextFailures >= maxAttempts

	rejBytes, err := marshalJSONNoEscape(struct {
		VerificationReceiptID string `json:"verification_receipt_id"`
		FailureCount          int64  `json:"failure_count"`
		MaxAttempts           int64  `json:"max_attempts"`
		CircuitBroken         bool   `json:"circuit_broken"`
		FailureSummary        string `json:"failure_summary"`
	}{
		VerificationReceiptID: receiptView.ID,
		FailureCount:          nextFailures,
		MaxAttempts:           maxAttempts,
		CircuitBroken:         circuitBroken,
		FailureSummary:        truncateRunes(failureSummary, 2000),
	})
	if err != nil {
		return nil, err
	}
	rejStr := string(rejBytes)
	if circuitBroken {
		return s.circuitBreakRejectedTask(ctx, taskRow.ID, dispatchID, receiptView, rejStr, callerSID, callerBotID)
	}
	return s.reworkRejectedTask(ctx, taskRow, dispatchID, receiptView, rejStr, failureSummary, nextFailures, maxAttempts, callerBotID)
}

func (s *SwarmService) circuitBreakRejectedTask(
	ctx context.Context,
	taskID, dispatchID string,
	receiptView VerificationReceiptView,
	rejStr, callerSID, callerBotID string,
) (*SwarmVerificationOutcome, error) {
	override := SwarmDispatchCircuitBroken
	outcome, err := s.fencedUpdateTask(ctx, fencedUpdateParams{
		taskID:                 taskID,
		dispatchID:             dispatchID,
		newStatus:              SwarmTaskFailed,
		resultJSON:             &rejStr,
		incrementFailureCount:  true,
		dispatchStatusOverride: &override,
	})
	if err != nil {
		return nil, err
	}
	if !outcome.applied || outcome.dispatch == nil {
		return nil, staleDispatchErr(taskID, dispatchID, outcome.activeDispatchID)
	}
	s.releaseExternalLeases(ctx, dispatchID)
	taskView, err := s.hydrateAndPublishTask(ctx, outcome.task, dal.ChangeActionUpdated)
	if err != nil {
		return nil, err
	}
	s.publishDispatchEvent(outcome.dispatch, outcome.task.SwarmID, dal.ChangeActionUpdated)
	_, _ = s.EvaluateDAGConvergence(ctx, outcome.task.SwarmID)
	_ = s.notifyCoordinatorSettled(ctx, outcome.task, dispatchID, callerSID, callerBotID, SwarmTaskFailed, &rejStr)
	fc := outcome.task.FailureCount
	return &SwarmVerificationOutcome{
		Task:            taskView,
		Dispatch:        rowToSwarmDispatchView(outcome.dispatch),
		Receipt:         &receiptView,
		Verdict:         "circuit_broken",
		FailureCount:    &fc,
		PromotedTaskIDs: []string{},
	}, nil
}

func (s *SwarmService) reworkRejectedTask(
	ctx context.Context,
	taskRow *model.SwarmTask,
	dispatchID string,
	receiptView VerificationReceiptView,
	rejStr, failureSummary string,
	nextFailures, maxAttempts int64,
	callerBotID string,
) (*SwarmVerificationOutcome, error) {
	rework, err := s.fencedUpdateTask(ctx, fencedUpdateParams{
		taskID:                taskRow.ID,
		dispatchID:            dispatchID,
		newStatus:             SwarmTaskReady,
		resultJSON:            &rejStr,
		incrementFailureCount: true,
	})
	if err != nil {
		return nil, err
	}
	if !rework.applied || rework.dispatch == nil {
		return nil, staleDispatchErr(taskRow.ID, dispatchID, rework.activeDispatchID)
	}
	targetBot := callerBotID
	if taskRow.AssignedBotID != nil && *taskRow.AssignedBotID != "" {
		targetBot = *taskRow.AssignedBotID
	}
	coordBot := callerBotID
	if taskRow.OriginBotID != nil && *taskRow.OriginBotID != "" {
		coordBot = *taskRow.OriginBotID
	}
	reason := fmt.Sprintf("Verifier rejected (attempt %d/%d): %s", nextFailures, maxAttempts, truncateRunes(failureSummary, 1000))
	reassigned, err := s.Reassign(ctx, ReassignTaskInput{
		TaskID:          taskRow.ID,
		To:              targetBot,
		CallerSessionID: taskRow.CoordinatorSessionID,
		CallerBotID:     coordBot,
		WorktreeID:      taskRow.WorktreeID,
		Reason:          &reason,
		DispatchRun:     true,
	})
	if err != nil {
		return nil, err
	}
	fc := rework.task.FailureCount
	return &SwarmVerificationOutcome{
		Task:            reassigned.Task,
		Dispatch:        reassigned.Dispatch,
		Receipt:         &receiptView,
		Verdict:         "rework_dispatched",
		FailureCount:    &fc,
		PromotedTaskIDs: []string{},
	}, nil
}

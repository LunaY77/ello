package swarm

// Event-driven synchronous Swarm task waiting (`ello swarm wait`).
//
// Concurrency & liveness invariants:
//   - Zero missed wakeups: Wait registers a buffered(1) waiter channel under
//     waitMu BEFORE performing its post-registration SQLite double-check, so a
//     concurrent Submit/Complete/Review/Cancel transition can never slip through
//     the gap between query and sleep.
//   - Anti-deadlock early exit: even when `--until awaiting_verification` is
//     requested, any terminal transition (`completed`, `failed`, `cancelled`)
//     wakes the waiter immediately with `matched_until: false` so coordinators
//     never block until timeout on crashed or cancelled workers.
//   - LLM concurrency slot safety: waits with timeout >= 5s release the caller's
//     ConcurrencyGate permit (`waiting_for_peer`) before blocking and
//     unconditionally call ReacquireLLMSlot before returning.
//   - Zero dropped events on timeout/cancel: timeout and cancellation paths
//     unregister the waiter AND drain waiter.ch while holding waitMu so a wake
//     delivered concurrently with timer expiry (especially one that suppressed
//     a cold wake via inline consumption) is honored instead of dropped.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// WaitUntilMode defines the target lifecycle condition for Service.Wait.
type WaitUntilMode string

// Supported `--until` modes and timeout bounds for `ello swarm wait`.
const (
	WaitUntilActionable           WaitUntilMode = "actionable"
	WaitUntilAwaitingVerification WaitUntilMode = "awaiting_verification"
	WaitUntilTerminal             WaitUntilMode = "terminal"

	DefaultSwarmWaitTimeout  = 300 * time.Second
	MaxSwarmWaitTimeout      = 3600 * time.Second
	MinSlotReleaseWaitWindow = 5 * time.Second
)

// WaitTaskInput captures parameters for Service.Wait (`POST /internal/v1/swarm/wait`).
type WaitTaskInput struct {
	TaskID          string
	Until           WaitUntilMode
	Timeout         time.Duration
	CallerSessionID string
	CallerBotID     string
	CallerRunID     *string
	ExpectedSwarmID *string
}

// WaitTaskResult reports the outcome of a synchronous `ello swarm wait` call.
type WaitTaskResult struct {
	TaskID                  string     `json:"task_id"`
	Status                  TaskStatus `json:"status"`
	WaitStatus              string     `json:"wait_status"`
	Until                   string     `json:"until"`
	MatchedUntil            bool       `json:"matched_until"`
	TimedOut                bool       `json:"timed_out"`
	Task                    TaskView   `json:"task"`
	ActiveReceiptID         *string    `json:"active_receipt_id,omitempty"`
	ReviewCommand           *string    `json:"review_command,omitempty"`
	InlineConsumedMessageID *string    `json:"inline_consumed_message_id,omitempty"`
}

// ParseWaitUntilMode validates and normalizes `--until` (defaulting empty to actionable).
func ParseWaitUntilMode(raw string) (WaitUntilMode, error) {
	switch strings.TrimSpace(raw) {
	case "", string(WaitUntilActionable):
		return WaitUntilActionable, nil
	case string(WaitUntilAwaitingVerification):
		return WaitUntilAwaitingVerification, nil
	case string(WaitUntilTerminal):
		return WaitUntilTerminal, nil
	default:
		return "", errno.ValidationError.WithMessage(
			fmt.Sprintf("Invalid until %q (allowed: actionable|awaiting_verification|terminal).", raw),
		)
	}
}

func evaluateWaitCondition(status TaskStatus, until WaitUntilMode) (done bool, matched bool) {
	isTerminal := isTerminalSwarmTaskStatus(status)
	isAwaiting := status == SwarmTaskAwaitingVerification
	switch until {
	case WaitUntilActionable:
		if isAwaiting || isTerminal {
			return true, true
		}
	case WaitUntilAwaitingVerification:
		if isAwaiting {
			return true, true
		}
		if isTerminal {
			// Anti-deadlock protection: terminal task can never reach awaiting_verification.
			return true, false
		}
	case WaitUntilTerminal:
		if isTerminal {
			return true, true
		}
	}
	return false, false
}

// Wait blocks synchronously until taskID satisfies in.Until (or enters a
// terminal state preventing `--until awaiting_verification`), releasing the
// caller's LLM concurrency slot when timeout >= 5s and reacquiring it before
// returning.
func (s *Service) Wait(ctx context.Context, in WaitTaskInput) (*WaitTaskResult, error) {
	taskID := strings.TrimSpace(in.TaskID)
	if taskID == "" {
		return nil, errno.ValidationError.WithMessage("task_id is required.")
	}
	until, err := ParseWaitUntilMode(string(in.Until))
	if err != nil {
		return nil, err
	}
	effTimeout := in.Timeout
	if effTimeout <= 0 {
		effTimeout = DefaultSwarmWaitTimeout
	}
	if effTimeout > MaxSwarmWaitTimeout {
		return nil, errno.ValidationError.WithMessage("timeout_seconds must be > 0 and <= 3600.")
	}

	taskRow, err := s.getTaskRow(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if err := s.verifyTaskMutationScope(ctx, taskRow, in.CallerSessionID, in.ExpectedSwarmID); err != nil {
		return nil, err
	}

	callerRunID := ""
	if in.CallerRunID != nil {
		callerRunID = strings.TrimSpace(*in.CallerRunID)
	}
	if callerRunID == "" && s.scheduler != nil && strings.TrimSpace(in.CallerSessionID) != "" {
		callerRunID = strings.TrimSpace(s.scheduler.ActiveRunID(in.CallerSessionID))
	}

	// Fast pre-registration check: only exit on awaiting_verification once the
	// deterministic gate has finished and a pending verification receipt exists
	// for a task requiring independent review. Also consume any coordinator
	// wake notification for this active dispatch inline to avoid a double wake.
	if done, matched, rErr := s.isTaskReadyForWaitCondition(ctx, taskRow, until); rErr != nil {
		return nil, rErr
	} else if done {
		inlineMsgID := s.consumeCoordinatorWakeIfApplicable(ctx, taskRow, in.CallerSessionID, callerRunID, "")
		return s.buildWaitResultFromRow(ctx, taskRow, until, matched, false, false, inlineMsgID)
	}

	var runIDPtr *string
	if callerRunID != "" {
		rCopy := callerRunID
		runIDPtr = &rCopy
	}

	waiter := &swarmTaskWaiter{
		ctx:             ctx,
		taskID:          taskRow.ID,
		callerSessionID: strings.TrimSpace(in.CallerSessionID),
		callerRunID:     runIDPtr,
		until:           until,
		ch:              make(chan swarmTaskWakeEvent, 1),
	}
	if !s.taskWaiters.register(waiter) {
		return s.buildWaitResultFromRow(context.WithoutCancel(ctx), taskRow, until, false, false, true, "")
	}
	registered := true
	defer func() {
		if registered {
			_, _ = s.taskWaiters.unregisterAndDrain(waiter)
		}
	}()

	// Post-registration SQLite double-check (eliminates race between query & register).
	latestRow, err := s.getTaskRow(ctx, taskRow.ID)
	if err != nil {
		return nil, err
	}
	if done, matched, rErr := s.isTaskReadyForWaitCondition(ctx, latestRow, until); rErr != nil {
		return nil, rErr
	} else if done {
		ev, _ := s.taskWaiters.unregisterAndDrain(waiter)
		registered = false
		inlineMsgID := s.consumeCoordinatorWakeIfApplicable(ctx, latestRow, in.CallerSessionID, callerRunID, ev.inlineMessageID)
		return s.buildWaitResultFromRow(ctx, latestRow, until, matched, false, false, inlineMsgID)
	}

	slotReleased := false
	if effTimeout >= MinSlotReleaseWaitWindow && s.scheduler != nil && callerRunID != "" && s.scheduler.IsRunActive(callerRunID) {
		select {
		case ev := <-waiter.ch:
			registered = false
			return s.buildWaitResultAfterWake(ctx, taskRow.ID, until, ev)
		default:
			if rErr := s.scheduler.ReleaseLLMSlot(ctx, callerRunID, "waiting_for_peer", taskRow.ID, ""); rErr == nil {
				slotReleased = true
			}
		}
	}
	reacquireCount := 0
	defer func() {
		if slotReleased && s.scheduler != nil && callerRunID != "" {
			if rErr := s.scheduler.ReacquireLLMSlot(context.WithoutCancel(ctx), callerRunID, taskRow.ID, reacquireCount); rErr != nil &&
				!errors.Is(rErr, context.Canceled) && !errors.Is(rErr, context.DeadlineExceeded) {
				s.logger.Warn("swarm: failed to reacquire LLM slot after swarm wait", "run_id", callerRunID, "task_id", taskRow.ID, "err", rErr)
			}
		}
	}()

	timer := time.NewTimer(effTimeout)
	defer timer.Stop()

	select {
	case ev := <-waiter.ch:
		registered = false
		reacquireCount = 1
		return s.buildWaitResultAfterWake(ctx, taskRow.ID, until, ev)
	case <-timer.C:
		ev, drained := s.taskWaiters.unregisterAndDrain(waiter)
		registered = false
		if drained {
			reacquireCount = 1
			return s.buildWaitResultAfterWake(ctx, taskRow.ID, until, ev)
		}
		freshRow, rErr := s.getTaskRow(ctx, taskRow.ID)
		if rErr != nil {
			freshRow = latestRow
		}
		if done, matched, cErr := s.isTaskReadyForWaitCondition(ctx, freshRow, until); cErr == nil && done {
			reacquireCount = 1
			inlineMsgID := s.consumeCoordinatorWakeIfApplicable(ctx, freshRow, in.CallerSessionID, callerRunID, "")
			return s.buildWaitResultFromRow(ctx, freshRow, until, matched, false, false, inlineMsgID)
		}
		return s.buildWaitResultFromRow(ctx, freshRow, until, false, true, false, "")
	case <-ctx.Done():
		ev, drained := s.taskWaiters.unregisterAndDrain(waiter)
		registered = false
		if drained {
			return s.buildWaitResultAfterWake(context.WithoutCancel(ctx), taskRow.ID, until, ev)
		}
		freshRow, rErr := s.getTaskRow(context.WithoutCancel(ctx), taskRow.ID)
		if rErr != nil {
			freshRow = latestRow
		}
		return s.buildWaitResultFromRow(context.WithoutCancel(ctx), freshRow, until, false, false, true, "")
	case <-s.taskWaiters.closedCh:
		ev, drained := s.taskWaiters.unregisterAndDrain(waiter)
		registered = false
		if drained {
			return s.buildWaitResultAfterWake(context.WithoutCancel(ctx), taskRow.ID, until, ev)
		}
		return s.buildWaitResultFromRow(context.WithoutCancel(ctx), latestRow, until, false, false, true, "")
	}
}

func (s *Service) buildWaitResultAfterWake(
	ctx context.Context,
	taskID string,
	until WaitUntilMode,
	ev swarmTaskWakeEvent,
) (*WaitTaskResult, error) {
	freshRow, err := s.getTaskRow(ctx, taskID)
	if err != nil {
		return nil, err
	}
	status := projectPublicSwarmTaskStatus(freshRow.Status)
	_, matched := evaluateWaitCondition(status, until)
	res, err := s.buildWaitResultFromRow(ctx, freshRow, until, matched, false, false, ev.inlineMessageID)
	if err != nil {
		return nil, err
	}
	if res.ActiveReceiptID == nil && strings.TrimSpace(ev.receiptID) != "" {
		rc := strings.TrimSpace(ev.receiptID)
		res.ActiveReceiptID = &rc
	}
	if res.ReviewCommand == nil && strings.TrimSpace(ev.reviewCommand) != "" {
		cmd := strings.TrimSpace(ev.reviewCommand)
		res.ReviewCommand = &cmd
	}
	return res, nil
}

func (s *Service) buildWaitResultFromRow(
	ctx context.Context,
	row *model.SwarmTask,
	until WaitUntilMode,
	matched bool,
	timedOut bool,
	cancelled bool,
	inlineMsgID string,
) (*WaitTaskResult, error) {
	view, err := s.hydrateSingleTask(ctx, row)
	if err != nil {
		return nil, err
	}
	waitStatus := "matched"
	switch {
	case cancelled:
		waitStatus = "cancelled"
	case timedOut:
		waitStatus = "timeout"
	case !matched:
		waitStatus = "terminal_exit"
	}
	var reviewCmd *string
	if view.Status == SwarmTaskAwaitingVerification && view.ActiveReceiptID != nil && strings.TrimSpace(*view.ActiveReceiptID) != "" {
		cmd := fmt.Sprintf(
			"ello swarm review --task %s --receipt %s --verdict approved|changes_requested --notes '...'",
			view.ID, strings.TrimSpace(*view.ActiveReceiptID),
		)
		reviewCmd = &cmd
	}
	var inlinePtr *string
	if strings.TrimSpace(inlineMsgID) != "" {
		m := strings.TrimSpace(inlineMsgID)
		inlinePtr = &m
	}
	return &WaitTaskResult{
		TaskID:                  view.ID,
		Status:                  view.Status,
		WaitStatus:              waitStatus,
		Until:                   string(until),
		MatchedUntil:            matched,
		TimedOut:                timedOut,
		Task:                    view,
		ActiveReceiptID:         view.ActiveReceiptID,
		ReviewCommand:           reviewCmd,
		InlineConsumedMessageID: inlinePtr,
	}, nil
}

// isTaskReadyForWaitCondition verifies whether row genuinely satisfies until.
// In particular, Submit marks a task `awaiting_verification` BEFORE executing
// the potentially slow RunDeterministicGate; this guard ensures `Wait` does
// NOT wake prematurely while the deterministic gate is still running or for
// tasks that do not require independent review, requiring both
// `policy.RequireIndependentReview == true` and an already-persisted pending
// verification receipt for `row.ActiveDispatchID`.
func (s *Service) isTaskReadyForWaitCondition(
	ctx context.Context,
	row *model.SwarmTask,
	until WaitUntilMode,
) (done bool, matched bool, err error) {
	if row == nil {
		return false, false, nil
	}
	status := projectPublicSwarmTaskStatus(row.Status)
	done, matched = evaluateWaitCondition(status, until)
	if !done || status != SwarmTaskAwaitingVerification {
		return done, matched, nil
	}
	policy, _, pErr := loadStoredVerificationPolicy(row)
	if pErr != nil || policy == nil || !policy.RequireIndependentReview {
		return false, false, nil
	}
	if row.ActiveDispatchID == nil || strings.TrimSpace(*row.ActiveDispatchID) == "" {
		return false, false, nil
	}
	vr := s.db.ReaderQuery.VerificationReceipt
	cnt, qErr := vr.WithContext(ctx).
		Where(
			vr.TaskID.Eq(row.ID),
			vr.DispatchID.Eq(strings.TrimSpace(*row.ActiveDispatchID)),
			vr.ReviewVerdict.IsNull(),
		).
		Count()
	if qErr != nil {
		return false, false, qErr
	}
	if cnt == 0 {
		return false, false, nil
	}
	return true, matched, nil
}

package automation

import (
	"context"
	"fmt"
	"strings"

	"github.com/LunaY77/ello/server/biz/service/hostbridge"
)

type batchAccumulator struct {
	hostKind          BrowserHostKind
	latestURL         string
	latestTitle       string
	results           []BrowserBatchStepResult
	stoppedAt         *int
	pausedHandoff     bool
	handoffInboxID    *string
	anyNavigated      bool
	consoleErrors     []string
	dialogs           []string
	downloads         []string
	blockedPrint      bool
	lastDeltaSnapshot *string
	finalDetection    *HandoffDetection
}

// ExecuteBatch runs a multi-step browser batch with permission preflight,
// step-by-step per-tab locking (allowing concurrent human takeover between
// steps), bail-on-failure, and 18-category handoff pausing.
func (s *BrowserService) ExecuteBatch(
	ctx context.Context,
	browserTabID string,
	batchReq BrowserBatchRequest,
	execCtx BrowserExecutionContext,
) (BrowserBatchResult, error) {
	validID, err := ValidateBrowserTabID(browserTabID)
	if err != nil {
		return BrowserBatchResult{}, err
	}
	if err := batchReq.Validate(s.allowedFileRoots); err != nil {
		return BrowserBatchResult{}, err
	}
	normCtx, err := execCtx.Normalized()
	if err != nil {
		return BrowserBatchResult{}, err
	}

	mu := s.ledger.TabMutex(validID)
	mu.Lock()
	tab, err := s.GetTab(ctx, validID)
	if err != nil {
		mu.Unlock()
		return BrowserBatchResult{}, err
	}
	if tab.ControlOwner != ControlOwnerAgent || tab.HandoffActive {
		mu.Unlock()
		return handoffBlockedBatchResult(tab, batchReq, nil, 0), nil
	}
	capturedEpoch := tab.ControlEpoch
	if batchReq.ExpectURL != nil && tab.URL != *batchReq.ExpectURL {
		mu.Unlock()
		return BrowserBatchResult{}, expectURLMismatchErr(tab.BrowserTabID, *batchReq.ExpectURL, tab.URL)
	}
	mu.Unlock()

	blockedRes, blocked, err := s.preflightBatchPermissions(ctx, tab, batchReq, normCtx)
	if err != nil {
		return BrowserBatchResult{}, err
	}
	if blocked {
		return blockedRes, nil
	}

	resolvedSecrets := make(map[int]string)
	for i, step := range batchReq.Steps {
		if step.SecretRef != nil {
			sec, _, sErr := s.resolveSecretAtBoundary(ctx, step.SecretRef)
			if sErr != nil {
				return BrowserBatchResult{}, sErr
			}
			resolvedSecrets[i] = sec
		}
	}

	return s.runBatchSteps(ctx, validID, tab, batchReq, normCtx, capturedEpoch, resolvedSecrets)
}

func (s *BrowserService) runBatchSteps(
	ctx context.Context,
	tabID string,
	initialTab BrowserTabView,
	batchReq BrowserBatchRequest,
	execCtx BrowserExecutionContext,
	capturedEpoch int64,
	resolvedSecrets map[int]string,
) (BrowserBatchResult, error) {
	acc := newBatchAccumulator(initialTab, len(batchReq.Steps))
	bail := batchReq.EffectiveBail()

	for i, step := range batchReq.Steps {
		blockedRes, shouldStop, err := s.executeBatchStepLocked(
			ctx, acc, tabID, i, step, batchReq, execCtx, capturedEpoch, bail, resolvedSecrets,
		)
		if err != nil {
			return BrowserBatchResult{}, err
		}
		if blockedRes != nil {
			return *blockedRes, nil
		}
		if shouldStop {
			break
		}
	}
	return acc.buildResult(initialTab.BrowserTabID, bail, len(batchReq.Steps)), nil
}

func (s *BrowserService) executeBatchStepLocked(
	ctx context.Context,
	acc *batchAccumulator,
	tabID string,
	idx int,
	step BrowserActionRequest,
	batchReq BrowserBatchRequest,
	execCtx BrowserExecutionContext,
	capturedEpoch int64,
	bail bool,
	resolvedSecrets map[int]string,
) (*BrowserBatchResult, bool, error) {
	mu := s.ledger.TabMutex(tabID)
	mu.Lock()
	defer mu.Unlock()

	liveTab, err := s.GetTab(ctx, tabID)
	if err != nil {
		return nil, true, err
	}
	if liveTab.ControlOwner != ControlOwnerAgent || liveTab.HandoffActive || liveTab.ControlEpoch != capturedEpoch {
		res := handoffBlockedBatchResult(liveTab, batchReq, acc.results, idx)
		return &res, true, nil
	}

	sec, hasSec := resolvedSecrets[idx]
	s.broadcastAgentCursor(ctx, liveTab, step, execCtx)
	hostKind, stepOut, err := s.dispatchBatchStep(ctx, liveTab, idx, step, batchReq, execCtx, sec, hasSec)
	if err != nil {
		return nil, true, s.scrubError(err, sec, hasSec)
	}
	acc.hostKind = hostKind
	shouldStop, err := s.recordBatchStep(ctx, acc, liveTab, idx, step, stepOut, bail, execCtx)
	if err != nil {
		return nil, true, err
	}
	if _, err := s.UpdateTab(ctx, liveTab.BrowserTabID, UpdateTabInput{
		URL:      &acc.latestURL,
		Title:    &acc.latestTitle,
		HostKind: &hostKind,
	}); err != nil {
		return nil, true, err
	}
	return nil, shouldStop, nil
}

func newBatchAccumulator(tab BrowserTabView, capacity int) *batchAccumulator {
	return &batchAccumulator{
		hostKind:      tab.HostKind,
		latestURL:     tab.URL,
		latestTitle:   tab.Title,
		results:       make([]BrowserBatchStepResult, 0, capacity),
		consoleErrors: []string{},
		dialogs:       []string{},
		downloads:     []string{},
	}
}

func (a *batchAccumulator) buildResult(tabID string, bail bool, totalSteps int) BrowserBatchResult {
	completed := 0
	allOK := len(a.results) > 0 && !a.pausedHandoff
	for _, r := range a.results {
		if r.OK {
			completed++
		} else {
			allOK = false
		}
	}
	return BrowserBatchResult{
		BrowserTabID:       tabID,
		HostKind:           a.hostKind,
		OK:                 allOK,
		Bail:               bail,
		CompletedSteps:     completed,
		TotalSteps:         totalSteps,
		StoppedAtIndex:     a.stoppedAt,
		PausedForHandoff:   a.pausedHandoff,
		HandoffInboxItemID: a.handoffInboxID,
		Results:            a.results,
		FinalEffects: normalizedEffects(BrowserActionEffects{
			URL:             a.latestURL,
			Title:           a.latestTitle,
			Navigated:       a.anyNavigated,
			ConsoleErrors:   a.consoleErrors,
			Dialogs:         a.dialogs,
			Downloads:       a.downloads,
			BlockedPrint:    a.blockedPrint,
			DeltaSnapshot:   a.lastDeltaSnapshot,
			HandoffDetected: a.finalDetection,
		}),
	}
}

func (s *BrowserService) recordBatchStep(
	ctx context.Context,
	acc *batchAccumulator,
	tab BrowserTabView,
	idx int,
	step BrowserActionRequest,
	raw DriverBatchStepOutput,
	bail bool,
	execCtx BrowserExecutionContext,
) (bool, error) {
	var stepDelta *string
	if raw.Snapshot != nil {
		diff := s.snapshots.ComputeDelta(tab.BrowserTabID, *raw.Snapshot, step.EffectiveDelta())
		stepDelta = &diff.Text
		acc.lastDeltaSnapshot = &diff.Text
	}
	acc.latestURL = s.resolveEffectiveURL(raw.URL, step, acc.latestURL)
	acc.latestTitle = firstNonEmpty(raw.Title, acc.latestTitle)
	acc.anyNavigated = acc.anyNavigated || raw.Navigated
	acc.consoleErrors = append(acc.consoleErrors, raw.ConsoleErrors...)
	acc.dialogs = append(acc.dialogs, raw.Dialogs...)
	acc.downloads = append(acc.downloads, raw.Downloads...)
	acc.blockedPrint = acc.blockedPrint || raw.BlockedPrint

	detection := s.handoffDetector.Detect(HandoffDetectInput{
		URL:          acc.latestURL,
		Title:        acc.latestTitle,
		SnapshotText: derefStr(raw.Snapshot),
		OutputText:   raw.Output,
		ErrorText:    derefStr(raw.ErrorMessage),
		Signals:      raw.Signals,
	})
	stepEffects := normalizedEffects(BrowserActionEffects{
		URL:             acc.latestURL,
		Title:           acc.latestTitle,
		Navigated:       raw.Navigated,
		ConsoleErrors:   raw.ConsoleErrors,
		Dialogs:         raw.Dialogs,
		Downloads:       raw.Downloads,
		BlockedPrint:    raw.BlockedPrint,
		DeltaSnapshot:   stepDelta,
		HandoffDetected: detection,
	})
	if detection != nil {
		return true, s.appendHandoffBatchStep(ctx, acc, tab, idx, step.Action, raw.Output, stepEffects, detection, execCtx)
	}

	acc.results = append(acc.results, BrowserBatchStepResult{
		Index:        idx,
		Action:       step.Action,
		OK:           raw.OK,
		Output:       raw.Output,
		Effects:      stepEffects,
		ErrorCode:    raw.ErrorCode,
		ErrorMessage: raw.ErrorMessage,
	})
	if !raw.OK && acc.stoppedAt == nil {
		stopped := idx
		acc.stoppedAt = &stopped
		return bail, nil
	}
	return false, nil
}

func (s *BrowserService) appendHandoffBatchStep(
	ctx context.Context,
	acc *batchAccumulator,
	tab BrowserTabView,
	idx int,
	action BrowserActionKind,
	output string,
	stepEffects BrowserActionEffects,
	detection *HandoffDetection,
	execCtx BrowserExecutionContext,
) error {
	inboxID, err := s.pauseForHandoff(ctx, tab, detection, execCtx)
	if err != nil {
		return err
	}
	acc.pausedHandoff = true
	acc.handoffInboxID = inboxID
	acc.finalDetection = detection
	stopped := idx
	acc.stoppedAt = &stopped
	errCode := "BROWSER_HANDOFF_REQUIRED"
	errMsg := detection.Instruction
	acc.results = append(acc.results, BrowserBatchStepResult{
		Index:        idx,
		Action:       action,
		OK:           false,
		Output:       output,
		Effects:      stepEffects,
		ErrorCode:    &errCode,
		ErrorMessage: &errMsg,
	})
	return nil
}

func (s *BrowserService) dispatchBatchStep(
	ctx context.Context,
	tab BrowserTabView,
	idx int,
	step BrowserActionRequest,
	batchReq BrowserBatchRequest,
	execCtx BrowserExecutionContext,
	resolvedSecret string,
	hasSecret bool,
) (BrowserHostKind, DriverBatchStepOutput, error) {
	route := ResolveBrowserRoute(s.dispatcher, derefStr(execCtx.ComputerTarget), execCtx.IsBackgroundWorkflow, derefStr(execCtx.PreferredHostID))
	expectURL := step.ExpectURL
	if idx == 0 && batchReq.ExpectURL != nil {
		expectURL = batchReq.ExpectURL
	}
	stepSecrets := map[int]string{}
	if hasSecret {
		stepSecrets[0] = resolvedSecret
	}

	if route.Target == hostbridge.BrowserTargetDesktop && route.HostID != "" {
		out, ok, err := s.tryDesktopBatchStep(ctx, route, tab, idx, step, batchReq.EffectiveBail(), expectURL, resolvedSecret, hasSecret, stepSecrets)
		if err != nil {
			return HostKindDesktop, DriverBatchStepOutput{}, err
		}
		if ok {
			return HostKindDesktop, out, nil
		}
	}

	steps, err := s.headlessPool.ExecuteBatch(ctx, tab.ProfileID, []BrowserActionRequest{step}, batchReq.EffectiveBail(), expectURL, stepSecrets)
	if err != nil {
		return HostKindHeadless, DriverBatchStepOutput{}, err
	}
	return HostKindHeadless, normalizeBatchStepOutput(idx, steps), nil
}

func (s *BrowserService) tryDesktopBatchStep(
	ctx context.Context,
	route hostbridge.RouteDecision,
	tab BrowserTabView,
	idx int,
	step BrowserActionRequest,
	bail bool,
	expectURL *string,
	resolvedSecret string,
	hasSecret bool,
	stepSecrets map[int]string,
) (DriverBatchStepOutput, bool, error) {
	if route.CDPWSURL != "" {
		steps, err := s.driver.ExecuteBatch(ctx, []BrowserActionRequest{step}, bail, expectURL, route.CDPWSURL, "", false, stepSecrets)
		if err == nil {
			return normalizeBatchStepOutput(idx, steps), true, nil
		}
		if isHostFallbackError(err) {
			return DriverBatchStepOutput{}, false, nil
		}
		return DriverBatchStepOutput{}, false, err
	}
	out, err := s.runDesktopAction(ctx, route.HostID, "", tab, step, resolvedSecret, hasSecret)
	if err == nil {
		return driverOutputToBatchStep(idx, out), true, nil
	}
	if isHostFallbackError(err) {
		return DriverBatchStepOutput{}, false, nil
	}
	return DriverBatchStepOutput{}, false, err
}

func (s *BrowserService) preflightBatchPermissions(
	ctx context.Context,
	tab BrowserTabView,
	batchReq BrowserBatchRequest,
	execCtx BrowserExecutionContext,
) (BrowserBatchResult, bool, error) {
	runningURL := tab.URL
	for i, step := range batchReq.Steps {
		stepURL := runningURL
		if step.URL != nil && strings.TrimSpace(*step.URL) != "" {
			stepURL = *step.URL
		}
		toolName, isWrite := actionToPermissionTool(step.Action)
		if isWrite {
			toolName = "browser_batch"
		}
		idx := i
		allowed, approvalID, denyReason, err := s.checkBrowserPermission(
			ctx, tab, toolName, isWrite, stepURL, step.BuildSafeAudit(&idx),
			fmt.Sprintf("batch[%d] %s on %s", i, step.Action, ExtractOrigin(stepURL)),
			selectTargetPointer(step), execCtx,
		)
		if err != nil {
			return BrowserBatchResult{}, false, err
		}
		if !allowed {
			return permissionDeniedBatchResult(tab, batchReq, i, step.Action, approvalID, denyReason), true, nil
		}
		if step.Action == ActionGoto && step.URL != nil {
			runningURL = *step.URL
		}
	}
	return BrowserBatchResult{}, false, nil
}

func driverOutputToBatchStep(idx int, out DriverOutput) DriverBatchStepOutput {
	return DriverBatchStepOutput{
		Index:         idx,
		OK:            out.OK,
		Output:        out.Output,
		URL:           out.URL,
		Title:         out.Title,
		Navigated:     out.Navigated,
		Snapshot:      out.Snapshot,
		ConsoleErrors: out.ConsoleErrors,
		Dialogs:       out.Dialogs,
		Downloads:     out.Downloads,
		BlockedPrint:  out.BlockedPrint,
		Signals:       out.Signals,
		ErrorCode:     out.ErrorCode,
		ErrorMessage:  out.ErrorMessage,
	}
}

func permissionDeniedBatchResult(
	tab BrowserTabView,
	batchReq BrowserBatchRequest,
	idx int,
	action BrowserActionKind,
	approvalID *string,
	denyReason string,
) BrowserBatchResult {
	errCode := "PERMISSION_DENIED"
	if approvalID != nil {
		errCode = "APPROVAL_REQUIRED"
	}
	msg := firstNonEmpty(denyReason, "Batch step requires approval or was denied.")
	stopped := idx
	return BrowserBatchResult{
		BrowserTabID:        tab.BrowserTabID,
		HostKind:            tab.HostKind,
		OK:                  false,
		Bail:                batchReq.EffectiveBail(),
		CompletedSteps:      0,
		TotalSteps:          len(batchReq.Steps),
		StoppedAtIndex:      &stopped,
		ApprovalRequired:    approvalID != nil,
		ApprovalInboxItemID: approvalID,
		ErrorCode:           &errCode,
		ErrorMessage:        &msg,
		Results: []BrowserBatchStepResult{{
			Index:        idx,
			Action:       action,
			OK:           false,
			Effects:      normalizedEffects(BrowserActionEffects{}),
			ErrorCode:    &errCode,
			ErrorMessage: &msg,
		}},
		FinalEffects: normalizedEffects(BrowserActionEffects{}),
	}
}

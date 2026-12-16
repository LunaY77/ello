package automation

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/biz/service/hostbridge"
	"github.com/LunaY77/ello/server/biz/service/permission"
)

type browserActionRPCParams struct {
	BrowserTabID string            `json:"browser_tab_id"`
	ProfileID    string            `json:"profile_id"`
	Action       BrowserActionKind `json:"action"`
	Selector     *string           `json:"selector,omitempty"`
	Ref          *string           `json:"ref,omitempty"`
	URL          *string           `json:"url,omitempty"`
	Key          *string           `json:"key,omitempty"`
	ExpectURL    *string           `json:"expect_url,omitempty"`
	Value        *string           `json:"value,omitempty"`
}

// ExecuteAction runs a single controlled browser action with per-tab locking,
// expected_url drift checks, permission enforcement, secret_ref boundary
// resolution, desktop-first routing with headless fallback, and 18-category
// human-handoff detection.
func (s *BrowserService) ExecuteAction(
	ctx context.Context,
	browserTabID string,
	req BrowserActionRequest,
	execCtx BrowserExecutionContext,
) (BrowserActionResult, error) {
	validID, err := ValidateBrowserTabID(browserTabID)
	if err != nil {
		return BrowserActionResult{}, err
	}
	if err := req.Validate(s.allowedFileRoots); err != nil {
		return BrowserActionResult{}, err
	}
	normCtx, err := execCtx.Normalized()
	if err != nil {
		return BrowserActionResult{}, err
	}
	toolName, isWrite := actionToPermissionTool(req.Action)

	mu := s.ledger.TabMutex(validID)
	mu.Lock()
	tab, err := s.GetTab(ctx, validID)
	if err != nil {
		mu.Unlock()
		return BrowserActionResult{}, err
	}
	if tab.ControlOwner != ControlOwnerAgent || (tab.HandoffActive && isWrite) {
		mu.Unlock()
		return handoffBlockedActionResult(tab, req.Action), nil
	}
	capturedEpoch := tab.ControlEpoch
	if req.ExpectURL != nil && tab.URL != *req.ExpectURL {
		mu.Unlock()
		return BrowserActionResult{}, expectURLMismatchErr(tab.BrowserTabID, *req.ExpectURL, tab.URL)
	}
	mu.Unlock()

	targetURL := tab.URL
	if req.URL != nil && strings.TrimSpace(*req.URL) != "" {
		targetURL = *req.URL
	}
	allowed, approvalID, denyReason, err := s.checkBrowserPermission(
		ctx, tab, toolName, isWrite, targetURL, req.BuildSafeAudit(nil),
		fmt.Sprintf("%s on %s", req.Action, ExtractOrigin(targetURL)),
		selectTargetPointer(req), normCtx,
	)
	if err != nil {
		return BrowserActionResult{}, err
	}
	if !allowed {
		return permissionDeniedActionResult(tab, req.Action, approvalID, denyReason), nil
	}

	mu.Lock()
	defer mu.Unlock()
	liveTab, err := s.GetTab(ctx, validID)
	if err != nil {
		return BrowserActionResult{}, err
	}
	if liveTab.ControlOwner != ControlOwnerAgent || liveTab.HandoffActive || liveTab.ControlEpoch != capturedEpoch {
		return handoffBlockedActionResult(liveTab, req.Action), nil
	}
	return s.executeActionUnderLock(ctx, liveTab, req, normCtx)
}

func (s *BrowserService) executeActionUnderLock(
	ctx context.Context,
	tab BrowserTabView,
	req BrowserActionRequest,
	execCtx BrowserExecutionContext,
) (BrowserActionResult, error) {
	s.broadcastAgentCursor(ctx, tab, req, execCtx)

	resolvedSecret, hasSecret, err := s.resolveSecretAtBoundary(ctx, req.SecretRef)
	if err != nil {
		return BrowserActionResult{}, err
	}

	hostKind, driverOut, err := s.dispatchBrowserAction(ctx, tab, req, execCtx, resolvedSecret, hasSecret)
	if err != nil {
		return BrowserActionResult{}, s.scrubError(err, resolvedSecret, hasSecret)
	}

	effects := driverOutputToEffects(driverOut)
	if driverOut.Snapshot != nil {
		diff := s.snapshots.ComputeDelta(tab.BrowserTabID, *driverOut.Snapshot, req.EffectiveDelta())
		effects.DeltaSnapshot = &diff.Text
	}

	effectiveURL := s.resolveEffectiveURL(driverOut.URL, req, tab.URL)
	effectiveTitle := firstNonEmpty(driverOut.Title, tab.Title)
	if _, err := s.UpdateTab(ctx, tab.BrowserTabID, UpdateTabInput{
		URL:      &effectiveURL,
		Title:    &effectiveTitle,
		HostKind: &hostKind,
	}); err != nil {
		return BrowserActionResult{}, err
	}

	detection := s.handoffDetector.Detect(HandoffDetectInput{
		URL:          effectiveURL,
		Title:        effectiveTitle,
		SnapshotText: derefStr(driverOut.Snapshot),
		OutputText:   driverOut.Output,
		ErrorText:    derefStr(driverOut.ErrorMessage),
		Signals:      driverOut.Signals,
	})
	if detection != nil {
		return s.buildHandoffPausedActionResult(ctx, tab, req.Action, hostKind, driverOut.Output, effects, detection, execCtx)
	}

	return BrowserActionResult{
		BrowserTabID: tab.BrowserTabID,
		Action:       req.Action,
		OK:           driverOut.OK,
		HostKind:     hostKind,
		Output:       driverOut.Output,
		Effects:      effects,
		ErrorCode:    driverOut.ErrorCode,
		ErrorMessage: driverOut.ErrorMessage,
	}, nil
}

func (s *BrowserService) resolveEffectiveURL(driverURL string, req BrowserActionRequest, fallbackURL string) string {
	if driverURL != "" {
		return driverURL
	}
	if req.Action == ActionGoto && req.URL != nil {
		return RedactURL(s.redactor, *req.URL)
	}
	return fallbackURL
}

func (s *BrowserService) buildHandoffPausedActionResult(
	ctx context.Context,
	tab BrowserTabView,
	action BrowserActionKind,
	hostKind BrowserHostKind,
	output string,
	effects BrowserActionEffects,
	detection *HandoffDetection,
	execCtx BrowserExecutionContext,
) (BrowserActionResult, error) {
	inboxID, err := s.pauseForHandoff(ctx, tab, detection, execCtx)
	if err != nil {
		return BrowserActionResult{}, err
	}
	effects.HandoffDetected = detection
	errCode := "BROWSER_HANDOFF_REQUIRED"
	errMsg := detection.Instruction
	return BrowserActionResult{
		BrowserTabID:       tab.BrowserTabID,
		Action:             action,
		OK:                 false,
		HostKind:           hostKind,
		Output:             output,
		Effects:            effects,
		PausedForHandoff:   true,
		HandoffInboxItemID: inboxID,
		ErrorCode:          &errCode,
		ErrorMessage:       &errMsg,
	}, nil
}

// CaptureSnapshot captures a compact or delta accessibility snapshot, routing
// desktop-first with automatic headless fallback.
func (s *BrowserService) CaptureSnapshot(
	ctx context.Context,
	browserTabID string,
	delta, interactiveOnly, compact bool,
	selector *string,
	execCtx BrowserExecutionContext,
) (BrowserSnapshotResult, error) {
	validID, err := ValidateBrowserTabID(browserTabID)
	if err != nil {
		return BrowserSnapshotResult{}, err
	}
	normCtx, err := execCtx.Normalized()
	if err != nil {
		return BrowserSnapshotResult{}, err
	}
	tab, err := s.GetTab(ctx, validID)
	if err != nil {
		return BrowserSnapshotResult{}, err
	}

	isWrite := false
	if _, err := s.permissions.Enforce(
		ctx,
		normCtx.PermissionPolicy,
		normCtx.SessionPermissionMode,
		"browser_snapshot",
		permission.ToolInputFromAny(struct {
			BrowserTabID string `json:"browser_tab_id"`
			Delta        bool   `json:"delta"`
		}{BrowserTabID: tab.BrowserTabID, Delta: delta}),
		&permission.RiskMetadata{URLOrigin: tab.URL, IsWriteAction: &isWrite},
		normCtx.BotPermissionMode,
	); err != nil {
		return BrowserSnapshotResult{}, err
	}

	route := ResolveBrowserRoute(s.dispatcher, derefStr(normCtx.ComputerTarget), normCtx.IsBackgroundWorkflow, derefStr(normCtx.PreferredHostID))
	hostKind, out, err := s.dispatchSnapshot(ctx, route, tab.ProfileID, delta, interactiveOnly, compact, selector)
	if err != nil {
		return BrowserSnapshotResult{}, err
	}
	rawSnap := out.Output
	if out.Snapshot != nil {
		rawSnap = *out.Snapshot
	}
	diff := s.snapshots.ComputeDelta(tab.BrowserTabID, rawSnap, delta)
	effectiveURL := firstNonEmpty(out.URL, tab.URL)
	effectiveTitle := firstNonEmpty(out.Title, tab.Title)
	if _, err := s.UpdateTab(ctx, tab.BrowserTabID, UpdateTabInput{
		URL:      &effectiveURL,
		Title:    &effectiveTitle,
		HostKind: &hostKind,
	}); err != nil {
		return BrowserSnapshotResult{}, err
	}
	return BrowserSnapshotResult{
		BrowserTabID:    tab.BrowserTabID,
		HostKind:        hostKind,
		URL:             effectiveURL,
		Title:           effectiveTitle,
		Snapshot:        diff.Text,
		IsDelta:         diff.IsDelta,
		ChangedLines:    diff.ChangedLines,
		FullCharCount:   diff.FullCharCount,
		OutputCharCount: diff.OutputCharCount,
		SavingsRatio:    diff.SavingsRatio,
		PreservedRefs:   diff.PreservedRefs,
	}, nil
}

func (s *BrowserService) dispatchBrowserAction(
	ctx context.Context,
	tab BrowserTabView,
	req BrowserActionRequest,
	execCtx BrowserExecutionContext,
	resolvedSecret string,
	hasSecret bool,
) (BrowserHostKind, DriverOutput, error) {
	route := ResolveBrowserRoute(s.dispatcher, derefStr(execCtx.ComputerTarget), execCtx.IsBackgroundWorkflow, derefStr(execCtx.PreferredHostID))
	if route.Target == hostbridge.BrowserTargetDesktop && route.HostID != "" {
		out, err := s.runDesktopAction(ctx, route.HostID, route.CDPWSURL, tab, req, resolvedSecret, hasSecret)
		if err == nil {
			return HostKindDesktop, out, nil
		}
		if !isHostFallbackError(err) {
			return HostKindDesktop, DriverOutput{}, err
		}
		s.logger.WarnContext(
			ctx,
			"desktop host unavailable; falling back to headless browser pool",
			"event_name", "browser_desktop_fallback_headless",
			"browser_tab_id", tab.BrowserTabID,
			"host_id", route.HostID,
			"action", string(req.Action),
		)
	}
	out, err := s.headlessPool.ExecuteAction(ctx, tab.ProfileID, req, resolvedSecret, hasSecret)
	return HostKindHeadless, out, err
}

func (s *BrowserService) runDesktopAction(
	ctx context.Context,
	hostID, cdpWSURL string,
	tab BrowserTabView,
	req BrowserActionRequest,
	resolvedSecret string,
	hasSecret bool,
) (DriverOutput, error) {
	if cdpWSURL != "" {
		return s.driver.ExecuteAction(ctx, req, cdpWSURL, "", false, resolvedSecret, hasSecret)
	}
	valPtr := req.Value
	if hasSecret {
		valPtr = &resolvedSecret
	}
	params := browserActionRPCParams{
		BrowserTabID: tab.BrowserTabID,
		ProfileID:    tab.ProfileID,
		Action:       req.Action,
		Selector:     req.Selector,
		Ref:          req.Ref,
		URL:          req.URL,
		Key:          req.Key,
		ExpectURL:    req.ExpectURL,
		Value:        valPtr,
	}
	timeout := time.Duration(req.EffectiveTimeoutMS()) * time.Millisecond
	raw, err := s.dispatcher.CallHost(ctx, hostID, "browser.action", params, timeout)
	if err != nil {
		return DriverOutput{}, err
	}
	var extra []string
	if hasSecret && resolvedSecret != "" {
		extra = []string{resolvedSecret}
	}
	return parseRPCDriverOutput(s.redactor, raw, extra), nil
}

func (s *BrowserService) dispatchSnapshot(
	ctx context.Context,
	route hostbridge.RouteDecision,
	profileID string,
	delta, interactiveOnly, compact bool,
	selector *string,
) (BrowserHostKind, DriverOutput, error) {
	if route.Target == hostbridge.BrowserTargetDesktop && route.CDPWSURL != "" {
		out, err := s.driver.ExecuteSnapshot(ctx, route.CDPWSURL, "", false, delta, interactiveOnly, compact, selector)
		if err == nil {
			return HostKindDesktop, out, nil
		}
		if !isHostFallbackError(err) {
			return HostKindDesktop, DriverOutput{}, err
		}
	}
	out, err := s.headlessPool.ExecuteSnapshot(ctx, profileID, delta, interactiveOnly, compact, selector)
	return HostKindHeadless, out, err
}

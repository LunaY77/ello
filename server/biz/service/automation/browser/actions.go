package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/service/automation/ports"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/hostbridge/protocol"
	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type browserActionRPCParams struct {
	BrowserTabID       string           `json:"browser_tab_id"`
	ProfileID          string           `json:"profile_id"`
	Action             ActionKind       `json:"action"`
	Selector           *string          `json:"selector,omitempty"`
	Ref                *string          `json:"ref,omitempty"`
	URL                *string          `json:"url,omitempty"`
	Key                *string          `json:"key,omitempty"`
	ExpectURL          *string          `json:"expect_url,omitempty"`
	Value              *string          `json:"value,omitempty"`
	Delta              *bool            `json:"delta,omitempty"`
	InteractiveOnly    *bool            `json:"interactive_only,omitempty"`
	Compact            *bool            `json:"compact,omitempty"`
	TimeoutMS          int              `json:"timeout_ms,omitempty"`
	ExtraArgs          *ActionExtraArgs `json:"extra_args,omitempty"`
	InitiatedByBotID   string           `json:"initiated_by_bot_id,omitempty"`
	InitiatedByBotName string           `json:"initiated_by_bot_name,omitempty"`
}

type browserSnapshotRPCParams struct {
	BrowserTabID       string  `json:"browser_tab_id"`
	ProfileID          string  `json:"profile_id"`
	Delta              bool    `json:"delta"`
	InteractiveOnly    bool    `json:"interactive_only"`
	Compact            bool    `json:"compact"`
	Selector           *string `json:"selector,omitempty"`
	TimeoutMS          int     `json:"timeout_ms,omitempty"`
	InitiatedByBotID   string  `json:"initiated_by_bot_id,omitempty"`
	InitiatedByBotName string  `json:"initiated_by_bot_name,omitempty"`
}

type browserWriteInboxPayload struct {
	BrowserTabID   string          `json:"browser_tab_id"`
	Origin         string          `json:"origin"`
	ActionSummary  string          `json:"action_summary"`
	TargetSelector *string         `json:"target_selector,omitempty"`
	ActionArgs     json.RawMessage `json:"action_args"`
}

type browserHandoffInboxPayload struct {
	Reason             string          `json:"reason"`
	BrowserTabID       string          `json:"browser_tab_id"`
	Origin             string          `json:"origin"`
	Instruction        string          `json:"instruction"`
	Category           HandoffCategory `json:"category,omitempty"`
	ReasonLabel        string          `json:"reason_label,omitempty"`
	TriggerAction      string          `json:"trigger_action,omitempty"`
	TriggerSelector    string          `json:"trigger_selector,omitempty"`
	MatchedRule        string          `json:"matched_rule,omitempty"`
	InitiatedByBotID   string          `json:"initiated_by_bot_id,omitempty"`
	InitiatedByBotName string          `json:"initiated_by_bot_name,omitempty"`
	Domain             string          `json:"domain,omitempty"`
}

type baseBrowserHandoffInboxPayload struct {
	Reason       string `json:"reason"`
	BrowserTabID string `json:"browser_tab_id"`
	Origin       string `json:"origin"`
	Instruction  string `json:"instruction"`
}

// ExecuteAction runs a single controlled browser action with per-tab locking,
// expected_url drift checks, permission enforcement, secret_ref boundary
// resolution, desktop-first routing with headless fallback, and 18-category
// human-handoff detection.
func (s *Service) ExecuteAction(
	ctx context.Context,
	browserTabID string,
	req ActionRequest,
	execCtx ExecutionContext,
) (ActionResult, error) {
	validID, err := ValidateBrowserTabID(browserTabID)
	if err != nil {
		return ActionResult{}, err
	}
	if err := req.Validate(s.effectiveAllowedRoots(ctx)); err != nil {
		return ActionResult{}, err
	}
	normCtx, err := execCtx.Normalized()
	if err != nil {
		return ActionResult{}, err
	}
	toolName, isWrite := actionToPermissionTool(req.Action)

	mu := s.ledger.TabMutex(validID)
	mu.Lock()
	tab, err := s.GetTab(ctx, validID)
	if err != nil {
		mu.Unlock()
		return ActionResult{}, err
	}
	if tab.ControlOwner != ControlOwnerAgent || (tab.HandoffActive && isWrite) {
		mu.Unlock()
		return handoffBlockedActionResult(tab, req.Action), nil
	}
	capturedEpoch := tab.ControlEpoch
	if req.ExpectURL != nil && tab.URL != *req.ExpectURL {
		mu.Unlock()
		return ActionResult{}, expectURLMismatchErr(tab.BrowserTabID, *req.ExpectURL, tab.URL)
	}
	mu.Unlock()

	route := ports.ResolveBrowserRoute(s.dispatcher, ports.DerefStr(normCtx.ComputerTarget), normCtx.IsBackgroundAutomation, ports.DerefStr(normCtx.PreferredHostID))
	authorizedInitNav, willAutoNav := s.planHeadlessInitialNav(ctx, tab, req.Action, route)
	var consumedInitIDs []string
	if willAutoNav && !normCtx.HostControl {
		initOutcome, initErr := s.authorizeInitialNavigation(ctx, tab, authorizedInitNav, normCtx)
		if initErr != nil {
			return ActionResult{}, initErr
		}
		if !initOutcome.Allowed {
			return permissionDeniedActionResult(tab, req.Action, initOutcome.ApprovalRequired, initOutcome.ApprovalInboxItemID, initOutcome.Reason), nil
		}
		if initOutcome.ConsumedInboxItemID != "" {
			consumedInitIDs = append(consumedInitIDs, initOutcome.ConsumedInboxItemID)
		}
	}

	targetURL := tab.URL
	if req.URL != nil && strings.TrimSpace(*req.URL) != "" {
		targetURL = *req.URL
	}
	outcome, err := s.checkBrowserPermission(
		ctx, tab, toolName, isWrite, targetURL, req.BuildSafeAudit(nil),
		fmt.Sprintf("%s on %s", req.Action, ExtractOrigin(targetURL)),
		selectTargetPointer(req), normCtx,
	)
	if err != nil {
		s.releaseConsumedApprovals(consumedInitIDs)
		return ActionResult{}, err
	}
	if !outcome.Allowed {
		s.releaseConsumedApprovals(consumedInitIDs)
		return permissionDeniedActionResult(tab, req.Action, outcome.ApprovalRequired, outcome.ApprovalInboxItemID, outcome.Reason), nil
	}

	mu.Lock()
	defer mu.Unlock()
	liveTab, err := s.GetTab(ctx, validID)
	if err != nil {
		s.releaseConsumedApprovals(consumedInitIDs)
		return ActionResult{}, err
	}
	if liveTab.ControlOwner != ControlOwnerAgent || liveTab.HandoffActive || liveTab.ControlEpoch != capturedEpoch {
		s.releaseConsumedApprovals(consumedInitIDs)
		return handoffBlockedActionResult(liveTab, req.Action), nil
	}
	return s.executeActionUnderLock(ctx, liveTab, req, normCtx, route, authorizedInitNav)
}

func (s *Service) executeActionUnderLock(
	ctx context.Context,
	tab TabView,
	req ActionRequest,
	execCtx ExecutionContext,
	route protocol.RouteDecision,
	authorizedInitNav headlessInitialNav,
) (ActionResult, error) {
	s.broadcastAgentCursor(ctx, tab, req, execCtx)

	resolvedSecret, hasSecret, err := s.resolveSecretAtBoundary(ctx, req.SecretRef)
	if err != nil {
		return ActionResult{}, err
	}

	hostKind, driverOut, err := s.dispatchBrowserAction(ctx, route, tab, req, execCtx, resolvedSecret, hasSecret, authorizedInitNav)
	if err != nil {
		return ActionResult{}, s.scrubError(err, resolvedSecret, hasSecret)
	}
	if driverOut.OK || req.Action == ActionGoto {
		s.clearPendingInitialNav(tab.BrowserTabID)
	}

	attrBotID := resolveReadOnlyAttributionBotID(execCtx, tab)
	botName := s.lookupBotName(ctx, attrBotID)
	effects := driverOutputToEffects(driverOut)
	effects.Downloads = attributeDownloads(effects.Downloads, attrBotID, botName)
	if driverOut.Snapshot != nil {
		diff := s.snapshots.ComputeDelta(tab.BrowserTabID, *driverOut.Snapshot, req.EffectiveDelta())
		effects.DeltaSnapshot = &diff.Text
	}

	effectiveURL := s.resolveEffectiveURL(driverOut, req, tab.URL)
	effectiveTitle := ports.FirstNonEmpty(driverOut.Title, tab.Title)
	effects.URL = effectiveURL
	effects.Title = effectiveTitle
	if _, err := s.UpdateTab(ctx, tab.BrowserTabID, UpdateTabInput{
		URL:      &effectiveURL,
		Title:    &effectiveTitle,
		HostKind: &hostKind,
	}); err != nil {
		return ActionResult{}, err
	}

	// Never feed screenshot payloads or inline base64 data URIs into handoff
	// text detection so random image bytes cannot trigger payment false positives.
	outputForDetect := ""
	if req.Action != ActionScreenshot {
		outputForDetect = StripBase64DataURIs(driverOut.Output)
	}
	detection := s.handoffDetector.Detect(HandoffDetectInput{
		Action:       req.Action,
		Selector:     ports.DerefStr(selectTargetPointer(req)),
		BotID:        attrBotID,
		BotName:      botName,
		URL:          effectiveURL,
		Title:        effectiveTitle,
		SnapshotText: StripBase64DataURIs(ports.DerefStr(driverOut.Snapshot)),
		OutputText:   outputForDetect,
		ErrorText:    StripBase64DataURIs(ports.DerefStr(driverOut.ErrorMessage)),
		Signals:      driverOut.Signals,
	})
	if detection != nil {
		return s.buildHandoffPausedActionResult(ctx, tab, req.Action, hostKind, driverOut.Output, effects, detection, execCtx)
	}

	return ActionResult{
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

// CaptureSnapshot captures a compact or delta accessibility snapshot, routing
// desktop-first (CDP or browser.snapshot host RPC) with automatic headless fallback.
func (s *Service) CaptureSnapshot(
	ctx context.Context,
	browserTabID string,
	delta, interactiveOnly, compact bool,
	selector *string,
	execCtx ExecutionContext,
) (SnapshotResult, error) {
	validID, err := ValidateBrowserTabID(browserTabID)
	if err != nil {
		return SnapshotResult{}, err
	}
	normCtx, err := execCtx.Normalized()
	if err != nil {
		return SnapshotResult{}, err
	}
	tab, err := s.GetTab(ctx, validID)
	if err != nil {
		return SnapshotResult{}, err
	}

	route := ports.ResolveBrowserRoute(s.dispatcher, ports.DerefStr(normCtx.ComputerTarget), normCtx.IsBackgroundAutomation, ports.DerefStr(normCtx.PreferredHostID))
	authorizedInitNav, willAutoNav := s.planHeadlessInitialNav(ctx, tab, ActionSnapshot, route)
	var consumedInitIDs []string
	if !normCtx.HostControl {
		if strings.TrimSpace(normCtx.BotID) == "" {
			return SnapshotResult{}, errno.AuthForbidden.WithMessage("Browser snapshot requires an authenticated host control context or a non-empty bot_id.")
		}
		if willAutoNav {
			initOutcome, initErr := s.authorizeInitialNavigation(ctx, tab, authorizedInitNav, normCtx)
			if initErr != nil {
				return SnapshotResult{}, initErr
			}
			if !initOutcome.Allowed {
				msg := ports.FirstNonEmpty(initOutcome.Reason, "Initial browser navigation requires approval or was denied.")
				details := map[string]string{
					"browser_tab_id": tab.BrowserTabID,
					"tool":           "browser_goto",
				}
				if initOutcome.ApprovalRequired {
					details["decision"] = string(permission.ActionAsk)
				} else {
					details["decision"] = string(permission.ActionDeny)
				}
				if initOutcome.ApprovalInboxItemID != nil {
					details["approval_inbox_item_id"] = *initOutcome.ApprovalInboxItemID
				}
				return SnapshotResult{}, errno.AuthForbidden.WithMessage(msg).WithDetails(details)
			}
			if initOutcome.ConsumedInboxItemID != "" {
				consumedInitIDs = append(consumedInitIDs, initOutcome.ConsumedInboxItemID)
			}
		}

		isWrite := false
		decision, err := s.permissions.Enforce(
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
		)
		if err != nil {
			s.releaseConsumedApprovals(consumedInitIDs)
			return SnapshotResult{}, err
		}
		if decision.Action != permission.ActionAllow {
			s.releaseConsumedApprovals(consumedInitIDs)
			msg := ports.FirstNonEmpty(decision.Reason, "Browser snapshot requires approval or was denied.")
			return SnapshotResult{}, errno.AuthForbidden.
				WithMessage(msg).
				WithDetails(map[string]string{
					"browser_tab_id": tab.BrowserTabID,
					"tool":           "browser_snapshot",
					"decision":       string(decision.Action),
				})
		}
	}

	hostKind, out, err := s.dispatchSnapshot(ctx, route, tab, normCtx, delta, interactiveOnly, compact, selector, authorizedInitNav)
	if err != nil {
		return SnapshotResult{}, err
	}
	if out.OK {
		s.clearPendingInitialNav(tab.BrowserTabID)
	}
	rawSnap := out.Output
	if out.Snapshot != nil {
		rawSnap = *out.Snapshot
	}
	diff := s.snapshots.ComputeDelta(tab.BrowserTabID, rawSnap, delta)
	effectiveURL := ports.FirstNonEmpty(out.URL, tab.URL)
	effectiveTitle := ports.FirstNonEmpty(out.Title, tab.Title)
	if _, err := s.UpdateTab(ctx, tab.BrowserTabID, UpdateTabInput{
		URL:      &effectiveURL,
		Title:    &effectiveTitle,
		HostKind: &hostKind,
	}); err != nil {
		return SnapshotResult{}, err
	}
	return SnapshotResult{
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

// --- Batch Execution ---

type batchAccumulator struct {
	hostKind          HostKind
	latestURL         string
	latestTitle       string
	results           []BatchStepResult
	stoppedAt         *int
	pausedHandoff     bool
	handoffInboxID    *string
	anyNavigated      bool
	consoleErrors     []string
	dialogs           []string
	downloads         []DownloadEffect
	blockedPrint      bool
	lastDeltaSnapshot *string
	finalDetection    *HandoffDetection
}

// ExecuteBatch runs a multi-step browser batch with permission preflight,
// step-by-step per-tab locking (allowing concurrent human takeover between
// steps), bail-on-failure, and 18-category handoff pausing.
func (s *Service) ExecuteBatch(
	ctx context.Context,
	browserTabID string,
	batchReq BatchRequest,
	execCtx ExecutionContext,
) (BatchResult, error) {
	validID, err := ValidateBrowserTabID(browserTabID)
	if err != nil {
		return BatchResult{}, err
	}
	if err := batchReq.Validate(s.effectiveAllowedRoots(ctx)); err != nil {
		return BatchResult{}, err
	}
	normCtx, err := execCtx.Normalized()
	if err != nil {
		return BatchResult{}, err
	}

	mu := s.ledger.TabMutex(validID)
	mu.Lock()
	tab, err := s.GetTab(ctx, validID)
	if err != nil {
		mu.Unlock()
		return BatchResult{}, err
	}
	if tab.ControlOwner != ControlOwnerAgent || tab.HandoffActive {
		mu.Unlock()
		return handoffBlockedBatchResult(tab, batchReq, nil, 0), nil
	}
	capturedEpoch := tab.ControlEpoch
	if batchReq.ExpectURL != nil && tab.URL != *batchReq.ExpectURL {
		mu.Unlock()
		return BatchResult{}, expectURLMismatchErr(tab.BrowserTabID, *batchReq.ExpectURL, tab.URL)
	}
	mu.Unlock()

	route := ports.ResolveBrowserRoute(s.dispatcher, ports.DerefStr(normCtx.ComputerTarget), normCtx.IsBackgroundAutomation, ports.DerefStr(normCtx.PreferredHostID))
	var firstStepInitNav headlessInitialNav
	var willAutoNav bool
	if len(batchReq.Steps) > 0 {
		firstStepInitNav, willAutoNav = s.planHeadlessInitialNav(ctx, tab, batchReq.Steps[0].Action, route)
	}

	blockedRes, consumedIDs, blocked, err := s.preflightBatchPermissions(ctx, tab, batchReq, normCtx, firstStepInitNav, willAutoNav)
	if err != nil {
		return BatchResult{}, err
	}
	if blocked {
		return blockedRes, nil
	}

	resolvedSecrets := make(map[int]string)
	for i, step := range batchReq.Steps {
		if step.SecretRef != nil {
			sec, _, sErr := s.resolveSecretAtBoundary(ctx, step.SecretRef)
			if sErr != nil {
				s.releaseConsumedApprovals(consumedIDs)
				return BatchResult{}, sErr
			}
			resolvedSecrets[i] = sec
		}
	}

	acc := &batchAccumulator{
		hostKind:      tab.HostKind,
		latestURL:     tab.URL,
		latestTitle:   tab.Title,
		results:       make([]BatchStepResult, 0, len(batchReq.Steps)),
		consoleErrors: []string{},
		dialogs:       []string{},
		downloads:     []DownloadEffect{},
	}
	bail := batchReq.EffectiveBail()
	for i, step := range batchReq.Steps {
		stepInitNav := headlessInitialNav{}
		if i == 0 {
			stepInitNav = firstStepInitNav
		}
		blockedStep, shouldStop, sErr := s.executeBatchStepLocked(
			ctx, acc, validID, i, step, batchReq, normCtx, route, stepInitNav, capturedEpoch, bail, resolvedSecrets,
		)
		if sErr != nil {
			return BatchResult{}, sErr
		}
		if blockedStep != nil {
			return *blockedStep, nil
		}
		if shouldStop {
			break
		}
	}
	return acc.buildResult(tab.BrowserTabID, bail, len(batchReq.Steps)), nil
}

func (s *Service) executeBatchStepLocked(
	ctx context.Context,
	acc *batchAccumulator,
	tabID string,
	idx int,
	step ActionRequest,
	batchReq BatchRequest,
	execCtx ExecutionContext,
	route protocol.RouteDecision,
	authorizedInitNav headlessInitialNav,
	capturedEpoch int64,
	bail bool,
	resolvedSecrets map[int]string,
) (*BatchResult, bool, error) {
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
	hostKind, stepOut, err := s.dispatchBatchStep(ctx, route, liveTab, idx, step, batchReq, execCtx, sec, hasSec, authorizedInitNav)
	if err != nil {
		return nil, true, s.scrubError(err, sec, hasSec)
	}
	if stepOut.OK || step.Action == ActionGoto {
		s.clearPendingInitialNav(liveTab.BrowserTabID)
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

func (a *batchAccumulator) buildResult(tabID string, bail bool, totalSteps int) BatchResult {
	completed := 0
	allOK := len(a.results) > 0 && !a.pausedHandoff
	for _, r := range a.results {
		if r.OK {
			completed++
		} else {
			allOK = false
		}
	}
	return BatchResult{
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
		FinalEffects: normalizedEffects(ActionEffects{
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

func (s *Service) recordBatchStep(
	ctx context.Context,
	acc *batchAccumulator,
	tab TabView,
	idx int,
	step ActionRequest,
	raw DriverBatchStepOutput,
	bail bool,
	execCtx ExecutionContext,
) (bool, error) {
	var stepDelta *string
	if raw.Snapshot != nil {
		diff := s.snapshots.ComputeDelta(tab.BrowserTabID, *raw.Snapshot, step.EffectiveDelta())
		stepDelta = &diff.Text
		acc.lastDeltaSnapshot = &diff.Text
	}
	attrBotID := resolveReadOnlyAttributionBotID(execCtx, tab)
	botName := s.lookupBotName(ctx, attrBotID)
	stepDownloads := attributeDownloads(raw.Downloads, attrBotID, botName)
	acc.latestURL = s.resolveEffectiveURL(batchStepToDriverOutput(raw), step, acc.latestURL)
	acc.latestTitle = ports.FirstNonEmpty(raw.Title, acc.latestTitle)
	acc.anyNavigated = acc.anyNavigated || raw.Navigated
	acc.consoleErrors = append(acc.consoleErrors, raw.ConsoleErrors...)
	acc.dialogs = append(acc.dialogs, raw.Dialogs...)
	acc.downloads = append(acc.downloads, stepDownloads...)
	acc.blockedPrint = acc.blockedPrint || raw.BlockedPrint

	outputForDetect := ""
	if step.Action != ActionScreenshot {
		outputForDetect = StripBase64DataURIs(raw.Output)
	}
	detection := s.handoffDetector.Detect(HandoffDetectInput{
		Action:       step.Action,
		Selector:     ports.DerefStr(selectTargetPointer(step)),
		BotID:        attrBotID,
		BotName:      botName,
		URL:          acc.latestURL,
		Title:        acc.latestTitle,
		SnapshotText: StripBase64DataURIs(ports.DerefStr(raw.Snapshot)),
		OutputText:   outputForDetect,
		ErrorText:    StripBase64DataURIs(ports.DerefStr(raw.ErrorMessage)),
		Signals:      raw.Signals,
	})
	stepEffects := normalizedEffects(ActionEffects{
		URL:             acc.latestURL,
		Title:           acc.latestTitle,
		Navigated:       raw.Navigated,
		ConsoleErrors:   raw.ConsoleErrors,
		Dialogs:         raw.Dialogs,
		Downloads:       stepDownloads,
		BlockedPrint:    raw.BlockedPrint,
		DeltaSnapshot:   stepDelta,
		HandoffDetected: detection,
	})
	if detection != nil {
		inboxID, err := s.pauseForHandoff(ctx, tab, detection, execCtx)
		if err != nil {
			return true, err
		}
		acc.pausedHandoff = true
		acc.handoffInboxID = inboxID
		acc.finalDetection = detection
		stopped := idx
		acc.stoppedAt = &stopped
		errCode := "BROWSER_HANDOFF_REQUIRED"
		errMsg := detection.Instruction
		acc.results = append(acc.results, BatchStepResult{
			Index:        idx,
			Action:       step.Action,
			OK:           false,
			Output:       raw.Output,
			Effects:      stepEffects,
			ErrorCode:    &errCode,
			ErrorMessage: &errMsg,
		})
		return true, nil
	}

	acc.results = append(acc.results, BatchStepResult{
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

// --- Dispatch & Fallback ---

func (s *Service) dispatchBrowserAction(
	ctx context.Context,
	route protocol.RouteDecision,
	tab TabView,
	req ActionRequest,
	execCtx ExecutionContext,
	resolvedSecret string,
	hasSecret bool,
	authorizedInitNav headlessInitialNav,
) (HostKind, DriverOutput, error) {
	if route.Target == protocol.BrowserTargetDesktop && route.HostID != "" {
		out, err := s.runDesktopAction(ctx, route.HostID, route.CDPWSURL, tab, req, execCtx, resolvedSecret, hasSecret)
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
		// Security invariant: never perform unapproved headless initial
		// navigation on an unexpected desktop-to-headless fallback for Agents.
		if execCtx.HostControl {
			authorizedInitNav = s.initialNavForTab(ctx, tab)
		} else {
			authorizedInitNav = headlessInitialNav{}
		}
	}
	out, err := s.headlessPool.executeActionWithInitialNav(ctx, tab.ProfileID, req, resolvedSecret, hasSecret, authorizedInitNav)
	return HostKindHeadless, out, err
}

func (s *Service) runDesktopAction(
	ctx context.Context,
	hostID, cdpWSURL string,
	tab TabView,
	req ActionRequest,
	execCtx ExecutionContext,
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
	attrBotID := resolveReadOnlyAttributionBotID(execCtx, tab)
	botName := s.lookupBotName(ctx, attrBotID)
	timeoutMS := req.EffectiveTimeoutMS()
	params := browserActionRPCParams{
		BrowserTabID:       tab.BrowserTabID,
		ProfileID:          tab.ProfileID,
		Action:             req.Action,
		Selector:           req.Selector,
		Ref:                req.Ref,
		URL:                req.URL,
		Key:                req.Key,
		ExpectURL:          req.ExpectURL,
		Value:              valPtr,
		Delta:              req.Delta,
		InteractiveOnly:    req.InteractiveOnly,
		Compact:            req.Compact,
		TimeoutMS:          timeoutMS,
		ExtraArgs:          req.ExtraArgs,
		InitiatedByBotID:   attrBotID,
		InitiatedByBotName: botName,
	}
	timeout := time.Duration(timeoutMS) * time.Millisecond
	raw, err := s.dispatcher.CallHost(ctx, hostID, "browser.action", params, timeout)
	if err != nil {
		return DriverOutput{}, err
	}
	var extra []string
	if hasSecret && resolvedSecret != "" {
		extra = []string{resolvedSecret}
	}
	return parseRPCDriverOutput(s.redactor, raw, extra)
}

func (s *Service) dispatchSnapshot(
	ctx context.Context,
	route protocol.RouteDecision,
	tab TabView,
	execCtx ExecutionContext,
	delta, interactiveOnly, compact bool,
	selector *string,
	authorizedInitNav headlessInitialNav,
) (HostKind, DriverOutput, error) {
	if route.Target == protocol.BrowserTargetDesktop && route.HostID != "" {
		var (
			out DriverOutput
			err error
		)
		if route.CDPWSURL != "" {
			out, err = s.driver.ExecuteSnapshot(ctx, route.CDPWSURL, "", false, delta, interactiveOnly, compact, selector)
		} else {
			attrBotID := resolveReadOnlyAttributionBotID(execCtx, tab)
			botName := s.lookupBotName(ctx, attrBotID)
			raw, callErr := s.dispatcher.CallHost(ctx, route.HostID, "browser.snapshot", browserSnapshotRPCParams{
				BrowserTabID:       tab.BrowserTabID,
				ProfileID:          tab.ProfileID,
				Delta:              delta,
				InteractiveOnly:    interactiveOnly,
				Compact:            compact,
				Selector:           selector,
				TimeoutMS:          int(defaultDriverTimeout / time.Millisecond),
				InitiatedByBotID:   attrBotID,
				InitiatedByBotName: botName,
			}, defaultDriverTimeout)
			if callErr != nil {
				err = callErr
			} else {
				out, err = parseRPCDriverOutput(s.redactor, raw, nil)
			}
		}
		if err == nil {
			return HostKindDesktop, out, nil
		}
		if !isHostFallbackError(err) {
			return HostKindDesktop, DriverOutput{}, err
		}
		s.logger.WarnContext(
			ctx,
			"desktop host unavailable for snapshot; falling back to headless browser pool",
			"event_name", "browser_desktop_fallback_headless",
			"browser_tab_id", tab.BrowserTabID,
			"host_id", route.HostID,
		)
		if execCtx.HostControl {
			authorizedInitNav = s.initialNavForTab(ctx, tab)
		} else {
			authorizedInitNav = headlessInitialNav{}
		}
	}
	out, err := s.headlessPool.executeSnapshotWithInitialNav(ctx, tab.ProfileID, delta, interactiveOnly, compact, selector, authorizedInitNav)
	return HostKindHeadless, out, err
}

func (s *Service) dispatchBatchStep(
	ctx context.Context,
	route protocol.RouteDecision,
	tab TabView,
	idx int,
	step ActionRequest,
	batchReq BatchRequest,
	execCtx ExecutionContext,
	resolvedSecret string,
	hasSecret bool,
	authorizedInitNav headlessInitialNav,
) (HostKind, DriverBatchStepOutput, error) {
	expectURL := step.ExpectURL
	if idx == 0 && batchReq.ExpectURL != nil {
		expectURL = batchReq.ExpectURL
	}
	stepSecrets := map[int]string{}
	if hasSecret {
		stepSecrets[0] = resolvedSecret
	}

	if route.Target == protocol.BrowserTargetDesktop && route.HostID != "" {
		out, ok, err := s.tryDesktopBatchStep(ctx, route, tab, idx, step, execCtx, batchReq.EffectiveBail(), expectURL, resolvedSecret, hasSecret, stepSecrets)
		if err != nil {
			return HostKindDesktop, DriverBatchStepOutput{}, err
		}
		if ok {
			return HostKindDesktop, out, nil
		}
		if idx == 0 && execCtx.HostControl {
			authorizedInitNav = s.initialNavForTab(ctx, tab)
		} else {
			authorizedInitNav = headlessInitialNav{}
		}
	}

	steps, err := s.headlessPool.executeBatchWithInitialNav(ctx, tab.ProfileID, []ActionRequest{step}, batchReq.EffectiveBail(), expectURL, stepSecrets, authorizedInitNav)
	if err != nil {
		return HostKindHeadless, DriverBatchStepOutput{}, err
	}
	norm, err := normalizeBatchStepOutput(idx, steps)
	if err != nil {
		return HostKindHeadless, DriverBatchStepOutput{}, err
	}
	return HostKindHeadless, norm, nil
}

func (s *Service) tryDesktopBatchStep(
	ctx context.Context,
	route protocol.RouteDecision,
	tab TabView,
	idx int,
	step ActionRequest,
	execCtx ExecutionContext,
	bail bool,
	expectURL *string,
	resolvedSecret string,
	hasSecret bool,
	stepSecrets map[int]string,
) (DriverBatchStepOutput, bool, error) {
	if route.CDPWSURL != "" {
		steps, err := s.driver.ExecuteBatch(ctx, []ActionRequest{step}, bail, expectURL, route.CDPWSURL, "", false, stepSecrets)
		if err == nil {
			norm, nErr := normalizeBatchStepOutput(idx, steps)
			return norm, nErr == nil, nErr
		}
		if isHostFallbackError(err) {
			return DriverBatchStepOutput{}, false, nil
		}
		return DriverBatchStepOutput{}, false, err
	}
	out, err := s.runDesktopAction(ctx, route.HostID, "", tab, step, execCtx, resolvedSecret, hasSecret)
	if err == nil {
		return driverOutputToBatchStep(idx, out), true, nil
	}
	if isHostFallbackError(err) {
		return DriverBatchStepOutput{}, false, nil
	}
	return DriverBatchStepOutput{}, false, err
}

// --- Permissions, Handoff Pause, Cursor & Redaction Guards ---

// preflightBatchPermissions evaluates permissions for every batch step using a
// single shared approval-wait deadline (capped at execCtx.ApprovalWaitTimeout
// so multi-step waits stay within the single CLI HTTP timeout) and rolls back
// tentative single-use consumptions whenever any later step aborts before
// execution begins.
func (s *Service) preflightBatchPermissions(
	ctx context.Context,
	tab TabView,
	batchReq BatchRequest,
	execCtx ExecutionContext,
	firstStepInitNav headlessInitialNav,
	willAutoNav bool,
) (BatchResult, []string, bool, error) {
	runningURL := tab.URL
	consumedIDs := make([]string, 0, len(batchReq.Steps)+1)
	hasWaitBudget := execCtx.WaitForApproval && execCtx.ApprovalWaitTimeout > 0
	var waitDeadline time.Time
	if hasWaitBudget {
		waitDeadline = time.Now().Add(execCtx.ApprovalWaitTimeout)
	}

	if willAutoNav && !execCtx.HostControl && len(batchReq.Steps) > 0 {
		initExecCtx := execCtx
		if hasWaitBudget {
			remaining := time.Until(waitDeadline)
			if remaining <= 0 {
				initExecCtx.WaitForApproval = false
				initExecCtx.ApprovalWaitTimeout = 0
			} else {
				initExecCtx.ApprovalWaitTimeout = remaining
			}
		}
		initOutcome, initErr := s.authorizeInitialNavigation(ctx, tab, firstStepInitNav, initExecCtx)
		if initErr != nil {
			return BatchResult{}, nil, false, initErr
		}
		if !initOutcome.Allowed {
			return permissionDeniedBatchResult(tab, batchReq, 0, batchReq.Steps[0].Action, initOutcome.ApprovalRequired, initOutcome.ApprovalInboxItemID, initOutcome.Reason), nil, true, nil
		}
		if initOutcome.ConsumedInboxItemID != "" {
			consumedIDs = append(consumedIDs, initOutcome.ConsumedInboxItemID)
		}
	}

	for i, step := range batchReq.Steps {
		stepURL := runningURL
		if step.URL != nil && strings.TrimSpace(*step.URL) != "" {
			stepURL = *step.URL
		}
		toolName, isWrite := actionToPermissionTool(step.Action)
		if isWrite {
			toolName = "browser_batch"
		}
		stepExecCtx := execCtx
		if hasWaitBudget {
			remaining := time.Until(waitDeadline)
			if remaining <= 0 {
				// Batch approval budget exhausted: check existing approvals or
				// create/reuse pending card non-blockingly so we return cleanly
				// within the single HTTP timeout budget.
				stepExecCtx.WaitForApproval = false
				stepExecCtx.ApprovalWaitTimeout = 0
			} else {
				stepExecCtx.ApprovalWaitTimeout = remaining
			}
		}

		idx := i
		outcome, err := s.checkBrowserPermission(
			ctx, tab, toolName, isWrite, stepURL, step.BuildSafeAudit(&idx),
			fmt.Sprintf("batch[%d] %s on %s", i, step.Action, ExtractOrigin(stepURL)),
			selectTargetPointer(step), stepExecCtx,
		)
		if err != nil {
			s.releaseConsumedApprovals(consumedIDs)
			return BatchResult{}, nil, false, err
		}
		if !outcome.Allowed {
			s.releaseConsumedApprovals(consumedIDs)
			return permissionDeniedBatchResult(tab, batchReq, i, step.Action, outcome.ApprovalRequired, outcome.ApprovalInboxItemID, outcome.Reason), nil, true, nil
		}
		if outcome.ConsumedInboxItemID != "" {
			consumedIDs = append(consumedIDs, outcome.ConsumedInboxItemID)
		}
		if step.Action == ActionGoto && step.URL != nil {
			runningURL = *step.URL
		}
	}
	return BatchResult{}, consumedIDs, false, nil
}

func (s *Service) releaseConsumedApprovals(ids []string) {
	if s.approvals == nil {
		return
	}
	for _, id := range ids {
		s.approvals.Release(id)
	}
}

func (s *Service) checkBrowserPermission(
	ctx context.Context,
	tab TabView,
	tool string,
	isWrite bool,
	targetURL string,
	audit SafeActionAudit,
	summary string,
	targetSelector *string,
	execCtx ExecutionContext,
) (ports.ApprovalOutcome, error) {
	if execCtx.HostControl {
		if strings.TrimSpace(execCtx.BotID) != "" {
			return ports.ApprovalOutcome{}, errno.AuthForbidden.WithMessage(
				"Conflicting browser execution identity: host control context cannot specify bot_id.",
			)
		}
		// Authenticated host control-plane calls operate directly on behalf of
		// the host operator and never emit human-facing approval cards against
		// a nonexistent bot record.
		return ports.ApprovalOutcome{Allowed: true}, nil
	}
	if strings.TrimSpace(execCtx.BotID) == "" {
		return ports.ApprovalOutcome{}, errno.AuthForbidden.WithMessage(
			"Browser execution requires an authenticated host control context or a non-empty bot_id.",
		)
	}
	writeFlag := isWrite
	decision, err := s.permissions.Enforce(
		ctx,
		execCtx.PermissionPolicy,
		execCtx.SessionPermissionMode,
		tool,
		permission.ToolInputFromAny(audit),
		&permission.RiskMetadata{
			URLOrigin:     targetURL,
			IsWriteAction: &writeFlag,
		},
		execCtx.BotPermissionMode,
	)
	if err != nil {
		return ports.ApprovalOutcome{}, err
	}
	if decision.Action == permission.ActionAllow {
		return ports.ApprovalOutcome{Allowed: true}, nil
	}
	if decision.Action == permission.ActionDeny {
		return ports.ApprovalOutcome{Allowed: false, ApprovalRequired: false, Reason: decision.Reason}, nil
	}
	if s.inbox == nil {
		return ports.ApprovalOutcome{Allowed: false, ApprovalRequired: false, Reason: decision.Reason}, nil
	}
	argsRaw, err := json.Marshal(audit)
	if err != nil {
		return ports.ApprovalOutcome{}, fmt.Errorf("encode browser audit args: %w", err)
	}
	origin := ExtractOrigin(targetURL)
	payloadRaw, err := json.Marshal(browserWriteInboxPayload{
		BrowserTabID:   tab.BrowserTabID,
		Origin:         origin,
		ActionSummary:  summary,
		TargetSelector: targetSelector,
		ActionArgs:     argsRaw,
	})
	if err != nil {
		return ports.ApprovalOutcome{}, fmt.Errorf("encode browser_write inbox payload: %w", err)
	}
	sessionID := execCtx.SessionID
	if sessionID == nil {
		sessionID = tab.SessionID
	}
	return s.approvals.Evaluate(ctx, s.inbox, s.waiters, ports.ApprovalRequest{
		Kind:            inbox.KindBrowserWrite,
		BotID:           execCtx.BotID,
		SessionID:       sessionID,
		RunID:           execCtx.RunID,
		Title:           fmt.Sprintf("Approve browser write on %s", origin),
		Summary:         summary,
		Payload:         payloadRaw,
		DenyReason:      decision.Reason,
		WaitForApproval: execCtx.WaitForApproval,
		WaitTimeout:     execCtx.ApprovalWaitTimeout,
	})
}

func (s *Service) pauseForHandoff(
	ctx context.Context,
	tab TabView,
	detection *HandoffDetection,
	execCtx ExecutionContext,
) (*string, error) {
	if detection.Reason == "" {
		detection.Reason = detection.InboxReason
	}
	if detection.ReasonLabel == "" {
		detection.ReasonLabel = ReasonLabelForCategory(detection.Category)
	}
	if detection.Domain == "" {
		detection.Domain = ExtractDomain(ports.FirstNonEmpty(detection.Origin, tab.URL))
	}
	if detection.InitiatedByBotID == "" {
		detection.InitiatedByBotID = resolveReadOnlyAttributionBotID(execCtx, tab)
	}
	if detection.InitiatedByBotName == "" && detection.InitiatedByBotID != "" {
		detection.InitiatedByBotName = s.lookupBotName(ctx, detection.InitiatedByBotID)
	}
	if detection.MatchedRule == "" {
		detection.MatchedRule = detection.MatchedSignal
	}

	sessionID := execCtx.SessionID
	if sessionID == nil {
		sessionID = tab.SessionID
	}
	var inboxID *string
	if s.inbox != nil && !execCtx.HostControl && strings.TrimSpace(execCtx.BotID) != "" {
		instruction := fmt.Sprintf("[%s] %s", detection.Category, detection.Instruction)
		fullPayload, err := json.Marshal(browserHandoffInboxPayload{
			Reason:             detection.InboxReason,
			BrowserTabID:       tab.BrowserTabID,
			Origin:             detection.Origin,
			Instruction:        instruction,
			Category:           detection.Category,
			ReasonLabel:        detection.ReasonLabel,
			TriggerAction:      detection.TriggerAction,
			TriggerSelector:    detection.TriggerSelector,
			MatchedRule:        detection.MatchedRule,
			InitiatedByBotID:   detection.InitiatedByBotID,
			InitiatedByBotName: detection.InitiatedByBotName,
			Domain:             detection.Domain,
		})
		if err != nil {
			return nil, fmt.Errorf("encode browser_handoff payload: %w", err)
		}
		createIn := inbox.CreateItemInput{
			Kind:      inbox.KindBrowserHandoff,
			BotID:     execCtx.BotID,
			SessionID: sessionID,
			RunID:     execCtx.RunID,
			Title:     fmt.Sprintf("Human handoff required (%s)", detection.Category),
			Summary:   detection.Instruction,
			Payload:   fullPayload,
		}
		item, err := s.inbox.CreateItem(ctx, createIn)
		if err != nil && errors.Is(err, errno.ValidationError) {
			// Backward-compatible single fallback when the inbox validator on
			// an older merge baseline only accepts the 4 required handoff keys.
			baseRaw, mErr := json.Marshal(baseBrowserHandoffInboxPayload{
				Reason:       detection.InboxReason,
				BrowserTabID: tab.BrowserTabID,
				Origin:       detection.Origin,
				Instruction:  instruction,
			})
			if mErr != nil {
				return nil, fmt.Errorf("encode fallback browser_handoff payload: %w", mErr)
			}
			createIn.Payload = baseRaw
			item, err = s.inbox.CreateItem(ctx, createIn)
		}
		if err != nil {
			return nil, err
		}
		id := item.ID
		inboxID = &id
	}

	if _, _, err := s.ledger.SetHandoffStateWithDetection(tab.BrowserTabID, true, inboxID, detection); err != nil {
		return nil, err
	}
	ev := HandoffRequiredEvent{
		BrowserTabID:       tab.BrowserTabID,
		Reason:             detection.RealtimeReason,
		ReasonLabel:        detection.ReasonLabel,
		Category:           detection.Category,
		Origin:             detection.Origin,
		Domain:             detection.Domain,
		TriggerAction:      detection.TriggerAction,
		TriggerSelector:    detection.TriggerSelector,
		MatchedRule:        detection.MatchedRule,
		InitiatedByBotID:   detection.InitiatedByBotID,
		InitiatedByBotName: detection.InitiatedByBotName,
		InboxItemID:        ports.DerefStr(inboxID),
		Message:            detection.Instruction,
	}
	if sessionID != nil && strings.TrimSpace(*sessionID) != "" {
		if s.sessionBus != nil {
			if _, pErr := s.sessionBus.Publish(*sessionID, sse.EventBrowserHandoffRequired, execCtx.Harness, execCtx.RunID, ev); pErr != nil {
				s.logger.WarnContext(ctx, "publish browser.handoff_required failed", "session_id", *sessionID, "err", pErr)
			}
		} else if s.realtime != nil {
			s.realtime.PublishBrowserHandoffRequired(ctx, *sessionID, execCtx.Harness, execCtx.RunID, ev)
		}
	}
	if refreshed, err := s.GetTab(ctx, tab.BrowserTabID); err == nil {
		s.broadcastTabUpdated(ctx, dal.ChangeActionUpdated, refreshed, "handoff_required")
	}
	return inboxID, nil
}

func (s *Service) broadcastAgentCursor(
	ctx context.Context,
	tab TabView,
	req ActionRequest,
	execCtx ExecutionContext,
) {
	sessionID := execCtx.SessionID
	if sessionID == nil {
		sessionID = tab.SessionID
	}
	if sessionID == nil || strings.TrimSpace(*sessionID) == "" {
		return
	}
	if req.Cursor == nil && !isInteractiveCursorAction(req.Action) {
		return
	}
	var x, y float64
	label := ports.FirstNonEmpty(ports.DerefStr(req.Ref), ports.DerefStr(req.Selector), string(req.Action))
	if req.Cursor != nil {
		x = req.Cursor.X
		y = req.Cursor.Y
		if req.Cursor.Label != nil && *req.Cursor.Label != "" {
			label = *req.Cursor.Label
		}
	}
	ev := AgentCursorEvent{
		BrowserTabID: tab.BrowserTabID,
		X:            x,
		Y:            y,
		Action:       string(req.Action),
		Label:        label,
	}
	if s.sessionBus != nil {
		if _, pErr := s.sessionBus.Publish(*sessionID, sse.EventBrowserAgentCursor, execCtx.Harness, execCtx.RunID, ev); pErr != nil {
			s.logger.WarnContext(ctx, "publish browser.agent_cursor failed", "session_id", *sessionID, "err", pErr)
		}
	} else if s.realtime != nil {
		s.realtime.PublishBrowserAgentCursor(ctx, *sessionID, execCtx.Harness, execCtx.RunID, ev)
	}
}

func (s *Service) resolveSecretAtBoundary(ctx context.Context, ref *ports.SecretRef) (string, bool, error) {
	if ref == nil {
		return "", false, nil
	}
	if s.secretResolver == nil {
		return "", false, errno.ConnectorAuthError.
			WithMessage(fmt.Sprintf("No secret resolver configured for %q.", ref.SecretRef)).
			WithDetails(map[string]string{"secret_ref": ref.SecretRef}).
			WithDiagnosis(errno.CategoryAuth, errno.StageConnectorIO, "secret_resolver_missing")
	}
	secret, err := s.secretResolver.Resolve(ctx, *ref)
	if err != nil {
		return "", false, errno.ConnectorAuthError.
			WithMessage(fmt.Sprintf("Failed to resolve secret reference %q.", ref.SecretRef)).
			WithDetails(map[string]string{"secret_ref": ref.SecretRef}).
			WithCause(err).
			WithDiagnosis(errno.CategoryAuth, errno.StageConnectorIO, "secret_ref_resolution_failed")
	}
	return secret, true, nil
}

func (s *Service) scrubError(err error, secret string, hasSecret bool) error {
	var extra []string
	if hasSecret && secret != "" {
		extra = []string{secret}
	}
	if appErr, ok := errno.AsError(err); ok {
		return appErr.WithMessage(ports.SanitizeText(s.redactor, appErr.Detail(), extra))
	}
	return errno.BrowserDriverError.WithMessage(ports.SanitizeText(s.redactor, err.Error(), extra)).
		WithDiagnosis(errno.CategoryUpstream, errno.StageToolCall, "browser_driver_error")
}

// resolveEffectiveURL determines the tab's canonical URL after an action while
// refusing to pollute tab.URL when navigation aborted/failed or converted into
// a file download.
func (s *Service) resolveEffectiveURL(driverOut DriverOutput, req ActionRequest, fallbackURL string) string {
	requestedRedacted := ""
	if req.URL != nil && strings.TrimSpace(*req.URL) != "" {
		requestedRedacted = RedactURL(s.redactor, *req.URL)
	}
	if !driverOut.OK {
		if driverOut.URL != "" &&
			!isDownloadURL(driverOut.URL, driverOut.Downloads) &&
			(req.Action != ActionGoto || requestedRedacted == "" || driverOut.URL != requestedRedacted) {
			return driverOut.URL
		}
		return fallbackURL
	}
	if len(driverOut.Downloads) > 0 {
		if driverOut.URL != "" && !isDownloadURL(driverOut.URL, driverOut.Downloads) &&
			(req.Action != ActionGoto || driverOut.Navigated) {
			return driverOut.URL
		}
		return fallbackURL
	}
	if driverOut.URL != "" {
		return driverOut.URL
	}
	if req.Action == ActionGoto && requestedRedacted != "" {
		return requestedRedacted
	}
	return fallbackURL
}

func isDownloadURL(candidate string, downloads []DownloadEffect) bool {
	trimmed := strings.TrimSpace(candidate)
	if trimmed == "" {
		return false
	}
	for _, dl := range downloads {
		if strings.TrimSpace(dl.URL) != "" && strings.EqualFold(trimmed, strings.TrimSpace(dl.URL)) {
			return true
		}
	}
	return false
}

func attributeDownloads(downloads []DownloadEffect, botID, botName string) []DownloadEffect {
	if len(downloads) == 0 {
		return []DownloadEffect{}
	}
	out := make([]DownloadEffect, len(downloads))
	cleanBotID := strings.TrimSpace(botID)
	cleanBotName := strings.TrimPrefix(strings.TrimSpace(botName), "@")
	for i, dl := range downloads {
		if dl.InitiatedByBotID == "" {
			dl.InitiatedByBotID = cleanBotID
		}
		if dl.InitiatedByBotName == "" {
			dl.InitiatedByBotName = cleanBotName
		}
		out[i] = dl
	}
	return out
}

func batchStepToDriverOutput(step DriverBatchStepOutput) DriverOutput {
	return DriverOutput{
		OK:        step.OK,
		URL:       step.URL,
		Title:     step.Title,
		Navigated: step.Navigated,
		Downloads: step.Downloads,
	}
}

func (s *Service) buildHandoffPausedActionResult(
	ctx context.Context,
	tab TabView,
	action ActionKind,
	hostKind HostKind,
	output string,
	effects ActionEffects,
	detection *HandoffDetection,
	execCtx ExecutionContext,
) (ActionResult, error) {
	inboxID, err := s.pauseForHandoff(ctx, tab, detection, execCtx)
	if err != nil {
		return ActionResult{}, err
	}
	effects.HandoffDetected = detection
	errCode := "BROWSER_HANDOFF_REQUIRED"
	errMsg := detection.Instruction
	return ActionResult{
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

func actionToPermissionTool(action ActionKind) (string, bool) {
	switch action {
	case ActionSnapshot, ActionRead, ActionScreenshot:
		return "browser_snapshot", false
	case ActionGoto:
		return "browser_goto", true
	default:
		return "browser_act", true
	}
}

func isInteractiveCursorAction(action ActionKind) bool {
	switch action {
	case ActionClick, ActionFill, ActionType, ActionHover, ActionSelect, ActionScroll:
		return true
	default:
		return false
	}
}

func isHostFallbackError(err error) bool {
	if errors.Is(err, errno.HostUnavailable) {
		return true
	}
	var disc *protocol.HostDisconnectedError
	if errors.As(err, &disc) {
		return true
	}
	var rpcErr *protocol.RPCError
	return errors.As(err, &rpcErr) && rpcErr.Code == protocol.JSONRPCMethodNotFound
}

func expectURLMismatchErr(tabID, expected, actual string) error {
	return errno.Conflict.
		WithMessage(fmt.Sprintf("Expected tab URL %q, but current URL is %q.", expected, actual)).
		WithDetails(map[string]string{
			"browser_tab_id": tabID,
			"expected_url":   expected,
			"actual_url":     actual,
		})
}

func activeHandoffDetectionForTab(tab TabView) *HandoffDetection {
	if tab.HandoffDetection != nil {
		cp := CloneHandoffDetection(tab.HandoffDetection)
		if cp.Reason == "" {
			cp.Reason = cp.InboxReason
		}
		if cp.ReasonLabel == "" {
			cp.ReasonLabel = ReasonLabelForCategory(cp.Category)
		}
		if cp.Domain == "" {
			cp.Domain = ExtractDomain(ports.FirstNonEmpty(cp.Origin, tab.URL))
		}
		return cp
	}
	botID := strings.TrimPrefix(tab.OpenedBy, "bot:")
	if botID == tab.OpenedBy {
		botID = ""
	}
	return &HandoffDetection{
		Category:         HandoffManualTakeover,
		Reason:           "other",
		ReasonLabel:      ReasonLabelForCategory(HandoffManualTakeover),
		InboxReason:      "other",
		RealtimeReason:   RealtimeReasonOther,
		Origin:           ExtractOrigin(tab.URL),
		Domain:           ExtractDomain(tab.URL),
		TriggerAction:    "takeover",
		MatchedRule:      "manual:takeover",
		MatchedSignal:    "manual:takeover",
		InitiatedByBotID: botID,
		Instruction:      "Tab is paused awaiting human handoff completion.",
	}
}

func handoffBlockedActionResult(tab TabView, action ActionKind) ActionResult {
	code := "BROWSER_HANDOFF_ACTIVE"
	msg := "Tab is paused awaiting human handoff completion."
	det := activeHandoffDetectionForTab(tab)
	return ActionResult{
		BrowserTabID:       tab.BrowserTabID,
		Action:             action,
		OK:                 false,
		HostKind:           tab.HostKind,
		Effects:            normalizedEffects(ActionEffects{URL: tab.URL, Title: tab.Title, HandoffDetected: det}),
		PausedForHandoff:   true,
		HandoffInboxItemID: ports.CloneStrPtr(tab.HandoffInboxItemID),
		ErrorCode:          &code,
		ErrorMessage:       &msg,
	}
}

func handoffBlockedBatchResult(
	tab TabView,
	batchReq BatchRequest,
	prior []BatchStepResult,
	stoppedAt int,
) BatchResult {
	if prior == nil {
		prior = []BatchStepResult{}
	}
	completed := 0
	for _, r := range prior {
		if r.OK {
			completed++
		}
	}
	code := "BROWSER_HANDOFF_ACTIVE"
	msg := "Tab is paused awaiting human handoff completion."
	det := activeHandoffDetectionForTab(tab)
	return BatchResult{
		BrowserTabID:       tab.BrowserTabID,
		HostKind:           tab.HostKind,
		OK:                 false,
		Bail:               batchReq.EffectiveBail(),
		CompletedSteps:     completed,
		TotalSteps:         len(batchReq.Steps),
		StoppedAtIndex:     &stoppedAt,
		PausedForHandoff:   true,
		HandoffInboxItemID: ports.CloneStrPtr(tab.HandoffInboxItemID),
		ErrorCode:          &code,
		ErrorMessage:       &msg,
		Results:            prior,
		FinalEffects:       normalizedEffects(ActionEffects{URL: tab.URL, Title: tab.Title, HandoffDetected: det}),
	}
}

func permissionDeniedActionResult(
	tab TabView,
	action ActionKind,
	approvalRequired bool,
	approvalID *string,
	denyReason string,
) ActionResult {
	code := "PERMISSION_DENIED"
	if approvalRequired {
		code = "APPROVAL_REQUIRED"
	}
	msg := ports.FirstNonEmpty(denyReason, "Browser action requires approval or was denied.")
	return ActionResult{
		BrowserTabID:        tab.BrowserTabID,
		Action:              action,
		OK:                  false,
		HostKind:            tab.HostKind,
		Effects:             normalizedEffects(ActionEffects{}),
		ApprovalRequired:    approvalRequired,
		ApprovalInboxItemID: approvalID,
		ErrorCode:           &code,
		ErrorMessage:        &msg,
	}
}

func permissionDeniedBatchResult(
	tab TabView,
	batchReq BatchRequest,
	idx int,
	action ActionKind,
	approvalRequired bool,
	approvalID *string,
	denyReason string,
) BatchResult {
	code := "PERMISSION_DENIED"
	if approvalRequired {
		code = "APPROVAL_REQUIRED"
	}
	msg := ports.FirstNonEmpty(denyReason, "Batch step requires approval or was denied.")
	stopped := idx
	return BatchResult{
		BrowserTabID:        tab.BrowserTabID,
		HostKind:            tab.HostKind,
		OK:                  false,
		Bail:                batchReq.EffectiveBail(),
		CompletedSteps:      0,
		TotalSteps:          len(batchReq.Steps),
		StoppedAtIndex:      &stopped,
		ApprovalRequired:    approvalRequired,
		ApprovalInboxItemID: approvalID,
		ErrorCode:           &code,
		ErrorMessage:        &msg,
		Results: []BatchStepResult{{
			Index:        idx,
			Action:       action,
			OK:           false,
			Effects:      normalizedEffects(ActionEffects{}),
			ErrorCode:    &code,
			ErrorMessage: &msg,
		}},
		FinalEffects: normalizedEffects(ActionEffects{}),
	}
}

// normalizeBatchStepOutput fails closed when a batch driver invocation returns
// zero step entries instead of fabricating a synthetic OK=true result.
func normalizeBatchStepOutput(idx int, steps []DriverBatchStepOutput) (DriverBatchStepOutput, error) {
	if len(steps) == 0 {
		return DriverBatchStepOutput{}, errno.BrowserDriverError.WithMessage("Browser batch driver returned zero step results.")
	}
	out := steps[0]
	out.Index = idx
	return out, nil
}

func selectTargetPointer(req ActionRequest) *string {
	if req.Ref != nil && *req.Ref != "" {
		return req.Ref
	}
	return req.Selector
}

// CheckOpenURLPolicy enforces explicit browser_goto deny policies (such as
// DenyTools["browser_goto"] or read-only plan mode) when an Agent opens a tab
// with a non-blank initial URL via POST /v1/browser/open.
func (s *Service) CheckOpenURLPolicy(ctx context.Context, rawURL string, execCtx ExecutionContext) error {
	trimmed := strings.TrimSpace(rawURL)
	if isBlankPageURL(trimmed) {
		return nil
	}
	normCtx, err := execCtx.Normalized()
	if err != nil {
		return err
	}
	if normCtx.HostControl {
		return nil
	}
	if err := ValidateNavigationURL(trimmed, s.effectiveAllowedRoots(ctx), false); err != nil {
		return err
	}
	redacted := RedactURL(s.redactor, trimmed)
	gotoReq := ActionRequest{Action: ActionGoto, URL: &redacted}
	isWrite := true
	decision, err := s.permissions.Enforce(
		ctx,
		normCtx.PermissionPolicy,
		normCtx.SessionPermissionMode,
		"browser_goto",
		permission.ToolInputFromAny(gotoReq.BuildSafeAudit(nil)),
		&permission.RiskMetadata{
			URLOrigin:     trimmed,
			IsWriteAction: &isWrite,
		},
		normCtx.BotPermissionMode,
	)
	if err != nil {
		return err
	}
	if decision.Action == permission.ActionDeny {
		msg := ports.FirstNonEmpty(decision.Reason, "Tool 'browser_goto' is denied by policy.")
		return errno.AuthForbidden.
			WithMessage(msg).
			WithDetails(map[string]string{
				"tool":     "browser_goto",
				"decision": string(decision.Action),
			})
	}
	return nil
}

// planHeadlessInitialNav determines whether an upcoming action will trigger an
// automatic native headless CDP navigation to tab.URL. Returning (_, false)
// guarantees an empty headlessInitialNav is forwarded to the headless driver so
// CDP can never auto-navigate without an explicit browser_goto permission check.
func (s *Service) planHeadlessInitialNav(
	ctx context.Context,
	tab TabView,
	action ActionKind,
	route protocol.RouteDecision,
) (headlessInitialNav, bool) {
	if action == ActionGoto || action == ActionDialog {
		return headlessInitialNav{}, false
	}
	if route.Target == protocol.BrowserTargetDesktop && route.HostID != "" {
		return headlessInitialNav{}, false
	}
	if s.headlessPool == nil || !s.headlessPool.usesNativeCDP(tab.ProfileID) {
		return headlessInitialNav{}, false
	}
	initNav := s.initialNavForTab(ctx, tab)
	if isBlankPageURL(initNav.url) {
		return headlessInitialNav{}, false
	}
	if !initNav.force && !s.headlessPool.needsInitialCDPNav(tab.ProfileID) {
		return headlessInitialNav{}, false
	}
	return initNav, true
}

// authorizeInitialNavigation runs the exact same browser_goto permission and
// L2 external-origin approval gate as ActionGoto before automatic initial
// headless CDP navigation to initNav.url.
func (s *Service) authorizeInitialNavigation(
	ctx context.Context,
	tab TabView,
	initNav headlessInitialNav,
	execCtx ExecutionContext,
) (ports.ApprovalOutcome, error) {
	if isBlankPageURL(initNav.url) {
		return ports.ApprovalOutcome{Allowed: true}, nil
	}
	navURL := strings.TrimSpace(initNav.url)
	gotoReq := ActionRequest{Action: ActionGoto, URL: &navURL}
	return s.checkBrowserPermission(
		ctx,
		tab,
		"browser_goto",
		true,
		navURL,
		gotoReq.BuildSafeAudit(nil),
		fmt.Sprintf("goto on %s", ExtractOrigin(navURL)),
		nil,
		execCtx,
	)
}

// resolveReadOnlyAttributionBotID returns the Bot ID used strictly for
// read-only attribution display (downloads, handoff banners). Authenticated
// host calls with no explicit BotID fall back to the tab's owning Bot if any,
// otherwise returning "" so host identity is preserved without fake bot IDs.
func resolveReadOnlyAttributionBotID(execCtx ExecutionContext, tab TabView) string {
	if id := strings.TrimSpace(execCtx.BotID); id != "" {
		return id
	}
	if strings.HasPrefix(tab.OpenedBy, "bot:") {
		return strings.TrimSpace(strings.TrimPrefix(tab.OpenedBy, "bot:"))
	}
	return ""
}

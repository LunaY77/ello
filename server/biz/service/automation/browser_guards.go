package automation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/biz/service/hostbridge"
	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type browserWriteInboxPayload struct {
	BrowserTabID   string          `json:"browser_tab_id"`
	Origin         string          `json:"origin"`
	ActionSummary  string          `json:"action_summary"`
	TargetSelector *string         `json:"target_selector,omitempty"`
	ActionArgs     json.RawMessage `json:"action_args"`
}

type browserHandoffInboxPayload struct {
	Reason       string `json:"reason"`
	BrowserTabID string `json:"browser_tab_id"`
	Origin       string `json:"origin"`
	Instruction  string `json:"instruction"`
}

func (s *BrowserService) checkBrowserPermission(
	ctx context.Context,
	tab BrowserTabView,
	tool string,
	isWrite bool,
	targetURL string,
	audit SafeActionAudit,
	summary string,
	targetSelector *string,
	execCtx BrowserExecutionContext,
) (bool, *string, string, error) {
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
		return false, nil, "", err
	}
	if decision.Action == permission.ActionAllow {
		return true, nil, "", nil
	}
	if decision.Action == permission.ActionDeny {
		return false, nil, decision.Reason, nil
	}
	if s.inbox == nil {
		return false, nil, decision.Reason, nil
	}
	argsRaw, err := json.Marshal(audit)
	if err != nil {
		return false, nil, "", fmt.Errorf("encode browser audit args: %w", err)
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
		return false, nil, "", fmt.Errorf("encode browser_write inbox payload: %w", err)
	}
	sessionID := execCtx.SessionID
	if sessionID == nil {
		sessionID = tab.SessionID
	}
	item, err := s.inbox.CreateItem(ctx, bot.CreateInboxItemInput{
		Kind:      bot.InboxKindBrowserWrite,
		BotID:     execCtx.BotID,
		SessionID: sessionID,
		RunID:     execCtx.RunID,
		Title:     fmt.Sprintf("Approve browser write on %s", origin),
		Summary:   summary,
		Payload:   payloadRaw,
	})
	if err != nil {
		return false, nil, "", err
	}
	id := item.ID
	return false, &id, decision.Reason, nil
}

func (s *BrowserService) pauseForHandoff(
	ctx context.Context,
	tab BrowserTabView,
	detection *HandoffDetection,
	execCtx BrowserExecutionContext,
) (*string, error) {
	sessionID := execCtx.SessionID
	if sessionID == nil {
		sessionID = tab.SessionID
	}
	var inboxID *string
	if s.inbox != nil {
		payloadRaw, err := json.Marshal(browserHandoffInboxPayload{
			Reason:       detection.InboxReason,
			BrowserTabID: tab.BrowserTabID,
			Origin:       detection.Origin,
			Instruction:  fmt.Sprintf("[%s] %s", detection.Category, detection.Instruction),
		})
		if err != nil {
			return nil, fmt.Errorf("encode browser_handoff payload: %w", err)
		}
		item, err := s.inbox.CreateItem(ctx, bot.CreateInboxItemInput{
			Kind:      bot.InboxKindBrowserHandoff,
			BotID:     execCtx.BotID,
			SessionID: sessionID,
			RunID:     execCtx.RunID,
			Title:     fmt.Sprintf("Human handoff required (%s)", detection.Category),
			Summary:   detection.Instruction,
			Payload:   payloadRaw,
		})
		if err != nil {
			return nil, err
		}
		id := item.ID
		inboxID = &id
	}

	if _, _, err := s.ledger.SetHandoffState(tab.BrowserTabID, true, inboxID); err != nil {
		return nil, err
	}
	ev := BrowserHandoffRequiredEvent{
		BrowserTabID: tab.BrowserTabID,
		Reason:       detection.RealtimeReason,
		Category:     detection.Category,
		Origin:       detection.Origin,
		InboxItemID:  derefStr(inboxID),
		Message:      detection.Instruction,
	}
	if sessionID != nil && strings.TrimSpace(*sessionID) != "" {
		if s.sessionBus != nil {
			_, _ = s.sessionBus.Publish(*sessionID, session.EventBrowserHandoffRequired, execCtx.Harness, execCtx.RunID, ev)
		} else if s.realtime != nil {
			s.realtime.PublishBrowserHandoffRequired(ctx, *sessionID, execCtx.Harness, execCtx.RunID, ev)
		}
	}
	if refreshed, err := s.GetTab(ctx, tab.BrowserTabID); err == nil {
		s.broadcastTabUpdated(ctx, dal.ChangeActionUpdated, refreshed, "handoff_required")
	}
	return inboxID, nil
}

func (s *BrowserService) broadcastAgentCursor(
	ctx context.Context,
	tab BrowserTabView,
	req BrowserActionRequest,
	execCtx BrowserExecutionContext,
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
	label := firstNonEmpty(derefStr(req.Ref), derefStr(req.Selector), string(req.Action))
	if req.Cursor != nil {
		x = req.Cursor.X
		y = req.Cursor.Y
		if req.Cursor.Label != nil && *req.Cursor.Label != "" {
			label = *req.Cursor.Label
		}
	}
	ev := BrowserAgentCursorEvent{
		BrowserTabID: tab.BrowserTabID,
		X:            x,
		Y:            y,
		Action:       string(req.Action),
		Label:        label,
	}
	if s.sessionBus != nil {
		_, _ = s.sessionBus.Publish(*sessionID, session.EventBrowserAgentCursor, execCtx.Harness, execCtx.RunID, ev)
	} else if s.realtime != nil {
		s.realtime.PublishBrowserAgentCursor(ctx, *sessionID, execCtx.Harness, execCtx.RunID, ev)
	}
}

func (s *BrowserService) resolveSecretAtBoundary(ctx context.Context, ref *SecretRef) (string, bool, error) {
	if ref == nil {
		return "", false, nil
	}
	if s.secretResolver == nil {
		return "", false, errno.SecretRefResolutionFailed.
			WithMessage(fmt.Sprintf("No secret resolver configured for %q.", ref.SecretRef)).
			WithDetails(map[string]string{"secret_ref": ref.SecretRef})
	}
	secret, err := s.secretResolver.Resolve(ctx, *ref)
	if err != nil {
		return "", false, errno.SecretRefResolutionFailed.
			WithMessage(fmt.Sprintf("Failed to resolve secret reference %q.", ref.SecretRef)).
			WithDetails(map[string]string{"secret_ref": ref.SecretRef})
	}
	return secret, true, nil
}

func (s *BrowserService) scrubError(err error, secret string, hasSecret bool) error {
	var extra []string
	if hasSecret && secret != "" {
		extra = []string{secret}
	}
	var appErr errno.ErrNo
	if errors.As(err, &appErr) {
		appErr.Message = sanitizeText(s.redactor, appErr.Message, extra)
		return appErr
	}
	return errno.BrowserDriverError.WithMessage(sanitizeText(s.redactor, err.Error(), extra))
}

func actionToPermissionTool(action BrowserActionKind) (string, bool) {
	switch action {
	case ActionSnapshot, ActionRead, ActionScreenshot:
		return "browser_snapshot", false
	case ActionGoto:
		return "browser_goto", true
	default:
		return "browser_act", true
	}
}

func isInteractiveCursorAction(action BrowserActionKind) bool {
	switch action {
	case ActionClick, ActionFill, ActionType, ActionHover, ActionSelect, ActionScroll:
		return true
	default:
		return false
	}
}

func isHostFallbackError(err error) bool {
	if errors.Is(err, errno.DesktopHostUnavailable) {
		return true
	}
	var disc *hostbridge.HostDisconnectedError
	if errors.As(err, &disc) {
		return true
	}
	var rpcErr *hostbridge.RPCError
	return errors.As(err, &rpcErr) && rpcErr.Code == hostbridge.JSONRPCMethodNotFound
}

func expectURLMismatchErr(tabID, expected, actual string) error {
	return errno.BrowserExpectedURLMismatch.
		WithMessage(fmt.Sprintf("Expected tab URL %q, but current URL is %q.", expected, actual)).
		WithDetails(map[string]string{
			"browser_tab_id": tabID,
			"expected_url":   expected,
			"actual_url":     actual,
		})
}

func handoffBlockedActionResult(tab BrowserTabView, action BrowserActionKind) BrowserActionResult {
	code := "BROWSER_HANDOFF_ACTIVE"
	msg := "Tab is paused awaiting human handoff completion."
	return BrowserActionResult{
		BrowserTabID:       tab.BrowserTabID,
		Action:             action,
		OK:                 false,
		HostKind:           tab.HostKind,
		Effects:            normalizedEffects(BrowserActionEffects{}),
		PausedForHandoff:   true,
		HandoffInboxItemID: cloneStrPtr(tab.HandoffInboxItemID),
		ErrorCode:          &code,
		ErrorMessage:       &msg,
	}
}

func handoffBlockedBatchResult(
	tab BrowserTabView,
	batchReq BrowserBatchRequest,
	prior []BrowserBatchStepResult,
	stoppedAt int,
) BrowserBatchResult {
	if prior == nil {
		prior = []BrowserBatchStepResult{}
	}
	completed := 0
	for _, r := range prior {
		if r.OK {
			completed++
		}
	}
	code := "BROWSER_HANDOFF_ACTIVE"
	msg := "Tab is paused awaiting human handoff completion."
	return BrowserBatchResult{
		BrowserTabID:       tab.BrowserTabID,
		HostKind:           tab.HostKind,
		OK:                 false,
		Bail:               batchReq.EffectiveBail(),
		CompletedSteps:     completed,
		TotalSteps:         len(batchReq.Steps),
		StoppedAtIndex:     &stoppedAt,
		PausedForHandoff:   true,
		HandoffInboxItemID: cloneStrPtr(tab.HandoffInboxItemID),
		ErrorCode:          &code,
		ErrorMessage:       &msg,
		Results:            prior,
		FinalEffects:       normalizedEffects(BrowserActionEffects{}),
	}
}

func permissionDeniedActionResult(
	tab BrowserTabView,
	action BrowserActionKind,
	approvalID *string,
	denyReason string,
) BrowserActionResult {
	code := "PERMISSION_DENIED"
	if approvalID != nil {
		code = "APPROVAL_REQUIRED"
	}
	msg := firstNonEmpty(denyReason, "Browser action requires approval or was denied.")
	return BrowserActionResult{
		BrowserTabID:        tab.BrowserTabID,
		Action:              action,
		OK:                  false,
		HostKind:            tab.HostKind,
		Effects:             normalizedEffects(BrowserActionEffects{}),
		ApprovalRequired:    approvalID != nil,
		ApprovalInboxItemID: approvalID,
		ErrorCode:           &code,
		ErrorMessage:        &msg,
	}
}

func normalizeBatchStepOutput(idx int, steps []DriverBatchStepOutput) DriverBatchStepOutput {
	if len(steps) == 0 {
		return DriverBatchStepOutput{
			Index:         idx,
			OK:            true,
			ConsoleErrors: []string{},
			Dialogs:       []string{},
			Downloads:     []string{},
		}
	}
	out := steps[0]
	out.Index = idx
	return out
}

func selectTargetPointer(req BrowserActionRequest) *string {
	if req.Ref != nil && *req.Ref != "" {
		return req.Ref
	}
	return req.Selector
}

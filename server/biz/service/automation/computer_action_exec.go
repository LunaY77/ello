package automation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/biz/service/hostbridge"
	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// ExecuteAction runs all four Computer Use safety layers in order before
// dispatching computer.action to a capable macos_computer_use host.
func (s *ComputerService) ExecuteAction(
	ctx context.Context,
	req ComputerActionRequest,
	execCtx ComputerExecutionContext,
) (ComputerActionResult, error) {
	normCtx := execCtx.Normalized()
	if err := req.Validate(); err != nil {
		return ComputerActionResult{}, err
	}
	auditArgs, _ := json.Marshal(req.BuildSafeAudit())

	if err := s.checkActionPreDispatchGuards(req, normCtx, auditArgs); err != nil {
		return ComputerActionResult{}, err
	}

	// Layer 3: Fail-Closed HITL approval gate.
	requiresFG := RequiresL2ForegroundApproval(req)
	targetLabel := firstNonEmpty(derefStr(req.App), derefStr(req.BundleID), "Desktop")
	toolName := "computer_act"
	if requiresFG {
		toolName = "computer_foreground"
	}
	summary := fmt.Sprintf("computer %s on %s (scope=%s, delivery=%s)", req.Action, targetLabel, req.EffectiveScope(), req.EffectiveDeliveryMode())
	allowed, approvalID, denyReason, err := s.checkApprovalGate(
		ctx, toolName, firstNonEmpty(derefStr(req.App), targetLabel), firstNonEmpty(derefStr(req.BundleID), targetLabel),
		requiresFG, true, summary, req.BuildSafeAudit(), normCtx,
	)
	if err != nil {
		s.recordAudit(normCtx, "computer.action", string(req.Action), "", "blocked", err, auditArgs)
		return ComputerActionResult{}, err
	}
	if !allowed {
		s.recordAudit(normCtx, "computer.action", string(req.Action), "", "approval_required", nil, auditArgs)
		return approvalBlockedComputerResult(req, approvalID, denyReason), nil
	}

	// Layer 1: Honest capability routing (macos_computer_use required; offline -> 503).
	host, err := ResolveComputerRoute(s.dispatcher, derefStr(normCtx.PreferredHostID))
	if err != nil {
		s.recordAudit(normCtx, "computer.action", string(req.Action), "", "unavailable", err, auditArgs)
		return ComputerActionResult{}, err
	}
	return s.dispatchComputerAction(ctx, host, req, normCtx, auditArgs)
}

func (s *ComputerService) checkActionPreDispatchGuards(
	req ComputerActionRequest,
	normCtx ComputerExecutionContext,
	auditArgs json.RawMessage,
) error {
	if err := s.requireEnabled(); err != nil {
		s.recordAudit(normCtx, "computer.action", string(req.Action), "", "blocked", err, auditArgs)
		return err
	}
	if err := AssertNotL3BlockedTarget(derefStr(req.App), derefStr(req.BundleID), ""); err != nil {
		s.recordAudit(normCtx, "computer.action", string(req.Action), "", "blocked", err, auditArgs)
		return err
	}
	if err := ValidateComputerInputBounds(req, s.screenBounds); err != nil {
		s.recordAudit(normCtx, "computer.action", string(req.Action), "", "blocked", err, auditArgs)
		return err
	}
	if req.Action == ComputerActionHotkey || req.Action == ComputerActionPress || len(req.Keys) > 0 || req.Key != nil || len(req.Modifiers) > 0 {
		hostPlatform := s.resolveHostPlatform(derefStr(normCtx.PreferredHostID))
		if err := AssertNotBlockedHotkey(req.Keys, req.Key, req.Modifiers, hostPlatform); err != nil {
			s.recordAudit(normCtx, "computer.action", string(req.Action), "", "blocked", err, auditArgs)
			return err
		}
	}
	if err := s.rateLimiter.Allow(normCtx.CallerKey); err != nil {
		s.recordAudit(normCtx, "computer.action", string(req.Action), "", "rate_limited", err, auditArgs)
		return err
	}
	return nil
}

func (s *ComputerService) dispatchComputerAction(
	ctx context.Context,
	host hostbridge.HostInfo,
	req ComputerActionRequest,
	execCtx ComputerExecutionContext,
	auditArgs json.RawMessage,
) (ComputerActionResult, error) {
	resolvedSecret, hasSecret, err := s.resolveComputerSecret(ctx, req.SecretRef)
	if err != nil {
		s.recordAudit(execCtx, "computer.action", string(req.Action), host.HostID, "error", err, auditArgs)
		return ComputerActionResult{}, err
	}

	effectiveText, effectiveValue := applyComputerSecret(req, resolvedSecret, hasSecret)
	isSensitive := req.SecretRef != nil || req.SensitiveInput
	extraSecrets := collectSensitiveInputs(resolvedSecret, hasSecret, isSensitive, effectiveText, effectiveValue)

	rpcParams := buildWireComputerActionParams(req, effectiveText, effectiveValue)
	raw, err := s.dispatcher.CallHost(ctx, host.HostID, "computer.action", rpcParams, 30*time.Second)
	if err != nil {
		translated := s.translateRPCError(err, string(req.Action), extraSecrets)
		s.recordAudit(execCtx, "computer.action", string(req.Action), host.HostID, "error", translated, auditArgs, extraSecrets...)
		return ComputerActionResult{}, translated
	}

	return s.finalizeComputerActionResponse(host.HostID, req, effectiveValue, isSensitive, extraSecrets, execCtx, auditArgs, raw)
}

func (s *ComputerService) finalizeComputerActionResponse(
	hostID string,
	req ComputerActionRequest,
	effectiveValue *string,
	isSensitive bool,
	extraSecrets []string,
	execCtx ComputerExecutionContext,
	auditArgs json.RawMessage,
	raw json.RawMessage,
) (ComputerActionResult, error) {
	var resp wireComputerActionResp
	_ = json.Unmarshal(raw, &resp)
	if strings.EqualFold(strings.TrimSpace(resp.ErrorCode), "os_security_prompt") {
		l3Err := errno.HardBlockedL3.
			WithMessage(firstNonEmpty(sanitizeText(s.redactor, resp.ErrorMessage, extraSecrets), "Blocked by OS security prompt guardrail.")).
			WithDetails(map[string]string{"reason_code": "l3_os_security_prompt", "action": string(req.Action)})
		s.recordAudit(execCtx, "computer.action", string(req.Action), hostID, "blocked", l3Err, auditArgs, extraSecrets...)
		return ComputerActionResult{}, l3Err
	}

	expectedVal := req.ExpectedValue
	if expectedVal == nil && req.Action == ComputerActionSetValue {
		expectedVal = effectiveValue
	}
	verification := NormalizeActionVerification(RawVerificationInput{
		Effect:        resp.Effect,
		Route:         resp.Route,
		DeliveryMode:  resp.DeliveryMode,
		Committed:     resp.Committed,
		ErrorCode:     resp.ErrorCode,
		ObservedValue: resp.ObservedValue,
		Evidence:      resp.Evidence,
	}, req.Action, expectedVal, isSensitive)

	if verification.State == VerificationContradicted {
		verErr := errno.Conflict.
			WithMessage(verification.Reason).
			WithDetails(map[string]string{
				"reason_code":        "VERIFICATION_FAILED",
				"action":             string(req.Action),
				"verification_state": string(verification.State),
			})
		s.recordAudit(execCtx, "computer.action", string(req.Action), hostID, "contradicted", verErr, auditArgs, extraSecrets...)
		return ComputerActionResult{}, verErr
	}

	summary := sanitizeText(s.redactor, resp.Summary, extraSecrets)
	if isSensitive {
		summary = "Sensitive input dispatched (redacted)."
	}
	s.recordAudit(execCtx, "computer.action", string(req.Action), hostID, "ok", nil, auditArgs, extraSecrets...)
	return ComputerActionResult{
		OK:           resp.OK == nil || *resp.OK,
		Driver:       "cua-driver",
		HostID:       &hostID,
		Action:       req.Action,
		AppName:      nonEmptyStrPtr(firstNonEmpty(resp.AppName, derefStr(req.App))),
		BundleID:     nonEmptyStrPtr(firstNonEmpty(resp.BundleID, derefStr(req.BundleID))),
		WindowID:     nonEmptyStrPtr(firstNonEmpty(resp.WindowID, derefStr(req.WindowID))),
		Summary:      summary,
		Verification: verification,
		ErrorCode:    nonEmptyStrPtr(resp.ErrorCode),
		ErrorMessage: redactedStrPtr(s.redactor, resp.ErrorMessage, extraSecrets),
	}, nil
}

func applyComputerSecret(req ComputerActionRequest, resolvedSecret string, hasSecret bool) (text, val *string) {
	text = req.Text
	val = req.Value
	if !hasSecret {
		return text, val
	}
	switch req.Action {
	case ComputerActionType:
		text = &resolvedSecret
	case ComputerActionSetValue:
		val = &resolvedSecret
	}
	return text, val
}

func (s *ComputerService) resolveComputerSecret(ctx context.Context, ref *SecretRef) (string, bool, error) {
	if ref == nil {
		return "", false, nil
	}
	if s.secretResolver == nil {
		return "", false, errno.SecretRefResolutionFailed.
			WithMessage(fmt.Sprintf("No secret resolver configured for %q.", ref.SecretRef)).
			WithDetails(map[string]string{"secret_ref": ref.SecretRef})
	}
	val, err := s.secretResolver.Resolve(ctx, *ref)
	if err != nil {
		return "", false, errno.SecretRefResolutionFailed.
			WithMessage(fmt.Sprintf("Failed to resolve secret reference %q.", ref.SecretRef)).
			WithDetails(map[string]string{"secret_ref": ref.SecretRef})
	}
	return val, true, nil
}

// checkApprovalGate enforces Fail-Closed Layer 3 HITL approval: a nil
// PermissionEvaluator always denies, and an ASK decision creates a
// computer_foreground Inbox card and blocks execution until approved.
func (s *ComputerService) checkApprovalGate(
	ctx context.Context,
	tool, appName, bundleID string,
	requiresForeground, isWrite bool,
	summary string,
	safeArgs any,
	execCtx ComputerExecutionContext,
) (bool, *string, string, error) {
	if s.permissions == nil {
		return false, nil, "Permission evaluator is not configured (fail-closed).", nil
	}
	writeFlag := isWrite
	decision, err := s.permissions.Enforce(
		ctx,
		execCtx.PermissionPolicy,
		execCtx.SessionPermissionMode,
		tool,
		permission.ToolInputFromAny(safeArgs),
		&permission.RiskMetadata{
			AppName:            appName,
			AppBundleID:        bundleID,
			RequiresForeground: requiresForeground,
			IsWriteAction:      &writeFlag,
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
		return false, nil, "HITL inbox store is not configured (fail-closed).", nil
	}
	argsRaw, err := json.Marshal(safeArgs)
	if err != nil {
		return false, nil, "", fmt.Errorf("encode computer_foreground args: %w", err)
	}
	reqFG := requiresForeground
	payloadRaw, err := json.Marshal(struct {
		AppName            string          `json:"app_name"`
		BundleID           string          `json:"bundle_id"`
		ActionSummary      string          `json:"action_summary"`
		RequiresForeground *bool           `json:"requires_foreground"`
		ActionArgs         json.RawMessage `json:"action_args"`
	}{
		AppName:            appName,
		BundleID:           bundleID,
		ActionSummary:      summary,
		RequiresForeground: &reqFG,
		ActionArgs:         argsRaw,
	})
	if err != nil {
		return false, nil, "", fmt.Errorf("encode computer_foreground payload: %w", err)
	}
	item, err := s.inbox.CreateItem(ctx, bot.CreateInboxItemInput{
		Kind:      bot.InboxKindComputerForeground,
		BotID:     execCtx.BotID,
		SessionID: execCtx.SessionID,
		RunID:     execCtx.RunID,
		Title:     fmt.Sprintf("Approve computer action on %s", appName),
		Summary:   summary,
		Payload:   payloadRaw,
	})
	if err != nil {
		return false, nil, "", err
	}
	id := item.ID
	return false, &id, decision.Reason, nil
}

func (s *ComputerService) translateRPCError(err error, action string, extraSecrets []string) error {
	var appErr errno.ErrNo
	if errors.As(err, &appErr) {
		appErr.Message = sanitizeText(s.redactor, appErr.Message, extraSecrets)
		return appErr
	}
	msg := sanitizeText(s.redactor, err.Error(), extraSecrets)
	upper := strings.ToUpper(msg)
	if strings.Contains(upper, "HARD_BLOCKED_L3") || strings.Contains(upper, "OS_SECURITY_PROMPT") {
		return errno.HardBlockedL3.WithMessage(msg).WithDetails(map[string]string{"action": action})
	}
	if strings.Contains(upper, "COMPUTER_DANGEROUS_HOTKEY_BLOCKED") {
		return errno.HardBlockedL3.WithMessage(msg).WithDetails(map[string]string{
			"action":      action,
			"reason_code": "COMPUTER_DANGEROUS_HOTKEY_BLOCKED",
		})
	}
	return errno.BrowserDriverError.WithMessage(msg).WithDetails(map[string]string{
		"action":      action,
		"reason_code": "COMPUTER_DRIVER_ERROR",
	})
}

func (s *ComputerService) recordAudit(
	execCtx ComputerExecutionContext,
	method, action, hostID, outcome string,
	err error,
	args json.RawMessage,
	extraSecrets ...string,
) {
	entry := ComputerAuditEntry{
		At:         s.clock().UTC().Format("2006-01-02T15:04:05.000Z"),
		CallerKey:  execCtx.CallerKey,
		BotID:      execCtx.BotID,
		Method:     method,
		Action:     action,
		HostID:     hostID,
		Outcome:    outcome,
		ArgsDigest: args,
	}
	if err != nil {
		e := errno.FromError(err)
		entry.ErrorCode = e.Key
		entry.Detail = e.Message
	}
	s.auditLog.Record(entry, extraSecrets...)
}

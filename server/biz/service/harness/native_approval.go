package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/uuid"

	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// NewInboxInteractiveApprover constructs a Fail-Closed interactive HITL approver
// backed by InboxService and AskWaiterRegistry. When a tool call receives an
// ActionAsk verdict from permission.Engine, this approver pre-registers the
// waiter before persisting the pending `cmd` Inbox item (preventing lost
// wakeups) and blocks until the user explicitly approves or rejects it.
func NewInboxInteractiveApprover(
	inbox *botsvc.InboxService,
	waiters *botsvc.AskWaiterRegistry,
) func(ctx context.Context, req ApprovalRequest) (ApprovalDecision, error) {
	return func(ctx context.Context, req ApprovalRequest) (ApprovalDecision, error) {
		if inbox == nil || waiters == nil {
			return ApprovalDecision{Approved: false, Reason: "Interactive approval inbox is not configured."}, nil
		}
		cmdText, payload, err := buildCmdInboxPayload(req)
		if err != nil {
			return ApprovalDecision{Approved: false, Reason: err.Error()}, nil
		}
		itemID, err := constants.NewPrefixedID(constants.PrefixInboxItem)
		if err != nil {
			return ApprovalDecision{Approved: false, Reason: "Failed to allocate approval request ID: " + err.Error()}, nil
		}
		ch := waiters.Register(itemID)
		defer waiters.Discard(itemID)

		sessID := req.SessionID
		runID := req.RunID
		callID := req.RequestID
		if _, err := inbox.CreateItem(ctx, botsvc.CreateInboxItemInput{
			ID:        itemID,
			Kind:      botsvc.InboxKindCmd,
			BotID:     req.BotID,
			SessionID: &sessID,
			RunID:     &runID,
			CallID:    &callID,
			Title:     fmt.Sprintf("Approve %s", req.ToolName),
			Summary:   cmdText,
			Payload:   payload,
		}); err != nil {
			return ApprovalDecision{Approved: false, Reason: "Failed to persist approval request: " + err.Error()}, nil
		}
		return waitInboxApprovalDecision(ctx, ch)
	}
}

func buildCmdInboxPayload(req ApprovalRequest) (string, json.RawMessage, error) {
	cmdText := extractApprovalCommandText(req)
	commandOrArgs := req.RawArguments
	trimmedArgs := strings.TrimSpace(string(commandOrArgs))
	if len(trimmedArgs) == 0 || trimmedArgs[0] != '{' || !json.Valid(commandOrArgs) {
		encoded, err := json.Marshal(cmdText)
		if err != nil {
			return "", nil, fmt.Errorf("failed to encode approval command: %w", err)
		}
		commandOrArgs = json.RawMessage(encoded)
	}
	targetPaths := permission.CollectPaths(req.Arguments, permission.RiskMetadata{})
	if targetPaths == nil {
		targetPaths = []string{}
	}
	var cwdPtr *string
	if trimmedCWD := strings.TrimSpace(req.CWD); trimmedCWD != "" {
		cwdPtr = &trimmedCWD
	}
	payload, err := json.Marshal(struct {
		Tool          string          `json:"tool"`
		CommandOrArgs json.RawMessage `json:"command_or_args"`
		CWD           *string         `json:"cwd,omitempty"`
		RiskLevel     string          `json:"risk_level"`
		TargetPaths   []string        `json:"target_paths"`
	}{
		Tool:          req.ToolName,
		CommandOrArgs: commandOrArgs,
		CWD:           cwdPtr,
		RiskLevel:     string(permission.RiskL2),
		TargetPaths:   targetPaths,
	})
	if err != nil {
		return "", nil, fmt.Errorf("failed to encode approval payload: %w", err)
	}
	return cmdText, json.RawMessage(payload), nil
}

func waitInboxApprovalDecision(ctx context.Context, ch <-chan *botsvc.InboxResolutionResult) (ApprovalDecision, error) {
	select {
	case res := <-ch:
		if res != nil && res.Outcome == botsvc.InboxOutcomeApproved {
			return ApprovalDecision{Approved: true, Reason: "Approved via Inbox."}, nil
		}
		reason := "Denied by user."
		if res != nil && res.Outcome != "" {
			reason = fmt.Sprintf("Approval %s.", res.Outcome)
		}
		return ApprovalDecision{Approved: false, Reason: reason}, nil
	case <-ctx.Done():
		return ApprovalDecision{Approved: false, Reason: "Approval cancelled before user response."}, nil
	}
}

// buildNativeApprovalHook adapts Ello's permission.Engine and ApprovalBridge into
// pkg/agent's ApprovalHook while strictly preserving permission.ToolInputFromJSON
// case-variant shadowing and JSON null L3 defenses and Fail-Closed HITL behavior.
// Even when req.Approval is nil, every non-internal tool invocation is evaluated
// through permission.Engine so L3 rules are never bypassed and L2 actions fail closed.
func buildNativeApprovalHook(req RunRequest, redactor *eventbus.SecretRedactor) agent.ApprovalHook {
	bridge := req.Approval
	hasExternalBridge := bridge != nil
	if !hasExternalBridge {
		roots := req.Boundary.Roots
		if len(roots) == 0 && req.Boundary.CWD != "" {
			roots = []string{req.Boundary.CWD}
		}
		bridge = &PermissionApprovalBridge{
			Engine: permission.NewEngine(nil, nil),
			Policy: permission.Policy{
				CWD:             req.Boundary.CWD,
				AllowedRoots:    roots,
				AllowFullAccess: req.Boundary.AllowFullAccess,
			},
		}
	}
	return agent.ApprovalHookFunc(func(ctx context.Context, areq agent.ApprovalRequest) (agent.ApprovalDecision, error) {
		if isInternalControlTool(areq.ToolName) {
			return agent.ApprovalDecision{Action: agent.ApprovalAllow}, nil
		}
		requestID := "apr_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
		toolInput := permission.ToolInputFromJSON(areq.Arguments)
		rawArgs := json.RawMessage(`{}`)
		if len(areq.Arguments) > 0 && json.Valid(areq.Arguments) {
			rawArgs = areq.Arguments
		}
		approvalReq := ApprovalRequest{
			RequestID:      requestID,
			RunID:          req.RunID,
			SessionID:      req.SessionID,
			BotID:          req.BotID,
			HarnessID:      session.HarnessNative,
			ToolName:       areq.ToolName,
			Arguments:      toolInput,
			RawArguments:   rawArgs,
			PermissionMode: req.PermissionMode,
			CWD:            req.Boundary.CWD,
		}
		if pre, handled := precheckPermissionBridge(ctx, bridge, approvalReq); handled {
			if pre.Approved {
				return agent.ApprovalDecision{Action: agent.ApprovalAllow}, nil
			}
			return agent.ApprovalDecision{
				Action: agent.ApprovalDeny,
				Reason: redactor.RedactText(pre.Reason),
			}, nil
		}
		if !hasExternalBridge {
			return agent.ApprovalDecision{
				Action: agent.ApprovalDeny,
				Reason: "Tool execution denied: no interactive approval bridge configured.",
			}, nil
		}

		emitEvent(req, session.EventApprovalRequested, approvalRequestedEventPayload{
			RequestID: requestID,
			ToolName:  areq.ToolName,
			Arguments: session.RedactEventPayload(redactor, rawArgs),
		})
		return resolveInteractiveApproval(ctx, req, approvalReq, redactor)
	})
}

func resolveInteractiveApproval(
	ctx context.Context,
	req RunRequest,
	approvalReq ApprovalRequest,
	redactor *eventbus.SecretRedactor,
) (agent.ApprovalDecision, error) {
	dec, err := req.Approval.Decide(ctx, approvalReq)
	if err != nil {
		reason := redactor.RedactText(err.Error())
		emitEvent(req, session.EventApprovalResolved, approvalResolvedEventPayload{
			RequestID: approvalReq.RequestID,
			Approved:  false,
			Reason:    reason,
		})
		return agent.ApprovalDecision{Action: agent.ApprovalDeny, Reason: reason}, nil
	}
	emitEvent(req, session.EventApprovalResolved, approvalResolvedEventPayload{
		RequestID: approvalReq.RequestID,
		Approved:  dec.Approved,
		Reason:    redactor.RedactText(dec.Reason),
	})
	if !dec.Approved {
		reason := strings.TrimSpace(dec.Reason)
		if reason == "" {
			reason = "Tool execution denied by approval policy."
		}
		return agent.ApprovalDecision{Action: agent.ApprovalDeny, Reason: redactor.RedactText(reason)}, nil
	}
	if len(dec.ModifiedArguments) > 0 {
		return agent.ApprovalDecision{
			Action:            agent.ApprovalModify,
			ModifiedArguments: dec.ModifiedArguments,
		}, nil
	}
	return agent.ApprovalDecision{Action: agent.ApprovalAllow}, nil
}

func precheckPermissionBridge(ctx context.Context, bridge ApprovalBridge, req ApprovalRequest) (ApprovalDecision, bool) {
	pb, ok := bridge.(*PermissionApprovalBridge)
	if !ok || pb == nil || pb.Engine == nil {
		return ApprovalDecision{}, false
	}
	policy := pb.Policy
	if policy.CWD == "" && req.CWD != "" {
		policy.CWD = req.CWD
	}
	if len(policy.AllowedRoots) == 0 && req.CWD != "" {
		policy.AllowedRoots = []string{req.CWD}
	}
	decision, err := pb.Engine.Decide(ctx, policy, req.PermissionMode, req.ToolName, req.Arguments, nil, "")
	if err != nil {
		return ApprovalDecision{Approved: false, Reason: err.Error()}, true
	}
	switch decision.Action {
	case permission.ActionAllow:
		return ApprovalDecision{Approved: true}, true
	case permission.ActionHardBlockedL3, permission.ActionDeny:
		return ApprovalDecision{Approved: false, Reason: decision.Reason}, true
	case permission.ActionAsk:
		return ApprovalDecision{}, false
	default:
		return ApprovalDecision{Approved: false, Reason: decision.Reason}, true
	}
}

func isInternalControlTool(toolName string) bool {
	switch strings.ToLower(strings.TrimSpace(toolName)) {
	case "ask_user", "item_read", "item_create", "item_update", "item_comment", "spawn_subagent":
		return true
	default:
		return false
	}
}

func extractApprovalCommandText(req ApprovalRequest) string {
	if cmd, ok := req.Arguments.StringField("command"); ok && strings.TrimSpace(cmd) != "" {
		return strings.TrimSpace(cmd)
	}
	if p, ok := req.Arguments.StringField("file_path"); ok && strings.TrimSpace(p) != "" {
		return req.ToolName + " " + strings.TrimSpace(p)
	}
	if p, ok := req.Arguments.StringField("path"); ok && strings.TrimSpace(p) != "" {
		return req.ToolName + " " + strings.TrimSpace(p)
	}
	return req.ToolName
}

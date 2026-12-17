package harness

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"

	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

type acpPermissionRequestParams struct {
	RequestID json.RawMessage `json:"requestId"`
	ToolCall  json.RawMessage `json:"toolCall"`
}

type acpPermissionToolCall struct {
	ToolCallID json.RawMessage `json:"toolCallId"`
	Title      json.RawMessage `json:"title"`
	Kind       json.RawMessage `json:"kind"`
	RawInput   json.RawMessage `json:"rawInput"`
}

type acpPermissionOutcome struct {
	Outcome  string `json:"outcome"`
	OptionID string `json:"optionId,omitempty"`
}

type acpPermissionResponse struct {
	Outcome acpPermissionOutcome `json:"outcome"`
}

type agyHandle struct {
	runID         string
	adapter       *AgyAdapter
	poolKey       ACPPoolKey
	client        *AgyACPClient
	req           RunRequest
	redactor      *eventbus.SecretRedactor
	contextWindow int64

	mu           sync.Mutex
	acpSessionID string
	textChunks   []string
	thinkingText []string
	cancelled    bool
	outcome      session.RunOutcome
	waitErr      error
	done         chan struct{}
}

// RunID returns the active run identifier.
func (h *agyHandle) RunID() string { return h.runID }

// PID returns the OS process ID of the pooled ACP subprocess.
func (h *agyHandle) PID() int { return h.client.PID() }

// Steer reports false because AGY ACP does not support mid-turn steering.
func (h *agyHandle) Steer(_ context.Context, _ session.RunInputItem) (bool, error) {
	return false, nil
}

// Cancel sends an ACP session/cancel notification for the active turn.
func (h *agyHandle) Cancel(_ context.Context) error {
	h.mu.Lock()
	h.cancelled = true
	sid := h.acpSessionID
	h.mu.Unlock()
	if sid != "" {
		return h.client.CancelSession(sid)
	}
	return nil
}

// ForceKill marks the pooled ACP client unhealthy and terminates its process tree.
func (h *agyHandle) ForceKill(_ context.Context) error {
	h.mu.Lock()
	h.cancelled = true
	h.mu.Unlock()
	h.client.MarkUnhealthy()
	return h.client.Close()
}

// Wait blocks until the AGY run finishes or ctx is cancelled.
func (h *agyHandle) Wait(ctx context.Context) (session.RunOutcome, error) {
	select {
	case <-h.done:
		return h.outcome, h.waitErr
	case <-ctx.Done():
		_ = h.Cancel(context.WithoutCancel(ctx))
		<-h.done
		return h.outcome, ctx.Err()
	}
}

func (h *agyHandle) execute(ctx context.Context) {
	defer close(h.done)
	defer h.adapter.Pool.Release(h.poolKey, h.client)

	sid, err := h.openOrResumeSession(ctx)
	if err != nil {
		if ctx.Err() != nil && h.client.IsHealthy() {
			h.outcome = session.RunOutcome{
				Status:        session.RunStatusCancelled,
				AssistantText: h.joinedText(),
			}
			return
		}
		h.client.MarkUnhealthy()
		h.finishError(err)
		return
	}
	h.mu.Lock()
	h.acpSessionID = sid
	h.mu.Unlock()

	h.client.RegisterSessionRoutes(sid, h.handleNotification, h.handleACPApproval)
	defer h.client.UnregisterSessionRoutes(sid)

	prompt := RenderRunInputs(h.req.Inputs)
	if h.req.HandoffMarkdown != "" {
		prompt = strings.TrimSpace(h.req.HandoffMarkdown + "\n\n" + prompt)
	}
	res, err := h.client.Prompt(ctx, sid, prompt)
	if err != nil {
		h.mu.Lock()
		cancelled := h.cancelled
		h.mu.Unlock()
		if cancelled || ctx.Err() != nil {
			// Notify ACP to cancel only this session turn without killing the shared process.
			if !cancelled {
				_ = h.client.CancelSession(sid)
			}
			h.outcome = session.RunOutcome{
				Status:        session.RunStatusCancelled,
				AssistantText: h.joinedText(),
				HarnessRef:    strPtr(sid),
			}
			return
		}
		h.client.MarkUnhealthy()
		h.finishError(err)
		return
	}
	h.finishSuccess(sid, res)
}

// openOrResumeSession prefers resuming an existing ACP session via
// `session/load` when HarnessRef is provided, falling back to `session/new`
// when resumption is unavailable, and then applies requested model and effort
// selections before the prompt turn executes.
func (h *agyHandle) openOrResumeSession(ctx context.Context) (string, error) {
	if h.req.HarnessRef != nil && strings.TrimSpace(*h.req.HarnessRef) != "" {
		ref := strings.TrimSpace(*h.req.HarnessRef)
		if cfgOpts, err := h.client.LoadSession(ctx, ref, h.req.Boundary.CWD); err == nil {
			if cfgErr := h.applySessionConfig(ctx, ref, cfgOpts); cfgErr != nil {
				return "", cfgErr
			}
			return ref, nil
		}
	}
	sessRes, err := h.client.NewSession(ctx, h.req.Boundary.CWD, h.req.Model)
	if err != nil {
		return "", err
	}
	if cfgErr := h.applySessionConfig(ctx, sessRes.SessionID, sessRes.ConfigOptions); cfgErr != nil {
		return "", cfgErr
	}
	return sessRes.SessionID, nil
}

// applySessionConfig applies requested model selection first and then effort
// (`thought_level`). Ordering is significant: switching models on ACP returns
// an updated configOptions list whose allowed `thought_level` values may narrow
// for the newly chosen model family.
func (h *agyHandle) applySessionConfig(ctx context.Context, sessionID string, configOpts []ACPConfigOption) error {
	requestedModel := strings.TrimSpace(h.req.Model)
	if requestedModel != "" {
		updated, err := h.applyModelConfig(ctx, sessionID, requestedModel, configOpts)
		if err != nil {
			return err
		}
		if len(updated) > 0 {
			configOpts = updated
		}
	}
	requestedEffort := strings.TrimSpace(h.req.Effort)
	if requestedEffort != "" {
		if err := h.applyEffortConfig(ctx, sessionID, requestedEffort, configOpts); err != nil {
			return err
		}
	}
	return nil
}

// applyModelConfig selects requestedModel using `session/set_config_option`
// when the server advertises a `model` config option, skipping the RPC when
// the option is already set or the requested value is not advertised. When no
// `model` config option exists, it falls back to `session/set_model`. JSON-RPC
// -32601 (Method Not Found) degrades gracefully for older ACP builds.
func (h *agyHandle) applyModelConfig(
	ctx context.Context,
	sessionID string,
	requestedModel string,
	configOpts []ACPConfigOption,
) ([]ACPConfigOption, error) {
	if modelOpt, ok := findACPConfigOption(configOpts, "model"); ok {
		val, allowed := matchACPConfigChoice(modelOpt, requestedModel)
		if !allowed {
			return nil, nil
		}
		if strings.EqualFold(strings.TrimSpace(modelOpt.CurrentValue), val) {
			return nil, nil
		}
		updated, err := h.client.SetConfigOption(ctx, sessionID, modelOpt.ID, val)
		if err != nil && !isRPCMethodNotFound(err) {
			return nil, err
		}
		return updated, nil
	}
	if err := h.client.SetModel(ctx, sessionID, requestedModel); err != nil && !isRPCMethodNotFound(err) {
		return nil, err
	}
	return nil, nil
}

// applyEffortConfig applies requestedEffort to the ACP `thought_level` config
// option when present and supported by the active model. Unsupported effort
// values and JSON-RPC -32601 (Method Not Found) are ignored without failing
// the run so models without effort tiers still execute cleanly.
func (h *agyHandle) applyEffortConfig(
	ctx context.Context,
	sessionID string,
	requestedEffort string,
	configOpts []ACPConfigOption,
) error {
	effortOpt, ok := findACPConfigOption(configOpts, "thought_level")
	if !ok {
		return nil
	}
	val, allowed := matchACPConfigChoice(effortOpt, requestedEffort)
	if !allowed {
		return nil
	}
	if strings.EqualFold(strings.TrimSpace(effortOpt.CurrentValue), val) {
		return nil
	}
	_, err := h.client.SetConfigOption(ctx, sessionID, effortOpt.ID, val)
	if err != nil && !isRPCMethodNotFound(err) {
		return err
	}
	return nil
}

// findACPConfigOption locates a config option by matching either its semantic
// Category or its explicit ID case-insensitively.
func findACPConfigOption(opts []ACPConfigOption, categoryOrID string) (ACPConfigOption, bool) {
	for _, opt := range opts {
		if strings.EqualFold(strings.TrimSpace(opt.Category), categoryOrID) ||
			strings.EqualFold(strings.TrimSpace(opt.ID), categoryOrID) {
			return opt, true
		}
	}
	return ACPConfigOption{}, false
}

// matchACPConfigChoice resolves desired against opt's flattened choices,
// preferring exact match before case-insensitive match. When opt advertises no
// fixed choice list, any non-empty desired value is passed through unchanged.
func matchACPConfigChoice(opt ACPConfigOption, desired string) (string, bool) {
	target := strings.TrimSpace(desired)
	if target == "" {
		return "", false
	}
	choices := opt.FlatChoices()
	if len(choices) == 0 {
		return target, true
	}
	for _, ch := range choices {
		if strings.TrimSpace(ch.Value) == target {
			return strings.TrimSpace(ch.Value), true
		}
	}
	for _, ch := range choices {
		if strings.EqualFold(strings.TrimSpace(ch.Value), target) {
			return strings.TrimSpace(ch.Value), true
		}
	}
	return "", false
}

// isRPCMethodNotFound reports whether err wraps a JSON-RPC 2.0 -32601 Method
// Not Found error returned by ACP servers that omit optional config RPCs.
func isRPCMethodNotFound(err error) bool {
	var rpcErr *JSONRPCError
	return errors.As(err, &rpcErr) && rpcErr.Code == -32601
}

func (h *agyHandle) handleNotification(n ACPNotification) {
	upd := ParseAgyACPUpdate(n.Params)
	switch upd.Kind {
	case "agent_message_chunk", "text_delta":
		if upd.Text != "" {
			h.mu.Lock()
			h.textChunks = append(h.textChunks, upd.Text)
			h.mu.Unlock()
			emitEvent(h.req, session.EventTextDelta, deltaEventPayload{Delta: upd.Text})
		}
	case "agent_thought_chunk", "thinking_delta":
		if upd.Text != "" {
			h.mu.Lock()
			h.thinkingText = append(h.thinkingText, upd.Text)
			h.mu.Unlock()
			emitEvent(h.req, session.EventThinkingDelta, deltaEventPayload{Delta: upd.Text})
		}
	case "tool_call":
		emitEvent(h.req, session.EventToolStarted, toolStartedEventPayload{
			CallID:       upd.ToolID,
			Name:         upd.ToolName,
			DisplayTitle: upd.ToolName,
			Arguments:    redactRawJSON(h.redactor, upd.RawInput),
		})
	case "tool_call_update":
		if upd.Status == "completed" || upd.Status == "failed" || upd.Status == "error" {
			outStatus := "ok"
			if upd.Status != "completed" {
				outStatus = "failed"
			}
			emitEvent(h.req, session.EventToolFinished, toolFinishedEventPayload{
				CallID:  upd.ToolID,
				Name:    upd.ToolName,
				Outcome: outStatus,
				Output:  redactRawJSON(h.redactor, upd.RawOutput),
			})
		}
	}
}

func (h *agyHandle) handleACPApproval(ctx context.Context, method string, rawParams json.RawMessage) (any, *JSONRPCError) {
	if method != "session/request_permission" {
		return acpPermissionResponse{Outcome: acpPermissionOutcome{Outcome: "cancelled"}}, nil
	}
	var params acpPermissionRequestParams
	if isJSONObject(rawParams) {
		_ = json.Unmarshal(rawParams, &params)
	}
	var toolCall acpPermissionToolCall
	if isJSONObject(params.ToolCall) {
		_ = json.Unmarshal(params.ToolCall, &toolCall)
	}
	tcID, _ := extractStrictJSONString(toolCall.ToolCallID)
	reqIDRaw, _ := extractStrictJSONString(params.RequestID)
	reqID := firstNonEmpty(tcID, reqIDRaw, "acp_perm")

	title, _ := extractStrictJSONString(toolCall.Title)
	kind, _ := extractStrictJSONString(toolCall.Kind)
	toolName := firstNonEmpty(title, kind, "tool")
	rawArgs := normalizeJSONObjectRaw(toolCall.RawInput)

	emitEvent(h.req, session.EventApprovalRequested, approvalRequestedEventPayload{
		RequestID: reqID,
		ToolName:  toolName,
		Arguments: normalizeJSONObjectRaw(redactRawJSON(h.redactor, rawArgs)),
	})
	decision := ApprovalDecision{Approved: false, Reason: "No approval bridge configured."}
	if h.req.Approval != nil {
		if dec, err := h.req.Approval.Decide(ctx, ApprovalRequest{
			RequestID:      reqID,
			RunID:          h.req.RunID,
			SessionID:      h.req.SessionID,
			BotID:          h.req.BotID,
			HarnessID:      session.HarnessAgy,
			ToolName:       toolName,
			Arguments:      permission.ToolInputFromJSON(rawArgs),
			RawArguments:   rawArgs,
			PermissionMode: h.req.PermissionMode,
			CWD:            h.req.Boundary.CWD,
		}); err == nil {
			decision = dec
		}
	}
	emitEvent(h.req, session.EventApprovalResolved, approvalResolvedEventPayload{
		RequestID: reqID,
		Approved:  decision.Approved,
		Reason:    decision.Reason,
	})
	if decision.Approved {
		return acpPermissionResponse{
			Outcome: acpPermissionOutcome{Outcome: "selected", OptionID: "allow_once"},
		}, nil
	}
	return acpPermissionResponse{Outcome: acpPermissionOutcome{Outcome: "cancelled"}}, nil
}

func (h *agyHandle) finishSuccess(sid string, res ACPPromptResult) {
	var usage *session.RunUsage
	if res.Usage != nil {
		usage = &session.RunUsage{
			InputTokens:     parsePositiveJSONInt64(res.Usage.InputTokens, res.Usage.InputTokensSnake),
			OutputTokens:    parsePositiveJSONInt64(res.Usage.OutputTokens, res.Usage.OutputTokensSnake),
			CacheReadTokens: parsePositiveJSONInt64(res.Usage.CacheReadTokens, res.Usage.CacheReadTokensSnake),
		}
		total := usage.InputTokens + usage.OutputTokens
		emitEvent(h.req, session.EventContextUpdated, contextUpdatedEventPayload{
			Tokens: total,
			Window: h.contextWindow,
		})
	}
	text := h.joinedText()
	if text == "" && res.Text != "" {
		text = res.Text
		emitEvent(h.req, session.EventTextDelta, deltaEventPayload{Delta: res.Text})
	}
	var ctxTok int64
	if usage != nil {
		ctxTok = usage.InputTokens + usage.OutputTokens
	}
	h.outcome = session.RunOutcome{
		Status:        session.RunStatusCompleted,
		AssistantText: text,
		HarnessRef:    strPtr(sid),
		Usage:         usage,
		ContextTokens: ctxTok,
		ContextWindow: h.contextWindow,
	}
}

func (h *agyHandle) finishError(err error) {
	combined := strings.TrimSpace(h.redactor.RedactText(err.Error() + " " + h.client.StderrText()))
	classified := h.adapter.classifyAndMaybeTrip(combined, err)
	code := extractErrKey(classified)
	msg := h.redactor.RedactText(classified.Error())
	emitEvent(h.req, session.EventError, errorEventPayload{
		Code:    code,
		Message: msg,
	})
	h.outcome = session.RunOutcome{
		Status:        session.RunStatusFailed,
		AssistantText: h.joinedText(),
		HarnessRef:    strPtr(h.acpSessionID),
		ErrorCode:     &code,
		ErrorMessage:  &msg,
	}
}

func (h *agyHandle) joinedText() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return strings.Join(h.textChunks, "")
}

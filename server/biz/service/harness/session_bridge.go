package harness

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/LunaY77/ello/server/biz/service/harness/agy"
	"github.com/LunaY77/ello/server/biz/service/harness/core"
	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/tracer"
)

const maxRunErrorDescBytes = 512

// SessionRunnerBridge adapts Registry to session.RunnerPort so session.RunScheduler
// can execute runs through Claude, Codex, AGY, or Native runners without circular imports.
type SessionRunnerBridge struct {
	Registry   *Registry
	Approval   core.ApprovalBridge
	Redactor   *eventbus.SecretRedactor
	EnvBuilder core.RunEnvBuilder
}

type bridgedRunHandle struct {
	inner     core.RunHandle
	harnessID sse.HarnessID
	modelID   string
	once      sync.Once
	cleanup   func()

	runSpan  trace.Span
	runSC    trace.SpanContext
	parentSC trace.SpanContext
	otelSink *core.OTelEventSink
	policy   tracer.ContentPolicy
	spanOnce sync.Once
}

func (h *bridgedRunHandle) runCleanup() {
	if h.cleanup != nil {
		h.once.Do(h.cleanup)
	}
}

// RunSpanContext returns the active OpenTelemetry SpanContext of the bridged
// `ello.run` span so RunScheduler can persist runs.trace_id in SQLite.
func (h *bridgedRunHandle) RunSpanContext() trace.SpanContext {
	if h == nil {
		return trace.SpanContext{}
	}
	return h.runSC
}

// ParentSpanContext returns the parent OpenTelemetry SpanContext from which
// the `ello.run` span was created.
func (h *bridgedRunHandle) ParentSpanContext() trace.SpanContext {
	if h == nil {
		return trace.SpanContext{}
	}
	return h.parentSC
}

// RunID delegates to the wrapped RunHandle.
func (h *bridgedRunHandle) RunID() string { return h.inner.RunID() }

// PID delegates to the wrapped RunHandle.
func (h *bridgedRunHandle) PID() int { return h.inner.PID() }

// Steer delegates live steering to the wrapped RunHandle.
func (h *bridgedRunHandle) Steer(ctx context.Context, item scheduler.RunInputItem) (bool, error) {
	return h.inner.Steer(ctx, item)
}

// Cancel revokes per-run credentials immediately and requests cooperative cancellation.
func (h *bridgedRunHandle) Cancel(ctx context.Context) error {
	err := h.inner.Cancel(ctx)
	h.runCleanup()
	return err
}

// ForceKill terminates the wrapped RunHandle and revokes per-run credentials once.
func (h *bridgedRunHandle) ForceKill(ctx context.Context) error {
	defer h.runCleanup()
	return h.inner.ForceKill(ctx)
}

// Wait awaits run completion on the wrapped RunHandle, backfills reference cost
// estimates if needed, finalizes the run-level OpenTelemetry span (`ello.run`)
// and any unclosed tool child spans, and revokes per-run credentials once
// unless the wrapped adapter retains bridge token ownership across idle turns.
func (h *bridgedRunHandle) Wait(ctx context.Context) (scheduler.RunOutcome, error) {
	retainsToken := false
	if retainer, ok := h.inner.(core.BridgeTokenRetainer); ok && retainer.RetainsBridgeToken() {
		retainsToken = true
	}
	if !retainsToken {
		defer h.runCleanup()
	}
	out, err := h.inner.Wait(ctx)
	if out.Usage != nil && strings.TrimSpace(out.Usage.Model) == "" && strings.TrimSpace(h.modelID) != "" {
		out.Usage.Model = strings.TrimSpace(h.modelID)
	}
	if out.CostUSDEst == 0 && out.Usage != nil {
		out.CostUSDEst, out.CacheSavingsUSDEst = core.EstimateRunCostUSD(h.harnessID, h.modelID, out.Usage)
	}
	h.finishRunSpan(out, err)
	return out, err
}

func (h *bridgedRunHandle) finishRunSpan(out scheduler.RunOutcome, waitErr error) {
	h.spanOnce.Do(func() {
		errSummary := summarizeRunError(out, waitErr)
		if h.otelSink != nil {
			h.otelSink.CloseOpenTools(errSummary)
		}
		if h.runSpan == nil {
			return
		}
		defer h.runSpan.End()
		if !h.runSpan.IsRecording() {
			return
		}
		emittedChildUsage := false
		if reporter, ok := h.inner.(core.GenerationUsageReporter); ok && reporter.EmittedGenerationUsage() {
			emittedChildUsage = true
		}
		attrs := make([]attribute.KeyValue, 0, 8)
		if h.policy != tracer.ContentPolicyNone {
			resolvedModel := strings.TrimSpace(h.modelID)
			if out.Usage != nil && strings.TrimSpace(out.Usage.Model) != "" {
				resolvedModel = strings.TrimSpace(out.Usage.Model)
			}
			if resolvedModel != "" {
				attrs = append(attrs, attribute.String(core.AttrGenAIRequestModel, resolvedModel))
			}
			// Skip writing aggregate usage/cost onto the parent `ello.run` span
			// when per-turn `ello.generation` child spans already reported them,
			// preventing 2x aggregation in Langfuse.
			if !emittedChildUsage {
				if out.Usage != nil {
					attrs = append(attrs,
						attribute.Int64(core.AttrGenAIUsageInputTokens, out.Usage.InputTokens),
						attribute.Int64(core.AttrGenAIUsageOutputTokens, out.Usage.OutputTokens),
					)
					if usageJSON := core.MarshalUsageDetailsJSON(out.Usage); usageJSON != "" {
						attrs = append(attrs, attribute.String(core.AttrLangfuseUsageDetails, usageJSON))
					}
				}
				if costJSON := core.MarshalCostDetailsJSON(out.CostUSDEst); costJSON != "" {
					attrs = append(attrs, attribute.String(core.AttrLangfuseCostDetails, costJSON))
				}
			}
		}
		if h.policy == tracer.ContentPolicyFull && strings.TrimSpace(out.AssistantText) != "" {
			attrs = append(attrs, attribute.String(
				core.AttrLangfuseObservationOutput,
				tracer.RedactSpanText(out.AssistantText),
			))
		}
		if len(attrs) > 0 {
			h.runSpan.SetAttributes(attrs...)
		}
		if out.ErrorCode != nil && strings.TrimSpace(*out.ErrorCode) != "" {
			tracer.AttachErrorCodeAttributes(h.runSpan, strings.TrimSpace(*out.ErrorCode), errno.Diagnosis{
				Stage:    errno.StageHarnessExec,
				Provider: string(h.harnessID),
			})
		}
		if waitErr != nil {
			tracer.RecordRedactedError(h.runSpan, waitErr)
		}
		if errSummary != "" {
			h.runSpan.SetStatus(codes.Error, tracer.RedactSpanText(errSummary, maxRunErrorDescBytes))
		}
	})
}

func summarizeRunError(out scheduler.RunOutcome, waitErr error) string {
	failedStatus := out.Status == scheduler.RunStatusFailed ||
		out.Status == scheduler.RunStatusCancelled ||
		out.Status == scheduler.RunStatusInterrupted
	if waitErr == nil && !failedStatus {
		return ""
	}
	if out.ErrorMessage != nil && strings.TrimSpace(*out.ErrorMessage) != "" {
		return strings.TrimSpace(*out.ErrorMessage)
	}
	if waitErr != nil {
		return strings.TrimSpace(waitErr.Error())
	}
	if out.ErrorCode != nil && strings.TrimSpace(*out.ErrorCode) != "" {
		return strings.TrimSpace(*out.ErrorCode)
	}
	return string(out.Status)
}

// AGYUsesFallbackHostContext reports whether the registered AGY adapter
// observed an ACP peer requiring `<ello_host_context>` first-turn fallback.
func (b *SessionRunnerBridge) AGYUsesFallbackHostContext(ctx context.Context) bool {
	if b == nil || b.Registry == nil {
		return false
	}
	adapter, err := b.Registry.Get(sse.HarnessAgy)
	if err != nil {
		return false
	}
	if agyAdapter, ok := adapter.(*agy.Adapter); ok {
		return agyAdapter.UsesFallbackHostContext(ctx)
	}
	return false
}

// PreApproveResume records an approved cold-resume action on the underlying
// PermissionApprovalBridge before spawning an `approval_resume` run.
func (b *SessionRunnerBridge) PreApproveResume(
	sessionID, toolName string,
	rawCommandOrArgs json.RawMessage,
	cwd string,
	roots []string,
	rememberScope string,
) {
	if b == nil {
		return
	}
	pb, ok := b.Approval.(*core.PermissionApprovalBridge)
	if !ok || pb == nil {
		return
	}
	var ti permission.ToolInput
	if len(rawCommandOrArgs) > 0 {
		var cmdStr string
		if json.Unmarshal(rawCommandOrArgs, &cmdStr) == nil && cmdStr != "" {
			ti = permission.NewCommandInput(cmdStr)
		} else {
			ti = permission.ToolInputFromJSON(rawCommandOrArgs)
		}
	}
	pb.PreApproveResume(sessionID, toolName, ti, cwd, roots, rememberScope)
}

// Capabilities exposes session.RunnerCapabilities for harnessID.
func (b *SessionRunnerBridge) Capabilities(harnessID sse.HarnessID) scheduler.RunnerCapabilities {
	if b == nil || b.Registry == nil {
		return scheduler.RunnerCapabilities{}
	}
	adapter, err := b.Registry.Get(harnessID)
	if err != nil {
		return scheduler.RunnerCapabilities{}
	}
	caps := adapter.Capabilities()
	return scheduler.RunnerCapabilities{
		LiveSteer:           caps.LiveSteer,
		NativeRewindAnyNode: caps.NativeRewindAnyNode,
		NativeForkAtHead:    caps.NativeForkAtHead,
		NativeCompact:       caps.NativeCompact,
	}
}

// StartRun adapts session.RunExecRequest into core.RunRequest — opening the
// unified run-level OpenTelemetry agent span (`ello.run`), wrapping EventSink
// with OTelEventSink for TTFT and tool child spans, forwarding resolved prompt
// and execution boundary settings — and launches the target adapter.
func (b *SessionRunnerBridge) StartRun(ctx context.Context, req scheduler.RunExecRequest) (scheduler.RunHandle, error) {
	if b == nil || b.Registry == nil {
		return nil, errno.ServiceUnavailable.WithMessage("Harness registry is not configured.")
	}
	adapter, err := b.Registry.Get(req.HarnessID)
	if err != nil {
		return nil, err
	}

	policy := tracer.CurrentContentPolicy()
	parentSC := trace.SpanContextFromContext(ctx)
	runSpanCtx, runSpan := tracer.StartSpan(ctx, "ello.run", buildRunStartAttrs(req, policy)...)
	runSC := trace.SpanContextFromContext(runSpanCtx)

	redactor := core.DefaultRedactor(b.Redactor)
	var baseSink core.EventSink
	if req.EventBus != nil {
		baseSink = &core.SessionBusSink{Bus: req.EventBus, Redactor: redactor}
	}
	otelSink := core.NewOTelEventSink(runSpanCtx, baseSink, runSpan, req.SessionID, req.BotID, policy)

	mode := permission.Mode(req.PermissionMode)
	if mode == "" {
		mode = permission.ModeAcceptEdits
	}
	boundary := core.ExecutionBoundary{
		CWD:             req.CWD,
		Roots:           slices.Clone(req.BoundaryRoots),
		AllowFullAccess: req.AllowFullAccess,
	}
	var (
		cleanup        func()
		mintBridgeAuth func(context.Context) (map[string]string, func(), error)
	)
	if b.EnvBuilder != nil {
		env, extraPass, fn := b.EnvBuilder(runSpanCtx, req)
		boundary.Env = env
		boundary.ExtraPass = extraPass
		cleanup = fn
		reqCopy := req
		mintBridgeAuth = func(mCtx context.Context) (map[string]string, func(), error) {
			if !trace.SpanContextFromContext(mCtx).IsValid() && runSC.IsValid() {
				mCtx = trace.ContextWithSpanContext(mCtx, runSC)
			}
			mEnv, _, mCleanup := b.EnvBuilder(mCtx, reqCopy)
			return mEnv, mCleanup, nil
		}
	}
	handle, startErr := adapter.Start(runSpanCtx, core.RunRequest{
		RunID:                   req.RunID,
		TraceID:                 tracer.ActiveTraceID(runSpanCtx),
		SessionID:               req.SessionID,
		BotID:                   req.BotID,
		BotName:                 req.BotName,
		ProjectID:               req.ProjectID,
		AllowedSkills:           slices.Clone(req.AllowedSkills),
		ScratchDir:              req.ScratchDir,
		HarnessID:               req.HarnessID,
		HarnessRef:              req.HarnessRef,
		RollbackTurns:           req.RollbackTurns,
		FallbackHandoffMarkdown: req.FallbackHandoffMarkdown,
		Model:                   req.Model,
		FallbackModel:           req.FallbackModel,
		Effort:                  req.Effort,
		EffortExplicit:          req.EffortExplicit,
		Fast:                    req.Fast,
		PermissionMode:          mode,
		SystemPrompt:            req.SystemPrompt,
		FirstRunPrompt:          req.FirstRunPrompt,
		HandoffMarkdown:         req.HandoffMarkdown,
		ContextDeltaMarkdown:    req.ContextDeltaMarkdown,
		RefreshSystemPrompt:     req.RefreshSystemPrompt,
		Inputs:                  req.Inputs,
		Boundary:                boundary,
		EventSink:               otelSink,
		Approval:                b.Approval,
		Redactor:                redactor,
		BridgeTokenCleanup:      cleanup,
		MintBridgeAuth:          mintBridgeAuth,
	})
	if startErr != nil {
		otelSink.CloseOpenTools("run failed to start")
		tracer.RecordRedactedError(runSpan, startErr)
		runSpan.End()
		if cleanup != nil {
			cleanup()
		}
		return nil, startErr
	}
	bridgedCleanup := cleanup
	if retainer, ok := handle.(core.BridgeTokenRetainer); ok && retainer.RetainsBridgeToken() {
		bridgedCleanup = nil
	}
	return &bridgedRunHandle{
		inner:     handle,
		harnessID: req.HarnessID,
		modelID:   req.Model,
		cleanup:   bridgedCleanup,
		runSpan:   runSpan,
		runSC:     runSC,
		parentSC:  parentSC,
		otelSink:  otelSink,
		policy:    policy,
	}, nil
}

func buildRunStartAttrs(req scheduler.RunExecRequest, policy tracer.ContentPolicy) []attribute.KeyValue {
	attrs := core.CommonLangfuseAttrs(req.SessionID, req.BotID, "agent")
	if policy != tracer.ContentPolicyNone {
		if rid := strings.TrimSpace(req.RunID); rid != "" {
			attrs = append(attrs, attribute.String(core.AttrLangfuseMetaRunID, rid))
		}
		if bid := strings.TrimSpace(req.BotID); bid != "" {
			attrs = append(attrs, attribute.String(core.AttrLangfuseMetaBotID, bid))
		}
		if name := strings.TrimSpace(req.BotName); name != "" {
			attrs = append(attrs, attribute.String(core.AttrLangfuseMetaBotName, name))
		}
		if hid := strings.TrimSpace(string(req.HarnessID)); hid != "" {
			attrs = append(attrs, attribute.String(core.AttrLangfuseMetaHarness, hid))
		}
		if model := strings.TrimSpace(req.Model); model != "" {
			attrs = append(attrs, attribute.String(core.AttrGenAIRequestModel, model))
		}
	}
	if policy == tracer.ContentPolicyFull {
		if rendered := strings.TrimSpace(core.RenderRunInputs(req.Inputs)); rendered != "" {
			attrs = append(attrs, attribute.String(
				core.AttrLangfuseObservationInput,
				tracer.RedactSpanText(rendered),
			))
		}
	}
	return attrs
}

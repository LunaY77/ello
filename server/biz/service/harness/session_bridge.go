package harness

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"

	"github.com/LunaY77/ello/server/biz/service/harness/agy"
	"github.com/LunaY77/ello/server/biz/service/harness/core"
	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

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
}

func (h *bridgedRunHandle) runCleanup() {
	if h.cleanup != nil {
		h.once.Do(h.cleanup)
	}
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
	h.runCleanup()
	return h.inner.Cancel(ctx)
}

// ForceKill terminates the wrapped RunHandle and revokes per-run credentials once.
func (h *bridgedRunHandle) ForceKill(ctx context.Context) error {
	defer h.runCleanup()
	return h.inner.ForceKill(ctx)
}

// Wait awaits run completion on the wrapped RunHandle, backfills reference cost
// estimates if needed, and revokes per-run credentials once.
func (h *bridgedRunHandle) Wait(ctx context.Context) (scheduler.RunOutcome, error) {
	defer h.runCleanup()
	out, err := h.inner.Wait(ctx)
	if out.Usage != nil && strings.TrimSpace(out.Usage.Model) == "" && strings.TrimSpace(h.modelID) != "" {
		out.Usage.Model = strings.TrimSpace(h.modelID)
	}
	if out.CostUSDEst == 0 && out.Usage != nil {
		out.CostUSDEst, out.CacheSavingsUSDEst = core.EstimateRunCostUSD(h.harnessID, h.modelID, out.Usage)
	}
	return out, err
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

// StartRun adapts session.RunExecRequest into core.RunRequest — forwarding the
// caller's resolved ToolsPolicy, SystemPrompt, FallbackModel, and execution
// boundary settings — and launches the target adapter.
func (b *SessionRunnerBridge) StartRun(ctx context.Context, req scheduler.RunExecRequest) (scheduler.RunHandle, error) {
	if b == nil || b.Registry == nil {
		return nil, errno.ServiceUnavailable.WithMessage("Harness registry is not configured.")
	}
	adapter, err := b.Registry.Get(req.HarnessID)
	if err != nil {
		return nil, err
	}
	redactor := core.DefaultRedactor(b.Redactor)
	var sink core.EventSink
	if req.EventBus != nil {
		sink = &core.SessionBusSink{Bus: req.EventBus, Redactor: redactor}
	}
	mode := permission.Mode(req.PermissionMode)
	if mode == "" {
		mode = permission.ModeAcceptEdits
	}
	toolsPolicy := resolveToolsPolicy(req.ToolsPolicy)
	boundary := core.ExecutionBoundary{
		CWD:             req.CWD,
		Roots:           slices.Clone(req.BoundaryRoots),
		AllowFullAccess: req.AllowFullAccess,
	}
	var cleanup func()
	if b.EnvBuilder != nil {
		env, extraPass, fn := b.EnvBuilder(ctx, req)
		boundary.Env = env
		boundary.ExtraPass = extraPass
		cleanup = fn
	}
	handle, startErr := adapter.Start(ctx, core.RunRequest{
		RunID:                   req.RunID,
		SessionID:               req.SessionID,
		BotID:                   req.BotID,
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
		Fast:                    req.Fast,
		PermissionMode:          mode,
		SystemPrompt:            req.SystemPrompt,
		FirstRunPrompt:          req.FirstRunPrompt,
		HandoffMarkdown:         req.HandoffMarkdown,
		Inputs:                  req.Inputs,
		ToolsPolicy:             toolsPolicy,
		Boundary:                boundary,
		EventSink:               sink,
		Approval:                b.Approval,
		Redactor:                redactor,
	})
	if startErr != nil {
		if cleanup != nil {
			cleanup()
		}
		return nil, startErr
	}
	return &bridgedRunHandle{
		inner:     handle,
		harnessID: req.HarnessID,
		modelID:   req.Model,
		cleanup:   cleanup,
	}, nil
}

func resolveToolsPolicy(in *scheduler.RunToolsPolicy) core.ToolsPolicy {
	if in == nil {
		def := scheduler.DefaultRunToolsPolicy()
		return core.ToolsPolicy{
			Web:         def.Web,
			Browser:     def.Browser,
			Terminal:    def.Terminal,
			ComputerUse: def.ComputerUse,
		}
	}
	return core.ToolsPolicy{
		Web:         in.Web,
		Browser:     in.Browser,
		Terminal:    in.Terminal,
		ComputerUse: in.ComputerUse,
	}
}

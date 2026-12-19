package harness

import (
	"context"
	"slices"
	"sync"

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

type cleanupRunHandle struct {
	inner   core.RunHandle
	once    sync.Once
	cleanup func()
}

// RunID delegates to the wrapped RunHandle.
func (h *cleanupRunHandle) RunID() string { return h.inner.RunID() }

// PID delegates to the wrapped RunHandle.
func (h *cleanupRunHandle) PID() int { return h.inner.PID() }

// Steer delegates live steering to the wrapped RunHandle.
func (h *cleanupRunHandle) Steer(ctx context.Context, item scheduler.RunInputItem) (bool, error) {
	return h.inner.Steer(ctx, item)
}

// Cancel revokes per-run credentials immediately and requests cooperative cancellation.
func (h *cleanupRunHandle) Cancel(ctx context.Context) error {
	h.once.Do(h.cleanup)
	return h.inner.Cancel(ctx)
}

// ForceKill terminates the wrapped RunHandle and revokes per-run credentials once.
func (h *cleanupRunHandle) ForceKill(ctx context.Context) error {
	defer h.once.Do(h.cleanup)
	return h.inner.ForceKill(ctx)
}

// Wait awaits run completion on the wrapped RunHandle and revokes per-run credentials once.
func (h *cleanupRunHandle) Wait(ctx context.Context) (scheduler.RunOutcome, error) {
	defer h.once.Do(h.cleanup)
	return h.inner.Wait(ctx)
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
		RunID:           req.RunID,
		SessionID:       req.SessionID,
		BotID:           req.BotID,
		HarnessID:       req.HarnessID,
		HarnessRef:      req.HarnessRef,
		Model:           req.Model,
		FallbackModel:   req.FallbackModel,
		Effort:          req.Effort,
		Fast:            req.Fast,
		PermissionMode:  mode,
		SystemPrompt:    req.SystemPrompt,
		FirstRunPrompt:  req.FirstRunPrompt,
		HandoffMarkdown: req.HandoffMarkdown,
		Inputs:          req.Inputs,
		ToolsPolicy:     toolsPolicy,
		Boundary:        boundary,
		EventSink:       sink,
		Approval:        b.Approval,
		Redactor:        redactor,
	})
	if startErr != nil {
		if cleanup != nil {
			cleanup()
		}
		return nil, startErr
	}
	if cleanup != nil {
		return &cleanupRunHandle{inner: handle, cleanup: cleanup}, nil
	}
	return handle, nil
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

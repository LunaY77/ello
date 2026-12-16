package harness

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// SessionRunnerBridge adapts Registry to session.RunnerPort so session.RunScheduler
// can execute runs through Claude, Codex, AGY, or Native runners without circular imports.
type SessionRunnerBridge struct {
	Registry   *Registry
	Approval   ApprovalBridge
	Redactor   *eventbus.SecretRedactor
	EnvBuilder RunEnvBuilder
}

type cleanupRunHandle struct {
	inner   RunHandle
	once    sync.Once
	cleanup func()
}

// RunID delegates to the wrapped RunHandle.
func (h *cleanupRunHandle) RunID() string { return h.inner.RunID() }

// PID delegates to the wrapped RunHandle.
func (h *cleanupRunHandle) PID() int { return h.inner.PID() }

// Steer delegates live steering to the wrapped RunHandle.
func (h *cleanupRunHandle) Steer(ctx context.Context, item session.RunInputItem) (bool, error) {
	return h.inner.Steer(ctx, item)
}

// Cancel revokes per-run credentials immediately and requests cooperative
// cancellation on the wrapped RunHandle.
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
func (h *cleanupRunHandle) Wait(ctx context.Context) (session.RunOutcome, error) {
	defer h.once.Do(h.cleanup)
	return h.inner.Wait(ctx)
}

// Capabilities exposes session.RunnerCapabilities for harnessID.
func (b *SessionRunnerBridge) Capabilities(harnessID session.HarnessID) session.RunnerCapabilities {
	if b == nil || b.Registry == nil {
		return session.RunnerCapabilities{}
	}
	adapter, err := b.Registry.Get(harnessID)
	if err != nil {
		return session.RunnerCapabilities{}
	}
	caps := adapter.Capabilities()
	return session.RunnerCapabilities{
		LiveSteer:           caps.LiveSteer,
		NativeRewindAnyNode: caps.NativeRewindAnyNode,
		NativeForkAtHead:    caps.NativeForkAtHead,
		NativeCompact:       caps.NativeCompact,
	}
}

// StartRun adapts session.RunExecRequest into RunRequest and launches the target adapter.
func (b *SessionRunnerBridge) StartRun(ctx context.Context, req session.RunExecRequest) (session.RunHandle, error) {
	if b == nil || b.Registry == nil {
		return nil, errno.ServiceUnavailable.WithMessage("Harness registry is not configured.")
	}
	adapter, err := b.Registry.Get(req.HarnessID)
	if err != nil {
		return nil, err
	}
	redactor := defaultRedactor(b.Redactor)
	var sink EventSink
	if req.EventBus != nil {
		sink = &SessionBusSink{Bus: req.EventBus, Redactor: redactor}
	}
	mode := permission.Mode(req.PermissionMode)
	if mode == "" {
		mode = permission.ModeAcceptEdits
	}
	boundary := ExecutionBoundary{CWD: req.CWD}
	var cleanup func()
	if b.EnvBuilder != nil {
		env, extraPass, fn := b.EnvBuilder(ctx, req)
		boundary.Env = env
		boundary.ExtraPass = extraPass
		cleanup = fn
	}
	handle, startErr := adapter.Start(ctx, RunRequest{
		RunID:           req.RunID,
		SessionID:       req.SessionID,
		BotID:           req.BotID,
		HarnessID:       req.HarnessID,
		HarnessRef:      req.HarnessRef,
		Model:           req.Model,
		Effort:          req.Effort,
		Fast:            req.Fast,
		PermissionMode:  mode,
		HandoffMarkdown: req.HandoffMarkdown,
		Inputs:          req.Inputs,
		ToolsPolicy:     ToolsPolicy{Web: true, Browser: true, Terminal: true},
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

// Typed SSE event payloads shared across Claude, Codex, and AGY runners.

type deltaEventPayload struct {
	Delta string `json:"delta"`
}

type suggestionEventPayload struct {
	Suggestion string `json:"suggestion"`
}

type toolStartedEventPayload struct {
	CallID       string          `json:"call_id"`
	Name         string          `json:"name"`
	DisplayTitle string          `json:"display_title"`
	Arguments    json.RawMessage `json:"arguments,omitempty"`
}

type toolFinishedEventPayload struct {
	CallID  string          `json:"call_id"`
	Name    string          `json:"name"`
	Outcome string          `json:"outcome"`
	Output  json.RawMessage `json:"output"`
}

type approvalRequestedEventPayload struct {
	RequestID string          `json:"request_id"`
	ToolName  string          `json:"tool_name"`
	Arguments json.RawMessage `json:"arguments"`
}

type approvalResolvedEventPayload struct {
	RequestID string `json:"request_id"`
	Approved  bool   `json:"approved"`
	Reason    string `json:"reason"`
}

type contextBreakdownPayload struct {
	Precision         string `json:"precision"`
	Messages          int64  `json:"messages"`
	AutocompactBuffer int64  `json:"autocompact_buffer"`
	FreeSpace         int64  `json:"free_space"`
}

type contextUpdatedEventPayload struct {
	Tokens     int64                    `json:"tokens"`
	PrevTokens *int64                   `json:"prev_tokens,omitempty"`
	Window     int64                    `json:"window"`
	Breakdown  *contextBreakdownPayload `json:"breakdown,omitempty"`
}

type errorEventPayload struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func emitEvent(req RunRequest, evType session.SSEEventType, payload any) {
	if req.EventSink == nil {
		return
	}
	rid := req.RunID
	req.EventSink.Emit(req.SessionID, evType, req.HarnessID, &rid, payload)
}

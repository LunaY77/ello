package scheduler

import (
	"context"
	"encoding/json"

	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// ExecutionRuntime abstracts the execution substrate for an Ello agent run
// (host-local subprocess/native execution via LocalExecutionRuntime by default,
// or future remote/cloud sandboxes transported over TunnelChannelExec).
type ExecutionRuntime interface {
	RunnerPort
	// RuntimeKind identifies the execution substrate (e.g. "local", "remote").
	RuntimeKind() string
}

// LocalExecutionRuntime is the default host-local ExecutionRuntime wrapping
// the configured local RunnerPort (Claude, Codex, AGY, and Native harnesses)
// while forwarding optional harness capability hooks without loss of behavior.
type LocalExecutionRuntime struct {
	Runner RunnerPort
}

var _ ExecutionRuntime = (*LocalExecutionRuntime)(nil)

// NewLocalExecutionRuntime wraps runner as the default host-local ExecutionRuntime.
func NewLocalExecutionRuntime(runner RunnerPort) *LocalExecutionRuntime {
	return &LocalExecutionRuntime{Runner: runner}
}

// RuntimeKind returns "local".
func (r *LocalExecutionRuntime) RuntimeKind() string {
	return "local"
}

// Capabilities delegates harness capability inspection to the underlying Runner.
func (r *LocalExecutionRuntime) Capabilities(harnessID sse.HarnessID) RunnerCapabilities {
	if r == nil || r.Runner == nil {
		return RunnerCapabilities{}
	}
	return r.Runner.Capabilities(harnessID)
}

// StartRun launches a local agent run on the underlying Runner.
func (r *LocalExecutionRuntime) StartRun(ctx context.Context, req RunExecRequest) (RunHandle, error) {
	if r == nil || r.Runner == nil {
		return nil, errno.ServiceUnavailable.WithMessage("Local execution runtime has no configured harness runner.")
	}
	return r.Runner.StartRun(ctx, req)
}

// AGYUsesFallbackHostContext forwards optional AGY host-context inspection when
// supported by the wrapped Runner.
func (r *LocalExecutionRuntime) AGYUsesFallbackHostContext(ctx context.Context) bool {
	if r == nil || r.Runner == nil {
		return false
	}
	type agyFallbackReporter interface {
		AGYUsesFallbackHostContext(ctx context.Context) bool
	}
	if rep, ok := r.Runner.(agyFallbackReporter); ok {
		return rep.AGYUsesFallbackHostContext(ctx)
	}
	return false
}

// PreApproveResume forwards optional approval pre-authorization when supported
// by the wrapped Runner.
func (r *LocalExecutionRuntime) PreApproveResume(
	sessionID, toolName string,
	rawCommandOrArgs json.RawMessage,
	cwd string,
	roots []string,
	rememberScope string,
) {
	if r == nil || r.Runner == nil {
		return
	}
	type resumePreApprover interface {
		PreApproveResume(sessionID, toolName string, rawCommandOrArgs json.RawMessage, cwd string, roots []string, rememberScope string)
	}
	if pa, ok := r.Runner.(resumePreApprover); ok {
		pa.PreApproveResume(sessionID, toolName, rawCommandOrArgs, cwd, roots, rememberScope)
	}
}

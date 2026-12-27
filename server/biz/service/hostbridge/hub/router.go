package hub

import (
	"context"
	"fmt"

	"github.com/LunaY77/ello/server/biz/service/hostbridge/protocol"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// Router dispatches generic remote executions to online hosts with strict
// --on <host> targeting and capability matching.
type Router struct {
	bridge *Bridge
}

// NewRouter constructs an execution host Router backed by bridge.
func NewRouter(bridge *Bridge) *Router {
	return &Router{bridge: bridge}
}

// Bridge returns the underlying Bridge instance.
func (r *Router) Bridge() *Bridge {
	return r.bridge
}

// Registry returns the underlying host Registry.
func (r *Router) Registry() *Registry {
	return r.bridge.Registry()
}

// ResolveExecRoute selects a live execution host advertising capability.
// Explicit preferredHostID targeting never silently falls back to another node.
func (r *Router) ResolveExecRoute(capability protocol.Capability, preferredHostID string) (protocol.HostInfo, error) {
	info, _, ok := r.bridge.Registry().FindCapableHost(
		capability,
		preferredHostID,
		preferredHostID != "",
	)
	if !ok {
		if preferredHostID != "" {
			return protocol.HostInfo{}, errno.HostUnavailable.
				WithMessage(fmt.Sprintf("Target host '%s' is offline or lacks required capability '%s'.", preferredHostID, capability)).
				WithDetails(map[string]string{
					"required_capability": string(capability),
					"preferred_host_id":   preferredHostID,
				})
		}
		return protocol.HostInfo{}, errno.HostUnavailable.
			WithMessage(fmt.Sprintf("No online execution host advertises required capability '%s'.", capability)).
			WithDetails(map[string]string{"required_capability": string(capability)})
	}
	return info, nil
}

// DispatchExec resolves the target host and runs a streaming remote execution.
func (r *Router) DispatchExec(ctx context.Context, req ExecRequest) (protocol.HostInfo, *protocol.ExecOutcome, error) {
	info, err := r.ResolveExecRoute(req.Capability, req.HostID)
	if err != nil {
		return protocol.HostInfo{}, nil, err
	}
	req.HostID = info.HostID
	outcome, err := r.bridge.ExecOnHost(ctx, req)
	if err != nil {
		return protocol.HostInfo{}, nil, err
	}
	return info, outcome, nil
}

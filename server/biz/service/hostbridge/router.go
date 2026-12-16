package hostbridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/pkg/errno"
)

// HeadlessExecutor handles browser_* methods when routing falls back to the
// local headless browser pool.
type HeadlessExecutor func(ctx context.Context, method string, params any) (json.RawMessage, error)

// Router dispatches browser, computer-use, and generic remote executions to
// online hosts with strict --on <host> targeting and headless browser fallback.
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

// ResolveBrowserRoute chooses between an online desktop webview_browser host
// and the local headless browser pool.
func (r *Router) ResolveBrowserRoute(
	computerTarget string,
	isBackgroundWorkflow bool,
	preferredHostID string,
) RouteDecision {
	if isBackgroundWorkflow {
		return RouteDecision{
			Target: BrowserTargetHeadless,
			Reason: "background_workflow_headless",
		}
	}
	norm := strings.ToLower(strings.TrimSpace(computerTarget))
	if norm == "" {
		norm = "local"
	}
	if norm == "headless" || norm == "cloud" {
		return RouteDecision{
			Target: BrowserTargetHeadless,
			Reason: "session_target_" + norm,
		}
	}
	info, _, ok := r.bridge.Registry().FindCapableHost(
		CapabilityWebviewBrowser,
		preferredHostID,
		preferredHostID != "",
	)
	if ok {
		return RouteDecision{
			Target:   BrowserTargetDesktop,
			HostID:   info.HostID,
			CDPWSURL: info.CDPWSURL,
			Reason:   "desktop_webview_browser_online",
		}
	}
	return RouteDecision{
		Target: BrowserTargetHeadless,
		Reason: "desktop_offline_headless_degrade",
	}
}

// DispatchBrowser routes a browser_* call to an online desktop host first and
// degrades seamlessly to headlessExec if the desktop host is offline or drops
// mid-call.
func (r *Router) DispatchBrowser(
	ctx context.Context,
	method string,
	params any,
	headlessExec HeadlessExecutor,
	computerTarget string,
	isBackgroundWorkflow bool,
	preferredHostID string,
	timeout time.Duration,
) (RouteDecision, json.RawMessage, error) {
	decision := r.ResolveBrowserRoute(computerTarget, isBackgroundWorkflow, preferredHostID)
	if decision.Target == BrowserTargetDesktop && decision.HostID != "" {
		res, err := r.bridge.CallHost(ctx, decision.HostID, method, params, timeout)
		if err == nil {
			return decision, res, nil
		}
		if errors.Is(err, errno.DesktopHostUnavailable) {
			degraded := RouteDecision{
				Target: BrowserTargetHeadless,
				Reason: "desktop_disconnected_headless_degrade",
			}
			fallback, fbErr := headlessExec(ctx, method, params)
			return degraded, fallback, fbErr
		}
		return decision, nil, err
	}
	fallback, err := headlessExec(ctx, method, params)
	return decision, fallback, err
}

// ResolveComputerRoute selects an online host with macos_computer_use.
// When preferredHostID is specified, it never falls back to another host.
func (r *Router) ResolveComputerRoute(preferredHostID string) (HostInfo, error) {
	info, _, ok := r.bridge.Registry().FindCapableHost(
		CapabilityMacOSComputerUse,
		preferredHostID,
		preferredHostID != "",
	)
	if !ok {
		details := map[string]string{"required_capability": string(CapabilityMacOSComputerUse)}
		if preferredHostID != "" {
			details["preferred_host_id"] = preferredHostID
		}
		return HostInfo{}, errno.DesktopHostUnavailable.
			WithMessage("Computer Use requires an online desktop host with 'macos_computer_use' capability.").
			WithDetails(details)
	}
	return info, nil
}

// DispatchComputer dispatches a computer_* RPC strictly to a live capable host.
func (r *Router) DispatchComputer(
	ctx context.Context,
	method string,
	params any,
	preferredHostID string,
	timeout time.Duration,
) (HostInfo, json.RawMessage, error) {
	info, err := r.ResolveComputerRoute(preferredHostID)
	if err != nil {
		return HostInfo{}, nil, err
	}
	res, err := r.bridge.CallHost(ctx, info.HostID, method, params, timeout)
	if err != nil {
		return HostInfo{}, nil, err
	}
	return info, res, nil
}

// ResolveExecRoute selects a live execution host advertising capability.
// Explicit preferredHostID targeting never silently falls back to another node.
func (r *Router) ResolveExecRoute(capability Capability, preferredHostID string) (HostInfo, error) {
	info, _, ok := r.bridge.Registry().FindCapableHost(
		capability,
		preferredHostID,
		preferredHostID != "",
	)
	if !ok {
		if preferredHostID != "" {
			return HostInfo{}, errno.DesktopHostUnavailable.
				WithMessage(fmt.Sprintf("Target host '%s' is offline or lacks required capability '%s'.", preferredHostID, capability)).
				WithDetails(map[string]string{
					"required_capability": string(capability),
					"preferred_host_id":   preferredHostID,
				})
		}
		return HostInfo{}, errno.DesktopHostUnavailable.
			WithMessage(fmt.Sprintf("No online execution host advertises required capability '%s'.", capability)).
			WithDetails(map[string]string{"required_capability": string(capability)})
	}
	return info, nil
}

// DispatchExec resolves the target host and runs a streaming remote execution.
func (r *Router) DispatchExec(ctx context.Context, req ExecRequest) (HostInfo, *ExecOutcome, error) {
	info, err := r.ResolveExecRoute(req.Capability, req.HostID)
	if err != nil {
		return HostInfo{}, nil, err
	}
	req.HostID = info.HostID
	outcome, err := r.bridge.ExecOnHost(ctx, req)
	if err != nil {
		return HostInfo{}, nil, err
	}
	return info, outcome, nil
}

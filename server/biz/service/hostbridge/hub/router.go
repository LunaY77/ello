package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/biz/service/hostbridge/protocol"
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
	isBackgroundAutomation bool,
	preferredHostID string,
) protocol.RouteDecision {
	if isBackgroundAutomation {
		return protocol.RouteDecision{
			Target: protocol.BrowserTargetHeadless,
			Reason: "background_automation_headless",
		}
	}
	norm := strings.ToLower(strings.TrimSpace(computerTarget))
	if norm == "" {
		norm = "local"
	}
	if norm == "headless" || norm == "cloud" {
		return protocol.RouteDecision{
			Target: protocol.BrowserTargetHeadless,
			Reason: "session_target_" + norm,
		}
	}
	info, _, ok := r.bridge.Registry().FindCapableHost(
		protocol.CapabilityWebviewBrowser,
		preferredHostID,
		preferredHostID != "",
	)
	if ok {
		return protocol.RouteDecision{
			Target:   protocol.BrowserTargetDesktop,
			HostID:   info.HostID,
			CDPWSURL: info.CDPWSURL,
			Reason:   "desktop_webview_browser_online",
		}
	}
	return protocol.RouteDecision{
		Target: protocol.BrowserTargetHeadless,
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
	isBackgroundAutomation bool,
	preferredHostID string,
	timeout time.Duration,
) (protocol.RouteDecision, json.RawMessage, error) {
	decision := r.ResolveBrowserRoute(computerTarget, isBackgroundAutomation, preferredHostID)
	if decision.Target == protocol.BrowserTargetDesktop && decision.HostID != "" {
		res, err := r.bridge.CallHost(ctx, decision.HostID, method, params, timeout)
		if err == nil {
			return decision, res, nil
		}
		if errors.Is(err, errno.DesktopHostUnavailable) {
			degraded := protocol.RouteDecision{
				Target: protocol.BrowserTargetHeadless,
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

// ResolveComputerRoute selects an online desktop host advertising any requested
// computer-use capability. When capabilities is omitted, it matches across all
// supported desktop platforms (macos_computer_use and windows_computer_use).
// When preferredHostID is specified, it never silently falls back to another host.
func (r *Router) ResolveComputerRoute(preferredHostID string, capabilities ...protocol.Capability) (protocol.HostInfo, error) {
	required := capabilities
	if len(required) == 0 {
		required = protocol.ComputerUseCapabilities()
	}
	info, _, ok := r.bridge.Registry().FindCapableHostAny(
		required,
		preferredHostID,
		preferredHostID != "",
	)
	if !ok {
		capNames := make([]string, 0, len(required))
		for _, c := range required {
			capNames = append(capNames, string(c))
		}
		joined := strings.Join(capNames, " or ")
		details := map[string]string{"required_capability": strings.Join(capNames, ",")}
		if preferredHostID != "" {
			details["preferred_host_id"] = preferredHostID
		}
		return protocol.HostInfo{}, errno.DesktopHostUnavailable.
			WithMessage(fmt.Sprintf("Computer Use requires an online desktop host with '%s' capability.", joined)).
			WithDetails(details)
	}
	return info, nil
}

// DispatchComputer dispatches a computer_* RPC strictly to a live capable host.
// Optional capabilities narrow platform selection (defaults to macOS or Windows).
func (r *Router) DispatchComputer(
	ctx context.Context,
	method string,
	params any,
	preferredHostID string,
	timeout time.Duration,
	capabilities ...protocol.Capability,
) (protocol.HostInfo, json.RawMessage, error) {
	info, err := r.ResolveComputerRoute(preferredHostID, capabilities...)
	if err != nil {
		return protocol.HostInfo{}, nil, err
	}
	res, err := r.bridge.CallHost(ctx, info.HostID, method, params, timeout)
	if err != nil {
		return protocol.HostInfo{}, nil, err
	}
	return info, res, nil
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
			return protocol.HostInfo{}, errno.DesktopHostUnavailable.
				WithMessage(fmt.Sprintf("Target host '%s' is offline or lacks required capability '%s'.", preferredHostID, capability)).
				WithDetails(map[string]string{
					"required_capability": string(capability),
					"preferred_host_id":   preferredHostID,
				})
		}
		return protocol.HostInfo{}, errno.DesktopHostUnavailable.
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

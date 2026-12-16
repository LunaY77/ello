// Package automation implements Ello's browser automation control plane
// (profiles, tabs, ownership ledger, delta snapshots, 18-category human handoff,
// headless browser pool fallback, and design page annotations) and the
// four-layer Computer Use safety control plane.
package automation

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/biz/service/hostbridge"
	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// Compile-time assertions guaranteeing direct injection without wrapper glue.
var (
	_ HostBridgeDispatcher = (*hostbridge.Bridge)(nil)
	_ InboxStore           = (*bot.InboxService)(nil)
	_ PermissionEvaluator  = (*permission.Engine)(nil)
)

// HostBridgeDispatcher decouples browser and computer automation services from
// the hostbridge package so a live *hostbridge.Bridge can be injected directly
// during application assembly.
type HostBridgeDispatcher interface {
	Registry() *hostbridge.Registry
	CallHost(ctx context.Context, hostID, method string, params any, timeout time.Duration) (json.RawMessage, error)
}

// SecretRef identifies an opaque credential handle that is resolved only at the
// final execution boundary and never persisted or echoed in plaintext.
type SecretRef struct {
	SecretRef string `json:"secret_ref"`
}

// SecretResolver resolves a SecretRef into its plaintext value at execution
// time. Callers must ensure the returned secret is never logged or echoed.
type SecretResolver interface {
	Resolve(ctx context.Context, ref SecretRef) (string, error)
}

// InboxStore abstracts Inbox card creation and resolution for browser handoff,
// browser write approval, and computer foreground approval flows.
type InboxStore interface {
	CreateItem(ctx context.Context, in bot.CreateInboxItemInput) (*bot.InboxItemView, error)
	GetItem(ctx context.Context, itemID string) (*bot.InboxItemView, error)
	Resolve(ctx context.Context, itemID string, in bot.ResolveInboxInput) (*bot.InboxResolutionResult, error)
}

// PermissionEvaluator abstracts the unified four-level permission policy engine.
type PermissionEvaluator interface {
	Decide(
		ctx context.Context,
		policy permission.Policy,
		sessionPerm permission.Mode,
		tool string,
		arguments permission.ToolInput,
		riskMeta *permission.RiskMetadata,
		botPerm permission.Mode,
	) (permission.Decision, error)
	Enforce(
		ctx context.Context,
		policy permission.Policy,
		sessionPerm permission.Mode,
		tool string,
		arguments permission.ToolInput,
		riskMeta *permission.RiskMetadata,
		botPerm permission.Mode,
	) (permission.Decision, error)
}

// BrowserTabUpdatedEvent is the strongly typed Global SSE payload emitted on
// browser.tab_updated notifications.
type BrowserTabUpdatedEvent struct {
	BrowserTabID string              `json:"browser_tab_id"`
	SessionID    *string             `json:"session_id,omitempty"`
	ProjectID    *string             `json:"project_id,omitempty"`
	ProfileID    string              `json:"profile_id"`
	URL          string              `json:"url"`
	Title        string              `json:"title"`
	HostKind     BrowserHostKind     `json:"host_kind"`
	IsPinned     bool                `json:"is_pinned"`
	ControlOwner BrowserControlOwner `json:"control_owner"`
	ControlEpoch int64               `json:"control_epoch"`
	Status       string              `json:"status,omitempty"`
}

// DesignAnnotationsChangedEvent is the strongly typed Global SSE payload
// emitted on design.annotations_changed notifications.
type DesignAnnotationsChangedEvent struct {
	AnnotationID string  `json:"annotation_id"`
	SessionID    string  `json:"session_id"`
	BrowserTabID *string `json:"browser_tab_id,omitempty"`
	Intent       string  `json:"intent"`
	Priority     string  `json:"priority"`
	Status       string  `json:"status"`
	Revision     int64   `json:"revision"`
}

// BrowserAgentCursorEvent is the strongly typed Session SSE payload emitted on
// browser.agent_cursor frames.
type BrowserAgentCursorEvent struct {
	BrowserTabID string  `json:"browser_tab_id"`
	X            float64 `json:"x"`
	Y            float64 `json:"y"`
	Action       string  `json:"action"`
	Label        string  `json:"label,omitempty"`
}

// BrowserHandoffRequiredEvent is the strongly typed Session SSE payload emitted
// on browser.handoff_required frames.
type BrowserHandoffRequiredEvent struct {
	BrowserTabID string                `json:"browser_tab_id"`
	Reason       RealtimeHandoffReason `json:"reason"`
	Category     HandoffCategory       `json:"category,omitempty"`
	Origin       string                `json:"origin"`
	InboxItemID  string                `json:"inbox_item_id,omitempty"`
	Message      string                `json:"message"`
}

// RealtimePublisher receives typed browser and design realtime notifications
// for broadcast onto Global SSE and Session SSE streams.
type RealtimePublisher interface {
	PublishBrowserTabUpdated(ctx context.Context, op string, payload BrowserTabUpdatedEvent)
	PublishDesignAnnotationsChanged(ctx context.Context, op string, payload DesignAnnotationsChangedEvent)
	PublishBrowserAgentCursor(ctx context.Context, sessionID string, harness session.HarnessID, runID *string, payload BrowserAgentCursorEvent)
	PublishBrowserHandoffRequired(ctx context.Context, sessionID string, harness session.HarnessID, runID *string, payload BrowserHandoffRequiredEvent)
}

// ResolveBrowserRoute chooses between an online desktop webview_browser host
// and the local headless browser pool without mutating the dispatcher.
func ResolveBrowserRoute(
	dispatcher HostBridgeDispatcher,
	computerTarget string,
	isBackgroundWorkflow bool,
	preferredHostID string,
) hostbridge.RouteDecision {
	if isBackgroundWorkflow {
		return hostbridge.RouteDecision{
			Target: hostbridge.BrowserTargetHeadless,
			Reason: "background_workflow_headless",
		}
	}
	norm := strings.ToLower(strings.TrimSpace(computerTarget))
	if norm == "" {
		norm = "local"
	}
	if norm == "headless" || norm == "cloud" {
		return hostbridge.RouteDecision{
			Target: hostbridge.BrowserTargetHeadless,
			Reason: "session_target_" + norm,
		}
	}
	if dispatcher == nil || dispatcher.Registry() == nil {
		return hostbridge.RouteDecision{
			Target: hostbridge.BrowserTargetHeadless,
			Reason: "desktop_offline_headless_degrade",
		}
	}
	info, _, ok := dispatcher.Registry().FindCapableHost(
		hostbridge.CapabilityWebviewBrowser,
		preferredHostID,
		preferredHostID != "",
	)
	if ok {
		return hostbridge.RouteDecision{
			Target:   hostbridge.BrowserTargetDesktop,
			HostID:   info.HostID,
			CDPWSURL: info.CDPWSURL,
			Reason:   "desktop_webview_browser_online",
		}
	}
	return hostbridge.RouteDecision{
		Target: hostbridge.BrowserTargetHeadless,
		Reason: "desktop_offline_headless_degrade",
	}
}

// ResolveComputerRoute resolves an online desktop host advertising the
// macos_computer_use capability. If no matching host is online, it honestly
// returns errno.DesktopHostUnavailable (HTTP 503).
func ResolveComputerRoute(dispatcher HostBridgeDispatcher, preferredHostID string) (hostbridge.HostInfo, error) {
	if dispatcher == nil || dispatcher.Registry() == nil {
		return hostbridge.HostInfo{}, computerHostUnavailableErr(preferredHostID)
	}
	info, _, ok := dispatcher.Registry().FindCapableHost(
		hostbridge.CapabilityMacOSComputerUse,
		preferredHostID,
		preferredHostID != "",
	)
	if !ok {
		return hostbridge.HostInfo{}, computerHostUnavailableErr(preferredHostID)
	}
	return info, nil
}

func computerHostUnavailableErr(preferredHostID string) error {
	details := map[string]string{
		"required_capability": string(hostbridge.CapabilityMacOSComputerUse),
	}
	msg := "Computer Use requires an online desktop host with 'macos_computer_use' capability."
	if strings.TrimSpace(preferredHostID) != "" {
		details["preferred_host_id"] = preferredHostID
		msg = fmt.Sprintf(
			"Target host %q is offline or lacks required capability %q.",
			preferredHostID,
			hostbridge.CapabilityMacOSComputerUse,
		)
	}
	return errno.DesktopHostUnavailable.WithMessage(msg).WithDetails(details)
}

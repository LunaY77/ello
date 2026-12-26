// Package ports defines the leaf interfaces, shared security/text helpers,
// capability routing resolvers, and atomic file persistence primitives shared
// across Ello's browser and computer automation subpackages.
//
// Invariants:
//   - This package is an acyclic leaf of biz/service/automation: it MUST NOT
//     import browser/, computer/, or the root automation package.
//   - WriteJSONAtomic delegates exclusively to server/pkg/safefs.ReplaceFileAtomic
//     with fail-closed symlink/junction checks and owner-only permissions.
package ports

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/hostbridge/hub"
	"github.com/LunaY77/ello/server/biz/service/hostbridge/protocol"
	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

// Compile-time assertions guaranteeing direct injection without wrapper glue.
var (
	_ HostBridgeDispatcher = (*hub.Bridge)(nil)
	_ InboxStore           = (*inbox.Service)(nil)
	_ PermissionEvaluator  = (*permission.Engine)(nil)
)

// FixedPasswordMask replaces variable-length bullet runs and password field
// readbacks with a constant 8-bullet mask to prevent password length leaks.
const FixedPasswordMask = "\u2022\u2022\u2022\u2022\u2022\u2022\u2022\u2022"

var (
	bulletRunRe       = regexp.MustCompile(`[•●]{3,}`)
	passwordTextboxRe = regexp.MustCompile(`(?i)(textbox\s+["'][^"']*(?:password|passcode|secret|pin|token|api\s*key)[^"']*["'][^:\n]*:\s*)(.+)$`)
)

// HostBridgeDispatcher decouples browser and computer automation services from
// the hostbridge package so a live *hostbridge.Bridge can be injected directly
// during application assembly.
type HostBridgeDispatcher interface {
	Registry() *hub.Registry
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

// InboxStore abstracts Inbox card creation, listing, lookup, and resolution
// for browser handoff, browser write approval, and computer foreground approval flows.
type InboxStore interface {
	CreateItem(ctx context.Context, in inbox.CreateItemInput) (*inbox.ItemView, error)
	GetItem(ctx context.Context, itemID string) (*inbox.ItemView, error)
	ListItems(ctx context.Context, opts inbox.ListOptions) (*inbox.Page, error)
	Resolve(ctx context.Context, itemID string, in inbox.ResolveInput) (*inbox.ResolutionResult, error)
}

// HandoffResumeWakeRequest carries tab and resolution context used to wake an
// idle session after a human hands browser control back to the agent.
type HandoffResumeWakeRequest struct {
	SessionID       string
	BrowserTabID    string
	URL             string
	Title           string
	Action          string
	Note            *string
	ControlEpoch    int64
	ResolvedInboxID *string
}

// HandoffSessionWaker wakes an idle session linked to a browser tab after
// human handoff completion so the Bot automatically continues browser work.
type HandoffSessionWaker interface {
	WakeIfIdle(ctx context.Context, req HandoffResumeWakeRequest) (woken bool, runID *string, err error)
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

// ResolveBrowserRoute chooses between an online desktop webview_browser host
// and the local headless browser pool without mutating the dispatcher.
func ResolveBrowserRoute(
	dispatcher HostBridgeDispatcher,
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
	if dispatcher == nil || dispatcher.Registry() == nil {
		return protocol.RouteDecision{
			Target: protocol.BrowserTargetHeadless,
			Reason: "desktop_offline_headless_degrade",
		}
	}
	info, _, ok := dispatcher.Registry().FindCapableHost(protocol.CapabilityWebviewBrowser, preferredHostID,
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

// ResolveComputerRoute resolves an online desktop host advertising the
// macos_computer_use capability. If no matching host is online, it honestly
// returns errno.DesktopHostUnavailable (HTTP 503).
func ResolveComputerRoute(dispatcher HostBridgeDispatcher, preferredHostID string) (protocol.HostInfo, error) {
	if dispatcher == nil || dispatcher.Registry() == nil {
		return protocol.HostInfo{}, computerHostUnavailableErr(preferredHostID)
	}
	info, _, ok := dispatcher.Registry().FindCapableHost(protocol.CapabilityMacOSComputerUse, preferredHostID,
		preferredHostID != "",
	)
	if !ok {
		return protocol.HostInfo{}, computerHostUnavailableErr(preferredHostID)
	}
	return info, nil
}

func computerHostUnavailableErr(preferredHostID string) error {
	details := map[string]string{
		"required_capability": string(protocol.CapabilityMacOSComputerUse),
	}
	msg := "Computer Use requires an online desktop host with 'macos_computer_use' capability."
	if strings.TrimSpace(preferredHostID) != "" {
		details["preferred_host_id"] = preferredHostID
		msg = fmt.Sprintf(
			"Target host %q is offline or lacks required capability %q.",
			preferredHostID, protocol.CapabilityMacOSComputerUse,
		)
	}
	return errno.DesktopHostUnavailable.WithMessage(msg).WithDetails(details)
}

// NormalizePasswordMasks normalizes bullet sequences and password textbox
// readback lines to the constant FixedPasswordMask.
func NormalizePasswordMasks(text string) string {
	if text == "" {
		return ""
	}
	masked := bulletRunRe.ReplaceAllString(text, FixedPasswordMask)
	lines := strings.Split(masked, "\n")
	for i, line := range lines {
		loc := passwordTextboxRe.FindStringSubmatchIndex(line)
		if len(loc) < 6 {
			continue
		}
		val := strings.TrimSpace(line[loc[4]:loc[5]])
		if val != "" && val != "[REDACTED]" && val != FixedPasswordMask {
			lines[i] = line[:loc[4]] + FixedPasswordMask
		}
	}
	return strings.Join(lines, "\n")
}

// SanitizeText scrubs secrets via redactor and normalizes password masks.
func SanitizeText(redactor *eventbus.SecretRedactor, text string, extraSecrets []string) string {
	if text == "" {
		return ""
	}
	r := redactor
	if r == nil {
		r = eventbus.NewSecretRedactor()
	}
	return NormalizePasswordMasks(r.RedactText(text, extraSecrets...))
}

// SanitizeSlice applies SanitizeText to every element of items, always returning
// a non-nil slice so JSON responses serialize [] instead of null.
func SanitizeSlice(redactor *eventbus.SecretRedactor, items []string, extraSecrets []string) []string {
	if len(items) == 0 {
		return []string{}
	}
	out := make([]string, len(items))
	for i, item := range items {
		out[i] = SanitizeText(redactor, item, extraSecrets)
	}
	return out
}

// WriteJSONAtomic encodes payload as indented JSON and atomically publishes it
// to dst with strict parent-chain symlink/junction checks and fail-closed
// owner-only permissions via server/pkg/safefs.ReplaceFileAtomic.
func WriteJSONAtomic(dst string, payload any) error {
	encoded, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return fmt.Errorf("encode json: %w", err)
	}
	encoded = append(encoded, '\n')
	if err := safefs.ReplaceFileAtomic(dst, encoded, 0o600, true); err != nil {
		return fmt.Errorf("atomic write %s: %w", dst, err)
	}
	return nil
}

// FirstNonEmpty returns the first string in vals that is non-empty after trimming.
func FirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// DerefStr dereferences p or returns "" when nil.
func DerefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// CloneStrPtr returns a copy of p to avoid shared pointer aliasing.
func CloneStrPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// NonEmptyStrPtr returns a pointer to s if non-blank, otherwise nil.
func NonEmptyStrPtr(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	v := s
	return &v
}

// RedactedStrPtr returns a pointer to the sanitized text of s if non-blank.
func RedactedStrPtr(redactor *eventbus.SecretRedactor, s string, extra []string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	v := SanitizeText(redactor, s, extra)
	return &v
}

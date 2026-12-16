package automation

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	// ComputerUseEnvVar enables Computer Use when set to a truthy value.
	ComputerUseEnvVar = "ELLO_ALLOW_COMPUTER_USE"
	// ComputerUseConfigFilename is the toggle file stored under ELLO_HOME.
	ComputerUseConfigFilename = "computer-use.json"
	// MaxComputerInputRunes caps text/value input length per computer action.
	MaxComputerInputRunes = 4096
)

var (
	l3BlockedBundleIDs = []string{
		"com.1password", "com.agilebits.onepassword", "2bua8c4s2c.com.1password",
		"com.bitwarden", "org.keepassxc", "org.keepassx",
		"com.dashlane", "com.lastpass", "com.nordpass",
		"in.sinew.enpass", "com.siber.roboform", "com.roboform",
		"me.proton.pass", "ch.protonmail.pass",
		"com.apple.keychainaccess", "com.apple.passwords",
		"com.apple.systempreferences", "com.apple.systemsettings",
		"com.apple.securityagent", "com.apple.coreservicesuiagent",
		"com.apple.usernotificationcenter", "com.apple.authorizationhost",
		"com.apple.localauthentication",
	}

	l3BundleFamilyPrefixes = []string{
		"com.agilebits.onepassword", "2bua8c4s2c.com.1password",
		"in.sinew.enpass", "com.apple.localauthentication",
		"com.apple.securityagent", "com.apple.authorizationhost",
	}

	l3BlockedAppNames = map[string]struct{}{
		"1password": {}, "1password 7": {}, "1password 8": {}, "onepassword": {},
		"bitwarden": {}, "keychain access": {}, "keychain": {}, "passwords": {},
		"keepassxc": {}, "keepass": {}, "dashlane": {}, "lastpass": {},
		"enpass": {}, "nordpass": {}, "proton pass": {}, "roboform": {},
		"system settings": {}, "system preferences": {}, "privacy & security": {},
		"securityagent": {}, "coreservicesuiagent": {}, "usernotificationcenter": {},
		"authorizationhost": {}, "localauthentication": {}, "localauthenticationui": {},
		"os_security_prompt": {},
		"钥匙串访问":              {}, "钥匙串": {}, "密码": {}, "系统设置": {}, "系统偏好设置": {}, "隐私与安全性": {},
	}

	l3NameKeywords = []string{
		"1password", "onepassword", "bitwarden", "keepass", "keychain",
		"dashlane", "lastpass", "enpass", "nordpass", "proton pass", "protonpass",
		"roboform", "system settings", "systemsettings", "system preferences",
		"systempreferences", "securityagent", "coreservicesuiagent",
		"usernotificationcenter", "authorizationhost", "localauthentication",
		"os_security_prompt", "钥匙串访问", "钥匙串", "系统设置", "系统偏好设置", "隐私与安全性",
	}

	l3WindowTitleKeywords = []string{
		"os_security_prompt", "touch id", "wants to use your confidential information",
		"privacy & security", "keychain", "钥匙串", "隐私与安全性", "触控 id", "系统设置", "系统偏好设置",
	}

	trailingAppSuffixRe = regexp.MustCompile(`(?i)(?:\.(?:app|exe|bin))+$`)
	whitespaceRe        = regexp.MustCompile(`\s+`)
	compactSepRe        = regexp.MustCompile(`[\s_-]+`)
	hotkeySplitRe       = regexp.MustCompile(`[+\-\s,]+`)

	l3CompactAppNames = func() map[string]struct{} {
		m := make(map[string]struct{}, len(l3BlockedAppNames))
		for name := range l3BlockedAppNames {
			m[compactSepRe.ReplaceAllString(name, "")] = struct{}{}
		}
		return m
	}()

	keyAliases = map[string]string{
		"command": "cmd", "cmd": "cmd", "meta": "cmd", "super": "cmd", "win": "cmd", "windows": "cmd",
		"leftmeta": "cmd", "rightmeta": "cmd", "metaleft": "cmd", "metaright": "cmd",
		"meta_l": "cmd", "meta_r": "cmd", "lmeta": "cmd", "rmeta": "cmd",
		"commandleft": "cmd", "commandright": "cmd", "leftcommand": "cmd", "rightcommand": "cmd",
		"cmdleft": "cmd", "cmdright": "cmd", "leftcmd": "cmd", "rightcmd": "cmd",
		"super_l": "cmd", "super_r": "cmd", "leftsuper": "cmd", "rightsuper": "cmd",
		"superleft": "cmd", "superright": "cmd", "win_l": "cmd", "win_r": "cmd",
		"lwin": "cmd", "rwin": "cmd", "winleft": "cmd", "winright": "cmd",
		"leftwin": "cmd", "rightwin": "cmd", "windowsleft": "cmd", "windowsright": "cmd",
		"leftwindows": "cmd", "rightwindows": "cmd",

		"control": "ctrl", "ctrl": "ctrl",
		"leftctrl": "ctrl", "rightctrl": "ctrl", "ctrlleft": "ctrl", "ctrlright": "ctrl",
		"ctrl_l": "ctrl", "ctrl_r": "ctrl", "lctrl": "ctrl", "rctrl": "ctrl",
		"controlleft": "ctrl", "controlright": "ctrl", "leftcontrol": "ctrl", "rightcontrol": "ctrl",
		"control_l": "ctrl", "control_r": "ctrl",

		"option": "alt", "opt": "alt", "alt": "alt",
		"leftalt": "alt", "rightalt": "alt", "altleft": "alt", "altright": "alt",
		"alt_l": "alt", "alt_r": "alt", "lalt": "alt", "ralt": "alt",
		"optionleft": "alt", "optionright": "alt", "leftoption": "alt", "rightoption": "alt",
		"optleft": "alt", "optright": "alt", "leftopt": "alt", "rightopt": "alt",

		"shift": "shift", "leftshift": "shift", "rightshift": "shift",
		"shiftleft": "shift", "shiftright": "shift", "shift_l": "shift", "shift_r": "shift",
		"lshift": "shift", "rshift": "shift",

		"escape": "esc", "esc": "esc",
		"backspace": "backspace", "delete": "backspace", "del": "backspace", "forwarddelete": "backspace",
		"space": "space", "spacebar": "space", "space_bar": "space",
	}

	explicitWinModifiers = map[string]struct{}{
		"win": {}, "windows": {}, "super": {}, "super_l": {}, "super_r": {},
		"leftsuper": {}, "rightsuper": {}, "superleft": {}, "superright": {},
		"win_l": {}, "win_r": {}, "lwin": {}, "rwin": {}, "winleft": {}, "winright": {},
		"leftwin": {}, "rightwin": {}, "windowsleft": {}, "windowsright": {},
		"leftwindows": {}, "rightwindows": {},
	}

	modifierOrder = map[string]int{
		"cmd": 0, "ctrl": 1, "alt": 2, "shift": 3,
	}

	blockedHotkeyCombos = map[string]string{
		"cmd+q":               "macOS Quit Application (Cmd+Q)",
		"cmd+ctrl+q":          "macOS Lock Screen (Cmd+Ctrl+Q)",
		"cmd+shift+q":         "macOS Log Out (Cmd+Shift+Q)",
		"cmd+alt+esc":         "macOS Force Quit Applications (Cmd+Alt+Esc)",
		"cmd+shift+backspace": "macOS Empty Trash (Cmd+Shift+Backspace)",
		"cmd+space":           "System Launcher / Spotlight (Cmd+Space)",
		"alt+f4":              "Windows Close Window (Alt+F4)",
		"cmd+l":               "Windows Lock Screen (Win+L)",
		"ctrl+shift+esc":      "Windows Task Manager (Ctrl+Shift+Esc)",
		"ctrl+alt+backspace":  "System Attention Sequence (Ctrl+Alt+Del)",
	}
)

// NormalizeAppNameForPolicy strips directory paths and bundle suffixes
// (.app/.exe/.bin), returning both space-normalized and separator-compacted forms.
func NormalizeAppNameForPolicy(raw string) (normalized, compact string) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return "", ""
	}
	text = strings.TrimRight(text, `/\`)
	if idx := strings.LastIndexAny(text, `/\`); idx >= 0 {
		text = text[idx+1:]
	}
	text = trailingAppSuffixRe.ReplaceAllString(text, "")
	normalized = whitespaceRe.ReplaceAllString(strings.ToLower(strings.TrimSpace(text)), " ")
	compact = compactSepRe.ReplaceAllString(normalized, "")
	return normalized, compact
}

// IsL3BlockedTarget checks whether appName, bundleID, or windowTitle hits a
// non-bypassable L3 protected application or OS security prompt.
func IsL3BlockedTarget(appName, bundleID, windowTitle string) (reasonCode, reason string, blocked bool) {
	if isBlockedBundleID(bundleID) {
		return "l3_protected_app_bundle",
			fmt.Sprintf("Hard-blocked L3 target app bundle %q (password manager / keychain / OS security prompt).", bundleID),
			true
	}
	norm, compact := NormalizeAppNameForPolicy(appName)
	if norm != "" {
		if _, ok := l3BlockedAppNames[norm]; ok {
			return "l3_protected_app_name",
				fmt.Sprintf("Hard-blocked L3 target application %q (password manager / keychain / OS security prompt).", appName),
				true
		}
		if _, ok := l3CompactAppNames[compact]; ok {
			return "l3_protected_app_name",
				fmt.Sprintf("Hard-blocked L3 target application %q (password manager / keychain / OS security prompt).", appName),
				true
		}
		for _, kw := range l3NameKeywords {
			if strings.Contains(norm, kw) || strings.Contains(compact, kw) {
				return "l3_protected_app_name",
					fmt.Sprintf("Hard-blocked L3 target application %q (password manager / keychain / OS security prompt).", appName),
					true
			}
		}
	}
	title := strings.ToLower(strings.TrimSpace(windowTitle))
	if title != "" {
		for _, kw := range l3WindowTitleKeywords {
			if strings.Contains(title, kw) {
				return "l3_os_security_prompt",
					fmt.Sprintf("Hard-blocked L3 OS security/credential prompt window %q.", windowTitle),
					true
			}
		}
	}
	return "", "", false
}

// AssertNotL3BlockedTarget returns errno.HardBlockedL3 (403) when the target
// hits any protected app, bundle ID, or OS security prompt.
func AssertNotL3BlockedTarget(appName, bundleID, windowTitle string) error {
	code, reason, blocked := IsL3BlockedTarget(appName, bundleID, windowTitle)
	if !blocked {
		return nil
	}
	details := map[string]string{"reason_code": code}
	if appName != "" {
		details["app_name"] = appName
	}
	if bundleID != "" {
		details["bundle_id"] = bundleID
	}
	return errno.HardBlockedL3.WithMessage(reason).WithDetails(details)
}

func isBlockedBundleID(bundleID string) bool {
	b := strings.ToLower(strings.TrimSpace(bundleID))
	if b == "" {
		return false
	}
	for _, entry := range l3BlockedBundleIDs {
		if b == entry || strings.HasPrefix(b, entry+".") || strings.HasPrefix(b, entry+"-") {
			return true
		}
	}
	for _, pref := range l3BundleFamilyPrefixes {
		if strings.HasPrefix(b, pref) {
			return true
		}
	}
	return false
}

// NormalizeKeyCombo canonicalizes modifier aliases, Unicode symbols, letter
// case, and key ordering into a deterministic '+'-joined signature.
func NormalizeKeyCombo(keys []string) string {
	seen := make(map[string]struct{}, len(keys))
	ordered := make([]string, 0, len(keys))
	for _, raw := range keys {
		for _, tok := range tokenizeKeyInput(raw) {
			mapped, ok := keyAliases[tok]
			if !ok {
				mapped = tok
			}
			if _, dup := seen[mapped]; dup {
				continue
			}
			seen[mapped] = struct{}{}
			ordered = append(ordered, mapped)
		}
	}
	slices.SortFunc(ordered, func(a, b string) int {
		oa := modifierOrderOrDefault(a)
		ob := modifierOrderOrDefault(b)
		if oa != ob {
			if oa < ob {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	})
	return strings.Join(ordered, "+")
}

// AssertNotBlockedHotkey checks keys, key+modifiers, and their union against
// destructive cross-platform hotkeys (case-insensitive, order-independent).
// When platform is unknown, both macOS and Windows shortcuts are blocked.
func AssertNotBlockedHotkey(keys []string, key *string, modifiers []string, platform string) error {
	cleanKeys := nonBlankTokens(keys)
	cleanMods := nonBlankTokens(modifiers)
	singleKey := normalizeSingleKeyToken(key)

	candidates := make([][]string, 0, 3)
	if len(cleanKeys) > 0 {
		candidates = append(candidates, cleanKeys)
	}
	if singleKey != "" || len(cleanMods) > 0 {
		combo := append([]string(nil), cleanMods...)
		if singleKey != "" {
			combo = append(combo, singleKey)
		}
		candidates = append(candidates, combo)
	}
	if len(cleanKeys) > 0 && (singleKey != "" || len(cleanMods) > 0) {
		combined := make([]string, 0, len(cleanKeys)+len(cleanMods)+1)
		combined = append(combined, cleanKeys...)
		combined = append(combined, cleanMods...)
		if singleKey != "" {
			combined = append(combined, singleKey)
		}
		candidates = append(candidates, combined)
	}
	for _, cand := range candidates {
		if err := checkSingleHotkeyCandidate(cand, platform); err != nil {
			return err
		}
	}
	return nil
}

func checkSingleHotkeyCandidate(rawTokens []string, platform string) error {
	if len(rawTokens) == 0 {
		return nil
	}
	normalized := NormalizeKeyCombo(rawTokens)
	if normalized == "" {
		return nil
	}
	normPlatform := strings.ToLower(strings.TrimSpace(platform))
	if normalized == "cmd+l" && normPlatform == "darwin" {
		if !hasExplicitWinModifier(rawTokens) {
			return nil
		}
	}
	if label, blocked := blockedHotkeyCombos[normalized]; blocked {
		return errno.HardBlockedL3.
			WithMessage(fmt.Sprintf("Hard-blocked destructive system shortcut: %s.", label)).
			WithDetails(map[string]string{
				"reason_code":      "COMPUTER_DANGEROUS_HOTKEY_BLOCKED",
				"normalized_combo": normalized,
				"shortcut":         label,
			})
	}
	return nil
}

func hasExplicitWinModifier(rawTokens []string) bool {
	for _, raw := range rawTokens {
		for _, tok := range tokenizeKeyInput(raw) {
			if _, ok := explicitWinModifiers[tok]; ok {
				return true
			}
		}
	}
	return false
}

func tokenizeKeyInput(raw string) []string {
	replacer := strings.NewReplacer(
		"\u2318", " cmd ",
		"\u2325", " alt ",
		"\u2303", " ctrl ",
		"\u21e7", " shift ",
		"\u238b", " esc ",
		"\u232b", " backspace ",
		"\u2326", " backspace ",
	)
	expanded := replacer.Replace(raw)
	parts := hotkeySplitRe.Split(expanded, -1)
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		trimmed := strings.ToLower(strings.TrimSpace(p))
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func nonBlankTokens(items []string) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		if item == " " {
			out = append(out, "space")
			continue
		}
		if strings.TrimSpace(item) != "" {
			out = append(out, item)
		}
	}
	return out
}

func normalizeSingleKeyToken(key *string) string {
	if key == nil {
		return ""
	}
	if *key == " " {
		return "space"
	}
	return strings.TrimSpace(*key)
}

func modifierOrderOrDefault(tok string) int {
	if ord, ok := modifierOrder[tok]; ok {
		return ord
	}
	return 100
}

// ValidateComputerInputBounds enforces optional screen region containment,
// input length limits, and NUL-byte rejection on ComputerActionRequest.
func ValidateComputerInputBounds(req ComputerActionRequest, bounds *ScreenRegionBounds) error {
	if bounds != nil {
		if req.X != nil && req.Y != nil && !bounds.Contains(*req.X, *req.Y) {
			return errno.Forbidden.
				WithMessage("Target coordinates fall outside allowed screen region bounds.").
				WithDetails(map[string]string{"reason_code": "screen_region_out_of_bounds"})
		}
		if req.ToX != nil && req.ToY != nil && !bounds.Contains(*req.ToX, *req.ToY) {
			return errno.Forbidden.
				WithMessage("Drag destination coordinates fall outside allowed screen region bounds.").
				WithDetails(map[string]string{"reason_code": "screen_region_out_of_bounds"})
		}
	}
	for _, textPtr := range []*string{req.Text, req.Value} {
		if textPtr == nil {
			continue
		}
		if strings.ContainsRune(*textPtr, '\x00') {
			return errno.ValidationError.WithMessage("Computer text input must not contain NUL bytes.")
		}
		if len([]rune(*textPtr)) > MaxComputerInputRunes {
			return errno.ValidationError.WithMessage(
				fmt.Sprintf("Computer text input exceeds maximum length of %d characters.", MaxComputerInputRunes),
			)
		}
	}
	return nil
}

// RequiresL2ForegroundApproval reports whether req requires elevated HITL
// approval (foreground delivery, full-desktop scope, or hotkey/drag actions).
func RequiresL2ForegroundApproval(req ComputerActionRequest) bool {
	if req.EffectiveDeliveryMode() == DeliveryForeground || req.EffectiveScope() == ScopeDesktop {
		return true
	}
	return req.Action == ComputerActionHotkey || req.Action == ComputerActionDrag
}

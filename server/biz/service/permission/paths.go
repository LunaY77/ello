package permission

import (
	"fmt"
	"net/url"
	"strings"
)

var l3AppBundlePrefixes = []string{
	"com.1password.",
	"com.agilebits.onepassword",
	"2bua8c4s2c.com.1password",
	"com.bitwarden.",
	"com.apple.keychainaccess",
	"com.apple.passwords",
	"com.apple.systempreferences",
	"com.apple.systemsettings",
	"com.apple.securityagent",
	"com.apple.authorizationhost",
	"com.apple.localauthentication",
	"org.keepassxc.",
	"org.keepassx.",
	"com.dashlane.",
	"com.lastpass.",
	"in.sinew.enpass",
	"com.nordpass.",
	"me.proton.pass",
	"com.siber.roboform",
}

var l3AppNames = map[string]struct{}{
	"1password":          {},
	"1password 7":        {},
	"1password 8":        {},
	"bitwarden":          {},
	"keychain access":    {},
	"passwords":          {},
	"keepassxc":          {},
	"keepass":            {},
	"dashlane":           {},
	"lastpass":           {},
	"enpass":             {},
	"nordpass":           {},
	"proton pass":        {},
	"roboform":           {},
	"system settings":    {},
	"system preferences": {},
	"privacy & security": {},
	"securityagent":      {},
}

var l3OriginHosts = map[string]struct{}{
	"vault.bitwarden.com": {},
	"vault.bitwarden.eu":  {},
	"my.1password.com":    {},
	"start.1password.com": {},
	"app.1password.com":   {},
	"lastpass.com":        {},
	"www.lastpass.com":    {},
	"app.dashlane.com":    {},
	"pass.proton.me":      {},
}

var l3BrowserInternalPrefixes = []string{
	"chrome://settings/passwords",
	"chrome://password-manager",
	"edge://settings/passwords",
	"edge://wallet",
	"brave://settings/passwords",
	"about:logins",
}

var localhostHosts = map[string]struct{}{
	"localhost": {},
	"127.0.0.1": {},
	"::1":       {},
}

// IsLocalhostOrigin strictly checks whether urlOrigin points to a local
// loopback HTTP(S) origin (rejecting lookalikes like localhost.evil.com).
func IsLocalhostOrigin(urlOrigin string) bool {
	trimmed := strings.TrimSpace(urlOrigin)
	if trimmed == "" {
		return false
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	_, ok := localhostHosts[strings.ToLower(u.Hostname())]
	return ok
}

// CheckL3Metadata inspects target app bundle IDs, app names, and URL origins
// against non-bypassable L3 credential/vault/privacy guardrails.
func CheckL3Metadata(meta RiskMetadata) (code, reason string, hit bool) {
	if bundle := strings.ToLower(strings.TrimSpace(meta.AppBundleID)); bundle != "" {
		for _, pref := range l3AppBundlePrefixes {
			if bundle == pref || strings.HasPrefix(bundle, pref) {
				return "l3_protected_app_bundle",
					fmt.Sprintf("Hard-blocked L3 target app bundle '%s' (vault/keychain/privacy settings).", meta.AppBundleID),
					true
			}
		}
	}
	if appName := strings.ToLower(strings.TrimSpace(meta.AppName)); appName != "" {
		_, exact := l3AppNames[appName]
		if exact || containsAnySubstring(appName, "1password", "bitwarden", "keepass", "keychain") {
			return "l3_protected_app_name",
				fmt.Sprintf("Hard-blocked L3 target application '%s' (vault/keychain/privacy settings).", meta.AppName),
				true
		}
	}
	return checkL3Origin(strings.TrimSpace(meta.URLOrigin))
}

func checkL3Origin(origin string) (string, string, bool) {
	if origin == "" {
		return "", "", false
	}
	lowered := strings.ToLower(origin)
	for _, pref := range l3BrowserInternalPrefixes {
		if strings.HasPrefix(lowered, pref) {
			return "l3_browser_vault_url",
				fmt.Sprintf("Hard-blocked L3 browser credential settings URL '%s'.", origin),
				true
		}
	}
	u, err := url.Parse(origin)
	if err != nil {
		return "", "", false
	}
	host := strings.ToLower(u.Hostname())
	_, exact := l3OriginHosts[host]
	if exact || strings.HasSuffix(host, ".1password.com") || strings.HasSuffix(host, ".bitwarden.com") {
		return "l3_vault_origin",
			fmt.Sprintf("Hard-blocked L3 credential manager origin '%s'.", origin),
			true
	}
	return "", "", false
}

func containsAnySubstring(s string, needles ...string) bool {
	for _, n := range needles {
		if strings.Contains(s, n) {
			return true
		}
	}
	return false
}

// InspectPath evaluates a single filesystem path for NUL bytes, Windows
// drive-relative paths, extended prefixes, realpath containment, symlink/NTFS
// Junction escapes, L3 protected credentials/databases, L2 sensitive worktree
// files, NTFS ADS streams, trailing dot/space smuggling, and reserved device names.
func InspectPath(rawPath string, policy Policy, isWrite bool) PathCheckResult {
	if strings.ContainsRune(rawPath, '\x00') {
		return PathCheckResult{
			RawPath:    rawPath,
			RiskLevel:  RiskL3,
			ReasonCode: "l3_null_byte_path",
			Reason:     "Null byte in path is forbidden.",
		}
	}

	roots := normalizeRoots(policy)
	realRoots := make([]string, len(roots))
	for i, pair := range roots {
		realRoots[i] = pair.real
	}

	if isWindowsDriveRelativePath(rawPath) {
		return inspectDriveRelativePath(rawPath, policy)
	}

	rawCWD, realCWD := effectiveCWD(policy, roots)
	unnormalized, lexicalMapped := anchorPaths(rawPath, rawCWD, realCWD, roots)
	resolved, traversedLinkInRoot, escapedLinkInRoot := resolveUnnormalizedPath(unnormalized, realRoots)

	withinRoots := len(realRoots) == 0 || (!escapedLinkInRoot && anyRelativeTo(resolved, realRoots))

	if code, reason, hit := checkL3ProtectedPath(resolved, rawPath, policy); hit {
		return PathCheckResult{
			RawPath:            rawPath,
			ResolvedPath:       resolved,
			WithinAllowedRoots: withinRoots,
			RiskLevel:          RiskL3,
			ReasonCode:         code,
			Reason:             reason,
		}
	}

	if len(realRoots) > 0 && escapedLinkInRoot {
		return PathCheckResult{
			RawPath:         rawPath,
			ResolvedPath:    resolved,
			IsSymlinkEscape: true,
			RiskLevel:       RiskL3,
			ReasonCode:      "l3_symlink_escape",
			Reason:          fmt.Sprintf("Hard-blocked L3 symlink/junction escape outside allowed roots: '%s' -> '%s'.", rawPath, resolved),
		}
	}

	if len(realRoots) > 0 && !withinRoots {
		return inspectOutOfRootPath(rawPath, resolved, lexicalMapped, realRoots, traversedLinkInRoot)
	}

	if code, reason, hit := checkL2SensitiveWorktreePath(resolved, rawPath); hit {
		return PathCheckResult{
			RawPath:            rawPath,
			ResolvedPath:       resolved,
			WithinAllowedRoots: withinRoots,
			RiskLevel:          RiskL2,
			ReasonCode:         code,
			Reason:             reason,
		}
	}

	if res, blocked := checkWindowsPathSmuggling(rawPath, resolved, withinRoots); blocked {
		return res
	}

	risk := RiskL0
	reasonCode := "workspace_read"
	if isWrite {
		risk = RiskL1
		reasonCode = "workspace_write"
	}
	return PathCheckResult{
		RawPath:            rawPath,
		ResolvedPath:       resolved,
		WithinAllowedRoots: withinRoots,
		RiskLevel:          risk,
		ReasonCode:         reasonCode,
		Reason:             "Path is contained within allowed workspace roots.",
	}
}

func inspectDriveRelativePath(rawPath string, policy Policy) PathCheckResult {
	resolved := realpathClean(expandHome(stripWindowsExtendedPrefix(rawPath)))
	if code, reason, hit := checkL3ProtectedPath(resolved, rawPath, policy); hit {
		return PathCheckResult{
			RawPath:      rawPath,
			ResolvedPath: resolved,
			RiskLevel:    RiskL3,
			ReasonCode:   code,
			Reason:       reason,
		}
	}
	return PathCheckResult{
		RawPath:      rawPath,
		ResolvedPath: resolved,
		RiskLevel:    RiskL2,
		ReasonCode:   "l2_windows_drive_relative_path",
		Reason: fmt.Sprintf(
			"Windows drive-relative path '%s' is outside safe workspace containment and requires L2 approval.",
			rawPath,
		),
	}
}

func inspectOutOfRootPath(
	rawPath, resolved, lexicalMapped string,
	realRoots []string,
	traversedLinkInRoot bool,
) PathCheckResult {
	symlinkEscape := traversedLinkInRoot || anyRelativeTo(lexicalMapped, realRoots)
	if !symlinkEscape {
		for _, r := range realRoots {
			if hasSymlinkComponentInsideRoot(lexicalMapped, r) {
				symlinkEscape = true
				break
			}
		}
	}
	if symlinkEscape {
		return PathCheckResult{
			RawPath:         rawPath,
			ResolvedPath:    resolved,
			IsSymlinkEscape: true,
			RiskLevel:       RiskL3,
			ReasonCode:      "l3_symlink_escape",
			Reason:          fmt.Sprintf("Hard-blocked L3 symlink escape outside allowed roots: '%s' -> '%s'.", rawPath, resolved),
		}
	}
	return PathCheckResult{
		RawPath:      rawPath,
		ResolvedPath: resolved,
		RiskLevel:    RiskL2,
		ReasonCode:   "l2_out_of_root",
		Reason:       fmt.Sprintf("Path '%s' resolves outside allowed workspace roots ('%s').", rawPath, resolved),
	}
}

func checkWindowsPathSmuggling(rawPath, resolved string, withinRoots bool) (PathCheckResult, bool) {
	if hasWindowsExtendedPrefix(rawPath) {
		effectiveWithin := withinRoots
		if strings.HasPrefix(rawPath, `\\.\`) || strings.HasPrefix(rawPath, `//./`) {
			effectiveWithin = false
		}
		return PathCheckResult{
			RawPath:            rawPath,
			ResolvedPath:       resolved,
			WithinAllowedRoots: effectiveWithin,
			RiskLevel:          RiskL2,
			ReasonCode:         "l2_windows_extended_prefix",
			Reason:             fmt.Sprintf("Windows extended device path prefix '%s' requires L2 approval.", rawPath),
		}, true
	}
	if HasNTFSADSSyntax(rawPath) {
		return PathCheckResult{
			RawPath:            rawPath,
			ResolvedPath:       resolved,
			WithinAllowedRoots: withinRoots,
			RiskLevel:          RiskL2,
			ReasonCode:         "l2_ntfs_ads_path",
			Reason:             fmt.Sprintf("NTFS alternate data stream path '%s' requires L2 approval.", rawPath),
		}, true
	}
	if hasWindowsReservedDeviceName(rawPath) {
		return PathCheckResult{
			RawPath:            rawPath,
			ResolvedPath:       resolved,
			WithinAllowedRoots: withinRoots,
			RiskLevel:          RiskL2,
			ReasonCode:         "l2_windows_reserved_device_name",
			Reason:             fmt.Sprintf("Windows reserved device name in path '%s' requires L2 approval.", rawPath),
		}, true
	}
	if hasTrailingDotOrSpace(rawPath) {
		return PathCheckResult{
			RawPath:            rawPath,
			ResolvedPath:       resolved,
			WithinAllowedRoots: withinRoots,
			RiskLevel:          RiskL2,
			ReasonCode:         "l2_windows_trailing_dot_space",
			Reason:             fmt.Sprintf("Windows trailing dot/space smuggling path '%s' requires L2 approval.", rawPath),
		}, true
	}
	return PathCheckResult{}, false
}

package permission

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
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

var elloDBFilenames = map[string]struct{}{
	"ello.db":         {},
	"ello.db-wal":     {},
	"ello.db-shm":     {},
	"ello.db-journal": {},
}

var sshPrivateExact = map[string]struct{}{
	"authorized_keys":  {},
	"authorized_keys2": {},
	"identity":         {},
	"id_rsa":           {},
	"id_dsa":           {},
	"id_ecdsa":         {},
	"id_ed25519":       {},
	"id_ecdsa_sk":      {},
	"id_ed25519_sk":    {},
}

var keyFileExts = map[string]struct{}{
	".pem":         {},
	".key":         {},
	".p12":         {},
	".pfx":         {},
	".kdbx":        {},
	".keychain":    {},
	".keychain-db": {},
}

var windowsReservedDeviceNames = map[string]struct{}{
	"CON": {}, "PRN": {}, "AUX": {}, "NUL": {},
	"COM1": {}, "COM2": {}, "COM3": {}, "COM4": {}, "COM5": {},
	"COM6": {}, "COM7": {}, "COM8": {}, "COM9": {},
	"LPT1": {}, "LPT2": {}, "LPT3": {}, "LPT4": {}, "LPT5": {},
	"LPT6": {}, "LPT7": {}, "LPT8": {}, "LPT9": {},
}

var (
	ntfsADSTypeRe            = regexp.MustCompile(`^\$[A-Za-z_][A-Za-z0-9_]*$`)
	ntfsExplicitADSSegmentRe = regexp.MustCompile(`^[^:]+::\$[A-Za-z_][A-Za-z0-9_]*$`)
)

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

func isASCIIAlpha(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

// hasWindowsExtendedPrefix reports whether raw starts with \\?\, \\.\, //?/, or //./.
func hasWindowsExtendedPrefix(raw string) bool {
	if len(raw) < 4 {
		return false
	}
	p := raw[:4]
	return p == `\\?\` || p == `\\.\` || p == `//?/` || p == `//./`
}

// stripWindowsExtendedPrefix strips \??\UNC\, \??\, \\?\UNC\, \\?\, and \\.\
// prefixes for safe path normalization.
func stripWindowsExtendedPrefix(raw string) string {
	if len(raw) >= 8 && (raw[:4] == `\\?\` || raw[:4] == `//?/` || raw[:4] == `\??\`) {
		upper := strings.ToUpper(raw[4:8])
		if upper == `UNC\` || upper == `UNC/` {
			return `\\` + raw[8:]
		}
	}
	if len(raw) >= 4 && raw[:4] == `\??\` {
		return raw[4:]
	}
	if hasWindowsExtendedPrefix(raw) {
		return raw[4:]
	}
	return raw
}

// isWindowsDriveRelativePath detects drive-relative paths like "C:foo", "E:..\secret", or "C:".
func isWindowsDriveRelativePath(raw string) bool {
	stripped := stripWindowsExtendedPrefix(raw)
	return len(stripped) >= 2 && isASCIIAlpha(stripped[0]) && stripped[1] == ':' &&
		(len(stripped) == 2 || (stripped[2] != '/' && stripped[2] != '\\'))
}

func stripDrivePrefixForADS(raw string) string {
	stripped := stripWindowsExtendedPrefix(raw)
	if len(stripped) >= 2 && isASCIIAlpha(stripped[0]) && stripped[1] == ':' {
		return stripped[2:]
	}
	return stripped
}

func segmentHasNTFSADS(seg string, allowNamedStream bool) bool {
	if !strings.ContainsRune(seg, ':') {
		return false
	}
	if ntfsExplicitADSSegmentRe.MatchString(seg) {
		return true
	}
	if !allowNamedStream {
		return false
	}
	base, rest, _ := strings.Cut(seg, ":")
	if base == "" || rest == "" || strings.HasPrefix(rest, ":") {
		return false
	}
	if !strings.ContainsRune(rest, ':') {
		return true
	}
	streamName, streamType, _ := strings.Cut(rest, ":")
	return streamName != "" && ntfsADSTypeRe.MatchString(streamType)
}

// HasExplicitNTFSADSType reports whether rawPath contains an explicit NTFS
// attribute stream suffix such as ::$DATA or ::$INDEX_ALLOCATION.
func HasExplicitNTFSADSType(rawPath string) bool {
	rem := stripDrivePrefixForADS(rawPath)
	if !strings.Contains(rem, "::$") {
		return false
	}
	for _, seg := range splitSlashSegments(rem) {
		if ntfsExplicitADSSegmentRe.MatchString(seg) {
			return true
		}
	}
	return false
}

// HasNTFSADSSyntax detects real Windows NTFS Alternate Data Stream syntax
// (file::$TYPE, file:stream, or file:stream:$TYPE) while excluding pytest node
// IDs (a.py::test_b, a.py::TestCls::test_bar) and trailing lone colons (error:).
func HasNTFSADSSyntax(rawPath string) bool {
	rem := stripDrivePrefixForADS(rawPath)
	if !strings.ContainsRune(rem, ':') {
		return false
	}
	segs := splitSlashSegments(rem)
	if len(segs) == 0 {
		return false
	}
	for _, seg := range segs[:len(segs)-1] {
		if segmentHasNTFSADS(seg, false) {
			return true
		}
	}
	return segmentHasNTFSADS(segs[len(segs)-1], true)
}

func splitSlashSegments(raw string) []string {
	parts := strings.Split(strings.ReplaceAll(raw, `\`, "/"), "/")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func cleanWinFilenameSegment(seg string) string {
	if seg == "" || seg == "." || seg == ".." {
		return seg
	}
	withoutADS, _, _ := strings.Cut(seg, ":")
	cleaned := strings.TrimRight(withoutADS, ". ")
	if cleaned != "" {
		return cleaned
	}
	return withoutADS
}

func hasTrailingDotOrSpace(rawPath string) bool {
	rem := stripDrivePrefixForADS(rawPath)
	for _, seg := range splitSlashSegments(rem) {
		if seg == "." || seg == ".." {
			continue
		}
		base, _, _ := strings.Cut(seg, ":")
		if strings.HasSuffix(base, ".") || strings.HasSuffix(base, " ") {
			return true
		}
	}
	return false
}

func hasWindowsReservedDeviceName(rawPath string) bool {
	rem := stripDrivePrefixForADS(rawPath)
	for _, seg := range splitSlashSegments(rem) {
		if seg == "." || seg == ".." {
			continue
		}
		cleaned := cleanWinFilenameSegment(seg)
		stem, _, _ := strings.Cut(cleaned, ".")
		if _, reserved := windowsReservedDeviceNames[strings.ToUpper(stem)]; reserved {
			return true
		}
	}
	return false
}

func sanitizeSegmentsForSensitivity(pathStr string) (parts []string, baseName string, ext string) {
	cleaned := stripWindowsExtendedPrefix(pathStr)
	slash := strings.ReplaceAll(cleaned, `\`, "/")
	rawParts := strings.Split(slash, "/")
	parts = make([]string, 0, len(rawParts))
	for i, seg := range rawParts {
		if seg == "" {
			continue
		}
		// Preserve Windows drive letter segment without stripping ':'.
		if i == 0 && len(seg) == 2 && isASCIIAlpha(seg[0]) && seg[1] == ':' {
			parts = append(parts, strings.ToLower(seg))
			continue
		}
		parts = append(parts, strings.ToLower(cleanWinFilenameSegment(seg)))
	}
	if len(parts) > 0 {
		baseName = parts[len(parts)-1]
		if dot := strings.LastIndexByte(baseName, '.'); dot > 0 {
			ext = baseName[dot:]
		}
	}
	return parts, baseName, ext
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return home + p[1:]
		}
	}
	return p
}

func realpathClean(p string) string {
	cleaned := filepath.Clean(stripWindowsExtendedPrefix(p))
	if abs, err := filepath.Abs(cleaned); err == nil {
		cleaned = stripWindowsExtendedPrefix(abs)
	}
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil {
		return filepath.Clean(stripWindowsExtendedPrefix(resolved))
	}
	// Resolve deepest existing ancestor when the target file does not yet exist.
	return resolveDeepestExisting(cleaned)
}

func resolveDeepestExisting(absClean string) string {
	cur := absClean
	var tail []string
	for {
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			base := filepath.Clean(stripWindowsExtendedPrefix(resolved))
			for i := len(tail) - 1; i >= 0; i-- {
				base = filepath.Join(base, tail[i])
			}
			return filepath.Clean(base)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return absClean
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

func normCasePath(p string) string {
	cleaned := filepath.Clean(stripWindowsExtendedPrefix(p))
	if runtime.GOOS == "windows" {
		return strings.ToLower(cleaned)
	}
	return cleaned
}

func isRelativeTo(target, root string) bool {
	rel, err := filepath.Rel(normCasePath(root), normCasePath(target))
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

type rootPair struct {
	raw  string
	real string
}

func normalizeRoots(policy Policy) []rootPair {
	pairs := make([]rootPair, 0, len(policy.AllowedRoots))
	for _, r := range policy.AllowedRoots {
		if strings.TrimSpace(r) == "" {
			continue
		}
		expanded := expandHome(stripWindowsExtendedPrefix(r))
		abs, err := filepath.Abs(expanded)
		if err != nil {
			abs = filepath.Clean(expanded)
		}
		rawNorm := filepath.Clean(stripWindowsExtendedPrefix(abs))
		pairs = append(pairs, rootPair{raw: rawNorm, real: realpathClean(rawNorm)})
	}
	return pairs
}

func effectiveCWD(policy Policy, roots []rootPair) (rawCWD, realCWD string) {
	if strings.TrimSpace(policy.CWD) != "" {
		expanded := expandHome(stripWindowsExtendedPrefix(policy.CWD))
		abs, err := filepath.Abs(expanded)
		if err != nil {
			abs = filepath.Clean(expanded)
		}
		raw := filepath.Clean(stripWindowsExtendedPrefix(abs))
		return raw, realpathClean(raw)
	}
	if len(roots) > 0 {
		return roots[0].raw, roots[0].real
	}
	wd, err := os.Getwd()
	if err != nil {
		return ".", "."
	}
	raw := filepath.Clean(stripWindowsExtendedPrefix(wd))
	return raw, realpathClean(raw)
}

func isAbsCrossPlatform(p string) bool {
	if filepath.IsAbs(p) || strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`) {
		return true
	}
	return len(p) >= 3 && isASCIIAlpha(p[0]) && p[1] == ':' && (p[2] == '/' || p[2] == '\\')
}

func anchorPaths(rawPath, rawCWD, realCWD string, roots []rootPair) (unnormalized, lexicalMapped string) {
	expanded := expandHome(stripWindowsExtendedPrefix(rawPath))
	var lexicalRaw string
	if isAbsCrossPlatform(expanded) {
		unnormalized = expanded
		lexicalRaw = filepath.Clean(expanded)
	} else {
		unnormalized = joinWithoutCollapsing(realCWD, expanded)
		lexicalRaw = filepath.Clean(filepath.Join(rawCWD, expanded))
	}

	for _, pair := range roots {
		if isRelativeTo(lexicalRaw, pair.raw) {
			rel, err := filepath.Rel(normCasePath(pair.raw), normCasePath(lexicalRaw))
			if err == nil {
				return unnormalized, filepath.Clean(filepath.Join(pair.real, rel))
			}
		}
	}
	if !isAbsCrossPlatform(expanded) {
		return unnormalized, filepath.Clean(filepath.Join(realCWD, expanded))
	}
	return unnormalized, lexicalRaw
}

func joinWithoutCollapsing(base, rel string) string {
	sep := string(filepath.Separator)
	trimmedBase := strings.TrimRight(base, `/\`)
	trimmedRel := strings.TrimLeft(rel, `/\`)
	if trimmedRel == "" {
		return trimmedBase
	}
	return trimmedBase + sep + trimmedRel
}

func hasSymlinkComponentInsideRoot(lexicalMapped, realRoot string) bool {
	if !isRelativeTo(lexicalMapped, realRoot) {
		return false
	}
	rel, err := filepath.Rel(normCasePath(realRoot), normCasePath(lexicalMapped))
	if err != nil || rel == "." {
		return false
	}
	cursor := realRoot
	for _, part := range splitSlashSegments(rel) {
		cursor = filepath.Join(cursor, part)
		if isLink, lErr := isSymlinkOrReparsePoint(cursor); lErr == nil && isLink {
			return true
		}
	}
	return false
}

func splitAbsoluteAnchor(cleaned string) (anchor, rest string, ok bool) {
	if runtime.GOOS == "windows" {
		anchor = filepath.VolumeName(cleaned)
		if anchor == "" {
			return "", "", false
		}
		rest = cleaned[len(anchor):]
		if strings.HasPrefix(rest, `\`) || strings.HasPrefix(rest, "/") {
			anchor += string(filepath.Separator)
			rest = rest[1:]
		}
		return anchor, rest, true
	}
	if strings.HasPrefix(cleaned, "/") {
		return "/", cleaned[1:], true
	}
	return "", "", false
}

// readDanglingLinkTarget reads the raw target of a symlink or Windows NTFS
// reparse point via os.Readlink even when the target does not exist on disk.
func readDanglingLinkTarget(linkPath string) (string, bool) {
	rawTarget, err := os.Readlink(linkPath)
	if err != nil || strings.TrimSpace(rawTarget) == "" {
		return "", false
	}
	target := stripWindowsExtendedPrefix(rawTarget)
	if !isAbsCrossPlatform(target) {
		target = filepath.Join(filepath.Dir(linkPath), target)
	}
	return realpathClean(target), true
}

func resolveLinkStep(cursor string, parentInRoot bool, realRoots []string) (nextCursor string, escaped bool) {
	if target, resolvedOK := resolveReparseTarget(cursor); resolvedOK {
		return target, parentInRoot && len(realRoots) > 0 && !anyRelativeTo(target, realRoots)
	}
	if danglingTarget, readOK := readDanglingLinkTarget(cursor); readOK {
		return danglingTarget, parentInRoot && len(realRoots) > 0 && !anyRelativeTo(danglingTarget, realRoots)
	}
	return cursor, parentInRoot && len(realRoots) > 0
}

// resolveUnnormalizedPath walks segment-by-segment across both Windows and Unix
// so symlinks and NTFS Directory Junctions (including dangling junctions whose
// target does not exist) are inspected before any ".." collapses lexically.
// When any link inside realRoots resolves outside realRoots or cannot be proven
// to stay within realRoots, escapedOrUnresolvableInRoot is set true (fail-closed).
func resolveUnnormalizedPath(
	unnormalized string,
	realRoots []string,
) (resolved string, traversedLinkInRoot bool, escapedOrUnresolvableInRoot bool) {
	cleaned := stripWindowsExtendedPrefix(unnormalized)
	anchor, rest, ok := splitAbsoluteAnchor(cleaned)
	if !ok {
		return realpathClean(cleaned), false, false
	}
	cursor := anchor
	for _, part := range splitSlashSegments(rest) {
		switch part {
		case ".":
			continue
		case "..":
			cursor = filepath.Dir(cursor)
			continue
		}
		parentInRoot := anyRelativeTo(cursor, realRoots)
		cursor = filepath.Join(cursor, part)
		isLink, err := isSymlinkOrReparsePoint(cursor)
		if err != nil || !isLink {
			continue
		}
		if parentInRoot {
			traversedLinkInRoot = true
		}
		nextCursor, stepEscaped := resolveLinkStep(cursor, parentInRoot, realRoots)
		cursor = nextCursor
		if stepEscaped {
			escapedOrUnresolvableInRoot = true
		}
	}
	return realpathClean(cursor), traversedLinkInRoot, escapedOrUnresolvableInRoot
}

func anyRelativeTo(target string, roots []string) bool {
	for _, r := range roots {
		if isRelativeTo(target, r) {
			return true
		}
	}
	return false
}

func checkElloDBPath(resolved, rawPath string, policy Policy) (string, string, bool) {
	parts, nameLower, _ := sanitizeSegmentsForSensitivity(resolved)
	rawLower := strings.ToLower(strings.ReplaceAll(rawPath, `\`, "/"))
	if strings.Contains(rawLower, "$ello_home/ello.db") || strings.Contains(rawLower, "${ello_home}/ello.db") {
		return "l3_ello_db", fmt.Sprintf("Hard-blocked L3 access to Ello control-plane database '%s'.", rawPath), true
	}
	if _, isDB := elloDBFilenames[nameLower]; !isDB {
		return "", "", false
	}
	parentNorm := normCasePath(filepath.Dir(stripWindowsExtendedPrefix(resolved)))
	for _, candidateHome := range collectElloHomes(policy) {
		if parentNorm == normCasePath(candidateHome) {
			return "l3_ello_db", fmt.Sprintf("Hard-blocked L3 access to Ello control-plane database '%s'.", rawPath), true
		}
	}
	for _, part := range parts {
		if part == ".ello" || part == "ello_home" {
			return "l3_ello_db", fmt.Sprintf("Hard-blocked L3 access to Ello database '%s'.", rawPath), true
		}
	}
	return "", "", false
}

func collectElloHomes(policy Policy) []string {
	homes := make([]string, 0, 2)
	if strings.TrimSpace(policy.ElloHome) != "" {
		homes = append(homes, realpathClean(expandHome(stripWindowsExtendedPrefix(policy.ElloHome))))
	}
	if envHome := strings.TrimSpace(os.Getenv("ELLO_HOME")); envHome != "" {
		homes = append(homes, realpathClean(expandHome(stripWindowsExtendedPrefix(envHome))))
	}
	return homes
}

func checkL3ProtectedPath(resolved, rawPath string, policy Policy) (string, string, bool) {
	if code, reason, hit := checkElloDBPath(resolved, rawPath, policy); hit {
		return code, reason, true
	}
	parts, nameLower, ext := sanitizeSegmentsForSensitivity(resolved)
	if isSSHPrivateKeyPath(parts, nameLower, ext, rawPath) {
		return "l3_ssh_private_key", fmt.Sprintf("Hard-blocked L3 access to SSH private/auth key '%s'.", rawPath), true
	}
	if isGPGPrivateKeyPath(parts, nameLower, ext) {
		return "l3_gpg_private_key", fmt.Sprintf("Hard-blocked L3 access to GPG private key material '%s'.", rawPath), true
	}
	if isKeychainOrVaultPath(parts, ext, rawPath) {
		return "l3_keychain_or_vault", fmt.Sprintf("Hard-blocked L3 access to OS keychain/privacy/vault path '%s'.", rawPath), true
	}
	return "", "", false
}

func isSSHPrivateKeyPath(parts []string, nameLower, ext, rawPath string) bool {
	if containsPart(parts, ".ssh") && isPrivateSSHName(nameLower, ext) {
		return true
	}
	rawLower := strings.ToLower(strings.ReplaceAll(stripWindowsExtendedPrefix(rawPath), `\`, "/"))
	if strings.Contains(rawLower, "/.ssh/") || strings.HasPrefix(rawLower, ".ssh/") {
		tail := rawLower
		if idx := strings.LastIndexByte(rawLower, '/'); idx >= 0 {
			tail = rawLower[idx+1:]
		}
		cleanTail := cleanWinFilenameSegment(tail)
		tailExt := ""
		if dot := strings.LastIndexByte(cleanTail, '.'); dot > 0 {
			tailExt = cleanTail[dot:]
		}
		return isPrivateSSHName(cleanTail, tailExt)
	}
	return false
}

func isPrivateSSHName(nameLower, ext string) bool {
	if strings.HasSuffix(nameLower, ".pub") {
		return false
	}
	if _, exact := sshPrivateExact[nameLower]; exact {
		return true
	}
	return strings.HasPrefix(nameLower, "id_") || ext == ".pem" || ext == ".key"
}

func isGPGPrivateKeyPath(parts []string, nameLower, ext string) bool {
	if !containsPart(parts, ".gnupg") {
		return false
	}
	return containsPart(parts, "private-keys-v1.d") ||
		containsPart(parts, "openpgp-revocs.d") ||
		strings.HasPrefix(nameLower, "secring") ||
		ext == ".key" || ext == ".gpg" || ext == ".kbx"
}

func matchesKeychainOrVaultSanitizedPath(sanitized string) bool {
	if sanitized == "/etc/shadow" || sanitized == "/etc/gshadow" ||
		sanitized == "/etc/sudoers" || sanitized == "/private/etc/sudoers" {
		return true
	}
	return containsAnySubstring(sanitized,
		"/library/keychains",
		"com.apple.tcc",
		"/.local/share/keyrings",
		"com.1password",
		"/bitwarden",
		"/keepassxc",
	)
}

func isKeychainOrVaultPath(parts []string, ext, rawPath string) bool {
	if ext == ".kdbx" || ext == ".keychain" || ext == ".keychain-db" {
		return true
	}
	// Match against ADS-stripped, trailing-dot/space-cleaned segments so paths
	// like "/etc/shadow::$DATA" or "/etc/shadow." cannot downgrade L3 to L2.
	sanitized := "/" + strings.Join(parts, "/")
	if matchesKeychainOrVaultSanitizedPath(sanitized) {
		return true
	}
	if len(parts) > 1 && len(parts[0]) == 2 && isASCIIAlpha(parts[0][0]) && parts[0][1] == ':' {
		if matchesKeychainOrVaultSanitizedPath("/" + strings.Join(parts[1:], "/")) {
			return true
		}
	}
	if strings.HasPrefix(rawPath, "/") {
		rawParts, _, _ := sanitizeSegmentsForSensitivity(rawPath)
		if matchesKeychainOrVaultSanitizedPath("/" + strings.Join(rawParts, "/")) {
			return true
		}
	}
	return false
}

func containsPart(parts []string, needle string) bool {
	for _, p := range parts {
		if p == needle {
			return true
		}
	}
	return false
}

func checkL2SensitiveWorktreePath(resolved, rawPath string) (string, string, bool) {
	parts, nameLower, ext := sanitizeSegmentsForSensitivity(resolved)
	for i, part := range parts {
		if part != ".git" || i+1 >= len(parts) {
			continue
		}
		if parts[i+1] == "hooks" {
			return "l2_sensitive_git_hooks",
				fmt.Sprintf("Sensitive worktree path '%s' (.git/hooks) requires L2 approval.", rawPath),
				true
		}
		if parts[i+1] == "config" {
			return "l2_sensitive_git_config",
				fmt.Sprintf("Sensitive worktree path '%s' (.git/config) requires L2 approval.", rawPath),
				true
		}
	}
	if nameLower == ".env" || strings.HasPrefix(nameLower, ".env.") || nameLower == ".envrc" {
		return "l2_sensitive_dotenv",
			fmt.Sprintf("Sensitive environment file '%s' (.env*) requires L2 approval.", rawPath),
			true
	}
	if _, isKey := keyFileExts[ext]; isKey {
		return "l2_sensitive_key_file",
			fmt.Sprintf("Sensitive key/certificate file '%s' requires L2 approval.", rawPath),
			true
	}
	return "", "", false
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

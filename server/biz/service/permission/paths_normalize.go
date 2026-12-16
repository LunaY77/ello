package permission

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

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

// Package workspace implements Ello's local filesystem directory browser,
// managed Projects, nested Git repository discovery, Git Worktree lifecycle,
// 5-dimensional Diff, Hunk patching, Checkpoints, Commit/Merge/Push, and
// gracefully degraded Pull Request queries.
package workspace

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/LunaY77/ello/server/pkg/errno"
)

var (
	refControlRe = regexp.MustCompile(`[\x00-\x1f\x7f\s]`)

	windowsReservedDeviceNames = map[string]struct{}{
		"CON": {}, "PRN": {}, "AUX": {}, "NUL": {},
		"COM1": {}, "COM2": {}, "COM3": {}, "COM4": {}, "COM5": {},
		"COM6": {}, "COM7": {}, "COM8": {}, "COM9": {},
		"LPT1": {}, "LPT2": {}, "LPT3": {}, "LPT4": {}, "LPT5": {},
		"LPT6": {}, "LPT7": {}, "LPT8": {}, "LPT9": {},
	}

	vcsDirNames = map[string]struct{}{
		".git": {}, ".hg": {}, ".svn": {}, ".jj": {},
	}
)

const maxLinkResolutionDepth = 40

// HasWindowsExtendedPrefix reports whether raw begins with Windows extended or
// NT device prefixes (\\?\, \\.\, \??\, or any forward/mixed-slash variant).
func HasWindowsExtendedPrefix(raw string) bool {
	if len(raw) < 4 {
		return false
	}
	p := strings.ReplaceAll(raw[:4], `\`, "/")
	return p == "//?/" || p == "//./" || p == "/??/"
}

// IsWindowsUNCPath reports whether raw is a UNC network share path
// (\\host\share, //host/share, or mixed-slash variant), excluding extended
// device prefixes handled by HasWindowsExtendedPrefix.
func IsWindowsUNCPath(raw string) bool {
	if len(raw) < 2 || HasWindowsExtendedPrefix(raw) {
		return false
	}
	return (raw[0] == '\\' || raw[0] == '/') && (raw[1] == '\\' || raw[1] == '/')
}

// StripWindowsExtendedPrefix removes Windows extended/NT device prefixes
// (\??\, \\?\UNC\, \\?\, \\.\ and mixed/forward-slash variants) before
// root/sandbox comparisons.
func StripWindowsExtendedPrefix(raw string) string {
	for len(raw) >= 4 {
		p := strings.ReplaceAll(raw[:4], `\`, "/")
		if (p == "//?/" || p == "/??/") && len(raw) >= 8 {
			unc := strings.ToUpper(strings.ReplaceAll(raw[4:8], `\`, "/"))
			if unc == "UNC/" {
				return `\\` + raw[8:]
			}
		}
		if p == "/??/" {
			raw = raw[4:]
			continue
		}
		if p == "//?/" || p == "//./" {
			return raw[4:]
		}
		break
	}
	return raw
}

// ResolveLinkOrJunctionTarget resolves the real destination of a symlink or
// Windows NTFS Directory Junction via os.Readlink (fail-closed on any error or
// dangling target).
func ResolveLinkOrJunctionTarget(linkPath string) (string, error) {
	resolved, err := resolveSingleLinkTarget(linkPath, filepath.Dir(linkPath), 1)
	if err != nil {
		return "", err
	}
	return filepath.Clean(StripWindowsExtendedPrefix(resolved)), nil
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

// IsWindowsDriveRelative reports Windows drive-relative paths such as "C:foo" or "C:".
func IsWindowsDriveRelative(raw string) bool {
	stripped := StripWindowsExtendedPrefix(raw)
	return len(stripped) >= 2 && isASCIIAlpha(stripped[0]) && stripped[1] == ':' &&
		(len(stripped) == 2 || (stripped[2] != '/' && stripped[2] != '\\'))
}

// IsWindowsRootRelative reports drive-less root-relative paths on Windows (single / or \).
func IsWindowsRootRelative(raw string) bool {
	if runtime.GOOS != "windows" || raw == "" {
		return false
	}
	return (raw[0] == '/' || raw[0] == '\\') &&
		!strings.HasPrefix(raw, `\\`) && !strings.HasPrefix(raw, "//")
}

// HasNTFSADSSyntax reports whether raw contains an NTFS Alternate Data Stream colon.
func HasNTFSADSSyntax(raw string) bool {
	stripped := StripWindowsExtendedPrefix(raw)
	if len(stripped) >= 3 && isASCIIAlpha(stripped[0]) && stripped[1] == ':' &&
		(stripped[2] == '\\' || stripped[2] == '/') {
		return strings.ContainsRune(stripped[2:], ':')
	}
	return strings.ContainsRune(stripped, ':')
}

// HasTrailingDotOrSpace reports whether a path segment ends with '.' or ' '.
func HasTrailingDotOrSpace(seg string) bool {
	if seg == "" || seg == "." || seg == ".." {
		return false
	}
	return strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, " ")
}

// IsWindowsReservedDeviceName reports whether seg matches CON/PRN/AUX/NUL/COM1-9/LPT1-9
// (including variants with extensions and trailing spaces before '.', such as "CON .txt").
func IsWindowsReservedDeviceName(seg string) bool {
	if seg == "" {
		return false
	}
	base := seg
	if dot := strings.IndexByte(base, '.'); dot >= 0 {
		base = base[:dot]
	}
	base = strings.TrimRight(base, " ")
	_, reserved := windowsReservedDeviceNames[strings.ToUpper(base)]
	return reserved
}

// ValidateSegmentSafety enforces SEC-002 segment guardrails (no trailing dot/space,
// no Windows reserved device names, no ADS colon).
func ValidateSegmentSafety(seg, label, fullPath string) error {
	if HasTrailingDotOrSpace(seg) {
		return errno.PathAccessDenied.WithMessage(
			fmt.Sprintf("Trailing dot or space is forbidden in %s.", label),
		).WithDetails(map[string]string{"field": label, "path": fullPath})
	}
	if IsWindowsReservedDeviceName(seg) {
		return errno.PathAccessDenied.WithMessage(
			fmt.Sprintf("Windows reserved device name is forbidden in %s.", label),
		).WithDetails(map[string]string{"field": label, "path": fullPath})
	}
	if strings.ContainsRune(seg, ':') {
		return errno.PathAccessDenied.WithMessage(
			fmt.Sprintf("NTFS alternate data stream syntax is forbidden in %s.", label),
		).WithDetails(map[string]string{"field": label, "path": fullPath})
	}
	return nil
}

// RejectNullBytes rejects strings containing NUL bytes.
func RejectNullBytes(raw, label string) error {
	if strings.ContainsRune(raw, '\x00') {
		return errno.InvalidWorkspacePath.WithMessage(
			fmt.Sprintf("Invalid %s: null byte is forbidden.", label),
		).WithDetails(map[string]string{"field": label})
	}
	return nil
}

// ExpandHome expands a leading "~" or "~/" using the current user's home directory.
func ExpandHome(raw string) (string, error) {
	if raw == "" || raw[0] != '~' {
		return raw, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve user home dir: %w", err)
	}
	if raw == "~" {
		return home, nil
	}
	if raw[1] == '/' || raw[1] == '\\' {
		return filepath.Join(home, raw[2:]), nil
	}
	return raw, nil
}

// CanonicalizePath resolves every symlink and Windows NTFS Directory Junction
// component iteratively (never trusting filepath.EvalSymlinks alone on Windows,
// which leaves IO_REPARSE_TAG_MOUNT_POINT unexpanded). Existing ancestors are
// canonicalized and remaining non-existent leaf segments are appended; dangling
// symlinks/junctions, cycles, and unreadable reparse points fail closed.
func CanonicalizePath(raw string) (string, error) {
	cleaned := StripWindowsExtendedPrefix(raw)
	abs, err := filepath.Abs(cleaned)
	if err != nil {
		return "", err
	}
	return canonicalizeAbs(abs, 0, false)
}

func canonicalizeAbs(abs string, depth int, mustExist bool) (string, error) {
	if depth > maxLinkResolutionDepth {
		return "", errno.PathAccessDenied.WithMessage("Too many levels of symlinks or NTFS junctions.")
	}
	cur, parts := splitAbsPath(abs)
	for i := 0; i < len(parts); i++ {
		seg := parts[i]
		candidate := filepath.Join(cur, seg)
		isLink, lErr := IsSymlinkOrReparsePoint(candidate)
		if lErr != nil {
			if errors.Is(lErr, os.ErrNotExist) {
				if mustExist {
					return "", errno.PathAccessDenied.WithMessage(
						"Dangling symlink or NTFS junction target does not exist.",
					)
				}
				base := evalExistingNonLinkPrefix(cur)
				rem := make([]string, 0, len(parts)-i+1)
				rem = append(rem, base)
				rem = append(rem, parts[i:]...)
				return filepath.Clean(filepath.Join(rem...)), nil
			}
			return "", errno.PathAccessDenied.WithMessage(
				"Failed to inspect path component.",
			).WithCause(lErr)
		}
		if isLink {
			targetReal, rErr := resolveSingleLinkTarget(candidate, cur, depth+1)
			if rErr != nil {
				return "", rErr
			}
			cur = targetReal
			continue
		}
		cur = candidate
	}
	return evalExistingNonLinkPrefix(cur), nil
}

func resolveSingleLinkTarget(linkPath, parentReal string, nextDepth int) (string, error) {
	if nextDepth > maxLinkResolutionDepth {
		return "", errno.PathAccessDenied.WithMessage("Too many levels of symlinks or NTFS junctions.")
	}
	rawTarget, err := os.Readlink(linkPath)
	if err != nil {
		return "", errno.PathAccessDenied.WithMessage(
			"Failed to resolve symlink or NTFS junction target.",
		).WithCause(err)
	}
	target := StripWindowsExtendedPrefix(strings.TrimSpace(rawTarget))
	if target == "" || strings.HasPrefix(strings.ToLower(target), "volume{") {
		return "", errno.PathAccessDenied.WithMessage(
			"Unsupported or unresolvable symlink or NTFS junction target.",
		)
	}
	if runtime.GOOS == "windows" && !IsWindowsUNCPath(target) &&
		(strings.HasPrefix(target, `\`) || strings.HasPrefix(target, "/")) {
		if vol := filepath.VolumeName(parentReal); vol != "" {
			target = vol + target
		}
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(parentReal, target)
	}
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return "", errno.PathAccessDenied.WithMessage("Invalid symlink or NTFS junction target.").WithCause(err)
	}
	return canonicalizeAbs(absTarget, nextDepth, true)
}

func splitAbsPath(abs string) (root string, parts []string) {
	cleaned := filepath.Clean(StripWindowsExtendedPrefix(abs))
	vol := filepath.VolumeName(cleaned)
	rest := strings.TrimPrefix(cleaned, vol)
	if vol != "" {
		root = vol + string(filepath.Separator)
	} else {
		root = string(filepath.Separator)
	}
	normRest := strings.Trim(strings.ReplaceAll(rest, `\`, "/"), "/")
	if normRest == "" {
		return root, nil
	}
	rawParts := strings.Split(normRest, "/")
	parts = make([]string, 0, len(rawParts))
	for _, p := range rawParts {
		if p != "" && p != "." {
			parts = append(parts, p)
		}
	}
	return root, parts
}

func evalExistingNonLinkPrefix(cur string) string {
	cleaned := filepath.Clean(StripWindowsExtendedPrefix(cur))
	if evaled, err := filepath.EvalSymlinks(cleaned); err == nil {
		return filepath.Clean(StripWindowsExtendedPrefix(evaled))
	}
	return cleaned
}

func normPathKey(p string) string {
	c := filepath.Clean(StripWindowsExtendedPrefix(p))
	if runtime.GOOS == "windows" {
		return strings.ToLower(c)
	}
	return c
}

func appendUniqueRoot(roots *[]string, seen map[string]struct{}, candidate string) {
	if strings.TrimSpace(candidate) == "" {
		return
	}
	expanded, err := ExpandHome(candidate)
	if err != nil {
		return
	}
	realPath, err := CanonicalizePath(expanded)
	if err != nil || realPath == "" {
		return
	}
	key := normPathKey(realPath)
	if _, exists := seen[key]; exists {
		return
	}
	seen[key] = struct{}{}
	*roots = append(*roots, realPath)
}

// DefaultBrowseRoots returns the default allowed local browse roots ($HOME plus
// mounted Windows drives or POSIX volume mounts).
func DefaultBrowseRoots() []string {
	roots := make([]string, 0, 8)
	seen := make(map[string]struct{}, 8)
	if home, err := os.UserHomeDir(); err == nil {
		appendUniqueRoot(&roots, seen, home)
	}
	for _, r := range enumeratePlatformRoots() {
		appendUniqueRoot(&roots, seen, r)
	}
	return roots
}

// NormalizeAllowedRoots canonicalizes and deduplicates an allowed root slice.
// When roots is nil, DefaultBrowseRoots is returned.
func NormalizeAllowedRoots(roots []string) ([]string, error) {
	if roots == nil {
		return DefaultBrowseRoots(), nil
	}
	out := make([]string, 0, len(roots))
	seen := make(map[string]struct{}, len(roots))
	for _, raw := range roots {
		if err := RejectNullBytes(raw, "allowed_browse_root"); err != nil {
			return nil, err
		}
		appendUniqueRoot(&out, seen, raw)
	}
	return out, nil
}

// IsWithinRoot reports whether target is equal to or strictly inside root.
func IsWithinRoot(root, target string) bool {
	rNorm := normPathKey(root)
	tNorm := normPathKey(target)
	rel, err := filepath.Rel(rNorm, tNorm)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// IsWithinRoots reports whether realPath resides inside at least one allowed root.
func IsWithinRoots(realPath string, allowedRoots []string) bool {
	for _, root := range allowedRoots {
		if IsWithinRoot(root, realPath) {
			return true
		}
	}
	return false
}

// ValidateSingleName checks a single directory or repo name segment (no
// separators, dots, leading hyphen, ADS, trailing dot/space, or reserved names).
func ValidateSingleName(name, label string) (string, error) {
	if err := RejectNullBytes(name, label); err != nil {
		return "", err
	}
	if HasTrailingDotOrSpace(name) {
		return "", errno.PathAccessDenied.WithMessage(
			fmt.Sprintf("Trailing dot or space is forbidden in %s.", label),
		).WithDetails(map[string]string{"field": label, "path": name})
	}
	cleaned := strings.TrimSpace(name)
	if cleaned == "" || cleaned == "." || cleaned == ".." {
		return "", errno.InvalidWorkspacePath.WithMessage(
			fmt.Sprintf("Invalid %s: must be a non-empty single path segment.", label),
		).WithDetails(map[string]string{"field": label})
	}
	if strings.ContainsAny(cleaned, `/\`) {
		return "", errno.InvalidWorkspacePath.WithMessage(
			fmt.Sprintf("Invalid %s: path separators are not allowed.", label),
		).WithDetails(map[string]string{"field": label})
	}
	if strings.HasPrefix(cleaned, "-") {
		return "", errno.InvalidWorkspacePath.WithMessage(
			fmt.Sprintf("Invalid %s: leading hyphen is not allowed.", label),
		).WithDetails(map[string]string{"field": label})
	}
	if err := ValidateSegmentSafety(cleaned, label, cleaned); err != nil {
		return "", err
	}
	return cleaned, nil
}

// ValidateAbsolutePathSyntax enforces SEC-001 & SEC-002 checks on an incoming
// user-supplied absolute or ~-prefixed path before filesystem resolution.
func ValidateAbsolutePathSyntax(raw, label string) (string, error) {
	if err := RejectNullBytes(raw, label); err != nil {
		return "", err
	}
	stripped := strings.TrimSpace(raw)
	if HasWindowsExtendedPrefix(raw) || HasWindowsExtendedPrefix(stripped) {
		return "", errno.PathAccessDenied.WithMessage(
			"Windows extended device prefix is forbidden.",
		).WithDetails(map[string]string{"field": label, "path": stripped})
	}
	if IsWindowsUNCPath(raw) || IsWindowsUNCPath(stripped) {
		return "", errno.PathAccessDenied.WithMessage(
			"UNC network path is forbidden.",
		).WithDetails(map[string]string{"field": label, "path": stripped})
	}
	if err := checkPathSegmentsSafety(raw, label); err != nil {
		return "", err
	}
	if IsWindowsDriveRelative(stripped) || IsWindowsRootRelative(stripped) {
		return "", errno.PathAccessDenied.WithMessage(
			"Drive-relative or root-relative path is forbidden.",
		).WithDetails(map[string]string{"field": label, "path": stripped})
	}
	if HasNTFSADSSyntax(stripped) {
		return "", errno.PathAccessDenied.WithMessage(
			"NTFS alternate data stream path syntax is forbidden.",
		).WithDetails(map[string]string{"field": label, "path": stripped})
	}
	if err := checkPathSegmentsSafety(stripped, label); err != nil {
		return "", err
	}
	return stripped, nil
}

func checkPathSegmentsSafety(rawPath, label string) error {
	normalized := strings.ReplaceAll(StripWindowsExtendedPrefix(rawPath), `\`, "/")
	segments := strings.Split(normalized, "/")
	for i, seg := range segments {
		if seg == "" || seg == "." || seg == ".." || seg == "~" {
			continue
		}
		// Skip drive specifier such as "C:" at segment 0.
		if i == 0 && len(seg) == 2 && isASCIIAlpha(seg[0]) && seg[1] == ':' {
			continue
		}
		if err := ValidateSegmentSafety(seg, label, rawPath); err != nil {
			return err
		}
	}
	return nil
}

// ResolveBrowsePath expands "~" and resolves rawPath to a canonical path while
// enforcing SEC-001/SEC-002 and containment inside allowedRoots.
func ResolveBrowsePath(rawPath string, allowedRoots []string) (string, error) {
	if len(allowedRoots) == 0 {
		return "", errno.PathAccessDenied.WithMessage("No browse roots are configured.")
	}
	if strings.TrimSpace(rawPath) == "" {
		home, err := os.UserHomeDir()
		if err == nil {
			if realHome, rErr := CanonicalizePath(home); rErr == nil && IsWithinRoots(realHome, allowedRoots) {
				return realHome, nil
			}
		}
		return allowedRoots[0], nil
	}

	stripped, err := ValidateAbsolutePathSyntax(rawPath, "path")
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(stripped, "~") && !filepath.IsAbs(stripped) {
		return "", errno.InvalidWorkspacePath.WithMessage(
			"Browse path must be absolute or start with '~'.",
		).WithDetails(map[string]string{"path": stripped})
	}
	expanded, err := ExpandHome(stripped)
	if err != nil {
		return "", errno.InvalidWorkspacePath.WithMessage(err.Error())
	}
	realPath, err := CanonicalizePath(expanded)
	if err != nil {
		if errors.Is(err, errno.PathAccessDenied) {
			return "", err
		}
		return "", errno.InvalidWorkspacePath.WithMessage(err.Error())
	}
	if !IsWithinRoots(realPath, allowedRoots) {
		return "", errno.PathAccessDenied.WithMessage(
			"Requested path is outside allowed browse roots.",
		).WithDetails(map[string]string{"path": stripped})
	}
	return realPath, nil
}

// ResolveContainedPath resolves a relative path inside baseReal, blocking
// traversal (".."), extended prefixes, drive/root-relative paths, NTFS ADS,
// trailing dot/space, reserved device names, and escaping symlinks/junctions.
func ResolveContainedPath(baseReal, relPath, label string) (string, error) {
	if err := RejectNullBytes(relPath, label); err != nil {
		return "", err
	}
	if strings.TrimSpace(relPath) == "" || strings.TrimSpace(relPath) == "." {
		return baseReal, nil
	}
	if HasTrailingDotOrSpace(relPath) {
		return "", errno.PathAccessDenied.WithMessage(
			fmt.Sprintf("Trailing dot or space is forbidden in %s.", label),
		).WithDetails(map[string]string{"field": label, "path": relPath})
	}
	cleaned := strings.TrimSpace(relPath)
	if HasWindowsExtendedPrefix(cleaned) || IsWindowsDriveRelative(cleaned) || IsWindowsRootRelative(cleaned) {
		return "", errno.PathAccessDenied.WithMessage(
			fmt.Sprintf("Drive-relative, root-relative, or extended-prefix path is forbidden in %s.", label),
		).WithDetails(map[string]string{"field": label, "path": cleaned})
	}
	if HasNTFSADSSyntax(cleaned) {
		return "", errno.PathAccessDenied.WithMessage(
			fmt.Sprintf("NTFS alternate data stream syntax is forbidden in %s.", label),
		).WithDetails(map[string]string{"field": label, "path": cleaned})
	}
	if strings.HasPrefix(cleaned, "/") || strings.HasPrefix(cleaned, `\`) || filepath.IsAbs(cleaned) {
		return "", errno.InvalidWorkspacePath.WithMessage(
			fmt.Sprintf("Invalid %s: must be a relative path.", label),
		).WithDetails(map[string]string{"field": label, "path": cleaned})
	}

	parts, err := splitSafeRelParts(cleaned, label)
	if err != nil {
		return "", err
	}
	if len(parts) == 0 {
		return baseReal, nil
	}

	joined := filepath.Join(append([]string{baseReal}, parts...)...)
	if err := verifyContainmentNoEscape(baseReal, joined, parts, label, cleaned); err != nil {
		return "", err
	}
	resolved, err := CanonicalizePath(joined)
	if err != nil {
		return "", errno.PathAccessDenied.WithMessage(err.Error())
	}
	if !IsWithinRoot(baseReal, resolved) {
		return "", errno.PathAccessDenied.WithMessage(
			fmt.Sprintf("Resolved %s escapes workspace boundary via symlink or junction.", label),
		).WithDetails(map[string]string{"field": label, "path": cleaned})
	}
	return resolved, nil
}

func splitSafeRelParts(cleaned, label string) ([]string, error) {
	rawParts := strings.Split(strings.ReplaceAll(cleaned, `\`, "/"), "/")
	parts := make([]string, 0, len(rawParts))
	for _, p := range rawParts {
		if p == "" || p == "." {
			continue
		}
		if p == ".." {
			return nil, errno.PathAccessDenied.WithMessage(
				fmt.Sprintf("Path traversal is forbidden in %s.", label),
			).WithDetails(map[string]string{"field": label, "path": cleaned})
		}
		if err := ValidateSegmentSafety(p, label, cleaned); err != nil {
			return nil, err
		}
		parts = append(parts, p)
	}
	return parts, nil
}

func verifyContainmentNoEscape(baseReal, _ string, parts []string, label, raw string) error {
	cur := baseReal
	for _, seg := range parts {
		cur = filepath.Join(cur, seg)
		isLink, err := IsSymlinkOrReparsePoint(cur)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				break
			}
			return errno.PathAccessDenied.WithMessage(
				fmt.Sprintf("Failed to inspect path component in %s.", label),
			).WithDetails(map[string]string{"field": label, "path": raw})
		}
		if isLink {
			targetReal, rErr := ResolveLinkOrJunctionTarget(cur)
			if rErr != nil || !IsWithinRoot(baseReal, targetReal) {
				return errno.PathAccessDenied.WithMessage(
					fmt.Sprintf("Resolved %s escapes workspace boundary via symlink or junction.", label),
				).WithDetails(map[string]string{"field": label, "path": raw})
			}
		}
	}
	return nil
}

// ResolveContainedPathStrict enforces hard L3 sandbox checks for hunk patches
// and destructive file discards: forbids backslashes, absolute paths, "..",
// VCS metadata segments (.git/.hg/.svn/.jj), and any symlink or NTFS junction.
func ResolveContainedPathStrict(repoDir, rawRel string) (string, error) {
	if strings.ContainsRune(rawRel, '\x00') {
		return "", errno.HardBlockedL3.WithMessage("Workspace path contains a NUL byte.")
	}
	if strings.ContainsRune(rawRel, '\\') {
		return "", errno.InvalidWorkspacePath.WithMessage("Backslashes are not allowed.")
	}
	if strings.HasPrefix(rawRel, "/") {
		return "", errno.HardBlockedL3.WithMessage("Absolute workspace paths are forbidden.")
	}
	if HasWindowsExtendedPrefix(rawRel) || IsWindowsDriveRelative(rawRel) || HasNTFSADSSyntax(rawRel) {
		return "", errno.HardBlockedL3.WithMessage("Unsafe Windows path syntax is forbidden.")
	}
	if rawRel == "" || rawRel == "." || strings.HasSuffix(rawRel, "/") {
		return "", errno.InvalidWorkspacePath.WithMessage("File path must be a non-empty relative path.")
	}

	rootReal, err := CanonicalizePath(repoDir)
	if err != nil {
		return "", errno.ResourceNotFound.WithMessage("Worktree root not found.")
	}
	segments := strings.Split(rawRel, "/")
	if err := validateStrictSegments(segments, rawRel); err != nil {
		return "", err
	}
	return walkStrictSegments(rootReal, segments, rawRel)
}

func validateStrictSegments(segments []string, rawRel string) error {
	for _, seg := range segments {
		if seg == ".." {
			return errno.HardBlockedL3.WithMessage("Parent directory traversal ('..') is forbidden.")
		}
		if seg == "" || seg == "." {
			return errno.InvalidWorkspacePath.WithMessage("Path must not contain empty or '.' segments.")
		}
		if _, isVCS := vcsDirNames[strings.ToLower(seg)]; isVCS {
			return errno.HardBlockedL3.WithMessage(
				fmt.Sprintf("Access to VCS metadata directory %q is forbidden.", seg),
			).WithDetails(map[string]string{"path": rawRel, "segment": seg})
		}
		if err := ValidateSegmentSafety(seg, "path", rawRel); err != nil {
			return err
		}
	}
	return nil
}

func walkStrictSegments(rootReal string, segments []string, rawRel string) (string, error) {
	cur := rootReal
	for _, seg := range segments {
		cur = filepath.Join(cur, seg)
		isLink, err := IsSymlinkOrReparsePoint(cur)
		if err == nil && isLink {
			return "", errno.HardBlockedL3.WithMessage(
				"Modifying or traversing symlinks or NTFS junctions is forbidden.",
			).WithDetails(map[string]string{"path": rawRel})
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", errno.HardBlockedL3.WithMessage("Cannot inspect target path component.")
		}
		resolved, rErr := CanonicalizePath(cur)
		if rErr != nil || !IsWithinRoot(rootReal, resolved) {
			return "", errno.HardBlockedL3.WithMessage("Path escapes worktree root boundary.")
		}
		rel, _ := filepath.Rel(rootReal, resolved)
		if rel != "." {
			for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
				if _, isVCS := vcsDirNames[strings.ToLower(part)]; isVCS {
					return "", errno.HardBlockedL3.WithMessage("Resolved path enters VCS metadata directory.")
				}
			}
		}
	}
	return cur, nil
}

// ValidateGitRefArg validates a Git branch, ref, remote, or commit SHA to
// prevent leading-hyphen option injection (-c/--upload-pack) and malformed refs.
func ValidateGitRefArg(value, label string) (string, error) {
	if err := RejectNullBytes(value, label); err != nil {
		return "", err
	}
	cleaned := strings.TrimSpace(value)
	if cleaned == "" {
		return "", errno.InvalidWorkspacePath.WithMessage(
			fmt.Sprintf("Invalid %s: must not be empty.", label),
		).WithDetails(map[string]string{"field": label})
	}
	if strings.HasPrefix(cleaned, "-") {
		return "", errno.InvalidWorkspacePath.WithMessage(
			fmt.Sprintf("Invalid %s: leading hyphen is forbidden.", label),
		).WithDetails(map[string]string{"field": label})
	}
	if refControlRe.MatchString(cleaned) {
		return "", errno.InvalidWorkspacePath.WithMessage(
			fmt.Sprintf("Invalid %s: whitespace or control characters are forbidden.", label),
		).WithDetails(map[string]string{"field": label})
	}
	if strings.Contains(cleaned, "..") || strings.Contains(cleaned, "@{") ||
		strings.HasSuffix(cleaned, "/") || strings.HasSuffix(cleaned, ".lock") {
		return "", errno.InvalidWorkspacePath.WithMessage(
			fmt.Sprintf("Invalid %s: malformed git reference.", label),
		).WithDetails(map[string]string{"field": label})
	}
	return cleaned, nil
}

// ValidateGitBranchArg validates a single Git branch name, forbidding refspec
// syntax (':' deletion/remapping and leading '+' force-push prefix) in addition
// to ValidateGitRefArg checks.
func ValidateGitBranchArg(value, label string) (string, error) {
	cleaned, err := ValidateGitRefArg(value, label)
	if err != nil {
		return "", err
	}
	if strings.ContainsRune(cleaned, ':') || strings.HasPrefix(cleaned, "+") {
		return "", errno.InvalidWorkspacePath.WithMessage(
			fmt.Sprintf("Invalid %s: refspec syntax (':' or leading '+') is forbidden.", label),
		).WithDetails(map[string]string{"field": label})
	}
	return cleaned, nil
}

// ValidateGitRemoteName validates a named Git remote (e.g. "origin"), forbidding
// raw URLs, transport prefixes, path separators, and leading hyphens.
func ValidateGitRemoteName(value, label string) (string, error) {
	cleaned, err := ValidateGitRefArg(value, label)
	if err != nil {
		return "", err
	}
	if strings.Contains(cleaned, "://") || strings.ContainsAny(cleaned, `/\:`) {
		return "", errno.InvalidWorkspacePath.WithMessage(
			fmt.Sprintf("Invalid %s: must be a configured remote name, not a URL or path.", label),
		).WithDetails(map[string]string{"field": label})
	}
	return cleaned, nil
}

// ValidateGitPathspec validates a repository-relative pathspec passed after `--`
// to Git commands, rejecting traversal, leading hyphens, and unsafe Windows syntax.
func ValidateGitPathspec(raw, label string) (string, error) {
	if err := RejectNullBytes(raw, label); err != nil {
		return "", err
	}
	if HasTrailingDotOrSpace(raw) {
		return "", errno.PathAccessDenied.WithMessage(
			fmt.Sprintf("Trailing dot or space is forbidden in %s.", label),
		).WithDetails(map[string]string{"field": label, "path": raw})
	}
	cleaned := strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/")
	if cleaned == "" {
		return "", errno.InvalidWorkspacePath.WithMessage(
			fmt.Sprintf("Invalid %s: must not be empty.", label),
		).WithDetails(map[string]string{"field": label})
	}
	if HasWindowsExtendedPrefix(cleaned) || IsWindowsDriveRelative(cleaned) || HasNTFSADSSyntax(cleaned) {
		return "", errno.PathAccessDenied.WithMessage(
			fmt.Sprintf("Unsafe Windows path syntax is forbidden in %s.", label),
		).WithDetails(map[string]string{"field": label, "path": cleaned})
	}
	if strings.HasPrefix(cleaned, "/") || strings.HasPrefix(cleaned, "-") {
		return "", errno.InvalidWorkspacePath.WithMessage(
			fmt.Sprintf("Invalid %s: must be a relative path without leading hyphen.", label),
		).WithDetails(map[string]string{"field": label, "path": cleaned})
	}
	rawParts := strings.Split(cleaned, "/")
	parts := make([]string, 0, len(rawParts))
	for _, p := range rawParts {
		if p == "" {
			continue
		}
		if p == "." || p == ".." {
			return "", errno.PathAccessDenied.WithMessage(
				fmt.Sprintf("Path traversal is forbidden in %s.", label),
			).WithDetails(map[string]string{"field": label, "path": cleaned})
		}
		if err := ValidateSegmentSafety(p, label, cleaned); err != nil {
			return "", err
		}
		parts = append(parts, p)
	}
	if len(parts) == 0 {
		return "", errno.InvalidWorkspacePath.WithMessage(
			fmt.Sprintf("Invalid %s: must not be empty.", label),
		).WithDetails(map[string]string{"field": label})
	}
	return strings.Join(parts, "/"), nil
}

// OpenDirRoot opens dir using Go 1.25 os.OpenRoot for TOCTOU-safe relative file
// operations confined strictly to dir.
func OpenDirRoot(dir string) (*os.Root, error) {
	return os.OpenRoot(dir)
}

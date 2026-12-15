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

// HasWindowsExtendedPrefix reports whether raw begins with \\?\, \\.\, //?/, or //./.
func HasWindowsExtendedPrefix(raw string) bool {
	if len(raw) < 4 {
		return false
	}
	p := raw[:4]
	return p == `\\?\` || p == `\\.\` || p == `//?/` || p == `//./`
}

// StripWindowsExtendedPrefix removes Windows extended device prefixes
// (\??\, \\?\UNC\, \\?\, \\.\ and slash variants) before root/sandbox comparisons.
func StripWindowsExtendedPrefix(raw string) string {
	if len(raw) >= 4 && (raw[:4] == `\??\` || raw[:4] == `/??/`) {
		raw = raw[4:]
	}
	if len(raw) >= 8 && (raw[:4] == `\\?\` || raw[:4] == `//?/`) {
		upper := strings.ToUpper(raw[4:8])
		if upper == `UNC\` || upper == `UNC/` {
			return `\\` + raw[8:]
		}
	}
	if HasWindowsExtendedPrefix(raw) {
		return raw[4:]
	}
	return raw
}

// ResolveLinkOrJunctionTarget resolves the real destination of a symlink or
// Windows NTFS Directory Junction via os.Readlink (fail-closed on any error).
func ResolveLinkOrJunctionTarget(linkPath string) (string, error) {
	target, err := os.Readlink(linkPath)
	if err != nil {
		return "", err
	}
	target = StripWindowsExtendedPrefix(target)
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(linkPath), target)
	}
	resolved, cErr := CanonicalizePath(target)
	if cErr != nil {
		return "", cErr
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
// (including variants with extensions such as "CON.txt").
func IsWindowsReservedDeviceName(seg string) bool {
	if seg == "" {
		return false
	}
	base := seg
	if dot := strings.IndexByte(base, '.'); dot >= 0 {
		base = base[:dot]
	}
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

// CanonicalizePath resolves symlinks when the path exists, or resolves the
// deepest existing ancestor and appends remaining segments, stripping Windows
// extended prefixes.
func CanonicalizePath(raw string) (string, error) {
	cleaned := StripWindowsExtendedPrefix(raw)
	abs, err := filepath.Abs(cleaned)
	if err != nil {
		return "", err
	}
	if realPath, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(StripWindowsExtendedPrefix(realPath)), nil
	}
	// Resolve deepest existing ancestor so non-existent leaf targets stay canonical.
	cur := abs
	var tail []string
	for {
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			out := filepath.Clean(StripWindowsExtendedPrefix(resolved))
			for i := len(tail) - 1; i >= 0; i-- {
				out = filepath.Join(out, tail[i])
			}
			return out, nil
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return filepath.Clean(abs), nil
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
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
	if err := checkPathSegmentsSafety(raw, label); err != nil {
		return "", err
	}
	stripped := strings.TrimSpace(raw)
	if HasWindowsExtendedPrefix(stripped) {
		return "", errno.PathAccessDenied.WithMessage(
			"Windows extended device prefix is forbidden.",
		).WithDetails(map[string]string{"field": label, "path": stripped})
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

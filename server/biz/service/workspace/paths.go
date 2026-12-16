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
	"runtime"
	"strings"

	"github.com/LunaY77/ello/server/pkg/errno"
)

var windowsReservedDeviceNames = map[string]struct{}{
	"CON": {}, "PRN": {}, "AUX": {}, "NUL": {},
	"COM1": {}, "COM2": {}, "COM3": {}, "COM4": {}, "COM5": {},
	"COM6": {}, "COM7": {}, "COM8": {}, "COM9": {},
	"LPT1": {}, "LPT2": {}, "LPT3": {}, "LPT4": {}, "LPT5": {},
	"LPT6": {}, "LPT7": {}, "LPT8": {}, "LPT9": {},
}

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

// ValidateSegmentSafety enforces path segment safety guardrails (no trailing
// dot/space, no Windows reserved device names, and no NTFS ADS colon).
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

// OpenDirRoot opens dir using Go 1.25 os.OpenRoot for TOCTOU-safe relative file
// operations confined strictly to dir.
func OpenDirRoot(dir string) (*os.Root, error) {
	return os.OpenRoot(dir)
}

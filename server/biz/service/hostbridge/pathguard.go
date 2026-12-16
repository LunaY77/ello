package hostbridge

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

var safeHostIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

var windowsReservedNames = map[string]struct{}{
	"CON": {}, "PRN": {}, "AUX": {}, "NUL": {},
	"COM1": {}, "COM2": {}, "COM3": {}, "COM4": {}, "COM5": {},
	"COM6": {}, "COM7": {}, "COM8": {}, "COM9": {},
	"LPT1": {}, "LPT2": {}, "LPT3": {}, "LPT4": {}, "LPT5": {},
	"LPT6": {}, "LPT7": {}, "LPT8": {}, "LPT9": {},
}

// ValidateSafeHostID verifies that hostID is a safe single-segment cross-platform
// identifier free of path traversal, Windows extended prefixes, ADS, trailing
// dots/spaces, and reserved Windows device names.
func ValidateSafeHostID(hostID string) (string, error) {
	if hostID == "" || hostID != strings.TrimSpace(hostID) {
		return "", errno.InvalidRequest.WithMessage("Invalid host_id format.")
	}
	if hasExtendedPrefix(hostID) || strings.HasPrefix(hostID, "/") || strings.HasPrefix(hostID, `\`) {
		return "", errno.InvalidRequest.WithMessage("Invalid host_id format.")
	}
	if strings.Contains(hostID, "..") || strings.ContainsAny(hostID, `/\:`+"\x00") {
		return "", errno.InvalidRequest.WithMessage("Invalid host_id format.")
	}
	if strings.HasSuffix(hostID, ".") || strings.HasSuffix(hostID, " ") {
		return "", errno.InvalidRequest.WithMessage("Invalid host_id format.")
	}
	if !safeHostIDPattern.MatchString(hostID) {
		return "", errno.InvalidRequest.WithMessage("Invalid host_id format.")
	}
	if isWindowsReservedName(hostID) {
		return "", errno.InvalidRequest.WithMessage("Invalid host_id format.")
	}
	return hostID, nil
}

// ValidatePathSyntax rejects empty paths, NUL bytes, Windows extended device
// prefixes (\\?\, \\.\, //?/, //./, \??\, mixed-slash variants), UNC shares,
// Windows drive-relative paths, NTFS Alternate Data Streams, trailing
// dots/spaces, and reserved device names.
func ValidatePathSyntax(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsRune(raw, '\x00') {
		return errno.InvalidPath.WithMessage("Path must be a non-empty string without NUL bytes.")
	}
	if hasExtendedPrefix(raw) || hasExtendedPrefix(trimmed) {
		return errno.InvalidPath.WithMessage("Extended device prefix path is forbidden.")
	}
	if isUNCPath(raw) || isUNCPath(trimmed) {
		return errno.InvalidPath.WithMessage("UNC network path is forbidden.")
	}
	if isDriveRelativePath(raw) || isDriveRelativePath(trimmed) {
		return errno.InvalidPath.WithMessage("Windows drive-relative path is forbidden.")
	}
	remainder := stripOptionalDrivePrefix(raw)
	if strings.ContainsRune(remainder, ':') {
		return errno.InvalidPath.WithMessage("NTFS Alternate Data Stream path is forbidden.")
	}
	for _, seg := range strings.Split(strings.ReplaceAll(remainder, `\`, "/"), "/") {
		if seg == "" || seg == "." || seg == ".." {
			continue
		}
		if strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, " ") {
			return errno.InvalidPath.WithMessage("Path segment with trailing dot or space is forbidden.")
		}
		if isWindowsReservedName(seg) {
			return errno.InvalidPath.WithMessage("Windows reserved device name is forbidden in path.")
		}
	}
	return nil
}

// AssertNoReparseChain walks targetPath and every ancestor up to stopAt (or the
// filesystem root when stopAt is empty) using os.Lstat plus platform reparse
// point detection, rejecting both active and dangling symlinks or NTFS
// Directory Junctions without ever calling filepath.EvalSymlinks first.
func AssertNoReparseChain(targetPath string, stopAt string) error {
	cur := filepath.Clean(targetPath)
	cleanStop := ""
	if stopAt != "" {
		cleanStop = filepath.Clean(stopAt)
	}
	for cur != "" && cur != "." {
		if shouldStopAncestorWalk(cur) {
			break
		}
		isLink, err := isSymlinkOrReparsePoint(cur)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("inspect path %s: %w", cur, err)
			}
		} else if isLink {
			return errno.SymlinkNotAllowed.WithMessage("Symlink or NTFS junction is forbidden in path.")
		}
		if cleanStop != "" && pathsEqual(cur, cleanStop) {
			break
		}
		next := filepath.Dir(cur)
		if next == cur {
			break
		}
		cur = next
	}
	return nil
}

// ValidateFSPath validates rawPath syntax, checks the target and ancestor chain
// for symlinks and NTFS Junctions (even when workspaceRoot is empty), and
// enforces containment inside workspaceRoot when configured.
func ValidateFSPath(rawPath, workspaceRoot string) (string, error) {
	if err := ValidatePathSyntax(rawPath); err != nil {
		return "", err
	}
	if workspaceRoot == "" {
		absPath, err := filepath.Abs(rawPath)
		if err != nil {
			return "", errno.InvalidPath.WithCause(err)
		}
		cleanTarget := filepath.Clean(absPath)
		if err := AssertNoReparseChain(cleanTarget, ""); err != nil {
			return "", err
		}
		return cleanTarget, nil
	}

	if err := ValidatePathSyntax(workspaceRoot); err != nil {
		return "", err
	}
	absRoot, err := filepath.Abs(workspaceRoot)
	if err != nil {
		return "", errno.InvalidWorkspacePath.WithCause(err)
	}
	cleanRoot := filepath.Clean(absRoot)
	if err := AssertNoReparseChain(cleanRoot, ""); err != nil {
		return "", err
	}

	candidate := rawPath
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(cleanRoot, candidate)
	}
	cleanCandidate := filepath.Clean(candidate)
	if !isWithinRoot(cleanRoot, cleanCandidate) {
		return "", errno.PathAccessDenied.WithMessage("Path escapes configured workspace root.")
	}
	if err := AssertNoReparseChain(cleanCandidate, cleanRoot); err != nil {
		return "", err
	}
	return cleanCandidate, nil
}

func hasExtendedPrefix(raw string) bool {
	slashed := strings.ReplaceAll(raw, `\`, "/")
	if strings.HasPrefix(slashed, "/??/") {
		return true
	}
	if len(slashed) < 4 {
		return false
	}
	p := slashed[:4]
	return p == "//?/" || p == "//./"
}

func isUNCPath(raw string) bool {
	slashed := strings.ReplaceAll(raw, `\`, "/")
	return strings.HasPrefix(slashed, "//")
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

func isDriveRelativePath(raw string) bool {
	return len(raw) >= 2 && isASCIIAlpha(raw[0]) && raw[1] == ':' &&
		(len(raw) == 2 || (raw[2] != '\\' && raw[2] != '/'))
}

func stripOptionalDrivePrefix(raw string) string {
	if len(raw) >= 3 && isASCIIAlpha(raw[0]) && raw[1] == ':' && (raw[2] == '\\' || raw[2] == '/') {
		return raw[2:]
	}
	return raw
}

func isWindowsReservedName(seg string) bool {
	stem := seg
	if dot := strings.IndexByte(stem, '.'); dot >= 0 {
		stem = stem[:dot]
	}
	_, reserved := windowsReservedNames[strings.ToUpper(strings.TrimSpace(stem))]
	return reserved
}

func shouldStopAncestorWalk(cur string) bool {
	if runtime.GOOS == "windows" {
		return false
	}
	// macOS uses system-level symlinks at /var -> /private/var and /tmp -> /private/tmp.
	return cur == "/var" || cur == "/tmp" || cur == "/etc"
}

func pathsEqual(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func isWithinRoot(root, target string) bool {
	rNorm := root
	tNorm := target
	if runtime.GOOS == "windows" {
		rNorm = strings.ToLower(rNorm)
		tNorm = strings.ToLower(tNorm)
	}
	rel, err := filepath.Rel(rNorm, tNorm)
	if err != nil {
		return false
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

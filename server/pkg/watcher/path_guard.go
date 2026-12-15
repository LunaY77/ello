package watcher

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Sentinel errors returned when watch roots or incoming paths violate sandbox rules.
var (
	// ErrInvalidWatchPath indicates a malformed, relative, ADS, or extended-prefix path.
	ErrInvalidWatchPath = errors.New("invalid or unsafe watch path")
	// ErrWatchRootNotDir indicates the requested watch root does not exist or is not a directory.
	ErrWatchRootNotDir = errors.New("watch root does not exist or is not a directory")
	// ErrWatcherClosed indicates operations were attempted on a closed FSWatcher.
	ErrWatcherClosed = errors.New("watcher is closed")
)

var windowsReservedNames = map[string]struct{}{
	"CON": {}, "PRN": {}, "AUX": {}, "NUL": {},
	"COM1": {}, "COM2": {}, "COM3": {}, "COM4": {}, "COM5": {},
	"COM6": {}, "COM7": {}, "COM8": {}, "COM9": {},
	"LPT1": {}, "LPT2": {}, "LPT3": {}, "LPT4": {}, "LPT5": {},
	"LPT6": {}, "LPT7": {}, "LPT8": {}, "LPT9": {},
}

// hasWindowsExtendedPrefix reports whether raw starts with \\?\, \\.\, //?/, or //./.
func hasWindowsExtendedPrefix(raw string) bool {
	if len(raw) < 4 {
		return false
	}
	p := raw[:4]
	return p == `\\?\` || p == `\\.\` || p == `//?/` || p == `//./`
}

// stripWindowsExtendedPrefix strips \\?\UNC\, \\?\, and \\.\ prefixes for safe normalization.
func stripWindowsExtendedPrefix(raw string) string {
	if len(raw) >= 8 && (raw[:4] == `\\?\` || raw[:4] == `//?/`) {
		upper := strings.ToUpper(raw[4:8])
		if upper == `UNC\` || upper == `UNC/` {
			return `\\` + raw[8:]
		}
	}
	if hasWindowsExtendedPrefix(raw) {
		return raw[4:]
	}
	return raw
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

// hasNTFSADSSyntax reports whether raw contains an NTFS Alternate Data Stream colon.
func hasNTFSADSSyntax(raw string) bool {
	stripped := stripWindowsExtendedPrefix(raw)
	if len(stripped) >= 3 && isASCIIAlpha(stripped[0]) && stripped[1] == ':' && (stripped[2] == '\\' || stripped[2] == '/') {
		return strings.ContainsRune(stripped[2:], ':')
	}
	return strings.ContainsRune(stripped, ':')
}

// isWindowsDriveRelative reports paths like "C:foo" or "C:" without a slash after ':'.
func isWindowsDriveRelative(raw string) bool {
	stripped := stripWindowsExtendedPrefix(raw)
	return len(stripped) >= 2 && isASCIIAlpha(stripped[0]) && stripped[1] == ':' &&
		(len(stripped) == 2 || (stripped[2] != '\\' && stripped[2] != '/'))
}

func hasUnsafeSegment(relSlash string) bool {
	for _, seg := range strings.Split(relSlash, "/") {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return true
		}
		if strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, " ") {
			return true
		}
		base := seg
		if dot := strings.IndexByte(base, '.'); dot >= 0 {
			base = base[:dot]
		}
		if _, reserved := windowsReservedNames[strings.ToUpper(base)]; reserved {
			return true
		}
	}
	return false
}

// ValidateRootPath verifies that rawRoot is a safe, existing local directory
// without Windows extended device prefixes, NTFS ADS, or NUL bytes, and returns
// its canonical real path.
func ValidateRootPath(rawRoot string) (string, error) {
	trimmed := strings.TrimSpace(rawRoot)
	if trimmed == "" || strings.ContainsRune(trimmed, '\x00') {
		return "", fmt.Errorf("%w: empty or NUL byte", ErrInvalidWatchPath)
	}
	if hasWindowsExtendedPrefix(trimmed) {
		return "", fmt.Errorf("%w: Windows extended device prefix is forbidden", ErrInvalidWatchPath)
	}
	if isWindowsDriveRelative(trimmed) {
		return "", fmt.Errorf("%w: Windows drive-relative path is forbidden", ErrInvalidWatchPath)
	}
	if hasNTFSADSSyntax(trimmed) {
		return "", fmt.Errorf("%w: NTFS alternate data stream syntax is forbidden", ErrInvalidWatchPath)
	}

	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrInvalidWatchPath, err)
	}
	realPath, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrWatchRootNotDir, err)
	}
	realPath = stripWindowsExtendedPrefix(filepath.Clean(realPath))
	fi, err := os.Stat(realPath)
	if err != nil || !fi.IsDir() {
		return "", fmt.Errorf("%w: %s", ErrWatchRootNotDir, rawRoot)
	}
	return realPath, nil
}

// normalizeEventRelPath validates rawPath against security guardrails and
// returns a clean forward-slash relative path inside rootReal, or ("", false)
// when rawPath escapes rootReal or uses forbidden syntax.
func normalizeEventRelPath(rootReal, rawPath string) (string, bool) {
	if rawPath == "" || strings.ContainsRune(rawPath, '\x00') {
		return "", false
	}
	if hasWindowsExtendedPrefix(rawPath) || isWindowsDriveRelative(rawPath) || hasNTFSADSSyntax(rawPath) {
		return "", false
	}

	candidate := rawPath
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(rootReal, candidate)
	}
	candidate = filepath.Clean(stripWindowsExtendedPrefix(candidate))

	// If the path currently exists on disk, refuse symlinks/NTFS junctions and
	// verify the resolved target remains strictly inside rootReal.
	if isLink, err := isSymlinkOrReparsePoint(candidate); err == nil {
		if isLink {
			return "", false
		}
		if resolved, rErr := filepath.EvalSymlinks(candidate); rErr == nil {
			resolvedClean := filepath.Clean(stripWindowsExtendedPrefix(resolved))
			if !isWithinRoot(rootReal, resolvedClean) {
				return "", false
			}
		}
	}

	rel, ok := relWithinRoot(rootReal, candidate)
	if !ok || rel == "" || rel == "." {
		return "", false
	}
	relSlash := filepath.ToSlash(rel)
	if hasUnsafeSegment(relSlash) {
		return "", false
	}
	return relSlash, true
}

func isWithinRoot(rootReal, target string) bool {
	_, ok := relWithinRoot(rootReal, target)
	return ok
}

func relWithinRoot(rootReal, target string) (string, bool) {
	rNorm := rootReal
	tNorm := target
	if runtime.GOOS == "windows" {
		rNorm = strings.ToLower(rNorm)
		tNorm = strings.ToLower(tNorm)
	}
	rel, err := filepath.Rel(rNorm, tNorm)
	if err != nil {
		return "", false
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	// Recompute case-preserving rel on Windows using original casing when valid.
	if runtime.GOOS == "windows" {
		if exactRel, rErr := filepath.Rel(rootReal, target); rErr == nil {
			return exactRel, true
		}
	}
	return rel, true
}

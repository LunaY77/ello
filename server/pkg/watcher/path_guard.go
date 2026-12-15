package watcher

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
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
// when rawPath escapes rootReal, traverses any symlink or NTFS Directory
// Junction, fails EvalSymlinks (fail-closed), or uses forbidden syntax.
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

	// Split candidate into its deepest currently existing ancestor and any
	// trailing non-existent segments (e.g. OpRemove or uncreated child paths).
	existing, tail, ok := splitExistingPrefix(candidate)
	if !ok {
		return "", false
	}
	for _, seg := range tail {
		if hasUnsafeSegment(seg) {
			return "", false
		}
	}

	// Walk every existing ancestor component down to rootReal and reject any
	// symlink, NTFS reparse point, or unsafe segment (fail-closed).
	if !verifyExistingAncestorsUnderRoot(rootReal, existing) {
		return "", false
	}

	// Canonicalize the existing prefix via EvalSymlinks (fail-closed on any
	// error) so Windows 8.3 short paths and OS aliases match rootReal while
	// preventing any link-based escape outside rootReal.
	resolved, err := filepath.EvalSymlinks(existing)
	if err != nil {
		return "", false
	}
	resolvedClean := filepath.Clean(stripWindowsExtendedPrefix(resolved))
	if !isWithinRoot(rootReal, resolvedClean) {
		return "", false
	}

	canonical := resolvedClean
	for _, seg := range tail {
		canonical = filepath.Join(canonical, seg)
	}

	rel, ok := relWithinRoot(rootReal, canonical)
	if !ok || rel == "" || rel == "." {
		return "", false
	}
	relSlash := filepath.ToSlash(rel)
	if hasUnsafeSegment(relSlash) {
		return "", false
	}
	return relSlash, true
}

// splitExistingPrefix walks upward from candidate via os.Lstat until it finds
// the deepest path component that currently exists on disk. Any error other
// than os.ErrNotExist fails closed.
func splitExistingPrefix(candidate string) (string, []string, bool) {
	cur := candidate
	var revTail []string
	for {
		_, err := os.Lstat(cur)
		if err == nil {
			slices.Reverse(revTail)
			return cur, revTail, true
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", nil, false
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", nil, false
		}
		revTail = append(revTail, filepath.Base(cur))
		cur = parent
	}
}

// verifyExistingAncestorsUnderRoot inspects every existing path component from
// existing up to rootReal, rejecting any symlink or NTFS Directory Junction
// (even when the target resolves back inside rootReal) and any unsafe segment.
// Windows 8.3 short names and OS aliases strictly above rootReal are matched by
// canonicalizing cur when it does not textually sit under rootReal.
func verifyExistingAncestorsUnderRoot(rootReal, existing string) bool {
	cur := existing
	for {
		if pathsEqual(cur, rootReal) {
			return true
		}
		isLink, err := isSymlinkOrReparsePoint(cur)
		if err != nil || isLink {
			return false
		}
		reachedRoot, ok := checkAliasContainment(rootReal, cur)
		if !ok {
			return false
		}
		if reachedRoot {
			return true
		}
		if hasUnsafeSegment(filepath.Base(cur)) {
			return false
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return false
		}
		cur = parent
	}
}

// checkAliasContainment verifies cur when it does not textually sit under
// rootReal (e.g. Windows 8.3 short paths or macOS /var aliases), reporting
// whether cur canonicalizes to rootReal and whether it remains inside rootReal.
func checkAliasContainment(rootReal, cur string) (reachedRoot bool, ok bool) {
	if isWithinRoot(rootReal, cur) {
		return false, true
	}
	resolved, err := filepath.EvalSymlinks(cur)
	if err != nil {
		return false, false
	}
	resolvedClean := filepath.Clean(stripWindowsExtendedPrefix(resolved))
	if pathsEqual(resolvedClean, rootReal) {
		return true, true
	}
	return false, isWithinRoot(rootReal, resolvedClean)
}

func pathsEqual(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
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

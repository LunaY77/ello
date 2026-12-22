package watcher

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/LunaY77/ello/server/pkg/safefs"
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

// ValidateRootPath verifies that rawRoot is a safe, existing local directory
// without Windows extended/NT prefixes, UNC paths, drive-relative paths, NTFS
// ADS, or NUL bytes, and returns its canonical real path.
func ValidateRootPath(rawRoot string) (string, error) {
	trimmed := strings.TrimSpace(rawRoot)
	if err := safefs.RejectForbiddenRawSyntax(trimmed); err != nil {
		return "", fmt.Errorf("%w: %w", ErrInvalidWatchPath, err)
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrInvalidWatchPath, err)
	}
	realPath, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrWatchRootNotDir, err)
	}
	realPath = safefs.StripExtendedPrefix(filepath.Clean(realPath))
	fi, err := os.Stat(realPath)
	if err != nil || !fi.IsDir() {
		return "", fmt.Errorf("%w: %s", ErrWatchRootNotDir, rawRoot)
	}
	return realPath, nil
}

// normalizeEventRelPath validates rawPath against unified safefs security
// guardrails and returns a clean forward-slash relative path inside rootReal,
// or ("", false) when rawPath escapes rootReal, traverses any symlink or NTFS
// Directory Junction (including dangling junctions), fails EvalSymlinks, or
// uses forbidden syntax (UNC, \??\, ADS, trailing dot/space, "CON .txt").
func normalizeEventRelPath(rootReal, rawPath string) (string, bool) {
	relSlash, _, err := safefs.NormalizePathUnderRoot(rootReal, rawPath, false)
	if err != nil || relSlash == "" || relSlash == "." {
		return "", false
	}
	return relSlash, true
}

//go:build !windows

package permission

import (
	"os"
	"path/filepath"
)

// isSymlinkOrReparsePoint inspects path via os.Lstat without following symlinks.
func isSymlinkOrReparsePoint(path string) (bool, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return false, err
	}
	return fi.Mode()&os.ModeSymlink != 0, nil
}

// resolveReparseTarget resolves a symlink target on Unix via filepath.EvalSymlinks.
func resolveReparseTarget(path string) (string, bool) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", false
	}
	return filepath.Clean(resolved), true
}

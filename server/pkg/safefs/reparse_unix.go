//go:build !windows

package safefs

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

const openReadNoBlockFlag = os.O_RDONLY | syscall.O_NONBLOCK

// IsSymlinkOrReparsePoint inspects path via os.Lstat without following symlinks.
func IsSymlinkOrReparsePoint(path string) (bool, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return false, err
	}
	return fi.Mode()&os.ModeSymlink != 0, nil
}

// IsFileInfoSymlinkOrReparse reports whether fi indicates a symlink.
func IsFileInfoSymlinkOrReparse(_ string, fi os.FileInfo) (bool, error) {
	if fi == nil {
		return false, fmt.Errorf("file info is nil")
	}
	return fi.Mode()&os.ModeSymlink != 0, nil
}

// ResolveReparseTarget resolves a symlink target on Unix via filepath.EvalSymlinks.
func ResolveReparseTarget(path string) (string, bool) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", false
	}
	return filepath.Clean(resolved), true
}

// RestrictSecretFilePermissions enforces 0600 owner-only permissions on Unix.
func RestrictSecretFilePermissions(path string) error {
	if err := os.Chmod(path, 0o600); err != nil {
		return fmt.Errorf("chmod 0600 %s: %w", path, err)
	}
	return nil
}

// TightenExistingSecretPermissions tightens an existing file to 0600 when any
// group or other permission bits are set.
func TightenExistingSecretPermissions(path string, fi os.FileInfo) error {
	if fi == nil {
		return RestrictSecretFilePermissions(path)
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return RestrictSecretFilePermissions(path)
	}
	return nil
}

// OpenReadShared opens path for reading with share flags that allow concurrent
// atomic replacement on platforms where plain readers block renames. On POSIX
// systems os.Open already allows concurrent rename.
func OpenReadShared(path string) (*os.File, error) {
	return os.Open(path)
}

func renameReplaceAtomic(src, dst string) error {
	return os.Rename(src, dst)
}

func isTransientRenameError(_ error) bool {
	return false
}

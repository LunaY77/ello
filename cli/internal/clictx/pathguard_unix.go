//go:build !windows

package clictx

import (
	"fmt"
	"os"
)

// AssertNotReparseOrSymlink rejects symbolic links on Unix platforms.
func AssertNotReparseOrSymlink(path string, fi os.FileInfo) error {
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("path must not be a symlink: %s", path)
	}
	return nil
}

// CheckTokenPermissions verifies that api.token is not accessible to group or other users.
func CheckTokenPermissions(fi os.FileInfo) (bool, string) {
	mode := fi.Mode().Perm()
	ok := (mode & 0o077) == 0
	return ok, fmt.Sprintf("mode=%04o", mode)
}

// CheckLogDirPermissions verifies that the local log directory uses strict
// owner-only 0700 permissions on Unix platforms.
func CheckLogDirPermissions(fi os.FileInfo) (bool, string) {
	mode := fi.Mode().Perm()
	if mode == 0o700 {
		return true, fmt.Sprintf("mode=%04o", mode)
	}
	return false, fmt.Sprintf("mode=%04o (expected 0700)", mode)
}

// CheckLogFilePermissions verifies that local JSONL log files use strict
// owner-only 0600 permissions on Unix platforms.
func CheckLogFilePermissions(fi os.FileInfo) (bool, string) {
	mode := fi.Mode().Perm()
	if mode == 0o600 {
		return true, fmt.Sprintf("mode=%04o", mode)
	}
	return false, fmt.Sprintf("mode=%04o (expected 0600)", mode)
}

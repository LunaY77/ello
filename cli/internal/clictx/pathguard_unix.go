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

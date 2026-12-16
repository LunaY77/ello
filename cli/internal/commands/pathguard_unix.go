//go:build !windows

package commands

import (
	"fmt"
	"os"
)

func assertNotReparseOrSymlink(path string, fi os.FileInfo) error {
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("path must not be a symlink: %s", path)
	}
	return nil
}

func checkTokenPermissions(fi os.FileInfo) (bool, string) {
	mode := fi.Mode().Perm()
	ok := (mode & 0o077) == 0
	return ok, fmt.Sprintf("mode=%04o", mode)
}

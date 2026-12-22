//go:build windows

package commands

import (
	"fmt"
	"os"
	"syscall"
)

const fileAttributeReparsePoint = 0x0400

func assertNotReparseOrSymlink(path string, fi os.FileInfo) error {
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("path must not be a symlink: %s", path)
	}
	if sys, ok := fi.Sys().(*syscall.Win32FileAttributeData); ok && sys != nil {
		if sys.FileAttributes&fileAttributeReparsePoint != 0 {
			return fmt.Errorf("path must not be a reparse point or NTFS junction: %s", path)
		}
	}
	return nil
}

func checkTokenPermissions(_ os.FileInfo) (bool, string) {
	return true, "present (Windows ACL)"
}

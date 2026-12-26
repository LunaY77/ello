//go:build windows

package clictx

import (
	"fmt"
	"os"
	"syscall"
)

const fileAttributeReparsePoint = 0x0400

// AssertNotReparseOrSymlink rejects symbolic links and NTFS reparse points /
// directory junctions on Windows.
func AssertNotReparseOrSymlink(path string, fi os.FileInfo) error {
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

// CheckTokenPermissions reports token file status on Windows ACL filesystems.
func CheckTokenPermissions(_ os.FileInfo) (bool, string) {
	return true, "present (Windows ACL)"
}

// CheckLogDirPermissions reports log directory permission status on Windows ACL filesystems.
func CheckLogDirPermissions(_ os.FileInfo) (bool, string) {
	return true, "present (Windows ACL)"
}

// CheckLogFilePermissions reports log file permission status on Windows ACL filesystems.
func CheckLogFilePermissions(_ os.FileInfo) (bool, string) {
	return true, "present (Windows ACL)"
}

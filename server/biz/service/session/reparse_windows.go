//go:build windows

package session

import (
	"os"

	"golang.org/x/sys/windows"
)

// isSymlinkOrReparsePoint inspects path without following links using os.Lstat
// and Win32 GetFileAttributes (FILE_ATTRIBUTE_REPARSE_POINT), reliably
// detecting valid and dangling Windows NTFS Directory Junctions and symlinks.
func isSymlinkOrReparsePoint(path string) (bool, error) {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false, err
	}
	attrs, attrErr := windows.GetFileAttributes(ptr)
	if attrErr == nil {
		if attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return true, nil
		}
	}
	fi, lErr := os.Lstat(path)
	if lErr != nil {
		return false, lErr
	}
	return fi.Mode()&os.ModeSymlink != 0, nil
}

//go:build windows

package pathguard

import (
	"os"

	"golang.org/x/sys/windows"
)

// isSymlinkOrReparsePoint inspects path via Windows GetFileAttributes
// (FILE_ATTRIBUTE_REPARSE_POINT) and os.Lstat without following the link so
// NTFS Directory Junctions—including dangling junctions—are always detected.
func isSymlinkOrReparsePoint(path string) (bool, error) {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false, err
	}
	attrs, attrErr := windows.GetFileAttributes(ptr)
	if attrErr == nil && attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return true, nil
	}
	fi, err := os.Lstat(path)
	if err != nil {
		if attrErr == nil {
			return false, err
		}
		return false, err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return true, nil
	}
	if attrErr != nil {
		return false, attrErr
	}
	return false, nil
}

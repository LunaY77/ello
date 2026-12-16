//go:build windows

package watcher

import (
	"os"

	"golang.org/x/sys/windows"
)

// isSymlinkOrReparsePoint inspects path via os.Lstat and Windows
// GetFileAttributes (FILE_ATTRIBUTE_REPARSE_POINT) so NTFS Directory Junctions
// and symlinks are reliably detected without following them.
func isSymlinkOrReparsePoint(path string) (bool, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return false, err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return true, nil
	}
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false, err
	}
	attrs, err := windows.GetFileAttributes(ptr)
	if err != nil {
		return false, err
	}
	return attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0, nil
}

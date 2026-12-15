//go:build windows

package workspace

import (
	"os"
	"syscall"

	"golang.org/x/sys/windows"
)

// IsSymlinkOrReparsePoint inspects path via os.Lstat and Windows
// GetFileAttributes (FILE_ATTRIBUTE_REPARSE_POINT) so symlinks and NTFS
// Directory Junctions are reliably detected without following them.
func IsSymlinkOrReparsePoint(path string) (bool, error) {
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

// enumeratePlatformRoots returns mounted Windows drive roots (e.g. C:\, D:\, E:\).
func enumeratePlatformRoots() []string {
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		mask = 0
	}
	roots := make([]string, 0, 8)
	for i := range 26 {
		if mask != 0 && (mask&(1<<uint(i))) == 0 {
			continue
		}
		drive := string(rune('A'+i)) + `:\`
		if fi, sErr := os.Stat(drive); sErr == nil && fi.IsDir() {
			roots = append(roots, drive)
		}
	}
	return roots
}

// isDirReadable checks whether dirPath can be opened for directory listing.
func isDirReadable(dirPath string) bool {
	f, err := os.Open(dirPath)
	if err != nil {
		return false
	}
	_ = f.Close()
	return true
}

// pathInodeKey returns a filesystem-stable identity key for loop detection.
// On Windows, os.Stat does not expose POSIX (dev, ino), so we return ok=false
// and let callers fall back to case-folded canonical path deduplication.
func pathInodeKey(_ os.FileInfo) (uint64, uint64, bool) {
	return 0, 0, false
}

// clearReadOnlyForRemove clears the Windows read-only attribute so .git/objects/pack
// files can be removed cleanly during failed clone rollback.
func clearReadOnlyForRemove(path string) {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return
	}
	attrs, err := windows.GetFileAttributes(ptr)
	if err != nil {
		return
	}
	if attrs&syscall.FILE_ATTRIBUTE_READONLY != 0 {
		_ = windows.SetFileAttributes(ptr, attrs&^syscall.FILE_ATTRIBUTE_READONLY)
	}
}

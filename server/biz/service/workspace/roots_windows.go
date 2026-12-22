//go:build windows

package workspace

import (
	"os"
	"syscall"

	"golang.org/x/sys/windows"
)

// enumeratePlatformRoots returns mounted Windows drive roots (e.g. C:\, D:\).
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

// pathInodeKey returns a filesystem-stable identity key for loop detection.
// On Windows, os.Stat does not expose POSIX (dev, ino), so we return ok=false
// and let callers fall back to case-folded canonical path deduplication.
func pathInodeKey(_ os.FileInfo) (uint64, uint64, bool) {
	return 0, 0, false
}

// clearReadOnlyForRemove clears the Windows read-only attribute so .git/objects/pack
// files can be removed cleanly during failed-clone rollback.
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

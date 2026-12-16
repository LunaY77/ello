//go:build windows

package permission

import (
	"os"
	"path/filepath"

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

// resolveReparseTarget opens path following Windows reparse points (including
// NTFS Directory Junctions / mount points that filepath.EvalSymlinks may leave
// unexpanded) and returns the canonical real target path via GetFinalPathNameByHandle.
func resolveReparseTarget(path string) (string, bool) {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", false
	}
	h, err := windows.CreateFile(
		ptr,
		0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		return "", false
	}
	defer func() { _ = windows.CloseHandle(h) }()

	const fileNameNormalized uint32 = 0 // Win32 FILE_NAME_NORMALIZED | VOLUME_NAME_DOS
	buf := make([]uint16, windows.MAX_PATH+128)
	for {
		n, gErr := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), fileNameNormalized)
		if gErr != nil {
			return "", false
		}
		if int(n) < len(buf) {
			resolved := windows.UTF16ToString(buf[:n])
			return filepath.Clean(stripWindowsExtendedPrefix(resolved)), true
		}
		buf = make([]uint16, int(n)+1)
	}
}

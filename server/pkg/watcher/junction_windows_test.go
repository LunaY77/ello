//go:build windows

package watcher

import (
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// createDirLinkForTest creates a real Windows NTFS Directory Junction using
// Win32 DeviceIoControl(FSCTL_SET_REPARSE_POINT) without invoking cmd.exe.
func createDirLinkForTest(t *testing.T, linkPath, targetDir string) {
	t.Helper()
	absTarget, err := filepath.Abs(targetDir)
	if err != nil {
		t.Fatalf("abs target: %v", err)
	}
	if err := os.Mkdir(linkPath, 0o755); err != nil {
		t.Fatalf("mkdir junction mount point: %v", err)
	}

	ptr, err := windows.UTF16PtrFromString(linkPath)
	if err != nil {
		t.Fatalf("utf16 link path: %v", err)
	}
	h, err := windows.CreateFile(
		ptr,
		windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		t.Fatalf("CreateFile for junction: %v", err)
	}
	defer func() {
		_ = windows.CloseHandle(h)
	}()

	substName := `\??\` + absTarget
	printName := absTarget
	substUTF16 := windows.StringToUTF16(substName)
	printUTF16 := windows.StringToUTF16(printName)

	// Lengths exclude trailing NUL in UTF-16 byte count per REPARSE_DATA_BUFFER spec.
	substBytes := uint16((len(substUTF16) - 1) * 2)
	printBytes := uint16((len(printUTF16) - 1) * 2)

	// Header: ReparseTag(4) + ReparseDataLength(2) + Reserved(2) = 8 bytes
	// MountPointReparseBuffer: SubstOffset(2) + SubstLen(2) + PrintOffset(2) + PrintLen(2) = 8 bytes
	dataLen := uint16(8 + len(substUTF16)*2 + len(printUTF16)*2)
	buf := make([]byte, 8+int(dataLen))

	putU32 := func(off int, v uint32) {
		buf[off] = byte(v)
		buf[off+1] = byte(v >> 8)
		buf[off+2] = byte(v >> 16)
		buf[off+3] = byte(v >> 24)
	}
	putU16 := func(off int, v uint16) {
		buf[off] = byte(v)
		buf[off+1] = byte(v >> 8)
	}

	const ioReparseTagMountPoint uint32 = 0xA0000003
	const fsctlSetReparsePoint uint32 = 0x000900A4

	putU32(0, ioReparseTagMountPoint)
	putU16(4, dataLen)
	putU16(6, 0)
	putU16(8, 0)                          // SubstituteNameOffset
	putU16(10, substBytes)                // SubstituteNameLength
	putU16(12, uint16(len(substUTF16)*2)) // PrintNameOffset
	putU16(14, printBytes)                // PrintNameLength

	off := 16
	for _, u := range substUTF16 {
		putU16(off, u)
		off += 2
	}
	for _, u := range printUTF16 {
		putU16(off, u)
		off += 2
	}

	var bytesReturned uint32
	if err := windows.DeviceIoControl(
		h,
		fsctlSetReparsePoint,
		&buf[0],
		uint32(len(buf)),
		nil,
		0,
		&bytesReturned,
		nil,
	); err != nil {
		t.Fatalf("DeviceIoControl(FSCTL_SET_REPARSE_POINT): %v", err)
	}
	t.Cleanup(func() {
		// Remove ONLY the junction mount point itself (never touches targetDir).
		_ = os.Remove(linkPath)
	})
	_ = unsafe.Sizeof(bytesReturned)
}

// TestNormalizeEventRelPathWindows83ShortPath verifies that events carrying a
// Windows 8.3 short-path prefix match a canonicalized ValidateRootPath root
// (both for existing and non-existent child files), while still blocking
// NTFS junctions reached through the 8.3 short path.
func TestNormalizeEventRelPathWindows83ShortPath(t *testing.T) {
	base := t.TempDir()
	longRoot := filepath.Join(base, "VeryLongWorkspaceDirectoryName123456")
	if err := os.MkdirAll(filepath.Join(longRoot, "sub"), 0o755); err != nil {
		t.Fatalf("mkdir longRoot: %v", err)
	}
	outside := t.TempDir()
	escapeLink := filepath.Join(longRoot, "escape_link")
	createDirLinkForTest(t, escapeLink, outside)
	if err := os.WriteFile(filepath.Join(outside, "exists.txt"), []byte("x"), 0o600); err != nil {
		t.Fatalf("write outside file: %v", err)
	}

	rootReal, err := ValidateRootPath(longRoot)
	if err != nil {
		t.Fatalf("ValidateRootPath: %v", err)
	}

	// Obtain Windows 8.3 short path if the volume has 8.3 name generation enabled.
	inPtr, err := windows.UTF16PtrFromString(longRoot)
	if err != nil {
		t.Fatalf("UTF16PtrFromString: %v", err)
	}
	buf := make([]uint16, windows.MAX_PATH+64)
	n, err := windows.GetShortPathName(inPtr, &buf[0], uint32(len(buf)))
	if err != nil || n == 0 {
		t.Fatalf("GetShortPathName(%q) failed: n=%d err=%v", longRoot, n, err)
	}
	shortRoot := windows.UTF16ToString(buf[:n])

	// Non-existent file under 8.3 short root must resolve cleanly inside rootReal.
	if rel, ok := normalizeEventRelPath(rootReal, filepath.Join(shortRoot, "a.go")); !ok || rel != "a.go" {
		t.Fatalf("normalizeEventRelPath(shortRoot/a.go) = (%q, %v), want (\"a.go\", true) [short=%q real=%q]", rel, ok, shortRoot, rootReal)
	}
	if rel, ok := normalizeEventRelPath(rootReal, filepath.Join(shortRoot, "sub", "new.go")); !ok || rel != "sub/new.go" {
		t.Fatalf("normalizeEventRelPath(shortRoot/sub/new.go) = (%q, %v), want (\"sub/new.go\", true)", rel, ok)
	}

	// Junction accessed via 8.3 short root must still be blocked (existing & deleted).
	if rel, ok := normalizeEventRelPath(rootReal, filepath.Join(shortRoot, "escape_link", "exists.txt")); ok {
		t.Fatalf("expected junction existing file via short root to be blocked, got %q", rel)
	}
	if rel, ok := normalizeEventRelPath(rootReal, filepath.Join(shortRoot, "escape_link", "deleted.txt")); ok {
		t.Fatalf("expected junction deleted file via short root to be blocked, got %q", rel)
	}
}

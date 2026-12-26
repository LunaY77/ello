//go:build windows

// Package safefstest provides cross-platform filesystem security test helpers,
// including Win32 NTFS Directory Junction creation without spawning cmd.exe.
package safefstest

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

const (
	ioReparseTagMountPoint uint32 = 0xA0000003
	fsctlSetReparsePoint   uint32 = 0x000900A4
)

// CreateNTFSJunction creates a real Windows NTFS Directory Junction at linkDir
// pointing to targetDir using Win32 DeviceIoControl(FSCTL_SET_REPARSE_POINT)
// instead of spawning cmd.exe /c mklink /J. Any stale entry at linkDir is
// removed before creation, and t.Cleanup unlinks only linkDir (never touching
// targetDir).
func CreateNTFSJunction(t testing.TB, linkDir, targetDir string) {
	t.Helper()

	absTarget, err := filepath.Abs(targetDir)
	if err != nil {
		t.Fatalf("safefstest.CreateNTFSJunction abs target %q: %v", targetDir, err)
	}
	if err := os.RemoveAll(linkDir); err != nil {
		t.Fatalf("safefstest.CreateNTFSJunction clean existing %q: %v", linkDir, err)
	}
	if err := os.MkdirAll(filepath.Dir(linkDir), 0o755); err != nil {
		t.Fatalf("safefstest.CreateNTFSJunction mkdir parent for %q: %v", linkDir, err)
	}
	if err := os.Mkdir(linkDir, 0o755); err != nil {
		t.Fatalf("safefstest.CreateNTFSJunction mkdir mount point %q: %v", linkDir, err)
	}

	ptr, err := windows.UTF16PtrFromString(linkDir)
	if err != nil {
		_ = os.Remove(linkDir)
		t.Fatalf("safefstest.CreateNTFSJunction utf16 link path %q: %v", linkDir, err)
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
		_ = os.Remove(linkDir)
		t.Fatalf("safefstest.CreateNTFSJunction CreateFile %q: %v", linkDir, err)
	}

	substUTF16 := windows.StringToUTF16(`\??\` + absTarget)
	printUTF16 := windows.StringToUTF16(absTarget)
	substBytes := uint16((len(substUTF16) - 1) * 2)
	printBytes := uint16((len(printUTF16) - 1) * 2)
	dataLen := uint16(8 + len(substUTF16)*2 + len(printUTF16)*2)
	buf := make([]byte, 8+int(dataLen))

	binary.LittleEndian.PutUint32(buf[0:4], ioReparseTagMountPoint)
	binary.LittleEndian.PutUint16(buf[4:6], dataLen)
	binary.LittleEndian.PutUint16(buf[8:10], 0)
	binary.LittleEndian.PutUint16(buf[10:12], substBytes)
	binary.LittleEndian.PutUint16(buf[12:14], uint16(len(substUTF16)*2))
	binary.LittleEndian.PutUint16(buf[14:16], printBytes)

	off := 16
	for _, u := range substUTF16 {
		binary.LittleEndian.PutUint16(buf[off:off+2], u)
		off += 2
	}
	for _, u := range printUTF16 {
		binary.LittleEndian.PutUint16(buf[off:off+2], u)
		off += 2
	}

	var returned uint32
	ioctlErr := windows.DeviceIoControl(
		h,
		fsctlSetReparsePoint,
		&buf[0],
		uint32(len(buf)),
		nil,
		0,
		&returned,
		nil,
	)
	_ = windows.CloseHandle(h)
	if ioctlErr != nil {
		_ = os.Remove(linkDir)
		t.Fatalf("safefstest.CreateNTFSJunction DeviceIoControl(%q -> %q): %v", linkDir, absTarget, ioctlErr)
	}

	t.Cleanup(func() {
		// Unlink only the junction mount point; never touches targetDir.
		_ = os.Remove(linkDir)
	})
}

// CreateDirLink creates a directory reparse link at linkDir pointing to
// targetDir (NTFS Directory Junction on Windows, directory symlink on Unix)
// and registers cleanup of linkDir via t.Cleanup.
func CreateDirLink(t testing.TB, linkDir, targetDir string) {
	t.Helper()
	CreateNTFSJunction(t, linkDir, targetDir)
}

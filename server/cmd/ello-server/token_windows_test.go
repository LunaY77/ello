//go:build windows

package main

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

// createTestNTFSJunction creates a Windows NTFS Directory Junction at linkDir
// pointing to targetDir via Win32 FSCTL_SET_REPARSE_POINT (no cmd.exe mklink).
func createTestNTFSJunction(t *testing.T, linkDir, targetDir string) {
	t.Helper()
	absTarget, err := filepath.Abs(targetDir)
	if err != nil {
		t.Fatalf("abs target: %v", err)
	}
	if err := os.Mkdir(linkDir, 0o700); err != nil {
		t.Fatalf("mkdir junction dir: %v", err)
	}
	t.Cleanup(func() {
		// os.Remove removes only the junction reparse point, never target contents.
		_ = os.Remove(linkDir)
	})

	subUTF16 := utf16.Encode([]rune(`\??\` + absTarget))
	printUTF16 := utf16.Encode([]rune(absTarget))
	subBytesLen := len(subUTF16) * 2
	printBytesLen := len(printUTF16) * 2

	reparseDataLen := 8 + subBytesLen + 2 + printBytesLen + 2
	buf := make([]byte, 8+reparseDataLen)
	binary.LittleEndian.PutUint32(buf[0:4], windows.IO_REPARSE_TAG_MOUNT_POINT)
	binary.LittleEndian.PutUint16(buf[4:6], uint16(reparseDataLen))
	binary.LittleEndian.PutUint16(buf[6:8], 0)
	binary.LittleEndian.PutUint16(buf[8:10], 0)
	binary.LittleEndian.PutUint16(buf[10:12], uint16(subBytesLen))
	binary.LittleEndian.PutUint16(buf[12:14], uint16(subBytesLen+2))
	binary.LittleEndian.PutUint16(buf[14:16], uint16(printBytesLen))

	off := 16
	for _, u := range subUTF16 {
		binary.LittleEndian.PutUint16(buf[off:off+2], u)
		off += 2
	}
	off += 2 // NUL terminator
	for _, u := range printUTF16 {
		binary.LittleEndian.PutUint16(buf[off:off+2], u)
		off += 2
	}

	linkPtr, err := windows.UTF16PtrFromString(linkDir)
	if err != nil {
		t.Fatalf("UTF16PtrFromString: %v", err)
	}
	handle, err := windows.CreateFile(
		linkPtr,
		windows.GENERIC_WRITE,
		0,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		t.Fatalf("CreateFile(%s): %v", linkDir, err)
	}
	defer func() {
		_ = windows.CloseHandle(handle)
	}()

	var returned uint32
	if err := windows.DeviceIoControl(
		handle,
		windows.FSCTL_SET_REPARSE_POINT,
		&buf[0],
		uint32(len(buf)),
		nil,
		0,
		&returned,
		nil,
	); err != nil {
		t.Fatalf("DeviceIoControl(FSCTL_SET_REPARSE_POINT): %v", err)
	}
}

// TestEnsureAPITokenRejectsNTFSJunctionAndAppliesProtectedDACL verifies P0-3 on
// Windows:
//   - Direct and ancestor NTFS Directory Junctions are rejected on read, create,
//     and override paths without writing into the outside target directory.
//   - Persisted api.token receives a protected DACL (SE_DACL_PROTECTED).
func TestEnsureAPITokenRejectsNTFSJunctionAndAppliesProtectedDACL(t *testing.T) {
	baseDir := t.TempDir()
	outsideDir := filepath.Join(baseDir, "outside_target")
	if err := os.MkdirAll(filepath.Join(outsideDir, "nested"), 0o700); err != nil {
		t.Fatalf("mkdir outside_target: %v", err)
	}

	junctionDir := filepath.Join(baseDir, "junction_data")
	createTestNTFSJunction(t, junctionDir, outsideDir)

	// 1. Cold create through NTFS junction parent MUST fail and leave outside_target clean.
	if _, err := ensureAPIToken(filepath.Join(junctionDir, "api.token"), ""); err == nil {
		t.Fatal("expected ensureAPIToken(create) through NTFS junction to be rejected")
	}
	if _, err := os.Stat(filepath.Join(outsideDir, "api.token")); !os.IsNotExist(err) {
		t.Fatalf("api.token leaked into outside_target through junction (stat err=%v)", err)
	}

	// 2. Override write through NTFS junction MUST fail.
	if _, err := ensureAPIToken(filepath.Join(junctionDir, "api.token"), "override-token-value"); err == nil {
		t.Fatal("expected ensureAPIToken(override) through NTFS junction to be rejected")
	}

	// 3. Seed a valid token in the real directory and verify read through direct
	//    and ancestor junctions is rejected.
	realTokPath := filepath.Join(outsideDir, "api.token")
	if _, err := ensureAPIToken(realTokPath, ""); err != nil {
		t.Fatalf("seed real api.token: %v", err)
	}
	nestedRealPath := filepath.Join(outsideDir, "nested", "api.token")
	if _, err := ensureAPIToken(nestedRealPath, ""); err != nil {
		t.Fatalf("seed nested api.token: %v", err)
	}
	if _, err := ensureAPIToken(filepath.Join(junctionDir, "api.token"), ""); err == nil {
		t.Fatal("expected ensureAPIToken(read) through direct NTFS junction to be rejected")
	}
	if _, err := ensureAPIToken(filepath.Join(junctionDir, "nested", "api.token"), ""); err == nil {
		t.Fatal("expected ensureAPIToken(read) through ancestor NTFS junction to be rejected")
	}

	// 4. Verify real api.token has a Windows protected DACL (SE_DACL_PROTECTED).
	sd, err := windows.GetNamedSecurityInfo(
		realTokPath,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION,
	)
	if err != nil {
		t.Fatalf("GetNamedSecurityInfo(%s): %v", realTokPath, err)
	}
	ctrl, _, err := sd.Control()
	if err != nil {
		t.Fatalf("sd.Control(): %v", err)
	}
	if ctrl&windows.SE_DACL_PROTECTED == 0 {
		t.Fatalf("expected SE_DACL_PROTECTED on %s, got control=0x%x", realTokPath, ctrl)
	}
}

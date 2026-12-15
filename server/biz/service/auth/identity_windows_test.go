//go:build windows

package auth_test

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"unicode/utf16"

	"golang.org/x/sys/windows"

	authsvc "github.com/LunaY77/ello/server/biz/service/auth"
)

// createNTFSJunction creates a real Windows NTFS Directory Junction at linkDir
// targeting targetDir using Win32 FSCTL_SET_REPARSE_POINT (no cmd.exe mklink).
func createNTFSJunction(t *testing.T, linkDir, targetDir string) {
	t.Helper()
	absTarget, err := filepath.Abs(targetDir)
	if err != nil {
		t.Fatalf("abs target: %v", err)
	}
	if err := os.Mkdir(linkDir, 0o700); err != nil {
		t.Fatalf("mkdir junction dir: %v", err)
	}
	t.Cleanup(func() {
		// os.Remove invokes RemoveDirectory on Windows, unlinking only the junction.
		_ = os.Remove(linkDir)
	})

	subUTF16 := utf16.Encode([]rune(`\??\` + absTarget))
	printUTF16 := utf16.Encode([]rune(absTarget))
	subBytesLen := len(subUTF16) * 2
	printBytesLen := len(printUTF16) * 2

	// REPARSE_DATA_BUFFER header (8 bytes) + MountPointReparseBuffer header (8 bytes)
	// + substitute name + NUL + print name + NUL.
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
		t.Fatalf("CreateFile for junction %s: %v", linkDir, err)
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

// TestServerIdentityRejectsNTFSJunctionParentOnReadAndCreate verifies that
// ServerIdentityStore.LoadOrCreate blocks both readExisting (pre-existing file)
// and first-boot creation when the parent directory or an ancestor is an NTFS
// Directory Junction.
func TestServerIdentityRejectsNTFSJunctionParentOnReadAndCreate(t *testing.T) {
	baseDir := t.TempDir()
	realDir := filepath.Join(baseDir, "real_data")
	if err := os.MkdirAll(filepath.Join(realDir, "nested"), 0o700); err != nil {
		t.Fatalf("mkdir real_data: %v", err)
	}

	// Seed valid existing identity files inside the real directory and nested subdir.
	directRealPath := filepath.Join(realDir, "server_identity.json")
	if _, err := authsvc.NewServerIdentityStore(directRealPath, "RealBrain", nil).LoadOrCreate(); err != nil {
		t.Fatalf("seed real identity: %v", err)
	}
	nestedRealPath := filepath.Join(realDir, "nested", "server_identity.json")
	if _, err := authsvc.NewServerIdentityStore(nestedRealPath, "NestedBrain", nil).LoadOrCreate(); err != nil {
		t.Fatalf("seed nested identity: %v", err)
	}

	junctionDir := filepath.Join(baseDir, "junction_parent")
	createNTFSJunction(t, junctionDir, realDir)

	// 1. Existing file read path through direct NTFS junction parent MUST fail.
	juncReadStore := authsvc.NewServerIdentityStore(filepath.Join(junctionDir, "server_identity.json"), "", nil)
	if _, err := juncReadStore.LoadOrCreate(); err == nil {
		t.Fatal("expected LoadOrCreate(readExisting) through NTFS junction parent to be rejected")
	}

	// 2. Existing file read path through nested ancestor NTFS junction MUST fail.
	juncNestedStore := authsvc.NewServerIdentityStore(filepath.Join(junctionDir, "nested", "server_identity.json"), "", nil)
	if _, err := juncNestedStore.LoadOrCreate(); err == nil {
		t.Fatal("expected LoadOrCreate(readExisting) through ancestor NTFS junction to be rejected")
	}

	// 3. Create path through NTFS junction parent MUST also fail.
	juncCreateStore := authsvc.NewServerIdentityStore(filepath.Join(junctionDir, "brand_new.json"), "", nil)
	if _, err := juncCreateStore.LoadOrCreate(); err == nil {
		t.Fatal("expected LoadOrCreate(create) through NTFS junction parent to be rejected")
	}
}

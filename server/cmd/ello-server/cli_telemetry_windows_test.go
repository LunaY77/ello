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
// pointing to targetDir via Win32 FSCTL_SET_REPARSE_POINT (never cmd.exe mklink).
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

func TestTelemetryExportRejectsWindowsNTFSJunctionInputsAndOutputs(t *testing.T) {
	realDataDir, realDBPath := seedTelemetryFixture(t)
	base := t.TempDir()

	juncDataDir := filepath.Join(base, "junc_data")
	createTestNTFSJunction(t, juncDataDir, realDataDir)

	// 1. --data-dir pointing to an NTFS junction must be rejected before reading SQLite or run_scores.jsonl.
	if _, err := execServerCLI("--data-dir", juncDataDir, "telemetry", "export"); err == nil {
		t.Fatal("expected telemetry export --data-dir <junction> to be rejected")
	}

	// 2. --db inside an NTFS junction ancestor directory must be rejected.
	if _, err := execServerCLI("--db", filepath.Join(juncDataDir, "ello.db"), "telemetry", "export"); err == nil {
		t.Fatal("expected telemetry export --db <junction>/ello.db to be rejected")
	}

	// 3. --data-dir with an observability/ subdirectory NTFS junction must be rejected.
	hostDir := filepath.Join(base, "host_data")
	if err := os.MkdirAll(hostDir, 0o700); err != nil {
		t.Fatalf("mkdir hostDir: %v", err)
	}
	createTestNTFSJunction(t, filepath.Join(hostDir, "observability"), filepath.Join(realDataDir, "observability"))
	if _, err := execServerCLI("--data-dir", hostDir, "--db", realDBPath, "telemetry", "export"); err == nil {
		t.Fatal("expected telemetry export with junction observability/ subdir to be rejected")
	}

	// 4. --output targeting a path inside an NTFS junction must be rejected.
	outViaJunc := filepath.Join(juncDataDir, "leaked.json")
	if _, err := execServerCLI("--db", realDBPath, "--data-dir", realDataDir, "telemetry", "export", "--output", outViaJunc); err == nil {
		t.Fatal("expected telemetry export --output through NTFS junction to be rejected")
	}
	if _, err := os.Stat(filepath.Join(realDataDir, "leaked.json")); !os.IsNotExist(err) {
		t.Fatalf("telemetry output leaked through NTFS junction (stat err=%v)", err)
	}
}

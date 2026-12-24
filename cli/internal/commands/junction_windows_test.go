//go:build windows

package commands

import (
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"unicode/utf16"
	"unsafe"
)

func createCLITestNTFSJunction(t *testing.T, linkDir, targetDir string) {
	t.Helper()
	absTarget, err := filepath.Abs(targetDir)
	if err != nil {
		t.Fatalf("abs target: %v", err)
	}
	if err := os.Mkdir(linkDir, 0o700); err != nil {
		t.Fatalf("mkdir junction mount point: %v", err)
	}
	t.Cleanup(func() {
		// Remove only the junction mount point itself, never target contents.
		_ = os.Remove(linkDir)
	})

	subUTF16 := utf16.Encode([]rune(`\??\` + absTarget))
	printUTF16 := utf16.Encode([]rune(absTarget))
	subBytesLen := len(subUTF16) * 2
	printBytesLen := len(printUTF16) * 2

	reparseDataLen := 8 + subBytesLen + 2 + printBytesLen + 2
	buf := make([]byte, 8+reparseDataLen)
	const ioReparseTagMountPoint uint32 = 0xA0000003
	const fsctlSetReparsePoint uint32 = 0x000900A4
	binary.LittleEndian.PutUint32(buf[0:4], ioReparseTagMountPoint)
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
	off += 2
	for _, u := range printUTF16 {
		binary.LittleEndian.PutUint16(buf[off:off+2], u)
		off += 2
	}

	linkPtr, err := syscall.UTF16PtrFromString(linkDir)
	if err != nil {
		t.Fatalf("UTF16PtrFromString: %v", err)
	}
	const fileFlagBackupSemantics uint32 = 0x02000000
	const fileFlagOpenReparsePoint uint32 = 0x00200000
	handle, err := syscall.CreateFile(
		linkPtr,
		syscall.GENERIC_WRITE,
		0,
		nil,
		syscall.OPEN_EXISTING,
		fileFlagBackupSemantics|fileFlagOpenReparsePoint,
		0,
	)
	if err != nil {
		t.Fatalf("CreateFile(%s): %v", linkDir, err)
	}
	defer func() { _ = syscall.CloseHandle(handle) }()

	var bytesReturned uint32
	k32 := syscall.NewLazyDLL("kernel32.dll")
	devIOCtl := k32.NewProc("DeviceIoControl")
	r1, _, callErr := devIOCtl.Call(
		uintptr(handle),
		uintptr(fsctlSetReparsePoint),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
		0,
		0,
		uintptr(unsafe.Pointer(&bytesReturned)),
		0,
	)
	if r1 == 0 {
		t.Fatalf("DeviceIoControl(FSCTL_SET_REPARSE_POINT): %v", callErr)
	}
}

func TestWindowsNTFSJunctionRejectedByDoctorConfigCheckTokenAndSubmit(t *testing.T) {
	mb := newMockBackend(t)
	tmp := setupBridgeEnv(t, mb.server.URL)

	outside := filepath.Join(tmp, "outside_secret_dir")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatalf("mkdir outside: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outside, "api.token"), []byte("secret-outside-token\n"), 0o600); err != nil {
		t.Fatalf("write outside api.token: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outside, "handoff.json"), []byte(`{"summary":"escape"}`), 0o600); err != nil {
		t.Fatalf("write outside handoff.json: %v", err)
	}

	activeJunc := filepath.Join(tmp, "active_junc")
	createCLITestNTFSJunction(t, activeJunc, outside)

	danglingTarget := filepath.Join(tmp, "dangling_target")
	if err := os.MkdirAll(danglingTarget, 0o700); err != nil {
		t.Fatalf("mkdir danglingTarget: %v", err)
	}
	danglingJunc := filepath.Join(tmp, "dangling_junc")
	createCLITestNTFSJunction(t, danglingJunc, danglingTarget)
	if err := os.Remove(danglingTarget); err != nil {
		t.Fatalf("remove danglingTarget: %v", err)
	}

	// 1. doctor --data-dir <activeJunc> and <danglingJunc> must both fail data_dir AND token checks.
	for _, tc := range []struct {
		name string
		dir  string
	}{
		{"active junction", activeJunc},
		{"dangling junction", danglingJunc},
	} {
		out, _, err := runCLI([]string{"doctor", "--data-dir", tc.dir}, nil)
		if err == nil {
			t.Fatalf("expected doctor --data-dir %s (%s) to exit non-zero, out=%s", tc.name, tc.dir, out)
		}
		var doc struct {
			OK     bool              `json:"ok"`
			Checks []diagnosticCheck `json:"checks"`
		}
		if uErr := json.Unmarshal([]byte(out), &doc); uErr != nil {
			t.Fatalf("unmarshal doctor output (%s): %v (out=%q)", tc.name, uErr, out)
		}
		if doc.OK {
			t.Fatalf("expected doctor ok=false for %s", tc.name)
		}
		seen := map[string]bool{}
		for _, c := range doc.Checks {
			if c.Name == "data_dir" || c.Name == "token" {
				seen[c.Name] = true
				if c.OK {
					t.Fatalf("expected doctor check %q to be false for %s, got detail=%q", c.Name, tc.name, c.Detail)
				}
			}
		}
		if !seen["data_dir"] || !seen["token"] {
			t.Fatalf("missing expected doctor checks for %s: %+v", tc.name, doc.Checks)
		}
	}

	// 2. config check --data-dir <activeJunc> and <danglingJunc> must fail with INVALID_CONFIG.
	for _, junc := range []string{activeJunc, danglingJunc} {
		if _, errOut, err := runCLI([]string{"config", "check", "--data-dir", junc}, nil); err == nil || !strings.Contains(errOut, "INVALID_CONFIG") {
			t.Fatalf("expected config check --data-dir %q to fail with INVALID_CONFIG, got err=%v stderr=%q", junc, err, errOut)
		}
	}

	// 3. token and file-reading CLI flags through active junction must be blocked.
	if _, _, err := runCLI([]string{"token", "--data-dir", activeJunc}, nil); err == nil {
		t.Fatal("expected token --data-dir <activeJunc> to fail")
	}
	if _, errOut, err := runCLI([]string{"items", "artifacts", "register", "witem_1", "--path", "reports/escape.md", "--file", filepath.Join(activeJunc, "handoff.json")}, nil); err == nil || !strings.Contains(errOut, "VALIDATION_ERROR") {
		t.Fatalf("expected items artifacts register --file through junction to fail with VALIDATION_ERROR, got err=%v stderr=%q", err, errOut)
	}
	if _, errOut, err := runCLI([]string{"items", "comment", "witem_1", "--body-file", filepath.Join(activeJunc, "handoff.json")}, nil); err == nil || !strings.Contains(errOut, "VALIDATION_ERROR") {
		t.Fatalf("expected items comment --body-file through junction to fail with VALIDATION_ERROR, got err=%v stderr=%q", err, errOut)
	}
}

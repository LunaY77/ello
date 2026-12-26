//go:build windows

package commands

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"unicode/utf16"
	"unsafe"

	"github.com/LunaY77/ello/cli/internal/commands/system"
	"github.com/LunaY77/ello/cli/internal/output"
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

func TestWindowsNTFSJunctionRejectedByDoctorTokenAndFileReads(t *testing.T) {
	mb := newMockBackend(t)
	tmp := setupHostEnv(t, mb.server.URL)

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

	// 1. Host-mode `doctor --data-dir` on active and dangling NTFS junctions must
	//    fail both `data_dir` and `credentials` checks and never leak outside token.
	for _, tc := range []struct {
		name string
		dir  string
	}{
		{"active junction", activeJunc},
		{"dangling junction", danglingJunc},
	} {
		out, errOut, err := runCLI([]string{"doctor", "--data-dir", tc.dir}, nil)
		if err == nil {
			t.Fatalf("expected doctor --data-dir %s (%s) to exit non-zero, out=%s", tc.name, tc.dir, out)
		}
		if strings.Contains(out, "secret-outside-token") || strings.Contains(errOut, "secret-outside-token") {
			t.Fatalf("doctor leaked secret-outside-token through %s: stdout=%q stderr=%q", tc.name, out, errOut)
		}
		var doc system.DoctorReport
		if uErr := json.Unmarshal([]byte(out), &doc); uErr != nil {
			t.Fatalf("unmarshal doctor output (%s): %v (out=%q)", tc.name, uErr, out)
		}
		if doc.OK || doc.Mode != "host" || doc.Credentials.Present {
			t.Fatalf("expected doctor ok=false mode=host credentials.present=false for %s, got %+v", tc.name, doc)
		}
		seen := map[string]bool{}
		for _, c := range doc.Checks {
			if c.Name == "data_dir" || c.Name == "credentials" {
				seen[c.Name] = true
				if c.OK {
					t.Fatalf("expected doctor check %q to be false for %s, got detail=%q", c.Name, tc.name, c.Detail)
				}
			}
		}
		if !seen["data_dir"] || !seen["credentials"] {
			t.Fatalf("missing expected doctor checks for %s: %+v", tc.name, doc.Checks)
		}
	}

	// 2. Host-mode `token --data-dir` through active or dangling NTFS junction must
	//    be rejected with exit code 3 (TOKEN_UNAVAILABLE) and never leak outside token.
	for _, junc := range []string{activeJunc, danglingJunc} {
		tokOut, tokErr, err := runCLI([]string{"token", "--data-dir", junc}, nil)
		var exitErr *ExitError
		if !errors.As(err, &exitErr) || exitErr.Code != output.ExitAuth {
			t.Fatalf("expected token --data-dir %q to exit 3, got err=%v stdout=%q stderr=%q", junc, err, tokOut, tokErr)
		}
		if strings.Contains(tokOut, "secret-outside-token") || strings.Contains(tokErr, "secret-outside-token") {
			t.Fatalf("token leaked secret-outside-token through junction %q", junc)
		}
		if prob := decodeProblemDetail(t, tokErr); prob.Code != output.CodeAuthUnauthenticated || prob.Details["reason"] != "token_unavailable" {
			t.Fatalf("expected auth.unauthenticated (token_unavailable) for junction %q, got %+v", junc, prob)
		}
	}

	// 3. File-reading CLI flags traversing active NTFS junction must fail with exit 2 (VALIDATION_ERROR).
	for _, argv := range [][]string{
		{"items", "artifacts", "register", "witem_1", "--path", "reports/escape.md", "--file", filepath.Join(activeJunc, "handoff.json")},
		{"items", "comment", "witem_1", "--body-file", filepath.Join(activeJunc, "handoff.json")},
	} {
		_, errOut, err := runCLI(argv, nil)
		var exitErr *ExitError
		if !errors.As(err, &exitErr) || exitErr.Code != output.ExitValidation {
			t.Fatalf("%v: expected exit 2 VALIDATION_ERROR through junction, got err=%v stderr=%q", argv, err, errOut)
		}
		if prob := decodeProblemDetail(t, errOut); prob.Code != output.CodeValidationError {
			t.Fatalf("%v: expected common.validation_error, got %+v", argv, prob)
		}
	}
}

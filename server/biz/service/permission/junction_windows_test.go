//go:build windows

package permission

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/LunaY77/ello/server/biz/service/permission/shell"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func createPermJunctionForTest(t *testing.T, linkPath, targetDir string) {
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
	defer func() { _ = windows.CloseHandle(h) }()

	substUTF16 := windows.StringToUTF16(`\??\` + absTarget)
	printUTF16 := windows.StringToUTF16(absTarget)
	substBytes := uint16((len(substUTF16) - 1) * 2)
	printBytes := uint16((len(printUTF16) - 1) * 2)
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
	putU16(10, substBytes)
	putU16(12, uint16(len(substUTF16)*2))
	putU16(14, printBytes)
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
	if err := windows.DeviceIoControl(h, fsctlSetReparsePoint, &buf[0], uint32(len(buf)), nil, 0, &bytesReturned, nil); err != nil {
		t.Fatalf("DeviceIoControl(FSCTL_SET_REPARSE_POINT): %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(linkPath) })
}

func TestInspectPathBlocksWindowsNTFSJunctionEscapeAndDotDotBypass(t *testing.T) {
	worktree, _, policy := setupTestWorkspace(t)
	outsideParent := t.TempDir()
	outsideChild := filepath.Join(outsideParent, "nested")
	mustMkdir(t, outsideChild)
	mustWriteFile(t, filepath.Join(outsideChild, "secret.txt"), "secret")
	mustWriteFile(t, filepath.Join(outsideParent, "sibling.txt"), "sibling-secret")

	junctionPath := filepath.Join(worktree, "junc")
	createPermJunctionForTest(t, junctionPath, outsideChild)

	// Direct read through junction -> L3 symlink escape.
	res1 := InspectPath(`junc\secret.txt`, policy, false)
	if res1.RiskLevel != shell.RiskL3 || !res1.IsSymlinkEscape || res1.ReasonCode != "l3_symlink_escape" {
		t.Fatalf("expected L3 symlink escape through junction, got %+v", res1)
	}

	// Junction followed by '..' must NOT lexically collapse back into worktree!
	res2 := InspectPath(`junc\..\sibling.txt`, policy, false)
	if res2.RiskLevel != shell.RiskL3 || !res2.IsSymlinkEscape || res2.ReasonCode != "l3_symlink_escape" {
		t.Fatalf("expected L3 symlink escape for junction\\..\\sibling.txt, got %+v", res2)
	}
}

func TestInspectPathBlocksDanglingWindowsNTFSJunctionFailClosed(t *testing.T) {
	worktree, _, policy := setupTestWorkspace(t)
	policy.AllowFullAccess = true
	outsideTarget := filepath.Join(t.TempDir(), "deleted_outside")
	mustMkdir(t, outsideTarget)

	danglingPath := filepath.Join(worktree, "dangling_junc")
	createPermJunctionForTest(t, danglingPath, outsideTarget)

	// Delete the outside target directory so dangling_junc becomes a dangling NTFS Junction.
	if err := os.RemoveAll(outsideTarget); err != nil {
		t.Fatalf("remove outside target: %v", err)
	}

	for _, isWrite := range []bool{false, true} {
		res := InspectPath(`dangling_junc\secret.txt`, policy, isWrite)
		if res.RiskLevel != shell.RiskL3 || res.WithinAllowedRoots || !res.IsSymlinkEscape || res.ReasonCode != "l3_symlink_escape" {
			t.Fatalf("isWrite=%v: expected L3 l3_symlink_escape for dangling junction, got %+v", isWrite, res)
		}
	}

	// Under controlled modes (e.g. ModeAcceptEdits), writing through a dangling junction must hard-block with HTTP 403.
	engine := NewEngine(nil, nil)
	decision, err := engine.Enforce(context.Background(), policy, ModeAcceptEdits, "write_file",
		NewPathInput(`dangling_junc\secret.txt`), nil, ModeAcceptEdits)
	if !errors.Is(err, errno.PolicyBlocked) || errno.FromError(err).HTTPStatus() != http.StatusForbidden {
		t.Fatalf("expected errno.PolicyBlocked (403), got err=%v decision=%+v", err, decision)
	}
	// Under true full_access, execution auto-allows without secondary L3 junction blocks.
	fullDec, fullErr := engine.Enforce(context.Background(), policy, ModeFullAccess, "write_file",
		NewPathInput(`dangling_junc\secret.txt`), nil, ModeFullAccess)
	if fullErr != nil || fullDec.Action != ActionAllow {
		t.Fatalf("expected full_access auto-allow, got err=%v decision=%+v", fullErr, fullDec)
	}
}

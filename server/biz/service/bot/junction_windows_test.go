//go:build windows

package bot

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func createJunctionForTest(t *testing.T, linkPath, targetDir string) {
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

func TestMemoryAndAttachmentBlockWindowsNTFSJunction(t *testing.T) {
	ctx := context.Background()
	db := openTestDBPair(t)
	home := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "leak.md"), []byte("---\nname: leak\ndescription: x\ntype: user\n---\n\nsecret\n"), 0o600); err != nil {
		t.Fatalf("write outside file: %v", err)
	}

	memSvc := newTestMemoryService(t, db, home)
	botSvc, err := NewService(db, home, memSvc, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	b, err := botSvc.Create(ctx, CreateBotInput{Name: "JunctionBot"})
	if err != nil {
		t.Fatalf("Create bot: %v", err)
	}

	// Replace memory/ directory with a real NTFS Directory Junction pointing outside home.
	memDir := filepath.Join(home, "bots", b.ID, "memory")
	if err := os.RemoveAll(memDir); err != nil {
		t.Fatalf("remove memory dir: %v", err)
	}
	createJunctionForTest(t, memDir, outside)

	_, err = memSvc.GetBotTopic(ctx, b.ID, "leak")
	if !errors.Is(err, errno.WorkspaceInvalidPath) || errno.FromError(err).HTTPStatus() != http.StatusBadRequest {
		t.Fatalf("expected SymlinkNotAllowed (400) for NTFS junction in memory/, got %v", err)
	}

	// Attachment Range reader must also reject NTFS Junction directories.
	attRoot := t.TempDir()
	junctionSub := filepath.Join(attRoot, "mounted")
	createJunctionForTest(t, junctionSub, outside)
	attStore, err := workitem.NewAttachmentStore(attRoot)
	if err != nil {
		t.Fatalf("NewAttachmentStore: %v", err)
	}
	if _, err := attStore.OpenRange(ctx, "mounted/leak.md", "bytes=0-3"); !errors.Is(err, errno.WorkspaceInvalidPath) {
		t.Fatalf("expected SymlinkNotAllowed for NTFS junction in attachments, got %v", err)
	}
}

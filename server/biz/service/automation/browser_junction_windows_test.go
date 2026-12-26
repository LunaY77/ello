//go:build windows

package automation_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/LunaY77/ello/server/biz/service/automation/browser"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

func createTestNTFSJunction(t *testing.T, linkPath, targetDir string) {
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
		t.Fatalf("CreateFile junction: %v", err)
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
	putU16(8, 0)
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

	var returned uint32
	if err := windows.DeviceIoControl(
		h, fsctlSetReparsePoint, &buf[0], uint32(len(buf)), nil, 0, &returned, nil,
	); err != nil {
		t.Fatalf("DeviceIoControl FSCTL_SET_REPARSE_POINT: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(linkPath) })
}

func TestValidateNavigationURLRejectsNTFSJunction(t *testing.T) {
	tmp := t.TempDir()
	wsRoot := filepath.Join(tmp, "workspace")
	outside := filepath.Join(tmp, "outside")
	if err := os.MkdirAll(wsRoot, 0o755); err != nil {
		t.Fatalf("mkdir wsRoot: %v", err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatalf("mkdir outside: %v", err)
	}
	secretFile := filepath.Join(outside, "secret.html")
	if err := os.WriteFile(secretFile, []byte("secret"), 0o644); err != nil {
		t.Fatalf("write secret: %v", err)
	}

	junctionPath := filepath.Join(wsRoot, "escape_junction")
	createTestNTFSJunction(t, junctionPath, outside)

	escapedFile := filepath.Join(junctionPath, "secret.html")
	escapedURI := "file:///" + strings.TrimPrefix(filepath.ToSlash(escapedFile), "/")

	err := browser.ValidateNavigationURL(escapedURI, []string{wsRoot}, false)
	if !errors.Is(err, errno.WorkspaceInvalidPath) {
		t.Fatalf("expected SymlinkNotAllowed for NTFS junction file:// URI %s, got %v", escapedURI, err)
	}
	_ = unsafe.Sizeof(0)
}

func TestHeadlessBrowserPoolRejectsProfileJunction(t *testing.T) {
	ctx := context.Background()
	outside := t.TempDir()
	invoked := 0
	runner := &fakeCommandRunner{
		handler: func(_ context.Context, _ []string, _ []byte) (browser.SubprocessResult, error) {
			invoked++
			return browser.SubprocessResult{ExitCode: 0, Stdout: `{"ok":true}`}, nil
		},
	}
	driver := browser.NewHeadlessDriver("agent-browser", runner, eventbus.NewSecretRedactor())
	sel := "#ok"

	// Case 1: target profile directory itself is an NTFS junction.
	home1 := t.TempDir()
	profilesRoot1 := filepath.Join(home1, "browser", "profiles")
	if err := os.MkdirAll(profilesRoot1, 0o755); err != nil {
		t.Fatalf("mkdir profilesRoot1: %v", err)
	}
	createTestNTFSJunction(t, filepath.Join(profilesRoot1, "bprof_junc"), outside)
	pool1 := browser.NewHeadlessBrowserPool(home1, driver, browser.HeadlessBrowserPoolConfig{}, nil)
	if _, err := pool1.ExecuteAction(ctx, "bprof_junc", browser.ActionRequest{Action: browser.ActionClick, Selector: &sel}, "", false); !errors.Is(err, errno.WorkspaceInvalidPath) {
		t.Fatalf("expected SymlinkNotAllowed for profileDir junction, got %v", err)
	}

	// Case 2: profilesRoot itself is an NTFS junction.
	home2 := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home2, "browser"), 0o755); err != nil {
		t.Fatalf("mkdir browser dir: %v", err)
	}
	createTestNTFSJunction(t, filepath.Join(home2, "browser", "profiles"), outside)
	pool2 := browser.NewHeadlessBrowserPool(home2, driver, browser.HeadlessBrowserPoolConfig{}, nil)
	if _, err := pool2.ExecuteAction(ctx, "bprof_under_root_junc", browser.ActionRequest{Action: browser.ActionClick, Selector: &sel}, "", false); !errors.Is(err, errno.WorkspaceInvalidPath) {
		t.Fatalf("expected SymlinkNotAllowed for profilesRoot junction, got %v", err)
	}
	if invoked != 0 {
		t.Fatalf("driver must never run when profile path contains junction, invoked=%d", invoked)
	}

	// Case 3: cached lease replaced by a junction between calls is rejected before execution.
	home3 := t.TempDir()
	pool3 := browser.NewHeadlessBrowserPool(home3, driver, browser.HeadlessBrowserPoolConfig{}, nil)
	if _, err := pool3.ExecuteAction(ctx, "bprof_cached", browser.ActionRequest{Action: browser.ActionClick, Selector: &sel}, "", false); err != nil {
		t.Fatalf("initial valid execution failed: %v", err)
	}
	profDir3 := filepath.Join(home3, "browser", "profiles", "bprof_cached")
	if err := os.RemoveAll(profDir3); err != nil {
		t.Fatalf("remove profDir3: %v", err)
	}
	createTestNTFSJunction(t, profDir3, outside)
	if _, err := pool3.ExecuteAction(ctx, "bprof_cached", browser.ActionRequest{Action: browser.ActionClick, Selector: &sel}, "", false); !errors.Is(err, errno.WorkspaceInvalidPath) {
		t.Fatalf("expected SymlinkNotAllowed after cached profile replaced by junction, got %v", err)
	}
	if invoked != 1 {
		t.Fatalf("expected exactly 1 valid invocation before junction swap, got %d", invoked)
	}
}

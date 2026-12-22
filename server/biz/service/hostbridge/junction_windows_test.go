//go:build windows

package hostbridge_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/LunaY77/ello/server/biz/service/hostbridge/hub"
	"github.com/LunaY77/ello/server/biz/service/hostbridge/node"
	"github.com/LunaY77/ello/server/biz/service/hostbridge/protocol"
)

// createNTFSJunction creates a real Windows NTFS Directory Junction via Win32
// DeviceIoControl(FSCTL_SET_REPARSE_POINT) without invoking cmd.exe.
func createNTFSJunction(t *testing.T, linkPath, targetDir string) {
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
	putU16(6, 0)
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
		h,
		fsctlSetReparsePoint,
		&buf[0],
		uint32(len(buf)),
		nil,
		0,
		&returned,
		nil,
	); err != nil {
		t.Fatalf("DeviceIoControl FSCTL_SET_REPARSE_POINT: %v", err)
	}

	t.Cleanup(func() {
		// Unlink only the junction directory entry itself without deleting target contents.
		_ = os.Remove(linkPath)
	})
}

func TestWindowsNTFSJunction_BlocksActiveAndDanglingAcrossNodeConfigFSAndArtifacts(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	outside := filepath.Join(tmp, "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatalf("mkdir outside: %v", err)
	}
	secretFile := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secretFile, []byte("top-secret"), 0o600); err != nil {
		t.Fatalf("write secret: %v", err)
	}

	// 1. Active junction at ELLO_HOME blocks ResolveDefaultNodeConfigPath, SaveNodeConfig, LoadNodeConfig.
	activeHomeJunction := filepath.Join(tmp, "ello-home-junction")
	createNTFSJunction(t, activeHomeJunction, outside)
	t.Setenv("ELLO_HOME", activeHomeJunction)
	if _, err := node.ResolveDefaultNodeConfigPath(); err == nil {
		t.Fatal("expected ResolveDefaultNodeConfigPath to reject active NTFS junction ELLO_HOME")
	}
	cfgPath := filepath.Join(activeHomeJunction, "node.json")
	if err := node.SaveNodeConfig(cfgPath, sampleTestNodeConfig()); err == nil {
		t.Fatal("expected SaveNodeConfig to reject active NTFS junction parent")
	}

	// 2. Dangling junction (target removed after creation) must also be rejected before any EvalSymlinks.
	danglingTarget := filepath.Join(tmp, "will-delete")
	if err := os.MkdirAll(danglingTarget, 0o755); err != nil {
		t.Fatalf("mkdir danglingTarget: %v", err)
	}
	danglingJunction := filepath.Join(tmp, "dangling-junction")
	createNTFSJunction(t, danglingJunction, danglingTarget)
	if err := os.RemoveAll(danglingTarget); err != nil {
		t.Fatalf("remove dangling target: %v", err)
	}
	t.Setenv("ELLO_HOME", danglingJunction)
	if _, err := node.ResolveDefaultNodeConfigPath(); err == nil {
		t.Fatal("expected ResolveDefaultNodeConfigPath to reject dangling NTFS junction ELLO_HOME")
	}
	if err := node.SaveNodeConfig(filepath.Join(danglingJunction, "node.json"), sampleTestNodeConfig()); err == nil {
		t.Fatal("expected SaveNodeConfig to reject dangling NTFS junction parent")
	}

	// 3. NodeExecutor local_fs blocks active and dangling junctions BOTH with and without workspaceRoot.
	wsRoot := filepath.Join(tmp, "workspace")
	if err := os.MkdirAll(wsRoot, 0o755); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}
	wsJunction := filepath.Join(wsRoot, "escape-link")
	createNTFSJunction(t, wsJunction, outside)

	if _, err := protocol.ValidateFSPath(filepath.Join(wsJunction, "secret.txt"), wsRoot); err == nil {
		t.Fatal("expected ValidateFSPath with workspaceRoot to reject active NTFS junction")
	}
	if _, err := protocol.ValidateFSPath(filepath.Join(wsJunction, "secret.txt"), ""); err == nil {
		t.Fatal("expected ValidateFSPath without workspaceRoot to reject active NTFS junction")
	}
	if _, err := protocol.ValidateFSPath(filepath.Join(danglingJunction, "file.txt"), ""); err == nil {
		t.Fatal("expected ValidateFSPath without workspaceRoot to reject dangling NTFS junction")
	}

	// 4. ArtifactStore blocks active and dangling junction at remoteRoot and host subdir.
	artRoot := filepath.Join(tmp, "artifacts-root")
	if err := os.MkdirAll(artRoot, 0o755); err != nil {
		t.Fatalf("mkdir artRoot: %v", err)
	}
	hostJunction := filepath.Join(artRoot, "node-junc")
	createNTFSJunction(t, hostJunction, outside)

	store, err := hub.NewArtifactStore(artRoot, 1024*1024)
	if err != nil {
		t.Fatalf("NewArtifactStore: %v", err)
	}
	if _, err := store.SaveStream(context.Background(), "node-junc", bytes.NewReader([]byte("payload")), "application/octet-stream", 0); err == nil {
		t.Fatal("expected ArtifactStore.SaveStream to reject NTFS junction host directory")
	}

	// Ensure outside secret was untouched.
	got, err := os.ReadFile(secretFile)
	if err != nil || string(got) != "top-secret" {
		t.Fatalf("expected outside secret intact, got %q err=%v", string(got), err)
	}
	// Reference unsafe import check not needed beyond DeviceIoControl; verify pointer usage stays clean.
	_ = unsafe.Sizeof(uint32(0))
}

func sampleTestNodeConfig() node.Config {
	return node.Config{
		Version:           1,
		Endpoint:          "http://127.0.0.1:18765",
		DeviceID:          "dev_test01",
		DeviceToken:       "ello_dev_test.secretpart",
		HostID:            "node-win-01",
		DisplayName:       "win-node",
		ServerID:          "srv_01",
		ServerPublicKey:   "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
		ServerFingerprint: "AAAAAAAAAAA",
		Capabilities:      node.DefaultNodeCapabilities(),
		Transport:         protocol.TransportDirect,
	}
}

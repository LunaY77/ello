//go:build !windows

package hostbridge_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/LunaY77/ello/server/biz/service/hostbridge/hub"
	"github.com/LunaY77/ello/server/biz/service/hostbridge/protocol"
)

func TestUnixSymlink_BlocksActiveAndDanglingAcrossFSAndArtifacts(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	outside := filepath.Join(tmp, "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatalf("mkdir outside: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o600); err != nil {
		t.Fatalf("write secret: %v", err)
	}

	activeLink := filepath.Join(tmp, "ello-home-link")
	if err := os.Symlink(outside, activeLink); err != nil {
		t.Fatalf("symlink active: %v", err)
	}

	danglingLink := filepath.Join(tmp, "dangling-link")
	if err := os.Symlink(filepath.Join(tmp, "missing-target"), danglingLink); err != nil {
		t.Fatalf("symlink dangling: %v", err)
	}

	if _, err := protocol.ValidateFSPath(filepath.Join(activeLink, "secret.txt"), ""); err == nil {
		t.Fatal("expected ValidateFSPath without workspaceRoot to reject symlink")
	}
	if _, err := protocol.ValidateFSPath(filepath.Join(danglingLink, "file.txt"), ""); err == nil {
		t.Fatal("expected ValidateFSPath without workspaceRoot to reject dangling symlink")
	}

	artRoot := filepath.Join(tmp, "artifacts-root")
	if err := os.MkdirAll(artRoot, 0o755); err != nil {
		t.Fatalf("mkdir artRoot: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(artRoot, "node-link")); err != nil {
		t.Fatalf("symlink artifact host dir: %v", err)
	}
	store, err := hub.NewArtifactStore(artRoot, 1024*1024)
	if err != nil {
		t.Fatalf("NewArtifactStore: %v", err)
	}
	if _, err := store.SaveStream(context.Background(), "node-link", bytes.NewReader([]byte("data")), "application/octet-stream", 0); err == nil {
		t.Fatal("expected ArtifactStore.SaveStream to reject symlink host dir")
	}
}

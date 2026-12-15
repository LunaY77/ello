//go:build !windows

package auth_test

import (
	"os"
	"path/filepath"
	"testing"

	authsvc "github.com/LunaY77/ello/server/biz/service/auth"
)

// TestServerIdentityRejectsSymlinkParentOnReadAndCreate verifies that
// ServerIdentityStore.LoadOrCreate blocks both readExisting (pre-existing file)
// and first-boot creation when the parent directory or an ancestor is a symlink.
func TestServerIdentityRejectsSymlinkParentOnReadAndCreate(t *testing.T) {
	baseDir := t.TempDir()
	realDir := filepath.Join(baseDir, "real_data")
	if err := os.MkdirAll(filepath.Join(realDir, "nested"), 0o700); err != nil {
		t.Fatalf("mkdir real_data: %v", err)
	}

	directRealPath := filepath.Join(realDir, "server_identity.json")
	if _, err := authsvc.NewServerIdentityStore(directRealPath, "RealBrain", nil).LoadOrCreate(); err != nil {
		t.Fatalf("seed real identity: %v", err)
	}
	nestedRealPath := filepath.Join(realDir, "nested", "server_identity.json")
	if _, err := authsvc.NewServerIdentityStore(nestedRealPath, "NestedBrain", nil).LoadOrCreate(); err != nil {
		t.Fatalf("seed nested identity: %v", err)
	}

	symlinkDir := filepath.Join(baseDir, "symlink_parent")
	if err := os.Symlink(realDir, symlinkDir); err != nil {
		t.Fatalf("symlink parent: %v", err)
	}

	if _, err := authsvc.NewServerIdentityStore(filepath.Join(symlinkDir, "server_identity.json"), "", nil).LoadOrCreate(); err == nil {
		t.Fatal("expected LoadOrCreate(readExisting) through symlink parent to be rejected")
	}
	if _, err := authsvc.NewServerIdentityStore(filepath.Join(symlinkDir, "nested", "server_identity.json"), "", nil).LoadOrCreate(); err == nil {
		t.Fatal("expected LoadOrCreate(readExisting) through ancestor symlink to be rejected")
	}
	if _, err := authsvc.NewServerIdentityStore(filepath.Join(symlinkDir, "brand_new.json"), "", nil).LoadOrCreate(); err == nil {
		t.Fatal("expected LoadOrCreate(create) through symlink parent to be rejected")
	}
}

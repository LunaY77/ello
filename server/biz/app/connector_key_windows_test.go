//go:build windows

package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

// TestConnectorMasterKeyRejectsNTFSJunctionAndAppliesProtectedDACL verifies on
// Windows that:
//   - Direct and ancestor NTFS Directory Junctions are rejected fail-closed on
//     both key creation/read and full app.New startup.
//   - Persisted connector.key receives a protected DACL (SE_DACL_PROTECTED).
func TestConnectorMasterKeyRejectsNTFSJunctionAndAppliesProtectedDACL(t *testing.T) {
	baseDir := t.TempDir()
	outsideDir := filepath.Join(baseDir, "outside_vault")
	if err := os.MkdirAll(filepath.Join(outsideDir, "nested"), 0o700); err != nil {
		t.Fatalf("mkdir outside_vault: %v", err)
	}

	junctionDir := filepath.Join(baseDir, "junction_data")
	createTestNTFSJunction(t, junctionDir, outsideDir)

	// 1. Creating connector.key through a parent NTFS junction must fail closed.
	if _, err := EnsureConnectorMasterKey(filepath.Join(junctionDir, "connector.key")); err == nil {
		t.Fatal("expected EnsureConnectorMasterKey(create) through NTFS junction to be rejected")
	}
	if _, err := os.Stat(filepath.Join(outsideDir, "connector.key")); !os.IsNotExist(err) {
		t.Fatalf("connector.key leaked into outside_vault through junction (stat err=%v)", err)
	}

	// 2. Direct junction at connector.key path itself must fail closed.
	directJunction := filepath.Join(baseDir, "connector.key")
	createTestNTFSJunction(t, directJunction, outsideDir)
	if _, err := EnsureConnectorMasterKey(directJunction); err == nil {
		t.Fatal("expected EnsureConnectorMasterKey with direct NTFS junction to be rejected")
	}

	// 3. Full app.New startup with junction connector.key path must fail closed.
	safeDataDir := filepath.Join(baseDir, "safe_app_data")
	if err := os.MkdirAll(safeDataDir, 0o700); err != nil {
		t.Fatalf("mkdir safe_app_data: %v", err)
	}
	cfg := DefaultConfig()
	cfg.Server.Addr = "127.0.0.1:0"
	cfg.Database.Path = filepath.Join(safeDataDir, "app.db")
	if _, err := New(context.Background(), Options{
		Config:           cfg,
		DataDir:          safeDataDir,
		ConnectorKeyPath: filepath.Join(junctionDir, "connector.key"),
		InternalAddr:     "127.0.0.1:0",
		RefusePublic:     true,
	}); err == nil {
		t.Fatal("expected app.New to fail closed when connector.key traverses an NTFS junction")
	}

	// 4. Real persisted connector.key succeeds and receives SE_DACL_PROTECTED.
	realKeyPath := filepath.Join(outsideDir, "connector.key")
	key, err := EnsureConnectorMasterKey(realKeyPath)
	if err != nil {
		t.Fatalf("seed real connector.key: %v", err)
	}
	if len(key) != 32 {
		t.Fatalf("expected 32-byte key, got %d", len(key))
	}

	// Reading existing key through direct or ancestor junction must fail closed.
	if _, err := EnsureConnectorMasterKey(filepath.Join(junctionDir, "connector.key")); err == nil {
		t.Fatal("expected EnsureConnectorMasterKey(read) through direct NTFS junction to be rejected")
	}
	nestedRealPath := filepath.Join(outsideDir, "nested", "connector.key")
	if _, err := EnsureConnectorMasterKey(nestedRealPath); err != nil {
		t.Fatalf("seed nested connector.key: %v", err)
	}
	if _, err := EnsureConnectorMasterKey(filepath.Join(junctionDir, "nested", "connector.key")); err == nil {
		t.Fatal("expected EnsureConnectorMasterKey(read) through ancestor NTFS junction to be rejected")
	}

	sd, err := windows.GetNamedSecurityInfo(
		realKeyPath,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION,
	)
	if err != nil {
		t.Fatalf("GetNamedSecurityInfo(%s): %v", realKeyPath, err)
	}
	ctrl, _, err := sd.Control()
	if err != nil {
		t.Fatalf("sd.Control(): %v", err)
	}
	if ctrl&windows.SE_DACL_PROTECTED == 0 {
		t.Fatalf("expected SE_DACL_PROTECTED on %s, got control=0x%x", realKeyPath, ctrl)
	}
}

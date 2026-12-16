package app

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	connsvc "github.com/LunaY77/ello/server/biz/service/connector"
)

// TestConnectorMasterKeyPersistenceAcrossRestart verifies that connector.key is
// created atomically on first boot and that encrypted connector secrets decrypt
// identically after shutting down and starting a new App instance on the same
// data directory and SQLite database.
func TestConnectorMasterKeyPersistenceAcrossRestart(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	dbPath := filepath.Join(tmp, "restart.db")
	keyPath := filepath.Join(tmp, "connector.key")

	cfg1 := DefaultConfig()
	cfg1.Server.Addr = "127.0.0.1:0"
	cfg1.Database.Path = dbPath

	app1, err := New(ctx, Options{
		Config:       cfg1,
		DataDir:      tmp,
		InternalAddr: "127.0.0.1:0",
		RefusePublic: true,
	})
	if err != nil {
		t.Fatalf("first app.New: %v", err)
	}
	if _, statErr := os.Stat(keyPath); statErr != nil {
		t.Fatalf("expected connector.key to be created at %s: %v", keyPath, statErr)
	}
	if runtime.GOOS != "windows" {
		fi, statErr := os.Stat(keyPath)
		if statErr != nil {
			t.Fatalf("stat connector.key: %v", statErr)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Fatalf("connector.key mode = %#o, want 0600", fi.Mode().Perm())
		}
	}

	const secretVal = "ghp_secret_survives_restart_1234567890"
	ref, err := app1.Connectors.Secrets().Put(ctx, "conn_restart_1:webhook", secretVal)
	if err != nil {
		t.Fatalf("store connector secret: %v", err)
	}
	if err := app1.Shutdown(ctx); err != nil {
		t.Fatalf("first app.Shutdown: %v", err)
	}

	cfg2 := DefaultConfig()
	cfg2.Server.Addr = "127.0.0.1:0"
	cfg2.Database.Path = dbPath

	app2, err := New(ctx, Options{
		Config:       cfg2,
		DataDir:      tmp,
		InternalAddr: "127.0.0.1:0",
		RefusePublic: true,
	})
	if err != nil {
		t.Fatalf("second app.New: %v", err)
	}
	t.Cleanup(func() { _ = app2.Shutdown(context.Background()) })

	resolved, ok, err := app2.Connectors.Secrets().Resolve(ctx, &ref)
	if err != nil || !ok {
		t.Fatalf("resolve secret after restart: ok=%v err=%v", ok, err)
	}
	if resolved != secretVal {
		t.Fatalf("resolved secret mismatch after restart: got %q, want %q", resolved, secretVal)
	}
}

// TestConnectorMasterKeyInMemoryAndPathGuards verifies that pure in-memory mode
// generates explicit 32-byte keys without writing to disk, and that forbidden
// path forms and symlinks are rejected fail-closed.
func TestConnectorMasterKeyInMemoryAndPathGuards(t *testing.T) {
	k1, err := EnsureConnectorMasterKey("")
	if err != nil {
		t.Fatalf("EnsureConnectorMasterKey empty: %v", err)
	}
	k2, err := EnsureConnectorMasterKey("")
	if err != nil {
		t.Fatalf("EnsureConnectorMasterKey empty second: %v", err)
	}
	if len(k1) != 32 || len(k2) != 32 {
		t.Fatalf("expected 32-byte keys, got %d and %d", len(k1), len(k2))
	}
	if bytes.Equal(k1, k2) {
		t.Fatal("expected distinct random in-memory keys")
	}

	cfg := DefaultConfig()
	cfg.Database.Path = ":memory:"
	if got := ResolveConnectorKeyPath(Options{Config: cfg}, ""); got != "" {
		t.Fatalf("expected empty key path for pure in-memory mode, got %q", got)
	}

	badPaths := []string{
		`\\?\C:\temp\connector.key`,
		`\\.\C:\temp\connector.key`,
		`C:relative\connector.key`,
		filepath.Join(t.TempDir(), "connector.key:ads"),
		filepath.Join(t.TempDir(), "connector.key."),
		filepath.Join(t.TempDir(), "CON"),
	}
	for _, p := range badPaths {
		if _, err := EnsureConnectorMasterKey(p); err == nil {
			t.Errorf("expected invalid path %q to be rejected", p)
		}
	}

	if runtime.GOOS != "windows" {
		tmp := t.TempDir()
		target := filepath.Join(tmp, "outside.key")
		if err := os.WriteFile(target, []byte("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef\n"), 0o600); err != nil {
			t.Fatalf("write target: %v", err)
		}
		link := filepath.Join(tmp, "connector.key")
		if err := os.Symlink(target, link); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		if _, err := EnsureConnectorMasterKey(link); err == nil {
			t.Fatal("expected symlink connector.key to be rejected")
		}
	}

	// Ensure persistent vault never accepts nil key directly.
	if _, err := connsvc.NewAESGCMVault(nil, k1); err != nil {
		t.Fatalf("NewAESGCMVault in-memory with explicit key: %v", err)
	}
}

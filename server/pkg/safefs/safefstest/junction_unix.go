//go:build !windows

// Package safefstest provides cross-platform filesystem security test helpers,
// including directory link creation with deterministic cleanup.
package safefstest

import (
	"os"
	"path/filepath"
	"testing"
)

// CreateDirLink creates a directory symlink at linkDir pointing to targetDir
// on POSIX systems (or an NTFS Directory Junction on Windows), pre-cleaning
// any existing entry at linkDir and registering cleanup of linkDir via
// t.Cleanup.
func CreateDirLink(t testing.TB, linkDir, targetDir string) {
	t.Helper()

	if err := os.RemoveAll(linkDir); err != nil {
		t.Fatalf("safefstest.CreateDirLink clean existing %q: %v", linkDir, err)
	}
	if err := os.MkdirAll(filepath.Dir(linkDir), 0o755); err != nil {
		t.Fatalf("safefstest.CreateDirLink mkdir parent for %q: %v", linkDir, err)
	}
	if err := os.Symlink(targetDir, linkDir); err != nil {
		t.Fatalf("safefstest.CreateDirLink symlink %q -> %q: %v", linkDir, targetDir, err)
	}
	t.Cleanup(func() {
		_ = os.Remove(linkDir)
	})
}

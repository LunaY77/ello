//go:build !windows

package watcher

import (
	"os"
	"testing"
)

func createDirLinkForTest(t *testing.T, linkPath, targetDir string) {
	t.Helper()
	if err := os.Symlink(targetDir, linkPath); err != nil {
		t.Fatalf("os.Symlink(%q, %q): %v", targetDir, linkPath, err)
	}
	t.Cleanup(func() {
		_ = os.Remove(linkPath)
	})
}

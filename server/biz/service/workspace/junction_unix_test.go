//go:build !windows

package workspace

import (
	"os"
	"testing"
)

func createDirLinkForTest(t *testing.T, linkPath, targetDir string) {
	t.Helper()
	if err := os.Symlink(targetDir, linkPath); err != nil {
		t.Fatalf("os.Symlink: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Remove(linkPath)
	})
}

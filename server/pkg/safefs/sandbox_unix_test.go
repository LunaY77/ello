//go:build !windows

package safefs_test

import (
	"errors"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/LunaY77/ello/server/pkg/safefs"
)

func TestSandboxReadFileRejectsFIFOImmediately(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	fifoPath := filepath.Join(root, "blocked.fifo")
	if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
		t.Fatalf("Mkfifo: %v", err)
	}

	sb, err := safefs.Open(root)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = sb.Close() }()

	if _, _, err := sb.ReadFile("blocked.fifo"); !errors.Is(err, safefs.ErrUnsafePath) {
		t.Fatalf("ReadFile(blocked.fifo) = %v, want ErrUnsafePath", err)
	}
}

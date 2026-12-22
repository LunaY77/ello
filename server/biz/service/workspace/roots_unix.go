//go:build !windows

package workspace

import (
	"os"
	"runtime"
	"syscall"
)

// enumeratePlatformRoots returns standard mounted volume roots on POSIX hosts.
func enumeratePlatformRoots() []string {
	candidates := []string{"/mnt", "/media"}
	if runtime.GOOS == "darwin" {
		candidates = []string{"/Volumes"}
	}
	roots := make([]string, 0, len(candidates))
	for _, c := range candidates {
		if fi, err := os.Stat(c); err == nil && fi.IsDir() {
			roots = append(roots, c)
		}
	}
	return roots
}

// pathInodeKey extracts the POSIX (device, inode) pair for cycle detection
// while walking nested repository trees.
func pathInodeKey(fi os.FileInfo) (uint64, uint64, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return 0, 0, false
	}
	return uint64(st.Dev), uint64(st.Ino), true
}

// clearReadOnlyForRemove ensures owner write permission before unlinking
// files during failed-clone rollback.
func clearReadOnlyForRemove(path string) {
	_ = os.Chmod(path, 0o700)
}

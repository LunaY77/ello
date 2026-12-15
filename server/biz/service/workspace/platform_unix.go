//go:build !windows

package workspace

import (
	"os"
	"runtime"
	"syscall"
)

// IsSymlinkOrReparsePoint inspects path via os.Lstat without following symlinks.
func IsSymlinkOrReparsePoint(path string) (bool, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return false, err
	}
	return fi.Mode()&os.ModeSymlink != 0, nil
}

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

// isDirReadable checks whether dirPath can be opened for directory listing.
func isDirReadable(dirPath string) bool {
	f, err := os.Open(dirPath)
	if err != nil {
		return false
	}
	_ = f.Close()
	return true
}

// pathInodeKey extracts the POSIX (device, inode) pair for cycle detection.
func pathInodeKey(fi os.FileInfo) (uint64, uint64, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return 0, 0, false
	}
	return uint64(st.Dev), uint64(st.Ino), true
}

// clearReadOnlyForRemove ensures owner write permission before unlinking files.
func clearReadOnlyForRemove(path string) {
	_ = os.Chmod(path, 0o700)
}

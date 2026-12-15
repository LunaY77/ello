//go:build !windows

package pathguard

import "os"

// isSymlinkOrReparsePoint inspects path via os.Lstat without following symlinks.
func isSymlinkOrReparsePoint(path string) (bool, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return false, err
	}
	return fi.Mode()&os.ModeSymlink != 0, nil
}

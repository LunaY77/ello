//go:build !windows

package hostbridge

import "os"

func isSymlinkOrReparsePoint(path string) (bool, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return false, err
	}
	return fi.Mode()&os.ModeSymlink != 0, nil
}

func restrictSecretFilePermissions(path string) error {
	return os.Chmod(path, 0o600)
}

func replaceFileAtomic(src, dst string) error {
	return os.Rename(src, dst)
}

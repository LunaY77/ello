//go:build !windows

package auth

import (
	"fmt"
	"os"
)

func assertNotReparseOrSymlink(path string, fi os.FileInfo) error {
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("secret identity path must not be a symlink: %s", path)
	}
	return nil
}

func assertSafeRegularFile(path string, fi os.FileInfo) error {
	if err := assertNotReparseOrSymlink(path, fi); err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("secret identity path is not a regular file: %s", path)
	}
	return nil
}

func restrictSecretFilePermissions(path string) error {
	return os.Chmod(path, 0o600)
}

func tightenExistingFilePermissions(path string, fi os.FileInfo) error {
	if fi.Mode().Perm()&0o077 != 0 {
		return os.Chmod(path, 0o600)
	}
	return nil
}

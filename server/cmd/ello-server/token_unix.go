//go:build !windows

package main

import (
	"fmt"
	"os"
)

func assertNotTokenReparseOrSymlink(path string, fi os.FileInfo) error {
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("api.token path must not be a symlink: %s", path)
	}
	return nil
}

func assertSafeTokenRegularFile(path string, fi os.FileInfo) error {
	if err := assertNotTokenReparseOrSymlink(path, fi); err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("api.token path is not a regular file: %s", path)
	}
	return nil
}

func restrictOpenTokenFile(f *os.File) error {
	return f.Chmod(0o600)
}

func restrictTokenFilePermissions(_ string) error {
	return nil
}

// tightenExistingTokenFilePermissions tightens group/other bits directly on the
// already-opened file descriptor to eliminate symlink TOCTOU races.
func tightenExistingTokenFilePermissions(_ string, f *os.File, fi os.FileInfo) error {
	if fi.Mode().Perm()&0o077 != 0 {
		return f.Chmod(0o600)
	}
	return nil
}

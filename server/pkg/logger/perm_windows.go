//go:build windows

package logger

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"

	"github.com/LunaY77/ello/server/pkg/safefs"
)

const logDirPerm = 0o700

// ensureSecureLogDir validates dir against Windows reserved names, ADS, and
// NTFS Directory Junction ancestors, then creates it while skipping POSIX chmod.
func ensureSecureLogDir(dir string) error {
	if err := safefs.ValidateSecretFilePath(dir); err != nil {
		return fmt.Errorf("validate log directory path: %w", err)
	}
	cleanDir := filepath.Clean(dir)
	if err := safefs.AssertSafeParentDirChain(filepath.Dir(cleanDir)); err != nil {
		return fmt.Errorf("validate log directory parent chain: %w", err)
	}
	if fi, err := os.Lstat(cleanDir); err == nil {
		if err := safefs.AssertNotReparseOrSymlink(cleanDir, fi); err != nil {
			return fmt.Errorf("log directory cannot be a symlink or junction: %w", err)
		}
		if !fi.IsDir() {
			return fmt.Errorf("log directory path is not a directory: %s", cleanDir)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("lstat log directory: %w", err)
	}

	if err := os.MkdirAll(cleanDir, logDirPerm); err != nil {
		return fmt.Errorf("create log directory: %w", err)
	}
	return nil
}

// ensureSecureLogFile validates path against unsafe Windows path syntax and
// reparse points while safely skipping POSIX chmod.
func ensureSecureLogFile(path string) error {
	if err := safefs.ValidateSecretFilePath(path); err != nil {
		return fmt.Errorf("validate log file path: %w", err)
	}
	fi, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("lstat log file: %w", err)
	}
	if err := safefs.AssertSafeRegularFile(path, fi); err != nil {
		return fmt.Errorf("unsafe existing log file: %w", err)
	}
	return nil
}

// tightenLogFileMode is a no-op on Windows where POSIX mode bits do not apply.
func tightenLogFileMode(_ string) error {
	return nil
}

// isIgnorableSyncError filters benign non-syncable console/pipe errors on Windows.
func isIgnorableSyncError(err error) bool {
	return errors.Is(err, syscall.EINVAL) ||
		errors.Is(err, syscall.EBADF) ||
		errors.Is(err, os.ErrInvalid) ||
		errors.Is(err, windows.ERROR_INVALID_HANDLE)
}

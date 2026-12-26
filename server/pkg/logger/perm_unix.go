//go:build !windows

package logger

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/LunaY77/ello/server/pkg/safefs"
)

const (
	logDirPerm  = 0o700
	logFilePerm = 0o600
)

// ensureSecureLogDir validates dir against unsafe path syntax and symlink
// ancestors, creates it with 0700 permissions, and tightens existing wider bits.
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
			return fmt.Errorf("log directory cannot be a symlink: %w", err)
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
	if err := os.Chmod(cleanDir, logDirPerm); err != nil {
		return fmt.Errorf("chmod 0700 log directory: %w", err)
	}
	return nil
}

// ensureSecureLogFile validates path before opening and tightens an existing
// regular log file to 0600 so lumberjack preserves owner-only permissions on
// subsequent rotations.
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
	if fi.Mode().Perm() != logFilePerm {
		if err := os.Chmod(path, logFilePerm); err != nil {
			return fmt.Errorf("chmod 0600 log file: %w", err)
		}
	}
	return nil
}

// tightenLogFileMode ensures path has exact 0600 permissions after creation or
// rotation on Unix systems.
func tightenLogFileMode(path string) error {
	fi, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if err := safefs.AssertSafeRegularFile(path, fi); err != nil {
		return err
	}
	if fi.Mode().Perm() != logFilePerm {
		return os.Chmod(path, logFilePerm)
	}
	return nil
}

// isIgnorableSyncError filters benign non-syncable terminal/pipe errors on Unix.
func isIgnorableSyncError(err error) bool {
	return errors.Is(err, syscall.EINVAL) ||
		errors.Is(err, syscall.EBADF) ||
		errors.Is(err, syscall.ENOTTY)
}

package auth

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func validateIdentityFilePath(path string) error {
	cleaned := strings.TrimSpace(path)
	if cleaned == "" {
		return errors.New("server identity path must not be empty")
	}
	if strings.HasPrefix(cleaned, `\\?\`) || strings.HasPrefix(cleaned, `\\.\`) {
		return fmt.Errorf("extended device prefix is forbidden for identity path: %s", path)
	}
	base := filepath.Base(cleaned)
	if strings.Contains(base, ":") {
		return fmt.Errorf("NTFS alternate data stream is forbidden for identity path: %s", path)
	}
	if strings.HasSuffix(base, ".") || strings.HasSuffix(base, " ") {
		return fmt.Errorf("trailing dot or space is forbidden for identity path: %s", path)
	}
	if isWindowsReservedDeviceName(base) {
		return fmt.Errorf("reserved Windows device name is forbidden for identity path: %s", path)
	}
	return nil
}

func isWindowsReservedDeviceName(base string) bool {
	stem := base
	if idx := strings.IndexByte(stem, '.'); idx >= 0 {
		stem = stem[:idx]
	}
	upper := strings.ToUpper(strings.TrimSpace(stem))
	switch upper {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	default:
		return false
	}
}

// assertSafeParentDirChain walks existing ancestors of parent upward and
// rejects any symlink, NTFS Directory Junction, or non-directory ancestor so
// neither reads nor writes can be redirected through a reparse point.
func assertSafeParentDirChain(parent string) error {
	cur := filepath.Clean(parent)
	for cur != "" && cur != "." {
		next := filepath.Dir(cur)
		if next == cur {
			break
		}
		if runtime.GOOS != "windows" && (cur == "/var" || cur == "/tmp" || cur == "/etc") {
			break
		}
		fi, err := os.Lstat(cur)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				cur = next
				continue
			}
			return fmt.Errorf("lstat identity parent directory %s: %w", cur, err)
		}
		if err := assertNotReparseOrSymlink(cur, fi); err != nil {
			return err
		}
		if !fi.IsDir() {
			return fmt.Errorf("identity parent path is not a directory: %s", cur)
		}
		cur = next
	}
	return nil
}

func writeSecretFileExclusive(dst string, content []byte) (bool, error) {
	parent := filepath.Dir(dst)
	if err := assertSafeParentDirChain(parent); err != nil {
		return false, err
	}
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return false, fmt.Errorf("create identity parent directory: %w", err)
	}
	if err := assertSafeParentDirChain(parent); err != nil {
		return false, err
	}
	if fi, err := os.Lstat(dst); err == nil {
		if err := assertSafeRegularFile(dst, fi); err != nil {
			return false, err
		}
		return false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("lstat destination before write: %w", err)
	}

	tmpPath, err := writeTempSecretFile(parent, filepath.Base(dst), content)
	if err != nil {
		return false, err
	}
	defer func() {
		_ = os.Remove(tmpPath)
	}()

	published, err := publishExclusive(tmpPath, dst, content)
	if err != nil {
		return false, err
	}
	if published {
		_ = restrictSecretFilePermissions(dst)
	}
	return published, nil
}

func writeTempSecretFile(dir, baseName string, content []byte) (string, error) {
	f, err := os.CreateTemp(dir, "."+baseName+".*.tmp")
	if err != nil {
		return "", fmt.Errorf("create temp secret file: %w", err)
	}
	tmpPath := f.Name()
	success := false
	defer func() {
		if !success {
			_ = f.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := f.Write(content); err != nil {
		return "", fmt.Errorf("write temp secret file: %w", err)
	}
	if err := f.Sync(); err != nil {
		return "", fmt.Errorf("fsync temp secret file: %w", err)
	}
	if err := f.Close(); err != nil {
		return "", fmt.Errorf("close temp secret file: %w", err)
	}
	if err := restrictSecretFilePermissions(tmpPath); err != nil {
		return "", err
	}
	success = true
	return tmpPath, nil
}

func publishExclusive(tmpPath, dst string, content []byte) (bool, error) {
	if err := os.Link(tmpPath, dst); err == nil {
		return true, nil
	} else if errors.Is(err, os.ErrExist) {
		return false, nil
	}
	// Fallback for filesystems without hard links: O_CREATE|O_EXCL.
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return false, nil
		}
		return false, fmt.Errorf("open exclusive identity file: %w", err)
	}
	if _, err := f.Write(content); err != nil {
		_ = f.Close()
		_ = os.Remove(dst)
		return false, fmt.Errorf("write exclusive identity file: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(dst)
		return false, fmt.Errorf("fsync exclusive identity file: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(dst)
		return false, fmt.Errorf("close exclusive identity file: %w", err)
	}
	return true, nil
}

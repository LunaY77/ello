package safefs

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

const (
	atomicRenameMaxAttempts = 8
	atomicRenameBaseDelay   = 5 * time.Millisecond
	atomicRenameMaxDelay    = 100 * time.Millisecond
)

// ValidateSecretFilePath checks that path is a safe local destination for a
// credential or identity file (rejecting empty paths, NUL bytes, extended/NT
// prefixes, UNC paths, drive-relative paths, NTFS ADS, trailing dot/space, and
// Windows reserved device names across all path segments).
func ValidateSecretFilePath(path string) error {
	if err := RejectForbiddenRawSyntax(path); err != nil {
		return err
	}
	if isWindowsRootRelative(path) {
		return fmt.Errorf("%w: Windows root-relative path is forbidden", ErrUnsafePath)
	}
	return validateRawSegments(path)
}

// AssertSafeParentDirChain walks existing ancestors of parent upward and
// rejects any symlink, NTFS Directory Junction, or non-directory ancestor so
// reads and writes cannot be redirected through a reparse point.
func AssertSafeParentDirChain(parent string) error {
	cur := filepath.Clean(parent)
	for cur != "" && cur != "." {
		next := filepath.Dir(cur)
		if next == cur {
			break
		}
		// macOS places user temporary directories under /var -> /private/var,
		// /tmp -> /private/tmp, and /etc -> /private/etc system symlinks.
		if runtime.GOOS == "darwin" && (cur == "/var" || cur == "/tmp" || cur == "/etc") {
			break
		}
		if err := validateParentDirEntry(cur); err != nil {
			return err
		}
		cur = next
	}
	return nil
}

func validateParentDirEntry(cur string) error {
	fi, err := os.Lstat(cur)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("lstat parent directory %s: %w", cur, err)
		}
		if isLink, rErr := IsSymlinkOrReparsePoint(cur); rErr == nil && isLink {
			return fmt.Errorf("%w: parent directory is a dangling symlink or junction: %s", ErrUnsafePath, cur)
		}
		return nil
	}
	if err := AssertNotReparseOrSymlink(cur, fi); err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("%w: parent path is not a directory: %s", ErrUnsafePath, cur)
	}
	return nil
}

// AssertNotReparseOrSymlink rejects path when fi or platform attributes report
// a symlink or Windows NTFS reparse point / Directory Junction.
func AssertNotReparseOrSymlink(path string, fi os.FileInfo) error {
	isLink, err := IsFileInfoSymlinkOrReparse(path, fi)
	if err != nil {
		return fmt.Errorf("inspect reparse attributes for %s: %w", path, err)
	}
	if isLink {
		return fmt.Errorf("%w: path must not be a symlink or NTFS junction: %s", ErrUnsafePath, path)
	}
	return nil
}

// AssertSafeRegularFile ensures path is a regular file and neither a symlink
// nor a Windows NTFS reparse point.
func AssertSafeRegularFile(path string, fi os.FileInfo) error {
	if err := AssertNotReparseOrSymlink(path, fi); err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%w: path is not a regular file: %s", ErrUnsafePath, path)
	}
	return nil
}

// WriteSecretFileExclusive atomically publishes content to dst only if dst does
// not already exist. Parent directories are checked for symlinks/junctions, and
// owner-only permissions are enforced fail-closed; any ACL/chmod failure removes
// temporary or newly created files and returns an explicit error.
func WriteSecretFileExclusive(dst string, content []byte) (bool, error) {
	if err := ValidateSecretFilePath(dst); err != nil {
		return false, err
	}
	parent := filepath.Dir(dst)
	if err := AssertSafeParentDirChain(parent); err != nil {
		return false, err
	}
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return false, fmt.Errorf("create secret parent directory: %w", err)
	}
	if err := AssertSafeParentDirChain(parent); err != nil {
		return false, err
	}
	if fi, err := os.Lstat(dst); err == nil {
		if err := AssertSafeRegularFile(dst, fi); err != nil {
			return false, err
		}
		return false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("lstat destination before write: %w", err)
	}

	tmpPath, err := writeTempSecretFile(parent, filepath.Base(dst), content, 0o600, true)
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
		if err := RestrictSecretFilePermissions(dst); err != nil {
			_ = os.Remove(dst)
			return false, fmt.Errorf("restrict published secret file permissions: %w", err)
		}
	}
	return published, nil
}

// ReplaceFileAtomic safely replaces dst with content via a sibling temp file,
// fsync, permission enforcement, and atomic rename. When restrictSecret is true,
// owner-only secret permissions (0600 / Windows protected user-SID DACL) are
// enforced fail-closed before replacing dst.
func ReplaceFileAtomic(dst string, content []byte, perm fs.FileMode, restrictSecret bool) error {
	if err := ValidateSecretFilePath(dst); err != nil {
		return err
	}
	parent := filepath.Dir(dst)
	if err := AssertSafeParentDirChain(parent); err != nil {
		return err
	}
	dirPerm := fs.FileMode(0o755)
	if restrictSecret {
		dirPerm = 0o700
	}
	if err := os.MkdirAll(parent, dirPerm); err != nil {
		return fmt.Errorf("create parent directory: %w", err)
	}
	if err := AssertSafeParentDirChain(parent); err != nil {
		return err
	}
	if fi, err := os.Lstat(dst); err == nil {
		if err := AssertSafeRegularFile(dst, fi); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("lstat target before replace: %w", err)
	}

	tmpPath, err := writeTempSecretFile(parent, filepath.Base(dst), content, perm, restrictSecret)
	if err != nil {
		return err
	}
	if err := retryAtomicRename(tmpPath, dst, renameReplaceAtomic, isTransientRenameError, time.Sleep); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("atomic rename %s: %w", dst, err)
	}
	if restrictSecret {
		if err := RestrictSecretFilePermissions(dst); err != nil {
			return fmt.Errorf("restrict replaced secret file permissions: %w", err)
		}
	}
	return nil
}

func writeTempSecretFile(dir, baseName string, content []byte, perm fs.FileMode, restrictSecret bool) (string, error) {
	f, err := os.CreateTemp(dir, "."+baseName+".*.tmp")
	if err != nil {
		return "", fmt.Errorf("create temp file: %w", err)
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
		return "", fmt.Errorf("write temp file: %w", err)
	}
	if err := f.Sync(); err != nil {
		return "", fmt.Errorf("fsync temp file: %w", err)
	}
	if err := f.Close(); err != nil {
		return "", fmt.Errorf("close temp file: %w", err)
	}
	if restrictSecret {
		if err := RestrictSecretFilePermissions(tmpPath); err != nil {
			return "", fmt.Errorf("restrict temp secret file permissions: %w", err)
		}
	} else if perm != 0 {
		if err := os.Chmod(tmpPath, perm); err != nil {
			return "", fmt.Errorf("chmod temp file: %w", err)
		}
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
		return false, fmt.Errorf("open exclusive secret file: %w", err)
	}
	if _, err := f.Write(content); err != nil {
		_ = f.Close()
		_ = os.Remove(dst)
		return false, fmt.Errorf("write exclusive secret file: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(dst)
		return false, fmt.Errorf("fsync exclusive secret file: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(dst)
		return false, fmt.Errorf("close exclusive secret file: %w", err)
	}
	return true, nil
}

// retryAtomicRename performs renameFn with bounded exponential backoff only
// when shouldRetry classifies the failure as transient (such as Windows
// ERROR_ACCESS_DENIED or ERROR_SHARING_VIOLATION during concurrent access).
func retryAtomicRename(
	src, dst string,
	renameFn func(string, string) error,
	shouldRetry func(error) bool,
	sleepFn func(time.Duration),
) error {
	delay := atomicRenameBaseDelay
	var lastErr error
	for attempt := 0; attempt < atomicRenameMaxAttempts; attempt++ {
		err := renameFn(src, dst)
		if err == nil {
			return nil
		}
		lastErr = err
		if !shouldRetry(err) || attempt == atomicRenameMaxAttempts-1 {
			return err
		}
		sleepFn(delay)
		delay = min(delay*2, atomicRenameMaxDelay)
	}
	return lastErr
}

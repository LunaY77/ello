package clictx

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// ReadSafeRegularFile validates path safety (blocking traversal, UNC/device
// prefixes, NTFS ADS, reserved Windows device names, symlinks, and NTFS
// directory junctions) and reads up to maxBytes from a regular file.
func ReadSafeRegularFile(path string, maxBytes int64) ([]byte, error) {
	if err := ValidateLocalFilePath(path); err != nil {
		return nil, err
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve file path: %w", err)
	}
	if err := AssertSafeParentDirs(filepath.Dir(absPath)); err != nil {
		return nil, err
	}
	fi, err := os.Lstat(absPath)
	if err != nil {
		return nil, err
	}
	if err := AssertNotReparseOrSymlink(absPath, fi); err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("path is not a regular file: %s", path)
	}
	if fi.Size() > maxBytes {
		return nil, fmt.Errorf("file %q exceeds %d byte limit", path, maxBytes)
	}
	f, err := os.Open(absPath)
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = f.Close()
	}()
	return io.ReadAll(io.LimitReader(f, maxBytes+1))
}

// WriteSafeLocalFile writes data atomically to path using default temporary
// file permissions after full path and symlink/junction verification.
func WriteSafeLocalFile(path string, data []byte) (string, error) {
	return WriteSafeLocalFileMode(path, data, 0)
}

// WriteSafeLocalFileMode writes data atomically to path after validating path
// safety and verifying that neither parent directories nor an existing target
// file is a symlink or NTFS junction. When perm != 0, it explicitly chmods the
// temporary file before atomic rename.
func WriteSafeLocalFileMode(path string, data []byte, perm os.FileMode) (string, error) {
	if err := ValidateLocalFilePath(path); err != nil {
		return "", err
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve output path: %w", err)
	}
	parent := filepath.Dir(absPath)
	if err := AssertSafeParentDirs(parent); err != nil {
		return "", err
	}
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return "", fmt.Errorf("create output parent directory: %w", err)
	}
	if err := AssertSafeParentDirs(parent); err != nil {
		return "", err
	}
	if fi, statErr := os.Lstat(absPath); statErr == nil {
		if err := AssertNotReparseOrSymlink(absPath, fi); err != nil {
			return "", err
		}
		if fi.IsDir() {
			return "", fmt.Errorf("output path is a directory: %s", path)
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return "", statErr
	}
	tmpFile, err := os.CreateTemp(parent, ".ello-dl-*")
	if err != nil {
		return "", fmt.Errorf("create temporary output file: %w", err)
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		return "", fmt.Errorf("write output file: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return "", fmt.Errorf("close output file: %w", err)
	}
	if perm != 0 {
		if err := os.Chmod(tmpPath, perm); err != nil {
			return "", fmt.Errorf("chmod output file: %w", err)
		}
	}
	if err := os.Rename(tmpPath, absPath); err != nil {
		return "", fmt.Errorf("finalize output file: %w", err)
	}
	cleanupTmp = false
	return absPath, nil
}

// ValidateLocalFilePath validates a local file path against traversal, NUL,
// UNC/device prefixes, drive/root-relative Windows forms, NTFS ADS, trailing
// dots/spaces, and Windows reserved device names.
func ValidateLocalFilePath(path string) error {
	return validateLocalPath(path, false)
}

// ValidateLocalDirPath validates a local directory path with the same
// cross-platform safety checks as ValidateLocalFilePath.
func ValidateLocalDirPath(path string) error {
	return validateLocalPath(path, true)
}

func validateLocalPath(path string, allowDirRoot bool) error {
	if path == "" || strings.TrimSpace(path) == "" {
		return errors.New("path must not be empty")
	}
	if strings.ContainsRune(path, '\x00') {
		return errors.New("path must not contain NUL bytes")
	}
	cleaned := strings.TrimSpace(path)
	if path != cleaned {
		return fmt.Errorf("leading or trailing whitespace is forbidden in path: %q", path)
	}
	if hasForbiddenPathPrefix(cleaned) {
		return fmt.Errorf("UNC or device path prefix is forbidden: %s", path)
	}
	if isWindowsDriveRelative(cleaned) {
		return fmt.Errorf("drive-relative path is forbidden: %s", path)
	}
	if runtime.GOOS == "windows" && isWindowsRootRelative(cleaned) {
		return fmt.Errorf("root-relative path is forbidden: %s", path)
	}

	vol := filepath.VolumeName(cleaned)
	rest := strings.TrimPrefix(cleaned, vol)
	segments := strings.FieldsFunc(rest, func(r rune) bool { return r == '/' || r == '\\' })
	if len(segments) == 0 && !allowDirRoot {
		return fmt.Errorf("file path missing filename: %s", path)
	}
	for i, seg := range segments {
		if err := validateLocalPathSegment(path, seg, i == len(segments)-1, allowDirRoot); err != nil {
			return err
		}
	}
	return nil
}

func validateLocalPathSegment(fullPath, seg string, isLast, allowDirRoot bool) error {
	if seg == ".." {
		return fmt.Errorf("path traversal segment '..' is forbidden: %s", fullPath)
	}
	if seg == "." {
		if !allowDirRoot && isLast {
			return fmt.Errorf("file path must name a file: %s", fullPath)
		}
		return nil
	}
	if strings.Contains(seg, ":") || strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, " ") || IsReservedWindowsName(seg) {
		return fmt.Errorf("unsafe path segment %q in %s", seg, fullPath)
	}
	return nil
}

func hasForbiddenPathPrefix(p string) bool {
	norm := strings.ReplaceAll(p, `\`, "/")
	if strings.HasPrefix(norm, "//") {
		return true
	}
	if strings.HasPrefix(p, `\??\`) || strings.HasPrefix(norm, "/??/") {
		return true
	}
	return strings.HasPrefix(p, `\\?\`) || strings.HasPrefix(p, `\\.\`)
}

// AssertSafeLocalDir resolves dir to an absolute path and verifies that neither
// dir nor any parent directory is a symlink or NTFS junction.
func AssertSafeLocalDir(dir string, requireExists bool) (string, error) {
	if err := ValidateLocalDirPath(dir); err != nil {
		return "", err
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("resolve directory path: %w", err)
	}
	if err := AssertSafeParentDirs(filepath.Dir(absDir)); err != nil {
		return "", err
	}
	fi, err := os.Lstat(absDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && !requireExists {
			return absDir, nil
		}
		return "", err
	}
	if err := AssertNotReparseOrSymlink(absDir, fi); err != nil {
		return "", err
	}
	if !fi.IsDir() {
		return "", fmt.Errorf("path is not a directory: %s", dir)
	}
	return absDir, nil
}

// AssertSafeParentDirs walks upward from parent verifying no existing ancestor
// component is a symlink or NTFS reparse point.
func AssertSafeParentDirs(parent string) error {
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
			return err
		}
		if err := AssertNotReparseOrSymlink(cur, fi); err != nil {
			return err
		}
		if !fi.IsDir() {
			return fmt.Errorf("parent path is not a directory: %s", cur)
		}
		cur = next
	}
	return nil
}

func isWindowsDriveRelative(p string) bool {
	if len(p) < 2 || p[1] != ':' {
		return false
	}
	c := p[0]
	isLower := c >= 'a' && c <= 'z'
	isUpper := c >= 'A' && c <= 'Z'
	if !isLower && !isUpper {
		return false
	}
	return len(p) == 2 || (p[2] != '\\' && p[2] != '/')
}

func isWindowsRootRelative(p string) bool {
	return strings.HasPrefix(p, "/") || (strings.HasPrefix(p, `\`) && !strings.HasPrefix(p, `\\`))
}

// IsReservedWindowsName reports whether seg matches a reserved DOS/Windows
// device stem (CON, PRN, AUX, NUL, COM1-9, LPT1-9).
func IsReservedWindowsName(seg string) bool {
	stem := seg
	if idx := strings.IndexByte(stem, '.'); idx >= 0 {
		stem = stem[:idx]
	}
	switch strings.ToUpper(strings.TrimSpace(stem)) {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	default:
		return false
	}
}

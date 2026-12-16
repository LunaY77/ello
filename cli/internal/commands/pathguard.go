package commands

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func readSafeRegularFile(path string, maxBytes int64) ([]byte, error) {
	if err := validateLocalFilePath(path); err != nil {
		return nil, err
	}
	if err := assertSafeParentDirs(filepath.Dir(path)); err != nil {
		return nil, err
	}
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if err := assertNotReparseOrSymlink(path, fi); err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("path is not a regular file: %s", path)
	}
	if fi.Size() > maxBytes {
		return nil, fmt.Errorf("file %q exceeds %d byte limit", path, maxBytes)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = f.Close()
	}()
	return io.ReadAll(io.LimitReader(f, maxBytes+1))
}

func validateLocalFilePath(path string) error {
	cleaned := strings.TrimSpace(path)
	if cleaned == "" {
		return errors.New("file path must not be empty")
	}
	if strings.ContainsRune(cleaned, '\x00') {
		return errors.New("file path must not contain NUL bytes")
	}
	if strings.HasPrefix(cleaned, `\\?\`) || strings.HasPrefix(cleaned, `\\.\`) {
		return fmt.Errorf("extended device prefix is forbidden: %s", path)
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
	if len(segments) == 0 {
		return fmt.Errorf("file path missing filename: %s", path)
	}
	for i, seg := range segments {
		if seg == "." || seg == ".." {
			if i == len(segments)-1 {
				return fmt.Errorf("file path must name a file: %s", path)
			}
			continue
		}
		if strings.Contains(seg, ":") || strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, " ") || isReservedWindowsName(seg) {
			return fmt.Errorf("unsafe path segment %q in %s", seg, path)
		}
	}
	return nil
}

func assertSafeParentDirs(parent string) error {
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
		if err := assertNotReparseOrSymlink(cur, fi); err != nil {
			return err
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

func isReservedWindowsName(seg string) bool {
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

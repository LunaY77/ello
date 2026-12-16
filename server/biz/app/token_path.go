package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func validateSecretFilePath(path string) error {
	cleaned := strings.TrimSpace(path)
	if cleaned == "" {
		return errors.New("secret file path must not be empty")
	}
	if strings.HasPrefix(cleaned, `\\?\`) || strings.HasPrefix(cleaned, `\\.\`) {
		return fmt.Errorf("extended device prefix is forbidden for secret path: %s", path)
	}
	if isWindowsDriveRelativePath(cleaned) {
		return fmt.Errorf("drive-relative path is forbidden for secret path: %s", path)
	}
	if runtime.GOOS == "windows" && isWindowsRootRelativePath(cleaned) {
		return fmt.Errorf("root-relative path is forbidden for secret path: %s", path)
	}

	vol := filepath.VolumeName(cleaned)
	rest := strings.TrimPrefix(cleaned, vol)
	segments := strings.FieldsFunc(rest, func(r rune) bool { return r == '/' || r == '\\' })
	if len(segments) == 0 {
		return fmt.Errorf("secret file path missing filename: %s", path)
	}
	for i, seg := range segments {
		if err := validateSecretPathSegment(path, seg, i == len(segments)-1); err != nil {
			return err
		}
	}
	return nil
}

func validateSecretPathSegment(fullPath, seg string, isLast bool) error {
	if seg == "." || seg == ".." {
		if isLast {
			return fmt.Errorf("secret file path must name a file: %s", fullPath)
		}
		return nil
	}
	if strings.Contains(seg, ":") {
		return fmt.Errorf("NTFS alternate data stream is forbidden for secret path: %s", fullPath)
	}
	if strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, " ") {
		return fmt.Errorf("trailing dot or space is forbidden for secret path: %s", fullPath)
	}
	if isWindowsReservedName(seg) {
		return fmt.Errorf("reserved Windows device name is forbidden for secret path: %s", fullPath)
	}
	return nil
}

func isWindowsDriveRelativePath(p string) bool {
	if len(p) < 2 || p[1] != ':' {
		return false
	}
	c := p[0]
	isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
	if !isAlpha {
		return false
	}
	if len(p) == 2 {
		return true
	}
	return p[2] != '\\' && p[2] != '/'
}

func isWindowsRootRelativePath(p string) bool {
	if strings.HasPrefix(p, "/") {
		return true
	}
	return strings.HasPrefix(p, `\`) && !strings.HasPrefix(p, `\\`)
}

func isWindowsReservedName(base string) bool {
	stem := base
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

// assertSafeTokenParentDirChain walks existing ancestors of parent upward and
// rejects any symlink, NTFS Directory Junction, or non-directory ancestor.
func assertSafeTokenParentDirChain(parent string) error {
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
			return fmt.Errorf("lstat api.token parent directory %s: %w", cur, err)
		}
		if err := assertNotTokenReparseOrSymlink(cur, fi); err != nil {
			return err
		}
		if !fi.IsDir() {
			return fmt.Errorf("api.token parent path is not a directory: %s", cur)
		}
		cur = next
	}
	return nil
}

package main

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"
)

// ensureAPIToken loads, validates, or exclusively creates the local daemon
// Bearer api.token with ancestor symlink/NTFS-junction protection, concurrent
// cold-start convergence, and 0600 / Windows protected DACL permissions.
func ensureAPIToken(tokenPath, override string) (string, error) {
	trimmedOverride := strings.TrimSpace(override)
	if trimmedOverride != "" {
		if err := validateAPIToken(trimmedOverride); err != nil {
			return "", err
		}
		if tokenPath != "" {
			if err := writeTokenFileAtomic(tokenPath, trimmedOverride); err != nil {
				return "", err
			}
		}
		return trimmedOverride, nil
	}

	if tokenPath != "" {
		existing, found, err := readExistingTokenFile(tokenPath)
		if err != nil {
			return "", err
		}
		if found {
			return existing, nil
		}
	}

	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate api.token: %w", err)
	}
	generated := base64.RawURLEncoding.EncodeToString(raw[:])
	if tokenPath == "" {
		return generated, nil
	}

	published, err := writeTokenFileExclusive(tokenPath, generated)
	if err != nil {
		return "", err
	}
	if published {
		return generated, nil
	}
	return readConcurrentTokenWinner(tokenPath)
}

func readConcurrentTokenWinner(tokenPath string) (string, error) {
	var lastErr error
	for range 8 {
		existing, found, readErr := readExistingTokenFile(tokenPath)
		if readErr == nil && found {
			return existing, nil
		}
		lastErr = readErr
		runtime.Gosched()
	}
	if lastErr != nil {
		return "", fmt.Errorf("read concurrent api.token winner: %w", lastErr)
	}
	return "", fmt.Errorf("concurrent api.token disappeared after publish: %s", tokenPath)
}

func validateAPIToken(token string) error {
	if token == "" {
		return errors.New("api token must not be empty")
	}
	for _, r := range token {
		if r > 0x7f || !unicode.IsPrint(r) || unicode.IsSpace(r) {
			return errors.New("api token must contain only printable non-whitespace ASCII characters")
		}
	}
	return nil
}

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
// rejects any symlink, NTFS Directory Junction, or non-directory ancestor so
// neither reads nor writes can be redirected through a reparse point.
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

func readExistingTokenFile(tokenPath string) (string, bool, error) {
	if err := validateSecretFilePath(tokenPath); err != nil {
		return "", false, err
	}
	parent := filepath.Dir(tokenPath)
	if err := assertSafeTokenParentDirChain(parent); err != nil {
		return "", false, err
	}
	fi, err := os.Lstat(tokenPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("lstat api.token: %w", err)
	}
	if err := assertSafeTokenRegularFile(tokenPath, fi); err != nil {
		return "", false, err
	}

	root, err := os.OpenRoot(parent)
	if err != nil {
		return "", false, fmt.Errorf("open api.token directory root: %w", err)
	}
	defer func() {
		_ = root.Close()
	}()

	f, err := root.Open(filepath.Base(tokenPath))
	if err != nil {
		return "", false, fmt.Errorf("open api.token: %w", err)
	}
	defer func() {
		_ = f.Close()
	}()

	raw, err := io.ReadAll(f)
	if err != nil {
		return "", false, fmt.Errorf("read api.token: %w", err)
	}
	token := strings.TrimSpace(string(raw))
	if err := validateAPIToken(token); err != nil {
		return "", false, fmt.Errorf("invalid existing api.token: %w", err)
	}
	_ = tightenExistingTokenFilePermissions(tokenPath, f, fi)
	return token, true, nil
}

func writeTokenFileExclusive(tokenPath, token string) (bool, error) {
	if err := validateSecretFilePath(tokenPath); err != nil {
		return false, err
	}
	parent := filepath.Dir(tokenPath)
	if err := assertSafeTokenParentDirChain(parent); err != nil {
		return false, err
	}
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return false, fmt.Errorf("create api.token directory: %w", err)
	}
	if err := assertSafeTokenParentDirChain(parent); err != nil {
		return false, err
	}
	if fi, err := os.Lstat(tokenPath); err == nil {
		if err := assertSafeTokenRegularFile(tokenPath, fi); err != nil {
			return false, err
		}
		return false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("lstat api.token destination: %w", err)
	}

	root, err := os.OpenRoot(parent)
	if err != nil {
		return false, fmt.Errorf("open api.token directory root: %w", err)
	}
	defer func() {
		_ = root.Close()
	}()

	content := []byte(token + "\n")
	tmpName, err := createTempTokenFileInRoot(root, parent, filepath.Base(tokenPath), content)
	if err != nil {
		return false, err
	}
	tmpFullPath := filepath.Join(parent, tmpName)
	defer func() {
		_ = root.Remove(tmpName)
	}()

	published, err := publishTokenExclusive(root, tmpFullPath, tokenPath, content)
	if err != nil {
		return false, err
	}
	if published {
		_ = restrictTokenFilePermissions(tokenPath)
	}
	return published, nil
}

func writeTokenFileAtomic(tokenPath, token string) error {
	if err := validateSecretFilePath(tokenPath); err != nil {
		return err
	}
	parent := filepath.Dir(tokenPath)
	if err := assertSafeTokenParentDirChain(parent); err != nil {
		return err
	}
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return fmt.Errorf("create api.token directory: %w", err)
	}
	if err := assertSafeTokenParentDirChain(parent); err != nil {
		return err
	}
	if fi, err := os.Lstat(tokenPath); err == nil {
		if err := assertSafeTokenRegularFile(tokenPath, fi); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("lstat api.token destination: %w", err)
	}

	root, err := os.OpenRoot(parent)
	if err != nil {
		return fmt.Errorf("open api.token directory root: %w", err)
	}
	defer func() {
		_ = root.Close()
	}()

	content := []byte(token + "\n")
	tmpName, err := createTempTokenFileInRoot(root, parent, filepath.Base(tokenPath), content)
	if err != nil {
		return err
	}
	tmpFullPath := filepath.Join(parent, tmpName)
	cleanup := true
	defer func() {
		if cleanup {
			_ = root.Remove(tmpName)
		}
	}()

	if err := os.Rename(tmpFullPath, tokenPath); err != nil {
		return fmt.Errorf("atomic rename api.token: %w", err)
	}
	cleanup = false
	_ = restrictTokenFilePermissions(tokenPath)
	return nil
}

func createTempTokenFileInRoot(root *os.Root, parent, base string, content []byte) (string, error) {
	var suffix [12]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return "", fmt.Errorf("generate temp api.token suffix: %w", err)
	}
	tmpName := "." + base + "." + hex.EncodeToString(suffix[:]) + ".tmp"
	f, err := root.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", fmt.Errorf("create temp api.token: %w", err)
	}
	success := false
	defer func() {
		if !success {
			_ = f.Close()
			_ = root.Remove(tmpName)
		}
	}()

	if _, err := f.Write(content); err != nil {
		return "", fmt.Errorf("write temp api.token: %w", err)
	}
	if err := f.Sync(); err != nil {
		return "", fmt.Errorf("sync temp api.token: %w", err)
	}
	if err := restrictOpenTokenFile(f); err != nil {
		return "", fmt.Errorf("chmod temp api.token: %w", err)
	}
	if err := f.Close(); err != nil {
		return "", fmt.Errorf("close temp api.token: %w", err)
	}
	if err := restrictTokenFilePermissions(filepath.Join(parent, tmpName)); err != nil {
		return "", fmt.Errorf("restrict temp api.token permissions: %w", err)
	}
	success = true
	return tmpName, nil
}

func publishTokenExclusive(root *os.Root, tmpFullPath, dst string, content []byte) (bool, error) {
	if err := os.Link(tmpFullPath, dst); err == nil {
		return true, nil
	} else if errors.Is(err, os.ErrExist) {
		return false, nil
	}

	// Fallback for filesystems without hard links: exclusive create inside os.Root.
	base := filepath.Base(dst)
	f, err := root.OpenFile(base, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return false, nil
		}
		return false, fmt.Errorf("open exclusive api.token: %w", err)
	}
	if _, err := f.Write(content); err != nil {
		_ = f.Close()
		_ = root.Remove(base)
		return false, fmt.Errorf("write exclusive api.token: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = root.Remove(base)
		return false, fmt.Errorf("fsync exclusive api.token: %w", err)
	}
	if err := restrictOpenTokenFile(f); err != nil {
		_ = f.Close()
		_ = root.Remove(base)
		return false, fmt.Errorf("chmod exclusive api.token: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = root.Remove(base)
		return false, fmt.Errorf("close exclusive api.token: %w", err)
	}
	return true, nil
}

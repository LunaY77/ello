package main

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"
)

// ensureAPIToken loads, validates, or atomically creates the local daemon
// Bearer api.token with symlink/reparse-point protection and 0600 permissions.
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
	if tokenPath != "" {
		if err := writeTokenFileAtomic(tokenPath, generated); err != nil {
			return "", err
		}
	}
	return generated, nil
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
	base := filepath.Base(cleaned)
	if strings.Contains(base, ":") {
		return fmt.Errorf("NTFS alternate data stream is forbidden for secret path: %s", path)
	}
	if strings.HasSuffix(base, ".") || strings.HasSuffix(base, " ") {
		return fmt.Errorf("trailing dot or space is forbidden for secret path: %s", path)
	}
	if isWindowsReservedName(base) {
		return fmt.Errorf("reserved Windows device name is forbidden for secret path: %s", path)
	}
	return nil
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

func readExistingTokenFile(tokenPath string) (string, bool, error) {
	if err := validateSecretFilePath(tokenPath); err != nil {
		return "", false, err
	}
	fi, err := os.Lstat(tokenPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("lstat api.token: %w", err)
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return "", false, fmt.Errorf("refusing non-regular or symlink api.token path: %s", tokenPath)
	}
	parent := filepath.Dir(tokenPath)
	root, err := os.OpenRoot(parent)
	if err != nil {
		return "", false, fmt.Errorf("open api.token directory root: %w", err)
	}
	defer func() {
		_ = root.Close()
	}()
	raw, err := root.ReadFile(filepath.Base(tokenPath))
	if err != nil {
		return "", false, fmt.Errorf("read api.token: %w", err)
	}
	token := strings.TrimSpace(string(raw))
	if err := validateAPIToken(token); err != nil {
		return "", false, fmt.Errorf("invalid existing api.token: %w", err)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm()&0o077 != 0 {
		_ = os.Chmod(tokenPath, 0o600)
	}
	return token, true, nil
}

func writeTokenFileAtomic(tokenPath, token string) error {
	if err := validateSecretFilePath(tokenPath); err != nil {
		return err
	}
	parent := filepath.Dir(tokenPath)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return fmt.Errorf("create api.token directory: %w", err)
	}
	if fi, err := os.Lstat(tokenPath); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
			return fmt.Errorf("refusing to overwrite non-regular or symlink api.token path: %s", tokenPath)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("lstat api.token destination: %w", err)
	}

	tmp, err := os.CreateTemp(parent, ".api.token.*.tmp")
	if err != nil {
		return fmt.Errorf("create temp api.token: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.WriteString(token + "\n"); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp api.token: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp api.token: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp api.token: %w", err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(tmpPath, 0o600); err != nil {
			return fmt.Errorf("chmod temp api.token: %w", err)
		}
	}
	if err := os.Rename(tmpPath, tokenPath); err != nil {
		return fmt.Errorf("atomic rename api.token: %w", err)
	}
	cleanup = false
	return nil
}

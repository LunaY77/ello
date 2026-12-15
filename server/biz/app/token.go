package app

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

// EnsureAPIToken loads, validates, or exclusively creates the local daemon
// Bearer api.token with ancestor symlink/NTFS-junction protection, concurrent
// cold-start convergence, and 0600 / Windows protected DACL permissions.
func EnsureAPIToken(tokenPath, override string) (string, error) {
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
	defer func() { _ = root.Close() }()

	f, err := root.Open(filepath.Base(tokenPath))
	if err != nil {
		return "", false, fmt.Errorf("open api.token: %w", err)
	}
	defer func() { _ = f.Close() }()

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
	if err := prepareTokenDestination(tokenPath); err != nil {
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

	parent := filepath.Dir(tokenPath)
	root, err := os.OpenRoot(parent)
	if err != nil {
		return false, fmt.Errorf("open api.token directory root: %w", err)
	}
	defer func() { _ = root.Close() }()

	content := []byte(token + "\n")
	tmpName, err := createTempTokenFileInRoot(root, parent, filepath.Base(tokenPath), content)
	if err != nil {
		return false, err
	}
	defer func() { _ = root.Remove(tmpName) }()

	published, err := publishTokenExclusive(root, filepath.Join(parent, tmpName), tokenPath, content)
	if err != nil {
		return false, err
	}
	if published {
		_ = restrictTokenFilePermissions(tokenPath)
	}
	return published, nil
}

func writeTokenFileAtomic(tokenPath, token string) error {
	if err := prepareTokenDestination(tokenPath); err != nil {
		return err
	}
	if fi, err := os.Lstat(tokenPath); err == nil {
		if err := assertSafeTokenRegularFile(tokenPath, fi); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("lstat api.token destination: %w", err)
	}

	parent := filepath.Dir(tokenPath)
	root, err := os.OpenRoot(parent)
	if err != nil {
		return fmt.Errorf("open api.token directory root: %w", err)
	}
	defer func() { _ = root.Close() }()

	content := []byte(token + "\n")
	tmpName, err := createTempTokenFileInRoot(root, parent, filepath.Base(tokenPath), content)
	if err != nil {
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = root.Remove(tmpName)
		}
	}()

	if err := os.Rename(filepath.Join(parent, tmpName), tokenPath); err != nil {
		return fmt.Errorf("atomic rename api.token: %w", err)
	}
	cleanup = false
	_ = restrictTokenFilePermissions(tokenPath)
	return nil
}

func prepareTokenDestination(tokenPath string) error {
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
	return assertSafeTokenParentDirChain(parent)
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

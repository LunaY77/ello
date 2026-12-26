package app

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"

	"github.com/LunaY77/ello/server/pkg/safefs"
)

const maxAPITokenFileSize = 4096

// EnsureAPIToken loads, validates, or exclusively creates the local daemon
// Bearer api.token using server/pkg/safefs for ancestor symlink/NTFS-junction
// protection, os.OpenRoot-confined reads, concurrent cold-start convergence,
// and fail-closed owner-only permissions (0600 on Unix; protected user-SID DACL
// on Windows).
func EnsureAPIToken(tokenPath, override string) (string, error) {
	trimmedOverride := strings.TrimSpace(override)
	if trimmedOverride != "" {
		if err := validateAPIToken(trimmedOverride); err != nil {
			return "", err
		}
		if tokenPath != "" {
			if err := safefs.ReplaceFileAtomic(tokenPath, []byte(trimmedOverride+"\n"), 0o600, true); err != nil {
				return "", fmt.Errorf("write api.token override: %w", err)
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

	published, err := safefs.WriteSecretFileExclusive(tokenPath, []byte(generated+"\n"))
	if err != nil {
		return "", fmt.Errorf("publish api.token: %w", err)
	}
	if published {
		return generated, nil
	}
	return readConcurrentTokenWinner(tokenPath)
}

func readConcurrentTokenWinner(tokenPath string) (string, error) {
	return retryReadSecretWinner("api.token", tokenPath, readExistingTokenFile)
}

// retryReadSecretWinner waits with bounded exponential backoff for a concurrent
// cold-start process that won exclusive secret-file creation to finish writing
// and renaming the target file.
func retryReadSecretWinner[T any](label, path string, readFn func(string) (T, bool, error)) (T, error) {
	var (
		zero    T
		lastErr error
	)
	backoff := 2 * time.Millisecond
	const (
		maxAttempts = 8
		maxBackoff  = 128 * time.Millisecond
	)
	for attempt := range maxAttempts {
		existing, found, readErr := readFn(path)
		if readErr == nil && found {
			return existing, nil
		}
		lastErr = readErr
		if attempt+1 < maxAttempts {
			timer := time.NewTimer(backoff)
			<-timer.C
			backoff = min(backoff*2, maxBackoff)
		}
	}
	if lastErr != nil {
		return zero, fmt.Errorf("read concurrent %s winner: %w", label, lastErr)
	}
	return zero, fmt.Errorf("concurrent %s disappeared after publish: %s", label, path)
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
	raw, found, err := readConfinedSecretFile(tokenPath, "api.token", maxAPITokenFileSize)
	if err != nil || !found {
		return "", found, err
	}
	token := strings.TrimSpace(string(raw))
	if err := validateAPIToken(token); err != nil {
		return "", false, fmt.Errorf("invalid existing api.token: %w", err)
	}
	return token, true, nil
}

// readConfinedSecretFile validates path syntax and ancestor reparse chains via
// safefs, opens the target file inside an os.OpenRoot handle so symlinks cannot
// redirect the read, enforces a strict byte ceiling, and tightens overly
// permissive file modes directly on the opened descriptor (Unix) or via
// protected user-SID DACL (Windows).
func readConfinedSecretFile(path, label string, maxBytes int64) ([]byte, bool, error) {
	if err := safefs.ValidateSecretFilePath(path); err != nil {
		return nil, false, err
	}
	parent := filepath.Dir(path)
	if err := safefs.AssertSafeParentDirChain(parent); err != nil {
		return nil, false, err
	}
	fi, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("lstat %s: %w", label, err)
	}
	if err := safefs.AssertSafeRegularFile(path, fi); err != nil {
		return nil, false, err
	}

	root, err := os.OpenRoot(parent)
	if err != nil {
		return nil, false, fmt.Errorf("open %s directory root: %w", label, err)
	}
	defer func() { _ = root.Close() }()

	f, err := root.Open(filepath.Base(path))
	if err != nil {
		return nil, false, fmt.Errorf("open %s: %w", label, err)
	}
	defer func() { _ = f.Close() }()

	raw, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, false, fmt.Errorf("read %s: %w", label, err)
	}
	if int64(len(raw)) > maxBytes {
		return nil, false, fmt.Errorf("invalid %s: file exceeds maximum allowed size", label)
	}
	tightenOpenedSecretPermissions(path, f, fi)
	return raw, true, nil
}

func tightenOpenedSecretPermissions(path string, f *os.File, fi os.FileInfo) {
	if runtime.GOOS != "windows" {
		// Chmod on the open file descriptor avoids path-based symlink TOCTOU.
		if fi.Mode().Perm()&0o077 != 0 {
			_ = f.Chmod(0o600)
		}
		return
	}
	_ = safefs.TightenExistingSecretPermissions(path, fi)
}

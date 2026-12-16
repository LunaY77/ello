package app

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	connectorMasterKeyBytes = 32
	maxConnectorKeyFileSize = 256
)

// ResolveConnectorKeyPath computes the persistent connector master key file
// path. Pure in-memory databases without an explicit data directory or key path
// return an empty path so EnsureConnectorMasterKey generates an explicit
// 32-byte in-memory key instead of touching disk.
func ResolveConnectorKeyPath(opts Options, dataDir string) string {
	if explicit := strings.TrimSpace(opts.ConnectorKeyPath); explicit != "" {
		return explicit
	}
	dbPath := ""
	if opts.Config != nil {
		dbPath = strings.TrimSpace(opts.Config.Database.Path)
	}
	if dbPath == ":memory:" && strings.TrimSpace(opts.DataDir) == "" {
		return ""
	}
	if strings.TrimSpace(dataDir) == "" {
		return ""
	}
	return filepath.Join(dataDir, "connector.key")
}

// EnsureConnectorMasterKey loads or atomically creates a 32-byte AES-256-GCM
// master key at keyPath using ancestor symlink/NTFS-junction protection,
// os.Root-confined file I/O, concurrent cold-start convergence, and 0600 /
// Windows protected DACL permissions. When keyPath is empty (pure in-memory
// mode), it generates and returns an explicit 32-byte random key.
func EnsureConnectorMasterKey(keyPath string) ([]byte, error) {
	trimmed := strings.TrimSpace(keyPath)
	if trimmed == "" {
		raw := make([]byte, connectorMasterKeyBytes)
		if _, err := io.ReadFull(rand.Reader, raw); err != nil {
			return nil, fmt.Errorf("generate in-memory connector master key: %w", err)
		}
		return raw, nil
	}

	existing, found, err := readExistingConnectorKeyFile(trimmed)
	if err != nil {
		return nil, err
	}
	if found {
		return existing, nil
	}

	generated := make([]byte, connectorMasterKeyBytes)
	if _, err := io.ReadFull(rand.Reader, generated); err != nil {
		return nil, fmt.Errorf("generate connector.key: %w", err)
	}

	published, err := writeConnectorKeyExclusive(trimmed, generated)
	if err != nil {
		return nil, err
	}
	if published {
		return generated, nil
	}
	return readConcurrentConnectorKeyWinner(trimmed)
}

func readConcurrentConnectorKeyWinner(keyPath string) ([]byte, error) {
	var lastErr error
	for range 8 {
		existing, found, err := readExistingConnectorKeyFile(keyPath)
		if err == nil && found {
			return existing, nil
		}
		lastErr = err
		runtime.Gosched()
	}
	if lastErr != nil {
		return nil, fmt.Errorf("read concurrent connector.key winner: %w", lastErr)
	}
	return nil, fmt.Errorf("concurrent connector.key disappeared after publish: %s", keyPath)
}

func readExistingConnectorKeyFile(keyPath string) ([]byte, bool, error) {
	if err := validateSecretFilePath(keyPath); err != nil {
		return nil, false, err
	}
	parent := filepath.Dir(keyPath)
	if err := assertSafeTokenParentDirChain(parent); err != nil {
		return nil, false, err
	}
	fi, err := os.Lstat(keyPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("lstat connector.key: %w", err)
	}
	if err := assertSafeTokenRegularFile(keyPath, fi); err != nil {
		return nil, false, err
	}

	root, err := os.OpenRoot(parent)
	if err != nil {
		return nil, false, fmt.Errorf("open connector.key directory root: %w", err)
	}
	defer func() { _ = root.Close() }()

	f, err := root.Open(filepath.Base(keyPath))
	if err != nil {
		return nil, false, fmt.Errorf("open connector.key: %w", err)
	}
	defer func() { _ = f.Close() }()

	raw, err := io.ReadAll(io.LimitReader(f, maxConnectorKeyFileSize+1))
	if err != nil {
		return nil, false, fmt.Errorf("read connector.key: %w", err)
	}
	if len(raw) > maxConnectorKeyFileSize {
		return nil, false, fmt.Errorf("invalid connector.key: file exceeds maximum allowed size")
	}
	decoded, err := decodeConnectorMasterKey(raw)
	if err != nil {
		return nil, false, fmt.Errorf("invalid existing connector.key: %w", err)
	}
	_ = tightenExistingTokenFilePermissions(keyPath, f, fi)
	return decoded, true, nil
}

func decodeConnectorMasterKey(raw []byte) ([]byte, error) {
	trimmed := strings.TrimSpace(string(raw))
	if len(trimmed) != connectorMasterKeyBytes*2 {
		return nil, fmt.Errorf("expected %d hex characters, got %d", connectorMasterKeyBytes*2, len(trimmed))
	}
	decoded, err := hex.DecodeString(trimmed)
	if err != nil || len(decoded) != connectorMasterKeyBytes {
		return nil, errors.New("connector.key must contain 32 hex-encoded bytes")
	}
	return decoded, nil
}

func writeConnectorKeyExclusive(keyPath string, key []byte) (bool, error) {
	if err := prepareTokenDestination(keyPath); err != nil {
		return false, err
	}
	if fi, err := os.Lstat(keyPath); err == nil {
		if err := assertSafeTokenRegularFile(keyPath, fi); err != nil {
			return false, err
		}
		return false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("lstat connector.key destination: %w", err)
	}

	parent := filepath.Dir(keyPath)
	root, err := os.OpenRoot(parent)
	if err != nil {
		return false, fmt.Errorf("open connector.key directory root: %w", err)
	}
	defer func() { _ = root.Close() }()

	content := []byte(hex.EncodeToString(key) + "\n")
	tmpName, err := createTempTokenFileInRoot(root, parent, filepath.Base(keyPath), content)
	if err != nil {
		return false, err
	}
	defer func() { _ = root.Remove(tmpName) }()

	published, err := publishTokenExclusive(root, filepath.Join(parent, tmpName), keyPath, content)
	if err != nil {
		return false, err
	}
	if published {
		_ = restrictTokenFilePermissions(keyPath)
	}
	return published, nil
}

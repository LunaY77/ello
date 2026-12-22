package app

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/LunaY77/ello/server/pkg/safefs"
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
// master key at keyPath using server/pkg/safefs for ancestor symlink/NTFS-
// junction protection, os.OpenRoot-confined reads, concurrent cold-start
// convergence, and fail-closed owner-only permissions (0600 on Unix; protected
// user-SID DACL on Windows). When keyPath is empty (pure in-memory mode), it
// generates and returns an explicit 32-byte random key.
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

	content := []byte(hex.EncodeToString(generated) + "\n")
	published, err := safefs.WriteSecretFileExclusive(trimmed, content)
	if err != nil {
		return nil, fmt.Errorf("publish connector.key: %w", err)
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
	raw, found, err := readConfinedSecretFile(keyPath, "connector.key", maxConnectorKeyFileSize)
	if err != nil || !found {
		return nil, found, err
	}
	decoded, err := decodeConnectorMasterKey(raw)
	if err != nil {
		return nil, false, fmt.Errorf("invalid existing connector.key: %w", err)
	}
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

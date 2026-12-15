package auth

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// ServerIdentity holds the persistent Ed25519 keypair, server_id, and 32-byte
// server_pepper used for device token HMAC hashing and pairing challenge signing.
type ServerIdentity struct {
	ServerID          string
	ServerName        string
	ServerPepper      []byte
	PrivateKey        ed25519.PrivateKey
	PublicKeyBytes    []byte
	ServerPublicKey   string
	ServerFingerprint string
	CreatedAt         string
}

// SignPairingExchange signs the canonical pairing exchange payload with the
// server's Ed25519 private key and returns an unpadded base64url signature.
func (id *ServerIdentity) SignPairingExchange(challenge, deviceID, codeSHA256Hex string) string {
	msg := BuildPairingExchangeMessage(challenge, id.ServerID, deviceID, codeSHA256Hex)
	sig := ed25519.Sign(id.PrivateKey, msg)
	return B64URLEncodeNoPad(sig)
}

// VerifyPairingExchangeSignature verifies both that SHA-256(serverPublicKey)[:8]
// equals expectedFingerprint and that challengeSignature is a valid Ed25519
// signature over pairing_exchange_v1|<challenge>|<server_id>|<device_id>|<sha256_hex(code)>.
func VerifyPairingExchangeSignature(
	serverPublicKey string,
	expectedFingerprint string,
	challenge string,
	serverID string,
	deviceID string,
	codeSHA256Hex string,
	challengeSignature string,
) bool {
	rawPub, okPub := B64URLDecodeNoPad(serverPublicKey)
	rawSig, okSig := B64URLDecodeNoPad(challengeSignature)
	if !okPub || len(rawPub) != ed25519.PublicKeySize || !okSig || len(rawSig) != ed25519.SignatureSize {
		return false
	}
	actualFP, err := ComputePublicKeyFingerprint(rawPub)
	if err != nil || actualFP != expectedFingerprint {
		return false
	}
	msg := BuildPairingExchangeMessage(challenge, serverID, deviceID, codeSHA256Hex)
	return ed25519.Verify(ed25519.PublicKey(rawPub), msg, rawSig)
}

// SecretRegistrar is an optional narrow seam allowing ServerIdentityStore and
// DeviceAuthService to register high-entropy secrets with an external redactor.
type SecretRegistrar interface {
	RegisterSecret(secret string)
}

type persistedServerIdentity struct {
	Version          int    `json:"version"`
	ServerID         string `json:"server_id"`
	ServerName       string `json:"server_name"`
	ServerPepperB64  string `json:"server_pepper_b64"`
	PrivateKeyB64    string `json:"ed25519_private_key_b64"`
	PublicKeyB64     string `json:"ed25519_public_key_b64"`
	CreatedAt        string `json:"created_at"`
}

// ServerIdentityStore lazily loads or atomically creates the persistent Ed25519
// server identity JSON file with symlink/junction protection and exclusive
// first-boot publication.
type ServerIdentityStore struct {
	path               string
	serverNameOverride string
	registrar          SecretRegistrar
	nowFunc            func() time.Time

	mu     sync.Mutex
	cached *ServerIdentity
}

// NewServerIdentityStore creates a ServerIdentityStore backed by path.
func NewServerIdentityStore(path, serverName string, registrar SecretRegistrar) *ServerIdentityStore {
	return &ServerIdentityStore{
		path:               path,
		serverNameOverride: strings.TrimSpace(serverName),
		registrar:          registrar,
		nowFunc:            func() time.Time { return time.Now().UTC() },
	}
}

// Path returns the configured identity file path.
func (s *ServerIdentityStore) Path() string {
	return s.path
}

// LoadOrCreate idempotently loads the persisted ServerIdentity or exclusively
// generates and atomically publishes one on first boot without overwriting a
// concurrent winner.
func (s *ServerIdentityStore) LoadOrCreate() (*ServerIdentity, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.cached != nil {
		return s.cached, nil
	}
	if err := validateIdentityFilePath(s.path); err != nil {
		return nil, err
	}
	if err := assertSafeParentDirChain(filepath.Dir(s.path)); err != nil {
		return nil, err
	}

	fi, err := os.Lstat(s.path)
	if err == nil {
		id, pepperB64, privB64, readErr := s.readExisting(fi)
		if readErr != nil {
			return nil, readErr
		}
		s.registerSecrets(pepperB64, privB64)
		s.cached = id
		return id, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("lstat server identity path: %w", err)
	}

	id, pepperB64, privB64, genErr := s.generateAndPersist()
	if genErr != nil {
		return nil, genErr
	}
	s.registerSecrets(pepperB64, privB64)
	s.cached = id
	return id, nil
}

func (s *ServerIdentityStore) registerSecrets(pepperB64, privB64 string) {
	if s.registrar == nil {
		return
	}
	s.registrar.RegisterSecret(pepperB64)
	s.registrar.RegisterSecret(privB64)
}

func (s *ServerIdentityStore) readExisting(fi os.FileInfo) (*ServerIdentity, string, string, error) {
	parent := filepath.Dir(s.path)
	if err := assertSafeParentDirChain(parent); err != nil {
		return nil, "", "", err
	}
	if err := assertSafeRegularFile(s.path, fi); err != nil {
		return nil, "", "", err
	}
	_ = tightenExistingFilePermissions(s.path, fi)
	root, err := os.OpenRoot(parent)
	if err != nil {
		return nil, "", "", fmt.Errorf("open identity directory root: %w", err)
	}
	defer func() {
		_ = root.Close()
	}()
	raw, err := root.ReadFile(filepath.Base(s.path))
	if err != nil {
		return nil, "", "", fmt.Errorf("read server identity: %w", err)
	}
	return s.parseIdentity(raw)
}

func (s *ServerIdentityStore) parseIdentity(raw []byte) (*ServerIdentity, string, string, error) {
	var data persistedServerIdentity
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, "", "", fmt.Errorf("parse server_identity.json: %w", err)
	}
	serverID := strings.TrimSpace(data.ServerID)
	serverName := s.serverNameOverride
	if serverName == "" {
		serverName = strings.TrimSpace(data.ServerName)
	}
	if serverName == "" {
		serverName = defaultServerName()
	}
	pepperB64 := strings.TrimSpace(data.ServerPepperB64)
	privB64 := strings.TrimSpace(data.PrivateKeyB64)
	createdAt := strings.TrimSpace(data.CreatedAt)
	if createdAt == "" {
		createdAt = FormatUTCISO(s.nowFunc())
	}

	pepper, okPepper := B64URLDecodeNoPad(pepperB64)
	privSeed, okPriv := B64URLDecodeNoPad(privB64)
	if serverID == "" || !okPepper || len(pepper) != 32 {
		return nil, "", "", errors.New("corrupted server_identity.json: invalid server_id or server_pepper")
	}
	if !okPriv || len(privSeed) != ed25519.SeedSize {
		return nil, "", "", errors.New("corrupted server_identity.json: invalid Ed25519 private key")
	}

	privKey := ed25519.NewKeyFromSeed(privSeed)
	pubBytes := append([]byte(nil), privKey[ed25519.SeedSize:]...)
	pubB64 := B64URLEncodeNoPad(pubBytes)
	fp, err := ComputePublicKeyFingerprint(pubBytes)
	if err != nil {
		return nil, "", "", err
	}

	return &ServerIdentity{
		ServerID:          serverID,
		ServerName:        serverName,
		ServerPepper:      pepper,
		PrivateKey:        privKey,
		PublicKeyBytes:    pubBytes,
		ServerPublicKey:   pubB64,
		ServerFingerprint: fp,
		CreatedAt:         createdAt,
	}, pepperB64, privB64, nil
}

func (s *ServerIdentityStore) generateAndPersist() (*ServerIdentity, string, string, error) {
	now := s.nowFunc()
	serverID := GenerateIDAt(IDPrefixServer, now)
	serverName := s.serverNameOverride
	if serverName == "" {
		serverName = defaultServerName()
	}
	pepper := make([]byte, 32)
	if _, err := rand.Read(pepper); err != nil {
		return nil, "", "", fmt.Errorf("generate server_pepper: %w", err)
	}
	pepperB64 := B64URLEncodeNoPad(pepper)

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, "", "", fmt.Errorf("generate ed25519 identity: %w", err)
	}
	privB64 := B64URLEncodeNoPad(priv.Seed())
	pubBytes := append([]byte(nil), pub...)
	pubB64 := B64URLEncodeNoPad(pubBytes)
	fp, err := ComputePublicKeyFingerprint(pubBytes)
	if err != nil {
		return nil, "", "", err
	}
	createdAt := FormatUTCISO(now)

	payload := persistedServerIdentity{
		Version:         1,
		ServerID:        serverID,
		ServerName:      serverName,
		ServerPepperB64: pepperB64,
		PrivateKeyB64:   privB64,
		PublicKeyB64:    pubB64,
		CreatedAt:       createdAt,
	}
	serialized, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return nil, "", "", fmt.Errorf("marshal server_identity.json: %w", err)
	}
	serialized = append(serialized, '\n')

	published, err := writeSecretFileExclusive(s.path, serialized)
	if err != nil {
		return nil, "", "", err
	}
	if !published {
		fi, statErr := os.Lstat(s.path)
		if statErr != nil {
			return nil, "", "", fmt.Errorf("lstat concurrent server identity: %w", statErr)
		}
		return s.readExisting(fi)
	}

	return &ServerIdentity{
		ServerID:          serverID,
		ServerName:        serverName,
		ServerPepper:      pepper,
		PrivateKey:        priv,
		PublicKeyBytes:    pubBytes,
		ServerPublicKey:   pubB64,
		ServerFingerprint: fp,
		CreatedAt:         createdAt,
	}, pepperB64, privB64, nil
}

func defaultServerName() string {
	host, err := os.Hostname()
	if err != nil || strings.TrimSpace(host) == "" {
		return "ello-server"
	}
	return strings.TrimSpace(host)
}

func validateIdentityFilePath(path string) error {
	cleaned := strings.TrimSpace(path)
	if cleaned == "" {
		return errors.New("server identity path must not be empty")
	}
	if strings.HasPrefix(cleaned, `\\?\`) || strings.HasPrefix(cleaned, `\\.\`) {
		return fmt.Errorf("extended device prefix is forbidden for identity path: %s", path)
	}
	base := filepath.Base(cleaned)
	if strings.Contains(base, ":") {
		return fmt.Errorf("NTFS alternate data stream is forbidden for identity path: %s", path)
	}
	if strings.HasSuffix(base, ".") || strings.HasSuffix(base, " ") {
		return fmt.Errorf("trailing dot or space is forbidden for identity path: %s", path)
	}
	if isWindowsReservedDeviceName(base) {
		return fmt.Errorf("reserved Windows device name is forbidden for identity path: %s", path)
	}
	return nil
}

func isWindowsReservedDeviceName(base string) bool {
	stem := base
	if idx := strings.IndexByte(stem, '.'); idx >= 0 {
		stem = stem[:idx]
	}
	upper := strings.ToUpper(strings.TrimSpace(stem))
	switch upper {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	default:
		return false
	}
}

// assertSafeParentDirChain walks existing ancestors of parent upward and
// rejects any symlink, NTFS Directory Junction, or non-directory ancestor so
// neither reads nor writes can be redirected through a reparse point.
func assertSafeParentDirChain(parent string) error {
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
			return fmt.Errorf("lstat identity parent directory %s: %w", cur, err)
		}
		if err := assertNotReparseOrSymlink(cur, fi); err != nil {
			return err
		}
		if !fi.IsDir() {
			return fmt.Errorf("identity parent path is not a directory: %s", cur)
		}
		cur = next
	}
	return nil
}

func writeSecretFileExclusive(dst string, content []byte) (bool, error) {
	parent := filepath.Dir(dst)
	if err := assertSafeParentDirChain(parent); err != nil {
		return false, err
	}
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return false, fmt.Errorf("create identity parent directory: %w", err)
	}
	if err := assertSafeParentDirChain(parent); err != nil {
		return false, err
	}
	if fi, err := os.Lstat(dst); err == nil {
		if err := assertSafeRegularFile(dst, fi); err != nil {
			return false, err
		}
		return false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("lstat destination before write: %w", err)
	}

	tmpPath, err := writeTempSecretFile(parent, filepath.Base(dst), content)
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
		_ = restrictSecretFilePermissions(dst)
	}
	return published, nil
}

func writeTempSecretFile(dir, baseName string, content []byte) (string, error) {
	f, err := os.CreateTemp(dir, "."+baseName+".*.tmp")
	if err != nil {
		return "", fmt.Errorf("create temp secret file: %w", err)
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
		return "", fmt.Errorf("write temp secret file: %w", err)
	}
	if err := f.Sync(); err != nil {
		return "", fmt.Errorf("fsync temp secret file: %w", err)
	}
	if err := f.Close(); err != nil {
		return "", fmt.Errorf("close temp secret file: %w", err)
	}
	if err := restrictSecretFilePermissions(tmpPath); err != nil {
		return "", err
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
	// Fallback for filesystems that do not support hard links: O_CREATE|O_EXCL.
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return false, nil
		}
		return false, fmt.Errorf("open exclusive identity file: %w", err)
	}
	if _, err := f.Write(content); err != nil {
		_ = f.Close()
		_ = os.Remove(dst)
		return false, fmt.Errorf("write exclusive identity file: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(dst)
		return false, fmt.Errorf("fsync exclusive identity file: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(dst)
		return false, fmt.Errorf("close exclusive identity file: %w", err)
	}
	return true, nil
}

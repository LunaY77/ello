package core

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"sync"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	secretSettingPrefix   = "connector_secret:"
	secretEnvelopeVersion = 1
	secretGCMNonceSize    = 12
	secretKeyDomain       = "ello.connector.secret.aes256gcm.v1"

	secretEnvPrefix   = "env:"
	secretVaultPrefix = "keyring:"
)

var (
	secretEnvNameRe   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
	secretVaultKeyRe  = regexp.MustCompile(`^[A-Za-z0-9._:/-]{1,128}$`)
	forbiddenPlainKey = map[string]struct{}{
		"app_secret":         {},
		"client_secret":      {},
		"encrypt_key":        {},
		"signing_secret":     {},
		"verification_token": {},
		"access_token":       {},
		"bot_token":          {},
		"webhook_secret":     {},
		"secret":             {},
		"password":           {},
		"private_key":        {},
	}
)

type encryptedSecretEnvelope struct {
	Version   int    `json:"v"`
	Algorithm string `json:"alg"`
	NonceB64  string `json:"nonce"`
	CipherB64 string `json:"ct"`
}

// AESGCMVault encrypts connector secrets using AES-256-GCM with:
//   - a 256-bit key derived via stdlib RFC 5869 HKDF-SHA256 (crypto/hkdf) bound
//     to secretKeyDomain;
//   - a fresh CSPRNG 96-bit nonce per seal operation;
//   - the logical secret key bound as Additional Authenticated Data (AAD) so
//     ciphertext envelopes cannot be transplanted across secret keys.
//
// Security invariants:
//   - Persistent mode (db != nil) fails closed when masterKey is empty so
//     ciphertext is never written with an ephemeral key that cannot be
//     decrypted after restart.
//   - SQLite app_settings writes emit zero public Outbox events so ciphertext
//     handles never appear on SSE streams.
type AESGCMVault struct {
	gcm    cipher.AEAD
	db     *dal.DBPair
	mu     sync.RWMutex
	memEnc map[string]string
}

// NewAESGCMVault derives a 256-bit AES-GCM key from masterKey via HKDF-SHA256
// and constructs a vault backed by db (or in-memory storage when db is nil).
func NewAESGCMVault(db *dal.DBPair, masterKey []byte) (*AESGCMVault, error) {
	seed := masterKey
	if len(seed) == 0 {
		if db != nil {
			return nil, errno.ConnectorAuthError.WithMessage("Persistent connector secret vault requires a non-empty masterKey.").
				WithDiagnosis(errno.CategoryAuth, errno.StageConnectorIO, "missing_vault_master_key")
		}
		ephemeral := make([]byte, 32)
		if _, err := io.ReadFull(rand.Reader, ephemeral); err != nil {
			return nil, errno.ConnectorAuthError.WithMessage("Failed to generate ephemeral encryption key.").WithCause(err).
				WithDiagnosis(errno.CategoryInternal, errno.StageConnectorIO, "ephemeral_key_gen_failed")
		}
		seed = ephemeral
	}
	derived, err := hkdf.Key(sha256.New, seed, nil, secretKeyDomain, 32)
	if err != nil {
		return nil, errno.ConnectorAuthError.WithMessage("Failed to derive AES-256 vault key via HKDF.").WithCause(err).
			WithDiagnosis(errno.CategoryInternal, errno.StageConnectorIO, "hkdf_failed")
	}
	block, err := aes.NewCipher(derived)
	if err != nil {
		return nil, errno.ConnectorAuthError.WithMessage("Failed to initialize AES-256 cipher.").WithCause(err).
			WithDiagnosis(errno.CategoryInternal, errno.StageConnectorIO, "cipher_init_failed")
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, errno.ConnectorAuthError.WithMessage("Failed to initialize AES-GCM AEAD.").WithCause(err).
			WithDiagnosis(errno.CategoryInternal, errno.StageConnectorIO, "aead_init_failed")
	}
	return &AESGCMVault{
		gcm:    gcm,
		db:     db,
		memEnc: make(map[string]string),
	}, nil
}

func (v *AESGCMVault) seal(key, plaintext string) (string, error) {
	nonce := make([]byte, secretGCMNonceSize)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", errno.ConnectorAuthError.WithMessage("Failed to generate AES-GCM nonce.").WithCause(err).
			WithDiagnosis(errno.CategoryInternal, errno.StageConnectorIO, "nonce_gen_failed")
	}
	ct := v.gcm.Seal(nil, nonce, []byte(plaintext), []byte(key))
	env := encryptedSecretEnvelope{
		Version:   secretEnvelopeVersion,
		Algorithm: "AES-256-GCM",
		NonceB64:  base64.StdEncoding.EncodeToString(nonce),
		CipherB64: base64.StdEncoding.EncodeToString(ct),
	}
	raw, err := json.Marshal(env)
	if err != nil {
		return "", errno.ConnectorAuthError.WithMessage("Failed to encode encrypted secret envelope.").WithCause(err).
			WithDiagnosis(errno.CategoryInternal, errno.StageConnectorIO, "envelope_encode_failed")
	}
	return string(raw), nil
}

func (v *AESGCMVault) open(key, encoded string) (string, error) {
	var env encryptedSecretEnvelope
	if err := json.Unmarshal([]byte(encoded), &env); err != nil {
		return "", errno.ConnectorAuthError.WithMessage("Stored connector secret envelope is malformed.").WithCause(err).
			WithDiagnosis(errno.CategoryAuth, errno.StageConnectorIO, "secret_envelope_malformed")
	}
	if env.Version != secretEnvelopeVersion || env.Algorithm != "AES-256-GCM" {
		return "", errno.ConnectorAuthError.WithMessage("Unsupported encrypted secret envelope version or algorithm.").
			WithDiagnosis(errno.CategoryAuth, errno.StageConnectorIO, "secret_envelope_unsupported")
	}
	nonce, err := base64.StdEncoding.DecodeString(env.NonceB64)
	if err != nil || len(nonce) != secretGCMNonceSize {
		return "", errno.ConnectorAuthError.WithMessage("Stored connector secret nonce is invalid.").
			WithDiagnosis(errno.CategoryAuth, errno.StageConnectorIO, "secret_nonce_invalid")
	}
	ct, err := base64.StdEncoding.DecodeString(env.CipherB64)
	if err != nil || len(ct) == 0 {
		return "", errno.ConnectorAuthError.WithMessage("Stored connector secret ciphertext is invalid.").
			WithDiagnosis(errno.CategoryAuth, errno.StageConnectorIO, "secret_ciphertext_invalid")
	}
	pt, err := v.gcm.Open(nil, nonce, ct, []byte(key))
	if err != nil {
		return "", errno.ConnectorAuthError.
			WithMessage("Failed to decrypt connector secret; key mismatch or tampered ciphertext.").
			WithCause(err).
			WithDiagnosis(errno.CategoryAuth, errno.StageConnectorIO, "secret_decrypt_failed")
	}
	return string(pt), nil
}

// Set encrypts plaintext with AES-256-GCM and stores the ciphertext envelope.
func (v *AESGCMVault) Set(ctx context.Context, key, plaintext string) error {
	sealed, err := v.seal(key, plaintext)
	if err != nil {
		return err
	}
	if v.db == nil {
		v.mu.Lock()
		v.memEnc[key] = sealed
		v.mu.Unlock()
		return nil
	}
	settingKey := secretSettingPrefix + key
	now := v.db.NowISO()
	return v.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		s := tx.AppSetting
		existing, getErr := s.WithContext(ctx).Where(s.Key.Eq(settingKey)).First()
		if getErr != nil && !errors.Is(getErr, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("lookup encrypted secret %q: %w", key, getErr)
		}
		if existing != nil {
			if _, updErr := s.WithContext(ctx).Where(s.Key.Eq(settingKey)).UpdateSimple(
				s.ValueJSON.Value(sealed),
				s.Revision.Value(existing.Revision+1),
				s.UpdatedAt.Value(now),
			); updErr != nil {
				return nil, fmt.Errorf("update encrypted secret %q: %w", key, updErr)
			}
			return nil, nil
		}
		if createErr := s.WithContext(ctx).Create(&model.AppSetting{
			Key:       settingKey,
			ValueJSON: sealed,
			Revision:  1,
			UpdatedAt: now,
		}); createErr != nil {
			return nil, fmt.Errorf("insert encrypted secret %q: %w", key, createErr)
		}
		return nil, nil
	})
}

// Get fetches and decrypts the stored secret for key.
func (v *AESGCMVault) Get(ctx context.Context, key string) (string, bool, error) {
	var sealed string
	if v.db == nil {
		v.mu.RLock()
		raw, ok := v.memEnc[key]
		v.mu.RUnlock()
		if !ok {
			return "", false, nil
		}
		sealed = raw
	} else {
		s := v.db.ReaderQuery.AppSetting
		row, err := s.WithContext(ctx).Where(s.Key.Eq(secretSettingPrefix + key)).First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return "", false, nil
			}
			return "", false, fmt.Errorf("load encrypted secret %q: %w", key, err)
		}
		sealed = row.ValueJSON
	}
	pt, err := v.open(key, sealed)
	if err != nil {
		return "", false, err
	}
	return pt, true, nil
}

// Delete removes the stored encrypted secret for key.
func (v *AESGCMVault) Delete(ctx context.Context, key string) (bool, error) {
	if v.db == nil {
		v.mu.Lock()
		_, existed := v.memEnc[key]
		delete(v.memEnc, key)
		v.mu.Unlock()
		return existed, nil
	}
	var removed bool
	err := v.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		s := tx.AppSetting
		res, delErr := s.WithContext(ctx).Where(s.Key.Eq(secretSettingPrefix + key)).Delete()
		if delErr != nil {
			return nil, fmt.Errorf("delete encrypted secret %q: %w", key, delErr)
		}
		removed = res.RowsAffected > 0
		return nil, nil
	})
	return removed, err
}

// ClassifySecretSource identifies the source type of a secret_ref handle.
func ClassifySecretSource(secretRef *string) SecretSource {
	if secretRef == nil || *secretRef == "" {
		return SecretSourceNone
	}
	raw := *secretRef
	if strings.HasPrefix(raw, secretVaultPrefix) && secretVaultKeyRe.MatchString(raw[len(secretVaultPrefix):]) {
		return SecretSourceVault
	}
	if strings.HasPrefix(raw, secretEnvPrefix) && secretEnvNameRe.MatchString(raw[len(secretEnvPrefix):]) {
		return SecretSourceEnv
	}
	return SecretSourceNone
}

// ValidateSecretRef verifies that secretRef conforms to env:<VAR> or keyring:<key>.
func ValidateSecretRef(secretRef string) (string, error) {
	if ClassifySecretSource(&secretRef) == SecretSourceNone {
		return "", errno.ValidationError.
			WithMessage("Invalid secret_ref format: must be 'env:<ENV_VAR>' or 'keyring:<key>'.").
			WithDetails(map[string]string{"reason": "invalid_secret_ref_format"})
	}
	return secretRef, nil
}

// HasSecretRef reports whether secretRef points to a valid credential source.
func HasSecretRef(secretRef *string) bool {
	return ClassifySecretSource(secretRef) != SecretSourceNone
}

// AssertConfigHasNoPlaintextSecrets recursively scans a connector JSON config
// object and rejects forbidden plaintext credential field names.
func AssertConfigHasNoPlaintextSecrets(raw json.RawMessage) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if trimmed[0] != '{' || !json.Valid(trimmed) {
		return errno.ValidationError.WithMessage("Connector config must be a valid JSON object.")
	}
	return scanJSONForPlaintextKeys(trimmed, 0)
}

func scanJSONForPlaintextKeys(raw json.RawMessage, depth int) error {
	if depth > 32 {
		return errno.ValidationError.WithMessage("Connector config nesting exceeds maximum depth.")
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	switch trimmed[0] {
	case '{':
		return scanJSONObjectKeys(trimmed, depth)
	case '[':
		return scanJSONArrayKeys(trimmed, depth)
	default:
		return nil
	}
}

func scanJSONObjectKeys(trimmed []byte, depth int) error {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return errno.ValidationError.WithMessage("Connector config must be a valid JSON object.")
	}
	for key, val := range obj {
		norm := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(key)), "-", "_")
		if _, banned := forbiddenPlainKey[norm]; banned {
			return errno.ValidationError.
				WithMessage(fmt.Sprintf("Plaintext secret key %q is forbidden in connector config; use write-only secret fields.", key)).
				WithDetails(map[string]string{"forbidden_key": key})
		}
		if err := scanJSONForPlaintextKeys(val, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func scanJSONArrayKeys(trimmed []byte, depth int) error {
	var arr []json.RawMessage
	if err := json.Unmarshal(trimmed, &arr); err != nil {
		return errno.ValidationError.WithMessage("Connector config array is malformed.")
	}
	for _, item := range arr {
		if err := scanJSONForPlaintextKeys(item, depth+1); err != nil {
			return err
		}
	}
	return nil
}

// VaultBackend stores and retrieves encrypted connector secrets by logical key.
type VaultBackend interface {
	Get(ctx context.Context, key string) (string, bool, error)
	Set(ctx context.Context, key, plaintext string) error
	Delete(ctx context.Context, key string) (bool, error)
}

// SecretStore manages connector secret reference persistence and runtime resolution.
type SecretStore interface {
	Put(ctx context.Context, key, plaintext string) (string, error)
	Resolve(ctx context.Context, secretRef *string) (string, bool, error)
	Delete(ctx context.Context, secretRef *string) (bool, error)
	SourceOf(secretRef *string) SecretSource
	HasSecret(secretRef *string) bool
}

// PluggableSecretStore resolves env: and keyring: secret references via an
// encrypted VaultBackend and automatically registers plaintext with SecretRegistrar.
type PluggableSecretStore struct {
	vault     VaultBackend
	envLookup func(string) (string, bool)
	registrar SecretRegistrar
}

// SecretStoreOption customizes PluggableSecretStore construction.
type SecretStoreOption func(*PluggableSecretStore)

// WithEnvLookup overrides environment variable resolution for deterministic tests.
func WithEnvLookup(fn func(string) (string, bool)) SecretStoreOption {
	return func(s *PluggableSecretStore) {
		if fn != nil {
			s.envLookup = fn
		}
	}
}

// WithStoreSecretRegistrar registers every stored or resolved plaintext secret with the redactor.
func WithStoreSecretRegistrar(reg SecretRegistrar) SecretStoreOption {
	return func(s *PluggableSecretStore) {
		s.registrar = reg
	}
}

// NewPluggableSecretStore constructs a SecretStore over vault.
func NewPluggableSecretStore(vault VaultBackend, opts ...SecretStoreOption) (*PluggableSecretStore, error) {
	if vault == nil {
		var err error
		vault, err = NewAESGCMVault(nil, nil)
		if err != nil {
			return nil, err
		}
	}
	store := &PluggableSecretStore{
		vault:     vault,
		envLookup: os.LookupEnv,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(store)
		}
	}
	return store, nil
}

func (s *PluggableSecretStore) registerSecret(plaintext string) {
	if s.registrar != nil && plaintext != "" {
		s.registrar.RegisterSecret(plaintext)
	}
}

// Put validates key and plaintext, encrypts and stores plaintext in the vault,
// registers it with the redactor, and returns a keyring:<key> handle.
func (s *PluggableSecretStore) Put(ctx context.Context, key, plaintext string) (string, error) {
	if !secretVaultKeyRe.MatchString(key) {
		return "", errno.ValidationError.
			WithMessage(fmt.Sprintf("Invalid secret vault key %q.", key)).
			WithDetails(map[string]string{"reason": "invalid_vault_key"})
	}
	if plaintext == "" {
		return "", errno.ValidationError.
			WithMessage("Secret plaintext must not be empty.").
			WithDetails(map[string]string{"reason": "empty_secret"})
	}
	if err := s.vault.Set(ctx, key, plaintext); err != nil {
		return "", err
	}
	s.registerSecret(plaintext)
	return secretVaultPrefix + key, nil
}

// Resolve dereferences env:<VAR> or keyring:<key> to plaintext at runtime.
func (s *PluggableSecretStore) Resolve(ctx context.Context, secretRef *string) (string, bool, error) {
	if secretRef == nil || *secretRef == "" {
		return "", false, nil
	}
	ref := *secretRef
	switch ClassifySecretSource(secretRef) {
	case SecretSourceEnv:
		varName := ref[len(secretEnvPrefix):]
		val, ok := s.envLookup(varName)
		if !ok || val == "" {
			return "", false, nil
		}
		s.registerSecret(val)
		return val, true, nil
	case SecretSourceVault:
		key := ref[len(secretVaultPrefix):]
		val, ok, err := s.vault.Get(ctx, key)
		if err != nil {
			return "", false, err
		}
		if !ok || val == "" {
			return "", false, nil
		}
		s.registerSecret(val)
		return val, true, nil
	default:
		return "", false, errno.ValidationError.
			WithMessage("Invalid secret_ref format: must be 'env:<ENV_VAR>' or 'keyring:<key>'.").
			WithDetails(map[string]string{"reason": "invalid_secret_ref_format"})
	}
}

// Delete removes a keyring:<key> secret from the vault; env: references are untouched.
func (s *PluggableSecretStore) Delete(ctx context.Context, secretRef *string) (bool, error) {
	if ClassifySecretSource(secretRef) != SecretSourceVault {
		return false, nil
	}
	key := (*secretRef)[len(secretVaultPrefix):]
	return s.vault.Delete(ctx, key)
}

// SourceOf classifies secretRef into keyring, env, or none.
func (s *PluggableSecretStore) SourceOf(secretRef *string) SecretSource {
	return ClassifySecretSource(secretRef)
}

// HasSecret reports whether secretRef is a valid configured credential reference.
func (s *PluggableSecretStore) HasSecret(secretRef *string) bool {
	return HasSecretRef(secretRef)
}

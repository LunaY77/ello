package connector

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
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
		return "", errno.ConnectorSecretError.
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
		return errno.ConnectorInvalidConfig.WithMessage("Connector config must be a valid JSON object.")
	}
	return scanJSONForPlaintextKeys(trimmed, 0)
}

func scanJSONForPlaintextKeys(raw json.RawMessage, depth int) error {
	if depth > 32 {
		return errno.ConnectorInvalidConfig.WithMessage("Connector config nesting exceeds maximum depth.")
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
		return errno.ConnectorInvalidConfig.WithMessage("Connector config must be a valid JSON object.")
	}
	for key, val := range obj {
		norm := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(key)), "-", "_")
		if _, banned := forbiddenPlainKey[norm]; banned {
			return errno.ConnectorSecretError.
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
		return errno.ConnectorInvalidConfig.WithMessage("Connector config array is malformed.")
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
		return "", errno.ConnectorSecretError.
			WithMessage(fmt.Sprintf("Invalid secret vault key %q.", key)).
			WithDetails(map[string]string{"reason": "invalid_vault_key"})
	}
	if plaintext == "" {
		return "", errno.ConnectorSecretError.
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
		return "", false, errno.ConnectorSecretError.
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

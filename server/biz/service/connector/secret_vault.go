package connector

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	secretKeyDomain       = "ello.connector.secret.aes256gcm.v1:"
)

type encryptedSecretEnvelope struct {
	Version   int    `json:"v"`
	Algorithm string `json:"alg"`
	NonceB64  string `json:"nonce"`
	CipherB64 string `json:"ct"`
}

// AESGCMVault encrypts connector secrets using AES-256-GCM with per-entry random
// 12-byte nonces and key-bound AAD. When db is non-nil, encrypted envelopes are
// persisted in SQLite app_settings without emitting public Outbox events; when db
// is nil, encrypted envelopes are stored in memory.
type AESGCMVault struct {
	gcm    cipher.AEAD
	db     *dal.DBPair
	mu     sync.RWMutex
	memEnc map[string]string
}

// NewAESGCMVault derives a 256-bit AES-GCM key from masterKey and constructs a
// vault backed by db (or in-memory encrypted storage when db is nil).
// Persistent mode (db != nil) fails closed when masterKey is empty to prevent
// writing ciphertext encrypted with an ephemeral key that cannot be decrypted
// after restart; pure in-memory mode (db == nil) generates a random 32-byte key.
func NewAESGCMVault(db *dal.DBPair, masterKey []byte) (*AESGCMVault, error) {
	var derived [32]byte
	if len(masterKey) == 0 {
		if db != nil {
			return nil, errno.ConnectorSecretError.WithMessage("Persistent connector secret vault requires a non-empty masterKey.")
		}
		var randomSeed [32]byte
		if _, err := io.ReadFull(rand.Reader, randomSeed[:]); err != nil {
			return nil, errno.ConnectorSecretError.WithMessage("Failed to generate ephemeral encryption key.").WithCause(err)
		}
		derived = deriveVaultKey(randomSeed[:])
	} else {
		derived = deriveVaultKey(masterKey)
	}
	block, err := aes.NewCipher(derived[:])
	if err != nil {
		return nil, errno.ConnectorSecretError.WithMessage("Failed to initialize AES-256 cipher.").WithCause(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, errno.ConnectorSecretError.WithMessage("Failed to initialize AES-GCM AEAD.").WithCause(err)
	}
	return &AESGCMVault{
		gcm:    gcm,
		db:     db,
		memEnc: make(map[string]string),
	}, nil
}

func deriveVaultKey(seed []byte) [32]byte {
	h := sha256.New()
	_, _ = h.Write([]byte(secretKeyDomain))
	_, _ = h.Write(seed)
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

func (v *AESGCMVault) seal(key, plaintext string) (string, error) {
	nonce := make([]byte, secretGCMNonceSize)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", errno.ConnectorSecretError.WithMessage("Failed to generate AES-GCM nonce.").WithCause(err)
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
		return "", errno.ConnectorSecretError.WithMessage("Failed to encode encrypted secret envelope.").WithCause(err)
	}
	return string(raw), nil
}

func (v *AESGCMVault) open(key, encoded string) (string, error) {
	var env encryptedSecretEnvelope
	if err := json.Unmarshal([]byte(encoded), &env); err != nil {
		return "", errno.ConnectorSecretError.WithMessage("Stored connector secret envelope is malformed.").WithCause(err)
	}
	if env.Version != secretEnvelopeVersion || env.Algorithm != "AES-256-GCM" {
		return "", errno.ConnectorSecretError.WithMessage("Unsupported encrypted secret envelope version or algorithm.")
	}
	nonce, err := base64.StdEncoding.DecodeString(env.NonceB64)
	if err != nil || len(nonce) != secretGCMNonceSize {
		return "", errno.ConnectorSecretError.WithMessage("Stored connector secret nonce is invalid.")
	}
	ct, err := base64.StdEncoding.DecodeString(env.CipherB64)
	if err != nil || len(ct) == 0 {
		return "", errno.ConnectorSecretError.WithMessage("Stored connector secret ciphertext is invalid.")
	}
	pt, err := v.gcm.Open(nil, nonce, ct, []byte(key))
	if err != nil {
		return "", errno.ConnectorSecretError.
			WithMessage("Failed to decrypt connector secret; key mismatch or tampered ciphertext.").
			WithCause(err)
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

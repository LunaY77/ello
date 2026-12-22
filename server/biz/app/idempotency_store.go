package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/middleware"
)

type persistedIdempotencyEnvelope struct {
	Marker      bool   `json:"__ello_idem_v1"`
	ContentType string `json:"content_type,omitempty"`
	BodyB64     string `json:"body_b64,omitempty"`
}

// IdempotencyStoreAdapter adapts SQLite IdempotencyKeyRepo to the narrow
// middleware.IdempotencyStore interface with full Content-Type and exact body
// round-trip preservation across server restarts.
type IdempotencyStoreAdapter struct {
	pair *dal.DBPair
	repo *dal.IdempotencyKeyRepo
	ttl  time.Duration
}

// NewIdempotencyStoreAdapter constructs an IdempotencyStoreAdapter backed by pair.
func NewIdempotencyStoreAdapter(pair *dal.DBPair, ttl time.Duration) *IdempotencyStoreAdapter {
	if ttl <= 0 {
		ttl = dal.DefaultIdempotencyTTL
	}
	return &IdempotencyStoreAdapter{
		pair: pair,
		repo: pair.Idempotency(),
		ttl:  ttl,
	}
}

var _ middleware.IdempotencyStore = (*IdempotencyStoreAdapter)(nil)

// Get retrieves an active (non-expired) idempotency record by key from ReaderDB.
func (a *IdempotencyStoreAdapter) Get(ctx context.Context, key string) (*middleware.IdempotencyRecord, bool, error) {
	ik := a.pair.ReaderQuery.IdempotencyKey
	row, err := ik.WithContext(ctx).Where(ik.IdemKey.Eq(key)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("get idempotency_key %q: %w", key, err)
	}
	expiresAt, parseErr := dal.ParseISO(row.ExpiresAt)
	if parseErr != nil || !expiresAt.After(a.pair.Now()) {
		return nil, false, nil
	}

	contentType, body := decodeIdempotencyPayload(row.ResponseJSON)
	return &middleware.IdempotencyRecord{
		Key:         row.IdemKey,
		Method:      row.Method,
		Route:       row.Route,
		BodySHA256:  row.RequestHash,
		StatusCode:  int(row.StatusCode),
		ContentType: contentType,
		Response:    body,
	}, true, nil
}

// Save persists record into SQLite via IdempotencyKeyRepo.Save with the
// adapter's configured retention TTL.
func (a *IdempotencyStoreAdapter) Save(ctx context.Context, record middleware.IdempotencyRecord) error {
	encoded, err := encodeIdempotencyPayload(record.ContentType, record.Response)
	if err != nil {
		return err
	}
	_, err = a.repo.Save(ctx, &model.IdempotencyKey{
		IdemKey:      record.Key,
		Method:       record.Method,
		Route:        record.Route,
		RequestHash:  record.BodySHA256,
		StatusCode:   int64(record.StatusCode),
		ResponseJSON: encoded,
	}, a.ttl)
	return err
}

// PurgeExpired removes expired rows from idempotency_keys.
func (a *IdempotencyStoreAdapter) PurgeExpired(ctx context.Context) (int64, error) {
	return a.repo.PurgeExpired(ctx)
}

func encodeIdempotencyPayload(contentType string, body []byte) (string, error) {
	env := persistedIdempotencyEnvelope{
		Marker:      true,
		ContentType: contentType,
		BodyB64:     base64.StdEncoding.EncodeToString(body),
	}
	raw, err := json.Marshal(env)
	if err != nil {
		return "", fmt.Errorf("encode idempotency payload: %w", err)
	}
	return string(raw), nil
}

func decodeIdempotencyPayload(raw string) (string, []byte) {
	var env persistedIdempotencyEnvelope
	if err := json.Unmarshal([]byte(raw), &env); err == nil && env.Marker {
		decoded, decErr := base64.StdEncoding.DecodeString(env.BodyB64)
		if decErr == nil {
			return env.ContentType, decoded
		}
	}
	return "application/json; charset=utf-8", []byte(raw)
}

package dal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// AppSettingRepo provides typed read/write/optimistic-lock access to app_settings.
type AppSettingRepo struct {
	pair *DBPair
}

// NewAppSettingRepo constructs an AppSettingRepo backed by pair.
func NewAppSettingRepo(pair *DBPair) *AppSettingRepo {
	return &AppSettingRepo{pair: pair}
}

// Get fetches a single app_settings row by key via ReaderDB.
func (r *AppSettingRepo) Get(ctx context.Context, key string) (*model.AppSetting, error) {
	s := r.pair.ReaderQuery.AppSetting
	row, err := s.WithContext(ctx).Where(s.Key.Eq(key)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("app_setting %q not found", key)).WithCause(err)
		}
		return nil, fmt.Errorf("get app_setting %q: %w", key, err)
	}
	return row, nil
}

// ListAll returns all app_settings ordered ascending by key via ReaderDB.
func (r *AppSettingRepo) ListAll(ctx context.Context) ([]*model.AppSetting, error) {
	s := r.pair.ReaderQuery.AppSetting
	rows, err := s.WithContext(ctx).Order(s.Key.Asc()).Find()
	if err != nil {
		return nil, fmt.Errorf("list app_settings: %w", err)
	}
	return rows, nil
}

// Set creates or updates an app_settings row inside WriteTx and emits a
// change_events record. When expectedRevision is non-nil, the update enforces
// optimistic locking and returns errno.RevisionConflict on mismatch or
// errno.ResourceNotFound if the key does not exist.
func (r *AppSettingRepo) Set(
	ctx context.Context,
	key string,
	valueJSON string,
	expectedRevision *int64,
) (*model.AppSetting, error) {
	if key == "" {
		return nil, errno.ValidationError.WithMessage("app_setting key must not be empty")
	}
	if !json.Valid([]byte(valueJSON)) {
		return nil, errno.ValidationError.WithMessage("app_setting value_json must be valid JSON")
	}
	now := r.pair.NowISO()
	var saved *model.AppSetting

	err := r.pair.WriteTx(ctx, func(tx *query.Query) ([]OutboxEvent, error) {
		if expectedRevision != nil {
			row, ev, lockErr := updateSettingOptimistic(ctx, tx, key, valueJSON, now, *expectedRevision)
			if lockErr != nil {
				return nil, lockErr
			}
			saved = row
			return []OutboxEvent{ev}, nil
		}
		row, ev, upsertErr := upsertSetting(ctx, tx, key, valueJSON, now)
		if upsertErr != nil {
			return nil, upsertErr
		}
		saved = row
		return []OutboxEvent{ev}, nil
	})
	if err != nil {
		return nil, err
	}
	return saved, nil
}

// Delete removes an app_settings row by key inside WriteTx and emits a deletion
// change_events record. Returns errno.ResourceNotFound if key does not exist.
func (r *AppSettingRepo) Delete(ctx context.Context, key string) error {
	return r.pair.WriteTx(ctx, func(tx *query.Query) ([]OutboxEvent, error) {
		s := tx.AppSetting
		res, err := s.WithContext(ctx).Where(s.Key.Eq(key)).Delete()
		if err != nil {
			return nil, fmt.Errorf("delete app_setting %q: %w", key, err)
		}
		if res.RowsAffected == 0 {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("app_setting %q not found", key))
		}
		return []OutboxEvent{{
			Entity:   "settings",
			Action:   ChangeActionDeleted,
			EntityID: key,
		}}, nil
	})
}

func updateSettingOptimistic(
	ctx context.Context,
	tx *query.Query,
	key, valueJSON, now string,
	expectedRevision int64,
) (*model.AppSetting, OutboxEvent, error) {
	s := tx.AppSetting
	nextRevision := expectedRevision + 1
	res, err := s.WithContext(ctx).
		Where(s.Key.Eq(key), s.Revision.Eq(expectedRevision)).
		Updates(map[string]any{
			"value_json": valueJSON,
			"revision":   nextRevision,
			"updated_at": now,
		})
	if err != nil {
		return nil, OutboxEvent{}, fmt.Errorf("optimistic update app_setting %q: %w", key, err)
	}
	if res.RowsAffected == 0 {
		existing, getErr := s.WithContext(ctx).Where(s.Key.Eq(key)).First()
		if errors.Is(getErr, gorm.ErrRecordNotFound) {
			return nil, OutboxEvent{}, errno.ResourceNotFound.WithMessage(fmt.Sprintf("app_setting %q not found", key))
		}
		if getErr != nil {
			return nil, OutboxEvent{}, fmt.Errorf("check app_setting %q revision: %w", key, getErr)
		}
		return nil, OutboxEvent{}, errno.RevisionConflict.WithDetails(map[string]string{
			"entity":            "app_setting",
			"entity_id":         key,
			"expected_revision": fmt.Sprintf("%d", expectedRevision),
			"current_revision":  fmt.Sprintf("%d", existing.Revision),
		})
	}
	row := &model.AppSetting{
		Key:       key,
		ValueJSON: valueJSON,
		Revision:  nextRevision,
		UpdatedAt: now,
	}
	rev := row.Revision
	return row, OutboxEvent{
		Entity:   "settings",
		Action:   ChangeActionUpdated,
		EntityID: key,
		Revision: &rev,
		Patch:    map[string]any{"key": key, "value": json.RawMessage(valueJSON)},
	}, nil
}

func upsertSetting(
	ctx context.Context,
	tx *query.Query,
	key, valueJSON, now string,
) (*model.AppSetting, OutboxEvent, error) {
	s := tx.AppSetting
	existing, err := s.WithContext(ctx).Where(s.Key.Eq(key)).First()
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, OutboxEvent{}, fmt.Errorf("lookup app_setting %q: %w", key, err)
	}
	if existing != nil {
		nextRev := existing.Revision + 1
		if _, updErr := s.WithContext(ctx).Where(s.Key.Eq(key)).Updates(map[string]any{
			"value_json": valueJSON,
			"revision":   nextRev,
			"updated_at": now,
		}); updErr != nil {
			return nil, OutboxEvent{}, fmt.Errorf("update app_setting %q: %w", key, updErr)
		}
		existing.ValueJSON = valueJSON
		existing.Revision = nextRev
		existing.UpdatedAt = now
		rev := nextRev
		return existing, OutboxEvent{
			Entity:   "settings",
			Action:   ChangeActionUpdated,
			EntityID: key,
			Revision: &rev,
			Patch:    map[string]any{"key": key, "value": json.RawMessage(valueJSON)},
		}, nil
	}

	row := &model.AppSetting{
		Key:       key,
		ValueJSON: valueJSON,
		Revision:  1,
		UpdatedAt: now,
	}
	if err := s.WithContext(ctx).Create(row); err != nil {
		return nil, OutboxEvent{}, fmt.Errorf("create app_setting %q: %w", key, err)
	}
	rev := row.Revision
	return row, OutboxEvent{
		Entity:   "settings",
		Action:   ChangeActionCreated,
		EntityID: key,
		Revision: &rev,
		Patch:    map[string]any{"key": key, "value": json.RawMessage(valueJSON)},
	}, nil
}

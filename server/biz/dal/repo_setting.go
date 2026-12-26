package dal

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// AppSettingRepo provides typed read access to app_settings via ReaderDB.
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
			return nil, errno.NotFound.WithMessage(fmt.Sprintf("app_setting %q not found", key)).WithCause(err)
		}
		return nil, fmt.Errorf("get app_setting %q: %w", key, err)
	}
	return row, nil
}

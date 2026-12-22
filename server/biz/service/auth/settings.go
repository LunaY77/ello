package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bytedance/sonic"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	authmodel "github.com/LunaY77/ello/server/biz/model/public/auth"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const globalSettingsKey = "global"

type persistedSettings struct {
	ContinueThreadsAfterRestart       bool    `json:"continue_threads_after_restart"`
	GhostSuggestionsEnabled           bool    `json:"ghost_suggestions_enabled"`
	SuppressNotificationsWhileFocused bool    `json:"suppress_notifications_while_focused"`
	DefaultDeliveryMode               string  `json:"default_delivery_mode"`
	NoiseReductionMode                string  `json:"noise_reduction_mode"`
	KeepAwake                         bool    `json:"keep_awake"`
	QuitHold                          bool    `json:"quit_hold"`
	StripAgentCoauthors               bool    `json:"strip_agent_coauthors"`
	FallbackModel                     *string `json:"fallback_model"`
	DefaultPermissionMode             string  `json:"default_permission_mode"`
	MaxGlobalRuns                     int32   `json:"max_global_runs"`
	MaxRunsPerBot                     int32   `json:"max_runs_per_bot"`
	MaxBackgroundRuns                 int32   `json:"max_background_runs"`
}

type settingsPatchOutbox struct {
	Key   string          `json:"key"`
	Value json.RawMessage `json:"value"`
}

// SettingsOption configures optional capabilities on SettingsService.
type SettingsOption func(*SettingsService)

// WithElloHome configures the canonical $ELLO_HOME data directory used for
// os.OpenRoot-confined host-level RULES.md reads and writes.
func WithElloHome(dir string) SettingsOption {
	return func(s *SettingsService) {
		s.elloHome = strings.TrimSpace(dir)
	}
}

// SettingsService manages GET /v1/settings, optimistic-locked PATCH /v1/settings
// over SQLite WAL via dal.DBPair, and os.OpenRoot-confined $ELLO_HOME/RULES.md
// reads and writes under strong ETag optimistic locking.
type SettingsService struct {
	db       *dal.DBPair
	nowFunc  func() time.Time
	elloHome string
	rulesMu  sync.Mutex
}

// NewSettingsService constructs a SettingsService backed by db.
func NewSettingsService(db *dal.DBPair, nowFunc func() time.Time, opts ...SettingsOption) *SettingsService {
	if nowFunc == nil {
		nowFunc = func() time.Time { return time.Now().UTC() }
	}
	s := &SettingsService{db: db, nowFunc: nowFunc}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

func defaultPersistedSettings() persistedSettings {
	return persistedSettings{
		ContinueThreadsAfterRestart:       false,
		GhostSuggestionsEnabled:           true,
		SuppressNotificationsWhileFocused: true,
		DefaultDeliveryMode:               "steer",
		NoiseReductionMode:                "balanced",
		KeepAwake:                         false,
		QuitHold:                          false,
		StripAgentCoauthors:               true,
		FallbackModel:                     nil,
		DefaultPermissionMode:             "accept_edits",
		MaxGlobalRuns:                     6,
		MaxRunsPerBot:                     3,
		MaxBackgroundRuns:                 2,
	}
}

// GetSettings retrieves global control-plane settings and revision.
func (s *SettingsService) GetSettings(ctx context.Context) (*authmodel.AppSettingsView, error) {
	if s.db == nil {
		return settingsToView(defaultPersistedSettings(), 1, nil), nil
	}
	row, err := s.db.Settings().Get(ctx, globalSettingsKey)
	if err != nil {
		if errors.Is(err, errno.ResourceNotFound) || errors.Is(err, gorm.ErrRecordNotFound) {
			return settingsToView(defaultPersistedSettings(), 1, nil), nil
		}
		return nil, fmt.Errorf("load settings: %w", err)
	}
	vals, err := decodeSettingsValue(row.ValueJSON)
	if err != nil {
		return nil, err
	}
	updatedAt := row.UpdatedAt
	return settingsToView(vals, int32(row.Revision), &updatedAt), nil
}

// PatchSettings validates constraints and applies an optimistic-locked patch
// inside a single BEGIN IMMEDIATE WriteTx with atomic change_events emission.
func (s *SettingsService) PatchSettings(
	ctx context.Context,
	req *authmodel.AppSettingsPatchRequest,
	hasFallbackField bool,
) (*authmodel.AppSettingsView, error) {
	if req == nil || req.GetExpectedRevision() < 1 {
		return nil, errno.ValidationError.WithMessage("expected_revision must be >= 1.")
	}
	if err := validateSettingsPatchRequest(req); err != nil {
		return nil, err
	}
	if s.db == nil {
		return nil, errno.ServiceUnavailable.WithMessage("Settings database is not configured.")
	}

	nowISO := FormatUTCISO(s.nowFunc())
	expectedRev := req.GetExpectedRevision()
	var savedView *authmodel.AppSettingsView

	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		view, ev, txErr := applySettingsPatchTx(ctx, tx, expectedRev, req, hasFallbackField, nowISO)
		if txErr != nil {
			return nil, txErr
		}
		savedView = view
		return []dal.OutboxEvent{ev}, nil
	})
	if err != nil {
		return nil, err
	}
	return savedView, nil
}

func applySettingsPatchTx(
	ctx context.Context,
	tx *query.Query,
	expectedRev int32,
	req *authmodel.AppSettingsPatchRequest,
	hasFallbackField bool,
	nowISO string,
) (*authmodel.AppSettingsView, dal.OutboxEvent, error) {
	tbl := tx.AppSetting
	existing, err := tbl.WithContext(ctx).Where(tbl.Key.Eq(globalSettingsKey)).First()
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, dal.OutboxEvent{}, fmt.Errorf("load app_setting %q: %w", globalSettingsKey, err)
	}

	vals := defaultPersistedSettings()
	if existing != nil {
		if existing.Revision != int64(expectedRev) {
			return nil, dal.OutboxEvent{}, settingsRevisionConflict(expectedRev, existing.Revision)
		}
		decoded, decErr := decodeSettingsValue(existing.ValueJSON)
		if decErr != nil {
			return nil, dal.OutboxEvent{}, decErr
		}
		vals = decoded
	} else if expectedRev != 1 {
		return nil, dal.OutboxEvent{}, settingsRevisionConflict(expectedRev, 1)
	}

	mergeSettingsRequest(&vals, req, hasFallbackField)
	valueJSON, err := sonic.MarshalString(vals)
	if err != nil {
		return nil, dal.OutboxEvent{}, fmt.Errorf("marshal app_settings value_json: %w", err)
	}

	nextRev := int64(expectedRev) + 1
	if existing == nil {
		row := &model.AppSetting{
			Key:       globalSettingsKey,
			ValueJSON: valueJSON,
			Revision:  nextRev,
			UpdatedAt: nowISO,
		}
		if createErr := tbl.WithContext(ctx).Create(row); createErr != nil {
			return nil, dal.OutboxEvent{}, fmt.Errorf("insert app_setting %q: %w", globalSettingsKey, createErr)
		}
	} else {
		res, updErr := tbl.WithContext(ctx).
			Where(tbl.Key.Eq(globalSettingsKey), tbl.Revision.Eq(existing.Revision)).
			Updates(&model.AppSetting{ValueJSON: valueJSON, Revision: nextRev, UpdatedAt: nowISO})
		if updErr != nil {
			return nil, dal.OutboxEvent{}, fmt.Errorf("update app_setting %q: %w", globalSettingsKey, updErr)
		}
		if res.RowsAffected == 0 {
			return nil, dal.OutboxEvent{}, settingsRevisionConflict(expectedRev, existing.Revision)
		}
	}

	updatedAt := nowISO
	return settingsToView(vals, int32(nextRev), &updatedAt), dal.OutboxEvent{
		Entity:   "settings",
		Action:   dal.ChangeActionUpdated,
		EntityID: globalSettingsKey,
		Revision: &nextRev,
		Patch:    settingsPatchOutbox{Key: globalSettingsKey, Value: json.RawMessage(valueJSON)},
	}, nil
}

func validateSettingsPatchRequest(req *authmodel.AppSettingsPatchRequest) error {
	if req.DefaultDeliveryMode != nil && *req.DefaultDeliveryMode != "steer" && *req.DefaultDeliveryMode != "queue" {
		return errno.ValidationError.WithMessage("default_delivery_mode must be 'steer' or 'queue'.")
	}
	if req.NoiseReductionMode != nil {
		switch *req.NoiseReductionMode {
		case "off", "balanced", "strict":
		default:
			return errno.ValidationError.WithMessage("noise_reduction_mode must be 'off', 'balanced', or 'strict'.")
		}
	}
	if req.DefaultPermissionMode != nil {
		switch *req.DefaultPermissionMode {
		case "ask", "accept_edits", "smart_auto", "full_access":
		default:
			return errno.ValidationError.WithMessage("default_permission_mode must be ask, accept_edits, smart_auto, or full_access.")
		}
	}
	if req.MaxGlobalRuns != nil && (*req.MaxGlobalRuns < 1 || *req.MaxGlobalRuns > 64) {
		return errno.ValidationError.WithMessage("max_global_runs must be between 1 and 64.")
	}
	if req.MaxRunsPerBot != nil && (*req.MaxRunsPerBot < 1 || *req.MaxRunsPerBot > 32) {
		return errno.ValidationError.WithMessage("max_runs_per_bot must be between 1 and 32.")
	}
	if req.MaxBackgroundRuns != nil && (*req.MaxBackgroundRuns < 1 || *req.MaxBackgroundRuns > 16) {
		return errno.ValidationError.WithMessage("max_background_runs must be between 1 and 16.")
	}
	return nil
}

func decodeSettingsValue(raw string) (persistedSettings, error) {
	vals := defaultPersistedSettings()
	if err := sonic.UnmarshalString(raw, &vals); err != nil {
		return persistedSettings{}, fmt.Errorf("decode app_settings global value_json: %w", err)
	}
	return vals, nil
}

func mergeSettingsRequest(dst *persistedSettings, req *authmodel.AppSettingsPatchRequest, hasFallbackField bool) {
	if req.ContinueThreadsAfterRestart != nil {
		dst.ContinueThreadsAfterRestart = *req.ContinueThreadsAfterRestart
	}
	if req.GhostSuggestionsEnabled != nil {
		dst.GhostSuggestionsEnabled = *req.GhostSuggestionsEnabled
	}
	if req.SuppressNotificationsWhileFocused != nil {
		dst.SuppressNotificationsWhileFocused = *req.SuppressNotificationsWhileFocused
	}
	if req.DefaultDeliveryMode != nil {
		dst.DefaultDeliveryMode = *req.DefaultDeliveryMode
	}
	if req.NoiseReductionMode != nil {
		dst.NoiseReductionMode = *req.NoiseReductionMode
	}
	if req.KeepAwake != nil {
		dst.KeepAwake = *req.KeepAwake
	}
	if req.QuitHold != nil {
		dst.QuitHold = *req.QuitHold
	}
	if req.StripAgentCoauthors != nil {
		dst.StripAgentCoauthors = *req.StripAgentCoauthors
	}
	if hasFallbackField || req.FallbackModel != nil {
		dst.FallbackModel = cloneStringPtr(req.FallbackModel)
	}
	if req.DefaultPermissionMode != nil {
		dst.DefaultPermissionMode = *req.DefaultPermissionMode
	}
	if req.MaxGlobalRuns != nil {
		dst.MaxGlobalRuns = *req.MaxGlobalRuns
	}
	if req.MaxRunsPerBot != nil {
		dst.MaxRunsPerBot = *req.MaxRunsPerBot
	}
	if req.MaxBackgroundRuns != nil {
		dst.MaxBackgroundRuns = *req.MaxBackgroundRuns
	}
}

func settingsRevisionConflict(expected int32, current int64) error {
	return errno.RevisionConflict.
		WithMessage("app_settings 'global' revision conflict.").
		WithDetails(map[string]string{
			"entity":            "app_settings",
			"entity_id":         globalSettingsKey,
			"expected_revision": strconv.FormatInt(int64(expected), 10),
			"current_revision":  strconv.FormatInt(current, 10),
		})
}

func settingsToView(vals persistedSettings, revision int32, updatedAt *string) *authmodel.AppSettingsView {
	return &authmodel.AppSettingsView{
		ContinueThreadsAfterRestart:       vals.ContinueThreadsAfterRestart,
		GhostSuggestionsEnabled:           vals.GhostSuggestionsEnabled,
		SuppressNotificationsWhileFocused: vals.SuppressNotificationsWhileFocused,
		DefaultDeliveryMode:               vals.DefaultDeliveryMode,
		NoiseReductionMode:                vals.NoiseReductionMode,
		KeepAwake:                         vals.KeepAwake,
		QuitHold:                          vals.QuitHold,
		StripAgentCoauthors:               vals.StripAgentCoauthors,
		FallbackModel:                     cloneStringPtr(vals.FallbackModel),
		DefaultPermissionMode:             vals.DefaultPermissionMode,
		MaxGlobalRuns:                     vals.MaxGlobalRuns,
		MaxRunsPerBot:                     vals.MaxRunsPerBot,
		MaxBackgroundRuns:                 vals.MaxBackgroundRuns,
		Revision:                          revision,
		UpdatedAt:                         cloneStringPtr(updatedAt),
	}
}

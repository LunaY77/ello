package auth

import (
	"context"
	"fmt"
	"time"

	authmodel "github.com/LunaY77/ello/server/biz/model/public/auth"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// SettingsService manages GET /v1/settings and optimistic-locked PATCH /v1/settings.
type SettingsService struct {
	store         SettingsStore
	changes       ChangeEventStore
	nowFunc       func() time.Time
	onChangeEvent func(rec ChangeEventRecord)
}

// NewSettingsService constructs a SettingsService over narrow store seams.
func NewSettingsService(store SettingsStore, changes ChangeEventStore, nowFunc func() time.Time, onChange func(ChangeEventRecord)) *SettingsService {
	if nowFunc == nil {
		nowFunc = func() time.Time { return time.Now().UTC() }
	}
	return &SettingsService{
		store:         store,
		changes:       changes,
		nowFunc:       nowFunc,
		onChangeEvent: onChange,
	}
}

// GetSettings retrieves global control-plane settings and revision.
func (s *SettingsService) GetSettings(ctx context.Context) (*authmodel.AppSettingsView, error) {
	if s.store == nil {
		return snapshotToSettingsView(DefaultAppSettingsSnapshot()), nil
	}
	snap, err := s.store.GetSettings(ctx)
	if err != nil {
		return nil, fmt.Errorf("load settings: %w", err)
	}
	return snapshotToSettingsView(snap), nil
}

// PatchSettings validates constraints and applies an optimistic-locked patch.
func (s *SettingsService) PatchSettings(ctx context.Context, req *authmodel.AppSettingsPatchRequest, hasFallbackField bool) (*authmodel.AppSettingsView, error) {
	if req == nil || req.GetExpectedRevision() < 1 {
		return nil, errno.ValidationError.WithMessage("expected_revision must be >= 1.")
	}
	patch, err := validateSettingsPatch(req, hasFallbackField)
	if err != nil {
		return nil, err
	}
	if s.store == nil {
		return nil, errno.ServiceUnavailable.WithMessage("Settings store is not configured.")
	}

	nowISO := FormatUTCISO(s.nowFunc())
	updated, err := s.store.PatchSettings(ctx, req.GetExpectedRevision(), patch, nowISO)
	if err != nil {
		return nil, err
	}

	if s.changes != nil {
		rev := updated.Revision
		ev, appendErr := s.changes.AppendChangeEvent(ctx, "settings", "updated", "global", &rev, map[string]string{}, map[string]string{}, nowISO)
		if appendErr == nil && s.onChangeEvent != nil {
			s.onChangeEvent(ev)
		}
	}
	return snapshotToSettingsView(updated), nil
}

func validateSettingsPatch(req *authmodel.AppSettingsPatchRequest, hasFallbackField bool) (SettingsPatch, error) {
	if req.DefaultDeliveryMode != nil && *req.DefaultDeliveryMode != "steer" && *req.DefaultDeliveryMode != "queue" {
		return SettingsPatch{}, errno.ValidationError.WithMessage("default_delivery_mode must be 'steer' or 'queue'.")
	}
	if req.NoiseReductionMode != nil {
		switch *req.NoiseReductionMode {
		case "off", "balanced", "strict":
		default:
			return SettingsPatch{}, errno.ValidationError.WithMessage("noise_reduction_mode must be 'off', 'balanced', or 'strict'.")
		}
	}
	if req.DefaultPermissionMode != nil {
		switch *req.DefaultPermissionMode {
		case "ask", "accept_edits", "smart_auto", "full_access":
		default:
			return SettingsPatch{}, errno.ValidationError.WithMessage("default_permission_mode must be ask, accept_edits, smart_auto, or full_access.")
		}
	}
	if req.MaxGlobalRuns != nil && (*req.MaxGlobalRuns < 1 || *req.MaxGlobalRuns > 64) {
		return SettingsPatch{}, errno.ValidationError.WithMessage("max_global_runs must be between 1 and 64.")
	}
	if req.MaxRunsPerBot != nil && (*req.MaxRunsPerBot < 1 || *req.MaxRunsPerBot > 32) {
		return SettingsPatch{}, errno.ValidationError.WithMessage("max_runs_per_bot must be between 1 and 32.")
	}
	if req.MaxBackgroundRuns != nil && (*req.MaxBackgroundRuns < 1 || *req.MaxBackgroundRuns > 16) {
		return SettingsPatch{}, errno.ValidationError.WithMessage("max_background_runs must be between 1 and 16.")
	}
	return SettingsPatch{
		ContinueThreadsAfterRestart:       req.ContinueThreadsAfterRestart,
		GhostSuggestionsEnabled:           req.GhostSuggestionsEnabled,
		SuppressNotificationsWhileFocused: req.SuppressNotificationsWhileFocused,
		DefaultDeliveryMode:               req.DefaultDeliveryMode,
		NoiseReductionMode:                req.NoiseReductionMode,
		KeepAwake:                         req.KeepAwake,
		QuitHold:                          req.QuitHold,
		StripAgentCoauthors:               req.StripAgentCoauthors,
		HasFallbackModel:                  hasFallbackField || req.FallbackModel != nil,
		FallbackModel:                     req.FallbackModel,
		DefaultPermissionMode:             req.DefaultPermissionMode,
		MaxGlobalRuns:                     req.MaxGlobalRuns,
		MaxRunsPerBot:                     req.MaxRunsPerBot,
		MaxBackgroundRuns:                 req.MaxBackgroundRuns,
	}, nil
}

func snapshotToSettingsView(snap *AppSettingsSnapshot) *authmodel.AppSettingsView {
	if snap == nil {
		snap = DefaultAppSettingsSnapshot()
	}
	return &authmodel.AppSettingsView{
		ContinueThreadsAfterRestart:       snap.ContinueThreadsAfterRestart,
		GhostSuggestionsEnabled:           snap.GhostSuggestionsEnabled,
		SuppressNotificationsWhileFocused: snap.SuppressNotificationsWhileFocused,
		DefaultDeliveryMode:               snap.DefaultDeliveryMode,
		NoiseReductionMode:                snap.NoiseReductionMode,
		KeepAwake:                         snap.KeepAwake,
		QuitHold:                          snap.QuitHold,
		StripAgentCoauthors:               snap.StripAgentCoauthors,
		FallbackModel:                     cloneStringPtr(snap.FallbackModel),
		DefaultPermissionMode:             snap.DefaultPermissionMode,
		MaxGlobalRuns:                     snap.MaxGlobalRuns,
		MaxRunsPerBot:                     snap.MaxRunsPerBot,
		MaxBackgroundRuns:                 snap.MaxBackgroundRuns,
		Revision:                          snap.Revision,
		UpdatedAt:                         cloneStringPtr(snap.UpdatedAt),
	}
}

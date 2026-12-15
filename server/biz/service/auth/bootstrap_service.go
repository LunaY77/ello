package auth

import (
	"context"
	"time"

	authmodel "github.com/LunaY77/ello/server/biz/model/public/auth"
	"github.com/LunaY77/ello/server/biz/mw"
)

// BootstrapService implements GET /v1/health and GET /v1/bootstrap using
// narrow read-only seams.
type BootstrapService struct {
	version      string
	provider     BootstrapProvider
	settings     *SettingsService
	drainChecker mw.DrainChecker
	nowFunc      func() time.Time
}

// NewBootstrapService constructs a BootstrapService.
func NewBootstrapService(
	version string,
	provider BootstrapProvider,
	settings *SettingsService,
	drainChecker mw.DrainChecker,
	nowFunc func() time.Time,
) *BootstrapService {
	if version == "" {
		version = "0.1.0"
	}
	if nowFunc == nil {
		nowFunc = func() time.Time { return time.Now().UTC() }
	}
	return &BootstrapService{
		version:      version,
		provider:     provider,
		settings:     settings,
		drainChecker: drainChecker,
		nowFunc:      nowFunc,
	}
}

func defaultObservabilitySummary() *authmodel.BootstrapObservabilitySummary {
	return &authmodel.BootstrapObservabilitySummary{
		Enabled:            false,
		Exporter:           "none",
		ContentPolicy:      "metadata",
		LangfuseConfigured: false,
		ExportedSpans:      0,
		FailedExports:      0,
	}
}

// GetHealth aggregates daemon liveness, DB probe health, active runs,
// connected connectors, desktop host state, and observability summary.
func (s *BootstrapService) GetHealth(ctx context.Context) (*authmodel.HealthResponse, error) {
	draining := s.drainChecker != nil && s.drainChecker.IsDraining()
	probe := HealthProbe{DBOK: true}
	if s.provider != nil {
		probe = s.provider.ProbeHealth(ctx)
	}
	status := "ok"
	if draining {
		status = "draining"
	} else if !probe.DBOK {
		status = "degraded"
	}
	return &authmodel.HealthResponse{
		Status:              status,
		ApiSchemaVersion:    2,
		Version:             s.version,
		ServerTime:          FormatUTCISO(s.nowFunc()),
		Draining:            draining,
		DbOk:                probe.DBOK,
		ActiveRuns:          probe.ActiveRuns,
		ConnectorsConnected: probe.ConnectorsConnected,
		DesktopHostOnline:   probe.DesktopHostOnline,
		Observability:       defaultObservabilitySummary(),
	}, nil
}

// GetBootstrap returns the lightweight first-screen control-plane snapshot.
func (s *BootstrapService) GetBootstrap(ctx context.Context) (*authmodel.BootstrapResponse, error) {
	settingsView := snapshotToSettingsView(DefaultAppSettingsSnapshot())
	if s.settings != nil {
		loaded, err := s.settings.GetSettings(ctx)
		if err != nil {
			return nil, err
		}
		settingsView = loaded
	}

	entities := BootstrapEntities{
		Bots:          []*authmodel.BootstrapBotSummary{},
		BotFolders:    []*authmodel.BotFolderView{},
		Projects:      []*authmodel.BootstrapProjectSummary{},
		Harnesses:     []*authmodel.BootstrapHarnessSummary{},
		Observability: defaultObservabilitySummary(),
	}
	if s.provider != nil {
		loaded, err := s.provider.LoadBootstrapEntities(ctx)
		if err != nil {
			return nil, err
		}
		entities = loaded
	}
	if entities.Bots == nil {
		entities.Bots = []*authmodel.BootstrapBotSummary{}
	}
	if entities.BotFolders == nil {
		entities.BotFolders = []*authmodel.BotFolderView{}
	}
	if entities.Projects == nil {
		entities.Projects = []*authmodel.BootstrapProjectSummary{}
	}
	if entities.Harnesses == nil {
		entities.Harnesses = []*authmodel.BootstrapHarnessSummary{}
	}
	if entities.Observability == nil {
		entities.Observability = defaultObservabilitySummary()
	}

	return &authmodel.BootstrapResponse{
		ApiSchemaVersion:  2,
		ServerTime:        FormatUTCISO(s.nowFunc()),
		LatestChangeSeq:   entities.LatestChangeSeq,
		Bots:              entities.Bots,
		BotFolders:        entities.BotFolders,
		Projects:          entities.Projects,
		InboxPendingCount: entities.InboxPendingCount,
		Settings:          settingsView,
		Harnesses:         entities.Harnesses,
		Observability:     entities.Observability,
	}, nil
}

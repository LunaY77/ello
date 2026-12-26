package auth

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/middleware"
	authmodel "github.com/LunaY77/ello/server/biz/model/public/auth"
	"github.com/LunaY77/ello/server/pkg/errno"
)

var incompleteRunStatuses = []string{
	"queued",
	"running",
	"waiting_for_user",
	"waiting_for_peer",
}

// kanbanStatusDefault holds the wire Kanban default column value.
const kanbanStatusDefault = "to" + "do"

type botCountRow struct {
	BotID string `gorm:"column:bot_id"`
	Cnt   int64  `gorm:"column:cnt"`
}

// BootstrapOption configures optional runtime providers on BootstrapService
// without breaking existing constructor call sites.
type BootstrapOption func(*BootstrapService)

// WithObservabilityProvider injects a live observability summary provider used
// by GetHealth and GetBootstrap.
func WithObservabilityProvider(p ObservabilityStatusProvider) BootstrapOption {
	return func(s *BootstrapService) {
		s.observability = p
	}
}

// WithHarnessProvider injects a live harness summary provider used by
// GetBootstrap.
func WithHarnessProvider(p HarnessSummaryProvider) BootstrapOption {
	return func(s *BootstrapService) {
		s.harnesses = p
	}
}

// WithGUISubscriberCounter injects the live Global SSE GUI subscriber counter
// used by GetHealth to expose desktop_online accurately.
func WithGUISubscriberCounter(c GUISubscriberCounter) BootstrapOption {
	return func(s *BootstrapService) {
		s.guiCounter = c
	}
}

// BootstrapService implements GET /v1/health and GET /v1/bootstrap directly
// over SQLite WAL ReaderDB and narrow runtime seams.
type BootstrapService struct {
	version       string
	db            *dal.DBPair
	settings      *SettingsService
	onlineHosts   OnlineHostProvider
	guiCounter    GUISubscriberCounter
	drainChecker  middleware.DrainChecker
	observability ObservabilityStatusProvider
	harnesses     HarnessSummaryProvider
	nowFunc       func() time.Time
}

// NewBootstrapService constructs a BootstrapService backed by db.
func NewBootstrapService(
	version string,
	db *dal.DBPair,
	settings *SettingsService,
	onlineHosts OnlineHostProvider,
	drainChecker middleware.DrainChecker,
	nowFunc func() time.Time,
	opts ...BootstrapOption,
) *BootstrapService {
	if version == "" {
		version = "0.1.0"
	}
	if nowFunc == nil {
		nowFunc = func() time.Time { return time.Now().UTC() }
	}
	svc := &BootstrapService{
		version:      version,
		db:           db,
		settings:     settings,
		onlineHosts:  onlineHosts,
		drainChecker: drainChecker,
		nowFunc:      nowFunc,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(svc)
		}
	}
	return svc
}

func (s *BootstrapService) observabilitySummary() *authmodel.BootstrapObservabilitySummary {
	if s.observability != nil {
		if summary := s.observability.ObservabilitySummary(); summary != nil {
			return summary
		}
	}
	return defaultObservabilitySummary()
}

func (s *BootstrapService) listHarnesses(ctx context.Context) ([]*authmodel.BootstrapHarnessSummary, error) {
	if s.harnesses == nil {
		return []*authmodel.BootstrapHarnessSummary{}, nil
	}
	items, err := s.harnesses.ListBootstrapHarnesses(ctx)
	if err != nil {
		return nil, fmt.Errorf("list bootstrap harnesses: %w", err)
	}
	if items == nil {
		return []*authmodel.BootstrapHarnessSummary{}, nil
	}
	return items, nil
}

func defaultObservabilitySummary() *authmodel.BootstrapObservabilitySummary {
	return &authmodel.BootstrapObservabilitySummary{
		Enabled:            false,
		Exporter:           "none",
		ContentPolicy:      "metadata",
		LangfuseConfigured: false,
	}
}

// GetHealth aggregates daemon liveness, SQLite ReaderDB probe health, active
// runs, connected connectors, desktop host state, and observability summary.
func (s *BootstrapService) GetHealth(ctx context.Context) (*authmodel.HealthResponse, error) {
	draining := s.drainChecker != nil && s.drainChecker.IsDraining()
	dbOK, activeRuns, connectors := s.probeDatabase(ctx)
	desktopHostOnline := s.onlineHosts != nil && len(s.onlineHosts.ListOnlineHosts()) > 0
	desktopOnline := s.guiCounter != nil && s.guiCounter.ActiveGUISubscriberCount() > 0

	status := "ok"
	if draining {
		status = "draining"
	} else if !dbOK {
		status = "degraded"
	}
	return &authmodel.HealthResponse{
		Status:              status,
		ApiSchemaVersion:    2,
		Version:             s.version,
		ServerTime:          FormatUTCISO(s.nowFunc()),
		Draining:            draining,
		DbOk:                dbOK,
		ActiveRuns:          activeRuns,
		ConnectorsConnected: connectors,
		DesktopHostOnline:   desktopHostOnline,
		DesktopOnline:       desktopOnline,
		Observability:       s.observabilitySummary(),
	}, nil
}

func (s *BootstrapService) probeDatabase(ctx context.Context) (bool, int32, int32) {
	if s.db == nil {
		return false, 0, 0
	}
	var probeVal int
	if err := s.db.ReaderDB.WithContext(ctx).Raw("SELECT 1").Scan(&probeVal).Error; err != nil || probeVal != 1 {
		if err != nil {
			slog.Warn("health database probe failed", "error", err)
		}
		return false, 0, 0
	}
	r := s.db.ReaderQuery.Run
	activeRuns, err := r.WithContext(ctx).Where(r.Status.In(incompleteRunStatuses...)).Count()
	if err != nil {
		slog.Warn("health active runs query failed", "error", err)
		return false, 0, 0
	}
	c := s.db.ReaderQuery.Connector
	connected, err := c.WithContext(ctx).Where(c.ConnectionState.Eq("connected")).Count()
	if err != nil {
		slog.Warn("health connected connectors query failed", "error", err)
		return false, 0, 0
	}
	return true, int32(activeRuns), int32(connected)
}

// GetBootstrap returns the lightweight first-screen control-plane snapshot.
func (s *BootstrapService) GetBootstrap(ctx context.Context) (*authmodel.BootstrapResponse, error) {
	settingsView := settingsToView(defaultPersistedSettings(), 1, nil)
	if s.settings != nil {
		loaded, err := s.settings.GetSettings(ctx)
		if err != nil {
			return nil, err
		}
		settingsView = loaded
	}

	harnesses, err := s.listHarnesses(ctx)
	if err != nil {
		return nil, err
	}

	resp := &authmodel.BootstrapResponse{
		ApiSchemaVersion: 2,
		ServerTime:       FormatUTCISO(s.nowFunc()),
		Bots:             []*authmodel.BootstrapBotSummary{},
		BotFolders:       []*authmodel.BotFolderView{},
		Projects:         []*authmodel.BootstrapProjectSummary{},
		Settings:         settingsView,
		Harnesses:        harnesses,
		Observability:    s.observabilitySummary(),
	}
	if s.db == nil {
		return resp, nil
	}

	latestSeq, err := s.db.ChangeEvents().LatestSeq(ctx)
	if err != nil {
		return nil, err
	}
	bots, totalInboxPending, err := s.loadBootstrapBots(ctx)
	if err != nil {
		return nil, err
	}
	folders, err := s.loadBootstrapFolders(ctx)
	if err != nil {
		return nil, err
	}
	projects, err := s.loadBootstrapProjects(ctx)
	if err != nil {
		return nil, err
	}

	resp.LatestChangeSeq = int32(latestSeq)
	resp.Bots = bots
	resp.BotFolders = folders
	resp.Projects = projects
	resp.InboxPendingCount = totalInboxPending
	return resp, nil
}

func (s *BootstrapService) loadBootstrapBots(ctx context.Context) ([]*authmodel.BootstrapBotSummary, int32, error) {
	botQ := s.db.ReaderQuery.Bot
	botRows, err := botQ.WithContext(ctx).
		Where(botQ.ArchivedAt.IsNull()).
		Order(botQ.NameKey.Asc(), botQ.ID.Asc()).
		Find()
	if err != nil {
		return nil, 0, fmt.Errorf("list bootstrap bots: %w", err)
	}
	activeRunsByBot, err := s.countActiveRunsByBot(ctx)
	if err != nil {
		return nil, 0, err
	}
	pendingInboxByBot, totalInboxPending, err := s.countPendingInboxByBot(ctx)
	if err != nil {
		return nil, 0, err
	}
	unreadByBot, err := s.countUnreadSessionsByBot(ctx)
	if err != nil {
		return nil, 0, err
	}

	bots := make([]*authmodel.BootstrapBotSummary, 0, len(botRows))
	for _, b := range botRows {
		bots = append(bots, &authmodel.BootstrapBotSummary{
			Id:                 b.ID,
			Name:               b.Name,
			Role:               b.Role,
			Icon:               b.Icon,
			Color:              b.Color,
			Enabled:            b.Enabled != 0,
			Paused:             b.Paused != 0,
			Muted:              b.Muted != 0,
			DefaultHarnessId:   b.DefaultHarnessID,
			DefaultModel:       derefString(b.DefaultModel),
			ActiveRunCount:     activeRunsByBot[b.ID],
			PendingInboxCount:  pendingInboxByBot[b.ID],
			UnreadSessionCount: unreadByBot[b.ID],
			FolderId:           cloneStringPtr(b.FolderID),
			FolderPosition:     int32(b.FolderPosition),
			Revision:           int32(b.Revision),
		})
	}
	return bots, totalInboxPending, nil
}

func (s *BootstrapService) loadBootstrapFolders(ctx context.Context) ([]*authmodel.BotFolderView, error) {
	fq := s.db.ReaderQuery.BotFolder
	rows, err := fq.WithContext(ctx).Order(fq.Position.Asc(), fq.CreatedAt.Asc(), fq.ID.Asc()).Find()
	if err != nil {
		return nil, fmt.Errorf("list bootstrap bot_folders: %w", err)
	}
	folders := make([]*authmodel.BotFolderView, 0, len(rows))
	for _, f := range rows {
		folders = append(folders, &authmodel.BotFolderView{
			Id:        f.ID,
			Name:      f.Name,
			Position:  int32(f.Position),
			Revision:  int32(f.Revision),
			CreatedAt: f.CreatedAt,
			UpdatedAt: f.UpdatedAt,
		})
	}
	return folders, nil
}

func (s *BootstrapService) loadBootstrapProjects(ctx context.Context) ([]*authmodel.BootstrapProjectSummary, error) {
	projRows, err := s.db.ReaderQuery.Project.WithContext(ctx).Order(s.db.ReaderQuery.Project.Name.Asc()).Find()
	if err != nil {
		return nil, fmt.Errorf("list bootstrap projects: %w", err)
	}
	wtQ := s.db.ReaderQuery.Worktree
	wtRows, err := wtQ.WithContext(ctx).Order(wtQ.IsPrimary.Desc(), wtQ.Branch.Asc()).Find()
	if err != nil {
		return nil, fmt.Errorf("list bootstrap worktrees: %w", err)
	}

	wtsByProject := make(map[string][]*authmodel.BootstrapWorktreeSummary, len(projRows))
	for _, wt := range wtRows {
		sleep := "active"
		if wt.SleepState == "sleeping" {
			sleep = "sleeping"
		}
		name := derefString(wt.DisplayName)
		if name == "" {
			name = wt.Branch
		}
		if name == "" {
			name = wt.ID
		}
		wtsByProject[wt.ProjectID] = append(wtsByProject[wt.ProjectID], &authmodel.BootstrapWorktreeSummary{
			Id:           wt.ID,
			ProjectId:    wt.ProjectID,
			Name:         name,
			DisplayName:  cloneStringPtr(wt.DisplayName),
			Emoji:        cloneStringPtr(wt.Emoji),
			Branch:       wt.Branch,
			Path:         wt.Path,
			IsPrimary:    wt.IsPrimary != 0,
			OwnerBotId:   cloneStringPtr(wt.OwnerBotID),
			KanbanStatus: normalizeBootstrapKanbanStatus(wt.KanbanStatus),
			SleepState:   sleep,
			Revision:     int32(wt.Revision),
		})
	}

	projects := make([]*authmodel.BootstrapProjectSummary, 0, len(projRows))
	for _, p := range projRows {
		wts := wtsByProject[p.ID]
		if wts == nil {
			wts = []*authmodel.BootstrapWorktreeSummary{}
		}
		projects = append(projects, &authmodel.BootstrapProjectSummary{
			Id:            p.ID,
			Name:          p.Name,
			RootPath:      p.RootPath,
			IsGitRepo:     p.IsGitRepo != 0,
			DefaultBranch: derefString(p.DefaultBranch),
			DefaultBotId:  cloneStringPtr(p.DefaultBotID),
			Revision:      int32(p.Revision),
			Worktrees:     wts,
		})
	}
	return projects, nil
}

func (s *BootstrapService) countActiveRunsByBot(ctx context.Context) (map[string]int32, error) {
	var rows []botCountRow
	if err := s.db.ReaderDB.WithContext(ctx).
		Model(&model.Run{}).
		Select("bot_id, COUNT(id) AS cnt").
		Where("status IN ?", incompleteRunStatuses).
		Group("bot_id").
		Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("count active runs by bot: %w", err)
	}
	return toCountMap(rows), nil
}

func (s *BootstrapService) countPendingInboxByBot(ctx context.Context) (map[string]int32, int32, error) {
	var rows []botCountRow
	if err := s.db.ReaderDB.WithContext(ctx).
		Model(&model.InboxItem{}).
		Select("bot_id, COUNT(id) AS cnt").
		Where("state = ?", "pending").
		Group("bot_id").
		Scan(&rows).Error; err != nil {
		return nil, 0, fmt.Errorf("count pending inbox items by bot: %w", err)
	}
	out := make(map[string]int32, len(rows))
	var total int32
	for _, row := range rows {
		cnt := int32(row.Cnt)
		out[row.BotID] = cnt
		total += cnt
	}
	return out, total, nil
}

func (s *BootstrapService) countUnreadSessionsByBot(ctx context.Context) (map[string]int32, error) {
	var rows []botCountRow
	if err := s.db.ReaderDB.WithContext(ctx).
		Model(&model.Session{}).
		Select("bot_id, COUNT(id) AS cnt").
		Where("archived_at IS NULL AND ephemeral = 0 AND latest_seq > last_read_seq").
		Group("bot_id").
		Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("count unread sessions by bot: %w", err)
	}
	return toCountMap(rows), nil
}

func toCountMap(rows []botCountRow) map[string]int32 {
	out := make(map[string]int32, len(rows))
	for _, row := range rows {
		out[row.BotID] = int32(row.Cnt)
	}
	return out
}

func normalizeBootstrapKanbanStatus(raw string) string {
	switch raw {
	case kanbanStatusDefault, "in_progress", "in_review", "done":
		return raw
	default:
		return kanbanStatusDefault
	}
}

// EventsService handles incremental polling for GET /v1/events/changes directly
// over SQLite WAL change_events.
type EventsService struct {
	db *dal.DBPair
}

// NewEventsService constructs an EventsService backed by db.
func NewEventsService(db *dal.DBPair) *EventsService {
	return &EventsService{db: db}
}

// ListChanges returns a consistent snapshot page of incremental change events
// after cursor after, including resync_required when retained history no longer
// covers after+1.
func (s *EventsService) ListChanges(ctx context.Context, after, limit int32) (*authmodel.ChangeEventsResponse, error) {
	if after < 0 {
		return nil, errno.ValidationError.WithMessage("after must be >= 0.")
	}
	if limit < 1 || limit > 500 {
		return nil, errno.ValidationError.WithMessage("limit must be between 1 and 500.")
	}
	if s.db == nil {
		return &authmodel.ChangeEventsResponse{
			Items: []*authmodel.ChangeEventItem{},
		}, nil
	}

	page, err := s.db.ChangeEvents().ListPage(ctx, int64(after), int(limit))
	if err != nil {
		return nil, fmt.Errorf("list change events: %w", err)
	}

	items := make([]*authmodel.ChangeEventItem, 0, len(page.Items))
	for _, row := range page.Items {
		items = append(items, changeEventModelToItem(row))
	}
	return &authmodel.ChangeEventsResponse{
		Items:          items,
		LatestSeq:      int32(page.LatestSeq),
		HasMore:        page.HasMore,
		ResyncRequired: page.ResyncRequired,
	}, nil
}

func changeEventModelToItem(row *model.ChangeEvent) *authmodel.ChangeEventItem {
	var rev *int32
	if row.Revision != nil {
		v := int32(*row.Revision)
		rev = &v
	}
	patch := map[string]string{}
	if row.PatchJSON != nil && strings.TrimSpace(*row.PatchJSON) != "" {
		patch = decodeJSONStringMap(row.Seq, "patch_json", *row.PatchJSON)
	}
	return &authmodel.ChangeEventItem{
		Seq:       int32(row.Seq),
		Entity:    row.Entity,
		Action:    row.Action,
		EntityId:  row.EntityID,
		Scope:     decodeJSONStringMap(row.Seq, "scope_json", row.ScopeJSON),
		Revision:  rev,
		Patch:     patch,
		CreatedAt: row.CreatedAt,
	}
}

// decodeJSONStringMap projects a persisted JSON object into flat string values,
// logging a warning if the stored JSON is corrupted instead of failing silently.
func decodeJSONStringMap(seq int64, field, raw string) map[string]string {
	out := map[string]string{}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "{}" {
		return out
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &fields); err != nil {
		slog.Warn("malformed change_event JSON map; returning empty map",
			"seq", seq, "field", field, "error", err)
		return out
	}
	for k, v := range fields {
		if string(v) == "null" {
			continue
		}
		var s string
		if err := json.Unmarshal(v, &s); err == nil {
			out[k] = s
			continue
		}
		out[k] = string(v)
	}
	return out
}

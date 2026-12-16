package bot

import (
	"context"
	"fmt"

	"github.com/LunaY77/ello/server/biz/dal/model"
)

type botHydrationMaps struct {
	grantsByBot   map[string][]ProjectGrant
	homeByBot     map[string]string
	activeRuns    map[string]int
	pendingInbox  map[string]int
	unreadSess    map[string]int
	lastActiveAt  map[string]string
	nextScheduled map[string]string
}

func (s *Service) hydrateBots(ctx context.Context, rows []*model.Bot) ([]View, error) {
	if len(rows) == 0 {
		return []View{}, nil
	}
	botIDs := make([]string, len(rows))
	for i, r := range rows {
		botIDs[i] = r.ID
	}
	maps, err := s.loadHydrationMaps(ctx, botIDs)
	if err != nil {
		return nil, err
	}
	out := make([]View, len(rows))
	for i, row := range rows {
		out[i] = assembleBotView(row, maps)
	}
	return out, nil
}

func (s *Service) loadHydrationMaps(ctx context.Context, botIDs []string) (*botHydrationMaps, error) {
	m := &botHydrationMaps{
		grantsByBot:   make(map[string][]ProjectGrant, len(botIDs)),
		homeByBot:     make(map[string]string, len(botIDs)),
		activeRuns:    make(map[string]int, len(botIDs)),
		pendingInbox:  make(map[string]int, len(botIDs)),
		unreadSess:    make(map[string]int, len(botIDs)),
		lastActiveAt:  make(map[string]string, len(botIDs)),
		nextScheduled: make(map[string]string, len(botIDs)),
	}
	if err := s.loadGrantsAndHomes(ctx, botIDs, m); err != nil {
		return nil, err
	}
	if err := s.loadRuntimeCounts(ctx, botIDs, m); err != nil {
		return nil, err
	}
	if err := s.loadActivityAndSchedule(ctx, botIDs, m); err != nil {
		return nil, err
	}
	return m, nil
}

func (s *Service) loadGrantsAndHomes(ctx context.Context, botIDs []string, m *botHydrationMaps) error {
	grants, err := s.db.ReaderQuery.BotProject.WithContext(ctx).
		Where(s.db.ReaderQuery.BotProject.BotID.In(botIDs...)).
		Order(s.db.ReaderQuery.BotProject.CreatedAt.Asc()).
		Find()
	if err != nil {
		return fmt.Errorf("hydrate bot projects: %w", err)
	}
	for _, g := range grants {
		m.grantsByBot[g.BotID] = append(m.grantsByBot[g.BotID], ProjectGrant{
			BotID:      g.BotID,
			ProjectID:  g.ProjectID,
			AccessRole: ProjectAccessRole(g.AccessRole),
			CreatedAt:  g.CreatedAt,
		})
	}
	homes, err := s.db.ReaderQuery.Session.WithContext(ctx).
		Select(s.db.ReaderQuery.Session.BotID, s.db.ReaderQuery.Session.ID).
		Where(
			s.db.ReaderQuery.Session.BotID.In(botIDs...),
			s.db.ReaderQuery.Session.SessionKind.Eq("home"),
			s.db.ReaderQuery.Session.ArchivedAt.IsNull(),
		).
		Find()
	if err != nil {
		return fmt.Errorf("hydrate home sessions: %w", err)
	}
	for _, h := range homes {
		m.homeByBot[h.BotID] = h.ID
	}
	return nil
}

type botCountRow struct {
	BotID string
	Cnt   int
}

func (s *Service) loadRuntimeCounts(ctx context.Context, botIDs []string, m *botHydrationMaps) error {
	var runCounts []botCountRow
	if err := s.db.ReaderDB.WithContext(ctx).
		Model(&model.Run{}).
		Select("bot_id, COUNT(*) AS cnt").
		Where("bot_id IN ? AND status IN ?", botIDs, []string{"running", "waiting_for_user"}).
		Group("bot_id").
		Scan(&runCounts).Error; err != nil {
		return fmt.Errorf("hydrate active runs: %w", err)
	}
	for _, r := range runCounts {
		m.activeRuns[r.BotID] = r.Cnt
	}

	var inboxCounts []botCountRow
	if err := s.db.ReaderDB.WithContext(ctx).
		Model(&model.InboxItem{}).
		Select("bot_id, COUNT(*) AS cnt").
		Where("bot_id IN ? AND state = ?", botIDs, "pending").
		Group("bot_id").
		Scan(&inboxCounts).Error; err != nil {
		return fmt.Errorf("hydrate pending inbox: %w", err)
	}
	for _, r := range inboxCounts {
		m.pendingInbox[r.BotID] = r.Cnt
	}

	var unreadCounts []botCountRow
	if err := s.db.ReaderDB.WithContext(ctx).
		Model(&model.Session{}).
		Select("bot_id, COUNT(*) AS cnt").
		Where("bot_id IN ? AND archived_at IS NULL AND ephemeral = 0 AND latest_seq > last_read_seq", botIDs).
		Group("bot_id").
		Scan(&unreadCounts).Error; err != nil {
		return fmt.Errorf("hydrate unread sessions: %w", err)
	}
	for _, r := range unreadCounts {
		m.unreadSess[r.BotID] = r.Cnt
	}
	return nil
}

type botTSRow struct {
	BotID string
	TS    *string
}

func (s *Service) loadActivityAndSchedule(ctx context.Context, botIDs []string, m *botHydrationMaps) error {
	var runAct []botTSRow
	if err := s.db.ReaderDB.WithContext(ctx).
		Model(&model.Run{}).
		Select("bot_id, MAX(COALESCE(ended_at, started_at, created_at)) AS ts").
		Where("bot_id IN ?", botIDs).
		Group("bot_id").
		Scan(&runAct).Error; err != nil {
		return fmt.Errorf("hydrate run activity: %w", err)
	}
	for _, r := range runAct {
		if r.TS != nil && *r.TS != "" {
			m.lastActiveAt[r.BotID] = *r.TS
		}
	}

	var sessAct []botTSRow
	if err := s.db.ReaderDB.WithContext(ctx).
		Model(&model.Session{}).
		Select("bot_id, MAX(updated_at) AS ts").
		Where("bot_id IN ? AND latest_seq > 0", botIDs).
		Group("bot_id").
		Scan(&sessAct).Error; err != nil {
		return fmt.Errorf("hydrate session activity: %w", err)
	}
	for _, r := range sessAct {
		if r.TS != nil && *r.TS != "" && *r.TS > m.lastActiveAt[r.BotID] {
			m.lastActiveAt[r.BotID] = *r.TS
		}
	}

	var sched []botTSRow
	if err := s.db.ReaderDB.WithContext(ctx).
		Model(&model.Workflow{}).
		Select("bot_id, MIN(next_fire_at) AS ts").
		Where("bot_id IN ? AND enabled = 1 AND next_fire_at IS NOT NULL", botIDs).
		Group("bot_id").
		Scan(&sched).Error; err != nil {
		return fmt.Errorf("hydrate workflow schedule: %w", err)
	}
	for _, r := range sched {
		if r.TS != nil && *r.TS != "" {
			m.nextScheduled[r.BotID] = *r.TS
		}
	}
	return nil
}

func assembleBotView(row *model.Bot, m *botHydrationMaps) View {
	grants := m.grantsByBot[row.ID]
	if grants == nil {
		grants = []ProjectGrant{}
	}
	projectIDs := make([]string, len(grants))
	for i, g := range grants {
		projectIDs[i] = g.ProjectID
	}

	var homeID *string
	if h, ok := m.homeByBot[row.ID]; ok {
		homeID = &h
	}
	var lastActive *string
	if ts, ok := m.lastActiveAt[row.ID]; ok && ts != "" {
		lastActive = &ts
	}
	var nextSched *string
	isSchedulable := row.Enabled != 0 && row.Paused == 0 && row.ArchivedAt == nil
	if isSchedulable {
		if ts, ok := m.nextScheduled[row.ID]; ok && ts != "" {
			nextSched = &ts
		}
	}

	return View{
		ID:                    row.ID,
		Name:                  row.Name,
		Role:                  row.Role,
		Icon:                  row.Icon,
		Color:                 row.Color,
		AvatarRef:             row.AvatarRef,
		Enabled:               row.Enabled != 0,
		Paused:                row.Paused != 0,
		Muted:                 row.Muted != 0,
		ArchivedAt:            row.ArchivedAt,
		DefaultHarnessID:      row.DefaultHarnessID,
		DefaultModel:          row.DefaultModel,
		FallbackModel:         row.FallbackModel,
		DefaultEffort:         row.DefaultEffort,
		DefaultFast:           row.DefaultFast != 0,
		DefaultPermissionMode: row.DefaultPermissionMode,
		ComputerTarget:        row.ComputerTarget,
		WhoCanAsk:             row.WhoCanAsk,
		ToolsConfig:           parseJSONStructWithDefaults(row.ToolsConfigJSON, DefaultToolsConfig()),
		AllowedSkills:         parseJSONStringSlice(row.AllowedSkillsJSON),
		PatrolConfig:          parseJSONStructWithDefaults(row.PatrolConfigJSON, DefaultPatrolConfig()),
		MemTidyConfig:         parseJSONStructWithDefaults(row.MemTidyConfigJSON, DefaultMemoryTidyConfig()),
		NotifyPrefs:           parseJSONStructWithDefaults(row.NotifyPrefsJSON, DefaultNotifyPrefs()),
		ProjectIDs:            projectIDs,
		Projects:              grants,
		FolderID:              row.FolderID,
		FolderPosition:        row.FolderPosition,
		HomeSessionID:         homeID,
		SoulRevision:          row.SoulRevision,
		Revision:              row.Revision,
		CreatedAt:             row.CreatedAt,
		UpdatedAt:             row.UpdatedAt,
		RuntimeSummary: RuntimeSummary{
			ActiveRunCount:     m.activeRuns[row.ID],
			PendingInboxCount:  m.pendingInbox[row.ID],
			UnreadSessionCount: m.unreadSess[row.ID],
			LastActiveAt:       lastActive,
			NextScheduledAt:    nextSched,
		},
	}
}

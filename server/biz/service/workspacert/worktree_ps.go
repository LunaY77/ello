package workspacert

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	defaultWorktreePsLimit = 20
	maxWorktreePsLimit     = 200
	worktreePsActiveWindow = 7 * 24 * time.Hour
)

// WorktreePsInput configures the pure-SQLite GET /v1/worktrees/ps query.
// When Scope is non-nil (RoleAgentRun), project visibility strictly enforces
// the three-tier project scope rules shared with ListVisibleProjects.
type WorktreePsInput struct {
	Project string
	All     bool
	Limit   int
	Scope   *InternalWorktreeScope
}

// WorktreePsPort summarizes one cached in-memory listening TCP socket for a worktree.
type WorktreePsPort struct {
	Port        int32   `json:"port"`
	Host        string  `json:"host"`
	PID         int32   `json:"pid"`
	ProcessName string  `json:"process_name"`
	URL         string  `json:"url"`
	TerminalID  *string `json:"terminal_id,omitempty"`
}

// WorktreePsSession summarizes one active unarchived session attached to a worktree.
type WorktreePsSession struct {
	SessionID    string `json:"session_id"`
	BotID        string `json:"bot_id"`
	BotName      string `json:"bot_name"`
	SessionKind  string `json:"session_kind"`
	Title        string `json:"title"`
	HasActiveRun bool   `json:"has_active_run"`
	UpdatedAt    string `json:"updated_at"`
}

// WorktreePsItem combines SQLite worktree, project, lease, session, and
// in-memory listening port state without touching the filesystem or Git.
type WorktreePsItem struct {
	WorktreeID     string              `json:"worktree_id"`
	ProjectID      string              `json:"project_id"`
	ProjectName    string              `json:"project_name"`
	Branch         string              `json:"branch"`
	Path           string              `json:"path"`
	DisplayName    *string             `json:"display_name,omitempty"`
	Status         string              `json:"status"`
	IsPrimary      bool                `json:"is_primary"`
	OwnerBotID     *string             `json:"owner_bot_id,omitempty"`
	OwnerBotName   *string             `json:"owner_bot_name,omitempty"`
	Active         bool                `json:"active"`
	UpdatedAt      string              `json:"updated_at"`
	ActiveLeases   []WorktreeLeaseInfo `json:"active_leases"`
	ActiveSessions []WorktreePsSession `json:"active_sessions"`
	ListeningPorts []WorktreePsPort    `json:"listening_ports"`
}

// WorktreePsResponse is returned by GET /v1/worktrees/ps.
type WorktreePsResponse struct {
	Items   []WorktreePsItem `json:"items"`
	Total   int32            `json:"total"`
	HasMore bool             `json:"has_more"`
}

// ListWorktreePs returns an overview of worktrees strictly from SQLite tables
// (worktrees, projects, worktree_leases, sessions, runs, bots) plus the
// in-memory listening ports cache. It never scans the disk or executes git.
func (s *InternalWorktreeService) ListWorktreePs(
	ctx context.Context,
	in WorktreePsInput,
) (*WorktreePsResponse, error) {
	if s == nil || s.db == nil {
		return nil, errno.ServiceUnavailable.WithMessage("Worktree service is not configured.")
	}
	limit := in.Limit
	if limit <= 0 {
		limit = defaultWorktreePsLimit
	}
	if limit > maxWorktreePsLimit {
		limit = maxWorktreePsLimit
	}

	projects, err := s.resolvePsVisibleProjects(ctx, in.Scope, strings.TrimSpace(in.Project))
	if err != nil {
		return nil, err
	}
	if len(projects) == 0 {
		return &WorktreePsResponse{
			Items:   []WorktreePsItem{},
			Total:   0,
			HasMore: false,
		}, nil
	}

	projIDs := make([]string, 0, len(projects))
	projByID := make(map[string]*model.Project, len(projects))
	for _, p := range projects {
		projIDs = append(projIDs, p.ID)
		projByID[p.ID] = p
	}

	wtRows, err := s.db.ReaderQuery.Worktree.WithContext(ctx).
		Where(s.db.ReaderQuery.Worktree.ProjectID.In(projIDs...)).
		Order(s.db.ReaderQuery.Worktree.UpdatedAt.Desc(), s.db.ReaderQuery.Worktree.ID.Asc()).
		Find()
	if err != nil {
		return nil, fmt.Errorf("worktree ps load worktrees: %w", err)
	}
	if len(wtRows) == 0 {
		return &WorktreePsResponse{
			Items:   []WorktreePsItem{},
			Total:   0,
			HasMore: false,
		}, nil
	}

	wtIDs := make([]string, 0, len(wtRows))
	botIDSet := make(map[string]struct{})
	for _, wt := range wtRows {
		wtIDs = append(wtIDs, wt.ID)
		if wt.OwnerBotID != nil && strings.TrimSpace(*wt.OwnerBotID) != "" {
			botIDSet[*wt.OwnerBotID] = struct{}{}
		}
	}

	leasesByWT, err := s.getWorktreeLeasesBatch(ctx, wtIDs)
	if err != nil {
		return nil, err
	}
	sessByWT, sessBotIDs, err := s.loadWorktreePsSessions(ctx, wtIDs)
	if err != nil {
		return nil, err
	}
	for _, bid := range sessBotIDs {
		botIDSet[bid] = struct{}{}
	}
	botNames, err := s.loadBotNamesBatch(ctx, botIDSet)
	if err != nil {
		return nil, err
	}

	cutoffISO := s.db.Now().UTC().Add(-worktreePsActiveWindow).Format("2006-01-02T15:04:05.000Z")
	candidates := make([]WorktreePsItem, 0, len(wtRows))
	for _, wt := range wtRows {
		item := s.buildWorktreePsItem(wt, projByID[wt.ProjectID], leasesByWT[wt.ID], sessByWT[wt.ID], botNames, cutoffISO)
		if !in.All && !item.Active {
			continue
		}
		candidates = append(candidates, item)
	}

	slices.SortStableFunc(candidates, compareWorktreePsItems)

	total := int32(len(candidates))
	hasMore := len(candidates) > limit
	if hasMore {
		candidates = candidates[:limit]
	}
	return &WorktreePsResponse{
		Items:   candidates,
		Total:   total,
		HasMore: hasMore,
	}, nil
}

func (s *InternalWorktreeService) resolvePsVisibleProjects(
	ctx context.Context,
	scope *InternalWorktreeScope,
	projectFilter string,
) ([]*model.Project, error) {
	var rows []*model.Project
	p := s.db.ReaderQuery.Project

	if scope == nil {
		var err error
		rows, err = p.WithContext(ctx).
			Where(p.ArchivedAt.IsNull()).
			Order(p.UpdatedAt.Desc(), p.ID.Asc()).
			Find()
		if err != nil {
			return nil, fmt.Errorf("worktree ps load projects: %w", err)
		}
	} else {
		var err error
		rows, err = s.loadScopedProjectRows(ctx, *scope)
		if err != nil {
			return nil, err
		}
	}

	if projectFilter == "" {
		return rows, nil
	}
	filtered := make([]*model.Project, 0, len(rows))
	for _, row := range rows {
		if row.ID == projectFilter || strings.EqualFold(strings.TrimSpace(row.Name), projectFilter) {
			filtered = append(filtered, row)
		}
	}
	if len(filtered) == 0 && scope != nil {
		// Distinguish forbidden project outside AgentScope from unknown project.
		allRows, err := p.WithContext(ctx).Where(p.ArchivedAt.IsNull()).Find()
		if err == nil {
			for _, row := range allRows {
				if row.ID == projectFilter || strings.EqualFold(strings.TrimSpace(row.Name), projectFilter) {
					return nil, errno.AuthForbidden.WithMessage(
						fmt.Sprintf("Project %q is outside the authenticated run scope.", projectFilter),
					)
				}
			}
		}
	}
	return filtered, nil
}

func (s *InternalWorktreeService) loadScopedProjectRows(
	ctx context.Context,
	scope InternalWorktreeScope,
) ([]*model.Project, error) {
	p := s.db.ReaderQuery.Project
	if boundID := strings.TrimSpace(scope.ProjectID); boundID != "" {
		row, err := p.WithContext(ctx).Where(p.ID.Eq(boundID), p.ArchivedAt.IsNull()).First()
		if err != nil || row == nil {
			return nil, nil
		}
		return []*model.Project{row}, nil
	}
	grantedIDs := make([]string, 0)
	seen := make(map[string]struct{})
	if cleanBot := strings.TrimSpace(scope.BotID); cleanBot != "" {
		bp := s.db.ReaderQuery.BotProject
		grants, err := bp.WithContext(ctx).Where(bp.BotID.Eq(cleanBot)).Find()
		if err != nil {
			return nil, fmt.Errorf("worktree ps load bot_projects: %w", err)
		}
		for _, g := range grants {
			if _, dup := seen[g.ProjectID]; !dup {
				seen[g.ProjectID] = struct{}{}
				grantedIDs = append(grantedIDs, g.ProjectID)
			}
		}
		defProjects, err := p.WithContext(ctx).
			Where(p.DefaultBotID.Eq(cleanBot), p.ArchivedAt.IsNull()).
			Find()
		if err != nil {
			return nil, fmt.Errorf("worktree ps load default_bot projects: %w", err)
		}
		for _, dp := range defProjects {
			if _, dup := seen[dp.ID]; !dup {
				seen[dp.ID] = struct{}{}
				grantedIDs = append(grantedIDs, dp.ID)
			}
		}
	}
	if len(grantedIDs) > 0 {
		return p.WithContext(ctx).
			Where(p.ID.In(grantedIDs...), p.ArchivedAt.IsNull()).
			Order(p.UpdatedAt.Desc(), p.ID.Asc()).
			Find()
	}
	return p.WithContext(ctx).
		Where(p.ArchivedAt.IsNull()).
		Order(p.UpdatedAt.Desc(), p.ID.Asc()).
		Find()
}

type rawPsSession struct {
	row          *model.Session
	hasActiveRun bool
}

func (s *InternalWorktreeService) loadWorktreePsSessions(
	ctx context.Context,
	worktreeIDs []string,
) (map[string][]rawPsSession, []string, error) {
	result := make(map[string][]rawPsSession, len(worktreeIDs))
	if len(worktreeIDs) == 0 {
		return result, nil, nil
	}
	sq := s.db.ReaderQuery.Session
	rows, err := sq.WithContext(ctx).
		Where(
			sq.WorktreeID.In(worktreeIDs...),
			sq.ArchivedAt.IsNull(),
		).
		Order(sq.UpdatedAt.Desc(), sq.ID.Desc()).
		Find()
	if err != nil {
		return nil, nil, fmt.Errorf("worktree ps load sessions: %w", err)
	}
	if len(rows) == 0 {
		return result, nil, nil
	}

	sessIDs := make([]string, 0, len(rows))
	botIDs := make([]string, 0, len(rows))
	for _, r := range rows {
		sessIDs = append(sessIDs, r.ID)
		if r.BotID != "" {
			botIDs = append(botIDs, r.BotID)
		}
	}

	activeRunSessions := make(map[string]struct{})
	rq := s.db.ReaderQuery.Run
	activeRuns, err := rq.WithContext(ctx).
		Select(rq.SessionID).
		Where(
			rq.SessionID.In(sessIDs...),
			rq.Status.In("queued", "running", "waiting_for_user", "waiting_for_peer"),
		).
		Find()
	if err != nil {
		return nil, nil, fmt.Errorf("worktree ps load active runs: %w", err)
	}
	for _, r := range activeRuns {
		activeRunSessions[r.SessionID] = struct{}{}
	}

	for _, r := range rows {
		if r.WorktreeID == nil || *r.WorktreeID == "" {
			continue
		}
		_, hasRun := activeRunSessions[r.ID]
		result[*r.WorktreeID] = append(result[*r.WorktreeID], rawPsSession{
			row:          r,
			hasActiveRun: hasRun,
		})
	}
	return result, botIDs, nil
}

func (s *InternalWorktreeService) loadBotNamesBatch(
	ctx context.Context,
	botIDSet map[string]struct{},
) (map[string]string, error) {
	names := make(map[string]string, len(botIDSet))
	if len(botIDSet) == 0 {
		return names, nil
	}
	ids := make([]string, 0, len(botIDSet))
	for id := range botIDSet {
		ids = append(ids, id)
	}
	bq := s.db.ReaderQuery.Bot
	rows, err := bq.WithContext(ctx).Select(bq.ID, bq.Name).Where(bq.ID.In(ids...)).Find()
	if err != nil {
		return nil, fmt.Errorf("worktree ps load bots: %w", err)
	}
	for _, b := range rows {
		names[b.ID] = b.Name
	}
	return names, nil
}

func (s *InternalWorktreeService) buildWorktreePsItem(
	wt *model.Worktree,
	proj *model.Project,
	leases []WorktreeLeaseInfo,
	rawSessions []rawPsSession,
	botNames map[string]string,
	cutoffISO string,
) WorktreePsItem {
	if leases == nil {
		leases = []WorktreeLeaseInfo{}
	}
	sessions := make([]WorktreePsSession, 0, len(rawSessions))
	hasActiveSession := false
	for _, rs := range rawSessions {
		if rs.hasActiveRun || rs.row.UpdatedAt >= cutoffISO {
			hasActiveSession = true
		}
		bName := botNames[rs.row.BotID]
		if bName == "" {
			bName = rs.row.BotID
		}
		sessions = append(sessions, WorktreePsSession{
			SessionID:    rs.row.ID,
			BotID:        rs.row.BotID,
			BotName:      bName,
			SessionKind:  rs.row.SessionKind,
			Title:        rs.row.Title,
			HasActiveRun: rs.hasActiveRun,
			UpdatedAt:    rs.row.UpdatedAt,
		})
	}

	portsOut := make([]WorktreePsPort, 0)
	if s.portCache != nil {
		for _, p := range s.portCache(wt.ID) {
			portsOut = append(portsOut, WorktreePsPort{
				Port:        clampIntToInt32Safe(p.Port),
				Host:        p.Host,
				PID:         clampIntToInt32Safe(p.PID),
				ProcessName: p.ProcessName,
				URL:         p.URL,
				TerminalID:  p.TerminalID,
			})
		}
	}

	var ownerBotName *string
	if wt.OwnerBotID != nil && *wt.OwnerBotID != "" {
		if n := strings.TrimSpace(botNames[*wt.OwnerBotID]); n != "" {
			ownerBotName = &n
		}
	}
	projName := ""
	if proj != nil {
		projName = proj.Name
	}

	active := len(leases) > 0 || hasActiveSession || len(portsOut) > 0 || wt.UpdatedAt >= cutoffISO
	return WorktreePsItem{
		WorktreeID:     wt.ID,
		ProjectID:      wt.ProjectID,
		ProjectName:    projName,
		Branch:         wt.Branch,
		Path:           wt.Path,
		DisplayName:    wt.DisplayName,
		Status:         wt.SleepState,
		IsPrimary:      wt.IsPrimary != 0,
		OwnerBotID:     wt.OwnerBotID,
		OwnerBotName:   ownerBotName,
		Active:         active,
		UpdatedAt:      wt.UpdatedAt,
		ActiveLeases:   leases,
		ActiveSessions: sessions,
		ListeningPorts: portsOut,
	}
}

func compareWorktreePsItems(a, b WorktreePsItem) int {
	aScore := worktreePsActivityRank(a)
	bScore := worktreePsActivityRank(b)
	if aScore != bScore {
		if aScore > bScore {
			return -1
		}
		return 1
	}
	if a.UpdatedAt != b.UpdatedAt {
		if a.UpdatedAt > b.UpdatedAt {
			return -1
		}
		return 1
	}
	return strings.Compare(a.WorktreeID, b.WorktreeID)
}

func worktreePsActivityRank(it WorktreePsItem) int {
	rank := 0
	if len(it.ActiveLeases) > 0 {
		rank += 4
	}
	for _, s := range it.ActiveSessions {
		if s.HasActiveRun {
			rank += 2
			break
		}
	}
	if len(it.ListeningPorts) > 0 {
		rank++
	}
	return rank
}

func clampIntToInt32Safe(v int) int32 {
	if v > math.MaxInt32 {
		return math.MaxInt32
	}
	if v < math.MinInt32 {
		return math.MinInt32
	}
	return int32(v)
}

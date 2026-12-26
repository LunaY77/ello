package workspacert

import (
	"context"
	"fmt"
	"strings"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// InternalProjectSummary describes a read-only project visible to the calling
// Bot over the Internal Agent Bridge (GET /internal/v1/projects).
type InternalProjectSummary struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	RootPath   string `json:"root_path"`
	AccessRole string `json:"access_role"`
}

// InternalProjectListResponse is returned by GET /internal/v1/projects.
type InternalProjectListResponse struct {
	OK         bool                     `json:"ok"`
	Items      []InternalProjectSummary `json:"items"`
	NextCursor *string                  `json:"next_cursor,omitempty"`
	HasMore    bool                     `json:"has_more"`
}

// ListVisibleProjects lists unarchived projects visible to scope.BotID so
// sessions not bound to a single project can resolve and list worktrees over
// the Internal Agent Bridge without requiring host public admin credentials.
//
// Visibility rules:
//   - If scope.ProjectID is bound, only that unarchived project is returned.
//   - Otherwise, if the Bot holds explicit bot_projects grants (or is
//     default_bot_id on specific projects), only those unarchived projects are
//     returned with their effective access_role.
//   - If the Bot has zero explicit project bindings, all unarchived projects
//     are returned with access_role="member".
func (s *InternalWorktreeService) ListVisibleProjects(
	ctx context.Context,
	scope InternalWorktreeScope,
	cursor string,
	limit int,
) (*InternalProjectListResponse, error) {
	if s == nil || s.db == nil {
		return nil, errno.ServiceUnavailable.WithMessage("Worktree service is not configured.")
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}

	var rows []*model.Project
	roleByProject := make(map[string]string)

	p := s.db.ReaderQuery.Project
	if boundID := strings.TrimSpace(scope.ProjectID); boundID != "" {
		row, err := p.WithContext(ctx).Where(p.ID.Eq(boundID), p.ArchivedAt.IsNull()).First()
		if err == nil && row != nil {
			rows = []*model.Project{row}
			roleByProject[row.ID] = "member"
			if scope.BotID != "" {
				bp := s.db.ReaderQuery.BotProject
				if grant, gErr := bp.WithContext(ctx).Where(bp.BotID.Eq(scope.BotID), bp.ProjectID.Eq(row.ID)).First(); gErr == nil && grant != nil && grant.AccessRole != "" {
					roleByProject[row.ID] = grant.AccessRole
				}
			}
		}
	} else {
		grantedIDs := make([]string, 0)
		seenIDs := make(map[string]struct{})
		if cleanBot := strings.TrimSpace(scope.BotID); cleanBot != "" {
			bp := s.db.ReaderQuery.BotProject
			grants, err := bp.WithContext(ctx).Where(bp.BotID.Eq(cleanBot)).Find()
			if err != nil {
				return nil, fmt.Errorf("list bot_projects grants: %w", err)
			}
			for _, g := range grants {
				role := strings.TrimSpace(g.AccessRole)
				if role == "" {
					role = "member"
				}
				roleByProject[g.ProjectID] = role
				if _, dup := seenIDs[g.ProjectID]; !dup {
					seenIDs[g.ProjectID] = struct{}{}
					grantedIDs = append(grantedIDs, g.ProjectID)
				}
			}
			// Include projects where caller Bot is the default_bot_id.
			defProjects, err := p.WithContext(ctx).
				Where(p.DefaultBotID.Eq(cleanBot), p.ArchivedAt.IsNull()).
				Find()
			if err != nil {
				return nil, fmt.Errorf("list default_bot projects: %w", err)
			}
			for _, dp := range defProjects {
				if _, exists := roleByProject[dp.ID]; !exists {
					roleByProject[dp.ID] = "member"
				}
				if _, dup := seenIDs[dp.ID]; !dup {
					seenIDs[dp.ID] = struct{}{}
					grantedIDs = append(grantedIDs, dp.ID)
				}
			}
		}

		var err error
		if len(grantedIDs) > 0 {
			rows, err = p.WithContext(ctx).
				Where(p.ID.In(grantedIDs...), p.ArchivedAt.IsNull()).
				Order(p.UpdatedAt.Desc(), p.ID.Asc()).
				Find()
		} else {
			rows, err = p.WithContext(ctx).
				Where(p.ArchivedAt.IsNull()).
				Order(p.UpdatedAt.Desc(), p.ID.Asc()).
				Find()
		}
		if err != nil {
			return nil, fmt.Errorf("list visible projects: %w", err)
		}
	}

	startIdx := 0
	if cur := strings.TrimSpace(cursor); cur != "" {
		for idx, r := range rows {
			if r.ID == cur {
				startIdx = idx + 1
				break
			}
		}
	}
	if startIdx > len(rows) {
		startIdx = len(rows)
	}
	endIdx := min(len(rows), startIdx+limit+1)
	sliced := rows[startIdx:endIdx]
	hasMore := len(sliced) > limit
	if hasMore {
		sliced = sliced[:limit]
	}

	items := make([]InternalProjectSummary, 0, len(sliced))
	for _, r := range sliced {
		role := roleByProject[r.ID]
		if role == "" {
			role = "member"
		}
		items = append(items, InternalProjectSummary{
			ID:         r.ID,
			Name:       r.Name,
			RootPath:   r.RootPath,
			AccessRole: role,
		})
	}
	var nextCursor *string
	if hasMore && len(items) > 0 {
		last := items[len(items)-1].ID
		nextCursor = &last
	}
	return &InternalProjectListResponse{
		OK:         true,
		Items:      items,
		NextCursor: nextCursor,
		HasMore:    hasMore,
	}, nil
}

// IsProjectVisible reports whether projectID is visible to scope under the same
// three-tier visibility rules as ListVisibleProjects.
func (s *InternalWorktreeService) IsProjectVisible(
	ctx context.Context,
	scope InternalWorktreeScope,
	projectID string,
) (bool, error) {
	pid := strings.TrimSpace(projectID)
	if pid == "" {
		return false, nil
	}
	projects, err := s.resolvePsVisibleProjects(ctx, &scope, pid)
	if err != nil {
		return false, err
	}
	for _, row := range projects {
		if row != nil && row.ID == pid {
			return true, nil
		}
	}
	return false, nil
}

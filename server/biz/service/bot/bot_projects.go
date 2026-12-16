package bot

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func reconcileBotProjectsInTx(ctx context.Context, tx *query.Query, botID string, desired []string, now string) error {
	existing, err := tx.BotProject.WithContext(ctx).Where(tx.BotProject.BotID.Eq(botID)).Find()
	if err != nil {
		return fmt.Errorf("list bot projects: %w", err)
	}
	desiredSet := make(map[string]struct{}, len(desired))
	for _, pid := range desired {
		desiredSet[pid] = struct{}{}
	}
	existingSet := make(map[string]struct{}, len(existing))
	var toRemove []string
	for _, row := range existing {
		existingSet[row.ProjectID] = struct{}{}
		if _, keep := desiredSet[row.ProjectID]; !keep {
			toRemove = append(toRemove, row.ProjectID)
		}
	}
	if len(toRemove) > 0 {
		if _, err := tx.BotProject.WithContext(ctx).
			Where(tx.BotProject.BotID.Eq(botID), tx.BotProject.ProjectID.In(toRemove...)).
			Delete(); err != nil {
			return fmt.Errorf("delete removed bot projects: %w", err)
		}
	}
	for _, pid := range desired {
		if _, present := existingSet[pid]; present {
			continue
		}
		if err := tx.BotProject.WithContext(ctx).Create(&model.BotProject{
			BotID:      botID,
			ProjectID:  pid,
			AccessRole: string(ProjectAccessMember),
			CreatedAt:  now,
		}); err != nil {
			return fmt.Errorf("insert bot project grant: %w", err)
		}
	}
	return nil
}

// GrantProject idempotently authorizes a Bot to access projectID with role.
func (s *Service) GrantProject(
	ctx context.Context,
	botID, projectID string,
	role ProjectAccessRole,
) (*ProjectGrant, error) {
	if role == "" {
		role = ProjectAccessMember
	}
	if _, ok := validProjectAccessRoles[role]; !ok {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid project access_role %q.", role))
	}
	if _, err := s.getBotRow(ctx, botID); err != nil {
		return nil, err
	}
	if err := s.ensureProjectsExist(ctx, []string{projectID}); err != nil {
		return nil, err
	}

	now := s.db.NowISO()
	var grant *model.BotProject
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		existing, findErr := tx.BotProject.WithContext(ctx).
			Where(tx.BotProject.BotID.Eq(botID), tx.BotProject.ProjectID.Eq(projectID)).
			First()
		switch {
		case findErr == nil:
			if _, err := tx.BotProject.WithContext(ctx).
				Where(tx.BotProject.BotID.Eq(botID), tx.BotProject.ProjectID.Eq(projectID)).
				Update(tx.BotProject.AccessRole, string(role)); err != nil {
				return nil, err
			}
			existing.AccessRole = string(role)
			grant = existing
		case errors.Is(findErr, gorm.ErrRecordNotFound):
			grant = &model.BotProject{
				BotID:      botID,
				ProjectID:  projectID,
				AccessRole: string(role),
				CreatedAt:  now,
			}
			if err := tx.BotProject.WithContext(ctx).Create(grant); err != nil {
				return nil, err
			}
		default:
			return nil, findErr
		}
		return []dal.OutboxEvent{{
			Entity:   "bot",
			Action:   dal.ChangeActionUpdated,
			EntityID: botID,
			Scope:    map[string]string{"bot_id": botID, "project_id": projectID},
			Patch: botProjectAccessPatch{
				ProjectAccess: botProjectAccessEntry{
					ProjectID:  projectID,
					AccessRole: role,
					Granted:    true,
				},
			},
		}}, nil
	})
	if err != nil {
		return nil, err
	}
	return &ProjectGrant{
		BotID:      grant.BotID,
		ProjectID:  grant.ProjectID,
		AccessRole: ProjectAccessRole(grant.AccessRole),
		CreatedAt:  grant.CreatedAt,
	}, nil
}

// RevokeProject revokes a Bot's authorization on projectID and reports whether
// a grant row was removed.
func (s *Service) RevokeProject(ctx context.Context, botID, projectID string) (bool, error) {
	if _, err := s.getBotRow(ctx, botID); err != nil {
		return false, err
	}
	removed := false
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		res, err := tx.BotProject.WithContext(ctx).
			Where(tx.BotProject.BotID.Eq(botID), tx.BotProject.ProjectID.Eq(projectID)).
			Delete()
		if err != nil {
			return nil, err
		}
		if res.RowsAffected == 0 {
			return nil, nil
		}
		removed = true
		return []dal.OutboxEvent{{
			Entity:   "bot",
			Action:   dal.ChangeActionUpdated,
			EntityID: botID,
			Scope:    map[string]string{"bot_id": botID, "project_id": projectID},
			Patch: botProjectAccessPatch{
				ProjectAccess: botProjectAccessEntry{
					ProjectID: projectID,
					Granted:   false,
				},
			},
		}}, nil
	})
	return removed, err
}

// ListProjects returns all Project grants authorized for botID.
func (s *Service) ListProjects(ctx context.Context, botID string) ([]ProjectGrant, error) {
	if _, err := s.getBotRow(ctx, botID); err != nil {
		return nil, err
	}
	rows, err := s.db.ReaderQuery.BotProject.WithContext(ctx).
		Where(s.db.ReaderQuery.BotProject.BotID.Eq(botID)).
		Order(s.db.ReaderQuery.BotProject.CreatedAt.Asc()).
		Find()
	if err != nil {
		return nil, fmt.Errorf("list bot projects: %w", err)
	}
	out := make([]ProjectGrant, len(rows))
	for i, r := range rows {
		out[i] = ProjectGrant{
			BotID:      r.BotID,
			ProjectID:  r.ProjectID,
			AccessRole: ProjectAccessRole(r.AccessRole),
			CreatedAt:  r.CreatedAt,
		}
	}
	return out, nil
}

// IsProjectAuthorized reports whether botID holds an active grant on projectID.
func (s *Service) IsProjectAuthorized(ctx context.Context, botID, projectID string) (bool, error) {
	cnt, err := s.db.ReaderQuery.BotProject.WithContext(ctx).
		Where(
			s.db.ReaderQuery.BotProject.BotID.Eq(botID),
			s.db.ReaderQuery.BotProject.ProjectID.Eq(projectID),
		).
		Count()
	if err != nil {
		return false, fmt.Errorf("check bot project auth: %w", err)
	}
	return cnt > 0, nil
}

func (s *Service) ensureProjectsExist(ctx context.Context, projectIDs []string) error {
	if len(projectIDs) == 0 {
		return nil
	}
	rows, err := s.db.ReaderQuery.Project.WithContext(ctx).
		Select(s.db.ReaderQuery.Project.ID).
		Where(s.db.ReaderQuery.Project.ID.In(projectIDs...)).
		Find()
	if err != nil {
		return fmt.Errorf("verify projects exist: %w", err)
	}
	found := make(map[string]struct{}, len(rows))
	for _, r := range rows {
		found[r.ID] = struct{}{}
	}
	for _, pid := range projectIDs {
		if _, ok := found[pid]; !ok {
			return errno.ResourceNotFound.WithMessage(fmt.Sprintf("Project %q was not found.", pid))
		}
	}
	return nil
}

func (s *Service) ensureFolderExists(ctx context.Context, folderID *string) error {
	if folderID == nil {
		return nil
	}
	_, err := s.db.ReaderQuery.BotFolder.WithContext(ctx).Where(s.db.ReaderQuery.BotFolder.ID.Eq(*folderID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errno.ResourceNotFound.WithMessage(fmt.Sprintf("Bot folder %q was not found.", *folderID))
		}
		return fmt.Errorf("check folder %q: %w", *folderID, err)
	}
	return nil
}

func mapBotWriteError(err error, name string, folderID *string) error {
	if err == nil {
		return nil
	}
	lower := strings.ToLower(err.Error())
	if errors.Is(err, gorm.ErrDuplicatedKey) || strings.Contains(lower, "uq_bots_name_key") || strings.Contains(lower, "bots.name_key") {
		return errno.BotNameConflict.WithMessage(fmt.Sprintf("Bot name %q is already in use.", name)).WithCause(err)
	}
	if folderID != nil && (errors.Is(err, gorm.ErrForeignKeyViolated) || strings.Contains(lower, "foreign key")) {
		return errno.ResourceNotFound.WithMessage(fmt.Sprintf("Bot folder %q was not found.", *folderID)).WithCause(err)
	}
	return err
}

func dedupeIDs(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, id := range in {
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

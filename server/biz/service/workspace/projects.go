package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gorm.io/gen/field"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	wsmodel "github.com/LunaY77/ello/server/biz/model/public/workspace"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// ListProjects returns cursor-paginated managed Projects.
func (s *Service) ListProjects(
	ctx context.Context,
	includeArchived bool,
	cursor string,
	limit int,
) (*wsmodel.ProjectListResponse, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		return nil, errno.ValidationError.WithMessage("limit must be between 1 and 200.")
	}
	var cursorUpdatedAt, cursorID string
	if cursor != "" {
		parts, err := DecodeCursorParts(cursor, 2)
		if err != nil {
			return nil, err
		}
		cursorUpdatedAt, cursorID = parts[0], parts[1]
	}

	db := s.db.ReaderDB.WithContext(ctx).Model(&model.Project{})
	if !includeArchived {
		db = db.Where("archived_at IS NULL")
	}
	if cursor != "" {
		db = db.Where("(updated_at < ?) OR (updated_at = ? AND id < ?)", cursorUpdatedAt, cursorUpdatedAt, cursorID)
	}
	var rows []model.Project
	if err := db.Order("updated_at DESC, id DESC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list projects: %w", err)
	}

	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	items := make([]*wsmodel.ProjectInfo, 0, len(rows))
	for i := range rows {
		items = append(items, ProjectRowToInfo(&rows[i]))
	}
	var nextCursor *string
	if hasMore && len(rows) > 0 {
		last := rows[len(rows)-1]
		c := EncodeCursor(last.UpdatedAt, last.ID)
		nextCursor = &c
	}
	return &wsmodel.ProjectListResponse{
		Items:      items,
		NextCursor: nextCursor,
		HasMore:    hasMore,
	}, nil
}

// RegisterProject registers a local directory as a managed Project, discovers
// nested Git repositories, and atomically creates the primary Worktree plus
// change_events Outbox entries.
func (s *Service) RegisterProject(
	ctx context.Context,
	rootPath string,
	name, defaultBotID *string,
	hostID string,
) (*wsmodel.ProjectInfo, error) {
	realRoot, err := s.resolveProjectRootForRegister(rootPath)
	if err != nil {
		return nil, err
	}
	p := s.db.ReaderQuery.Project
	if existing, gErr := p.WithContext(ctx).Where(p.RootPath.Eq(realRoot)).First(); gErr == nil && existing != nil {
		return nil, errno.WorkspaceConflict.WithMessage(
			fmt.Sprintf("Project already registered for path: %s", realRoot),
		).WithDetails(map[string]string{"project_id": existing.ID, "root_path": realRoot})
	}
	if defaultBotID != nil && strings.TrimSpace(*defaultBotID) != "" {
		if _, bErr := s.requireActiveBot(ctx, *defaultBotID); bErr != nil {
			return nil, bErr
		}
	}

	discovered := s.DiscoverNestedRepos(ctx, realRoot)
	var rootRepo *wsmodel.NestedRepoInfo
	nestedRels := make([]string, 0, len(discovered))
	for _, repo := range discovered {
		if repo.RelPath == "" {
			rootRepo = repo
		} else {
			nestedRels = append(nestedRels, repo.RelPath)
		}
	}

	projectName := ""
	if name != nil {
		projectName = strings.TrimSpace(*name)
	}
	if projectName == "" {
		projectName = filepath.Base(realRoot)
		if projectName == "" || projectName == "." || projectName == string(filepath.Separator) {
			projectName = realRoot
		}
	}
	if strings.TrimSpace(hostID) == "" {
		hostID = "local"
	}

	return s.persistRegisteredProject(ctx, realRoot, projectName, hostID, defaultBotID, rootRepo, nestedRels)
}

func (s *Service) resolveProjectRootForRegister(rootPath string) (string, error) {
	if s.browser != nil {
		return s.browser.NormalizeDirPath(rootPath)
	}
	cleaned, err := ValidateAbsolutePathSyntax(rootPath, "root_path")
	if err != nil {
		return "", err
	}
	expanded, err := ExpandHome(cleaned)
	if err != nil {
		return "", errno.InvalidWorkspacePath.WithMessage(err.Error())
	}
	realRoot, err := CanonicalizePath(expanded)
	if err != nil {
		if errors.Is(err, errno.PathAccessDenied) {
			return "", err
		}
		return "", errno.InvalidWorkspacePath.WithMessage(err.Error())
	}
	fi, statErr := os.Stat(realRoot)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return "", errno.ResourceNotFound.WithMessage("Directory not found.").
				WithDetails(map[string]string{"entity": "directory", "entity_id": realRoot})
		}
		return "", errno.PathAccessDenied.WithMessage("Directory is not accessible.")
	}
	if !fi.IsDir() {
		return "", errno.InvalidWorkspacePath.WithMessage("Project root_path must be a directory.").
			WithDetails(map[string]string{"path": realRoot})
	}
	return realRoot, nil
}

func (s *Service) persistRegisteredProject(
	ctx context.Context,
	realRoot, projectName, hostID string,
	defaultBotID *string,
	rootRepo *wsmodel.NestedRepoInfo,
	nestedRels []string,
) (*wsmodel.ProjectInfo, error) {
	nestedJSON, err := marshalCompactJSON(nestedRels)
	if err != nil {
		return nil, fmt.Errorf("marshal nested_repos: %w", err)
	}
	pid, err := constants.NewPrefixedID(constants.PrefixProject)
	if err != nil {
		return nil, errno.InternalError.WithCause(err)
	}
	wid, err := constants.NewPrefixedID(constants.PrefixWorktree)
	if err != nil {
		return nil, errno.InternalError.WithCause(err)
	}
	now := s.db.NowISO()
	rev1 := int64(1)

	projRow := &model.Project{
		ID:              pid,
		Name:            projectName,
		RootPath:        realRoot,
		HostID:          hostID,
		NestedReposJSON: nestedJSON,
		DefaultBotID:    defaultBotID,
		Revision:        1,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	wtRow := &model.Worktree{
		ID:             wid,
		ProjectID:      pid,
		RepoRelPath:    "",
		Path:           realRoot,
		IsPrimary:      1,
		KanbanStatus:   KanbanStatusInProgress,
		SleepState:     SleepStateActive,
		NotesMD:        "",
		LinkedRefsJSON: "[]",
		Revision:       1,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if rootRepo != nil {
		projRow.IsGitRepo = 1
		projRow.DefaultBranch = rootRepo.DefaultBranch
		projRow.RepoRemote = rootRepo.RemoteUrl
		projRow.GitProvider = rootRepo.GitProvider
		wtRow.Branch = rootRepo.Branch
		wtRow.BaseBranch = rootRepo.DefaultBranch
	}

	committed, txErr := s.db.WriteTxWithEvents(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.Project.WithContext(ctx).Create(projRow); err != nil {
			if errors.Is(err, gorm.ErrDuplicatedKey) {
				return nil, errno.WorkspaceConflict.WithMessage("Project already registered for path.").
					WithDetails(map[string]string{"root_path": realRoot})
			}
			return nil, fmt.Errorf("insert project: %w", err)
		}
		if err := tx.Worktree.WithContext(ctx).Create(wtRow); err != nil {
			return nil, fmt.Errorf("insert primary worktree: %w", err)
		}
		return []dal.OutboxEvent{
			{
				Entity:   "project",
				Action:   dal.ChangeActionCreated,
				EntityID: pid,
				Scope:    map[string]string{"project_id": pid},
				Revision: &rev1,
				Patch:    projectCreatedPatch{Name: projectName, NestedReposCount: len(nestedRels)},
			},
			{
				Entity:   "worktree",
				Action:   dal.ChangeActionCreated,
				EntityID: wid,
				Scope:    map[string]string{"project_id": pid, "worktree_id": wid},
				Revision: &rev1,
				Patch:    worktreePrimaryCreatedPatch{Branch: wtRow.Branch, IsPrimary: true},
			},
		}, nil
	})
	if txErr != nil {
		return nil, txErr
	}
	s.notifyCommittedEvents(committed)
	return ProjectRowToInfo(projRow), nil
}

// GetProject fetches a single managed Project by ID.
func (s *Service) GetProject(ctx context.Context, projectID string) (*wsmodel.ProjectInfo, error) {
	row, err := s.requireProjectRow(ctx, projectID)
	if err != nil {
		return nil, err
	}
	return ProjectRowToInfo(row), nil
}

// ProjectPatchInput distinguishes omitted fields from explicit null clears.
type ProjectPatchInput struct {
	ExpectedRevision int32
	HasName          bool
	Name             *string
	HasDefaultBotID  bool
	DefaultBotID     *string
	HasDefaultBranch bool
	DefaultBranch    *string
	HasGHAccount     bool
	GHAccount        *wsmodel.GitHubAccountBinding
}

// UpdateProject updates Project metadata using optimistic expected_revision CAS.
func (s *Service) UpdateProject(ctx context.Context, projectID string, in ProjectPatchInput) (*wsmodel.ProjectInfo, error) {
	if in.ExpectedRevision < 1 {
		return nil, errno.ValidationError.WithMessage("expected_revision must be >= 1.")
	}
	if in.HasDefaultBotID && in.DefaultBotID != nil && strings.TrimSpace(*in.DefaultBotID) != "" {
		if _, err := s.requireActiveBot(ctx, *in.DefaultBotID); err != nil {
			return nil, err
		}
	}
	patch, err := prepareProjectUpdatePatch(in)
	if err != nil {
		return nil, err
	}

	var updated *model.Project
	expectedRev := int64(in.ExpectedRevision)
	nextRev := expectedRev + 1
	nowISO := s.db.NowISO()

	committed, txErr := s.db.WriteTxWithEvents(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		p := tx.Project
		assigns := buildProjectPatchAssigns(tx, patch, nowISO, nextRev)
		res, uErr := p.WithContext(ctx).
			Where(p.ID.Eq(projectID), p.Revision.Eq(expectedRev)).
			UpdateSimple(assigns...)
		if uErr != nil {
			return nil, fmt.Errorf("update project %q: %w", projectID, uErr)
		}
		if res.RowsAffected == 0 {
			return nil, s.checkProjectRevisionConflict(ctx, tx, projectID, expectedRev)
		}
		row, fErr := p.WithContext(ctx).Where(p.ID.Eq(projectID)).First()
		if fErr != nil {
			return nil, fmt.Errorf("reload project %q: %w", projectID, fErr)
		}
		updated = row
		return []dal.OutboxEvent{
			{
				Entity:   "project",
				Action:   dal.ChangeActionUpdated,
				EntityID: projectID,
				Scope:    map[string]string{"project_id": projectID},
				Revision: &row.Revision,
				Patch:    patch,
			},
		}, nil
	})
	if txErr != nil {
		return nil, txErr
	}
	s.notifyCommittedEvents(committed)
	return ProjectRowToInfo(updated), nil
}

func prepareProjectUpdatePatch(in ProjectPatchInput) (projectUpdatePatch, error) {
	var patch projectUpdatePatch
	if in.HasName && in.Name != nil {
		trimmed := strings.TrimSpace(*in.Name)
		if trimmed == "" {
			return patch, errno.ValidationError.WithMessage("name must not be blank.")
		}
		patch.hasName = true
		patch.name = trimmed
	}
	if in.HasDefaultBotID {
		patch.hasDefaultBotID = true
		patch.defaultBotID = in.DefaultBotID
	}
	if in.HasDefaultBranch {
		patch.hasDefaultBranch = true
		if in.DefaultBranch != nil {
			safeBranch, err := ValidateGitBranchArg(*in.DefaultBranch, "default_branch")
			if err != nil {
				return patch, err
			}
			patch.defaultBranch = &safeBranch
		}
	}
	if in.HasGHAccount {
		patch.hasGHAccountJSON = true
		if in.GHAccount != nil {
			if err := validateGHAccountBinding(in.GHAccount); err != nil {
				return patch, err
			}
			encoded, err := marshalCompactJSON(in.GHAccount)
			if err != nil {
				return patch, fmt.Errorf("marshal gh_account: %w", err)
			}
			patch.ghAccountJSON = &encoded
		}
	}
	return patch, nil
}

func buildProjectPatchAssigns(tx *query.Query, patch projectUpdatePatch, nowISO string, nextRev int64) []field.AssignExpr {
	p := tx.Project
	assigns := []field.AssignExpr{
		p.UpdatedAt.Value(nowISO),
		p.Revision.Value(nextRev),
	}
	if patch.hasName {
		assigns = append(assigns, p.Name.Value(patch.name))
	}
	if patch.hasDefaultBotID {
		assigns = append(assigns, nullableStringAssign(p.DefaultBotID, patch.defaultBotID))
	}
	if patch.hasDefaultBranch {
		assigns = append(assigns, nullableStringAssign(p.DefaultBranch, patch.defaultBranch))
	}
	if patch.hasGHAccountJSON {
		assigns = append(assigns, nullableStringAssign(p.GHAccountJSON, patch.ghAccountJSON))
	}
	return assigns
}

func validateGHAccountBinding(b *wsmodel.GitHubAccountBinding) error {
	host := strings.TrimSpace(b.Host)
	if host == "" {
		host = "github.com"
	}
	user := strings.TrimSpace(b.User)
	if user == "" || strings.ContainsAny(host+user, " \t\r\n") || len(host) > 255 || len(user) > 128 {
		return errno.ValidationError.WithMessage("GitHub account host and user must be non-blank without whitespace.")
	}
	b.Host = host
	b.User = user
	return nil
}

// DeleteProject unregisters a managed Project without touching disk files.
func (s *Service) DeleteProject(ctx context.Context, projectID string) error {
	committed, err := s.db.WriteTxWithEvents(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		p := tx.Project
		res, dErr := p.WithContext(ctx).Where(p.ID.Eq(projectID)).Delete()
		if dErr != nil {
			return nil, fmt.Errorf("delete project %q: %w", projectID, dErr)
		}
		if res.RowsAffected == 0 {
			return nil, errno.ResourceNotFound.WithMessage("Project not found.").
				WithDetails(map[string]string{"entity": "project", "entity_id": projectID})
		}
		return []dal.OutboxEvent{
			{
				Entity:   "project",
				Action:   dal.ChangeActionDeleted,
				EntityID: projectID,
				Scope:    map[string]string{"project_id": projectID},
			},
		}, nil
	})
	if err != nil {
		return err
	}
	s.notifyCommittedEvents(committed)
	return nil
}

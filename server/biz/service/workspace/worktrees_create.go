package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	wsmodel "github.com/LunaY77/ello/server/biz/model/public/workspace"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// WorktreeCreateInput specifies parameters for creating single or coordinated
// multi-repo Git Worktrees.
type WorktreeCreateInput struct {
	Branch           string
	BaseBranch       *string
	CreateBranch     bool
	StartFromRemote  bool
	RepoRelPaths     []string
	DisplayName      *string
	Emoji            *string
	OwnerBotID       *string
	ParentWorktreeID *string
}

type diskWorktreeCreated struct {
	relPath    string
	repoDir    string
	realWTPath string
	startPoint *string
}

// CreateWorktree creates one or more coordinated Git Worktrees, avoiding
// retired directory basenames, rolling back disk state on partial failure, and
// persisting rows + change_events atomically.
func (s *Service) CreateWorktree(
	ctx context.Context,
	projectID string,
	in WorktreeCreateInput,
) (*wsmodel.WorktreeCreateResponse, error) {
	project, err := s.requireProjectRow(ctx, projectID)
	if err != nil {
		return nil, err
	}
	safeBranch, err := ValidateGitBranchArg(in.Branch, "branch")
	if err != nil {
		return nil, err
	}
	var safeBase *string
	if in.BaseBranch != nil && strings.TrimSpace(*in.BaseBranch) != "" {
		sb, bErr := ValidateGitBranchArg(*in.BaseBranch, "base_branch")
		if bErr != nil {
			return nil, bErr
		}
		safeBase = &sb
	}
	if in.OwnerBotID != nil && strings.TrimSpace(*in.OwnerBotID) != "" {
		if _, bErr := s.requireActiveBot(ctx, *in.OwnerBotID); bErr != nil {
			return nil, bErr
		}
	}
	if in.ParentWorktreeID != nil && strings.TrimSpace(*in.ParentWorktreeID) != "" {
		if _, pErr := s.requireWorktreeRow(ctx, *in.ParentWorktreeID); pErr != nil {
			return nil, pErr
		}
	}

	targets, err := resolveCreateTargets(project, in.RepoRelPaths)
	if err != nil {
		return nil, err
	}
	retired, err := s.listRetiredNames(ctx, projectID)
	if err != nil {
		return nil, err
	}
	createdDisk, err := s.createDiskWorktrees(ctx, project, targets, safeBranch, safeBase, in.CreateBranch, in.StartFromRemote, retired)
	if err != nil {
		return nil, err
	}

	infos, err := s.persistCreatedWorktrees(ctx, projectID, safeBranch, safeBase, in, createdDisk)
	if err != nil {
		s.rollbackDiskWorktrees(ctx, createdDisk)
		return nil, err
	}
	return &wsmodel.WorktreeCreateResponse{
		Worktree: infos[0],
		Items:    infos,
	}, nil
}

func resolveCreateTargets(project *model.Project, repoRelPaths []string) ([]string, error) {
	if len(repoRelPaths) > 0 {
		seen := make(map[string]struct{}, len(repoRelPaths))
		out := make([]string, 0, len(repoRelPaths))
		for _, raw := range repoRelPaths {
			norm := strings.Trim(strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/"), "/")
			if _, ok := seen[norm]; !ok {
				seen[norm] = struct{}{}
				out = append(out, norm)
			}
		}
		return out, nil
	}
	if project.IsGitRepo != 0 {
		return []string{""}, nil
	}
	nested := DecodeJSONStringSlice(project.NestedReposJSON)
	if len(nested) == 1 {
		return []string{nested[0]}, nil
	}
	if len(nested) == 0 {
		return nil, errno.NotAGitRepo.WithMessage("Project has no Git repositories to create a worktree from.").
			WithDetails(map[string]string{"project_id": project.ID})
	}
	return nil, errno.InvalidWorkspacePath.WithMessage("Multi-repo project requires explicit repo_rel_paths.").
		WithDetails(map[string]string{"project_id": project.ID, "available_repos": strings.Join(nested, ",")})
}

func (s *Service) listRetiredNames(ctx context.Context, projectID string) (map[string]struct{}, error) {
	r := s.db.ReaderQuery.RetiredWorktreeName
	rows, err := r.WithContext(ctx).Select(r.DirBasename).Where(r.ProjectID.Eq(projectID)).Find()
	if err != nil {
		return nil, fmt.Errorf("list retired worktree names: %w", err)
	}
	set := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		set[row.DirBasename] = struct{}{}
	}
	return set, nil
}

func (s *Service) allocateWorktreePath(
	project *model.Project,
	repoRelPath, branch string,
	retired map[string]struct{},
) (string, error) {
	baseRoot := s.worktreesBaseDir
	if baseRoot == "" {
		baseRoot = filepath.Join(filepath.Dir(project.RootPath), ".ello-worktrees")
	}
	branchSlug := SlugifySegment(branch)
	repoSlug := "root"
	if repoRelPath != "" {
		repoSlug = SlugifySegment(repoRelPath)
	}
	parentDir := filepath.Join(baseRoot, project.ID)
	if err := os.MkdirAll(parentDir, 0o755); err != nil {
		return "", fmt.Errorf("mkdir worktree parent: %w", err)
	}
	baseName := branchSlug + "-" + repoSlug
	candidate := filepath.Join(parentDir, baseName)
	for suffix := 2; ; suffix++ {
		name := filepath.Base(candidate)
		_, isRetired := retired[name]
		_, statErr := os.Lstat(candidate)
		if !isRetired && errors.Is(statErr, os.ErrNotExist) {
			return candidate, nil
		}
		candidate = filepath.Join(parentDir, fmt.Sprintf("%s-%d", baseName, suffix))
	}
}

func (s *Service) createDiskWorktrees(
	ctx context.Context,
	project *model.Project,
	targets []string,
	branch string,
	baseBranch *string,
	createBranch, startFromRemote bool,
	retired map[string]struct{},
) ([]diskWorktreeCreated, error) {
	created := make([]diskWorktreeCreated, 0, len(targets))
	for _, rel := range targets {
		repoDir, err := s.resolveProjectRepoDir(project, rel)
		if err != nil {
			s.rollbackDiskWorktrees(ctx, created)
			return nil, err
		}
		item, addErr := s.createSingleDiskWorktree(ctx, project, repoDir, rel, branch, baseBranch, createBranch, startFromRemote, retired)
		if addErr != nil {
			s.rollbackDiskWorktrees(ctx, created)
			return nil, addErr
		}
		created = append(created, item)
	}
	return created, nil
}

func (s *Service) createSingleDiskWorktree(
	ctx context.Context,
	project *model.Project,
	repoDir, rel, branch string,
	baseBranch *string,
	createBranch, startFromRemote bool,
	retired map[string]struct{},
) (diskWorktreeCreated, error) {
	unlock := s.git.LockRepo(repoDir)
	defer unlock()

	wtPath, err := s.allocateWorktreePath(project, rel, branch, retired)
	if err != nil {
		return diskWorktreeCreated{}, err
	}
	startPoint := s.resolveStartPoint(ctx, repoDir, baseBranch, startFromRemote)
	args := []string{"worktree", "add"}
	if createBranch {
		args = append(args, "-b", branch, "--", wtPath)
		if startPoint != nil {
			args = append(args, *startPoint)
		}
	} else {
		args = append(args, "--", wtPath, branch)
	}
	if _, err := s.git.RunGit(ctx, repoDir, args, nil, DefaultGitTimeout, true); err != nil {
		return diskWorktreeCreated{}, err
	}
	realWT, err := CanonicalizePath(wtPath)
	if err != nil {
		realWT = wtPath
	}
	return diskWorktreeCreated{
		relPath:    rel,
		repoDir:    repoDir,
		realWTPath: realWT,
		startPoint: startPoint,
	}, nil
}

func (s *Service) resolveStartPoint(
	ctx context.Context,
	repoDir string,
	baseBranch *string,
	startFromRemote bool,
) *string {
	if baseBranch == nil {
		return nil
	}
	if startFromRemote && !strings.HasPrefix(*baseBranch, "origin/") {
		remoteRef := "origin/" + *baseBranch
		chk, _ := s.git.RunGit(ctx, repoDir, []string{"rev-parse", "--verify", remoteRef}, nil, DefaultShortGitTimeout, false)
		if chk.ReturnCode == 0 {
			return &remoteRef
		}
	}
	return baseBranch
}

func (s *Service) rollbackDiskWorktrees(ctx context.Context, created []diskWorktreeCreated) {
	for i := len(created) - 1; i >= 0; i-- {
		item := created[i]
		unlock := s.git.LockRepo(item.repoDir)
		_, _ = s.git.RunGit(ctx, item.repoDir, []string{"worktree", "remove", "--force", "--", item.realWTPath}, nil, DefaultGitTimeout, false)
		_, _ = s.git.RunGit(ctx, item.repoDir, []string{"worktree", "prune"}, nil, DefaultShortGitTimeout, false)
		unlock()
	}
}

func (s *Service) persistCreatedWorktrees(
	ctx context.Context,
	projectID, branch string,
	baseBranch *string,
	in WorktreeCreateInput,
	createdDisk []diskWorktreeCreated,
) ([]*wsmodel.WorktreeInfo, error) {
	now := s.db.NowISO()
	rev1 := int64(1)
	rows := make([]*model.Worktree, 0, len(createdDisk))

	committed, err := s.db.WriteTxWithEvents(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		events := make([]dal.OutboxEvent, 0, len(createdDisk))
		for _, item := range createdDisk {
			wid, idErr := constants.NewPrefixedID(constants.PrefixWorktree)
			if idErr != nil {
				return nil, errno.InternalError.WithCause(idErr)
			}
			dispName := in.DisplayName
			if dispName != nil && len(createdDisk) > 1 && item.relPath != "" {
				combined := fmt.Sprintf("%s (%s)", *dispName, item.relPath)
				dispName = &combined
			}
			effBase := baseBranch
			if effBase == nil {
				effBase = item.startPoint
			}
			row := &model.Worktree{
				ID:               wid,
				ProjectID:        projectID,
				RepoRelPath:      item.relPath,
				Path:             item.realWTPath,
				Branch:           branch,
				BaseBranch:       effBase,
				IsPrimary:        0,
				OwnerBotID:       in.OwnerBotID,
				ParentWorktreeID: in.ParentWorktreeID,
				DisplayName:      dispName,
				Emoji:            in.Emoji,
				KanbanStatus:     KanbanStatusInProgress,
				SleepState:       SleepStateActive,
				NotesMD:          "",
				LinkedRefsJSON:   "[]",
				Revision:         1,
				CreatedAt:        now,
				UpdatedAt:        now,
			}
			if cErr := tx.Worktree.WithContext(ctx).Create(row); cErr != nil {
				return nil, fmt.Errorf("insert worktree: %w", cErr)
			}
			rows = append(rows, row)
			scope := map[string]string{"project_id": projectID, "worktree_id": wid}
			if in.OwnerBotID != nil {
				scope["bot_id"] = *in.OwnerBotID
			}
			events = append(events, dal.OutboxEvent{
				Entity:   "worktree",
				Action:   dal.ChangeActionCreated,
				EntityID: wid,
				Scope:    scope,
				Revision: &rev1,
				Patch:    worktreeCreatedPatch{Branch: branch, RepoRelPath: item.relPath},
			})
		}
		return events, nil
	})
	if err != nil {
		return nil, err
	}
	s.notifyCommittedEvents(committed)
	infos := make([]*wsmodel.WorktreeInfo, 0, len(rows))
	for _, r := range rows {
		infos = append(infos, WorktreeRowToInfo(r))
	}
	return infos, nil
}

package workspace

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal/model"
	wsmodel "github.com/LunaY77/ello/server/biz/model/public/workspace"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	// MaxDiffFileBytes caps individual file diffs at 2 MiB before marking truncated=true.
	MaxDiffFileBytes = 2 * 1024 * 1024
	binarySniffBytes = 8192
)

// DiffQueryInput captures query parameters for 5-dimensional GET /v1/worktrees/:wid/git/diff.
type DiffQueryInput struct {
	Scope        string
	RepoPath     *string
	BaseRef      *string
	ExcludeTests bool
	Path         *string
	IncludeHunks bool
}

type diffScopeResolution struct {
	baseRef          *string
	targetRef        *string
	includeUntracked bool
	emptyResult      bool
}

// GetDiff computes a 5-dimensional structured diff (`uncommitted`, `branch`,
// `latest_turn`, `turn:{id}`, `commit:{sha}`) with optional test exclusion,
// binary detection, and 2MB truncation.
func (s *Service) GetDiff(ctx context.Context, worktreeID string, in DiffQueryInput) (*wsmodel.GitDiffResult, error) {
	scope := strings.TrimSpace(in.Scope)
	if scope == "" {
		scope = "uncommitted"
	}
	repoDir, normRel, wt, err := s.resolveWorktreeRepoDir(ctx, worktreeID, in.RepoPath)
	if err != nil {
		return nil, err
	}
	project, err := s.requireProjectRow(ctx, wt.ProjectID)
	if err != nil {
		return nil, err
	}
	var filterPath *string
	if in.Path != nil && strings.TrimSpace(*in.Path) != "" {
		fp, pErr := ValidateGitPathspec(*in.Path, "path")
		if pErr != nil {
			return nil, pErr
		}
		filterPath = &fp
	}
	wantHunks := in.IncludeHunks || filterPath != nil

	resolved, err := s.resolveDiffScope(ctx, wt, project, repoDir, scope, in.BaseRef)
	if err != nil {
		return nil, err
	}
	if resolved.emptyResult {
		return &wsmodel.GitDiffResult{
			WorktreeId:   worktreeID,
			RepoPath:     normRel,
			Scope:        scope,
			BaseRef:      resolved.baseRef,
			TargetRef:    resolved.targetRef,
			ExcludeTests: in.ExcludeTests,
			Files:        make([]*wsmodel.DiffFileEntry, 0),
		}, nil
	}

	diffRefs := buildDiffRefArgs(resolved.baseRef, resolved.targetRef)
	tracked, excludedTests, err := s.collectTrackedDiffEntries(
		ctx, repoDir, diffRefs, resolved.baseRef, resolved.targetRef, in.ExcludeTests, filterPath, wantHunks,
	)
	if err != nil {
		return nil, err
	}

	allFiles := tracked
	if resolved.includeUntracked {
		untracked, untrackedExcluded := s.collectUntrackedDiffEntries(ctx, repoDir, in.ExcludeTests, filterPath, wantHunks)
		excludedTests += untrackedExcluded
		allFiles = append(allFiles, untracked...)
	}
	sort.Slice(allFiles, func(i, j int) bool { return allFiles[i].Path < allFiles[j].Path })

	var totalAdded, totalDeleted int32
	for _, f := range allFiles {
		totalAdded += f.Added
		totalDeleted += f.Deleted
	}
	return &wsmodel.GitDiffResult{
		WorktreeId:        worktreeID,
		RepoPath:          normRel,
		Scope:             scope,
		BaseRef:           resolved.baseRef,
		TargetRef:         resolved.targetRef,
		ExcludeTests:      in.ExcludeTests,
		ExcludedTestFiles: int32(excludedTests),
		TotalFiles:        int32(len(allFiles)),
		TotalAdded:        totalAdded,
		TotalDeleted:      totalDeleted,
		Files:             allFiles,
	}, nil
}

func (s *Service) resolveDiffScope(
	ctx context.Context,
	wt *model.Worktree,
	project *model.Project,
	repoDir, scope string,
	baseRef *string,
) (diffScopeResolution, error) {
	switch {
	case scope == "uncommitted":
		chk, _ := s.git.RunGit(ctx, repoDir, []string{"rev-parse", "--verify", "HEAD"}, nil, DefaultShortGitTimeout, false)
		base := EmptyTreeSHA
		if chk.ReturnCode == 0 {
			base = "HEAD"
		}
		return diffScopeResolution{baseRef: &base, includeUntracked: true}, nil
	case scope == "branch":
		return s.resolveBranchScope(ctx, wt, project, repoDir, baseRef)
	case scope == "latest_turn":
		return s.resolveLatestTurnScope(ctx, wt.ID)
	case strings.HasPrefix(scope, "turn:"):
		return s.resolveTurnScope(ctx, wt.ID, strings.TrimPrefix(scope, "turn:"))
	case strings.HasPrefix(scope, "commit:"):
		return s.resolveCommitScope(ctx, repoDir, strings.TrimPrefix(scope, "commit:"))
	default:
		return diffScopeResolution{}, errno.InvalidWorkspacePath.WithMessage(
			fmt.Sprintf("Unsupported diff scope: %s", scope),
		).WithDetails(map[string]string{"scope": scope})
	}
}

func (s *Service) resolveBranchScope(
	ctx context.Context,
	wt *model.Worktree,
	project *model.Project,
	repoDir string,
	baseRef *string,
) (diffScopeResolution, error) {
	if baseRef != nil && strings.TrimSpace(*baseRef) != "" {
		safeBase, err := ValidateGitRefArg(*baseRef, "base_ref")
		if err != nil {
			return diffScopeResolution{}, err
		}
		verify, _ := s.git.RunGit(ctx, repoDir, []string{"rev-parse", "--verify", "--end-of-options", safeBase + "^{commit}"}, nil, DefaultShortGitTimeout, false)
		if verify.ReturnCode != 0 {
			return diffScopeResolution{}, errno.New(
				errno.GitError.Code, "GIT_INVALID_REF", http.StatusBadRequest, false,
				fmt.Sprintf("Unknown base_ref: %s", safeBase),
			).WithDetails(map[string]string{"base_ref": safeBase})
		}
		resolvedBase := strings.TrimSpace(verify.StdoutText())
		if sha, ok := s.resolveMergeBaseWithHEAD(ctx, repoDir, resolvedBase); ok {
			return diffScopeResolution{baseRef: &sha, includeUntracked: true}, nil
		}
		return diffScopeResolution{baseRef: &resolvedBase, includeUntracked: true}, nil
	}

	var candidate string
	switch {
	case wt.BaseBranch != nil && strings.TrimSpace(*wt.BaseBranch) != "":
		candidate = *wt.BaseBranch
	case project.DefaultBranch != nil && strings.TrimSpace(*project.DefaultBranch) != "":
		candidate = *project.DefaultBranch
	default:
		if detected := s.detectDefaultBranch(ctx, repoDir, nil); detected != nil {
			candidate = *detected
		}
	}
	if candidate == "" {
		empty := EmptyTreeSHA
		return diffScopeResolution{baseRef: &empty, includeUntracked: true}, nil
	}
	// Defense-in-depth: validate persisted branch names before invoking any git command.
	safeBase, err := ValidateGitRefArg(candidate, "base_ref")
	if err != nil {
		return diffScopeResolution{}, err
	}

	// Unborn HEAD (fresh repository with no commits yet) safely falls back to EmptyTreeSHA.
	headChk, _ := s.git.RunGit(ctx, repoDir, []string{"rev-parse", "--verify", "HEAD"}, nil, DefaultShortGitTimeout, false)
	if headChk.ReturnCode != 0 {
		empty := EmptyTreeSHA
		return diffScopeResolution{baseRef: &empty, includeUntracked: true}, nil
	}
	verify, _ := s.git.RunGit(ctx, repoDir, []string{"rev-parse", "--verify", "--end-of-options", safeBase + "^{commit}"}, nil, DefaultShortGitTimeout, false)
	if verify.ReturnCode != 0 {
		empty := EmptyTreeSHA
		return diffScopeResolution{baseRef: &empty, includeUntracked: true}, nil
	}
	resolvedBase := strings.TrimSpace(verify.StdoutText())
	if sha, ok := s.resolveMergeBaseWithHEAD(ctx, repoDir, resolvedBase); ok {
		return diffScopeResolution{baseRef: &sha, includeUntracked: true}, nil
	}
	return diffScopeResolution{baseRef: &resolvedBase, includeUntracked: true}, nil
}

func (s *Service) resolveMergeBaseWithHEAD(ctx context.Context, repoDir, baseCommit string) (string, bool) {
	mb, _ := s.git.RunGit(ctx, repoDir, []string{"merge-base", "--end-of-options", baseCommit, "HEAD"}, nil, DefaultShortGitTimeout, false)
	if mb.ReturnCode != 0 {
		return "", false
	}
	sha := strings.TrimSpace(mb.StdoutText())
	return sha, sha != ""
}

func (s *Service) resolveLatestTurnScope(ctx context.Context, worktreeID string) (diffScopeResolution, error) {
	var node model.SessionNode
	err := s.db.ReaderDB.WithContext(ctx).
		Table("session_nodes").
		Joins("JOIN sessions ON session_nodes.session_id = sessions.id").
		Where("sessions.worktree_id = ? AND session_nodes.is_on_active_branch = 1 AND session_nodes.git_checkpoint_ref IS NOT NULL", worktreeID).
		Order("session_nodes.created_at DESC, session_nodes.seq DESC").
		Limit(1).
		First(&node).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return diffScopeResolution{emptyResult: true}, nil
		}
		return diffScopeResolution{}, fmt.Errorf("query latest turn checkpoint: %w", err)
	}
	if node.GitCheckpointRef == nil || *node.GitCheckpointRef == "" {
		return diffScopeResolution{emptyResult: true}, nil
	}
	ref := *node.GitCheckpointRef
	return diffScopeResolution{baseRef: &ref, includeUntracked: true}, nil
}

func (s *Service) resolveTurnScope(ctx context.Context, worktreeID, rawTurnID string) (diffScopeResolution, error) {
	cleaned := strings.TrimSpace(rawTurnID)
	if cleaned == "" {
		return diffScopeResolution{}, errno.InvalidWorkspacePath.WithMessage("turn scope requires a non-empty turn/node ID.")
	}
	var node model.SessionNode
	matchedByRun := false
	err := s.db.ReaderDB.WithContext(ctx).
		Table("session_nodes").
		Joins("JOIN sessions ON session_nodes.session_id = sessions.id").
		Where("sessions.worktree_id = ? AND session_nodes.node_id = ? AND session_nodes.git_checkpoint_ref IS NOT NULL", worktreeID, cleaned).
		Limit(1).
		First(&node).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = s.db.ReaderDB.WithContext(ctx).
			Table("session_nodes").
			Joins("JOIN sessions ON session_nodes.session_id = sessions.id").
			Where("sessions.worktree_id = ? AND session_nodes.run_id = ? AND session_nodes.git_checkpoint_ref IS NOT NULL", worktreeID, cleaned).
			Order("session_nodes.seq ASC").
			Limit(1).
			First(&node).Error
		matchedByRun = err == nil
	}
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return diffScopeResolution{}, errno.ResourceNotFound.WithMessage("Turn checkpoint not found.").
				WithDetails(map[string]string{"entity": "turn_checkpoint", "entity_id": cleaned})
		}
		return diffScopeResolution{}, fmt.Errorf("query turn checkpoint: %w", err)
	}
	if node.GitCheckpointRef == nil || *node.GitCheckpointRef == "" {
		return diffScopeResolution{}, errno.ResourceNotFound.WithMessage("Turn checkpoint not found.")
	}

	nextQ := s.db.ReaderDB.WithContext(ctx).
		Table("session_nodes").
		Where("session_id = ? AND is_on_active_branch = 1 AND seq > ? AND git_checkpoint_ref IS NOT NULL", node.SessionID, node.Seq)
	if matchedByRun && node.RunID != nil {
		nextQ = nextQ.Where("(run_id IS NULL OR run_id != ?)", *node.RunID)
	}
	var nextNode model.SessionNode
	nextErr := nextQ.Order("seq ASC").Limit(1).First(&nextNode).Error

	baseRef := *node.GitCheckpointRef
	if nextErr == nil && nextNode.GitCheckpointRef != nil && *nextNode.GitCheckpointRef != "" {
		targetRef := *nextNode.GitCheckpointRef
		return diffScopeResolution{baseRef: &baseRef, targetRef: &targetRef, includeUntracked: false}, nil
	}
	return diffScopeResolution{baseRef: &baseRef, includeUntracked: true}, nil
}

func (s *Service) resolveCommitScope(ctx context.Context, repoDir, rawSHA string) (diffScopeResolution, error) {
	safeSHA, err := ValidateGitRefArg(rawSHA, "commit")
	if err != nil {
		return diffScopeResolution{}, err
	}
	verify, _ := s.git.RunGit(ctx, repoDir, []string{"rev-parse", "--verify", "--end-of-options", safeSHA + "^{commit}"}, nil, DefaultShortGitTimeout, false)
	if verify.ReturnCode != 0 {
		return diffScopeResolution{}, errno.ResourceNotFound.WithMessage("Commit not found.").
			WithDetails(map[string]string{"entity": "commit", "entity_id": safeSHA})
	}
	commitSHA := strings.TrimSpace(verify.StdoutText())
	parent, _ := s.git.RunGit(ctx, repoDir, []string{"rev-parse", "--verify", commitSHA + "^"}, nil, DefaultShortGitTimeout, false)
	baseSHA := EmptyTreeSHA
	if parent.ReturnCode == 0 {
		if p := strings.TrimSpace(parent.StdoutText()); p != "" {
			baseSHA = p
		}
	}
	return diffScopeResolution{baseRef: &baseSHA, targetRef: &commitSHA, includeUntracked: false}, nil
}

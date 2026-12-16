package workspace

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	wsmodel "github.com/LunaY77/ello/server/biz/model/public/workspace"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// StageFiles stages selected repository-relative paths or all changes.
func (s *Service) StageFiles(
	ctx context.Context,
	worktreeID string,
	paths []string,
	allFiles bool,
	repoPath *string,
) (*wsmodel.GitStatusResult, error) {
	repoDir, _, _, err := s.resolveWorktreeRepoDir(ctx, worktreeID, repoPath)
	if err != nil {
		return nil, err
	}
	unlock := s.git.LockRepo(repoDir)
	var gitErr error
	if allFiles {
		_, gitErr = s.git.RunGit(ctx, repoDir, []string{"add", "-A"}, nil, DefaultGitTimeout, true)
	} else {
		if len(paths) == 0 {
			unlock()
			return nil, errno.InvalidWorkspacePath.WithMessage("paths must not be empty when all_files=false.")
		}
		safePaths, pErr := validatePathspecs(paths, "paths")
		if pErr != nil {
			unlock()
			return nil, pErr
		}
		args := append([]string{"add", "--"}, safePaths...)
		_, gitErr = s.git.RunGit(ctx, repoDir, args, nil, DefaultGitTimeout, true)
	}
	unlock()
	if gitErr != nil {
		return nil, gitErr
	}
	return s.GetStatus(ctx, worktreeID, repoPath)
}

// UnstageFiles unstages selected paths or all staged entries, handling unborn HEAD.
func (s *Service) UnstageFiles(
	ctx context.Context,
	worktreeID string,
	paths []string,
	allFiles bool,
	repoPath *string,
) (*wsmodel.GitStatusResult, error) {
	repoDir, _, _, err := s.resolveWorktreeRepoDir(ctx, worktreeID, repoPath)
	if err != nil {
		return nil, err
	}
	if !allFiles && len(paths) == 0 {
		return nil, errno.InvalidWorkspacePath.WithMessage("paths must not be empty when all_files=false.")
	}
	var safePaths []string
	if !allFiles {
		safePaths, err = validatePathspecs(paths, "paths")
		if err != nil {
			return nil, err
		}
	}

	unlock := s.git.LockRepo(repoDir)
	hasHeadRes, _ := s.git.RunGit(ctx, repoDir, []string{"rev-parse", "--verify", "HEAD"}, nil, DefaultShortGitTimeout, false)
	hasHead := hasHeadRes.ReturnCode == 0

	var gitErr error
	switch {
	case allFiles && hasHead:
		_, gitErr = s.git.RunGit(ctx, repoDir, []string{"reset", "HEAD"}, nil, DefaultGitTimeout, true)
	case allFiles && !hasHead:
		_, _ = s.git.RunGit(ctx, repoDir, []string{"rm", "--cached", "-r", "--quiet", "--", "."}, nil, DefaultGitTimeout, false)
	case hasHead:
		args := append([]string{"reset", "HEAD", "--"}, safePaths...)
		_, gitErr = s.git.RunGit(ctx, repoDir, args, nil, DefaultGitTimeout, true)
	default:
		args := append([]string{"rm", "--cached", "--quiet", "--"}, safePaths...)
		_, gitErr = s.git.RunGit(ctx, repoDir, args, nil, DefaultGitTimeout, true)
	}
	unlock()
	if gitErr != nil {
		return nil, gitErr
	}
	return s.GetStatus(ctx, worktreeID, repoPath)
}

func validatePathspecs(paths []string, label string) ([]string, error) {
	out := make([]string, 0, len(paths))
	for _, raw := range paths {
		safe, err := ValidateGitPathspec(raw, label)
		if err != nil {
			return nil, err
		}
		out = append(out, safe)
	}
	return out, nil
}

// GitCommitInput specifies commit parameters for POST /v1/worktrees/:wid/git/commit.
type GitCommitInput struct {
	Message             string
	StripAgentCoauthors bool
	Amend               bool
	AllowEmpty          bool
	RepoPath            *string
}

// Commit creates a Git commit from staged changes, stripping AI Co-Authored-By
// trailers by default and providing a safe fallback identity when git user.name
// or user.email is unconfigured.
func (s *Service) Commit(ctx context.Context, worktreeID string, in GitCommitInput) (*wsmodel.GitCommitResult, error) {
	repoDir, normRel, wt, err := s.resolveWorktreeRepoDir(ctx, worktreeID, in.RepoPath)
	if err != nil {
		return nil, err
	}
	finalMsg := in.Message
	strippedCount := 0
	if in.StripAgentCoauthors {
		finalMsg, strippedCount = StripAgentCoauthors(in.Message)
	}
	if strings.TrimSpace(finalMsg) == "" {
		return nil, errno.InvalidWorkspacePath.WithMessage("Commit message must not be empty.")
	}

	unlock := s.git.LockRepo(repoDir)
	idArgs := s.ensureIdentityArgs(ctx, repoDir, "Ello", "ello@ello.local")
	args := append(idArgs, "commit", "-F", "-")
	if in.Amend {
		args = append(args, "--amend")
	}
	if in.AllowEmpty {
		args = append(args, "--allow-empty")
	}
	if _, cErr := s.git.RunGit(ctx, repoDir, args, []byte(finalMsg), DefaultGitTimeout, true); cErr != nil {
		unlock()
		return nil, cErr
	}
	shaRes, shaErr := s.git.RunGit(ctx, repoDir, []string{"rev-parse", "HEAD"}, nil, DefaultShortGitTimeout, true)
	if shaErr != nil {
		unlock()
		return nil, shaErr
	}
	shortRes, shortErr := s.git.RunGit(ctx, repoDir, []string{"rev-parse", "--short", "HEAD"}, nil, DefaultShortGitTimeout, true)
	if shortErr != nil {
		unlock()
		return nil, shortErr
	}
	branchRes, _ := s.git.RunGit(ctx, repoDir, []string{"symbolic-ref", "--short", "HEAD"}, nil, DefaultShortGitTimeout, false)
	unlock()

	sha := strings.TrimSpace(shaRes.StdoutText())
	shortSHA := strings.TrimSpace(shortRes.StdoutText())
	branch := ""
	if branchRes.ReturnCode == 0 {
		branch = strings.TrimSpace(branchRes.StdoutText())
	}

	s.emitGitOutboxEvent(ctx, wt.ProjectID, worktreeID, gitOutboxPatch{
		Action:    "commit",
		CommitSHA: sha,
		Branch:    branch,
	})
	return &wsmodel.GitCommitResult{
		WorktreeId:             worktreeID,
		RepoPath:               normRel,
		CommitSha:              sha,
		ShortSha:               shortSHA,
		Branch:                 branch,
		Message:                finalMsg,
		StrippedCoauthorsCount: int32(strippedCount),
	}, nil
}

// GitMergeInput specifies merge/squash options for POST /v1/worktrees/:wid/git/merge.
type GitMergeInput struct {
	SourceBranch        string
	Strategy            string
	Message             *string
	StripAgentCoauthors bool
	NoFF                bool
	RepoPath            *string
}

// Merge merges or squashes sourceBranch into the Worktree's current branch,
// stripping AI Co-Authored-By lines and classifying merge conflicts.
func (s *Service) Merge(ctx context.Context, worktreeID string, in GitMergeInput) (*wsmodel.GitMergeResult, error) {
	strategy := strings.TrimSpace(in.Strategy)
	if strategy == "" {
		strategy = "merge"
	}
	if !IsValidMergeStrategy(strategy) {
		return nil, errno.ValidationError.WithMessage("Invalid merge strategy.")
	}
	repoDir, normRel, wt, err := s.resolveWorktreeRepoDir(ctx, worktreeID, in.RepoPath)
	if err != nil {
		return nil, err
	}
	safeSource, err := ValidateGitRefArg(in.SourceBranch, "source_branch")
	if err != nil {
		return nil, err
	}

	unlock := s.git.LockRepo(repoDir)
	defer unlock()

	branchRes, _ := s.git.RunGit(ctx, repoDir, []string{"symbolic-ref", "--short", "HEAD"}, nil, DefaultShortGitTimeout, false)
	targetBranch := ""
	if branchRes.ReturnCode == 0 {
		targetBranch = strings.TrimSpace(branchRes.StdoutText())
	}

	switch strategy {
	case "ff_only":
		if _, err := s.git.RunGit(ctx, repoDir, []string{"merge", "--ff-only", "--", safeSource}, nil, DefaultGitTimeout, true); err != nil {
			return nil, err
		}
		shaRes, err := s.git.RunGit(ctx, repoDir, []string{"rev-parse", "HEAD"}, nil, DefaultShortGitTimeout, true)
		if err != nil {
			return nil, err
		}
		sha := strings.TrimSpace(shaRes.StdoutText())
		s.emitGitOutboxEvent(ctx, wt.ProjectID, worktreeID, gitOutboxPatch{
			Action: "merge", Strategy: "ff_only", CommitSHA: sha,
		})
		return &wsmodel.GitMergeResult{
			WorktreeId:   worktreeID,
			RepoPath:     normRel,
			CommitSha:    sha,
			SourceBranch: safeSource,
			TargetBranch: targetBranch,
			Strategy:     "ff_only",
			FastForward:  true,
		}, nil
	case "squash":
		return s.mergeSquashLocked(ctx, wt.ProjectID, worktreeID, repoDir, normRel, safeSource, targetBranch, in.Message, in.StripAgentCoauthors)
	default:
		return s.mergeRegularLocked(ctx, wt.ProjectID, worktreeID, repoDir, normRel, safeSource, targetBranch, in.Message, in.StripAgentCoauthors, in.NoFF)
	}
}

func (s *Service) mergeSquashLocked(
	ctx context.Context,
	projectID, worktreeID, repoDir, normRel, safeSource, targetBranch string,
	message *string,
	stripCoauthors bool,
) (*wsmodel.GitMergeResult, error) {
	res, err := s.git.RunGit(ctx, repoDir, []string{"merge", "--squash", "--", safeSource}, nil, DefaultGitTimeout, false)
	if err != nil {
		return nil, err
	}
	if err := s.checkMergeConflict(ctx, repoDir, res); err != nil {
		return nil, err
	}
	rawMsg := fmt.Sprintf("Squash merge branch '%s'", safeSource)
	if message != nil {
		rawMsg = *message
	} else if sqMsg, ok := s.readGitFile(ctx, repoDir, "SQUASH_MSG"); ok && strings.TrimSpace(sqMsg) != "" {
		rawMsg = sqMsg
	}
	finalMsg, stripped := applyCoauthorPolicy(rawMsg, stripCoauthors, fmt.Sprintf("Squash merge branch '%s'", safeSource))
	idArgs := s.ensureIdentityArgs(ctx, repoDir, "Ello", "ello@ello.local")
	if _, err := s.git.RunGit(ctx, repoDir, append(idArgs, "commit", "-F", "-"), []byte(finalMsg), DefaultGitTimeout, true); err != nil {
		return nil, err
	}
	shaRes, err := s.git.RunGit(ctx, repoDir, []string{"rev-parse", "HEAD"}, nil, DefaultShortGitTimeout, true)
	if err != nil {
		return nil, err
	}
	sha := strings.TrimSpace(shaRes.StdoutText())
	s.emitGitOutboxEvent(ctx, projectID, worktreeID, gitOutboxPatch{
		Action: "merge", Strategy: "squash", CommitSHA: sha,
	})
	return &wsmodel.GitMergeResult{
		WorktreeId:             worktreeID,
		RepoPath:               normRel,
		CommitSha:              sha,
		SourceBranch:           safeSource,
		TargetBranch:           targetBranch,
		Strategy:               "squash",
		FastForward:            false,
		StrippedCoauthorsCount: int32(stripped),
	}, nil
}

func (s *Service) mergeRegularLocked(
	ctx context.Context,
	projectID, worktreeID, repoDir, normRel, safeSource, targetBranch string,
	message *string,
	stripCoauthors, noFF bool,
) (*wsmodel.GitMergeResult, error) {
	headBeforeRes, err := s.git.RunGit(ctx, repoDir, []string{"rev-parse", "HEAD"}, nil, DefaultShortGitTimeout, true)
	if err != nil {
		return nil, err
	}
	headBefore := strings.TrimSpace(headBeforeRes.StdoutText())

	args := []string{"merge", "--no-commit"}
	if noFF || message != nil {
		args = append(args, "--no-ff")
	}
	args = append(args, "--", safeSource)
	res, err := s.git.RunGit(ctx, repoDir, args, nil, DefaultGitTimeout, false)
	if err != nil {
		return nil, err
	}
	if err := s.checkMergeConflict(ctx, repoDir, res); err != nil {
		return nil, err
	}

	if _, hasMergeHead := s.readGitFile(ctx, repoDir, "MERGE_HEAD"); !hasMergeHead {
		shaRes, sErr := s.git.RunGit(ctx, repoDir, []string{"rev-parse", "HEAD"}, nil, DefaultShortGitTimeout, true)
		if sErr != nil {
			return nil, sErr
		}
		sha := strings.TrimSpace(shaRes.StdoutText())
		return &wsmodel.GitMergeResult{
			WorktreeId:   worktreeID,
			RepoPath:     normRel,
			CommitSha:    sha,
			SourceBranch: safeSource,
			TargetBranch: targetBranch,
			Strategy:     "merge",
			FastForward:  sha != headBefore,
		}, nil
	}

	rawMsg := fmt.Sprintf("Merge branch '%s'", safeSource)
	if message != nil {
		rawMsg = *message
	} else if mergeMsg, ok := s.readGitFile(ctx, repoDir, "MERGE_MSG"); ok && strings.TrimSpace(mergeMsg) != "" {
		rawMsg = mergeMsg
	}
	finalMsg, stripped := applyCoauthorPolicy(rawMsg, stripCoauthors, fmt.Sprintf("Merge branch '%s'", safeSource))
	idArgs := s.ensureIdentityArgs(ctx, repoDir, "Ello", "ello@ello.local")
	if _, err := s.git.RunGit(ctx, repoDir, append(idArgs, "commit", "-F", "-"), []byte(finalMsg), DefaultGitTimeout, true); err != nil {
		return nil, err
	}
	shaRes, err := s.git.RunGit(ctx, repoDir, []string{"rev-parse", "HEAD"}, nil, DefaultShortGitTimeout, true)
	if err != nil {
		return nil, err
	}
	sha := strings.TrimSpace(shaRes.StdoutText())
	s.emitGitOutboxEvent(ctx, projectID, worktreeID, gitOutboxPatch{
		Action: "merge", Strategy: "merge", CommitSHA: sha,
	})
	return &wsmodel.GitMergeResult{
		WorktreeId:             worktreeID,
		RepoPath:               normRel,
		CommitSha:              sha,
		SourceBranch:           safeSource,
		TargetBranch:           targetBranch,
		Strategy:               "merge",
		FastForward:            false,
		StrippedCoauthorsCount: int32(stripped),
	}, nil
}

func applyCoauthorPolicy(rawMsg string, strip bool, fallback string) (string, int) {
	finalMsg := rawMsg
	stripped := 0
	if strip {
		finalMsg, stripped = StripAgentCoauthors(rawMsg)
	}
	if strings.TrimSpace(finalMsg) == "" {
		finalMsg = fallback
	}
	return finalMsg, stripped
}

func (s *Service) checkMergeConflict(ctx context.Context, repoDir string, res CommandResult) error {
	if res.ReturnCode == 0 {
		return nil
	}
	confRes, _ := s.git.RunGit(ctx, repoDir, []string{"diff", "--name-only", "--diff-filter=U"}, nil, DefaultShortGitTimeout, false)
	conflicted := make([]string, 0, 4)
	for _, line := range strings.Split(strings.ReplaceAll(confRes.StdoutText(), "\r\n", "\n"), "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			conflicted = append(conflicted, trimmed)
		}
	}
	if len(conflicted) > 0 {
		return errno.New(
			errno.Conflict.Code, "GIT_MERGE_CONFLICT", http.StatusConflict, false,
			fmt.Sprintf("Merge conflict in %d file(s).", len(conflicted)),
		).WithDetails(map[string]string{"conflicted_files": strings.Join(conflicted, ",")})
	}
	stderr := strings.TrimSpace(res.StderrText())
	if stderr == "" {
		stderr = strings.TrimSpace(res.StdoutText())
	}
	return buildClassifiedGitErr(stderr, []string{"merge"}, res.ReturnCode)
}

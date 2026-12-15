package workspace

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/query"
	wsmodel "github.com/LunaY77/ello/server/biz/model/public/workspace"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// StageFiles stages selected repository-relative paths or all changes (HTTP-182).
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

// UnstageFiles unstages selected paths or all staged entries, handling unborn HEAD (HTTP-184).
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
// or user.email is unconfigured (HTTP-172).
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

	s.emitGitOutboxEvent(ctx, wt.ProjectID, worktreeID, map[string]any{
		"action":     "commit",
		"commit_sha": sha,
		"branch":     branch,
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
// stripping AI Co-Authored-By lines and classifying merge conflicts (HTTP-179).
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
		s.emitGitOutboxEvent(ctx, wt.ProjectID, worktreeID, map[string]any{
			"action": "merge", "strategy": "ff_only", "commit_sha": sha,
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
	s.emitGitOutboxEvent(ctx, projectID, worktreeID, map[string]any{
		"action": "merge", "strategy": "squash", "commit_sha": sha,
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
	s.emitGitOutboxEvent(ctx, projectID, worktreeID, map[string]any{
		"action": "merge", "strategy": "merge", "commit_sha": sha,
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

// GitPushInput specifies push options for POST /v1/worktrees/:wid/git/push.
type GitPushInput struct {
	Remote         string
	Branch         *string
	SetUpstream    bool
	ForceWithLease bool
	RepoPath       *string
}

// Push explicitly executes `git push` with remote-config allowlisting, refspec
// injection guards, and URL credential redaction (HTTP-180).
func (s *Service) Push(ctx context.Context, worktreeID string, in GitPushInput) (*wsmodel.GitPushResult, error) {
	repoDir, normRel, _, err := s.resolveWorktreeRepoDir(ctx, worktreeID, in.RepoPath)
	if err != nil {
		return nil, err
	}
	remote := strings.TrimSpace(in.Remote)
	if remote == "" {
		remote = "origin"
	}
	safeRemote, err := ValidateGitRemoteName(remote, "remote")
	if err != nil {
		return nil, err
	}
	// Verify remote exists in the repository's git config (blocks arbitrary external URLs).
	remoteChk, rErr := s.git.RunGit(ctx, repoDir, []string{"remote", "get-url", "--", safeRemote}, nil, DefaultShortGitTimeout, false)
	if rErr != nil {
		return nil, rErr
	}
	if remoteChk.ReturnCode != 0 {
		return nil, errno.InvalidWorkspacePath.WithMessage(
			fmt.Sprintf("Unknown or unconfigured git remote: %s", safeRemote),
		).WithDetails(map[string]string{"field": "remote", "remote": safeRemote})
	}

	var safeBranch string
	if in.Branch != nil && strings.TrimSpace(*in.Branch) != "" {
		safeBranch, err = ValidateGitBranchArg(*in.Branch, "branch")
		if err != nil {
			return nil, err
		}
	} else {
		sym, symErr := s.git.RunGit(ctx, repoDir, []string{"symbolic-ref", "--short", "HEAD"}, nil, DefaultShortGitTimeout, true)
		if symErr != nil {
			return nil, symErr
		}
		safeBranch, err = ValidateGitBranchArg(sym.StdoutText(), "branch")
		if err != nil {
			return nil, err
		}
	}

	args := []string{"push"}
	if in.SetUpstream {
		args = append(args, "--set-upstream")
	}
	if in.ForceWithLease {
		args = append(args, "--force-with-lease")
	}
	args = append(args, "--", safeRemote, safeBranch)

	unlock := s.git.LockRepo(repoDir)
	res, pErr := s.git.RunGit(ctx, repoDir, args, nil, DefaultPushTimeout, true)
	unlock()
	if pErr != nil {
		return nil, pErr
	}
	return &wsmodel.GitPushResult{
		WorktreeId: worktreeID,
		RepoPath:   normRel,
		Remote:     safeRemote,
		Branch:     safeBranch,
		Output:     RedactURLCredentialsInText(strings.TrimSpace(res.StdoutText() + res.StderrText())),
	}, nil
}

// CreateCheckpoint creates a non-intrusive `git stash create` snapshot pinned
// under `refs/ello/checkpoints/<ref>` without mutating user stash/history (HTTP-171).
func (s *Service) CreateCheckpoint(
	ctx context.Context,
	worktreeID, message string,
	repoPath *string,
) (*wsmodel.GitCheckpointResult, error) {
	repoDir, normRel, _, err := s.resolveWorktreeRepoDir(ctx, worktreeID, repoPath)
	if err != nil {
		return nil, err
	}
	unlock := s.git.LockRepo(repoDir)
	defer unlock()
	return s.createCheckpointLocked(ctx, worktreeID, repoDir, normRel, message)
}

func (s *Service) createCheckpointLocked(
	ctx context.Context,
	worktreeID, repoDir, normRel, message string,
) (*wsmodel.GitCheckpointResult, error) {
	if strings.TrimSpace(message) == "" {
		message = "ello-checkpoint"
	}
	headRes, err := s.git.RunGit(ctx, repoDir, []string{"rev-parse", "--verify", "HEAD"}, nil, DefaultShortGitTimeout, false)
	if err != nil {
		return nil, err
	}
	if headRes.ReturnCode != 0 {
		return nil, errno.New(
			errno.GitError.Code, "GIT_UNBORN_HEAD", http.StatusBadRequest, false,
			"Cannot create checkpoint in a repository with no commits yet.",
		)
	}
	headOID := strings.TrimSpace(headRes.StdoutText())
	idArgs := s.ensureIdentityArgs(ctx, repoDir, "Ello Checkpoint", "checkpoint@ello.local")
	stashArgs := append(idArgs, "stash", "create", message)
	stashRes, err := s.git.RunGit(ctx, repoDir, stashArgs, nil, DefaultGitTimeout, true)
	if err != nil {
		return nil, err
	}
	stashOID := strings.TrimSpace(stashRes.StdoutText())
	hasChanges := stashOID != ""
	checkpointRef := headOID
	if hasChanges {
		checkpointRef = stashOID
	}
	_, _ = s.git.RunGit(ctx, repoDir, []string{"update-ref", "refs/ello/checkpoints/" + checkpointRef, checkpointRef}, nil, DefaultShortGitTimeout, false)

	return &wsmodel.GitCheckpointResult{
		WorktreeId:      worktreeID,
		RepoPath:        normRel,
		CheckpointRef:   checkpointRef,
		HeadOid:         headOID,
		HasLocalChanges: hasChanges,
		CreatedAt:       FormatUTCNow(),
	}, nil
}

// RestoreCheckpoint restores the working tree and index to checkpointRef,
// optionally creating a pre-restore backup checkpoint and cleaning untracked files (HTTP-181).
func (s *Service) RestoreCheckpoint(
	ctx context.Context,
	worktreeID, checkpointRef string,
	createBackup, cleanUntracked bool,
	repoPath *string,
) (*wsmodel.GitCheckpointRestoreResult, error) {
	repoDir, normRel, wt, err := s.resolveWorktreeRepoDir(ctx, worktreeID, repoPath)
	if err != nil {
		return nil, err
	}
	safeRef, err := ValidateGitRefArg(checkpointRef, "checkpoint_ref")
	if err != nil {
		return nil, err
	}

	unlock := s.git.LockRepo(repoDir)
	verify, vErr := s.git.RunGit(ctx, repoDir, []string{"rev-parse", "--verify", safeRef + "^{commit}"}, nil, DefaultShortGitTimeout, false)
	if vErr != nil {
		unlock()
		return nil, vErr
	}
	if verify.ReturnCode != 0 {
		unlock()
		return nil, errno.ResourceNotFound.WithMessage("Git checkpoint not found.").
			WithDetails(map[string]string{"entity": "git_checkpoint", "entity_id": safeRef})
	}
	resolvedRef := strings.TrimSpace(verify.StdoutText())

	var backupRef *string
	if createBackup {
		backup, bErr := s.createCheckpointLocked(ctx, worktreeID, repoDir, normRel, "ello-pre-restore")
		if bErr != nil {
			unlock()
			return nil, bErr
		}
		ref := backup.CheckpointRef
		backupRef = &ref
	}

	if _, rErr := s.git.RunGit(ctx, repoDir, []string{"read-tree", "--reset", "-u", resolvedRef + "^{tree}"}, nil, DefaultGitTimeout, true); rErr != nil {
		unlock()
		return nil, rErr
	}
	if idxTree, ok := s.resolveStashIndexTree(ctx, repoDir, resolvedRef); ok {
		if _, iErr := s.git.RunGit(ctx, repoDir, []string{"read-tree", idxTree}, nil, DefaultGitTimeout, true); iErr != nil {
			unlock()
			return nil, iErr
		}
	} else {
		if _, iErr := s.git.RunGit(ctx, repoDir, []string{"read-tree", "HEAD"}, nil, DefaultGitTimeout, true); iErr != nil {
			unlock()
			return nil, iErr
		}
	}
	if cleanUntracked {
		if _, cErr := s.git.RunGit(ctx, repoDir, []string{"clean", "-fd"}, nil, DefaultGitTimeout, true); cErr != nil {
			unlock()
			return nil, cErr
		}
	}
	unlock()

	s.emitGitOutboxEvent(ctx, wt.ProjectID, worktreeID, map[string]any{
		"action":       "checkpoint_restored",
		"restored_ref": resolvedRef,
	})
	return &wsmodel.GitCheckpointRestoreResult{
		WorktreeId:          worktreeID,
		RepoPath:            normRel,
		RestoredRef:         resolvedRef,
		BackupCheckpointRef: backupRef,
		RestoredAt:          FormatUTCNow(),
	}, nil
}

func (s *Service) ensureIdentityArgs(ctx context.Context, repoDir, fallbackName, fallbackEmail string) []string {
	args := make([]string, 0, 4)
	nameRes, _ := s.git.RunGit(ctx, repoDir, []string{"config", "--get", "user.name"}, nil, DefaultShortGitTimeout, false)
	if nameRes.ReturnCode != 0 || strings.TrimSpace(nameRes.StdoutText()) == "" {
		args = append(args, "-c", "user.name="+fallbackName)
	}
	emailRes, _ := s.git.RunGit(ctx, repoDir, []string{"config", "--get", "user.email"}, nil, DefaultShortGitTimeout, false)
	if emailRes.ReturnCode != 0 || strings.TrimSpace(emailRes.StdoutText()) == "" {
		args = append(args, "-c", "user.email="+fallbackEmail)
	}
	return args
}

func (s *Service) resolveStashIndexTree(ctx context.Context, repoDir, resolvedRef string) (string, bool) {
	p2, _ := s.git.RunGit(ctx, repoDir, []string{"rev-parse", "--verify", resolvedRef + "^2"}, nil, DefaultShortGitTimeout, false)
	if p2.ReturnCode != 0 {
		return "", false
	}
	subj, _ := s.git.RunGit(ctx, repoDir, []string{"log", "-1", "--format=%s", resolvedRef + "^2"}, nil, DefaultShortGitTimeout, false)
	if subj.ReturnCode != 0 || !strings.HasPrefix(strings.TrimSpace(subj.StdoutText()), "index on ") {
		return "", false
	}
	treeRes, _ := s.git.RunGit(ctx, repoDir, []string{"rev-parse", "--verify", resolvedRef + "^2^{tree}"}, nil, DefaultShortGitTimeout, false)
	if treeRes.ReturnCode != 0 {
		return "", false
	}
	return strings.TrimSpace(treeRes.StdoutText()), true
}

func (s *Service) emitGitOutboxEvent(ctx context.Context, projectID, worktreeID string, patch map[string]any) {
	if s.db == nil {
		return
	}
	committed, err := s.db.WriteTxWithEvents(ctx, func(_ *query.Query) ([]dal.OutboxEvent, error) {
		return []dal.OutboxEvent{
			{
				Entity:   "git",
				Action:   dal.ChangeActionUpdated,
				EntityID: worktreeID,
				Scope:    map[string]string{"project_id": projectID, "worktree_id": worktreeID},
				Patch:    patch,
			},
		}, nil
	})
	if err == nil {
		s.notifyCommittedEvents(committed)
	}
}

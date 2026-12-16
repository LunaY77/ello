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

// GitPushInput specifies push options for POST /v1/worktrees/:wid/git/push.
type GitPushInput struct {
	Remote         string
	Branch         *string
	SetUpstream    bool
	ForceWithLease bool
	RepoPath       *string
}

// Push explicitly executes `git push` with remote-config allowlisting, refspec
// injection guards, and URL credential redaction.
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
// under `refs/ello/checkpoints/<ref>` without mutating user stash/history.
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
// optionally creating a pre-restore backup checkpoint and cleaning untracked files.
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

	s.emitGitOutboxEvent(ctx, wt.ProjectID, worktreeID, gitOutboxPatch{
		Action:      "checkpoint_restored",
		RestoredRef: resolvedRef,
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

func (s *Service) emitGitOutboxEvent(ctx context.Context, projectID, worktreeID string, patch any) {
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

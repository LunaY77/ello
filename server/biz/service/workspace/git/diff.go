package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/bluekeyes/go-gitdiff/gitdiff"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	wsmodel "github.com/LunaY77/ello/server/biz/model/public/workspace"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	// MaxDiffFileBytes caps individual file diffs at 2 MiB before marking truncated=true.
	MaxDiffFileBytes = 2 * 1024 * 1024
	binarySniffBytes = 8192
)

var (
	symlinkModeRe = regexp.MustCompile(
		`^(?:old|new|deleted file|new file)\s+mode\s+120000\b` +
			`|^mode\s+120000\b` +
			`|^index\s+[0-9a-fA-F]+\.\.[0-9a-fA-F]+\s+120000\b`,
	)
	diffGitHeaderRe = regexp.MustCompile(`^diff --git a/(.+) b/(.+)$`)
	hunkHeaderRe    = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)
)

// WorktreeResolver decouples Git status/diff/mutation operations from the root
// workspace.Service so workspace/git remains a clean leaf package.
type WorktreeResolver interface {
	ResolveWorktreeRepoDir(ctx context.Context, worktreeID string, repoPath *string) (repoDir, normRel string, wt *model.Worktree, err error)
	RequireProject(ctx context.Context, projectID string) (*model.Project, error)
	DetectDefaultBranch(ctx context.Context, repoReal string, fallback *string) *string
	NotifyCommittedEvents(events []*model.ChangeEvent)
}

// OperationsConfig wires DAL, Git runner, resolver, and optional commit drafting.
type OperationsConfig struct {
	DB             *dal.DBPair
	Runner         *Runner
	Resolver       WorktreeResolver
	DraftGenerator CommitDraftGenerator
}

// Operations implements Git status, 5-dimensional diff, hunk patching,
// checkpoints, and staging/commit/merge/push mutations for managed worktrees.
type Operations struct {
	db             *dal.DBPair
	git            *Runner
	resolver       WorktreeResolver
	draftGenerator CommitDraftGenerator
}

// NewOperations constructs a Git Operations service.
func NewOperations(cfg OperationsConfig) *Operations {
	runner := cfg.Runner
	if runner == nil {
		runner = NewRunner(nil)
	}
	return &Operations{
		db:             cfg.DB,
		git:            runner,
		resolver:       cfg.Resolver,
		draftGenerator: cfg.DraftGenerator,
	}
}

// --- Git Status (porcelain v2 -z) ---

// GetStatus executes `git status --porcelain=v2 --branch -z -uall` and returns
// structured staged, unstaged, untracked, and conflicted entries.
func (o *Operations) GetStatus(ctx context.Context, worktreeID string, repoPath *string) (*wsmodel.GitStatusResult, error) {
	repoDir, normRel, _, err := o.resolver.ResolveWorktreeRepoDir(ctx, worktreeID, repoPath)
	if err != nil {
		return nil, err
	}
	res, err := o.git.RunGit(ctx, repoDir, []string{"status", "--porcelain=v2", "--branch", "-z", "-uall"}, nil, DefaultGitTimeout, true)
	if err != nil {
		return nil, err
	}
	return ParsePorcelainV2Z(res.Stdout, worktreeID, normRel), nil
}

// ParsePorcelainV2Z parses NUL-delimited `git status --porcelain=v2 --branch -z` output.
func ParsePorcelainV2Z(raw []byte, worktreeID, repoPath string) *wsmodel.GitStatusResult {
	tokens := bytes.Split(raw, []byte{0})
	out := &wsmodel.GitStatusResult{
		WorktreeId: worktreeID,
		RepoPath:   repoPath,
		Staged:     make([]*wsmodel.GitStatusEntry, 0),
		Unstaged:   make([]*wsmodel.GitStatusEntry, 0),
		Untracked:  make([]string, 0),
		Conflicted: make([]*wsmodel.GitStatusEntry, 0),
	}
	for idx := 0; idx < len(tokens); {
		tok := tokens[idx]
		idx++
		if len(tok) == 0 {
			continue
		}
		line := string(tok)
		if strings.HasPrefix(line, "# ") {
			applyBranchHeader(line, out)
			continue
		}
		idx = handlePorcelainV2Entry(line, tokens, idx, out)
	}
	out.IsClean = len(out.Staged) == 0 && len(out.Unstaged) == 0 && len(out.Untracked) == 0 && len(out.Conflicted) == 0
	return out
}

func applyBranchHeader(line string, out *wsmodel.GitStatusResult) {
	switch {
	case strings.HasPrefix(line, "# branch.oid "):
		val := strings.TrimSpace(strings.TrimPrefix(line, "# branch.oid "))
		if val != "(initial)" && val != "" {
			out.HeadOid = &val
		}
	case strings.HasPrefix(line, "# branch.head "):
		val := strings.TrimSpace(strings.TrimPrefix(line, "# branch.head "))
		if val != "(detached)" {
			out.Branch = val
		}
	case strings.HasPrefix(line, "# branch.upstream "):
		val := strings.TrimSpace(strings.TrimPrefix(line, "# branch.upstream "))
		if val != "" {
			out.Upstream = &val
		}
	case strings.HasPrefix(line, "# branch.ab "):
		fields := strings.Fields(strings.TrimPrefix(line, "# branch.ab "))
		if len(fields) >= 2 {
			if a, err := strconv.Atoi(fields[0]); err == nil {
				out.Ahead = int32(absInt(a))
			}
			if b, err := strconv.Atoi(fields[1]); err == nil {
				out.Behind = int32(absInt(b))
			}
		}
	}
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func handlePorcelainV2Entry(line string, tokens [][]byte, idx int, out *wsmodel.GitStatusResult) int {
	switch {
	case strings.HasPrefix(line, "? "):
		out.Untracked = append(out.Untracked, line[2:])
	case strings.HasPrefix(line, "1 "):
		parts := strings.SplitN(line, " ", 9)
		if len(parts) >= 9 {
			appendXYEntry(parts[1], parts[8], nil, out)
		}
	case strings.HasPrefix(line, "2 "):
		parts := strings.SplitN(line, " ", 10)
		var origPath *string
		if idx < len(tokens) {
			p := string(tokens[idx])
			origPath = &p
		}
		idx++
		if len(parts) >= 10 {
			appendXYEntry(parts[1], parts[9], origPath, out)
		}
	case strings.HasPrefix(line, "u "):
		parts := strings.SplitN(line, " ", 11)
		if len(parts) >= 11 {
			xCode, yCode := splitXY(parts[1])
			out.Conflicted = append(out.Conflicted, &wsmodel.GitStatusEntry{
				Path:         parts[10],
				Status:       "unmerged",
				IndexCode:    xCode,
				WorktreeCode: yCode,
			})
		}
	}
	return idx
}

func splitXY(xy string) (string, string) {
	x, y := ".", "."
	if len(xy) >= 1 {
		x = xy[:1]
	}
	if len(xy) >= 2 {
		y = xy[1:2]
	}
	return x, y
}

func appendXYEntry(xy, path string, origPath *string, out *wsmodel.GitStatusResult) {
	xCode, yCode := splitXY(xy)
	if xCode != "." {
		out.Staged = append(out.Staged, &wsmodel.GitStatusEntry{
			Path:         path,
			OrigPath:     origPath,
			Status:       mapGitStatusChar(xCode),
			IndexCode:    xCode,
			WorktreeCode: yCode,
		})
	}
	if yCode != "." {
		out.Unstaged = append(out.Unstaged, &wsmodel.GitStatusEntry{
			Path:         path,
			OrigPath:     origPath,
			Status:       mapGitStatusChar(yCode),
			IndexCode:    xCode,
			WorktreeCode: yCode,
		})
	}
}

func mapGitStatusChar(code string) string {
	switch code {
	case "A":
		return "added"
	case "M":
		return "modified"
	case "D":
		return "deleted"
	case "R":
		return "renamed"
	case "C":
		return "copied"
	case "T":
		return "typechanged"
	case "U":
		return "unmerged"
	default:
		return "modified"
	}
}

// --- 5-Dimensional Diff ---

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

// ParsedFileHunks groups structured diff hunks and truncation state for one file.
type ParsedFileHunks struct {
	Hunks     []*wsmodel.DiffHunk
	Truncated bool
}

type numstatItem struct {
	path     string
	oldPath  *string
	added    int32
	deleted  int32
	isBinary bool
}

type nameStatusItem struct {
	status  string
	oldPath *string
}

// GetDiff computes a 5-dimensional structured diff (`uncommitted`, `branch`,
// `latest_turn`, `turn:{id}`, `commit:{sha}`) with optional test exclusion,
// binary detection, and 2 MiB truncation.
func (o *Operations) GetDiff(ctx context.Context, worktreeID string, in DiffQueryInput) (*wsmodel.GitDiffResult, error) {
	scope := strings.TrimSpace(in.Scope)
	if scope == "" {
		scope = "uncommitted"
	}
	repoDir, normRel, wt, err := o.resolver.ResolveWorktreeRepoDir(ctx, worktreeID, in.RepoPath)
	if err != nil {
		return nil, err
	}
	project, err := o.resolver.RequireProject(ctx, wt.ProjectID)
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

	resolved, err := o.resolveDiffScope(ctx, wt, project, repoDir, scope, in.BaseRef)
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
	tracked, excludedTests, err := o.collectTrackedDiffEntries(
		ctx, repoDir, diffRefs, resolved.baseRef, resolved.targetRef, in.ExcludeTests, filterPath, wantHunks,
	)
	if err != nil {
		return nil, err
	}

	allFiles := tracked
	if resolved.includeUntracked {
		untracked, untrackedExcluded, uErr := o.collectUntrackedDiffEntries(ctx, repoDir, in.ExcludeTests, filterPath, wantHunks)
		if uErr != nil {
			return nil, uErr
		}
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

func (o *Operations) resolveDiffScope(
	ctx context.Context,
	wt *model.Worktree,
	project *model.Project,
	repoDir, scope string,
	baseRef *string,
) (diffScopeResolution, error) {
	switch {
	case scope == "uncommitted":
		chk, err := o.git.RunGit(ctx, repoDir, []string{"rev-parse", "--verify", "HEAD"}, nil, DefaultShortGitTimeout, false)
		if err != nil {
			return diffScopeResolution{}, err
		}
		base := EmptyTreeSHA
		if chk.ReturnCode == 0 {
			base = "HEAD"
		}
		return diffScopeResolution{baseRef: &base, includeUntracked: true}, nil
	case scope == "branch":
		return o.resolveBranchScope(ctx, wt, project, repoDir, baseRef)
	case scope == "latest_turn":
		return o.resolveLatestTurnScope(ctx, wt.ID)
	case strings.HasPrefix(scope, "turn:"):
		return o.resolveTurnScope(ctx, wt.ID, strings.TrimPrefix(scope, "turn:"))
	case strings.HasPrefix(scope, "commit:"):
		return o.resolveCommitScope(ctx, repoDir, strings.TrimPrefix(scope, "commit:"))
	default:
		return diffScopeResolution{}, errno.WorkspaceInvalidPath.WithMessage(
			fmt.Sprintf("Unsupported diff scope: %s", scope),
		).WithDetails(map[string]string{"scope": scope})
	}
}

func (o *Operations) resolveBranchScope(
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
		verify, vErr := o.git.RunGit(ctx, repoDir, []string{"rev-parse", "--verify", "--end-of-options", safeBase + "^{commit}"}, nil, DefaultShortGitTimeout, false)
		if vErr != nil {
			return diffScopeResolution{}, vErr
		}
		if verify.ReturnCode != 0 {
			return diffScopeResolution{}, errno.WorkspaceGitError.
				WithMessage(fmt.Sprintf("Unknown base_ref: %s", safeBase)).
				WithDetails(map[string]string{"reason": "git_invalid_ref", "base_ref": safeBase}).
				WithDiagnosis(errno.CategoryValidation, errno.StageGitFS, "git_invalid_ref")
		}
		resolvedBase := strings.TrimSpace(verify.StdoutText())
		sha, ok, mbErr := o.resolveMergeBaseWithHEAD(ctx, repoDir, resolvedBase)
		if mbErr != nil {
			return diffScopeResolution{}, mbErr
		}
		if ok {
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
		if detected := o.resolver.DetectDefaultBranch(ctx, repoDir, nil); detected != nil {
			candidate = *detected
		}
	}
	if candidate == "" {
		empty := EmptyTreeSHA
		return diffScopeResolution{baseRef: &empty, includeUntracked: true}, nil
	}
	safeBase, err := ValidateGitRefArg(candidate, "base_ref")
	if err != nil {
		return diffScopeResolution{}, err
	}

	headChk, hErr := o.git.RunGit(ctx, repoDir, []string{"rev-parse", "--verify", "HEAD"}, nil, DefaultShortGitTimeout, false)
	if hErr != nil {
		return diffScopeResolution{}, hErr
	}
	if headChk.ReturnCode != 0 {
		empty := EmptyTreeSHA
		return diffScopeResolution{baseRef: &empty, includeUntracked: true}, nil
	}
	verify, vErr := o.git.RunGit(ctx, repoDir, []string{"rev-parse", "--verify", "--end-of-options", safeBase + "^{commit}"}, nil, DefaultShortGitTimeout, false)
	if vErr != nil {
		return diffScopeResolution{}, vErr
	}
	if verify.ReturnCode != 0 {
		empty := EmptyTreeSHA
		return diffScopeResolution{baseRef: &empty, includeUntracked: true}, nil
	}
	resolvedBase := strings.TrimSpace(verify.StdoutText())
	sha, ok, mbErr := o.resolveMergeBaseWithHEAD(ctx, repoDir, resolvedBase)
	if mbErr != nil {
		return diffScopeResolution{}, mbErr
	}
	if ok {
		return diffScopeResolution{baseRef: &sha, includeUntracked: true}, nil
	}
	return diffScopeResolution{baseRef: &resolvedBase, includeUntracked: true}, nil
}

func (o *Operations) resolveMergeBaseWithHEAD(ctx context.Context, repoDir, baseCommit string) (string, bool, error) {
	mb, err := o.git.RunGit(ctx, repoDir, []string{"merge-base", "--end-of-options", baseCommit, "HEAD"}, nil, DefaultShortGitTimeout, false)
	if err != nil {
		return "", false, err
	}
	if mb.ReturnCode != 0 {
		return "", false, nil
	}
	sha := strings.TrimSpace(mb.StdoutText())
	return sha, sha != "", nil
}

func (o *Operations) resolveLatestTurnScope(ctx context.Context, worktreeID string) (diffScopeResolution, error) {
	var node model.SessionNode
	err := o.db.ReaderDB.WithContext(ctx).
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

func (o *Operations) resolveTurnScope(ctx context.Context, worktreeID, rawTurnID string) (diffScopeResolution, error) {
	cleaned := strings.TrimSpace(rawTurnID)
	if cleaned == "" {
		return diffScopeResolution{}, errno.WorkspaceInvalidPath.WithMessage("turn scope requires a non-empty turn/node ID.")
	}
	var node model.SessionNode
	matchedByRun := false
	err := o.db.ReaderDB.WithContext(ctx).
		Table("session_nodes").
		Joins("JOIN sessions ON session_nodes.session_id = sessions.id").
		Where("sessions.worktree_id = ? AND session_nodes.node_id = ? AND session_nodes.git_checkpoint_ref IS NOT NULL", worktreeID, cleaned).
		Limit(1).
		First(&node).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = o.db.ReaderDB.WithContext(ctx).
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
			return diffScopeResolution{}, errno.NotFound.WithMessage("Turn checkpoint not found.").
				WithDetails(map[string]string{"entity": "turn_checkpoint", "entity_id": cleaned})
		}
		return diffScopeResolution{}, fmt.Errorf("query turn checkpoint: %w", err)
	}
	if node.GitCheckpointRef == nil || *node.GitCheckpointRef == "" {
		return diffScopeResolution{}, errno.NotFound.WithMessage("Turn checkpoint not found.")
	}

	nextQ := o.db.ReaderDB.WithContext(ctx).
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

func (o *Operations) resolveCommitScope(ctx context.Context, repoDir, rawSHA string) (diffScopeResolution, error) {
	safeSHA, err := ValidateGitRefArg(rawSHA, "commit")
	if err != nil {
		return diffScopeResolution{}, err
	}
	verify, vErr := o.git.RunGit(ctx, repoDir, []string{"rev-parse", "--verify", "--end-of-options", safeSHA + "^{commit}"}, nil, DefaultShortGitTimeout, false)
	if vErr != nil {
		return diffScopeResolution{}, vErr
	}
	if verify.ReturnCode != 0 {
		return diffScopeResolution{}, errno.NotFound.WithMessage("Commit not found.").
			WithDetails(map[string]string{"entity": "commit", "entity_id": safeSHA})
	}
	commitSHA := strings.TrimSpace(verify.StdoutText())
	parent, pErr := o.git.RunGit(ctx, repoDir, []string{"rev-parse", "--verify", commitSHA + "^"}, nil, DefaultShortGitTimeout, false)
	if pErr != nil {
		return diffScopeResolution{}, pErr
	}
	baseSHA := EmptyTreeSHA
	if parent.ReturnCode == 0 {
		if p := strings.TrimSpace(parent.StdoutText()); p != "" {
			baseSHA = p
		}
	}
	return diffScopeResolution{baseRef: &baseSHA, targetRef: &commitSHA, includeUntracked: false}, nil
}

func buildDiffRefArgs(baseRef, targetRef *string) []string {
	if baseRef != nil && targetRef != nil {
		return []string{*baseRef, *targetRef}
	}
	if baseRef != nil {
		return []string{*baseRef}
	}
	return nil
}

func validateDiffRefArgs(diffRefs []string) ([]string, error) {
	safe := make([]string, 0, len(diffRefs))
	for _, ref := range diffRefs {
		cleaned, err := ValidateGitRefArg(ref, "diff_ref")
		if err != nil {
			return nil, err
		}
		safe = append(safe, cleaned)
	}
	return safe, nil
}

func (o *Operations) collectTrackedDiffEntries(
	ctx context.Context,
	repoDir string,
	diffRefs []string,
	baseRef, targetRef *string,
	excludeTests bool,
	filterPath *string,
	wantHunks bool,
) ([]*wsmodel.DiffFileEntry, int, error) {
	safeRefs, err := validateDiffRefArgs(diffRefs)
	if err != nil {
		return nil, 0, err
	}
	numstatArgs := append([]string{"diff", "--numstat", "-z", "--end-of-options"}, safeRefs...)
	statusArgs := append([]string{"diff", "--name-status", "-z", "--end-of-options"}, safeRefs...)
	if filterPath != nil {
		numstatArgs = append(numstatArgs, "--", *filterPath)
		statusArgs = append(statusArgs, "--", *filterPath)
	} else {
		numstatArgs = append(numstatArgs, "--")
		statusArgs = append(statusArgs, "--")
	}
	numstatRes, err := o.git.RunGit(ctx, repoDir, numstatArgs, nil, DefaultGitTimeout, true)
	if err != nil {
		return nil, 0, err
	}
	statusRes, err := o.git.RunGit(ctx, repoDir, statusArgs, nil, DefaultGitTimeout, true)
	if err != nil {
		return nil, 0, err
	}

	numstats := parseNumstatZ(numstatRes.Stdout)
	statusMap := parseNameStatusZ(statusRes.Stdout)
	candidates := make([]*wsmodel.DiffFileEntry, 0, len(numstats))
	hunkPaths := make([]string, 0, len(numstats))
	excludedTests := 0

	for _, ns := range numstats {
		if excludeTests && IsTestFilePath(ns.path) {
			excludedTests++
			continue
		}
		st := "modified"
		oldP := ns.oldPath
		if mapped, ok := statusMap[ns.path]; ok {
			st = mapped.status
			if oldP == nil {
				oldP = mapped.oldPath
			}
		}
		sizeBytes := o.probeDiffFileSize(ctx, repoDir, ns.path, st, baseRef, targetRef)
		truncated := sizeBytes != nil && *sizeBytes > MaxDiffFileBytes
		candidates = append(candidates, &wsmodel.DiffFileEntry{
			Path:      ns.path,
			OldPath:   oldP,
			Status:    st,
			Added:     ns.added,
			Deleted:   ns.deleted,
			IsBinary:  ns.isBinary,
			Truncated: truncated,
			SizeBytes: sizeBytes,
			Hunks:     make([]*wsmodel.DiffHunk, 0),
		})
		if wantHunks && !ns.isBinary && !truncated {
			hunkPaths = append(hunkPaths, ns.path)
		}
	}

	if wantHunks && len(hunkPaths) > 0 {
		patchArgs := append([]string{"diff", "--unified=3", "--no-ext-diff", "--no-color", "--end-of-options"}, safeRefs...)
		patchArgs = append(patchArgs, "--")
		patchArgs = append(patchArgs, hunkPaths...)
		patchRes, pErr := o.git.RunGit(ctx, repoDir, patchArgs, nil, DefaultGitTimeout, true)
		if pErr != nil {
			return nil, 0, pErr
		}
		hunkMap := ParseUnifiedDiffHunks(patchRes.StdoutText())
		for _, entry := range candidates {
			if entry.IsBinary || entry.Truncated {
				continue
			}
			if parsed, ok := hunkMap[entry.Path]; ok {
				entry.Hunks = parsed.Hunks
				entry.Truncated = entry.Truncated || parsed.Truncated
			}
		}
	}
	return candidates, excludedTests, nil
}

func (o *Operations) probeDiffFileSize(
	ctx context.Context,
	repoDir, filePath, status string,
	baseRef, targetRef *string,
) *int64 {
	if status == "deleted" {
		if baseRef == nil || *baseRef == EmptyTreeSHA {
			return nil
		}
		return o.gitCatFileSize(ctx, repoDir, *baseRef+":"+filePath)
	}
	if targetRef != nil {
		return o.gitCatFileSize(ctx, repoDir, *targetRef+":"+filePath)
	}
	resolved, err := ResolveContainedPath(repoDir, filePath, "path")
	if err != nil {
		return nil
	}
	fi, statErr := os.Stat(resolved)
	if statErr != nil {
		return nil
	}
	sz := fi.Size()
	return &sz
}

func (o *Operations) gitCatFileSize(ctx context.Context, repoDir, objectSpec string) *int64 {
	res, err := o.git.RunGit(ctx, repoDir, []string{"cat-file", "-s", objectSpec}, nil, DefaultShortGitTimeout, false)
	if err != nil || res.ReturnCode != 0 {
		return nil
	}
	val, pErr := strconv.ParseInt(strings.TrimSpace(res.StdoutText()), 10, 64)
	if pErr != nil {
		return nil
	}
	return &val
}

func (o *Operations) collectUntrackedDiffEntries(
	ctx context.Context,
	repoDir string,
	excludeTests bool,
	filterPath *string,
	wantHunks bool,
) ([]*wsmodel.DiffFileEntry, int, error) {
	args := []string{"ls-files", "--others", "--exclude-standard", "-z"}
	if filterPath != nil {
		args = append(args, "--", *filterPath)
	}
	lsRes, err := o.git.RunGit(ctx, repoDir, args, nil, DefaultGitTimeout, true)
	if err != nil {
		return nil, 0, err
	}
	tokens := bytes.Split(lsRes.Stdout, []byte{0})
	entries := make([]*wsmodel.DiffFileEntry, 0, len(tokens))
	excluded := 0
	for _, tok := range tokens {
		if len(tok) == 0 {
			continue
		}
		rel := string(tok)
		if excludeTests && IsTestFilePath(rel) {
			excluded++
			continue
		}
		if entry := inspectUntrackedFile(repoDir, rel, wantHunks); entry != nil {
			entries = append(entries, entry)
		}
	}
	return entries, excluded, nil
}

func inspectUntrackedFile(repoDir, relPath string, includeHunks bool) *wsmodel.DiffFileEntry {
	resolved, err := ResolveContainedPath(repoDir, relPath, "path")
	if err != nil {
		return nil
	}
	fi, err := os.Stat(resolved)
	if err != nil || !fi.Mode().IsRegular() {
		return nil
	}
	sz := fi.Size()
	f, err := os.Open(resolved)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()

	sample := make([]byte, binarySniffBytes)
	n, _ := f.Read(sample)
	if bytes.IndexByte(sample[:n], 0) >= 0 {
		return &wsmodel.DiffFileEntry{
			Path:      relPath,
			Status:    "untracked",
			IsBinary:  true,
			SizeBytes: &sz,
			Hunks:     make([]*wsmodel.DiffHunk, 0),
		}
	}
	if sz > MaxDiffFileBytes {
		return &wsmodel.DiffFileEntry{
			Path:      relPath,
			Status:    "untracked",
			Truncated: true,
			SizeBytes: &sz,
			Hunks:     make([]*wsmodel.DiffHunk, 0),
		}
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(f, MaxDiffFileBytes+1))
	if err != nil {
		return nil
	}
	lines := splitTextLines(string(raw))
	hunks := make([]*wsmodel.DiffHunk, 0, 1)
	if includeHunks && len(lines) > 0 {
		diffLines := make([]*wsmodel.DiffLine, len(lines))
		for i, text := range lines {
			ln := int32(i + 1)
			diffLines[i] = &wsmodel.DiffLine{Kind: "add", NewLine: &ln, Text: text}
		}
		hunks = append(hunks, &wsmodel.DiffHunk{
			Header:   fmt.Sprintf("@@ -0,0 +1,%d @@", len(lines)),
			OldStart: 0,
			OldCount: 0,
			NewStart: 1,
			NewCount: int32(len(lines)),
			Lines:    diffLines,
		})
	}
	return &wsmodel.DiffFileEntry{
		Path:      relPath,
		Status:    "untracked",
		Added:     int32(len(lines)),
		SizeBytes: &sz,
		Hunks:     hunks,
	}
}

func splitTextLines(text string) []string {
	if text == "" {
		return nil
	}
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	normalized = strings.TrimSuffix(normalized, "\n")
	if normalized == "" {
		return []string{""}
	}
	return strings.Split(normalized, "\n")
}

func parseNumstatZ(raw []byte) []numstatItem {
	tokens := bytes.Split(raw, []byte{0})
	out := make([]numstatItem, 0, 8)
	for idx := 0; idx < len(tokens); {
		tok := tokens[idx]
		idx++
		if len(tok) == 0 {
			continue
		}
		parts := strings.SplitN(string(tok), "\t", 3)
		if len(parts) < 3 {
			continue
		}
		isBin := parts[0] == "-" || parts[1] == "-"
		var added, deleted int32
		if !isBin {
			a, _ := strconv.Atoi(parts[0])
			d, _ := strconv.Atoi(parts[1])
			added, deleted = int32(a), int32(d)
		}
		if parts[2] != "" {
			out = append(out, numstatItem{path: parts[2], added: added, deleted: deleted, isBinary: isBin})
			continue
		}
		var oldP, newP string
		if idx < len(tokens) {
			oldP = string(tokens[idx])
		}
		if idx+1 < len(tokens) {
			newP = string(tokens[idx+1])
		}
		idx += 2
		var oldPtr *string
		if oldP != "" {
			oldPtr = &oldP
		}
		out = append(out, numstatItem{path: newP, oldPath: oldPtr, added: added, deleted: deleted, isBinary: isBin})
	}
	return out
}

func parseNameStatusZ(raw []byte) map[string]nameStatusItem {
	tokens := bytes.Split(raw, []byte{0})
	out := make(map[string]nameStatusItem, 8)
	for idx := 0; idx < len(tokens); {
		tok := tokens[idx]
		idx++
		if len(tok) == 0 {
			continue
		}
		code := string(tok)
		st := mapDiffStatusChar(code)
		if strings.HasPrefix(code, "R") || strings.HasPrefix(code, "C") {
			if idx+1 >= len(tokens) {
				break
			}
			oldP := string(tokens[idx])
			newP := string(tokens[idx+1])
			idx += 2
			out[newP] = nameStatusItem{status: st, oldPath: &oldP}
		} else {
			if idx >= len(tokens) {
				break
			}
			p := string(tokens[idx])
			idx++
			out[p] = nameStatusItem{status: st}
		}
	}
	return out
}

func mapDiffStatusChar(code string) string {
	if code == "" {
		return "modified"
	}
	switch code[0] {
	case 'A':
		return "added"
	case 'M':
		return "modified"
	case 'D':
		return "deleted"
	case 'R':
		return "renamed"
	case 'C':
		return "copied"
	default:
		return "modified"
	}
}

// --- Unified Diff Parsing & Hunk Patch Validation (bluekeyes/go-gitdiff) ---

// ParseUnifiedDiffHunks parses `git diff --unified=3` output using
// github.com/bluekeyes/go-gitdiff/gitdiff into structured per-file hunks while
// preserving C-quoted UTF-8 filename decoding and enforcing the 2 MiB per-file
// truncation guard.
func ParseUnifiedDiffHunks(rawDiff string) map[string]ParsedFileHunks {
	result := make(map[string]ParsedFileHunks)
	if strings.TrimSpace(rawDiff) == "" {
		return result
	}
	normalized := strings.ReplaceAll(rawDiff, "\r\n", "\n")
	if !strings.HasSuffix(normalized, "\n") {
		normalized += "\n"
	}

	files, _, err := gitdiff.Parse(strings.NewReader(normalized))
	if err != nil && len(files) == 0 {
		return result
	}
	for _, f := range files {
		key := f.NewName
		if key == "" {
			key = f.OldName
		}
		if key == "" {
			continue
		}
		hunks, truncated := convertGitDiffFragments(f.TextFragments)
		result[key] = ParsedFileHunks{Hunks: hunks, Truncated: truncated}
	}
	return result
}

func convertGitDiffFragments(frags []*gitdiff.TextFragment) ([]*wsmodel.DiffHunk, bool) {
	hunks := make([]*wsmodel.DiffHunk, 0, len(frags))
	fileBytes := 0
	truncated := false
	for _, frag := range frags {
		if truncated {
			break
		}
		header := frag.Header()
		hunk := &wsmodel.DiffHunk{
			Header:   header,
			OldStart: int32(frag.OldPosition),
			OldCount: int32(frag.OldLines),
			NewStart: int32(frag.NewPosition),
			NewCount: int32(frag.NewLines),
			Lines:    make([]*wsmodel.DiffLine, 0, len(frag.Lines)),
		}
		oldLine := int32(frag.OldPosition)
		newLine := int32(frag.NewPosition)
		for _, line := range frag.Lines {
			text := strings.TrimSuffix(line.Line, "\n")
			lineSize := len(text) + 2 // prefix byte + trailing newline
			if fileBytes+lineSize > MaxDiffFileBytes {
				truncated = true
				break
			}
			fileBytes += lineSize
			switch line.Op {
			case gitdiff.OpAdd:
				nl := newLine
				hunk.Lines = append(hunk.Lines, &wsmodel.DiffLine{Kind: "add", NewLine: &nl, Text: text})
				newLine++
			case gitdiff.OpDelete:
				ol := oldLine
				hunk.Lines = append(hunk.Lines, &wsmodel.DiffLine{Kind: "del", OldLine: &ol, Text: text})
				oldLine++
			default:
				ol, nl := oldLine, newLine
				hunk.Lines = append(hunk.Lines, &wsmodel.DiffLine{Kind: "ctx", OldLine: &ol, NewLine: &nl, Text: text})
				oldLine++
				newLine++
			}
		}
		hunks = append(hunks, hunk)
	}
	return hunks, truncated
}

// ValidateAndNormalizePatch validates a unified diff hunk patch using
// github.com/bluekeyes/go-gitdiff/gitdiff for structural hunk parsing plus
// strict Ello security invariants:
//   - blocks NUL bytes, empty patches, and payloads exceeding MaxHunkPatchBytes
//   - enforces strict `a/` (old) and `b/` (new) prefixes aligned with `git apply -p1`
//   - rejects symlink mode 120000, binary patches, Git C-quoted header paths,
//     VCS metadata paths (.git/.hg/.svn/.jj), traversal, and symlinks/NTFS junctions
func ValidateAndNormalizePatch(repoDir, patch string) ([]byte, error) {
	if strings.ContainsRune(patch, '\x00') {
		return nil, errno.PolicyBlocked.WithMessage("Patch must not contain NUL bytes.")
	}
	if len(strings.TrimSpace(patch)) == 0 {
		return nil, errno.InvalidRequest.WithMessage("Patch must not be empty.")
	}
	rawBytes := []byte(patch)
	if len(rawBytes) > MaxHunkPatchBytes {
		return nil, errno.InvalidRequest.WithMessage(
			fmt.Sprintf("Patch exceeds maximum allowed size (%d bytes).", MaxHunkPatchBytes),
		).WithDetails(map[string]string{
			"size_bytes": strconv.Itoa(len(rawBytes)),
			"max_bytes":  strconv.Itoa(MaxHunkPatchBytes),
		})
	}

	// Normalize CRLF -> LF strictly for header inspection and go-gitdiff parsing
	// (bare CR remains intact so CR header injection is still blocked), while the
	// returned patch bytes preserve original body line endings so `git apply`
	// matches CRLF repository files cleanly on Windows.
	normalizedLF := strings.ReplaceAll(patch, "\r\n", "\n")
	if !strings.HasSuffix(normalizedLF, "\n") {
		normalizedLF += "\n"
	}

	// Enforce strict raw header invariants (a/ and b/ prefixes, no C-quoting,
	// no symlink mode 120000, no binary headers, no CR injection) and L3 path
	// containment before handing off structural parsing to go-gitdiff so
	// security hard-blocks always take precedence over syntax diagnostics.
	headerPaths, hasDiffGit, err := inspectRawPatchHeaders(normalizedLF)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(headerPaths)+4)
	for _, rel := range headerPaths {
		if _, dup := seen[rel]; dup {
			continue
		}
		seen[rel] = struct{}{}
		if err := validatePatchPath(repoDir, rel); err != nil {
			return nil, err
		}
	}

	files, preamble, err := gitdiff.Parse(strings.NewReader(normalizedLF))
	if err != nil {
		return nil, errno.InvalidRequest.WithMessage(fmt.Sprintf("Malformed hunk patch: %v", err))
	}
	if strings.TrimSpace(preamble) != "" {
		return nil, errno.InvalidRequest.WithMessage("Malformed hunk patch: unexpected preamble before diff headers.")
	}
	if len(files) == 0 {
		return nil, errno.InvalidRequest.WithMessage(
			"Patch must be a valid unified diff containing ---/+++ headers and @@ hunk headers.",
		)
	}

	extraPaths := make([]string, 0, len(files)*2)
	totalFragments := 0
	for _, f := range files {
		if f.IsBinary {
			return nil, errno.WorkspaceInvalidPath.WithMessage("Binary patches are not supported for hunk operations.")
		}
		if isSymlinkFileMode(f.OldMode) || isSymlinkFileMode(f.NewMode) {
			return nil, errno.PolicyBlocked.WithMessage("Symlink mode (120000) is forbidden in hunk patches.")
		}
		for _, frag := range f.TextFragments {
			if vErr := frag.Validate(); vErr != nil {
				return nil, errno.InvalidRequest.WithMessage(fmt.Sprintf("Malformed hunk patch: %v", vErr))
			}
			totalFragments++
		}
		if f.OldName != "" {
			extraPaths = append(extraPaths, stripTraditionalDiffPrefix(f.OldName, hasDiffGit))
		}
		if f.NewName != "" {
			extraPaths = append(extraPaths, stripTraditionalDiffPrefix(f.NewName, hasDiffGit))
		}
	}
	if totalFragments == 0 {
		return nil, errno.InvalidRequest.WithMessage(
			"Patch must be a valid unified diff containing ---/+++ headers and @@ hunk headers.",
		)
	}
	for _, rel := range extraPaths {
		if _, dup := seen[rel]; dup {
			continue
		}
		seen[rel] = struct{}{}
		if err := validatePatchPath(repoDir, rel); err != nil {
			return nil, err
		}
	}
	if len(seen) == 0 {
		return nil, errno.InvalidRequest.WithMessage("Patch does not reference any valid repository path.")
	}

	out := patch
	if !strings.HasSuffix(out, "\n") {
		out += "\n"
	}
	return []byte(out), nil
}

func isSymlinkFileMode(m os.FileMode) bool {
	return m&os.ModeSymlink != 0 || (m&0o170000) == 0o120000
}

// stripTraditionalDiffPrefix removes a single `a/` or `b/` `-p1` prefix from
// names parsed by go-gitdiff's ParseTraditionalFileHeader (which uses p=0).
// When `diff --git` headers are present, go-gitdiff already strips one prefix
// component via ParseGitFileHeader (p=1), so the path is returned unchanged.
func stripTraditionalDiffPrefix(rel string, hasDiffGit bool) string {
	if hasDiffGit {
		return rel
	}
	if trimmed, ok := strings.CutPrefix(rel, "a/"); ok {
		return trimmed
	}
	if trimmed, ok := strings.CutPrefix(rel, "b/"); ok {
		return trimmed
	}
	return rel
}

// inspectRawPatchHeaders validates patch header lines outside hunk bodies to
// enforce Ello's strict `git apply -p1` prefix policy and L3 security blocks
// that permissive unified diff parsers would otherwise accept.
func inspectRawPatchHeaders(normalizedLF string) (paths []string, hasDiffGit bool, err error) {
	lines := strings.Split(strings.TrimSuffix(normalizedLF, "\n"), "\n")
	var (
		hasOld bool
		hasNew bool
		oldRem int
		newRem int
	)
	for _, line := range lines {
		if oldRem > 0 || newRem > 0 {
			if strings.HasPrefix(line, `\ No newline at end of file`) {
				continue
			}
			switch {
			case strings.HasPrefix(line, "+"):
				if newRem <= 0 {
					return nil, false, errno.InvalidRequest.WithMessage("Malformed hunk patch: unexpected added line beyond hunk count.")
				}
				newRem--
			case strings.HasPrefix(line, "-"):
				if oldRem <= 0 {
					return nil, false, errno.InvalidRequest.WithMessage("Malformed hunk patch: unexpected deleted line beyond hunk count.")
				}
				oldRem--
			case strings.HasPrefix(line, " "), line == "":
				if oldRem <= 0 || newRem <= 0 {
					return nil, false, errno.InvalidRequest.WithMessage("Malformed hunk patch: unexpected context line beyond hunk count.")
				}
				oldRem--
				newRem--
			default:
				return nil, false, errno.InvalidRequest.WithMessage("Malformed hunk patch: unexpected non-diff line inside hunk body.")
			}
			continue
		}

		if symlinkModeRe.MatchString(line) {
			return nil, false, errno.PolicyBlocked.WithMessage("Symlink mode (120000) is forbidden in hunk patches.").
				WithDetails(map[string]string{"line": line})
		}
		if strings.HasPrefix(line, "GIT binary patch") || strings.HasPrefix(line, "Binary files ") {
			return nil, false, errno.WorkspaceInvalidPath.WithMessage("Binary patches are not supported for hunk operations.")
		}
		switch {
		case line == "diff --git" || strings.HasPrefix(line, "diff --git ") || strings.HasPrefix(line, "diff --git\t"):
			hasDiffGit = true
			if err := rejectQuotedHeaderPath(line); err != nil {
				return nil, false, err
			}
			if strings.ContainsRune(line, '\r') {
				return nil, false, errno.WorkspacePathForbidden.WithMessage("Malformed diff --git header: CR bytes are forbidden.")
			}
			m := diffGitHeaderRe.FindStringSubmatch(line)
			if len(m) != 3 {
				return nil, false, errno.WorkspacePathForbidden.WithMessage(
					"Malformed diff --git header: must match 'diff --git a/<old> b/<new>'.",
				).WithDetails(map[string]string{"header": line})
			}
			paths = append(paths, m[1], m[2])
		case strings.HasPrefix(line, "---\t") || strings.HasPrefix(line, "+++\t"):
			return nil, false, errno.WorkspacePathForbidden.WithMessage("Malformed patch file header: space required after ---/+++.")
		case strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "+++ "):
			prefix := "b/"
			if strings.HasPrefix(line, "--- ") {
				hasOld = true
				prefix = "a/"
			} else {
				hasNew = true
			}
			rel, ok, err := extractPatchSidePath(line[4:], prefix)
			if err != nil {
				return nil, false, err
			}
			if ok {
				paths = append(paths, rel)
			}
		case strings.HasPrefix(line, "rename from "), strings.HasPrefix(line, "rename to "),
			strings.HasPrefix(line, "copy from "), strings.HasPrefix(line, "copy to "):
			parts := strings.SplitN(line, " ", 3)
			if len(parts) < 3 || parts[2] == "" || strings.ContainsRune(parts[2], '\r') {
				return nil, false, errno.WorkspacePathForbidden.WithMessage("Invalid rename/copy header in hunk patch.").
					WithDetails(map[string]string{"header": line})
			}
			if err := rejectQuotedHeaderPath(parts[2]); err != nil {
				return nil, false, err
			}
			paths = append(paths, parts[2])
		case strings.HasPrefix(line, "@@ "):
			oc, nc, err := parseHunkCountsForHeaderScan(line)
			if err != nil {
				return nil, false, err
			}
			oldRem, newRem = oc, nc
		}
	}
	if oldRem != 0 || newRem != 0 {
		return nil, false, errno.InvalidRequest.WithMessage(
			"Malformed hunk patch: hunk body ended before declared line counts were satisfied.",
		)
	}
	if !hasOld || !hasNew {
		return nil, false, errno.InvalidRequest.WithMessage(
			"Patch must be a valid unified diff containing ---/+++ headers and @@ hunk headers.",
		)
	}
	return paths, hasDiffGit, nil
}

func parseHunkCountsForHeaderScan(line string) (oldCount, newCount int, err error) {
	m := hunkHeaderRe.FindStringSubmatch(line)
	if len(m) != 5 {
		return 0, 0, errno.InvalidRequest.WithMessage("Malformed hunk patch: invalid @@ hunk header.").
			WithDetails(map[string]string{"line": line})
	}
	oldCount = 1
	if m[2] != "" {
		v, pErr := strconv.Atoi(m[2])
		if pErr != nil || v < 0 {
			return 0, 0, errno.InvalidRequest.WithMessage("Malformed hunk patch: invalid old line count.")
		}
		oldCount = v
	}
	newCount = 1
	if m[4] != "" {
		v, pErr := strconv.Atoi(m[4])
		if pErr != nil || v < 0 {
			return 0, 0, errno.InvalidRequest.WithMessage("Malformed hunk patch: invalid new line count.")
		}
		newCount = v
	}
	return oldCount, newCount, nil
}

func rejectQuotedHeaderPath(raw string) error {
	if strings.ContainsRune(raw, '"') {
		return errno.PolicyBlocked.WithMessage("Quoted paths (Git C-quoting) are forbidden in hunk patches.").
			WithDetails(map[string]string{"header": raw})
	}
	return nil
}

func extractPatchSidePath(rawHeader, expectedPrefix string) (string, bool, error) {
	if err := rejectQuotedHeaderPath(rawHeader); err != nil {
		return "", false, err
	}
	cleaned := rawHeader
	if tab := strings.IndexByte(cleaned, '\t'); tab >= 0 {
		cleaned = cleaned[:tab]
	}
	if strings.ContainsRune(cleaned, '\r') {
		return "", false, errno.WorkspacePathForbidden.WithMessage("Patch header path must not contain CR bytes.")
	}
	if cleaned == "/dev/null" {
		return "", false, nil
	}
	if !strings.HasPrefix(cleaned, expectedPrefix) {
		return "", false, errno.WorkspacePathForbidden.WithMessage(
			fmt.Sprintf("Patch header path must start with %q or equal /dev/null.", expectedPrefix),
		).WithDetails(map[string]string{"header": cleaned, "expected_prefix": expectedPrefix})
	}
	rel := cleaned[len(expectedPrefix):]
	if rel == "" {
		return "", false, errno.WorkspacePathForbidden.WithMessage(
			"Patch header path must not be empty after prefix.",
		).WithDetails(map[string]string{"header": cleaned, "expected_prefix": expectedPrefix})
	}
	return rel, true, nil
}

func validatePatchPath(repoDir, relPath string) error {
	if err := rejectQuotedHeaderPath(relPath); err != nil {
		return err
	}
	if strings.ContainsRune(relPath, '\r') {
		return errno.WorkspacePathForbidden.WithMessage("Patch path must not contain CR bytes.")
	}
	if _, err := ResolveContainedPathStrict(repoDir, relPath); err != nil {
		return err
	}
	_, err := ValidateGitPathspec(relPath, "patch_path")
	return err
}

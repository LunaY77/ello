package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strconv"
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

var hunkHeaderRe = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@(.*)$`)

// GetStatus executes `git status --porcelain=v2 --branch -z -uall` and returns
// structured staged, unstaged, untracked, and conflicted entries (HTTP-183).
func (s *Service) GetStatus(ctx context.Context, worktreeID string, repoPath *string) (*wsmodel.GitStatusResult, error) {
	repoDir, normRel, _, err := s.resolveWorktreeRepoDir(ctx, worktreeID, repoPath)
	if err != nil {
		return nil, err
	}
	res, err := s.git.RunGit(ctx, repoDir, []string{"status", "--porcelain=v2", "--branch", "-z", "-uall"}, nil, DefaultGitTimeout, true)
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
			xy := parts[1]
			xCode, yCode := splitXY(xy)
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
// binary detection, and 2MB truncation (HTTP-174).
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
	var effectiveBase string
	if baseRef != nil && strings.TrimSpace(*baseRef) != "" {
		safeBase, err := ValidateGitRefArg(*baseRef, "base_ref")
		if err != nil {
			return diffScopeResolution{}, err
		}
		verify, _ := s.git.RunGit(ctx, repoDir, []string{"rev-parse", "--verify", safeBase + "^{commit}"}, nil, DefaultShortGitTimeout, false)
		if verify.ReturnCode != 0 {
			return diffScopeResolution{}, errno.New(
				errno.GitError.Code, "GIT_INVALID_REF", http.StatusBadRequest, false,
				fmt.Sprintf("Unknown base_ref: %s", safeBase),
			).WithDetails(map[string]string{"base_ref": safeBase})
		}
		effectiveBase = safeBase
	} else {
		switch {
		case wt.BaseBranch != nil && *wt.BaseBranch != "":
			effectiveBase = *wt.BaseBranch
		case project.DefaultBranch != nil && *project.DefaultBranch != "":
			effectiveBase = *project.DefaultBranch
		default:
			if detected := s.detectDefaultBranch(ctx, repoDir, nil); detected != nil {
				effectiveBase = *detected
			}
		}
	}
	if effectiveBase == "" {
		empty := EmptyTreeSHA
		return diffScopeResolution{baseRef: &empty, includeUntracked: true}, nil
	}
	mb, _ := s.git.RunGit(ctx, repoDir, []string{"merge-base", effectiveBase, "HEAD"}, nil, DefaultShortGitTimeout, false)
	if mb.ReturnCode == 0 {
		if sha := strings.TrimSpace(mb.StdoutText()); sha != "" {
			return diffScopeResolution{baseRef: &sha, includeUntracked: true}, nil
		}
	}
	return diffScopeResolution{baseRef: &effectiveBase, includeUntracked: true}, nil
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
	verify, _ := s.git.RunGit(ctx, repoDir, []string{"rev-parse", "--verify", safeSHA + "^{commit}"}, nil, DefaultShortGitTimeout, false)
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

func buildDiffRefArgs(baseRef, targetRef *string) []string {
	if baseRef != nil && targetRef != nil {
		return []string{*baseRef, *targetRef}
	}
	if baseRef != nil {
		return []string{*baseRef}
	}
	return nil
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

func (s *Service) collectTrackedDiffEntries(
	ctx context.Context,
	repoDir string,
	diffRefs []string,
	baseRef, targetRef *string,
	excludeTests bool,
	filterPath *string,
	wantHunks bool,
) ([]*wsmodel.DiffFileEntry, int, error) {
	numstatArgs := append([]string{"diff", "--numstat", "-z"}, diffRefs...)
	statusArgs := append([]string{"diff", "--name-status", "-z"}, diffRefs...)
	if filterPath != nil {
		numstatArgs = append(numstatArgs, "--", *filterPath)
		statusArgs = append(statusArgs, "--", *filterPath)
	}
	numstatRes, err := s.git.RunGit(ctx, repoDir, numstatArgs, nil, DefaultGitTimeout, true)
	if err != nil {
		return nil, 0, err
	}
	statusRes, err := s.git.RunGit(ctx, repoDir, statusArgs, nil, DefaultGitTimeout, true)
	if err != nil {
		return nil, 0, err
	}

	numstats := parseNumstatZ(numstatRes.Stdout)
	statusMap := parseNameStatusZ(statusRes.Stdout)
	candidates, hunkPaths, excludedTests := s.buildTrackedCandidates(
		ctx, repoDir, numstats, statusMap, baseRef, targetRef, excludeTests, wantHunks,
	)

	if wantHunks && len(hunkPaths) > 0 {
		if err := s.attachTrackedHunks(ctx, repoDir, diffRefs, hunkPaths, candidates); err != nil {
			return nil, 0, err
		}
	}
	return candidates, excludedTests, nil
}

func (s *Service) buildTrackedCandidates(
	ctx context.Context,
	repoDir string,
	numstats []numstatItem,
	statusMap map[string]nameStatusItem,
	baseRef, targetRef *string,
	excludeTests, wantHunks bool,
) (candidates []*wsmodel.DiffFileEntry, hunkPaths []string, excludedTests int) {
	candidates = make([]*wsmodel.DiffFileEntry, 0, len(numstats))
	hunkPaths = make([]string, 0, len(numstats))
	for _, ns := range numstats {
		if excludeTests && IsTestFilePath(ns.path) {
			excludedTests++
			continue
		}
		st, oldP := resolveTrackedStatus(ns, statusMap)
		sizeBytes := s.probeDiffFileSize(ctx, repoDir, ns.path, st, baseRef, targetRef)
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
	return candidates, hunkPaths, excludedTests
}

func resolveTrackedStatus(ns numstatItem, statusMap map[string]nameStatusItem) (string, *string) {
	st := "modified"
	oldP := ns.oldPath
	if mapped, ok := statusMap[ns.path]; ok {
		st = mapped.status
		if oldP == nil {
			oldP = mapped.oldPath
		}
	}
	return st, oldP
}

func (s *Service) attachTrackedHunks(
	ctx context.Context,
	repoDir string,
	diffRefs, hunkPaths []string,
	candidates []*wsmodel.DiffFileEntry,
) error {
	patchArgs := append([]string{"diff", "--unified=3", "--no-ext-diff", "--no-color"}, diffRefs...)
	patchArgs = append(patchArgs, "--")
	patchArgs = append(patchArgs, hunkPaths...)
	patchRes, err := s.git.RunGit(ctx, repoDir, patchArgs, nil, DefaultGitTimeout, true)
	if err != nil {
		return err
	}
	hunkMap := ParseUnifiedDiffHunks(patchRes.StdoutText())
	for _, entry := range candidates {
		if entry.IsBinary || entry.Truncated {
			continue
		}
		if parsed, ok := hunkMap[entry.Path]; ok {
			entry.Hunks = parsed.hunks
			entry.Truncated = entry.Truncated || parsed.truncated
		}
	}
	return nil
}

func (s *Service) probeDiffFileSize(
	ctx context.Context,
	repoDir, filePath, status string,
	baseRef, targetRef *string,
) *int64 {
	if status == "deleted" {
		if baseRef == nil || *baseRef == EmptyTreeSHA {
			return nil
		}
		return s.gitCatFileSize(ctx, repoDir, *baseRef+":"+filePath)
	}
	if targetRef != nil {
		return s.gitCatFileSize(ctx, repoDir, *targetRef+":"+filePath)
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

func (s *Service) gitCatFileSize(ctx context.Context, repoDir, objectSpec string) *int64 {
	res, _ := s.git.RunGit(ctx, repoDir, []string{"cat-file", "-s", objectSpec}, nil, DefaultShortGitTimeout, false)
	if res.ReturnCode != 0 {
		return nil
	}
	val, err := strconv.ParseInt(strings.TrimSpace(res.StdoutText()), 10, 64)
	if err != nil {
		return nil
	}
	return &val
}

func (s *Service) collectUntrackedDiffEntries(
	ctx context.Context,
	repoDir string,
	excludeTests bool,
	filterPath *string,
	wantHunks bool,
) ([]*wsmodel.DiffFileEntry, int) {
	args := []string{"ls-files", "--others", "--exclude-standard", "-z"}
	if filterPath != nil {
		args = append(args, "--", *filterPath)
	}
	lsRes, _ := s.git.RunGit(ctx, repoDir, args, nil, DefaultGitTimeout, false)
	if lsRes.ReturnCode != 0 {
		return nil, 0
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
	return entries, excluded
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
		item, nextIdx, ok := parseSingleNumstatToken(tok, tokens, idx)
		idx = nextIdx
		if ok {
			out = append(out, item)
		}
	}
	return out
}

func parseSingleNumstatToken(tok []byte, tokens [][]byte, idx int) (numstatItem, int, bool) {
	parts := strings.SplitN(string(tok), "\t", 3)
	if len(parts) < 3 {
		return numstatItem{}, idx, false
	}
	isBin := parts[0] == "-" || parts[1] == "-"
	added, deleted := parseNumstatCounts(parts[0], parts[1], isBin)
	if parts[2] != "" {
		return numstatItem{path: parts[2], added: added, deleted: deleted, isBinary: isBin}, idx, true
	}
	var oldP, newP string
	if idx < len(tokens) {
		oldP = string(tokens[idx])
	}
	if idx+1 < len(tokens) {
		newP = string(tokens[idx+1])
	}
	var oldPtr *string
	if oldP != "" {
		oldPtr = &oldP
	}
	return numstatItem{path: newP, oldPath: oldPtr, added: added, deleted: deleted, isBinary: isBin}, idx + 2, true
}

func parseNumstatCounts(addRaw, delRaw string, isBin bool) (int32, int32) {
	if isBin {
		return 0, 0
	}
	a, _ := strconv.Atoi(addRaw)
	d, _ := strconv.Atoi(delRaw)
	return int32(a), int32(d)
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

type parsedFileHunks struct {
	hunks     []*wsmodel.DiffHunk
	truncated bool
}

type unifiedDiffParser struct {
	result    map[string]parsedFileHunks
	curPath   string
	hunks     []*wsmodel.DiffHunk
	curHunk   *wsmodel.DiffHunk
	oldLine   int32
	newLine   int32
	fileBytes int
	truncated bool
}

// ParseUnifiedDiffHunks parses `git diff --unified=3` output into structured
// per-file hunks while enforcing the 2 MiB per-file truncation guard.
func ParseUnifiedDiffHunks(rawDiff string) map[string]parsedFileHunks {
	p := &unifiedDiffParser{result: make(map[string]parsedFileHunks)}
	for _, line := range strings.Split(strings.ReplaceAll(rawDiff, "\r\n", "\n"), "\n") {
		p.feed(line)
	}
	p.flushFile()
	return p.result
}

func (p *unifiedDiffParser) flushHunk() {
	if p.curHunk != nil {
		p.hunks = append(p.hunks, p.curHunk)
		p.curHunk = nil
	}
}

func (p *unifiedDiffParser) flushFile() {
	p.flushHunk()
	if p.curPath != "" {
		hunks := p.hunks
		if hunks == nil {
			hunks = make([]*wsmodel.DiffHunk, 0)
		}
		p.result[p.curPath] = parsedFileHunks{hunks: hunks, truncated: p.truncated}
	}
	p.curPath = ""
	p.hunks = nil
	p.fileBytes = 0
	p.truncated = false
}

func (p *unifiedDiffParser) feed(line string) {
	switch {
	case strings.HasPrefix(line, "diff --git "):
		p.flushFile()
	case strings.HasPrefix(line, "+++ "):
		target := line[4:]
		if target != "/dev/null" {
			p.curPath = strings.TrimPrefix(target, "b/")
		}
	case strings.HasPrefix(line, "--- "):
		source := line[4:]
		if p.curPath == "" && source != "/dev/null" {
			p.curPath = strings.TrimPrefix(source, "a/")
		}
	case p.curPath == "":
		return
	default:
		if m := hunkHeaderRe.FindStringSubmatch(line); m != nil {
			p.handleHunkHeader(m, line)
			return
		}
		p.handleBodyLine(line)
	}
}

func (p *unifiedDiffParser) handleHunkHeader(m []string, line string) {
	p.flushHunk()
	if p.truncated {
		return
	}
	oldStart, _ := strconv.Atoi(m[1])
	oldCount := 1
	if m[2] != "" {
		oldCount, _ = strconv.Atoi(m[2])
	}
	newStart, _ := strconv.Atoi(m[3])
	newCount := 1
	if m[4] != "" {
		newCount, _ = strconv.Atoi(m[4])
	}
	p.oldLine = int32(oldStart)
	p.newLine = int32(newStart)
	p.curHunk = &wsmodel.DiffHunk{
		Header:   line,
		OldStart: int32(oldStart),
		OldCount: int32(oldCount),
		NewStart: int32(newStart),
		NewCount: int32(newCount),
		Lines:    make([]*wsmodel.DiffLine, 0, oldCount+newCount),
	}
}

func (p *unifiedDiffParser) handleBodyLine(line string) {
	if p.curHunk == nil || p.truncated || strings.HasPrefix(line, `\ No newline at end of file`) {
		return
	}
	lineSize := len(line) + 1
	if p.fileBytes+lineSize > MaxDiffFileBytes {
		p.truncated = true
		return
	}
	p.fileBytes += lineSize
	switch {
	case strings.HasPrefix(line, "+"):
		nl := p.newLine
		p.curHunk.Lines = append(p.curHunk.Lines, &wsmodel.DiffLine{Kind: "add", NewLine: &nl, Text: line[1:]})
		p.newLine++
	case strings.HasPrefix(line, "-"):
		ol := p.oldLine
		p.curHunk.Lines = append(p.curHunk.Lines, &wsmodel.DiffLine{Kind: "del", OldLine: &ol, Text: line[1:]})
		p.oldLine++
	case strings.HasPrefix(line, " "):
		ol, nl := p.oldLine, p.newLine
		p.curHunk.Lines = append(p.curHunk.Lines, &wsmodel.DiffLine{Kind: "ctx", OldLine: &ol, NewLine: &nl, Text: line[1:]})
		p.oldLine++
		p.newLine++
	}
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

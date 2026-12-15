package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	wsmodel "github.com/LunaY77/ello/server/biz/model/public/workspace"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

var activeRunStatuses = []string{"queued", "running", "waiting_for_user", "waiting_for_peer"}

// ListWorktrees returns cursor-paginated Worktrees for projectID (HTTP-112).
func (s *Service) ListWorktrees(
	ctx context.Context,
	projectID string,
	hideBotWorkspaces bool,
	cursor string,
	limit int,
) (*wsmodel.WorktreeListResponse, error) {
	if _, err := s.requireProjectRow(ctx, projectID); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		return nil, errno.ValidationError.WithMessage("limit must be between 1 and 200.")
	}
	var hasCursor bool
	var curPrimary int64
	var curUpdatedAt, curID string
	if cursor != "" {
		parts, err := DecodeCursorParts(cursor, 3)
		if err != nil {
			return nil, err
		}
		if parts[0] != "0" && parts[0] != "1" {
			return nil, errno.InvalidWorkspacePath.WithMessage("Invalid worktree pagination cursor.")
		}
		hasCursor = true
		if parts[0] == "1" {
			curPrimary = 1
		}
		curUpdatedAt, curID = parts[1], parts[2]
	}

	db := s.db.ReaderDB.WithContext(ctx).Model(&model.Worktree{}).Where("project_id = ?", projectID)
	if hideBotWorkspaces {
		db = db.Where("owner_bot_id IS NULL")
	}
	if hasCursor {
		db = db.Where(
			"(is_primary < ?) OR (is_primary = ? AND updated_at < ?) OR (is_primary = ? AND updated_at = ? AND id < ?)",
			curPrimary, curPrimary, curUpdatedAt, curPrimary, curUpdatedAt, curID,
		)
	}
	var rows []model.Worktree
	if err := db.Order("is_primary DESC, updated_at DESC, id DESC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list worktrees: %w", err)
	}

	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	items := make([]*wsmodel.WorktreeInfo, 0, len(rows))
	for i := range rows {
		items = append(items, WorktreeRowToInfo(&rows[i]))
	}
	var nextCursor *string
	if hasMore && len(rows) > 0 {
		last := rows[len(rows)-1]
		pStr := "0"
		if last.IsPrimary != 0 {
			pStr = "1"
		}
		c := EncodeCursor(pStr, last.UpdatedAt, last.ID)
		nextCursor = &c
	}
	return &wsmodel.WorktreeListResponse{
		Items:      items,
		NextCursor: nextCursor,
		HasMore:    hasMore,
	}, nil
}

// GetWorktree fetches a single Worktree by ID (HTTP-169).
func (s *Service) GetWorktree(ctx context.Context, worktreeID string) (*wsmodel.WorktreeInfo, error) {
	row, err := s.requireWorktreeRow(ctx, worktreeID)
	if err != nil {
		return nil, err
	}
	return WorktreeRowToInfo(row), nil
}

// ListGitWorktrees executes `git worktree list --porcelain` for a Project repo (HTTP-114).
func (s *Service) ListGitWorktrees(
	ctx context.Context,
	projectID, repoRelPath string,
) (*wsmodel.GitWorktreeListResponse, error) {
	project, err := s.requireProjectRow(ctx, projectID)
	if err != nil {
		return nil, err
	}
	repoDir, err := s.resolveProjectRepoDir(project, repoRelPath)
	if err != nil {
		return nil, err
	}
	res, err := s.git.RunGit(ctx, repoDir, []string{"worktree", "list", "--porcelain"}, nil, DefaultGitTimeout, true)
	if err != nil {
		return nil, err
	}
	return &wsmodel.GitWorktreeListResponse{
		ProjectId:   projectID,
		RepoRelPath: repoRelPath,
		Items:       ParseWorktreePorcelain(res.StdoutText()),
	}, nil
}

// ParseWorktreePorcelain parses `git worktree list --porcelain` output.
func ParseWorktreePorcelain(output string) []*wsmodel.GitWorktreeListItem {
	items := make([]*wsmodel.GitWorktreeListItem, 0, 4)
	var cur *wsmodel.GitWorktreeListItem
	flush := func() {
		if cur != nil && cur.Path != "" {
			items = append(items, cur)
		}
		cur = nil
	}
	for _, rawLine := range strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(rawLine) == "" {
			flush()
			continue
		}
		if cur == nil {
			cur = &wsmodel.GitWorktreeListItem{}
		}
		applyWorktreePorcelainLine(cur, rawLine)
	}
	flush()
	return items
}

func applyWorktreePorcelainLine(cur *wsmodel.GitWorktreeListItem, line string) {
	switch {
	case strings.HasPrefix(line, "worktree "):
		cur.Path = strings.TrimSpace(strings.TrimPrefix(line, "worktree "))
	case strings.HasPrefix(line, "HEAD "):
		v := strings.TrimSpace(strings.TrimPrefix(line, "HEAD "))
		cur.Head = &v
	case strings.HasPrefix(line, "branch "):
		v := strings.TrimPrefix(strings.TrimSpace(strings.TrimPrefix(line, "branch ")), "refs/heads/")
		cur.Branch = &v
	case line == "bare":
		cur.IsBare = true
	case line == "detached":
		cur.IsDetached = true
	case strings.HasPrefix(line, "locked"):
		cur.IsLocked = true
	case strings.HasPrefix(line, "prunable"):
		cur.IsPrunable = true
	}
}

// PruneWorktrees executes `git worktree prune` on a single or all Project repos (HTTP-115).
func (s *Service) PruneWorktrees(
	ctx context.Context,
	projectID string,
	repoRelPath *string,
) (*wsmodel.WorktreePruneResponse, error) {
	project, err := s.requireProjectRow(ctx, projectID)
	if err != nil {
		return nil, err
	}
	var targets []string
	if repoRelPath != nil {
		targets = []string{*repoRelPath}
	} else {
		if project.IsGitRepo != 0 {
			targets = append(targets, "")
		}
		targets = append(targets, DecodeJSONStringSlice(project.NestedReposJSON)...)
	}
	pruned := make([]string, 0, len(targets))
	for _, rel := range targets {
		repoDir, rErr := s.resolveProjectRepoDir(project, rel)
		if rErr != nil {
			return nil, rErr
		}
		if _, gErr := s.git.RunGit(ctx, repoDir, []string{"worktree", "prune"}, nil, DefaultGitTimeout, true); gErr != nil {
			return nil, gErr
		}
		pruned = append(pruned, rel)
	}
	return &wsmodel.WorktreePruneResponse{
		ProjectId:   projectID,
		PrunedRepos: pruned,
	}, nil
}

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
// persisting rows + change_events atomically (HTTP-113).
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
				Patch:    map[string]any{"branch": branch, "repo_rel_path": item.relPath},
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

// WorktreePatchInput distinguishes omitted fields from explicit clears on PATCH.
type WorktreePatchInput struct {
	ExpectedRevision    int32
	HasDisplayName      bool
	DisplayName         *string
	HasEmoji            bool
	Emoji               *string
	HasKanbanStatus     bool
	KanbanStatus        *string
	HasNotesMD          bool
	NotesMD             *string
	HasPRURL            bool
	PRURL               *string
	HasLinkedRefs       bool
	LinkedRefs          []*wsmodel.LinkedRef
	HasParentWorktreeID bool
	ParentWorktreeID    *string
}

// UpdateWorktree updates Worktree metadata under optimistic revision CAS (HTTP-170).
func (s *Service) UpdateWorktree(
	ctx context.Context,
	worktreeID string,
	in WorktreePatchInput,
) (*wsmodel.WorktreeInfo, error) {
	if in.ExpectedRevision < 1 {
		return nil, errno.ValidationError.WithMessage("expected_revision must be >= 1.")
	}
	if in.HasKanbanStatus && in.KanbanStatus != nil && !IsValidKanbanStatus(*in.KanbanStatus) {
		return nil, errno.ValidationError.WithMessage("Invalid kanban_status value.")
	}
	if in.HasParentWorktreeID && in.ParentWorktreeID != nil && strings.TrimSpace(*in.ParentWorktreeID) != "" {
		if *in.ParentWorktreeID == worktreeID {
			return nil, errno.InvalidWorkspacePath.WithMessage("Worktree cannot be its own parent.")
		}
		if _, err := s.requireWorktreeRow(ctx, *in.ParentWorktreeID); err != nil {
			return nil, err
		}
	}

	resolvedRefsJSON, hasRefsUpdate, err := s.resolvePatchedLinkedRefs(ctx, worktreeID, in)
	if err != nil {
		return nil, err
	}

	expectedRev := int64(in.ExpectedRevision)
	values, patch := buildWorktreePatchMap(in, resolvedRefsJSON, hasRefsUpdate, s.db.NowISO(), expectedRev+1)
	var updated *model.Worktree

	committed, txErr := s.db.WriteTxWithEvents(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		w := tx.Worktree
		res, uErr := w.WithContext(ctx).
			Where(w.ID.Eq(worktreeID), w.Revision.Eq(expectedRev)).
			Updates(values)
		if uErr != nil {
			return nil, fmt.Errorf("update worktree %q: %w", worktreeID, uErr)
		}
		if res.RowsAffected == 0 {
			return nil, s.checkWorktreeRevisionConflict(ctx, tx, worktreeID, expectedRev)
		}
		row, fErr := w.WithContext(ctx).Where(w.ID.Eq(worktreeID)).First()
		if fErr != nil {
			return nil, fmt.Errorf("reload worktree %q: %w", worktreeID, fErr)
		}
		updated = row
		scope := map[string]string{"project_id": row.ProjectID, "worktree_id": row.ID}
		if row.OwnerBotID != nil {
			scope["bot_id"] = *row.OwnerBotID
		}
		return []dal.OutboxEvent{
			{
				Entity:   "worktree",
				Action:   dal.ChangeActionUpdated,
				EntityID: row.ID,
				Scope:    scope,
				Revision: &row.Revision,
				Patch:    patch,
			},
		}, nil
	})
	if txErr != nil {
		return nil, txErr
	}
	s.notifyCommittedEvents(committed)
	return WorktreeRowToInfo(updated), nil
}

func (s *Service) resolvePatchedLinkedRefs(
	ctx context.Context,
	worktreeID string,
	in WorktreePatchInput,
) (string, bool, error) {
	if !in.HasLinkedRefs && !in.HasPRURL {
		return "", false, nil
	}
	var cleanPRURL *string
	if in.HasPRURL && in.PRURL != nil && strings.TrimSpace(*in.PRURL) != "" {
		u, err := ValidateHTTPURL(*in.PRURL, "pr_url")
		if err != nil {
			return "", false, err
		}
		cleanPRURL = &u
	}
	var refs []*wsmodel.LinkedRef
	if in.HasLinkedRefs {
		validated, err := ValidateLinkedRefs(in.LinkedRefs)
		if err != nil {
			return "", false, err
		}
		refs = validated
		if in.HasPRURL {
			refs = MergePRURLIntoRefs(refs, cleanPRURL)
		}
	} else {
		cur, err := s.requireWorktreeRow(ctx, worktreeID)
		if err != nil {
			return "", false, err
		}
		refs = MergePRURLIntoRefs(DecodeLinkedRefs(cur.LinkedRefsJSON), cleanPRURL)
	}
	encoded, err := marshalCompactJSON(refs)
	if err != nil {
		return "", false, fmt.Errorf("marshal linked_refs: %w", err)
	}
	return encoded, true, nil
}

func buildWorktreePatchMap(
	in WorktreePatchInput,
	refsJSON string,
	hasRefsUpdate bool,
	nowISO string,
	nextRev int64,
) (values, patch map[string]any) {
	values = map[string]any{"updated_at": nowISO, "revision": nextRev}
	patch = make(map[string]any, 6)
	if in.HasDisplayName {
		values["display_name"] = in.DisplayName
		patch["display_name"] = in.DisplayName
	}
	if in.HasEmoji {
		values["emoji"] = in.Emoji
		patch["emoji"] = in.Emoji
	}
	if in.HasKanbanStatus && in.KanbanStatus != nil {
		values["kanban_status"] = *in.KanbanStatus
		patch["kanban_status"] = *in.KanbanStatus
	}
	if in.HasNotesMD {
		val := ""
		if in.NotesMD != nil {
			val = *in.NotesMD
		}
		values["notes_md"] = val
		patch["notes_md"] = val
	}
	if in.HasParentWorktreeID {
		values["parent_worktree_id"] = in.ParentWorktreeID
		patch["parent_worktree_id"] = in.ParentWorktreeID
	}
	if hasRefsUpdate {
		values["linked_refs_json"] = refsJSON
		patch["linked_refs"] = DecodeLinkedRefs(refsJSON)
	}
	return values, patch
}

// DeleteWorktree removes a non-primary Git Worktree after verifying active
// runs, active leases, and working-tree cleanliness (unless force=true), and
// permanently retires its directory basename (HTTP-168).
func (s *Service) DeleteWorktree(ctx context.Context, worktreeID string, force, deleteBranch bool) error {
	wt, err := s.requireWorktreeRow(ctx, worktreeID)
	if err != nil {
		return err
	}
	if wt.IsPrimary != 0 {
		return errno.WorkspaceConflict.WithMessage(
			"Primary project worktree cannot be deleted directly; unregister the project instead.",
		).WithDetails(map[string]string{"worktree_id": worktreeID})
	}
	project, err := s.requireProjectRow(ctx, wt.ProjectID)
	if err != nil {
		return err
	}
	repoDir, err := s.resolveProjectRepoDir(project, wt.RepoRelPath)
	if err != nil {
		return err
	}
	if err := s.assertNoActiveLeaseOrRun(ctx, worktreeID, force); err != nil {
		return err
	}

	if err := s.removeWorktreeFromDisk(ctx, repoDir, wt, force, deleteBranch); err != nil {
		return err
	}

	dirBase := filepath.Base(wt.Path)
	now := s.db.NowISO()
	committed, txErr := s.db.WriteTxWithEvents(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if _, dErr := tx.Worktree.WithContext(ctx).Where(tx.Worktree.ID.Eq(worktreeID)).Delete(); dErr != nil {
			return nil, fmt.Errorf("delete worktree %q: %w", worktreeID, dErr)
		}
		if dirBase != "" && dirBase != "." && dirBase != string(filepath.Separator) {
			r := tx.RetiredWorktreeName
			_, fErr := r.WithContext(ctx).Where(r.ProjectID.Eq(wt.ProjectID), r.DirBasename.Eq(dirBase)).First()
			if errors.Is(fErr, gorm.ErrRecordNotFound) {
				if cErr := r.WithContext(ctx).Create(&model.RetiredWorktreeName{
					ProjectID:   wt.ProjectID,
					DirBasename: dirBase,
					RetiredAt:   now,
				}); cErr != nil {
					return nil, fmt.Errorf("record retired worktree name: %w", cErr)
				}
			}
		}
		return []dal.OutboxEvent{
			{
				Entity:   "worktree",
				Action:   dal.ChangeActionDeleted,
				EntityID: worktreeID,
				Scope:    map[string]string{"project_id": wt.ProjectID, "worktree_id": worktreeID},
			},
		}, nil
	})
	if txErr != nil {
		return txErr
	}
	s.notifyCommittedEvents(committed)
	return nil
}

func (s *Service) removeWorktreeFromDisk(
	ctx context.Context,
	repoDir string,
	wt *model.Worktree,
	force, deleteBranch bool,
) error {
	unlock := s.git.LockRepo(repoDir)
	defer unlock()

	fi, statErr := os.Stat(wt.Path)
	wtExists := statErr == nil && fi.IsDir()
	if wtExists && !force {
		if err := s.assertWorktreeClean(ctx, wt.ID, wt.Path); err != nil {
			return err
		}
	}
	if wtExists {
		args := []string{"worktree", "remove"}
		if force {
			args = append(args, "--force")
		}
		args = append(args, "--", wt.Path)
		if _, err := s.git.RunGit(ctx, repoDir, args, nil, DefaultGitTimeout, true); err != nil {
			return err
		}
	}
	_, _ = s.git.RunGit(ctx, repoDir, []string{"worktree", "prune"}, nil, DefaultShortGitTimeout, false)
	if deleteBranch && wt.Branch != "" {
		flag := "-d"
		if force {
			flag = "-D"
		}
		_, _ = s.git.RunGit(ctx, repoDir, []string{"branch", flag, "--", wt.Branch}, nil, DefaultShortGitTimeout, false)
	}
	return nil
}

func (s *Service) assertWorktreeClean(ctx context.Context, worktreeID, wtPath string) error {
	res, err := s.git.RunGit(ctx, wtPath, []string{"status", "--porcelain"}, nil, 15*time.Second, false)
	if err != nil {
		return err
	}
	dirty := make([]string, 0, 8)
	for _, line := range strings.Split(strings.ReplaceAll(res.StdoutText(), "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) != "" {
			dirty = append(dirty, line)
		}
	}
	if len(dirty) > 0 {
		sample := dirty
		if len(sample) > 10 {
			sample = sample[:10]
		}
		return errno.WorktreeDirty.WithMessage(
			fmt.Sprintf("Worktree '%s' has %d uncommitted change(s); pass force=true to delete.", worktreeID, len(dirty)),
		).WithDetails(map[string]string{
			"worktree_id":    worktreeID,
			"dirty_count":    strconv.Itoa(len(dirty)),
			"sample_entries": strings.Join(sample, "\n"),
		})
	}
	return nil
}

func (s *Service) assertNoActiveLeaseOrRun(ctx context.Context, worktreeID string, allowForceLease bool) error {
	var activeRunIDs []string
	if err := s.db.ReaderDB.WithContext(ctx).
		Table("runs").
		Select("runs.id").
		Joins("JOIN sessions ON runs.session_id = sessions.id").
		Where("sessions.worktree_id = ? AND runs.status IN ?", worktreeID, activeRunStatuses).
		Limit(5).
		Pluck("runs.id", &activeRunIDs).Error; err != nil {
		return fmt.Errorf("check active runs for worktree %q: %w", worktreeID, err)
	}
	if len(activeRunIDs) > 0 {
		return errno.WorkspaceConflict.WithMessage(
			fmt.Sprintf("Worktree '%s' has active run(s) and cannot be deleted.", worktreeID),
		).WithDetails(map[string]string{"worktree_id": worktreeID, "active_run_ids": strings.Join(activeRunIDs, ",")})
	}

	if allowForceLease {
		return nil
	}
	now := s.db.NowISO()
	wl := s.db.ReaderQuery.WorktreeLease
	leases, err := wl.WithContext(ctx).Where(wl.WorktreeID.Eq(worktreeID)).Find()
	if err != nil {
		return fmt.Errorf("check active leases for worktree %q: %w", worktreeID, err)
	}
	active := make([]*model.WorktreeLease, 0, len(leases))
	for _, l := range leases {
		if l.ExpiresAt == nil || *l.ExpiresAt > now {
			active = append(active, l)
		}
	}
	if len(active) > 0 {
		first := active[0]
		details := map[string]string{
			"worktree_id":        worktreeID,
			"lease_mode":         first.Mode,
			"active_lease_count": strconv.Itoa(len(active)),
		}
		if first.HolderDispatchID != nil {
			details["holder_dispatch_id"] = *first.HolderDispatchID
		}
		if first.HolderSessionID != nil {
			details["holder_session_id"] = *first.HolderSessionID
		}
		return errno.WorkspaceConflict.WithMessage(
			fmt.Sprintf("Worktree '%s' holds %d active '%s' lease(s).", worktreeID, len(active), first.Mode),
		).WithDetails(details)
	}
	return nil
}

// SleepWorktree transitions a Worktree to sleeping while preserving disk files
// (HTTP-188). The optimistic expected_revision CAS and state persistence commit
// BEFORE onWorktreeSleep runs so stale revisions immediately return 409 without
// firing shutdown hooks.
func (s *Service) SleepWorktree(ctx context.Context, worktreeID string, expectedRevision *int32) (*wsmodel.WorktreeInfo, error) {
	if expectedRevision != nil && *expectedRevision < 1 {
		return nil, errno.ValidationError.WithMessage("expected_revision must be >= 1.")
	}
	wt, err := s.requireWorktreeRow(ctx, worktreeID)
	if err != nil {
		return nil, err
	}
	rev := wt.Revision
	if expectedRevision != nil {
		rev = int64(*expectedRevision)
	}
	updated, prevState, err := s.setWorktreeSleepState(ctx, worktreeID, rev, SleepStateSleeping)
	if err != nil {
		return nil, err
	}
	if prevState != SleepStateSleeping && s.onWorktreeSleep != nil {
		if hookErr := s.onWorktreeSleep(ctx, worktreeID); hookErr != nil {
			return nil, hookErr
		}
	}
	return updated, nil
}

// WakeWorktree transitions a sleeping Worktree back to active (HTTP-191).
func (s *Service) WakeWorktree(ctx context.Context, worktreeID string, expectedRevision *int32) (*wsmodel.WorktreeInfo, error) {
	if expectedRevision != nil && *expectedRevision < 1 {
		return nil, errno.ValidationError.WithMessage("expected_revision must be >= 1.")
	}
	wt, err := s.requireWorktreeRow(ctx, worktreeID)
	if err != nil {
		return nil, err
	}
	rev := wt.Revision
	if expectedRevision != nil {
		rev = int64(*expectedRevision)
	}
	updated, _, err := s.setWorktreeSleepState(ctx, worktreeID, rev, SleepStateActive)
	if err != nil {
		return nil, err
	}
	return updated, nil
}

func (s *Service) setWorktreeSleepState(
	ctx context.Context,
	worktreeID string,
	expectedRev int64,
	targetState string,
) (*wsmodel.WorktreeInfo, string, error) {
	var updated *model.Worktree
	var prevState string
	nextRev := expectedRev + 1
	committed, txErr := s.db.WriteTxWithEvents(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		w := tx.Worktree
		cur, cErr := w.WithContext(ctx).Where(w.ID.Eq(worktreeID)).First()
		if cErr != nil {
			if errors.Is(cErr, gorm.ErrRecordNotFound) {
				return nil, errno.ResourceNotFound.WithMessage("Worktree not found.").
					WithDetails(map[string]string{"entity": "worktree", "entity_id": worktreeID})
			}
			return nil, fmt.Errorf("load worktree %q for sleep state: %w", worktreeID, cErr)
		}
		if cur.Revision != expectedRev {
			return nil, errno.RevisionConflict.WithDetails(map[string]string{
				"entity":            "worktree",
				"entity_id":         worktreeID,
				"expected_revision": strconv.FormatInt(expectedRev, 10),
				"current_revision":  strconv.FormatInt(cur.Revision, 10),
			})
		}
		prevState = cur.SleepState

		res, uErr := w.WithContext(ctx).
			Where(w.ID.Eq(worktreeID), w.Revision.Eq(expectedRev)).
			Updates(map[string]any{
				"sleep_state": targetState,
				"revision":    nextRev,
				"updated_at":  s.db.NowISO(),
			})
		if uErr != nil {
			return nil, fmt.Errorf("update sleep_state %q: %w", worktreeID, uErr)
		}
		if res.RowsAffected == 0 {
			return nil, s.checkWorktreeRevisionConflict(ctx, tx, worktreeID, expectedRev)
		}
		row, fErr := w.WithContext(ctx).Where(w.ID.Eq(worktreeID)).First()
		if fErr != nil {
			return nil, fmt.Errorf("reload worktree %q: %w", worktreeID, fErr)
		}
		updated = row
		return []dal.OutboxEvent{
			{
				Entity:   "worktree",
				Action:   dal.ChangeActionUpdated,
				EntityID: row.ID,
				Scope:    map[string]string{"project_id": row.ProjectID, "worktree_id": row.ID},
				Revision: &row.Revision,
				Patch:    map[string]any{"sleep_state": targetState},
			},
		}, nil
	})
	if txErr != nil {
		return nil, "", txErr
	}
	s.notifyCommittedEvents(committed)
	return WorktreeRowToInfo(updated), prevState, nil
}

// HandoverWorktree atomically transfers Worktree ownership and active non-home
// sessions to targetBotID without interrupting live runs (HTTP-185).
func (s *Service) HandoverWorktree(
	ctx context.Context,
	worktreeID, targetBotID string,
	instruction *string,
	harnessPolicy string,
	expectedRevision *int32,
) (*wsmodel.WorktreeHandoverResult, error) {
	cleanedBotID := strings.TrimSpace(targetBotID)
	if cleanedBotID == "" {
		return nil, errno.ValidationError.WithMessage("target_bot_id must not be blank.")
	}
	if strings.TrimSpace(harnessPolicy) == "" {
		harnessPolicy = "keep_current"
	}
	if !IsValidHandoverHarnessPolicy(harnessPolicy) {
		return nil, errno.ValidationError.WithMessage("Invalid harness_policy value.")
	}
	targetBot, err := s.requireActiveBot(ctx, cleanedBotID)
	if err != nil {
		return nil, err
	}

	now := s.db.NowISO()
	transferred := make([]string, 0, 4)
	var updatedWT *model.Worktree

	committed, txErr := s.db.WriteTxWithEvents(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		w := tx.Worktree
		wt, fErr := w.WithContext(ctx).Where(w.ID.Eq(worktreeID)).First()
		if fErr != nil {
			if errors.Is(fErr, gorm.ErrRecordNotFound) {
				return nil, errno.ResourceNotFound.WithMessage("Worktree not found.").
					WithDetails(map[string]string{"entity": "worktree", "entity_id": worktreeID})
			}
			return nil, fmt.Errorf("load worktree %q: %w", worktreeID, fErr)
		}
		if expectedRevision != nil && wt.Revision != int64(*expectedRevision) {
			return nil, errno.RevisionConflict.WithDetails(map[string]string{
				"entity":            "worktree",
				"entity_id":         worktreeID,
				"expected_revision": strconv.FormatInt(int64(*expectedRevision), 10),
				"current_revision":  strconv.FormatInt(wt.Revision, 10),
			})
		}
		nextWTRev := wt.Revision + 1
		if _, uErr := w.WithContext(ctx).Where(w.ID.Eq(worktreeID)).Updates(map[string]any{
			"owner_bot_id": cleanedBotID,
			"revision":     nextWTRev,
			"updated_at":   now,
		}); uErr != nil {
			return nil, fmt.Errorf("handover worktree %q: %w", worktreeID, uErr)
		}
		wt.OwnerBotID = &cleanedBotID
		wt.Revision = nextWTRev
		wt.UpdatedAt = now
		updatedWT = wt

		events, sErr := transferWorktreeSessionsTx(ctx, tx, wt, targetBot, harnessPolicy, now, &transferred)
		if sErr != nil {
			return nil, sErr
		}
		events = append(events, dal.OutboxEvent{
			Entity:   "worktree",
			Action:   dal.ChangeActionUpdated,
			EntityID: worktreeID,
			Scope:    map[string]string{"project_id": wt.ProjectID, "worktree_id": worktreeID, "bot_id": cleanedBotID},
			Revision: &wt.Revision,
			Patch:    map[string]any{"owner_bot_id": cleanedBotID, "transferred_session_ids": transferred},
		})
		return events, nil
	})
	if txErr != nil {
		return nil, txErr
	}
	s.notifyCommittedEvents(committed)
	return &wsmodel.WorktreeHandoverResult{
		Worktree:              WorktreeRowToInfo(updatedWT),
		TargetBotId:           cleanedBotID,
		TransferredSessionIds: transferred,
		HarnessPolicy:         harnessPolicy,
		Instruction:           instruction,
	}, nil
}

func transferWorktreeSessionsTx(
	ctx context.Context,
	tx *query.Query,
	wt *model.Worktree,
	targetBot *model.Bot,
	harnessPolicy, now string,
	transferred *[]string,
) ([]dal.OutboxEvent, error) {
	sessQ := tx.Session
	sessions, err := sessQ.WithContext(ctx).
		Where(
			sessQ.WorktreeID.Eq(wt.ID),
			sessQ.ArchivedAt.IsNull(),
			sessQ.SessionKind.Neq("home"),
		).
		Find()
	if err != nil {
		return nil, fmt.Errorf("load sessions for handover: %w", err)
	}
	events := make([]dal.OutboxEvent, 0, len(sessions)+1)
	for _, sess := range sessions {
		nextRev := sess.Revision + 1
		upd := map[string]any{
			"bot_id":     targetBot.ID,
			"revision":   nextRev,
			"updated_at": now,
		}
		if harnessPolicy == "switch_on_next_turn" && targetBot.DefaultHarnessID != sess.HarnessID {
			upd["pending_harness_switch"] = targetBot.DefaultHarnessID
		}
		if _, uErr := sessQ.WithContext(ctx).Where(sessQ.ID.Eq(sess.ID)).Updates(upd); uErr != nil {
			return nil, fmt.Errorf("transfer session %q: %w", sess.ID, uErr)
		}
		*transferred = append(*transferred, sess.ID)
		revCopy := nextRev
		events = append(events, dal.OutboxEvent{
			Entity:   "session",
			Action:   dal.ChangeActionUpdated,
			EntityID: sess.ID,
			Scope: map[string]string{
				"bot_id":      targetBot.ID,
				"project_id":  wt.ProjectID,
				"worktree_id": wt.ID,
				"session_id":  sess.ID,
			},
			Revision: &revCopy,
			Patch:    map[string]any{"bot_id": targetBot.ID, "harness_policy": harnessPolicy},
		})
	}
	return events, nil
}

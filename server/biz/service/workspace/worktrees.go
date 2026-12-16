package workspace

import (
	"context"
	"fmt"
	"strings"

	"gorm.io/gen/field"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	wsmodel "github.com/LunaY77/ello/server/biz/model/public/workspace"
	"github.com/LunaY77/ello/server/pkg/errno"
)

var activeRunStatuses = []string{"queued", "running", "waiting_for_user", "waiting_for_peer"}

// ListWorktrees returns cursor-paginated Worktrees for projectID.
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

// GetWorktree fetches a single Worktree by ID.
func (s *Service) GetWorktree(ctx context.Context, worktreeID string) (*wsmodel.WorktreeInfo, error) {
	row, err := s.requireWorktreeRow(ctx, worktreeID)
	if err != nil {
		return nil, err
	}
	return WorktreeRowToInfo(row), nil
}

// ListGitWorktrees executes `git worktree list --porcelain` for a Project repo.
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

// PruneWorktrees executes `git worktree prune` on a single or all Project repos.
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

// UpdateWorktree updates Worktree metadata under optimistic revision CAS.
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
	nextRev := expectedRev + 1
	nowISO := s.db.NowISO()
	patch := buildWorktreeUpdatePatch(in, resolvedRefsJSON, hasRefsUpdate)
	var updated *model.Worktree

	committed, txErr := s.db.WriteTxWithEvents(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		w := tx.Worktree
		assigns := buildWorktreePatchAssigns(tx, patch, resolvedRefsJSON, hasRefsUpdate, nowISO, nextRev)
		res, uErr := w.WithContext(ctx).
			Where(w.ID.Eq(worktreeID), w.Revision.Eq(expectedRev)).
			UpdateSimple(assigns...)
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

func buildWorktreeUpdatePatch(
	in WorktreePatchInput,
	refsJSON string,
	hasRefsUpdate bool,
) worktreeUpdatePatch {
	var patch worktreeUpdatePatch
	if in.HasDisplayName {
		patch.hasDisplayName = true
		patch.displayName = in.DisplayName
	}
	if in.HasEmoji {
		patch.hasEmoji = true
		patch.emoji = in.Emoji
	}
	if in.HasKanbanStatus && in.KanbanStatus != nil {
		patch.hasKanbanStatus = true
		patch.kanbanStatus = *in.KanbanStatus
	}
	if in.HasNotesMD {
		patch.hasNotesMD = true
		if in.NotesMD != nil {
			patch.notesMD = *in.NotesMD
		}
	}
	if in.HasParentWorktreeID {
		patch.hasParentWorktreeID = true
		patch.parentWorktreeID = in.ParentWorktreeID
	}
	if hasRefsUpdate {
		patch.hasLinkedRefs = true
		patch.linkedRefs = DecodeLinkedRefs(refsJSON)
	}
	return patch
}

func buildWorktreePatchAssigns(
	tx *query.Query,
	patch worktreeUpdatePatch,
	refsJSON string,
	hasRefsUpdate bool,
	nowISO string,
	nextRev int64,
) []field.AssignExpr {
	w := tx.Worktree
	assigns := []field.AssignExpr{
		w.UpdatedAt.Value(nowISO),
		w.Revision.Value(nextRev),
	}
	if patch.hasDisplayName {
		assigns = append(assigns, nullableStringAssign(w.DisplayName, patch.displayName))
	}
	if patch.hasEmoji {
		assigns = append(assigns, nullableStringAssign(w.Emoji, patch.emoji))
	}
	if patch.hasKanbanStatus {
		assigns = append(assigns, w.KanbanStatus.Value(patch.kanbanStatus))
	}
	if patch.hasNotesMD {
		assigns = append(assigns, w.NotesMD.Value(patch.notesMD))
	}
	if patch.hasParentWorktreeID {
		assigns = append(assigns, nullableStringAssign(w.ParentWorktreeID, patch.parentWorktreeID))
	}
	if hasRefsUpdate {
		assigns = append(assigns, w.LinkedRefsJSON.Value(refsJSON))
	}
	return assigns
}

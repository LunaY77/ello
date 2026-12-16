package session

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gen/field"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func (s *Service) resolveSessionWorkspaceRoots(ctx context.Context, sessRow *model.Session) []string {
	var roots []string
	if sessRow.WorktreeID != nil && *sessRow.WorktreeID != "" {
		if wt, err := s.db.ReaderQuery.Worktree.WithContext(ctx).Where(s.db.ReaderQuery.Worktree.ID.Eq(*sessRow.WorktreeID)).First(); err == nil && wt.Path != "" {
			roots = append(roots, wt.Path)
		}
	}
	if sessRow.ProjectID != nil && *sessRow.ProjectID != "" {
		if p, err := s.db.ReaderQuery.Project.WithContext(ctx).Where(s.db.ReaderQuery.Project.ID.Eq(*sessRow.ProjectID)).First(); err == nil && p.RootPath != "" {
			roots = append(roots, p.RootPath)
		}
	}
	return roots
}

func (s *Service) querySessionsPage(
	ctx context.Context,
	req ListRequest,
	cursor *Cursor,
	limit int,
) ([]*model.Session, error) {
	db := s.db.ReaderDB.WithContext(ctx).Model(&model.Session{})
	if req.BotID != "" {
		db = db.Where("bot_id = ?", req.BotID)
	}
	if req.ProjectID != "" {
		db = db.Where("project_id = ?", req.ProjectID)
	}
	if req.WorktreeID != "" {
		db = db.Where("worktree_id = ?", req.WorktreeID)
	}
	if req.SessionKind != "" {
		db = db.Where("session_kind = ?", string(req.SessionKind))
	} else if req.IncludeHome != nil && !*req.IncludeHome {
		db = db.Where("session_kind != ?", string(KindHome))
	}
	if !req.IncludeEphemeral {
		db = db.Where("ephemeral = 0")
	}
	if !req.IncludeArchived {
		db = db.Where("archived_at IS NULL")
	}
	if req.UnreadOnly {
		db = db.Where("latest_seq > last_read_seq")
	}
	if q := strings.TrimSpace(req.Query); q != "" {
		like := "%" + strings.ToLower(q) + "%"
		db = db.Where("LOWER(title) LIKE ?", like)
	}
	if cursor != nil {
		db = db.Where(
			"(pinned < ?) OR (pinned = ? AND updated_at < ?) OR (pinned = ? AND updated_at = ? AND id < ?)",
			cursor.Pinned, cursor.Pinned, cursor.UpdatedAt, cursor.Pinned, cursor.UpdatedAt, cursor.ID,
		)
	}
	var rows []*model.Session
	if err := db.Order("pinned DESC, updated_at DESC, id DESC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	return rows, nil
}

func (s *Service) validateSessionScope(
	ctx context.Context,
	kind Kind,
	botID string,
	projectID, worktreeID *string,
) (*string, *model.Worktree, error) {
	if kind == KindHome {
		return nil, nil, s.validateHomeScope(ctx, botID, projectID, worktreeID)
	}
	resolvedProject, wt, err := s.resolveWorktreeScope(ctx, projectID, worktreeID)
	if err != nil {
		return nil, nil, err
	}
	if err := s.ensureProjectExists(ctx, resolvedProject); err != nil {
		return nil, nil, err
	}
	return resolvedProject, wt, nil
}

func (s *Service) validateHomeScope(ctx context.Context, botID string, projectID, worktreeID *string) error {
	if (projectID != nil && *projectID != "") || (worktreeID != nil && *worktreeID != "") {
		return errno.InvalidRequest.WithMessage("Home session must not bind a project_id or worktree_id.")
	}
	sess := s.db.ReaderQuery.Session
	existing, err := sess.WithContext(ctx).
		Where(sess.BotID.Eq(botID), sess.SessionKind.Eq(string(KindHome)), sess.ArchivedAt.IsNull()).
		First()
	if err == nil && existing != nil {
		return errno.Conflict.WithMessage(fmt.Sprintf("Bot %q already has an active home session %q.", botID, existing.ID))
	}
	return nil
}

func (s *Service) resolveWorktreeScope(ctx context.Context, projectID, worktreeID *string) (*string, *model.Worktree, error) {
	resolvedProject := cloneStringPtr(projectID)
	if worktreeID == nil || *worktreeID == "" {
		return resolvedProject, nil, nil
	}
	row, err := s.db.ReaderQuery.Worktree.WithContext(ctx).Where(s.db.ReaderQuery.Worktree.ID.Eq(*worktreeID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Worktree %q not found.", *worktreeID))
		}
		return nil, nil, fmt.Errorf("load worktree %q: %w", *worktreeID, err)
	}
	if resolvedProject != nil && *resolvedProject != "" && row.ProjectID != *resolvedProject {
		return nil, nil, errno.InvalidRequest.WithMessage(
			fmt.Sprintf("Worktree %q does not belong to project %q.", *worktreeID, *resolvedProject),
		)
	}
	pid := row.ProjectID
	return &pid, row, nil
}

func (s *Service) ensureProjectExists(ctx context.Context, projectID *string) error {
	if projectID == nil || *projectID == "" {
		return nil
	}
	if _, err := s.db.ReaderQuery.Project.WithContext(ctx).Where(s.db.ReaderQuery.Project.ID.Eq(*projectID)).First(); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errno.ResourceNotFound.WithMessage(fmt.Sprintf("Project %q not found.", *projectID))
		}
		return fmt.Errorf("load project %q: %w", *projectID, err)
	}
	return nil
}

func (s *Service) resolveWorkspacePatch(
	ctx context.Context,
	req PatchRequest,
) (OptionalField[string], OptionalField[string], error) {
	proj := req.ProjectID
	wt := req.WorktreeID
	if wt.Set && wt.Value != nil && *wt.Value != "" {
		row, err := s.db.ReaderQuery.Worktree.WithContext(ctx).Where(s.db.ReaderQuery.Worktree.ID.Eq(*wt.Value)).First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return proj, wt, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Worktree %q not found.", *wt.Value))
			}
			return proj, wt, fmt.Errorf("load worktree %q: %w", *wt.Value, err)
		}
		if !proj.Set || proj.Value == nil {
			pid := row.ProjectID
			proj = OptionalField[string]{Set: true, Value: &pid}
		} else if *proj.Value != row.ProjectID {
			return proj, wt, errno.InvalidRequest.WithMessage(
				fmt.Sprintf("Worktree %q does not belong to project %q.", *wt.Value, *proj.Value),
			)
		}
	} else if proj.Set && proj.Value == nil && !wt.Set {
		wt = OptionalField[string]{Set: true, Value: nil}
	}
	if proj.Set {
		if err := s.ensureProjectExists(ctx, proj.Value); err != nil {
			return proj, wt, err
		}
	}
	return proj, wt, nil
}

// buildSessionPatchAssigns constructs gorm/gen UpdateSimple expressions (using
// col.Null() for explicit SQL NULL clears and col.Value(...) for explicit zero
// values) together with a typed JSON-raw outbox patch map.
func buildSessionPatchAssigns(
	tx *query.Query,
	req PatchRequest,
	proj, wt OptionalField[string],
	nextRev int64,
	now string,
) ([]field.AssignExpr, map[string]json.RawMessage) {
	sess := tx.Session
	assigns := []field.AssignExpr{
		sess.Revision.Value(nextRev),
		sess.UpdatedAt.Value(now),
	}
	patch := map[string]json.RawMessage{
		"revision":   mustRawJSON(nextRev),
		"updated_at": mustRawJSON(now),
	}
	assigns = appendMetadataPatchAssigns(tx, assigns, patch, req, proj, wt, now)
	assigns = appendOverridePatchAssigns(tx, assigns, patch, req)
	return assigns, patch
}

func appendMetadataPatchAssigns(
	tx *query.Query,
	assigns []field.AssignExpr,
	patch map[string]json.RawMessage,
	req PatchRequest,
	proj, wt OptionalField[string],
	now string,
) []field.AssignExpr {
	sess := tx.Session
	if req.Title.Set && req.Title.Value != nil {
		title := strings.TrimSpace(*req.Title.Value)
		assigns = append(assigns, sess.Title.Value(title))
		patch["title"] = mustRawJSON(title)
	}
	if proj.Set {
		assigns = append(assigns, nullableStringAssign(sess.ProjectID, proj.Value))
		patch["project_id"] = mustRawJSON(proj.Value)
	}
	if wt.Set {
		assigns = append(assigns, nullableStringAssign(sess.WorktreeID, wt.Value))
		patch["worktree_id"] = mustRawJSON(wt.Value)
	}
	if req.Pinned.Set && req.Pinned.Value != nil {
		v := boolToInt64(*req.Pinned.Value)
		assigns = append(assigns, sess.Pinned.Value(v))
		patch["pinned"] = mustRawJSON(v)
	}
	if req.Muted.Set && req.Muted.Value != nil {
		v := boolToInt64(*req.Muted.Value)
		assigns = append(assigns, sess.Muted.Value(v))
		patch["muted"] = mustRawJSON(v)
	}
	if req.Archived.Set {
		if req.Archived.Value != nil && *req.Archived.Value {
			assigns = append(assigns, sess.ArchivedAt.Value(now))
			patch["archived_at"] = mustRawJSON(now)
		} else {
			assigns = append(assigns, sess.ArchivedAt.Null())
			patch["archived_at"] = json.RawMessage(`null`)
		}
	}
	if req.MarkReadSeq.Set && req.MarkReadSeq.Value != nil {
		assigns = append(assigns, sess.LastReadSeq.Value(*req.MarkReadSeq.Value))
		patch["last_read_seq"] = mustRawJSON(*req.MarkReadSeq.Value)
	}
	return assigns
}

func appendOverridePatchAssigns(
	tx *query.Query,
	assigns []field.AssignExpr,
	patch map[string]json.RawMessage,
	req PatchRequest,
) []field.AssignExpr {
	sess := tx.Session
	if req.ModelOverride.Set {
		assigns = append(assigns, nullableStringAssign(sess.ModelOverride, req.ModelOverride.Value))
		patch["model_override"] = mustRawJSON(req.ModelOverride.Value)
	}
	if req.EffortOverride.Set {
		assigns = append(assigns, nullableStringAssign(sess.EffortOverride, req.EffortOverride.Value))
		patch["effort_override"] = mustRawJSON(req.EffortOverride.Value)
	}
	if req.FastOverride.Set {
		assigns = append(assigns, nullableBoolInt64Assign(sess.FastOverride, req.FastOverride.Value))
		if req.FastOverride.Value != nil {
			patch["fast_override"] = mustRawJSON(boolToInt64(*req.FastOverride.Value))
		} else {
			patch["fast_override"] = json.RawMessage(`null`)
		}
	}
	if req.PermissionModeOverride.Set {
		assigns = append(assigns, nullableStringAssign(sess.PermissionModeOverride, req.PermissionModeOverride.Value))
		patch["permission_mode_override"] = mustRawJSON(req.PermissionModeOverride.Value)
	}
	if req.ComputerTargetOverride.Set {
		assigns = append(assigns, nullableStringAssign(sess.ComputerTargetOverride, req.ComputerTargetOverride.Value))
		patch["computer_target_override"] = mustRawJSON(req.ComputerTargetOverride.Value)
	}
	return assigns
}

func mustRawJSON(v any) json.RawMessage {
	raw, err := marshalCanonicalJSONBytes(v)
	if err != nil {
		return json.RawMessage(`null`)
	}
	return json.RawMessage(raw)
}

func (s *Service) requireSession(ctx context.Context, sessionID string) (*model.Session, error) {
	return s.scheduler.requireSession(ctx, sessionID)
}

func (s *Service) requireBot(ctx context.Context, botID string) (*model.Bot, error) {
	row, err := s.db.ReaderQuery.Bot.WithContext(ctx).Where(s.db.ReaderQuery.Bot.ID.Eq(botID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Bot %q not found.", botID))
		}
		return nil, fmt.Errorf("load bot %q: %w", botID, err)
	}
	return row, nil
}

func clampPageLimit(limit int) (int, error) {
	if limit == 0 {
		return defaultPageLimit, nil
	}
	if limit < 1 || limit > maxPageLimit {
		return 0, errno.InvalidParameter.WithMessage(fmt.Sprintf("Pagination limit must be between 1 and %d.", maxPageLimit))
	}
	return limit, nil
}

func hashRequestPayload(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("marshal payload for idempotency hash: %w", err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

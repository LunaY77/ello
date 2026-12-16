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

	"gorm.io/gen/field"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	wsmodel "github.com/LunaY77/ello/server/biz/model/public/workspace"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// DeleteWorktree removes a non-primary Git Worktree after verifying active
// runs, active leases, and working-tree cleanliness (unless force=true), and
// permanently retires its directory basename.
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

// SleepWorktree transitions a Worktree to sleeping while preserving disk files.
// The optimistic expected_revision CAS and state persistence commit BEFORE
// onWorktreeSleep runs so stale revisions immediately return 409 without firing
// shutdown hooks.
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

// WakeWorktree transitions a sleeping Worktree back to active.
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
	nowISO := s.db.NowISO()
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
			UpdateSimple(
				w.SleepState.Value(targetState),
				w.Revision.Value(nextRev),
				w.UpdatedAt.Value(nowISO),
			)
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
				Patch:    worktreeSleepPatch{SleepState: targetState},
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
// sessions to targetBotID without interrupting live runs.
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
		if _, uErr := w.WithContext(ctx).Where(w.ID.Eq(worktreeID)).UpdateSimple(
			w.OwnerBotID.Value(cleanedBotID),
			w.Revision.Value(nextWTRev),
			w.UpdatedAt.Value(now),
		); uErr != nil {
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
			Patch: worktreeHandoverPatch{
				OwnerBotID:            cleanedBotID,
				TransferredSessionIDs: transferred,
			},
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
		assigns := []field.AssignExpr{
			sessQ.BotID.Value(targetBot.ID),
			sessQ.Revision.Value(nextRev),
			sessQ.UpdatedAt.Value(now),
		}
		if harnessPolicy == "switch_on_next_turn" && targetBot.DefaultHarnessID != sess.HarnessID {
			assigns = append(assigns, sessQ.PendingHarnessSwitch.Value(targetBot.DefaultHarnessID))
		}
		if _, uErr := sessQ.WithContext(ctx).Where(sessQ.ID.Eq(sess.ID)).UpdateSimple(assigns...); uErr != nil {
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
			Patch: sessionHandoverPatch{
				BotID:         targetBot.ID,
				HarnessPolicy: harnessPolicy,
			},
		})
	}
	return events, nil
}

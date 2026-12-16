package orchestrate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"gorm.io/gen/field"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func resolveInitialTaskStatusInTx(ctx context.Context, tx *query.Query, deps []string) (SwarmTaskStatus, error) {
	if len(deps) == 0 {
		return SwarmTaskRunning, nil
	}
	rows, err := tx.SwarmTask.WithContext(ctx).
		Select(tx.SwarmTask.ID, tx.SwarmTask.Status).
		Where(tx.SwarmTask.ID.In(deps...)).
		Find()
	if err != nil {
		return "", err
	}
	completed := make(map[string]struct{}, len(rows))
	for _, r := range rows {
		if r.Status == string(SwarmTaskCompleted) {
			completed[r.ID] = struct{}{}
		}
	}
	for _, dep := range deps {
		if _, ok := completed[dep]; !ok {
			return SwarmTaskPending, nil
		}
	}
	return SwarmTaskRunning, nil
}

func upsertWorktreeLeaseInTx(ctx context.Context, tx *query.Query, worktreeID, dispatchID, sessionID string, mode SwarmWorktreeMode, now string) error {
	leaseMode := "exclusive"
	if mode == WorktreeModeExistingSharedReadonly {
		leaseMode = "shared_readonly"
	}
	holderKey := "dispatch:" + dispatchID
	if leaseMode == "exclusive" {
		if _, err := tx.WorktreeLease.WithContext(ctx).
			Where(tx.WorktreeLease.WorktreeID.Eq(worktreeID), tx.WorktreeLease.Mode.Eq("exclusive")).
			Delete(); err != nil {
			return err
		}
	}
	return tx.WorktreeLease.WithContext(ctx).Create(&model.WorktreeLease{
		WorktreeID:       worktreeID,
		HolderKey:        holderKey,
		HolderDispatchID: &dispatchID,
		HolderSessionID:  &sessionID,
		Mode:             leaseMode,
		AcquiredAt:       now,
	})
}

func syncLinkedWorkItemInTx(
	ctx context.Context,
	tx *query.Query,
	workItemID, taskID, assignedBotID, originBotID string,
	transferOwner bool,
	now string,
) (dal.OutboxEvent, bool, error) {
	item, err := tx.WorkItem.WithContext(ctx).Where(tx.WorkItem.ID.Eq(workItemID)).First()
	if err != nil {
		return dal.OutboxEvent{}, false, err
	}
	var (
		assigns []field.AssignExpr
		patch   = linkedWorkItemSyncPatch{Status: item.Status, Title: item.Title}
	)
	if item.SwarmTaskID == nil {
		assigns = append(assigns, tx.WorkItem.SwarmTaskID.Value(taskID))
		patch.SwarmTaskID = &taskID
	}
	if transferOwner && assignedBotID != item.OwnerBotID {
		childCnt, cErr := tx.WorkItem.WithContext(ctx).Where(tx.WorkItem.ParentItemID.Eq(item.ID)).Count()
		if cErr == nil && childCnt == 0 {
			if item.OriginBotID == nil {
				orig := originBotID
				if orig == "" {
					orig = item.OwnerBotID
				}
				assigns = append(assigns, tx.WorkItem.OriginBotID.Value(orig))
			}
			assigns = append(assigns, tx.WorkItem.OwnerBotID.Value(assignedBotID))
			patch.OwnerBotID = &assignedBotID
			item.OwnerBotID = assignedBotID
		}
	}
	if len(assigns) == 0 {
		return dal.OutboxEvent{}, false, nil
	}
	assigns = append(assigns, tx.WorkItem.UpdatedAt.Value(now))
	if _, err := tx.WorkItem.WithContext(ctx).Where(tx.WorkItem.ID.Eq(item.ID)).UpdateSimple(assigns...); err != nil {
		return dal.OutboxEvent{}, false, err
	}
	rev := item.Revision
	return dal.OutboxEvent{
		Entity:   "work_item",
		Action:   dal.ChangeActionUpdated,
		EntityID: item.ID,
		Scope:    map[string]string{"bot_id": item.OwnerBotID, "item_id": item.ID},
		Revision: &rev,
		Patch:    patch,
	}, true, nil
}

func markPreviousDispatchStaleInTx(ctx context.Context, tx *query.Query, task *model.SwarmTask, now string) (*model.SwarmDispatch, bool, error) {
	prev, err := tx.SwarmDispatch.WithContext(ctx).Where(tx.SwarmDispatch.ID.Eq(*task.ActiveDispatchID)).First()
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if prev.Status != string(SwarmDispatchRunning) {
		return prev, true, nil
	}
	if _, err := tx.SwarmDispatch.WithContext(ctx).
		Where(tx.SwarmDispatch.ID.Eq(prev.ID)).
		UpdateSimple(
			tx.SwarmDispatch.Status.Value(string(SwarmDispatchStale)),
			tx.SwarmDispatch.EndedAt.Value(now),
		); err != nil {
		return nil, false, err
	}
	prev.Status = string(SwarmDispatchStale)
	prev.EndedAt = &now
	return prev, true, nil
}

func nextDispatchAttemptInTx(ctx context.Context, tx *query.Query, taskID string) (int64, error) {
	row, err := tx.SwarmDispatch.WithContext(ctx).
		Select(tx.SwarmDispatch.Attempt).
		Where(tx.SwarmDispatch.TaskID.Eq(taskID)).
		Order(tx.SwarmDispatch.Attempt.Desc()).
		First()
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 1, nil
	}
	if err != nil {
		return 0, err
	}
	return row.Attempt + 1, nil
}

func rejectStaleDispatchInTx(ctx context.Context, tx *query.Query, task *model.SwarmTask, disp *model.SwarmDispatch, belongs bool, now string) (dal.OutboxEvent, bool, error) {
	if disp == nil || !belongs || disp.Status == string(SwarmDispatchStale) {
		return dal.OutboxEvent{}, false, nil
	}
	assigns := []field.AssignExpr{tx.SwarmDispatch.Status.Value(string(SwarmDispatchStale))}
	if disp.EndedAt == nil {
		assigns = append(assigns, tx.SwarmDispatch.EndedAt.Value(now))
		disp.EndedAt = &now
	}
	if _, err := tx.SwarmDispatch.WithContext(ctx).Where(tx.SwarmDispatch.ID.Eq(disp.ID)).UpdateSimple(assigns...); err != nil {
		return dal.OutboxEvent{}, false, err
	}
	disp.Status = string(SwarmDispatchStale)
	return dal.OutboxEvent{
		Entity:   "swarm_dispatch",
		Action:   dal.ChangeActionStateChanged,
		EntityID: disp.ID,
		Scope:    map[string]string{"swarm_id": task.SwarmID, "bot_id": disp.BotID, "session_id": disp.SessionID},
		Patch:    swarmDispatchPatch{TaskID: task.ID, Status: string(SwarmDispatchStale)},
	}, true, nil
}

func promoteReadyTasksInTx(ctx context.Context, tx *query.Query, swarmID, now string) ([]string, []dal.OutboxEvent, error) {
	allRows, err := tx.SwarmTask.WithContext(ctx).Where(tx.SwarmTask.SwarmID.Eq(swarmID)).Find()
	if err != nil {
		return nil, nil, err
	}
	completed := make(map[string]struct{}, len(allRows))
	for _, r := range allRows {
		if r.Status == string(SwarmTaskCompleted) {
			completed[r.ID] = struct{}{}
		}
	}
	var (
		promoted []string
		events   []dal.OutboxEvent
	)
	for _, cand := range allRows {
		if cand.Status != string(SwarmTaskPending) {
			continue
		}
		if !allDepsCompleted(cand.DependsOnTaskIDsJSON, completed) {
			continue
		}
		nextRev := cand.Revision + 1
		if _, err := tx.SwarmTask.WithContext(ctx).
			Where(tx.SwarmTask.ID.Eq(cand.ID)).
			UpdateSimple(
				tx.SwarmTask.Status.Value(string(SwarmTaskReady)),
				tx.SwarmTask.Revision.Value(nextRev),
				tx.SwarmTask.UpdatedAt.Value(now),
			); err != nil {
			return nil, nil, err
		}
		promoted = append(promoted, cand.ID)
		events = append(events, dal.OutboxEvent{
			Entity:   "swarm_task",
			Action:   dal.ChangeActionUpdated,
			EntityID: cand.ID,
			Scope:    swarmTaskOutboxScope(cand),
			Revision: &nextRev,
			Patch:    swarmTaskUpdatedPatch{Status: string(SwarmTaskReady), PromotedByDAG: true},
		})
	}
	return promoted, events, nil
}

func allDepsCompleted(rawDepsJSON string, completed map[string]struct{}) bool {
	var deps []string
	_ = json.Unmarshal([]byte(rawDepsJSON), &deps)
	for _, dep := range deps {
		if _, ok := completed[dep]; !ok {
			return false
		}
	}
	return true
}

func swarmTaskOutboxScope(task *model.SwarmTask) map[string]string {
	scope := map[string]string{"swarm_id": task.SwarmID}
	if task.AssignedBotID != nil {
		scope["bot_id"] = *task.AssignedBotID
	}
	if task.AssignedSessionID != nil {
		scope["session_id"] = *task.AssignedSessionID
	}
	return scope
}

func validateSpawnPolicyJSON(raw json.RawMessage) (string, error) {
	_, encoded, err := ParseVerificationPolicy(raw)
	if err != nil {
		return "", err
	}
	return encoded, nil
}

func loadStoredVerificationPolicy(task *model.SwarmTask) *VerificationPolicy {
	if task == nil || task.VerificationPolicyJSON == nil || strings.TrimSpace(*task.VerificationPolicyJSON) == "" {
		return nil
	}
	policy, _, err := ParseVerificationPolicy(json.RawMessage(*task.VerificationPolicyJSON))
	if err != nil {
		return nil
	}
	return policy
}

func mergeResultAndSummary(result json.RawMessage, summary *string) (string, bool, error) {
	hasResult := len(bytes.TrimSpace(result)) > 0 && !bytes.Equal(bytes.TrimSpace(result), []byte("null"))
	if !hasResult && summary == nil {
		return "", false, nil
	}
	fields := make(map[string]json.RawMessage)
	if hasResult {
		norm, err := normalizeJSONObject(result, false)
		if err != nil {
			return "", false, err
		}
		if err := json.Unmarshal(norm, &fields); err != nil {
			return "", false, errno.ValidationError.WithMessage("result must be a JSON object.")
		}
	}
	if summary != nil {
		sb, err := marshalJSONNoEscape(*summary)
		if err != nil {
			return "", false, err
		}
		fields["summary"] = json.RawMessage(sb)
	}
	encoded, err := marshalJSONNoEscape(fields)
	if err != nil {
		return "", false, err
	}
	return string(encoded), true, nil
}

func parseOffsetCursor(cursor string) (int, error) {
	trimmed := strings.TrimSpace(cursor)
	if trimmed == "" {
		return 0, nil
	}
	offset, err := strconv.Atoi(trimmed)
	if err != nil || offset < 0 {
		return 0, errno.InvalidRequest.WithMessage(fmt.Sprintf("Invalid pagination cursor: %q.", cursor))
	}
	return offset, nil
}

func clampLimit(raw, defaultVal, maxVal int) int {
	if raw <= 0 {
		return defaultVal
	}
	if raw > maxVal {
		return maxVal
	}
	return raw
}

func cleanStringSlice(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func mapKeys(set map[string]struct{}) []string {
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	return keys
}

func slugifyTitle(title string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(title) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash && b.Len() > 0 {
			b.WriteByte('-')
			lastDash = true
		}
		if b.Len() >= 24 {
			break
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "task"
	}
	return out
}

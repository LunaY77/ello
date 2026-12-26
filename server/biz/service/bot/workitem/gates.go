package workitem

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// assertLegalTransition validates flat work-item status transitions:
//   - Terminal items ("done" / "cancelled") cannot transition without force or
//     explicit allowReopen -> "in_progress".
//   - Active "needs_you" items cannot be silently overwritten by "waiting"
//     without force so pending owner decisions are never buried.
func assertLegalTransition(row *model.WorkItem, target Status, force, allowReopen bool) error {
	if force {
		return nil
	}
	current := Status(row.Status)
	if isTerminalStatus(current) {
		if allowReopen && target == StatusInProgress {
			return nil
		}
		return errno.WorkItemIllegalTransition.WithMessage(
			fmt.Sprintf("Work item %q cannot transition from terminal status %q to %q.", row.ID, current, target),
		).WithDetails(map[string]string{
			"item_id":     row.ID,
			"from_status": string(current),
			"to_status":   string(target),
		})
	}
	if current == StatusNeedsYou && target == StatusWaiting {
		return errno.WorkItemIllegalTransition.WithMessage(
			fmt.Sprintf("Work item %q is in 'needs_you' and cannot be overwritten by 'waiting'; answer or cancel the pending ask first.", row.ID),
		).WithDetails(map[string]string{
			"item_id":     row.ID,
			"from_status": string(current),
			"to_status":   string(target),
		})
	}
	return nil
}

// ensurePendingInboxForNeedsYouInTx rejects orphan transitions into "needs_you"
// when the work item has neither an open ask comment nor a linked pending inbox
// decision card. Callers should use AskOnWorkItem / AskNeedsYou (or 'ello ask')
// to create the decision card atomically instead of setting status="needs_you" directly.
func ensurePendingInboxForNeedsYouInTx(ctx context.Context, tx *query.Query, itemID string) error {
	askRows, err := tx.WorkItemComment.WithContext(ctx).
		Where(tx.WorkItemComment.ItemID.Eq(itemID), tx.WorkItemComment.Kind.Eq(string(CommentKindAsk))).
		Find()
	if err != nil {
		return err
	}
	for _, cmt := range askRows {
		if ask := parseAskJSON(cmt.AskJSON, cmt.ID, cmt.CreatedAt); ask != nil && ask.State == AskStateOpen {
			return nil
		}
	}
	links, err := tx.WorkItemLink.WithContext(ctx).
		Where(tx.WorkItemLink.ItemID.Eq(itemID), tx.WorkItemLink.InboxItemID.IsNotNull()).
		Find()
	if err != nil {
		return err
	}
	inboxIDs := make([]string, 0, len(links))
	for _, l := range links {
		if l.InboxItemID != nil && strings.TrimSpace(*l.InboxItemID) != "" {
			inboxIDs = append(inboxIDs, *l.InboxItemID)
		}
	}
	if len(inboxIDs) > 0 {
		cnt, cErr := tx.InboxItem.WithContext(ctx).
			Where(tx.InboxItem.ID.In(inboxIDs...), tx.InboxItem.State.Eq(string(inbox.StatePending))).
			Count()
		if cErr != nil {
			return cErr
		}
		if cnt > 0 {
			return nil
		}
	}
	return errno.ValidationError.WithMessage(
		"Cannot transition work item to 'needs_you' without at least one open ask or linked pending decision card; use 'ello ask' or AskOnWorkItem instead.",
	).WithDetails(map[string]string{
		"item_id": itemID,
		"field":   "status",
		"status":  string(StatusNeedsYou),
	})
}

// enforceDoneClosingGatesInTx prevents prematurely closing a work item while
// either:
//  1. An open ask or pending linked inbox decision card awaits an answer; or
//  2. Any linked delegate task is unfinished (or all linked delegates were cancelled).
//
// Passing force=true with a non-empty force_reason overrides these gates and
// records a system audit entry in the work item timeline.
func enforceDoneClosingGatesInTx(
	ctx context.Context,
	tx *query.Query,
	row *model.WorkItem,
	effectiveSwarmTaskID *string,
	force bool,
	forceReason *string,
	now string,
) (string, error) {
	if force {
		if forceReason == nil || strings.TrimSpace(*forceReason) == "" {
			return "", errno.WorkItemGateFailed.WithMessage("force=true requires a non-empty force_reason.")
		}
		return appendSystemEventWithIDInTx(
			ctx,
			tx,
			row.ID,
			FormatStatusTransitionEvent(Status(row.Status), StatusDone, nil, nil, forceReason, true),
			now,
		)
	}

	var failed []string
	if err := checkPendingInboxLinksInTx(ctx, tx, row.ID, &failed); err != nil {
		return "", err
	}
	if err := checkLinkedDelegatesInTx(ctx, tx, row.ID, effectiveSwarmTaskID, &failed); err != nil {
		return "", err
	}
	if len(failed) > 0 {
		return "", errno.WorkItemGateFailed.WithMessage(
			fmt.Sprintf("Work item %q cannot be marked done: %s", row.ID, strings.Join(failed, "; ")),
		).WithDetails(map[string]string{
			"item_id":       row.ID,
			"failed_checks": strings.Join(failed, "; "),
		})
	}
	return "", nil
}

func checkPendingInboxLinksInTx(ctx context.Context, tx *query.Query, itemID string, failed *[]string) error {
	askRows, err := tx.WorkItemComment.WithContext(ctx).
		Where(tx.WorkItemComment.ItemID.Eq(itemID), tx.WorkItemComment.Kind.Eq(string(CommentKindAsk))).
		Find()
	if err != nil {
		return err
	}
	var openAskIDs []string
	for _, cmt := range askRows {
		if ask := parseAskJSON(cmt.AskJSON, cmt.ID, cmt.CreatedAt); ask != nil && ask.State == AskStateOpen {
			openAskIDs = append(openAskIDs, cmt.ID)
		}
	}
	if len(openAskIDs) > 0 {
		*failed = append(*failed, "open ask question(s): "+strings.Join(openAskIDs, ", "))
	}

	links, err := tx.WorkItemLink.WithContext(ctx).
		Where(tx.WorkItemLink.ItemID.Eq(itemID), tx.WorkItemLink.InboxItemID.IsNotNull()).
		Find()
	if err != nil || len(links) == 0 {
		return err
	}
	inboxIDs := make([]string, 0, len(links))
	for _, l := range links {
		if l.InboxItemID != nil {
			inboxIDs = append(inboxIDs, *l.InboxItemID)
		}
	}
	if len(inboxIDs) == 0 {
		return nil
	}
	pending, err := tx.InboxItem.WithContext(ctx).
		Select(tx.InboxItem.ID).
		Where(tx.InboxItem.ID.In(inboxIDs...), tx.InboxItem.State.Eq(string(inbox.StatePending))).
		Limit(5).
		Find()
	if err != nil {
		return err
	}
	if len(pending) > 0 {
		ids := make([]string, len(pending))
		for i, p := range pending {
			ids[i] = p.ID
		}
		*failed = append(*failed, "pending inbox item(s): "+strings.Join(ids, ", "))
	}
	return nil
}

func checkLinkedDelegatesInTx(
	ctx context.Context,
	tx *query.Query,
	itemID string,
	effectiveSwarmTaskID *string,
	failed *[]string,
) error {
	tasks, cancelledCount, err := collectLinkedSwarmTasksInTx(ctx, tx, itemID, effectiveSwarmTaskID, failed)
	if err != nil {
		return err
	}
	if len(tasks) == 0 {
		if cancelledCount > 0 {
			*failed = append(*failed, fmt.Sprintf("all %d linked delegation(s) are cancelled; work item cannot be marked 'done'", cancelledCount))
		}
		return nil
	}
	for _, task := range tasks {
		if task.Status != "completed" {
			*failed = append(*failed, fmt.Sprintf("linked delegation %q is %q, not 'completed'", task.ID, task.Status))
		}
	}
	return nil
}

func collectLinkedSwarmTasksInTx(
	ctx context.Context,
	tx *query.Query,
	itemID string,
	effectiveSwarmTaskID *string,
	failed *[]string,
) ([]*model.SwarmTask, int, error) {
	byID := make(map[string]*model.SwarmTask)
	cancelled := make(map[string]struct{})
	reverseRows, err := tx.SwarmTask.WithContext(ctx).Where(tx.SwarmTask.WorkItemID.Eq(itemID)).Find()
	if err != nil {
		return nil, 0, err
	}
	for _, t := range reverseRows {
		if t.Status == "cancelled" {
			cancelled[t.ID] = struct{}{}
		} else {
			byID[t.ID] = t
		}
	}
	if effectiveSwarmTaskID != nil {
		if _, exists := byID[*effectiveSwarmTaskID]; !exists {
			direct, dErr := tx.SwarmTask.WithContext(ctx).Where(tx.SwarmTask.ID.Eq(*effectiveSwarmTaskID)).First()
			if errors.Is(dErr, gorm.ErrRecordNotFound) {
				*failed = append(*failed, fmt.Sprintf("linked delegation %q is 'missing', not 'completed'", *effectiveSwarmTaskID))
			} else if dErr != nil {
				return nil, 0, dErr
			} else if direct.Status == "cancelled" {
				cancelled[direct.ID] = struct{}{}
			} else {
				byID[direct.ID] = direct
			}
		}
	}
	tasks := make([]*model.SwarmTask, 0, len(byID))
	for _, t := range byID {
		tasks = append(tasks, t)
	}
	return tasks, len(cancelled), nil
}

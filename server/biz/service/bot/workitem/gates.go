package workitem

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type verificationPolicyConfig struct {
	RequireIndependentReview bool `json:"require_independent_review"`
}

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
		if ask := parseAskJSON(cmt.AskJSON, cmt.ID); ask != nil && ask.State == AskStateOpen {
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

// enforceDoneClosingGatesInTx runs the 5 closing gates before transitioning a
// work item to "done":
//  1. No open child work items (status NOT IN ('done', 'cancelled')).
//  2. All upstream dependencies (item_dependencies) are in status 'done'.
//  3. No pending linked inbox items (work_item_links -> inbox_items.state='pending').
//  4. All linked swarm tasks (direct or reverse work_item_id) are 'completed' (not all cancelled).
//  5. Verification policy & latest verification_receipts checks pass (failing
//     closed on malformed verification_policy_json).
//
// Only force=true with a non-empty force_reason bypasses these gates (recording
// a system audit comment).
func enforceDoneClosingGatesInTx(
	ctx context.Context,
	tx *query.Query,
	logger *slog.Logger,
	row *model.WorkItem,
	effectiveSwarmTaskID *string,
	force bool,
	forceReason *string,
	now string,
) error {
	if force {
		if forceReason == nil || strings.TrimSpace(*forceReason) == "" {
			return errno.WorkItemGateFailed.WithMessage("force=true requires a non-empty force_reason.")
		}
		cid, err := constants.NewPrefixedID(constants.PrefixWorkItemComment)
		if err != nil {
			return err
		}
		return tx.WorkItemComment.WithContext(ctx).Create(&model.WorkItemComment{
			ID:              cid,
			ItemID:          row.ID,
			AuthorKind:      string(CommentAuthorSystem),
			Kind:            string(CommentKindStatusChange),
			Body:            "Force-closed work item (gate override): " + strings.TrimSpace(*forceReason),
			AttachmentsJSON: "[]",
			CreatedAt:       now,
		})
	}

	var failed []string
	if err := checkOpenChildrenAndDepsInTx(ctx, tx, row.ID, &failed); err != nil {
		return err
	}
	if err := checkPendingInboxLinksInTx(ctx, tx, row.ID, &failed); err != nil {
		return err
	}
	if err := checkLinkedSwarmTasksAndReceiptsInTx(ctx, tx, logger, row, effectiveSwarmTaskID, &failed); err != nil {
		return err
	}
	if len(failed) > 0 {
		return errno.WorkItemGateFailed.WithMessage(
			fmt.Sprintf("Work item %q cannot be marked done: %s", row.ID, strings.Join(failed, "; ")),
		).WithDetails(map[string]string{
			"item_id":       row.ID,
			"failed_checks": strings.Join(failed, "; "),
		})
	}
	return nil
}

func checkOpenChildrenAndDepsInTx(ctx context.Context, tx *query.Query, itemID string, failed *[]string) error {
	openChildren, err := tx.WorkItem.WithContext(ctx).
		Select(tx.WorkItem.ID).
		Where(tx.WorkItem.ParentItemID.Eq(itemID), tx.WorkItem.Status.NotIn("done", "cancelled")).
		Limit(5).
		Find()
	if err != nil {
		return err
	}
	if len(openChildren) > 0 {
		ids := make([]string, len(openChildren))
		for i, c := range openChildren {
			ids[i] = c.ID
		}
		*failed = append(*failed, "open child item(s): "+strings.Join(ids, ", "))
	}

	deps, err := tx.ItemDependency.WithContext(ctx).
		Where(tx.ItemDependency.ItemID.Eq(itemID)).
		Find()
	if err != nil || len(deps) == 0 {
		return err
	}
	depIDs := make([]string, len(deps))
	for i, d := range deps {
		depIDs[i] = d.DependsOnItemID
	}
	incomplete, err := tx.WorkItem.WithContext(ctx).
		Select(tx.WorkItem.ID).
		Where(tx.WorkItem.ID.In(depIDs...), tx.WorkItem.Status.NotIn("done", "cancelled")).
		Limit(5).
		Find()
	if err != nil {
		return err
	}
	if len(incomplete) > 0 {
		ids := make([]string, len(incomplete))
		for i, inc := range incomplete {
			ids[i] = inc.ID
		}
		*failed = append(*failed, "incomplete dependency item(s): "+strings.Join(ids, ", "))
	}
	return nil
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
		if ask := parseAskJSON(cmt.AskJSON, cmt.ID); ask != nil && ask.State == AskStateOpen {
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

// parseVerificationPolicy parses an optional JSON verification policy.
// Absent or blank strings return (zero, false, nil); malformed JSON returns a
// non-nil error so callers fail closed instead of silently bypassing
// independent review or verification receipt checks.
func parseVerificationPolicy(raw *string) (verificationPolicyConfig, bool, error) {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return verificationPolicyConfig{}, false, nil
	}
	var cfg verificationPolicyConfig
	if err := json.Unmarshal([]byte(*raw), &cfg); err != nil {
		return verificationPolicyConfig{}, false, fmt.Errorf("malformed verification_policy_json: %w", err)
	}
	return cfg, true, nil
}

func checkLinkedSwarmTasksAndReceiptsInTx(
	ctx context.Context,
	tx *query.Query,
	logger *slog.Logger,
	row *model.WorkItem,
	effectiveSwarmTaskID *string,
	failed *[]string,
) error {
	itemPolicy, hasItemPolicy, itemPolicyErr := parseVerificationPolicy(row.VerificationPolicyJSON)
	if itemPolicyErr != nil {
		if logger != nil {
			logger.WarnContext(ctx, "workitem: malformed verification_policy_json; failing closing gate closed",
				"item_id", row.ID, "error", itemPolicyErr)
		}
		*failed = append(*failed, fmt.Sprintf("work item %q has malformed verification_policy_json (%v)", row.ID, itemPolicyErr))
	}

	tasks, cancelledCount, err := collectLinkedSwarmTasksInTx(ctx, tx, row.ID, effectiveSwarmTaskID, failed)
	if err != nil {
		return err
	}
	if len(tasks) == 0 {
		if cancelledCount > 0 {
			*failed = append(*failed, fmt.Sprintf("all %d linked swarm task(s) are cancelled; work item cannot be marked 'done'", cancelledCount))
		} else if hasItemPolicy {
			*failed = append(*failed, "work item has verification_policy configured but no verified swarm task")
		}
		return nil
	}
	for _, task := range tasks {
		if task.Status != "completed" {
			*failed = append(*failed, fmt.Sprintf("linked swarm task %q is %q, not 'completed'", task.ID, task.Status))
			continue
		}
		activePolicy, hasPolicy, taskPolicyErr := parseVerificationPolicy(task.VerificationPolicyJSON)
		if taskPolicyErr != nil {
			if logger != nil {
				logger.WarnContext(ctx, "workitem: malformed swarm task verification_policy_json; failing closing gate closed",
					"item_id", row.ID, "swarm_task_id", task.ID, "error", taskPolicyErr)
			}
			*failed = append(*failed, fmt.Sprintf("linked swarm task %q has malformed verification_policy_json (%v)", task.ID, taskPolicyErr))
			continue
		}
		if !hasPolicy && hasItemPolicy {
			activePolicy = itemPolicy
			hasPolicy = true
		}
		receipt, rErr := tx.VerificationReceipt.WithContext(ctx).
			Where(tx.VerificationReceipt.TaskID.Eq(task.ID)).
			Order(tx.VerificationReceipt.VerifiedAt.Desc(), tx.VerificationReceipt.ID.Desc()).
			First()
		if rErr != nil && !errors.Is(rErr, gorm.ErrRecordNotFound) {
			return rErr
		}
		if errors.Is(rErr, gorm.ErrRecordNotFound) {
			receipt = nil
		}
		var policyPtr *verificationPolicyConfig
		if hasPolicy {
			policyPtr = &activePolicy
		}
		checkVerificationReceipt(task.ID, policyPtr, receipt, failed)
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
				*failed = append(*failed, fmt.Sprintf("linked swarm task %q is 'missing', not 'completed'", *effectiveSwarmTaskID))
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

func checkVerificationReceipt(
	taskID string,
	policy *verificationPolicyConfig,
	receipt *model.VerificationReceipt,
	failed *[]string,
) {
	if receipt == nil {
		if policy != nil {
			*failed = append(*failed, fmt.Sprintf("linked swarm task %q requires verification, but no verification receipt exists", taskID))
		}
		return
	}
	if receipt.ExitCode != 0 {
		*failed = append(*failed, fmt.Sprintf("latest verification receipt %q failed (exit_code=%d)", receipt.ID, receipt.ExitCode))
	}
	if policy != nil && policy.RequireIndependentReview {
		if receipt.ReviewVerdict == nil || *receipt.ReviewVerdict != "approved" {
			*failed = append(*failed, fmt.Sprintf("latest verification receipt %q requires independent review approval", receipt.ID))
		}
		return
	}
	if receipt.ReviewVerdict != nil && *receipt.ReviewVerdict == "changes_requested" {
		*failed = append(*failed, fmt.Sprintf("latest verification receipt %q has changes_requested verdict", receipt.ID))
	}
}

// ---- Tree Depth & Bounded BFS Dependency Cycle Detection ----

func resolveParentDepthInTx(ctx context.Context, tx *query.Query, parentItemID *string) (int64, error) {
	if parentItemID == nil {
		return 1, nil
	}
	parent, err := tx.WorkItem.WithContext(ctx).Where(tx.WorkItem.ID.Eq(*parentItemID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Parent work item %q was not found.", *parentItemID))
		}
		return 0, err
	}
	chainDepth := int64(1)
	cursor := parent
	visited := map[string]struct{}{parent.ID: {}}
	for cursor.ParentItemID != nil {
		if _, seen := visited[*cursor.ParentItemID]; seen {
			return 0, errno.ItemHierarchyCycle.WithMessage(
				fmt.Sprintf("Hierarchy cycle detected around work item %q.", *parentItemID),
			)
		}
		ancestor, aErr := tx.WorkItem.WithContext(ctx).Where(tx.WorkItem.ID.Eq(*cursor.ParentItemID)).First()
		if errors.Is(aErr, gorm.ErrRecordNotFound) {
			break
		}
		if aErr != nil {
			return 0, aErr
		}
		visited[ancestor.ID] = struct{}{}
		chainDepth++
		cursor = ancestor
		if chainDepth >= MaxItemTreeDepth {
			return 0, errno.ItemTreeDepthExceeded.WithMessage(
				fmt.Sprintf("Work item hierarchy depth exceeds maximum (%d).", MaxItemTreeDepth),
			)
		}
	}
	newDepth := chainDepth + 1
	if newDepth > MaxItemTreeDepth {
		return 0, errno.ItemTreeDepthExceeded.WithMessage(
			fmt.Sprintf("Work item hierarchy depth %d exceeds maximum (%d).", newDepth, MaxItemTreeDepth),
		)
	}
	return newDepth, nil
}

type workItemDescendant struct {
	row *model.WorkItem
	rel int64
}

func collectWorkItemSubtreeInTx(ctx context.Context, tx *query.Query, rootID string) (descendants []workItemDescendant, seen map[string]struct{}, maxRel int64, err error) {
	type qNode struct {
		id  string
		rel int64
	}
	queue := []qNode{{id: rootID, rel: 0}}
	seen = map[string]struct{}{rootID: {}}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		children, qErr := tx.WorkItem.WithContext(ctx).Where(tx.WorkItem.ParentItemID.Eq(cur.id)).Find()
		if qErr != nil {
			return nil, nil, 0, qErr
		}
		for _, child := range children {
			if _, ok := seen[child.ID]; ok {
				continue
			}
			seen[child.ID] = struct{}{}
			rel := cur.rel + 1
			if rel > maxRel {
				maxRel = rel
			}
			descendants = append(descendants, workItemDescendant{row: child, rel: rel})
			queue = append(queue, qNode{id: child.ID, rel: rel})
		}
	}
	return descendants, seen, maxRel, nil
}

func reparentWorkItemInTx(ctx context.Context, tx *query.Query, row *model.WorkItem, newParentID *string, now string) error {
	if newParentID != nil && *newParentID == row.ID {
		return errno.ItemHierarchyCycle.WithMessage(fmt.Sprintf("Work item %q cannot be its own parent.", row.ID))
	}
	descendants, seen, maxRel, err := collectWorkItemSubtreeInTx(ctx, tx, row.ID)
	if err != nil {
		return err
	}
	if newParentID != nil {
		if _, inSubtree := seen[*newParentID]; inSubtree {
			return errno.ItemHierarchyCycle.WithMessage(
				fmt.Sprintf("Cannot reparent work item %q under descendant %q.", row.ID, *newParentID),
			)
		}
	}
	newDepth, err := resolveParentDepthInTx(ctx, tx, newParentID)
	if err != nil {
		return err
	}
	if newDepth+maxRel > MaxItemTreeDepth {
		return errno.ItemTreeDepthExceeded.WithMessage(
			fmt.Sprintf("Reparenting work item %q would reach depth %d (max %d).", row.ID, newDepth+maxRel, MaxItemTreeDepth),
		)
	}
	row.ParentItemID = newParentID
	row.Depth = newDepth
	for _, d := range descendants {
		if _, err := tx.WorkItem.WithContext(ctx).
			Where(tx.WorkItem.ID.Eq(d.row.ID)).
			UpdateSimple(
				tx.WorkItem.Depth.Value(newDepth+d.rel),
				tx.WorkItem.UpdatedAt.Value(now),
			); err != nil {
			return err
		}
	}
	return nil
}

func insertDependencyInTx(ctx context.Context, tx *query.Query, itemID, dependsOnID, now string) (*model.ItemDependency, error) {
	if itemID == dependsOnID {
		return nil, errno.ItemDependencyCycle.WithMessage("A work item cannot depend on itself.")
	}
	if _, err := tx.WorkItem.WithContext(ctx).Where(tx.WorkItem.ID.Eq(dependsOnID)).First(); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Dependency work item %q was not found.", dependsOnID))
		}
		return nil, err
	}
	existing, err := tx.ItemDependency.WithContext(ctx).
		Where(tx.ItemDependency.ItemID.Eq(itemID), tx.ItemDependency.DependsOnItemID.Eq(dependsOnID)).
		First()
	if err == nil {
		return existing, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	cnt, err := tx.ItemDependency.WithContext(ctx).Where(tx.ItemDependency.ItemID.Eq(itemID)).Count()
	if err != nil {
		return nil, err
	}
	if cnt >= MaxItemDependenciesPerNode {
		return nil, errno.InvalidRequest.WithMessage(
			fmt.Sprintf("Work item %q already has the maximum of %d dependencies.", itemID, MaxItemDependenciesPerNode),
		)
	}
	if err := assertNoDependencyCycleInTx(ctx, tx, itemID, dependsOnID); err != nil {
		return nil, err
	}
	edge := &model.ItemDependency{
		ItemID:          itemID,
		DependsOnItemID: dependsOnID,
		CreatedAt:       now,
	}
	if err := tx.ItemDependency.WithContext(ctx).Create(edge); err != nil {
		return nil, err
	}
	return edge, nil
}

func assertNoDependencyCycleInTx(ctx context.Context, tx *query.Query, itemID, dependsOnID string) error {
	queue := []string{dependsOnID}
	visited := map[string]struct{}{dependsOnID: {}}
	visitedCount := 0

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		visitedCount++
		if visitedCount > MaxDAGTraversalNodes {
			return errno.InvalidRequest.WithMessage(
				fmt.Sprintf("Dependency graph traversal exceeded safety bound (%d nodes).", MaxDAGTraversalNodes),
			)
		}
		neighbors, err := tx.ItemDependency.WithContext(ctx).
			Select(tx.ItemDependency.DependsOnItemID).
			Where(tx.ItemDependency.ItemID.Eq(cur)).
			Find()
		if err != nil {
			return err
		}
		for _, n := range neighbors {
			if n.DependsOnItemID == itemID {
				return errno.ItemDependencyCycle.WithMessage(
					fmt.Sprintf("Adding dependency %s -> %s introduces a cycle.", itemID, dependsOnID),
				)
			}
			if _, seen := visited[n.DependsOnItemID]; !seen {
				visited[n.DependsOnItemID] = struct{}{}
				queue = append(queue, n.DependsOnItemID)
			}
		}
	}
	return nil
}

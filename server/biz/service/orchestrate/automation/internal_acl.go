package automation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// maxWorkItemAncestorDepth bounds ancestor walks when checking Bot visibility
// on a work item hierarchy (work items are capped at depth 3).
const maxWorkItemAncestorDepth = 4

// validateInternalResourceACLs enforces Bot-level authorization for every
// associated resource referenced by an Internal Agent Bridge automation creation
// (project, worktree, work item, and outbound connector/peer).
func (e *Engine) validateInternalResourceACLs(
	ctx context.Context,
	scope ports.CallerScope,
	projectID, worktreeID, workItemID, connectorID, peerID *string,
) error {
	return e.validateInternalResourceACLsOnQuery(ctx, e.db.ReaderQuery, scope, projectID, worktreeID, workItemID, connectorID, peerID)
}

// validateInternalResourceACLsOnQuery runs all associated resource ACL checks
// against q (either ReaderQuery for pre-checks or an active WriteTx query to
// eliminate read/write TOCTOU races).
func (e *Engine) validateInternalResourceACLsOnQuery(
	ctx context.Context,
	q *query.Query,
	scope ports.CallerScope,
	projectID, worktreeID, workItemID, connectorID, peerID *string,
) error {
	if projectID != nil {
		if err := e.assertInternalProjectAccessOnQuery(ctx, q, scope, *projectID); err != nil {
			return err
		}
	}
	if worktreeID != nil {
		if err := e.assertInternalWorktreeAccessOnQuery(ctx, q, scope, projectID, *worktreeID); err != nil {
			return err
		}
	}
	if workItemID != nil {
		if err := e.assertInternalWorkItemAccessOnQuery(ctx, q, scope, *workItemID); err != nil {
			return err
		}
	}
	if connectorID != nil {
		if err := e.assertInternalConnectorAccessOnQuery(ctx, q, scope, *connectorID, peerID); err != nil {
			return err
		}
	}
	return nil
}

// assertInternalProjectAccessOnQuery enforces project visibility aligned with
// workspacert.InternalWorktreeService.ListVisibleProjects:
//  1. Missing project -> 404 RESOURCE_NOT_FOUND; archived project -> 403 FORBIDDEN.
//  2. Project-bound run token scope (scope.ProjectID != "") -> must match exactly.
//  3. Explicit grant on target project (default_bot_id == callerBotID or a
//     bot_projects row) -> allow.
//  4. If the Bot holds any explicit project bindings (any bot_projects row or
//     default_bot_id on any unarchived project) -> enforce strict whitelist (403).
//  5. Otherwise (zero explicit bindings, default open Bot) -> allow unarchived.
func (e *Engine) assertInternalProjectAccessOnQuery(
	ctx context.Context,
	q *query.Query,
	scope ports.CallerScope,
	projectID string,
) error {
	callerBotID, err := requireCallerBotID(scope)
	if err != nil {
		return err
	}
	p := q.Project
	proj, err := p.WithContext(ctx).Where(p.ID.Eq(projectID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errno.ResourceNotFound.WithMessage(fmt.Sprintf("Project %q was not found.", projectID))
		}
		return err
	}
	if proj.ArchivedAt != nil {
		return errno.Forbidden.WithMessage(
			fmt.Sprintf("Project %q is archived and cannot be bound by bot %q.", projectID, callerBotID),
		).WithDetails(map[string]string{
			"caller_bot_id": callerBotID,
			"project_id":    projectID,
		})
	}
	if boundProj := cleanOptionalTrimmed(scope.ProjectID); boundProj != "" {
		if projectID != boundProj {
			return errno.Forbidden.WithMessage(
				fmt.Sprintf("Run scope is bound to project %q and cannot bind automations to project %q.", boundProj, projectID),
			).WithDetails(map[string]string{
				"caller_bot_id":        callerBotID,
				"bound_project_id":     boundProj,
				"requested_project_id": projectID,
			})
		}
		return nil
	}
	if proj.DefaultBotID != nil && strings.TrimSpace(*proj.DefaultBotID) == callerBotID {
		return nil
	}
	bp := q.BotProject
	directCnt, err := bp.WithContext(ctx).
		Where(bp.BotID.Eq(callerBotID), bp.ProjectID.Eq(projectID)).
		Count()
	if err != nil {
		return fmt.Errorf("check bot project authorization: %w", err)
	}
	if directCnt > 0 {
		return nil
	}
	totalGrants, err := bp.WithContext(ctx).Where(bp.BotID.Eq(callerBotID)).Count()
	if err != nil {
		return fmt.Errorf("count bot project bindings: %w", err)
	}
	defaultProjCnt, err := p.WithContext(ctx).
		Where(p.DefaultBotID.Eq(callerBotID), p.ArchivedAt.IsNull()).
		Count()
	if err != nil {
		return fmt.Errorf("count bot default projects: %w", err)
	}
	if totalGrants > 0 || defaultProjCnt > 0 {
		return errno.Forbidden.WithMessage(
			fmt.Sprintf("Bot %q is not authorized to bind automations to project %q.", callerBotID, projectID),
		).WithDetails(map[string]string{
			"caller_bot_id": callerBotID,
			"project_id":    projectID,
		})
	}
	return nil
}

// assertInternalWorktreeAccessOnQuery verifies that worktreeID exists, its
// owning project passes Bot project ACL checks, and it matches any explicitly
// supplied projectID.
func (e *Engine) assertInternalWorktreeAccessOnQuery(
	ctx context.Context,
	q *query.Query,
	scope ports.CallerScope,
	projectID *string,
	worktreeID string,
) error {
	wt, err := q.Worktree.WithContext(ctx).Where(q.Worktree.ID.Eq(worktreeID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errno.ResourceNotFound.WithMessage(fmt.Sprintf("Worktree %q was not found.", worktreeID))
		}
		return err
	}
	if err := e.assertInternalProjectAccessOnQuery(ctx, q, scope, wt.ProjectID); err != nil {
		return err
	}
	if projectID != nil && wt.ProjectID != *projectID {
		return errno.WorkflowValidationError.WithMessage(
			fmt.Sprintf("Worktree %q does not belong to project %q.", worktreeID, *projectID),
		)
	}
	return nil
}

// assertInternalWorkItemAccessOnQuery verifies that workItemID exists and is
// visible to scope.BotID (owner/origin, ancestor/descendant ownership, explicit
// work_item_shares grant, or same-Swarm task association).
func (e *Engine) assertInternalWorkItemAccessOnQuery(
	ctx context.Context,
	q *query.Query,
	scope ports.CallerScope,
	workItemID string,
) error {
	callerBotID, err := requireCallerBotID(scope)
	if err != nil {
		return err
	}
	item, err := q.WorkItem.WithContext(ctx).Where(q.WorkItem.ID.Eq(workItemID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errno.ResourceNotFound.WithMessage(fmt.Sprintf("Work item %q was not found.", workItemID))
		}
		return err
	}
	visible, err := e.isWorkItemVisibleToCallerOnQuery(ctx, q, item, scope, callerBotID)
	if err != nil {
		return err
	}
	if !visible {
		return errno.Forbidden.WithMessage(
			fmt.Sprintf("Bot %q is not authorized to bind automations to work item %q.", callerBotID, item.ID),
		).WithDetails(map[string]string{
			"caller_bot_id": callerBotID,
			"work_item_id":  item.ID,
		})
	}
	return nil
}

func (e *Engine) isWorkItemVisibleToCallerOnQuery(
	ctx context.Context,
	q *query.Query,
	item *model.WorkItem,
	scope ports.CallerScope,
	callerBotID string,
) (bool, error) {
	if isWorkItemBotOwnerOrOrigin(item, callerBotID) {
		return true, nil
	}
	if ok, err := e.hasWorkItemAncestorOwnedByBotOnQuery(ctx, q, item, callerBotID); err != nil || ok {
		return ok, err
	}
	if ok, err := e.hasWorkItemDescendantOwnedByBotOnQuery(ctx, q, item.ID, callerBotID); err != nil || ok {
		return ok, err
	}
	shareCnt, err := q.WorkItemShare.WithContext(ctx).
		Where(q.WorkItemShare.ItemID.Eq(item.ID), q.WorkItemShare.BotID.Eq(callerBotID)).
		Count()
	if err != nil {
		return false, fmt.Errorf("check work item share: %w", err)
	}
	if shareCnt > 0 {
		return true, nil
	}
	callerSwarm, err := e.resolveCallerSwarmIDOnQuery(ctx, q, scope)
	if err != nil {
		return false, err
	}
	if item.SwarmTaskID != nil {
		task, tErr := q.SwarmTask.WithContext(ctx).Where(q.SwarmTask.ID.Eq(*item.SwarmTaskID)).First()
		if tErr == nil && task != nil {
			if (task.AssignedBotID != nil && *task.AssignedBotID == callerBotID) ||
				(task.OriginBotID != nil && *task.OriginBotID == callerBotID) ||
				(scope.SessionID != "" && task.CoordinatorSessionID == scope.SessionID) ||
				(callerSwarm != "" && task.SwarmID == callerSwarm) {
				return true, nil
			}
		} else if tErr != nil && !errors.Is(tErr, gorm.ErrRecordNotFound) {
			return false, tErr
		}
	}
	stQuery := q.UnderlyingDB().WithContext(ctx).Model(&model.SwarmTask{}).Where("work_item_id = ?", item.ID)
	if callerSwarm != "" {
		stQuery = stQuery.Where("(assigned_bot_id = ? OR origin_bot_id = ? OR swarm_id = ?)", callerBotID, callerBotID, callerSwarm)
	} else {
		stQuery = stQuery.Where("(assigned_bot_id = ? OR origin_bot_id = ?)", callerBotID, callerBotID)
	}
	var reverseCnt int64
	if err := stQuery.Count(&reverseCnt).Error; err != nil {
		return false, err
	}
	return reverseCnt > 0, nil
}

func isWorkItemBotOwnerOrOrigin(item *model.WorkItem, botID string) bool {
	return item.OwnerBotID == botID || (item.OriginBotID != nil && *item.OriginBotID == botID)
}

func (e *Engine) hasWorkItemAncestorOwnedByBotOnQuery(ctx context.Context, q *query.Query, item *model.WorkItem, botID string) (bool, error) {
	if item == nil || item.ParentItemID == nil {
		return false, nil
	}
	visited := map[string]struct{}{item.ID: {}}
	cur := item.ParentItemID
	for range maxWorkItemAncestorDepth {
		if cur == nil {
			break
		}
		pid := strings.TrimSpace(*cur)
		if pid == "" {
			break
		}
		if _, seen := visited[pid]; seen {
			break
		}
		visited[pid] = struct{}{}
		parent, err := q.WorkItem.WithContext(ctx).Where(q.WorkItem.ID.Eq(pid)).First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return false, nil
			}
			return false, err
		}
		if isWorkItemBotOwnerOrOrigin(parent, botID) {
			return true, nil
		}
		cur = parent.ParentItemID
	}
	return false, nil
}

func (e *Engine) hasWorkItemDescendantOwnedByBotOnQuery(ctx context.Context, q *query.Query, rootID, botID string) (bool, error) {
	wi := q.WorkItem
	children, err := wi.WithContext(ctx).
		Select(wi.ID, wi.OwnerBotID).
		Where(wi.ParentItemID.Eq(rootID)).
		Find()
	if err != nil || len(children) == 0 {
		return false, err
	}
	childIDs := make([]string, 0, len(children))
	for _, c := range children {
		if c.OwnerBotID == botID {
			return true, nil
		}
		childIDs = append(childIDs, c.ID)
	}
	grandCnt, err := wi.WithContext(ctx).
		Where(wi.ParentItemID.In(childIDs...), wi.OwnerBotID.Eq(botID)).
		Count()
	if err != nil {
		return false, err
	}
	return grandCnt > 0, nil
}

func (e *Engine) resolveCallerSwarmIDOnQuery(ctx context.Context, q *query.Query, scope ports.CallerScope) (string, error) {
	if sw := cleanOptionalTrimmed(scope.SwarmID); sw != "" {
		return sw, nil
	}
	if strings.TrimSpace(scope.SessionID) == "" {
		return "", nil
	}
	st := q.SwarmTask
	if task, err := st.WithContext(ctx).Where(st.CoordinatorSessionID.Eq(scope.SessionID)).First(); err == nil && task != nil {
		return task.SwarmID, nil
	} else if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return "", err
	}
	if task, err := st.WithContext(ctx).Where(st.AssignedSessionID.Eq(scope.SessionID)).First(); err == nil && task != nil {
		return task.SwarmID, nil
	} else if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return "", err
	}
	return "", nil
}

// assertInternalConnectorAccessOnQuery enforces that connectorID exists, is
// enabled, authorizes scope.BotID under its Bot ACL / allowlist policy, and
// (when a target peer is specified and the connector maintains a peer
// whitelist) that the target peer is whitelisted.
func (e *Engine) assertInternalConnectorAccessOnQuery(
	ctx context.Context,
	q *query.Query,
	scope ports.CallerScope,
	connectorID string,
	peerID *string,
) error {
	callerBotID, err := requireCallerBotID(scope)
	if err != nil {
		return err
	}
	conn, err := q.Connector.WithContext(ctx).Where(q.Connector.ID.Eq(connectorID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errno.ResourceNotFound.WithMessage(fmt.Sprintf("Connector %q was not found.", connectorID))
		}
		return err
	}
	if conn.Enabled == 0 {
		return errno.Forbidden.WithMessage(
			fmt.Sprintf("Connector %q is disabled and cannot be bound by bot %q.", connectorID, callerBotID),
		).WithDetails(map[string]string{
			"caller_bot_id": callerBotID,
			"connector_id":  connectorID,
		})
	}
	allowed, err := e.isBotAuthorizedOnConnectorOnQuery(ctx, q, conn, callerBotID)
	if err != nil {
		return err
	}
	if !allowed {
		return errno.Forbidden.WithMessage(
			fmt.Sprintf("Bot %q is not authorized to bind automations to connector %q.", callerBotID, connectorID),
		).WithDetails(map[string]string{
			"caller_bot_id": callerBotID,
			"connector_id":  connectorID,
		})
	}
	if cleanPeer := cleanOptionalTrimmed(peerID); cleanPeer != "" {
		wl := q.ConnectorWhitelist
		totalWL, wErr := wl.WithContext(ctx).Where(wl.ConnectorID.Eq(connectorID)).Count()
		if wErr != nil {
			return fmt.Errorf("check connector whitelist count: %w", wErr)
		}
		if totalWL > 0 {
			matched, mErr := wl.WithContext(ctx).
				Where(wl.ConnectorID.Eq(connectorID), wl.PeerID.Eq(cleanPeer)).
				Count()
			if mErr != nil {
				return fmt.Errorf("check connector whitelist peer: %w", mErr)
			}
			if matched == 0 {
				return errno.Forbidden.WithMessage(
					fmt.Sprintf("Target peer %q is not whitelisted on connector %q.", cleanPeer, connectorID),
				).WithDetails(map[string]string{
					"caller_bot_id":  callerBotID,
					"connector_id":   connectorID,
					"target_peer_id": cleanPeer,
				})
			}
		}
	}
	return nil
}

func (e *Engine) isBotAuthorizedOnConnectorOnQuery(ctx context.Context, q *query.Query, conn *model.Connector, botID string) (bool, error) {
	if strings.EqualFold(strings.TrimSpace(conn.Kind), "github") {
		if parseConnectorPolicyMode(conn.ConfigJSON) != "allowlist" {
			return true, nil
		}
	}
	if conn.DefaultBotID != nil && strings.TrimSpace(*conn.DefaultBotID) == botID {
		return true, nil
	}
	acl := q.ConnectorBotACL
	cnt, err := acl.WithContext(ctx).
		Where(acl.ConnectorID.Eq(conn.ID), acl.BotID.Eq(botID)).
		Count()
	if err != nil {
		return false, fmt.Errorf("check connector bot acl: %w", err)
	}
	return cnt > 0, nil
}

func parseConnectorPolicyMode(configJSON string) string {
	trimmed := strings.TrimSpace(configJSON)
	if trimmed == "" || trimmed[0] != '{' {
		return "all"
	}
	var cfg struct {
		Mode          string `json:"mode"`
		BotAccessMode string `json:"bot_access_mode"`
	}
	if err := json.Unmarshal([]byte(trimmed), &cfg); err != nil {
		return "all"
	}
	if strings.EqualFold(strings.TrimSpace(cfg.Mode), "allowlist") ||
		strings.EqualFold(strings.TrimSpace(cfg.BotAccessMode), "allowlist") {
		return "allowlist"
	}
	return "all"
}

package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// maxWorkItemAncestorDepth bounds ancestor walks when checking Bot visibility
// on a work item hierarchy (work items are capped at depth 3).
const maxWorkItemAncestorDepth = 4

// validateInternalResourceACLs enforces Bot-level authorization for every
// associated resource referenced by an Internal Agent Bridge workflow mutation
// (project, worktree, work item, and outbound connector/peer) so a Bot cannot
// escalate past its project whitelist, work-item visibility, or connector ACL.
func (e *Engine) validateInternalResourceACLs(
	ctx context.Context,
	scope ports.CallerScope,
	projectID, worktreeID, workItemID, connectorID, peerID *string,
) error {
	if projectID != nil {
		if err := e.assertInternalProjectAccess(ctx, scope, *projectID); err != nil {
			return err
		}
	}
	if worktreeID != nil {
		if err := e.assertInternalWorktreeAccess(ctx, scope, projectID, *worktreeID); err != nil {
			return err
		}
	}
	if workItemID != nil {
		if err := e.assertInternalWorkItemAccess(ctx, scope, *workItemID); err != nil {
			return err
		}
	}
	if connectorID != nil {
		if err := e.assertInternalConnectorAccess(ctx, scope, *connectorID, peerID); err != nil {
			return err
		}
	}
	return nil
}

// assertInternalProjectAccess verifies that projectID exists, is unarchived,
// respects any project-bound run token scope, and is authorized for scope.BotID
// via either the active run's bound project, projects.default_bot_id, or an
// explicit bot_projects whitelist grant.
func (e *Engine) assertInternalProjectAccess(
	ctx context.Context,
	scope ports.CallerScope,
	projectID string,
) error {
	callerBotID, err := requireCallerBotID(scope)
	if err != nil {
		return err
	}
	proj, err := e.db.ReaderQuery.Project.WithContext(ctx).
		Where(e.db.ReaderQuery.Project.ID.Eq(projectID)).
		First()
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
				fmt.Sprintf("Run scope is bound to project %q and cannot bind workflows to project %q.", boundProj, projectID),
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
	bp := e.db.ReaderQuery.BotProject
	cnt, err := bp.WithContext(ctx).
		Where(bp.BotID.Eq(callerBotID), bp.ProjectID.Eq(projectID)).
		Count()
	if err != nil {
		return fmt.Errorf("check bot project authorization: %w", err)
	}
	if cnt == 0 {
		return errno.Forbidden.WithMessage(
			fmt.Sprintf("Bot %q is not authorized to bind workflows to project %q.", callerBotID, projectID),
		).WithDetails(map[string]string{
			"caller_bot_id": callerBotID,
			"project_id":    projectID,
		})
	}
	return nil
}

// assertInternalWorktreeAccess verifies that worktreeID exists, its owning
// project passes Bot project ACL checks, and it matches any explicitly supplied
// projectID.
func (e *Engine) assertInternalWorktreeAccess(
	ctx context.Context,
	scope ports.CallerScope,
	projectID *string,
	worktreeID string,
) error {
	wt, err := e.db.ReaderQuery.Worktree.WithContext(ctx).
		Where(e.db.ReaderQuery.Worktree.ID.Eq(worktreeID)).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errno.ResourceNotFound.WithMessage(fmt.Sprintf("Worktree %q was not found.", worktreeID))
		}
		return err
	}
	if err := e.assertInternalProjectAccess(ctx, scope, wt.ProjectID); err != nil {
		return err
	}
	if projectID != nil && wt.ProjectID != *projectID {
		return errno.WorkflowValidationError.WithMessage(
			fmt.Sprintf("Worktree %q does not belong to project %q.", worktreeID, *projectID),
		)
	}
	return nil
}

// assertInternalWorkItemAccess verifies that workItemID exists and is visible
// to scope.BotID (owner/origin, ancestor/descendant ownership, explicit
// work_item_shares grant, or same-Swarm task association).
func (e *Engine) assertInternalWorkItemAccess(
	ctx context.Context,
	scope ports.CallerScope,
	workItemID string,
) error {
	callerBotID, err := requireCallerBotID(scope)
	if err != nil {
		return err
	}
	item, err := e.db.ReaderQuery.WorkItem.WithContext(ctx).
		Where(e.db.ReaderQuery.WorkItem.ID.Eq(workItemID)).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errno.ResourceNotFound.WithMessage(fmt.Sprintf("Work item %q was not found.", workItemID))
		}
		return err
	}
	visible, err := e.isWorkItemVisibleToCaller(ctx, item, scope, callerBotID)
	if err != nil {
		return err
	}
	if !visible {
		return errno.Forbidden.WithMessage(
			fmt.Sprintf("Bot %q is not authorized to bind workflows to work item %q.", callerBotID, item.ID),
		).WithDetails(map[string]string{
			"caller_bot_id": callerBotID,
			"work_item_id":  item.ID,
		})
	}
	return nil
}

func (e *Engine) isWorkItemVisibleToCaller(
	ctx context.Context,
	item *model.WorkItem,
	scope ports.CallerScope,
	callerBotID string,
) (bool, error) {
	if isWorkItemBotOwnerOrOrigin(item, callerBotID) {
		return true, nil
	}
	if ok, err := e.hasWorkItemAncestorOwnedByBot(ctx, item, callerBotID); err != nil || ok {
		return ok, err
	}
	if ok, err := e.hasWorkItemDescendantOwnedByBot(ctx, item.ID, callerBotID); err != nil || ok {
		return ok, err
	}
	shareCnt, err := e.db.ReaderQuery.WorkItemShare.WithContext(ctx).
		Where(
			e.db.ReaderQuery.WorkItemShare.ItemID.Eq(item.ID),
			e.db.ReaderQuery.WorkItemShare.BotID.Eq(callerBotID),
		).
		Count()
	if err != nil {
		return false, fmt.Errorf("check work item share: %w", err)
	}
	if shareCnt > 0 {
		return true, nil
	}
	callerSwarm, err := e.resolveCallerSwarmID(ctx, scope)
	if err != nil {
		return false, err
	}
	if item.SwarmTaskID != nil {
		task, tErr := e.db.ReaderQuery.SwarmTask.WithContext(ctx).
			Where(e.db.ReaderQuery.SwarmTask.ID.Eq(*item.SwarmTaskID)).
			First()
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
	q := e.db.ReaderDB.WithContext(ctx).Model(&model.SwarmTask{}).Where("work_item_id = ?", item.ID)
	if callerSwarm != "" {
		q = q.Where("(assigned_bot_id = ? OR origin_bot_id = ? OR swarm_id = ?)", callerBotID, callerBotID, callerSwarm)
	} else {
		q = q.Where("(assigned_bot_id = ? OR origin_bot_id = ?)", callerBotID, callerBotID)
	}
	var reverseCnt int64
	if err := q.Count(&reverseCnt).Error; err != nil {
		return false, err
	}
	return reverseCnt > 0, nil
}

func isWorkItemBotOwnerOrOrigin(item *model.WorkItem, botID string) bool {
	return item.OwnerBotID == botID || (item.OriginBotID != nil && *item.OriginBotID == botID)
}

func (e *Engine) hasWorkItemAncestorOwnedByBot(ctx context.Context, item *model.WorkItem, botID string) (bool, error) {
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
		parent, err := e.db.ReaderQuery.WorkItem.WithContext(ctx).
			Where(e.db.ReaderQuery.WorkItem.ID.Eq(pid)).
			First()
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

func (e *Engine) hasWorkItemDescendantOwnedByBot(ctx context.Context, rootID, botID string) (bool, error) {
	wi := e.db.ReaderQuery.WorkItem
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

func (e *Engine) resolveCallerSwarmID(ctx context.Context, scope ports.CallerScope) (string, error) {
	if sw := cleanOptionalTrimmed(scope.SwarmID); sw != "" {
		return sw, nil
	}
	if strings.TrimSpace(scope.SessionID) == "" {
		return "", nil
	}
	st := e.db.ReaderQuery.SwarmTask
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

// assertInternalConnectorAccess enforces that connectorID exists, is enabled,
// authorizes scope.BotID under its Bot ACL / allowlist policy, and (when a
// target peer is specified and the connector maintains a peer whitelist) that
// the target peer is whitelisted.
func (e *Engine) assertInternalConnectorAccess(
	ctx context.Context,
	scope ports.CallerScope,
	connectorID string,
	peerID *string,
) error {
	callerBotID, err := requireCallerBotID(scope)
	if err != nil {
		return err
	}
	conn, err := e.db.ReaderQuery.Connector.WithContext(ctx).
		Where(e.db.ReaderQuery.Connector.ID.Eq(connectorID)).
		First()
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
	allowed, err := e.isBotAuthorizedOnConnector(ctx, conn, callerBotID)
	if err != nil {
		return err
	}
	if !allowed {
		return errno.Forbidden.WithMessage(
			fmt.Sprintf("Bot %q is not authorized to bind workflows to connector %q.", callerBotID, connectorID),
		).WithDetails(map[string]string{
			"caller_bot_id": callerBotID,
			"connector_id":  connectorID,
		})
	}
	if cleanPeer := cleanOptionalTrimmed(peerID); cleanPeer != "" {
		wl := e.db.ReaderQuery.ConnectorWhitelist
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

func (e *Engine) isBotAuthorizedOnConnector(ctx context.Context, conn *model.Connector, botID string) (bool, error) {
	if strings.EqualFold(strings.TrimSpace(conn.Kind), "github") {
		if parseConnectorPolicyMode(conn.ConfigJSON) != "allowlist" {
			return true, nil
		}
	}
	if conn.DefaultBotID != nil && strings.TrimSpace(*conn.DefaultBotID) == botID {
		return true, nil
	}
	acl := e.db.ReaderQuery.ConnectorBotACL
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

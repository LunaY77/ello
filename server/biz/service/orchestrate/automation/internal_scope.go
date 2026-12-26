package automation

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// InternalGetAutomationConstraints returns harness safety constraints for an
// authenticated Bot run.
//
// Scope invariants:
//   - Explicitly passing bot_id != scope.BotID is rejected with 403 FORBIDDEN.
//   - When both bot_id and harness_id are omitted, all canonical harnesses are
//     returned and bot_id/resolved_harness_id are populated from scope.BotID.
//   - When harness_id is explicitly provided without bot_id, only that harness
//     is returned without conflicting against scope.BotID's default harness.
func (e *Engine) InternalGetAutomationConstraints(
	ctx context.Context,
	scope ports.CallerScope,
	opts GetConstraintsOptions,
) (*ConstraintsView, error) {
	callerBotID, err := requireCallerBotID(scope)
	if err != nil {
		return nil, err
	}
	reqBotID := cleanOptionalTrimmed(opts.BotID)
	if reqBotID != "" && reqBotID != callerBotID {
		return nil, errno.AuthForbidden.WithMessage(
			fmt.Sprintf("Bot %q cannot inspect automation constraints for another bot %q.", callerBotID, reqBotID),
		).WithDetails(map[string]string{
			"caller_bot_id":    callerBotID,
			"requested_bot_id": reqBotID,
		})
	}
	reqHarnessID := cleanOptionalTrimmed(opts.HarnessID)
	if reqBotID != "" || reqHarnessID != "" {
		return e.GetAutomationConstraints(ctx, opts)
	}

	view, err := e.GetAutomationConstraints(ctx, GetConstraintsOptions{})
	if err != nil {
		return nil, err
	}
	if botRow, bErr := e.requireBot(ctx, callerBotID); bErr == nil && botRow != nil {
		botCopy := botRow.ID
		hNorm, ok := normalizeCanonicalHarnessID(botRow.DefaultHarnessID)
		if !ok {
			hNorm = strings.TrimSpace(botRow.DefaultHarnessID)
		}
		view.BotID = &botCopy
		if hNorm != "" {
			view.ResolvedHarnessID = &hNorm
		}
	}
	return view, nil
}

// InternalListAutomations lists automations strictly owned by scope.BotID.
// Passing an explicit bot_id query parameter targeting another Bot is rejected
// with 403 FORBIDDEN.
func (e *Engine) InternalListAutomations(
	ctx context.Context,
	scope ports.CallerScope,
	opts ListAutomationsOptions,
) (*Page, error) {
	callerBotID, err := requireCallerBotID(scope)
	if err != nil {
		return nil, err
	}
	if reqBotID := cleanOptionalTrimmed(opts.BotID); reqBotID != "" && reqBotID != callerBotID {
		return nil, errno.AuthForbidden.WithMessage(
			fmt.Sprintf("Bot %q cannot list automations belonging to another bot %q.", callerBotID, reqBotID),
		).WithDetails(map[string]string{
			"caller_bot_id":    callerBotID,
			"requested_bot_id": reqBotID,
		})
	}
	opts.BotID = &callerBotID
	return e.ListAutomations(ctx, opts)
}

// InternalCreateAutomation creates an automation strictly owned by scope.BotID
// after validating caller access to every referenced project, worktree, work
// item, and outbound connector.
func (e *Engine) InternalCreateAutomation(
	ctx context.Context,
	scope ports.CallerScope,
	in CreateAutomationInput,
) (*View, error) {
	if e.IsDraining() {
		return nil, errno.ServiceUnavailable
	}
	callerBotID, err := requireCallerBotID(scope)
	if err != nil {
		return nil, err
	}
	if reqBotID := strings.TrimSpace(in.BotID); reqBotID != "" && reqBotID != callerBotID {
		return nil, errno.AuthForbidden.WithMessage(
			fmt.Sprintf("Bot %q cannot create automations for another bot %q.", callerBotID, reqBotID),
		).WithDetails(map[string]string{
			"caller_bot_id":    callerBotID,
			"requested_bot_id": reqBotID,
		})
	}
	in.BotID = callerBotID

	projID := ports.CleanOptionalText(in.ProjectID)
	wtID := ports.CleanOptionalText(in.WorktreeID)
	workItemID := ports.CleanOptionalText(in.WorkItemID)
	connID := ports.CleanOptionalText(in.TargetConnectorID)
	peerID := ports.CleanOptionalText(in.TargetPeerID)
	if err := e.validateInternalResourceACLs(ctx, scope, projID, wtID, workItemID, connID, peerID); err != nil {
		return nil, err
	}
	return e.CreateAutomation(ctx, in)
}

// InternalGetAutomation fetches an automation definition owned by scope.BotID.
// Missing automations return 404 RESOURCE_NOT_FOUND; automations owned by
// another Bot return 403 FORBIDDEN.
func (e *Engine) InternalGetAutomation(
	ctx context.Context,
	scope ports.CallerScope,
	automationID string,
) (*View, error) {
	row, err := e.requireOwnedAutomation(ctx, scope, automationID)
	if err != nil {
		return nil, err
	}
	v := rowToAutomationView(row)
	return &v, nil
}

// InternalUpdateAutomation applies an optimistic-locked partial update to an
// automation owned by scope.BotID inside a single serialized WriteTx so reading
// the target row, verifying ownership and expected_revision, validating full
// merged-field resource ACLs, and applying UPDATE ... WHERE id=? AND revision=?
// AND bot_id=? execute atomically with zero TOCTOU window.
func (e *Engine) InternalUpdateAutomation(
	ctx context.Context,
	scope ports.CallerScope,
	automationID string,
	in UpdateAutomationInput,
) (*View, error) {
	if e.IsDraining() {
		return nil, errno.ServiceUnavailable
	}
	if in.ExpectedRevision < 1 {
		return nil, errno.ValidationError.WithMessage("expected_revision must be >= 1.")
	}
	callerBotID, err := requireCallerBotID(scope)
	if err != nil {
		return nil, err
	}
	cleanAutoID := strings.TrimSpace(automationID)

	// Resolve harness auth mode outside WriteTx so external CLI probes never
	// hold SQLite's BEGIN IMMEDIATE writer lock; fail fast on 404/403/409.
	preRow, err := e.requireOwnedAutomation(ctx, scope, cleanAutoID)
	if err != nil {
		return nil, err
	}
	if preRow.Revision != in.ExpectedRevision {
		return nil, automationRevisionConflictErr(cleanAutoID, in.ExpectedRevision, preRow.Revision)
	}
	preBot, err := e.requireBot(ctx, preRow.BotID)
	if err != nil {
		return nil, err
	}
	authMode := e.resolveAuthMode(ctx, preBot.DefaultHarnessID)

	now := e.db.NowISO()
	nextRev := in.ExpectedRevision + 1
	var updated *model.Automation
	if err := e.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		cur, qErr := tx.Automation.WithContext(ctx).Where(tx.Automation.ID.Eq(cleanAutoID)).First()
		if qErr != nil {
			if errors.Is(qErr, gorm.ErrRecordNotFound) {
				return nil, automationNotFoundErr(cleanAutoID)
			}
			return nil, qErr
		}
		if cur.BotID != callerBotID {
			return nil, automationOwnershipForbiddenErr(callerBotID, cur.ID)
		}
		if cur.Revision != in.ExpectedRevision {
			return nil, automationRevisionConflictErr(cleanAutoID, in.ExpectedRevision, cur.Revision)
		}

		botRow, bErr := tx.Bot.WithContext(ctx).Where(tx.Bot.ID.Eq(cur.BotID)).First()
		if bErr != nil {
			if errors.Is(bErr, gorm.ErrRecordNotFound) {
				return nil, errno.NotFound.WithMessage(fmt.Sprintf("Bot %q was not found.", cur.BotID))
			}
			return nil, bErr
		}
		if aclErr := e.validateMergedInternalUpdateACLs(ctx, tx, scope, cur, in); aclErr != nil {
			return nil, aclErr
		}
		merged, mErr := e.mergeAndValidateAutomationUpdateOnQuery(ctx, tx, cur, botRow, authMode, in)
		if mErr != nil {
			return nil, mErr
		}

		assigns := buildAutomationUpdateAssigns(tx, merged, nextRev, now)
		upd, uErr := tx.Automation.WithContext(ctx).
			Where(
				tx.Automation.ID.Eq(cleanAutoID),
				tx.Automation.Revision.Eq(in.ExpectedRevision),
				tx.Automation.BotID.Eq(callerBotID),
			).
			UpdateSimple(assigns...)
		if uErr != nil {
			return nil, uErr
		}
		if upd.RowsAffected == 0 {
			return nil, classifyInternalUpdateMiss(ctx, tx, cleanAutoID, callerBotID, in.ExpectedRevision)
		}
		row, rErr := tx.Automation.WithContext(ctx).Where(tx.Automation.ID.Eq(cleanAutoID)).First()
		if rErr != nil {
			return nil, rErr
		}
		updated = row
		en := row.Enabled != 0
		return []dal.OutboxEvent{{
			Entity:   "automation",
			Action:   dal.ChangeActionUpdated,
			EntityID: cleanAutoID,
			Scope:    map[string]string{"bot_id": row.BotID},
			Revision: &nextRev,
			Patch: automationUpdatedPatch{
				AutomationID: cleanAutoID,
				Name:         row.Name,
				TriggerKind:  row.TriggerKind,
				Enabled:      &en,
				LastStatus:   row.LastStatus,
				LastRunAt:    row.LastRunAt,
				NextFireAt:   row.NextFireAt,
			},
		}}, nil
	}); err != nil {
		return nil, err
	}

	view := rowToAutomationView(updated)
	e.wakeScheduler()
	return &view, nil
}

// InternalSetAutomationEnabled enables or disables an automation owned by
// scope.BotID, auto-reading the current revision when expectedRev is nil.
func (e *Engine) InternalSetAutomationEnabled(
	ctx context.Context,
	scope ports.CallerScope,
	automationID string,
	enabled bool,
	expectedRev *int64,
) (*View, error) {
	rev := int64(0)
	if expectedRev != nil {
		rev = *expectedRev
	} else {
		row, err := e.requireOwnedAutomation(ctx, scope, automationID)
		if err != nil {
			return nil, err
		}
		rev = row.Revision
	}
	en := enabled
	return e.InternalUpdateAutomation(ctx, scope, automationID, UpdateAutomationInput{
		ExpectedRevision: rev,
		Enabled:          &en,
	})
}

// InternalDeleteAutomation atomically verifies ownership and removes an automation
// owned by scope.BotID inside WriteTx using WHERE id = ? AND bot_id = ?.
func (e *Engine) InternalDeleteAutomation(
	ctx context.Context,
	scope ports.CallerScope,
	automationID string,
) error {
	if e.IsDraining() {
		return errno.ServiceUnavailable
	}
	callerBotID, err := requireCallerBotID(scope)
	if err != nil {
		return err
	}
	cleanAutoID := strings.TrimSpace(automationID)
	if err := e.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		existing, qErr := tx.Automation.WithContext(ctx).Where(tx.Automation.ID.Eq(cleanAutoID)).First()
		if qErr != nil {
			if errors.Is(qErr, gorm.ErrRecordNotFound) {
				return nil, automationNotFoundErr(cleanAutoID)
			}
			return nil, qErr
		}
		if existing.BotID != callerBotID {
			return nil, automationOwnershipForbiddenErr(callerBotID, existing.ID)
		}
		res, dErr := tx.Automation.WithContext(ctx).
			Where(tx.Automation.ID.Eq(cleanAutoID), tx.Automation.BotID.Eq(callerBotID)).
			Delete()
		if dErr != nil {
			return nil, dErr
		}
		if res.RowsAffected == 0 {
			cur, rErr := tx.Automation.WithContext(ctx).Where(tx.Automation.ID.Eq(cleanAutoID)).First()
			if errors.Is(rErr, gorm.ErrRecordNotFound) {
				return nil, automationNotFoundErr(cleanAutoID)
			}
			if rErr != nil {
				return nil, rErr
			}
			return nil, automationOwnershipForbiddenErr(callerBotID, cur.ID)
		}
		return []dal.OutboxEvent{{
			Entity:   "automation",
			Action:   dal.ChangeActionDeleted,
			EntityID: cleanAutoID,
			Scope:    map[string]string{"bot_id": callerBotID},
			Patch:    automationDeletedPatch{AutomationID: cleanAutoID},
		}}, nil
	}); err != nil {
		return err
	}
	e.mu.Lock()
	delete(e.queuedRuns, cleanAutoID)
	e.mu.Unlock()
	e.wakeScheduler()
	return nil
}

// InternalRunAutomation manually triggers an automation owned by scope.BotID.
func (e *Engine) InternalRunAutomation(
	ctx context.Context,
	scope ports.CallerScope,
	automationID string,
	in TriggerAutomationInput,
) (*TriggerAutomationResponse, error) {
	if e.IsDraining() {
		return nil, errno.ServiceUnavailable
	}
	if _, err := e.requireOwnedAutomation(ctx, scope, automationID); err != nil {
		return nil, err
	}
	return e.TriggerAutomation(ctx, automationID, in)
}

// InternalListAutomationRuns lists execution history for an automation owned by
// scope.BotID.
func (e *Engine) InternalListAutomationRuns(
	ctx context.Context,
	scope ports.CallerScope,
	automationID string,
	opts ListAutomationRunsOptions,
) (*RunPage, error) {
	if _, err := e.requireOwnedAutomation(ctx, scope, automationID); err != nil {
		return nil, err
	}
	return e.ListAutomationRuns(ctx, automationID, opts)
}

// InternalGetAutomationRun fetches a single execution run belonging to an
// automation owned by scope.BotID. Cross-Bot automation access returns 403
// FORBIDDEN before probing automation_runs; missing or cross-automation run IDs
// return 404.
func (e *Engine) InternalGetAutomationRun(
	ctx context.Context,
	scope ports.CallerScope,
	automationID, automationRunID string,
) (*RunView, error) {
	if _, err := e.requireOwnedAutomation(ctx, scope, automationID); err != nil {
		return nil, err
	}
	return e.GetAutomationRun(ctx, automationID, automationRunID)
}

func (e *Engine) validateMergedInternalUpdateACLs(
	ctx context.Context,
	tx *query.Query,
	scope ports.CallerScope,
	cur *model.Automation,
	in UpdateAutomationInput,
) error {
	effProj := ports.CleanOptionalText(cur.ProjectID)
	if in.ProjectID.Set {
		effProj = ports.CleanOptionalText(in.ProjectID.Ptr())
	}
	effWT := ports.CleanOptionalText(cur.WorktreeID)
	if in.WorktreeID.Set {
		effWT = ports.CleanOptionalText(in.WorktreeID.Ptr())
	}
	effWorkItem := ports.CleanOptionalText(cur.WorkItemID)
	effConn := ports.CleanOptionalText(cur.TargetConnectorID)
	if in.TargetConnectorID.Set {
		effConn = ports.CleanOptionalText(in.TargetConnectorID.Ptr())
	}
	effPeer := ports.CleanOptionalText(cur.TargetPeerID)
	if in.TargetPeerID.Set {
		effPeer = ports.CleanOptionalText(in.TargetPeerID.Ptr())
	}
	effDelivery := DeliveryPolicy(cur.DeliveryPolicy)
	if in.DeliveryPolicy != nil {
		effDelivery = *in.DeliveryPolicy
	}

	var connForACL, peerForACL *string
	if effConn != nil && (effDelivery != DeliveryNever || in.TargetConnectorID.Set || in.TargetPeerID.Set) {
		connForACL = effConn
		peerForACL = effPeer
	}
	return e.validateInternalResourceACLsOnQuery(ctx, tx, scope, effProj, effWT, effWorkItem, connForACL, peerForACL)
}

func classifyInternalUpdateMiss(ctx context.Context, tx *query.Query, automationID, callerBotID string, expectedRev int64) error {
	cur, qErr := tx.Automation.WithContext(ctx).Where(tx.Automation.ID.Eq(automationID)).First()
	if errors.Is(qErr, gorm.ErrRecordNotFound) {
		return automationNotFoundErr(automationID)
	}
	if qErr != nil {
		return qErr
	}
	if cur.BotID != callerBotID {
		return automationOwnershipForbiddenErr(callerBotID, cur.ID)
	}
	return automationRevisionConflictErr(automationID, expectedRev, cur.Revision)
}

func requireCallerBotID(scope ports.CallerScope) (string, error) {
	botID := strings.TrimSpace(scope.BotID)
	if botID == "" {
		return "", errno.AuthForbidden.WithMessage("Authenticated run token scope is missing bot_id.")
	}
	return botID, nil
}

func cleanOptionalTrimmed(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

func automationNotFoundErr(automationID string) error {
	return errno.NotFound.WithMessage(fmt.Sprintf("Automation %q was not found.", automationID))
}

func automationOwnershipForbiddenErr(callerBotID, automationID string) error {
	return errno.AuthForbidden.WithMessage(
		fmt.Sprintf("Bot %q is not authorized to access automation %q.", callerBotID, automationID),
	).WithDetails(map[string]string{
		"caller_bot_id": callerBotID,
		"automation_id": automationID,
	})
}

func automationRevisionConflictErr(automationID string, expected, current int64) error {
	return errno.RevisionConflict.WithMessage(
		fmt.Sprintf("Automation %q revision mismatch: expected %d, current %d.", automationID, expected, current),
	)
}

func (e *Engine) requireOwnedAutomation(
	ctx context.Context,
	scope ports.CallerScope,
	automationID string,
) (*model.Automation, error) {
	callerBotID, err := requireCallerBotID(scope)
	if err != nil {
		return nil, err
	}
	row, err := e.getAutomationRow(ctx, strings.TrimSpace(automationID))
	if err != nil {
		return nil, err
	}
	if row.BotID != callerBotID {
		return nil, automationOwnershipForbiddenErr(callerBotID, row.ID)
	}
	return row, nil
}

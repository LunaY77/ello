package automation

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"gorm.io/gen/field"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/dalfield"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// Transactional invariants for Automation definition storage:
//
//  1. Optimistic locking: UpdateAutomation filters by (id = ? AND revision = ?)
//     and distinguishes missing rows (404) from stale revisions (409).
//  2. Explicit SQL NULL resets: PATCH updates use GORM Gen col.Null() via
//     dalfield.NullableString so explicit JSON null clears nullable columns.
//  3. Validation completeness: every 422 enum rejection lists all legal values
//     so callers and Agents never have to guess valid options.

type automationMergedUpdate struct {
	name                 *string
	setProjectID         bool
	projectID            *string
	setWorktreeID        bool
	worktreeID           *string
	triggerKind          *TriggerKind
	setScheduleExpr      bool
	scheduleExpr         *string
	timezone             *string
	overlapPolicy        *OverlapPolicy
	setPrecheckCmd       bool
	precheckCmd          *string
	precheckTimeoutS     *int64
	skipOnEmptyStdout    *bool
	prompt               *string
	deliveryPolicy       *DeliveryPolicy
	setTargetConnectorID bool
	targetConnectorID    *string
	setTargetPeerID      bool
	targetPeerID         *string
	enabled              *bool
	setNextFireAt        bool
	nextFireAt           *string
}

func (e *Engine) buildNewAutomationRow(ctx context.Context, in CreateAutomationInput) (*model.Automation, bool, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" || utf8.RuneCountInString(name) > 120 {
		return nil, false, errno.ValidationError.WithMessage("name length must be between 1 and 120 characters.")
	}
	if strings.TrimSpace(in.Prompt) == "" {
		return nil, false, errno.ValidationError.WithMessage("prompt must not be empty.")
	}
	if !isValidTriggerKind(in.TriggerKind) {
		return nil, false, invalidTriggerKindError(in.TriggerKind)
	}
	overlap := in.OverlapPolicy
	if overlap == "" {
		overlap = OverlapSkip
	}
	if !isValidOverlapPolicy(overlap) {
		return nil, false, invalidOverlapPolicyError(overlap)
	}
	deliv := in.DeliveryPolicy
	if deliv == "" {
		deliv = DeliveryOnNonEmpty
	}
	if !isValidDeliveryPolicy(deliv) {
		return nil, false, invalidDeliveryPolicyError(deliv)
	}
	precheckTimeout := in.PrecheckTimeoutS
	if precheckTimeout == 0 {
		precheckTimeout = DefaultPrecheckTimeoutS
	}
	if precheckTimeout < 1 || precheckTimeout > 300 {
		return nil, false, errno.ValidationError.WithMessage("precheck_timeout_s must be between 1 and 300.")
	}

	botRow, err := e.requireBot(ctx, strings.TrimSpace(in.BotID))
	if err != nil {
		return nil, false, err
	}
	projID := ports.CleanOptionalText(in.ProjectID)
	wtID := ports.CleanOptionalText(in.WorktreeID)
	connID := ports.CleanOptionalText(in.TargetConnectorID)
	if err := e.validateAutomationReferences(ctx, projID, wtID, connID); err != nil {
		return nil, false, err
	}
	tz := strings.TrimSpace(in.Timezone)
	if tz == "" {
		tz = "UTC"
	}
	schedExpr, normTZ, err := ValidateScheduleForTrigger(in.TriggerKind, in.ScheduleExpr, tz)
	if err != nil {
		return nil, false, err
	}
	precheckCmd := ports.CleanOptionalText(in.PrecheckCmd)
	if precheckCmd != nil {
		if _, pErr := ParsePrecheckPipeline(*precheckCmd); pErr != nil {
			return nil, false, pErr
		}
	}
	if err := EnforceAutomationCLICompliance(botRow.DefaultHarnessID, e.resolveAuthMode(ctx, botRow.DefaultHarnessID), in.TriggerKind, schedExpr, overlap); err != nil {
		return nil, false, err
	}
	enabled := in.Enabled == nil || *in.Enabled
	skipOnEmptyStdout := in.SkipOnEmptyStdout == nil || *in.SkipOnEmptyStdout
	nextFire, hasNext, err := ComputeNextFireAt(in.TriggerKind, schedExpr, normTZ, e.db.Now(), enabled)
	if err != nil {
		return nil, false, err
	}
	var nextFireISO *string
	if hasNext {
		s := dal.FormatISO(nextFire)
		nextFireISO = &s
	}
	deadlineAt := ports.CleanOptionalText(in.DeadlineAt)
	if deadlineAt != nil {
		parsedDL, pErr := dal.ParseISO(*deadlineAt)
		if pErr != nil {
			return nil, false, errno.ValidationError.WithMessage("deadline_at must be a valid RFC3339 timestamp.")
		}
		normDL := dal.FormatISO(parsedDL)
		deadlineAt = &normDL
	}
	normFilter, fErr := ports.NormalizeJSONObject(in.EventFilter, true)
	if fErr != nil {
		return nil, false, fErr
	}
	var eventFilterStr *string
	if normFilter != nil {
		s := string(normFilter)
		eventFilterStr = &s
	}
	autoID, err := constants.NewPrefixedID(constants.PrefixAutomation)
	if err != nil {
		return nil, false, err
	}
	now := e.db.NowISO()
	return &model.Automation{
		ID:                autoID,
		Name:              name,
		BotID:             botRow.ID,
		ProjectID:         projID,
		WorktreeID:        wtID,
		TriggerKind:       string(in.TriggerKind),
		ScheduleExpr:      schedExpr,
		Timezone:          normTZ,
		OverlapPolicy:     string(overlap),
		PrecheckCmd:       precheckCmd,
		PrecheckTimeoutS:  precheckTimeout,
		SkipOnEmptyStdout: dalfield.BoolToInt64(skipOnEmptyStdout),
		Prompt:            in.Prompt,
		DeliveryPolicy:    string(deliv),
		TargetConnectorID: connID,
		TargetPeerID:      ports.CleanOptionalText(in.TargetPeerID),
		Enabled:           dalfield.BoolToInt64(enabled),
		NextFireAt:        nextFireISO,
		LastStatus:        string(LastIdle),
		Revision:          1,
		CreatedAt:         now,
		UpdatedAt:         now,
		EventFilterJSON:   eventFilterStr,
		Once:              dalfield.BoolToInt64(in.Once),
		DeadlineAt:        deadlineAt,
		WorkItemID:        ports.CleanOptionalText(in.WorkItemID),
	}, enabled, nil
}

func (e *Engine) mergeAndValidateAutomationUpdate(
	ctx context.Context,
	existing *model.Automation,
	botRow *model.Bot,
	in UpdateAutomationInput,
) (automationMergedUpdate, error) {
	authMode := e.resolveAuthMode(ctx, botRow.DefaultHarnessID)
	return e.mergeAndValidateAutomationUpdateOnQuery(ctx, e.db.ReaderQuery, existing, botRow, authMode, in)
}

func (e *Engine) mergeAndValidateAutomationUpdateOnQuery(
	ctx context.Context,
	q *query.Query,
	existing *model.Automation,
	botRow *model.Bot,
	authMode ports.AuthMode,
	in UpdateAutomationInput,
) (automationMergedUpdate, error) {
	out := automationMergedUpdate{
		setProjectID:         in.ProjectID.Set,
		projectID:            ports.CleanOptionalText(in.ProjectID.Ptr()),
		setWorktreeID:        in.WorktreeID.Set,
		worktreeID:           ports.CleanOptionalText(in.WorktreeID.Ptr()),
		setPrecheckCmd:       in.PrecheckCmd.Set,
		precheckCmd:          ports.CleanOptionalText(in.PrecheckCmd.Ptr()),
		setTargetConnectorID: in.TargetConnectorID.Set,
		targetConnectorID:    ports.CleanOptionalText(in.TargetConnectorID.Ptr()),
		setTargetPeerID:      in.TargetPeerID.Set,
		targetPeerID:         ports.CleanOptionalText(in.TargetPeerID.Ptr()),
	}
	if in.Name != nil {
		trimmed := strings.TrimSpace(*in.Name)
		if trimmed == "" || utf8.RuneCountInString(trimmed) > 120 {
			return out, errno.ValidationError.WithMessage("name length must be between 1 and 120 characters.")
		}
		out.name = &trimmed
	}
	if in.Prompt != nil {
		if strings.TrimSpace(*in.Prompt) == "" {
			return out, errno.ValidationError.WithMessage("prompt must not be empty.")
		}
		out.prompt = in.Prompt
	}
	if in.PrecheckTimeoutS != nil {
		if *in.PrecheckTimeoutS < 1 || *in.PrecheckTimeoutS > 300 {
			return out, errno.ValidationError.WithMessage("precheck_timeout_s must be between 1 and 300.")
		}
		out.precheckTimeoutS = in.PrecheckTimeoutS
	}
	if in.SkipOnEmptyStdout != nil {
		out.skipOnEmptyStdout = in.SkipOnEmptyStdout
	}
	if in.DeliveryPolicy != nil {
		if !isValidDeliveryPolicy(*in.DeliveryPolicy) {
			return out, invalidDeliveryPolicyError(*in.DeliveryPolicy)
		}
		out.deliveryPolicy = in.DeliveryPolicy
	}

	effProj := existing.ProjectID
	if out.setProjectID {
		effProj = out.projectID
	}
	effWT := existing.WorktreeID
	if out.setWorktreeID {
		effWT = out.worktreeID
	}
	effConn := existing.TargetConnectorID
	if out.setTargetConnectorID {
		effConn = out.targetConnectorID
	}
	if err := e.validateAutomationReferencesOnQuery(ctx, q, effProj, effWT, effConn); err != nil {
		return out, err
	}

	effTrigger := TriggerKind(existing.TriggerKind)
	if in.TriggerKind != nil {
		if !isValidTriggerKind(*in.TriggerKind) {
			return out, invalidTriggerKindError(*in.TriggerKind)
		}
		effTrigger = *in.TriggerKind
		out.triggerKind = in.TriggerKind
	}
	rawSched := existing.ScheduleExpr
	if in.ScheduleExpr.Set {
		rawSched = in.ScheduleExpr.Ptr()
	} else if in.TriggerKind != nil && effTrigger == TriggerManual {
		rawSched = nil
	}
	effTZRaw := existing.Timezone
	if in.Timezone != nil {
		effTZRaw = *in.Timezone
	}
	effSched, effTZ, err := ValidateScheduleForTrigger(effTrigger, rawSched, effTZRaw)
	if err != nil {
		return out, err
	}
	if in.ScheduleExpr.Set || in.TriggerKind != nil {
		out.setScheduleExpr = true
		out.scheduleExpr = effSched
	}
	if in.Timezone != nil {
		out.timezone = &effTZ
	}

	effOverlap := OverlapPolicy(existing.OverlapPolicy)
	if in.OverlapPolicy != nil {
		if !isValidOverlapPolicy(*in.OverlapPolicy) {
			return out, invalidOverlapPolicyError(*in.OverlapPolicy)
		}
		out.overlapPolicy = in.OverlapPolicy
		effOverlap = *in.OverlapPolicy
	}

	effPrecheck := existing.PrecheckCmd
	if out.setPrecheckCmd {
		effPrecheck = out.precheckCmd
	}
	if effPrecheck != nil {
		if _, pErr := ParsePrecheckPipeline(*effPrecheck); pErr != nil {
			return out, pErr
		}
	}
	if err := EnforceAutomationCLICompliance(botRow.DefaultHarnessID, authMode, effTrigger, effSched, effOverlap); err != nil {
		return out, err
	}

	effEnabled := existing.Enabled != 0
	if in.Enabled != nil {
		effEnabled = *in.Enabled
		out.enabled = in.Enabled
	}
	if in.TriggerKind != nil || in.ScheduleExpr.Set || in.Timezone != nil || in.Enabled != nil {
		nextFire, hasNext, nErr := ComputeNextFireAt(effTrigger, effSched, effTZ, e.db.Now(), effEnabled)
		if nErr != nil {
			return out, nErr
		}
		out.setNextFireAt = true
		if hasNext {
			s := dal.FormatISO(nextFire)
			out.nextFireAt = &s
		}
	}
	return out, nil
}

func buildAutomationUpdateAssigns(tx *query.Query, m automationMergedUpdate, nextRev int64, now string) []field.AssignExpr {
	assigns := []field.AssignExpr{
		tx.Automation.Revision.Value(nextRev),
		tx.Automation.UpdatedAt.Value(now),
	}
	if m.name != nil {
		assigns = append(assigns, tx.Automation.Name.Value(*m.name))
	}
	if m.setProjectID {
		assigns = append(assigns, dalfield.NullableString(tx.Automation.ProjectID, m.projectID))
	}
	if m.setWorktreeID {
		assigns = append(assigns, dalfield.NullableString(tx.Automation.WorktreeID, m.worktreeID))
	}
	if m.triggerKind != nil {
		assigns = append(assigns, tx.Automation.TriggerKind.Value(string(*m.triggerKind)))
	}
	if m.setScheduleExpr {
		assigns = append(assigns, dalfield.NullableString(tx.Automation.ScheduleExpr, m.scheduleExpr))
	}
	if m.timezone != nil {
		assigns = append(assigns, tx.Automation.Timezone.Value(*m.timezone))
	}
	if m.overlapPolicy != nil {
		assigns = append(assigns, tx.Automation.OverlapPolicy.Value(string(*m.overlapPolicy)))
	}
	if m.setPrecheckCmd {
		assigns = append(assigns, dalfield.NullableString(tx.Automation.PrecheckCmd, m.precheckCmd))
	}
	if m.precheckTimeoutS != nil {
		assigns = append(assigns, tx.Automation.PrecheckTimeoutS.Value(*m.precheckTimeoutS))
	}
	if m.skipOnEmptyStdout != nil {
		assigns = append(assigns, tx.Automation.SkipOnEmptyStdout.Value(dalfield.BoolToInt64(*m.skipOnEmptyStdout)))
	}
	if m.prompt != nil {
		assigns = append(assigns, tx.Automation.Prompt.Value(*m.prompt))
	}
	if m.deliveryPolicy != nil {
		assigns = append(assigns, tx.Automation.DeliveryPolicy.Value(string(*m.deliveryPolicy)))
	}
	if m.setTargetConnectorID {
		assigns = append(assigns, dalfield.NullableString(tx.Automation.TargetConnectorID, m.targetConnectorID))
	}
	if m.setTargetPeerID {
		assigns = append(assigns, dalfield.NullableString(tx.Automation.TargetPeerID, m.targetPeerID))
	}
	if m.enabled != nil {
		assigns = append(assigns, tx.Automation.Enabled.Value(dalfield.BoolToInt64(*m.enabled)))
	}
	if m.setNextFireAt {
		assigns = append(assigns, dalfield.NullableString(tx.Automation.NextFireAt, m.nextFireAt))
	}
	return assigns
}

func (e *Engine) requireBot(ctx context.Context, botID string) (*model.Bot, error) {
	if botID == "" {
		return nil, errno.ValidationError.WithMessage("bot_id must not be empty.")
	}
	row, err := e.db.ReaderQuery.Bot.WithContext(ctx).Where(e.db.ReaderQuery.Bot.ID.Eq(botID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.NotFound.WithMessage(fmt.Sprintf("Bot %q was not found.", botID))
		}
		return nil, err
	}
	return row, nil
}

func (e *Engine) getAutomationRow(ctx context.Context, automationID string) (*model.Automation, error) {
	row, err := e.db.ReaderQuery.Automation.WithContext(ctx).
		Where(e.db.ReaderQuery.Automation.ID.Eq(automationID)).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, automationNotFoundErr(automationID)
		}
		return nil, err
	}
	return row, nil
}

func (e *Engine) validateAutomationReferences(ctx context.Context, projectID, worktreeID, connectorID *string) error {
	return e.validateAutomationReferencesOnQuery(ctx, e.db.ReaderQuery, projectID, worktreeID, connectorID)
}

func (e *Engine) validateAutomationReferencesOnQuery(ctx context.Context, q *query.Query, projectID, worktreeID, connectorID *string) error {
	if projectID != nil {
		if _, err := q.Project.WithContext(ctx).Where(q.Project.ID.Eq(*projectID)).First(); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errno.NotFound.WithMessage(fmt.Sprintf("Project %q was not found.", *projectID))
			}
			return err
		}
	}
	if worktreeID != nil {
		wt, err := q.Worktree.WithContext(ctx).Where(q.Worktree.ID.Eq(*worktreeID)).First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errno.NotFound.WithMessage(fmt.Sprintf("Worktree %q was not found.", *worktreeID))
			}
			return err
		}
		if projectID != nil && wt.ProjectID != *projectID {
			return errno.ValidationError.WithMessage(
				fmt.Sprintf("Worktree %q does not belong to project %q.", *worktreeID, *projectID),
			)
		}
	}
	if connectorID != nil {
		if _, err := q.Connector.WithContext(ctx).Where(q.Connector.ID.Eq(*connectorID)).First(); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errno.NotFound.WithMessage(fmt.Sprintf("Connector %q was not found.", *connectorID))
			}
			return err
		}
	}
	return nil
}

func (e *Engine) resolveAuthMode(ctx context.Context, harnessID string) ports.AuthMode {
	if strings.EqualFold(strings.TrimSpace(harnessID), "native") {
		return ports.AuthModeAPIKey
	}
	if e.authResolver != nil {
		if mode, err := e.authResolver.ResolveAuthMode(ctx, harnessID); err == nil && mode != "" {
			return mode
		}
	}
	return ports.AuthModeUnknown
}

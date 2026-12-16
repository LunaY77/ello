package orchestrate

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func (e *WorkflowEngine) buildNewWorkflowRow(ctx context.Context, in CreateWorkflowInput) (*model.Workflow, bool, error) {
	name, overlap, deliv, precheckTimeout, err := validateCreateCoreFields(in)
	if err != nil {
		return nil, false, err
	}
	botRow, err := e.requireBot(ctx, strings.TrimSpace(in.BotID))
	if err != nil {
		return nil, false, err
	}
	projID := cleanOptionalText(in.ProjectID)
	wtID := cleanOptionalText(in.WorktreeID)
	connID := cleanOptionalText(in.TargetConnectorID)
	if err := e.validateWorkflowReferences(ctx, projID, wtID, connID); err != nil {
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
	precheckCmd := cleanOptionalText(in.PrecheckCmd)
	if precheckCmd != nil {
		if _, pErr := ParsePrecheckPipeline(*precheckCmd); pErr != nil {
			return nil, false, pErr
		}
	}
	if err := EnforceWorkflowCLICompliance(botRow.DefaultHarnessID, e.resolveAuthMode(ctx, botRow.DefaultHarnessID), in.TriggerKind, schedExpr, overlap); err != nil {
		return nil, false, err
	}
	enabled := in.Enabled == nil || *in.Enabled
	nextFireISO, deadlineAt, eventFilterStr, err := resolveCreateTimingAndFilter(in, schedExpr, normTZ, e.db.Now(), enabled)
	if err != nil {
		return nil, false, err
	}
	wfID, err := constants.NewPrefixedID(constants.PrefixWorkflow)
	if err != nil {
		return nil, false, err
	}
	now := e.db.NowISO()
	return &model.Workflow{
		ID:                wfID,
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
		Prompt:            in.Prompt,
		DeliveryPolicy:    string(deliv),
		TargetConnectorID: connID,
		TargetPeerID:      cleanOptionalText(in.TargetPeerID),
		Enabled:           boolToInt64(enabled),
		NextFireAt:        nextFireISO,
		LastStatus:        string(WorkflowLastIdle),
		Revision:          1,
		CreatedAt:         now,
		UpdatedAt:         now,
		EventFilterJSON:   eventFilterStr,
		Once:              boolToInt64(in.Once),
		DeadlineAt:        deadlineAt,
		WorkItemID:        cleanOptionalText(in.WorkItemID),
	}, enabled, nil
}

func validateCreateCoreFields(in CreateWorkflowInput) (string, WorkflowOverlapPolicy, WorkflowDeliveryPolicy, int64, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" || utf8.RuneCountInString(name) > 120 {
		return "", "", "", 0, errno.WorkflowValidationError.WithMessage("name length must be between 1 and 120 characters.")
	}
	if strings.TrimSpace(in.Prompt) == "" {
		return "", "", "", 0, errno.WorkflowValidationError.WithMessage("prompt must not be empty.")
	}
	overlap := in.OverlapPolicy
	if overlap == "" {
		overlap = WorkflowOverlapSkip
	}
	if !isValidWorkflowOverlapPolicy(overlap) {
		return "", "", "", 0, errno.WorkflowValidationError.WithMessage(fmt.Sprintf("Invalid overlap_policy %q.", overlap))
	}
	deliv := in.DeliveryPolicy
	if deliv == "" {
		deliv = WorkflowDeliveryOnNonEmpty
	}
	if !isValidWorkflowDeliveryPolicy(deliv) {
		return "", "", "", 0, errno.WorkflowValidationError.WithMessage(fmt.Sprintf("Invalid delivery_policy %q.", deliv))
	}
	precheckTimeout := in.PrecheckTimeoutS
	if precheckTimeout == 0 {
		precheckTimeout = DefaultPrecheckTimeoutS
	}
	if precheckTimeout < 1 || precheckTimeout > 300 {
		return "", "", "", 0, errno.WorkflowValidationError.WithMessage("precheck_timeout_s must be between 1 and 300.")
	}
	return name, overlap, deliv, precheckTimeout, nil
}

func resolveCreateTimingAndFilter(
	in CreateWorkflowInput,
	schedExpr *string,
	normTZ string,
	now time.Time,
	enabled bool,
) (nextFireISO, deadlineAt, eventFilterStr *string, err error) {
	nextFire, hasNext, err := ComputeNextFireAt(in.TriggerKind, schedExpr, normTZ, now, enabled)
	if err != nil {
		return nil, nil, nil, err
	}
	if hasNext {
		s := dal.FormatISO(nextFire)
		nextFireISO = &s
	}
	deadlineAt = cleanOptionalText(in.DeadlineAt)
	if deadlineAt != nil {
		if _, pErr := dal.ParseISO(*deadlineAt); pErr != nil {
			return nil, nil, nil, errno.WorkflowInvalidSchedule.WithMessage("deadline_at must be a valid RFC3339 timestamp.")
		}
	}
	normFilter, fErr := normalizeJSONObject(in.EventFilter, true)
	if fErr != nil {
		return nil, nil, nil, fErr
	}
	if normFilter != nil {
		s := string(normFilter)
		eventFilterStr = &s
	}
	return nextFireISO, deadlineAt, eventFilterStr, nil
}

package orchestrate

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"gorm.io/gen/field"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type workflowMergedUpdate struct {
	name                 *string
	setProjectID         bool
	projectID            *string
	setWorktreeID        bool
	worktreeID           *string
	triggerKind          *WorkflowTriggerKind
	setScheduleExpr      bool
	scheduleExpr         *string
	timezone             *string
	overlapPolicy        *WorkflowOverlapPolicy
	setPrecheckCmd       bool
	precheckCmd          *string
	precheckTimeoutS     *int64
	prompt               *string
	deliveryPolicy       *WorkflowDeliveryPolicy
	setTargetConnectorID bool
	targetConnectorID    *string
	setTargetPeerID      bool
	targetPeerID         *string
	enabled              *bool
	setNextFireAt        bool
	nextFireAt           *string
}

func (e *WorkflowEngine) mergeAndValidateWorkflowUpdate(
	ctx context.Context,
	existing *model.Workflow,
	botRow *model.Bot,
	in UpdateWorkflowInput,
) (workflowMergedUpdate, error) {
	out := workflowMergedUpdate{
		setProjectID:         in.SetProjectID,
		projectID:            cleanOptionalText(in.ProjectID),
		setWorktreeID:        in.SetWorktreeID,
		worktreeID:           cleanOptionalText(in.WorktreeID),
		setPrecheckCmd:       in.SetPrecheckCmd,
		precheckCmd:          cleanOptionalText(in.PrecheckCmd),
		setTargetConnectorID: in.SetTargetConnectorID,
		targetConnectorID:    cleanOptionalText(in.TargetConnectorID),
		setTargetPeerID:      in.SetTargetPeerID,
		targetPeerID:         cleanOptionalText(in.TargetPeerID),
	}
	if err := applyBasicWorkflowUpdateFields(&out, in); err != nil {
		return out, err
	}
	effProj, effWT, effConn := resolveEffectiveRefs(existing, out)
	if err := e.validateWorkflowReferences(ctx, effProj, effWT, effConn); err != nil {
		return out, err
	}
	if err := e.applyScheduleAndPolicyUpdate(ctx, existing, botRow, in, &out); err != nil {
		return out, err
	}
	return out, nil
}

func applyBasicWorkflowUpdateFields(out *workflowMergedUpdate, in UpdateWorkflowInput) error {
	if in.Name != nil {
		trimmed := strings.TrimSpace(*in.Name)
		if trimmed == "" || utf8.RuneCountInString(trimmed) > 120 {
			return errno.WorkflowValidationError.WithMessage("name length must be between 1 and 120 characters.")
		}
		out.name = &trimmed
	}
	if in.Prompt != nil {
		if strings.TrimSpace(*in.Prompt) == "" {
			return errno.WorkflowValidationError.WithMessage("prompt must not be empty.")
		}
		out.prompt = in.Prompt
	}
	if in.PrecheckTimeoutS != nil {
		if *in.PrecheckTimeoutS < 1 || *in.PrecheckTimeoutS > 300 {
			return errno.WorkflowValidationError.WithMessage("precheck_timeout_s must be between 1 and 300.")
		}
		out.precheckTimeoutS = in.PrecheckTimeoutS
	}
	if in.DeliveryPolicy != nil {
		if !isValidWorkflowDeliveryPolicy(*in.DeliveryPolicy) {
			return errno.WorkflowValidationError.WithMessage(fmt.Sprintf("Invalid delivery_policy %q.", *in.DeliveryPolicy))
		}
		out.deliveryPolicy = in.DeliveryPolicy
	}
	return nil
}

func resolveEffectiveRefs(existing *model.Workflow, out workflowMergedUpdate) (proj, wt, conn *string) {
	proj = existing.ProjectID
	if out.setProjectID {
		proj = out.projectID
	}
	wt = existing.WorktreeID
	if out.setWorktreeID {
		wt = out.worktreeID
	}
	conn = existing.TargetConnectorID
	if out.setTargetConnectorID {
		conn = out.targetConnectorID
	}
	return proj, wt, conn
}

func (e *WorkflowEngine) applyScheduleAndPolicyUpdate(
	ctx context.Context,
	existing *model.Workflow,
	botRow *model.Bot,
	in UpdateWorkflowInput,
	out *workflowMergedUpdate,
) error {
	effTrigger := WorkflowTriggerKind(existing.TriggerKind)
	if in.TriggerKind != nil {
		effTrigger = *in.TriggerKind
		out.triggerKind = in.TriggerKind
	}
	rawSched := existing.ScheduleExpr
	if in.SetScheduleExpr {
		rawSched = in.ScheduleExpr
	} else if in.TriggerKind != nil && effTrigger == WorkflowTriggerManual {
		rawSched = nil
	}
	effTZRaw := existing.Timezone
	if in.Timezone != nil {
		effTZRaw = *in.Timezone
	}
	effSched, effTZ, err := ValidateScheduleForTrigger(effTrigger, rawSched, effTZRaw)
	if err != nil {
		return err
	}
	if in.SetScheduleExpr || in.TriggerKind != nil {
		out.setScheduleExpr = true
		out.scheduleExpr = effSched
	}
	if in.Timezone != nil {
		out.timezone = &effTZ
	}

	effOverlap, err := resolveEffectiveOverlap(existing, in, out)
	if err != nil {
		return err
	}
	if err := validateEffectivePrecheck(existing, *out); err != nil {
		return err
	}
	authMode := e.resolveAuthMode(ctx, botRow.DefaultHarnessID)
	if err := EnforceWorkflowCLICompliance(botRow.DefaultHarnessID, authMode, effTrigger, effSched, effOverlap); err != nil {
		return err
	}
	return e.recomputeUpdatedNextFire(existing, in, effTrigger, effSched, effTZ, out)
}

func resolveEffectiveOverlap(existing *model.Workflow, in UpdateWorkflowInput, out *workflowMergedUpdate) (WorkflowOverlapPolicy, error) {
	effOverlap := WorkflowOverlapPolicy(existing.OverlapPolicy)
	if in.OverlapPolicy == nil {
		return effOverlap, nil
	}
	if !isValidWorkflowOverlapPolicy(*in.OverlapPolicy) {
		return "", errno.WorkflowValidationError.WithMessage(fmt.Sprintf("Invalid overlap_policy %q.", *in.OverlapPolicy))
	}
	out.overlapPolicy = in.OverlapPolicy
	return *in.OverlapPolicy, nil
}

func validateEffectivePrecheck(existing *model.Workflow, out workflowMergedUpdate) error {
	effPrecheck := existing.PrecheckCmd
	if out.setPrecheckCmd {
		effPrecheck = out.precheckCmd
	}
	if effPrecheck == nil {
		return nil
	}
	_, err := ParsePrecheckPipeline(*effPrecheck)
	return err
}

func (e *WorkflowEngine) recomputeUpdatedNextFire(
	existing *model.Workflow,
	in UpdateWorkflowInput,
	effTrigger WorkflowTriggerKind,
	effSched *string,
	effTZ string,
	out *workflowMergedUpdate,
) error {
	effEnabled := existing.Enabled != 0
	if in.Enabled != nil {
		effEnabled = *in.Enabled
		out.enabled = in.Enabled
	}
	if in.TriggerKind == nil && !in.SetScheduleExpr && in.Timezone == nil && in.Enabled == nil {
		return nil
	}
	nextFire, hasNext, err := ComputeNextFireAt(effTrigger, effSched, effTZ, e.db.Now(), effEnabled)
	if err != nil {
		return err
	}
	out.setNextFireAt = true
	if hasNext {
		s := dal.FormatISO(nextFire)
		out.nextFireAt = &s
	}
	return nil
}

func buildWorkflowUpdateAssigns(tx *query.Query, m workflowMergedUpdate, nextRev int64, now string) []field.AssignExpr {
	assigns := []field.AssignExpr{
		tx.Workflow.Revision.Value(nextRev),
		tx.Workflow.UpdatedAt.Value(now),
	}
	if m.name != nil {
		assigns = append(assigns, tx.Workflow.Name.Value(*m.name))
	}
	if m.setProjectID {
		assigns = append(assigns, nullableStringAssign(tx.Workflow.ProjectID, m.projectID))
	}
	if m.setWorktreeID {
		assigns = append(assigns, nullableStringAssign(tx.Workflow.WorktreeID, m.worktreeID))
	}
	if m.triggerKind != nil {
		assigns = append(assigns, tx.Workflow.TriggerKind.Value(string(*m.triggerKind)))
	}
	if m.setScheduleExpr {
		assigns = append(assigns, nullableStringAssign(tx.Workflow.ScheduleExpr, m.scheduleExpr))
	}
	if m.timezone != nil {
		assigns = append(assigns, tx.Workflow.Timezone.Value(*m.timezone))
	}
	if m.overlapPolicy != nil {
		assigns = append(assigns, tx.Workflow.OverlapPolicy.Value(string(*m.overlapPolicy)))
	}
	if m.setPrecheckCmd {
		assigns = append(assigns, nullableStringAssign(tx.Workflow.PrecheckCmd, m.precheckCmd))
	}
	if m.precheckTimeoutS != nil {
		assigns = append(assigns, tx.Workflow.PrecheckTimeoutS.Value(*m.precheckTimeoutS))
	}
	if m.prompt != nil {
		assigns = append(assigns, tx.Workflow.Prompt.Value(*m.prompt))
	}
	if m.deliveryPolicy != nil {
		assigns = append(assigns, tx.Workflow.DeliveryPolicy.Value(string(*m.deliveryPolicy)))
	}
	if m.setTargetConnectorID {
		assigns = append(assigns, nullableStringAssign(tx.Workflow.TargetConnectorID, m.targetConnectorID))
	}
	if m.setTargetPeerID {
		assigns = append(assigns, nullableStringAssign(tx.Workflow.TargetPeerID, m.targetPeerID))
	}
	if m.enabled != nil {
		assigns = append(assigns, tx.Workflow.Enabled.Value(boolToInt64(*m.enabled)))
	}
	if m.setNextFireAt {
		assigns = append(assigns, nullableStringAssign(tx.Workflow.NextFireAt, m.nextFireAt))
	}
	return assigns
}

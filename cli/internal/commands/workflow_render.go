package commands

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
)

func resolveWorkflowTextInput(cmd *cobra.Command, textFlag, textVal, fileFlag, fileVal string) (string, bool, error) {
	hasText := cmd.Flags().Changed(textFlag)
	hasFile := strings.TrimSpace(fileVal) != ""
	if hasText && hasFile {
		return "", false, fmt.Errorf("provide either --%s or --%s, not both", textFlag, fileFlag)
	}
	if hasFile {
		raw, err := readSafeRegularFile(fileVal, maxLocalFileBytes)
		if err != nil {
			return "", false, fmt.Errorf("read --%s: %w", fileFlag, err)
		}
		return string(raw), true, nil
	}
	if hasText {
		return textVal, true, nil
	}
	return "", false, nil
}

func resolveScheduleFlagPair(cmd *cobra.Command, primary, alias string) (string, bool, error) {
	hasPrimary := cmd.Flags().Changed("schedule-expr")
	hasAlias := cmd.Flags().Changed("schedule")
	if hasPrimary && hasAlias {
		return "", false, fmt.Errorf("provide either --schedule-expr or --schedule, not both")
	}
	if hasPrimary {
		return strings.TrimSpace(primary), true, nil
	}
	if hasAlias {
		return strings.TrimSpace(alias), true, nil
	}
	return "", false, nil
}

func parseWorkflowJSONObjectMap(raw, flagName string) (map[string]any, error) {
	var obj map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &obj); err != nil || obj == nil {
		return nil, fmt.Errorf("%s must be a valid JSON object", flagName)
	}
	return obj, nil
}

// shouldUseWorkflowBridge reports whether workflow subcommands should route
// through the local Internal Agent Bridge (/internal/v1/workflows/*) instead
// of the public control plane (/v1/workflows/*).
//
// Routing precedence:
//   - Explicit --internal-url or --internal-token flags always force bridge mode.
//   - Active Agent runs without explicit public credentials
//     (isScopedAgentRunWithoutPublicToken) route over the bridge so Bots never
//     touch host local_admin api.token files.
//   - Standalone host terminals or callers passing --token / ELLO_API_TOKEN
//     route over the public control plane.
func shouldUseWorkflowBridge(cmd *cobra.Command, rt *cliRuntime) bool {
	if cmd != nil && (cmd.Flags().Changed("internal-url") || cmd.Flags().Changed("internal-token")) {
		return true
	}
	return rt.isScopedAgentRunWithoutPublicToken(cmd)
}

func resolveWorkflowClient(cmd *cobra.Command, rt *cliRuntime, hint string) (*api.Client, bool, error) {
	if shouldUseWorkflowBridge(cmd, rt) {
		client, _, err := rt.bridgeClient(cmd, hint)
		if err != nil {
			return nil, true, err
		}
		return client, true, nil
	}
	client, err := rt.publicClient(cmd, hint)
	if err != nil {
		return nil, false, err
	}
	return client, false, nil
}

func resolveWorkflowRevision(cmd *cobra.Command, client *api.Client, useBridge bool, wfID string, explicit int64) (int64, error) {
	if cmd.Flags().Changed("expected-revision") {
		if explicit < 1 {
			return 0, fmt.Errorf("--expected-revision must be >= 1")
		}
		return explicit, nil
	}
	var (
		wf  *api.WorkflowExactView
		err error
	)
	if useBridge {
		wf, err = client.InternalGetWorkflowExact(cmd.Context(), wfID)
	} else {
		wf, err = client.GetWorkflowExact(cmd.Context(), wfID)
	}
	if err != nil {
		return 0, err
	}
	return wf.Revision, nil
}

func buildWorkflowPatchBody(cmd *cobra.Command, f *workflowUpdateFlags) (map[string]any, error) {
	patch := make(map[string]any)
	if cmd.Flags().Changed("name") {
		patch["name"] = strings.TrimSpace(f.name)
	}
	if err := applyNullablePatchField(cmd, patch, "project-id", "clear-project-id", "project_id", f.projectID, f.clearProjectID); err != nil {
		return nil, err
	}
	if err := applyNullablePatchField(cmd, patch, "worktree-id", "clear-worktree-id", "worktree_id", f.worktreeID, f.clearWorktreeID); err != nil {
		return nil, err
	}
	if cmd.Flags().Changed("trigger-kind") {
		patch["trigger_kind"] = strings.TrimSpace(f.triggerKind)
	}
	schedVal, hasSched, err := resolveScheduleFlagPair(cmd, f.scheduleExpr, f.scheduleAlias)
	if err != nil {
		return nil, err
	}
	if hasSched && f.clearScheduleExpr {
		return nil, fmt.Errorf("cannot combine --schedule-expr/--schedule with --clear-schedule-expr")
	}
	if f.clearScheduleExpr {
		patch["schedule_expr"] = nil
	} else if hasSched {
		patch["schedule_expr"] = schedVal
	}
	if cmd.Flags().Changed("timezone") {
		patch["timezone"] = strings.TrimSpace(f.timezone)
	}
	if cmd.Flags().Changed("overlap-policy") {
		patch["overlap_policy"] = strings.TrimSpace(f.overlapPolicy)
	}
	if err := applyNullablePatchField(cmd, patch, "precheck-cmd", "clear-precheck-cmd", "precheck_cmd", f.precheckCmd, f.clearPrecheckCmd); err != nil {
		return nil, err
	}
	if cmd.Flags().Changed("precheck-timeout") {
		patch["precheck_timeout_s"] = f.precheckTimeoutS
	}
	promptText, hasPrompt, err := resolveWorkflowTextInput(cmd, "prompt", f.prompt, "prompt-file", f.promptFile)
	if err != nil {
		return nil, err
	}
	if hasPrompt {
		patch["prompt"] = promptText
	}
	if cmd.Flags().Changed("delivery-policy") {
		patch["delivery_policy"] = strings.TrimSpace(f.deliveryPolicy)
	}
	if err := applyNullablePatchField(cmd, patch, "target-connector-id", "clear-target-connector-id", "target_connector_id", f.targetConnectorID, f.clearTargetConnectorID); err != nil {
		return nil, err
	}
	if err := applyNullablePatchField(cmd, patch, "target-peer-id", "clear-target-peer-id", "target_peer_id", f.targetPeerID, f.clearTargetPeerID); err != nil {
		return nil, err
	}
	if cmd.Flags().Changed("enabled") {
		patch["enabled"] = f.enabled
	}
	return patch, nil
}

func applyNullablePatchField(
	cmd *cobra.Command,
	patch map[string]any,
	valueFlag, clearFlag, jsonKey, value string,
	clear bool,
) error {
	hasVal := cmd.Flags().Changed(valueFlag)
	if hasVal && clear {
		return fmt.Errorf("cannot combine --%s with --%s", valueFlag, clearFlag)
	}
	if clear {
		patch[jsonKey] = nil
	} else if hasVal {
		patch[jsonKey] = strings.TrimSpace(value)
	}
	return nil
}

func derefOrDash(p *string) string {
	if p == nil || strings.TrimSpace(*p) == "" {
		return "-"
	}
	return *p
}

func derefInt64OrDash(p *int64) string {
	if p == nil {
		return "-"
	}
	return strconv.FormatInt(*p, 10)
}

func renderWorkflowListText(rt *cliRuntime, page *api.WorkflowPageExact) error {
	rows := make([][]string, 0, len(page.Items))
	for _, wf := range page.Items {
		rows = append(rows, []string{
			wf.ID,
			wf.Name,
			wf.BotID,
			wf.TriggerKind,
			derefOrDash(wf.ScheduleExpr),
			strconv.FormatBool(wf.Enabled),
			wf.LastStatus,
			derefOrDash(wf.LastRunAt),
		})
	}
	return rt.printer().WriteTable(
		[]string{"ID", "NAME", "BOT_ID", "TRIGGER", "SCHEDULE", "ENABLED", "LAST_STATUS", "LAST_RUN_AT"},
		rows,
	)
}

func renderWorkflowDetailText(rt *cliRuntime, wf *api.WorkflowExactView) error {
	pairs := [][2]string{
		{"ID", wf.ID},
		{"NAME", wf.Name},
		{"BOT_ID", wf.BotID},
		{"TRIGGER_KIND", wf.TriggerKind},
		{"SCHEDULE_EXPR", derefOrDash(wf.ScheduleExpr)},
		{"TIMEZONE", wf.Timezone},
		{"OVERLAP_POLICY", wf.OverlapPolicy},
		{"DELIVERY_POLICY", wf.DeliveryPolicy},
		{"TARGET_CONNECTOR_ID", derefOrDash(wf.TargetConnectorID)},
		{"TARGET_PEER_ID", derefOrDash(wf.TargetPeerID)},
		{"ENABLED", strconv.FormatBool(wf.Enabled)},
		{"REVISION", strconv.FormatInt(wf.Revision, 10)},
		{"NEXT_FIRE_AT", derefOrDash(wf.NextFireAt)},
		{"LAST_STATUS", wf.LastStatus},
		{"LAST_RUN_ID", derefOrDash(wf.LastRunID)},
		{"LAST_RUN_AT", derefOrDash(wf.LastRunAt)},
		{"CREATED_AT", wf.CreatedAt},
		{"UPDATED_AT", wf.UpdatedAt},
		{"PROMPT", wf.Prompt},
	}
	return rt.printer().WriteKV(pairs)
}

func renderWorkflowTriggerText(rt *cliRuntime, resp *api.WorkflowTriggerExactResponse) error {
	return rt.printer().WriteKV([][2]string{
		{"WORKFLOW_ID", resp.WorkflowID},
		{"WORKFLOW_RUN_ID", derefOrDash(resp.WorkflowRunID)},
		{"ACCEPTED", strconv.FormatBool(resp.Accepted)},
		{"DISPOSITION", resp.Disposition},
		{"STATUS", derefOrDash(resp.Status)},
		{"SESSION_ID", derefOrDash(resp.SessionID)},
	})
}

func renderWorkflowRunsText(rt *cliRuntime, page *api.WorkflowRunPageExact) error {
	rows := make([][]string, 0, len(page.Items))
	for _, r := range page.Items {
		rows = append(rows, []string{
			r.ID,
			r.TriggerSource,
			r.Status,
			derefOrDash(r.DeliveryStatus),
			derefOrDash(r.DeliveryReason),
			derefInt64OrDash(r.DurationMS),
			r.StartedAt,
			derefOrDash(r.OutputPreview),
		})
	}
	return rt.printer().WriteTable(
		[]string{"RUN_ID", "SOURCE", "STATUS", "DELIVERY", "REASON", "DURATION_MS", "STARTED_AT", "PREVIEW"},
		rows,
	)
}

func renderWorkflowRunDetailText(rt *cliRuntime, r *api.WorkflowRunExactView) error {
	return rt.printer().WriteKV([][2]string{
		{"ID", r.ID},
		{"WORKFLOW_ID", r.WorkflowID},
		{"SESSION_ID", derefOrDash(r.SessionID)},
		{"RUN_ID", derefOrDash(r.RunID)},
		{"TRIGGER_SOURCE", r.TriggerSource},
		{"STATUS", r.Status},
		{"PRECHECK_EXIT", derefInt64OrDash(r.PrecheckExit)},
		{"PRECHECK_OUTPUT", derefOrDash(r.PrecheckOutput)},
		{"DELIVERY_STATUS", derefOrDash(r.DeliveryStatus)},
		{"DELIVERY_REASON", derefOrDash(r.DeliveryReason)},
		{"DURATION_MS", derefInt64OrDash(r.DurationMS)},
		{"ERROR_MESSAGE", derefOrDash(r.ErrorMessage)},
		{"STARTED_AT", r.StartedAt},
		{"ENDED_AT", derefOrDash(r.EndedAt)},
		{"OUTPUT_PREVIEW", derefOrDash(r.OutputPreview)},
		{"OUTPUT_SUMMARY", derefOrDash(r.OutputSummary)},
	})
}

func renderWorkflowConstraintsText(rt *cliRuntime, resp *api.WorkflowConstraintsExactResponse) error {
	pairs := [][2]string{
		{"CLI_MIN_CADENCE_SECONDS", strconv.FormatInt(resp.CLIMinCadenceSeconds, 10)},
		{"ALLOWED_TRIGGER_KINDS", strings.Join(resp.AllowedTriggerKinds, "|")},
		{"ALLOWED_DELIVERY_POLICIES", strings.Join(resp.AllowedDeliveryPolicies, "|")},
		{"ALLOWED_OVERLAP_POLICIES", strings.Join(resp.AllowedOverlapPolicies, "|")},
	}
	if resp.BotID != nil {
		pairs = append(pairs, [2]string{"BOT_ID", *resp.BotID})
	}
	if resp.ResolvedHarnessID != nil {
		pairs = append(pairs, [2]string{"RESOLVED_HARNESS_ID", *resp.ResolvedHarnessID})
	}
	if err := rt.printer().WriteKV(pairs); err != nil {
		return err
	}
	rows := make([][]string, 0, len(resp.Harnesses))
	for _, h := range resp.Harnesses {
		rows = append(rows, []string{
			h.HarnessID,
			h.AuthMode,
			strconv.FormatBool(h.SubscriptionGuardrailActive),
			strconv.FormatInt(h.MinIntervalSeconds, 10),
			strings.Join(h.AllowedOverlapPolicies, "|"),
		})
	}
	return rt.printer().WriteTable(
		[]string{"HARNESS", "AUTH_MODE", "GUARDRAIL_ACTIVE", "MIN_INTERVAL_S", "ALLOWED_OVERLAP"},
		rows,
	)
}

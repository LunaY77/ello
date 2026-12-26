package commands

import (
	"encoding/json"
	"fmt"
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

func resolveWorkflowRevision(cmd *cobra.Command, client *api.Client, wfID string, explicit int64) (int64, error) {
	if cmd.Flags().Changed("expected-revision") {
		if explicit < 1 {
			return 0, fmt.Errorf("--expected-revision must be >= 1")
		}
		return explicit, nil
	}
	wf, err := client.GetWorkflowExact(cmd.Context(), wfID)
	if err != nil {
		return 0, err
	}
	return wf.Revision, nil
}

func buildWorkflowPatchBody(cmd *cobra.Command, f *workflowUpdateFlags) (map[string]any, error) {
	patch := make(map[string]any)
	if cmd.Flags().Changed("name") {
		if err := validateNoControlChars(f.name, "--name"); err != nil {
			return nil, err
		}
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
		if err := validateTextInput(promptText, "--prompt"); err != nil {
			return nil, err
		}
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

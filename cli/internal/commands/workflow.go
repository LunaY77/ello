package commands

import (
	"strings"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
)

func newWorkflowCmd(rt *cliRuntime) *cobra.Command {
	wfCmd := &cobra.Command{
		Use:   "workflow",
		Short: "Create, inspect, trigger, and manage automated workflows",
		Long: "Manage Ello scheduled (cron/interval), event-driven, and manual workflows.\n\n" +
			"Routes automatically over /internal/v1/workflows (Bot-scoped) inside active Agent runs\n" +
			"and over /v1/workflows on standalone host terminals.\n" +
			"Inspect per-harness cadence guardrails and legal enums first with 'ello workflow constraints'.",
	}
	wfCmd.AddCommand(
		newWorkflowListCmd(rt),
		newWorkflowShowCmd(rt),
		newWorkflowCreateCmd(rt),
		newWorkflowUpdateCmd(rt),
		newWorkflowEnableCmd(rt),
		newWorkflowDisableCmd(rt),
		newWorkflowRunCmd(rt),
		newWorkflowRunsCmd(rt),
		newWorkflowRunShowCmd(rt),
		newWorkflowConstraintsCmd(rt),
		newWorkflowDeleteCmd(rt),
	)
	return wfCmd
}

func newWorkflowListCmd(rt *cliRuntime) *cobra.Command {
	var (
		botID       string
		enabledOnly bool
		triggerKind string
		cursor      string
		limit       int32
	)
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List workflows with optional Bot, enabled, or trigger-kind filters",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello workflow list [--bot-id <id>] [--enabled-only] [--trigger-kind cron|interval|event|manual] [--limit 50] [--json|--text]"
			if limit < 1 || limit > 200 {
				return rt.failValidation("--limit must be between 1 and 200.", hint)
			}
			client, useBridge, err := resolveWorkflowClient(cmd, rt, hint)
			if err != nil {
				return err
			}
			var page *api.WorkflowPageExact
			if useBridge {
				page, err = client.InternalListWorkflowsExact(cmd.Context(), botID, triggerKind, cursor, enabledOnly, limit)
			} else {
				page, err = client.ListWorkflowsExact(cmd.Context(), botID, triggerKind, cursor, enabledOnly, limit)
			}
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.writeJSONOK(page)
			}
			return renderWorkflowListText(rt, page)
		},
	}
	cmd.Flags().StringVar(&botID, "bot-id", "", "Filter by owning Bot ID")
	cmd.Flags().BoolVar(&enabledOnly, "enabled-only", false, "Return only enabled workflows")
	cmd.Flags().StringVar(&triggerKind, "trigger-kind", "", "Filter by trigger kind: cron|interval|event|manual")
	cmd.Flags().StringVar(&cursor, "cursor", "", "Pagination cursor from previous response")
	cmd.Flags().Int32Var(&limit, "limit", 50, "Maximum number of workflows to return (1-200)")
	return cmd
}

func newWorkflowShowCmd(rt *cliRuntime) *cobra.Command {
	return &cobra.Command{
		Use:   "show <wf_id>",
		Short: "Show a single workflow definition and runtime state (including last_run_at)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello workflow show <wf_id> [--json|--text]"
			wfID := strings.TrimSpace(args[0])
			if wfID == "" {
				return rt.failValidation("wf_id must not be empty.", hint)
			}
			client, useBridge, err := resolveWorkflowClient(cmd, rt, hint)
			if err != nil {
				return err
			}
			var wf *api.WorkflowExactView
			if useBridge {
				wf, err = client.InternalGetWorkflowExact(cmd.Context(), wfID)
			} else {
				wf, err = client.GetWorkflowExact(cmd.Context(), wfID)
			}
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.writeJSONOK(wf)
			}
			return renderWorkflowDetailText(rt, wf)
		},
	}
}

func newWorkflowRunCmd(rt *cliRuntime) *cobra.Command {
	var (
		overridePrompt     string
		overridePromptFile string
		eventPayloadJSON   string
	)
	cmd := &cobra.Command{
		Use:   "run <wf_id>",
		Short: "Manually trigger an on-demand workflow run immediately (uses the same execution pipeline)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello workflow run <wf_id> [--override-prompt '...'] [--event-payload-json '{...}'] [--json|--text]"
			wfID := strings.TrimSpace(args[0])
			if wfID == "" {
				return rt.failValidation("wf_id must not be empty.", hint)
			}
			body := make(map[string]any)
			promptText, hasPrompt, err := resolveWorkflowTextInput(cmd, "override-prompt", overridePrompt, "override-prompt-file", overridePromptFile)
			if err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if hasPrompt {
				if strings.TrimSpace(promptText) == "" {
					return rt.failValidation("--override-prompt must not be empty.", hint)
				}
				body["override_prompt"] = promptText
			}
			if strings.TrimSpace(eventPayloadJSON) != "" {
				obj, parseErr := parseWorkflowJSONObjectMap(eventPayloadJSON, "--event-payload-json")
				if parseErr != nil {
					return rt.failValidation(parseErr.Error(), hint)
				}
				body["event_payload"] = obj
			}
			client, useBridge, err := resolveWorkflowClient(cmd, rt, hint)
			if err != nil {
				return err
			}
			var resp *api.WorkflowTriggerExactResponse
			if useBridge {
				resp, err = client.InternalRunWorkflowExact(cmd.Context(), wfID, body)
			} else {
				resp, err = client.RunWorkflowExact(cmd.Context(), wfID, body)
			}
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.writeJSONOK(resp)
			}
			return renderWorkflowTriggerText(rt, resp)
		},
	}
	cmd.Flags().StringVar(&overridePrompt, "override-prompt", "", "Optional one-time prompt override")
	cmd.Flags().StringVar(&overridePromptFile, "override-prompt-file", "", "Path to a local file containing a one-time prompt override")
	cmd.Flags().StringVar(&eventPayloadJSON, "event-payload-json", "", "Optional JSON object event payload for manual testing")
	return cmd
}

func newWorkflowRunsCmd(rt *cliRuntime) *cobra.Command {
	var (
		cursor string
		limit  int32
	)
	cmd := &cobra.Command{
		Use:   "runs <wf_id>",
		Short: "List execution runs for a workflow (with delivery_reason and output_preview)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello workflow runs <wf_id> [--limit 50] [--cursor <cursor>] [--json|--text]"
			wfID := strings.TrimSpace(args[0])
			if wfID == "" {
				return rt.failValidation("wf_id must not be empty.", hint)
			}
			if limit < 1 || limit > 200 {
				return rt.failValidation("--limit must be between 1 and 200.", hint)
			}
			client, useBridge, err := resolveWorkflowClient(cmd, rt, hint)
			if err != nil {
				return err
			}
			var page *api.WorkflowRunPageExact
			if useBridge {
				page, err = client.InternalListWorkflowRunsExact(cmd.Context(), wfID, cursor, limit)
			} else {
				page, err = client.ListWorkflowRunsExact(cmd.Context(), wfID, cursor, limit)
			}
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.writeJSONOK(page)
			}
			return renderWorkflowRunsText(rt, page)
		},
	}
	cmd.Flags().StringVar(&cursor, "cursor", "", "Pagination cursor from previous response")
	cmd.Flags().Int32Var(&limit, "limit", 50, "Maximum runs to return (1-200)")
	return cmd
}

func newWorkflowRunShowCmd(rt *cliRuntime) *cobra.Command {
	return &cobra.Command{
		Use:   "run-show <wf_id> <wfr_id>",
		Short: "Show full execution detail for a single workflow run (including redacted output_summary)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello workflow run-show <wf_id> <wfr_id> [--json|--text]"
			wfID := strings.TrimSpace(args[0])
			wfrID := strings.TrimSpace(args[1])
			if wfID == "" || wfrID == "" {
				return rt.failValidation("Both wf_id and wfr_id must not be empty.", hint)
			}
			client, useBridge, err := resolveWorkflowClient(cmd, rt, hint)
			if err != nil {
				return err
			}
			var run *api.WorkflowRunExactView
			if useBridge {
				run, err = client.InternalGetWorkflowRunExact(cmd.Context(), wfID, wfrID)
			} else {
				run, err = client.GetWorkflowRunExact(cmd.Context(), wfID, wfrID)
			}
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.writeJSONOK(run)
			}
			return renderWorkflowRunDetailText(rt, run)
		},
	}
}

func newWorkflowConstraintsCmd(rt *cliRuntime) *cobra.Command {
	var (
		harnessID string
		botID     string
	)
	cmd := &cobra.Command{
		Use:   "constraints",
		Short: "Inspect live harness auth modes, 900s safety guardrails, and allowed workflow enums",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello workflow constraints [--harness-id native|claude|codex|agy] [--bot-id <bot_id>] [--json|--text]"
			client, useBridge, err := resolveWorkflowClient(cmd, rt, hint)
			if err != nil {
				return err
			}
			var resp *api.WorkflowConstraintsExactResponse
			if useBridge {
				resp, err = client.InternalGetWorkflowConstraintsExact(cmd.Context(), harnessID, botID)
			} else {
				resp, err = client.GetWorkflowConstraintsExact(cmd.Context(), harnessID, botID)
			}
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.writeJSONOK(resp)
			}
			return renderWorkflowConstraintsText(rt, resp)
		},
	}
	cmd.Flags().StringVar(&harnessID, "harness-id", "", "Filter to a specific harness: native|claude|codex|agy")
	cmd.Flags().StringVar(&botID, "bot-id", "", "Resolve constraints for a specific Bot's default harness")
	return cmd
}

func newWorkflowDeleteCmd(rt *cliRuntime) *cobra.Command {
	return &cobra.Command{
		Use:   "delete <wf_id>",
		Short: "Delete a workflow definition",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello workflow delete <wf_id> [--json|--text]"
			wfID := strings.TrimSpace(args[0])
			if wfID == "" {
				return rt.failValidation("wf_id must not be empty.", hint)
			}
			client, useBridge, err := resolveWorkflowClient(cmd, rt, hint)
			if err != nil {
				return err
			}
			if useBridge {
				err = client.InternalDeleteWorkflowExact(cmd.Context(), wfID)
			} else {
				err = client.DeleteWorkflowExact(cmd.Context(), wfID)
			}
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.writeJSONOK(map[string]any{
					"deleted":     true,
					"workflow_id": wfID,
				})
			}
			return rt.printer().WriteKV([][2]string{
				{"DELETED", "true"},
				{"WORKFLOW_ID", wfID},
			})
		},
	}
}

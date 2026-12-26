package commands

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
)

func newWorkflowCmd(rt *cliRuntime) *cobra.Command {
	wfCmd := &cobra.Command{
		Use:   "workflow",
		Short: "Create, inspect, trigger, and manage automated workflows",
		Long: "Manage Ello scheduled (cron/interval), event-driven, and manual workflows over /v1/workflows.\n" +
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
			const hint = "ello workflow list [--bot-id <id>] [--enabled-only] [--trigger-kind cron|interval|event|manual] [--limit 50] [--cursor <c>] [--fields <cols>]"
			if limit < 1 || limit > 200 {
				return rt.failValidation("--limit must be between 1 and 200.", hint)
			}
			if err := validateOptionalResourceID(botID, "--bot-id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateNoControlChars(triggerKind, "--trigger-kind"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateNoControlChars(cursor, "--cursor"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}

			client, _, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			page, err := client.ListWorkflowsExact(cmd.Context(), strings.TrimSpace(botID), strings.TrimSpace(triggerKind), cursor, enabledOnly, limit)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if page.Items == nil {
				page.Items = []api.WorkflowExactView{}
			}
			nextCursor := ""
			nextCmd := ""
			if page.NextCursor != nil && strings.TrimSpace(*page.NextCursor) != "" {
				nextCursor = strings.TrimSpace(*page.NextCursor)
				nextCmd = fmt.Sprintf("ello workflow list --limit %d --cursor %s", limit, nextCursor)
			}
			return rt.writeResult(cmd, page, resultOptions{
				NextCursor:  nextCursor,
				NextCommand: nextCmd,
			})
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
		Short: "Show a single workflow definition and runtime state",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello workflow show <wf_id> [--fields <cols>]"
			wfID := strings.TrimSpace(args[0])
			if err := validateResourceID(wfID, "wf_id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			client, _, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			wf, err := client.GetWorkflowExact(cmd.Context(), wfID)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, wf)
		},
	}
}

func newWorkflowRunCmd(rt *cliRuntime) *cobra.Command {
	var (
		overridePrompt     string
		overridePromptFile string
		eventPayloadJSON   string
		idempotencyKey     string
	)
	cmd := &cobra.Command{
		Use:   "run <wf_id>",
		Short: "Manually trigger an on-demand workflow run immediately",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello workflow run <wf_id> [--override-prompt '...'] [--event-payload-json '{...}'] [--idempotency-key <k>] [--dry-run]"
			wfID := strings.TrimSpace(args[0])
			if err := validateResourceID(wfID, "wf_id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateIdempotencyKey(idempotencyKey); err != nil {
				return rt.failValidation(err.Error(), hint)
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
				if err := validateTextInput(promptText, "--override-prompt"); err != nil {
					return rt.failValidation(err.Error(), hint)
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
			if rt.isDryRun() {
				var hdrs map[string]string
				if strings.TrimSpace(idempotencyKey) != "" {
					hdrs = map[string]string{"Idempotency-Key": strings.TrimSpace(idempotencyKey)}
				}
				return rt.emitDryRun(cmd, "POST", "/v1/workflows/"+wfID+"/run", nil, hdrs, body)
			}

			client, _, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.WithIdempotencyKey(idempotencyKey).RunWorkflowExact(cmd.Context(), wfID, body)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, resp)
		},
	}
	cmd.Flags().StringVar(&overridePrompt, "override-prompt", "", "Optional one-time prompt override")
	cmd.Flags().StringVar(&overridePromptFile, "override-prompt-file", "", "Path to a local file containing a one-time prompt override")
	cmd.Flags().StringVar(&eventPayloadJSON, "event-payload-json", "", "Optional JSON object event payload for manual testing")
	cmd.Flags().StringVar(&idempotencyKey, "idempotency-key", "", "Idempotency-Key header for safe retries")
	return cmd
}

func newWorkflowRunsCmd(rt *cliRuntime) *cobra.Command {
	var (
		cursor string
		limit  int32
	)
	cmd := &cobra.Command{
		Use:   "runs <wf_id>",
		Short: "List execution runs for a workflow",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello workflow runs <wf_id> [--limit 50] [--cursor <c>] [--fields <cols>]"
			wfID := strings.TrimSpace(args[0])
			if err := validateResourceID(wfID, "wf_id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if limit < 1 || limit > 200 {
				return rt.failValidation("--limit must be between 1 and 200.", hint)
			}
			if err := validateNoControlChars(cursor, "--cursor"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			client, _, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			page, err := client.ListWorkflowRunsExact(cmd.Context(), wfID, cursor, limit)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if page.Items == nil {
				page.Items = []api.WorkflowRunExactView{}
			}
			nextCursor := ""
			nextCmd := ""
			if page.NextCursor != nil && strings.TrimSpace(*page.NextCursor) != "" {
				nextCursor = strings.TrimSpace(*page.NextCursor)
				nextCmd = fmt.Sprintf("ello workflow runs %s --limit %d --cursor %s", wfID, limit, nextCursor)
			}
			return rt.writeResult(cmd, page, resultOptions{
				NextCursor:  nextCursor,
				NextCommand: nextCmd,
			})
		},
	}
	cmd.Flags().StringVar(&cursor, "cursor", "", "Pagination cursor from previous response")
	cmd.Flags().Int32Var(&limit, "limit", 50, "Maximum runs to return (1-200)")
	return cmd
}

func newWorkflowRunShowCmd(rt *cliRuntime) *cobra.Command {
	return &cobra.Command{
		Use:   "run-show <wf_id> <wfr_id>",
		Short: "Show full execution detail for a single workflow run",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello workflow run-show <wf_id> <wfr_id> [--fields <cols>]"
			wfID := strings.TrimSpace(args[0])
			wfrID := strings.TrimSpace(args[1])
			if err := validateResourceID(wfID, "wf_id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateResourceID(wfrID, "wfr_id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			client, _, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			run, err := client.GetWorkflowRunExact(cmd.Context(), wfID, wfrID)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, run)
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
		Short: "Inspect live harness auth modes, cadence guardrails, and allowed workflow enums",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello workflow constraints [--harness-id native|claude|codex|agy] [--bot-id <bot_id>] [--fields <cols>]"
			if err := validateNoControlChars(harnessID, "--harness-id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateOptionalResourceID(botID, "--bot-id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			client, _, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.GetWorkflowConstraintsExact(cmd.Context(), strings.TrimSpace(harnessID), strings.TrimSpace(botID))
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, resp)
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
			const hint = "ello workflow delete <wf_id> [--dry-run]"
			wfID := strings.TrimSpace(args[0])
			if err := validateResourceID(wfID, "wf_id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if rt.isDryRun() {
				return rt.emitDryRun(cmd, "DELETE", "/v1/workflows/"+wfID, nil, nil, nil)
			}
			client, _, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			if err := client.DeleteWorkflowExact(cmd.Context(), wfID); err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, map[string]any{
				"ok":          true,
				"deleted":     true,
				"workflow_id": wfID,
			})
		},
	}
}

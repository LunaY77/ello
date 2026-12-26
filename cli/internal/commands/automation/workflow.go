package automation

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
	"github.com/LunaY77/ello/cli/internal/clictx"
)

func newWorkflowCmd(rt *clictx.Runtime) *cobra.Command {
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
		newWorkflowToggleCmd(rt, true),
		newWorkflowToggleCmd(rt, false),
		newWorkflowRunCmd(rt),
		newWorkflowRunsCmd(rt),
		newWorkflowRunShowCmd(rt),
		newWorkflowConstraintsCmd(rt),
		newWorkflowDeleteCmd(rt),
	)
	return wfCmd
}

func newWorkflowListCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		botID       string
		enabledOnly bool
		triggerKind string
		pag         clictx.PaginationFlags
	)
	const hint = "ello workflow list [--bot-id <id>] [--enabled-only] [--trigger-kind cron|interval|event|manual] [--limit 50] [--cursor <c>] [--fields <cols>]"
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List workflows with optional Bot, enabled, or trigger-kind filters",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			rules := append(clictx.ValidatePagination(&pag, 200),
				clictx.OptionalResourceID("--bot-id", botID),
				clictx.NoControl("--trigger-kind", triggerKind),
			)
			if err := clictx.Check(rules...); err != nil {
				return err
			}
			client, _, err := rt.V1Client(cmd, hint)
			if err != nil {
				return err
			}
			page, err := client.ListWorkflows(cmd.Context(), &api.ListWorkflowsRequest{
				BotId:       strings.TrimSpace(botID),
				EnabledOnly: enabledOnly,
				TriggerKind: strings.TrimSpace(triggerKind),
				Cursor:      pag.Cursor,
				Limit:       pag.Limit,
			})
			if err != nil {
				return clictx.APIErr(err)
			}
			return rt.WriteResult(cmd, page, clictx.NextPageOptions("ello workflow list", page.NextCursor, pag.Limit))
		}),
	}
	cmd.Flags().StringVar(&botID, "bot-id", "", "Filter by owning Bot ID")
	cmd.Flags().BoolVar(&enabledOnly, "enabled-only", false, "Return only enabled workflows")
	cmd.Flags().StringVar(&triggerKind, "trigger-kind", "", "Filter by trigger kind: cron|interval|event|manual")
	clictx.BindPaginationFlags(cmd, &pag, 50, "Maximum number of workflows to return (1-200)")
	return cmd
}

func newWorkflowShowCmd(rt *clictx.Runtime) *cobra.Command {
	const hint = "ello workflow show <wf_id> [--fields <cols>]"
	return &cobra.Command{
		Use:   "show <wf_id>",
		Short: "Show a single workflow definition and runtime state",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			wfID := strings.TrimSpace(args[0])
			if err := clictx.Check(clictx.ResourceID("wf_id", wfID)); err != nil {
				return err
			}
			client, _, err := rt.V1Client(cmd, hint)
			if err != nil {
				return err
			}
			wf, err := client.GetWorkflow(cmd.Context(), &api.GetWorkflowRequest{WfId: wfID})
			if err != nil {
				return clictx.APIErr(err)
			}
			return rt.WriteResult(cmd, wf)
		}),
	}
}

type workflowCreateFlags struct {
	name              string
	botID             string
	projectID         string
	worktreeID        string
	triggerKind       string
	scheduleExpr      string
	scheduleAlias     string
	timezone          string
	overlapPolicy     string
	precheckCmd       string
	precheckTimeoutS  int64
	prompt            string
	promptFile        string
	deliveryPolicy    string
	targetConnectorID string
	targetPeerID      string
	enabled           bool
	once              bool
	deadlineAt        string
	workItemID        string
	eventFilterJSON   string
	idempotencyKey    string
}

func newWorkflowCreateCmd(rt *clictx.Runtime) *cobra.Command {
	f := &workflowCreateFlags{
		timezone:         "UTC",
		overlapPolicy:    "skip",
		deliveryPolicy:   "on_non_empty",
		precheckTimeoutS: 15,
		enabled:          true,
	}
	const hint = "ello workflow create --name '<name>' [--bot-id <bot_id>] --trigger-kind cron|interval|event|manual [--schedule-expr '<expr>'] --prompt '<text>' [--dry-run]"
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create a cron, interval, event, or manual workflow",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			return runWorkflowCreate(cmd, rt, f, hint)
		}),
	}
	cmd.Flags().StringVar(&f.name, "name", "", "Workflow name (1-120 chars, required)")
	cmd.Flags().StringVar(&f.botID, "bot-id", "", "Owning Bot ID (optional in Agent Run; required on standalone host)")
	cmd.Flags().StringVar(&f.projectID, "project-id", "", "Optional Project ID")
	cmd.Flags().StringVar(&f.worktreeID, "worktree-id", "", "Optional Worktree ID")
	cmd.Flags().StringVar(&f.triggerKind, "trigger-kind", "", "Trigger kind: cron|interval|event|manual (required)")
	cmd.Flags().StringVar(&f.scheduleExpr, "schedule-expr", "", "Schedule expression (5-field cron, interval like 15m, or event pattern)")
	cmd.Flags().StringVar(&f.scheduleAlias, "schedule", "", "Alias for --schedule-expr")
	cmd.Flags().StringVar(&f.timezone, "timezone", f.timezone, "IANA timezone name (e.g. UTC, Asia/Shanghai)")
	cmd.Flags().StringVar(&f.overlapPolicy, "overlap-policy", f.overlapPolicy, "Overlap policy: skip|queue|parallel")
	cmd.Flags().StringVar(&f.precheckCmd, "precheck-cmd", "", "Optional shell-free pure-argv precheck pipeline")
	cmd.Flags().Int64Var(&f.precheckTimeoutS, "precheck-timeout", f.precheckTimeoutS, "Precheck timeout in seconds (1-300)")
	cmd.Flags().StringVar(&f.prompt, "prompt", "", "Workflow prompt text (required unless --prompt-file is set)")
	cmd.Flags().StringVar(&f.promptFile, "prompt-file", "", "Path to a local file containing the workflow prompt")
	cmd.Flags().StringVar(&f.deliveryPolicy, "delivery-policy", f.deliveryPolicy, "Outbound connector delivery policy: always|on_non_empty|on_alert|never")
	cmd.Flags().StringVar(&f.targetConnectorID, "target-connector-id", "", "Optional outbound connector ID")
	cmd.Flags().StringVar(&f.targetPeerID, "target-peer-id", "", "Optional outbound connector peer/chat ID")
	cmd.Flags().BoolVar(&f.enabled, "enabled", f.enabled, "Whether workflow scheduling/event matching is enabled")
	cmd.Flags().BoolVar(&f.once, "once", false, "Run at most once and auto-disable atomically")
	cmd.Flags().StringVar(&f.deadlineAt, "deadline-at", "", "Optional RFC3339 deadline timestamp for once workflows")
	cmd.Flags().StringVar(&f.workItemID, "work-item-id", "", "Optional associated Work Item ID")
	cmd.Flags().StringVar(&f.eventFilterJSON, "event-filter-json", "", "Optional JSON object filter for event workflows")
	cmd.Flags().StringVar(&f.idempotencyKey, "idempotency-key", "", "Idempotency-Key header for safe retries")
	return cmd
}

func runWorkflowCreate(cmd *cobra.Command, rt *clictx.Runtime, f *workflowCreateFlags, hint string) error {
	isAgentRun := rt.IsAgentRunEnv(cmd)
	if err := clictx.Check(
		clictx.Required("Option '--name'", f.name),
		clictx.NoControl("--name", f.name),
		clictx.When(!isAgentRun, clictx.Required("Option '--bot-id'", f.botID)),
		clictx.OptionalResourceID("--bot-id", f.botID),
		clictx.OptionalResourceID("--project-id", f.projectID),
		clictx.OptionalResourceID("--worktree-id", f.worktreeID),
		clictx.OptionalResourceID("--work-item-id", f.workItemID),
		clictx.IdempotencyKey(f.idempotencyKey),
		clictx.Reject(strings.TrimSpace(f.triggerKind) == "", "Option '--trigger-kind' is required (allowed: cron|interval|event|manual)."),
	); err != nil {
		return err
	}

	promptText, hasPrompt, err := clictx.ResolveTextOrFile(cmd, "prompt", f.prompt, "prompt-file", f.promptFile, clictx.MaxLocalFileBytes)
	if err != nil {
		return clictx.ValidationErr(err.Error())
	}
	if err := clictx.Check(
		clictx.Reject(!hasPrompt || strings.TrimSpace(promptText) == "", "Either --prompt or --prompt-file is required and must not be empty."),
		clictx.TextInput("--prompt", promptText),
	); err != nil {
		return err
	}
	schedExpr, hasSched, err := resolveScheduleFlagPair(cmd, f.scheduleExpr, f.scheduleAlias)
	if err != nil {
		return clictx.ValidationErr(err.Error())
	}
	eventFilter, err := clictx.ParseJSONObjectMap(f.eventFilterJSON, "--event-filter-json")
	if err != nil {
		return clictx.ValidationErr(err.Error())
	}

	body := map[string]any{
		"name":            strings.TrimSpace(f.name),
		"trigger_kind":    strings.TrimSpace(f.triggerKind),
		"timezone":        strings.TrimSpace(f.timezone),
		"overlap_policy":  strings.TrimSpace(f.overlapPolicy),
		"prompt":          promptText,
		"delivery_policy": strings.TrimSpace(f.deliveryPolicy),
		"enabled":         f.enabled,
	}
	setOptionalString(body, "bot_id", f.botID)
	if hasSched {
		body["schedule_expr"] = schedExpr
	}
	setOptionalString(body, "project_id", f.projectID)
	setOptionalString(body, "worktree_id", f.worktreeID)
	setOptionalString(body, "precheck_cmd", f.precheckCmd)
	if cmd.Flags().Changed("precheck-timeout") {
		body["precheck_timeout_s"] = f.precheckTimeoutS
	}
	setOptionalString(body, "target_connector_id", f.targetConnectorID)
	setOptionalString(body, "target_peer_id", f.targetPeerID)
	if f.once {
		body["once"] = true
	}
	setOptionalString(body, "deadline_at", f.deadlineAt)
	setOptionalString(body, "work_item_id", f.workItemID)
	if eventFilter != nil {
		body["event_filter"] = eventFilter
	}

	return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
		Method:         http.MethodPost,
		Path:           "/v1/workflows",
		IdempotencyKey: f.idempotencyKey,
		Body:           body,
	}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
		return client.CreateWorkflowMap(cmd.Context(), body)
	})
}

type workflowUpdateFlags struct {
	expectedRevision       int64
	name                   string
	projectID              string
	clearProjectID         bool
	worktreeID             string
	clearWorktreeID        bool
	triggerKind            string
	scheduleExpr           string
	scheduleAlias          string
	clearScheduleExpr      bool
	timezone               string
	overlapPolicy          string
	precheckCmd            string
	clearPrecheckCmd       bool
	precheckTimeoutS       int64
	prompt                 string
	promptFile             string
	deliveryPolicy         string
	targetConnectorID      string
	clearTargetConnectorID bool
	targetPeerID           string
	clearTargetPeerID      bool
	enabled                bool
}

func newWorkflowUpdateCmd(rt *clictx.Runtime) *cobra.Command {
	f := &workflowUpdateFlags{}
	const hint = "ello workflow update <wf_id> [--name '...'] [--trigger-kind ...] [--schedule-expr '...'] [--prompt '...'] [--enabled=true|false] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "update <wf_id>",
		Short: "Update a workflow definition (auto-fetches expected_revision if omitted)",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			wfID := strings.TrimSpace(args[0])
			if err := clictx.Check(
				clictx.ResourceID("wf_id", wfID),
				clictx.Reject(cmd.Flags().Changed("expected-revision") && f.expectedRevision < 1, "--expected-revision must be >= 1."),
			); err != nil {
				return err
			}
			patch, err := buildWorkflowPatchBody(cmd, f)
			if err != nil {
				return clictx.ValidationErr(err.Error())
			}
			if len(patch) == 0 {
				return clictx.ValidationErr("Provide at least one workflow field to update.")
			}
			if f.expectedRevision >= 1 {
				patch["expected_revision"] = f.expectedRevision
			}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method: http.MethodPatch,
				Path:   "/v1/workflows/" + wfID,
				Body:   patch,
			}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
				rev, revErr := resolveWorkflowRevision(cmd, client, wfID, f.expectedRevision)
				if revErr != nil {
					return nil, revErr
				}
				patch["expected_revision"] = rev
				return client.UpdateWorkflowPatch(cmd.Context(), wfID, patch)
			})
		}),
	}
	cmd.Flags().Int64Var(&f.expectedRevision, "expected-revision", 0, "Optimistic lock revision (auto-fetched if omitted)")
	cmd.Flags().StringVar(&f.name, "name", "", "Updated workflow name")
	cmd.Flags().StringVar(&f.projectID, "project-id", "", "Updated Project ID")
	cmd.Flags().BoolVar(&f.clearProjectID, "clear-project-id", false, "Clear project_id to null")
	cmd.Flags().StringVar(&f.worktreeID, "worktree-id", "", "Updated Worktree ID")
	cmd.Flags().BoolVar(&f.clearWorktreeID, "clear-worktree-id", false, "Clear worktree_id to null")
	cmd.Flags().StringVar(&f.triggerKind, "trigger-kind", "", "Updated trigger kind: cron|interval|event|manual")
	cmd.Flags().StringVar(&f.scheduleExpr, "schedule-expr", "", "Updated schedule expression")
	cmd.Flags().StringVar(&f.scheduleAlias, "schedule", "", "Alias for --schedule-expr")
	cmd.Flags().BoolVar(&f.clearScheduleExpr, "clear-schedule-expr", false, "Clear schedule_expr to null")
	cmd.Flags().StringVar(&f.timezone, "timezone", "", "Updated IANA timezone")
	cmd.Flags().StringVar(&f.overlapPolicy, "overlap-policy", "", "Updated overlap policy: skip|queue|parallel")
	cmd.Flags().StringVar(&f.precheckCmd, "precheck-cmd", "", "Updated precheck command")
	cmd.Flags().BoolVar(&f.clearPrecheckCmd, "clear-precheck-cmd", false, "Clear precheck_cmd to null")
	cmd.Flags().Int64Var(&f.precheckTimeoutS, "precheck-timeout", 0, "Updated precheck timeout in seconds (1-300)")
	cmd.Flags().StringVar(&f.prompt, "prompt", "", "Updated prompt text")
	cmd.Flags().StringVar(&f.promptFile, "prompt-file", "", "Path to file containing updated prompt")
	cmd.Flags().StringVar(&f.deliveryPolicy, "delivery-policy", "", "Updated delivery policy: always|on_non_empty|on_alert|never")
	cmd.Flags().StringVar(&f.targetConnectorID, "target-connector-id", "", "Updated target connector ID")
	cmd.Flags().BoolVar(&f.clearTargetConnectorID, "clear-target-connector-id", false, "Clear target_connector_id to null")
	cmd.Flags().StringVar(&f.targetPeerID, "target-peer-id", "", "Updated target peer ID")
	cmd.Flags().BoolVar(&f.clearTargetPeerID, "clear-target-peer-id", false, "Clear target_peer_id to null")
	cmd.Flags().BoolVar(&f.enabled, "enabled", false, "Enable or disable the workflow (--enabled=true|false)")
	return cmd
}

func newWorkflowToggleCmd(rt *clictx.Runtime, enable bool) *cobra.Command {
	var expectedRevision int64
	verb := "enable"
	desc := "Enable a workflow for scheduled or event-driven execution"
	if !enable {
		verb = "disable"
		desc = "Disable a workflow so scheduled and event triggers pause"
	}
	hint := fmt.Sprintf("ello workflow %s <wf_id> [--expected-revision <rev>] [--dry-run]", verb)
	cmd := &cobra.Command{
		Use:   verb + " <wf_id>",
		Short: desc,
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			wfID := strings.TrimSpace(args[0])
			if err := clictx.Check(
				clictx.ResourceID("wf_id", wfID),
				clictx.Reject(cmd.Flags().Changed("expected-revision") && expectedRevision < 1, "--expected-revision must be >= 1."),
			); err != nil {
				return err
			}
			body := map[string]any{"enabled": enable}
			if expectedRevision >= 1 {
				body["expected_revision"] = expectedRevision
			}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method: http.MethodPatch,
				Path:   "/v1/workflows/" + wfID,
				Body:   body,
			}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
				rev, revErr := resolveWorkflowRevision(cmd, client, wfID, expectedRevision)
				if revErr != nil {
					return nil, revErr
				}
				body["expected_revision"] = rev
				return client.UpdateWorkflowPatch(cmd.Context(), wfID, body)
			})
		}),
	}
	cmd.Flags().Int64Var(&expectedRevision, "expected-revision", 0, "Optimistic lock revision (auto-fetched if omitted)")
	return cmd
}

func newWorkflowRunCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		overridePrompt     string
		overridePromptFile string
		eventPayloadJSON   string
		idempotencyKey     string
	)
	const hint = "ello workflow run <wf_id> [--override-prompt '...'] [--event-payload-json '{...}'] [--idempotency-key <k>] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "run <wf_id>",
		Short: "Manually trigger an on-demand workflow run immediately",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			wfID := strings.TrimSpace(args[0])
			if err := clictx.Check(
				clictx.ResourceID("wf_id", wfID),
				clictx.IdempotencyKey(idempotencyKey),
			); err != nil {
				return err
			}
			promptText, hasPrompt, err := clictx.ResolveTextOrFile(cmd, "override-prompt", overridePrompt, "override-prompt-file", overridePromptFile, clictx.MaxLocalFileBytes)
			if err != nil {
				return clictx.ValidationErr(err.Error())
			}
			if hasPrompt {
				if err := clictx.Check(
					clictx.Reject(strings.TrimSpace(promptText) == "", "--override-prompt must not be empty."),
					clictx.TextInput("--override-prompt", promptText),
				); err != nil {
					return err
				}
			}
			eventPayload, err := clictx.ParseJSONObject(eventPayloadJSON, "--event-payload-json")
			if err != nil {
				return clictx.ValidationErr(err.Error())
			}

			body := make(map[string]any)
			if hasPrompt {
				body["override_prompt"] = promptText
			}
			if len(eventPayload) > 0 {
				body["event_payload"] = eventPayload
			}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method:         http.MethodPost,
				Path:           "/v1/workflows/" + wfID + "/run",
				IdempotencyKey: idempotencyKey,
				Body:           body,
			}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
				return client.RunWorkflowMap(cmd.Context(), wfID, body)
			})
		}),
	}
	cmd.Flags().StringVar(&overridePrompt, "override-prompt", "", "Optional one-time prompt override")
	cmd.Flags().StringVar(&overridePromptFile, "override-prompt-file", "", "Path to a local file containing a one-time prompt override")
	cmd.Flags().StringVar(&eventPayloadJSON, "event-payload-json", "", "Optional JSON object event payload for manual testing")
	cmd.Flags().StringVar(&idempotencyKey, "idempotency-key", "", "Idempotency-Key header for safe retries")
	return cmd
}

func newWorkflowRunsCmd(rt *clictx.Runtime) *cobra.Command {
	var pag clictx.PaginationFlags
	const hint = "ello workflow runs <wf_id> [--limit 50] [--cursor <c>] [--fields <cols>]"
	cmd := &cobra.Command{
		Use:   "runs <wf_id>",
		Short: "List execution runs for a workflow",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			wfID := strings.TrimSpace(args[0])
			rules := append([]clictx.Rule{clictx.ResourceID("wf_id", wfID)}, clictx.ValidatePagination(&pag, 200)...)
			if err := clictx.Check(rules...); err != nil {
				return err
			}
			client, _, err := rt.V1Client(cmd, hint)
			if err != nil {
				return err
			}
			page, err := client.ListWorkflowRunsMap(cmd.Context(), wfID, pag.Cursor, pag.Limit)
			if err != nil {
				return clictx.APIErr(err)
			}
			return rt.WriteResult(cmd, page, clictx.NextPageOptions("ello workflow runs "+wfID, clictx.MapString(page, "next_cursor"), pag.Limit))
		}),
	}
	clictx.BindPaginationFlags(cmd, &pag, 50, "Maximum runs to return (1-200)")
	return cmd
}

func newWorkflowRunShowCmd(rt *clictx.Runtime) *cobra.Command {
	const hint = "ello workflow run-show <wf_id> <wfr_id> [--fields <cols>]"
	return &cobra.Command{
		Use:   "run-show <wf_id> <wfr_id>",
		Short: "Show full execution detail for a single workflow run",
		Args:  cobra.ExactArgs(2),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			wfID := strings.TrimSpace(args[0])
			wfrID := strings.TrimSpace(args[1])
			if err := clictx.Check(
				clictx.ResourceID("wf_id", wfID),
				clictx.ResourceID("wfr_id", wfrID),
			); err != nil {
				return err
			}
			client, _, err := rt.V1Client(cmd, hint)
			if err != nil {
				return err
			}
			run, err := client.GetWorkflowRunMap(cmd.Context(), wfID, wfrID)
			if err != nil {
				return clictx.APIErr(err)
			}
			return rt.WriteResult(cmd, run)
		}),
	}
}

func newWorkflowConstraintsCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		harnessID string
		botID     string
	)
	const hint = "ello workflow constraints [--harness-id native|claude|codex|agy] [--bot-id <bot_id>] [--fields <cols>]"
	cmd := &cobra.Command{
		Use:   "constraints",
		Short: "Inspect live harness auth modes, cadence guardrails, and allowed workflow enums",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			if err := clictx.Check(
				clictx.NoControl("--harness-id", harnessID),
				clictx.OptionalResourceID("--bot-id", botID),
			); err != nil {
				return err
			}
			client, _, err := rt.V1Client(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.GetWorkflowConstraints(cmd.Context(), &api.GetWorkflowConstraintsRequest{
				HarnessId: strings.TrimSpace(harnessID),
				BotId:     strings.TrimSpace(botID),
			})
			if err != nil {
				return clictx.APIErr(err)
			}
			return rt.WriteResult(cmd, resp)
		}),
	}
	cmd.Flags().StringVar(&harnessID, "harness-id", "", "Filter to a specific harness: native|claude|codex|agy")
	cmd.Flags().StringVar(&botID, "bot-id", "", "Resolve constraints for a specific Bot's default harness")
	return cmd
}

func newWorkflowDeleteCmd(rt *clictx.Runtime) *cobra.Command {
	const hint = "ello workflow delete <wf_id> [--dry-run]"
	return &cobra.Command{
		Use:   "delete <wf_id>",
		Short: "Delete a workflow definition",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			wfID := strings.TrimSpace(args[0])
			if err := clictx.Check(clictx.ResourceID("wf_id", wfID)); err != nil {
				return err
			}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method: http.MethodDelete,
				Path:   "/v1/workflows/" + wfID,
			}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
				if _, err := client.DeleteWorkflow(cmd.Context(), &api.DeleteWorkflowRequest{WfId: wfID}); err != nil {
					return nil, err
				}
				return map[string]any{"ok": true, "deleted": true, "workflow_id": wfID}, nil
			})
		}),
	}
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

func resolveWorkflowRevision(cmd *cobra.Command, client *api.Client, wfID string, explicit int64) (int64, error) {
	if cmd.Flags().Changed("expected-revision") {
		return explicit, nil
	}
	wf, err := client.GetWorkflow(cmd.Context(), &api.GetWorkflowRequest{WfId: wfID})
	if err != nil {
		return 0, err
	}
	return wf.Revision, nil
}

func buildWorkflowPatchBody(cmd *cobra.Command, f *workflowUpdateFlags) (map[string]any, error) {
	patch := make(map[string]any)
	if cmd.Flags().Changed("name") {
		if err := clictx.ValidateNoControlChars(f.name, "--name"); err != nil {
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
	promptText, hasPrompt, err := clictx.ResolveTextOrFile(cmd, "prompt", f.prompt, "prompt-file", f.promptFile, clictx.MaxLocalFileBytes)
	if err != nil {
		return nil, err
	}
	if hasPrompt {
		if err := clictx.ValidateTextInput(promptText, "--prompt"); err != nil {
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

func applyNullablePatchField(cmd *cobra.Command, patch map[string]any, valueFlag, clearFlag, jsonKey, value string, clear bool) error {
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

func setOptionalString(body map[string]any, key, val string) {
	if trimmed := strings.TrimSpace(val); trimmed != "" {
		body[key] = trimmed
	}
}

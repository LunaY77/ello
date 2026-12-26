package commands

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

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

func newWorkflowCreateCmd(rt *cliRuntime) *cobra.Command {
	f := &workflowCreateFlags{
		timezone:         "UTC",
		overlapPolicy:    "skip",
		deliveryPolicy:   "on_non_empty",
		precheckTimeoutS: 15,
		enabled:          true,
	}
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create a cron, interval, event, or manual workflow",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runWorkflowCreate(cmd, rt, f)
		},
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

func runWorkflowCreate(cmd *cobra.Command, rt *cliRuntime, f *workflowCreateFlags) error {
	const hint = "ello workflow create --name '<name>' [--bot-id <bot_id>] --trigger-kind cron|interval|event|manual [--schedule-expr '<expr>'] --prompt '<text>' [--dry-run]"
	isAgentRun := rt.isAgentRunEnv(cmd)
	if strings.TrimSpace(f.name) == "" {
		return rt.failValidation("Option '--name' is required and must not be empty.", hint)
	}
	if err := validateNoControlChars(f.name, "--name"); err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	if !isAgentRun && strings.TrimSpace(f.botID) == "" {
		return rt.failValidation("Option '--bot-id' is required and must not be empty.", hint)
	}
	if err := validateOptionalResourceID(f.botID, "--bot-id"); err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	if err := validateOptionalResourceID(f.projectID, "--project-id"); err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	if err := validateOptionalResourceID(f.worktreeID, "--worktree-id"); err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	if err := validateOptionalResourceID(f.workItemID, "--work-item-id"); err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	if err := validateIdempotencyKey(f.idempotencyKey); err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	if strings.TrimSpace(f.triggerKind) == "" {
		return rt.failValidation("Option '--trigger-kind' is required (allowed: cron|interval|event|manual).", hint)
	}
	promptText, hasPrompt, err := resolveWorkflowTextInput(cmd, "prompt", f.prompt, "prompt-file", f.promptFile)
	if err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	if !hasPrompt || strings.TrimSpace(promptText) == "" {
		return rt.failValidation("Either --prompt or --prompt-file is required and must not be empty.", hint)
	}
	if err := validateTextInput(promptText, "--prompt"); err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	schedExpr, hasSched, err := resolveScheduleFlagPair(cmd, f.scheduleExpr, f.scheduleAlias)
	if err != nil {
		return rt.failValidation(err.Error(), hint)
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
	if cleanBotID := strings.TrimSpace(f.botID); cleanBotID != "" {
		body["bot_id"] = cleanBotID
	}
	if hasSched {
		body["schedule_expr"] = schedExpr
	}
	if v := strings.TrimSpace(f.projectID); v != "" {
		body["project_id"] = v
	}
	if v := strings.TrimSpace(f.worktreeID); v != "" {
		body["worktree_id"] = v
	}
	if v := strings.TrimSpace(f.precheckCmd); v != "" {
		body["precheck_cmd"] = v
	}
	if cmd.Flags().Changed("precheck-timeout") {
		body["precheck_timeout_s"] = f.precheckTimeoutS
	}
	if v := strings.TrimSpace(f.targetConnectorID); v != "" {
		body["target_connector_id"] = v
	}
	if v := strings.TrimSpace(f.targetPeerID); v != "" {
		body["target_peer_id"] = v
	}
	if f.once {
		body["once"] = true
	}
	if v := strings.TrimSpace(f.deadlineAt); v != "" {
		body["deadline_at"] = v
	}
	if v := strings.TrimSpace(f.workItemID); v != "" {
		body["work_item_id"] = v
	}
	if strings.TrimSpace(f.eventFilterJSON) != "" {
		obj, parseErr := parseWorkflowJSONObjectMap(f.eventFilterJSON, "--event-filter-json")
		if parseErr != nil {
			return rt.failValidation(parseErr.Error(), hint)
		}
		body["event_filter"] = obj
	}

	if rt.isDryRun() {
		var hdrs map[string]string
		if strings.TrimSpace(f.idempotencyKey) != "" {
			hdrs = map[string]string{"Idempotency-Key": strings.TrimSpace(f.idempotencyKey)}
		}
		return rt.emitDryRun(cmd, "POST", "/v1/workflows", nil, hdrs, body)
	}

	client, _, err := rt.v1Client(cmd, hint)
	if err != nil {
		return err
	}
	wf, err := client.WithIdempotencyKey(f.idempotencyKey).CreateWorkflowExact(cmd.Context(), body)
	if err != nil {
		return rt.failAPI(err, hint)
	}
	return rt.writeResult(cmd, wf)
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

func newWorkflowUpdateCmd(rt *cliRuntime) *cobra.Command {
	f := &workflowUpdateFlags{}
	cmd := &cobra.Command{
		Use:   "update <wf_id>",
		Short: "Update a workflow definition (auto-fetches expected_revision if omitted)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runWorkflowUpdate(cmd, rt, strings.TrimSpace(args[0]), f)
		},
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

func runWorkflowUpdate(cmd *cobra.Command, rt *cliRuntime, wfID string, f *workflowUpdateFlags) error {
	const hint = "ello workflow update <wf_id> [--name '...'] [--trigger-kind ...] [--schedule-expr '...'] [--prompt '...'] [--enabled=true|false] [--dry-run]"
	if err := validateResourceID(wfID, "wf_id"); err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	if cmd.Flags().Changed("expected-revision") && f.expectedRevision < 1 {
		return rt.failValidation("--expected-revision must be >= 1.", hint)
	}
	patch, err := buildWorkflowPatchBody(cmd, f)
	if err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	if len(patch) == 0 {
		return rt.failValidation("Provide at least one workflow field to update.", hint)
	}
	if rt.isDryRun() {
		if f.expectedRevision >= 1 {
			patch["expected_revision"] = f.expectedRevision
		}
		return rt.emitDryRun(cmd, "PATCH", "/v1/workflows/"+wfID, nil, nil, patch)
	}

	client, _, err := rt.v1Client(cmd, hint)
	if err != nil {
		return err
	}
	rev, err := resolveWorkflowRevision(cmd, client, wfID, f.expectedRevision)
	if err != nil {
		return rt.failAPI(err, hint)
	}
	patch["expected_revision"] = rev
	wf, err := client.UpdateWorkflowExact(cmd.Context(), wfID, patch)
	if err != nil {
		return rt.failAPI(err, hint)
	}
	return rt.writeResult(cmd, wf)
}

func newWorkflowEnableCmd(rt *cliRuntime) *cobra.Command {
	return newWorkflowToggleCmd(rt, true)
}

func newWorkflowDisableCmd(rt *cliRuntime) *cobra.Command {
	return newWorkflowToggleCmd(rt, false)
}

func newWorkflowToggleCmd(rt *cliRuntime, enable bool) *cobra.Command {
	var expectedRevision int64
	verb := "enable"
	desc := "Enable a workflow for scheduled or event-driven execution"
	if !enable {
		verb = "disable"
		desc = "Disable a workflow so scheduled and event triggers pause"
	}
	cmd := &cobra.Command{
		Use:   verb + " <wf_id>",
		Short: desc,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			hint := fmt.Sprintf("ello workflow %s <wf_id> [--expected-revision <rev>] [--dry-run]", verb)
			wfID := strings.TrimSpace(args[0])
			if err := validateResourceID(wfID, "wf_id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if cmd.Flags().Changed("expected-revision") && expectedRevision < 1 {
				return rt.failValidation("--expected-revision must be >= 1.", hint)
			}
			body := map[string]any{
				"enabled": enable,
			}
			if rt.isDryRun() {
				if expectedRevision >= 1 {
					body["expected_revision"] = expectedRevision
				}
				return rt.emitDryRun(cmd, "PATCH", "/v1/workflows/"+wfID, nil, nil, body)
			}

			client, _, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			rev, err := resolveWorkflowRevision(cmd, client, wfID, expectedRevision)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			body["expected_revision"] = rev
			wf, err := client.UpdateWorkflowExact(cmd.Context(), wfID, body)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, wf)
		},
	}
	cmd.Flags().Int64Var(&expectedRevision, "expected-revision", 0, "Optimistic lock revision (auto-fetched if omitted)")
	return cmd
}

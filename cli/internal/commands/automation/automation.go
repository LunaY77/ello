package automation

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
	"github.com/LunaY77/ello/cli/internal/clictx"
)

const automationConfigHTTPTimeout = 30 * time.Second

func newAutomationCmd(rt *clictx.Runtime) *cobra.Command {
	autoCmd := &cobra.Command{
		Use:   "automation",
		Short: "Create, inspect, trigger, watch PRs, and manage automations",
		Long: "Manage Ello scheduled (cron/interval), event-driven, manual, and PR-watch automations.\n" +
			"Inspect per-harness cadence guardrails and legal enums first with 'ello automation constraints'.",
	}
	autoCmd.AddCommand(
		newAutomationListCmd(rt),
		newAutomationShowCmd(rt),
		newAutomationCreateCmd(rt),
		newAutomationUpdateCmd(rt),
		newAutomationToggleCmd(rt, true),
		newAutomationToggleCmd(rt, false),
		newAutomationRunCmd(rt),
		newAutomationRunsCmd(rt),
		newAutomationRunShowCmd(rt),
		newAutomationConstraintsCmd(rt),
		newAutomationDeleteCmd(rt),
		newAutomationWatchPRCmd(rt),
		newAutomationUnwatchCmd(rt),
	)
	return autoCmd
}

func newAutomationListCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		botID       string
		enabledOnly bool
		triggerKind string
		pag         clictx.PaginationFlags
	)
	const hint = "ello automation list [--bot-id <id>] [--enabled-only] [--trigger-kind cron|interval|event|manual] [--limit 50] [--cursor <c>] [--fields <cols>]"
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List automations with optional Bot, enabled, or trigger-kind filters",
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
			page, err := client.ListAutomations(cmd.Context(), &api.ListAutomationsRequest{
				BotId:       api.NonEmptyPtr(botID),
				EnabledOnly: enabledOnly,
				TriggerKind: api.NonEmptyPtr(triggerKind),
				Cursor:      pag.Cursor,
				Limit:       api.PositiveInt32Ptr(pag.Limit),
			})
			if err != nil {
				return clictx.APIErr(err)
			}
			return rt.WriteResult(cmd, page, clictx.NextPageOptions("ello automation list", api.DerefStr(page.NextCursor), pag.Limit))
		}),
	}
	cmd.Flags().StringVar(&botID, "bot-id", "", "Filter by owning Bot ID")
	cmd.Flags().BoolVar(&enabledOnly, "enabled-only", false, "Return only enabled automations")
	cmd.Flags().StringVar(&triggerKind, "trigger-kind", "", "Filter by trigger kind: cron|interval|event|manual")
	clictx.BindPaginationFlags(cmd, &pag, 50, "Maximum number of automations to return (1-200)")
	return cmd
}

func newAutomationShowCmd(rt *clictx.Runtime) *cobra.Command {
	const hint = "ello automation show <automation_id> [--fields <cols>]"
	return &cobra.Command{
		Use:   "show <automation_id>",
		Short: "Show a single automation definition and runtime state",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			autoID := strings.TrimSpace(args[0])
			if err := clictx.Check(clictx.ResourceID("automation_id", autoID)); err != nil {
				return err
			}
			client, _, err := rt.V1Client(cmd, hint)
			if err != nil {
				return err
			}
			auto, err := client.GetAutomation(cmd.Context(), &api.GetAutomationRequest{AutomationId: autoID})
			if err != nil {
				return clictx.APIErr(err)
			}
			return rt.WriteResult(cmd, auto)
		}),
	}
}

type automationCreateFlags struct {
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
	skipOnEmptyStdout bool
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

func newAutomationCreateCmd(rt *clictx.Runtime) *cobra.Command {
	f := &automationCreateFlags{
		timezone:          "UTC",
		overlapPolicy:     "skip",
		deliveryPolicy:    "on_non_empty",
		precheckTimeoutS:  15,
		skipOnEmptyStdout: true,
		enabled:           true,
	}
	const hint = "ello automation create --name '<name>' [--bot-id <bot_id>] --trigger-kind cron|interval|event|manual [--schedule-expr '<expr>'] [--precheck-cmd '<cmd>'] [--skip-on-empty-stdout=true|false] --prompt '<text>' [--dry-run]"
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create a cron, interval, event, or manual automation",
		Long: "Create a cron, interval, event, or manual automation.\n" +
			"When --precheck-cmd is configured, runs are skipped by default on non-zero exit code OR empty stdout (--skip-on-empty-stdout=true).",
		Args: cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			return runAutomationCreate(cmd, rt, f, hint)
		}),
	}
	cmd.Flags().StringVar(&f.name, "name", "", "Automation name (1-120 chars, required)")
	cmd.Flags().StringVar(&f.botID, "bot-id", "", "Owning Bot ID (optional in Agent Run; required on standalone host)")
	cmd.Flags().StringVar(&f.projectID, "project-id", "", "Optional Project ID")
	cmd.Flags().StringVar(&f.worktreeID, "worktree-id", "", "Optional Worktree ID")
	cmd.Flags().StringVar(&f.triggerKind, "trigger-kind", "", "Trigger kind: cron|interval|event|manual (required)")
	cmd.Flags().StringVar(&f.scheduleExpr, "schedule-expr", "", "Schedule expression (5-field cron, interval like 15m, or event pattern)")
	cmd.Flags().StringVar(&f.scheduleAlias, "schedule", "", "Alias for --schedule-expr")
	cmd.Flags().StringVar(&f.timezone, "timezone", f.timezone, "IANA timezone name (e.g. UTC, Asia/Shanghai)")
	cmd.Flags().StringVar(&f.overlapPolicy, "overlap-policy", f.overlapPolicy, "Overlap policy: skip|queue|parallel")
	cmd.Flags().StringVar(&f.precheckCmd, "precheck-cmd", "", "Optional shell-free pure-argv precheck pipeline (skips by default on non-zero exit or empty stdout)")
	cmd.Flags().Int64Var(&f.precheckTimeoutS, "precheck-timeout", f.precheckTimeoutS, "Precheck timeout in seconds (1-300)")
	cmd.Flags().BoolVar(&f.skipOnEmptyStdout, "skip-on-empty-stdout", f.skipOnEmptyStdout, "Skip run when precheck exits non-zero or writes empty stdout (default true)")
	cmd.Flags().StringVar(&f.prompt, "prompt", "", "Automation prompt text (required unless --prompt-file is set)")
	cmd.Flags().StringVar(&f.promptFile, "prompt-file", "", "Path to a local file containing the automation prompt")
	cmd.Flags().StringVar(&f.deliveryPolicy, "delivery-policy", f.deliveryPolicy, "Outbound connector delivery policy: always|on_non_empty|on_alert|never")
	cmd.Flags().StringVar(&f.targetConnectorID, "target-connector-id", "", "Optional outbound connector ID")
	cmd.Flags().StringVar(&f.targetPeerID, "target-peer-id", "", "Optional outbound connector peer/chat ID")
	cmd.Flags().BoolVar(&f.enabled, "enabled", f.enabled, "Whether automation scheduling/event matching is enabled")
	cmd.Flags().BoolVar(&f.once, "once", false, "Run at most once and auto-disable atomically")
	cmd.Flags().StringVar(&f.deadlineAt, "deadline-at", "", "Optional RFC3339 deadline timestamp for once automations")
	cmd.Flags().StringVar(&f.workItemID, "work-item-id", "", "Optional associated Work Item ID")
	cmd.Flags().StringVar(&f.eventFilterJSON, "event-filter-json", "", "Optional JSON object filter for event automations")
	cmd.Flags().StringVar(&f.idempotencyKey, "idempotency-key", "", "Idempotency-Key header for safe retries")
	return cmd
}

func runAutomationCreate(cmd *cobra.Command, rt *clictx.Runtime, f *automationCreateFlags, hint string) error {
	isAgentRun := rt.IsAgentRunEnv(cmd)
	if !isAgentRun && strings.TrimSpace(f.botID) == "" {
		return clictx.HostIdentityErr(
			"--bot-id <bot_id>",
			"ello automation create --bot-id <bot_id> --name '<name>' --trigger-kind manual --prompt '<text>'",
		)
	}
	if err := clictx.Check(
		clictx.Required("Option '--name'", f.name),
		clictx.NoControl("--name", f.name),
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
	eventFilter, err := clictx.ParseJSONObject(f.eventFilterJSON, "--event-filter-json")
	if err != nil {
		return clictx.ValidationErr(err.Error())
	}

	req := &api.CreateAutomationRequest{
		Name:              strings.TrimSpace(f.name),
		BotId:             strings.TrimSpace(f.botID),
		ProjectId:         api.NonEmptyPtr(f.projectID),
		WorktreeId:        api.NonEmptyPtr(f.worktreeID),
		TriggerKind:       strings.TrimSpace(f.triggerKind),
		Timezone:          strings.TrimSpace(f.timezone),
		OverlapPolicy:     strings.TrimSpace(f.overlapPolicy),
		PrecheckCmd:       api.NonEmptyPtr(f.precheckCmd),
		SkipOnEmptyStdout: api.Ptr(f.skipOnEmptyStdout),
		Prompt:            promptText,
		DeliveryPolicy:    strings.TrimSpace(f.deliveryPolicy),
		TargetConnectorId: api.NonEmptyPtr(f.targetConnectorID),
		TargetPeerId:      api.NonEmptyPtr(f.targetPeerID),
		Enabled:           api.Ptr(f.enabled),
		EventFilter:       eventFilter,
		Once:              f.once,
		DeadlineAt:        api.NonEmptyPtr(f.deadlineAt),
		WorkItemId:        api.NonEmptyPtr(f.workItemID),
	}
	if hasSched {
		req.ScheduleExpr = api.Ptr(schedExpr)
	}
	if cmd.Flags().Changed("precheck-timeout") {
		req.PrecheckTimeoutS = f.precheckTimeoutS
	}

	return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
		Method:         http.MethodPost,
		Path:           "/v1/automations",
		IdempotencyKey: f.idempotencyKey,
		Body:           req,
		Timeout:        automationConfigHTTPTimeout,
	}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
		return client.CreateAutomation(cmd.Context(), req)
	})
}

type automationUpdateFlags struct {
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
	skipOnEmptyStdout      bool
	prompt                 string
	promptFile             string
	deliveryPolicy         string
	targetConnectorID      string
	clearTargetConnectorID bool
	targetPeerID           string
	clearTargetPeerID      bool
	enabled                bool
}

func newAutomationUpdateCmd(rt *clictx.Runtime) *cobra.Command {
	f := &automationUpdateFlags{}
	const hint = "ello automation update <automation_id> [--name '...'] [--trigger-kind ...] [--schedule-expr '...'] [--precheck-cmd '...'] [--skip-on-empty-stdout=true|false] [--prompt '...'] [--enabled=true|false] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "update <automation_id>",
		Short: "Update an automation definition (auto-fetches expected_revision if omitted)",
		Long: "Update an automation definition (auto-fetches expected_revision if omitted).\n" +
			"By default precheck commands skip runs on non-zero exit code OR empty stdout; override with --skip-on-empty-stdout=false.",
		Args: cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			autoID := strings.TrimSpace(args[0])
			if err := clictx.Check(
				clictx.ResourceID("automation_id", autoID),
				clictx.Reject(cmd.Flags().Changed("expected-revision") && f.expectedRevision < 1, "--expected-revision must be >= 1."),
			); err != nil {
				return err
			}
			patch, err := buildAutomationPatchBody(cmd, f)
			if err != nil {
				return clictx.ValidationErr(err.Error())
			}
			if len(patch) == 0 {
				return clictx.ValidationErr("Provide at least one automation field to update.")
			}
			if f.expectedRevision >= 1 {
				patch["expected_revision"] = f.expectedRevision
			}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method:  http.MethodPatch,
				Path:    "/v1/automations/" + autoID,
				Body:    patch,
				Timeout: automationConfigHTTPTimeout,
			}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
				rev, revErr := resolveAutomationRevision(cmd, client, autoID, f.expectedRevision)
				if revErr != nil {
					return nil, revErr
				}
				patch["expected_revision"] = rev
				return client.UpdateAutomationPatch(cmd.Context(), autoID, patch)
			})
		}),
	}
	cmd.Flags().Int64Var(&f.expectedRevision, "expected-revision", 0, "Optimistic lock revision (auto-fetched if omitted)")
	cmd.Flags().StringVar(&f.name, "name", "", "Updated automation name")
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
	cmd.Flags().BoolVar(&f.skipOnEmptyStdout, "skip-on-empty-stdout", true, "Skip run when precheck exits non-zero or writes empty stdout (--skip-on-empty-stdout=true|false, default true)")
	cmd.Flags().StringVar(&f.prompt, "prompt", "", "Updated prompt text")
	cmd.Flags().StringVar(&f.promptFile, "prompt-file", "", "Path to file containing updated prompt")
	cmd.Flags().StringVar(&f.deliveryPolicy, "delivery-policy", "", "Updated delivery policy: always|on_non_empty|on_alert|never")
	cmd.Flags().StringVar(&f.targetConnectorID, "target-connector-id", "", "Updated target connector ID")
	cmd.Flags().BoolVar(&f.clearTargetConnectorID, "clear-target-connector-id", false, "Clear target_connector_id to null")
	cmd.Flags().StringVar(&f.targetPeerID, "target-peer-id", "", "Updated target peer ID")
	cmd.Flags().BoolVar(&f.clearTargetPeerID, "clear-target-peer-id", false, "Clear target_peer_id to null")
	cmd.Flags().BoolVar(&f.enabled, "enabled", false, "Enable or disable the automation (--enabled=true|false)")
	return cmd
}

func newAutomationToggleCmd(rt *clictx.Runtime, enable bool) *cobra.Command {
	var expectedRevision int64
	verb := "enable"
	desc := "Enable an automation for scheduled or event-driven execution"
	if !enable {
		verb = "disable"
		desc = "Disable an automation so scheduled and event triggers pause"
	}
	hint := fmt.Sprintf("ello automation %s <automation_id> [--expected-revision <rev>] [--dry-run]", verb)
	cmd := &cobra.Command{
		Use:   verb + " <automation_id>",
		Short: desc,
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			autoID := strings.TrimSpace(args[0])
			if err := clictx.Check(
				clictx.ResourceID("automation_id", autoID),
				clictx.Reject(cmd.Flags().Changed("expected-revision") && expectedRevision < 1, "--expected-revision must be >= 1."),
			); err != nil {
				return err
			}
			req := &api.ToggleAutomationRequest{AutomationId: autoID}
			if cmd.Flags().Changed("expected-revision") {
				req.ExpectedRevision = api.Ptr(expectedRevision)
			}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method: http.MethodPost,
				Path:   "/v1/automations/" + autoID + "/" + verb,
				Body:   req,
			}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
				if enable {
					return client.EnableAutomation(cmd.Context(), req)
				}
				return client.DisableAutomation(cmd.Context(), req)
			})
		}),
	}
	cmd.Flags().Int64Var(&expectedRevision, "expected-revision", 0, "Optional optimistic lock revision guard")
	return cmd
}

func newAutomationRunCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		overridePrompt     string
		overridePromptFile string
		eventPayloadJSON   string
		idempotencyKey     string
	)
	const hint = "ello automation run <automation_id> [--override-prompt '...'] [--event-payload-json '{...}'] [--idempotency-key <k>] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "run <automation_id>",
		Short: "Manually trigger an on-demand automation run immediately",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			autoID := strings.TrimSpace(args[0])
			if err := clictx.Check(
				clictx.ResourceID("automation_id", autoID),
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

			req := &api.RunAutomationRequest{
				AutomationId: autoID,
				EventPayload: eventPayload,
			}
			if hasPrompt {
				req.OverridePrompt = api.Ptr(promptText)
			}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method:         http.MethodPost,
				Path:           "/v1/automations/" + autoID + "/run",
				IdempotencyKey: idempotencyKey,
				Body:           req,
				Timeout:        60 * time.Second,
			}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
				return client.RunAutomation(cmd.Context(), req)
			})
		}),
	}
	cmd.Flags().StringVar(&overridePrompt, "override-prompt", "", "Optional one-time prompt override")
	cmd.Flags().StringVar(&overridePromptFile, "override-prompt-file", "", "Path to a local file containing a one-time prompt override")
	cmd.Flags().StringVar(&eventPayloadJSON, "event-payload-json", "", "Optional JSON object event payload for manual testing")
	cmd.Flags().StringVar(&idempotencyKey, "idempotency-key", "", "Idempotency-Key header for safe retries")
	return cmd
}

func newAutomationRunsCmd(rt *clictx.Runtime) *cobra.Command {
	var pag clictx.PaginationFlags
	const hint = "ello automation runs <automation_id> [--limit 50] [--cursor <c>] [--fields <cols>]"
	cmd := &cobra.Command{
		Use:   "runs <automation_id>",
		Short: "List execution runs for an automation",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			autoID := strings.TrimSpace(args[0])
			rules := append([]clictx.Rule{clictx.ResourceID("automation_id", autoID)}, clictx.ValidatePagination(&pag, 200)...)
			if err := clictx.Check(rules...); err != nil {
				return err
			}
			client, _, err := rt.V1Client(cmd, hint)
			if err != nil {
				return err
			}
			page, err := client.ListAutomationRuns(cmd.Context(), &api.ListAutomationRunsRequest{
				AutomationId: autoID,
				Cursor:       pag.Cursor,
				Limit:        api.PositiveInt32Ptr(pag.Limit),
			})
			if err != nil {
				return clictx.APIErr(err)
			}
			return rt.WriteResult(cmd, page, clictx.NextPageOptions("ello automation runs "+autoID, api.DerefStr(page.NextCursor), pag.Limit))
		}),
	}
	clictx.BindPaginationFlags(cmd, &pag, 50, "Maximum runs to return (1-200)")
	return cmd
}

func newAutomationRunShowCmd(rt *clictx.Runtime) *cobra.Command {
	const hint = "ello automation run-show <automation_id> <run_id> [--fields <cols>]"
	return &cobra.Command{
		Use:   "run-show <automation_id> <run_id>",
		Short: "Show full execution detail for a single automation run",
		Args:  cobra.ExactArgs(2),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			autoID := strings.TrimSpace(args[0])
			runID := strings.TrimSpace(args[1])
			if err := clictx.Check(
				clictx.ResourceID("automation_id", autoID),
				clictx.ResourceID("run_id", runID),
			); err != nil {
				return err
			}
			client, _, err := rt.V1Client(cmd, hint)
			if err != nil {
				return err
			}
			run, err := client.GetAutomationRun(cmd.Context(), &api.GetAutomationRunRequest{
				AutomationId: autoID,
				RunId:        runID,
			})
			if err != nil {
				return clictx.APIErr(err)
			}
			return rt.WriteResult(cmd, run)
		}),
	}
}

func newAutomationConstraintsCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		harnessID string
		botID     string
	)
	const hint = "ello automation constraints [--harness-id native|claude|codex|agy] [--bot-id <bot_id>] [--fields <cols>]"
	cmd := &cobra.Command{
		Use:   "constraints",
		Short: "Inspect live harness auth modes, cadence guardrails, and allowed automation enums",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			if err := clictx.Check(
				clictx.NoControl("--harness-id", harnessID),
				clictx.OptionalResourceID("--bot-id", botID),
			); err != nil {
				return err
			}
			client, _, err := rt.V1ClientWithTimeout(cmd, hint, automationConfigHTTPTimeout)
			if err != nil {
				return err
			}
			resp, err := client.GetAutomationConstraints(cmd.Context(), &api.GetAutomationConstraintsRequest{
				HarnessId: api.NonEmptyPtr(harnessID),
				BotId:     api.NonEmptyPtr(botID),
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

func newAutomationDeleteCmd(rt *clictx.Runtime) *cobra.Command {
	const hint = "ello automation delete <automation_id> [--dry-run]"
	return &cobra.Command{
		Use:   "delete <automation_id>",
		Short: "Delete an automation definition",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			autoID := strings.TrimSpace(args[0])
			if err := clictx.Check(clictx.ResourceID("automation_id", autoID)); err != nil {
				return err
			}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method: http.MethodDelete,
				Path:   "/v1/automations/" + autoID,
			}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
				if _, err := client.DeleteAutomation(cmd.Context(), &api.DeleteAutomationRequest{AutomationId: autoID}); err != nil {
					return nil, err
				}
				return map[string]any{"ok": true, "deleted": true, "automation_id": autoID}, nil
			})
		}),
	}
}

func newAutomationWatchPRCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		bot        string
		itemID     string
		duration   string
		maxFix     int
		fixAttempt int
		host       string
		prompt     string
	)
	const hint = "ello automation watch-pr <owner/repo#n> [--bot <bot>] [--item <id>] [--for 2h] [--max-fix 2] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "watch-pr <subject>",
		Short: "Register a one-shot PR watch with bounded auto-fix attempts",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			subject := strings.TrimSpace(args[0])
			if err := clictx.Check(
				clictx.Required("PR subject", subject),
				clictx.NoControl("subject", subject),
				clictx.NoControl("--bot", bot),
				clictx.OptionalResourceID("--item", itemID),
				clictx.NoControl("--host", host),
				clictx.TextInput("--prompt", prompt),
				clictx.IntRange("--max-fix", maxFix, 0, 10),
				clictx.IntRange("--attempt", fixAttempt, 1, 10),
			); err != nil {
				return err
			}
			timeoutSec, err := parseWatchDurationSeconds(duration)
			if err != nil {
				return clictx.ValidationErr(err.Error())
			}
			req := &api.PublicGitHubWatchPRRequest{
				Subject:        subject,
				Bot:            api.NonEmptyPtr(bot),
				ItemId:         api.NonEmptyPtr(itemID),
				TimeoutSeconds: api.Ptr(int32(timeoutSec)),
				MaxFix:         api.Ptr(int32(maxFix)),
				FixAttempt:     api.Ptr(int32(fixAttempt)),
				Host:           api.NonEmptyPtr(host),
				Prompt:         api.NonEmptyPtr(prompt),
			}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method: http.MethodPost,
				Path:   "/v1/github/watch-pr",
				Body:   req,
			}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
				return client.WatchGitHubPR(cmd.Context(), req)
			})
		}),
	}
	cmd.Flags().StringVar(&bot, "bot", "", "Target Bot ID or name to wake")
	cmd.Flags().StringVar(&itemID, "item", "", "Associated WorkItem ID")
	cmd.Flags().StringVar(&duration, "for", "2h", "Fallback watch duration (e.g. 30m, 2h, 1d)")
	cmd.Flags().IntVar(&maxFix, "max-fix", 2, "Maximum automatic fix attempts (0-10)")
	cmd.Flags().IntVar(&fixAttempt, "attempt", 1, "Current fix attempt index (1-10)")
	cmd.Flags().StringVar(&host, "host", "github.com", "GitHub hostname")
	cmd.Flags().StringVar(&prompt, "prompt", "", "Custom wake prompt")
	return cmd
}

func newAutomationUnwatchCmd(rt *clictx.Runtime) *cobra.Command {
	const hint = "ello automation unwatch <wait_id> [--dry-run]"
	return &cobra.Command{
		Use:   "unwatch <wait_id>",
		Short: "Cancel an armed PR watch",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			waitID := strings.TrimSpace(args[0])
			if err := clictx.Check(clictx.ResourceID("wait_id", waitID)); err != nil {
				return err
			}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method: http.MethodDelete,
				Path:   "/v1/github/watch-pr/" + waitID,
			}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
				return client.CancelGitHubWatchPR(cmd.Context(), &api.PublicGitHubCancelWatchPRRequest{WaitId: waitID})
			})
		}),
	}
}

func parseWatchDurationSeconds(raw string) (int, error) {
	s := strings.TrimSpace(strings.ToLower(raw))
	if len(s) < 2 {
		return 0, fmt.Errorf("invalid duration %q (expected e.g. 30s, 30m, 2h, 1d)", raw)
	}
	unit := s[len(s)-1]
	val, err := strconv.Atoi(s[:len(s)-1])
	if err != nil || val <= 0 {
		return 0, fmt.Errorf("invalid duration %q (expected positive integer with s/m/h/d unit)", raw)
	}
	var sec int
	switch unit {
	case 's':
		sec = val
	case 'm':
		sec = val * 60
	case 'h':
		sec = val * 3600
	case 'd':
		sec = val * 86400
	default:
		return 0, fmt.Errorf("unsupported duration unit %q in %q (allowed: s, m, h, d)", string(unit), raw)
	}
	if sec < 1 || sec > 7*86400 {
		return 0, fmt.Errorf("duration %q out of bounds (1s to 7d)", raw)
	}
	return sec, nil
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

func resolveAutomationRevision(cmd *cobra.Command, client *api.Client, autoID string, explicit int64) (int64, error) {
	if cmd.Flags().Changed("expected-revision") {
		return explicit, nil
	}
	auto, err := client.GetAutomation(cmd.Context(), &api.GetAutomationRequest{AutomationId: autoID})
	if err != nil {
		return 0, err
	}
	return auto.Revision, nil
}

func buildAutomationPatchBody(cmd *cobra.Command, f *automationUpdateFlags) (map[string]any, error) {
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
	if cmd.Flags().Changed("skip-on-empty-stdout") {
		patch["skip_on_empty_stdout"] = f.skipOnEmptyStdout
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

package commands

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
)

func newDelegateCmd(rt *cliRuntime) *cobra.Command {
	delegateCmd := &cobra.Command{
		Use:   "delegate",
		Short: "Delegate tasks to peer Bots (start/followup/status/wait/done/cancel)",
	}
	delegateCmd.AddCommand(
		newDelegateStartCmd(rt),
		newDelegateFollowupCmd(rt),
		newDelegateStatusCmd(rt),
		newDelegateWaitCmd(rt),
		newDelegateDoneCmd(rt),
		newDelegateCancelCmd(rt),
	)
	return delegateCmd
}

func newDelegateStartCmd(rt *cliRuntime) *cobra.Command {
	opts := &swarmSpawnOpts{
		titleTemplate: "{item}",
		dispatchRun:   true,
	}
	cmd := &cobra.Command{
		Use:   "start",
		Short: "Start a delegated task on a peer Bot (optional Git worktree & session model override)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runDelegateOrSwarmStart(cmd, rt, opts, "/internal/v1/delegate/start")
		},
	}
	bindStartFlags(cmd, opts)
	return cmd
}

func newDelegateFollowupCmd(rt *cliRuntime) *cobra.Command {
	var (
		taskID      string
		to          string
		instruction string
		fresh       bool
		worktreeID  string
		harnessID   string
		model       string
		thinking    string
		waitTimeout float64
		waitNote    string
		swarmID     string
		dispatchRun bool
	)
	cmd := &cobra.Command{
		Use:   "followup",
		Short: "Continue a delegation on the original session (or start a fresh blank session with --fresh)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello delegate followup --task '<task_id>' [--instruction '<text>'] [--to 'bot:<name>'] [--fresh] [--model '<id>'] [--wait-timeout 600] --json"
			if strings.TrimSpace(taskID) == "" {
				return rt.failValidation("--task is required.", hint)
			}
			if cmd.Flags().Changed("wait-timeout") && (waitTimeout <= 0 || waitTimeout > 86400) {
				return rt.failValidation("--wait-timeout must be between 1 and 86400 seconds.", hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			req := &api.SwarmReassignRequest{
				TaskID:         strings.TrimSpace(taskID),
				To:             strings.TrimSpace(to),
				SwarmID:        strings.TrimSpace(swarmID),
				WorktreeID:     strings.TrimSpace(worktreeID),
				Instruction:    instruction,
				Fresh:          fresh,
				HarnessID:      strings.TrimSpace(harnessID),
				Model:          strings.TrimSpace(model),
				ThinkingEffort: strings.TrimSpace(thinking),
				WaitNote:       strings.TrimSpace(waitNote),
				DispatchRun:    dispatchRun,
			}
			if cmd.Flags().Changed("wait-timeout") {
				tVal := waitTimeout
				req.WaitTimeoutSeconds = &tVal
			}
			resp, err := client.DelegateFollowup(cmd.Context(), req)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return renderSwarmTaskDispatchMutationResult(rt, resp)
		},
	}
	cmd.Flags().StringVar(&taskID, "task", "", "Target task ID (stask_...)")
	cmd.Flags().StringVar(&to, "to", "", "Optional new target Bot (defaults to current assignee)")
	cmd.Flags().StringVar(&instruction, "instruction", "", "Follow-up instruction for the worker")
	cmd.Flags().BoolVar(&fresh, "fresh", false, "Open a brand-new blank session instead of reusing the prior session")
	cmd.Flags().StringVar(&worktreeID, "worktree", "", "Optional worktree ID override")
	cmd.Flags().StringVar(&harnessID, "harness", "", "Optional session-level harness override")
	cmd.Flags().StringVar(&model, "model", "", "Optional session-level model override (validated against configured pool)")
	cmd.Flags().StringVar(&thinking, "thinking", "", "Optional session-level thinking effort override")
	cmd.Flags().Float64Var(&waitTimeout, "wait-timeout", 0, "Arm a persistent one-shot timeout event wait in seconds (1-86400)")
	cmd.Flags().StringVar(&waitNote, "wait-note", "", "Optional note attached to the armed event wait")
	cmd.Flags().StringVar(&swarmID, "swarm-id", "", "Optional coordination scope ID")
	cmd.Flags().BoolVar(&dispatchRun, "dispatch-run", true, "Immediately schedule the worker run")
	return cmd
}

func newDelegateStatusCmd(rt *cliRuntime) *cobra.Command {
	var (
		taskID  string
		swarmID string
		status  string
		limit   int
	)
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Inspect delegated task status, active dispatches, and diagnostics",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello delegate status [--task '<task_id>'] [--status pending|running|blocked|completed|failed|cancelled] [--limit 100] --json"
			if status != "" && !slices.Contains(validSwarmStatuses, status) {
				return rt.failValidation(fmt.Sprintf("Invalid --status %q.", status), hint)
			}
			if limit < 1 || limit > 200 {
				return rt.failValidation("--limit must be between 1 and 200.", hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.DelegateStatus(cmd.Context(), &api.SwarmStatusRequest{
				TaskID:  strings.TrimSpace(taskID),
				SwarmID: strings.TrimSpace(swarmID),
				Status:  status,
				Limit:   limit,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return renderSwarmStatusResult(rt, resp)
		},
	}
	cmd.Flags().StringVar(&taskID, "task", "", "Optional task ID to inspect")
	cmd.Flags().StringVar(&swarmID, "swarm-id", "", "Optional coordination scope ID")
	cmd.Flags().StringVar(&status, "status", "", "Filter tasks by status")
	cmd.Flags().IntVar(&limit, "limit", 100, "Maximum tasks to return (1-200)")
	return cmd
}

func newDelegateWaitCmd(rt *cliRuntime) *cobra.Command {
	var (
		taskID         string
		until          string
		timeoutSeconds float64
		swarmID        string
	)
	cmd := &cobra.Command{
		Use:   "wait",
		Short: "Synchronously wait for a delegated task to settle",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello delegate wait --task '<stask_id>' [--until terminal|actionable] [--timeout 300] --json"
			if strings.TrimSpace(taskID) == "" {
				return rt.failValidation("--task is required.", hint)
			}
			cleanUntil := strings.TrimSpace(until)
			if cleanUntil == "" {
				cleanUntil = "terminal"
			}
			if !slices.Contains(validSwarmWaitUntilModes, cleanUntil) {
				return rt.failValidation(fmt.Sprintf("Invalid --until %q (allowed: terminal, actionable).", cleanUntil), hint)
			}
			if cmd.Flags().Changed("timeout") && (timeoutSeconds <= 0 || timeoutSeconds > 3600) {
				return rt.failValidation("--timeout must be between 1 and 3600 seconds.", hint)
			}
			waitWindow := defaultSwarmWaitSeconds
			if cmd.Flags().Changed("timeout") {
				waitWindow = timeoutSeconds
			}
			httpTimeout := time.Duration(waitWindow*float64(time.Second)) + swarmWaitHTTPTimeoutBuffer
			client, _, err := rt.bridgeClientWithTimeout(cmd, hint, httpTimeout)
			if err != nil {
				return err
			}
			req := &api.SwarmWaitRequest{
				TaskID:  strings.TrimSpace(taskID),
				Until:   cleanUntil,
				SwarmID: strings.TrimSpace(swarmID),
			}
			if cmd.Flags().Changed("timeout") {
				tVal := timeoutSeconds
				req.TimeoutSeconds = &tVal
			}
			resp, err := client.DelegateWait(cmd.Context(), req)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return renderSwarmWaitResult(rt, resp)
		},
	}
	cmd.Flags().StringVar(&taskID, "task", "", "Target task ID (stask_...)")
	cmd.Flags().StringVar(&until, "until", "terminal", "Target state condition: terminal|actionable")
	cmd.Flags().Float64Var(&timeoutSeconds, "timeout", defaultSwarmWaitSeconds, "Wait timeout in seconds (1-3600)")
	cmd.Flags().StringVar(&swarmID, "swarm-id", "", "Optional coordination scope ID")
	return cmd
}

func newDelegateDoneCmd(rt *cliRuntime) *cobra.Command {
	var (
		taskID     string
		dispatchID string
		status     string
		summary    string
		artifacts  []string
		resultJSON string
		swarmID    string
	)
	cmd := &cobra.Command{
		Use:   "done",
		Short: "Report completion, progress, or failure for a delegated task",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello delegate done --task '<task_id>' [--summary '<text>'] [--artifact 'file:items/wi_1/artifacts/report.md:Report'] [--status completed|failed|blocked|running] --json"
			if strings.TrimSpace(taskID) == "" {
				return rt.failValidation("--task is required.", hint)
			}
			if !slices.Contains(validSwarmCompleteStatuses, status) {
				return rt.failValidation(fmt.Sprintf("Invalid --status %q (allowed: completed, failed, blocked, running).", status), hint)
			}
			parsedResult, err := parseJSONObjectOption(resultJSON, "--result-json")
			if err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			parsedArtifacts, err := parseArtifactFlagSpecs(artifacts)
			if err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			client, creds, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resolvedDispatch := firstNonEmpty(dispatchID, creds.DispatchID)
			if resolvedDispatch == "" {
				return rt.failValidation("Missing --dispatch <dispatch_id> (and ELLO_DISPATCH_ID is not set).", hint)
			}
			resp, err := client.DelegateDone(cmd.Context(), &api.SwarmCompleteRequest{
				TaskID:     strings.TrimSpace(taskID),
				DispatchID: resolvedDispatch,
				Status:     status,
				Result:     parsedResult,
				Summary:    summary,
				Artifacts:  parsedArtifacts,
				SwarmID:    strings.TrimSpace(swarmID),
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return renderSwarmTaskDispatchMutationResult(rt, resp)
		},
	}
	cmd.Flags().StringVar(&taskID, "task", "", "Target task ID (stask_...)")
	cmd.Flags().StringVar(&dispatchID, "dispatch", "", "Dispatch fencing token (falls back to ELLO_DISPATCH_ID)")
	cmd.Flags().StringVar(&status, "status", "completed", "Outcome status: completed|failed|blocked|running")
	cmd.Flags().StringVar(&summary, "summary", "", "Concise delivery or failure summary")
	cmd.Flags().StringArrayVar(&artifacts, "artifact", nil, "Repeatable output pointer formatted as kind:ref or kind:ref:label (kind: commit|pr|file|command_output|url)")
	cmd.Flags().StringVar(&resultJSON, "result-json", "", "Optional structured JSON object output")
	cmd.Flags().StringVar(&swarmID, "swarm-id", "", "Optional coordination scope ID")
	return cmd
}

func newDelegateCancelCmd(rt *cliRuntime) *cobra.Command {
	var (
		taskID  string
		reason  string
		swarmID string
	)
	cmd := &cobra.Command{
		Use:   "cancel",
		Short: "Cancel a delegated task and force-stop its worker run",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello delegate cancel --task '<task_id>' [--reason '<why>'] --json"
			if strings.TrimSpace(taskID) == "" {
				return rt.failValidation("--task is required.", hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.DelegateCancel(cmd.Context(), &api.SwarmCancelRequest{
				TaskID:  strings.TrimSpace(taskID),
				Reason:  strings.TrimSpace(reason),
				SwarmID: strings.TrimSpace(swarmID),
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return renderSwarmCancelResult(rt, resp)
		},
	}
	cmd.Flags().StringVar(&taskID, "task", "", "Target task ID (stask_...)")
	cmd.Flags().StringVar(&reason, "reason", "", "Optional cancellation reason")
	cmd.Flags().StringVar(&swarmID, "swarm-id", "", "Optional coordination scope ID")
	return cmd
}

// parseArtifactFlagSpecs parses repeatable `--artifact kind:ref[:label]` flags
// (preserving URLs like `url:https://...`).
func parseArtifactFlagSpecs(specs []string) ([]api.ArtifactHandle, error) {
	if len(specs) == 0 {
		return nil, nil
	}
	out := make([]api.ArtifactHandle, 0, len(specs))
	for _, raw := range specs {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		kind, rest, ok := strings.Cut(trimmed, ":")
		if !ok || strings.TrimSpace(kind) == "" || strings.TrimSpace(rest) == "" {
			return nil, fmt.Errorf("invalid --artifact %q (expected kind:ref or kind:ref:label)", raw)
		}
		k := strings.TrimSpace(kind)
		ref := strings.TrimSpace(rest)
		label := ""
		// Avoid splitting `https://...` or `http://...` on the scheme colon.
		if !strings.HasPrefix(ref, "http://") && !strings.HasPrefix(ref, "https://") {
			if r, lbl, hasLabel := strings.Cut(ref, ":"); hasLabel {
				ref = strings.TrimSpace(r)
				label = strings.TrimSpace(lbl)
			}
		}
		out = append(out, api.ArtifactHandle{Kind: k, Ref: ref, Label: label})
	}
	return out, nil
}

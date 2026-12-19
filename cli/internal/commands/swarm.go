package commands

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
)

var (
	validSwarmStatuses         = []string{"pending", "running", "blocked", "completed", "failed", "cancelled"}
	validSwarmCompleteStatuses = []string{"completed", "failed", "blocked", "running"}
	validReviewVerdicts        = []string{"approved", "changes_requested"}
)

type swarmSpawnOpts struct {
	to            string
	title         string
	swarmID       string
	specJSON      string
	workItemID    string
	worktreeID    string
	stdinJSONL    bool
	stdinLines    bool
	titleTemplate string
	dispatchRun   bool
}

func newSwarmCmd(rt *cliRuntime) *cobra.Command {
	swarmCmd := &cobra.Command{
		Use:   "swarm",
		Short: "Orchestrate multi-Bot Swarm task dispatch, review, and completion",
	}
	swarmCmd.AddCommand(
		newSwarmSpawnCmd(rt),
		newSwarmStatusCmd(rt),
		newSwarmReassignCmd(rt),
		newSwarmSubmitCmd(rt),
		newSwarmReviewCmd(rt),
		newSwarmCompleteCmd(rt),
	)
	return swarmCmd
}

func newSwarmSpawnCmd(rt *cliRuntime) *cobra.Command {
	opts := &swarmSpawnOpts{
		titleTemplate: "{item}",
		dispatchRun:   true,
	}
	cmd := &cobra.Command{
		Use:   "spawn",
		Short: "Dispatch a Swarm task or fan out batch tasks from stdin",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runSwarmSpawn(cmd, rt, opts)
		},
	}
	cmd.Flags().StringVar(&opts.to, "to", "", "Target Bot name, bot_id, or session_id")
	cmd.Flags().StringVar(&opts.title, "title", "", "Task title (required for single dispatch)")
	cmd.Flags().StringVar(&opts.swarmID, "swarm-id", "", "Optional Swarm ID")
	cmd.Flags().StringVar(&opts.specJSON, "spec-json", "", "Optional JSON object task specification")
	cmd.Flags().StringVar(&opts.workItemID, "work-item", "", "Optional linked WorkItem ID")
	cmd.Flags().StringVar(&opts.workItemID, "work-item-id", "", "Optional linked WorkItem ID")
	cmd.Flags().StringVar(&opts.worktreeID, "worktree-id", "", "Optional linked Worktree ID")
	cmd.Flags().BoolVar(&opts.stdinJSONL, "stdin-jsonl", false, "Read JSONL task specs from stdin for batch fan-out")
	cmd.Flags().BoolVar(&opts.stdinLines, "stdin-lines", false, "Read plain lines from stdin and fan out with --to")
	cmd.Flags().StringVar(&opts.titleTemplate, "title-template", opts.titleTemplate, "Title template for --stdin-lines (uses {item})")
	cmd.Flags().BoolVar(&opts.dispatchRun, "dispatch-run", true, "Immediately schedule dispatched task runs")
	return cmd
}

func runSwarmSpawn(cmd *cobra.Command, rt *cliRuntime, opts *swarmSpawnOpts) error {
	const hint = "ello swarm spawn --to '<Bot>' --title '<task>' [--spec-json '{...}'] [--stdin-jsonl|--stdin-lines] --json"
	if opts.stdinJSONL && opts.stdinLines {
		return rt.failValidation("Specify at most one of --stdin-jsonl or --stdin-lines.", hint)
	}
	baseSpec, err := parseJSONObjectOption(opts.specJSON, "--spec-json")
	if err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	req := &api.SwarmSpawnRequest{
		SwarmID:     strings.TrimSpace(opts.swarmID),
		DispatchRun: opts.dispatchRun,
	}
	switch {
	case opts.stdinJSONL:
		items, readErr := readStdinJSONLItems(cmd.InOrStdin(), strings.TrimSpace(opts.to), strings.TrimSpace(opts.worktreeID))
		if readErr != nil {
			return rt.failValidation(readErr.Error(), hint)
		}
		req.Items = items
	case opts.stdinLines:
		items, readErr := readStdinPlainLines(cmd.InOrStdin(), strings.TrimSpace(opts.to), opts.titleTemplate, baseSpec, strings.TrimSpace(opts.worktreeID))
		if readErr != nil {
			return rt.failValidation(readErr.Error(), hint)
		}
		req.Items = items
	default:
		if strings.TrimSpace(opts.to) == "" || strings.TrimSpace(opts.title) == "" {
			return rt.failValidation("--to and --title are required unless --stdin-jsonl or --stdin-lines is set.", hint)
		}
		req.To = strings.TrimSpace(opts.to)
		req.Title = strings.TrimSpace(opts.title)
		req.Spec = baseSpec
		req.WorkItemID = strings.TrimSpace(opts.workItemID)
		req.WorktreeID = strings.TrimSpace(opts.worktreeID)
	}
	client, _, err := rt.bridgeClient(cmd, hint)
	if err != nil {
		return err
	}
	resp, err := client.SwarmSpawn(cmd.Context(), req)
	if err != nil {
		return rt.failAPI(err, hint)
	}
	return renderMapOrJSON(rt, resp, "ok", "swarm_id", "task_id", "dispatch_id")
}

func readStdinJSONLItems(in io.Reader, defaultTo, defaultWorktreeID string) ([]api.SwarmSpawnItem, error) {
	lines, err := readNonEmptyLines(in)
	if err != nil {
		return nil, err
	}
	if len(lines) == 0 {
		return nil, fmt.Errorf("--stdin-jsonl received no non-empty JSONL lines from stdin")
	}
	items := make([]api.SwarmSpawnItem, 0, len(lines))
	for i, line := range lines {
		var item api.SwarmSpawnItem
		if err := json.Unmarshal([]byte(line), &item); err != nil {
			return nil, fmt.Errorf("invalid JSON on stdin line %d: %w", i+1, err)
		}
		if item.To == "" {
			item.To = defaultTo
		}
		if item.WorktreeID == "" {
			item.WorktreeID = defaultWorktreeID
		}
		if strings.TrimSpace(item.To) == "" || strings.TrimSpace(item.Title) == "" {
			return nil, fmt.Errorf("stdin line %d must provide 'to' and 'title'", i+1)
		}
		items = append(items, item)
	}
	return items, nil
}

func readStdinPlainLines(in io.Reader, to, titleTemplate string, baseSpec json.RawMessage, worktreeID string) ([]api.SwarmSpawnItem, error) {
	if to == "" {
		return nil, fmt.Errorf("--stdin-lines requires --to <bot|session>")
	}
	lines, err := readNonEmptyLines(in)
	if err != nil {
		return nil, err
	}
	if len(lines) == 0 {
		return nil, fmt.Errorf("--stdin-lines received no non-empty lines from stdin")
	}
	baseMap := map[string]any{}
	if len(baseSpec) > 0 {
		_ = json.Unmarshal(baseSpec, &baseMap)
	}
	items := make([]api.SwarmSpawnItem, 0, len(lines))
	for _, line := range lines {
		specMap := make(map[string]any, len(baseMap)+1)
		for k, v := range baseMap {
			specMap[k] = v
		}
		specMap["item"] = line
		encodedSpec, err := json.Marshal(specMap)
		if err != nil {
			return nil, fmt.Errorf("encode line spec: %w", err)
		}
		items = append(items, api.SwarmSpawnItem{
			To:         to,
			Title:      strings.ReplaceAll(titleTemplate, "{item}", line),
			Spec:       encodedSpec,
			WorktreeID: worktreeID,
		})
	}
	return items, nil
}

func readNonEmptyLines(in io.Reader) ([]string, error) {
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 0, 16*1024), 1024*1024)
	lines := make([]string, 0, 8)
	for sc.Scan() {
		if trimmed := strings.TrimSpace(sc.Text()); trimmed != "" {
			lines = append(lines, trimmed)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read stdin: %w", err)
	}
	return lines, nil
}

func newSwarmStatusCmd(rt *cliRuntime) *cobra.Command {
	var (
		swarmID string
		status  string
		limit   int
	)
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Query Swarm tasks, active dispatches, and status counts",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello swarm status [--swarm-id '<id>'] [--status pending|running|completed|failed] [--limit 100] --json"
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
			resp, err := client.SwarmStatus(cmd.Context(), &api.SwarmStatusRequest{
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
	cmd.Flags().StringVar(&swarmID, "swarm-id", "", "Swarm ID to inspect")
	cmd.Flags().StringVar(&status, "status", "", "Filter tasks by status")
	cmd.Flags().IntVar(&limit, "limit", 100, "Maximum tasks to return (1-200)")
	return cmd
}

func newSwarmReassignCmd(rt *cliRuntime) *cobra.Command {
	var (
		taskID      string
		to          string
		swarmID     string
		worktreeID  string
		reason      string
		dispatchRun bool
	)
	cmd := &cobra.Command{
		Use:   "reassign",
		Short: "Atomically reassign a Swarm task with a new fencing dispatch token",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello swarm reassign --task '<task_id>' --to '<Bot Name>' [--reason '<why>'] --json"
			if strings.TrimSpace(taskID) == "" || strings.TrimSpace(to) == "" {
				return rt.failValidation("--task and --to are required.", hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.SwarmReassign(cmd.Context(), &api.SwarmReassignRequest{
				TaskID:      strings.TrimSpace(taskID),
				To:          strings.TrimSpace(to),
				SwarmID:     strings.TrimSpace(swarmID),
				WorktreeID:  strings.TrimSpace(worktreeID),
				Reason:      reason,
				DispatchRun: dispatchRun,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return renderMapOrJSON(rt, resp, "ok", "task_id", "dispatch_id", "attempt")
		},
	}
	cmd.Flags().StringVar(&taskID, "task", "", "Target task ID (stask_...)")
	cmd.Flags().StringVar(&to, "to", "", "New assignee Bot name, bot_id, or session_id")
	cmd.Flags().StringVar(&swarmID, "swarm-id", "", "Optional Swarm ID verification")
	cmd.Flags().StringVar(&worktreeID, "worktree-id", "", "Optional worktree ID override")
	cmd.Flags().StringVar(&reason, "reason", "", "Reason for reassignment")
	cmd.Flags().BoolVar(&dispatchRun, "dispatch-run", true, "Immediately schedule the new assignee run")
	return cmd
}

func newSwarmSubmitCmd(rt *cliRuntime) *cobra.Command {
	var (
		taskID      string
		handoffFile string
		dispatchID  string
		swarmID     string
	)
	cmd := &cobra.Command{
		Use:   "submit",
		Short: "Submit a structured HandoffPayload JSON file for deterministic verification",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello swarm submit --task '<task_id>' --dispatch '<dispatch_id>' --handoff-file '<handoff.json>' --json"
			if strings.TrimSpace(taskID) == "" {
				return rt.failValidation("--task is required.", hint)
			}
			if strings.TrimSpace(handoffFile) == "" {
				return rt.failValidation("--handoff-file is required.", hint)
			}
			client, creds, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resolvedDispatch := firstNonEmpty(dispatchID, creds.DispatchID)
			if resolvedDispatch == "" {
				return rt.fail("MISSING_DISPATCH_ID", "Provide --dispatch or set ELLO_DISPATCH_ID.", hint, 2, nil)
			}
			rawHandoff, err := readHandoffPayloadJSON(handoffFile)
			if err != nil {
				return rt.fail("INVALID_HANDOFF_FILE", err.Error(), hint, 2, nil)
			}
			resp, err := client.SwarmSubmit(cmd.Context(), &api.SwarmSubmitRequest{
				TaskID:         strings.TrimSpace(taskID),
				DispatchID:     resolvedDispatch,
				HandoffPayload: rawHandoff,
				SwarmID:        strings.TrimSpace(swarmID),
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return renderMapOrJSON(rt, resp, "ok", "task_id", "status", "receipt_id")
		},
	}
	cmd.Flags().StringVar(&taskID, "task", "", "Target task ID (stask_...)")
	cmd.Flags().StringVar(&handoffFile, "handoff-file", "", "Path to JSON HandoffPayload file (<= 4 KB)")
	cmd.Flags().StringVar(&dispatchID, "dispatch", "", "Dispatch fencing token (falls back to ELLO_DISPATCH_ID)")
	cmd.Flags().StringVar(&swarmID, "swarm-id", "", "Optional Swarm ID verification")
	return cmd
}

func readHandoffPayloadJSON(path string) (json.RawMessage, error) {
	raw, err := readSafeRegularFile(path, maxHandoffFileBytes)
	if err != nil {
		return nil, fmt.Errorf("read handoff file %q: %w", path, err)
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return nil, fmt.Errorf("handoff file %q must contain a valid JSON object", path)
	}
	return json.RawMessage(bytes.TrimSpace(raw)), nil
}

func newSwarmReviewCmd(rt *cliRuntime) *cobra.Command {
	var (
		taskID    string
		receiptID string
		verdict   string
		notes     string
	)
	cmd := &cobra.Command{
		Use:   "review",
		Short: "Submit an independent reviewer verdict for a verification receipt",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello swarm review --task '<task_id>' --receipt '<vrc_id>' --verdict approved|changes_requested [--notes '<why>'] --json"
			if strings.TrimSpace(taskID) == "" || strings.TrimSpace(receiptID) == "" {
				return rt.failValidation("--task and --receipt are required.", hint)
			}
			if !slices.Contains(validReviewVerdicts, verdict) {
				return rt.failValidation(fmt.Sprintf("Invalid --verdict %q (allowed: approved, changes_requested).", verdict), hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.SwarmReview(cmd.Context(), &api.SwarmReviewRequest{
				TaskID:    strings.TrimSpace(taskID),
				ReceiptID: strings.TrimSpace(receiptID),
				Verdict:   verdict,
				Notes:     notes,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return renderMapOrJSON(rt, resp, "ok", "task_id", "receipt_id", "verdict")
		},
	}
	cmd.Flags().StringVar(&taskID, "task", "", "Target task ID (stask_...)")
	cmd.Flags().StringVar(&receiptID, "receipt", "", "Verification receipt ID (vrc_...)")
	cmd.Flags().StringVar(&verdict, "verdict", "", "Review verdict: approved|changes_requested")
	cmd.Flags().StringVar(&notes, "notes", "", "Optional review notes")
	return cmd
}

func newSwarmCompleteCmd(rt *cliRuntime) *cobra.Command {
	var (
		taskID     string
		dispatchID string
		status     string
		resultJSON string
		summary    string
		swarmID    string
	)
	cmd := &cobra.Command{
		Use:   "complete",
		Short: "Report task progress or completion using the authoritative dispatch fencing token",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello swarm complete --task '<task_id>' --dispatch '<dispatch_id>' [--status completed|failed|blocked|running] [--result-json '{...}'] --json"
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
			client, creds, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resolvedDispatch := firstNonEmpty(dispatchID, creds.DispatchID)
			if resolvedDispatch == "" {
				return rt.failValidation("Missing --dispatch <dispatch_id> (and ELLO_DISPATCH_ID is not set).", hint)
			}
			resp, err := client.SwarmComplete(cmd.Context(), &api.SwarmCompleteRequest{
				TaskID:     strings.TrimSpace(taskID),
				DispatchID: resolvedDispatch,
				Status:     status,
				Result:     parsedResult,
				Summary:    summary,
				SwarmID:    strings.TrimSpace(swarmID),
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return renderMapOrJSON(rt, resp, "ok", "task_id", "dispatch_id", "status")
		},
	}
	cmd.Flags().StringVar(&taskID, "task", "", "Target task ID (stask_...)")
	cmd.Flags().StringVar(&dispatchID, "dispatch", "", "Dispatch fencing token (falls back to ELLO_DISPATCH_ID)")
	cmd.Flags().StringVar(&status, "status", "completed", "Outcome status: completed|failed|blocked|running")
	cmd.Flags().StringVar(&resultJSON, "result-json", "", "Optional structured JSON object output")
	cmd.Flags().StringVar(&summary, "summary", "", "Optional concise summary")
	cmd.Flags().StringVar(&swarmID, "swarm-id", "", "Optional Swarm ID verification")
	return cmd
}

func renderSwarmStatusResult(rt *cliRuntime, resp map[string]any) error {
	p := rt.printer()
	if rt.isJSON() {
		return p.WriteJSON(resp)
	}
	rawTasks, ok := resp["tasks"].([]any)
	if !ok || len(rawTasks) == 0 {
		return renderMapOrJSON(rt, resp, "ok", "swarm_id", "total")
	}
	headers := []string{
		"TASK_ID",
		"STATUS",
		"ASSIGNED",
		"WAITING_FOR_USER",
		"PENDING_APPROVALS",
		"ACTIVE_RUN",
		"LAST_PROGRESS_AT",
		"TITLE",
	}
	rows := make([][]string, 0, len(rawTasks))
	for _, entry := range rawTasks {
		task, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		assigned := firstNonEmpty(mapString(task, "assigned_bot_name"), mapString(task, "assigned_bot_id"), "-")
		waitingLabel := "no"
		if waiting, _ := task["waiting_for_user"].(bool); waiting {
			waitingLabel = "WAITING_FOR_USER"
		}
		pendingCnt := mapInt(task, "pending_approval_count")
		pendingCell := fmt.Sprintf("%d", pendingCnt)
		if summary := formatPendingApprovalsSummary(task["pending_approvals"]); summary != "" {
			pendingCell = fmt.Sprintf("%d (%s)", pendingCnt, summary)
		}
		activeRun := firstNonEmpty(mapString(task, "active_run_status"), "-")
		lastProgress := firstNonEmpty(mapString(task, "last_progress_at"), mapString(task, "updated_at"), "-")
		rows = append(rows, []string{
			firstNonEmpty(mapString(task, "id"), "-"),
			firstNonEmpty(mapString(task, "status"), "-"),
			assigned,
			waitingLabel,
			pendingCell,
			activeRun,
			lastProgress,
			mapString(task, "title"),
		})
	}
	if len(rows) == 0 {
		return renderMapOrJSON(rt, resp, "ok", "swarm_id", "total")
	}
	return p.WriteTable(headers, rows)
}

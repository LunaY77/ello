package commands

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
	"github.com/LunaY77/ello/cli/internal/transport"
)

const (
	defaultSwarmWaitSeconds    = 300.0
	swarmWaitHTTPTimeoutBuffer = 120 * time.Second
)

var (
	validSwarmStatuses         = []string{"pending", "running", "awaiting_verification", "blocked", "completed", "failed", "cancelled"}
	validSwarmCompleteStatuses = []string{"completed", "failed", "blocked", "running"}
	validReviewVerdicts        = []string{"approved", "changes_requested"}
	validSwarmWorktreeModes    = []string{"new_child", "existing_shared_readonly", "existing_exclusive"}
	validSwarmWaitUntilModes   = []string{"actionable", "awaiting_verification", "terminal"}
)

type swarmSpawnOpts struct {
	to                 string
	title              string
	swarmID            string
	specJSON           string
	workItemID         string
	worktreeID         string
	worktreeMode       string
	dependsOn          []string
	verificationPolicy string
	maxAttempts        int64
	stdinJSONL         bool
	stdinLines         bool
	titleTemplate      string
	dispatchRun        bool
}

type swarmSpawnWireItem struct {
	To                 string          `json:"to"`
	Title              string          `json:"title"`
	Spec               json.RawMessage `json:"spec,omitempty"`
	WorkItemID         string          `json:"work_item_id,omitempty"`
	WorktreeID         string          `json:"worktree_id,omitempty"`
	WorktreeMode       string          `json:"worktree_mode,omitempty"`
	DependsOnTaskIDs   []string        `json:"depends_on_task_ids,omitempty"`
	VerificationPolicy json.RawMessage `json:"verification_policy,omitempty"`
	MaxAttempts        int64           `json:"max_attempts,omitempty"`
}

type swarmSpawnWireRequest struct {
	To                 string               `json:"to,omitempty"`
	Title              string               `json:"title,omitempty"`
	SwarmID            string               `json:"swarm_id,omitempty"`
	Spec               json.RawMessage      `json:"spec,omitempty"`
	WorkItemID         string               `json:"work_item_id,omitempty"`
	WorktreeID         string               `json:"worktree_id,omitempty"`
	WorktreeMode       string               `json:"worktree_mode,omitempty"`
	DependsOnTaskIDs   []string             `json:"depends_on_task_ids,omitempty"`
	VerificationPolicy json.RawMessage      `json:"verification_policy,omitempty"`
	MaxAttempts        int64                `json:"max_attempts,omitempty"`
	Items              []swarmSpawnWireItem `json:"items,omitempty"`
	DispatchRun        bool                 `json:"dispatch_run"`
}

type swarmSpawnDefaults struct {
	to                 string
	workItemID         string
	worktreeID         string
	worktreeMode       string
	dependsOn          []string
	verificationPolicy json.RawMessage
	maxAttempts        int64
}

func newSwarmCmd(rt *cliRuntime) *cobra.Command {
	swarmCmd := &cobra.Command{
		Use:   "swarm",
		Short: "Orchestrate multi-Bot Swarm task dispatch, review, and completion",
	}
	swarmCmd.AddCommand(
		newSwarmSpawnCmd(rt),
		newSwarmStatusCmd(rt),
		newSwarmWaitCmd(rt),
		newSwarmReassignCmd(rt),
		newSwarmSubmitCmd(rt),
		newSwarmReviewCmd(rt),
		newSwarmCompleteCmd(rt),
		newSwarmCancelCmd(rt),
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
		Long: "Dispatch a single Swarm task or fan out batch tasks from stdin (--stdin-jsonl / --stdin-lines).\n\n" +
			"VerificationPolicy JSON schema (--verification-policy):\n" +
			"  Allowed fields: command, expected_outputs, timeout_seconds, require_clean_git, require_independent_review, reviewer_bot_id.\n" +
			"  - command: single direct-argv command (NO shell operators such as '&&', '|', ';', or redirections), executed with cwd set to the task worktree root.\n" +
			"  - expected_outputs: optional array of relative paths inside the worktree (files must exist; directories must be non-empty on submit).\n" +
			"  - require_clean_git: defaults to true; deterministic verification (command, require_clean_git=true, or expected_outputs) requires a valid bound worktree (returns 422 at spawn if unbound).\n" +
			"  - When no verification_policy is set, worker 'ello swarm submit' validates HandoffPayload and completes the task directly.",
		Example: `  # Single task with VerificationPolicy (direct argv + expected outputs + independent review)
  ello swarm spawn \
    --to 'developer' \
    --title 'Implement parser' \
    --worktree-mode new_child \
    --verification-policy '{"command":"go test ./...","expected_outputs":["report.md"],"timeout_seconds":300,"require_clean_git":true,"require_independent_review":true,"reviewer_bot_id":"bot_reviewer"}' \
    --max-attempts 3 \
    --json

  # Batch fan-out from JSONL
  printf '%s\n' '{"to":"developer","title":"Task A"}' '{"to":"reviewer","title":"Task B"}' \
    | ello swarm spawn --stdin-jsonl --json`,
		Args: cobra.NoArgs,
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
	cmd.Flags().StringVar(&opts.worktreeMode, "worktree-mode", "", "Worktree allocation mode: new_child|existing_shared_readonly|existing_exclusive")
	cmd.Flags().StringSliceVar(&opts.dependsOn, "depends-on", nil, "Comma-separated or repeated upstream task IDs")
	cmd.Flags().StringVar(&opts.verificationPolicy, "verification-policy", "", "Optional JSON object verification policy")
	cmd.Flags().Int64Var(&opts.maxAttempts, "max-attempts", 0, "Maximum verification/execution attempts (1-10)")
	cmd.Flags().BoolVar(&opts.stdinJSONL, "stdin-jsonl", false, "Read JSONL task specs from stdin for batch fan-out")
	cmd.Flags().BoolVar(&opts.stdinLines, "stdin-lines", false, "Read plain lines from stdin and fan out with --to")
	cmd.Flags().StringVar(&opts.titleTemplate, "title-template", opts.titleTemplate, "Title template for --stdin-lines (uses {item})")
	cmd.Flags().BoolVar(&opts.dispatchRun, "dispatch-run", true, "Immediately schedule dispatched task runs")
	return cmd
}

func runSwarmSpawn(cmd *cobra.Command, rt *cliRuntime, opts *swarmSpawnOpts) error {
	const hint = "ello swarm spawn --to '<Bot>' --title '<task>' [--worktree-mode new_child|existing_shared_readonly|existing_exclusive] [--depends-on '<task_id>'] [--verification-policy '{...}'] [--max-attempts 3] [--spec-json '{...}'] [--stdin-jsonl|--stdin-lines] --json"
	if opts.stdinJSONL && opts.stdinLines {
		return rt.failValidation("Specify at most one of --stdin-jsonl or --stdin-lines.", hint)
	}
	wtMode := strings.TrimSpace(opts.worktreeMode)
	if wtMode != "" && !slices.Contains(validSwarmWorktreeModes, wtMode) {
		return rt.failValidation(fmt.Sprintf("Invalid --worktree-mode %q (allowed: new_child, existing_shared_readonly, existing_exclusive).", wtMode), hint)
	}
	if cmd.Flags().Changed("max-attempts") && (opts.maxAttempts < 1 || opts.maxAttempts > 10) {
		return rt.failValidation("--max-attempts must be between 1 and 10.", hint)
	}
	baseSpec, err := parseJSONObjectOption(opts.specJSON, "--spec-json")
	if err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	verPolicy, err := parseJSONObjectOption(opts.verificationPolicy, "--verification-policy")
	if err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	dependsOn := cleanDependencySlice(opts.dependsOn)
	defaults := swarmSpawnDefaults{
		to:                 strings.TrimSpace(opts.to),
		workItemID:         strings.TrimSpace(opts.workItemID),
		worktreeID:         strings.TrimSpace(opts.worktreeID),
		worktreeMode:       wtMode,
		dependsOn:          dependsOn,
		verificationPolicy: verPolicy,
		maxAttempts:        opts.maxAttempts,
	}

	req := &swarmSpawnWireRequest{
		SwarmID:     strings.TrimSpace(opts.swarmID),
		DispatchRun: opts.dispatchRun,
	}
	switch {
	case opts.stdinJSONL:
		items, readErr := readStdinJSONLItems(cmd.InOrStdin(), defaults)
		if readErr != nil {
			return rt.failValidation(readErr.Error(), hint)
		}
		req.Items = items
	case opts.stdinLines:
		items, readErr := readStdinPlainLines(cmd.InOrStdin(), opts.titleTemplate, baseSpec, defaults)
		if readErr != nil {
			return rt.failValidation(readErr.Error(), hint)
		}
		req.Items = items
	default:
		if defaults.to == "" || strings.TrimSpace(opts.title) == "" {
			return rt.failValidation("--to and --title are required unless --stdin-jsonl or --stdin-lines is set.", hint)
		}
		req.To = defaults.to
		req.Title = strings.TrimSpace(opts.title)
		req.Spec = baseSpec
		req.WorkItemID = defaults.workItemID
		req.WorktreeID = defaults.worktreeID
		req.WorktreeMode = defaults.worktreeMode
		req.DependsOnTaskIDs = defaults.dependsOn
		req.VerificationPolicy = defaults.verificationPolicy
		req.MaxAttempts = defaults.maxAttempts
	}

	if _, _, err := rt.bridgeClient(cmd, hint); err != nil {
		return err
	}
	creds, err := rt.resolveBridgeCredentials(cmd)
	if err != nil {
		return rt.fail("MISSING_BRIDGE_CREDENTIALS", err.Error(), hint, 1, nil)
	}
	tr, err := transport.NewClient(transport.Config{
		BaseURL:      creds.URL,
		Token:        creds.Token,
		Headers:      creds.Headers,
		RequireLocal: true,
	})
	if err != nil {
		return rt.fail("INVALID_BRIDGE_URL", err.Error(), hint, 1, nil)
	}
	var resp map[string]any
	if err := tr.DoJSON(cmd.Context(), http.MethodPost, "/internal/v1/swarm/spawn", nil, req, &resp); err != nil {
		return rt.failAPI(err, hint)
	}
	return renderSwarmSpawnResult(rt, resp)
}

func cleanDependencySlice(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, raw := range in {
		for _, part := range strings.Split(raw, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				out = append(out, trimmed)
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func readStdinJSONLItems(in io.Reader, defaults swarmSpawnDefaults) ([]swarmSpawnWireItem, error) {
	lines, err := readNonEmptyLines(in)
	if err != nil {
		return nil, err
	}
	if len(lines) == 0 {
		return nil, fmt.Errorf("--stdin-jsonl received no non-empty JSONL lines from stdin")
	}
	items := make([]swarmSpawnWireItem, 0, len(lines))
	for i, line := range lines {
		var item swarmSpawnWireItem
		if err := json.Unmarshal([]byte(line), &item); err != nil {
			return nil, fmt.Errorf("invalid JSON on stdin line %d: %w", i+1, err)
		}
		if item.To == "" {
			item.To = defaults.to
		}
		if item.WorkItemID == "" {
			item.WorkItemID = defaults.workItemID
		}
		if item.WorktreeID == "" {
			item.WorktreeID = defaults.worktreeID
		}
		if item.WorktreeMode == "" {
			item.WorktreeMode = defaults.worktreeMode
		}
		if len(item.DependsOnTaskIDs) == 0 && len(defaults.dependsOn) > 0 {
			item.DependsOnTaskIDs = append([]string(nil), defaults.dependsOn...)
		}
		if len(item.VerificationPolicy) == 0 && len(defaults.verificationPolicy) > 0 {
			item.VerificationPolicy = append(json.RawMessage(nil), defaults.verificationPolicy...)
		}
		if item.MaxAttempts <= 0 && defaults.maxAttempts > 0 {
			item.MaxAttempts = defaults.maxAttempts
		}
		if item.WorktreeMode != "" && !slices.Contains(validSwarmWorktreeModes, strings.TrimSpace(item.WorktreeMode)) {
			return nil, fmt.Errorf("stdin line %d has invalid worktree_mode %q", i+1, item.WorktreeMode)
		}
		if item.MaxAttempts != 0 && (item.MaxAttempts < 1 || item.MaxAttempts > 10) {
			return nil, fmt.Errorf("stdin line %d max_attempts must be between 1 and 10", i+1)
		}
		if strings.TrimSpace(item.To) == "" || strings.TrimSpace(item.Title) == "" {
			return nil, fmt.Errorf("stdin line %d must provide 'to' and 'title'", i+1)
		}
		items = append(items, item)
	}
	return items, nil
}

func readStdinPlainLines(in io.Reader, titleTemplate string, baseSpec json.RawMessage, defaults swarmSpawnDefaults) ([]swarmSpawnWireItem, error) {
	if defaults.to == "" {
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
	items := make([]swarmSpawnWireItem, 0, len(lines))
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
		item := swarmSpawnWireItem{
			To:           defaults.to,
			Title:        strings.ReplaceAll(titleTemplate, "{item}", line),
			Spec:         encodedSpec,
			WorkItemID:   defaults.workItemID,
			WorktreeID:   defaults.worktreeID,
			WorktreeMode: defaults.worktreeMode,
			MaxAttempts:  defaults.maxAttempts,
		}
		if len(defaults.dependsOn) > 0 {
			item.DependsOnTaskIDs = append([]string(nil), defaults.dependsOn...)
		}
		if len(defaults.verificationPolicy) > 0 {
			item.VerificationPolicy = append(json.RawMessage(nil), defaults.verificationPolicy...)
		}
		items = append(items, item)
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
			const hint = "ello swarm status [--swarm-id '<id>'] [--status pending|running|awaiting_verification|blocked|completed|failed|cancelled] [--limit 100] --json"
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
			return renderSwarmTaskDispatchMutationResult(rt, resp)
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
		Long: "Submit a structured JSON HandoffPayload file (<= 4 KB) for the active dispatch.\n\n" +
			"HandoffPayload JSON schema:\n" +
			"  Allowed fields: schema_version (\"1.0\"), task_id, dispatch_id, summary, changed_files, unresolved_risks,\n" +
			"                  and optional worktree_id, branch, base_sha, head_sha, verification_receipt_id, detail_session_ref.\n" +
			"  - If the task has a verification_policy, the server runs deterministic checks (git cleanliness, command, expected_outputs)\n" +
			"    and either completes the task, enters awaiting_verification (waking the coordinator with a vrc_... receipt), or dispatches rework.\n" +
			"  - If the task has NO verification_policy configured, 'ello swarm submit' validates HandoffPayload and transitions\n" +
			"    the task directly to completed (verdict=\"verified_completed\").",
		Example: `  # Write a valid HandoffPayload JSON file and submit
  cat <<'EOF' > ./handoff.json
  {
    "schema_version": "1.0",
    "task_id": "stask_01...",
    "dispatch_id": "sdsp_01...",
    "summary": "Implemented parser and verified all unit tests pass.",
    "changed_files": [{"path": "parser.go", "added": 42, "removed": 5}],
    "unresolved_risks": []
  }
  EOF
  ello swarm submit --task 'stask_01...' --dispatch 'sdsp_01...' --handoff-file './handoff.json' --json`,
		Args: cobra.NoArgs,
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
			return renderSwarmVerificationOutcomeResult(rt, resp)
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
			return renderSwarmVerificationOutcomeResult(rt, resp)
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
			return renderSwarmTaskDispatchMutationResult(rt, resp)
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

func newSwarmCancelCmd(rt *cliRuntime) *cobra.Command {
	var (
		taskID  string
		reason  string
		swarmID string
	)
	cmd := &cobra.Command{
		Use:   "cancel",
		Short: "Cancel a Swarm task and stop any active or queued worker run",
		Long: "Cancel a non-terminal Swarm task as its coordinator.\n\n" +
			"Atomically marks the task and its active dispatch as cancelled, terminates any live worker run\n" +
			"or pending queued turn to release occupied execution slots, releases worktree leases, and clears active_run_status.",
		Example: "  ello swarm cancel --task 'stask_01...' --reason 'Superseded by updated plan' --json",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello swarm cancel --task '<task_id>' [--reason '<why>'] [--swarm-id '<id>'] --json"
			if strings.TrimSpace(taskID) == "" {
				return rt.failValidation("--task is required.", hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.SwarmCancel(cmd.Context(), &api.SwarmCancelRequest{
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
	cmd.Flags().StringVar(&swarmID, "swarm-id", "", "Optional Swarm ID verification")
	return cmd
}

func newSwarmWaitCmd(rt *cliRuntime) *cobra.Command {
	var (
		taskID         string
		until          string
		timeoutSeconds float64
		swarmID        string
	)
	cmd := &cobra.Command{
		Use:   "wait",
		Short: "Synchronously wait for a Swarm task to enter an actionable or terminal state",
		Long: "Block until a Swarm task reaches awaiting_verification or a terminal state in the same turn.\n\n" +
			"  --until actionable (default): returns when status becomes awaiting_verification, completed, failed, or cancelled.\n" +
			"  --until awaiting_verification: returns on awaiting_verification, or early-exits with matched_until=false if the task terminates.\n" +
			"  --until terminal: returns when status becomes completed, failed, or cancelled.\n\n" +
			"Waits >= 5s automatically release and reacquire the caller's LLM concurrency slot, and consume the coordinator wake inline.",
		Example: "  ello swarm wait --task 'stask_01...' --until actionable --timeout 300 --json",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello swarm wait --task '<stask_id>' [--until actionable|awaiting_verification|terminal] [--timeout 300] --json"
			if strings.TrimSpace(taskID) == "" {
				return rt.failValidation("--task is required.", hint)
			}
			cleanUntil := strings.TrimSpace(until)
			if cleanUntil == "" {
				cleanUntil = "actionable"
			}
			if !slices.Contains(validSwarmWaitUntilModes, cleanUntil) {
				return rt.failValidation(fmt.Sprintf("Invalid --until %q (allowed: actionable, awaiting_verification, terminal).", cleanUntil), hint)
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
			resp, err := client.SwarmWait(cmd.Context(), req)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return renderSwarmWaitResult(rt, resp)
		},
	}
	cmd.Flags().StringVar(&taskID, "task", "", "Target task ID (stask_...)")
	cmd.Flags().StringVar(&until, "until", "actionable", "Target state condition: actionable|awaiting_verification|terminal")
	cmd.Flags().Float64Var(&timeoutSeconds, "timeout", defaultSwarmWaitSeconds, "Wait timeout in seconds (1-3600)")
	cmd.Flags().StringVar(&swarmID, "swarm-id", "", "Optional Swarm ID verification")
	return cmd
}

func renderSwarmWaitResult(rt *cliRuntime, resp map[string]any) error {
	resp = ensureSuccessOK(resp)
	p := rt.printer()
	if rt.isJSON() {
		return p.WriteJSON(resp)
	}
	pairs := make([][2]string, 0, 10)
	appendKVIfPresent(&pairs, "OK", resp["ok"])
	appendKVIfPresent(&pairs, "TASK_ID", mapString(resp, "task_id"))
	appendKVIfPresent(&pairs, "STATUS", mapString(resp, "status"))
	appendKVIfPresent(&pairs, "WAIT_STATUS", mapString(resp, "wait_status"))
	appendKVIfPresent(&pairs, "UNTIL", mapString(resp, "until"))
	if matched, ok := resp["matched_until"].(bool); ok {
		pairs = append(pairs, [2]string{"MATCHED_UNTIL", fmt.Sprint(matched)})
	}
	if timedOut, ok := resp["timed_out"].(bool); ok {
		pairs = append(pairs, [2]string{"TIMED_OUT", fmt.Sprint(timedOut)})
	}
	appendKVIfPresent(&pairs, "ACTIVE_RECEIPT_ID", mapString(resp, "active_receipt_id"))
	appendKVIfPresent(&pairs, "REVIEW_COMMAND", mapString(resp, "review_command"))
	appendKVIfPresent(&pairs, "INLINE_CONSUMED_MESSAGE_ID", mapString(resp, "inline_consumed_message_id"))
	if len(pairs) == 0 {
		return p.WriteJSON(resp)
	}
	return p.WriteKV(pairs)
}

func renderSwarmCancelResult(rt *cliRuntime, resp map[string]any) error {
	resp = ensureSuccessOK(resp)
	p := rt.printer()
	if rt.isJSON() {
		return p.WriteJSON(resp)
	}
	pairs := make([][2]string, 0, 6)
	appendKVIfPresent(&pairs, "OK", resp["ok"])
	appendKVIfPresent(&pairs, "TASK_ID", mapString(resp, "task_id"))
	appendKVIfPresent(&pairs, "DISPATCH_ID", mapString(resp, "dispatch_id"))
	appendKVIfPresent(&pairs, "STATUS", mapString(resp, "status"))
	if rc, ok := resp["run_cancelled"]; ok && rc != nil {
		pairs = append(pairs, [2]string{"RUN_CANCELLED", fmt.Sprint(rc)})
	}
	appendKVIfPresent(&pairs, "REASON", mapString(resp, "reason"))
	if len(pairs) == 0 {
		return p.WriteJSON(resp)
	}
	return p.WriteKV(pairs)
}

func renderSwarmStatusResult(rt *cliRuntime, resp map[string]any) error {
	resp = ensureSuccessOK(resp)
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
		"ACTIVE_RECEIPT",
		"COORD_WAKE",
		"LAST_PROGRESS_AT",
		"PROGRESS",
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
		activeReceipt := firstNonEmpty(mapString(task, "active_receipt_id"), "-")
		coordWake := firstNonEmpty(nestedMapString(task, "coordinator_wake", "state"), "-")
		lastProgress := firstNonEmpty(mapString(task, "last_progress_at"), mapString(task, "updated_at"), "-")
		progressSummary := firstNonEmpty(mapString(task, "progress_summary"), nestedMapString(task, "result", "summary"), nestedMapString(task, "result", "failure_summary"), "-")
		rows = append(rows, []string{
			firstNonEmpty(mapString(task, "id"), "-"),
			firstNonEmpty(mapString(task, "status"), "-"),
			assigned,
			waitingLabel,
			pendingCell,
			activeRun,
			activeReceipt,
			coordWake,
			lastProgress,
			progressSummary,
			mapString(task, "title"),
		})
	}
	if len(rows) == 0 {
		return renderMapOrJSON(rt, resp, "ok", "swarm_id", "total")
	}
	return p.WriteTable(headers, rows)
}

func renderSwarmSpawnResult(rt *cliRuntime, resp map[string]any) error {
	resp = ensureSuccessOK(resp)
	p := rt.printer()
	if rt.isJSON() {
		return p.WriteJSON(resp)
	}
	rawItems, _ := resp["items"].([]any)
	if len(rawItems) > 1 {
		headers := []string{"SWARM_ID", "TASK_ID", "DISPATCH_ID", "STATUS", "ASSIGNED", "WORKTREE_ID", "TITLE"}
		rows := make([][]string, 0, len(rawItems))
		swarmID := mapString(resp, "swarm_id")
		for _, entry := range rawItems {
			item, ok := entry.(map[string]any)
			if !ok {
				continue
			}
			task, _ := item["task"].(map[string]any)
			disp, _ := item["dispatch"].(map[string]any)
			rows = append(rows, []string{
				firstNonEmpty(mapString(task, "swarm_id"), swarmID, "-"),
				firstNonEmpty(mapString(task, "id"), "-"),
				firstNonEmpty(mapString(disp, "id"), "-"),
				firstNonEmpty(mapString(task, "status"), "-"),
				firstNonEmpty(mapString(task, "assigned_bot_name"), mapString(task, "assigned_bot_id"), "-"),
				firstNonEmpty(mapString(task, "worktree_id"), "-"),
				mapString(task, "title"),
			})
		}
		if len(rows) > 0 {
			return p.WriteTable(headers, rows)
		}
	}
	return renderSwarmTaskDispatchMutationResult(rt, resp)
}

func renderSwarmTaskDispatchMutationResult(rt *cliRuntime, resp map[string]any) error {
	resp = ensureSuccessOK(resp)
	p := rt.printer()
	if rt.isJSON() {
		return p.WriteJSON(resp)
	}
	task, _ := resp["task"].(map[string]any)
	disp, _ := resp["dispatch"].(map[string]any)
	if task == nil || disp == nil {
		if items, ok := resp["items"].([]any); ok && len(items) == 1 {
			if first, ok := items[0].(map[string]any); ok {
				if task == nil {
					task, _ = first["task"].(map[string]any)
				}
				if disp == nil {
					disp, _ = first["dispatch"].(map[string]any)
				}
			}
		}
	}
	pairs := make([][2]string, 0, 10)
	appendKVIfPresent(&pairs, "OK", resp["ok"])
	appendKVIfPresent(&pairs, "SWARM_ID", firstNonEmpty(mapString(resp, "swarm_id"), mapString(task, "swarm_id")))
	appendKVIfPresent(&pairs, "TASK_ID", firstNonEmpty(mapString(resp, "task_id"), mapString(task, "id")))
	appendKVIfPresent(&pairs, "STATUS", firstNonEmpty(mapString(resp, "status"), mapString(task, "status")))
	appendKVIfPresent(&pairs, "DISPATCH_ID", firstNonEmpty(mapString(resp, "dispatch_id"), mapString(disp, "id")))
	if att := mapInt(disp, "attempt"); att > 0 {
		pairs = append(pairs, [2]string{"ATTEMPT", fmt.Sprintf("%d", att)})
	} else {
		appendKVIfPresent(&pairs, "ATTEMPT", resp["attempt"])
	}
	appendKVIfPresent(&pairs, "ASSIGNED_BOT", firstNonEmpty(mapString(task, "assigned_bot_name"), mapString(task, "assigned_bot_id")))
	appendKVIfPresent(&pairs, "WORKTREE_ID", mapString(task, "worktree_id"))
	appendKVIfPresent(&pairs, "DELIVERY_DISPOSITION", resp["delivery_disposition"])
	if len(pairs) == 0 {
		return p.WriteJSON(resp)
	}
	return p.WriteKV(pairs)
}

func renderSwarmVerificationOutcomeResult(rt *cliRuntime, resp map[string]any) error {
	resp = ensureSuccessOK(resp)
	p := rt.printer()
	if rt.isJSON() {
		return p.WriteJSON(resp)
	}
	data, _ := resp["data"].(map[string]any)
	if data == nil {
		data = resp
	}
	task, _ := data["task"].(map[string]any)
	disp, _ := data["dispatch"].(map[string]any)
	receipt, _ := data["receipt"].(map[string]any)

	pairs := make([][2]string, 0, 10)
	appendKVIfPresent(&pairs, "OK", resp["ok"])
	appendKVIfPresent(&pairs, "VERDICT", firstNonEmpty(mapString(data, "verdict"), mapString(resp, "verdict")))
	appendKVIfPresent(&pairs, "TASK_ID", firstNonEmpty(mapString(task, "id"), mapString(resp, "task_id")))
	appendKVIfPresent(&pairs, "STATUS", firstNonEmpty(mapString(task, "status"), mapString(resp, "status")))
	appendKVIfPresent(&pairs, "DISPATCH_ID", mapString(disp, "id"))
	appendKVIfPresent(&pairs, "RECEIPT_ID", firstNonEmpty(mapString(receipt, "id"), mapString(resp, "receipt_id")))
	if receipt != nil {
		if code, hasCode := receipt["exit_code"]; hasCode && code != nil {
			pairs = append(pairs, [2]string{"EXIT_CODE", fmt.Sprint(code)})
		}
		appendKVIfPresent(&pairs, "CWD", mapString(receipt, "cwd"))
		appendKVIfPresent(&pairs, "REVIEW_VERDICT", firstNonEmpty(mapString(receipt, "review_verdict"), mapString(receipt, "independent_verdict")))
	}
	if fc, hasFC := data["failure_count"]; hasFC && fc != nil {
		pairs = append(pairs, [2]string{"FAILURE_COUNT", fmt.Sprint(fc)})
	}
	if len(pairs) == 0 {
		return p.WriteJSON(resp)
	}
	return p.WriteKV(pairs)
}

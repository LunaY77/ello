package commands

import (
	"bufio"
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
	validSwarmStatuses         = []string{"pending", "running", "blocked", "completed", "failed", "cancelled"}
	validSwarmCompleteStatuses = []string{"completed", "failed", "blocked", "running"}
	validSwarmWorktreeModes    = []string{"none", "new_child", "existing_shared_readonly", "existing_exclusive"}
	validSwarmWaitUntilModes   = []string{"terminal", "actionable"}
)

type swarmSpawnOpts struct {
	to            string
	title         string
	swarmID       string
	specJSON      string
	workItemID    string
	worktreeID    string
	worktreeMode  string
	harnessID     string
	model         string
	thinking      string
	waitTimeout   float64
	waitNote      string
	maxAttempts   int64
	stdinJSONL    bool
	stdinLines    bool
	titleTemplate string
	dispatchRun   bool
}

type swarmSpawnWireItem struct {
	To             string          `json:"to"`
	Title          string          `json:"title"`
	Spec           json.RawMessage `json:"spec,omitempty"`
	WorkItemID     string          `json:"work_item_id,omitempty"`
	WorktreeID     string          `json:"worktree_id,omitempty"`
	WorktreeMode   string          `json:"worktree_mode,omitempty"`
	HarnessID      string          `json:"harness_id,omitempty"`
	Model          string          `json:"model,omitempty"`
	ThinkingEffort string          `json:"thinking_effort,omitempty"`
	MaxAttempts    int64           `json:"max_attempts,omitempty"`
}

type swarmSpawnWireRequest struct {
	To                 string               `json:"to,omitempty"`
	Title              string               `json:"title,omitempty"`
	SwarmID            string               `json:"swarm_id,omitempty"`
	Spec               json.RawMessage      `json:"spec,omitempty"`
	WorkItemID         string               `json:"work_item_id,omitempty"`
	WorktreeID         string               `json:"worktree_id,omitempty"`
	WorktreeMode       string               `json:"worktree_mode,omitempty"`
	HarnessID          string               `json:"harness_id,omitempty"`
	Model              string               `json:"model,omitempty"`
	ThinkingEffort     string               `json:"thinking_effort,omitempty"`
	WaitTimeoutSeconds *float64             `json:"wait_timeout_seconds,omitempty"`
	WaitNote           string               `json:"wait_note,omitempty"`
	MaxAttempts        int64                `json:"max_attempts,omitempty"`
	Items              []swarmSpawnWireItem `json:"items,omitempty"`
	DispatchRun        bool                 `json:"dispatch_run"`
}

type swarmSpawnDefaults struct {
	to           string
	workItemID   string
	worktreeID   string
	worktreeMode string
	harnessID    string
	model        string
	thinking     string
	maxAttempts  int64
}

func newSwarmCmd(rt *cliRuntime) *cobra.Command {
	swarmCmd := &cobra.Command{
		Use:   "swarm",
		Short: "Thin compatibility alias for multi-Bot task delegation (prefer 'ello delegate')",
	}
	swarmCmd.AddCommand(
		newSwarmSpawnCmd(rt),
		newSwarmStatusCmd(rt),
		newSwarmWaitCmd(rt),
		newSwarmReassignCmd(rt),
		newSwarmCompleteCmd(rt),
		newSwarmCancelCmd(rt),
	)
	return swarmCmd
}

func bindStartFlags(cmd *cobra.Command, opts *swarmSpawnOpts) {
	cmd.Flags().StringVar(&opts.to, "to", "", "Target Bot name, bot:<name>, bot_id, or session_id")
	cmd.Flags().StringVar(&opts.title, "title", "", "Task title (required for single dispatch)")
	cmd.Flags().StringVar(&opts.swarmID, "swarm-id", "", "Optional coordination scope ID")
	cmd.Flags().StringVar(&opts.specJSON, "spec-json", "", "Optional JSON object task specification")
	cmd.Flags().StringVar(&opts.workItemID, "item", "", "Optional linked WorkItem ID")
	cmd.Flags().StringVar(&opts.workItemID, "work-item", "", "Optional linked WorkItem ID")
	cmd.Flags().StringVar(&opts.workItemID, "work-item-id", "", "Optional linked WorkItem ID")
	cmd.Flags().StringVar(&opts.worktreeID, "worktree", "", "Optional linked Worktree ID")
	cmd.Flags().StringVar(&opts.worktreeID, "worktree-id", "", "Optional linked Worktree ID")
	cmd.Flags().StringVar(&opts.worktreeMode, "worktree-mode", "", "Optional worktree mode: none|new_child|existing_shared_readonly|existing_exclusive (default: none)")
	cmd.Flags().StringVar(&opts.harnessID, "harness", "", "Optional session-level harness override")
	cmd.Flags().StringVar(&opts.model, "model", "", "Optional session-level model override (validated against configured pool)")
	cmd.Flags().StringVar(&opts.thinking, "thinking", "", "Optional session-level thinking effort override")
	cmd.Flags().Float64Var(&opts.waitTimeout, "wait-timeout", 0, "Arm a persistent one-shot timeout event wait in seconds (1-86400)")
	cmd.Flags().StringVar(&opts.waitNote, "wait-note", "", "Optional note attached to the armed event wait")
	cmd.Flags().Int64Var(&opts.maxAttempts, "max-attempts", 0, "Maximum attempts (1-10)")
	cmd.Flags().BoolVar(&opts.stdinJSONL, "stdin-jsonl", false, "Read JSONL task specs from stdin for batch fan-out")
	cmd.Flags().BoolVar(&opts.stdinLines, "stdin-lines", false, "Read plain lines from stdin and fan out with --to")
	cmd.Flags().StringVar(&opts.titleTemplate, "title-template", opts.titleTemplate, "Title template for --stdin-lines (uses {item})")
	cmd.Flags().BoolVar(&opts.dispatchRun, "dispatch-run", true, "Immediately schedule dispatched task runs")
}

func newSwarmSpawnCmd(rt *cliRuntime) *cobra.Command {
	opts := &swarmSpawnOpts{
		titleTemplate: "{item}",
		dispatchRun:   true,
	}
	cmd := &cobra.Command{
		Use:   "spawn",
		Short: "Dispatch a task or fan out batch tasks from stdin",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runDelegateOrSwarmStart(cmd, rt, opts, "/internal/v1/swarm/spawn")
		},
	}
	bindStartFlags(cmd, opts)
	return cmd
}

func runDelegateOrSwarmStart(cmd *cobra.Command, rt *cliRuntime, opts *swarmSpawnOpts, endpoint string) error {
	const hint = "ello delegate start --to 'bot:<name>' --title '<task>' [--item '<wi_id>'] [--worktree-mode none|new_child|existing_exclusive|existing_shared_readonly] [--model '<id>'] [--wait-timeout 600] --json"
	if opts.stdinJSONL && opts.stdinLines {
		return rt.failValidation("Specify at most one of --stdin-jsonl or --stdin-lines.", hint)
	}
	wtMode := strings.TrimSpace(opts.worktreeMode)
	if wtMode != "" && !slices.Contains(validSwarmWorktreeModes, wtMode) {
		return rt.failValidation(fmt.Sprintf("Invalid --worktree-mode %q (allowed: none, new_child, existing_shared_readonly, existing_exclusive).", wtMode), hint)
	}
	if cmd.Flags().Changed("max-attempts") && (opts.maxAttempts < 1 || opts.maxAttempts > 10) {
		return rt.failValidation("--max-attempts must be between 1 and 10.", hint)
	}
	if cmd.Flags().Changed("wait-timeout") && (opts.waitTimeout <= 0 || opts.waitTimeout > 86400) {
		return rt.failValidation("--wait-timeout must be between 1 and 86400 seconds.", hint)
	}
	baseSpec, err := parseJSONObjectOption(opts.specJSON, "--spec-json")
	if err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	defaults := swarmSpawnDefaults{
		to:           strings.TrimSpace(opts.to),
		workItemID:   strings.TrimSpace(opts.workItemID),
		worktreeID:   strings.TrimSpace(opts.worktreeID),
		worktreeMode: wtMode,
		harnessID:    strings.TrimSpace(opts.harnessID),
		model:        strings.TrimSpace(opts.model),
		thinking:     strings.TrimSpace(opts.thinking),
		maxAttempts:  opts.maxAttempts,
	}

	req := &swarmSpawnWireRequest{
		SwarmID:     strings.TrimSpace(opts.swarmID),
		WaitNote:    strings.TrimSpace(opts.waitNote),
		DispatchRun: opts.dispatchRun,
	}
	if cmd.Flags().Changed("wait-timeout") {
		tVal := opts.waitTimeout
		req.WaitTimeoutSeconds = &tVal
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
		req.HarnessID = defaults.harnessID
		req.Model = defaults.model
		req.ThinkingEffort = defaults.thinking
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
	if err := tr.DoJSON(cmd.Context(), http.MethodPost, endpoint, nil, req, &resp); err != nil {
		return rt.failAPI(err, hint)
	}
	return renderSwarmSpawnResult(rt, resp)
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
		if item.HarnessID == "" {
			item.HarnessID = defaults.harnessID
		}
		if item.Model == "" {
			item.Model = defaults.model
		}
		if item.ThinkingEffort == "" {
			item.ThinkingEffort = defaults.thinking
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
		items = append(items, swarmSpawnWireItem{
			To:             defaults.to,
			Title:          strings.ReplaceAll(titleTemplate, "{item}", line),
			Spec:           encodedSpec,
			WorkItemID:     defaults.workItemID,
			WorktreeID:     defaults.worktreeID,
			WorktreeMode:   defaults.worktreeMode,
			HarnessID:      defaults.harnessID,
			Model:          defaults.model,
			ThinkingEffort: defaults.thinking,
			MaxAttempts:    defaults.maxAttempts,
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
		taskID  string
		status  string
		limit   int
	)
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Query delegated tasks, active dispatches, and status counts",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello swarm status [--swarm-id '<id>'] [--task '<id>'] [--status pending|running|blocked|completed|failed|cancelled] [--limit 100] --json"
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
				TaskID:  strings.TrimSpace(taskID),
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
	cmd.Flags().StringVar(&taskID, "task", "", "Optional task ID to inspect")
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
		fresh       bool
		dispatchRun bool
	)
	cmd := &cobra.Command{
		Use:   "reassign",
		Short: "Reassign a task with a new fencing dispatch token",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello swarm reassign --task '<task_id>' --to '<Bot Name>' [--fresh] [--reason '<why>'] --json"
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
				Fresh:       fresh,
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
	cmd.Flags().StringVar(&reason, "reason", "", "Reason or instruction for reassignment")
	cmd.Flags().BoolVar(&fresh, "fresh", false, "Open a brand-new blank session instead of continuing the prior session")
	cmd.Flags().BoolVar(&dispatchRun, "dispatch-run", true, "Immediately schedule the new assignee run")
	return cmd
}

func newSwarmCompleteCmd(rt *cliRuntime) *cobra.Command {
	var (
		taskID     string
		dispatchID string
		status     string
		resultJSON string
		summary    string
		artifacts  []string
		swarmID    string
	)
	cmd := &cobra.Command{
		Use:   "complete",
		Short: "Report task progress or completion using the authoritative dispatch fencing token",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello swarm complete --task '<task_id>' --dispatch '<dispatch_id>' [--status completed|failed|blocked|running] [--summary '<text>'] --json"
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
			resp, err := client.SwarmComplete(cmd.Context(), &api.SwarmCompleteRequest{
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
	cmd.Flags().StringVar(&resultJSON, "result-json", "", "Optional structured JSON object output")
	cmd.Flags().StringVar(&summary, "summary", "", "Optional concise summary")
	cmd.Flags().StringArrayVar(&artifacts, "artifact", nil, "Repeatable output pointer formatted as kind:ref[:label]")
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
		Short: "Cancel a task and stop any active or queued worker run",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello swarm cancel --task '<task_id>' [--reason '<why>'] --json"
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
		Short: "Synchronously wait for a task to settle",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello swarm wait --task '<stask_id>' [--until terminal|actionable] [--timeout 300] --json"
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
			resp, err := client.SwarmWait(cmd.Context(), req)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return renderSwarmWaitResult(rt, resp)
		},
	}
	cmd.Flags().StringVar(&taskID, "task", "", "Target task ID (stask_...)")
	cmd.Flags().StringVar(&until, "until", "terminal", "Target state condition: terminal|actionable")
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
	pairs := make([][2]string, 0, 8)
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
	pairs := make([][2]string, 0, 12)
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
	appendKVIfPresent(&pairs, "SESSION_REUSE_MODE", resp["session_reuse_mode"])
	appendKVIfPresent(&pairs, "EVENT_WAIT_ID", resp["event_wait_id"])
	appendKVIfPresent(&pairs, "DELIVERY_DISPOSITION", resp["delivery_disposition"])
	if len(pairs) == 0 {
		return p.WriteJSON(resp)
	}
	return p.WriteKV(pairs)
}

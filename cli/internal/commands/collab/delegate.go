package collab

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
	"github.com/LunaY77/ello/cli/internal/clictx"
	"github.com/LunaY77/ello/cli/internal/output"
)

const (
	defaultDelegateWaitSeconds    = 300.0
	delegateWaitHTTPTimeoutBuffer = 120 * time.Second
)

var (
	validDelegationStatuses         = []string{"pending", "running", "blocked", "completed", "failed", "cancelled"}
	validDelegationCompleteStatuses = []string{"completed", "failed", "blocked", "running"}
	validDelegationWorktreeModes    = []string{"none", "new_child", "existing_shared_readonly", "existing_exclusive"}
	validDelegationWaitUntilModes   = []string{"terminal", "actionable"}
)

type delegateStartOpts struct {
	to              string
	title           string
	instruction     string
	instructionFile string
	specJSON        string
	workItemID      string
	worktreeID      string
	worktreeMode    string
	harnessID       string
	model           string
	thinking        string
	waitTimeout     float64
	waitNote        string
	maxAttempts     int64
	stdinJSONL      bool
	stdinLines      bool
	titleTemplate   string
	dispatchRun     bool
	fromBotID       string
	fromSessionID   string
	idempotencyKey  string
}

type delegateStartWireItem struct {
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

type delegateStartWireRequest struct {
	To                 string                  `json:"to,omitempty"`
	Title              string                  `json:"title,omitempty"`
	Spec               json.RawMessage         `json:"spec,omitempty"`
	WorkItemID         string                  `json:"work_item_id,omitempty"`
	WorktreeID         string                  `json:"worktree_id,omitempty"`
	WorktreeMode       string                  `json:"worktree_mode,omitempty"`
	HarnessID          string                  `json:"harness_id,omitempty"`
	Model              string                  `json:"model,omitempty"`
	ThinkingEffort     string                  `json:"thinking_effort,omitempty"`
	WaitTimeoutSeconds *float64                `json:"wait_timeout_seconds,omitempty"`
	WaitNote           string                  `json:"wait_note,omitempty"`
	MaxAttempts        int64                   `json:"max_attempts,omitempty"`
	Items              []delegateStartWireItem `json:"items,omitempty"`
	DispatchRun        bool                    `json:"dispatch_run"`
	FromBotID          string                  `json:"from_bot_id,omitempty"`
	FromSessionID      string                  `json:"from_session_id,omitempty"`
}

type delegateStartDefaults struct {
	to           string
	workItemID   string
	worktreeID   string
	worktreeMode string
	harnessID    string
	model        string
	thinking     string
	maxAttempts  int64
}

func newDelegateCmd(rt *clictx.Runtime) *cobra.Command {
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

func newDelegateStartCmd(rt *clictx.Runtime) *cobra.Command {
	opts := &delegateStartOpts{
		titleTemplate: "{item}",
		dispatchRun:   true,
	}
	const hint = "ello delegate start --to '<bot_name>' --title '<task>' [--item '<wi_id>'] [--instruction '...'] [--worktree-mode none|new_child|existing_exclusive|existing_shared_readonly] [--harness <id>] [--model <id>] [--thinking <lvl>] [--wait-timeout 600] [--idempotency-key <k>] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "start",
		Short: "Start a delegated task on a peer Bot",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			return runDelegateStart(cmd, rt, opts, hint)
		}),
	}
	cmd.Flags().StringVar(&opts.to, "to", "", "Target Bot name, bot:<name>, bot_id, or session_id")
	cmd.Flags().StringVar(&opts.title, "title", "", "Task title (required for single delegation)")
	cmd.Flags().StringVar(&opts.instruction, "instruction", "", "Task instructions embedded into delegation spec")
	cmd.Flags().StringVar(&opts.instructionFile, "instruction-file", "", "Path to a local file containing task instructions")
	cmd.Flags().StringVar(&opts.specJSON, "spec-json", "", "Optional JSON object task specification")
	cmd.Flags().StringVar(&opts.workItemID, "item", "", "Optional linked WorkItem ID")
	cmd.Flags().StringVar(&opts.workItemID, "work-item", "", "Alias for --item")
	cmd.Flags().StringVar(&opts.worktreeID, "worktree", "", "Optional linked Worktree ID")
	cmd.Flags().StringVar(&opts.worktreeMode, "worktree-mode", "", "Worktree mode: none|new_child|existing_shared_readonly|existing_exclusive")
	cmd.Flags().StringVar(&opts.harnessID, "harness", "", "Optional session-level harness override")
	cmd.Flags().StringVar(&opts.model, "model", "", "Optional session-level model override")
	cmd.Flags().StringVar(&opts.thinking, "thinking", "", "Optional session-level thinking effort override")
	cmd.Flags().Float64Var(&opts.waitTimeout, "wait-timeout", 0, "Arm a persistent timeout event wait in seconds (1-86400)")
	cmd.Flags().StringVar(&opts.waitNote, "wait-note", "", "Optional note attached to the armed event wait")
	cmd.Flags().Int64Var(&opts.maxAttempts, "max-attempts", 0, "Maximum attempts (1-10)")
	cmd.Flags().BoolVar(&opts.stdinJSONL, "stdin-jsonl", false, "Read JSONL task specs from stdin for batch fan-out")
	cmd.Flags().BoolVar(&opts.stdinLines, "stdin-lines", false, "Read plain lines from stdin and fan out with --to")
	cmd.Flags().StringVar(&opts.titleTemplate, "title-template", opts.titleTemplate, "Title template for --stdin-lines (uses {item})")
	cmd.Flags().BoolVar(&opts.dispatchRun, "dispatch-run", true, "Immediately schedule dispatched task runs")
	cmd.Flags().StringVar(&opts.fromBotID, "from-bot", "", "Caller Bot ID (standalone host mode)")
	cmd.Flags().StringVar(&opts.fromSessionID, "from-session", "", "Caller session ID (standalone host mode)")
	cmd.Flags().StringVar(&opts.idempotencyKey, "idempotency-key", "", "Idempotency-Key header for safe retries")
	return cmd
}

func runDelegateStart(cmd *cobra.Command, rt *clictx.Runtime, opts *delegateStartOpts, hint string) error {
	resolvedInstruction, hasInstr, err := clictx.ResolveTextOrFile(cmd, "instruction", opts.instruction, "instruction-file", opts.instructionFile, clictx.MaxLocalFileBytes)
	if err != nil {
		return clictx.ValidationErr(err.Error())
	}
	baseSpec, err := clictx.ParseJSONObject(opts.specJSON, "--spec-json")
	if err != nil {
		return clictx.ValidationErr(err.Error())
	}
	wtMode := strings.TrimSpace(opts.worktreeMode)
	if err := clictx.Check(
		clictx.Reject(opts.stdinJSONL && opts.stdinLines, "Specify at most one of --stdin-jsonl or --stdin-lines."),
		clictx.NoControl("--to", opts.to),
		clictx.NoControl("--title", opts.title),
		clictx.OptionalResourceID("--item", opts.workItemID),
		clictx.OptionalResourceID("--worktree", opts.worktreeID),
		clictx.OptionalResourceID("--from-session", opts.fromSessionID),
		clictx.IdempotencyKey(opts.idempotencyKey),
		clictx.OneOf("--worktree-mode", wtMode, validDelegationWorktreeModes),
		clictx.When(cmd.Flags().Changed("max-attempts"), clictx.IntRange("--max-attempts", int(opts.maxAttempts), 1, 10)),
		clictx.When(cmd.Flags().Changed("wait-timeout"), clictx.FloatPositiveRange("--wait-timeout", opts.waitTimeout, 86400, "seconds")),
		clictx.When(hasInstr, clictx.TextInput("--instruction", resolvedInstruction)),
	); err != nil {
		return err
	}
	if hasInstr && strings.TrimSpace(resolvedInstruction) != "" {
		baseSpec, err = mergeInstructionIntoSpec(baseSpec, resolvedInstruction)
		if err != nil {
			return clictx.ValidationErr(err.Error())
		}
	}

	req, err := buildDelegateStartRequest(cmd, opts, wtMode, baseSpec)
	if err != nil {
		return clictx.ValidationErr(err.Error())
	}

	return rt.ExecMutation(cmd, hint, clictx.MutationSpec{
		Method:         http.MethodPost,
		Path:           "/v1/delegate/start",
		IdempotencyKey: opts.idempotencyKey,
		Body:           req,
	}, func(client *api.Client, _ clictx.CallerContext) (any, clictx.ResultOptions, error) {
		resp, callErr := client.DelegateStart(cmd.Context(), req)
		if callErr != nil {
			return nil, clictx.ResultOptions{}, callErr
		}
		resp = clictx.EnsureSuccessOK(resp)
		taskID := clictx.FirstNonEmpty(clictx.MapString(resp, "task_id"), clictx.NestedMapString(resp, "task", "id"))
		if taskID != "" {
			if _, exists := resp["id"]; !exists {
				resp["id"] = taskID
			}
			if _, exists := resp["delegation_id"]; !exists {
				resp["delegation_id"] = taskID
			}
		}
		resOpts := clictx.ResultOptions{
			Guidance: "Delegation started. End this turn to wait for event wakeup rather than polling in a loop.",
		}
		if taskID != "" {
			resOpts.NextActions = []output.NextAction{
				{Command: "ello delegate status " + taskID, Description: "Inspect delegation progress"},
				{Command: "ello delegate cancel " + taskID, Description: "Cancel delegation if needed"},
			}
		}
		return resp, resOpts, nil
	})
}

func buildDelegateStartRequest(cmd *cobra.Command, opts *delegateStartOpts, wtMode string, baseSpec json.RawMessage) (*delegateStartWireRequest, error) {
	defaults := delegateStartDefaults{
		to:           strings.TrimSpace(opts.to),
		workItemID:   strings.TrimSpace(opts.workItemID),
		worktreeID:   strings.TrimSpace(opts.worktreeID),
		worktreeMode: wtMode,
		harnessID:    strings.TrimSpace(opts.harnessID),
		model:        strings.TrimSpace(opts.model),
		thinking:     strings.TrimSpace(opts.thinking),
		maxAttempts:  opts.maxAttempts,
	}
	req := &delegateStartWireRequest{
		WaitNote:      strings.TrimSpace(opts.waitNote),
		DispatchRun:   opts.dispatchRun,
		FromBotID:     strings.TrimSpace(opts.fromBotID),
		FromSessionID: strings.TrimSpace(opts.fromSessionID),
	}
	if cmd.Flags().Changed("wait-timeout") {
		tVal := opts.waitTimeout
		req.WaitTimeoutSeconds = &tVal
	}
	switch {
	case opts.stdinJSONL:
		items, err := readStdinJSONLItems(cmd.InOrStdin(), defaults)
		if err != nil {
			return nil, err
		}
		req.Items = items
	case opts.stdinLines:
		items, err := readStdinPlainLines(cmd.InOrStdin(), opts.titleTemplate, baseSpec, defaults)
		if err != nil {
			return nil, err
		}
		req.Items = items
	default:
		if defaults.to == "" || strings.TrimSpace(opts.title) == "" {
			return nil, fmt.Errorf("--to and --title are required unless --stdin-jsonl or --stdin-lines is set")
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
	return req, nil
}

func mergeInstructionIntoSpec(baseSpec json.RawMessage, instruction string) (json.RawMessage, error) {
	m := make(map[string]any)
	if len(baseSpec) > 0 {
		if err := json.Unmarshal(baseSpec, &m); err != nil {
			return nil, fmt.Errorf("decode --spec-json: %w", err)
		}
	}
	m["instruction"] = instruction
	raw, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("encode delegation spec: %w", err)
	}
	return json.RawMessage(raw), nil
}

func readStdinJSONLItems(in io.Reader, defaults delegateStartDefaults) ([]delegateStartWireItem, error) {
	lines, err := readNonEmptyLines(in)
	if err != nil {
		return nil, err
	}
	if len(lines) == 0 {
		return nil, fmt.Errorf("--stdin-jsonl received no non-empty JSONL lines from stdin")
	}
	items := make([]delegateStartWireItem, 0, len(lines))
	for i, line := range lines {
		var item delegateStartWireItem
		if err := json.Unmarshal([]byte(line), &item); err != nil {
			return nil, fmt.Errorf("invalid JSON on stdin line %d: %w", i+1, err)
		}
		item.To = clictx.FirstNonEmpty(item.To, defaults.to)
		item.WorkItemID = clictx.FirstNonEmpty(item.WorkItemID, defaults.workItemID)
		item.WorktreeID = clictx.FirstNonEmpty(item.WorktreeID, defaults.worktreeID)
		item.WorktreeMode = clictx.FirstNonEmpty(item.WorktreeMode, defaults.worktreeMode)
		item.HarnessID = clictx.FirstNonEmpty(item.HarnessID, defaults.harnessID)
		item.Model = clictx.FirstNonEmpty(item.Model, defaults.model)
		item.ThinkingEffort = clictx.FirstNonEmpty(item.ThinkingEffort, defaults.thinking)
		if item.MaxAttempts <= 0 && defaults.maxAttempts > 0 {
			item.MaxAttempts = defaults.maxAttempts
		}
		if item.WorktreeMode != "" && !slices.Contains(validDelegationWorktreeModes, strings.TrimSpace(item.WorktreeMode)) {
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

func readStdinPlainLines(in io.Reader, titleTemplate string, baseSpec json.RawMessage, defaults delegateStartDefaults) ([]delegateStartWireItem, error) {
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
	items := make([]delegateStartWireItem, 0, len(lines))
	for _, line := range lines {
		specMap := make(map[string]any, len(baseMap)+1)
		maps.Copy(specMap, baseMap)
		specMap["item"] = line
		encodedSpec, err := json.Marshal(specMap)
		if err != nil {
			return nil, fmt.Errorf("encode line spec: %w", err)
		}
		items = append(items, delegateStartWireItem{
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

func newDelegateFollowupCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		to              string
		instruction     string
		instructionFile string
		fresh           bool
		worktreeID      string
		harnessID       string
		model           string
		thinking        string
		waitTimeout     float64
		waitNote        string
		dispatchRun     bool
		fromBotID       string
		fromSessionID   string
	)
	const hint = "ello delegate followup <delegation_id> [--instruction '<text>' | --instruction-file <path>] [--to '<bot>'] [--fresh] [--harness <id>] [--model '<id>'] [--thinking <lvl>] [--wait-timeout 600] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "followup <delegation_id>",
		Short: "Continue a delegation on the original session (or --fresh for a blank session)",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			delegationID := strings.TrimSpace(args[0])
			resolvedInstr, hasInstr, err := clictx.ResolveTextOrFile(cmd, "instruction", instruction, "instruction-file", instructionFile, clictx.MaxLocalFileBytes)
			if err != nil {
				return clictx.ValidationErr(err.Error())
			}
			if err := clictx.Check(
				clictx.ResourceID("delegation_id", delegationID),
				clictx.NoControl("--to", to),
				clictx.OptionalResourceID("--worktree", worktreeID),
				clictx.When(cmd.Flags().Changed("wait-timeout"), clictx.FloatPositiveRange("--wait-timeout", waitTimeout, 86400, "seconds")),
				clictx.When(hasInstr, clictx.TextInput("--instruction", resolvedInstr)),
			); err != nil {
				return err
			}
			req := &api.DelegationFollowupRequest{
				TaskID:         delegationID,
				To:             strings.TrimSpace(to),
				FromBotID:      strings.TrimSpace(fromBotID),
				FromSessionID:  strings.TrimSpace(fromSessionID),
				WorktreeID:     strings.TrimSpace(worktreeID),
				Instruction:    resolvedInstr,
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
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method: http.MethodPost,
				Path:   "/v1/delegate/followup",
				Body:   req,
			}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
				return client.DelegateFollowup(cmd.Context(), req)
			})
		}),
	}
	cmd.Flags().StringVar(&to, "to", "", "Optional new target Bot (defaults to current assignee)")
	cmd.Flags().StringVar(&instruction, "instruction", "", "Follow-up instruction for the worker")
	cmd.Flags().StringVar(&instructionFile, "instruction-file", "", "Path to a local file containing follow-up instructions")
	cmd.Flags().BoolVar(&fresh, "fresh", false, "Open a blank new session instead of reusing the prior session")
	cmd.Flags().StringVar(&worktreeID, "worktree", "", "Optional worktree ID override")
	cmd.Flags().StringVar(&harnessID, "harness", "", "Optional session-level harness override")
	cmd.Flags().StringVar(&model, "model", "", "Optional session-level model override")
	cmd.Flags().StringVar(&thinking, "thinking", "", "Optional session-level thinking effort override")
	cmd.Flags().Float64Var(&waitTimeout, "wait-timeout", 0, "Arm a persistent timeout event wait in seconds (1-86400)")
	cmd.Flags().StringVar(&waitNote, "wait-note", "", "Optional note attached to the armed event wait")
	cmd.Flags().BoolVar(&dispatchRun, "dispatch-run", true, "Immediately schedule the worker run")
	cmd.Flags().StringVar(&fromBotID, "from-bot", "", "Caller Bot ID (standalone host mode)")
	cmd.Flags().StringVar(&fromSessionID, "from-session", "", "Caller session ID (standalone host mode)")
	return cmd
}

func newDelegateStatusCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		status          string
		limit           int32
		callerSessionID string
	)
	const hint = "ello delegate status [delegation_id] [--status pending|running|blocked|completed|failed|cancelled] [--limit 100] [--fields <cols>]"
	cmd := &cobra.Command{
		Use:   "status [delegation_id]",
		Short: "Inspect one or all delegated tasks and active dispatches",
		Args:  cobra.MaximumNArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			var delegationID string
			if len(args) == 1 {
				delegationID = strings.TrimSpace(args[0])
			}
			if err := clictx.Check(
				clictx.When(len(args) == 1, clictx.ResourceID("delegation_id", delegationID)),
				clictx.OneOf("--status", status, validDelegationStatuses),
				clictx.IntRange("--limit", int(limit), 1, 200),
				clictx.OptionalResourceID("--caller-session", callerSessionID),
			); err != nil {
				return err
			}
			client, _, err := rt.V1Client(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.DelegateStatus(cmd.Context(), &api.DelegationStatusRequest{
				TaskId:          delegationID,
				CallerSessionId: strings.TrimSpace(callerSessionID),
				Status:          status,
				Limit:           limit,
			})
			if err != nil {
				return err
			}
			return rt.WriteResult(cmd, resp)
		}),
	}
	cmd.Flags().StringVar(&status, "status", "", "Filter delegations by status")
	cmd.Flags().Int32Var(&limit, "limit", 100, "Maximum delegations to return (1-200)")
	cmd.Flags().StringVar(&callerSessionID, "caller-session", "", "Filter by coordinator session ID (standalone host mode)")
	return cmd
}

func newDelegateWaitCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		until          string
		timeoutSeconds float64
		fromBotID      string
		fromSessionID  string
	)
	const hint = "ello delegate wait <delegation_id> [--until terminal|actionable] [--timeout 300]"
	cmd := &cobra.Command{
		Use:   "wait <delegation_id>",
		Short: "Synchronously wait for a delegation to settle",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			delegationID := strings.TrimSpace(args[0])
			cleanUntil := clictx.FirstNonEmpty(until, "terminal")
			timeoutChanged := cmd.Flags().Changed("timeout")
			if err := clictx.Check(
				clictx.ResourceID("delegation_id", delegationID),
				clictx.RequiredOneOf("--until", cleanUntil, validDelegationWaitUntilModes),
				clictx.When(timeoutChanged, clictx.FloatPositiveRange("--timeout", timeoutSeconds, 3600, "seconds")),
			); err != nil {
				return err
			}
			waitWindow := defaultDelegateWaitSeconds
			if timeoutChanged {
				waitWindow = timeoutSeconds
			}
			httpTimeout := time.Duration(waitWindow*float64(time.Second)) + delegateWaitHTTPTimeoutBuffer
			client, _, err := rt.V1ClientWithTimeout(cmd, hint, httpTimeout)
			if err != nil {
				return err
			}
			req := &api.WaitDelegationRequest{
				TaskId:        delegationID,
				FromBotId:     strings.TrimSpace(fromBotID),
				FromSessionId: strings.TrimSpace(fromSessionID),
				Until:         cleanUntil,
			}
			if timeoutChanged {
				req.TimeoutSeconds = timeoutSeconds
			}
			resp, err := client.DelegateWait(cmd.Context(), req)
			if err != nil {
				return err
			}
			return rt.WriteResult(cmd, resp)
		}),
	}
	cmd.Flags().StringVar(&until, "until", "terminal", "Target state condition: terminal|actionable")
	cmd.Flags().Float64Var(&timeoutSeconds, "timeout", defaultDelegateWaitSeconds, "Wait timeout in seconds (1-3600)")
	cmd.Flags().StringVar(&fromBotID, "from-bot", "", "Caller Bot ID (standalone host mode)")
	cmd.Flags().StringVar(&fromSessionID, "from-session", "", "Caller session ID (standalone host mode)")
	return cmd
}

func newDelegateDoneCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		dispatchID    string
		status        string
		summary       string
		artifacts     []string
		resultJSON    string
		fromBotID     string
		fromSessionID string
	)
	const hint = "ello delegate done <delegation_id> [--status completed|failed|blocked|running] [--summary '<text>'] [--artifact 'kind:ref[:label]'] [--result-json '{...}'] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "done <delegation_id>",
		Short: "Report completion, progress, or failure for a delegation",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			delegationID := strings.TrimSpace(args[0])
			parsedResult, err := clictx.ParseJSONObject(resultJSON, "--result-json")
			if err != nil {
				return clictx.ValidationErr(err.Error())
			}
			parsedArtifacts, err := parseArtifactFlagSpecs(artifacts)
			if err != nil {
				return clictx.ValidationErr(err.Error())
			}
			if err := clictx.Check(
				clictx.ResourceID("delegation_id", delegationID),
				clictx.RequiredOneOf("--status", status, validDelegationCompleteStatuses),
				clictx.TextInput("--summary", summary),
			); err != nil {
				return err
			}

			req := &api.DelegationDoneRequest{
				TaskID:        delegationID,
				DispatchID:    strings.TrimSpace(dispatchID),
				FromBotID:     strings.TrimSpace(fromBotID),
				FromSessionID: strings.TrimSpace(fromSessionID),
				Status:        status,
				Result:        parsedResult,
				Summary:       summary,
				Artifacts:     parsedArtifacts,
			}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method: http.MethodPost,
				Path:   "/v1/delegate/done",
				Body:   req,
			}, func(client *api.Client, caller clictx.CallerContext) (any, error) {
				resolvedDispatch := clictx.FirstNonEmpty(req.DispatchID, caller.DispatchID)
				if resolvedDispatch == "" && caller.IsAgentRun {
					if rErr := rt.ResolveCallerIdentity(cmd.Context(), client, &caller); rErr == nil {
						resolvedDispatch = caller.DispatchID
					}
				}
				if resolvedDispatch == "" {
					return nil, clictx.ValidationErr("Missing --dispatch <dispatch_id> (and ELLO_DISPATCH_ID is not set).")
				}
				req.DispatchID = resolvedDispatch
				return client.DelegateDone(cmd.Context(), req)
			})
		}),
	}
	cmd.Flags().StringVar(&dispatchID, "dispatch", "", "Dispatch fencing token (defaults to ELLO_DISPATCH_ID)")
	cmd.Flags().StringVar(&status, "status", "completed", "Outcome status: completed|failed|blocked|running")
	cmd.Flags().StringVar(&summary, "summary", "", "Concise delivery or failure summary")
	cmd.Flags().StringArrayVar(&artifacts, "artifact", nil, "Repeatable output pointer formatted as kind:ref or kind:ref:label")
	cmd.Flags().StringVar(&resultJSON, "result-json", "", "Optional structured JSON object output")
	cmd.Flags().StringVar(&fromBotID, "from-bot", "", "Caller Bot ID (standalone host mode)")
	cmd.Flags().StringVar(&fromSessionID, "from-session", "", "Caller session ID (standalone host mode)")
	return cmd
}

func newDelegateCancelCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		reason        string
		fromBotID     string
		fromSessionID string
	)
	const hint = "ello delegate cancel <delegation_id> [--reason '<why>'] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "cancel <delegation_id>",
		Short: "Cancel a delegation and stop its worker run",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			delegationID := strings.TrimSpace(args[0])
			if err := clictx.Check(
				clictx.ResourceID("delegation_id", delegationID),
				clictx.TextInput("--reason", reason),
			); err != nil {
				return err
			}
			req := &api.CancelDelegationRequest{
				TaskId:        delegationID,
				FromBotId:     strings.TrimSpace(fromBotID),
				FromSessionId: strings.TrimSpace(fromSessionID),
				Reason:        strings.TrimSpace(reason),
			}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method: http.MethodPost,
				Path:   "/v1/delegate/cancel",
				Body:   req,
			}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
				return client.DelegateCancel(cmd.Context(), req)
			})
		}),
	}
	cmd.Flags().StringVar(&reason, "reason", "", "Optional cancellation reason")
	cmd.Flags().StringVar(&fromBotID, "from-bot", "", "Caller Bot ID (standalone host mode)")
	cmd.Flags().StringVar(&fromSessionID, "from-session", "", "Caller session ID (standalone host mode)")
	return cmd
}

// parseArtifactFlagSpecs parses repeatable `--artifact kind:ref[:label]` flags
// while preserving URLs such as `url:https://...`.
func parseArtifactFlagSpecs(specs []string) ([]api.DelegationArtifactHandle, error) {
	if len(specs) == 0 {
		return nil, nil
	}
	out := make([]api.DelegationArtifactHandle, 0, len(specs))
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
		if !strings.HasPrefix(ref, "http://") && !strings.HasPrefix(ref, "https://") {
			if r, lbl, hasLabel := strings.Cut(ref, ":"); hasLabel {
				ref = strings.TrimSpace(r)
				label = strings.TrimSpace(lbl)
			}
		}
		out = append(out, api.DelegationArtifactHandle{Kind: k, Ref: ref, Label: label})
	}
	return out, nil
}

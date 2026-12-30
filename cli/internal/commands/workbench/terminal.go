package workbench

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
	"github.com/LunaY77/ello/cli/internal/clictx"
	"github.com/LunaY77/ello/cli/internal/output"
)

var (
	validTerminalLeases = []string{"run", "session", "acceptance", "manual"}
	validTerminalSplits = []string{"right", "current"}
	validWaitForModes   = []string{"exit", "port", "http", "regex"}
)

const (
	defaultTerminalLines       = 80
	maxTerminalLines           = 2000
	terminalKillMinTimeout     = 15 * time.Second
	terminalCleanupHTTPTimeout = 30 * time.Second
)

type terminalRunOpts struct {
	cmd            string
	command        string
	name           string
	reuse          bool
	waitPort       int32
	readyPort      int32
	waitHTTP       string
	readyHTTP      string
	waitPattern    string
	readyRegex     string
	waitExit       bool
	tailLines      int32
	timeoutSec     float64
	lease          string
	leaseID        string
	itemID         string
	focus          bool
	split          string
	cwd            string
	botID          string
	sessionID      string
	worktreeID     string
	idempotencyKey string
}

type terminalWaitOpts struct {
	terminalID  string
	waitFor     string
	waitPattern string
	readyRegex  string
	waitPort    int32
	readyPort   int32
	waitHTTP    string
	readyHTTP   string
	waitExit    bool
	timeoutSec  float64
	lines       int32
	botID       string
	sessionID   string
	worktreeID  string
}

type terminalStageOpts struct {
	cmd         string
	command     string
	name        string
	reuse       bool
	waitPort    int32
	readyPort   int32
	waitHTTP    string
	readyHTTP   string
	waitPattern string
	readyRegex  string
	url         string
	timeoutSec  float64
	lease       string
	itemID      string
	split       string
	reuseOrigin bool
	focus       bool
	noOpen      bool
	title       string
	summary     string
	cwd         string
	botID       string
	sessionID   string
	worktreeID  string
}

func newTerminalCmd(rt *clictx.Runtime) *cobra.Command {
	termCmd := &cobra.Command{
		Use:   "terminal",
		Short: "Run, read, wait, kill, list, clean up, and stage managed PTY terminals",
	}
	termCmd.AddCommand(
		newTerminalRunCmd(rt),
		newTerminalReadCmd(rt),
		newTerminalWaitCmd(rt),
		newTerminalKillCmd(rt),
		newTerminalListCmd(rt),
		newTerminalCleanupCmd(rt),
		newTerminalStageCmd(rt),
	)
	return termCmd
}

func resolveHostBotID(cmd *cobra.Command, client *api.Client, caller clictx.CallerContext, botID string) (string, error) {
	clean := strings.TrimSpace(botID)
	if !caller.IsAgentRun && clean != "" {
		return clictx.ResolveBotExact(cmd.Context(), client, clean)
	}
	return clean, nil
}

func resolveReadinessFlags(readyPort, waitPort int32, readyHTTP, waitHTTP, readyRegex, waitPattern string) (int32, string, string, error) {
	port, err := clictx.ResolveInt32Alias(readyPort, waitPort, "--ready-port", "--wait-port")
	if err != nil {
		return 0, "", "", err
	}
	httpProbe, err := clictx.ResolveStringAlias(readyHTTP, waitHTTP, "--ready-http", "--wait-http")
	if err != nil {
		return 0, "", "", err
	}
	pattern, err := clictx.ResolveStringAlias(readyRegex, waitPattern, "--ready-regex", "--wait-pattern")
	if err != nil {
		return 0, "", "", err
	}
	return port, httpProbe, pattern, nil
}

func newTerminalRunCmd(rt *clictx.Runtime) *cobra.Command {
	opts := &terminalRunOpts{
		tailLines:  defaultTerminalLines,
		timeoutSec: 30.0,
		lease:      "run",
		split:      "right",
	}
	const hint = "ello terminal run --command '<shell>' [--wait-exit | --ready-port <p> | --ready-http <url> | --ready-regex <re>] [--timeout 30] [--bot <name> --session <session_id>] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "run",
		Short: "Run a shell command in a managed PTY with readiness probes or exit wait",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			return runTerminalRun(cmd, rt, opts, hint)
		}),
	}
	cmd.Flags().StringVar(&opts.command, "command", "", "Shell command to execute in managed PTY")
	cmd.Flags().StringVar(&opts.cmd, "cmd", "", "Alias for --command")
	cmd.Flags().StringVar(&opts.name, "name", "", "Terminal tab label (used with --reuse)")
	cmd.Flags().BoolVar(&opts.reuse, "reuse", false, "Reuse an existing running terminal with the same name")
	cmd.Flags().Int32Var(&opts.readyPort, "ready-port", 0, "Wait for local TCP port readiness (1-65535)")
	cmd.Flags().Int32Var(&opts.waitPort, "wait-port", 0, "Alias for --ready-port")
	cmd.Flags().StringVar(&opts.readyHTTP, "ready-http", "", "Wait for HTTP 2xx/3xx probe (URL or /path)")
	cmd.Flags().StringVar(&opts.waitHTTP, "wait-http", "", "Alias for --ready-http")
	cmd.Flags().StringVar(&opts.readyRegex, "ready-regex", "", "Wait for PTY output matching regex")
	cmd.Flags().StringVar(&opts.waitPattern, "wait-pattern", "", "Alias for --ready-regex")
	cmd.Flags().BoolVar(&opts.waitExit, "wait-exit", false, "Wait until the process exits (non-zero child exit returns CLI exit code 1)")
	cmd.Flags().Int32Var(&opts.tailLines, "lines", opts.tailLines, "Trailing output lines to return (1-2000)")
	cmd.Flags().Float64Var(&opts.timeoutSec, "timeout", opts.timeoutSec, "Readiness or exit wait timeout in seconds (0.5-300)")
	cmd.Flags().StringVar(&opts.lease, "lease", opts.lease, "Lease level: run|session|acceptance|manual")
	cmd.Flags().StringVar(&opts.leaseID, "lease-id", "", "Attach terminal to an existing lease ID")
	cmd.Flags().StringVar(&opts.itemID, "item-id", "", "Bind lease to a WorkItem ID")
	cmd.Flags().BoolVar(&opts.focus, "focus", false, "Focus the terminal tab on launch")
	cmd.Flags().StringVar(&opts.split, "split", opts.split, "Target pane split: right|current")
	cmd.Flags().StringVar(&opts.cwd, "cwd", "", "Optional relative working directory")
	cmd.Flags().StringVar(&opts.botID, "bot", "", "Target Bot ID or name (standalone host mode)")
	cmd.Flags().StringVar(&opts.sessionID, "session", "", "Target session ID (standalone host mode)")
	cmd.Flags().StringVar(&opts.worktreeID, "worktree", "", "Optional worktree ID (standalone host mode)")
	cmd.Flags().StringVar(&opts.idempotencyKey, "idempotency-key", "", "Idempotency-Key header for safe retries")
	return cmd
}

func runTerminalRun(cmd *cobra.Command, rt *clictx.Runtime, opts *terminalRunOpts, hint string) error {
	shellCmd, err := clictx.ResolveStringAlias(opts.command, opts.cmd, "--command", "--cmd")
	if err != nil {
		return clictx.ValidationErr(err.Error())
	}
	resolvedPort, resolvedHTTP, resolvedPattern, err := resolveReadinessFlags(
		opts.readyPort, opts.waitPort, opts.readyHTTP, opts.waitHTTP, opts.readyRegex, opts.waitPattern,
	)
	if err != nil {
		return clictx.ValidationErr(err.Error())
	}
	if err := clictx.Check(
		clictx.Required("--command", shellCmd),
		clictx.TextInput("--command", shellCmd),
		clictx.IntRange("--ready-port", int(resolvedPort), 0, 65535),
		clictx.FloatRange("--timeout", opts.timeoutSec, 0.5, 300.0, "seconds"),
		clictx.RequiredOneOf("--lease", opts.lease, validTerminalLeases),
		clictx.RequiredOneOf("--split", opts.split, validTerminalSplits),
		clictx.Reject(opts.waitExit && (resolvedPort > 0 || resolvedHTTP != ""), "--wait-exit cannot be combined with --ready-port or --ready-http."),
		clictx.IntRange("--lines", int(opts.tailLines), 1, maxTerminalLines),
		clictx.RelativeSubPath("--cwd", opts.cwd),
		clictx.OptionalResourceID("--lease-id", opts.leaseID),
		clictx.OptionalResourceID("--item-id", opts.itemID),
		clictx.OptionalResourceID("--session", opts.sessionID),
		clictx.OptionalResourceID("--worktree", opts.worktreeID),
		clictx.IdempotencyKey(opts.idempotencyKey),
	); err != nil {
		return err
	}

	payload := &api.WorkbenchTerminalRunRequest{
		Cmd:            shellCmd,
		Name:           strings.TrimSpace(opts.name),
		Reuse:          api.Ptr(opts.reuse),
		WaitHttp:       resolvedHTTP,
		WaitPattern:    resolvedPattern,
		TimeoutSeconds: api.Ptr(opts.timeoutSec),
		Lease:          opts.lease,
		LeaseId:        strings.TrimSpace(opts.leaseID),
		ItemId:         strings.TrimSpace(opts.itemID),
		Focus:          api.Ptr(opts.focus),
		Split:          opts.split,
		Cwd:            strings.TrimSpace(opts.cwd),
		BotId:          strings.TrimSpace(opts.botID),
		SessionId:      strings.TrimSpace(opts.sessionID),
		WorktreeId:     strings.TrimSpace(opts.worktreeID),
	}
	if resolvedPort > 0 {
		payload.WaitPort = api.Ptr(resolvedPort)
	}
	if opts.waitExit {
		payload.WaitExit = api.Ptr(true)
		payload.TailLines = api.Ptr(opts.tailLines)
	} else if cmd.Flags().Changed("lines") {
		payload.TailLines = api.Ptr(opts.tailLines)
	}

	if rt.IsDryRun() {
		var hdrs map[string]string
		if strings.TrimSpace(opts.idempotencyKey) != "" {
			hdrs = map[string]string{"Idempotency-Key": strings.TrimSpace(opts.idempotencyKey)}
		}
		return rt.EmitDryRun(cmd, http.MethodPost, "/v1/workbench/terminals/run", nil, hdrs, payload)
	}

	client, caller, err := rt.V1ClientWithTimeout(cmd, hint, time.Duration(opts.timeoutSec*float64(time.Second))+clictx.WaitTimeoutBuffer)
	if err != nil {
		return err
	}
	if !caller.IsAgentRun && (strings.TrimSpace(payload.BotId) == "" || strings.TrimSpace(payload.SessionId) == "") {
		return clictx.HostIdentityErr("--bot <name> --session <session_id>", "ello terminal run --bot <name> --session <session_id> --command '<shell>'")
	}
	payload.BotId, err = resolveHostBotID(cmd, client, caller, payload.BotId)
	if err != nil {
		return err
	}

	resp, err := client.WithIdempotencyKey(opts.idempotencyKey).TerminalRun(cmd.Context(), payload)
	if err != nil {
		return err
	}

	childFailed := (resp.CommandOK != nil && !*resp.CommandOK) || (resp.ExitCode != nil && *resp.ExitCode != 0)
	resOpts := clictx.ResultOptions{}
	if childFailed {
		exitCode := int32(1)
		if resp.ExitCode != nil {
			exitCode = *resp.ExitCode
		}
		resOpts.Guidance = fmt.Sprintf("Managed command exited with non-zero code %d. Inspect tail_output to diagnose the failure.", exitCode)
		if resp.TerminalID != "" {
			resOpts.NextActions = []output.NextAction{
				{Command: fmt.Sprintf("ello terminal read %s --lines 120", resp.TerminalID), Description: "Read more output from this terminal"},
			}
		}
	}
	if err := rt.WriteResult(cmd, resp, resOpts); err != nil {
		return err
	}
	if childFailed {
		code := int32(1)
		if resp.ExitCode != nil {
			code = *resp.ExitCode
		}
		return &clictx.ExitError{
			Code:     output.ExitRuntime,
			Err:      fmt.Errorf("terminal command failed with exit_code=%d", code),
			Reported: true,
		}
	}
	return nil
}

func newTerminalReadCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		terminalID string
		lines      int32 = defaultTerminalLines
		cursor     string
		botID      string
		sessionID  string
		worktreeID string
	)
	const hint = "ello terminal read <terminal_id> [--lines 80] [--cursor <line_offset>] [--bot <name> --session <session_id>] [--fields <cols>]"
	cmd := &cobra.Command{
		Use:   "read <terminal_id>",
		Short: "Read redacted tail output, exit code, and ports of a managed terminal",
		Args:  cobra.MaximumNArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			tid, err := resolveTerminalIDArg(terminalID, args)
			if err != nil {
				return clictx.ValidationErr(err.Error())
			}
			offset := 0
			if strings.TrimSpace(cursor) != "" {
				parsed, pErr := parseLineOffsetCursor(cursor)
				if pErr != nil {
					return clictx.ValidationErr(pErr.Error())
				}
				offset = parsed
			}
			if err := clictx.Check(
				clictx.ResourceID("terminal_id", tid),
				clictx.IntRange("--lines", int(lines), 1, maxTerminalLines),
				clictx.OptionalResourceID("--session", sessionID),
				clictx.OptionalResourceID("--worktree", worktreeID),
			); err != nil {
				return err
			}

			client, caller, err := rt.V1Client(cmd, hint)
			if err != nil {
				return err
			}
			if !caller.IsAgentRun && (strings.TrimSpace(botID) == "" || strings.TrimSpace(sessionID) == "") {
				return clictx.HostIdentityErr("--bot <name> --session <session_id>", fmt.Sprintf("ello terminal read %s --bot <name> --session <session_id>", tid))
			}
			resolvedBot, err := resolveHostBotID(cmd, client, caller, botID)
			if err != nil {
				return err
			}
			fetchLines := lines
			if offset > 0 {
				fetchLines = min(int32(offset)+lines, maxTerminalLines)
			}
			resp, err := client.WorkbenchTerminalRead(cmd.Context(), &api.WorkbenchTerminalReadRequest{
				TerminalId: tid,
				Lines:      api.Ptr(fetchLines),
				BotId:      resolvedBot,
				SessionId:  strings.TrimSpace(sessionID),
				WorktreeId: strings.TrimSpace(worktreeID),
			})
			if err != nil {
				return err
			}

			nextCursor := ""
			nextCmd := fmt.Sprintf("ello terminal read %s --lines %d", tid, max(20, lines/2))
			if offset > 0 && resp.Output != "" {
				sliced, hasMoreLines, nextOff := sliceOutputByLineCursor(resp.Output, offset, int(lines), resp.Truncated)
				resp.Output = sliced
				resp.TailOutput = sliced
				resp.Truncated = hasMoreLines
				if hasMoreLines {
					nextCursor = strconv.Itoa(nextOff)
					nextCmd = fmt.Sprintf("ello terminal read %s --lines %d --cursor %s", tid, lines, nextCursor)
				}
			} else if resp.Output != "" && resp.Truncated {
				lineCount := len(strings.Split(resp.Output, "\n"))
				if lineCount < maxTerminalLines {
					nextCursor = strconv.Itoa(lineCount)
					nextCmd = fmt.Sprintf("ello terminal read %s --lines %d --cursor %s", tid, lines, nextCursor)
				}
			}
			return rt.WriteResult(cmd, struct {
				*api.WorkbenchTerminalReadResponse
				NextCursor string `json:"next_cursor,omitempty"`
			}{
				WorkbenchTerminalReadResponse: resp,
				NextCursor:                    nextCursor,
			}, clictx.ResultOptions{
				NextCursor:  nextCursor,
				NextCommand: nextCmd,
			})
		}),
	}
	cmd.Flags().StringVar(&terminalID, "terminal-id", "", "Managed terminal ID (alternative to positional argument)")
	cmd.Flags().Int32Var(&lines, "lines", lines, "Maximum number of trailing lines to return (1-2000)")
	cmd.Flags().StringVar(&cursor, "cursor", "", "Tail-relative line offset cursor for paging backward through older output")
	cmd.Flags().StringVar(&botID, "bot", "", "Target Bot ID or name (standalone host mode)")
	cmd.Flags().StringVar(&sessionID, "session", "", "Target session ID (standalone host mode)")
	cmd.Flags().StringVar(&worktreeID, "worktree", "", "Optional worktree ID (standalone host mode)")
	return cmd
}

func parseLineOffsetCursor(raw string) (int, error) {
	cleaned := strings.TrimPrefix(strings.TrimSpace(raw), "line:")
	val, err := strconv.Atoi(cleaned)
	if err != nil || val < 0 || val > maxTerminalLines {
		return 0, fmt.Errorf("invalid --cursor %q (expected non-negative line offset 0-%d)", raw, maxTerminalLines)
	}
	return val, nil
}

// sliceOutputByLineCursor pages backward through tail output returned by
// GET /v1/workbench/terminals/read. Offset counts lines skipped from the tail
// (newest lines already returned by earlier pages); serverTruncated reports
// whether older lines exist before the fetched window.
func sliceOutputByLineCursor(text string, offset, limit int, serverTruncated bool) (sliced string, hasMore bool, nextOffset int) {
	allLines := strings.Split(text, "\n")
	end := len(allLines) - offset
	if end <= 0 {
		return "", false, len(allLines)
	}
	start := max(0, end-limit)
	nextOffset = offset + (end - start)
	hasMore = (start > 0 || serverTruncated) && nextOffset < maxTerminalLines
	return strings.Join(allLines[start:end], "\n"), hasMore, nextOffset
}

func newTerminalWaitCmd(rt *clictx.Runtime) *cobra.Command {
	opts := &terminalWaitOpts{
		timeoutSec: 30.0,
		lines:      defaultTerminalLines,
	}
	const hint = "ello terminal wait <terminal_id> [--for exit|port|http|regex] [--wait-exit | --ready-port <p> | --ready-http <url> | --ready-regex <re>] [--timeout 30] [--bot <name> --session <session_id>]"
	cmd := &cobra.Command{
		Use:   "wait <terminal_id>",
		Short: "Wait for a managed terminal to become ready or exit",
		Args:  cobra.MaximumNArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			return runTerminalWait(cmd, rt, args, opts, hint)
		}),
	}
	cmd.Flags().StringVar(&opts.terminalID, "terminal-id", "", "Managed terminal ID (alternative to positional argument)")
	cmd.Flags().StringVar(&opts.waitFor, "for", "", "Condition mode: exit|port|http|regex")
	cmd.Flags().StringVar(&opts.readyRegex, "ready-regex", "", "Wait for PTY output matching regex")
	cmd.Flags().StringVar(&opts.waitPattern, "wait-pattern", "", "Alias for --ready-regex")
	cmd.Flags().Int32Var(&opts.readyPort, "ready-port", 0, "Wait for local TCP port listening (1-65535)")
	cmd.Flags().Int32Var(&opts.waitPort, "wait-port", 0, "Alias for --ready-port")
	cmd.Flags().StringVar(&opts.readyHTTP, "ready-http", "", "Wait for HTTP 2xx/3xx probe (URL or /path)")
	cmd.Flags().StringVar(&opts.waitHTTP, "wait-http", "", "Alias for --ready-http")
	cmd.Flags().BoolVar(&opts.waitExit, "wait-exit", false, "Wait until the managed terminal process exits")
	cmd.Flags().Float64Var(&opts.timeoutSec, "timeout", opts.timeoutSec, "Wait timeout in seconds (0.5-300)")
	cmd.Flags().Int32Var(&opts.lines, "lines", opts.lines, "Maximum trailing output lines (1-2000)")
	cmd.Flags().StringVar(&opts.botID, "bot", "", "Target Bot ID or name (standalone host mode)")
	cmd.Flags().StringVar(&opts.sessionID, "session", "", "Target session ID (standalone host mode)")
	cmd.Flags().StringVar(&opts.worktreeID, "worktree", "", "Optional worktree ID (standalone host mode)")
	return cmd
}

func runTerminalWait(cmd *cobra.Command, rt *clictx.Runtime, args []string, opts *terminalWaitOpts, hint string) error {
	tid, err := resolveTerminalIDArg(opts.terminalID, args)
	if err != nil {
		return clictx.ValidationErr(err.Error())
	}
	resolvedPort, resolvedHTTP, resolvedPattern, err := resolveReadinessFlags(
		opts.readyPort, opts.waitPort, opts.readyHTTP, opts.waitHTTP, opts.readyRegex, opts.waitPattern,
	)
	if err != nil {
		return clictx.ValidationErr(err.Error())
	}
	waitExit := opts.waitExit
	wf := strings.ToLower(strings.TrimSpace(opts.waitFor))
	if wf == "exit" {
		waitExit = true
	}
	if err := clictx.Check(
		clictx.ResourceID("terminal_id", tid),
		clictx.OneOf("--for", wf, validWaitForModes),
		clictx.Reject(wf == "port" && resolvedPort == 0, "--for port requires --ready-port <port>."),
		clictx.Reject(wf == "http" && resolvedHTTP == "", "--for http requires --ready-http <url>."),
		clictx.Reject(wf == "regex" && resolvedPattern == "", "--for regex requires --ready-regex <pattern>."),
		clictx.IntRange("--ready-port", int(resolvedPort), 0, 65535),
		clictx.Reject(resolvedPort == 0 && resolvedHTTP == "" && resolvedPattern == "" && !waitExit, "Specify at least one of --for exit, --wait-exit, --ready-port, --ready-http, or --ready-regex."),
		clictx.Reject(waitExit && (resolvedPort > 0 || resolvedHTTP != ""), "--wait-exit cannot be combined with --ready-port or --ready-http."),
		clictx.FloatRange("--timeout", opts.timeoutSec, 0.5, 300.0, "seconds"),
		clictx.IntRange("--lines", int(opts.lines), 1, maxTerminalLines),
	); err != nil {
		return err
	}

	payload := &api.WorkbenchTerminalWaitRequest{
		TerminalId:  tid,
		WaitPattern: resolvedPattern,
		WaitHttp:    resolvedHTTP,
		TimeoutSec:  api.Ptr(opts.timeoutSec),
		TailLines:   api.Ptr(opts.lines),
		BotId:       strings.TrimSpace(opts.botID),
		SessionId:   strings.TrimSpace(opts.sessionID),
		WorktreeId:  strings.TrimSpace(opts.worktreeID),
	}
	if resolvedPort > 0 {
		payload.WaitPort = api.Ptr(resolvedPort)
	}
	if waitExit {
		payload.WaitExit = api.Ptr(true)
	}
	client, caller, err := rt.V1ClientWithTimeout(cmd, hint, time.Duration(opts.timeoutSec*float64(time.Second))+clictx.WaitTimeoutBuffer)
	if err != nil {
		return err
	}
	if !caller.IsAgentRun && (strings.TrimSpace(payload.BotId) == "" || strings.TrimSpace(payload.SessionId) == "") {
		return clictx.HostIdentityErr("--bot <name> --session <session_id>", fmt.Sprintf("ello terminal wait %s --bot <name> --session <session_id> --wait-exit", tid))
	}
	payload.BotId, err = resolveHostBotID(cmd, client, caller, payload.BotId)
	if err != nil {
		return err
	}
	resp, err := client.TerminalWait(cmd.Context(), payload)
	if err != nil {
		return err
	}
	if err := rt.WriteResult(cmd, resp); err != nil {
		return err
	}
	if waitExit && ((resp.CommandOK != nil && !*resp.CommandOK) || (resp.ExitCode != nil && *resp.ExitCode != 0)) {
		code := int32(1)
		if resp.ExitCode != nil {
			code = *resp.ExitCode
		}
		return &clictx.ExitError{
			Code:     output.ExitRuntime,
			Err:      fmt.Errorf("terminal command failed with exit_code=%d", code),
			Reported: true,
		}
	}
	return nil
}

func newTerminalKillCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		terminalID string
		graceSec   float64
		botID      string
		sessionID  string
		worktreeID string
	)
	const hint = "ello terminal kill <terminal_id> [--grace <sec>] [--bot <name> --session <session_id>] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "kill <terminal_id>",
		Short: "Terminate a managed terminal process group and release its lease",
		Args:  cobra.MaximumNArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			tid, err := resolveTerminalIDArg(terminalID, args)
			if err != nil {
				return clictx.ValidationErr(err.Error())
			}
			if err := clictx.Check(
				clictx.ResourceID("terminal_id", tid),
				clictx.FloatRange("--grace", graceSec, 0, 60, "seconds"),
			); err != nil {
				return err
			}
			payload := &api.WorkbenchTerminalKillRequest{
				TerminalId: tid,
				BotId:      strings.TrimSpace(botID),
				SessionId:  strings.TrimSpace(sessionID),
				WorktreeId: strings.TrimSpace(worktreeID),
			}
			if graceSec > 0 {
				payload.GraceSeconds = api.Ptr(graceSec)
			}
			killTimeout := max(terminalKillMinTimeout, time.Duration(graceSec*float64(time.Second))+clictx.WaitTimeoutBuffer)
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method:  http.MethodPost,
				Path:    "/v1/workbench/terminals/kill",
				Body:    payload,
				Timeout: killTimeout,
			}, func(client *api.Client, caller clictx.CallerContext) (any, error) {
				if !caller.IsAgentRun && (strings.TrimSpace(payload.BotId) == "" || strings.TrimSpace(payload.SessionId) == "") {
					return nil, clictx.HostIdentityErr("--bot <name> --session <session_id>", fmt.Sprintf("ello terminal kill %s --bot <name> --session <session_id>", tid))
				}
				var bErr error
				payload.BotId, bErr = resolveHostBotID(cmd, client, caller, payload.BotId)
				if bErr != nil {
					return nil, bErr
				}
				return client.WorkbenchTerminalKill(cmd.Context(), payload)
			})
		}),
	}
	cmd.Flags().StringVar(&terminalID, "terminal-id", "", "Managed terminal ID (alternative to positional argument)")
	cmd.Flags().Float64Var(&graceSec, "grace", 0, "Graceful shutdown timeout in seconds before forced kill")
	cmd.Flags().StringVar(&botID, "bot", "", "Target Bot ID or name (standalone host mode)")
	cmd.Flags().StringVar(&sessionID, "session", "", "Target session ID (standalone host mode)")
	cmd.Flags().StringVar(&worktreeID, "worktree", "", "Optional worktree ID (standalone host mode)")
	return cmd
}

func newTerminalListCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		includeAll bool
		botID      string
		sessionID  string
	)
	const hint = "ello terminal list [--all] [--bot <name> --session <session_id>] [--fields <cols>]"
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List active managed terminals, leases, and listening ports",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			if err := clictx.Check(clictx.OptionalResourceID("--session", sessionID)); err != nil {
				return err
			}
			client, caller, err := rt.V1Client(cmd, hint)
			if err != nil {
				return err
			}
			if !caller.IsAgentRun && strings.TrimSpace(botID) == "" {
				return clictx.HostIdentityErr("--bot <name>", "ello terminal list --bot <name> [--session <session_id>]")
			}
			resolvedBot, err := resolveHostBotID(cmd, client, caller, botID)
			if err != nil {
				return err
			}
			resp, err := client.TerminalList(cmd.Context(), includeAll, resolvedBot, strings.TrimSpace(sessionID))
			if err != nil {
				return err
			}
			return rt.WriteResult(cmd, resp)
		}),
	}
	cmd.Flags().BoolVar(&includeAll, "all", false, "Include exited historical terminals")
	cmd.Flags().StringVar(&botID, "bot", "", "Filter by Bot ID or name (standalone host mode)")
	cmd.Flags().StringVar(&sessionID, "session", "", "Filter by session ID (standalone host mode)")
	return cmd
}

func newTerminalCleanupCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		terminalID string
		leaseID    string
		leaseAlias string
		allOwned   bool
		botID      string
		sessionID  string
	)
	const hint = "ello terminal cleanup (--id <tid> | --lease-id <lid> | --all-owned) [--bot <name> --session <session_id>] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "cleanup",
		Short: "Clean up leased terminals and prune exited records",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			tid := strings.TrimSpace(terminalID)
			lid, err := clictx.ResolveStringAlias(leaseID, leaseAlias, "--lease-id", "--lease")
			if err != nil {
				return clictx.ValidationErr(err.Error())
			}
			if err := clictx.Check(
				clictx.OptionalResourceID("--id", tid),
				clictx.OptionalResourceID("--lease-id", lid),
				clictx.Reject(tid == "" && lid == "" && !allOwned, "Specify --id <terminal_id>, --lease-id <lease_id>, or --all-owned."),
			); err != nil {
				return err
			}

			if tid != "" {
				killPayload := &api.WorkbenchTerminalKillRequest{
					TerminalId: tid,
					BotId:      strings.TrimSpace(botID),
					SessionId:  strings.TrimSpace(sessionID),
				}
				return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
					Method:  http.MethodPost,
					Path:    "/v1/workbench/terminals/kill",
					Body:    killPayload,
					Timeout: terminalCleanupHTTPTimeout,
				}, func(client *api.Client, caller clictx.CallerContext) (any, error) {
					if !caller.IsAgentRun && (strings.TrimSpace(killPayload.BotId) == "" || strings.TrimSpace(killPayload.SessionId) == "") {
						return nil, clictx.HostIdentityErr("--bot <name> --session <session_id>", fmt.Sprintf("ello terminal cleanup --id %s --bot <name> --session <session_id>", tid))
					}
					var bErr error
					killPayload.BotId, bErr = resolveHostBotID(cmd, client, caller, killPayload.BotId)
					if bErr != nil {
						return nil, bErr
					}
					return client.WorkbenchTerminalKill(cmd.Context(), killPayload)
				})
			}

			payload := &api.WorkbenchCleanupRequest{
				LeaseId:   lid,
				AllOwned:  allOwned,
				BotId:     strings.TrimSpace(botID),
				SessionId: strings.TrimSpace(sessionID),
			}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method:  http.MethodPost,
				Path:    "/v1/workbench/cleanup",
				Body:    payload,
				Timeout: terminalCleanupHTTPTimeout,
			}, func(client *api.Client, caller clictx.CallerContext) (any, error) {
				if !caller.IsAgentRun && (strings.TrimSpace(payload.BotId) == "" || strings.TrimSpace(payload.SessionId) == "") {
					return nil, clictx.HostIdentityErr("--bot <name> --session <session_id>", "ello terminal cleanup --all-owned --bot <name> --session <session_id>")
				}
				var bErr error
				payload.BotId, bErr = resolveHostBotID(cmd, client, caller, payload.BotId)
				if bErr != nil {
					return nil, bErr
				}
				return client.TerminalCleanup(cmd.Context(), payload)
			})
		}),
	}
	cmd.Flags().StringVar(&terminalID, "id", "", "Specific terminal ID to stop and clean up")
	cmd.Flags().StringVar(&leaseID, "lease-id", "", "Specific lease ID to clean up")
	cmd.Flags().StringVar(&leaseAlias, "lease", "", "Alias for --lease-id")
	cmd.Flags().BoolVar(&allOwned, "all-owned", false, "Clean up all active leases and exited records owned by caller")
	cmd.Flags().StringVar(&botID, "bot", "", "Target Bot ID or name (standalone host mode)")
	cmd.Flags().StringVar(&sessionID, "session", "", "Target session ID (standalone host mode)")
	return cmd
}

func newTerminalStageCmd(rt *clictx.Runtime) *cobra.Command {
	opts := &terminalStageOpts{
		timeoutSec:  30.0,
		lease:       "acceptance",
		split:       "right",
		reuseOrigin: true,
		focus:       false,
	}
	const hint = "ello terminal stage --command '<shell>' [--ready-port <p> | --ready-http <url>] [--url http://127.0.0.1:<p>] [--no-open] [--bot <name> --session <session_id>] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "stage",
		Short: "Start a service, probe readiness, and open GUI preview in background",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			return runTerminalStage(cmd, rt, opts, hint)
		}),
	}
	cmd.Flags().StringVar(&opts.command, "command", "", "Shell command starting the target service")
	cmd.Flags().StringVar(&opts.cmd, "cmd", "", "Alias for --command")
	cmd.Flags().StringVar(&opts.name, "name", "", "Managed terminal label")
	cmd.Flags().BoolVar(&opts.reuse, "reuse", false, "Reuse an existing active terminal with the same name")
	cmd.Flags().Int32Var(&opts.readyPort, "ready-port", 0, "Wait for local TCP port listening (1-65535)")
	cmd.Flags().Int32Var(&opts.waitPort, "wait-port", 0, "Alias for --ready-port")
	cmd.Flags().StringVar(&opts.readyHTTP, "ready-http", "", "Wait for HTTP 2xx/3xx probe (URL or /path)")
	cmd.Flags().StringVar(&opts.waitHTTP, "wait-http", "", "Alias for --ready-http")
	cmd.Flags().StringVar(&opts.readyRegex, "ready-regex", "", "Wait for PTY output matching regex")
	cmd.Flags().StringVar(&opts.waitPattern, "wait-pattern", "", "Alias for --ready-regex")
	cmd.Flags().StringVar(&opts.url, "url", "", "URL to open in GUI preview after readiness")
	cmd.Flags().Float64Var(&opts.timeoutSec, "timeout", opts.timeoutSec, "Readiness timeout in seconds (0.5-300)")
	cmd.Flags().StringVar(&opts.lease, "lease", opts.lease, "Lease level: run|session|acceptance|manual")
	cmd.Flags().StringVar(&opts.itemID, "item-id", "", "Optional associated WorkItem ID")
	cmd.Flags().StringVar(&opts.split, "split", opts.split, "Pane split: right|current")
	cmd.Flags().BoolVar(&opts.reuseOrigin, "reuse-origin", true, "Reuse an existing browser tab on the same origin")
	cmd.Flags().BoolVar(&opts.focus, "focus", false, "Focus the staged browser tab (default false to avoid stealing focus)")
	cmd.Flags().BoolVar(&opts.noOpen, "no-open", false, "Start and probe the service without opening a browser tab")
	cmd.Flags().StringVar(&opts.title, "title", "", "Optional preview tab title")
	cmd.Flags().StringVar(&opts.summary, "summary", "", "Optional readiness summary")
	cmd.Flags().StringVar(&opts.cwd, "cwd", "", "Optional relative working directory")
	cmd.Flags().StringVar(&opts.botID, "bot", "", "Target Bot ID or name (standalone host mode)")
	cmd.Flags().StringVar(&opts.sessionID, "session", "", "Target session ID (standalone host mode)")
	cmd.Flags().StringVar(&opts.worktreeID, "worktree", "", "Optional worktree ID (standalone host mode)")
	return cmd
}

func runTerminalStage(cmd *cobra.Command, rt *clictx.Runtime, opts *terminalStageOpts, hint string) error {
	shellCmd, err := clictx.ResolveStringAlias(opts.command, opts.cmd, "--command", "--cmd")
	if err != nil {
		return clictx.ValidationErr(err.Error())
	}
	resolvedPort, resolvedHTTP, resolvedPattern, err := resolveReadinessFlags(
		opts.readyPort, opts.waitPort, opts.readyHTTP, opts.waitHTTP, opts.readyRegex, opts.waitPattern,
	)
	if err != nil {
		return clictx.ValidationErr(err.Error())
	}
	if err := clictx.Check(
		clictx.Required("--command", shellCmd),
		clictx.TextInput("--command", shellCmd),
		clictx.IntRange("--ready-port", int(resolvedPort), 0, 65535),
		clictx.FloatRange("--timeout", opts.timeoutSec, 0.5, 300.0, "seconds"),
		clictx.RequiredOneOf("--lease", opts.lease, validTerminalLeases),
		clictx.RequiredOneOf("--split", opts.split, validTerminalSplits),
		clictx.RelativeSubPath("--cwd", opts.cwd),
		clictx.NoControl("--url", opts.url),
	); err != nil {
		return err
	}

	payload := &api.WorkbenchStageRequest{
		Cmd:            shellCmd,
		Name:           strings.TrimSpace(opts.name),
		Reuse:          api.Ptr(opts.reuse),
		WaitHttp:       resolvedHTTP,
		WaitPattern:    resolvedPattern,
		Url:            strings.TrimSpace(opts.url),
		TimeoutSeconds: api.Ptr(opts.timeoutSec),
		Lease:          opts.lease,
		ItemId:         strings.TrimSpace(opts.itemID),
		Split:          opts.split,
		ReuseOrigin:    api.Ptr(opts.reuseOrigin),
		Focus:          api.Ptr(opts.focus),
		Title:          opts.title,
		Summary:        opts.summary,
		Cwd:            strings.TrimSpace(opts.cwd),
		BotId:          strings.TrimSpace(opts.botID),
		SessionId:      strings.TrimSpace(opts.sessionID),
		WorktreeId:     strings.TrimSpace(opts.worktreeID),
	}
	if resolvedPort > 0 {
		payload.WaitPort = api.Ptr(resolvedPort)
	}
	if opts.noOpen {
		payload.NoOpen = api.Ptr(true)
	}

	return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
		Method:  http.MethodPost,
		Path:    "/v1/workbench/stage",
		Body:    payload,
		Timeout: time.Duration(opts.timeoutSec*float64(time.Second)) + clictx.WaitTimeoutBuffer,
	}, func(client *api.Client, caller clictx.CallerContext) (any, error) {
		if !caller.IsAgentRun && (strings.TrimSpace(payload.BotId) == "" || strings.TrimSpace(payload.SessionId) == "") {
			return nil, clictx.HostIdentityErr("--bot <name> --session <session_id>", "ello terminal stage --bot <name> --session <session_id> --command '<shell>'")
		}
		var bErr error
		payload.BotId, bErr = resolveHostBotID(cmd, client, caller, payload.BotId)
		if bErr != nil {
			return nil, bErr
		}
		return client.TerminalStage(cmd.Context(), payload)
	})
}

func resolveTerminalIDArg(flagVal string, args []string) (string, error) {
	p := ""
	if len(args) == 1 {
		p = strings.TrimSpace(args[0])
	}
	resolved, err := clictx.ResolveStringAlias(p, flagVal, "positional terminal ID", "--terminal-id")
	if err != nil {
		return "", err
	}
	if resolved == "" {
		return "", fmt.Errorf("terminal_id is required")
	}
	return resolved, nil
}

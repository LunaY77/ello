package commands

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
	"github.com/LunaY77/ello/cli/internal/output"
)

var (
	validTerminalLeases = []string{"run", "session", "acceptance", "manual"}
	validTerminalSplits = []string{"right", "current"}
	validWaitForModes   = []string{"exit", "port", "http", "regex"}
)

const (
	defaultTerminalLines = 80
	maxTerminalLines     = 2000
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

func newTerminalCmd(rt *cliRuntime) *cobra.Command {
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

func newTerminalRunCmd(rt *cliRuntime) *cobra.Command {
	opts := &terminalRunOpts{
		tailLines:  defaultTerminalLines,
		timeoutSec: 30.0,
		lease:      "run",
		split:      "right",
	}
	cmd := &cobra.Command{
		Use:   "run",
		Short: "Run a shell command in a managed PTY with readiness probes or exit wait",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runTerminalRun(cmd, rt, opts)
		},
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

func runTerminalRun(cmd *cobra.Command, rt *cliRuntime, opts *terminalRunOpts) error {
	const hint = "ello terminal run --command '<shell>' [--wait-exit | --ready-port <p> | --ready-http <url> | --ready-regex <re>] [--timeout 30] [--dry-run]"
	shellCmd, err := resolveTerminalCommandFlag(opts.cmd, opts.command)
	if err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	if err := validateTextInput(shellCmd, "--command"); err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	resolvedPort, err := resolveInt32Alias(opts.readyPort, opts.waitPort, "--ready-port", "--wait-port")
	if err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	resolvedHTTP, err := resolveStringAlias(opts.readyHTTP, opts.waitHTTP, "--ready-http", "--wait-http")
	if err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	resolvedPattern, err := resolveStringAlias(opts.readyRegex, opts.waitPattern, "--ready-regex", "--wait-pattern")
	if err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	if err := validateTerminalRunArgs(shellCmd, resolvedPort, opts.timeoutSec, opts.lease, opts.split); err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	if opts.waitExit && (resolvedPort > 0 || resolvedHTTP != "") {
		return rt.failValidation("--wait-exit cannot be combined with --ready-port or --ready-http.", hint)
	}
	if opts.tailLines < 1 || opts.tailLines > maxTerminalLines {
		return rt.failValidation(fmt.Sprintf("--lines must be between 1 and %d.", maxTerminalLines), hint)
	}
	if err := validateRelativeSubPath(opts.cwd, "--cwd"); err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	if err := validateOptionalResourceID(opts.leaseID, "--lease-id"); err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	if err := validateOptionalResourceID(opts.itemID, "--item-id"); err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	if err := validateOptionalResourceID(opts.sessionID, "--session"); err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	if err := validateOptionalResourceID(opts.worktreeID, "--worktree"); err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	if err := validateIdempotencyKey(opts.idempotencyKey); err != nil {
		return rt.failValidation(err.Error(), hint)
	}

	reuse := opts.reuse
	focus := opts.focus
	timeout := opts.timeoutSec
	payload := &api.TerminalRunPayload{
		Cmd:            shellCmd,
		Name:           strings.TrimSpace(opts.name),
		Reuse:          &reuse,
		WaitHTTP:       resolvedHTTP,
		WaitPattern:    resolvedPattern,
		TimeoutSeconds: &timeout,
		Lease:          opts.lease,
		LeaseID:        strings.TrimSpace(opts.leaseID),
		ItemID:         strings.TrimSpace(opts.itemID),
		Focus:          &focus,
		Split:          opts.split,
		Cwd:            strings.TrimSpace(opts.cwd),
		BotID:          strings.TrimSpace(opts.botID),
		SessionID:      strings.TrimSpace(opts.sessionID),
		WorktreeID:     strings.TrimSpace(opts.worktreeID),
	}
	if resolvedPort > 0 {
		wp := resolvedPort
		payload.WaitPort = &wp
	}
	if opts.waitExit {
		we := true
		tl := opts.tailLines
		payload.WaitExit = &we
		payload.TailLines = &tl
	} else if cmd.Flags().Changed("lines") {
		tl := opts.tailLines
		payload.TailLines = &tl
	}

	if rt.isDryRun() {
		var hdrs map[string]string
		if strings.TrimSpace(opts.idempotencyKey) != "" {
			hdrs = map[string]string{"Idempotency-Key": strings.TrimSpace(opts.idempotencyKey)}
		}
		return rt.emitDryRun(cmd, "POST", "/v1/workbench/terminals/run", nil, hdrs, payload)
	}

	client, caller, err := rt.v1ClientWithTimeout(cmd, hint, time.Duration(timeout*float64(time.Second))+waitTimeoutBuffer)
	if err != nil {
		return err
	}
	if !caller.IsAgentRun && payload.BotID != "" && !strings.HasPrefix(payload.BotID, "bot_") {
		resolvedBot, bErr := resolveSessionFilterBotID(cmd.Context(), client, rt, payload.BotID, "--bot", hint)
		if bErr != nil {
			return bErr
		}
		payload.BotID = resolvedBot
	}

	resp, err := client.WithIdempotencyKey(opts.idempotencyKey).TerminalRun(cmd.Context(), payload)
	if err != nil {
		return rt.failAPI(err, hint)
	}

	childFailed := (resp.CommandOK != nil && !*resp.CommandOK) || (resp.ExitCode != nil && *resp.ExitCode != 0)
	resOpts := resultOptions{}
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
	if err := rt.writeResult(cmd, resp, resOpts); err != nil {
		return err
	}
	if childFailed {
		code := int32(1)
		if resp.ExitCode != nil {
			code = *resp.ExitCode
		}
		return &ExitError{
			Code:     output.ExitRuntime,
			Err:      fmt.Errorf("terminal command failed with exit_code=%d", code),
			Reported: true,
		}
	}
	return nil
}

func newTerminalReadCmd(rt *cliRuntime) *cobra.Command {
	var (
		terminalID string
		lines      int32 = defaultTerminalLines
		cursor     string
		botID      string
		sessionID  string
		worktreeID string
	)
	cmd := &cobra.Command{
		Use:   "read <terminal_id>",
		Short: "Read redacted tail output, exit code, and ports of a managed terminal",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello terminal read <terminal_id> [--lines 80] [--cursor <line_offset>] [--fields <cols>]"
			tid, err := resolveTerminalIDArg(terminalID, args)
			if err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateResourceID(tid, "terminal_id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if lines < 1 || lines > maxTerminalLines {
				return rt.failValidation(fmt.Sprintf("--lines must be between 1 and %d.", maxTerminalLines), hint)
			}
			offset := 0
			if strings.TrimSpace(cursor) != "" {
				parsed, pErr := parseLineOffsetCursor(cursor)
				if pErr != nil {
					return rt.failValidation(pErr.Error(), hint)
				}
				offset = parsed
			}
			if err := validateOptionalResourceID(sessionID, "--session"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateOptionalResourceID(worktreeID, "--worktree"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}

			client, caller, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			resolvedBot := strings.TrimSpace(botID)
			if !caller.IsAgentRun && resolvedBot != "" && !strings.HasPrefix(resolvedBot, "bot_") {
				resolvedBot, err = resolveSessionFilterBotID(cmd.Context(), client, rt, resolvedBot, "--bot", hint)
				if err != nil {
					return err
				}
			}

			fetchLines := lines
			if offset > 0 {
				fetchLines = min(int32(offset)+lines, maxTerminalLines)
			}
			resp, err := client.TerminalRead(cmd.Context(), &api.TerminalReadPayload{
				TerminalID: tid,
				Lines:      fetchLines,
				BotID:      resolvedBot,
				SessionID:  strings.TrimSpace(sessionID),
				WorktreeID: strings.TrimSpace(worktreeID),
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}

			nextCursor := ""
			nextCmd := fmt.Sprintf("ello terminal read %s --lines %d", tid, max(20, lines/2))
			if offset > 0 && resp.Output != "" {
				sliced, hasMoreLines, nextOff := sliceOutputByLineCursor(resp.Output, offset, int(lines))
				resp.Output = sliced
				resp.TailOutput = sliced
				if hasMoreLines {
					resp.Truncated = true
					nextCursor = strconv.Itoa(nextOff)
					nextCmd = fmt.Sprintf("ello terminal read %s --lines %d --cursor %s", tid, lines, nextCursor)
				}
			} else if resp.Output != "" {
				nextCursor = strconv.Itoa(int(lines))
				nextCmd = fmt.Sprintf("ello terminal read %s --lines %d --cursor %s", tid, lines, nextCursor)
			}

			return rt.writeResult(cmd, resp, resultOptions{
				NextCursor:  nextCursor,
				NextCommand: nextCmd,
			})
		},
	}
	cmd.Flags().StringVar(&terminalID, "terminal-id", "", "Managed terminal ID (alternative to positional argument)")
	cmd.Flags().Int32Var(&lines, "lines", lines, "Maximum number of trailing lines to return (1-2000)")
	cmd.Flags().StringVar(&cursor, "cursor", "", "Line offset cursor for bounded output pagination")
	cmd.Flags().StringVar(&botID, "bot", "", "Target Bot ID or name (standalone host mode)")
	cmd.Flags().StringVar(&sessionID, "session", "", "Target session ID (standalone host mode)")
	cmd.Flags().StringVar(&worktreeID, "worktree", "", "Optional worktree ID (standalone host mode)")
	return cmd
}

func parseLineOffsetCursor(raw string) (int, error) {
	cleaned := strings.TrimSpace(raw)
	cleaned = strings.TrimPrefix(cleaned, "line:")
	val, err := strconv.Atoi(cleaned)
	if err != nil || val < 0 || val > maxTerminalLines {
		return 0, fmt.Errorf("invalid --cursor %q (expected non-negative line offset 0-%d)", raw, maxTerminalLines)
	}
	return val, nil
}

func sliceOutputByLineCursor(text string, offset, limit int) (sliced string, hasMore bool, nextOffset int) {
	allLines := strings.Split(text, "\n")
	if offset >= len(allLines) {
		return "", false, len(allLines)
	}
	end := min(offset+limit, len(allLines))
	return strings.Join(allLines[offset:end], "\n"), end < len(allLines), end
}

func newTerminalWaitCmd(rt *cliRuntime) *cobra.Command {
	opts := &terminalWaitOpts{
		timeoutSec: 30.0,
		lines:      defaultTerminalLines,
	}
	cmd := &cobra.Command{
		Use:   "wait <terminal_id>",
		Short: "Wait for a managed terminal to become ready or exit",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runTerminalWait(cmd, rt, args, opts)
		},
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

func runTerminalWait(cmd *cobra.Command, rt *cliRuntime, args []string, opts *terminalWaitOpts) error {
	const hint = "ello terminal wait <terminal_id> [--for exit|port|http|regex] [--wait-exit | --ready-port <p> | --ready-http <url> | --ready-regex <re>] [--timeout 30]"
	tid, err := resolveTerminalIDArg(opts.terminalID, args)
	if err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	if err := validateResourceID(tid, "terminal_id"); err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	resolvedPort, err := resolveInt32Alias(opts.readyPort, opts.waitPort, "--ready-port", "--wait-port")
	if err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	resolvedHTTP, err := resolveStringAlias(opts.readyHTTP, opts.waitHTTP, "--ready-http", "--wait-http")
	if err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	resolvedPattern, err := resolveStringAlias(opts.readyRegex, opts.waitPattern, "--ready-regex", "--wait-pattern")
	if err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	waitExit := opts.waitExit
	if wf := strings.ToLower(strings.TrimSpace(opts.waitFor)); wf != "" {
		if !slices.Contains(validWaitForModes, wf) {
			return rt.failValidation(fmt.Sprintf("Invalid --for %q (allowed: exit, port, http, regex).", opts.waitFor), hint)
		}
		switch wf {
		case "exit":
			waitExit = true
		case "port":
			if resolvedPort == 0 {
				return rt.failValidation("--for port requires --ready-port <port>.", hint)
			}
		case "http":
			if resolvedHTTP == "" {
				return rt.failValidation("--for http requires --ready-http <url>.", hint)
			}
		case "regex":
			if resolvedPattern == "" {
				return rt.failValidation("--for regex requires --ready-regex <pattern>.", hint)
			}
		}
	}
	if resolvedPort < 0 || resolvedPort > 65535 {
		return rt.failValidation("--ready-port must be between 1 and 65535.", hint)
	}
	if resolvedPort == 0 && resolvedHTTP == "" && resolvedPattern == "" && !waitExit {
		return rt.failValidation("Specify at least one of --for exit, --wait-exit, --ready-port, --ready-http, or --ready-regex.", hint)
	}
	if waitExit && (resolvedPort > 0 || resolvedHTTP != "") {
		return rt.failValidation("--wait-exit cannot be combined with --ready-port or --ready-http.", hint)
	}
	if opts.timeoutSec < 0.5 || opts.timeoutSec > 300.0 {
		return rt.failValidation("--timeout must be between 0.5 and 300 seconds.", hint)
	}
	if opts.lines < 1 || opts.lines > maxTerminalLines {
		return rt.failValidation(fmt.Sprintf("--lines must be between 1 and %d.", maxTerminalLines), hint)
	}

	timeout := opts.timeoutSec
	lines := opts.lines
	payload := &api.TerminalWaitPayload{
		TerminalID:  tid,
		WaitPattern: resolvedPattern,
		WaitHTTP:    resolvedHTTP,
		TimeoutSec:  &timeout,
		TailLines:   &lines,
		BotID:       strings.TrimSpace(opts.botID),
		SessionID:   strings.TrimSpace(opts.sessionID),
		WorktreeID:  strings.TrimSpace(opts.worktreeID),
	}
	if resolvedPort > 0 {
		wp := resolvedPort
		payload.WaitPort = &wp
	}
	if waitExit {
		we := true
		payload.WaitExit = &we
	}
	client, caller, err := rt.v1ClientWithTimeout(cmd, hint, time.Duration(timeout*float64(time.Second))+waitTimeoutBuffer)
	if err != nil {
		return err
	}
	if !caller.IsAgentRun && payload.BotID != "" && !strings.HasPrefix(payload.BotID, "bot_") {
		resolvedBot, bErr := resolveSessionFilterBotID(cmd.Context(), client, rt, payload.BotID, "--bot", hint)
		if bErr != nil {
			return bErr
		}
		payload.BotID = resolvedBot
	}
	resp, err := client.TerminalWait(cmd.Context(), payload)
	if err != nil {
		return rt.failAPI(err, hint)
	}
	if err := rt.writeResult(cmd, resp); err != nil {
		return err
	}
	if waitExit && ((resp.CommandOK != nil && !*resp.CommandOK) || (resp.ExitCode != nil && *resp.ExitCode != 0)) {
		code := int32(1)
		if resp.ExitCode != nil {
			code = *resp.ExitCode
		}
		return &ExitError{
			Code:     output.ExitRuntime,
			Err:      fmt.Errorf("terminal command failed with exit_code=%d", code),
			Reported: true,
		}
	}
	return nil
}

func newTerminalKillCmd(rt *cliRuntime) *cobra.Command {
	var (
		terminalID string
		graceSec   float64
		botID      string
		sessionID  string
		worktreeID string
	)
	cmd := &cobra.Command{
		Use:   "kill <terminal_id>",
		Short: "Terminate a managed terminal process group and release its lease",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello terminal kill <terminal_id> [--grace <sec>] [--dry-run]"
			tid, err := resolveTerminalIDArg(terminalID, args)
			if err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateResourceID(tid, "terminal_id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if graceSec < 0 || graceSec > 60 {
				return rt.failValidation("--grace must be between 0 and 60 seconds.", hint)
			}
			payload := &api.TerminalKillPayload{
				TerminalID: tid,
				BotID:      strings.TrimSpace(botID),
				SessionID:  strings.TrimSpace(sessionID),
				WorktreeID: strings.TrimSpace(worktreeID),
			}
			if graceSec > 0 {
				g := graceSec
				payload.GraceSeconds = &g
			}
			if rt.isDryRun() {
				return rt.emitDryRun(cmd, "POST", "/v1/workbench/terminals/kill", nil, nil, payload)
			}
			client, caller, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			if !caller.IsAgentRun && payload.BotID != "" && !strings.HasPrefix(payload.BotID, "bot_") {
				resolvedBot, bErr := resolveSessionFilterBotID(cmd.Context(), client, rt, payload.BotID, "--bot", hint)
				if bErr != nil {
					return bErr
				}
				payload.BotID = resolvedBot
			}
			resp, err := client.TerminalKill(cmd.Context(), payload)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, resp)
		},
	}
	cmd.Flags().StringVar(&terminalID, "terminal-id", "", "Managed terminal ID (alternative to positional argument)")
	cmd.Flags().Float64Var(&graceSec, "grace", 0, "Graceful shutdown timeout in seconds before forced kill")
	cmd.Flags().StringVar(&botID, "bot", "", "Target Bot ID or name (standalone host mode)")
	cmd.Flags().StringVar(&sessionID, "session", "", "Target session ID (standalone host mode)")
	cmd.Flags().StringVar(&worktreeID, "worktree", "", "Optional worktree ID (standalone host mode)")
	return cmd
}

func newTerminalListCmd(rt *cliRuntime) *cobra.Command {
	var (
		includeAll bool
		botID      string
		sessionID  string
	)
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List active managed terminals, leases, and listening ports",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello terminal list [--all] [--fields <cols>]"
			if err := validateOptionalResourceID(sessionID, "--session"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			client, caller, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			resolvedBot := strings.TrimSpace(botID)
			if !caller.IsAgentRun && resolvedBot != "" && !strings.HasPrefix(resolvedBot, "bot_") {
				resolvedBot, err = resolveSessionFilterBotID(cmd.Context(), client, rt, resolvedBot, "--bot", hint)
				if err != nil {
					return err
				}
			}
			resp, err := client.TerminalList(cmd.Context(), includeAll, resolvedBot, strings.TrimSpace(sessionID))
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, resp)
		},
	}
	cmd.Flags().BoolVar(&includeAll, "all", false, "Include exited historical terminals")
	cmd.Flags().StringVar(&botID, "bot", "", "Filter by Bot ID or name (standalone host mode)")
	cmd.Flags().StringVar(&sessionID, "session", "", "Filter by session ID (standalone host mode)")
	return cmd
}

func newTerminalCleanupCmd(rt *cliRuntime) *cobra.Command {
	var (
		terminalID string
		leaseID    string
		leaseAlias string
		allOwned   bool
		botID      string
		sessionID  string
	)
	cmd := &cobra.Command{
		Use:   "cleanup",
		Short: "Clean up leased terminals and prune exited records",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello terminal cleanup (--id <tid> | --lease-id <lid> | --all-owned) [--dry-run]"
			tid := strings.TrimSpace(terminalID)
			if err := validateOptionalResourceID(tid, "--id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			lid, err := resolveStringAlias(leaseID, leaseAlias, "--lease-id", "--lease")
			if err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateOptionalResourceID(lid, "--lease-id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if tid == "" && lid == "" && !allOwned {
				return rt.failValidation("Specify --id <terminal_id>, --lease-id <lease_id>, or --all-owned.", hint)
			}
			if tid != "" {
				killPayload := &api.TerminalKillPayload{
					TerminalID: tid,
					BotID:      strings.TrimSpace(botID),
					SessionID:  strings.TrimSpace(sessionID),
				}
				if rt.isDryRun() {
					return rt.emitDryRun(cmd, "POST", "/v1/workbench/terminals/kill", nil, nil, killPayload)
				}
				client, caller, cErr := rt.v1Client(cmd, hint)
				if cErr != nil {
					return cErr
				}
				if !caller.IsAgentRun && killPayload.BotID != "" && !strings.HasPrefix(killPayload.BotID, "bot_") {
					killPayload.BotID, cErr = resolveSessionFilterBotID(cmd.Context(), client, rt, killPayload.BotID, "--bot", hint)
					if cErr != nil {
						return cErr
					}
				}
				resp, kErr := client.TerminalKill(cmd.Context(), killPayload)
				if kErr != nil {
					return rt.failAPI(kErr, hint)
				}
				return rt.writeResult(cmd, resp)
			}

			payload := &api.TerminalCleanupPayload{
				LeaseID:   lid,
				AllOwned:  allOwned,
				BotID:     strings.TrimSpace(botID),
				SessionID: strings.TrimSpace(sessionID),
			}
			if rt.isDryRun() {
				return rt.emitDryRun(cmd, "POST", "/v1/workbench/cleanup", nil, nil, payload)
			}
			client, caller, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			if !caller.IsAgentRun && payload.BotID != "" && !strings.HasPrefix(payload.BotID, "bot_") {
				payload.BotID, err = resolveSessionFilterBotID(cmd.Context(), client, rt, payload.BotID, "--bot", hint)
				if err != nil {
					return err
				}
			}
			resp, err := client.TerminalCleanup(cmd.Context(), payload)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, resp)
		},
	}
	cmd.Flags().StringVar(&terminalID, "id", "", "Specific terminal ID to stop and clean up")
	cmd.Flags().StringVar(&leaseID, "lease-id", "", "Specific lease ID to clean up")
	cmd.Flags().StringVar(&leaseAlias, "lease", "", "Alias for --lease-id")
	cmd.Flags().BoolVar(&allOwned, "all-owned", false, "Clean up all active leases and exited records owned by caller")
	cmd.Flags().StringVar(&botID, "bot", "", "Target Bot ID or name (standalone host mode)")
	cmd.Flags().StringVar(&sessionID, "session", "", "Target session ID (standalone host mode)")
	return cmd
}

func newTerminalStageCmd(rt *cliRuntime) *cobra.Command {
	opts := &terminalStageOpts{
		timeoutSec:  30.0,
		lease:       "acceptance",
		split:       "right",
		reuseOrigin: true,
		focus:       false,
	}
	cmd := &cobra.Command{
		Use:   "stage",
		Short: "Start a service, probe readiness, and open GUI preview in background",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runTerminalStage(cmd, rt, opts)
		},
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

func runTerminalStage(cmd *cobra.Command, rt *cliRuntime, opts *terminalStageOpts) error {
	const hint = "ello terminal stage --command '<shell>' [--ready-port <p> | --ready-http <url>] [--url http://127.0.0.1:<p>] [--no-open] [--dry-run]"
	shellCmd, err := resolveTerminalCommandFlag(opts.cmd, opts.command)
	if err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	if err := validateTextInput(shellCmd, "--command"); err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	resolvedPort, err := resolveInt32Alias(opts.readyPort, opts.waitPort, "--ready-port", "--wait-port")
	if err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	resolvedHTTP, err := resolveStringAlias(opts.readyHTTP, opts.waitHTTP, "--ready-http", "--wait-http")
	if err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	resolvedPattern, err := resolveStringAlias(opts.readyRegex, opts.waitPattern, "--ready-regex", "--wait-pattern")
	if err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	if err := validateTerminalRunArgs(shellCmd, resolvedPort, opts.timeoutSec, opts.lease, opts.split); err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	if err := validateRelativeSubPath(opts.cwd, "--cwd"); err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	if err := validateNoControlChars(opts.url, "--url"); err != nil {
		return rt.failValidation(err.Error(), hint)
	}

	reuse := opts.reuse
	ro := opts.reuseOrigin
	fc := opts.focus
	timeout := opts.timeoutSec
	payload := &api.TerminalStagePayload{
		Cmd:            shellCmd,
		Name:           strings.TrimSpace(opts.name),
		Reuse:          &reuse,
		WaitHTTP:       resolvedHTTP,
		WaitPattern:    resolvedPattern,
		URL:            strings.TrimSpace(opts.url),
		TimeoutSeconds: &timeout,
		Lease:          opts.lease,
		ItemID:         strings.TrimSpace(opts.itemID),
		Split:          opts.split,
		ReuseOrigin:    &ro,
		Focus:          &fc,
		Title:          opts.title,
		Summary:        opts.summary,
		Cwd:            strings.TrimSpace(opts.cwd),
		BotID:          strings.TrimSpace(opts.botID),
		SessionID:      strings.TrimSpace(opts.sessionID),
		WorktreeID:     strings.TrimSpace(opts.worktreeID),
	}
	if resolvedPort > 0 {
		wp := resolvedPort
		payload.WaitPort = &wp
	}
	if opts.noOpen {
		no := true
		payload.NoOpen = &no
	}
	if rt.isDryRun() {
		return rt.emitDryRun(cmd, "POST", "/v1/workbench/stage", nil, nil, payload)
	}

	client, caller, err := rt.v1ClientWithTimeout(cmd, hint, time.Duration(timeout*float64(time.Second))+waitTimeoutBuffer)
	if err != nil {
		return err
	}
	if !caller.IsAgentRun && payload.BotID != "" && !strings.HasPrefix(payload.BotID, "bot_") {
		resolvedBot, bErr := resolveSessionFilterBotID(cmd.Context(), client, rt, payload.BotID, "--bot", hint)
		if bErr != nil {
			return bErr
		}
		payload.BotID = resolvedBot
	}
	resp, err := client.TerminalStage(cmd.Context(), payload)
	if err != nil {
		return rt.failAPI(err, hint)
	}
	return rt.writeResult(cmd, resp)
}

func resolveTerminalCommandFlag(cmdFlag, commandFlag string) (string, error) {
	c1 := strings.TrimSpace(cmdFlag)
	c2 := strings.TrimSpace(commandFlag)
	if c1 != "" && c2 != "" && c1 != c2 {
		return "", fmt.Errorf("specify either --command or --cmd, not conflicting values")
	}
	resolved := firstNonEmpty(c2, c1)
	if resolved == "" {
		return "", fmt.Errorf("--command (or --cmd) is required")
	}
	return resolved, nil
}

func resolveTerminalIDArg(flagVal string, args []string) (string, error) {
	f := strings.TrimSpace(flagVal)
	p := ""
	if len(args) == 1 {
		p = strings.TrimSpace(args[0])
	}
	if f != "" && p != "" && f != p {
		return "", fmt.Errorf("specify either --terminal-id or a positional terminal ID, not conflicting values")
	}
	resolved := firstNonEmpty(p, f)
	if resolved == "" {
		return "", fmt.Errorf("terminal_id is required")
	}
	return resolved, nil
}

func resolveStringAlias(primary, alias, primaryName, aliasName string) (string, error) {
	p := strings.TrimSpace(primary)
	a := strings.TrimSpace(alias)
	if p != "" && a != "" && p != a {
		return "", fmt.Errorf("specify either %s or %s, not conflicting values", primaryName, aliasName)
	}
	return firstNonEmpty(p, a), nil
}

func resolveInt32Alias(primary, alias int32, primaryName, aliasName string) (int32, error) {
	if primary != 0 && alias != 0 && primary != alias {
		return 0, fmt.Errorf("specify either %s or %s, not conflicting values", primaryName, aliasName)
	}
	if primary != 0 {
		return primary, nil
	}
	return alias, nil
}

func validateTerminalRunArgs(shellCmd string, waitPort int32, timeoutSec float64, lease, split string) error {
	if strings.TrimSpace(shellCmd) == "" {
		return fmt.Errorf("--command is required")
	}
	if waitPort < 0 || waitPort > 65535 {
		return fmt.Errorf("--ready-port must be between 1 and 65535")
	}
	if timeoutSec < 0.5 || timeoutSec > 300.0 {
		return fmt.Errorf("--timeout must be between 0.5 and 300 seconds")
	}
	if !slices.Contains(validTerminalLeases, lease) {
		return fmt.Errorf("invalid --lease %q (allowed: run, session, acceptance, manual)", lease)
	}
	if !slices.Contains(validTerminalSplits, split) {
		return fmt.Errorf("invalid --split %q (allowed: right, current)", split)
	}
	return nil
}

package commands

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
	"github.com/LunaY77/ello/cli/internal/transport"
)

var (
	validSpaceLeases = []string{"run", "session", "acceptance", "manual"}
	validSpaceSplits = []string{"right", "current"}
	validFileModes   = []string{"preview", "source", "diff"}
)

const (
	defaultSpaceTerminalLines = 80
	maxSpaceTerminalLines     = 2000
)

type spaceTerminalRunOpts struct {
	cmd         string
	command     string
	name        string
	reuse       bool
	waitPort    int32
	waitHTTP    string
	waitPattern string
	waitExit    bool
	tailLines   int32
	timeoutSec  float64
	lease       string
	leaseID     string
	itemID      string
	focus       bool
	split       string
	cwd         string
}

type spaceTerminalWaitOpts struct {
	terminalID  string
	waitPattern string
	waitPort    int32
	waitHTTP    string
	waitExit    bool
	timeoutSec  float64
	lines       int32
}

type spaceStageOpts struct {
	cmd         string
	command     string
	name        string
	reuse       bool
	waitPort    int32
	waitHTTP    string
	waitPattern string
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
}

func newSpaceCmd(rt *cliRuntime) *cobra.Command {
	spaceCmd := &cobra.Command{
		Use:   "space",
		Short: "Stage terminals, embedded browsers, workspace files, and process leases",
	}

	terminalCmd := &cobra.Command{
		Use:   "terminal",
		Short: "Manage leased PTY terminals inside the active Bot Space",
	}
	terminalCmd.AddCommand(
		newSpaceTerminalRunCmd(rt),
		newSpaceTerminalReadCmd(rt),
		newSpaceTerminalWaitCmd(rt),
		newSpaceTerminalKillCmd(rt),
	)

	browserCmd := &cobra.Command{
		Use:   "browser",
		Short: "Open embedded browser views inside the active Bot Space",
	}
	browserCmd.AddCommand(newSpaceBrowserOpenCmd(rt))

	fileCmd := &cobra.Command{
		Use:   "file",
		Short: "Open workspace or scratch files inside the active Bot Space",
	}
	fileCmd.AddCommand(newSpaceFileOpenCmd(rt))

	spaceCmd.AddCommand(
		terminalCmd,
		browserCmd,
		fileCmd,
		newSpaceStageCmd(rt),
		newSpaceListCmd(rt),
		newSpaceCleanupCmd(rt),
	)
	return spaceCmd
}

func newSpaceTerminalRunCmd(rt *cliRuntime) *cobra.Command {
	opts := &spaceTerminalRunOpts{
		tailLines:  defaultSpaceTerminalLines,
		timeoutSec: 30.0,
		lease:      "run",
		split:      "right",
	}
	cmd := &cobra.Command{
		Use:   "run",
		Short: "Run a shell command in a managed PTY with optional readiness probes or exit wait",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runSpaceTerminalRun(cmd, rt, opts)
		},
	}
	cmd.Flags().StringVar(&opts.cmd, "cmd", "", "Shell command to execute in managed PTY")
	cmd.Flags().StringVar(&opts.command, "command", "", "Shell command to execute in managed PTY (alias for --cmd)")
	cmd.Flags().StringVar(&opts.name, "name", "", "Terminal tab label (used with --reuse)")
	cmd.Flags().BoolVar(&opts.reuse, "reuse", false, "Reuse an existing running terminal with the same name")
	cmd.Flags().Int32Var(&opts.waitPort, "wait-port", 0, "Wait for local TCP port readiness (1-65535)")
	cmd.Flags().StringVar(&opts.waitHTTP, "wait-http", "", "Wait for HTTP 2xx/3xx probe (URL or /path)")
	cmd.Flags().StringVar(&opts.waitPattern, "wait-pattern", "", "Wait for PTY output matching regex")
	cmd.Flags().BoolVar(&opts.waitExit, "wait-exit", false, "Wait until the process exits and return exit_code + tail_output")
	cmd.Flags().Int32Var(&opts.tailLines, "lines", opts.tailLines, "Trailing output lines to return with --wait-exit (1-2000)")
	cmd.Flags().Float64Var(&opts.timeoutSec, "timeout", opts.timeoutSec, "Readiness or exit wait timeout in seconds (0.5-300)")
	cmd.Flags().StringVar(&opts.lease, "lease", opts.lease, "Lease level: run|session|acceptance|manual")
	cmd.Flags().StringVar(&opts.leaseID, "lease-id", "", "Attach terminal to an existing lease ID")
	cmd.Flags().StringVar(&opts.itemID, "item-id", "", "Bind lease to a WorkItem ID")
	cmd.Flags().BoolVar(&opts.focus, "focus", false, "Focus the terminal tab on launch")
	cmd.Flags().StringVar(&opts.split, "split", opts.split, "Target pane split: right|current")
	cmd.Flags().StringVar(&opts.cwd, "cwd", "", "Optional relative working directory")
	return cmd
}

type spaceTerminalRunResult struct {
	OK             bool    `json:"ok"`
	TerminalID     string  `json:"terminal_id"`
	PGID           int32   `json:"pgid"`
	Name           string  `json:"name"`
	Reused         bool    `json:"reused"`
	LeaseID        string  `json:"lease_id"`
	LeaseLevel     string  `json:"lease_level"`
	ReadyMS        int64   `json:"ready_ms"`
	Port           *int32  `json:"port,omitempty"`
	HTTPStatus     *int32  `json:"http_status,omitempty"`
	MatchedPattern *string `json:"matched_pattern,omitempty"`
	Exited         bool    `json:"exited,omitempty"`
	ExitCode       *int32  `json:"exit_code,omitempty"`
	CommandOK      *bool   `json:"command_ok,omitempty"`
	TailOutput     string  `json:"tail_output,omitempty"`
	LeaseReleased  bool    `json:"lease_released,omitempty"`
	CommandID      *string `json:"command_id,omitempty"`
	AckStatus      string  `json:"ack_status"`
}

type spaceTerminalWaitResult struct {
	OK             bool    `json:"ok"`
	TerminalID     string  `json:"terminal_id"`
	Name           string  `json:"name"`
	Matched        bool    `json:"matched"`
	Alive          bool    `json:"alive"`
	Exited         bool    `json:"exited"`
	ExitCode       *int32  `json:"exit_code"`
	CommandOK      *bool   `json:"command_ok,omitempty"`
	ReadyMS        int64   `json:"ready_ms"`
	Port           *int32  `json:"port,omitempty"`
	HTTPStatus     *int32  `json:"http_status,omitempty"`
	MatchedPattern *string `json:"matched_pattern,omitempty"`
	TailOutput     string  `json:"tail_output"`
	Output         string  `json:"output"`
	LeaseID        string  `json:"lease_id,omitempty"`
	LeaseReleased  bool    `json:"lease_released"`
}

type spaceListResult struct {
	OK                bool                    `json:"ok"`
	BotID             string                  `json:"bot_id"`
	SessionID         string                  `json:"session_id"`
	WorktreeID        *string                 `json:"worktree_id,omitempty"`
	Leases            []api.SpaceLeaseView    `json:"leases"`
	Terminals         []api.SpaceTerminalView `json:"terminals"`
	ExitedHiddenCount int                     `json:"exited_hidden_count"`
}

type spaceCleanupReport struct {
	CleanedLeases         []string `json:"cleaned_leases"`
	TerminatedTerminals   []string `json:"terminated_terminals"`
	PrunedExitedTerminals int      `json:"pruned_exited_terminals"`
	ClosedTabs            int      `json:"closed_tabs"`
	ReleasedPorts         []int    `json:"released_ports"`
	Errors                []string `json:"errors"`
	Reason                string   `json:"reason,omitempty"`
	StoppedCount          int      `json:"stopped_count"`
	FailedCount           int      `json:"failed_count"`
}

type spaceCleanupResponse struct {
	OK     bool               `json:"ok"`
	Report spaceCleanupReport `json:"report"`
}

func newSpaceBridgeTransport(cmd *cobra.Command, rt *cliRuntime, hint string, timeout time.Duration) (*transport.Client, error) {
	_, creds, err := rt.bridgeClient(cmd, hint)
	if err != nil {
		return nil, err
	}
	tr, err := transport.NewClient(transport.Config{
		BaseURL:      creds.URL,
		Token:        creds.Token,
		Headers:      creds.Headers,
		RequireLocal: true,
		Timeout:      timeout,
	})
	if err != nil {
		return nil, rt.fail("INVALID_BRIDGE_URL", err.Error(), hint, 1, nil)
	}
	return tr, nil
}

func runSpaceTerminalRun(cmd *cobra.Command, rt *cliRuntime, opts *spaceTerminalRunOpts) error {
	const hint = "ello space terminal run --command '<shell>' [--wait-exit | --wait-port <port> | --wait-http <url> | --wait-pattern <regex>] [--timeout 30] --json"
	shellCmd, err := resolveSpaceCommandFlag(opts.cmd, opts.command)
	if err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	if err := validateSpaceRunArgs(shellCmd, opts.waitPort, opts.timeoutSec, opts.lease, opts.split); err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	if opts.waitExit && (opts.waitPort > 0 || strings.TrimSpace(opts.waitHTTP) != "") {
		return rt.failValidation("--wait-exit cannot be combined with --wait-port or --wait-http.", hint)
	}
	if opts.tailLines < 1 || opts.tailLines > maxSpaceTerminalLines {
		return rt.failValidation(fmt.Sprintf("--lines must be between 1 and %d.", maxSpaceTerminalLines), hint)
	}
	reuse := opts.reuse
	focus := opts.focus
	timeout := opts.timeoutSec
	payload := &api.SpaceTerminalRunPayload{
		Cmd:            shellCmd,
		Name:           opts.name,
		Reuse:          &reuse,
		WaitHTTP:       opts.waitHTTP,
		WaitPattern:    opts.waitPattern,
		TimeoutSeconds: &timeout,
		Lease:          opts.lease,
		LeaseID:        opts.leaseID,
		ItemID:         opts.itemID,
		Focus:          &focus,
		Split:          opts.split,
		Cwd:            opts.cwd,
	}
	if opts.waitPort > 0 {
		wp := opts.waitPort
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
	tr, err := newSpaceBridgeTransport(cmd, rt, hint, time.Duration(timeout*float64(time.Second))+waitTimeoutBuffer)
	if err != nil {
		return err
	}
	var resp spaceTerminalRunResult
	if err := tr.DoJSON(cmd.Context(), http.MethodPost, "/internal/v1/workbench/terminal/run", nil, payload, &resp); err != nil {
		return rt.failAPI(err, hint)
	}
	if rt.isJSON() {
		return rt.printer().WriteJSON(&resp)
	}
	rows := [][2]string{
		{"TERMINAL_ID", resp.TerminalID},
		{"LEASE_ID", resp.LeaseID},
		{"PGID", fmt.Sprintf("%d", resp.PGID)},
		{"ACK_STATUS", resp.AckStatus},
	}
	if resp.Exited {
		rows = append(rows, [2]string{"EXITED", "true"})
		if resp.ExitCode != nil {
			rows = append(rows, [2]string{"EXIT_CODE", fmt.Sprintf("%d", *resp.ExitCode)})
		}
		if resp.CommandOK != nil {
			rows = append(rows, [2]string{"COMMAND_OK", fmt.Sprintf("%t", *resp.CommandOK)})
		}
		rows = append(rows, [2]string{"LEASE_RELEASED", fmt.Sprintf("%t", resp.LeaseReleased)})
	}
	if err := rt.printer().WriteKV(rows); err != nil {
		return err
	}
	if resp.TailOutput != "" {
		_, err = fmt.Fprintf(rt.out, "\n%s\n", resp.TailOutput)
		return err
	}
	return nil
}

func newSpaceTerminalReadCmd(rt *cliRuntime) *cobra.Command {
	var (
		terminalID string
		lines      int32 = defaultSpaceTerminalLines
	)
	cmd := &cobra.Command{
		Use:   "read [terminal_id]",
		Short: "Read recent redacted output and runtime status of a managed PTY terminal",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello space terminal read --terminal-id '<tid>' [--lines 80] --json"
			tid, err := resolveSpaceTerminalID(terminalID, args)
			if err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if lines < 1 || lines > maxSpaceTerminalLines {
				return rt.failValidation(fmt.Sprintf("--lines must be between 1 and %d.", maxSpaceTerminalLines), hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.SpaceTerminalRead(cmd.Context(), &api.SpaceTerminalReadPayload{
				TerminalID: tid,
				Lines:      lines,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.printer().WriteJSON(resp)
			}
			exitStr := "-"
			if resp.ExitCode != nil {
				exitStr = fmt.Sprintf("%d", *resp.ExitCode)
			}
			if err := rt.printer().WriteKV([][2]string{
				{"TERMINAL_ID", resp.TerminalID},
				{"ALIVE", fmt.Sprintf("%t", resp.Alive)},
				{"EXIT_CODE", exitStr},
				{"TRUNCATED", fmt.Sprintf("%t", resp.Truncated)},
			}); err != nil {
				return err
			}
			if resp.Output != "" {
				_, err = fmt.Fprintf(rt.out, "\n%s\n", resp.Output)
				return err
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&terminalID, "terminal-id", "", "Managed terminal ID to read")
	cmd.Flags().Int32Var(&lines, "lines", lines, "Maximum number of trailing lines to return (1-2000)")
	return cmd
}

func newSpaceTerminalWaitCmd(rt *cliRuntime) *cobra.Command {
	opts := &spaceTerminalWaitOpts{
		timeoutSec: 30.0,
		lines:      defaultSpaceTerminalLines,
	}
	cmd := &cobra.Command{
		Use:   "wait [terminal_id]",
		Short: "Wait for a managed PTY terminal to satisfy probes or exit",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runSpaceTerminalWait(cmd, rt, args, opts)
		},
	}
	cmd.Flags().StringVar(&opts.terminalID, "terminal-id", "", "Managed terminal ID to wait on")
	cmd.Flags().StringVar(&opts.waitPattern, "wait-pattern", "", "Wait for PTY output matching regex")
	cmd.Flags().Int32Var(&opts.waitPort, "wait-port", 0, "Wait for local TCP port listening (1-65535)")
	cmd.Flags().StringVar(&opts.waitHTTP, "wait-http", "", "Wait for HTTP 2xx/3xx probe (URL or /path)")
	cmd.Flags().BoolVar(&opts.waitExit, "wait-exit", false, "Wait until the managed terminal process exits")
	cmd.Flags().Float64Var(&opts.timeoutSec, "timeout", opts.timeoutSec, "Wait timeout in seconds (0.5-300)")
	cmd.Flags().Int32Var(&opts.lines, "lines", opts.lines, "Maximum number of trailing output lines to return (1-2000)")
	return cmd
}

func runSpaceTerminalWait(cmd *cobra.Command, rt *cliRuntime, args []string, opts *spaceTerminalWaitOpts) error {
	const hint = "ello space terminal wait --terminal-id '<tid>' [--wait-pattern '<regex>' | --wait-port <port> | --wait-http '<url>' | --wait-exit] [--timeout 30] [--lines 80] --json"
	tid, err := resolveSpaceTerminalID(opts.terminalID, args)
	if err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	if opts.waitPort < 0 || opts.waitPort > 65535 {
		return rt.failValidation("--wait-port must be between 1 and 65535.", hint)
	}
	if opts.waitPort == 0 && strings.TrimSpace(opts.waitHTTP) == "" && strings.TrimSpace(opts.waitPattern) == "" && !opts.waitExit {
		return rt.failValidation("Specify at least one of --wait-pattern, --wait-port, --wait-http, or --wait-exit.", hint)
	}
	if opts.waitExit && (opts.waitPort > 0 || strings.TrimSpace(opts.waitHTTP) != "") {
		return rt.failValidation("--wait-exit cannot be combined with --wait-port or --wait-http.", hint)
	}
	if opts.timeoutSec < 0.5 || opts.timeoutSec > 300.0 {
		return rt.failValidation("--timeout must be between 0.5 and 300 seconds.", hint)
	}
	if opts.lines < 1 || opts.lines > maxSpaceTerminalLines {
		return rt.failValidation(fmt.Sprintf("--lines must be between 1 and %d.", maxSpaceTerminalLines), hint)
	}
	timeout := opts.timeoutSec
	lines := opts.lines
	payload := &api.SpaceTerminalWaitPayload{
		TerminalID:  tid,
		WaitPattern: opts.waitPattern,
		WaitHTTP:    opts.waitHTTP,
		TimeoutSec:  &timeout,
		TailLines:   &lines,
	}
	if opts.waitPort > 0 {
		wp := opts.waitPort
		payload.WaitPort = &wp
	}
	if opts.waitExit {
		we := true
		payload.WaitExit = &we
	}
	tr, err := newSpaceBridgeTransport(cmd, rt, hint, time.Duration(timeout*float64(time.Second))+waitTimeoutBuffer)
	if err != nil {
		return err
	}
	var resp spaceTerminalWaitResult
	if err := tr.DoJSON(cmd.Context(), http.MethodPost, "/internal/v1/workbench/terminal/wait", nil, payload, &resp); err != nil {
		return rt.failAPI(err, hint)
	}
	if rt.isJSON() {
		return rt.printer().WriteJSON(&resp)
	}
	exitStr := "-"
	if resp.ExitCode != nil {
		exitStr = fmt.Sprintf("%d", *resp.ExitCode)
	}
	rows := [][2]string{
		{"TERMINAL_ID", resp.TerminalID},
		{"MATCHED", fmt.Sprintf("%t", resp.Matched)},
		{"ALIVE", fmt.Sprintf("%t", resp.Alive)},
		{"EXITED", fmt.Sprintf("%t", resp.Exited)},
		{"EXIT_CODE", exitStr},
	}
	if resp.CommandOK != nil {
		rows = append(rows, [2]string{"COMMAND_OK", fmt.Sprintf("%t", *resp.CommandOK)})
	}
	rows = append(rows,
		[2]string{"READY_MS", fmt.Sprintf("%d", resp.ReadyMS)},
		[2]string{"LEASE_RELEASED", fmt.Sprintf("%t", resp.LeaseReleased)},
	)
	if err := rt.printer().WriteKV(rows); err != nil {
		return err
	}
	if resp.Output != "" {
		_, err = fmt.Fprintf(rt.out, "\n%s\n", resp.Output)
		return err
	}
	return nil
}

func newSpaceTerminalKillCmd(rt *cliRuntime) *cobra.Command {
	var (
		terminalID string
		graceSec   float64
	)
	cmd := &cobra.Command{
		Use:   "kill [terminal_id]",
		Short: "Terminate a managed PTY terminal process group and release its idle lease",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello space terminal kill --terminal-id '<tid>' --json"
			tid, err := resolveSpaceTerminalID(terminalID, args)
			if err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if graceSec < 0 || graceSec > 60 {
				return rt.failValidation("--grace must be between 0 and 60 seconds.", hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			payload := &api.SpaceTerminalKillPayload{TerminalID: tid}
			if graceSec > 0 {
				g := graceSec
				payload.GraceSeconds = &g
			}
			resp, err := client.SpaceTerminalKill(cmd.Context(), payload)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.printer().WriteJSON(resp)
			}
			portsStr := make([]string, len(resp.ReleasedPorts))
			for i, p := range resp.ReleasedPorts {
				portsStr[i] = fmt.Sprintf("%d", p)
			}
			return rt.printer().WriteKV([][2]string{
				{"TERMINAL_ID", resp.TerminalID},
				{"KILLED", fmt.Sprintf("%t", resp.Killed)},
				{"RELEASED_LEASES", strings.Join(resp.ReleasedLeaseIDs, ",")},
				{"RELEASED_PORTS", strings.Join(portsStr, ",")},
			})
		},
	}
	cmd.Flags().StringVar(&terminalID, "terminal-id", "", "Managed terminal ID to terminate")
	cmd.Flags().Float64Var(&graceSec, "grace", 0, "Optional graceful shutdown timeout in seconds before forced kill")
	return cmd
}

func newSpaceBrowserOpenCmd(rt *cliRuntime) *cobra.Command {
	var (
		urlFlag     string
		split       string
		reuseOrigin bool
		focus       bool
		noOpen      bool
		title       string
		leaseID     string
		summary     string
	)
	cmd := &cobra.Command{
		Use:   "open [target]",
		Short: "Open an http(s) URL or local .html file in the Bot Space browser",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello space browser open <url_or_local_html> [--split right|current] [--reuse-origin] [--focus] [--no-open] --json"
			target := strings.TrimSpace(urlFlag)
			if target == "" && len(args) == 1 {
				target = strings.TrimSpace(args[0])
			}
			if target == "" {
				return rt.failValidation("Provide a URL or local .html path via positional argument or --url.", hint)
			}
			if !slices.Contains(validSpaceSplits, split) {
				return rt.failValidation(fmt.Sprintf("Invalid --split %q (allowed: right, current).", split), hint)
			}
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			ro := reuseOrigin
			fc := focus
			payload := &api.SpaceBrowserOpenPayload{
				URL:         target,
				Split:       split,
				ReuseOrigin: &ro,
				Focus:       &fc,
				Title:       title,
				LeaseID:     leaseID,
				Summary:     summary,
			}
			if noOpen {
				no := true
				payload.NoOpen = &no
			}
			resp, err := client.SpaceBrowserOpen(cmd.Context(), payload)
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.printer().WriteJSON(resp)
			}
			rows := [][2]string{
				{"COMMAND_ID", resp.CommandID},
				{"URL", resp.URL},
				{"PANE", resp.Pane},
				{"REUSED", fmt.Sprintf("%t", resp.Reused)},
				{"ACK_STATUS", resp.AckStatus},
			}
			if resp.BrowserTabID != nil && *resp.BrowserTabID != "" {
				rows = append(rows, [2]string{"BROWSER_TAB_ID", *resp.BrowserTabID})
			}
			return rt.printer().WriteKV(rows)
		},
	}
	cmd.Flags().StringVar(&urlFlag, "url", "", "Target URL or local .html path")
	cmd.Flags().StringVar(&split, "split", "right", "Pane split: right|current")
	cmd.Flags().BoolVar(&reuseOrigin, "reuse-origin", true, "Reuse an existing tab on the same origin")
	cmd.Flags().BoolVar(&focus, "focus", true, "Focus the opened browser tab")
	cmd.Flags().BoolVar(&noOpen, "no-open", false, "Validate URL without opening a foreground browser tab")
	cmd.Flags().StringVar(&title, "title", "", "Optional tab title")
	cmd.Flags().StringVar(&leaseID, "lease-id", "", "Optional associated lease ID")
	cmd.Flags().StringVar(&summary, "summary", "", "Optional readiness summary for background staging")
	return cmd
}

type spaceFileOpenOpts struct {
	pathFlag string
	line     int32
	mode     string
	split    string
	focus    bool
	title    string
}

func newSpaceFileOpenCmd(rt *cliRuntime) *cobra.Command {
	opts := &spaceFileOpenOpts{
		split: "right",
		focus: true,
	}
	cmd := &cobra.Command{
		Use:   "open [target]",
		Short: "Open a confined workspace or scratch file in the Bot Space",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runSpaceFileOpen(cmd, rt, args, opts)
		},
	}
	cmd.Flags().StringVar(&opts.pathFlag, "path", "", "Workspace or scratch file path")
	cmd.Flags().Int32Var(&opts.line, "line", 0, "Highlight line number (>= 1)")
	cmd.Flags().StringVar(&opts.mode, "mode", "", "View mode: preview|source|diff")
	cmd.Flags().StringVar(&opts.split, "split", "right", "Pane split: right|current")
	cmd.Flags().BoolVar(&opts.focus, "focus", true, "Focus the opened file tab")
	cmd.Flags().StringVar(&opts.title, "title", "", "Optional tab title")
	return cmd
}

func runSpaceFileOpen(cmd *cobra.Command, rt *cliRuntime, args []string, opts *spaceFileOpenOpts) error {
	const hint = "ello space file open <path> [--line <n>] [--mode preview|source|diff] [--split right|current] --json"
	target := strings.TrimSpace(opts.pathFlag)
	if target == "" && len(args) == 1 {
		target = strings.TrimSpace(args[0])
	}
	lineSet := cmd.Flags().Changed("line")
	if err := validateSpaceFileOpenArgs(target, opts.line, lineSet, opts.mode, opts.split); err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	client, _, err := rt.bridgeClient(cmd, hint)
	if err != nil {
		return err
	}
	fc := opts.focus
	payload := &api.SpaceFileOpenPayload{
		Path:  target,
		Mode:  opts.mode,
		Split: opts.split,
		Focus: &fc,
		Title: opts.title,
	}
	if lineSet {
		ln := opts.line
		payload.Line = &ln
	}
	resp, err := client.SpaceFileOpen(cmd.Context(), payload)
	if err != nil {
		return rt.failAPI(err, hint)
	}
	if rt.isJSON() {
		return rt.printer().WriteJSON(resp)
	}
	return rt.printer().WriteKV([][2]string{
		{"COMMAND_ID", resp.CommandId},
		{"FILE_PATH", resp.FilePath},
		{"PANE", resp.Pane},
		{"ACK_STATUS", resp.AckStatus},
	})
}

func validateSpaceFileOpenArgs(target string, line int32, lineSet bool, mode, split string) error {
	if target == "" {
		return fmt.Errorf("provide a file path via positional argument or --path")
	}
	if lineSet && line < 1 {
		return fmt.Errorf("--line must be >= 1")
	}
	if mode != "" && !slices.Contains(validFileModes, mode) {
		return fmt.Errorf("invalid --mode %q (allowed: preview, source, diff)", mode)
	}
	if !slices.Contains(validSpaceSplits, split) {
		return fmt.Errorf("invalid --split %q (allowed: right, current)", split)
	}
	return nil
}

func newSpaceStageCmd(rt *cliRuntime) *cobra.Command {
	opts := &spaceStageOpts{
		timeoutSec:  30.0,
		lease:       "acceptance",
		split:       "right",
		reuseOrigin: true,
		focus:       true,
	}
	cmd := &cobra.Command{
		Use:   "stage",
		Short: "Atomically start a service, probe readiness, and open the embedded browser",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runSpaceStage(cmd, rt, opts)
		},
	}
	cmd.Flags().StringVar(&opts.cmd, "cmd", "", "Shell command starting the target service")
	cmd.Flags().StringVar(&opts.command, "command", "", "Shell command starting the target service (alias for --cmd)")
	cmd.Flags().StringVar(&opts.name, "name", "", "Managed terminal label")
	cmd.Flags().BoolVar(&opts.reuse, "reuse", false, "Reuse an existing active terminal with the same name")
	cmd.Flags().Int32Var(&opts.waitPort, "wait-port", 0, "Wait for local TCP port listening (1-65535)")
	cmd.Flags().StringVar(&opts.waitHTTP, "wait-http", "", "Wait for HTTP 2xx/3xx probe (URL or /path)")
	cmd.Flags().StringVar(&opts.waitPattern, "wait-pattern", "", "Wait for PTY output matching regex")
	cmd.Flags().StringVar(&opts.url, "url", "", "URL to open in embedded browser after readiness")
	cmd.Flags().Float64Var(&opts.timeoutSec, "timeout", opts.timeoutSec, "Readiness timeout in seconds (0.5-300)")
	cmd.Flags().StringVar(&opts.lease, "lease", opts.lease, "Lease level: run|session|acceptance|manual")
	cmd.Flags().StringVar(&opts.itemID, "item-id", "", "Optional associated WorkItem ID")
	cmd.Flags().StringVar(&opts.split, "split", opts.split, "Browser pane split: right|current")
	cmd.Flags().BoolVar(&opts.reuseOrigin, "reuse-origin", true, "Reuse an existing browser tab on the same origin")
	cmd.Flags().BoolVar(&opts.focus, "focus", true, "Focus the staged browser tab")
	cmd.Flags().BoolVar(&opts.noOpen, "no-open", false, "Start and probe the service without opening a browser tab")
	cmd.Flags().StringVar(&opts.title, "title", "", "Optional browser tab title")
	cmd.Flags().StringVar(&opts.summary, "summary", "", "Optional readiness summary")
	cmd.Flags().StringVar(&opts.cwd, "cwd", "", "Optional relative working directory")
	return cmd
}

func runSpaceStage(cmd *cobra.Command, rt *cliRuntime, opts *spaceStageOpts) error {
	const hint = "ello space stage --command '<shell>' [--wait-port <port>] [--url http://127.0.0.1:<port>] [--no-open] [--lease acceptance] --json"
	shellCmd, err := resolveSpaceCommandFlag(opts.cmd, opts.command)
	if err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	if err := validateSpaceRunArgs(shellCmd, opts.waitPort, opts.timeoutSec, opts.lease, opts.split); err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	client, _, err := rt.bridgeClient(cmd, hint)
	if err != nil {
		return err
	}
	reuse := opts.reuse
	ro := opts.reuseOrigin
	fc := opts.focus
	timeout := opts.timeoutSec
	payload := &api.SpaceStagePayload{
		Cmd:            shellCmd,
		Name:           opts.name,
		Reuse:          &reuse,
		WaitHTTP:       opts.waitHTTP,
		WaitPattern:    opts.waitPattern,
		URL:            opts.url,
		TimeoutSeconds: &timeout,
		Lease:          opts.lease,
		ItemID:         opts.itemID,
		Split:          opts.split,
		ReuseOrigin:    &ro,
		Focus:          &fc,
		Title:          opts.title,
		Summary:        opts.summary,
		Cwd:            opts.cwd,
	}
	if opts.waitPort > 0 {
		wp := opts.waitPort
		payload.WaitPort = &wp
	}
	if opts.noOpen {
		no := true
		payload.NoOpen = &no
	}
	client = client.WithTimeout(time.Duration(timeout*float64(time.Second)) + waitTimeoutBuffer)
	resp, err := client.SpaceStage(cmd.Context(), payload)
	if err != nil {
		return rt.failAPI(err, hint)
	}
	if rt.isJSON() {
		return rt.printer().WriteJSON(resp)
	}
	rows := [][2]string{
		{"TERMINAL_ID", resp.TerminalID},
		{"LEASE_ID", resp.LeaseID},
		{"URL", resp.URL},
		{"REUSED", fmt.Sprintf("%t", resp.Reused)},
		{"NO_OPEN", fmt.Sprintf("%t", resp.NoOpen)},
		{"ACK_STATUS", resp.AckStatus},
	}
	if resp.BrowserTabID != nil && *resp.BrowserTabID != "" {
		rows = append(rows, [2]string{"BROWSER_TAB_ID", *resp.BrowserTabID})
	}
	return rt.printer().WriteKV(rows)
}

func newSpaceListCmd(rt *cliRuntime) *cobra.Command {
	var includeAll bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List active process leases and managed services in the Bot Space (hides exited terminals by default)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello space list [--all] --json"
			tr, err := newSpaceBridgeTransport(cmd, rt, hint, 0)
			if err != nil {
				return err
			}
			var q url.Values
			if includeAll {
				q = url.Values{"include_exited": []string{"true"}}
			}
			var resp spaceListResult
			if err := tr.DoJSON(cmd.Context(), http.MethodGet, "/internal/v1/workbench/list", q, nil, &resp); err != nil {
				return rt.failAPI(err, hint)
			}
			if resp.Leases == nil {
				resp.Leases = []api.SpaceLeaseView{}
			}
			if resp.Terminals == nil {
				resp.Terminals = []api.SpaceTerminalView{}
			}
			if rt.isJSON() {
				return rt.printer().WriteJSON(&resp)
			}
			rows := make([][]string, 0, len(resp.Leases))
			for _, lease := range resp.Leases {
				rows = append(rows, []string{
					lease.LeaseID,
					lease.Level,
					fmt.Sprintf("%d", len(lease.TerminalIDs)),
					fmt.Sprintf("%d", lease.BrowserTabs),
					fmt.Sprintf("%t", lease.Released),
				})
			}
			if err := rt.printer().WriteTable([]string{"LEASE_ID", "LEVEL", "TERMINALS", "BROWSER_TABS", "RELEASED"}, rows); err != nil {
				return err
			}
			if resp.ExitedHiddenCount > 0 {
				_, err = fmt.Fprintf(rt.out, "\n(%d exited terminals hidden; pass --all to view them or run 'ello space cleanup --all-owned' to prune)\n", resp.ExitedHiddenCount)
				return err
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&includeAll, "all", false, "Include exited (alive=false) historical terminals in output")
	return cmd
}

func newSpaceCleanupCmd(rt *cliRuntime) *cobra.Command {
	var (
		leaseID    string
		leaseAlias string
		allOwned   bool
	)
	cmd := &cobra.Command{
		Use:   "cleanup",
		Short: "Terminate leased process groups, prune exited terminal records, and verify cleanup verdict",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello space cleanup --lease-id <lease_id> | --all-owned --json"
			lid := strings.TrimSpace(leaseID)
			alias := strings.TrimSpace(leaseAlias)
			if lid != "" && alias != "" && lid != alias {
				return rt.failValidation("Specify either --lease-id or --lease, not conflicting values.", hint)
			}
			resolvedLease := firstNonEmpty(lid, alias)
			if resolvedLease == "" && !allOwned {
				return rt.failValidation("Specify --lease-id <lease_id> (or --lease <lease_id>) or --all-owned.", hint)
			}
			tr, err := newSpaceBridgeTransport(cmd, rt, hint, 0)
			if err != nil {
				return err
			}
			var resp spaceCleanupResponse
			if err := tr.DoJSON(cmd.Context(), http.MethodPost, "/internal/v1/workbench/cleanup", nil, &api.InternalWorkbenchCleanupRequest{
				LeaseId:  resolvedLease,
				AllOwned: allOwned,
			}, &resp); err != nil {
				return rt.failAPI(err, hint)
			}
			if resp.Report.CleanedLeases == nil {
				resp.Report.CleanedLeases = []string{}
			}
			if resp.Report.TerminatedTerminals == nil {
				resp.Report.TerminatedTerminals = []string{}
			}
			if resp.Report.ReleasedPorts == nil {
				resp.Report.ReleasedPorts = []int{}
			}
			if resp.Report.Errors == nil {
				resp.Report.Errors = []string{}
			}
			if rt.isJSON() {
				return rt.printer().WriteJSON(&resp)
			}
			return rt.printer().WriteKV([][2]string{
				{"OK", fmt.Sprintf("%t", resp.OK)},
				{"CLEANED_LEASES", fmt.Sprintf("%d", len(resp.Report.CleanedLeases))},
				{"PRUNED_EXITED_TERMINALS", fmt.Sprintf("%d", resp.Report.PrunedExitedTerminals)},
			})
		},
	}
	cmd.Flags().StringVar(&leaseID, "lease-id", "", "Specific lease ID to clean up")
	cmd.Flags().StringVar(&leaseAlias, "lease", "", "Backwards-compatible alias for --lease-id")
	cmd.Flags().BoolVar(&allOwned, "all-owned", false, "Clean up all active leases and exited terminal records owned by the caller")
	return cmd
}

func resolveSpaceCommandFlag(cmdFlag, commandFlag string) (string, error) {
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

func resolveSpaceTerminalID(flagVal string, args []string) (string, error) {
	f := strings.TrimSpace(flagVal)
	p := ""
	if len(args) == 1 {
		p = strings.TrimSpace(args[0])
	}
	if f != "" && p != "" && f != p {
		return "", fmt.Errorf("specify either --terminal-id or a positional terminal ID, not conflicting values")
	}
	resolved := firstNonEmpty(f, p)
	if resolved == "" {
		return "", fmt.Errorf("--terminal-id is required")
	}
	return resolved, nil
}

func validateSpaceRunArgs(shellCmd string, waitPort int32, timeoutSec float64, lease, split string) error {
	if strings.TrimSpace(shellCmd) == "" {
		return fmt.Errorf("--command (or --cmd) is required")
	}
	if waitPort < 0 || waitPort > 65535 {
		return fmt.Errorf("--wait-port must be between 1 and 65535")
	}
	if timeoutSec < 0.5 || timeoutSec > 300.0 {
		return fmt.Errorf("--timeout must be between 0.5 and 300 seconds")
	}
	if !slices.Contains(validSpaceLeases, lease) {
		return fmt.Errorf("invalid --lease %q (allowed: run, session, acceptance, manual)", lease)
	}
	if !slices.Contains(validSpaceSplits, split) {
		return fmt.Errorf("invalid --split %q (allowed: right, current)", split)
	}
	return nil
}

package commands

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
)

var (
	validSpaceLeases = []string{"run", "session", "acceptance", "manual"}
	validSpaceSplits = []string{"right", "current"}
	validFileModes   = []string{"preview", "source", "diff"}
)

type spaceTerminalRunOpts struct {
	cmd         string
	name        string
	reuse       bool
	waitPort    int32
	waitHTTP    string
	waitPattern string
	timeoutSec  float64
	lease       string
	leaseID     string
	itemID      string
	focus       bool
	split       string
	cwd         string
}

type spaceStageOpts struct {
	cmd         string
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
	terminalCmd.AddCommand(newSpaceTerminalRunCmd(rt))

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
		timeoutSec: 30.0,
		lease:      "run",
		split:      "right",
	}
	cmd := &cobra.Command{
		Use:   "run",
		Short: "Run a shell command in a managed PTY with optional readiness probes",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runSpaceTerminalRun(cmd, rt, opts)
		},
	}
	cmd.Flags().StringVar(&opts.cmd, "cmd", "", "Shell command to execute in managed PTY")
	cmd.Flags().StringVar(&opts.name, "name", "", "Terminal tab label (used with --reuse)")
	cmd.Flags().BoolVar(&opts.reuse, "reuse", false, "Reuse an existing running terminal with the same name")
	cmd.Flags().Int32Var(&opts.waitPort, "wait-port", 0, "Wait for local TCP port readiness (1-65535)")
	cmd.Flags().StringVar(&opts.waitHTTP, "wait-http", "", "Wait for HTTP 2xx/3xx probe (URL or /path)")
	cmd.Flags().StringVar(&opts.waitPattern, "wait-pattern", "", "Wait for PTY output matching regex")
	cmd.Flags().Float64Var(&opts.timeoutSec, "timeout", opts.timeoutSec, "Readiness probe timeout in seconds (0.5-300)")
	cmd.Flags().StringVar(&opts.lease, "lease", opts.lease, "Lease level: run|session|acceptance|manual")
	cmd.Flags().StringVar(&opts.leaseID, "lease-id", "", "Attach terminal to an existing lease ID")
	cmd.Flags().StringVar(&opts.itemID, "item-id", "", "Bind lease to a WorkItem ID")
	cmd.Flags().BoolVar(&opts.focus, "focus", false, "Focus the terminal tab on launch")
	cmd.Flags().StringVar(&opts.split, "split", opts.split, "Target pane split: right|current")
	cmd.Flags().StringVar(&opts.cwd, "cwd", "", "Optional relative working directory")
	return cmd
}

func runSpaceTerminalRun(cmd *cobra.Command, rt *cliRuntime, opts *spaceTerminalRunOpts) error {
	const hint = "ello space terminal run --cmd '<shell>' [--wait-port <port>] [--lease run|session|acceptance|manual] --json"
	if err := validateSpaceRunArgs(opts.cmd, opts.waitPort, opts.timeoutSec, opts.lease, opts.split); err != nil {
		return rt.failValidation(err.Error(), hint)
	}
	client, _, err := rt.bridgeClient(cmd, hint)
	if err != nil {
		return err
	}
	reuse := opts.reuse
	focus := opts.focus
	timeout := opts.timeoutSec
	payload := &api.SpaceTerminalRunPayload{
		Cmd:            opts.cmd,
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
	client = client.WithTimeout(time.Duration(timeout*float64(time.Second)) + waitTimeoutBuffer)
	resp, err := client.SpaceTerminalRun(cmd.Context(), payload)
	if err != nil {
		return rt.failAPI(err, hint)
	}
	if rt.isJSON() {
		return rt.printer().WriteJSON(resp)
	}
	return rt.printer().WriteKV([][2]string{
		{"TERMINAL_ID", resp.TerminalId},
		{"LEASE_ID", resp.LeaseId},
		{"PGID", fmt.Sprintf("%d", resp.Pgid)},
		{"ACK_STATUS", resp.AckStatus},
	})
}

func newSpaceBrowserOpenCmd(rt *cliRuntime) *cobra.Command {
	var (
		urlFlag     string
		split       string
		reuseOrigin bool
		focus       bool
		title       string
		leaseID     string
		summary     string
	)
	cmd := &cobra.Command{
		Use:   "open [target]",
		Short: "Open an http(s) URL or local .html file in the Bot Space browser",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello space browser open <url_or_local_html> [--split right|current] [--reuse-origin] [--focus] --json"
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
			resp, err := client.SpaceBrowserOpen(cmd.Context(), &api.SpaceBrowserOpenPayload{
				URL:         target,
				Split:       split,
				ReuseOrigin: &ro,
				Focus:       &fc,
				Title:       title,
				LeaseID:     leaseID,
				Summary:     summary,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.printer().WriteJSON(resp)
			}
			return rt.printer().WriteKV([][2]string{
				{"COMMAND_ID", resp.CommandId},
				{"URL", resp.Url},
				{"PANE", resp.Pane},
				{"ACK_STATUS", resp.AckStatus},
			})
		},
	}
	cmd.Flags().StringVar(&urlFlag, "url", "", "Target URL or local .html path")
	cmd.Flags().StringVar(&split, "split", "right", "Pane split: right|current")
	cmd.Flags().BoolVar(&reuseOrigin, "reuse-origin", true, "Reuse an existing tab on the same origin")
	cmd.Flags().BoolVar(&focus, "focus", true, "Focus the opened browser tab")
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
	cmd.Flags().StringVar(&opts.title, "title", "", "Optional browser tab title")
	cmd.Flags().StringVar(&opts.summary, "summary", "", "Optional readiness summary")
	cmd.Flags().StringVar(&opts.cwd, "cwd", "", "Optional relative working directory")
	return cmd
}

func runSpaceStage(cmd *cobra.Command, rt *cliRuntime, opts *spaceStageOpts) error {
	const hint = "ello space stage --cmd '<shell>' --wait-port <port> [--url http://127.0.0.1:<port>] [--lease acceptance] --json"
	if err := validateSpaceRunArgs(opts.cmd, opts.waitPort, opts.timeoutSec, opts.lease, opts.split); err != nil {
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
		Cmd:            opts.cmd,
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
	client = client.WithTimeout(time.Duration(timeout*float64(time.Second)) + waitTimeoutBuffer)
	resp, err := client.SpaceStage(cmd.Context(), payload)
	if err != nil {
		return rt.failAPI(err, hint)
	}
	if rt.isJSON() {
		return rt.printer().WriteJSON(resp)
	}
	return rt.printer().WriteKV([][2]string{
		{"TERMINAL_ID", resp.TerminalId},
		{"LEASE_ID", resp.LeaseId},
		{"URL", resp.Url},
		{"ACK_STATUS", resp.AckStatus},
	})
}

func newSpaceListCmd(rt *cliRuntime) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List active process leases and managed services in the Bot Space",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello space list --json"
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.InternalWorkbenchList(cmd.Context(), &api.InternalWorkbenchListRequest{})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.printer().WriteJSON(resp)
			}
			rows := make([][]string, 0, len(resp.Leases))
			for _, lease := range resp.Leases {
				rows = append(rows, []string{
					lease.LeaseId,
					lease.Level,
					fmt.Sprintf("%d", len(lease.TerminalIds)),
					fmt.Sprintf("%d", lease.BrowserTabs),
					fmt.Sprintf("%t", lease.Released),
				})
			}
			return rt.printer().WriteTable([]string{"LEASE_ID", "LEVEL", "TERMINALS", "BROWSER_TABS", "RELEASED"}, rows)
		},
	}
}

func newSpaceCleanupCmd(rt *cliRuntime) *cobra.Command {
	var (
		leaseID    string
		leaseAlias string
		allOwned   bool
	)
	cmd := &cobra.Command{
		Use:   "cleanup",
		Short: "Terminate leased process groups and verify cleanup verdict",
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
			client, _, err := rt.bridgeClient(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.InternalWorkbenchCleanup(cmd.Context(), &api.InternalWorkbenchCleanupRequest{
				LeaseId:  resolvedLease,
				AllOwned: allOwned,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if rt.isJSON() {
				return rt.printer().WriteJSON(resp)
			}
			return rt.printer().WriteKV([][2]string{
				{"OK", fmt.Sprintf("%t", resp.Ok)},
			})
		},
	}
	cmd.Flags().StringVar(&leaseID, "lease-id", "", "Specific lease ID to clean up")
	cmd.Flags().StringVar(&leaseAlias, "lease", "", "Backwards-compatible alias for --lease-id")
	cmd.Flags().BoolVar(&allOwned, "all-owned", false, "Clean up all active leases owned by the caller")
	return cmd
}

func validateSpaceRunArgs(shellCmd string, waitPort int32, timeoutSec float64, lease, split string) error {
	if strings.TrimSpace(shellCmd) == "" {
		return fmt.Errorf("--cmd is required")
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

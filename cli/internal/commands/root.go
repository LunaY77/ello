// Package commands wires the Cobra command tree for the standalone ello CLI.
// It deliberately excludes daemon and SQLite operations (serve, db migrate)
// which belong exclusively to ello-server.
package commands

import (
	"errors"
	"io"
	"strings"

	"github.com/spf13/cobra"
)

// Version is overridden via ldflags at release build time.
var Version = "0.1.0"

// Execute runs the ello CLI with explicit arguments and I/O streams, emitting
// structured JSON or text errors for flag and command parsing failures.
func Execute(args []string, in io.Reader, out, errOut io.Writer) error {
	root, rt := newRootCmdWithRuntime(out, errOut)
	if in != nil {
		root.SetIn(in)
	}
	root.SetArgs(args)
	err := root.Execute()
	if err == nil {
		return nil
	}
	var exitErr *ExitError
	if errors.As(err, &exitErr) && exitErr.Reported {
		return err
	}
	hint := "Run 'ello --help' to inspect available commands and flags."
	if isUnsupportedWorkflowCommand(args) {
		hint = "No 'ello workflow' subcommand is implemented yet; manage workflows via the HTTP control-plane API (/v1/workflows) or the Ello desktop UI. Run 'ello --help' for supported subcommands."
	}
	_ = rt.printer().WriteError("INVALID_ARGS", err.Error(), hint)
	return &ExitError{Code: 2, Err: err, Reported: true}
}

// isUnsupportedWorkflowCommand reports whether the first positional CLI token
// targets the not-yet-implemented workflow command group so callers get an
// explicit, non-stub usage hint.
func isUnsupportedWorkflowCommand(args []string) bool {
	for _, arg := range args {
		trimmed := strings.TrimSpace(arg)
		if trimmed == "" || strings.HasPrefix(trimmed, "-") {
			continue
		}
		return trimmed == "workflow" || trimmed == "workflows"
	}
	return false
}

// NewRootCmd constructs the standalone ello control-plane CLI command tree.
func NewRootCmd(out, errOut io.Writer) *cobra.Command {
	root, _ := newRootCmdWithRuntime(out, errOut)
	return root
}

func newRootCmdWithRuntime(out, errOut io.Writer) (*cobra.Command, *cliRuntime) {
	// Security invariant: never populate credential flags from environment
	// variables before Cobra flag registration. Cobra prints non-empty flag
	// defaults in `--help`, which would leak bearer tokens into stdout/logs.
	// All environment variables are resolved lazily in cliRuntime.
	flags := &GlobalFlags{
		BaseURL:  defaultControlPlaneURL,
		JSONMode: true,
	}
	rt := &cliRuntime{
		out:    out,
		errOut: errOut,
		flags:  flags,
	}

	root := &cobra.Command{
		Use:   "ello",
		Short: "Ello lightweight control-plane and Agent CLI",
		Long: "Ello lightweight control-plane and Agent CLI.\n\n" +
			"Note: Workflow automation is managed via the HTTP control-plane API (/v1/workflows)\n" +
			"and desktop UI; there is currently no standalone 'ello workflow' subcommand.",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetOut(out)
	root.SetErr(errOut)

	pf := root.PersistentFlags()
	pf.StringVar(&flags.BaseURL, "base-url", defaultControlPlaneURL, "Control-plane HTTP, HTTPS, or unix:// endpoint [env: ELLO_URL, ELLO_BASE_URL]")
	pf.StringVar(&flags.URL, "url", "", "Alias for --base-url when not shadowed by a subcommand-local --url flag")
	_ = pf.MarkHidden("url")
	pf.StringVar(&flags.Token, "token", "", "Bearer token for control-plane authentication [env: ELLO_API_TOKEN]")
	pf.StringVar(&flags.InternalURL, "internal-url", "", "Local-only Agent Bridge loopback HTTP or unix:// endpoint [env: ELLO_INTERNAL_URL]")
	pf.StringVar(&flags.InternalToken, "internal-token", "", "Bearer token for Agent Bridge authentication [env: ELLO_RUN_TOKEN]")
	pf.StringVar(&flags.DataDir, "data-dir", "", "Local Ello data directory for api.token and config [env: ELLO_DATA_DIR, ELLO_HOME]")
	pf.BoolVar(&flags.JSONMode, "json", flags.JSONMode, "Emit machine-readable JSON output")
	pf.BoolVar(&flags.TextMode, "text", false, "Emit plain tabular text output")

	root.AddCommand(
		newVersionCmd(rt),
		newTokenCmd(rt),
		newConfigCmd(rt),
		newDoctorCmd(rt),
		newDevicesCmd(rt),
		newMemoryCmd(rt),
		newAskCmd(rt),
		newBrowserCmd(rt),
		newBotCmd(rt),
		newGitHubCmd(rt),
		newItemsCmd(rt),
		newSpaceCmd(rt),
		newSwarmCmd(rt),
		newMailCmd(rt),
		newWorktreeCmd(rt),
		newWhoAmICmd(rt),
		newSessionCmd(rt),
	)
	return root, rt
}

func newVersionCmd(rt *cliRuntime) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print ello CLI version metadata",
		RunE: func(_ *cobra.Command, _ []string) error {
			p := rt.printer()
			if rt.isJSON() {
				return p.WriteJSON(map[string]any{
					"binary":  "ello",
					"version": Version,
				})
			}
			return p.WriteLine("ello " + Version)
		},
	}
}

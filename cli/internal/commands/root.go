// Package commands wires the Cobra command tree for the standalone ello CLI.
// It deliberately excludes daemon and SQLite operations (serve, db migrate)
// which belong exclusively to ello-server.
package commands

import (
	"errors"
	"io"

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
	_ = rt.printer().WriteError("INVALID_ARGS", err.Error(), "Run 'ello --help' to inspect available commands and flags.")
	return &ExitError{Code: 2, Err: err, Reported: true}
}

// NewRootCmd constructs the standalone ello control-plane CLI command tree.
func NewRootCmd(out, errOut io.Writer) *cobra.Command {
	root, _ := newRootCmdWithRuntime(out, errOut)
	return root
}

func newRootCmdWithRuntime(out, errOut io.Writer) (*cobra.Command, *cliRuntime) {
	flags := &GlobalFlags{
		BaseURL:       firstNonEmpty(firstEnv("ELLO_URL", "ELLO_BASE_URL"), defaultControlPlaneURL),
		Token:         firstEnv("ELLO_TOKEN", "ELLO_API_TOKEN"),
		InternalURL:   firstEnv("ELLO_INTERNAL_URL", "ELLO_BRIDGE_URL"),
		InternalToken: firstEnv("ELLO_INTERNAL_TOKEN", "ELLO_RUN_TOKEN"),
		DataDir:       firstEnv("ELLO_DATA_DIR", "ELLO_HOME"),
		JSONMode:      true,
	}
	rt := &cliRuntime{
		out:    out,
		errOut: errOut,
		flags:  flags,
	}

	root := &cobra.Command{
		Use:           "ello",
		Short:         "Ello lightweight control-plane and Agent CLI",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetOut(out)
	root.SetErr(errOut)

	pf := root.PersistentFlags()
	pf.StringVar(&flags.BaseURL, "base-url", flags.BaseURL, "Control-plane HTTP, HTTPS, or unix:// endpoint")
	pf.StringVar(&flags.Token, "token", flags.Token, "Bearer token for control-plane authentication")
	pf.StringVar(&flags.InternalURL, "internal-url", flags.InternalURL, "Local-only Agent Bridge loopback HTTP or unix:// endpoint")
	pf.StringVar(&flags.InternalToken, "internal-token", flags.InternalToken, "Bearer token for Agent Bridge authentication")
	pf.StringVar(&flags.DataDir, "data-dir", flags.DataDir, "Local Ello data directory for api.token and config")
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

// Package commands wires the Cobra command tree for the standalone ello CLI
// by assembling the four domain subpackages (collab, workbench, automation,
// and system) on top of the shared clictx runtime. It deliberately excludes
// daemon and SQLite operations (serve, db migrate) which belong exclusively
// to ello-server.
package commands

import (
	"errors"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/clictx"
	"github.com/LunaY77/ello/cli/internal/commands/automation"
	"github.com/LunaY77/ello/cli/internal/commands/collab"
	"github.com/LunaY77/ello/cli/internal/commands/system"
	"github.com/LunaY77/ello/cli/internal/commands/workbench"
	"github.com/LunaY77/ello/cli/internal/output"
)

// Version is overridden via ldflags at release build time.
var Version = "0.1.0"

// ExitError re-exports clictx.ExitError so cli/cmd/ello and callers can inspect
// semantic exit codes from commands.Execute without changing import paths.
type ExitError = clictx.ExitError

// GlobalFlags re-exports clictx.GlobalFlags for callers inspecting root flags.
type GlobalFlags = clictx.GlobalFlags

// Execute runs the ello CLI with explicit arguments and I/O streams, emitting
// compact deterministic JSON to stdout and flat RFC 9457 ProblemDetail payloads
// to stderr with global 7-tier semantic exit codes.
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
	problem, exitCode := output.NewProblem(output.CodeInvalidRequest, err.Error())
	if isUnknownJQFlagError(err) {
		problem.Hint = "Only 'ello api' supports --jq expression filtering; use --fields <f1,f2> on standard subcommands, or call: ello api <METHOD> <path> --jq '<expr>'."
		problem.Details = map[string]any{
			"reason":            "jq_only_supported_on_api",
			"supported_flag":    "--fields",
			"supported_command": "ello api",
		}
	} else {
		problem.Hint = "Run 'ello --help' or 'ello <command> --help' to inspect valid commands and flags."
		problem.Details = map[string]any{"reason": "invalid_args"}
	}
	_ = rt.Printer().WriteError(problem)
	return &ExitError{Code: exitCode, Err: err, Reported: true}
}

func isUnknownJQFlagError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unknown flag: --jq") || strings.Contains(msg, "unknown flag: --jq=")
}

// NewRootCmd constructs the standalone ello control-plane CLI command tree.
func NewRootCmd(out, errOut io.Writer) *cobra.Command {
	root, _ := newRootCmdWithRuntime(out, errOut)
	return root
}

func newRootCmdWithRuntime(out, errOut io.Writer) (*cobra.Command, *clictx.Runtime) {
	// Security invariant: never populate credential flags from environment
	// variables before Cobra flag registration. Cobra prints non-empty flag
	// defaults in `--help`, which would leak bearer tokens into stdout/logs.
	// All environment variables are resolved lazily in clictx.Runtime.
	flags := &clictx.GlobalFlags{
		BaseURL:  clictx.DefaultControlPlaneURL,
		JSONMode: true,
	}
	rt := clictx.NewRuntime(out, errOut, flags, Version)

	root := &cobra.Command{
		Use:           "ello",
		Short:         "Ello AX-First control-plane CLI (compact JSON)",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetOut(out)
	root.SetErr(errOut)
	root.CompletionOptions.DisableDefaultCmd = true

	pf := root.PersistentFlags()
	pf.StringVar(&flags.BaseURL, "base-url", clictx.DefaultControlPlaneURL, "Control-plane URL [ELLO_URL]")
	pf.StringVar(&flags.URL, "url", "", "Alias for --base-url")
	_ = pf.MarkHidden("url")
	pf.StringVar(&flags.Token, "token", "", "Host Bearer token [ELLO_API_TOKEN]")
	pf.StringVar(&flags.RunToken, "run-token", "", "Agent Run token [ELLO_RUN_TOKEN]")
	_ = pf.MarkHidden("run-token")
	pf.StringVar(&flags.DataDir, "data-dir", "", "Ello data directory [ELLO_DATA_DIR]")
	pf.StringVar(&flags.Fields, "fields", "", "Project comma-separated JSON fields (e.g. id,title)")
	pf.BoolVar(&flags.DryRun, "dry-run", false, "Validate locally and print planned request JSON")
	pf.BoolVar(&flags.JSONMode, "json", true, "Emit compact JSON (default)")
	_ = pf.MarkHidden("json")

	collab.Register(root, rt)
	workbench.Register(root, rt)
	automation.Register(root, rt)
	system.Register(root, rt)

	enforceStrictSubcommandGroups(root)
	return root, rt
}

// enforceStrictSubcommandGroups ensures every non-runnable command group
// rejects unknown subcommands with a Cobra argument error (exit code 2)
// rather than silently printing help and exiting 0.
func enforceStrictSubcommandGroups(cmd *cobra.Command) {
	for _, sub := range cmd.Commands() {
		if sub.HasSubCommands() && sub.RunE == nil && sub.Run == nil {
			sub.Args = cobra.NoArgs
			sub.RunE = func(c *cobra.Command, _ []string) error {
				return c.Help()
			}
		}
		enforceStrictSubcommandGroups(sub)
	}
}

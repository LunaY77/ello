// Command ello-node runs the stateless remote execution node.
//
// Architectural invariants:
//   - Stateless isolation: operates without any local database, hostbridge/hub,
//     GORM, SQLite, Hertz, or biz/dal dependency (enforced by cmd/archcheck).
//   - Authenticated control-plane trust: pairs with ello-server via Ed25519
//     challenge verification, persists credentials under owner-only file
//     permissions, and verifies both reachability and live node-token
//     authentication (HTTP 200) in `ello-node doctor`.
//   - Process lifecycle safety: validates local process-tree guards (POSIX
//     process groups / Windows Job Objects) before executing remote jobs.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"
)

// Version is injected at release build time via ldflags.
var Version = "0.1.0"

type exitError struct {
	code        int
	err         error
	jsonEmitted bool
}

func (e *exitError) Error() string {
	if e.err == nil {
		return ""
	}
	return e.err.Error()
}

func (e *exitError) Unwrap() error {
	return e.err
}

type cliErrorReport struct {
	OK    bool   `json:"ok"`
	Error string `json:"error"`
}

func main() {
	if code := executeNodeCLI(os.Args[1:], os.Stdout, os.Stderr); code != 0 {
		os.Exit(code)
	}
}

func executeNodeCLI(args []string, stdout, stderr io.Writer) int {
	var asJSON bool
	root := newRootCmdWithFlag(&asJSON)
	root.SetOut(stdout)
	root.SetErr(stderr)
	if args != nil {
		root.SetArgs(args)
	}
	err := root.Execute()
	if err == nil {
		return 0
	}

	jsonMode := asJSON
	if f := root.PersistentFlags().Lookup("json"); f == nil || !f.Changed {
		jsonMode = hasJSONFlagArg(args)
	}

	code := 1
	jsonEmitted := false
	errMsg := err.Error()
	var ee *exitError
	if errors.As(err, &ee) {
		code = ee.code
		jsonEmitted = ee.jsonEmitted
		errMsg = ee.Error()
	}

	if jsonMode {
		if !jsonEmitted {
			if errMsg == "" {
				errMsg = "command failed"
			}
			_ = writeIndentedJSONWriter(stdout, cliErrorReport{
				OK:    false,
				Error: errMsg,
			})
		}
		return code
	}

	if errMsg != "" {
		_, _ = fmt.Fprintf(stderr, "ello-node error: %s\n", errMsg)
	}
	return code
}

func hasJSONFlagArg(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		if arg == "--json" || arg == "--json=true" {
			return true
		}
	}
	return false
}

type versionReport struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

func newRootCmd() *cobra.Command {
	var asJSON bool
	return newRootCmdWithFlag(&asJSON)
}

func newRootCmdWithFlag(asJSON *bool) *cobra.Command {
	root := &cobra.Command{
		Use:           "ello-node",
		Short:         "Stateless Ello remote execution node",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.PersistentFlags().BoolVar(asJSON, "json", false, "Output structured JSON")
	root.AddCommand(
		newJoinCmd(asJSON),
		newStartCmd(),
		newStatusCmd(asJSON),
		newDoctorCmd(asJSON),
		newVersionCmd(asJSON),
		newProbeCmd(asJSON),
	)
	return root
}

func newVersionCmd(asJSON *bool) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print ello-node build version",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if asJSON != nil && *asJSON {
				return writeIndentedJSON(cmd, versionReport{
					Name:    "ello-node",
					Version: Version,
				})
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "ello-node %s\n", Version)
			return nil
		},
	}
}

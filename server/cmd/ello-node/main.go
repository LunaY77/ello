// Command ello-node runs the stateless remote execution node.
// It operates without any local database, ORM, or SQLite dependency.
package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"
)

// Version is injected at release build time via ldflags.
var Version = "0.1.0"

type exitError struct {
	code int
	err  error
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

func main() {
	root := newRootCmd()
	if err := root.Execute(); err != nil {
		var ee *exitError
		if errors.As(err, &ee) {
			if ee.Error() != "" {
				fmt.Fprintf(os.Stderr, "ello-node error: %s\n", ee.Error())
			}
			os.Exit(ee.code)
		}
		fmt.Fprintf(os.Stderr, "ello-node error: %v\n", err)
		os.Exit(1)
	}
}

type versionReport struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

func newRootCmd() *cobra.Command {
	var asJSON bool
	root := &cobra.Command{
		Use:           "ello-node",
		Short:         "Stateless Ello remote execution node",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.PersistentFlags().BoolVar(&asJSON, "json", false, "Output structured JSON")
	root.AddCommand(
		newJoinCmd(&asJSON),
		newStartCmd(),
		newStatusCmd(&asJSON),
		newDoctorCmd(&asJSON),
		newVersionCmd(&asJSON),
		newProbeCmd(&asJSON),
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

// Package automation implements the automation, GitHub connector, and
// real-time event stream commands for the ello CLI.
package automation

import (
	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/clictx"
)

// Register attaches automation, GitHub, and event streaming commands to root.
func Register(root *cobra.Command, rt *clictx.Runtime) {
	root.AddCommand(
		newAutomationCmd(rt),
		newEventsCmd(rt),
		newGitHubCmd(rt),
	)
}

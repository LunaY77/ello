// Package workbench registers local workbench and tooling commands for the
// ello CLI: terminal, open, browser, worktree, and memory.
package workbench

import (
	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/clictx"
)

// Register attaches all workbench domain command groups to root.
func Register(root *cobra.Command, rt *clictx.Runtime) {
	root.AddCommand(
		newBrowserCmd(rt),
		newMemoryCmd(rt),
		newOpenCmd(rt),
		newTerminalCmd(rt),
		newWorktreeCmd(rt),
	)
}

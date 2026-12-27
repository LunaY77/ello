// Package collab registers multi-Bot collaboration commands for the ello CLI:
// bot, session, items, ask, approvals, mail, delegate, and wait.
package collab

import (
	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/clictx"
)

// Register attaches all collaboration domain command groups to root.
func Register(root *cobra.Command, rt *clictx.Runtime) {
	root.AddCommand(
		newApprovalsCmd(rt),
		newAskCmd(rt),
		newBotCmd(rt),
		newDelegateCmd(rt),
		newItemsCmd(rt),
		newMailCmd(rt),
		newPeerCmd(rt),
		newSessionCmd(rt),
		newWaitCmd(rt),
	)
}

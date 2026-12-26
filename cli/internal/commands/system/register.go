// Package system implements diagnostic, offline log inspection, identity
// introspection, offline OpenAPI schema, raw API invocation, and offline skill
// manual commands for the ello CLI.
package system

import (
	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/clictx"
)

// Register attaches diagnostic, offline log, introspection, schema, raw API,
// and skills commands to root.
func Register(root *cobra.Command, rt *clictx.Runtime) {
	root.AddCommand(
		newAPICmd(rt),
		newDevicesCmd(rt),
		newDoctorCmd(rt),
		newLogsCmd(rt),
		newSchemaCmd(rt),
		newSkillsCmd(rt),
		newTokenCmd(rt),
		newVersionCmd(rt),
		newWhoAmICmd(rt),
	)
}
